/**
 * Proxy host request filter (the "Block Exploits" option).
 *
 * A proxy host with the option on answers requests whose path, query, method or user agent match a fixed set of
 * common probe patterns with 403 Forbidden, before any auth step or the upstream sees them. The option has three
 * states: Off, Monitor (the request reaches the upstream and the security log records what Block would stop) and
 * Block. New hosts start on Block.
 *
 * Specs under tests/core/ run under --project=firefox.
 *
 * Traffic runs through an APIRequestContext aimed at the Caddy proxy origin with an explicit Host header and redirects
 * disabled, as in proxy-host-basic-auth.spec.ts. The browser is used on the management origin only. The fixture
 * hostname is under rf-<timestamp>.example.test, which the browser never resolves.
 *
 * The upstream is the upstream-echo compose service: `/` answers `upstream-echo ok`.
 *
 * The describe is serial. Scenario E1 reads the form defaults, E2-E5 use the host created in beforeAll, and E6-E9
 * change or create hosts through the form. Every host created by the spec is removed in afterAll.
 */

import { STORAGE_STATE } from "../constants";
import { test, expect, loginUser } from "../fixtures/auth-fixtures";
import { caddyProxyOrigin, getAuthTokenFromPage } from "../utils/api-helpers";
import { dismissNewDomainPromptIfPresent, waitForLoadingComplete } from "../utils/wait-helpers";

import type { APIRequestContext, APIResponse, Page } from "@playwright/test";

const UPSTREAM_NAME = "upstream-echo";
const UPSTREAM_PORT = 8080;
const FORBIDDEN_BODY = "Forbidden";

/** Requests that must reach the upstream. The first is the upstream's own index page. */
const CLEAN_REQUESTS = [
  { label: "index page", path: "/" },
  { label: "quoted search text", path: "/?q=o'reilly+books" },
  { label: "encoded JSON filter", path: `/?filter=${encodeURIComponent('{"status":"open"}')}` },
  { label: "pipe-separated field list", path: "/?fields=name|id|email" },
  { label: "versioned file name", path: "/files/report.v2.final.pdf" },
  { label: "encoded non-Latin path", path: "/%E6%97%A5%E6%9C%AC" },
];

/** Requests the filter refuses with 403 on a host with the option on. */
const PROBE_REQUESTS = [
  { label: "encoded traversal in a query value", path: "/?f=..%2f..%2fetc%2fpasswd" },
  { label: "double-encoded traversal in the path", path: "/%252e%252e%252fetc" },
  { label: "dotfile path", path: "/.env" },
  { label: "markup in a query value", path: "/?q=%3Cscript%3E" },
  { label: "set operator in a query value", path: "/?id=1+union+select+1" },
  { label: "command substitution in a query value", path: "/?h=%24(whoami)" },
  { label: "scanner user agent", path: "/", headers: { "User-Agent": "sqlmap/1.8" } },
  { label: "template user agent", path: "/", headers: { "User-Agent": "${jndi:ldap://x/a}" } },
];

/** Proxy host as returned by the management API; only the fields this spec reads are typed. */
interface ProxyHostSummary {
  uuid: string;
  domain_names: string;
  block_exploits?: boolean;
  block_exploits_monitor?: boolean;
}

interface RequestFilterFixtures {
  run: string;
  domain: string;
}

/** Sends one request through the proxy hop with the given Host, without following redirects. */
async function proxyRequest(
  api: APIRequestContext,
  host: string,
  path: string,
  headers: Record<string, string> = {},
): Promise<APIResponse> {
  return api.fetch(path, {
    headers: { ...headers, Host: host },
    failOnStatusCode: false,
    maxRedirects: 0,
  });
}

/** Finds the proxy host whose domain_names contains the given domain, or undefined when none does. */
async function findHostByDomain(
  management: APIRequestContext,
  domain: string,
): Promise<ProxyHostSummary | undefined> {
  const response = await management.get("/api/v1/proxy-hosts");
  expect(response.ok()).toBeTruthy();
  const hosts = (await response.json()) as ProxyHostSummary[];
  return hosts.find((host) => host.domain_names.split(",").includes(domain));
}

/** Writes the given fields to the host with the domain. Partial update: other fields keep their stored values. */
async function updateHostFlags(
  management: APIRequestContext,
  domain: string,
  fields: Partial<Pick<ProxyHostSummary, "block_exploits" | "block_exploits_monitor">>,
): Promise<void> {
  const host = await findHostByDomain(management, domain);
  expect(host, `proxy host for ${domain}`).toBeDefined();
  const response = await management.put(`/api/v1/proxy-hosts/${host?.uuid}`, { data: fields });
  expect(response.ok()).toBeTruthy();
}

