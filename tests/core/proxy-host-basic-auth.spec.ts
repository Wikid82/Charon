/**
 * Per-host basic auth gate (GitHub #2247).
 *
 * A proxy host with "Require a password" enabled asks every visitor for one username and password
 * through the browser's basic-auth prompt, before the upstream runs. The gate is enforced by Caddy
 * (`basic_auth` handler, bcrypt hash), and Charon never returns the password or its hash in any API
 * response. Caddyfile imports keep an imported `basic_auth` block (GitHub #2258).
 *
 * Scenarios E1-E10 run as real tests against the implemented feature. Specs under tests/core/ run under
 * --project=firefox.
 *
 * Traffic runs through an APIRequestContext aimed at the Caddy proxy origin with an explicit Host
 * header and redirects disabled, as in proxy-host-forward-auth.spec.ts. The browser is used only on
 * the management origin (the proxy host form). The fixture hostnames are under ba-<timestamp>.example.test
 * and ba-import-<timestamp>.example.test, which the browser never resolves.
 *
 * The upstream is the upstream-headers compose service (e2e/header-echo.cgi), which echoes the HTTP_*
 * headers it receives. Its output lets E4 assert that Caddy strips the Authorization header before
 * proxying upstream.
 *
 * The describe is serial. Scenario E1 creates the host through the form, and E2-E10 build on it.
 * Every host created by the spec is removed in afterAll.
 */

import { STORAGE_STATE } from "../constants";
import { test, expect, loginUser } from "../fixtures/auth-fixtures";
import {
  authenticateViaAPI,
  caddyProxyOrigin,
  createUserViaApi,
  getAuthTokenFromPage,
} from "../utils/api-helpers";
import { dismissNewDomainPromptIfPresent, waitForLoadingComplete } from "../utils/wait-helpers";

import type { APIRequestContext, APIResponse, Page } from "@playwright/test";

const UPSTREAM_NAME = "upstream-headers";
const UPSTREAM_PORT = 8080;
const ECHO_PATH = "/cgi-bin/h";

const NOVICE_USERNAME = "novice";
const NOVICE_PASSWORD = "Novice-Gate-Pass-1!";
const REPLACEMENT_PASSWORD = "Replacement-Gate-Pass-2!";
const NON_ADMIN_PASSWORD = "Basic-Auth-Reader-1!";

// bcrypt (cost 10) hash of IMPORT_PASSWORD, embedded so the import fixture needs no hashing at runtime.
const IMPORT_USERNAME = "alice";
const IMPORT_PASSWORD = "Import-Basic-2258!";
// nosemgrep: generic.secrets.security.detected-bcrypt-hash.detected-bcrypt-hash -- bcrypt hash of the IMPORT_PASSWORD test fixture above, generated solely for the E10 Caddyfile-import test; not a real credential.
const IMPORT_PASSWORD_HASH = "$2a$10$RS33Mg8RFsPMAPaUHt1V/usCP078NzoyBvoNSAGOQFQ2EDTQ4sJfu";

/** Parsed output of e2e/header-echo.cgi: HTTP_* variables by name, plus the body length. */
interface EchoResult {
  headers: Record<string, string>;
  bodyLength: number;
}

/** Proxy host as returned by the management API; only the fields this spec reads are typed. */
interface ProxyHostSummary {
  uuid: string;
  name: string;
  domain_names: string;
  basic_auth_enabled?: boolean;
  basic_auth_username?: string;
  basic_auth_password_set?: boolean;
}

interface BasicAuthFixtures {
  run: string;
  domain: string;
  importDomain: string;
  nonAdminUser: { email: string; name: string; password: string };
  nonAdminUserId: string;
}

