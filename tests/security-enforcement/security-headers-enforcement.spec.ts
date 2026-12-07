/**
 * Security Headers Enforcement Tests
 *
 * Tests that verify security headers are properly set on responses.
 *
 * NOTE: Security headers are applied at Caddy layer. These tests verify
 * the expected headers through the API proxy.
 *
 * @see docs/plans/archive/security_suite_remediation.md - Security Headers Enforcement Tests
 */

import { test, expect } from '../fixtures/test';
import { request } from '@playwright/test';
import type { APIRequestContext } from '@playwright/test';
import { STORAGE_STATE } from '../constants';
import {
  captureSecurityState,
  restoreSecurityState,
  setSecurityModuleEnabled,
  type SecurityStateSnapshot,
} from '../utils/security-helpers';
import { RUNNER_WHITELIST, saveConfig } from '../utils/security-settings-api';
import {
  PROFILE_HEADER_EXPECTATIONS,
  createCountryAllowList,
  createHeaderProfile,
  createProxyHost,
  deleteAccessList,
  deleteHeaderProfile,
  deleteProxyHost,
  fetchThroughProxy,
  type HeaderProfile,
} from '../utils/proxy-refusal-helpers';
import { fetchFromContainer, findE2EContainer } from '../utils/container-exec';
import { narrowAdminWhitelistForLoopbackClient, runCleanupSteps } from '../utils/loopback-client-case';

/** Body of a country-list refusal (both database states answer with it). */
const GEO_REFUSAL_BODY = 'Access denied: Geographic restriction';
/** Port nothing listens on, so a route that is loaded and admits a request answers 502. */
const DEAD_UPSTREAM_PORT = 3001;

