/**
 * Proxy host locations and the checks run when a proxy host is saved.
 *
 * A proxy host can carry custom locations: each one routes a path prefix on the host to its own upstream. The host's
 * own upstream serves every other path. These specs save hosts with locations through the API and send requests
 * through the Caddy hop, so the routing is checked the way a visitor sees it:
 *
 * - each location answers with the body of its own upstream, and the rest of the host with the main upstream,
 * - a refused save from the form keeps the editor open with the message and raises no page error.
 *
 * The upstream compose services (see the compose files) answer every path with their marker in the body. Traffic
 * checks send requests to the Caddy proxy origin with an explicit Host header and redirects disabled, as
 * tests/core/proxy-host-path-prefix.spec.ts does.
 *
 * Hosts are created through `testData`, which namespaces the domain and cleans it up. Copies made from the list and
 * hosts created by a test's own POST are not tracked by `testData`, so they are deleted in `afterEach`.
 */

import { test, expect, loginUser } from '../fixtures/auth-fixtures';
import { caddyProxyOrigin, getAuthTokenFromPage } from '../utils/api-helpers';
import { waitForDialog, waitForLoadingComplete } from '../utils/wait-helpers';

import type { APIRequestContext, APIResponse, Locator, Page } from '@playwright/test';

/** Upstreams used by the host and its locations. Each one answers with its marker in the response body. */
const UPSTREAMS = {
  main: { host: 'upstream-main', port: 8080, marker: 'upstream-main' },
  deploy: { host: 'upstream-deploy', port: 8080, marker: 'upstream-deploy' },
  oauth: { host: 'upstream-oauth', port: 8080, marker: 'upstream-oauth' },
} as const;

/** Forward port error text the API returns for a port outside 1..65535. */
const PORT_RANGE_TEXT = 'invalid forward_port: must be between 1 and 65535';

/** Error text the mocked refusal carries back to the form. */
const REFUSED_SAVE_TEXT = 'Refused by the save path test';

/** Stored location as the API returns it. */
interface StoredLocation {
  uuid: string;
  path: string;
  forward_scheme: string;
  forward_host: string;
  forward_port: number;
}