/** Escapes regex metacharacters so a literal domain can be used as a RegExp. */
function escapeRegExp(value: string): string {
  return value.replace(/[.*+?^${}()|[\]\\]/g, "\\$&");
}

/** Opens the proxy host list and the edit form for the host with the given domain. */
async function openEditForm(page: Page, domain: string): Promise<void> {
  await page.goto("/proxy-hosts");
  await waitForLoadingComplete(page);
  await page
    .getByRole("row", { name: new RegExp(escapeRegExp(domain)) })
    .getByRole("button", { name: /edit/i })
    .click();
}

/** Returns the Block Exploits select in the proxy host form. */
function requestFilterSelect(page: Page) {
  return page.getByRole("combobox", { name: /block exploits/i });
}

test.describe("Proxy host request filter", () => {
  test.describe.configure({ mode: "serial" });

  let fixtures: RequestFilterFixtures;
  let management: APIRequestContext;
  let proxyApi: APIRequestContext;
  let formDomain: string | undefined;

  test.beforeAll(async ({ browser, playwright }) => {
    const context = await browser.newContext({ storageState: STORAGE_STATE });
    const page = await context.newPage();
    await page.goto("/");
    await waitForLoadingComplete(page);
    const adminToken = await getAuthTokenFromPage(page);
    const managementOrigin = new URL(page.url()).origin;

    management = await playwright.request.newContext({
      baseURL: managementOrigin,
      extraHTTPHeaders: { Authorization: `Bearer ${adminToken}` },
    });
    proxyApi = await playwright.request.newContext({ baseURL: caddyProxyOrigin(page) });

    const run = `${Date.now()}`;
    fixtures = { run, domain: `rf-${run}.example.test` };

    const created = await management.post("/api/v1/proxy-hosts", {
      data: {
        name: `Request filter ${run}`,
        domain_names: fixtures.domain,
        forward_scheme: "http",
        forward_host: UPSTREAM_NAME,
        forward_port: UPSTREAM_PORT,
        enabled: true,
        block_exploits: true,
      },
    });
    expect(created.ok()).toBeTruthy();

    await context.close();
  });

  test.afterAll(async () => {
    if (!management) {
      return;
    }
    for (const domain of [fixtures.domain, formDomain]) {
      const host = domain ? await findHostByDomain(management, domain) : undefined;
      if (host) {
        await management.delete(`/api/v1/proxy-hosts/${host.uuid}`);
      }
    }
    await management.dispose();
    await proxyApi.dispose();
  });

  test("E1: help text and the Block default on a new host form", async ({ page, adminUser }) => {
    await loginUser(page, adminUser);
    await waitForLoadingComplete(page);

    await page.goto("/proxy-hosts");
    await waitForLoadingComplete(page);
    await page.getByRole("button", { name: /add.*proxy.*host/i }).first().click();

    await expect(page.getByLabel(/checks each request/i)).toBeVisible();
    await expect(requestFilterSelect(page)).toHaveValue("block");
  });

  test("E2: clean requests reach the upstream", async () => {
    for (const request of CLEAN_REQUESTS) {
      await test.step(request.label, async () => {
        await expect
          .poll(async () => (await proxyRequest(proxyApi, fixtures.domain, request.path)).status())
          .not.toBe(403);
      });
    }

    const index = await proxyRequest(proxyApi, fixtures.domain, "/");
    expect(index.status()).toBe(200);
    expect(await index.text()).toContain("upstream-echo ok");
  });

  test("E3: probe requests are refused with 403", async () => {
    for (const probe of PROBE_REQUESTS) {
      await test.step(probe.label, async () => {
        const response = await proxyRequest(proxyApi, fixtures.domain, probe.path, probe.headers);
        expect(response.status()).toBe(403);
      });
    }
  });

  test("E4: the refusal body is exactly Forbidden", async () => {
    const response = await proxyRequest(proxyApi, fixtures.domain, PROBE_REQUESTS[0].path);
    expect(response.status()).toBe(403);
    expect(await response.text()).toBe(FORBIDDEN_BODY);
  });

  test("E5: the off switch stops refusals and turning it back on restores them", async () => {
    await updateHostFlags(management, fixtures.domain, { block_exploits: false });
    await expect
      .poll(async () => (await proxyRequest(proxyApi, fixtures.domain, PROBE_REQUESTS[2].path)).status())
      .not.toBe(403);

    await updateHostFlags(management, fixtures.domain, { block_exploits: true });
    await expect
      .poll(async () => (await proxyRequest(proxyApi, fixtures.domain, PROBE_REQUESTS[2].path)).status())
      .toBe(403);
  });

  test("E6: the form saves Off and shows it after reload", async ({ page, adminUser }) => {
    await loginUser(page, adminUser);
    await waitForLoadingComplete(page);
    await openEditForm(page, fixtures.domain);

    await requestFilterSelect(page).selectOption("off");
    await page.getByRole("button", { name: "Save", exact: true }).first().click();
    await dismissNewDomainPromptIfPresent(page);
    await expect(page.getByRole("dialog")).toBeHidden({ timeout: 15000 });

    const host = await findHostByDomain(management, fixtures.domain);
    expect(host?.block_exploits).toBe(false);

    await page.reload();
    await waitForLoadingComplete(page);
    await openEditForm(page, fixtures.domain);
    await expect(requestFilterSelect(page)).toHaveValue("off");
  });

  test("E7: Monitor lets probes through and the security log records them", async ({ page, adminUser }) => {
    await updateHostFlags(management, fixtures.domain, { block_exploits: true, block_exploits_monitor: true });
    await expect
      .poll(async () => (await proxyRequest(proxyApi, fixtures.domain, PROBE_REQUESTS[2].path)).status())
      .not.toBe(403);

    await loginUser(page, adminUser);
    await page.goto("/security");
    await waitForLoadingComplete(page);

    // The viewer renders the method, URI and status of a passed-through request, not the host, so the row is matched
    // by its would-block badge and this scenario's probe path. Each poll sends a probe, so an entry is caught even
    // when it is written before the live viewer connects.
    const probePath = PROBE_REQUESTS[3].path;
    const monitoredRow = page
      .getByTestId("log-entry")
      .filter({ has: page.getByTestId("would-block-badge") })
      .filter({ hasText: probePath });
    await expect
      .poll(async () => {
        await proxyRequest(proxyApi, fixtures.domain, probePath);
        return monitoredRow.count();
      })
      .toBeGreaterThan(0);
    await expect(monitoredRow.first().getByText("FILTER", { exact: true })).toBeVisible();
  });

  test("E8: switching back to Block in the form restores refusals", async ({ page, adminUser }) => {
    await loginUser(page, adminUser);
    await waitForLoadingComplete(page);
    await openEditForm(page, fixtures.domain);

    await requestFilterSelect(page).selectOption("block");
    await page.getByRole("button", { name: "Save", exact: true }).first().click();
    await dismissNewDomainPromptIfPresent(page);
    await expect(page.getByRole("dialog")).toBeHidden({ timeout: 15000 });

    await expect
      .poll(async () => (await proxyRequest(proxyApi, fixtures.domain, PROBE_REQUESTS[2].path)).status())
      .toBe(403);

    await page.reload();
    await waitForLoadingComplete(page);
    await openEditForm(page, fixtures.domain);
    await expect(requestFilterSelect(page)).toHaveValue("block");
  });

  test("E9: a host saved from the form without touching the select starts on Block", async ({ page, adminUser }) => {
    const domain = `rf-form-${fixtures.run}.example.test`;
    formDomain = domain;

    await loginUser(page, adminUser);
    await waitForLoadingComplete(page);
    await page.goto("/proxy-hosts");
    await waitForLoadingComplete(page);
    await page.getByRole("button", { name: /add.*proxy.*host/i }).first().click();

    await page.getByLabel(/^name\b/i).fill(`Request filter form ${fixtures.run}`);
    const domainField = page.getByLabel(/^domain names/i);
    await domainField.fill(domain);
    // Blurring the field opens the "New Base Domain Detected" prompt, whose backdrop blocks Save, so it is dismissed first.
    await domainField.blur();
    await dismissNewDomainPromptIfPresent(page);
    await page.getByLabel(/^host\b/i).fill(UPSTREAM_NAME);
    await page.getByLabel(/^port\b/i).fill(String(UPSTREAM_PORT));
    await page.getByRole("button", { name: "Save", exact: true }).first().click();
    await dismissNewDomainPromptIfPresent(page);
    await expect(page.getByRole("dialog")).toBeHidden({ timeout: 15000 });

    const host = await findHostByDomain(management, domain);
    expect(host?.block_exploits).toBe(true);
    expect(host?.block_exploits_monitor).toBe(false);
  });
});
