/**
 * Proxy host icon imported from an https image link (follows PR #2218).
 *
 * The Upload tab of the icon picker has a second field beside the file control: paste an https image link and
 * choose "Use this image". The link is only staged in the form. The server fetches it when the host form is
 * saved, so nothing is downloaded while the picker is open, and a cancelled form never reaches the server.
 *
 * The backend cannot reach an external https host from the test container, so the icon save is mocked in the
 * browser where the test needs a successful or failing server answer. The server's fetch, size and type checks
 * are covered by the Go handler suites. These tests run as the admin from the shared storage state.
 */

import { request as playwrightRequest } from "@playwright/test";

import { STORAGE_STATE } from "../constants";
import { test, expect } from "../fixtures/auth-fixtures";
import { getAuthTokenFromPage } from "../utils/api-helpers";
import { dismissNewDomainPromptIfPresent, waitForLoadingComplete } from "../utils/wait-helpers";

import type { APIRequestContext, Locator, Page } from "@playwright/test";

const LINK_ORIGIN = "https://icons.example.test";
const LINK_URL = `${LINK_ORIGIN}/app-icon.png`;
const ICON_PATH_PATTERN = /\/api\/v1\/proxy-hosts\/[^/]+\/icon$/;
const PNG_ICON = Buffer.from(
  "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNkYPhfDwAChwGA60e6kgAAAABJRU5ErkJggg==",
  "base64",
);

let management: APIRequestContext;
let hostName: string;
let hostUuid: string;
const createdUuids: string[] = [];

/** Opens the proxy host edit form for the fixture host from the list page. */
async function openHostForm(page: Page): Promise<void> {
  await page.goto("/proxy-hosts");
  await waitForLoadingComplete(page);
  await page.getByRole("row", { name: new RegExp(hostName) }).getByRole("button", { name: /edit/i }).click();
  await expect(page.getByLabel(/^name/i)).toHaveValue(hostName);
}

/** Opens the Add Proxy Host form from the list page and returns its dialog. */
async function openNewHostForm(page: Page): Promise<Locator> {
  await page.goto("/proxy-hosts");
  await waitForLoadingComplete(page);
  await page.getByRole("button", { name: /^add proxy host$/i }).first().click();
  const dialog = page.getByRole("dialog", { name: /add proxy host/i });
  await expect(dialog).toBeVisible();
  return dialog;
}

/** Fills the required fields of the Add Proxy Host form. */
async function fillNewHostForm(page: Page, dialog: Locator, name: string, domain: string): Promise<void> {
  await dialog.getByLabel(/^name\b/i).fill(name);
  await dialog.getByLabel(/domain names/i).fill(domain);
  await dialog.getByLabel(/^host$/i).fill("upstream-headers");
  await dialog.getByLabel(/^port$/i).fill("8080");
  await dismissNewDomainPromptIfPresent(page);
}

/** Opens the icon dialog from the form's "Change icon" button and waits for it to be shown. */
async function openIconDialog(page: Page): Promise<void> {
  await page.getByRole("button", { name: /change icon/i }).click();
  await expect(page.getByRole("dialog", { name: /choose an icon/i })).toBeVisible();
}

/** Switches the icon dialog to the Upload tab, where the link field lives. */
async function openUploadTab(page: Page): Promise<void> {
  await page.getByRole("tab", { name: /upload/i }).click();
  await expect(page.getByLabel(/import an image from a link/i)).toBeVisible();
}

/** Types into the link field of the Upload tab. */
async function typeLink(page: Page, url: string): Promise<void> {
  await page.getByLabel(/import an image from a link/i).fill(url);
}

/** Clicks "Use this image" in the Upload tab. */
async function clickUseThisImage(page: Page): Promise<void> {
  await page.getByRole("button", { name: /^use this image$/i }).click();
}

