/**
 * Proxy host form: "Add Uptime monitoring for this host" option.
 *
 * The option is admin-only and gated by the feature.uptime.enabled flag from GET /api/v1/feature-flags. When it is
 * shown and checked, saving a new host also calls POST /api/v1/uptime/sync. These tests cover:
 *
 * - the checkbox is shown and checked when the feature is on (flag missing or true),
 * - the checkbox is not rendered when the feature is off,
 * - saving with the checkbox checked requests a monitor sync,
 * - saving with the feature off makes no sync request.
 *
 * The sync endpoint is answered by a route stub so no real uptime monitors are created. Hosts saved by a case are
 * removed by the afterEach hook.
 */

import { test, expect, loginUser, type TestUser } from '../fixtures/auth-fixtures';
import { waitForLoadingComplete, waitForDebounce } from '../utils/wait-helpers';
import type { Page, Route } from '@playwright/test';

const FEATURE_FLAGS_PATTERN = '**/api/v1/feature-flags';
const UPTIME_SYNC_PATTERN = '**/api/v1/uptime/sync';
const UPTIME_SYNC_PATH = '/api/v1/uptime/sync';
const UPTIME_CHECKBOX_NAME = 'Add Uptime monitoring for this host';
/** Container name on the compose network that answers on 8080; the same target the upstream-names spec uses. */
const UPSTREAM_NAME = 'upstream-echo';
const UPSTREAM_PORT = 8080;

/** Domains of hosts created by a case; the afterEach hook deletes them through the API. */
const createdDomains = new Set<string>();

test.afterEach(async ({ page }) => {
  if (createdDomains.size === 0) {
    return;
  }
  const listResponse = await page.request.get('/api/v1/proxy-hosts');
  expect(listResponse.ok(), `list proxy hosts for cleanup: ${listResponse.status()}`).toBe(true);
  const hosts = (await listResponse.json()) as Array<{ uuid: string; domain_names: string }>;
  const uuids = hosts.filter((host) => createdDomains.has(host.domain_names)).map((host) => host.uuid);
  createdDomains.clear();
  for (const uuid of uuids) {
    const response = await page.request.delete(`/api/v1/proxy-hosts/${uuid}`);
    expect([200, 404], `delete proxy host ${uuid}: ${response.status()}`).toContain(response.status());
  }
});

/** Fulfils the feature-flags request with the given flag map. Must be registered before navigation. */
async function stubFeatureFlags(page: Page, flags: Record<string, boolean>): Promise<void> {
  await page.route(FEATURE_FLAGS_PATTERN, (route: Route) =>
    route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify(flags) }),
  );
}

/**
 * Logs in as the admin and opens the proxy hosts page. Feature-flag responses are awaited so the form's flag query has
 * settled before any assertion about the uptime option.
 */
async function openProxyHostsPage(page: Page, adminUser: TestUser): Promise<void> {
  const flagsLoaded = page.waitForResponse(FEATURE_FLAGS_PATTERN);
  await loginUser(page, adminUser);
  await page.goto('/proxy-hosts');
  await waitForLoadingComplete(page);
  await flagsLoaded;
}

async function openAddHostForm(page: Page): Promise<void> {
  await page.getByRole('button', { name: /add.*proxy.*host/i }).first().click();
  await expect(page.getByRole('dialog')).toBeVisible();
}

/** Fills the required fields of a new host that forwards to the container-name upstream. */
async function fillNewProxyHost(page: Page, name: string, domain: string): Promise<void> {
  await page.locator('#proxy-name').fill(name);

  await page.locator('#domain-names').click();
  await page.keyboard.type(domain);
  await page.keyboard.press('Tab');
  await dismissDomainDialog(page);

  await page.locator('#forward-host').fill(UPSTREAM_NAME);
  const forwardPort = page.locator('#forward-port');
  await forwardPort.clear();
  await forwardPort.fill(String(UPSTREAM_PORT));
}

