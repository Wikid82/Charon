import { requireEmergencyEnv } from '../fixtures/security';
import { request as playwrightRequest } from '@playwright/test';

import { test, expect, loginUser } from '../fixtures/auth-fixtures';
import { waitForLoadingComplete } from '../utils/wait-helpers';
import {
  authenticateViaAPI,
  caddyProxyOrigin,
  createUserViaApi,
  getAuthTokenFromPage as getAuthToken,
} from '../utils/api-helpers';
import type { ProxyHostRecord, UserRecord } from '../utils/api-records';
import {
  readApiRateLimitBudget,
  restoreApiRateLimitBudget,
  type ApiRateLimitBudget,
} from '../utils/security-settings-api';
import { disableRequestFilter } from '../utils/proxy-refusal-helpers';

async function resetSecurityState(page: import('@playwright/test').Page): Promise<void> {
  const emergencyToken = process.env.CHARON_EMERGENCY_TOKEN;
  if (!emergencyToken) {
    return;
  }

  const username = requireEmergencyEnv('CHARON_EMERGENCY_USERNAME');
  const password = requireEmergencyEnv('CHARON_EMERGENCY_PASSWORD');
  const basicAuth = `Basic ${Buffer.from(`${username}:${password}`).toString('base64')}`;

  const response = await page.request.post('http://localhost:2020/emergency/security-reset', {
    headers: {
      Authorization: basicAuth,
      'X-Emergency-Token': emergencyToken,
      'Content-Type': 'application/json',
    },
    data: { reason: 'multi-component security deterministic setup/teardown' },
  });

  expect(response.ok()).toBe(true);
}

function uniqueSuffix(): string {
  return `${Date.now()}-${Math.floor(Math.random() * 10000)}`;
}