/** Serves a small PNG for the link, so the form's preview image of the link loads. */
async function serveLinkImage(page: Page): Promise<void> {
  await page.route(`${LINK_ORIGIN}/**`, async (route) => {
    await route.fulfill({ status: 200, contentType: "image/png", body: PNG_ICON });
  });
}

/** Waits for the icon save request the host form sends after Save, and returns it. */
function nextIconSaveRequest(page: Page) {
  return page.waitForRequest((request) => request.method() === "PUT" && ICON_PATH_PATTERN.test(new URL(request.url()).pathname));
}

/** Records every request to the link host and every icon PUT, to prove nothing reached the network. */
function trackLinkAndIconRequests(page: Page): string[] {
  const seen: string[] = [];
  page.on("request", (request) => {
    const url = new URL(request.url());
    const isIconPut = request.method() === "PUT" && ICON_PATH_PATTERN.test(url.pathname);
    if (request.url().startsWith(LINK_ORIGIN) || isIconPut) {
      seen.push(`${request.method()} ${request.url()}`);
    }
  });
  return seen;
}

/** Saves the host form and waits for the save request to finish. */
async function saveHostForm(page: Page): Promise<void> {
  const saved = page.waitForResponse(
    (response) => response.url().includes("/api/v1/proxy-hosts") && response.request().method() !== "GET",
  );
  await page.getByRole("button", { name: /^save$/i }).click();
  await saved;
}

/** Reads the icon the API stores for the fixture host, or null when there is none. */
async function storedIcon(): Promise<Record<string, unknown> | null> {
  const response = await management.get(`/api/v1/proxy-hosts/${hostUuid}/icon`, { failOnStatusCode: false });
  if (response.status() === 404) {
    return null;
  }
  expect(response.ok()).toBeTruthy();
  const body = (await response.json()) as { icon: Record<string, unknown> };
  return body.icon;
}

