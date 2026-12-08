/**
 * Proxy host icon picker (GitHub #2201).
 *
 * The proxy host form has an icon picker with four tabs: selfh.st library search, file upload, a Lucide
 * symbol with two colours, and a single emoji. Choosing one only stages it; the icon is saved with the
 * host. A file or link image opens a crop step first (PR #2220), and the cropped square is what gets saved.
 * The upload tests cover the crop step that a file upload opens (PR #2220). These tests run as the admin
 * from the shared storage state.
 *
 * The selfh.st library needs live internet on the backend, so the library tab is exercised against a
 * mocked Charon library endpoint. Downloading and re-encoding a library icon is covered by the Go
 * httptest suites, not here.
 *
 * The picker lives in the proxy host form, a role=dialog itself. The icon dialog is found by its title.
 */

import { readFileSync } from "node:fs";

import { request as playwrightRequest } from "@playwright/test";

import { STORAGE_STATE } from "../constants";
import { test, expect } from "../fixtures/auth-fixtures";
import { getAuthTokenFromPage } from "../utils/api-helpers";
import {
  NON_SQUARE_PNG,
  OVERSIZED_PNG,
  pngSize,
} from "../utils/icon-png-fixtures";
import { waitForLoadingComplete } from "../utils/wait-helpers";

import type { APIRequestContext, Page } from "@playwright/test";

const PNG_ICON = readFileSync(
  new URL("../fixtures/icons/icon.png", import.meta.url),
);
/** An SVG with an embedded script, given a .png name so the client pre-check passes and the server decides. */
const SVG_WITH_SCRIPT = readFileSync(
  new URL("../fixtures/icons/evil.svg", import.meta.url),
);
const ICON_UPLOAD_PATTERN = /\/api\/v1\/proxy-hosts\/[^/]+\/icon$/;
const FIVE_HUNDRED_TWELVE_KIB = 512 * 1024;

let management: APIRequestContext;
let hostName: string;
let hostUuid: string;

/** Opens the proxy host edit form for the fixture host from the list page. */
async function openHostForm(page: Page): Promise<void> {
  await page.goto("/proxy-hosts");
  await waitForLoadingComplete(page);
  await page
    .getByRole("row", { name: new RegExp(hostName) })
    .getByRole("button", { name: /edit/i })
    .click();
  await expect(page.getByLabel(/^name/i)).toHaveValue(hostName);
}

/** Opens the icon dialog from the form's "Change" button and waits for it to be shown. */
async function openIconDialog(page: Page): Promise<void> {
  await page.getByRole("button", { name: /change icon/i }).click();
  await expect(
    page.getByRole("dialog", { name: /choose an icon/i }),
  ).toBeVisible();
}

/** Saves the host form and waits for the save request to finish. */
async function saveHostForm(page: Page): Promise<void> {
  const saved = page.waitForResponse(
    (response) =>
      response.url().includes("/api/v1/proxy-hosts") &&
      response.request().method() !== "GET",
  );
  await page.getByRole("button", { name: /^save$/i }).click();
  await saved;
}

/** Reads the icon the API stores for the fixture host, or null when there is none. */
async function storedIcon(): Promise<Record<string, unknown> | null> {
  const response = await management.get(
    `/api/v1/proxy-hosts/${hostUuid}/icon`,
    { failOnStatusCode: false },
  );
  if (response.status() === 404) {
    return null;
  }
  expect(response.ok()).toBeTruthy();
  const body = (await response.json()) as { icon: Record<string, unknown> };
  return body.icon;
}

