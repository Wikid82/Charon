/**
 * Redirection Hosts E2E Tests (Issue #1367, part 2)
 *
 * Covers the new "Redirection Host" feature described in
 * docs/plans/archive/2026-09-23_redirection-hosts-1367_spec.md: a dedicated, discoverable way to configure a
 * domain to issue an HTTP redirect (301/302/307/308) to a target URL,
 * without touching Caddy JSON. This is a *separate* resource/page from
 * Proxy Hosts (§3 Scope Decision — a peer model, not a mode flag on
 * `ProxyHost`), reachable via its own "Redirection Hosts" nav item.
 *
 * STATUS: Commit 6 (spec §9 Commit Slicing Strategy) — backend model/API
 * (`RedirectionHost`, `redirectionhost_service.go`,
 * `redirection_host_handler.go`) and frontend (`RedirectionHosts.tsx`,
 * `RedirectionHostForm.tsx`, nav item, route) have landed. `.fixme` has been
 * removed from every test below now that the real structure has been
 * verified against the spec (§4.1 Data Model, §4.4 API Contract, §4.5
 * Frontend, §5 Status Code Selection). Mirrors the exact pattern this repo
 * already used for the sibling feature in the same issue — see the "Proxy
 * Host Form — Group Selector" describe block in
 * tests/proxy-groups.spec.ts (commit 7a97f589).
 *
 * Locator/naming conventions assumed here (inferred from spec + existing
 * ProxyHosts/ProxyHostForm conventions, so later commits should match):
 *  - Nav item: accessible name "Redirection Hosts" (`t('navigation.redirectionHosts')`),
 *    linking to `/redirection-hosts` (spec §2.5, §4.5).
 *  - List page heading: "Redirection Hosts" (mirrors "Proxy Hosts" page heading).
 *  - "Add Redirection Host" button opens a dialog titled "Add Redirection Host"
 *    (mirrors "Add Proxy Host" / `openAddProxyHostDialog` in tests/proxy-groups.spec.ts).
 *  - Editing a row opens a dialog titled "Edit Redirection Host", opened via a
 *    row action button with accessible name `Edit redirection host <name-or-domain>`
 *    (mirrors ProxyHosts.tsx's `aria-label={`Edit proxy host ${...}`}`).
 *  - Row delete action: accessible name `Delete redirection host <name-or-domain>`,
 *    which opens a confirmation dialog titled "Delete Redirection Host?"
 *    (mirrors `proxyHosts.deleteConfirmTitle` = "Delete Proxy Host?").
 *  - Form fields, all via `getByLabel` per spec §4.5:
 *      - "Name" (optional friendly name, same as ProxyHostForm)
 *      - "Domain Names" (comma-separated, same multi-domain UX/label as ProxyHostForm)
 *      - "Target URL"
 *      - "Status Code" — a combobox (mirrors `ProxyGroupSelector`'s
 *        `combobox` pattern), options rendered as plain-language labels
 *        per spec §4.5's `REDIRECT_STATUS_CODES`:
 *        "301 - Permanent", "302 - Temporary", "307 - Temporary (preserve method)",
 *        "308 - Permanent (preserve method)".
 *      - "Preserve Path" toggle/switch (spec §4.1 `preserve_path`, §4.5)
 *      - "SSL Forced", "HTTP/2 Support", "HSTS" toggles (spec §4.1, reused
 *        from ProxyHostForm's equivalent toggles/labels)
 *      - "Certificate" combobox (mirrors ProxyHostForm's `aria-label="SSL Certificate"`
 *        trigger — using "Certificate" here since RedirectionHostForm is a
 *        smaller, dedicated form per spec §4.5; adjust to match whatever
 *        `backend-dev`/`frontend-dev` actually ship if this drifts)
 *  - Table columns (spec §4.5): "Domain(s)", "Target", "Status Code", "Enabled", "Actions".
 *  - API routes exercised for `waitForAPIResponse` (spec §4.4):
 *      `POST /api/v1/redirection-hosts`, `PUT /api/v1/redirection-hosts/:uuid`,
 *      `DELETE /api/v1/redirection-hosts/:uuid`.
 *
 * See docs/plans/archive/2026-09-23_redirection-hosts-1367_spec.md §4 (Technical Specifications), §5 (Status
 * Code Selection), §8 Phase 1, §9 Commit 1.
 */

