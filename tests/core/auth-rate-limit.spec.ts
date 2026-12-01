/**
 * Authentication Rate Limiting E2E Tests
 *
 * Covers per-client throttling of sign-in attempts and how it is surfaced:
 * - A client that exhausts its sign-in budget receives a 429 with Retry-After
 * - The throttle is keyed on the real client address behind a trusted proxy,
 *   so one throttled client does not affect others
 * - Session reads stay available while sign-in is throttled
 * - The login page explains the wait and links administrators to the docs
 * - The admin login-protection card on the Security page shows proxy guidance
 *
 * The API tests (throttling, keying, session reads) first run an
 * effectiveness probe against the admin login-protection endpoint and skip
 * when the stack under test cannot isolate clients by forwarded address.
 * The UI tests stub the API responses and always run.
 *
 * @see https://github.com/Wikid82/Charon/issues/1317
 * @see docs/features/login-protection.md
 */

import { randomUUID } from 'crypto';
import { type APIRequestContext, type APIResponse } from '@playwright/test';
import { test, expect } from '../fixtures/auth-fixtures';
import {
  LOGIN_PROTECTION_PATH,
  type ExhaustResult,
  type LoginProtectionStatus,
  type UntrustedForwardedRecord,
  adminContext,
  anonymousContext,
  floodUntilThrottled,
  isolatedClientIp,
  requireIsolatableStack,
} from '../utils/isolated-client';

const LOGIN_PATH = '/api/v1/auth/login';
const INVITE_VALIDATE_PATH = '/api/v1/invite/validate';
const GENERIC_THROTTLE_ERROR = 'Too many requests. Please wait before trying again.';
const LOGIN_ATTEMPT_CAP = 2000;

/** POST a sign-in for a unique account that does not exist, so no real account is touched. */
function postProbeLogin(ctx: APIRequestContext): Promise<APIResponse> {
  return ctx.post(LOGIN_PATH, {
    data: { email: `probe-${randomUUID()}@test.local`, password: 'not-a-real-password' },
  });
}

/** Send probe sign-ins until the first 429, capped at LOGIN_ATTEMPT_CAP attempts. */
function exhaustLoginBudget(ctx: APIRequestContext): Promise<ExhaustResult> {
  return floodUntilThrottled(() => postProbeLogin(ctx), LOGIN_ATTEMPT_CAP);
}

/** GET the invite validation endpoint for a random token that matches no invite. */
function getProbeInviteValidation(ctx: APIRequestContext): Promise<APIResponse> {
  return ctx.get(INVITE_VALIDATE_PATH, { params: { token: randomUUID() } });
}

/** A login-protection payload for stubbing the admin card. */
function loginProtectionStub(
  overrides: Partial<LoginProtectionStatus['untrusted_forwarded_headers']> = {}
): LoginProtectionStatus {
  const empty: UntrustedForwardedRecord = { count: 0, last_seen: null, last_peer: '', last_peer_scope: '' };
  return {
    enabled: true,
    login: { requests: 10, window_seconds: 600 },
    session: { requests: 60, window_seconds: 60 },
    trusted_proxy_count: 1,
    caller_client_key: '203.0.113.7',
    caller_client_scope: 'public',
    untrusted_forwarded_headers: { local: empty, public: empty, ...overrides },
  };
}