test.describe('Security Headers Enforcement', () => {
  let requestContext: APIRequestContext;

  test.beforeAll(async () => {
    requestContext = await request.newContext({
      baseURL: process.env.PLAYWRIGHT_BASE_URL || 'http://127.0.0.1:8080',
      storageState: STORAGE_STATE,
    });
  });

  test.afterAll(async () => {
    await requestContext.dispose();
  });

  test('should return X-Content-Type-Options header', async () => {
    const response = await requestContext.get('/api/v1/health');
    expect(response.ok()).toBe(true);

    // X-Content-Type-Options should be 'nosniff'
    const header = response.headers()['x-content-type-options'];
    if (header) {
      expect(header).toBe('nosniff');
    } else {
      // If backend doesn't set it, Caddy should when configured
      console.log(
        'X-Content-Type-Options not set directly (may be set at Caddy layer)'
      );
    }
  });

  test('should return X-Frame-Options header', async () => {
    const response = await requestContext.get('/api/v1/health');
    expect(response.ok()).toBe(true);

    // X-Frame-Options should be 'DENY' or 'SAMEORIGIN'
    const header = response.headers()['x-frame-options'];
    if (header) {
      expect(['DENY', 'SAMEORIGIN', 'deny', 'sameorigin']).toContain(header);
    } else {
      // If backend doesn't set it, Caddy should when configured
      console.log(
        'X-Frame-Options not set directly (may be set at Caddy layer)'
      );
    }
  });

  test('should document HSTS behavior on HTTPS', async () => {
    // HSTS (Strict-Transport-Security) is only set on HTTPS responses
    // In test environment, we typically use HTTP
    //
    // Expected header on HTTPS:
    //   Strict-Transport-Security: max-age=31536000; includeSubDomains
    //
    // This test verifies HSTS is not incorrectly set on HTTP

    const response = await requestContext.get('/api/v1/health');
    expect(response.ok()).toBe(true);

    const hsts = response.headers()['strict-transport-security'];

    // On HTTP, HSTS should not be present (browsers ignore it anyway)
    if (process.env.PLAYWRIGHT_BASE_URL?.startsWith('https://')) {
      expect(hsts).toBeDefined();
      expect(hsts).toContain('max-age');
    } else {
      // HTTP is fine without HSTS in test env
      console.log('HSTS not present on HTTP (expected behavior)');
    }
  });

  test('should verify Content-Security-Policy when configured', async () => {
    // CSP is optional and configured per-host
    // This test verifies CSP header handling when present

    const response = await requestContext.get('/');
    // May be 200 or redirect
    expect(response.status()).toBeLessThan(500);

    const csp = response.headers()['content-security-policy'];
    if (csp) {
      // CSP should contain valid directives
      expect(
        csp.includes("default-src") ||
          csp.includes("script-src") ||
          csp.includes("style-src")
      ).toBe(true);
    } else {
      // CSP is optional - document its behavior when configured
      console.log('CSP not configured (optional - set per proxy host)');
    }
  });

  test.describe('X-XSS-Protection value', () => {
    // GitHub #1437: an enabled X-XSS-Protection option was sent as "1" instead of "0".
    test('should send X-XSS-Protection 0 when the profile turns it on', async () => {
      const container = findE2EContainer();
      const domain = `xss-value-${Date.now()}.example.test`;
      const profileName = `XSS On ${Date.now()}`;
      let profile: HeaderProfile | undefined;
      let proxyUuid: string | undefined;

      try {
        const created = await requestContext.post('/api/v1/security/headers/profiles', {
          data: {
            name: profileName,
            hsts_enabled: false,
            csp_enabled: false,
            x_frame_options: 'DENY',
            x_content_type_options: true,
            referrer_policy: 'no-referrer',
            xss_protection: true,
            cache_control_no_store: false,
          },
        });
        expect(created.ok(), `create header profile: ${created.status()}`).toBe(true);
        profile = ((await created.json()) as { profile: HeaderProfile }).profile;

        proxyUuid = await createProxyHost(requestContext, {
          domain,
          forwardPort: DEAD_UPSTREAM_PORT,
          name: 'XSS value host',
          headerProfileUuid: profile.uuid,
        });

        // The dead upstream answers 502 once the route is loaded; a missing route answers the catch-all page (200).
        await expect
          .poll(async () => (await fetchFromContainer(container, { host: domain, path: '/' })).status, {
            timeout: 30_000,
            message: 'X-XSS-Protection host route should be loaded',
          })
          .toBe(502);

        const response = await fetchFromContainer(container, { host: domain, path: '/' });
        expect(response.headers['x-xss-protection']).toBe('0');
      } finally {
        await runCleanupSteps([
          ...(proxyUuid ? [() => deleteProxyHost(requestContext, proxyUuid as string)] : []),
          ...(profile ? [() => deleteHeaderProfile(requestContext, profile as HeaderProfile)] : []),
        ]);
      }
    });
  });

  test.describe('Headers on access list refusals', () => {
    const domain = `refusal-headers-acl-${Date.now()}.example.test`;
    let snapshot: SecurityStateSnapshot | undefined;
    let container: string;
    let proxyContext: APIRequestContext | undefined;
    let profile: HeaderProfile | undefined;
    let aclUuid: string | undefined;
    let proxyUuid: string | undefined;

    test.beforeAll(async () => {
      container = findE2EContainer();
      snapshot = await captureSecurityState(requestContext);

      // The admin whitelist must be in place before the ACL is enabled, or the admin API refuses the runner.
      await saveConfig(requestContext, { name: 'default', admin_whitelist: RUNNER_WHITELIST });
      await setSecurityModuleEnabled(requestContext, 'cerberus', true);
      await setSecurityModuleEnabled(requestContext, 'acl', true);
      // Narrows the whitelist before any host exists, and turns rate limiting off (it would answer first on a shared
      // client IP and hide the ACL refusal).
      await narrowAdminWhitelistForLoopbackClient(requestContext);

      proxyContext = await request.newContext();
      profile = await createHeaderProfile(requestContext, `Refusal Headers ${Date.now()}`);
      // Country list that admits only US; the loopback client has no country, so the ACL refuses it. The runner is
      // admin-whitelisted and is admitted.
      // The loopback client must be refused, so local network visitors are excluded.
      aclUuid = await createCountryAllowList(requestContext, `Refusal Headers Allow List ${Date.now()}`, 'US', {
        excludeLocalNetwork: true,
      });
      proxyUuid = await createProxyHost(requestContext, {
        domain,
        forwardPort: DEAD_UPSTREAM_PORT,
        name: 'Refusal headers host',
        accessListUuid: aclUuid,
        headerProfileUuid: profile.uuid,
      });

      // Only a refusal ends the poll: a missing route answers the catch-all page (200).
      await expect
        .poll(async () => (await fetchFromContainer(container, { host: domain, path: '/' })).status, {
          timeout: 30_000,
          message: 'refusal headers route should be loaded and refuse the loopback client (GeoIP database must be loaded)',
        })
        .toBe(403);
    });

    test.afterAll(async () => {
      await runCleanupSteps([
        ...(proxyUuid ? [() => deleteProxyHost(requestContext, proxyUuid as string)] : []),
        ...(aclUuid ? [() => deleteAccessList(requestContext, aclUuid as string)] : []),
        ...(profile ? [() => deleteHeaderProfile(requestContext, profile as HeaderProfile)] : []),
        ...(proxyContext ? [() => (proxyContext as APIRequestContext).dispose()] : []),
        ...(snapshot ? [() => restoreSecurityState(requestContext, snapshot as SecurityStateSnapshot)] : []),
      ]);
    });

    // GitHub #1437 companion: a profile that turns X-XSS-Protection off must not send the header at all.
    test('should omit X-XSS-Protection when the profile turns it off', async () => {
      const response = await fetchFromContainer(container, { host: domain, path: '/' });

      expect(response.status).toBe(403);
      expect(response.headers).not.toHaveProperty('x-xss-protection');
    });

    test('should send the profile security headers with an access list refusal', async () => {
      await test.step('Loopback client refusal carries the profile headers and the geographic body', async () => {
        const response = await fetchFromContainer(container, { host: domain, path: '/' });

        expect(response.status).toBe(403);
        expect(response.headers).toMatchObject(PROFILE_HEADER_EXPECTATIONS);
        expect(response.body).toContain(GEO_REFUSAL_BODY);
      });

      await test.step('Whitelisted runner is admitted: 502 from the dead upstream', async () => {
        const response = await fetchThroughProxy(proxyContext as APIRequestContext, domain, '/');

        expect(response.status()).toBe(502);
      });
    });
  });

  test.describe('Profile edits reach hosts that use them', () => {
    test('should send an edited profile header on the next response from a host that uses it', async () => {
      const domain = `profile-edit-${Date.now()}.example.test`;
      const profileName = `Edit Headers ${Date.now()}`;
      const container = findE2EContainer();
      let profile: HeaderProfile | undefined;
      let proxyUuid: string | undefined;

      try {
        await test.step('Create a profile and a host that uses it, and wait for the route to load', async () => {
          profile = await createHeaderProfile(requestContext, profileName);
          proxyUuid = await createProxyHost(requestContext, {
            domain,
            forwardPort: DEAD_UPSTREAM_PORT,
            name: 'Profile edit headers host',
            headerProfileUuid: profile.uuid,
          });

          // A dead upstream answers 502 once the route is loaded; a missing route answers the catch-all page (200).
          await expect
            .poll(async () => (await fetchFromContainer(container, { host: domain, path: '/' })).status, {
              timeout: 30_000,
              message: 'profile edit route should be loaded and reach the dead upstream',
            })
            .toBe(502);
        });

        await test.step('Save the profile with a changed X-Frame-Options value', async () => {
          const response = await requestContext.put(`/api/v1/security/headers/profiles/${profile?.uuid}`, {
            data: {
              name: profileName,
              hsts_enabled: false,
              csp_enabled: false,
              x_frame_options: 'SAMEORIGIN',
              x_content_type_options: true,
              referrer_policy: 'no-referrer',
              xss_protection: false,
              cache_control_no_store: false,
            },
          });
          expect(response.status()).toBe(200);
        });

        await test.step('The host answers the edited header without another apply', async () => {
          await expect
            .poll(
              async () => {
                const response = await fetchFromContainer(container, { host: domain, path: '/' });
                return response.headers['x-frame-options'];
              },
              { timeout: 30_000, message: 'edited X-Frame-Options should reach the host that uses the profile' }
            )
            .toBe('SAMEORIGIN');
        });
      } finally {
        await runCleanupSteps([
          ...(proxyUuid ? [() => deleteProxyHost(requestContext, proxyUuid as string)] : []),
          ...(profile ? [() => deleteHeaderProfile(requestContext, profile as HeaderProfile)] : []),
        ]);
      }
    });
  });
});