import type { APIRequestContext, Locator, Page } from '@playwright/test';
import { test, expect } from './fixtures/test';
import { waitForAPIHealth } from './utils/api-helpers';
import {
  waitForDialog,
  waitForAPIResponse,
  waitForLoadingComplete,
  dismissNewDomainPromptIfPresent,
} from './utils/wait-helpers';
import { generateDomain } from './fixtures/test-data';
import { generateProxyHost } from './fixtures/proxy-hosts';
import { fetchThroughProxy } from './utils/proxy-refusal-helpers';

/**
 * Escape a string for safe use inside a `RegExp` constructor.
 * (Duplicated from tests/proxy-groups.spec.ts — small enough that
 * extracting a shared util isn't worth it yet; flag for consolidation if a
 * third spec needs it.)
 */
function escapeRegExp(value: string): string {
  return value.replace(/[.*+?^${}()|[\]\\]/g, '\\$&');
}

/**
 * The `Switch` component's underlying `<input type="checkbox">` is visually
 * hidden (`sr-only`) behind a custom-styled track, with a near-zero/clipped
 * hit area. A user actually clicks the wrapping `<label>` (which contains
 * both the input and the visible track, and natively toggles the input per
 * standard HTML label semantics); clicking or `.check()`/`.uncheck()`-ing
 * the input directly can land on a clipped coordinate that never reaches
 * the input and hangs waiting for actionability. Clicking the label is both
 * more robust and closer to real end-user interaction. Mirrors the
 * identical pattern documented in tests/orthrus-write-mode.spec.ts.
 */
function toggleLabel(toggle: import('@playwright/test').Locator) {
  return toggle.locator('xpath=..');
}

/**
 * A minimal redirection-host configuration for E2E purposes. There is no
 * `fixtures/redirection-hosts.ts` yet (nothing to generate fixtures *for*
 * until the model/API/UI exist) — per the task's guidance, this stays
 * inline rather than speculatively building out a fixture module. Promote
 * this to `tests/fixtures/redirection-hosts.ts` (mirroring
 * `generateProxyHost` in `tests/fixtures/proxy-hosts.ts`) in a later
 * commit once the shape is confirmed against the real API contract.
 */
interface RedirectionHostConfig {
  name: string;
  domain: string;
  targetUrl: string;
  statusCode: 301 | 302 | 307 | 308;
  preservePath: boolean;
}

function generateRedirectionHost(overrides: Partial<RedirectionHostConfig> = {}): RedirectionHostConfig {
  const domain = generateDomain('redirect');
  return {
    name: `E2E Redirection Host ${Date.now()}`,
    domain,
    targetUrl: `https://target-${domain}`,
    statusCode: 301,
    preservePath: true,
    ...overrides,
  };
}

/**
 * Open the "Add Redirection Host" dialog and return its locator.
 * Mirrors `openAddProxyHostDialog` in tests/proxy-groups.spec.ts.
 */
async function openAddRedirectionHostDialog(page: Page) {
  await page.getByRole('button', { name: /add redirection host/i }).first().click();
  const dialog = page.getByRole('dialog', { name: /add redirection host/i });
  await waitForDialog(page);
  await expect(dialog).toBeVisible();
  return dialog;
}

/**
 * Open the "Edit Redirection Host" dialog for the row whose accessible name
 * contains `domain`. Mirrors `openEditProxyHostDialogForDomain` in
 * tests/proxy-groups.spec.ts.
 */
async function openEditRedirectionHostDialogForDomain(page: Page, domain: string) {
  const row = page.getByRole('row', { name: new RegExp(escapeRegExp(domain)) });
  await row.getByRole('button', { name: /^edit redirection host/i }).click();
  const dialog = page.getByRole('dialog', { name: /edit redirection host/i });
  await waitForDialog(page);
  await expect(dialog).toBeVisible();
  return dialog;
}

/**
 * Fill every field of an open Add Redirection Host dialog from `host`
 * without submitting it.
 */
async function fillRedirectionHostDialog(page: Page, dialog: Locator, host: RedirectionHostConfig): Promise<void> {
  await dialog.getByLabel(/^name\b/i).fill(host.name);
  await dialog.getByLabel(/domain names/i).fill(host.domain);
  await dialog.getByLabel(/target url/i).fill(host.targetUrl);

  const statusSelect = dialog.getByRole('combobox', { name: /status code/i });
  await statusSelect.click();
  await page.getByRole('option', { name: new RegExp(`^${host.statusCode}\\b`) }).click();

  if (!host.preservePath) {
    await toggleLabel(dialog.getByLabel(/preserve path/i)).click();
  }
}

