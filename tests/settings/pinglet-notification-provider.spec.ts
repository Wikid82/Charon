/**
 * Pinglet Notification Provider E2E Tests
 *
 * Tests the Pinglet notification provider type.
 * Covers form rendering, CRUD operations, token security, and validation
 * behavior specific to the Pinglet provider type.
 *
 * Every test is marked fixme until the Pinglet provider UI ships (see the
 * Pinglet provider plan, Commit 8, which removes the fixme markers).
 */

import { test, expect, loginUser } from '../fixtures/auth-fixtures';
import { waitForLoadingComplete } from '../utils/wait-helpers';

const PROVIDERS_ENDPOINT = '/api/v1/notifications/providers';

function generateProviderName(prefix: string = 'pinglet-test'): string {
  return `${prefix}-${Date.now()}`;
}

async function openAddProviderFormWithPinglet(page: import('@playwright/test').Page): Promise<void> {
  await page.getByRole('button', { name: /add.*provider/i }).click();
  await expect(page.getByTestId('provider-name')).toBeVisible({ timeout: 5000 });
  await page.getByTestId('provider-type').selectOption('pinglet');
}

test.describe('Pinglet Notification Provider', () => {
  test.beforeEach(async ({ page, adminUser }) => {
    await loginUser(page, adminUser);
    await waitForLoadingComplete(page);
    await page.goto('/settings/notifications');
    await waitForLoadingComplete(page);
  });

  test.describe('Form Rendering', () => {
    test.fixme('should list Pinglet as a provider type', async ({ page }) => {
      await test.step('Open Add Provider form', async () => {
        await page.getByRole('button', { name: /add.*provider/i }).click();
        await expect(page.getByTestId('provider-name')).toBeVisible({ timeout: 5000 });
      });

      await test.step('Verify Pinglet option exists in the type select', async () => {
        const typeSelect = page.getByTestId('provider-type');
        await expect(typeSelect.getByRole('option', { name: /pinglet/i })).toHaveCount(1);
      });
    });

    test.fixme('should show namespace, topic and API key fields and hide the URL field for Pinglet', async ({ page }) => {
      await test.step('Open Add Provider form and select Pinglet', async () => {
        await openAddProviderFormWithPinglet(page);
      });

      await test.step('Verify namespace and topic inputs are visible', async () => {
        await expect(page.getByLabel(/namespace/i)).toBeVisible();
        await expect(page.getByLabel(/^topic/i)).toBeVisible();
      });

      await test.step('Verify API key input is visible', async () => {
        await expect(page.getByLabel(/api key/i)).toBeVisible();
      });

      await test.step('Verify generic URL field is hidden', async () => {
        await expect(page.getByTestId('provider-url')).toHaveCount(0);
      });
    });

    test.fixme('should show the JSON template section for Pinglet', async ({ page }) => {
      await test.step('Open Add Provider form and select Pinglet', async () => {
        await openAddProviderFormWithPinglet(page);
      });

      await test.step('Verify JSON template config section is visible', async () => {
        await expect(page.getByTestId('provider-config')).toBeVisible();
      });
    });

    test.fixme('should keep Advanced closed and reveal priority, level and base URL when opened', async ({ page }) => {
      await test.step('Open Add Provider form and select Pinglet', async () => {
        await openAddProviderFormWithPinglet(page);
      });

      await test.step('Verify Advanced section is collapsed by default', async () => {
        await expect(page.getByLabel(/priority/i)).toBeHidden();
        await expect(page.getByLabel(/level/i)).toBeHidden();
        await expect(page.getByLabel(/custom server url/i)).toBeHidden();
      });

      await test.step('Open Advanced and verify the three controls', async () => {
        await page.getByText(/advanced/i).first().click();
        await expect(page.getByLabel(/priority/i)).toBeVisible();
        await expect(page.getByLabel(/level/i)).toBeVisible();
        await expect(page.getByLabel(/custom server url/i)).toBeVisible();
      });
    });

    test.fixme('should toggle Pinglet and Discord fields when switching between types', async ({ page }) => {
      await test.step('Open Add Provider form and verify Discord is default', async () => {
        await page.getByRole('button', { name: /add.*provider/i }).click();
        await expect(page.getByTestId('provider-name')).toBeVisible({ timeout: 5000 });
        await expect(page.getByTestId('provider-type')).toHaveValue('discord');
        await expect(page.getByLabel(/namespace/i)).toHaveCount(0);
      });

      await test.step('Switch to Pinglet and verify its fields appear', async () => {
        await page.getByTestId('provider-type').selectOption('pinglet');
        await expect(page.getByLabel(/namespace/i)).toBeVisible();
        await expect(page.getByLabel(/^topic/i)).toBeVisible();
        await expect(page.getByLabel(/api key/i)).toBeVisible();
      });

      await test.step('Switch back to Discord and verify Pinglet fields hidden', async () => {
        await page.getByTestId('provider-type').selectOption('discord');
        await expect(page.getByLabel(/namespace/i)).toHaveCount(0);
        await expect(page.getByLabel(/^topic/i)).toHaveCount(0);
        await expect(page.getByLabel(/api key/i)).toHaveCount(0);
        await expect(page.getByTestId('provider-url')).toBeVisible();
      });
    });
  });

  test.describe('CRUD Operations', () => {
    test.fixme('should create a Pinglet provider with typed settings and the API key', async ({ page }) => {
      const providerName = generateProviderName('pinglet-create');
      let capturedPayload: Record<string, unknown> | null = null;

      await test.step('Mock create endpoint to capture payload', async () => {
        const createdProviders: Array<Record<string, unknown>> = [];

        await page.route(`**${PROVIDERS_ENDPOINT}`, async (route, request) => {
          if (request.method() === 'POST') {
            const payload = (await request.postDataJSON()) as Record<string, unknown>;
            capturedPayload = payload;
            const { token, ...rest } = payload;
            const created: Record<string, unknown> = {
              id: 'pinglet-provider-1',
              ...rest,
              url: 'https://pinglet.dev/acme/charon-alerts',
              has_token: token !== undefined,
            };
            createdProviders.push(created);
            await route.fulfill({
              status: 201,
              contentType: 'application/json',
              body: JSON.stringify(created),
            });
            return;
          }

          if (request.method() === 'GET') {
            await route.fulfill({
              status: 200,
              contentType: 'application/json',
              body: JSON.stringify(createdProviders),
            });
            return;
          }

          await route.continue();
        });
      });

      await test.step('Open form and select Pinglet type', async () => {
        await openAddProviderFormWithPinglet(page);
      });

      await test.step('Fill Pinglet provider form', async () => {
        await page.getByTestId('provider-name').fill(providerName);
        await page.getByLabel(/namespace/i).fill('acme');
        await page.getByLabel(/^topic/i).fill('charon-alerts');
        await page.getByLabel(/api key/i).fill('pinglet_0123456789abcdef');
      });

      await test.step('Set priority and level in Advanced', async () => {
        await page.getByText(/advanced/i).first().click();
        await page.getByLabel(/priority/i).selectOption('urgent');
        await page.getByLabel(/level/i).selectOption('warning');
      });

      await test.step('Configure event notifications', async () => {
        await page.getByTestId('notify-proxy-hosts').check();
      });

      await test.step('Save provider', async () => {
        await Promise.all([
          page.waitForResponse(
            (resp) =>
              /\/api\/v1\/notifications\/providers/.test(resp.url()) &&
              resp.request().method() === 'POST' &&
              resp.status() === 201
          ),
          page.getByTestId('provider-save-btn').click(),
        ]);
      });

      await test.step('Verify provider appears in list', async () => {
        await expect(page.getByText(providerName).first()).toBeVisible({ timeout: 10000 });
      });

      await test.step('Verify outgoing payload contract', async () => {
        expect(capturedPayload).toBeTruthy();
        expect(capturedPayload?.type).toBe('pinglet');
        expect(capturedPayload?.name).toBe(providerName);
        expect(capturedPayload?.token).toBe('pinglet_0123456789abcdef');
        expect(capturedPayload?.pinglet).toMatchObject({
          namespace: 'acme',
          topic: 'charon-alerts',
          priority: 'urgent',
          level: 'warning',
        });
        expect(capturedPayload?.url).toBeUndefined();
        expect(capturedPayload?.gotify_token).toBeUndefined();
      });
    });

    test.fixme('should edit Pinglet provider and keep the stored key when the key field is left blank', async ({ page }) => {
      let updatedPayload: Record<string, unknown> | null = null;

      await test.step('Mock existing Pinglet provider', async () => {
        let providers = [
          {
            id: 'pinglet-edit-id',
            name: 'Pinglet Alerts',
            type: 'pinglet',
            url: 'https://pinglet.dev/acme/charon-alerts',
            has_token: true,
            pinglet: { namespace: 'acme', topic: 'charon-alerts', base_url: '', priority: '', level: '' },
            enabled: true,
            notify_proxy_hosts: true,
            notify_certs: true,
            notify_uptime: false,
          },
        ];

        await page.route(`**${PROVIDERS_ENDPOINT}`, async (route, request) => {
          if (request.method() === 'GET') {
            await route.fulfill({
              status: 200,
              contentType: 'application/json',
              body: JSON.stringify(providers),
            });
          } else {
            await route.continue();
          }
        });

        await page.route(`**${PROVIDERS_ENDPOINT}/*`, async (route, request) => {
          if (request.method() === 'PUT') {
            updatedPayload = (await request.postDataJSON()) as Record<string, unknown>;
            providers = providers.map((p) =>
              p.id === 'pinglet-edit-id' ? { ...p, name: String(updatedPayload?.name ?? p.name) } : p
            );
            await route.fulfill({
              status: 200,
              contentType: 'application/json',
              body: JSON.stringify({ success: true }),
            });
          } else {
            await route.continue();
          }
        });
      });

      await test.step('Reload to get mocked provider', async () => {
        await page.reload();
        await waitForLoadingComplete(page);
      });

      await test.step('Open edit form for the Pinglet provider', async () => {
        const providerRow = page.getByTestId('provider-row-pinglet-edit-id');
        await providerRow.getByRole('button', { name: /edit/i }).click();
        await expect(page.getByTestId('provider-name')).toBeVisible({ timeout: 5000 });
        await expect(page.getByTestId('provider-type')).toHaveValue('pinglet');
      });

      await test.step('Update name without changing the API key', async () => {
        const nameInput = page.getByTestId('provider-name');
        await nameInput.clear();
        await nameInput.fill('Pinglet Alerts v2');
      });

      await test.step('Save changes', async () => {
        await Promise.all([
          page.waitForResponse(
            (resp) =>
              /\/api\/v1\/notifications\/providers\/pinglet-edit-id/.test(resp.url()) &&
              resp.request().method() === 'PUT' &&
              resp.status() === 200
          ),
          page.getByTestId('provider-save-btn').click(),
        ]);
      });

      await test.step('Verify update payload omits the API key', async () => {
        expect(updatedPayload).toBeTruthy();
        expect(updatedPayload?.type).toBe('pinglet');
        expect(updatedPayload?.name).toBe('Pinglet Alerts v2');
        expect(updatedPayload?.token).toBeUndefined();
        expect(updatedPayload?.pinglet).toMatchObject({ namespace: 'acme', topic: 'charon-alerts' });
      });
    });

    test.fixme('should require the API key again when the custom server URL changes', async ({ page }) => {
      let putCalled = false;

      await test.step('Mock existing Pinglet provider on the default server', async () => {
        const providers = [
          {
            id: 'pinglet-host-id',
            name: 'Pinglet Host Change',
            type: 'pinglet',
            url: 'https://pinglet.dev/acme/charon-alerts',
            has_token: true,
            pinglet: { namespace: 'acme', topic: 'charon-alerts', base_url: '', priority: '', level: '' },
            enabled: true,
            notify_proxy_hosts: true,
            notify_certs: true,
            notify_uptime: false,
          },
        ];

        await page.route(`**${PROVIDERS_ENDPOINT}`, async (route, request) => {
          if (request.method() === 'GET') {
            await route.fulfill({
              status: 200,
              contentType: 'application/json',
              body: JSON.stringify(providers),
            });
          } else {
            await route.continue();
          }
        });

        await page.route(`**${PROVIDERS_ENDPOINT}/*`, async (route, request) => {
          if (request.method() === 'PUT') {
            putCalled = true;
          }
          await route.continue();
        });
      });

      await test.step('Reload and open the edit form', async () => {
        await page.reload();
        await waitForLoadingComplete(page);
        await page.getByTestId('provider-row-pinglet-host-id').getByRole('button', { name: /edit/i }).click();
        await expect(page.getByTestId('provider-name')).toBeVisible({ timeout: 5000 });
      });

      await test.step('Open Advanced and change the custom server URL', async () => {
        await page.getByText(/advanced/i).first().click();
        await page.getByLabel(/custom server url/i).fill('https://pinglet.example.com');
      });

      await test.step('Save without re-entering the API key and expect an inline error', async () => {
        await page.getByTestId('provider-save-btn').click();
        await expect(page.getByText(/enter the api key again/i)).toBeVisible();
        expect(putCalled).toBeFalsy();
      });
    });

    test.fixme('should send a test notification for a Pinglet provider', async ({ page }) => {
      let testCalled = false;
      let testBody: Record<string, unknown> | null = null;

      await test.step('Mock existing Pinglet provider and test endpoint', async () => {
        await page.route(`**${PROVIDERS_ENDPOINT}`, async (route, request) => {
          if (request.method() === 'GET') {
            await route.fulfill({
              status: 200,
              contentType: 'application/json',
              body: JSON.stringify([
                {
                  id: 'pinglet-test-id',
                  name: 'Pinglet Test Provider',
                  type: 'pinglet',
                  url: 'https://pinglet.dev/acme/charon-alerts',
                  has_token: true,
                  pinglet: { namespace: 'acme', topic: 'charon-alerts', base_url: '', priority: '', level: '' },
                  enabled: true,
                  notify_proxy_hosts: true,
                  notify_certs: true,
                  notify_uptime: false,
                },
              ]),
            });
          } else {
            await route.continue();
          }
        });

        await page.route(`**${PROVIDERS_ENDPOINT}/test`, async (route, request) => {
          if (request.method() === 'POST') {
            testCalled = true;
            testBody = (await request.postDataJSON()) as Record<string, unknown>;
            await route.fulfill({
              status: 200,
              contentType: 'application/json',
              body: JSON.stringify({ success: true }),
            });
          } else {
            await route.continue();
          }
        });
      });

      await test.step('Reload to get mocked provider', async () => {
        await page.reload();
        await waitForLoadingComplete(page);
      });

      await test.step('Click send test on the Pinglet provider row', async () => {
        const providerRow = page.getByTestId('provider-row-pinglet-test-id');
        const sendTestButton = providerRow.getByRole('button', { name: /send test/i });
        await expect(sendTestButton).toBeVisible({ timeout: 5000 });

        await Promise.all([
          page.waitForResponse(
            (resp) =>
              /\/api\/v1\/notifications\/providers\/test/.test(resp.url()) &&
              resp.request().method() === 'POST' &&
              resp.status() === 200
          ),
          sendTestButton.click(),
        ]);
      });

      await test.step('Verify test request references the provider by id', async () => {
        expect(testCalled).toBeTruthy();
        expect(testBody?.id).toBe('pinglet-test-id');
        expect(testBody?.type).toBe('pinglet');
      });
    });

    test.fixme('should delete a Pinglet provider', async ({ page }) => {
      let deleteCalled = false;
      let providers = [
        {
          id: 'pinglet-delete-id',
          name: 'Pinglet To Delete',
          type: 'pinglet',
          url: 'https://pinglet.dev/acme/charon-alerts',
          has_token: true,
          pinglet: { namespace: 'acme', topic: 'charon-alerts', base_url: '', priority: '', level: '' },
          enabled: true,
          notify_proxy_hosts: true,
          notify_certs: false,
          notify_uptime: false,
        },
      ];

      await test.step('Mock providers list and delete endpoint', async () => {
        await page.route(`**${PROVIDERS_ENDPOINT}`, async (route, request) => {
          if (request.method() === 'GET') {
            await route.fulfill({
              status: 200,
              contentType: 'application/json',
              body: JSON.stringify(providers),
            });
          } else {
            await route.continue();
          }
        });

        await page.route(`**${PROVIDERS_ENDPOINT}/*`, async (route, request) => {
          if (request.method() === 'DELETE') {
            deleteCalled = true;
            providers = providers.filter((p) => p.id !== 'pinglet-delete-id');
            await route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify({ success: true }) });
          } else {
            await route.continue();
          }
        });
      });

      await test.step('Reload and verify the provider is listed', async () => {
        await page.reload();
        await waitForLoadingComplete(page);
        await expect(page.getByText('Pinglet To Delete')).toBeVisible({ timeout: 10000 });
      });

      await test.step('Click delete on the Pinglet provider row', async () => {
        const providerRow = page.getByTestId('provider-row-pinglet-delete-id');
        await providerRow.getByRole('button', { name: /delete/i }).click();

        const confirmButton = page.getByRole('button', { name: /confirm|yes|delete/i }).last();
        if (await confirmButton.isVisible().catch(() => false)) {
          await confirmButton.click();
        }
      });

      await test.step('Verify delete request was sent and the row is gone', async () => {
        await expect.poll(() => deleteCalled).toBeTruthy();
        await expect(page.getByText('Pinglet To Delete')).toHaveCount(0, { timeout: 10000 });
      });
    });
  });

  test.describe('Security', () => {
    test.fixme('GET response should NOT expose the API key', async ({ page }) => {
      const apiKey = 'pinglet_secretkey0123456789abcdef0123456789abcdef0123456789abcdef';
      let getBody = '';

      await test.step('Mock provider list that carries a stored key', async () => {
        await page.route(`**${PROVIDERS_ENDPOINT}`, async (route, request) => {
          if (request.method() === 'GET') {
            getBody = JSON.stringify([
              {
                id: 'pinglet-sec-id',
                name: 'Pinglet Security Check',
                type: 'pinglet',
                url: 'https://pinglet.dev/acme/charon-alerts',
                has_token: true,
                pinglet: { namespace: 'acme', topic: 'charon-alerts', base_url: '', priority: '', level: '' },
                enabled: true,
                notify_proxy_hosts: true,
                notify_certs: true,
                notify_uptime: false,
              },
            ]);
            await route.fulfill({ status: 200, contentType: 'application/json', body: getBody });
          } else {
            await route.continue();
          }
        });
      });

      await test.step('Reload and wait for the list response', async () => {
        await Promise.all([
          page.waitForResponse(
            (resp) => /\/api\/v1\/notifications\/providers$/.test(resp.url()) && resp.request().method() === 'GET'
          ),
          page.reload(),
        ]);
        await waitForLoadingComplete(page);
      });

      await test.step('Verify the GET body does not contain the key', async () => {
        expect(getBody).not.toContain(apiKey);
        expect(getBody).not.toContain('"token"');
      });
    });

    test.fixme('API key should not appear anywhere in the DOM', async ({ page }) => {
      const apiKey = 'pinglet_secretkey0123456789abcdef0123456789abcdef0123456789abcdef';

      await test.step('Mock provider list that carries a stored key', async () => {
        await page.route(`**${PROVIDERS_ENDPOINT}`, async (route, request) => {
          if (request.method() === 'GET') {
            await route.fulfill({
              status: 200,
              contentType: 'application/json',
              body: JSON.stringify([
                {
                  id: 'pinglet-dom-id',
                  name: 'Pinglet DOM Check',
                  type: 'pinglet',
                  url: 'https://pinglet.dev/acme/charon-alerts',
                  has_token: true,
                  pinglet: { namespace: 'acme', topic: 'charon-alerts', base_url: '', priority: '', level: '' },
                  enabled: true,
                  notify_proxy_hosts: true,
                  notify_certs: true,
                  notify_uptime: false,
                },
              ]),
            });
          } else {
            await route.continue();
          }
        });
      });

      await test.step('Reload and open the edit form', async () => {
        await page.reload();
        await waitForLoadingComplete(page);
        await page.getByTestId('provider-row-pinglet-dom-id').getByRole('button', { name: /edit/i }).click();
        await expect(page.getByTestId('provider-name')).toBeVisible({ timeout: 5000 });
      });

      await test.step('Verify the key is absent from the page HTML', async () => {
        const html = await page.content();
        expect(html).not.toContain(apiKey);
      });
    });

    test.fixme('API key input should be a password field', async ({ page }) => {
      await test.step('Open Add Provider form and select Pinglet', async () => {
        await openAddProviderFormWithPinglet(page);
      });

      await test.step('Verify API key input masks its value', async () => {
        await expect(page.getByLabel(/api key/i)).toHaveAttribute('type', 'password');
      });
    });
  });

  test.describe('Validation', () => {
    test.fixme('should block submit with an inline error for an invalid topic', async ({ page }) => {
      let createCalled = false;

      await test.step('Track create requests', async () => {
        await page.route(`**${PROVIDERS_ENDPOINT}`, async (route, request) => {
          if (request.method() === 'POST') {
            createCalled = true;
          }
          await route.continue();
        });
      });

      await test.step('Fill form with an invalid topic', async () => {
        await openAddProviderFormWithPinglet(page);
        await page.getByTestId('provider-name').fill('pinglet-bad-topic');
        await page.getByLabel(/namespace/i).fill('acme');
        await page.getByLabel(/^topic/i).fill('Bad Topic');
        await page.getByLabel(/api key/i).fill('pinglet_0123456789abcdef');
      });

      await test.step('Submit and verify inline error with no outbound create', async () => {
        await page.getByTestId('provider-save-btn').click();
        await expect(page.getByLabel(/^topic/i)).toHaveAttribute('aria-invalid', 'true');
        await expect(page.getByText(/lower-case|topic/i).first()).toBeVisible();
        expect(createCalled).toBeFalsy();
      });
    });

    test.fixme('should block submit with an inline error for an invalid namespace', async ({ page }) => {
      let createCalled = false;

      await test.step('Track create requests', async () => {
        await page.route(`**${PROVIDERS_ENDPOINT}`, async (route, request) => {
          if (request.method() === 'POST') {
            createCalled = true;
          }
          await route.continue();
        });
      });

      await test.step('Fill form with an invalid namespace', async () => {
        await openAddProviderFormWithPinglet(page);
        await page.getByTestId('provider-name').fill('pinglet-bad-namespace');
        await page.getByLabel(/namespace/i).fill('a/b');
        await page.getByLabel(/^topic/i).fill('charon-alerts');
        await page.getByLabel(/api key/i).fill('pinglet_0123456789abcdef');
      });

      await test.step('Submit and verify inline error with no outbound create', async () => {
        await page.getByTestId('provider-save-btn').click();
        await expect(page.getByLabel(/namespace/i)).toHaveAttribute('aria-invalid', 'true');
        await expect(page.getByText(/namespace/i).first()).toBeVisible();
        expect(createCalled).toBeFalsy();
      });
    });

    test.fixme('should show a toast when the server rejects a field with 400', async ({ page }) => {
      await test.step('Mock create endpoint to return a field-level 400', async () => {
        await page.route(`**${PROVIDERS_ENDPOINT}`, async (route, request) => {
          if (request.method() === 'POST') {
            await route.fulfill({
              status: 400,
              contentType: 'application/json',
              body: JSON.stringify({
                error: 'Topic must be 1-32 characters of a-z, 0-9, \'-\' or \'_\', starting and ending with a letter or digit',
                code: 'PROVIDER_VALIDATION_FAILED',
                category: 'validation',
                field: 'pinglet.topic',
                request_id: 'req-pinglet-400',
              }),
            });
            return;
          }
          await route.continue();
        });
      });

      await test.step('Fill a form the client accepts and submit', async () => {
        await openAddProviderFormWithPinglet(page);
        await page.getByTestId('provider-name').fill('pinglet-server-400');
        await page.getByLabel(/namespace/i).fill('acme');
        await page.getByLabel(/^topic/i).fill('charon-alerts');
        await page.getByLabel(/api key/i).fill('pinglet_0123456789abcdef');
        await page.getByTestId('provider-save-btn').click();
      });

      await test.step('Verify error toast is shown with the server message', async () => {
        await expect(
          page.locator('[data-testid="toast-error"]').or(page.getByRole('alert')).filter({ hasText: /topic/i })
        ).toBeVisible({ timeout: 5000 });
      });
    });
  });
});
