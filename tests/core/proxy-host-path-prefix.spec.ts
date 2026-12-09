/**
 * Path-prefix routing for proxy hosts (GitHub #2222).
 *
 * A proxy host can carry an optional Path (for example `/deploy`). It then serves only requests
 * whose path is that prefix or lies under it (`/deploy` and `/deploy/...`, not `/deployment`), while
 * the host without a path keeps serving the rest of the domain. The issue's case: a main host on
 * `site.example.com`, plus `site.example.com/deploy` (webhook) and `site.example.com/oauth`
 * (OAuth callback), each routed to its own upstream.
 *
 * Every test here is `test.fixme`. The behavior is not implemented yet. The specs encode the target
 * behavior for GitHub #2222 (path validation, uniqueness, routing precedence, and inherited security
 * settings on create), so Commits 2-6 have a target. Commit 7 removes `test.fixme` once the feature lands.
 *
 * Traffic checks send requests to the Caddy proxy origin with an explicit Host header and redirects
 * disabled, as tests/core/proxy-host-forward-auth.spec.ts does. The browser is used only for the
 * proxy host form and list. Route assertions need one upstream per host. The compose upstreams named
 * below are a Commit 7 wiring task; the assertions rely on each upstream answering with its marker.
 *
 * Locators are provisional, following the proxy host form's expected labels for this feature. Commit 6
 * confirms them against the rendered form and this spec is updated if they differ.
 */

import { test, expect, loginUser } from '../fixtures/auth-fixtures';
import { caddyProxyOrigin, getAuthTokenFromPage } from '../utils/api-helpers';
import { waitForDialog, waitForLoadingComplete } from '../utils/wait-helpers';

import type { APIRequestContext, APIResponse, Locator, Page } from '@playwright/test';

/** Upstream each host forwards to. Each one answers with its marker in the response body. */
const UPSTREAMS = {
  main: { host: 'upstream-main', port: 8080, marker: 'upstream-main' },
  deploy: { host: 'upstream-deploy', port: 8080, marker: 'upstream-deploy' },
  oauth: { host: 'upstream-oauth', port: 8080, marker: 'upstream-oauth' },
} as const;

/** Fixed error texts the server returns (plan section 3.2). The UI copy is checked in Commit 6. */
const SERVER_ERRORS = {
  domainAndPathTaken: /already used by another proxy host/i,
  domainExists: /domain already exists/i,
} as const;

/** Invalid Path values and the rule each one breaks (plan section 3.2, sentinel errors). */
const INVALID_PATHS: ReadonlyArray<{ rule: string; path: string }> = [
  { rule: 'has no leading slash', path: 'deploy' },
  { rule: 'contains a percent-encoded character', path: '/deploy%2Fwebhook' },
  { rule: 'contains a query string', path: '/deploy?token=1' },
  { rule: 'contains a fragment', path: '/deploy#section' },
  { rule: 'contains a scheme and host', path: 'https://example.test/deploy' },
  { rule: 'contains an empty segment', path: '/deploy//webhook' },
  { rule: 'contains a dot-dot segment', path: '/deploy/../oauth' },
  { rule: 'is longer than 256 characters', path: `/${'a'.repeat(256)}` },
  { rule: 'is under Charon\'s emergency reset path', path: '/emergency/security-reset' },
];

/** Opens the Add Proxy Host form and returns its dialog. */
async function openNewProxyHostForm(page: Page): Promise<Locator> {
  await page.getByRole('button', { name: /add.*proxy.*host/i }).first().click();
  return waitForDialog(page);
}