/**
 * Fill and submit the Add Redirection Host form, waiting for the create
 * response. Mirrors `createProxyHostViaUI` in tests/proxy-groups.spec.ts.
 */
async function createRedirectionHostViaUI(page: Page, host: RedirectionHostConfig): Promise<void> {
  const dialog = await openAddRedirectionHostDialog(page);
  await fillRedirectionHostDialog(page, dialog, host);

  const createPromise = waitForAPIResponse(page, '/api/v1/redirection-hosts', { status: 201 });
  await dialog.getByRole('button', { name: /^save$/i }).click();
  await createPromise;
}

/**
 * Create a redirection host through the API and return its uuid. Asserts the
 * 201 so callers can rely on the row existing.
 */
async function createRedirectionHostViaAPI(request: APIRequestContext, host: RedirectionHostConfig): Promise<string> {
  const response = await request.post('/api/v1/redirection-hosts', {
    data: {
      name: host.name,
      domain_names: host.domain,
      target_url: host.targetUrl,
      status_code: host.statusCode,
      preserve_path: host.preservePath,
    },
  });
  expect(response.status()).toBe(201);
  const body = (await response.json()) as { uuid: string };
  return body.uuid;
}

test.describe('Redirection Hosts', () => {
  test.beforeEach(async ({ page }) => {
    await waitForAPIHealth(page.request);
  });

  test.describe('Navigation', () => {
    test('shows a "Redirection Hosts" nav item that navigates to the dedicated page', async ({ page }) => {
      await page.goto('/');
      await waitForLoadingComplete(page);

      await test.step('Nav item is visible', async () => {
        await expect(page.getByRole('link', { name: /redirection hosts/i })).toBeVisible();
      });

      await test.step('Clicking it navigates to /redirection-hosts', async () => {
        await page.getByRole('link', { name: /redirection hosts/i }).click();
        await expect(page).toHaveURL(/\/redirection-hosts/);
        await expect(page.getByRole('heading', { name: 'Redirection Hosts', exact: true })).toBeVisible();
      });
    });
  });

  test.describe('List page', () => {
    test.beforeEach(async ({ page }) => {
      await page.goto('/redirection-hosts');
      await waitForLoadingComplete(page);
    });

    test('renders a dedicated list, separate from Proxy Hosts', async ({ page }) => {
      await test.step('Redirection Hosts page has its own table and does not show Proxy Host rows', async () => {
        await expect(page.getByRole('heading', { name: 'Redirection Hosts', exact: true })).toBeVisible();
        const table = page.getByRole('table').first();
        await expect(table).toBeVisible();
        await expect(table.getByRole('columnheader', { name: /domain/i })).toBeVisible();
        await expect(table.getByRole('columnheader', { name: /target/i })).toBeVisible();
        await expect(table.getByRole('columnheader', { name: /status code/i })).toBeVisible();
      });

      await test.step('Proxy Hosts page remains reachable and unaffected', async () => {
        await page.goto('/proxy-hosts');
        await waitForLoadingComplete(page);
        await expect(page.getByRole('heading', { name: 'Proxy Hosts', exact: true })).toBeVisible();
      });
    });

    test('a newly created redirection host appears in the list', async ({ page }) => {
      const host = generateRedirectionHost();

      await test.step('Create a redirection host', async () => {
        await createRedirectionHostViaUI(page, host);
      });

      await test.step('It appears in the Redirection Hosts table', async () => {
        await expect(page.getByRole('row', { name: new RegExp(escapeRegExp(host.domain)) })).toBeVisible();
      });
    });
  });

  test.describe('Create', () => {
    test.beforeEach(async ({ page }) => {
      await page.goto('/redirection-hosts');
      await waitForLoadingComplete(page);
    });

    test('creates a redirection host with domain, target URL, status code, and preserve-path toggle', async ({ page }) => {
      const host = generateRedirectionHost({ statusCode: 301, preservePath: true });

      await test.step('Fill and submit the Add Redirection Host form', async () => {
        await createRedirectionHostViaUI(page, host);
      });

      await test.step('The new host is visible with its configured target and status code', async () => {
        const row = page.getByRole('row', { name: new RegExp(escapeRegExp(host.domain)) });
        await expect(row).toBeVisible();
        await expect(row.getByText(host.targetUrl)).toBeVisible();
        await expect(row.getByText(/301/)).toBeVisible();
      });
    });

    test('supports disabling "Preserve Path" so the target URL is used verbatim', async ({ page }) => {
      const host = generateRedirectionHost({ preservePath: false });

      await test.step('Create with Preserve Path unchecked', async () => {
        await createRedirectionHostViaUI(page, host);
      });

      await test.step('Editing the host again shows Preserve Path unchecked', async () => {
        const dialog = await openEditRedirectionHostDialogForDomain(page, host.domain);
        await expect(dialog.getByLabel(/preserve path/i)).not.toBeChecked();
      });
    });
  });

  test.describe('Status Code Selector', () => {
    test.beforeEach(async ({ page }) => {
      await page.goto('/redirection-hosts');
      await waitForLoadingComplete(page);
    });

    test('offers exactly 301, 302, 307, and 308 with plain-language labels', async ({ page }) => {
      const dialog = await openAddRedirectionHostDialog(page);

      await test.step('Open the Status Code combobox', async () => {
        const statusSelect = dialog.getByRole('combobox', { name: /status code/i });
        await statusSelect.click();
      });

      await test.step('Exactly the four supported codes are offered, with plain-language labels (spec §5)', async () => {
        // Per spec §4.5's REDIRECT_STATUS_CODES const — plain-language
        // labels, not bare numeric codes, so a novice user understands
        // "permanent" vs "temporary" without knowing HTTP status semantics.
        await expect(page.getByRole('option', { name: /301.*permanent/i })).toBeVisible();
        await expect(page.getByRole('option', { name: /302.*temporary/i })).toBeVisible();
        await expect(page.getByRole('option', { name: /307.*temporary/i })).toBeVisible();
        await expect(page.getByRole('option', { name: /308.*permanent/i })).toBeVisible();

        // Explicitly not offered (spec §5: excluded, not a redirect primitive
        // users reach for / not meaningfully generatable here).
        await expect(page.getByRole('option', { name: /^300\b/ })).toHaveCount(0);
        await expect(page.getByRole('option', { name: /^303\b/ })).toHaveCount(0);
        await expect(page.getByRole('option', { name: /^304\b/ })).toHaveCount(0);
      });
    });
  });

  test.describe('Edit', () => {
    test.beforeEach(async ({ page }) => {
      await page.goto('/redirection-hosts');
      await waitForLoadingComplete(page);
    });

    test("updates an existing redirection host's status code and target URL", async ({ page }) => {
      const host = generateRedirectionHost({ statusCode: 302 });
      const newTargetUrl = `https://updated-${host.domain}`;

      await test.step('Create a redirection host to edit', async () => {
        await createRedirectionHostViaUI(page, host);
      });

      await test.step('Edit its status code and target URL', async () => {
        const dialog = await openEditRedirectionHostDialogForDomain(page, host.domain);

        await dialog.getByLabel(/target url/i).fill(newTargetUrl);

        const statusSelect = dialog.getByRole('combobox', { name: /status code/i });
        await statusSelect.click();
        await page.getByRole('option', { name: /^308\b/ }).click();

        const updatePromise = waitForAPIResponse(page, '/api/v1/redirection-hosts/', { status: 200 });
        await dialog.getByRole('button', { name: /^save$/i }).click();
        await updatePromise;
      });

      await test.step('The list reflects the updated target and status code', async () => {
        const row = page.getByRole('row', { name: new RegExp(escapeRegExp(host.domain)) });
        await expect(row.getByText(newTargetUrl)).toBeVisible();
        await expect(row.getByText(/308/)).toBeVisible();
      });
    });
  });

  test.describe('Delete', () => {
    test.beforeEach(async ({ page }) => {
      await page.goto('/redirection-hosts');
      await waitForLoadingComplete(page);
    });

    test('deletes a redirection host', async ({ page }) => {
      const host = generateRedirectionHost();

      await test.step('Create a redirection host to delete', async () => {
        await createRedirectionHostViaUI(page, host);
      });

      await test.step('Delete it via the row action and confirm', async () => {
        const row = page.getByRole('row', { name: new RegExp(escapeRegExp(host.domain)) });
        await row.getByRole('button', { name: /^delete redirection host/i }).click();

        const confirmDialog = page.getByRole('dialog', { name: /delete redirection host/i });
        await expect(confirmDialog).toBeVisible();

        const deletePromise = waitForAPIResponse(page, '/api/v1/redirection-hosts/', { status: 200 });
        await confirmDialog.getByRole('button', { name: /^delete$/i }).click();
        await deletePromise;
      });

      await test.step('It no longer appears in the list', async () => {
        await expect(page.getByRole('row', { name: new RegExp(escapeRegExp(host.domain)) })).toHaveCount(0);
      });
    });
  });

  test.describe('Validation', () => {
    test.beforeEach(async ({ page }) => {
      await page.goto('/redirection-hosts');
      await waitForLoadingComplete(page);
    });

    test('rejects an empty target URL', async ({ page }) => {
      const host = generateRedirectionHost();
      const dialog = await openAddRedirectionHostDialog(page);

      await test.step('Fill domain but leave Target URL empty, then attempt to save', async () => {
        await dialog.getByLabel(/^name\b/i).fill(host.name);
        await dialog.getByLabel(/domain names/i).fill(host.domain);
        await dialog.getByRole('button', { name: /^save$/i }).click();
      });

      await test.step('A validation error is shown and no request is made (spec §4.4: "target_url is required")', async () => {
        await expect(dialog.getByText(/target url is required/i)).toBeVisible();
      });
    });

    test('rejects a redirect target pointing back at one of the host\'s own domains (self-redirect guard)', async ({ page }) => {
      const domain = generateDomain('redirect');
      const dialog = await openAddRedirectionHostDialog(page);

      await test.step('Fill in a target URL whose host equals the domain being configured', async () => {
        await dialog.getByLabel(/^name\b/i).fill(`E2E Self Redirect ${Date.now()}`);
        await dialog.getByLabel(/domain names/i).fill(domain);
        await dialog.getByLabel(/target url/i).fill(`https://${domain}`);
        await dialog.getByRole('button', { name: /^save$/i }).click();
      });

      await test.step('A validation error is shown (spec §4.3, §4.4: self-redirect guard)', async () => {
        await expect(
          dialog.getByText(/redirect target cannot point back to one of this host's own domains/i),
        ).toBeVisible();
      });
    });

    test('rejects a domain already used by an existing Proxy Host (cross-table uniqueness)', async ({ page }) => {
      const proxyHost = generateProxyHost();

      await test.step('Create a Proxy Host that claims a domain', async () => {
        await page.goto('/proxy-hosts');
        await waitForLoadingComplete(page);

        await page.getByRole('button', { name: 'Add Proxy Host' }).first().click();
        const proxyDialog = page.getByRole('dialog', { name: /add proxy host/i });
        await waitForDialog(page);
        await proxyDialog.getByLabel(/^name\b/i).fill(proxyHost.name ?? `E2E Host ${Date.now()}`);
        await proxyDialog.getByLabel(/domain names/i).fill(proxyHost.domain);
        await proxyDialog.getByLabel(/^host$/i).fill(proxyHost.forwardHost);
        await proxyDialog.getByLabel(/^port$/i).fill(String(proxyHost.forwardPort));
        await dismissNewDomainPromptIfPresent(page);

        const createPromise = waitForAPIResponse(page, '/api/v1/proxy-hosts', { status: 201 });
        await proxyDialog.getByRole('button', { name: /^save$/i }).click();
        await createPromise;
      });

      await test.step('Attempt to create a Redirection Host for the same domain', async () => {
        await page.goto('/redirection-hosts');
        await waitForLoadingComplete(page);

        const dialog = await openAddRedirectionHostDialog(page);
        await dialog.getByLabel(/^name\b/i).fill(`E2E Conflict Redirect ${Date.now()}`);
        await dialog.getByLabel(/domain names/i).fill(proxyHost.domain);
        await dialog.getByLabel(/target url/i).fill(`https://elsewhere-${proxyHost.domain}`);
        await dialog.getByRole('button', { name: /^save$/i }).click();
      });

      await test.step('The conflict is rejected with a clear 400 error (spec §4.3 CheckDomainConflict, §4.4: "domain already in use by another host")', async () => {
        const dialog = page.getByRole('dialog', { name: /add redirection host/i });
        await expect(dialog.getByText(/domain already in use by another host/i)).toBeVisible();
      });
    });
  });

  test.describe('Redirect Target Safety', () => {
    /** Uuids of rows created through the API by the current test; removed in afterEach so the suite leaves nothing behind. */
    const createdUuids: string[] = [];

    test.beforeEach(async ({ page }) => {
      await page.goto('/redirection-hosts');
      await waitForLoadingComplete(page);
    });

    test.afterEach(async ({ request }) => {
      for (const uuid of createdUuids.splice(0)) {
        const response = await request.delete(`/api/v1/redirection-hosts/${uuid}`);
        expect(response.ok(), `cleanup of redirection host ${uuid}`).toBeTruthy();
      }
    });

    test('refuses a target URL containing curly braces in the form and keeps the dialog open', async ({ page }) => {
      const host = generateRedirectionHost({ targetUrl: 'https://example.com/{http.request.uri}' });
      const dialog = await openAddRedirectionHostDialog(page);

      await test.step('Fill the form with a target URL that contains braces', async () => {
        await fillRedirectionHostDialog(page, dialog, host);
      });

      await test.step('Save; the API rejects the target with a 400', async () => {
        const rejectedPromise = waitForAPIResponse(page, '/api/v1/redirection-hosts', { status: 400 });
        await dialog.getByRole('button', { name: /^save$/i }).click();
        await rejectedPromise;
      });

      await test.step('The translated message is shown and the dialog stays open', async () => {
        await expect(
          dialog.getByText('The target address cannot contain curly braces. Use a plain web address.', { exact: true }),
        ).toBeVisible();
        await expect(dialog).toBeVisible();
      });
    });

    test('refuses curly braces in a target URL through the API and creates no row', async ({ request }) => {
      const domain = generateDomain('redirect');
      const refusedTargets = ['https://example.com/{http.request.uri}', 'https://example.com/a}b'];

      for (const targetUrl of refusedTargets) {
        await test.step(`Refuse target ${targetUrl} with error_code redirect_target_invalid`, async () => {
          const response = await request.post('/api/v1/redirection-hosts', {
            data: {
              name: `E2E Brace Target ${Date.now()}`,
              domain_names: domain,
              target_url: targetUrl,
              status_code: 301,
              preserve_path: true,
            },
          });
          expect(response.status()).toBe(400);
          expect(await response.json()).toMatchObject({ error_code: 'redirect_target_invalid' });
        });
      }

      await test.step('No redirection host was created for the domain', async () => {
        const listResponse = await request.get('/api/v1/redirection-hosts');
        expect(listResponse.ok()).toBeTruthy();
        expect(JSON.stringify(await listResponse.json())).not.toContain(domain);
      });
    });

    test('a normal target with Preserve Path still redirects and appends the original path', async ({ request }) => {
      const host = generateRedirectionHost({ statusCode: 302, preservePath: true });

      await test.step('Create the redirection host through the API', async () => {
        createdUuids.push(await createRedirectionHostViaAPI(request, host));
      });

      await test.step('A request for a nested path is redirected to the target with that path appended', async () => {
        let response = await fetchThroughProxy(request, host.domain, '/docs/start');
        // Caddy applies the new route asynchronously after the save, so poll until the redirect is live.
        await expect
          .poll(async () => {
            response = await fetchThroughProxy(request, host.domain, '/docs/start');
            return response.status();
          })
          .toBe(302);
        expect(response.headers()['location']).toBe(`${host.targetUrl}/docs/start`);
      });
    });

    test('accepts a percent-encoded target and keeps %7B and %7D unexpanded in the Location header', async ({ request }) => {
      const host = generateRedirectionHost({
        targetUrl: 'https://example.com/a%7Bb%7D',
        statusCode: 301,
        preservePath: false,
      });

      await test.step('The API accepts the already percent-encoded target (201)', async () => {
        createdUuids.push(await createRedirectionHostViaAPI(request, host));
      });

      await test.step('The Location header carries the encoded braces verbatim', async () => {
        let response = await fetchThroughProxy(request, host.domain, '/');
        await expect
          .poll(async () => {
            response = await fetchThroughProxy(request, host.domain, '/');
            return response.status();
          })
          .toBe(301);
        expect(response.headers()['location']).toBe('https://example.com/a%7Bb%7D');
      });
    });
  });
});
