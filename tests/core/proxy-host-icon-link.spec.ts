/**
 * Proxy host icon imported from an https image link (follows PR #2220).
 *
 * The Upload tab of the icon picker has a second field beside the file control: paste an https image link and
 * choose "Use this image". The link is not fetched by the browser. Charon asks its own preview endpoint
 * (POST /api/v1/host-icons/link-preview) for a square PNG, and the crop step opens with that image. Confirming the
 * crop stages the cropped PNG as an upload. Saving the host form then uploads it, so a cancelled form never
 * reaches the icon API.
 *
 * The client-side checks (empty link, non-https link) run without a preview request because they never leave
 * the browser.
 *
 * The backend cannot reach an external https host from the test container, so the preview endpoint is mocked
 * with page.route in the tests that need a successful external fetch. Refusal tests hit the real backend.
 * Every Save uses the real multipart upload, so the stored result is checked against the real server.
 * These tests run as the admin from the shared storage state.
 */

import { request as playwrightRequest } from "@playwright/test";

import { STORAGE_STATE } from "../constants";
import { test, expect } from "../fixtures/auth-fixtures";
import { getAuthTokenFromPage } from "../utils/api-helpers";
import { NON_SQUARE_PNG_DATA_URL, pngSize } from "../utils/icon-png-fixtures";
import {
  dismissNewDomainPromptIfPresent,
  waitForLoadingComplete,
} from "../utils/wait-helpers";

import type { APIRequestContext, Locator, Page } from "@playwright/test";

const LINK_ORIGIN = "https://icons.example.test";
const LINK_URL = `${LINK_ORIGIN}/app-icon.png`;
const PREVIEW_ROUTE = "**/api/v1/host-icons/link-preview";
const ICON_PATH_PATTERN = /\/api\/v1\/proxy-hosts\/[^/]+\/icon$/;

interface MockAnswer {
  status: number;
  json: Record<string, unknown>;
}

const PREVIEW_OK: MockAnswer = {
  status: 200,
  json: { data_url: NON_SQUARE_PNG_DATA_URL },
};

let management: APIRequestContext;
let hostName: string;
let hostUuid: string;
const createdUuids: string[] = [];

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

/** Opens the Add Proxy Host form from the list page and returns its dialog. */
async function openNewHostForm(page: Page): Promise<Locator> {
  await page.goto("/proxy-hosts");
  await waitForLoadingComplete(page);
  await page
    .getByRole("button", { name: /^add proxy host$/i })
    .first()
    .click();
  const dialog = page.getByRole("dialog", { name: /add proxy host/i });
  await expect(dialog).toBeVisible();
  return dialog;
}

/** Fills the required fields of the Add Proxy Host form. */
async function fillNewHostForm(
  page: Page,
  dialog: Locator,
  name: string,
  domain: string,
): Promise<void> {
  await dialog.getByLabel(/^name\b/i).fill(name);
  await dialog.getByLabel(/domain names/i).fill(domain);
  await dialog.getByLabel(/^host$/i).fill("upstream-headers");
  await dialog.getByLabel(/^port$/i).fill("8080");
  await dismissNewDomainPromptIfPresent(page);
}

