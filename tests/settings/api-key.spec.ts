/**
 * Profile API Key E2E Tests (GitHub #2068)
 *
 * Specifies the profile API key as a real header credential:
 * - generating a key shows the full value exactly once in the UI;
 * - the key authenticates `Authorization: Bearer` requests;
 * - regenerating or revoking the key invalidates it immediately;
 * - the key is refused on session-only routes (change-password) with 403 session_required.
 *
 * Every scenario is `test.fixme` until the implementation lands (commits 2-4 of #2068);
 * the final commit removes the fixme markers.
 */

import { request as playwrightRequest, type APIRequestContext } from '@playwright/test';
import {
  test,
  expect,
  createUserApiContext,
  loginUser,
  TEST_PASSWORD,
  type TestUser,
} from '../fixtures/auth-fixtures';
import { waitForLoadingComplete } from '../utils/wait-helpers';

const API_KEY_FORMAT = /^charon_[A-Za-z0-9_-]{43}$/;
const PROFILE_PATH = '/api/v1/user/profile';
const PROFILE_API_KEY_PATH = '/api/v1/user/api-key';
const PROXY_HOSTS_PATH = '/api/v1/proxy-hosts';
const CHANGE_PASSWORD_PATH = '/api/v1/auth/change-password';
const SESSION_REQUIRED_MESSAGE = 'This action requires signing in with a password';

interface ApiKeyResponse {
  api_key: string;
  api_key_prefix: string;
  api_key_created_at: string;
}

/** Runs `fn` with a session-authenticated API context (password login, no admin storage state). */
async function withSessionApi<T>(
  baseURL: string | undefined,
  user: TestUser,
  fn: (api: APIRequestContext) => Promise<T>
): Promise<T> {
  const api = await createUserApiContext(baseURL, user);
  try {
    return await fn(api);
  } finally {
    await api.dispose();
  }
}

/** Issues (or replaces) the user's key through a session credential. */
async function generateApiKey(baseURL: string | undefined, user: TestUser): Promise<ApiKeyResponse> {
  return withSessionApi(baseURL, user, async (api) => {
    const response = await api.post(PROFILE_API_KEY_PATH);
    expect(response.status()).toBe(200);
    return (await response.json()) as ApiKeyResponse;
  });
}

/**
 * Sends a request that carries only the API key under test. The storage state is
 * explicitly empty so no admin cookie or token rides along and masks the key's result.
 */
async function withKeyOnlyApi<T>(
  baseURL: string | undefined,
  apiKey: string,
  fn: (api: APIRequestContext) => Promise<T>
): Promise<T> {
  const api = await playwrightRequest.newContext({
    baseURL,
    storageState: { cookies: [], origins: [] },
    extraHTTPHeaders: {
      Accept: 'application/json',
      Authorization: `Bearer ${apiKey}`,
    },
  });
  try {
    return await fn(api);
  } finally {
    await api.dispose();
  }
}

test.describe('Profile API Key - UI', () => {
  test.fixme('generate shows the full key once and never shows it again', async ({ page, adminUser }) => {
    await loginUser(page, adminUser);
    await page.goto('/settings/users');
    await waitForLoadingComplete(page);

    await test.step('Open My Profile from the My Profile card', async () => {
      await page.getByRole('button', { name: 'Edit User' }).first().click();
      await expect(page.getByRole('dialog')).toBeVisible();
    });

    const profileDialog = page.getByRole('dialog');
    let revealedKey = '';

    await test.step('Generate a key and confirm the action', async () => {
      await profileDialog.getByRole('button', { name: /^(Generate|Regenerate) API Key$/ }).click();

      const confirmDialog = page.getByRole('alertdialog');
      await expect(confirmDialog).toBeVisible();

      const [response] = await Promise.all([
        page.waitForResponse(
          (resp) =>
            new URL(resp.url()).pathname === PROFILE_API_KEY_PATH && resp.request().method() === 'POST'
        ),
        confirmDialog.getByRole('button', { name: /^(Generate|Regenerate|Confirm)$/ }).click(),
      ]);

      expect(response.status()).toBe(200);
      expect(response.headers()['cache-control']).toBe('no-store');
      const body = (await response.json()) as ApiKeyResponse;
      expect(body.api_key).toMatch(API_KEY_FORMAT);
      revealedKey = body.api_key;
    });

    await test.step('Reveal dialog shows the full key once with a copy action', async () => {
      const revealDialog = page.getByRole('dialog', { name: /api key/i });
      await expect(revealDialog.getByText(revealedKey, { exact: true })).toBeVisible();
      await expect(
        revealDialog.getByText('Copy this key now. It will not be shown again.')
      ).toBeVisible();
      await expect(revealDialog.getByRole('button', { name: /copy/i })).toBeVisible();

      await revealDialog.getByRole('button', { name: /close|done/i }).click();
      await expect(page.getByText(revealedKey, { exact: true })).toHaveCount(0);
    });

    await test.step('Profile reports the key metadata but never the key value', async () => {
      const response = await page.request.get(PROFILE_PATH);
      expect(response.status()).toBe(200);
      const profile = (await response.json()) as Record<string, unknown>;
      expect(profile).not.toHaveProperty('api_key');
      expect(profile).toMatchObject({
        has_api_key: true,
        api_key_prefix: revealedKey.slice(0, 12),
      });
    });
  });
});

