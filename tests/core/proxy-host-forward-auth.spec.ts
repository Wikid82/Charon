/**
 * Forward-auth sign-in gateway (GitHub #1395).
 *
 * A proxy host with "Require Charon sign-in" enabled checks every request with Charon before the
 * upstream runs. A browser navigation without a valid gateway cookie is sent to the portal sign-in
 * page; other requests get 401. With a valid cookie and access to the host, the upstream receives
 * the identity headers Charon sets (X-Forwarded-User = email, X-Forwarded-Groups = role,
 * X-Forwarded-Name = name), and never the client's own copies of them.
 *
 * Traffic runs through an APIRequestContext aimed at the Caddy proxy origin with an explicit Host
 * header and redirects disabled, so each 302 and its Location can be asserted directly. The
 * browser is used only on the management origin (the login page and the proxy host form). The
 * fixture hostnames are under fa-<timestamp>.example.test, which the browser never resolves.
 *
 * The upstream is the upstream-headers compose service, which echoes the HTTP_* headers it receives
 * and the request body length (e2e/header-echo.cgi).
 *
 * The passthrough user is restricted to specific hosts through PUT /api/v1/users/:id/permissions,
 * which takes proxy host UUIDs (permitted_host_uuids). New passthrough users start in deny_all, so
 * the setup grants allow_all first. The host-restriction scenario restores allow_all in a finally
 * block, so the scenarios after it see an unrestricted user.
 *
 * The scenarios share app.public_url, which the gateway needs for its sign-in redirect. The describe
 * is serial and restores the previous value in afterAll. Nothing in the repo locks that setting
 * across spec files, so another spec that writes app.public_url while this one runs can race it.
 */

import { STORAGE_STATE } from "../constants";
import { test, expect, loginUser } from "../fixtures/auth-fixtures";
import {
  authenticateViaAPI,
  caddyProxyOrigin,
  createUserViaApi,
  getAuthTokenFromPage,
} from "../utils/api-helpers";
import { waitForLoadingComplete } from "../utils/wait-helpers";

import type { APIRequestContext, APIResponse } from "@playwright/test";

const UPSTREAM_NAME = "upstream-headers";
const UPSTREAM_PORT = 8080;
const ECHO_PATH = "/cgi-bin/h";
const COOKIE_NAME = "charon_fwd_auth";
const PASSTHROUGH_PASSWORD = "Passthrough-Gateway-1395!";

/** Parsed output of e2e/header-echo.cgi: HTTP_* variables by name, plus the body length. */
interface EchoResult {
  headers: Record<string, string>;
  bodyLength: number;
}

