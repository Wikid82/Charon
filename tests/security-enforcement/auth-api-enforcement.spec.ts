import { test, expect, request as playwrightRequest, type APIRequestContext } from '@playwright/test';
import { STORAGE_STATE } from '../constants';

const BASE_URL = process.env.PLAYWRIGHT_BASE_URL || 'http://localhost:8080';
const CURRENT_USER_PATH = '/api/v1/auth/me';

test.describe('Security Enforcement API', () => {
  let unauthContext: APIRequestContext;

  test.beforeAll(async () => {
    unauthContext = await playwrightRequest.newContext({
      baseURL: BASE_URL,
      storageState: { cookies: [], origins: [] },
      extraHTTPHeaders: {},
    });
  });

  test.afterAll(async () => {
    await unauthContext?.dispose();
  });

  /** The session token of the shared admin setup session (the `auth_token` cookie). */
  async function readAdminSessionToken(): Promise<string> {
    const adminContext = await playwrightRequest.newContext({ baseURL: BASE_URL, storageState: STORAGE_STATE });
    try {
      const state = await adminContext.storageState();
      const sessionCookie = state.cookies.find((cookie) => cookie.name === 'auth_token');
      expect(sessionCookie?.value, 'shared admin setup session has an auth_token cookie').toBeTruthy();
      return sessionCookie!.value;
    } finally {
      await adminContext.dispose();
    }
  }

  test.fixme('session token in the query string alone is not accepted', async () => {
    const sessionToken = await test.step('Read the shared admin session token', readAdminSessionToken);

    await test.step('A request that carries the token only in the query string is refused', async () => {
      const response = await unauthContext.get(CURRENT_USER_PATH, { params: { token: sessionToken } });
      expect(response.status()).toBe(401);
    });

    await test.step('The same token in the Authorization header is accepted', async () => {
      const response = await unauthContext.get(CURRENT_USER_PATH, {
        headers: { Authorization: `Bearer ${sessionToken}` },
      });
      expect(response.status()).toBe(200);
    });
  });

  test('should reject request with missing bearer token (401)', async () => {
    const response = await unauthContext.get('/api/v1/proxy-hosts');
    expect(response.status()).toBe(401);

    const data = await response.json();
    expect(data).toHaveProperty('error');
  });

  test('should reject request with invalid bearer token (401)', async () => {
    const response = await unauthContext.get('/api/v1/proxy-hosts', {
      headers: { Authorization: 'Bearer invalid.token.here' },
    });
    expect(response.status()).toBe(401);
  });

  test('health endpoint stays public', async () => {
    const response = await unauthContext.get('/api/v1/health');
    expect(response.status()).toBe(200);
  });
});
