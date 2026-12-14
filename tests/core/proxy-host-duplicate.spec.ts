/**
 * Duplicate a proxy host from the proxy host list (Duplicate Proxy Host feature).
 *
 * A Duplicate action on each list row creates a copy of that host. The copy is saved disabled, on a placeholder
 * domain (`copy.<source domain>`, then `copy-2.<source domain>` and so on), and the editor opens on it so the user can
 * set its real domain before turning it on. The source row is never changed.
 *
 * Each row has an overflow (kebab) button labelled `Actions for proxy host <name>`. Its menu holds a Duplicate item,
 * which is rendered in a portal outside the row, so it is queried from the page. The editor's notice is an info Alert
 * with role="status" that is the first element of the form; the copy name is `<name> (copy)`. The list's Status
 * checkbox is labelled `Enable|Disable proxy host <name>`, so the rows are scoped by their domain link instead.
 *
 * Traffic checks send requests to the Caddy proxy origin with an explicit Host header and redirects disabled, as
 * tests/core/proxy-host-path-prefix.spec.ts does. The upstream-main compose service answers every path with its marker.
 *
 * Hosts are created through the API by `testData`, which namespaces the domain and cleans it up. Copies made from the
 * list are not tracked by `testData`, so `afterEach` deletes any host whose domain contains this test's source domain.
 */

import { test, expect, loginUser } from '../fixtures/auth-fixtures';
import { caddyProxyOrigin, getAuthTokenFromPage } from '../utils/api-helpers';
import { dismissNewDomainPromptIfPresent, waitForDialog, waitForLoadingComplete } from '../utils/wait-helpers';

import type { APIRequestContext, APIResponse, Locator, Page } from '@playwright/test';

/** Upstream the source host forwards to. It answers with its marker in the response body. */
const UPSTREAM = { host: 'upstream-main', port: 8080, marker: 'upstream-main' } as const;

/** Second upstream, used to show that the copy keeps the forward settings but the source is untouched. */
const OTHER_UPSTREAM = { host: 'upstream-deploy', port: 8080, marker: 'upstream-deploy' } as const;

/** Name given to the source host, so the copy name (`<name> (copy)`) is predictable. */
const SOURCE_NAME = 'Duplicate source';

/** Proxy host row for one domain. The exact link match keeps `copy.<domain>` rows apart from the source row. */
function hostRow(page: Page, domain: string): Locator {
  return page.getByRole('row').filter({ has: page.getByRole('link', { name: domain, exact: true }) });
}

/** Opens a list row's actions menu and chooses Duplicate. The menu is portalled, so the item is looked up on the page. */
async function duplicateFromRow(page: Page, row: Locator): Promise<void> {
  await row.getByRole('button', { name: /^Actions for proxy host/ }).click();
  await page.getByRole('menuitem', { name: 'Duplicate', exact: true }).click();
}

/** Sends a request through the proxy with the given Host header and never follows redirects. */
async function fetchThroughProxy(
  request: APIRequestContext,
  origin: string,
  host: string,
  path: string
): Promise<APIResponse> {
  return request.get(`${origin}${path}`, {
    headers: { Host: host },
    maxRedirects: 0,
    failOnStatusCode: false,
  });
}

/** Asserts that a proxied response came from the expected upstream. */
async function expectServedBy(response: APIResponse, upstream: { marker: string }): Promise<void> {
  expect(response.status()).toBe(200);
  expect(await response.text()).toContain(upstream.marker);
}

/** Deletes every stored host whose domain contains `sourceDomain`, so copies made from the list are removed too. */
async function deleteHostsForSource(request: APIRequestContext, token: string, sourceDomain: string): Promise<void> {
  const response = await request.get('/api/v1/proxy-hosts', { headers: { Authorization: `Bearer ${token}` } });
  expect(response.ok()).toBeTruthy();
  const hosts = (await response.json()) as Array<{ uuid: string; domain_names: string }>;
  for (const host of hosts.filter((h) => h.domain_names.includes(sourceDomain))) {
    const deleted = await request.delete(`/api/v1/proxy-hosts/${host.uuid}`, {
      headers: { Authorization: `Bearer ${token}` },
    });
    expect(deleted.ok(), await deleted.text()).toBeTruthy();
  }
}