/** Opens the icon dialog from the form's "Change icon" button and waits for it to be shown. */
async function openIconDialog(page: Page): Promise<void> {
  await page.getByRole("button", { name: /change icon/i }).click();
  await expect(
    page.getByRole("dialog", { name: /choose an icon/i }),
  ).toBeVisible();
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

/** Clicks "Use this image" in the Upload tab, which asks for a preview and opens the crop step. */
async function clickUseThisImage(page: Page): Promise<void> {
  await page.getByRole("button", { name: /^use this image$/i }).click();
}

/** Asserts the crop step is showing. */
async function expectCropStep(page: Page): Promise<void> {
  await expect(
    page.getByRole("heading", { name: /frame your icon/i }),
  ).toBeVisible();
}

/** Clicks "Use this icon" to confirm the crop, which stages the cropped image and closes the picker. */
async function confirmCrop(page: Page): Promise<void> {
  await page.getByRole("button", { name: /^use this icon$/i }).click();
  await expect(
    page.getByRole("dialog", { name: /choose an icon/i }),
  ).toBeHidden();
}

/**
 * Mocks the link-preview endpoint. Each call gets the next answer, and the last answer repeats. Returns the
 * request bodies seen, so a test can count the preview requests.
 */
async function mockLinkPreview(
  page: Page,
  answers: MockAnswer[] = [PREVIEW_OK],
): Promise<unknown[]> {
  const bodies: unknown[] = [];
  await page.route(PREVIEW_ROUTE, async (route) => {
    bodies.push(route.request().postDataJSON());
    await route.fulfill(
      answers[Math.min(bodies.length - 1, answers.length - 1)],
    );
  });
  return bodies;
}

/** Waits for the multipart icon upload the host form sends after Save, and returns it. */
function nextIconUpload(page: Page) {
  return page.waitForRequest(
    (request) =>
      request.method() === "POST" &&
      ICON_PATH_PATTERN.test(new URL(request.url()).pathname),
  );
}

/**
 * Records icon writes (POST or PUT on the icon path) and every request to the link host. The browser should
 * never load the link itself, and nothing should be written before Save.
 */
function trackLinkAndIconWrites(page: Page): {
  linkRequests: string[];
  iconWrites: string[];
} {
  const seen = { linkRequests: [] as string[], iconWrites: [] as string[] };
  page.on("request", (request) => {
    const url = new URL(request.url());
    if (url.origin === LINK_ORIGIN) {
      seen.linkRequests.push(`${request.method()} ${request.url()}`);
    }
    const isIconWrite =
      request.method() !== "GET" && ICON_PATH_PATTERN.test(url.pathname);
    if (isIconWrite) {
      seen.iconWrites.push(`${request.method()} ${request.url()}`);
    }
  });
  return seen;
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

/** Reads the icon the API stores for a proxy host, or null when there is none. */
async function storedIcon(
  uuid: string = hostUuid,
): Promise<Record<string, unknown> | null> {
  const response = await management.get(`/api/v1/proxy-hosts/${uuid}/icon`, {
    failOnStatusCode: false,
  });
  if (response.status() === 404) {
    return null;
  }
  expect(response.ok()).toBeTruthy();
  const body = (await response.json()) as { icon: Record<string, unknown> };
  return body.icon;
}

/** Reads the stored icon bytes for a proxy host, as the icon image endpoint serves them. */
async function storedIconBytes(uuid: string): Promise<Buffer> {
  const response = await management.get(`/api/v1/auth/host-icons/${uuid}`);
  expect(response.ok()).toBeTruthy();
  return response.body();
}

test.describe("Proxy host icon from an image link (follows PR #2220)", () => {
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
    const response = await management.delete(
      `/api/v1/proxy-hosts/${hostUuid}/icon`,
    );
    expect(response.ok()).toBeTruthy();
  });

  test.afterAll(async () => {
    // Hosts created through the form are removed so later specs see only their own fixtures.
    for (const uuid of createdUuids) {
      await management.delete(`/api/v1/proxy-hosts/${uuid}`);
    }
    await management.dispose();
  });

  test("a link staged in a new host's form is cropped and saved with the host as a square upload icon", async ({
    page,
  }) => {
    const previewBodies = await mockLinkPreview(page);
    const run = `link-new-${Date.now()}`;
    const dialog = await openNewHostForm(page);
    await fillNewHostForm(
      page,
      dialog,
      `Link new host ${run}`,
      `${run}.example.test`,
    );
    await openIconDialog(page);
    await openUploadTab(page);
    await typeLink(page, LINK_URL);
    await clickUseThisImage(page);

    await test.step("the crop step opens with the preview the link returned", async () => {
      await expectCropStep(page);
      expect(previewBodies).toEqual([{ url: LINK_URL }]);
    });

    await test.step("confirming the crop closes the picker and the form row previews the cropped image", async () => {
      await confirmCrop(page);
      await expect(page.getByTestId("host-icon-preview-image")).toHaveAttribute(
        "src",
        /^data:image\/png/,
      );
    });

    await test.step("saving the new host uploads the cropped icon", async () => {
      const iconUpload = nextIconUpload(page);
      const created = page.waitForResponse(
        (response) =>
          new URL(response.url()).pathname === "/api/v1/proxy-hosts" &&
          response.request().method() === "POST",
      );
      await dialog.getByRole("button", { name: /^save$/i }).click();

      const createdResponse = await created;
      expect(createdResponse.status()).toBe(201);
      const newHostUuid = ((await createdResponse.json()) as { uuid: string })
        .uuid;
      createdUuids.push(newHostUuid);

      const upload = await iconUpload;
      expect(upload.postData()).toContain('name="icon"');
      await expect(dialog).toBeHidden();

      await expect
        .poll(() => storedIcon(newHostUuid))
        .toEqual(expect.objectContaining({ source: "upload" }));
      expect(pngSize(await storedIconBytes(newHostUuid))).toEqual({
        width: 32,
        height: 32,
      });
    });
  });

  test("a link cropped on an existing host and confirmed with Enter is uploaded on Save", async ({
    page,
  }) => {
    const previewBodies = await mockLinkPreview(page);
    await openHostForm(page);
    await openIconDialog(page);
    await openUploadTab(page);
    await typeLink(page, LINK_URL);
    await page.getByLabel(/import an image from a link/i).press("Enter");

    await expectCropStep(page);
    await confirmCrop(page);
    await expect(page.getByTestId("host-icon-preview-image")).toHaveAttribute(
      "src",
      /^data:image\/png/,
    );
    expect(previewBodies).toEqual([{ url: LINK_URL }]);

    const iconUpload = nextIconUpload(page);
    await saveHostForm(page);

    await test.step("the cropped image is uploaded when the host is saved", async () => {
      await iconUpload;
      await expect
        .poll(() => storedIcon())
        .toEqual(expect.objectContaining({ source: "upload" }));
    });
  });

  test("the link is fetched once for the crop step and never again at Save", async ({
    page,
  }) => {
    const previewBodies = await mockLinkPreview(page);
    const seen = trackLinkAndIconWrites(page);
    await openHostForm(page);
    await openIconDialog(page);
    await openUploadTab(page);
    await typeLink(page, LINK_URL);
    await clickUseThisImage(page);
    await expectCropStep(page);
    await confirmCrop(page);
    const requestsAfterConfirm = previewBodies.length;

    await saveHostForm(page);

    await test.step("exactly one preview request was made, and none after confirm", async () => {
      expect(previewBodies).toHaveLength(1);
      expect(requestsAfterConfirm).toBe(1);
    });

    await test.step("the browser never loaded the link itself", async () => {
      expect(seen.linkRequests).toEqual([]);
    });
  });

  test("cancelling the host form discards a cropped link and leaves the saved icon unchanged", async ({
    page,
  }) => {
    await mockLinkPreview(page);
    const existingIcon = await management.put(
      `/api/v1/proxy-hosts/${hostUuid}/icon`,
      {
        data: { source: "emoji", emoji: "🎁" },
      },
    );
    expect(existingIcon.ok()).toBeTruthy();

    const seen = trackLinkAndIconWrites(page);
    await openHostForm(page);
    await openIconDialog(page);
    await openUploadTab(page);
    await typeLink(page, LINK_URL);
    await clickUseThisImage(page);
    await expectCropStep(page);
    await confirmCrop(page);
    await expect(page.getByTestId("host-icon-preview-image")).toHaveAttribute(
      "src",
      /^data:image\/png/,
    );

    await page.getByRole("button", { name: /^cancel$/i }).click();

    await test.step("no icon request was sent for the cancelled link", async () => {
      expect(seen.iconWrites).toEqual([]);
    });

    await test.step("the host keeps its saved icon", async () => {
      await expect
        .poll(() => storedIcon())
        .toEqual(expect.objectContaining({ source: "emoji", emoji: "🎁" }));
      await openHostForm(page);
      await openIconDialog(page);
      await expect(
        page.getByRole("button", { name: /remove icon/i }),
      ).toBeVisible();
    });
  });

  test("Back from the crop step returns to the link field with the URL kept and nothing staged", async ({
    page,
  }) => {
    const previewBodies = await mockLinkPreview(page);
    await openHostForm(page);
    await openIconDialog(page);
    await openUploadTab(page);
    await typeLink(page, LINK_URL);
    await clickUseThisImage(page);
    await expectCropStep(page);

    await page.getByRole("button", { name: /^back$/i }).click();

    await expect(
      page.getByRole("heading", { name: /frame your icon/i }),
    ).toBeHidden();
    await expect(
      page.getByRole("dialog", { name: /choose an icon/i }),
    ).toBeVisible();
    await expect(page.getByLabel(/import an image from a link/i)).toHaveValue(
      LINK_URL,
    );
    await expect(page.getByTestId("host-icon-preview-image")).toHaveCount(0);
    expect(previewBodies).toHaveLength(1);
  });

  test.describe("client-side checks", () => {
    test("choosing the link field with nothing typed shows a hint and stages nothing", async ({
      page,
    }) => {
      const seen = trackLinkAndIconWrites(page);
      await openHostForm(page);
      await openIconDialog(page);
      await openUploadTab(page);
      await clickUseThisImage(page);

      await expect(
        page
          .getByRole("alert")
          .filter({ hasText: "Paste a link to an image first." }),
      ).toBeVisible();
      await expect(
        page.getByRole("dialog", { name: /choose an icon/i }),
      ).toBeVisible();
      await expect(page.getByTestId("host-icon-preview-image")).toHaveCount(0);
      expect(seen.linkRequests).toEqual([]);
      expect(seen.iconWrites).toEqual([]);
    });

    test("a link that does not start with https:// shows a hint and stages nothing", async ({
      page,
    }) => {
      const seen = trackLinkAndIconWrites(page);
      await openHostForm(page);
      await openIconDialog(page);
      await openUploadTab(page);
      await typeLink(page, "http://example.com/icon.png");
      await clickUseThisImage(page);

      await expect(
        page
          .getByRole("alert")
          .filter({ hasText: "The link must start with https://." }),
      ).toBeVisible();
      await expect(
        page.getByRole("dialog", { name: /choose an icon/i }),
      ).toBeVisible();
      await expect(page.getByTestId("host-icon-preview-image")).toHaveCount(0);
      expect(seen.linkRequests).toEqual([]);
      expect(seen.iconWrites).toEqual([]);
    });
  });

  test("a failed link preview shows a message, and Try again recovers into the crop step", async ({
    page,
  }) => {
    const previewBodies = await mockLinkPreview(page, [
      {
        status: 502,
        json: {
          error: "Charon could not download the image from that link.",
          error_code: "icon_download_failed",
        },
      },
      PREVIEW_OK,
    ]);
    await openHostForm(page);
    await openIconDialog(page);
    await openUploadTab(page);
    await typeLink(page, LINK_URL);
    await clickUseThisImage(page);

    await test.step("the download failure is shown with Try again and Back", async () => {
      await expect(
        page
          .getByRole("alert")
          .filter({ hasText: /couldn.t download an image from that link/i }),
      ).toBeVisible();
      await expect(
        page.getByRole("button", { name: /^try again$/i }),
      ).toBeVisible();
      await expect(page.getByRole("button", { name: /^back$/i })).toBeVisible();
    });

    await test.step("Try again asks for a new preview and opens the crop step", async () => {
      await page.getByRole("button", { name: /^try again$/i }).click();
      await expectCropStep(page);
      expect(previewBodies).toHaveLength(2);
    });

    await test.step("confirming the crop stages the image", async () => {
      await confirmCrop(page);
      await expect(page.getByTestId("host-icon-preview-image")).toHaveAttribute(
        "src",
        /^data:image\/png/,
      );
    });
  });

  test("the real backend refuses a loopback link before the crop step, with nothing staged", async ({
    page,
  }) => {
    await openHostForm(page);
    await openIconDialog(page);
    await openUploadTab(page);
    await typeLink(page, "https://127.0.0.1/icon.png");

    const preview = page.waitForResponse((response) =>
      response.url().includes("/api/v1/host-icons/link-preview"),
    );
    await clickUseThisImage(page);

    const response = await preview;
    expect(response.status()).toBe(400);
    expect(await response.json()).toEqual(
      expect.objectContaining({ error_code: "icon_link_invalid" }),
    );

    await expect(
      page.getByRole("alert").filter({ hasText: /that link can.t be used/i }),
    ).toBeVisible();
    await expect(
      page.getByRole("heading", { name: /frame your icon/i }),
    ).toBeHidden();
    await expect(page.getByTestId("host-icon-preview-image")).toHaveCount(0);
  });

  test("a failed icon upload after Save keeps the host saved, keeps the form open, and Save retries only the icon", async ({
    page,
  }) => {
    await mockLinkPreview(page);
    const run = `link-retry-${Date.now()}`;
    const dialog = await openNewHostForm(page);
    await fillNewHostForm(
      page,
      dialog,
      `Link retry host ${run}`,
      `${run}.example.test`,
    );
    await openIconDialog(page);
    await openUploadTab(page);
    await typeLink(page, LINK_URL);
    await clickUseThisImage(page);
    await expectCropStep(page);
    await confirmCrop(page);

    // The first icon upload fails with the size error; the retry then succeeds. The fallback lets the GET through.
    let iconUploads = 0;
    await page.route(ICON_PATH_PATTERN, async (route) => {
      if (route.request().method() !== "POST") {
        await route.fallback();
        return;
      }
      iconUploads += 1;
      if (iconUploads === 1) {
        await route.fulfill({
          status: 413,
          json: {
            error: "The icon is larger than 512 KB.",
            error_code: "icon_too_large",
          },
        });
        return;
      }
      await route.fulfill({
        status: 200,
        json: {
          host_uuid: "mocked",
          icon: { source: "upload" },
          updated_at: new Date().toISOString(),
        },
      });
    });

    let hostCreates = 0;
    page.on("request", (request) => {
      if (
        request.method() === "POST" &&
        new URL(request.url()).pathname === "/api/v1/proxy-hosts"
      ) {
        hostCreates += 1;
      }
    });

    await test.step("the host is saved but the form stays open with the icon error", async () => {
      const created = page.waitForResponse(
        (response) =>
          new URL(response.url()).pathname === "/api/v1/proxy-hosts" &&
          response.request().method() === "POST",
      );
      await dialog.getByRole("button", { name: /^save$/i }).click();
      const createdResponse = await created;
      expect(createdResponse.status()).toBe(201);
      createdUuids.push(
        ((await createdResponse.json()) as { uuid: string }).uuid,
      );

      await expect(
        page.getByText(
          /your proxy host was saved, but its icon could not be saved/i,
        ),
      ).toBeVisible();
      await expect(dialog).toBeVisible();
      await expect(
        dialog.getByText(/host saved\. save retries only the icon\./i),
      ).toBeVisible();
    });

    await test.step("Save again retries only the icon and does not create the host a second time", async () => {
      // The error toast stays over the Save button while the pointer rests on it, so Save is focused and
      // activated from the keyboard rather than clicked.
      await dialog.getByRole("button", { name: /^save$/i }).focus();
      await page.keyboard.press("Enter");
      await expect(dialog).toBeHidden();

      expect(iconUploads).toBe(2);
      expect(hostCreates).toBe(1);
    });

    await page.unroute(ICON_PATH_PATTERN);
  });

  test("keyboard framing moves the image and zoom changes the staged result", async ({
    page,
  }) => {
    await mockLinkPreview(page);
    await openHostForm(page);

    await test.step("confirm the crop without moving it and record the staged image", async () => {
      await openIconDialog(page);
      await openUploadTab(page);
      await typeLink(page, LINK_URL);
      await clickUseThisImage(page);
      await expectCropStep(page);
      await confirmCrop(page);
    });
    const defaultFraming = await page
      .getByTestId("host-icon-preview-image")
      .getAttribute("src");
    // Fail here if the baseline was not captured, rather than letting the final comparison pass vacuously.
    expect(defaultFraming).not.toBeNull();

    await test.step("reopen the crop with the same link and frame it from the keyboard", async () => {
      await openIconDialog(page);
      await openUploadTab(page);
      await typeLink(page, LINK_URL);
      await clickUseThisImage(page);
      await expectCropStep(page);

      await page.getByLabel(/icon framing area/i).focus();
      for (let step = 0; step < 3; step += 1) {
        await page.keyboard.press("ArrowRight");
      }

      const zoom = page.getByRole("slider", { name: /zoom/i });
      await zoom.focus();
      await page.keyboard.press("ArrowRight");
    });

    await test.step("the cropped image differs from the default framing", async () => {
      await confirmCrop(page);
      await expect(
        page.getByTestId("host-icon-preview-image"),
      ).not.toHaveAttribute("src", defaultFraming ?? "");
    });
  });
});