test.describe("Proxy host icon picker (GitHub #2201)", () => {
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

    const run = `icon-${Date.now()}`;
    hostName = `Icon host ${run}`;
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
    const response = await management.delete(
      `/api/v1/proxy-hosts/${hostUuid}/icon`,
    );
    expect(response.ok()).toBeTruthy();
  });

  test.describe("library tab (selfh.st)", () => {
    test("library search shows a suggestion for a host without an icon, results and CC BY attribution", async ({
      page,
    }) => {
      await page.route("**/api/v1/host-icons/library*", async (route) => {
        await route.fulfill({
          status: 200,
          json: {
            icons: [
              {
                reference: "jellyfin",
                name: "Jellyfin",
                preview_url:
                  "https://cdn.jsdelivr.net/gh/selfhst/icons@main/webp/jellyfin.webp",
              },
            ],
            attribution: {
              text: "Icons from selfh.st",
              license: "CC BY 4.0",
              url: "https://selfh.st/icons/",
            },
          },
        });
      });

      await openHostForm(page);
      await openIconDialog(page);

      await test.step("the library tab suggests an icon from the host name", async () => {
        await page.getByRole("tab", { name: /library/i }).click();
        await expect(page.getByText(/suggested/i)).toBeVisible();
      });

      await test.step("searching shows matching icons", async () => {
        await page.getByRole("searchbox").fill("jellyfin");
        await expect(
          page.getByRole("button", { name: /jellyfin/i }),
        ).toBeVisible();
      });

      await test.step("attribution names selfh.st, its licence and links to it", async () => {
        await expect(page.getByText(/icons from selfh\.st/i)).toBeVisible();
        await expect(page.getByText(/CC BY 4\.0/)).toBeVisible();
        await expect(
          page.getByRole("link", { name: /selfh\.st/i }),
        ).toHaveAttribute("href", "https://selfh.st/icons/");
      });
    });

    test("library tab shows the unavailable message when Charon cannot reach the library, and other tabs still work", async ({
      page,
    }) => {
      await page.route("**/api/v1/host-icons/library*", async (route) => {
        await route.fulfill({
          status: 503,
          json: {
            error: "Icon library is unavailable",
            error_code: "icon_library_unavailable",
          },
        });
      });

      await openHostForm(page);
      await openIconDialog(page);
      await page.getByRole("tab", { name: /library/i }).click();

      await expect(page.getByText(/can't be reached right now/i)).toBeVisible();

      await page.getByRole("tab", { name: /upload/i }).click();
      await expect(page.getByLabel(/^upload an image/i)).toBeVisible();
    });
  });

  test.describe("upload tab", () => {
    test("admin uploads a PNG icon in the proxy host form and it persists after reload", async ({
      page,
    }) => {
      await openHostForm(page);
      await openIconDialog(page);
      await page.getByRole("tab", { name: /upload/i }).click();
      await page.getByLabel(/^upload an image/i).setInputFiles({
        name: "icon.png",
        mimeType: "image/png",
        buffer: PNG_ICON,
      });
      await expect(
        page.getByRole("heading", { name: /frame your icon/i }),
      ).toBeVisible();
      await page.getByRole("button", { name: /^use this icon$/i }).click();
      await saveHostForm(page);

      await test.step("the API stores an upload icon for the host", async () => {
        await expect
          .poll(storedIcon)
          .toEqual(expect.objectContaining({ source: "upload" }));
      });

      await test.step("the saved icon is still shown after a reload", async () => {
        await openHostForm(page);
        await openIconDialog(page);
        await expect(
          page.getByRole("button", { name: /remove icon/i }),
        ).toBeVisible();
      });
    });

    test("a non-square upload is stored as a square icon", async ({
      page,
    }) => {
      await openHostForm(page);
      await openIconDialog(page);
      await page.getByRole("tab", { name: /upload/i }).click();
      await page.getByLabel(/^upload an image/i).setInputFiles({
        name: "wide.png",
        mimeType: "image/png",
        buffer: NON_SQUARE_PNG,
      });
      await expect(
        page.getByRole("heading", { name: /frame your icon/i }),
      ).toBeVisible();
      await page.getByRole("button", { name: /^use this icon$/i }).click();
      await saveHostForm(page);

      await test.step("the stored icon is an upload", async () => {
        await expect
          .poll(storedIcon)
          .toEqual(expect.objectContaining({ source: "upload" }));
      });

      await test.step("the served bytes are square, sized from the 64×32 source", async () => {
        const response = await management.get(
          `/api/v1/auth/host-icons/${hostUuid}`,
        );
        expect(response.ok()).toBeTruthy();
        expect(pngSize(await response.body())).toEqual({
          width: 32,
          height: 32,
        });
      });
    });

    test("Back from the file crop step stages nothing", async ({
      page,
    }) => {
      const seen: string[] = [];
      page.on("request", (request) => {
        if (
          request.method() !== "GET" &&
          ICON_UPLOAD_PATTERN.test(new URL(request.url()).pathname)
        ) {
          seen.push(request.url());
        }
      });

      await openHostForm(page);
      await openIconDialog(page);
      await page.getByRole("tab", { name: /upload/i }).click();
      await page.getByLabel(/^upload an image/i).setInputFiles({
        name: "wide.png",
        mimeType: "image/png",
        buffer: NON_SQUARE_PNG,
      });
      await expect(
        page.getByRole("heading", { name: /frame your icon/i }),
      ).toBeVisible();
      await page.getByRole("button", { name: /^back$/i }).click();

      await test.step("the picker is back on the pick step with nothing staged", async () => {
        await expect(
          page.getByRole("heading", { name: /frame your icon/i }),
        ).toBeHidden();
        await expect(page.getByLabel(/^upload an image/i)).toBeVisible();
        await expect(page.getByTestId("host-icon-preview-image")).toHaveCount(
          0,
        );
      });

      await test.step("saving the host sends no icon request", async () => {
        // The picker is still open after Back, and it covers the form, so close it before saving.
        await page
          .getByRole("dialog", { name: /choose an icon/i })
          .getByRole("button", { name: /^close$/i })
          .click();
        await expect(
          page.getByRole("dialog", { name: /choose an icon/i }),
        ).toBeHidden();
        await saveHostForm(page);
        expect(seen).toEqual([]);
        await expect.poll(storedIcon).toBeNull();
      });
    });

    test("a file over 2048 pixels on a side is refused before the crop step", async ({
      page,
    }) => {
      const seen: string[] = [];
      page.on("request", (request) => {
        if (
          request.method() !== "GET" &&
          ICON_UPLOAD_PATTERN.test(new URL(request.url()).pathname)
        ) {
          seen.push(request.url());
        }
      });

      await openHostForm(page);
      await openIconDialog(page);
      await page.getByRole("tab", { name: /upload/i }).click();
      await page.getByLabel(/^upload an image/i).setInputFiles({
        name: "too-wide.png",
        mimeType: "image/png",
        buffer: OVERSIZED_PNG,
      });

      await expect(
        page.getByRole("alert").filter({
          hasText: "Icon images must be 2048 pixels or smaller on each side.",
        }),
      ).toBeVisible();
      await expect(
        page.getByRole("heading", { name: /frame your icon/i }),
      ).toBeHidden();
      await expect(page.getByTestId("host-icon-preview-image")).toHaveCount(0);
      expect(seen).toEqual([]);
    });

    test("an SVG upload is refused with a message naming the accepted formats", async ({
      page,
    }) => {
      const seen: string[] = [];
      page.on("request", (request) => {
        if (
          request.method() !== "GET" &&
          ICON_UPLOAD_PATTERN.test(new URL(request.url()).pathname)
        ) {
          seen.push(request.url());
        }
      });

      await openHostForm(page);
      await openIconDialog(page);
      await page.getByRole("tab", { name: /upload/i }).click();
      // The file is named .png, so the client MIME pre-check passes. The browser cannot decode the SVG, so the
      // picker refuses it before any request is sent and names the accepted formats in its alert.
      await page.getByLabel(/^upload an image/i).setInputFiles({
        name: "evil.png",
        mimeType: "image/png",
        buffer: SVG_WITH_SCRIPT,
      });

      const alert = page
        .getByRole("dialog", { name: /choose an icon/i })
        .getByRole("alert");
      // "could not be opened" is unique to the decode-failure message, so this pins that path rather than
      // the MIME-type rejection, which also names the accepted formats.
      await expect(alert).toHaveText(/could not be opened/);
      await expect(alert).toHaveText(/PNG, JPEG or WebP/);
      expect(seen).toEqual([]);
      await expect.poll(storedIcon).toBeNull();
    });

    test("the client refuses an upload over 512 KiB before any request is sent", async ({
      page,
    }) => {
      const uploadRequests: string[] = [];
      page.on("request", (request) => {
        if (
          request.method() === "POST" &&
          ICON_UPLOAD_PATTERN.test(new URL(request.url()).pathname)
        ) {
          uploadRequests.push(request.url());
        }
      });

      await openHostForm(page);
      await openIconDialog(page);
      await page.getByRole("tab", { name: /upload/i }).click();
      await page.getByLabel(/^upload an image/i).setInputFiles({
        name: "too-big.png",
        mimeType: "image/png",
        buffer: Buffer.alloc(FIVE_HUNDRED_TWELVE_KIB + 1),
      });

      await expect(page.getByText(/512 KB|512 KiB|too large/i)).toBeVisible();
      expect(uploadRequests).toEqual([]);
    });
  });

  test.describe("symbol tab (Lucide)", () => {
    test("admin picks a Lucide symbol with colours and it persists after reload", async ({
      page,
    }) => {
      await openHostForm(page);
      await openIconDialog(page);
      await page.getByRole("tab", { name: /symbol/i }).click();
      await page.getByRole("searchbox").fill("gift");
      await page.getByRole("button", { name: /^gift$/i }).click();
      await page.getByLabel(/foreground/i).fill("#ffffff");
      await page.getByLabel(/background/i).fill("#7c3aed");
      await page.getByRole("button", { name: /done|choose|use this/i }).click();
      await saveHostForm(page);

      await test.step("the API stores the Lucide name and both colours", async () => {
        await expect.poll(storedIcon).toEqual(
          expect.objectContaining({
            source: "lucide",
            lucide_name: "gift",
            fg_color: "#ffffff",
            bg_color: "#7c3aed",
          }),
        );
      });
    });

    test("a low-contrast colour pair shows a hint but can still be chosen", async ({
      page,
    }) => {
      await openHostForm(page);
      await openIconDialog(page);
      await page.getByRole("tab", { name: /symbol/i }).click();
      await page.getByRole("searchbox").fill("gift");
      await page.getByRole("button", { name: /^gift$/i }).click();
      await page.getByLabel(/foreground/i).fill("#ffffff");
      await page.getByLabel(/background/i).fill("#fefefe");

      await expect(page.getByText(/hard to tell apart/i)).toBeVisible();
      await expect(
        page.getByRole("button", { name: /done|choose|use this/i }),
      ).toBeEnabled();
    });
  });

  test.describe("emoji tab", () => {
    test("admin picks an emoji and it persists after reload", async ({
      page,
    }) => {
      await openHostForm(page);
      await openIconDialog(page);
      await page.getByRole("tab", { name: /emoji/i }).click();
      await page.getByRole("textbox", { name: /emoji/i }).fill("🎁");
      await page.getByRole("button", { name: /done|choose|use this/i }).click();
      await saveHostForm(page);

      await test.step("the API stores the emoji as text", async () => {
        await expect
          .poll(storedIcon)
          .toEqual(expect.objectContaining({ source: "emoji", emoji: "🎁" }));
      });
    });

    test("the emoji field keeps only the first emoji when several are typed", async ({
      page,
    }) => {
      await openHostForm(page);
      await openIconDialog(page);
      await page.getByRole("tab", { name: /emoji/i }).click();
      await page.getByRole("textbox", { name: /emoji/i }).fill("🎁🎁");

      await expect(page.getByRole("textbox", { name: /emoji/i })).toHaveValue(
        "🎁",
      );
    });
  });

  test.describe("removing an icon", () => {
    test("removing the icon restores the letter fallback", async ({ page }) => {
      const emojiResponse = await management.put(
        `/api/v1/proxy-hosts/${hostUuid}/icon`,
        {
          data: { source: "emoji", emoji: "🎁" },
        },
      );
      expect(emojiResponse.ok()).toBeTruthy();

      await openHostForm(page);
      await openIconDialog(page);
      await page.getByRole("button", { name: /remove icon/i }).click();
      await saveHostForm(page);

      await test.step("the API no longer has an icon for the host", async () => {
        await expect.poll(storedIcon).toBeNull();
      });

      await test.step("the picker falls back to the host's first letter", async () => {
        await openHostForm(page);
        await expect(
          page.getByText(hostName.charAt(0).toUpperCase(), { exact: true }),
        ).toBeVisible();
      });
    });
  });
});