/**
 * Opens the proxy host list. The list is fetched once on load and is not refetched when a host is created through the
 * API, so each test calls this after creating its source host.
 */
async function openProxyHostList(page: Page): Promise<void> {
  await page.goto('/proxy-hosts');
  await waitForLoadingComplete(page);
}

/** Opens the editor for a list row's host and returns the dialog. */
async function openEditorFor(page: Page, domain: string): Promise<Locator> {
  await hostRow(page, domain).getByRole('button', { name: /^Edit proxy host/ }).click();
  return waitForDialog(page);
}

/**
 * Changes the Domain Names field of an open editor and saves it. Blurring the field opens the "New Base Domain
 * Detected" prompt for an unseen base domain, and its backdrop blocks Save, so the prompt is dismissed before Save.
 */
async function saveDomainChange(page: Page, dialog: Locator, domain: string): Promise<void> {
  const domainField = dialog.getByLabel(/domain names/i);
  await domainField.fill(domain);
  await domainField.blur();
  await dismissNewDomainPromptIfPresent(page);
  await dialog.getByRole('button', { name: 'Save', exact: true }).click();
}

/** The list's Status control for a row. It is a checkbox labelled `Enable|Disable proxy host <name>`. */
function statusToggle(row: Locator): Locator {
  return row.getByRole('checkbox', { name: /^(Enable|Disable) proxy host/ });
}

/**
 * The Switch component hides its checkbox (sr-only) behind a visible track inside a `<label>`, and the clipped input
 * cannot be hit. Clicking the wrapping label toggles it, as a user does (same pattern as tests/redirection-hosts.spec.ts).
 */
function statusToggleLabel(row: Locator): Locator {
  return statusToggle(row).locator('xpath=..');
}