test.describe('Profile API Key - Bearer credential', () => {
  test.fixme('API key authenticates a Bearer request to GET /api/v1/proxy-hosts', async ({ baseURL, adminUser }) => {
    const issued = await test.step('Generate a key with a password session', async () =>
      generateApiKey(baseURL, adminUser)
    );

    await test.step('Bearer request without any session cookie succeeds', async () => {
      await withKeyOnlyApi(baseURL, issued.api_key, async (api) => {
        const response = await api.get(PROXY_HOSTS_PATH);
        expect(response.status()).toBe(200);
      });
    });

    await test.step('Profile reports the API key as the auth method', async () => {
      await withKeyOnlyApi(baseURL, issued.api_key, async (api) => {
        const response = await api.get(PROFILE_PATH);
        expect(response.status()).toBe(200);
        expect(await response.json()).toMatchObject({ auth_method: 'api_key', has_api_key: true });
      });
    });
  });

  test.fixme('regenerating the key invalidates the previous key immediately', async ({ baseURL, adminUser }) => {
    const original = await test.step('Generate the original key', async () =>
      generateApiKey(baseURL, adminUser)
    );

    const replacement = await test.step('Regenerate the key', async () =>
      generateApiKey(baseURL, adminUser)
    );
    expect(replacement.api_key).not.toBe(original.api_key);

    await test.step('Previous key is refused with 401', async () => {
      await withKeyOnlyApi(baseURL, original.api_key, async (api) => {
        const response = await api.get(PROXY_HOSTS_PATH);
        expect(response.status()).toBe(401);
      });
    });

    await test.step('Replacement key is accepted', async () => {
      await withKeyOnlyApi(baseURL, replacement.api_key, async (api) => {
        const response = await api.get(PROXY_HOSTS_PATH);
        expect(response.status()).toBe(200);
      });
    });
  });

  test.fixme('revoking the key invalidates it and revoke is idempotent', async ({ baseURL, adminUser }) => {
    const issued = await test.step('Generate a key', async () => generateApiKey(baseURL, adminUser));

    await test.step('Revoke the key from a password session', async () => {
      await withSessionApi(baseURL, adminUser, async (api) => {
        const first = await api.delete(PROFILE_API_KEY_PATH);
        expect(first.status()).toBe(200);
        expect(await first.json()).toMatchObject({ has_api_key: false });

        // Revoking again is a no-op that still succeeds.
        const second = await api.delete(PROFILE_API_KEY_PATH);
        expect(second.status()).toBe(200);
        expect(await second.json()).toMatchObject({ has_api_key: false });
      });
    });

    await test.step('Revoked key is refused with 401', async () => {
      await withKeyOnlyApi(baseURL, issued.api_key, async (api) => {
        const response = await api.get(PROXY_HOSTS_PATH);
        expect(response.status()).toBe(401);
      });
    });
  });

  test.fixme('API key is refused on change-password with 403 session_required', async ({ baseURL, adminUser }) => {
    const issued = await test.step('Generate a key', async () => generateApiKey(baseURL, adminUser));

    await test.step('Change-password with the key is refused as session-only', async () => {
      await withKeyOnlyApi(baseURL, issued.api_key, async (api) => {
        const response = await api.post(CHANGE_PASSWORD_PATH, {
          data: {
            old_password: TEST_PASSWORD,
            new_password: 'KeyRefused1!Pass',
          },
        });
        expect(response.status()).toBe(403);
        expect(await response.json()).toEqual({
          error: SESSION_REQUIRED_MESSAGE,
          error_code: 'session_required',
        });
      });
    });

    await test.step('Key remains valid for ordinary routes after the refusal', async () => {
      await withKeyOnlyApi(baseURL, issued.api_key, async (api) => {
        const response = await api.get(PROXY_HOSTS_PATH);
        expect(response.status()).toBe(200);
      });
    });
  });
});
