/**
 * Pinglet Notification Provider E2E Tests
 *
 * Tests the Pinglet notification provider type.
 * Covers form rendering, CRUD operations, token security, and validation
 * behavior specific to the Pinglet provider type.
 *
 * Selectors and assertions follow the shipped UI in PingletProviderFields.tsx and
 * Notifications.tsx. Server responses in mocks mirror notification_provider_handler.go.
 */

import type { Page } from '@playwright/test';

import { test, expect, loginUser } from '../fixtures/auth-fixtures';
import { waitForLoadingComplete } from '../utils/wait-helpers';

const PROVIDERS_ENDPOINT = '/api/v1/notifications/providers';
const VALID_API_KEY = 'pinglet_0123456789abcdef';
const STORED_API_KEY = 'pinglet_secretkey0123456789abcdef0123456789abcdef0123456789abcdef';

type ProviderRecord = Record<string, unknown>;

function generateProviderName(prefix: string = 'pinglet-test'): string {
  return `${prefix}-${Date.now()}`;
}

/** A Pinglet provider as the admin list returns it: no token, has_token, the typed pinglet object and the derived url. */
function pingletProvider(id: string, name: string, overrides: ProviderRecord = {}): ProviderRecord {
  return {
    id,
    name,
    type: 'pinglet',
    url: 'https://pinglet.dev/acme/charon-alerts',
    has_token: true,
    pinglet: { namespace: 'acme', topic: 'charon-alerts', base_url: '', priority: '', level: '' },
    enabled: true,
    notify_proxy_hosts: true,
    notify_remote_servers: false,
    notify_domains: false,
    notify_certs: true,
    notify_uptime: false,
    notify_security_waf_blocks: false,
    notify_security_acl_denies: false,
    notify_security_rate_limit_hits: false,
    notify_security_crowdsec_decisions: false,
    ...overrides,
  };
}

/** Creates a Pinglet provider through the real API and returns its id. Used where the stored key must be real. */
async function createPingletProviderViaApi(page: Page, token: string, name: string, apiKey: string): Promise<string> {
  const response = await page.request.post(PROVIDERS_ENDPOINT, {
    headers: { Authorization: `Bearer ${token}` },
    data: {
      name,
      type: 'pinglet',
      token: apiKey,
      enabled: true,
      notify_proxy_hosts: true,
      notify_remote_servers: false,
      notify_domains: false,
      notify_certs: true,
      notify_uptime: false,
      notify_security_waf_blocks: false,
      notify_security_acl_denies: false,
      notify_security_rate_limit_hits: false,
      notify_security_crowdsec_decisions: false,
      pinglet: { namespace: 'acme', topic: 'charon-alerts', base_url: '', priority: '', level: '' },
    },
  });
  expect(response.status()).toBe(201);
  const created = (await response.json()) as { id: string };
  return String(created.id);
}

/** Opens Add Provider and selects the Pinglet type. The Pinglet fields container holds every Pinglet control. */
async function openAddProviderFormWithPinglet(page: Page): Promise<void> {
  await page.getByRole('button', { name: /add.*provider/i }).click();
  await expect(page.getByTestId('provider-name')).toBeVisible({ timeout: 5000 });
  await page.getByTestId('provider-type').selectOption('pinglet');
  await expect(page.getByTestId('provider-pinglet-fields')).toBeVisible();
}

/** Expands the closed Advanced disclosure inside the Pinglet fields. */
async function openAdvanced(page: Page): Promise<void> {
  await page.getByTestId('provider-pinglet-advanced').getByText('Advanced', { exact: true }).click();
}