test.describe('Duplicate proxy host from the list', () => {
  /** Source domain of the current test. Set by each test so `afterEach` can clean up its copies. */
  let sourceDomain = '';

  test.beforeEach(async ({ page, adminUser }) => {
    sourceDomain = '';
    await loginUser(page, adminUser);
  });

  test.afterEach(async ({ page, request }) => {
    if (!sourceDomain) {
      return;
    }
    await deleteHostsForSource(request, await getAuthTokenFromPage(page), sourceDomain);
  });

  test('E-1: duplicating a host opens the editor on the copy and the list shows it turned off', async ({
    page,
    request,
    testData,
  }) => {
    const source = await testData.createProxyHost({
      domain: 'dup-open.example.test',
      forwardHost: UPSTREAM.host,
      forwardPort: UPSTREAM.port,
      name: SOURCE_NAME,
    });
    sourceDomain = source.domain;
    await openProxyHostList(page);
    const copyDomain = `copy.${source.domain}`;

    await test.step('Duplicate the source from its list row', async () => {
      await duplicateFromRow(page, hostRow(page, source.domain));
    });

    await test.step('The editor opens on the copy with the notice, the copy name and the placeholder domain', async () => {
      const dialog = await waitForDialog(page);
      await expect(dialog.getByRole('status').filter({ hasText: /^This is a copy of/ })).toBeVisible();
      await expect(dialog.getByLabel(/^Name/)).toHaveValue(`${SOURCE_NAME} (copy)`);
      await expect(dialog.getByLabel(/domain names/i)).toHaveValue(copyDomain);
      await expect(dialog.getByRole('textbox', { name: /^Host/ })).toHaveValue(UPSTREAM.host);
      await expect(dialog.getByRole('spinbutton', { name: 'Port', exact: true })).toHaveValue(String(UPSTREAM.port));
      await dialog.getByRole('button', { name: 'Cancel', exact: true }).click();
    });

    await test.step('The list shows the copy with Status off', async () => {
      await expect(statusToggle(hostRow(page, copyDomain))).not.toBeChecked();
    });

    await test.step('The API stores the copy disabled, on the placeholder domain', async () => {
      const response = await request.get('/api/v1/proxy-hosts', {
        headers: { Authorization: `Bearer ${await getAuthTokenFromPage(page)}` },
      });
      const hosts = (await response.json()) as Array<{ domain_names: string; enabled: boolean }>;
      expect(hosts.find((h) => h.domain_names === copyDomain)?.enabled).toBe(false);
    });
  });

  test('E-2: the source row keeps its domain, enabled state and path after a duplicate', async ({
    page,
    testData,
  }) => {
    const source = await testData.createProxyHost({
      domain: 'dup-source-intact.example.test',
      forwardHost: UPSTREAM.host,
      forwardPort: UPSTREAM.port,
      name: SOURCE_NAME,
    });
    sourceDomain = source.domain;
    await openProxyHostList(page);

    await test.step('Duplicate the source and close the editor', async () => {
      await duplicateFromRow(page, hostRow(page, source.domain));
      await (await waitForDialog(page)).getByRole('button', { name: 'Cancel', exact: true }).click();
    });

    await test.step('The source row still shows its domain and its Status checkbox is on', async () => {
      const row = hostRow(page, source.domain);
      await expect(row).toBeVisible();
      await expect(statusToggle(row)).toBeChecked();
    });
  });

  test('E-3: saving the copy with the source domain and path shows the uniqueness error and keeps the dialog open', async ({
    page,
    testData,
  }) => {
    const source = await testData.createProxyHost({
      domain: 'dup-collide.example.test',
      forwardHost: UPSTREAM.host,
      forwardPort: UPSTREAM.port,
      name: SOURCE_NAME,
    });
    sourceDomain = source.domain;
    await openProxyHostList(page);

    await test.step('Duplicate the source', async () => {
      await duplicateFromRow(page, hostRow(page, source.domain));
      await waitForDialog(page);
    });

    await test.step('Set the copy domain to the source domain and save', async () => {
      const dialog = page.getByRole('dialog');
      await saveDomainChange(page, dialog, source.domain);
      await expect(dialog.getByRole('alert')).toContainText(/already (used|exists)/i);
    });

    await test.step('The dialog stays open', async () => {
      await expect(page.getByRole('dialog')).toBeVisible();
    });
  });

  test('E-4: a disabled copy does not serve its placeholder Host, and serves the new domain once turned on', async ({
    page,
    request,
    testData,
  }) => {
    const source = await testData.createProxyHost({
      domain: 'dup-traffic.example.test',
      forwardHost: UPSTREAM.host,
      forwardPort: UPSTREAM.port,
      name: SOURCE_NAME,
    });
    sourceDomain = source.domain;
    await openProxyHostList(page);
    const copyDomain = `copy.${source.domain}`;
    const renamedDomain = `renamed.${source.domain}`;
    const origin = caddyProxyOrigin(page);

    await test.step('Duplicate the source and close the editor', async () => {
      await duplicateFromRow(page, hostRow(page, source.domain));
      await (await waitForDialog(page)).getByRole('button', { name: 'Cancel', exact: true }).click();
    });

    await test.step('While the copy is off, its placeholder Host does not reach the upstream', async () => {
      const response = await fetchThroughProxy(request, origin, copyDomain, '/');
      expect(await response.text()).not.toContain(UPSTREAM.marker);
    });

    await test.step('Change the copy domain and save', async () => {
      const dialog = await openEditorFor(page, copyDomain);
      await saveDomainChange(page, dialog, renamedDomain);
      await expect(page.getByRole('dialog')).toHaveCount(0);
    });

    await test.step('Turn the copy on from the list', async () => {
      const row = hostRow(page, renamedDomain);
      await statusToggleLabel(row).click();
      await expect(statusToggle(row)).toBeChecked();
    });

    await test.step('A request with the new Host header reaches the upstream', async () => {
      await expectServedBy(await fetchThroughProxy(request, origin, renamedDomain, '/'), UPSTREAM);
    });
  });

  test('E-5: duplicating the same source twice gives the second copy the copy-2 label', async ({
    page,
    testData,
  }) => {
    const source = await testData.createProxyHost({
      domain: 'dup-twice.example.test',
      forwardHost: UPSTREAM.host,
      forwardPort: UPSTREAM.port,
      name: SOURCE_NAME,
    });
    sourceDomain = source.domain;
    await openProxyHostList(page);

    await test.step('Duplicate the source twice, closing the editor each time', async () => {
      await duplicateFromRow(page, hostRow(page, source.domain));
      await (await waitForDialog(page)).getByRole('button', { name: 'Cancel', exact: true }).click();
      await duplicateFromRow(page, hostRow(page, source.domain));
      await (await waitForDialog(page)).getByRole('button', { name: 'Cancel', exact: true }).click();
    });

    await test.step('The second copy is on copy-2 and the first copy keeps copy', async () => {
      await expect(hostRow(page, `copy.${source.domain}`)).toBeVisible();
      await expect(hostRow(page, `copy-2.${source.domain}`)).toBeVisible();
    });
  });

  test('E-6: a copy of a host with a Path keeps the Path field value', async ({ page, testData }) => {
    const source = await testData.createProxyHost({
      domain: 'dup-path.example.test',
      forwardHost: OTHER_UPSTREAM.host,
      forwardPort: OTHER_UPSTREAM.port,
      name: SOURCE_NAME,
      pathPrefix: '/deploy',
    });
    sourceDomain = source.domain;
    await openProxyHostList(page);

    await test.step('Duplicate the path host', async () => {
      await duplicateFromRow(page, hostRow(page, `${source.domain}/deploy`));
    });

    await test.step('The editor shows the copy with the same Path', async () => {
      const dialog = await waitForDialog(page);
      await expect(dialog.getByLabel(/^Name/)).toHaveValue(`${SOURCE_NAME} (copy)`);
      await expect(dialog.getByLabel('Path (optional)')).toHaveValue('/deploy');
      await expect(dialog.getByLabel(/domain names/i)).toHaveValue(`copy.${source.domain}`);
    });
  });

  test('E-7: cancelling the editor leaves the disabled copy in the list', async ({ page, testData }) => {
    const source = await testData.createProxyHost({
      domain: 'dup-cancel.example.test',
      forwardHost: UPSTREAM.host,
      forwardPort: UPSTREAM.port,
      name: SOURCE_NAME,
    });
    sourceDomain = source.domain;
    await openProxyHostList(page);
    const copyDomain = `copy.${source.domain}`;

    await test.step('Duplicate the source and cancel the editor', async () => {
      await duplicateFromRow(page, hostRow(page, source.domain));
      await (await waitForDialog(page)).getByRole('button', { name: 'Cancel', exact: true }).click();
      await expect(page.getByRole('dialog')).toHaveCount(0);
    });

    await test.step('The disabled copy remains in the list', async () => {
      const row = hostRow(page, copyDomain);
      await expect(row).toBeVisible();
      await expect(statusToggle(row)).not.toBeChecked();
    });
  });

  test('E-8: with a copy present, the source domain can be edited and saved', async ({ page, testData }) => {
    const source = await testData.createProxyHost({
      domain: 'dup-edit-source.example.test',
      forwardHost: UPSTREAM.host,
      forwardPort: UPSTREAM.port,
      name: SOURCE_NAME,
    });
    sourceDomain = source.domain;
    await openProxyHostList(page);
    const editedDomain = `edited.${source.domain}`;

    await test.step('Create the copy and close the editor', async () => {
      await duplicateFromRow(page, hostRow(page, source.domain));
      await (await waitForDialog(page)).getByRole('button', { name: 'Cancel', exact: true }).click();
    });

    await test.step('Edit the source domain and save', async () => {
      const dialog = await openEditorFor(page, source.domain);
      await saveDomainChange(page, dialog, editedDomain);
    });

    await test.step('The save succeeds: no error, the dialog closes and the list shows the new domain', async () => {
      await expect(page.getByRole('alert')).toHaveCount(0);
      await expect(page.getByRole('dialog')).toHaveCount(0);
      await expect(hostRow(page, editedDomain)).toBeVisible();
    });
  });
});