/** Stored proxy host as the API returns it, with its locations. */
interface StoredProxyHost {
  uuid: string;
  domain_names: string;
  enabled: boolean;
  locations: StoredLocation[];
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

/** Waits until a request for `path` on `host` is answered by the expected upstream. */
async function expectServedBy(
  request: APIRequestContext,
  origin: string,
  host: string,
  path: string,
  upstream: { marker: string }
): Promise<void> {
  await expect
    .poll(
      async () => {
        const response = await fetchThroughProxy(request, origin, host, path);
        return response.status() === 200 && (await response.text()).includes(upstream.marker);
      },
      { timeout: 30_000, message: `${host}${path} should be served by ${upstream.marker}` }
    )
    .toBe(true);
}

/** Reads one stored host through the API. */
async function getHost(request: APIRequestContext, token: string, uuid: string): Promise<StoredProxyHost> {
  const response = await request.get(`/api/v1/proxy-hosts/${uuid}`, {
    headers: { Authorization: `Bearer ${token}` },
  });
  expect(response.ok(), await response.text()).toBeTruthy();
  return (await response.json()) as StoredProxyHost;
}

/** Lists every stored host through the API. */
async function listHosts(request: APIRequestContext, token: string): Promise<StoredProxyHost[]> {
  const response = await request.get('/api/v1/proxy-hosts', { headers: { Authorization: `Bearer ${token}` } });
  expect(response.ok(), await response.text()).toBeTruthy();
  return (await response.json()) as StoredProxyHost[];
}

/** Sends a create request for a host and returns the raw response. */
async function postHost(request: APIRequestContext, token: string, data: Record<string, unknown>): Promise<APIResponse> {
  return request.post('/api/v1/proxy-hosts', {
    data,
    headers: { Authorization: `Bearer ${token}` },
  });
}

/** Sends an update for a host and returns the raw response. */
async function putHost(
  request: APIRequestContext,
  token: string,
  uuid: string,
  data: Record<string, unknown>
): Promise<APIResponse> {
  return request.put(`/api/v1/proxy-hosts/${uuid}`, {
    data,
    headers: { Authorization: `Bearer ${token}` },
  });
}

/** Row of the proxy host list for one domain. The exact link match keeps `copy.<domain>` rows apart. */
function hostRow(page: Page, domain: string): Locator {
  return page.getByRole('row').filter({ has: page.getByRole('link', { name: domain, exact: true }) });
}

/** Locations as the stored host lists them, sorted by path, for comparisons that ignore order. */
function locationSummary(locations: StoredLocation[]): Array<Pick<StoredLocation, 'path' | 'forward_host' | 'forward_port'>> {
  return locations
    .map(({ path, forward_host, forward_port }) => ({ path, forward_host, forward_port }))
    .sort((a, b) => a.path.localeCompare(b.path));
}

test.describe('Proxy host locations saved with the host', () => {
  let hostUuid = '';
  let hostDomain = '';
  let storedLocations: StoredLocation[] = [];
  /** Hosts created by a test's own POST or by a list duplicate, removed in `afterEach`. */
  let untrackedHostUuids: string[] = [];

  test.beforeEach(async ({ page, adminUser, testData }) => {
    untrackedHostUuids = [];
    await loginUser(page, adminUser);
    await waitForLoadingComplete(page);

    const host = await testData.createProxyHost({
      domain: `save-path-${Date.now()}.example.test`,
      forwardHost: UPSTREAMS.main.host,
      forwardPort: UPSTREAMS.main.port,
      name: 'Save path host',
      locations: [
        { path: '/one', forwardHost: UPSTREAMS.deploy.host, forwardPort: UPSTREAMS.deploy.port },
        { path: '/two', forwardHost: UPSTREAMS.oauth.host, forwardPort: UPSTREAMS.oauth.port },
      ],
    });
    hostUuid = host.id;
    hostDomain = host.domain;

    const token = await getAuthTokenFromPage(page);
    storedLocations = (await getHost(page.request, token, hostUuid)).locations;
  });

  test.afterEach(async ({ page }) => {
    const token = await getAuthTokenFromPage(page);
    for (const uuid of untrackedHostUuids.splice(0)) {
      const deleted = await page.request.delete(`/api/v1/proxy-hosts/${uuid}`, {
        headers: { Authorization: `Bearer ${token}` },
      });
      expect(deleted.ok(), await deleted.text()).toBeTruthy();
    }
  });

  test('each location answers with its own upstream and the host serves the other paths', async ({ page }) => {
    const origin = caddyProxyOrigin(page);

    await test.step('The stored host lists both locations with their forward targets', async () => {
      expect(locationSummary(storedLocations)).toEqual([
        { path: '/one', forward_host: UPSTREAMS.deploy.host, forward_port: UPSTREAMS.deploy.port },
        { path: '/two', forward_host: UPSTREAMS.oauth.host, forward_port: UPSTREAMS.oauth.port },
      ]);
    });

    await test.step('/one is answered by its location upstream', async () => {
      await expectServedBy(page.request, origin, hostDomain, '/one', UPSTREAMS.deploy);
    });

    await test.step('/two is answered by its location upstream', async () => {
      await expectServedBy(page.request, origin, hostDomain, '/two', UPSTREAMS.oauth);
    });

    await test.step('Other paths are answered by the host upstream', async () => {
      await expectServedBy(page.request, origin, hostDomain, '/', UPSTREAMS.main);
    });
  });

  test('a refused save keeps the editor open with the message and raises no page error', async ({ page }) => {
    const pageErrors: Error[] = [];
    page.on('pageerror', (error) => pageErrors.push(error));

    await test.step('Open the editor for the host', async () => {
      await page.goto('/proxy-hosts');
      await waitForLoadingComplete(page);
      await hostRow(page, hostDomain).getByRole('button', { name: /^Edit proxy host/ }).click();
    });

    const dialog = await waitForDialog(page);

    await test.step('The API refuses the update', async () => {
      await page.route(`**/api/v1/proxy-hosts/${hostUuid}`, async (route) => {
        if (route.request().method() !== 'PUT') {
          await route.continue();
          return;
        }
        await route.fulfill({
          status: 400,
          contentType: 'application/json',
          body: JSON.stringify({ error: REFUSED_SAVE_TEXT }),
        });
      });
      await dialog.getByRole('button', { name: 'Save', exact: true }).click();
    });

    await test.step('The message is shown and the editor stays open', async () => {
      await expect(dialog.getByRole('alert').filter({ hasText: REFUSED_SAVE_TEXT })).toBeVisible();
      await expect(dialog).toBeVisible();
    });

    await test.step('No page error was raised', async () => {
      expect(pageErrors.map((error) => error.message)).toEqual([]);
    });

    await page.unroute(`**/api/v1/proxy-hosts/${hostUuid}`);
  });

  test('a duplicate of the host keeps both locations as stored', async ({ page }) => {
    await test.step('Duplicate the host from its list row', async () => {
      await page.goto('/proxy-hosts');
      await waitForLoadingComplete(page);
      await hostRow(page, hostDomain).getByRole('button', { name: /^Actions for proxy host/ }).click();
      await page.getByRole('menuitem', { name: 'Duplicate', exact: true }).click();
    });

    await test.step('The copy has the same locations as the source host', async () => {
      const token = await getAuthTokenFromPage(page);
      const copyDomain = `copy.${hostDomain}`;

      await expect
        .poll(async () => {
          const copy = (await listHosts(page.request, token)).find((host) => host.domain_names === copyDomain);
          return copy ? locationSummary(copy.locations) : [];
        })
        .toEqual(locationSummary(storedLocations));

      const copy = (await listHosts(page.request, token)).find((host) => host.domain_names === copyDomain);
      if (copy) {
        untrackedHostUuids.push(copy.uuid);
      }
    });
  });

  test.fixme('an update that changes, removes and adds locations saves the new set and routes it', async ({ page }) => {
    const origin = caddyProxyOrigin(page);
    const token = await getAuthTokenFromPage(page);
    const one = storedLocations.find((location) => location.path === '/one');
    expect(one).toBeDefined();

    await test.step('Save /one as /uno, drop /two and add /three', async () => {
      const response = await putHost(page.request, token, hostUuid, {
        locations: [
          {
            uuid: one?.uuid,
            path: '/uno',
            forward_scheme: 'http',
            forward_host: UPSTREAMS.deploy.host,
            forward_port: UPSTREAMS.deploy.port,
          },
          {
            path: '/three',
            forward_scheme: 'http',
            forward_host: UPSTREAMS.oauth.host,
            forward_port: UPSTREAMS.oauth.port,
          },
        ],
      });
      expect(response.ok(), await response.text()).toBeTruthy();
    });

    await test.step('The stored set is the new set, and /uno keeps its uuid', async () => {
      const updated = await getHost(page.request, token, hostUuid);
      expect(locationSummary(updated.locations)).toEqual([
        { path: '/three', forward_host: UPSTREAMS.oauth.host, forward_port: UPSTREAMS.oauth.port },
        { path: '/uno', forward_host: UPSTREAMS.deploy.host, forward_port: UPSTREAMS.deploy.port },
      ]);
      expect(updated.locations.find((location) => location.path === '/uno')?.uuid).toBe(one?.uuid);
    });

    await test.step('/uno and /three are answered by their upstreams', async () => {
      await expectServedBy(page.request, origin, hostDomain, '/uno', UPSTREAMS.deploy);
      await expectServedBy(page.request, origin, hostDomain, '/three', UPSTREAMS.oauth);
    });

    await test.step('/two falls back to the host upstream', async () => {
      await expectServedBy(page.request, origin, hostDomain, '/two', UPSTREAMS.main);
    });
  });

  test.fixme('turning the host off and on again keeps its locations', async ({ page }) => {
    const token = await getAuthTokenFromPage(page);

    await test.step('Turn the host off', async () => {
      const response = await putHost(page.request, token, hostUuid, { enabled: false });
      expect(response.ok(), await response.text()).toBeTruthy();
      expect(locationSummary((await getHost(page.request, token, hostUuid)).locations)).toEqual(
        locationSummary(storedLocations)
      );
    });

    await test.step('Turn the host on', async () => {
      const response = await putHost(page.request, token, hostUuid, { enabled: true });
      expect(response.ok(), await response.text()).toBeTruthy();
      const stored = await getHost(page.request, token, hostUuid);
      expect(stored.enabled).toBe(true);
      expect(stored.locations.map((location) => location.uuid).sort()).toEqual(
        storedLocations.map((location) => location.uuid).sort()
      );
    });
  });

  test.fixme('a create with a forward host that carries a port is refused', async ({ page }) => {
    const token = await getAuthTokenFromPage(page);

    await test.step('Send the create with forward_host upstream-echo:abc', async () => {
      const response = await postHost(page.request, token, {
        domain_names: `save-path-port-${Date.now()}.example.test`,
        forward_host: 'upstream-echo:abc',
        forward_port: UPSTREAMS.main.port,
        forward_scheme: 'http',
        enabled: true,
      });
      expect(response.status()).toBe(400);
    });
  });

  test.fixme('a create with forward port 0 is refused with the port range text', async ({ page }) => {
    const token = await getAuthTokenFromPage(page);

    await test.step('Send the create with forward_port 0', async () => {
      const response = await postHost(page.request, token, {
        domain_names: `save-path-zero-${Date.now()}.example.test`,
        forward_host: UPSTREAMS.main.host,
        forward_port: 0,
        forward_scheme: 'http',
        enabled: true,
      });
      expect(response.status()).toBe(400);
      expect(await response.text()).toContain(PORT_RANGE_TEXT);
    });
  });

  test.fixme('a location path without a leading slash is refused', async ({ page }) => {
    const token = await getAuthTokenFromPage(page);

    await test.step('Send a create with the location path api', async () => {
      const response = await postHost(page.request, token, {
        domain_names: `save-path-bad-location-${Date.now()}.example.test`,
        forward_host: UPSTREAMS.main.host,
        forward_port: UPSTREAMS.main.port,
        forward_scheme: 'http',
        enabled: true,
        locations: [{ path: 'api', forward_host: UPSTREAMS.deploy.host, forward_port: UPSTREAMS.deploy.port }],
      });
      expect(response.status()).toBe(400);
    });
  });

  test.fixme('a location path with a trailing slash is stored without it', async ({ page }) => {
    const token = await getAuthTokenFromPage(page);
    const domain = `save-path-slash-${Date.now()}.example.test`;

    await test.step('Create a host with the location path /api/', async () => {
      const response = await postHost(page.request, token, {
        domain_names: domain,
        forward_host: UPSTREAMS.main.host,
        forward_port: UPSTREAMS.main.port,
        forward_scheme: 'http',
        enabled: true,
        locations: [{ path: '/api/', forward_host: UPSTREAMS.deploy.host, forward_port: UPSTREAMS.deploy.port }],
      });
      expect(response.ok(), await response.text()).toBeTruthy();
      const created = (await response.json()) as StoredProxyHost;
      untrackedHostUuids.push(created.uuid);
    });

    await test.step('The stored location path is /api', async () => {
      const hosts = await listHosts(page.request, token);
      const created = hosts.find((host) => host.domain_names === domain);
      expect(created?.locations.map((location) => location.path)).toEqual(['/api']);
    });
  });
});
