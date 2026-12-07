/**
 * Passthrough landing and app launcher (GitHub #2201, #2202).
 *
 * A passthrough user is restricted to the apps an admin has granted. After sign-in they must land on
 * their own page (/passthrough), never on the admin shell, and that page lists one tile per granted,
 * enabled, non-wildcard proxy host. A visit that started at an internal page returns there after
 * sign-in; a foreign `rd` destination is covered by proxy-host-forward-auth.spec.ts.
 *
 * Every test is test.fixme until its implementation commit lands (see the commit slicing in GitHub
 * #2201). The fixture hosts and users are created through the management API under the admin storage
 * state; the launcher is then read as the passthrough user through the login page.
 */

import { readFileSync } from "node:fs";

import { request as playwrightRequest } from "@playwright/test";

import { STORAGE_STATE, TEST_PASSWORD } from "../constants";
import { test, expect } from "../fixtures/auth-fixtures";
import { createUserViaApi, getAuthTokenFromPage } from "../utils/api-helpers";
import { waitForLoadingComplete } from "../utils/wait-helpers";

import type { APIRequestContext, Page } from "@playwright/test";

const PASSTHROUGH_PASSWORD = "Passthrough-Launcher-2201!";
const PNG_ICON = readFileSync(new URL("../fixtures/icons/icon.png", import.meta.url));
const ADMIN_EMAIL = process.env.E2E_TEST_EMAIL || "e2e-test@example.com";
const ICON_PATH_PREFIX = "/api/v1/auth/host-icons/";

interface LauncherHostFixture {
  uuid: string;
  name: string;
  domain: string;
}

interface LauncherFixtures {
  run: string;
  passthroughUser: { email: string; name: string; password: string };
  /** Enabled, granted, has a first domain: appears on the launcher. Name sorts first. */
  audiobooks: LauncherHostFixture;
  /** Enabled, not granted: absent from the launcher. */
  blockedApp: LauncherHostFixture;
  /** Enabled, granted, wildcard-only domain: absent from the launcher. */
  wildcardOnly: LauncherHostFixture;
  /** Disabled, granted: absent from the launcher. */
  disabledApp: LauncherHostFixture;
  /** Enabled, granted, no icon yet: shows the letter fallback. Name sorts last. */
  recipes: LauncherHostFixture;
}

let fixtures: LauncherFixtures;
let management: APIRequestContext;

/** Creates a proxy host through the management API and returns its UUID with its first domain. */
async function createHost(
  label: string,
  run: string,
  overrides: { domain?: string; name: string; enabled?: boolean; sslForced?: boolean },
): Promise<LauncherHostFixture> {
  const domain = overrides.domain ?? `${label}-${run}.example.test`;
  const body = {
    domain_names: domain,
    forward_scheme: "http",
    forward_host: "upstream-headers",
    forward_port: 8080,
    name: overrides.name,
    enabled: overrides.enabled ?? true,
    ssl_forced: overrides.sslForced ?? false,
  };
  const response = await management.post("/api/v1/proxy-hosts", { data: body });
  expect(response.ok()).toBeTruthy();
  const created = (await response.json()) as { uuid: string };
  return { uuid: created.uuid, name: overrides.name, domain };
}

/** Removes any icon from every fixture host so each test starts with no icons. Idempotent per the API. */
async function clearIcons(): Promise<void> {
  for (const host of [
    fixtures.audiobooks,
    fixtures.blockedApp,
    fixtures.wildcardOnly,
    fixtures.disabledApp,
    fixtures.recipes,
  ]) {
    const response = await management.delete(`/api/v1/proxy-hosts/${host.uuid}/icon`);
    expect(response.ok()).toBeTruthy();
  }
}

/** Fills and submits the sign-in form on the page the browser is already showing (no reload). */
async function submitSignInForm(page: Page, email: string, password: string): Promise<void> {
  await waitForLoadingComplete(page);
  await page.getByLabel(/email/i).fill(email);
  // The field, not the "Show password" button, which the label query also matches.
  await page.locator('input[type="password"]').fill(password);
  await page.getByRole("button", { name: /sign in/i }).click();
}