interface GatewayFixtures {
  run: string;
  cookieDomain: string;
  publicUrl: string;
  appHost: string;
  otherHost: string;
  appHostUuid: string;
  otherHostUuid: string;
  passthroughUser: { email: string; name: string; password: string };
  passthroughUserId: string;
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

/** Returns the Set-Cookie line that sets the gateway cookie, or null when the response sets none. */
function gatewaySetCookieFrom(response: APIResponse): string | null {
  const setCookie = response
    .headersArray()
    .filter((header) => header.name.toLowerCase() === "set-cookie")
    .map((header) => header.value)
    .find((value) => value.startsWith(`${COOKIE_NAME}=`));
  return setCookie ?? null;
}

/** Reads the gateway cookie value out of a Set-Cookie header, or null when the response sets none. */
function gatewayCookieFrom(response: APIResponse): string | null {
  const setCookie = gatewaySetCookieFrom(response);
  if (setCookie === null) {
    return null;
  }
  return setCookie.slice(COOKIE_NAME.length + 1).split(";")[0];
}

/** Sends a request to the proxy hop with the given Host, without following redirects. */
async function proxyRequest(
  api: APIRequestContext,
  host: string,
  path: string,
  options: {
    headers?: Record<string, string>;
    data?: string;
    method?: "GET" | "POST";
  } = {},
): Promise<APIResponse> {
  const { headers = {}, data, method = "GET" } = options;
  return api.fetch(path, {
    method,
    data,
    headers: { ...headers, Host: host },
    failOnStatusCode: false,
    maxRedirects: 0,
  });
}

/** Reads the echo upstream through the proxy and fails the test when the response is not a 200 echo. */
async function fetchEcho(
  api: APIRequestContext,
  host: string,
  options: {
    headers?: Record<string, string>;
    data?: string;
    method?: "GET" | "POST";
  } = {},
): Promise<EchoResult> {
  const response = await proxyRequest(api, host, ECHO_PATH, options);
  expect(response.status()).toBe(200);
  return parseEcho(await response.text());
}

/** Host grant for a user: allow_all reaches every host except the listed ones, deny_all only the listed ones. */
interface HostPermissions {
  permission_mode: "allow_all" | "deny_all";
  permitted_host_uuids: string[];
}

/** Replaces a user's host permissions through PUT /api/v1/users/:id/permissions. */
async function setUserHostPermissions(
  management: APIRequestContext,
  userId: string,
  permissions: HostPermissions,
): Promise<void> {
  const response = await management.put(`/api/v1/users/${userId}/permissions`, {
    data: permissions,
  });
  expect(response.ok(), "permissions update should succeed").toBeTruthy();
}

/** Reads a setting value from the management API; the settings map is keyed by setting name. */
async function readSetting(
  management: APIRequestContext,
  key: string,
): Promise<string | null> {
  const response = await management.get("/api/v1/settings");
  expect(response.ok()).toBeTruthy();
  const settings = (await response.json()) as Record<string, unknown>;
  const value = settings[key];
  return typeof value === "string" ? value : null;
}

/**
 * Signs a user in through the API and returns that user's bearer token. The management context
 * carries the admin token by default, so every call that acts as this user must send this token.
 */
async function signInToken(
  management: APIRequestContext,
  user: { email: string; password: string },
): Promise<string> {
  const auth = await authenticateViaAPI(management, user.email, user.password);
  return auth.token;
}

/**
 * Mints a gateway cookie for the session behind userToken. The Authorization header takes
 * precedence over the auth_token cookie in the auth middleware, so the user's own token is sent.
 */
async function mintGatewayCookie(
  management: APIRequestContext,
  userToken: string,
): Promise<string> {
  const response = await management.post("/api/v1/auth/forward-auth/session", {
    data: {},
    headers: { Authorization: `Bearer ${userToken}` },
  });
  expect(response.ok()).toBeTruthy();
  const cookie = gatewayCookieFrom(response);
  expect(
    cookie,
    "session endpoint should set the gateway cookie",
  ).not.toBeNull();
  return cookie ?? "";
}

test.describe("Forward-auth sign-in gateway (#1395)", () => {
  test.describe.configure({ mode: "serial" });

  let fixtures: GatewayFixtures;
  let management: APIRequestContext;
  let proxyApi: APIRequestContext;
  let previousPublicUrl: string | null = null;
  let proxyOrigin = "";

  test.beforeAll(async ({ browser, playwright }) => {
    const context = await browser.newContext({ storageState: STORAGE_STATE });
    const page = await context.newPage();
    await page.goto("/");
    await waitForLoadingComplete(page);
    const adminToken = await getAuthTokenFromPage(page);
    const managementOrigin = new URL(page.url()).origin;
    proxyOrigin = caddyProxyOrigin(page);
    const proxyPort = new URL(proxyOrigin).port || "80";

    management = await playwright.request.newContext({
      baseURL: managementOrigin,
      extraHTTPHeaders: { Authorization: `Bearer ${adminToken}` },
    });
    proxyApi = await playwright.request.newContext({ baseURL: proxyOrigin });

    const run = `fa-${Date.now()}`;
    const cookieDomain = `${run}.example.test`;
    // `.origin` drops a default port, matching the form the backend stores and redirects to.
    const publicUrl = new URL(`http://portal.${cookieDomain}:${proxyPort}`).origin;
    previousPublicUrl = await readSetting(management, "app.public_url");

    // app.public_url is shared state; the restore in afterAll puts the previous value back.
    const settingResponse = await management.post("/api/v1/settings", {
      data: { key: "app.public_url", value: publicUrl },
    });
    expect(settingResponse.ok()).toBeTruthy();

    // A new passthrough user starts in deny_all with no hosts granted (GitHub #2201). The fixture
    // switches it to allow_all with no exceptions, so it reaches every gateway host. The
    // host-restriction scenario narrows it and restores allow_all afterwards.
    const passthroughUser = {
      email: `passthrough-${run}@test.local`,
      name: `Passthrough ${run}`,
      password: PASSTHROUGH_PASSWORD,
      role: "passthrough" as const,
    };
    const passthrough = await createUserViaApi(page, passthroughUser);
    await setUserHostPermissions(management, String(passthrough.id), {
      permission_mode: "allow_all",
      permitted_host_uuids: [],
    });

    const createHost = async (label: string) => {
      const domain = `${label}.${cookieDomain}`;
      const response = await management.post("/api/v1/proxy-hosts", {
        data: {
          domain_names: domain,
          forward_scheme: "http",
          forward_host: UPSTREAM_NAME,
          forward_port: UPSTREAM_PORT,
          name: `Forward auth ${label} ${run}`,
        },
      });
      expect(response.ok()).toBeTruthy();
      const body = (await response.json()) as { uuid: string };
      return { domain, uuid: body.uuid };
    };
    const app = await createHost("app");
    const other = await createHost("other");

    fixtures = {
      run,
      cookieDomain,
      publicUrl,
      appHost: app.domain,
      otherHost: other.domain,
      appHostUuid: app.uuid,
      otherHostUuid: other.uuid,
      passthroughUser,
      passthroughUserId: String(passthrough.id),
    };

    await context.close();
  });

  test.afterAll(async () => {
    if (!management) {
      return;
    }
    // Hosts must be removed before the cookie domain can be cleared (409 while any host is enabled).
    for (const uuid of [fixtures?.appHostUuid, fixtures?.otherHostUuid]) {
      if (uuid) {
        await management.delete(`/api/v1/proxy-hosts/${uuid}`);
      }
    }
    if (fixtures?.passthroughUserId) {
      await management.delete(`/api/v1/users/${fixtures.passthroughUserId}`);
    }
    await management.put("/api/v1/security/forward-auth", {
      data: { cookie_domain: "" },
    });
    await management.post("/api/v1/settings", {
      data: { key: "app.public_url", value: previousPublicUrl ?? "" },
    });
    await management.dispose();
    await proxyApi.dispose();
  });

  test("Require Charon sign-in toggle is disabled until forward auth is ready", async ({
    page,
    adminUser,
  }) => {
    await loginUser(page, adminUser);
    await waitForLoadingComplete(page);

    await test.step("Readiness reports the missing cookie domain", async () => {
      const status = await management.get("/api/v1/security/forward-auth");
      const body = (await status.json()) as {
        ready: boolean;
        problems: { code: string }[];
      };
      expect(body.ready).toBe(false);
      expect(body.problems.map((problem) => problem.code)).toContain(
        "cookie_domain_missing",
      );
    });

    await test.step("Proxy host form shows the toggle disabled with the reason", async () => {
      await page.goto("/proxy-hosts");
      await waitForLoadingComplete(page);
      await page.getByRole("button", { name: /add proxy host/i }).click();
      const toggle = page.getByRole("checkbox", {
        name: /require charon sign-in/i,
      });
      await expect(toggle).toBeDisabled();
      await expect(
        page.getByRole("link", { name: /set up the sign-in gateway/i }),
      ).toBeVisible();
    });
  });

  test("configuring the cookie domain makes the gateway ready and enables protected hosts", async () => {
    await test.step("Save the cookie domain on the Security page API", async () => {
      const response = await management.put("/api/v1/security/forward-auth", {
        data: { cookie_domain: fixtures.cookieDomain },
      });
      expect(response.ok()).toBeTruthy();
      const body = (await response.json()) as {
        ready: boolean;
        protected_hosts: number;
      };
      expect(body.ready).toBe(true);
    });

    await test.step("Enable the gateway on the app and other hosts", async () => {
      for (const uuid of [fixtures.appHostUuid, fixtures.otherHostUuid]) {
        const response = await management.put(`/api/v1/proxy-hosts/${uuid}`, {
          data: { forward_auth_enabled: true },
        });
        expect(response.ok()).toBeTruthy();
      }
    });

    await test.step("Cookie domain outside the enabled hosts is refused with a 409 and error_code", async () => {
      const response = await management.put("/api/v1/security/forward-auth", {
        data: { cookie_domain: `unrelated-${fixtures.run}.example.org` },
      });
      expect(response.status()).toBe(409);
      const body = (await response.json()) as { error_code: string };
      expect(body.error_code).toBe("forward_auth_domain_mismatch");
    });
  });

  test("anonymous browser navigation is redirected to the portal sign-in page", async () => {
    await test.step("Accept: text/html gets a 302 to the portal login with rd", async () => {
      await expect
        .poll(
          async () =>
            (
              await proxyRequest(proxyApi, fixtures.appHost, "/private", {
                headers: { Accept: "text/html,application/xhtml+xml" },
              })
            ).status(),
          { timeout: 30_000, message: "forward-auth route should be loaded" },
        )
        .toBe(302);

      const response = await proxyRequest(
        proxyApi,
        fixtures.appHost,
        "/private",
        {
          headers: { Accept: "text/html,application/xhtml+xml" },
        },
      );
      const location = response.headers()["location"] ?? "";
      expect(location.startsWith(`${fixtures.publicUrl}/login?rd=`)).toBe(true);
      expect(decodeURIComponent(location)).toContain(
        `http://${fixtures.appHost}`,
      );
    });
  });

  test("anonymous non-HTML request gets 401 with no redirect", async () => {
    const response = await proxyRequest(
      proxyApi,
      fixtures.appHost,
      "/api/items",
      {
        headers: { Accept: "application/json" },
      },
    );
    expect(response.status()).toBe(401);
    expect(response.headers()["location"]).toBeUndefined();
  });

  test("a valid gateway cookie reaches the upstream with identity headers set by Charon", async () => {
    const token = await signInToken(management, fixtures.passthroughUser);
    const cookie = await mintGatewayCookie(management, token);

    const echo = await fetchEcho(proxyApi, fixtures.appHost, {
      headers: { Cookie: `${COOKIE_NAME}=${cookie}` },
    });
    expect(echo.headers["HTTP_X_FORWARDED_USER"]).toBe(
      fixtures.passthroughUser.email,
    );
    expect(echo.headers["HTTP_X_FORWARDED_GROUPS"]).toBe("passthrough");
    expect(echo.headers["HTTP_X_FORWARDED_NAME"]).toBe(
      fixtures.passthroughUser.name,
    );
  });

  test("client-supplied identity headers are replaced, not reflected, to the upstream", async () => {
    const token = await signInToken(management, fixtures.passthroughUser);
    const cookie = await mintGatewayCookie(management, token);

    const echo = await fetchEcho(proxyApi, fixtures.appHost, {
      headers: {
        Cookie: `${COOKIE_NAME}=${cookie}`,
        "X-Forwarded-User": "admin",
        "X-Forwarded-Groups": "admins",
        "X-Forwarded-Name": "Spoofed",
      },
    });
    expect(echo.headers["HTTP_X_FORWARDED_USER"]).toBe(
      fixtures.passthroughUser.email,
    );
    expect(echo.headers["HTTP_X_FORWARDED_GROUPS"]).toBe("passthrough");
    expect(echo.headers["HTTP_X_FORWARDED_NAME"]).toBe(
      fixtures.passthroughUser.name,
    );
  });

  test("the gateway cookie is stripped before the request is proxied upstream", async () => {
    const token = await signInToken(management, fixtures.passthroughUser);
    const cookie = await mintGatewayCookie(management, token);

    await test.step("Cookie alone: the upstream receives no Cookie header", async () => {
      const echo = await fetchEcho(proxyApi, fixtures.appHost, {
        headers: { Cookie: `${COOKIE_NAME}=${cookie}` },
      });
      expect(echo.headers["HTTP_COOKIE"]).toBeUndefined();
    });

    await test.step("Cookie among others: only the gateway cookie is removed", async () => {
      const echo = await fetchEcho(proxyApi, fixtures.appHost, {
        headers: { Cookie: `theme=dark; ${COOKIE_NAME}=${cookie}; lang=en` },
      });
      expect(echo.headers["HTTP_COOKIE"]).toBe("theme=dark; lang=en");
    });
  });

  test("a POST body reaches the upstream unchanged", async () => {
    const token = await signInToken(management, fixtures.passthroughUser);
    const cookie = await mintGatewayCookie(management, token);
    const payload = "name=gateway&note=forward-auth-body";

    const echo = await fetchEcho(proxyApi, fixtures.appHost, {
      method: "POST",
      headers: {
        Cookie: `${COOKIE_NAME}=${cookie}`,
        "Content-Type": "application/x-www-form-urlencoded",
      },
      data: payload,
    });
    expect(echo.bodyLength).toBe(Buffer.byteLength(payload));
  });

  test("a user without permission on the host gets 403", async () => {
    await test.step("Restrict the passthrough user to the app host only", async () => {
      await setUserHostPermissions(management, fixtures.passthroughUserId, {
        permission_mode: "deny_all",
        permitted_host_uuids: [fixtures.appHostUuid],
      });
    });

    try {
      // The permission write invalidates the gateway's decision cache. The cookie is minted after the
      // write so the check runs against the new grant.
      const token = await signInToken(management, fixtures.passthroughUser);
      const cookie = await mintGatewayCookie(management, token);
      const cookieHeaders = { Cookie: `${COOKIE_NAME}=${cookie}` };

      await test.step("The granted app host is proxied with 200", async () => {
        await fetchEcho(proxyApi, fixtures.appHost, { headers: cookieHeaders });
      });

      await test.step("The other host outside the grant is refused with 403", async () => {
        const response = await proxyRequest(
          proxyApi,
          fixtures.otherHost,
          ECHO_PATH,
          { headers: cookieHeaders },
        );
        expect(response.status()).toBe(403);
      });
    } finally {
      // Back to the default allow_all mode with no exceptions for the scenarios that follow.
      await setUserHostPermissions(management, fixtures.passthroughUserId, {
        permission_mode: "allow_all",
        permitted_host_uuids: [],
      });
    }
  });

  test("logout revokes the gateway cookie so the next navigation is redirected again", async () => {
    const token = await signInToken(management, fixtures.passthroughUser);
    const cookie = await mintGatewayCookie(management, token);

    await test.step("Cookie is valid before logout", async () => {
      const response = await proxyRequest(
        proxyApi,
        fixtures.appHost,
        ECHO_PATH,
        {
          headers: { Cookie: `${COOKIE_NAME}=${cookie}` },
        },
      );
      expect(response.status()).toBe(200);
    });

    await test.step("Logout expires the cookie on the cookie domain", async () => {
      const logout = await management.post("/api/v1/auth/logout", {
        headers: { Authorization: `Bearer ${token}` },
      });
      expect(logout.ok()).toBeTruthy();
      const cleared = gatewaySetCookieFrom(logout);
      expect(cleared).not.toBeNull();
      expect(cleared).toMatch(new RegExp(`^${COOKIE_NAME}=;`));
      expect(cleared).toContain("Max-Age=0");
    });

    await test.step("The old cookie now gets a 302 to sign-in again", async () => {
      const response = await proxyRequest(
        proxyApi,
        fixtures.appHost,
        ECHO_PATH,
        {
          headers: { Cookie: `${COOKIE_NAME}=${cookie}`, Accept: "text/html" },
        },
      );
      expect(response.status()).toBe(302);
      expect(response.headers()["location"] ?? "").toContain("/login?rd=");
    });
  });

  test.describe("sign-in page", () => {
    // These scenarios drive the login form, so they start with no admin session in the browser.
    test.use({ storageState: { cookies: [], origins: [] } });

    test("the sign-in page sends the signed-in user back to rd on the protected host", async ({
      page,
    }) => {
      const port = new URL(proxyOrigin).port || "80";
      const rd = `http://${fixtures.appHost}:${port}/private?x=1`;
      // The browser normalises the default port, so the navigation URL is compared in that form.
      const rdNavigation = new URL(rd).href;

      await page.goto(`/login?rd=${encodeURIComponent(rd)}`);
      await waitForLoadingComplete(page);

      const sessionRequest = page.waitForRequest(
        (request) =>
          request.url().endsWith("/api/v1/auth/forward-auth/session") &&
          request.method() === "POST" &&
          request.postDataJSON()?.rd === rd,
      );
      const rdRequest = page
        .waitForRequest((request) => request.url() === rdNavigation, {
          timeout: 15_000,
        })
        .catch(() => null);

      await page.getByLabel(/email/i).fill(fixtures.passthroughUser.email);
      // The field, not the "Show password" button, which the label query also matches.
      await page.locator('input[type="password"]').fill(fixtures.passthroughUser.password);
      await page.getByRole("button", { name: /sign in/i }).click();

      const response = await (await sessionRequest).response();
      const setCookie = (await response?.headersArray() ?? [])
        .filter((header) => header.name.toLowerCase() === "set-cookie")
        .map((header) => header.value)
        .find((value) => value.startsWith(`${COOKIE_NAME}=`)) ?? "";
      expect(setCookie).toContain(`Domain=${fixtures.cookieDomain}`);
      expect(setCookie).toContain("HttpOnly");
      expect(setCookie).toContain("SameSite=Lax");

      // The browser requests the rd URL itself; the host does not resolve in the runner, so the
      // request may fail after it is issued. The request event is what is asserted.
      expect(await rdRequest).not.toBeNull();
    });

    test("a foreign rd is ignored: no request leaves the management origin and the user stays in Charon", async ({
      page,
    }) => {
      const foreignRd = "https://evil.example.org/steal";
      const foreignRequests: string[] = [];
      page.on("request", (request) => {
        if (new URL(request.url()).hostname === "evil.example.org") {
          foreignRequests.push(request.url());
        }
      });

      await page.goto(`/login?rd=${encodeURIComponent(foreignRd)}`);
      await waitForLoadingComplete(page);
      await page.getByLabel(/email/i).fill(fixtures.passthroughUser.email);
      // The field, not the "Show password" button, which the label query also matches.
      await page.locator('input[type="password"]').fill(fixtures.passthroughUser.password);
      await page.getByRole("button", { name: /sign in/i }).click();

      // A rejected rd falls back to the same landing as an ordinary passthrough sign-in: the passthrough page.
      await expect(page).toHaveURL((url) => url.hostname !== "evil.example.org" && url.pathname === "/passthrough");
      expect(foreignRequests).toEqual([]);
    });
  });
});