test.describe('Pinglet Notification Provider', () => {
  test.beforeEach(async ({ page, adminUser }) => {
    await loginUser(page, adminUser);
    await waitForLoadingComplete(page);
    await page.goto('/settings/notifications');
    await waitForLoadingComplete(page);
  });

  test.describe('Form Rendering', () => {
    test('should list Pinglet as a provider type', async ({ page }) => {
      await test.step('Open Add Provider form', async () => {
        await page.getByRole('button', { name: /add.*provider/i }).click();
        await expect(page.getByTestId('provider-name')).toBeVisible({ timeout: 5000 });
      });

      await test.step('Verify Pinglet option exists in the type select', async () => {
        const typeSelect = page.getByTestId('provider-type');
        await expect(typeSelect.getByRole('option', { name: 'Pinglet', exact: true })).toHaveCount(1);
      });
    });

    test('should show namespace, topic and API key fields and hide the URL field for Pinglet', async ({ page }) => {
      const fields = page.getByTestId('provider-pinglet-fields');

      await test.step('Open Add Provider form and select Pinglet', async () => {
        await openAddProviderFormWithPinglet(page);
      });

      await test.step('Verify namespace and topic inputs are visible', async () => {
        await expect(fields.getByLabel(/^namespace/i)).toBeVisible();
        await expect(fields.getByLabel(/^topic/i)).toBeVisible();
      });

      await test.step('Verify API key input is visible', async () => {
        await expect(fields.getByLabel(/^api key/i)).toBeVisible();
      });

      await test.step('Verify generic URL field is hidden', async () => {
        await expect(page.getByTestId('provider-url')).toHaveCount(0);
      });
    });

    test('should show the JSON template section for Pinglet', async ({ page }) => {
      await test.step('Open Add Provider form and select Pinglet', async () => {
        await openAddProviderFormWithPinglet(page);
      });

      await test.step('Verify JSON template config section and Pinglet template help are visible', async () => {
        await expect(page.getByTestId('provider-config')).toBeVisible();
        await expect(page.getByTestId('provider-pinglet-template-help')).toBeVisible();
      });
    });

    test('should keep Advanced closed and reveal priority, level and base URL when opened', async ({ page }) => {
      const fields = page.getByTestId('provider-pinglet-fields');
      const advanced = page.getByTestId('provider-pinglet-advanced');

      await test.step('Open Add Provider form and select Pinglet', async () => {
        await openAddProviderFormWithPinglet(page);
      });

      await test.step('Verify Advanced section is collapsed by default', async () => {
        await expect(advanced).toHaveJSProperty('open', false);
        await expect(fields.getByLabel(/^priority/i)).toBeHidden();
        await expect(fields.getByLabel(/^level/i)).toBeHidden();
        await expect(fields.getByLabel(/^custom server url/i)).toBeHidden();
      });

      await test.step('Open Advanced and verify the three controls', async () => {
        await openAdvanced(page);
        await expect(advanced).toHaveJSProperty('open', true);
        await expect(fields.getByLabel(/^priority/i)).toBeVisible();
        await expect(fields.getByLabel(/^level/i)).toBeVisible();
        await expect(fields.getByLabel(/^custom server url/i)).toBeVisible();
      });
    });

    test('should toggle Pinglet and Discord fields when switching between types', async ({ page }) => {
      await test.step('Open Add Provider form and verify Discord is default', async () => {
        await page.getByRole('button', { name: /add.*provider/i }).click();
        await expect(page.getByTestId('provider-name')).toBeVisible({ timeout: 5000 });
        await expect(page.getByTestId('provider-type')).toHaveValue('discord');
        await expect(page.getByTestId('provider-pinglet-fields')).toHaveCount(0);
      });

      await test.step('Switch to Pinglet and verify its fields appear', async () => {
        await page.getByTestId('provider-type').selectOption('pinglet');
        await expect(page.getByTestId('provider-pinglet-fields')).toBeVisible();
        await expect(page.getByTestId('provider-pinglet-fields').getByLabel(/^api key/i)).toBeVisible();
      });

      await test.step('Switch back to Discord and verify Pinglet fields hidden', async () => {
        await page.getByTestId('provider-type').selectOption('discord');
        await expect(page.getByTestId('provider-pinglet-fields')).toHaveCount(0);
        await expect(page.getByTestId('provider-url')).toBeVisible();
      });
    });
  });

  test.describe('CRUD Operations', () => {
    test('should create a Pinglet provider with typed settings and the API key', async ({ page }) => {
      const providerName = generateProviderName('pinglet-create');
      const captured: { payload: ProviderRecord | null } = { payload: null };

      await test.step('Mock create endpoint to capture payload', async () => {
        const createdProviders: ProviderRecord[] = [];

        await page.route(`**${PROVIDERS_ENDPOINT}`, async (route, request) => {
          if (request.method() === 'POST') {
            const payload = (await request.postDataJSON()) as ProviderRecord;
            captured.payload = payload;
            const { token, ...rest } = payload;
            // Mirrors Create: 201 with the stored provider. The key is never returned, has_token reports it.
            const created: ProviderRecord = {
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
        const fields = page.getByTestId('provider-pinglet-fields');
        await page.getByTestId('provider-name').fill(providerName);
        await fields.getByLabel(/^namespace/i).fill('acme');
        await fields.getByLabel(/^topic/i).fill('charon-alerts');
        await fields.getByLabel(/^api key/i).fill(VALID_API_KEY);
      });

      await test.step('Set priority and level in Advanced', async () => {
        await openAdvanced(page);
        const fields = page.getByTestId('provider-pinglet-fields');
        await fields.getByLabel(/^priority/i).selectOption('urgent');
        await fields.getByLabel(/^level/i).selectOption('warning');
      });

      await test.step('Configure event notifications', async () => {
        await page.getByTestId('notify-proxy-hosts').check();
      });

      await test.step('Save provider', async () => {
        await Promise.all([
          page.waitForResponse(
            (resp) =>
              resp.url().includes(PROVIDERS_ENDPOINT) &&
              resp.request().method() === 'POST' &&
              resp.status() === 201
          ),
          page.getByTestId('provider-save-btn').click(),
        ]);
      });

      await test.step('Verify provider appears in list', async () => {
        await expect(page.getByRole('heading', { name: providerName, exact: true })).toBeVisible({ timeout: 10000 });
      });

      await test.step('Verify outgoing payload contract', async () => {
        expect(captured.payload).not.toBeNull();
        expect(captured.payload).toMatchObject({
          type: 'pinglet',
          name: providerName,
          token: VALID_API_KEY,
          pinglet: {
            namespace: 'acme',
            topic: 'charon-alerts',
            priority: 'urgent',
            level: 'warning',
          },
        });
        expect(captured.payload).not.toHaveProperty('url');
        expect(captured.payload).not.toHaveProperty('gotify_token');
      });
    });

    test('should edit Pinglet provider and keep the stored key when the key field is left blank', async ({ page }) => {
      const updated: { payload: ProviderRecord | null } = { payload: null };
      let providers: ProviderRecord[] = [pingletProvider('pinglet-edit-id', 'Pinglet Alerts')];

      await test.step('Mock existing Pinglet provider', async () => {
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
            const body = (await request.postDataJSON()) as ProviderRecord;
            updated.payload = body;
            // Mirrors Update: 200 with the stored provider.
            providers = providers.map((p) => (p.id === 'pinglet-edit-id' ? { ...p, name: String(body.name) } : p));
            await route.fulfill({
              status: 200,
              contentType: 'application/json',
              body: JSON.stringify(providers[0]),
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
        await providerRow.getByRole('button', { name: 'Edit', exact: true }).click();
        await expect(page.getByTestId('provider-name')).toBeVisible({ timeout: 5000 });
        await expect(page.getByTestId('provider-type')).toHaveValue('pinglet');
      });

      await test.step('Verify the API key is write-only: input empty, stored indicator shown', async () => {
        const fields = page.getByTestId('provider-pinglet-fields');
        await expect(fields.getByLabel(/^api key/i)).toHaveValue('');
        await expect(fields.getByTestId('gotify-token-stored-indicator')).toBeVisible();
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
              resp.url().includes(`${PROVIDERS_ENDPOINT}/pinglet-edit-id`) &&
              resp.request().method() === 'PUT' &&
              resp.status() === 200
          ),
          page.getByTestId('provider-save-btn').click(),
        ]);
        await expect(page.getByTestId('provider-update-indicator-pinglet-edit-id')).toBeVisible();
      });

      await test.step('Verify update payload omits the API key', async () => {
        expect(updated.payload).not.toBeNull();
        expect(updated.payload).toMatchObject({
          type: 'pinglet',
          name: 'Pinglet Alerts v2',
          pinglet: { namespace: 'acme', topic: 'charon-alerts' },
        });
        expect(updated.payload).not.toHaveProperty('token');
        expect(updated.payload).not.toHaveProperty('url');
      });
    });

    test('should require the API key again when the custom server URL changes', async ({ page }) => {
      const updateRequests: string[] = [];
      const providers = [pingletProvider('pinglet-host-id', 'Pinglet Host Change')];

      await test.step('Mock existing Pinglet provider on the default server', async () => {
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
            updateRequests.push(request.url());
          }
          await route.continue();
        });
      });

      await test.step('Reload and open the edit form', async () => {
        await page.reload();
        await waitForLoadingComplete(page);
        await page.getByTestId('provider-row-pinglet-host-id').getByRole('button', { name: 'Edit', exact: true }).click();
        await expect(page.getByTestId('provider-name')).toBeVisible({ timeout: 5000 });
      });

      await test.step('Open Advanced and change the custom server URL', async () => {
        await openAdvanced(page);
        await page.getByTestId('provider-pinglet-fields').getByLabel(/^custom server url/i).fill('https://pinglet.example.com');
        // The hint appears as soon as the effective host differs from the stored one.
        await expect(page.getByTestId('provider-pinglet-reenter-hint')).toBeVisible();
      });

      await test.step('Save without re-entering the API key and expect an inline error', async () => {
        await page.getByTestId('provider-save-btn').click();
        await expect(page.getByTestId('provider-gotify-token-error')).toHaveText(/enter the api key again/i);
        await expect(page.getByTestId('provider-gotify-token')).toHaveAttribute('aria-invalid', 'true');
        expect(updateRequests).toHaveLength(0);
      });
    });

    test('should send a test notification for a Pinglet provider', async ({ page }) => {
      const testBodies: ProviderRecord[] = [];

      await test.step('Mock existing Pinglet provider and test endpoint', async () => {
        const providers = [pingletProvider('pinglet-test-id', 'Pinglet Test Provider')];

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

        await page.route(`**${PROVIDERS_ENDPOINT}/test`, async (route, request) => {
          if (request.method() === 'POST') {
            testBodies.push((await request.postDataJSON()) as ProviderRecord);
            // Mirrors the test endpoint: 200 with a message.
            await route.fulfill({
              status: 200,
              contentType: 'application/json',
              body: JSON.stringify({ message: 'Test notification sent' }),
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

        // The row action reports the outcome with a native alert, not a toast.
        const testResponse = page.waitForResponse(
          (resp) =>
            resp.url().includes(`${PROVIDERS_ENDPOINT}/test`) &&
            resp.request().method() === 'POST' &&
            resp.status() === 200
        );
        // Listener is registered before the click and accepts the dialog
        // out-of-band, so a synchronous alert can never deadlock the click.
        const alertShown = new Promise<{ type: string; message: string }>((resolve) => {
          page.once('dialog', async (dialog) => {
            resolve({ type: dialog.type(), message: dialog.message() });
            await dialog.accept();
          });
        });
        await sendTestButton.click();
        await testResponse;

        const dialog = await alertShown;
        expect(dialog.type).toBe('alert');
        expect(dialog.message).toBe('Test notification sent!');
      });

      await test.step('Verify test request references the provider by id', async () => {
        expect(testBodies).toHaveLength(1);
        expect(testBodies[0]).toMatchObject({ id: 'pinglet-test-id', type: 'pinglet' });
        expect(testBodies[0]).not.toHaveProperty('token');
      });
    });

    test('should delete a Pinglet provider', async ({ page }) => {
      let providers = [pingletProvider('pinglet-delete-id', 'Pinglet To Delete', { notify_certs: false })];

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
            providers = providers.filter((p) => p.id !== 'pinglet-delete-id');
            // Mirrors Delete: 200 with a message.
            await route.fulfill({
              status: 200,
              contentType: 'application/json',
              body: JSON.stringify({ message: 'Provider deleted' }),
            });
          } else {
            await route.continue();
          }
        });
      });

      await test.step('Reload and verify the provider is listed', async () => {
        await page.reload();
        await waitForLoadingComplete(page);
        await expect(page.getByRole('heading', { name: 'Pinglet To Delete', exact: true })).toBeVisible({ timeout: 10000 });
      });

      await test.step('Confirm and delete the Pinglet provider row', async () => {
        const providerRow = page.getByTestId('provider-row-pinglet-delete-id');
        const deleteResponse = page.waitForResponse(
          (resp) =>
            resp.url().includes(`${PROVIDERS_ENDPOINT}/pinglet-delete-id`) &&
            resp.request().method() === 'DELETE' &&
            resp.status() === 200
        );

        // Delete asks for confirmation with a native confirm() dialog, which opens
        // synchronously inside the click handler. The listener must be registered
        // before the click and accept the dialog out-of-band, otherwise click() never settles.
        const confirmedTypes: string[] = [];
        page.once('dialog', async (dialog) => {
          confirmedTypes.push(dialog.type());
          await dialog.accept();
        });
        await providerRow.getByRole('button', { name: 'Delete', exact: true }).click();
        await deleteResponse;

        expect(confirmedTypes).toEqual(['confirm']);
      });

      await test.step('Verify the row is gone', async () => {
        await expect(page.getByRole('heading', { name: 'Pinglet To Delete', exact: true })).toHaveCount(0, { timeout: 10000 });
      });
    });
  });

  test.describe('Security', () => {
    test('GET response should NOT expose the API key', async ({ page, adminUser }) => {
      const name = generateProviderName('pinglet-sec');
      const providerId = await createPingletProviderViaApi(page, adminUser.token, name, STORED_API_KEY);

      await test.step('Reload and capture the provider list response', async () => {
        const [listResponse] = await Promise.all([
          page.waitForResponse(
            (resp) => /\/api\/v1\/notifications\/providers$/.test(resp.url()) && resp.request().method() === 'GET'
          ),
          page.reload(),
        ]);
        await waitForLoadingComplete(page);

        const body = await listResponse.text();
        expect(body).not.toContain(STORED_API_KEY);
        expect(body).not.toContain('"token"');

        const providers = JSON.parse(body) as ProviderRecord[];
        expect(providers).toContainEqual(expect.objectContaining({ id: providerId, has_token: true }));
      });

      await test.step('Cleanup created provider', async () => {
        const deleteResponse = await page.request.delete(`${PROVIDERS_ENDPOINT}/${providerId}`, {
          headers: { Authorization: `Bearer ${adminUser.token}` },
        });
        expect(deleteResponse.ok()).toBeTruthy();
      });
    });

    test('API key should not appear anywhere in the DOM', async ({ page, adminUser }) => {
      const name = generateProviderName('pinglet-dom');
      const providerId = await createPingletProviderViaApi(page, adminUser.token, name, STORED_API_KEY);

      await test.step('Reload and open the edit form', async () => {
        await page.reload();
        await waitForLoadingComplete(page);
        await page.getByTestId(`provider-row-${providerId}`).getByRole('button', { name: 'Edit', exact: true }).click();
        await expect(page.getByTestId('provider-name')).toBeVisible({ timeout: 5000 });
        await expect(page.getByTestId('gotify-token-stored-indicator')).toBeVisible();
      });

      await test.step('Verify the key is absent from the page HTML', async () => {
        const html = await page.content();
        expect(html).not.toContain(STORED_API_KEY);
      });

      await test.step('Cleanup created provider', async () => {
        const deleteResponse = await page.request.delete(`${PROVIDERS_ENDPOINT}/${providerId}`, {
          headers: { Authorization: `Bearer ${adminUser.token}` },
        });
        expect(deleteResponse.ok()).toBeTruthy();
      });
    });

    test('API key input should be a password field', async ({ page }) => {
      await test.step('Open Add Provider form and select Pinglet', async () => {
        await openAddProviderFormWithPinglet(page);
      });

      await test.step('Verify API key input masks its value', async () => {
        await expect(page.getByTestId('provider-pinglet-fields').getByLabel(/^api key/i)).toHaveAttribute('type', 'password');
      });
    });
  });

  test.describe('Validation', () => {
    test('should block submit with an inline error for an invalid topic', async ({ page }) => {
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
        const fields = page.getByTestId('provider-pinglet-fields');
        await page.getByTestId('provider-name').fill('pinglet-bad-topic');
        await fields.getByLabel(/^namespace/i).fill('acme');
        await fields.getByLabel(/^topic/i).fill('Bad Topic');
        await fields.getByLabel(/^api key/i).fill(VALID_API_KEY);
      });

      await test.step('Submit and verify inline error with no outbound create', async () => {
        await page.getByTestId('provider-save-btn').click();
        await expect(page.getByTestId('provider-pinglet-topic')).toHaveAttribute('aria-invalid', 'true');
        await expect(page.getByTestId('provider-pinglet-topic-error')).toHaveText(/^Use 1 to 32 lower-case letters/);
        expect(createCalled).toBeFalsy();
      });
    });

    test('should block submit with an inline error for an invalid namespace', async ({ page }) => {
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
        const fields = page.getByTestId('provider-pinglet-fields');
        await page.getByTestId('provider-name').fill('pinglet-bad-namespace');
        await fields.getByLabel(/^namespace/i).fill('a/b');
        await fields.getByLabel(/^topic/i).fill('charon-alerts');
        await fields.getByLabel(/^api key/i).fill(VALID_API_KEY);
      });

      await test.step('Submit and verify inline error with no outbound create', async () => {
        await page.getByTestId('provider-save-btn').click();
        await expect(page.getByTestId('provider-pinglet-namespace')).toHaveAttribute('aria-invalid', 'true');
        await expect(page.getByTestId('provider-pinglet-namespace-error')).toHaveText(/^Use 1 to 128 letters/);
        expect(createCalled).toBeFalsy();
      });
    });

    test('should show a toast when the server rejects a field with 400', async ({ page }) => {
      const serverMessage = "Topic must be 1-32 characters of a-z, 0-9, '-' or '_', starting and ending with a letter or digit";

      await test.step('Mock create endpoint to return a field-level 400', async () => {
        await page.route(`**${PROVIDERS_ENDPOINT}`, async (route, request) => {
          if (request.method() === 'POST') {
            // Mirrors respondProviderValidationError: error text, stable code and category, and the field key.
            await route.fulfill({
              status: 400,
              contentType: 'application/json',
              body: JSON.stringify({
                error: serverMessage,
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
        const fields = page.getByTestId('provider-pinglet-fields');
        await page.getByTestId('provider-name').fill('pinglet-server-400');
        await fields.getByLabel(/^namespace/i).fill('acme');
        await fields.getByLabel(/^topic/i).fill('charon-alerts');
        await fields.getByLabel(/^api key/i).fill(VALID_API_KEY);
        await page.getByTestId('provider-save-btn').click();
      });

      await test.step('Verify error toast shows the server message and the form stays open', async () => {
        await expect(page.getByTestId('toast-error').filter({ hasText: serverMessage })).toBeVisible({ timeout: 5000 });
        await expect(page.getByTestId('provider-name')).toBeVisible();
      });
    });
  });
});