test.describe('Authentication rate limiting', () => {
  test.describe('Sign-in throttle (API)', () => {
    test.beforeEach(async ({ baseURL }) => {
      await requireIsolatableStack(baseURL!);
    });

    test('throttles a client that exhausts its sign-in budget', async ({ baseURL }) => {
      const ipA = isolatedClientIp();
      const ctx = await anonymousContext(baseURL!, ipA);
      try {
        const { statuses, throttled } = await test.step('Exhaust the sign-in budget', () =>
          exhaustLoginBudget(ctx)
        );

        await test.step('Every attempt before the throttle is a normal rejection', async () => {
          expect(throttled, `no 429 within ${LOGIN_ATTEMPT_CAP} attempts`).not.toBeNull();
          expect(statuses.filter((status) => status !== 429).every((status) => status === 401)).toBe(true);
        });

        await test.step('The throttled response carries Retry-After and a generic body', async () => {
          const retryAfter = throttled!.headers()['retry-after'];
          expect(retryAfter).toMatch(/^\d+$/);
          expect(Number(retryAfter)).toBeGreaterThanOrEqual(1);

          const bodyText = await throttled!.text();
          expect(JSON.parse(bodyText)).toEqual({ error: GENERIC_THROTTLE_ERROR });
          expect(bodyText).not.toContain('probe-');
        });
      } finally {
        await ctx.dispose();
      }
    });

    test('keys the throttle on the real client behind a trusted proxy', async ({ baseURL }) => {
      const ipA = isolatedClientIp();
      const ipB = isolatedClientIp();
      const ctxA = await anonymousContext(baseURL!, ipA);
      const ctxB = await anonymousContext(baseURL!, ipB);
      const runner = await anonymousContext(baseURL!);
      try {
        await test.step('Exhaust the sign-in budget for client A', async () => {
          const { throttled } = await exhaustLoginBudget(ctxA);
          expect(throttled, `no 429 within ${LOGIN_ATTEMPT_CAP} attempts`).not.toBeNull();
        });

        await test.step('Client B still gets a normal rejection', async () => {
          expect((await postProbeLogin(ctxB)).status()).toBe(401);
        });

        await test.step('The runner without a forwarded address is unaffected', async () => {
          expect((await runner.get('/api/v1/auth/status')).status()).toBe(200);
          expect((await postProbeLogin(runner)).status()).toBe(401);
        });
      } finally {
        await Promise.all([ctxA.dispose(), ctxB.dispose(), runner.dispose()]);
      }
    });

    test('keeps session reads available while sign-in is throttled', async ({ baseURL }) => {
      const ipA = isolatedClientIp();
      const anonymous = await anonymousContext(baseURL!, ipA);
      const admin = await adminContext(baseURL!, ipA);
      try {
        await test.step('Exhaust the sign-in budget for client A', async () => {
          const { throttled } = await exhaustLoginBudget(anonymous);
          expect(throttled, `no 429 within ${LOGIN_ATTEMPT_CAP} attempts`).not.toBeNull();
        });

        await test.step('An authenticated session from client A can still read its state', async () => {
          expect((await admin.get('/api/v1/auth/me')).status()).toBe(200);
          expect((await admin.get('/api/v1/auth/status')).status()).toBe(200);
        });
      } finally {
        await Promise.all([anonymous.dispose(), admin.dispose()]);
      }
    });
  });

  test.describe('Invite validation throttle (API)', () => {
    test('throttles a client that floods the invite validation endpoint', async ({ baseURL }) => {
      const status = await requireIsolatableStack(baseURL!);
      // Twice the session budget: the flood must outlast it even with refill during the run.
      const attemptCap = status.session.requests * 2;
      const ipA = isolatedClientIp();
      const ctx = await anonymousContext(baseURL!, ipA);
      const signIn = await anonymousContext(baseURL!, ipA);
      try {
        const { statuses, throttled } = await test.step('Flood the invite validation endpoint', () =>
          floodUntilThrottled(() => getProbeInviteValidation(ctx), attemptCap)
        );

        await test.step('Every answer before the throttle is a normal not-found', async () => {
          expect(throttled, `no 429 within ${attemptCap} requests`).not.toBeNull();
          expect(statuses.filter((status) => status !== 429).every((status) => status === 404)).toBe(true);
        });

        await test.step('The throttled response carries Retry-After and a generic body', async () => {
          const retryAfter = throttled!.headers()['retry-after'];
          expect(retryAfter).toMatch(/^\d+$/);
          expect(Number(retryAfter)).toBeGreaterThanOrEqual(1);
          expect(JSON.parse(await throttled!.text())).toEqual({ error: GENERIC_THROTTLE_ERROR });
        });

        await test.step('The sign-in budget of the same client is separate and still answers normally', async () => {
          expect((await postProbeLogin(signIn)).status()).toBe(401);
        });
      } finally {
        await Promise.all([ctx.dispose(), signIn.dispose()]);
      }
    });
  });

  test.describe('Login page notice', () => {
    test.use({ storageState: { cookies: [], origins: [] } });

    test('login page explains the wait and points administrators to the docs', async ({ page }) => {
      await test.step('Stub a throttled sign-in response', async () => {
        await page.route(`**${LOGIN_PATH}`, (route) =>
          route.fulfill({
            status: 429,
            headers: { 'Retry-After': '42' },
            contentType: 'application/json',
            body: JSON.stringify({ error: GENERIC_THROTTLE_ERROR }),
          })
        );
      });

      await test.step('Submit the login form', async () => {
        await page.goto('/login');
        await page.getByRole('textbox', { name: /email/i }).fill('someone@test.local');
        await page.getByLabel('Password', { exact: true }).fill('not-a-real-password');
        await page.getByRole('button', { name: /sign in/i }).click();
      });

      await test.step('The notice shows the wait and a docs link for administrators', async () => {
        const notice = page.getByTestId('login-rate-limit-notice');
        await expect(notice).toHaveRole('alert');
        await expect(notice).toContainText(/wait 42 seconds/i);
        await expect(notice).toContainText(/are you the administrator\?/i);

        const docsLink = notice.getByRole('link', { name: /how login protection works behind a proxy/i });
        await expect(docsLink).toHaveAttribute('href', /\/configuration\/trusted-proxies/);
        await expect(docsLink).toHaveAttribute('target', '_blank');
        await expect(docsLink).toHaveAttribute('rel', /noopener/);

        await expect(notice).toMatchAriaSnapshot(`
          - alert:
            - link /How login protection works behind a proxy/
        `);
      });
    });
  });

  test.describe('Admin login-protection card', () => {
    const loginProtectionCard = (page: import('@playwright/test').Page) =>
      page.getByRole('region', { name: /login protection/i });

    test('admin card suggests trusting a private proxy that sends forwarded headers', async ({ page }) => {
      await test.step('Stub a recent forwarded-header observation from a private peer', async () => {
        const body = loginProtectionStub({
          local: {
            count: 3,
            last_seen: new Date().toISOString(),
            last_peer: '172.18.0.5',
            last_peer_scope: 'private',
          },
        });
        await page.route(`**${LOGIN_PROTECTION_PATH}`, (route) =>
          route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify(body) })
        );
      });

      await test.step('Open the Security page', async () => {
        await page.goto('/security');
      });

      await test.step('The card suggests trusting the proxy address', async () => {
        const card = loginProtectionCard(page);
        await expect(card).toContainText('172.18.0.5');
        await expect(card).toContainText('172.18.0.5/32');
        await expect(card).toContainText('CHARON_TRUSTED_PROXIES');
        await expect(card.getByRole('link', { name: /docs|documentation|learn more/i })).toHaveAttribute(
          'href',
          /^https?:\/\/wikid82\.github\.io\/Charon\/docs(?:\/|$)/
        );
      });
    });

    test('admin card never suggests trusting a public peer', async ({ page }) => {
      await test.step('Stub a recent forwarded-header observation from a public peer', async () => {
        const body = loginProtectionStub({
          public: {
            count: 2,
            last_seen: new Date().toISOString(),
            last_peer: '203.0.113.9',
            last_peer_scope: 'public',
          },
        });
        await page.route(`**${LOGIN_PROTECTION_PATH}`, (route) =>
          route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify(body) })
        );
      });

      await test.step('Open the Security page', async () => {
        await page.goto('/security');
      });

      await test.step('The card shows an informational note without a trust suggestion', async () => {
        const card = loginProtectionCard(page);
        await expect(card).toContainText('203.0.113.9');
        await expect(card).toContainText(/no action is needed/i);
        await expect(card).not.toContainText('CHARON_TRUSTED_PROXIES');
        await expect(card).not.toContainText('/32');
      });
    });
  });
});