/** Splits the CGI output into HTTP_* variables and the body length. */
function parseEcho(body: string): EchoResult {
  const headers: Record<string, string> = {};
  let bodyLength = -1;
  for (const line of body.split("\n")) {
    const separator = line.indexOf("=");
    if (separator < 0) {
      continue;
    }
    const name = line.slice(0, separator);
    const value = line.slice(separator + 1);
    if (name === "BODY_LENGTH") {
      bodyLength = Number(value);
    } else if (name.startsWith("HTTP_")) {
      headers[name] = value;
    }
  }
  return { headers, bodyLength };
}

/** Builds the Authorization header value for HTTP basic auth. */
function basicAuthorization(username: string, password: string): string {
  return `Basic ${Buffer.from(`${username}:${password}`).toString("base64")}`;
}

/** Sends a request to the proxy hop with the given Host, without following redirects. */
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

/** Reads the echo upstream through the proxy and fails the test when the response is not a 200 echo. */
async function fetchEcho(
  api: APIRequestContext,
  host: string,
  headers: Record<string, string> = {},
): Promise<EchoResult> {
  const response = await proxyRequest(api, host, ECHO_PATH, headers);
  expect(response.status()).toBe(200);
  return parseEcho(await response.text());
}

/** Returns every key that starts with basic_auth_password, except the read-only basic_auth_password_set flag. */
function leakedPasswordKeys(value: unknown): string[] {
  if (Array.isArray(value)) {
    return value.flatMap((item) => leakedPasswordKeys(item));
  }
  if (value !== null && typeof value === "object") {
    return Object.entries(value).flatMap(([key, nested]) => [
      ...(key.startsWith("basic_auth_password") && key !== "basic_auth_password_set" ? [key] : []),
      ...leakedPasswordKeys(nested),
    ]);
  }
  return [];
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

/**
 * Escapes regex metacharacters so a literal domain can be used as a RegExp. Duplicated from
 * tests/redirection-hosts.spec.ts and tests/proxy-groups.spec.ts (now a third copy; worth
 * extracting to a shared util).
 */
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

/** Ticks or unticks the "Require a password" toggle and fills its username and password fields. */
async function setBasicAuthGate(
  page: Page,
  gate: { enabled: boolean; username?: string; password?: string },
): Promise<void> {
  const toggle = page.getByRole("checkbox", { name: /require a password/i });
  if ((await toggle.isChecked()) !== gate.enabled) {
    await toggle.click();
  }
  if (gate.username !== undefined) {
    await page.getByLabel(/username/i).fill(gate.username);
  }
  if (gate.password !== undefined) {
    await page.getByLabel("Password", { exact: true }).fill(gate.password);
  }
}

test.describe("Per-host basic auth gate (#2247)", () => {
  test.describe.configure({ mode: "serial" });

  let fixtures: BasicAuthFixtures;
  let management: APIRequestContext;
  let proxyApi: APIRequestContext;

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

    // A standard non-admin user with allow_all host access. It reads the host detail in E1 to prove
    // the password is redacted for non-admin callers too. Users start in deny_all, so the grant is set
    // explicitly.
    const nonAdminUser = {
      email: `ba-reader-${run}@test.local`,
      name: `Basic auth reader ${run}`,
      password: NON_ADMIN_PASSWORD,
      role: "user" as const,
    };
    const created = await createUserViaApi(page, nonAdminUser);
    const permissions = await management.put(`/api/v1/users/${created.id}/permissions`, {
      data: { permission_mode: "allow_all", permitted_host_uuids: [] },
    });
    expect(permissions.ok()).toBeTruthy();

    fixtures = {
      run,
      domain: `ba-${run}.example.test`,
      importDomain: `ba-import-${run}.example.test`,
      nonAdminUser,
      nonAdminUserId: String(created.id),
    };

    await context.close();
  });

  test.afterAll(async () => {
    if (!management) {
      return;
    }
    // Hosts are removed by domain, so a host created through the import or the form is found either way.
    for (const domain of [fixtures?.domain, fixtures?.importDomain]) {
      if (!domain) {
        continue;
      }
      const host = await findHostByDomain(management, domain);
      if (host) {
        await management.delete(`/api/v1/proxy-hosts/${host.uuid}`);
      }
    }
    if (fixtures?.nonAdminUserId) {
      await management.delete(`/api/v1/users/${fixtures.nonAdminUserId}`);
    }
    await management.dispose();
    await proxyApi.dispose();
  });

  test("E1: novice flow saves the gate and never returns the password", async ({ page, adminUser }) => {
    await loginUser(page, adminUser);
    await waitForLoadingComplete(page);

    await test.step("Create the host with Require a password ticked", async () => {
      await page.goto("/proxy-hosts");
      await waitForLoadingComplete(page);
      await page.getByRole("button", { name: /add proxy host/i }).click();
      // Name is required, and a blank required field makes Save a silent no-op.
      await page.getByLabel(/^Name/).fill(`Basic auth ${fixtures.run}`);
      await page.getByLabel(/domain names/i).fill(fixtures.domain);
      await page.getByLabel("Host", { exact: true }).fill(UPSTREAM_NAME);
      await page.getByLabel("Port", { exact: true }).fill(String(UPSTREAM_PORT));
      // Leaving Domain Names opens "New Base Domain Detected" for an unseen base domain, and its backdrop blocks the form.
      await dismissNewDomainPromptIfPresent(page);
      await setBasicAuthGate(page, {
        enabled: true,
        username: NOVICE_USERNAME,
        password: NOVICE_PASSWORD,
      });
      await page.getByRole("button", { name: /^save$/i }).click();
      // A saved host closes the form; the list and API checks below prove what was stored.
      await expect(page.getByRole("dialog")).toBeHidden();
    });

    const host = await findHostByDomain(management, fixtures.domain);
    expect(host, "the saved host should be listed").toBeDefined();
    const uuid = host?.uuid ?? "";

    await test.step("Detail response reports the gate without the password", async () => {
      const response = await management.get(`/api/v1/proxy-hosts/${uuid}`);
      expect(response.ok()).toBeTruthy();
      const body = (await response.json()) as ProxyHostSummary;
      expect(body.basic_auth_enabled).toBe(true);
      expect(body.basic_auth_username).toBe(NOVICE_USERNAME);
      expect(body.basic_auth_password_set).toBe(true);
      expect(leakedPasswordKeys(body)).toEqual([]);
      expect(JSON.stringify(body)).not.toContain(NOVICE_PASSWORD);
    });

    await test.step("List entry for the host carries no password key", async () => {
      const response = await management.get("/api/v1/proxy-hosts");
      expect(response.ok()).toBeTruthy();
      const hosts = (await response.json()) as ProxyHostSummary[];
      const entry = hosts.find((item) => item.uuid === uuid);
      expect(entry).toBeDefined();
      expect(leakedPasswordKeys(entry)).toEqual([]);
      expect(JSON.stringify(hosts)).not.toContain(NOVICE_PASSWORD);
    });

    await test.step("Detail fetched as a non-admin user with host access is also redacted", async () => {
      const auth = await authenticateViaAPI(
        management,
        fixtures.nonAdminUser.email,
        fixtures.nonAdminUser.password,
      );
      const response = await management.get(`/api/v1/proxy-hosts/${uuid}`, {
        headers: { Authorization: `Bearer ${auth.token}` },
      });
      expect(response.ok()).toBeTruthy();
      const body = (await response.json()) as ProxyHostSummary;
      expect(leakedPasswordKeys(body)).toEqual([]);
      expect(JSON.stringify(body)).not.toContain(NOVICE_PASSWORD);
    });
  });

  test("E2: a request without credentials is challenged with 401", async () => {
    const response = await proxyRequest(proxyApi, fixtures.domain, ECHO_PATH);
    expect(response.status()).toBe(401);
    expect(response.headers()["www-authenticate"] ?? "").toMatch(/^Basic realm="Restricted"/);
  });

  test("E3: a wrong password gets 401", async () => {
    const response = await proxyRequest(proxyApi, fixtures.domain, ECHO_PATH, {
      Authorization: basicAuthorization(NOVICE_USERNAME, "not-the-password"),
    });
    expect(response.status()).toBe(401);
  });

  test("E4: correct credentials reach the upstream and Authorization is stripped", async () => {
    const echo = await fetchEcho(proxyApi, fixtures.domain, {
      Authorization: basicAuthorization(NOVICE_USERNAME, NOVICE_PASSWORD),
    });
    expect(echo.headers).not.toHaveProperty("HTTP_AUTHORIZATION");
  });

  test("E5: editing only the display name keeps the stored password", async ({ page, adminUser }) => {
    await loginUser(page, adminUser);
    await waitForLoadingComplete(page);

    await test.step("Save the host with a new name and a blank password field", async () => {
      await openEditForm(page, fixtures.domain);
      await page.getByLabel(/^Name/).fill(`Basic auth renamed ${fixtures.run}`);
      await page.getByRole("button", { name: /^save$/i }).click();
      // A saved host closes the form; the list and API checks below prove what was stored.
      await expect(page.getByRole("dialog")).toBeHidden();
    });

    await test.step("The previous credentials still get 200", async () => {
      const echo = await fetchEcho(proxyApi, fixtures.domain, {
        Authorization: basicAuthorization(NOVICE_USERNAME, NOVICE_PASSWORD),
      });
      expect(echo.headers).not.toHaveProperty("HTTP_AUTHORIZATION");
    });
  });

  test("E6: setting a new password replaces the old one", async ({ page, adminUser }) => {
    await loginUser(page, adminUser);
    await waitForLoadingComplete(page);

    await test.step("Save the host with a new password", async () => {
      await openEditForm(page, fixtures.domain);
      await setBasicAuthGate(page, { enabled: true, password: REPLACEMENT_PASSWORD });
      await page.getByRole("button", { name: /^save$/i }).click();
      // A saved host closes the form; the list and API checks below prove what was stored.
      await expect(page.getByRole("dialog")).toBeHidden();
    });

    await test.step("Old credentials are refused with 401", async () => {
      const response = await proxyRequest(proxyApi, fixtures.domain, ECHO_PATH, {
        Authorization: basicAuthorization(NOVICE_USERNAME, NOVICE_PASSWORD),
      });
      expect(response.status()).toBe(401);
    });

    await test.step("New credentials get 200", async () => {
      await fetchEcho(proxyApi, fixtures.domain, {
        Authorization: basicAuthorization(NOVICE_USERNAME, REPLACEMENT_PASSWORD),
      });
    });
  });

  test("E7: unticking Require a password removes the gate", async ({ page, adminUser }) => {
    await loginUser(page, adminUser);
    await waitForLoadingComplete(page);

    await test.step("Untick the toggle and save", async () => {
      await openEditForm(page, fixtures.domain);
      await setBasicAuthGate(page, { enabled: false });
      await page.getByRole("button", { name: /^save$/i }).click();
      // A saved host closes the form; the list and API checks below prove what was stored.
      await expect(page.getByRole("dialog")).toBeHidden();
    });

    await test.step("A request without credentials reaches the upstream with 200", async () => {
      await fetchEcho(proxyApi, fixtures.domain);
    });
  });

  test("E8: a password shorter than 8 characters is rejected in the form without a save request", async ({
    page,
    adminUser,
  }) => {
    await loginUser(page, adminUser);
    await waitForLoadingComplete(page);

    const saveRequests: string[] = [];
    page.on("request", (request) => {
      const isHostWrite =
        ["POST", "PUT", "PATCH"].includes(request.method()) &&
        new URL(request.url()).pathname.startsWith("/api/v1/proxy-hosts");
      if (isHostWrite) {
        saveRequests.push(`${request.method()} ${request.url()}`);
      }
    });

    await test.step("Tick the toggle and enter a 5-character password", async () => {
      await openEditForm(page, fixtures.domain);
      await setBasicAuthGate(page, { enabled: true, username: NOVICE_USERNAME, password: "short" });
      await page.getByRole("button", { name: /^save$/i }).click();
    });

    await test.step("An inline validation error is shown", async () => {
      await expect(page.getByText(/at least 8 characters/i)).toBeVisible();
    });

    await test.step("No save request was sent", async () => {
      expect(saveRequests).toEqual([]);
    });
  });

  test("E9: basic auth and Charon sign-in are mutually exclusive", async ({ page, adminUser }) => {
    await loginUser(page, adminUser);
    await waitForLoadingComplete(page);

    const gatewayStatus = await management.get("/api/v1/security/forward-auth");
    const gateway = (await gatewayStatus.json()) as { ready: boolean };

    // The forward-auth half needs the sign-in gateway configured (see proxy-host-forward-auth.spec.ts).
    // Without it the Charon sign-in toggle cannot be enabled, so only the forward-auth half is skipped.
    if (!gateway.ready) {
      test.info().annotations.push({
        type: "skip",
        description: "forward-auth gateway is not ready in this environment; mutual-exclusion half skipped",
      });
      return;
    }

    await test.step("Charon sign-in on: the basic auth toggle is disabled and the conflict is explained", async () => {
      await openEditForm(page, fixtures.domain);
      await page.getByRole("checkbox", { name: /require charon sign-in/i }).check();
      await expect(page.getByRole("checkbox", { name: /require a password/i })).toBeDisabled();
      await expect(page.getByText(/cannot be combined|can't be combined|not together/i)).toBeVisible();
    });
  });

  test("E10: a Caddyfile import keeps basic_auth and never previews the hash (#2258)", async () => {
    const caddyfile = [
      `${fixtures.importDomain} {`,
      "\tbasic_auth {",
      `\t\t${IMPORT_USERNAME} ${IMPORT_PASSWORD_HASH}`,
      "\t}",
      `\treverse_proxy ${UPSTREAM_NAME}:${UPSTREAM_PORT}`,
      "}",
      "",
    ].join("\n");

    let sessionUuid = "";

    await test.step("Upload the Caddyfile and read the preview", async () => {
      const upload = await management.post("/api/v1/import/upload", {
        data: { filename: "ba-import.caddy", content: caddyfile },
      });
      expect(upload.ok()).toBeTruthy();
      const uploaded = (await upload.json()) as { session: { id: string } };
      sessionUuid = uploaded.session.id;

      const preview = await management.get(`/api/v1/import/preview?session_uuid=${sessionUuid}`);
      expect(preview.ok()).toBeTruthy();
      const previewText = await preview.text();
      expect(previewText).not.toContain("basic_auth_password_hash");
      expect(previewText).not.toContain(IMPORT_PASSWORD_HASH);

      // The preview is wrapped: { caddyfile_content, preview: { hosts }, session }.
      const previewBody = JSON.parse(previewText) as { preview?: { hosts?: ProxyHostSummary[] } };
      const previewHost = previewBody.preview?.hosts?.find((host) =>
        host.domain_names.split(",").includes(fixtures.importDomain),
      );
      expect(previewHost?.basic_auth_enabled).toBe(true);
    });

    await test.step("Commit the import", async () => {
      const commit = await management.post("/api/v1/import/commit", {
        // No resolution for a new domain: "keep" means keep the existing host and skips the import.
        data: { session_uuid: sessionUuid, resolutions: {} },
      });
      expect(commit.ok()).toBeTruthy();
    });

    await test.step("Imported gate refuses anonymous requests with 401", async () => {
      const response = await proxyRequest(proxyApi, fixtures.importDomain, ECHO_PATH);
      expect(response.status()).toBe(401);
    });

    await test.step("Imported gate accepts the known credentials with 200", async () => {
      await fetchEcho(proxyApi, fixtures.importDomain, {
        Authorization: basicAuthorization(IMPORT_USERNAME, IMPORT_PASSWORD),
      });
    });
  });
});