/** Signs in through the login page with the given credentials and waits for the app to settle. */
async function signIn(page: Page, email: string, password: string): Promise<void> {
  await page.goto("/login");
  await submitSignInForm(page, email, password);
}

/** The launcher's heading is the page's identity for passthrough users (copy from the passthrough.title key). */
function launcherHeading(page: Page) {
  return page.getByRole("heading", { name: /your apps/i });
}

/**
 * Any passthrough landing page is identified by its level-1 heading. The redirect tests use this so they
 * do not depend on the launcher copy, which arrives with the launcher page (its own commit).
 */
function landingHeading(page: Page) {
  return page.getByRole("heading", { level: 1 });
}

/** One launcher tile is a link whose accessible name is the host's display name. */
function tileFor(page: Page, name: string) {
  return page.getByRole("link", { name, exact: true });
}

test.describe("Passthrough landing and app launcher (GitHub #2201)", () => {
  test.describe.configure({ mode: "serial" });

  test.beforeAll(async ({ browser }) => {
    const context = await browser.newContext({ storageState: STORAGE_STATE });
    const page = await context.newPage();
    await page.goto("/");
    await waitForLoadingComplete(page);
    const adminToken = await getAuthTokenFromPage(page);
    const managementOrigin = new URL(page.url()).origin;
    management = await playwrightRequest.newContext({
      baseURL: managementOrigin,
      extraHTTPHeaders: { Authorization: `Bearer ${adminToken}` },
    });

    const run = `pl-${Date.now()}`;
    const audiobooks = await createHost("audiobooks", run, {
      name: "Audiobooks",
      sslForced: true,
    });
    const blockedApp = await createHost("blocked", run, { name: "Blocked app" });
    const wildcardOnly = await createHost("wildcard", run, {
      domain: `*.wild-${run}.example.test`,
      name: "Wildcard app",
    });
    const disabledApp = await createHost("disabled", run, {
      name: "Disabled app",
      enabled: false,
    });
    const recipes = await createHost("recipes", run, { name: "Recipes" });

    const passthroughUser = {
      email: `passthrough-${run}@test.local`,
      name: `Passthrough ${run}`,
      password: PASSTHROUGH_PASSWORD,
      role: "passthrough" as const,
    };
    const created = await createUserViaApi(page, passthroughUser);

    // The grant is the only way a passthrough user reaches a host: deny_all plus an explicit list.
    const permissions = await management.put(`/api/v1/users/${created.id}/permissions`, {
      data: {
        permission_mode: "deny_all",
        permitted_host_uuids: [audiobooks, wildcardOnly, disabledApp, recipes].map((h) => h.uuid),
      },
    });
    expect(permissions.ok()).toBeTruthy();

    fixtures = {
      run,
      passthroughUser,
      audiobooks,
      blockedApp,
      wildcardOnly,
      disabledApp,
      recipes,
    };
    await context.close();
  });

  test.describe("redirect after sign-in", () => {
    test.use({ storageState: { cookies: [], origins: [] } });

    test("passthrough sign-in without rd lands on /passthrough", async ({ page }) => {
      await signIn(page, fixtures.passthroughUser.email, fixtures.passthroughUser.password);

      await expect(page).toHaveURL(/\/passthrough$/);
      await expect(landingHeading(page)).toBeVisible();
    });

    test(
      "passthrough user is sent to /passthrough from /, /proxy-hosts, /settings, /tasks/backups",
      async ({ page }) => {
        await signIn(page, fixtures.passthroughUser.email, fixtures.passthroughUser.password);
        await expect(page).toHaveURL(/\/passthrough$/);

        for (const path of ["/", "/proxy-hosts", "/settings", "/tasks/backups"]) {
          await test.step(`navigate to ${path}`, async () => {
            await page.goto(path);
            await expect(page).toHaveURL(/\/passthrough$/);
            await expect(landingHeading(page)).toBeVisible();
          });
        }
      },
    );

    test("admin sign-in returns to the page first requested", async ({ page }) => {
      // The guard redirects in-app and sets state.from; signing in on that page (not a reload) keeps it.
      await page.goto("/certificates");
      await expect(page).toHaveURL(/\/login/);

      await submitSignInForm(page, ADMIN_EMAIL, TEST_PASSWORD);

      await expect(page).toHaveURL(/\/certificates$/);
    });
  });

  test.describe("launcher contents", () => {
    test.use({ storageState: { cookies: [], origins: [] } });

    // Icon tests need every fixture host icon-free first; only these describes touch icons.
    test.beforeEach(async () => {
      await clearIcons();
    });

    test.fixme(
      "launcher lists only granted, enabled, non-wildcard hosts with the right link",
      async ({ page }) => {
        await signIn(page, fixtures.passthroughUser.email, fixtures.passthroughUser.password);
        await waitForLoadingComplete(page);

        await test.step("granted and enabled hosts are shown", async () => {
          await expect(tileFor(page, fixtures.audiobooks.name)).toBeVisible();
          await expect(tileFor(page, fixtures.recipes.name)).toBeVisible();
        });

        await test.step("the link points at the first domain with the https scheme of ssl_forced", async () => {
          await expect(tileFor(page, fixtures.audiobooks.name)).toHaveAttribute(
            "href",
            `https://${fixtures.audiobooks.domain}`,
          );
          await expect(tileFor(page, fixtures.recipes.name)).toHaveAttribute(
            "href",
            `http://${fixtures.recipes.domain}`,
          );
        });

        await test.step("ungranted, wildcard-only and disabled hosts are absent", async () => {
          await expect(tileFor(page, fixtures.blockedApp.name)).toHaveCount(0);
          await expect(tileFor(page, fixtures.wildcardOnly.name)).toHaveCount(0);
          await expect(tileFor(page, fixtures.disabledApp.name)).toHaveCount(0);
        });

        await test.step("tiles are sorted by name, case-insensitively", async () => {
          const tiles = page.getByRole("link", { name: /audiobooks|recipes/i });
          await expect(tiles).toHaveCount(2);
          await expect(tiles.nth(0)).toContainText(fixtures.audiobooks.name);
          await expect(tiles.nth(1)).toContainText(fixtures.recipes.name);
        });
      },
    );

    test.fixme("a host without an icon shows its first letter", async ({ page }) => {
      await signIn(page, fixtures.passthroughUser.email, fixtures.passthroughUser.password);
      await waitForLoadingComplete(page);

      await expect(tileFor(page, fixtures.recipes.name).getByText("R", { exact: true })).toBeVisible();
    });

    test.fixme("an uploaded icon appears on the launcher", async ({ page }) => {
      await test.step("admin uploads a PNG icon for the Audiobooks host", async () => {
        const response = await management.post(`/api/v1/proxy-hosts/${fixtures.audiobooks.uuid}/icon`, {
          multipart: { icon: { name: "icon.png", mimeType: "image/png", buffer: PNG_ICON } },
        });
        expect(response.ok()).toBeTruthy();
      });

      await signIn(page, fixtures.passthroughUser.email, fixtures.passthroughUser.password);
      await waitForLoadingComplete(page);

      await test.step("the tile image is a same-origin host-icons URL that loads", async () => {
        // The decorative image has alt="" and therefore no accessible role; the tile's <img> is located within it.
        const image = tileFor(page, fixtures.audiobooks.name).locator("img");
        await expect(image).toHaveAttribute("src", new RegExp(`^${ICON_PATH_PREFIX}`));
        await expect
          .poll(() => image.evaluate((element: HTMLImageElement) => element.naturalWidth))
          .toBeGreaterThan(0);
      });
    });

    test.fixme(
      "a Lucide icon and an emoji icon render on the launcher without an icon request",
      async ({ page }) => {
        await test.step("admin sets a Lucide gift icon and an emoji icon", async () => {
          const lucide = await management.put(
            `/api/v1/proxy-hosts/${fixtures.audiobooks.uuid}/icon`,
            {
              data: {
                source: "lucide",
                lucide_name: "gift",
                fg_color: "#ffffff",
                bg_color: "#7c3aed",
              },
            },
          );
          expect(lucide.ok()).toBeTruthy();

          const emoji = await management.put(`/api/v1/proxy-hosts/${fixtures.recipes.uuid}/icon`, {
            data: { source: "emoji", emoji: "🍲" },
          });
          expect(emoji.ok()).toBeTruthy();
        });

        const iconRequests: string[] = [];
        page.on("request", (request) => {
          if (new URL(request.url()).pathname.startsWith(ICON_PATH_PREFIX)) {
            iconRequests.push(request.url());
          }
        });

        await signIn(page, fixtures.passthroughUser.email, fixtures.passthroughUser.password);
        await waitForLoadingComplete(page);

        await test.step("the Lucide tile draws an svg with the chosen colours", async () => {
          const glyph = tileFor(page, fixtures.audiobooks.name).locator("svg");
          await expect(glyph).toBeVisible();
          await expect(glyph).toHaveCSS("color", "rgb(255, 255, 255)");
          // The svg sits inside the coloured square, which carries the background colour.
          await expect(glyph.locator("xpath=..")).toHaveCSS("background-color", "rgb(124, 58, 237)");
        });

        await test.step("the emoji tile renders the emoji as text", async () => {
          await expect(tileFor(page, fixtures.recipes.name).getByText("🍲", { exact: true })).toBeVisible();
        });

        await test.step("neither glyph triggers a request to the host-icons route", async () => {
          expect(iconRequests).toEqual([]);
        });
      },
    );

    test.fixme(
      "a new passthrough user created without a permission mode sees the empty state",
      async ({ page }) => {
        const run = `${fixtures.run}-empty`;
        const emptyUser = {
          email: `passthrough-empty-${run}@test.local`,
          name: `Empty passthrough ${run}`,
          password: PASSTHROUGH_PASSWORD,
          role: "passthrough" as const,
        };

        await test.step("admin creates the user without a permission_mode", async () => {
          const response = await management.post("/api/v1/users", { data: emptyUser });
          expect(response.ok()).toBeTruthy();
        });

        await signIn(page, emptyUser.email, emptyUser.password);
        await waitForLoadingComplete(page);

        await expect(launcherHeading(page)).toBeVisible();
        await expect(page.getByText(/no apps have been shared with you yet/i)).toBeVisible();
        await expect(page.getByRole("link", { name: /audiobooks|recipes/i })).toHaveCount(0);
      },
    );
  });

  test.describe("launcher page behaviour", () => {
    test.use({ storageState: { cookies: [], origins: [] } });

    test.beforeEach(async () => {
      await clearIcons();
    });

    test.fixme("the launcher heading takes focus when the page loads", async ({ page }) => {
      await signIn(page, fixtures.passthroughUser.email, fixtures.passthroughUser.password);
      await waitForLoadingComplete(page);

      await expect(launcherHeading(page)).toBeFocused();
    });

    test.fixme("tiles are reachable with the keyboard in launcher order", async ({ page }) => {
      await signIn(page, fixtures.passthroughUser.email, fixtures.passthroughUser.password);
      await waitForLoadingComplete(page);

      const audiobooks = tileFor(page, fixtures.audiobooks.name);
      const recipes = tileFor(page, fixtures.recipes.name);
      await audiobooks.focus();
      await expect(audiobooks).toBeFocused();
      await page.keyboard.press("Tab");
      await expect(recipes).toBeFocused();
    });

    test.fixme("clicking a tile navigates to the host's launch URL", async ({ page }) => {
      await signIn(page, fixtures.passthroughUser.email, fixtures.passthroughUser.password);
      await waitForLoadingComplete(page);

      // The launch host does not resolve in the runner, so the navigation may fail after it is issued.
      // The request event is what is asserted, as in proxy-host-forward-auth.spec.ts.
      const launchRequest = page.waitForRequest(
        (request) => new URL(request.url()).hostname === fixtures.recipes.domain,
      );
      await tileFor(page, fixtures.recipes.name).click();
      expect(await launchRequest).toBeTruthy();
    });

    test.fixme("logout returns the passthrough user to the sign-in page", async ({ page }) => {
      await signIn(page, fixtures.passthroughUser.email, fixtures.passthroughUser.password);
      await waitForLoadingComplete(page);

      await page.getByRole("button", { name: /logout/i }).click();

      await expect(page).toHaveURL(/\/login/);
    });
  });
});