/** Fills the host form fields the specs need. The Path field is set only when `path` is given. */
async function fillHostForm(
  dialog: Locator,
  fields: { domain: string; forwardHost: string; forwardPort: number; path?: string }
): Promise<void> {
  await dialog.getByLabel(/domain names/i).fill(fields.domain);
  await dialog.getByLabel(/forward host/i).fill(fields.forwardHost);
  await dialog.getByLabel(/forward port/i).fill(String(fields.forwardPort));
  if (fields.path !== undefined) {
    await dialog.getByLabel('Path (optional)').fill(fields.path);
  }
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

/** Host fields this spec reads from the API. `path_prefix` and `forward_auth_enabled` are new in #2222. */
interface StoredProxyHost {
  uuid: string;
  domain_names: string;
  path_prefix: string;
  forward_auth_enabled: boolean;
  enabled: boolean;
}

/** Creates a host through the API with a path prefix, for specs where the UI write is not under test. */
async function createPathHostViaApi(
  request: APIRequestContext,
  token: string,
  host: { domain: string; forwardHost: string; forwardPort: number; pathPrefix: string }
): Promise<StoredProxyHost> {
  const response = await request.post('/api/v1/proxy-hosts', {
    data: {
      domain_names: host.domain,
      forward_host: host.forwardHost,
      forward_port: host.forwardPort,
      path_prefix: host.pathPrefix,
      enabled: true,
    },
    headers: { Authorization: `Bearer ${token}` },
  });
  expect(response.ok(), await response.text()).toBeTruthy();
  return (await response.json()) as StoredProxyHost;
}

/** Sets fields on a stored host through the API (PUT with only the given fields). */
async function patchHostViaApi(
  request: APIRequestContext,
  token: string,
  uuid: string,
  data: Record<string, unknown>
): Promise<void> {
  const response = await request.put(`/api/v1/proxy-hosts/${uuid}`, {
    data,
    headers: { Authorization: `Bearer ${token}` },
  });
  expect(response.ok(), await response.text()).toBeTruthy();
}

/** Lists every stored proxy host through the API. */
async function listHostsViaApi(request: APIRequestContext, token: string): Promise<StoredProxyHost[]> {
  const response = await request.get('/api/v1/proxy-hosts', {
    headers: { Authorization: `Bearer ${token}` },
  });
  expect(response.ok()).toBeTruthy();
  return (await response.json()) as StoredProxyHost[];
}

test.describe('Proxy host path prefix routing (#2222)', () => {
  test.beforeEach(async ({ page, adminUser }) => {
    await loginUser(page, adminUser);
    await page.goto('/proxy-hosts');
    await waitForLoadingComplete(page);
  });

  test.describe('Creating path-prefixed hosts', () => {
    test.fixme('creates a /deploy host next to a host-only host on the same domain', async ({ page, testData }) => {
      const { domain } = await testData.createProxyHost({
        domain: 'site.example.test',
        forwardHost: UPSTREAMS.main.host,
        forwardPort: UPSTREAMS.main.port,
        name: 'Main site',
      });

      await test.step('Open the form and enter the host-only domain with a /deploy path', async () => {
        const dialog = await openNewProxyHostForm(page);
        await fillHostForm(dialog, {
          domain,
          forwardHost: UPSTREAMS.deploy.host,
          forwardPort: UPSTREAMS.deploy.port,
          path: '/deploy',
        });
        await dialog.getByRole('button', { name: 'Save', exact: true }).click();
      });

      await test.step('Save succeeds with no conflict message', async () => {
        await expect(page.getByRole('alert')).toHaveCount(0);
        await expect(page.getByRole('dialog')).toHaveCount(0);
      });

      await test.step('The list shows both hosts, with the path included in the path host label', async () => {
        await expect(page.getByRole('table').getByText(`${domain}/deploy`)).toBeVisible();
        await expect(page.getByRole('table').getByText(domain, { exact: true })).toBeVisible();
      });
    });

    test.fixme('creates /deploy and /oauth hosts on the same domain and both save', async ({ page, testData }) => {
      const { domain } = await testData.createProxyHost({
        domain: 'oauth.example.test',
        forwardHost: UPSTREAMS.main.host,
        forwardPort: UPSTREAMS.main.port,
      });

      await test.step('Create the /deploy host', async () => {
        const dialog = await openNewProxyHostForm(page);
        await fillHostForm(dialog, {
          domain,
          forwardHost: UPSTREAMS.deploy.host,
          forwardPort: UPSTREAMS.deploy.port,
          path: '/deploy',
        });
        await dialog.getByRole('button', { name: 'Save', exact: true }).click();
        await expect(page.getByRole('dialog')).toHaveCount(0);
      });

      await test.step('Create the /oauth host', async () => {
        const dialog = await openNewProxyHostForm(page);
        await fillHostForm(dialog, {
          domain,
          forwardHost: UPSTREAMS.oauth.host,
          forwardPort: UPSTREAMS.oauth.port,
          path: '/oauth',
        });
        await dialog.getByRole('button', { name: 'Save', exact: true }).click();
        await expect(page.getByRole('dialog')).toHaveCount(0);
      });

      await test.step('The list shows the main host and both path hosts', async () => {
        const table = page.getByRole('table');
        await expect(table.getByText(`${domain}/deploy`)).toBeVisible();
        await expect(table.getByText(`${domain}/oauth`)).toBeVisible();
        await expect(table.getByText(domain, { exact: true })).toBeVisible();
      });
    });

    test.fixme('rejects a second host with the same domain and the same path', async ({ page, request, testData }) => {
      const { domain } = await testData.createProxyHost({
        domain: 'dup.example.test',
        forwardHost: UPSTREAMS.deploy.host,
        forwardPort: UPSTREAMS.deploy.port,
      });
      // Path host created through the API so the duplicate attempt is the only UI write under test
      const token = await getAuthTokenFromPage(page);
      await createPathHostViaApi(request, token, {
        domain,
        forwardHost: UPSTREAMS.deploy.host,
        forwardPort: UPSTREAMS.deploy.port,
        pathPrefix: '/deploy',
      });

      await test.step('Try to save another host with the same domain and /deploy', async () => {
        const dialog = await openNewProxyHostForm(page);
        await fillHostForm(dialog, {
          domain,
          forwardHost: UPSTREAMS.oauth.host,
          forwardPort: UPSTREAMS.oauth.port,
          path: '/deploy',
        });
        await dialog.getByRole('button', { name: 'Save', exact: true }).click();
      });

      await test.step('The save is refused with the domain-and-path message and the dialog stays open', async () => {
        await expect(page.getByRole('alert')).toContainText(SERVER_ERRORS.domainAndPathTaken);
        await expect(page.getByRole('dialog')).toBeVisible();
      });
    });

    test.fixme('rejects a duplicate domain and path even when the existing host is disabled', async ({ page, request, testData }) => {
      const { domain } = await testData.createProxyHost({
        domain: 'disabled-dup.example.test',
        forwardHost: UPSTREAMS.deploy.host,
        forwardPort: UPSTREAMS.deploy.port,
      });
      const token = await getAuthTokenFromPage(page);

      await test.step('Create /deploy and then disable it', async () => {
        const created = await createPathHostViaApi(request, token, {
          domain,
          forwardHost: UPSTREAMS.deploy.host,
          forwardPort: UPSTREAMS.deploy.port,
          pathPrefix: '/deploy',
        });
        await patchHostViaApi(request, token, created.uuid, { enabled: false });
      });

      await test.step('A new enabled host with the same domain and /deploy is refused', async () => {
        const dialog = await openNewProxyHostForm(page);
        await fillHostForm(dialog, {
          domain,
          forwardHost: UPSTREAMS.oauth.host,
          forwardPort: UPSTREAMS.oauth.port,
          path: '/deploy',
        });
        await dialog.getByRole('button', { name: 'Save', exact: true }).click();
        await expect(page.getByRole('alert')).toContainText(SERVER_ERRORS.domainAndPathTaken);
      });
    });

    test.fixme('leaving Path empty creates a host-only host exactly as before', async ({ page, request, testData }) => {
      const { domain } = await testData.createProxyHost({
        domain: 'plain.example.test',
        forwardHost: UPSTREAMS.main.host,
        forwardPort: UPSTREAMS.main.port,
      });

      await test.step('Save a second host on the domain with the Path field left empty', async () => {
        const dialog = await openNewProxyHostForm(page);
        await fillHostForm(dialog, {
          domain,
          forwardHost: UPSTREAMS.oauth.host,
          forwardPort: UPSTREAMS.oauth.port,
          path: '',
        });
        await dialog.getByRole('button', { name: 'Save', exact: true }).click();
        // A second host-only host on the same domain is still refused, as it is today
        await expect(page.getByRole('alert')).toContainText(SERVER_ERRORS.domainExists);
      });

      await test.step('The stored path_prefix is empty for the existing host-only host', async () => {
        const hosts = await listHostsViaApi(request, await getAuthTokenFromPage(page));
        const host = hosts.find((h) => h.domain_names === domain);
        expect(host?.path_prefix).toBe('');
      });
    });

    test.fixme('the Path field is a labelled textbox in the form accessibility tree', async ({ page, testData }) => {
      const { domain } = await testData.createProxyHost({
        domain: 'a11y-path.example.test',
        forwardHost: UPSTREAMS.main.host,
        forwardPort: UPSTREAMS.main.port,
      });

      await test.step('Open the form for the same domain', async () => {
        const dialog = await openNewProxyHostForm(page);
        await dialog.getByLabel(/domain names/i).fill(domain);
      });

      await test.step('The Path textbox sits next to Domain Names with its accessible name', async () => {
        await expect(page.getByRole('dialog')).toMatchAriaSnapshot(`
          - dialog:
            - textbox "Path (optional)"
        `);
      });
    });
  });

  test.describe('Path field validation', () => {
    for (const { rule, path } of INVALID_PATHS) {
      test.fixme(`rejects a Path that ${rule}`, async ({ page }) => {
        const dialog = await openNewProxyHostForm(page);

        await test.step('Fill the required fields, so only the Path rule can block Save', async () => {
          await dialog.getByLabel(/^Name/).fill('Path check');
          await fillHostForm(dialog, { domain: 'path-validation.example.test', forwardHost: UPSTREAMS.main.host, forwardPort: UPSTREAMS.main.port });
        });

        await test.step('Enter the invalid path and leave the field', async () => {
          await dialog.getByLabel('Path (optional)').fill(path);
          await dialog.getByLabel('Path (optional)').blur();
        });

        await test.step('The field shows an inline error and is marked invalid', async () => {
          await expect(dialog.getByRole('alert')).toBeVisible();
          await expect(dialog.getByLabel('Path (optional)')).toHaveAttribute('aria-invalid', 'true');
        });

        await test.step('Save is blocked and the field receives focus', async () => {
          await dialog.getByRole('button', { name: 'Save', exact: true }).click();
          await expect(dialog).toBeVisible();
          await expect(dialog.getByLabel('Path (optional)')).toBeFocused();
        });
      });
    }

    test.fixme('accepts a well-formed Path such as /deploy without an inline error', async ({ page }) => {
      const dialog = await openNewProxyHostForm(page);

      await test.step('Enter a valid path and leave the field', async () => {
        await dialog.getByLabel('Path (optional)').fill('/deploy/v1');
        await dialog.getByLabel('Path (optional)').blur();
      });

      await test.step('No inline error is shown and the field is not invalid', async () => {
        await expect(dialog.getByRole('alert')).toHaveCount(0);
        await expect(dialog.getByLabel('Path (optional)')).not.toHaveAttribute('aria-invalid', 'true');
      });
    });
  });

  test.describe('Request routing by path', () => {
    test.fixme('requests to /deploy and /deploy/anything reach the path host upstream, and / reaches the main host', async ({ page, request, testData }) => {
      const main = await testData.createProxyHost({
        domain: 'route-main.example.test',
        forwardHost: UPSTREAMS.main.host,
        forwardPort: UPSTREAMS.main.port,
      });
      await testData.createProxyHost({
        domain: 'route-main.example.test',
        forwardHost: UPSTREAMS.deploy.host,
        forwardPort: UPSTREAMS.deploy.port,
        pathPrefix: '/deploy',
      });
      const origin = caddyProxyOrigin(page);

      await test.step('/deploy reaches the deploy upstream', async () => {
        await expectServedBy(await fetchThroughProxy(request, origin, main.domain, '/deploy'), UPSTREAMS.deploy);
      });

      await test.step('/deploy/anything reaches the deploy upstream', async () => {
        await expectServedBy(
          await fetchThroughProxy(request, origin, main.domain, '/deploy/anything/here'),
          UPSTREAMS.deploy
        );
      });

      await test.step('The domain root reaches the main host upstream', async () => {
        await expectServedBy(await fetchThroughProxy(request, origin, main.domain, '/'), UPSTREAMS.main);
      });
    });

    test.fixme('a path that only shares the prefix text does not match the path host', async ({ page, request, testData }) => {
      const main = await testData.createProxyHost({
        domain: 'route-boundary.example.test',
        forwardHost: UPSTREAMS.main.host,
        forwardPort: UPSTREAMS.main.port,
      });
      await testData.createProxyHost({
        domain: 'route-boundary.example.test',
        forwardHost: UPSTREAMS.deploy.host,
        forwardPort: UPSTREAMS.deploy.port,
        pathPrefix: '/deploy',
      });
      const origin = caddyProxyOrigin(page);

      await test.step('/deployment is a different segment and goes to the main host', async () => {
        await expectServedBy(await fetchThroughProxy(request, origin, main.domain, '/deployment'), UPSTREAMS.main);
      });

      await test.step('Other paths go to the main host', async () => {
        await expectServedBy(await fetchThroughProxy(request, origin, main.domain, '/other/page'), UPSTREAMS.main);
      });
    });

    test.fixme('the path match is case-insensitive, so /DEPLOY reaches the /deploy host', async ({ page, request, testData }) => {
      // Caddy's path matcher is case-insensitive (plan section 2.5); the stored prefix is lower-cased
      const main = await testData.createProxyHost({
        domain: 'route-case.example.test',
        forwardHost: UPSTREAMS.main.host,
        forwardPort: UPSTREAMS.main.port,
      });
      await testData.createProxyHost({
        domain: 'route-case.example.test',
        forwardHost: UPSTREAMS.deploy.host,
        forwardPort: UPSTREAMS.deploy.port,
        pathPrefix: '/deploy',
      });

      await expectServedBy(
        await fetchThroughProxy(request, caddyProxyOrigin(page), main.domain, '/DEPLOY/hook'),
        UPSTREAMS.deploy
      );
    });

    test.fixme('two path hosts on one domain route independently, and the main host still serves the rest', async ({ page, request, testData }) => {
      const main = await testData.createProxyHost({
        domain: 'route-two.example.test',
        forwardHost: UPSTREAMS.main.host,
        forwardPort: UPSTREAMS.main.port,
      });
      await testData.createProxyHost({
        domain: 'route-two.example.test',
        forwardHost: UPSTREAMS.deploy.host,
        forwardPort: UPSTREAMS.deploy.port,
        pathPrefix: '/deploy',
      });
      await testData.createProxyHost({
        domain: 'route-two.example.test',
        forwardHost: UPSTREAMS.oauth.host,
        forwardPort: UPSTREAMS.oauth.port,
        pathPrefix: '/oauth',
      });
      const origin = caddyProxyOrigin(page);

      await test.step('/deploy goes to the deploy upstream', async () => {
        await expectServedBy(await fetchThroughProxy(request, origin, main.domain, '/deploy/hook'), UPSTREAMS.deploy);
      });

      await test.step('/oauth/callback goes to the oauth upstream', async () => {
        await expectServedBy(
          await fetchThroughProxy(request, origin, main.domain, '/oauth/callback'),
          UPSTREAMS.oauth
        );
      });

      await test.step('The domain root still goes to the main host upstream', async () => {
        await expectServedBy(await fetchThroughProxy(request, origin, main.domain, '/'), UPSTREAMS.main);
      });
    });
  });

  test.describe('Inherited protections and passive notes', () => {
    test.fixme('a new path host copies the main host sign-in gateway and exploit blocking on create', async ({ page, request, testData }) => {
      const main = await testData.createProxyHost({
        domain: 'inherit.example.test',
        forwardHost: UPSTREAMS.main.host,
        forwardPort: UPSTREAMS.main.port,
        name: 'Protected main',
      });
      const token = await getAuthTokenFromPage(page);

      await test.step('Turn on the protections on the main host', async () => {
        await patchHostViaApi(request, token, main.id, { forward_auth_enabled: true, block_exploits: true });
      });

      await test.step('Enter the same domain and a path in a new host form', async () => {
        const dialog = await openNewProxyHostForm(page);
        await dialog.getByLabel(/domain names/i).fill(main.domain);
        await dialog.getByLabel('Path (optional)').fill('/deploy');
      });

      await test.step('The sign-in gateway and exploit blocking switches are prefilled on', async () => {
        const dialog = page.getByRole('dialog');
        await expect(dialog.getByRole('checkbox', { name: /require charon sign-in/i })).toBeChecked();
        await expect(dialog.getByRole('checkbox', { name: /block exploits/i })).toBeChecked();
      });

      await test.step('The HTTPS note names the main host, and no protection is left to report', async () => {
        const dialog = page.getByRole('dialog');
        await expect(dialog.getByText(/https for this domain is taken from the main host/i)).toBeVisible();
        await expect(dialog.getByText(/the main host uses/i)).toHaveCount(0);
      });
    });

    test.fixme('the sign-in gateway of a path host can be turned off, and the note then lists it as missing', async ({ page, request, testData }) => {
      const main = await testData.createProxyHost({
        domain: 'gateway-off.example.test',
        forwardHost: UPSTREAMS.main.host,
        forwardPort: UPSTREAMS.main.port,
      });
      const token = await getAuthTokenFromPage(page);
      await patchHostViaApi(request, token, main.id, { forward_auth_enabled: true });

      await test.step('Create /oauth on the domain, so the gateway is prefilled on', async () => {
        const dialog = await openNewProxyHostForm(page);
        await fillHostForm(dialog, {
          domain: main.domain,
          forwardHost: UPSTREAMS.oauth.host,
          forwardPort: UPSTREAMS.oauth.port,
          path: '/oauth',
        });
        await dialog.getByRole('button', { name: 'Save', exact: true }).click();
        await expect(page.getByRole('dialog')).toHaveCount(0);
      });

      await test.step('Open the /oauth host and turn the sign-in gateway off for the GitHub callback', async () => {
        await page.getByRole('table').getByText(`${main.domain}/oauth`).click();
        const dialog = await waitForDialog(page);
        const gateway = dialog.getByRole('checkbox', { name: /require charon sign-in/i });
        await gateway.click();
        await expect(gateway).not.toBeChecked();
        await expect(dialog.getByText(/the main host uses the sign-in gateway/i)).toBeVisible();
        await dialog.getByRole('button', { name: 'Save', exact: true }).click();
        await expect(page.getByRole('dialog')).toHaveCount(0);
      });

      await test.step('The stored host has the gateway off, so the callback is not sent to sign-in', async () => {
        const hosts = await listHostsViaApi(request, token);
        const oauthHost = hosts.find((h) => h.path_prefix === '/oauth');
        expect(oauthHost?.forward_auth_enabled).toBe(false);
      });
    });

    test.fixme('the HTTPS note names the main host that owns the certificate for a path host', async ({ page, testData }) => {
      const main = await testData.createProxyHost({
        domain: 'https-note.example.test',
        forwardHost: UPSTREAMS.main.host,
        forwardPort: UPSTREAMS.main.port,
        name: 'Owner site',
      });

      await test.step('Enter the domain and a path in a new host form', async () => {
        const dialog = await openNewProxyHostForm(page);
        await dialog.getByLabel(/domain names/i).fill(main.domain);
        await dialog.getByLabel('Path (optional)').fill('/deploy');
      });

      await test.step('The passive note names the main host as the HTTPS owner', async () => {
        await expect(page.getByRole('dialog').getByText(/https for this domain is taken from the main host/i)).toBeVisible();
      });
    });

    test.fixme('editing an existing path host does not prefill protections from the main host', async ({ page, request, testData }) => {
      const main = await testData.createProxyHost({
        domain: 'no-prefill-edit.example.test',
        forwardHost: UPSTREAMS.main.host,
        forwardPort: UPSTREAMS.main.port,
      });
      const token = await getAuthTokenFromPage(page);
      const pathHost = await createPathHostViaApi(request, token, {
        domain: main.domain,
        forwardHost: UPSTREAMS.deploy.host,
        forwardPort: UPSTREAMS.deploy.port,
        pathPrefix: '/deploy',
      });

      await test.step('Protect the main host after the path host already exists', async () => {
        await patchHostViaApi(request, token, main.id, { forward_auth_enabled: true });
      });

      await test.step('Open the existing path host for edit and leave it unchanged', async () => {
        await page.getByRole('table').getByText(`${main.domain}/deploy`).click();
        const dialog = await waitForDialog(page);
        // Edits never prefill, so the gateway stays off on the existing path host
        await expect(dialog.getByRole('checkbox', { name: /require charon sign-in/i })).not.toBeChecked();
      });

      await test.step('The stored path host keeps its own forward auth value', async () => {
        const hosts = await listHostsViaApi(request, token);
        const stored = hosts.find((h) => h.uuid === pathHost.uuid);
        expect(stored?.forward_auth_enabled).toBe(false);
      });
    });
  });
});