test.describe("Proxy host icon from an image link (follows PR #2218)", () => {
  test.describe.configure({ mode: "serial" });

  test.beforeAll(async ({ browser }) => {
    const context = await browser.newContext({ storageState: STORAGE_STATE });
    const page = await context.newPage();
    await page.goto("/");
    await waitForLoadingComplete(page);
    const adminToken = await getAuthTokenFromPage(page);
    management = await playwrightRequest.newContext({
      baseURL: new URL(page.url()).origin,
      extraHTTPHeaders: { Authorization: `Bearer ${adminToken}` },
    });

    const run = `link-icon-${Date.now()}`;
    hostName = `Link icon host ${run}`;
    const created = await management.post("/api/v1/proxy-hosts", {
      data: {
        domain_names: `${run}.example.test`,
        forward_scheme: "http",
        forward_host: "upstream-headers",
        forward_port: 8080,
        name: hostName,
      },
    });
    expect(created.ok()).toBeTruthy();
    hostUuid = ((await created.json()) as { uuid: string }).uuid;
    await context.close();
  });

  test.beforeEach(async () => {
    // Start every test with no icon. DELETE is idempotent, so this is safe before the first icon is set.
    const response = await management.delete(`/api/v1/proxy-hosts/${hostUuid}/icon`);
    expect(response.ok()).toBeTruthy();
  });

  test.afterAll(async () => {
    // Hosts created through the form are removed so later specs see only their own fixtures.
    for (const uuid of createdUuids) {
      await management.delete(`/api/v1/proxy-hosts/${uuid}`);
    }
    await management.dispose();
  });

  test("a link staged in a new host's form is saved with the host as an upload icon", async ({ page }) => {
    await serveLinkImage(page);
    const run = `link-new-${Date.now()}`;
    const dialog = await openNewHostForm(page);
    await fillNewHostForm(page, dialog, `Link new host ${run}`, `${run}.example.test`);
    await openIconDialog(page);
    await openUploadTab(page);
    await typeLink(page, LINK_URL);
    await clickUseThisImage(page);

    await test.step("the picker closes and the form row previews the linked image", async () => {
      await expect(page.getByRole("dialog", { name: /choose an icon/i })).toBeHidden();
      await expect(page.getByTestId("host-icon-preview-image")).toHaveAttribute("src", LINK_URL);
    });

    await test.step("saving the new host sends the link to the icon API", async () => {
      const iconSave = nextIconSaveRequest(page);
      const created = page.waitForResponse(
        (response) =>
          new URL(response.url()).pathname === "/api/v1/proxy-hosts" && response.request().method() === "POST",
      );
      // The server is mocked for the icon save, since it cannot fetch an external link from the test container.
      await page.route(ICON_PATH_PATTERN, async (route) => {
        if (route.request().method() !== "PUT") {
          await route.fallback();
          return;
        }
        await route.fulfill({
          status: 200,
          json: { host_uuid: "mocked", icon: { source: "upload" }, updated_at: new Date().toISOString() },
        });
      });
      await dialog.getByRole("button", { name: /^save$/i }).click();

      const createdResponse = await created;
      expect(createdResponse.status()).toBe(201);
      createdUuids.push(((await createdResponse.json()) as { uuid: string }).uuid);

      const request = await iconSave;
      expect(request.postDataJSON()).toEqual({ source: "link", url: LINK_URL });
      await expect(dialog).toBeHidden();
    });

    await page.unroute(ICON_PATH_PATTERN);
  });

  test("a link staged on an existing host and saved with Enter is sent to the icon API on Save", async ({ page }) => {
    await serveLinkImage(page);
    await openHostForm(page);
    await openIconDialog(page);
    await openUploadTab(page);
    await page.getByLabel(/import an image from a link/i).fill(LINK_URL);
    await page.getByLabel(/import an image from a link/i).press("Enter");

    await expect(page.getByRole("dialog", { name: /choose an icon/i })).toBeHidden();
    await expect(page.getByTestId("host-icon-preview-image")).toHaveAttribute("src", LINK_URL);

    await page.route(ICON_PATH_PATTERN, async (route) => {
      if (route.request().method() !== "PUT") {
        await route.fallback();
        return;
      }
      await route.fulfill({
        status: 200,
        json: { host_uuid: hostUuid, icon: { source: "upload" }, updated_at: new Date().toISOString() },
      });
    });
    const iconSave = nextIconSaveRequest(page);
    await saveHostForm(page);

    await test.step("the link is sent to the icon API when the host is saved", async () => {
      const request = await iconSave;
      expect(request.postDataJSON()).toEqual({ source: "link", url: LINK_URL });
    });

    await page.unroute(ICON_PATH_PATTERN);
  });

  test("cancelling the host form discards a staged link and leaves the saved icon unchanged", async ({ page }) => {
    await serveLinkImage(page);
    const existingIcon = await management.put(`/api/v1/proxy-hosts/${hostUuid}/icon`, {
      data: { source: "emoji", emoji: "🎁" },
    });
    expect(existingIcon.ok()).toBeTruthy();

    const seen = trackLinkAndIconRequests(page);
    await openHostForm(page);
    await openIconDialog(page);
    await openUploadTab(page);
    await typeLink(page, LINK_URL);
    await clickUseThisImage(page);
    await expect(page.getByTestId("host-icon-preview-image")).toHaveAttribute("src", LINK_URL);

    await page.getByRole("button", { name: /^cancel$/i }).click();

    await test.step("no icon request was sent for the cancelled link", async () => {
      expect(seen.filter((entry) => entry.startsWith("PUT"))).toEqual([]);
    });

    await test.step("the host keeps its saved icon", async () => {
      await expect.poll(storedIcon).toEqual(expect.objectContaining({ source: "emoji", emoji: "🎁" }));
      await openHostForm(page);
      await openIconDialog(page);
      await expect(page.getByRole("button", { name: /remove icon/i })).toBeVisible();
    });
  });

  test.describe("client-side checks", () => {
    test("choosing the link field with nothing typed shows a hint and stages nothing", async ({ page }) => {
      const seen = trackLinkAndIconRequests(page);
      await openHostForm(page);
      await openIconDialog(page);
      await openUploadTab(page);
      await clickUseThisImage(page);

      await expect(page.getByRole("alert").filter({ hasText: "Paste a link to an image first." })).toBeVisible();
      await expect(page.getByRole("dialog", { name: /choose an icon/i })).toBeVisible();
      await expect(page.getByTestId("host-icon-preview-image")).toHaveCount(0);
      expect(seen).toEqual([]);
    });

    test("a link that does not start with https:// shows a hint and stages nothing", async ({ page }) => {
      const seen = trackLinkAndIconRequests(page);
      await openHostForm(page);
      await openIconDialog(page);
      await openUploadTab(page);
      await typeLink(page, "http://example.com/icon.png");
      await clickUseThisImage(page);

      await expect(page.getByRole("alert").filter({ hasText: "The link must start with https://." })).toBeVisible();
      await expect(page.getByRole("dialog", { name: /choose an icon/i })).toBeVisible();
      await expect(page.getByTestId("host-icon-preview-image")).toHaveCount(0);
      expect(seen).toEqual([]);
    });
  });

  test("a failed link fetch after Save keeps the host saved, keeps the form open, and Save retries only the icon", async ({
    page,
  }) => {
    await serveLinkImage(page);
    const run = `link-retry-${Date.now()}`;
    const dialog = await openNewHostForm(page);
    await fillNewHostForm(page, dialog, `Link retry host ${run}`, `${run}.example.test`);
    await openIconDialog(page);
    await openUploadTab(page);
    await typeLink(page, LINK_URL);
    await clickUseThisImage(page);

    // The first icon save fails the way a link the server cannot download does; the retry then succeeds.
    let iconSaves = 0;
    await page.route(ICON_PATH_PATTERN, async (route) => {
      if (route.request().method() !== "PUT") {
        await route.fallback();
        return;
      }
      iconSaves += 1;
      if (iconSaves === 1) {
        await route.fulfill({
          status: 502,
          json: { error: "Charon could not download the image from that link.", error_code: "icon_download_failed" },
        });
        return;
      }
      await route.fulfill({
        status: 200,
        json: { host_uuid: "mocked", icon: { source: "upload" }, updated_at: new Date().toISOString() },
      });
    });

    let hostCreates = 0;
    page.on("request", (request) => {
      if (request.method() === "POST" && new URL(request.url()).pathname === "/api/v1/proxy-hosts") {
        hostCreates += 1;
      }
    });

    await test.step("the host is saved but the form stays open with the icon error", async () => {
      const created = page.waitForResponse(
        (response) =>
          new URL(response.url()).pathname === "/api/v1/proxy-hosts" && response.request().method() === "POST",
      );
      await dialog.getByRole("button", { name: /^save$/i }).click();
      const createdResponse = await created;
      expect(createdResponse.status()).toBe(201);
      createdUuids.push(((await createdResponse.json()) as { uuid: string }).uuid);

      await expect(page.getByText(/your proxy host was saved, but its icon could not be saved/i)).toBeVisible();
      await expect(dialog).toBeVisible();
      await expect(dialog.getByText(/host saved\. save retries only the icon\./i)).toBeVisible();
    });

    await test.step("Save again retries only the icon and does not create the host a second time", async () => {
      // The error toast stays over the Save button while the pointer rests on it, so Save is focused and
      // activated from the keyboard rather than clicked.
      await dialog.getByRole("button", { name: /^save$/i }).focus();
      await page.keyboard.press("Enter");
      await expect(dialog).toBeHidden();

      expect(iconSaves).toBe(2);
      expect(hostCreates).toBe(1);
    });

    await page.unroute(ICON_PATH_PATTERN);
  });
});