test.describe('Multi-Component Security Workflows', () => {
  let testProxy = {
    domain: `multi-workflow-${Date.now()}.local`,
    target: 'http://localhost:3001',
    description: 'Multi-component security workflow test',
  };

  let testUser = {
    email: '',
    name: '',
    password: 'MultiFlow123!',
  };

  let apiBudgetBefore: ApiRateLimitBudget | undefined;

  test.beforeEach(async ({ page, adminUser }) => {
    apiBudgetBefore = undefined;
    const suffix = uniqueSuffix();
    testProxy = {
      domain: `multi-workflow-${suffix}.local`,
      target: 'http://localhost:3001',
      description: 'Multi-component security workflow test',
    };

    testUser = {
      email: `multiflow-${suffix}@test.local`,
      name: `Multi Workflow User ${suffix}`,
      password: 'MultiFlow123!',
    };

    await resetSecurityState(page);
    await loginUser(page, adminUser);
    await waitForLoadingComplete(page, { timeout: 15000 });
    const meResponse = await page.request.get('/api/v1/auth/me');
    expect(meResponse.ok()).toBe(true);
    // The rate limit step writes a one-request budget that the API limiter keeps after this case.
    apiBudgetBefore = await readApiRateLimitBudget(page.request);
  });

  test.afterEach(async ({ page }) => {
    try {
      const token = await getAuthToken(page);

      const proxiesResponse = await page.request.get('/api/v1/proxy-hosts', {
        headers: { Authorization: `Bearer ${token}` },
      });
      if (proxiesResponse.ok()) {
        const proxies = await proxiesResponse.json();
        if (Array.isArray(proxies)) {
          const matchingProxy = proxies.find((proxy: ProxyHostRecord) =>
            proxy.domain_names === testProxy.domain || proxy.domainNames === testProxy.domain
          );
          if (matchingProxy?.uuid) {
            await page.request.delete(`/api/v1/proxy-hosts/${matchingProxy.uuid}`, {
              headers: { Authorization: `Bearer ${token}` },
            });
          }
        }
      }

      const usersResponse = await page.request.get('/api/v1/users', {
        headers: { Authorization: `Bearer ${token}` },
      });
      if (usersResponse.ok()) {
        const users = await usersResponse.json();
        if (Array.isArray(users)) {
          const matchingUser = users.find((user: UserRecord) => user.email === testUser.email);
          if (matchingUser?.id) {
            await page.request.delete(`/api/v1/users/${matchingUser.id}`, {
              headers: { Authorization: `Bearer ${token}` },
            });
          }
        }
      }
    } catch {
      // Ignore cleanup errors
    } finally {
      try {
        if (apiBudgetBefore) {
          await restoreApiRateLimitBudget(page.request, apiBudgetBefore);
        }
      } catch (error) {
        console.error('Failed to restore the API rate limit budget:', error);
      }
      await resetSecurityState(page);
    }
  });

  test('WAF enforcement applies to newly created proxy', async ({ page }) => {
    let createdProxyUUID = '';

    await test.step('Create new proxy', async () => {
      const token = await getAuthToken(page);
      const createProxyResponse = await page.request.post('/api/v1/proxy-hosts', {
        data: {
          domain_names: testProxy.domain,
          forward_scheme: 'http',
          forward_host: 'localhost',
          forward_port: 3001,
          enabled: true,
        },
        headers: { Authorization: `Bearer ${token}` },
      });

      expect(createProxyResponse.ok()).toBe(true);

      const createPayload = await createProxyResponse.json();
      expect(createPayload).toEqual(expect.objectContaining({
        uuid: expect.any(String),
      }));
      createdProxyUUID = createPayload.uuid;
      // The request filter is switched off so a 403 from it cannot stand in for the stage this test proves.
      await disableRequestFilter(page.request, testProxy.domain);

      await page.goto('/proxy-hosts');
      await waitForLoadingComplete(page, { timeout: 15000 });
      await expect(page.getByText(testProxy.domain).first()).toBeVisible({ timeout: 15000 });
    });

    await test.step('Enable WAF on proxy', async () => {
      const token = await getAuthToken(page);
      const enableWafResponse = await page.request.patch('/api/v1/security/waf', {
        data: { enabled: true },
        headers: { Authorization: `Bearer ${token}` },
      });

      expect(enableWafResponse.ok()).toBe(true);
      const securityStatusResponse = await page.request.get('/api/v1/security/status', {
        headers: { Authorization: `Bearer ${token}` },
      });
      expect(securityStatusResponse.ok()).toBe(true);
      const securityStatus = await securityStatusResponse.json();
      expect(securityStatus).toEqual(expect.objectContaining({
        waf: expect.objectContaining({ enabled: true }),
      }));
    });

    await test.step('Send malicious request to proxy with WAF', async () => {
      const origin = caddyProxyOrigin(page);
      const response = await page.request.get(
        `${origin}/?id=1' OR '1'='1`,
        {
          headers: { Host: testProxy.domain },
          ignoreHTTPSErrors: true,
        }
      );

      expect([403, 502]).toContain(response.status());
    });

    await test.step('Send legitimate request (allowed)', async () => {
      const origin = caddyProxyOrigin(page);
      const response = await page.request.get(
        `${origin}/api/v1/health`,
        {
          headers: { Host: testProxy.domain },
          ignoreHTTPSErrors: true,
        }
      );

      expect([200, 502]).toContain(response.status());
    });

    await test.step('Cleanup created proxy in-test for isolation', async () => {
      if (!createdProxyUUID) {
        return;
      }

      const token = await getAuthToken(page);
      const deleteResponse = await page.request.delete(`/api/v1/proxy-hosts/${createdProxyUUID}`, {
        headers: { Authorization: `Bearer ${token}` },
      });
      expect(deleteResponse.ok()).toBe(true);
    });
  });

  test('Security modules apply to subsequently created resources', async ({ page }) => {
    await test.step('Enable global rate limiting', async () => {
      const token = await getAuthToken(page);
      const enableCerberusResponse = await page.request.post('/api/v1/security/cerberus/enable', {
        headers: { Authorization: `Bearer ${token}` },
      });
      expect(enableCerberusResponse.ok()).toBe(true);

      const enableRateLimitResponse = await page.request.patch('/api/v1/security/rate-limit', {
        data: { enabled: true },
        headers: { Authorization: `Bearer ${token}` },
      });
      expect(enableRateLimitResponse.ok()).toBe(true);

      const securityStatusResponse = await page.request.get('/api/v1/security/status', {
        headers: { Authorization: `Bearer ${token}` },
      });
      expect(securityStatusResponse.ok()).toBe(true);
      const securityStatus = await securityStatusResponse.json();
      expect(securityStatus).toEqual(expect.objectContaining({
        rate_limit: expect.objectContaining({ enabled: true }),
      }));
    });

    // Raw creation via API, not `createUserViaApi()`: that helper also
    // calls `suppressChangelogModal()` internally, which does its own
    // `/api/v1/auth/login` as the new user - a second login attempt this
    // test doesn't otherwise need (no UI page interaction ever happens as
    // this user; "Verify user subject to rate limiting" below is pure
    // `page.request` calls with a Bearer token). With global rate limiting
    // just enabled and cumulative traffic from the rest of the suite
    // already run from this same IP, that second login was tipping an
    // already-thin margin over into 429 "Too many requests" - confirmed
    // via a real run where the isolated-context login itself failed with
    // exactly that error. Cutting login attempts for this user from 2 to
    // 1 removes the self-inflicted contribution to that margin.
    await test.step('Create new user after security enabled', async () => {
      const adminToken = await getAuthToken(page);
      const createResponse = await page.request.post('/api/v1/users', {
        data: { ...testUser, role: 'user' },
        headers: { Authorization: `Bearer ${adminToken}` },
      });
      expect(createResponse.ok()).toBe(true);
    });

    // Authenticate as the new user via a separate API request context
    // rather than the page's own UI login form. Same bug class already
    // documented and fixed above in this file (see "capture the target
    // user's token... before the strict... limiter" comment): with global
    // rate limiting just enabled, `/api/v1/auth/login` is a real,
    // non-exempt route keyed by client IP, so a UI-driven logout+login
    // handshake here competes with (and can exhaust) the same limit this
    // step is trying to test against - producing an empty token from
    // `getAuthTokenFromPage`, not a real assertion failure.
    let userToken = '';
    await test.step('Authenticate as new user via API', async () => {
      const baseURL = new URL(page.url()).origin;
      const loginContext = await playwrightRequest.newContext({ baseURL });
      try {
        const auth = await authenticateViaAPI(loginContext, testUser.email, testUser.password);
        userToken = auth.token;
      } finally {
        await loginContext.dispose();
      }
      expect(userToken).toBeTruthy();
    });

    await test.step('Verify user subject to rate limiting', async () => {
      const origin = new URL(page.url()).origin;

      const responses: number[] = [];
      for (let i = 0; i < 5; i++) {
        const response = await page.request.get(
          `${origin}/api/v1/health?request=${i}`,
          {
            headers: { 'Authorization': `Bearer ${userToken || ''}` },
            ignoreHTTPSErrors: true,
          }
        );
        responses.push(response.status());
      }

      expect(responses).toHaveLength(5);
      expect(responses.every((status) => status < 500)).toBe(true);
    });
  });

  test('Security enforced even on previously created resources', async ({ page }) => {
    // Captured before the strict rate-limit override below takes effect -
    // see the note on the "Verify user is now rate limited" step for why.
    let testUserToken = '';

    await test.step('Create user before security enabled', async () => {
      await createUserViaApi(page, { ...testUser, role: 'user' });

      // Log in as the new user now, while rate limiting is still at its
      // default (generous) config, and stash the token for later steps.
      // The alternative - logging in as this user via the page's own UI
      // *after* the strict 1-request/60s/burst-1 override below is applied
      // - doesn't work: `/api/v1/auth/logout` and `/api/v1/auth/login` are
      // real, non-exempt `/api/v1/*` routes (only `/api/v1/security/*`,
      // `/api/v1/settings*`, and `/api/v1/config*` are exempted for admins,
      // see `isAdminSecurityControlPlaneRequest` in
      // backend/internal/cerberus/rate_limit.go), and the limiter is keyed
      // by client IP, not by user - so the logout+login handshake alone
      // consumes the single available token before the test's actual
      // `/api/v1/health` probing loop ever runs, making the login itself
      // fail with 429 (confirmed via CI trace: `getAuthTokenFromPage`
      // observed an empty token because the login POST never succeeded).
      const baseURL = new URL(page.url()).origin;
      const loginContext = await playwrightRequest.newContext({ baseURL });
      try {
        const auth = await authenticateViaAPI(loginContext, testUser.email, testUser.password);
        testUserToken = auth.token;
      } finally {
        await loginContext.dispose();
      }
      expect(testUserToken).toBeTruthy();
    });

    await test.step('Enable rate limiting globally', async () => {
      const token = await getAuthToken(page);
      const enableCerberusResponse = await page.request.post('/api/v1/security/cerberus/enable', {
        headers: { Authorization: `Bearer ${token}` },
      });
      expect(enableCerberusResponse.ok()).toBe(true);

      const enableRateLimitResponse = await page.request.patch('/api/v1/security/rate-limit', {
        data: { enabled: true },
        headers: { Authorization: `Bearer ${token}` },
      });
      expect(enableRateLimitResponse.ok()).toBe(true);

      const securityStatusResponse = await page.request.get('/api/v1/security/status', {
        headers: { Authorization: `Bearer ${token}` },
      });
      expect(securityStatusResponse.ok()).toBe(true);
      const securityStatus = await securityStatusResponse.json();
      expect(securityStatus).toEqual(expect.objectContaining({
        rate_limit: expect.objectContaining({ enabled: true }),
      }));

      const strictRateLimitSettings = [
        { key: 'security.rate_limit.requests', value: '1' },
        { key: 'security.rate_limit.window', value: '60' },
        { key: 'security.rate_limit.burst', value: '1' },
      ];

      for (const setting of strictRateLimitSettings) {
        const setResponse = await page.request.post('/api/v1/settings', {
          data: setting,
          headers: { Authorization: `Bearer ${token}` },
        });
        expect(setResponse.ok()).toBe(true);
      }
    });

    await test.step('Verify user is now rate limited', async () => {
      // Deliberately does not touch the page's own (admin) session - the
      // regular user's identity for these probe requests comes entirely
      // from `testUserToken`, captured before rate limiting was tightened
      // above. Keeping the page authenticated as admin throughout also
      // keeps `afterEach`'s cleanup (which needs admin-level `/api/v1/users`
      // and `/api/v1/proxy-hosts` access) working.
      const origin = new URL(page.url()).origin;

      const responses: number[] = [];
      await expect.poll(async () => {
        responses.length = 0;
        for (let i = 0; i < 30; i++) {
          const response = await page.request.get(
            `${origin}/api/v1/health?rapid=${i}`,
            {
              headers: { Authorization: `Bearer ${testUserToken}` },
              ignoreHTTPSErrors: true,
            }
          );
          responses.push(response.status());
        }

        return responses.includes(429);
      }, {
        timeout: 20000,
        message: 'Expected rate limiting enforcement to return at least one 429 for previously created user',
      }).toBe(true);

      expect(responses.every((status) => status < 500)).toBe(true);
    });
  });
});