/** Dismisses the "New Base Domain Detected" dialog when it appears. */
async function dismissDomainDialog(page: Page): Promise<void> {
  const noThanks = page.getByRole('button', { name: /No, thanks/i });
  if (await noThanks.isVisible({ timeout: 2000 }).catch(() => false)) {
    await noThanks.click();
    await waitForDebounce(page, { delay: 300 });
  }
}

/** Clicks Save and waits for the create request to finish; the host list then shows the new domain. */
async function saveAndWaitForHost(page: Page, domain: string): Promise<void> {
  await page.getByRole('button', { name: 'Save', exact: true }).click();
  await dismissDomainDialog(page);
  await expect(page.getByText(domain)).toBeVisible({ timeout: 15_000 });
}

test.describe('Proxy host form - uptime monitoring option', () => {
  test('shows the uptime checkbox checked when the feature is on', async ({ page, adminUser }) => {
    await test.step('Open the proxy hosts page with the feature flags from the API', async () => {
      await openProxyHostsPage(page, adminUser);
    });

    await test.step('Open the Add Proxy Host form', async () => {
      await openAddHostForm(page);
    });

    await test.step('Uptime checkbox is visible and checked by default', async () => {
      await expect(page.getByRole('checkbox', { name: UPTIME_CHECKBOX_NAME })).toBeChecked();
    });
  });

  test('hides the uptime checkbox when the feature flag is off', async ({ page, adminUser }) => {
    await test.step('Stub the feature flags with the uptime feature disabled', async () => {
      await stubFeatureFlags(page, { 'feature.uptime.enabled': false });
    });

    await test.step('Open the proxy hosts page and the Add Proxy Host form', async () => {
      await openProxyHostsPage(page, adminUser);
      await openAddHostForm(page);
    });

    await test.step('Uptime checkbox is not rendered', async () => {
      await expect(page.getByRole('dialog')).toBeVisible();
      await expect(page.getByRole('checkbox', { name: UPTIME_CHECKBOX_NAME })).toHaveCount(0);
    });
  });

  test('requests an uptime sync when a new host is saved with the checkbox checked', async ({ page, adminUser }) => {
    const domain = `uptime-on-${Date.now()}.example.test`;
    createdDomains.add(domain);

    await test.step('Stub the sync endpoint so no real monitors are created', async () => {
      await page.route(UPTIME_SYNC_PATTERN, (route: Route) =>
        route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify({ message: 'ok' }) }),
      );
    });

    await test.step('Open the form and fill in a host', async () => {
      await openProxyHostsPage(page, adminUser);
      await openAddHostForm(page);
      await fillNewProxyHost(page, `Uptime On ${Date.now()}`, domain);
    });

    await test.step('Save and expect a POST to the uptime sync endpoint', async () => {
      const syncRequest = page.waitForRequest(
        (request) => request.method() === 'POST' && new URL(request.url()).pathname === UPTIME_SYNC_PATH,
      );
      await page.getByRole('button', { name: 'Save', exact: true }).click();
      await syncRequest;
      await dismissDomainDialog(page);
      await expect(page.getByText(domain)).toBeVisible({ timeout: 15_000 });
    });
  });

  test('does not request an uptime sync when the feature flag is off', async ({ page, adminUser }) => {
    const domain = `uptime-off-${Date.now()}.example.test`;
    createdDomains.add(domain);
    const syncRequests: string[] = [];

    await test.step('Stub the feature flags with the uptime feature disabled and record sync calls', async () => {
      await stubFeatureFlags(page, { 'feature.uptime.enabled': false });
      await page.route(UPTIME_SYNC_PATTERN, (route: Route) => {
        syncRequests.push(route.request().url());
        return route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify({ message: 'ok' }) });
      });
    });

    await test.step('Open the form and fill in a host', async () => {
      await openProxyHostsPage(page, adminUser);
      await openAddHostForm(page);
      await fillNewProxyHost(page, `Uptime Off ${Date.now()}`, domain);
    });

    await test.step('Save the host and confirm no uptime sync was requested', async () => {
      await saveAndWaitForHost(page, domain);
      await expect(page.getByRole('dialog')).toBeHidden();
      expect(syncRequests, 'uptime sync requests while the feature is off').toEqual([]);
    });
  });
});
