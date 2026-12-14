# Icon Crop/Pan Step for Upload and Link Import: Implementation Plan

Folds into the open PR #2220 (`feat/host-icon-import-by-link`, not yet merged into `development`). No new branch.
Date: 2026-12-08. Status: Implemented (Commits 0-9 landed). Rev 2's Supervisor "approve with changes" items (1-12:
mapper location, generic validator error, accurate rate-budget wording, `bindSmallJSON`, explicit 499, F2 as its
own commit, test-plan gaps) were folded in before implementation; the post-implementation review's two
should-fix items are recorded in §11.
Design source (approved by the user): `docs/superpowers/specs/2026-12-08-icon-crop-pan-design.md`. Approach A is decided
there and is not reopened here.

**Goal:** Every image chosen in the icon picker's Upload tab, from a local file or from an https link, goes through a
required square crop/pan step before it is staged. The step shows the real image, so the user confirms the choice as
they frame it. A confirmed crop is staged as a normal `kind: 'upload'` `PendingIcon` and uploaded with the existing
multipart `POST` when the host form is saved. The `source: "link"` PUT shape that PR #2220 added is retired before it
ships. A link is fetched once, by a new preview endpoint, while the user frames it.

**Architecture (summary):**

- **Backend:** new `POST /api/v1/host-icons/link-preview` (management group). It validates the URL with
  `security.ValidateIconLink`, downloads it with the existing SSRF-safe client through `hosticon.GetCapped`, runs
  `hosticon.Normalize`, and returns the canonical PNG as a `data:` URL in JSON. It writes nothing. It is not exempt
  from the management API budget, so it is counted whenever that budget is enabled (it is opt-in). A refused link gets
  one fixed message; the validator's detail is logged on the server only. `putLink`, `iconSourceLink` and the `url`
  request field are removed.
- **Frontend:** `UploadPanel` gets two steps, "pick a source" and "crop". The crop step uses `react-easy-crop`, loaded
  lazily so it stays out of the initial bundle. A confirmed crop is drawn to a canvas and re-encoded as a square PNG
  of at most 256 px. The server still decodes and re-encodes every upload, so the crop is never a trust boundary.

---

## 1. Introduction

### 1.1 Objectives

1. Every upload and every link-sourced icon passes an interactive 1:1 crop/pan step before it is staged.
2. The step works the same for a new host (no UUID yet) and for an existing host.
3. Nothing is stored until the host form is saved. Cancel discards the choice, and a failed icon save after the host
   saved keeps the existing icon-retry flow.
4. A link is fetched once, by the preview endpoint, and never again at Save. The bytes the user cropped are the bytes
   that get uploaded.
5. The SSRF protections for link fetches are unchanged: the same validator, the same safe client, the same caps. The
   new endpoint reuses them as they are.

### 1.2 Non-goals

Re-cropping saved icons. Cropping selfh.st, Lucide or emoji icons. Any change to how those three sources work.
Keeping `source: "link"` as a request shape. A "use as-is" shortcut past the crop step. Zooming out past the image
edge to pad a non-square image (see decision D4).

---

## 2. Research Findings

### 2.1 Current state on the branch (after `506d7fc5a`)

| Area | File | What exists today |
| --- | --- | --- |
| Link save | `backend/internal/api/handlers/host_icon_handler.go:187-210` | `putLink(c, host, rawURL)`: `h.linkValidate` → `hosticon.GetCapped(ctx, h.linkClient, url, MaxUploadBytes+1)` → size check → `hosticon.Normalize` → `h.save(... IconSourceUpload ...)` |
| Source switch | same file `:131-170` | `Put` switch with `case iconSourceLink:` and `hasURLField()` mismatch checks on the other three sources |
| Constants / fields | same file `:52-57`, `:60-79` | `iconSourceLink = "link"`, `linkFetchTimeout = 10s`, `linkClient *http.Client`, `linkValidate func(string) (string, error)` (test seam) |
| Request struct | same file `:341-366` | `iconSourceRequest.URL`, `hasURLField()` |
| Error mapping | same file `:399-437` | `respondIconError` maps `hosticon` sentinels to codes. Default branch writes `"Could not save the icon."` |
| Validator | `backend/internal/security/url_validator.go:213-220` | `ValidateIconLink(rawURL)` = `ValidateExternalURL(rawURL)` with no options (https only, DNS resolved, private/loopback/link-local/reserved refused) |
| Validator tests | `backend/internal/security/url_validator_icon_link_test.go` | Two tests of the function itself (accepts a public https literal, rejects unsafe targets). No caller-specific coverage. |
| CodeQL barrier | `.github/codeql/extensions/charon-safehttp-models/models/safehttp.model.yml` | Unconditional `request-forgery` barrier on `security.ValidateIconLink` `ReturnValue[0]` |
| Image pipeline | `backend/internal/hosticon/normalize.go` | `Normalize`: 512 KiB cap (`ErrTooLarge`), sniffed PNG/JPEG/WebP only (`ErrUnsupportedType`), header/decode failures (`ErrInvalidImage`), 2048 per side and 2048×2048 pixels (`ErrDimensions`), output scaled to fit 256 per side, re-encoded PNG. Two concurrent decodes at most. |
| Fetch helper | `backend/internal/hosticon/library.go:283-304` | `GetCapped`: GET through the given client, non-200 is an error, body read through `io.LimitReader` |
| Routes | `host_icon_handler.go:83-89`, `routes.go:1354` | `RegisterManagementRoutes(management)`; group guarded by `middleware.RequireManagementAccess()` (admin and user; passthrough refused) |
| API budget exemptions | `backend/internal/api/routes/api_budget_exempt.go` | Exact set: login, `/auth/me`, `GET /auth/host-icons/:uuid` (PR #2219 reasoning), `/setup`. Pinned by `TestRegister_APIBudgetExemptRoutesAreExact`. |
| Mutation inventory | `backend/internal/api/routes/routes_test.go:1726-1760` | `userOKMutationAllowlist`: every non-admin-guarded mutation (any POST/PUT/DELETE) on the management group must be listed, or `TestManagementGroup_MutationsAreAdminGuarded` fails |
| Route tests | `backend/internal/api/routes/host_icon_routes_test.go` | `TestHostIconRoutes_ResolveToTheIconHandlers`, `TestHostIconRoutes_PassthroughIsRefusedOnManagementRoutes` |
| Picker | `frontend/src/components/HostIconPicker.tsx` | `PendingIcon = {kind:'set', request, preview} \| {kind:'upload', file, previewUrl} \| {kind:'remove'}`. `PreviewRow` has a `kind:'set'` + `preview.source === 'upload'` branch that only a link reaches. |
| Upload tab | `frontend/src/components/HostIconPickerPanels.tsx:117-236` | `readAsDataUrl`, `UploadPanel`: file control (type and 512 KiB checks, `onChoose({kind:'upload'})`) and link field (`stageLink` → `{kind:'set', request:{source:'link', url}, preview:{source:'upload', url}}`) |
| Wire types | `frontend/src/api/hostIconTypes.ts:19-24` | `SetIconRequest` has `{ source: 'link'; url: string }` |
| Save | `frontend/src/components/ProxyHostForm.tsx:612-627` | `applyPendingIcon` switch: `set` → PUT, `upload` → multipart POST, `remove` → DELETE |
| CSP | `backend/internal/api/middleware/security.go:84-96` | `img-src 'self' data: https:` (no `blob:`), `style-src 'self' 'unsafe-inline'`, `connect-src 'self'` |
| Bundle gate | `frontend/scripts/check-initial-chunks.mjs` | Initial JS may grow by at most 10 KiB against a baseline (CI). Lazy chunks are not counted. |
| Locales | `frontend/src/locales/*/translation.json` (28), `frontend/src/__tests__/utils/localeKeys.ts` | PR #2220 added translated keys to all 28 locales. `missingLocaleKeys([...])` helper. |
| Unit tests | `frontend/src/components/__tests__/HostIconPicker.test.tsx` | `upload tab` block (`:285-382`), `HostIconPicker import by link` block (`:529-end`) |
| E2E | `tests/core/proxy-host-icon-link.spec.ts`, `tests/core/proxy-host-icon.spec.ts:175-236` | Link spec asserts `{source:"link", url}` PUT bodies. Upload test expects the dialog to close right after the file pick. |
| Docs | `docs/api.md:1484-1495`, `docs/features/app-icons.md:39-45`, `ARCHITECTURE.md:1125-1128` | api.md documents the `link` PUT shape. app-icons.md and ARCHITECTURE.md never mention link import (gap left by PR #2220). |

### 2.2 Crop library check: `react-easy-crop`

Checked with `npm view` on 2026-12-08:

| Property | Value |
| --- | --- |
| Latest version | `6.2.5`, published 2026-11-09 (maintained) |
| License | MIT |
| Runtime dependencies | one: `normalize-wheel` |
| Peer dependencies | `react >=16.4.0`, `react-dom >=16.4.0` (works with this repo's React 19) |
| Unpacked size | 281 KB across all builds. The ESM build used by Vite is much smaller (roughly 15 KB minified before gzip). The implementer records the real lazy chunk size from `npm run build` in the commit body. |
| Keyboard | Arrow keys move the image (`keyboardStep` prop, default 1 px). `onInteractionStart/End` report `source: 'keyboard'`. |
| Styles | Injects a `<style>` tag by default. `disableAutomaticStylesInjection` plus `import 'react-easy-crop/react-easy-crop.css'` bundles the CSS instead. |
| Extension points | `cropperProps` (container attributes), `mediaProps` (`<img>` attributes), `classes` |

**Decision:** use `react-easy-crop` (`^6.2.5`). It is small, has one dependency, is maintained and handles keyboard
input. Writing the drag, zoom and touch math ourselves would break the repo's "leverage" rule. `react-image-crop` was
considered and rejected: it crops by drawing a box over a fixed image, while this design needs a fixed square frame
with a movable, zoomable image.

### 2.3 Why the preview returns a `data:` URL in JSON

- The CSP allows `img-src data:` but not `blob:` (see the existing `readAsDataUrl` comment). A binary response would
  have to be turned into a `data:` URL in the browser anyway.
- With a JSON body, failures keep the shared Axios interceptor (`frontend/src/api/client.ts:70-88`). It copies `error`
  into `err.message`, and it handles the 429 throttle message and the maintenance view. With `responseType: 'blob'`,
  error bodies arrive as Blobs and that handling silently stops working.
- The payload is small. `Normalize` caps output at 256×256, so the PNG is at most about 260 KB in the worst case and
  usually under 50 KB. Base64 adds a third.
- A `data:` URL is same-origin for canvas, so drawing it never taints the canvas.

---

## 3. Technical Specifications (EARS)

### 3.1 Entities

| Entity | Kind | Notes |
| --- | --- | --- |
| `iconLinkPreviewRequest` | Go struct (new, handlers pkg) | `URL string \`json:"url"\`` |
| Link preview response | JSON | `{"data_url": "data:image/png;base64,<...>"}` |
| `IconLinkPreviewResponse` | TS interface (new, `hostIconTypes.ts`) | `{ data_url: string }` |
| `UploadStep` | TS union (new, internal to the upload panel) | `{step:'pick'} \| {step:'crop-file'; imageSrc: string} \| {step:'crop-link'; url: string}` (shipped with a `step` discriminant, not `kind`, to avoid colliding with `PendingIcon`'s own `kind` field in the same file) |
| `CroppedIcon` | TS interface (new, `utils/iconCrop.ts`) | `{ file: File; previewUrl: string }`. `file` is `icon.png`, `image/png`. `previewUrl` is a `data:image/png` URL. |
| `PendingIcon` | existing TS union | No shape change. `kind: 'upload'` now always carries a cropped PNG. |
| `SetIconRequest` | existing TS union | `{source:'link', url}` variant removed |

No database schema change. No migration. `source: "link"` was never stored: link icons were already saved as
`IconSourceUpload`.

### 3.2 Actions and Scenarios (EARS)

- **E1 (ubiquitous):** The system shall send every file or link chosen in the Upload tab to the crop step before
  anything is staged.
- **E2 (event):** When the user picks a file that passes the client checks (type, at most 512 KiB, decodes, at most
  2048 px per side and 2048×2048 px total), the system shall open the crop step with the file's `data:` URL and send no
  network request.
- **E3 (event):** When the user submits a link that passes the client checks (not empty, starts with `https://`), the
  system shall open the crop step in a loading state and send exactly one `POST /api/v1/host-icons/link-preview`.
- **E4 (event):** When the preview succeeds, the system shall show the returned image in the cropper.
- **E5 (event):** When the preview fails, the system shall show a localized message for the `error_code` and offer
  Try again (repeats the request) and Back. It shall not stage anything.
- **E6 (event):** When the user confirms a crop, the system shall draw the framed square to a canvas, at most 256 px a
  side, encode it as PNG, and call `onChoose({ kind: 'upload', file, previewUrl })`. The dialog then closes.
- **E7 (event):** When the user chooses Back in the crop step, the system shall return to the pick step. The link text
  stays in the field and the file input is cleared. Fetched or read data is dropped, and any preview request still in
  flight is cancelled.
- **E8 (state):** While a link preview is in flight, the system shall show a loading status, keep Back usable, and
  disable confirm.
- **E9 (unwanted):** If the host form is saved with a staged cropped icon, the system shall upload it with the existing
  multipart `POST /proxy-hosts/:uuid/icon` and never request the original link again.
- **E10 (unwanted):** If the preview endpoint gets a URL that fails `ValidateIconLink`, it shall answer
  `400 icon_link_invalid` with one fixed message before any outbound connection. It shall never return the
  validator's own text (hostnames, resolved addresses, block reasons).
- **E11 (ubiquitous):** The preview endpoint shall never write to the database.
- **E12 (state):** While the management API rate budget is enabled, the preview endpoint shall count against it. It
  shall never be on the exempt list.
- **E13 (unwanted):** If a `PUT /proxy-hosts/:uuid/icon` body has `source: "link"`, the system shall answer
  `400 icon_source_invalid`, the same as any other unknown source.

### 3.3 Relationships / data flow

```text
Link:  UploadPanel(pick) --https check--> LinkCropStep --useIconLinkPreview(url)--> POST /host-icons/link-preview
         --> PreviewLink: ValidateIconLink -> GetCapped(safe client, 512KiB+1) -> size check -> Normalize -> base64
         <-- {data_url} -- HostIconCropper(imageSrc=data_url) --confirm--> cropToSquarePng -> onChoose({kind:'upload'})
File:  UploadPanel(pick) --type/size check--> readAsDataUrl -> loadImage + checkSourceDimensions
         --> HostIconCropper(imageSrc=data_url) --confirm--> cropToSquarePng -> onChoose({kind:'upload'})
Save:  ProxyHostForm.applyPendingIcon('upload') -> POST /proxy-hosts/:uuid/icon (multipart "icon")
         -> readMultipartFile -> Normalize -> store (unchanged code path)
```

### 3.4 API contract: `POST /api/v1/host-icons/link-preview`

| Item | Value |
| --- | --- |
| Group | `management` (registered in `HostIconHandler.RegisterManagementRoutes`), so it needs `RequireManagementAccess`: admin or user role, session cookie or API key. Passthrough gets `403`. Same access as every other host-icon management route. |
| Body limit | Applied by the existing `bindSmallJSON` helper (`handlers/request_body.go:42`), which wraps the body at `maxSmallJSONBodyBytes` itself. So the route is registered without the `LimitSmallJSONBody()` middleware, as the other seven `bindSmallJSON` callers are. |
| Why not host-scoped | The crop step must work before a new host has a UUID. The endpoint reads and writes no host. |
| Why POST | The URL goes in the body, not the query string, so it stays out of access logs and caches. Each call does an outbound fetch, so it is not a safe idempotent read. |
| API budget | **Not** added to `apiBudgetExemptRoutes`, so it is counted **when the API rate budget is enabled**. The budget is opt-in: `cerberus.RateLimitEnabled()` is false unless `RateLimitMode == "enabled"` or the setting is on. Each call is a live outbound fetch and a decode, the opposite of the exempt `GET /auth/host-icons/:uuid`, which is a no-network read of stored bytes. The exact-set test already pins the non-exemption. A new positive test proves the route is counted with the budget on (§6.1.3). On a default install with the budget off, the bounds are the ones in §4 (auth, 10 s timeout, 512 KiB cap, decode semaphore). |
| Request | `Content-Type: application/json`, body `{"url": "https://example.com/icon.png"}`. Unknown fields are ignored, as on the icon PUT. |
| Success | `200`, `Content-Type: application/json`, header `Cache-Control: no-store`, body `{"data_url":"data:image/png;base64,iVBORw0KGgo..."}`. The PNG is `Normalize` output: re-encoded by Charon, at most 256 px a side, aspect ratio kept. |

**Error responses** (all `{"error": "<message>", "error_code": "<code>"}`):

| Status | `error_code` | When | Source |
| --- | --- | --- | --- |
| 400 | `icon_link_invalid` | Body not valid JSON, `url` missing or not a string, or `ValidateIconLink` refuses it (empty, malformed, not https, embedded credentials, resolves to a private/loopback/link-local/reserved address, DNS failure). Message is **fixed**: `"Icon links must be public https:// addresses"` for every validator failure, `"Invalid icon link request"` for bind failures. The validator's own text is logged through `middleware.GetRequestLogger(c)` (sanitized with `util.SanitizeForLog`, Info level, message `"icon link refused"`) and is never returned (see §4). | handler |
| 413 | `request_too_large` | JSON body over the small-JSON limit | `bindSmallJSON` (existing shared helper and code) |
| 502 | `icon_download_failed` | Connect/TLS failure, timeout (10 s), a redirect (the safe client refuses them), a non-200 status, a body read error | `GetCapped` error wrapped in `hosticon.ErrDownloadFailed` → `respondIconError` |
| 413 | `icon_too_large` | Body over 512 KiB (`MaxUploadBytes`; read cap is `MaxUploadBytes+1`) | `hosticon.ErrTooLarge` → `respondIconError` |
| 400 | `icon_type_unsupported` | Sniffed content is not PNG/JPEG/WebP (SVG, HTML, GIF ...) | `Normalize` |
| 400 | `icon_image_invalid` | Claims a supported type but the header or decode fails, the header and content disagree, or the image is empty (0×N) | `Normalize` |
| 400 | `icon_dimensions_too_large` | Over 2048 px a side or 2048×2048 px total | `Normalize` |
| 429 | (budget body) | Management API budget enabled and spent | existing Cerberus budget middleware |
| 499 | (no body) | The client went away during the fetch or normalize (see below) | handler |
| 500 | (generic) | Anything unexpected, through `respondIconError`'s default branch | handler |

**Error-code decision:** no new codes. The one call needing thought was a malformed JSON body. The PUT uses
`icon_source_invalid` for that, but the preview has no `source` field. The only thing the caller can get wrong is the
link, so `icon_link_invalid` fits. The generic shared `invalid_request` from `bindJSON` was rejected so that the
frontend maps one code set for this step.

**Client disconnect:** if the request context is already done when a fetch or normalize error comes back (the user
pressed Back, closed the dialog, or the browser aborted), the handler calls
`c.AbortWithStatus(statusClientClosedRequest)` (a new handler constant, `499`, the nginx convention; Go has no named
constant for it) and logs nothing at error level. The access log then records it as a client abort, not as a
spurious 502/500 or an empty 200 "success".

### 3.5 Backend component design

**`backend/internal/api/handlers/host_icon_handler.go`**

```go
// RegisterManagementRoutes: add (no LimitSmallJSONBody: bindSmallJSON applies the same cap)
r.POST("/host-icons/link-preview", h.PreviewLink)

const (
    // statusClientClosedRequest is the nginx-style status recorded when the caller disconnected mid-request.
    statusClientClosedRequest = 499
    // iconLinkRefusedMessage is the one answer for every refused icon link. The validator's detail (hostnames,
    // resolved addresses, block reasons) is logged only, so the endpoint cannot be used to probe the internal network.
    iconLinkRefusedMessage = "Icon links must be public https:// addresses"
)

// PreviewLink handles POST /host-icons/link-preview: it downloads an https image link and returns Charon's normalized
// PNG as a data: URL, so the picker can show and crop it. Nothing is stored. The browser uploads the cropped result.
func (h *HostIconHandler) PreviewLink(c *gin.Context)

// iconLinkPreviewRequest is the link preview body.
type iconLinkPreviewRequest struct {
    URL string `json:"url"`
}
```

`PreviewLink` steps, in order:

1. `if !bindSmallJSON(c, &req, func() { c.JSON(400, gin.H{"error": "Invalid icon link request", "error_code":
   iconCodeLinkInvalid}) }) { return }`. An oversized body gets `413 request_too_large` from the helper.
2. `validURL, err := h.linkValidate(req.URL)`. On error: log `util.SanitizeForLog(err.Error())` with the request
   logger, then `400 icon_link_invalid` with `iconLinkRefusedMessage`. Never `err.Error()` in the response. This
   happens before any connection.
3. `raw, err := hosticon.GetCapped(ctx, h.linkClient, validURL, hosticon.MaxUploadBytes+1)`. On error: if `ctx.Err()
   != nil`, `c.AbortWithStatus(statusClientClosedRequest)`. Otherwise `respondIconError(c, fmt.Errorf("preview icon
   link: %w", errors.Join(hosticon.ErrDownloadFailed, err)))`. `respondIconError` writes only its fixed message for
   download failures, so the dial-time block reason is not returned either.
4. `len(raw) > hosticon.MaxUploadBytes` → `respondIconError` with `hosticon.ErrTooLarge`.
5. `data, err := hosticon.Normalize(ctx, raw)`. On error: `c.AbortWithStatus(statusClientClosedRequest)` if `ctx.Err()
   != nil`, otherwise `respondIconError(c, err)`.
6. `c.Header("Cache-Control", "no-store")`, then
   `c.JSON(200, gin.H{"data_url": "data:image/png;base64," + base64.StdEncoding.EncodeToString(data)})`.

Steps 3 to 5 are lifted out of `putLink` unchanged. Step 2 changes on purpose: `putLink` returned `err.Error()`, and
`ValidateExternalURL`'s text names internal hostnames, resolved IPs and the block reason (for example "connection to
private ip addresses is blocked (detected: 10.x.x.x)"). Any management-role user, not only an admin, could have used
that as an internal-network probe. The fixed message still contains "https", which the §6.1.1 and E2E checks rely on.
This change ships inside Commit 3 and is not named in its subject (§5.2).

The `linkClient` and `linkValidate` fields and `linkFetchTimeout` **stay**: `PreviewLink` uses them now, and
`linkValidate` is still the test seam for the loopback TLS server. Update the `linkValidate` field comment to name
`PreviewLink`.

**Recommended hardening (optional, implementer's call; not an acceptance criterion):** decode concurrency is capped
process-wide (`hosticon.maxConcurrentDecodes = 2`), but outbound link fetches are not. Add a small process-wide
semaphore for link fetches in the handler (for example `linkFetchSlots = make(chan struct{}, 4)`), acquired with a
`select` on `ctx.Done()` before `GetCapped` and released after it. If added, include a unit test that a fifth
concurrent preview waits until a slot frees, and that a cancelled waiter returns 499. If skipped, file a low-severity
issue.

**Removals (Commit 7):**

| Item | Location | Action |
| --- | --- | --- |
| `putLink` | `host_icon_handler.go:187-210` | delete |
| `iconSourceLink` constant and its comment | `:52-54` | delete |
| `case iconSourceLink:` | `Put` switch `:161-166` | delete |
| `\|\| req.hasURLField()` | `Put` `:144`, `:150`, `:156` | delete |
| `iconSourceRequest.URL`, `hasURLField()` | `:349`, `:358-361` | delete. A stray `url` field is then ignored, like any other unknown field, which matches the behavior before PR #2220. |
| Default-branch message | `Put` `:168` | `"Icon source must be selfhst, lucide or emoji. Uploads use POST."` |
| `Put` doc comment | `:129-130` | "for the library and glyph sources" |
| `linkClient`, `linkValidate`, `linkFetchTimeout`, `network` and `security` imports | | **keep** (used by `PreviewLink`) |

**Small fixes in the same file:**

- (Commit 3) `respondIconError` default message `"Could not save the icon."` → `"Could not process the icon."`. That
  branch is now reached from the preview as well, where nothing is saved. No test pins the old string (checked with
  grep).
- (Commit 4, its own `fix:` commit, finding F2) `Put` switches from `c.ShouldBindJSON` to `bindSmallJSON(c, &req,
  func() { 400 icon_source_invalid })`. An oversized PUT body currently gets `400 icon_source_invalid` instead of the
  repo-standard `413 request_too_large`. The PUT route's `LimitSmallJSONBody()` middleware is then redundant and is
  removed in the same commit, matching the other `bindSmallJSON` callers.

**`backend/internal/security/url_validator.go`:** no code change. Keep `ValidateIconLink`; `PreviewLink` is now its
only caller. Its doc comment describes the policy, not a caller, so it stays accurate.

**`url_validator_icon_link_test.go`:** keep both tests unchanged. They test the function's fixed policy. Nothing in
them is tied to `putLink`, so there is nothing to remove. The caller is covered by the handler tests in §6.1.

**CodeQL model (`safehttp.model.yml`):** keep the `ValidateIconLink` barrier row as it is. The function, its fixed
policy and the reasoning are unchanged; only the caller is new, and the call pattern is the same
(`h.linkValidate(...)` then the safe client). The header comment describes what the function guarantees and never
says "save", so no wording change is needed. Validation: the local CodeQL Go scan shows no `go/request-forgery`
result for `PreviewLink` (§5, Commit 3 gate).

**Routes / inventory updates:**

- `backend/internal/api/routes/routes_test.go` `userOKMutationAllowlist`: add
  `"POST /api/v1/host-icons/link-preview": "core role=user capability: previews a link for the host icon picker; fetches and returns an image, stores nothing"`.
  Without it `TestManagementGroup_MutationsAreAdminGuarded` fails.
- `api_budget_exempt.go`: **no change**.

### 3.6 Frontend component design

#### 3.6.1 Component tree

```text
HostIconPicker (unchanged except PreviewRow cleanup)
└─ Dialog > Tabs > TabsContent "upload"
   └─ UploadPanel  (moved to new file HostIconUploadPanel.tsx)
      ├─ step 'pick':      file input + link field (today's markup)
      ├─ step 'crop-file': <CropFrame>  → Suspense → HostIconCropper(imageSrc)
      └─ step 'crop-link': <LinkCropStep url> → useIconLinkPreview(url)
                              ├─ pending → loading status + Back
                              ├─ error   → alert (localized by error_code) + Try again + Back
                              └─ success → <CropFrame> → Suspense → HostIconCropper(imageSrc=data_url)
```

Radix `TabsContent` unmounts inactive panels. Switching tabs mid-crop therefore drops the attempt, which is the same as
Back (the in-flight query is cancelled because nothing observes it any more). This is accepted and tested (§6.2).

#### 3.6.2 Files

| File | Status | Contents |
| --- | --- | --- |
| `frontend/src/components/HostIconUploadPanel.tsx` | **new** (moved) | `UploadPanel` (export), internal `LinkCropStep`, internal `CropFrame` (Suspense wrapper + heading). Also moves `readAsDataUrl`, `MAX_UPLOAD_BYTES`, `ACCEPTED_UPLOAD_TYPES`, `HTTPS_PREFIX` out of `HostIconPickerPanels.tsx`. That file is 390 lines and the step logic would grow it further, and the other three panels share none of this. |
| `frontend/src/components/HostIconPickerPanels.tsx` | edit | Remove `UploadPanel` and its private helpers/constants. Keep `INPUT_CLASS` and export it for the moved panel (one shared style, DRY). |
| `frontend/src/components/HostIconCropper.tsx` | **new** | `default export function HostIconCropper(props)`: wraps `react-easy-crop`. Default export so `React.lazy` can load it. Imports `react-easy-crop/react-easy-crop.css`. |
| `frontend/src/utils/iconCrop.ts` | **new** | `loadImage`, `checkSourceDimensions`, `cropToSquarePng`, constants |
| `frontend/src/api/errorBody.ts` | edit | add `HOST_ICON_LINK_CODE_MESSAGE_KEYS` and `hostIconLinkErrorMessage(err, t)`, following the file's existing `*_CODE_MESSAGE_KEYS` + `getApiErrorCode(err, codes)` pattern (as `redirectionErrorMessage` and `accessListErrorMessage` do). No new error-mapping file. |
| `frontend/src/api/hostIcons.ts` | edit | add `previewIconLink` |
| `frontend/src/api/hostIconTypes.ts` | edit | add `IconLinkPreviewResponse`; remove `link` variant and its doc sentence |
| `frontend/src/hooks/useHostIcon.ts` | edit | add `useIconLinkPreview` |
| `frontend/src/components/HostIconPicker.tsx` | edit | import `UploadPanel` from the new file; drop the `'upload'` case in `PreviewRow`'s `kind:'set'` image branch and the "or linked image" comment; update the `PendingIcon` `upload` doc comment |
| `frontend/package.json`, `package-lock.json` | edit | `"react-easy-crop": "^6.2.5"` in `dependencies`, added in the same commit as `HostIconCropper.tsx` (Commit 6) |

#### 3.6.3 Signatures

```ts
// api/hostIconTypes.ts
/** Response of `POST /host-icons/link-preview`: Charon's normalized PNG of the link, as a data: URL. */
export interface IconLinkPreviewResponse { data_url: string }

// api/hostIcons.ts
/**
 * Asks the server to download an https image link and return its normalized PNG. Nothing is stored.
 * @param url - https image link, already trimmed
 * @param signal - aborts the request (Back, dialog closed)
 */
export const previewIconLink = async (url: string, signal?: AbortSignal): Promise<IconLinkPreviewResponse>
// client.post<IconLinkPreviewResponse>('/host-icons/link-preview', { url }, { signal })

// hooks/useHostIcon.ts
/**
 * Fetches the crop preview of an icon link. One request per mount. Not retried, not cached after unmount, and
 * cancelled when the crop step unmounts.
 */
export function useIconLinkPreview(url: string)
// useQuery({
//   queryKey: ['host-icon-link-preview', url],
//   queryFn: ({ signal }) => previewIconLink(url, signal),
//   retry: false, gcTime: 0, staleTime: Infinity,
//   refetchOnWindowFocus: false, refetchOnReconnect: false, refetchOnMount: false,
// })

// utils/iconCrop.ts
export const ICON_OUTPUT_MAX_SIDE = 256          // mirrors hosticon.OutputMaxSide
export const MAX_SOURCE_SIDE = 2048              // mirrors hosticon.MaxSourceSide
export const MAX_SOURCE_PIXELS = 2048 * 2048     // mirrors hosticon.MaxSourcePixels
export interface CropArea { x: number; y: number; width: number; height: number } // natural pixels
export interface CroppedIcon { file: File; previewUrl: string }
/** Loads a data: URL into an HTMLImageElement. Rejects when the browser cannot decode it. */
export function loadImage(src: string): Promise<HTMLImageElement>
/** True when the image fits the server's source limits. Fast path only; the server re-checks. */
export function checkSourceDimensions(width: number, height: number): boolean
/**
 * Draws the square `area` of `src` onto a canvas of min(area.width, ICON_OUTPUT_MAX_SIDE) px a side, with
 * high-quality smoothing, and encodes it as PNG (transparency kept). Rejects when the canvas cannot encode.
 */
export function cropToSquarePng(src: string, area: CropArea): Promise<CroppedIcon>

// api/errorBody.ts (existing file, existing pattern)
const HOST_ICON_LINK_CODE_MESSAGE_KEYS = {
  icon_link_invalid: 'proxyHosts.icon.linkErrors.invalid',
  icon_download_failed: 'proxyHosts.icon.linkErrors.downloadFailed',
  icon_too_large: 'proxyHosts.icon.linkErrors.tooLarge',
  icon_type_unsupported: 'proxyHosts.icon.linkErrors.typeUnsupported',
  icon_image_invalid: 'proxyHosts.icon.linkErrors.imageInvalid',
  icon_dimensions_too_large: 'proxyHosts.icon.linkErrors.dimensionsTooLarge',
} as const
/**
 * Localized message for a failed icon link preview, keyed by the server's error_code. A 429 keeps the message the
 * client interceptor already localized; anything else unknown gets linkErrors.generic.
 */
export function hostIconLinkErrorMessage(err: unknown, t: TFunction): string

// components/HostIconCropper.tsx
export interface HostIconCropperProps {
  /** data: URL of the image to frame (file read locally, or the link preview). */
  imageSrc: string
  onConfirm: (icon: CroppedIcon) => void
  onBack: () => void
}
export default function HostIconCropper(props: HostIconCropperProps): JSX.Element

// components/HostIconUploadPanel.tsx
export function UploadPanel({ onChoose }: { onChoose: (choice: PendingIcon) => void }): JSX.Element
```

Why `useQuery` and not `useMutation` for the preview: the step needs "fetch on mount, cancel on unmount, retry on
demand". `useQuery` does all three. It passes an `AbortSignal` that is aborted when the query loses its last observer,
so Back and dialog close cancel the outbound fetch, and the server sees a closed context (§3.4). `refetch()` drives Try
again. `gcTime: 0` drops the image from the cache once the step is gone. (In development, React StrictMode's simulated
unmount and remount can send a second request because of `gcTime: 0`. That is dev-only and does not affect the "one
fetch per link" promise in production builds.) The request is a POST, but it has
no side effects, so a query is the honest model.

#### 3.6.4 `HostIconCropper` behavior

- State: `crop: {x, y}` (start `{0,0}`), `zoom` (start `1`), `area: CropArea | null` (set from `onCropComplete`'s
  second argument, which is in natural pixels), `busy`, `error`.
- `<Cropper image={imageSrc} aspect={1} cropShape="rect" objectFit="contain" minZoom={1} maxZoom={4}
  restrictPosition keyboardStep={10} zoomWithScroll disableAutomaticStylesInjection
  cropperProps={{ 'aria-label': t('proxyHosts.icon.cropAreaLabel') }}
  mediaProps={{ alt: '' }} ... />`, inside a fixed-height (`h-64`) relative container.
- Zoom: a native `<input type="range" min=1 max=4 step=0.01>` labelled with `cropZoom`, with
  `aria-valuetext={`${Math.round(zoom*100)}%`}`. It is keyboard reachable by nature.
- Instructions: `<p id=...>{cropInstructions}</p>`, linked to the crop area with `aria-describedby`.
- Buttons, in order: Back (`common.back`, `variant="secondary"`) and confirm (`proxyHosts.icon.useThisIcon`,
  `variant="primary"`, disabled while `!area || busy`).
- Confirm: `busy=true`, then `cropToSquarePng(imageSrc, area)`, then `onConfirm(result)`. On rejection: `busy=false` and
  a `role="alert"` with `cropFailed`. Stay on the step.
- **Implementer check:** confirm that `react-easy-crop` 6.x makes the crop area focusable (`tabIndex=0`) so that arrow
  keys work. If it does not, add `tabIndex: 0` to `cropperProps`. An E2E test proves arrow keys move the image
  (§6.3).

#### 3.6.5 `UploadPanel` behavior

| Trigger | Before | After |
| --- | --- | --- |
| File chosen, wrong type | pick | pick + `uploadType` alert (unchanged) |
| File chosen, > 512 KiB | pick | pick + `uploadTooLarge` alert (unchanged) |
| File chosen, FileReader fails | pick | pick + `uploadReadFailed` alert (unchanged) |
| File read; `loadImage` fails | pick | pick + `uploadDecodeFailed` alert (new) |
| File read; over 2048 px a side or 4,194,304 px total | pick | pick + `uploadDimensionsTooLarge` alert (new) |
| File read and fits | pick | `crop-file` with `imageSrc` |
| Link empty / not https | pick | pick + `linkEmpty` / `linkNotHttps` alert, no request (unchanged) |
| Link valid (button or Enter) | pick | `crop-link` with trimmed `url` |
| Back (any crop step) | crop-* | pick. Link text kept. File input reset (keyed remount) so the same file can be picked again. Errors cleared. |
| Confirm | crop-* | `onChoose({ kind: 'upload', file: icon.file, previewUrl: icon.previewUrl })` (the picker closes the dialog) |

`LinkCropStep` renders by query state:

- pending: `<p role="status">{cropLoading}</p>` and Back.
- error: `<p role="alert">{hostIconLinkErrorMessage(error, t)}</p>`, Try again (`cropRetry`, calls `refetch()`), Back.
- success: `CropFrame` with `HostIconCropper imageSrc={data.data_url}`.

Back is an ordinary button and works in every state.

**Mapping a confirmed crop to `PendingIcon`:** `{ kind: 'upload', file: new File([blob], 'icon.png', { type:
'image/png' }), previewUrl: canvas.toDataURL('image/png') }`. `PreviewRow`'s existing `kind === 'upload'` branch renders
`previewUrl`. `ProxyHostForm.applyPendingIcon` already uploads it, and the icon-retry flow already retries it. None of
these change. A cropped link and a cropped file are the same from here on.

**Why the client keeps its pre-crop caps:** the design says the per-source caps do not change. The crop output is always
small enough for the server, so without client checks a 20 MB or 8000×8000 file would get through by being cropped
down. The 512 KiB and 2048 px checks keep the old upload limits and keep the browser from decoding huge images.

**EXIF orientation:** modern browsers apply EXIF orientation to `<img>` and `drawImage`, so a rotated phone JPEG is
cropped upright. Go's decoder ignores EXIF, so this also fixes sideways JPEG uploads. No code is needed; note it in the
commit body.

#### 3.6.6 `hostIconLinkErrorMessage` mapping (`api/errorBody.ts`)

| Condition | i18n key |
| --- | --- |
| HTTP 429 | `err.message` (already localized by the client interceptor's `rateLimitMessage`) |
| `error_code === 'icon_link_invalid'` | `proxyHosts.icon.linkErrors.invalid` |
| `icon_download_failed` | `proxyHosts.icon.linkErrors.downloadFailed` |
| `icon_too_large` | `proxyHosts.icon.linkErrors.tooLarge` |
| `icon_type_unsupported` | `proxyHosts.icon.linkErrors.typeUnsupported` |
| `icon_image_invalid` | `proxyHosts.icon.linkErrors.imageInvalid` |
| `icon_dimensions_too_large` | `proxyHosts.icon.linkErrors.dimensionsTooLarge` |
| anything else (network, 500, `request_too_large`) | `proxyHosts.icon.linkErrors.generic` |

#### 3.6.7 Bundle

`HostIconCropper` is loaded with `const HostIconCropper = lazy(() => import('./HostIconCropper'))` in
`HostIconUploadPanel.tsx`, so `react-easy-crop` and its CSS live in a lazy chunk. Gate: `npm run build` (its
`postbuild` runs `check:chunks`) passes, and in CI the initial-JS growth stays under 10 KiB against the baseline.
The commit body records the lazy chunk's size.

### 3.7 i18n keys

Added under `proxyHosts.icon` in **all 28** `frontend/src/locales/*/translation.json`, translated, following PR #2220
(`d10c6a4dd`). In the 23 locales without a full `proxyHosts.icon` block, add the keys next to the existing `link*`
keys.

| Key | English |
| --- | --- |
| `cropTitle` | `Frame your icon` |
| `cropInstructions` | `Drag the image or use the arrow keys to move it, and use Zoom to fit the part you want inside the square.` |
| `cropAreaLabel` | `Icon framing area` |
| `cropZoom` | `Zoom` |
| `cropLoading` | `Getting the image from that link…` |
| `cropRetry` | `Try again` |
| `cropFailed` | `The image could not be cropped. Try again or choose another image.` |
| `uploadDecodeFailed` | `This image could not be opened. Choose another file.` |
| `uploadDimensionsTooLarge` | `Icon images must be 2048 pixels or smaller on each side.` |
| `linkErrors.invalid` | `That link can't be used. It must be a public https:// address.` |
| `linkErrors.downloadFailed` | `Charon couldn't download an image from that link. Check the link and try again.` |
| `linkErrors.tooLarge` | `The image at that link is larger than 512 KB.` |
| `linkErrors.typeUnsupported` | `The link doesn't point to a PNG, JPEG or WebP image.` |
| `linkErrors.imageInvalid` | `The image at that link could not be read.` |
| `linkErrors.dimensionsTooLarge` | `The image at that link is larger than 2048 pixels on a side.` |
| `linkErrors.generic` | `The image could not be loaded from that link. Try again.` |

**Changed value** (all 28): `linkHint` → `Charon fetches the image so you can frame it. Only https links work.` (the old
text, "fetches the image once and stores it", described the save-time fetch).

**Reused, no new key:** `common.back` (Back), `proxyHosts.icon.useThisIcon` (confirm), `linkUse` ("Use this image",
which now opens the crop step; the label still fits).

**Locale test:** new `frontend/src/__tests__/hostIconCropLocales.test.ts`, following
`connectionTestLocales.test.ts`: `expect(missingLocaleKeys(NEW_KEYS)).toEqual([])` over every key above. The existing
`frontend/src/__tests__/i18n.test.ts` (key parity across the five fully maintained locales `en`, `de`, `es`, `fr`, `zh`)
must also pass. No test hard-codes the old `linkHint` strings; reviewers check the `linkHint` diff by eye in the commit.

---

## 4. Security Considerations

| Concern | Handling |
| --- | --- |
| SSRF | Same validator (`ValidateIconLink`: https only, DNS resolved, private/loopback/link-local/reserved refused), same safe client (dial-time re-validation, no redirects, 10 s timeout), same 512 KiB cap. Code is moved, not rewritten. |
| New exposure vs. `putLink` | `putLink` stored the fetched image, and a caller could then read it back through `GET /auth/host-icons/:uuid`. The preview returns the same normalized PNG straight away. A management user can learn nothing new: only public https images, only as Charon re-encoded PNG, never the raw bytes or headers. |
| Information leak / network probing | Every `ValidateIconLink` refusal returns one fixed message (`"Icon links must be public https:// addresses"`). The validator's text (internal hostnames, resolved IPs, block reasons) is logged on the server only. Download failures already return only `respondIconError`'s fixed text. So a management-role user cannot map the internal network through refusal messages. (`putLink` on this branch returned `err.Error()`; that path is removed and never shipped.) |
| Abuse / load | The route is **not** exempt from the management API budget, so it is counted **when the budget is enabled**. The budget is opt-in (`cerberus.RateLimitEnabled()` is off unless `RateLimitMode == "enabled"` or the setting is on), so it is not an always-on control. On a default install the bounds are: authentication with management access (passthrough refused), the 10 s fetch timeout, the 512 KiB read cap, and the process-wide decode semaphore (`maxConcurrentDecodes = 2`). Outbound fetch concurrency itself is not capped today; §3.5 recommends a small fetch semaphore as optional hardening. |
| Trust boundary | The browser crop is convenience only. The cropped PNG goes through the unchanged upload path: `readMultipartFile` 512 KiB cap, then `Normalize` (sniff, dimensions, re-encode). |
| XSS | The response is JSON with a `data:image/png` URL built by the server from bytes it encoded. `Cache-Control: no-store`. The `data:` URL is only used as an `<img src>` (allowed by the CSP). |
| CSP | No CSP change. `data:` images are already allowed. The cropper's CSS is bundled (`disableAutomaticStylesInjection`), so it does not depend on `style-src 'unsafe-inline'`. |
| CodeQL | Barrier row kept. The Commit 3 gate shows zero `go/request-forgery` results. |
| `(security)` scope | Not used. This is a feature, and moving the validated fetch is not a vulnerability fix. |

---

## 5. Implementation Plan and Commit Slicing Strategy

### 5.1 Decision

**One PR, ordered logical commits, added to the open PR #2220** (`feat/host-icon-import-by-link`). No new branch and
no new PR (confirmed with the user). The new commits follow the branch's existing history: `d10c6a4dd` (link field),
`d4afed6f7` (link E2E), `2430792e4`, `52cb1761b` (ValidateIconLink), `5e44d9fc1` (icon read budget exemption),
`7ff08e255` (merge of development), `506d7fc5a` (E2E origin fix). The PR description is updated to say the link
feature now goes through the crop step and that `source:"link"` was retired before release.

Each subject below lands in the public changelog (feature PRs are merge commits), so subjects describe user-visible
outcomes and avoid internals.

### 5.2 Ordered commits

**Commit 0, `docs: plan the icon crop step and archive the launcher spec`**

- Scope: this spec, plus archiving the previous `current_spec.md` (passthrough launcher, #2201/#2202) as
  `docs/plans/archive/2026-12-07_passthrough-launcher-2201_spec.md`. Recover it with
  `git show 506d7fc5a:docs/plans/current_spec.md`. It was never archived.
- Gate: `bash scripts/ci/check-no-current-spec-refs.sh --all`.

**Commit 1, `test: specify the icon crop step in the link and upload E2E specs`** (Phase 1)

- Files: `tests/core/proxy-host-icon-link.spec.ts` (rewritten, §6.3), `tests/core/proxy-host-icon.spec.ts` (upload test
  updated, new crop tests added).
- Every test that depends on the crop step is `test.fixme`. The client-side check tests (empty / non-https) stay live,
  since that behavior does not change.
- Depends on: none.
- Gate: `npx playwright test tests/core/proxy-host-icon-link.spec.ts tests/core/proxy-host-icon.spec.ts
  --project=firefox` → live tests pass, fixme tests are reported as skipped, and the run is not empty.

**Commit 2, `refactor: move the icon upload panel into its own file`** (Foundation, no behavior change)

- Files: new `frontend/src/components/HostIconUploadPanel.tsx` (today's `UploadPanel` plus helpers, moved verbatim),
  `HostIconPickerPanels.tsx` (remove them, export `INPUT_CLASS`), `HostIconPicker.tsx` (import path).
- Depends on: none.
- Gate: `cd frontend && npx vitest run src/components/__tests__/HostIconPicker.test.tsx && npm run type-check && npm
  run lint`.

**Commit 3, `feat: add a link preview endpoint for host icons`** (Backend)

- Files: `host_icon_handler.go` (`PreviewLink`, `iconLinkPreviewRequest`, `statusClientClosedRequest`,
  `iconLinkRefusedMessage`, route, `respondIconError` default message, `linkValidate` comment, optional fetch
  semaphore), `host_icon_handler_test.go` (§6.1.1 tests, `postPreview` helper), `routes/host_icon_routes_test.go`
  (§6.1.2), `routes/routes_test.go` (allowlist entry), `routes/api_budget_signin_recovery_routes_test.go` (§6.1.3).
- Includes the fixed, detail-free refusal message (§3.5 step 2). The subject and body describe the endpoint only and
  do not call this out, per the `(security)` vagueness rule; the commit is not `(security)`-scoped.
- `putLink` stays in this commit, so the branch works end to end between commits.
- Depends on: none (independent of Commit 2).
- Gate: `cd backend && go test ./internal/api/handlers/ -run 'HostIcon' && go test ./internal/api/routes/ -run
  'HostIcon|APIBudget|ManagementGroup' && make lint-fast`. This adds new feature surface, so also run `lefthook run
  pre-commit` (CodeQL Go): zero `go/request-forgery` and zero high/critical. No GORM scan is needed (no model or query
  change).

**Commit 4, `fix: answer oversized icon requests with a size error`** (Backend fix, finding F2)

- Files: `host_icon_handler.go` (`Put` uses `bindSmallJSON`; drop the PUT route's now-redundant
  `LimitSmallJSONBody()`), `host_icon_handler_test.go` (`TestHostIcon_PutOversizedBodyIs413`, §6.1.4).
- Its own commit because it changes behavior (400 → 413) and is unrelated to the link removal.
- Depends on: none.
- Gate: `cd backend && go test ./internal/api/handlers/ -run 'HostIcon' && go test ./internal/api/routes/ -run
  HostIcon && make lint-fast`.

**Commit 5, `feat: add the icon crop helpers and link preview client`** (Frontend foundation)

- Files: `utils/iconCrop.ts` + test, `api/hostIcons.ts` + test, `api/hostIconTypes.ts` (add the response type only),
  `hooks/useHostIcon.ts` + test.
- No new dependency here: `react-easy-crop` is added in Commit 6, where `HostIconCropper.tsx` imports it, so knip never
  sees an unused dependency.
- Depends on: Commit 3 (the API contract).
- Gate: `cd frontend && npx vitest run src/utils/__tests__/iconCrop.test.ts src/api/__tests__/hostIcons.test.ts
  src/hooks/__tests__/useHostIcon.test.tsx && npm run type-check && npm run lint` (adjust the paths to wherever the
  existing test files for these modules live).

**Commit 6, `feat: frame uploaded and linked icons in a square crop step`** (Frontend UI)

- Files: `package.json` / `package-lock.json` (`react-easy-crop` `^6.2.5`); new `HostIconCropper.tsx` +
  `__tests__/HostIconCropper.test.tsx`; `HostIconUploadPanel.tsx` (steps, `LinkCropStep`, `CropFrame`, lazy cropper,
  dimension/decode checks); `api/errorBody.ts` (`HOST_ICON_LINK_CODE_MESSAGE_KEYS`, `hostIconLinkErrorMessage`) +
  `api/__tests__/errorBody.test.ts` (extended); `HostIconPicker.tsx` (`PreviewRow` cleanup, `PendingIcon` doc);
  `api/hostIconTypes.ts` (remove the `link` variant); `__tests__/HostIconPicker.test.tsx` (§6.2); all 28
  `locales/*/translation.json`; new `src/__tests__/hostIconCropLocales.test.ts`.
- The error mapper lands here, with the locale keys it points at.
- Depends on: Commits 2 and 5.
- Gate: `cd frontend && npx vitest run src/components/__tests__/HostIconPicker.test.tsx
  src/components/__tests__/HostIconCropper.test.tsx src/api/__tests__/errorBody.test.ts
  src/__tests__/hostIconCropLocales.test.ts src/__tests__/i18n.test.ts src/__tests__/localeKeys.test.ts && npm run
  type-check && npm run lint && npm run lint:locales && npm run build` (the build runs the chunk gate). `npm run
  audit:ci` stays clean for the new dependency. Run `lefthook run pre-commit` for the CodeQL JS scan.

**Commit 7, `refactor: retire the link icon source now that links go through the crop step`** (Backend removal)

- Files: `host_icon_handler.go` (removals table in §3.5), `host_icon_handler_test.go` (delete the `TestHostIcon_Link*`
  suite, add the retired-source case, §6.1.4), `routes/host_icon_routes_test.go` (no `link` references; confirm).
- Depends on: Commit 6 (the frontend no longer sends `source:"link"`).
- Gate: `cd backend && go test ./internal/api/handlers/ -run 'HostIcon' && go test ./internal/api/routes/ -run
  HostIcon && make lint-fast && make lint-backend`.

**Commit 8, `test: enable the icon crop E2E coverage`** (Phase 4)

- Files: both E2E specs (`test.fixme` → `test`).
- Depends on: Commits 3 to 7. Rebuild the E2E container first (`.claude/skills/scripts/skill-runner.sh
  docker-rebuild-e2e`).
- Gate: `npx playwright test tests/core/proxy-host-icon-link.spec.ts tests/core/proxy-host-icon.spec.ts
  --project=firefox`, all passing.

**Commit 9, `docs: describe framing icons from uploads and links`** (Phase 5)

- Files: `docs/api.md` (§7.1), `docs/features/app-icons.md` (§7.2), `ARCHITECTURE.md` (§7.3), `docs/features.md`
  (§7.4).
- Gate: `bash docs-site/scripts/sync-docs.sh && cd docs-site && zensical build --strict` (app-icons.md is in a synced
  directory).

### 5.3 Complexity

| Component | Complexity | Notes |
| --- | --- | --- |
| Backend endpoint + tests | Low | Code moved out of `putLink`; the test fixtures already exist |
| Backend removal | Low | Deletions plus one new test case |
| Crop helpers (canvas, image load) | Medium | jsdom has no canvas: tests stub `HTMLCanvasElement` and `Image` |
| Cropper component + panel steps | Medium | Step state, lazy loading, query lifecycle, accessibility |
| i18n (28 locales) | Medium (volume) | 16 new keys plus one changed value |
| E2E rewrite | Medium | Preview mocked for external links; real backend for refusals and uploads |

### 5.4 Rollback and contingency

- The PR is unmerged, so rollback before merge means dropping Commits 1 to 9 (`git reset --hard <Commit 0>` by the
  orchestrator) and the branch is back to the reviewed link-at-save behavior.
- After merge into `development`: revert the merge commit. There is no data impact: no schema change, and link icons
  were always stored as `upload`.
- If `react-easy-crop` causes a blocker (bundle gate, an accessibility gap that cannot be fixed with props), stop and
  report back before switching libraries. The `HostIconCropper` props in §3.6.3 are the seam: a replacement only
  touches that file.
- If CodeQL flags `PreviewLink` despite the barrier row, do not widen the model to `ValidateExternalURL`. Report the
  flow path back. The barrier is meant to stay scoped to the no-options wrapper.

---

## 6. Test Plan

### 6.1 Backend (Go)

#### 6.1.1 `backend/internal/api/handlers/host_icon_handler_test.go`: new preview tests

Reuse `trustingLinkClient`, `newLinkServer`, `useLinkServer`, `iconPNG`, `paddedPNG`, `requireIconError`. Add
`(e *hostIconEnv) postPreview(t, payload any) *httptest.ResponseRecorder` → `POST /api/v1/host-icons/link-preview`.
Add `allIconRowCount(t)` (counts every `ProxyHostIcon` row), plus a counting variant of `newLinkServer` that records
hits (`atomic.Int32`), so tests can assert "no request reached the server".

| Test | Proves |
| --- | --- |
| `TestHostIconLinkPreview_ReturnsNormalizedPNGDataURL` | 600×300 PNG → `200`; `data_url` starts with `data:image/png;base64,`; decoded bytes are a PNG of 256×128 (normalized, aspect kept); `Cache-Control: no-store`; `allIconRowCount == 0`; `e.lib.fetched` empty |
| `TestHostIconLinkPreview_ReencodesJPEGAndWebPAsPNG` | JPEG source → PNG in the response (WebP if a fixture is available in the handler package; otherwise JPEG only, since WebP decoding is covered in `hosticon`) |
| `TestHostIconLinkPreview_DoesNotTouchAnExistingIcon` | Host with an uploaded icon; preview succeeds; the icon row's `SHA256`, `Source`, `UpdatedAt` are unchanged |
| `TestHostIconLinkPreview_RejectsNonHTTPSBeforeAnyRequest` | `http`, `ftp`, `file` → `400 icon_link_invalid`; body `error` equals `iconLinkRefusedMessage` exactly (and so mentions `https`); server hit count 0 |
| `TestHostIconLinkPreview_RejectsMalformedURLs` | empty, `https://%zz/…`, `https:///…`, control char, embedded credentials `https://u:p@cdn.example.test/i.png` → `400 icon_link_invalid` with the fixed message |
| `TestHostIconLinkPreview_RefusalDoesNotLeakValidatorDetail` | Production validator against `https://127.0.0.1/i.png`, `https://10.0.0.5/i.png`, `https://169.254.169.254/latest/meta-data` and an unresolvable `https://nonexistent.invalid/i.png`: every answer's body is exactly `{"error": iconLinkRefusedMessage, "error_code": "icon_link_invalid"}`, and contains none of the host, the IP, `private`, `loopback`, `blocked`, `detected` or `dns` |
| `TestHostIconLinkPreview_RejectsBadBodies` | `not json`, `{}`, `{"url":5}`, `{"url":null}` → `400 icon_link_invalid` |
| `TestHostIconLinkPreview_OversizedJSONBodyIs413` | Body over the small-JSON limit → `413 request_too_large` |
| `TestHostIconLinkPreview_Non200IsDownloadFailure` | 404 → `502 icon_download_failed` |
| `TestHostIconLinkPreview_RedirectIsDownloadFailure` | 302 to another path → `502 icon_download_failed` (the safe client refuses redirects) |
| `TestHostIconLinkPreview_TimeoutIsDownloadFailure` | Test client with a 200 ms timeout; the test server's handler does `select { case <-r.Context().Done(): case <-time.After(5 * time.Second): }`, so `server.Close()` in cleanup does not wait out the sleep → `502 icon_download_failed` |
| `TestHostIconLinkPreview_SizeBoundary` | `paddedPNG(MaxUploadBytes)` → `200`; `paddedPNG(MaxUploadBytes+1)` → `413 icon_too_large` |
| `TestHostIconLinkPreview_NonImageBodyIsRefused` | SVG with `<script>` → `400 icon_type_unsupported`; HTML → same |
| `TestHostIconLinkPreview_CorruptImageIsInvalid` | PNG truncated after the header → `400 icon_image_invalid` |
| `TestHostIconLinkPreview_OversizedDimensionsAreRefused` | 2049×1 PNG → `400 icon_dimensions_too_large` |
| `TestHostIconLinkPreview_LoopbackRefusedByProductionValidator` | Production `linkValidate` and client (no `useLinkServer`) against a loopback TLS server → `400 icon_link_invalid`; hit count 0 |
| `TestHostIconLinkPreview_CancelledRequestIs499` | Valid link to the test server; request context cancelled before the call → `w.Code == 499` (`statusClientClosedRequest`) and an empty body |
| (only if the optional fetch semaphore is added) `TestHostIconLinkPreview_FetchConcurrencyIsCapped` | With the slots held, one more preview waits; cancelling it returns 499; releasing a slot lets a new one through |

#### 6.1.2 `backend/internal/api/routes/host_icon_routes_test.go`

- `TestHostIconRoutes_ResolveToTheIconHandlers`: add `{"link preview", POST, "/api/v1/host-icons/link-preview",
  {"url":"http\://example.com/i.png"}, "application/json", 400, "icon_link_invalid"}`.
- `TestHostIconRoutes_PassthroughIsRefusedOnManagementRoutes`: add `{POST, "/api/v1/host-icons/link-preview"}` → 403.
- Add a role=user case: a `user`-role token gets `400 icon_link_invalid` (allowed through, refused by validation, not
  403), matching the allowlist entry.

#### 6.1.3 `backend/internal/api/routes/api_budget_signin_recovery_routes_test.go`

- `TestRegister_APIBudgetIconLinkPreviewIsCounted`: budget **enabled** (as the neighbouring tests set it up), limit
  1. The first `POST /api/v1/host-icons/link-preview`
  (body `{"url":"http://x"}`, answered with 400) uses the one request, and the second gets the generic 429. Doc
  comment: the opposite of `TestRegister_APIBudgetHostIconReadsNotCounted`, with a pointer to PR #2219's reasoning.
- `TestRegister_APIBudgetExemptRoutesAreExact`: unchanged (it already proves the route is not exempt).
- `routes_test.go`: the allowlist entry keeps `TestManagementGroup_MutationsAreAdminGuarded` green.

#### 6.1.4 Removals and changes (Commits 4 and 7)

- Delete: `TestHostIcon_LinkFetchStoresNormalizedImageAsUpload`, `TestHostIcon_LinkRejectsNonHTTPSURLsBeforeAnyRequest`,
  `TestHostIcon_LinkRejectsMalformedURLs`, `TestHostIcon_LinkRejectsFieldsOfAnotherSource`,
  `TestHostIcon_LinkNon200IsDownloadFailure`, `TestHostIcon_LinkOversizedBodyIsTooLarge`,
  `TestHostIcon_LinkNonImageBodyIsRefused`, `TestHostIcon_LinkToLoopbackIsRefusedByProductionClient`. Each failure
  mode is covered again by a §6.1.1 test (mapping: Fetch→ReturnsNormalized, NonHTTPS→RejectsNonHTTPS,
  Malformed→RejectsMalformed, Non200→Non200, Oversized→SizeBoundary, NonImage→NonImage, Loopback→Loopback). The
  field-mismatch test has no successor because the `url` field is gone.
- Keep the helpers `trustingLinkClient`, `newLinkServer`, `useLinkServer`, `iconRowCount` (the preview tests use them).
- (Commit 7) `TestHostIcon_PutRejectsSourcesItDoesNotAccept`: add `"retired link source":
  {"source":"link","url":"https://cdn.example.test/i.png"}` → `400 icon_source_invalid`, no fetch.
- (Commit 4) New `TestHostIcon_PutOversizedBodyIs413`: body over the small-JSON limit → `413 request_too_large`
  (finding F2). Also keep a malformed-JSON PUT → `400 icon_source_invalid` case, so the `onInvalid` path is covered.
- `backend/internal/security/url_validator_icon_link_test.go`: unchanged.

### 6.2 Frontend (Vitest + Testing Library)

jsdom cannot decode images or draw canvases, and `react-easy-crop` never fires `onCropComplete` there. Tests split as
follows:

- **`src/utils/__tests__/iconCrop.test.ts`**: stub `globalThis.Image` (fires `onload` with set
  `naturalWidth/Height`, or `onerror`) and `HTMLCanvasElement.prototype.getContext`, `toBlob` and `toDataURL`.
  Prove: `loadImage` resolves and rejects; `checkSourceDimensions` boundaries (2048×2048 ok, 2049×1 refused,
  2048×2049 refused, 0 refused); `cropToSquarePng` sizes the canvas at `min(area.width, 256)` (area 1000 → 256, area
  64 → 64), calls `drawImage` with the exact source rectangle, returns `File` named `icon.png` of type `image/png` and
  a `data:image/png` preview; rejects when `toBlob` yields `null`.
- **`src/api/__tests__/errorBody.test.ts`** (extend the existing file; no new test file): a `hostIconLinkErrorMessage`
  block, written like the neighbouring mapper tests. Each of the six codes → its key; 429 → the interceptor's message;
  unknown code, a non-Axios error, and a network error → `linkErrors.generic`.
- **`src/api/__tests__/hostIcons.test.ts`** (extend the existing file if there is one): `previewIconLink` POSTs
  `{url}` to `/host-icons/link-preview`, passes `signal`, returns `data`.
- **`src/hooks/__tests__/useHostIcon.test.tsx`** (extend): `useIconLinkPreview` calls the API once per mount, does not
  retry on error, `refetch` sends a second call, and unmount aborts the signal.
- **`src/components/__tests__/HostIconCropper.test.tsx`**: `vi.mock('react-easy-crop')` with a stub that renders a
  button calling `onCropComplete(area, {x:0,y:0,width:100,height:100})` and shows the received `zoom`, `aspect` and
  `keyboardStep` props. `vi.mock('../../utils/iconCrop')`. Prove: confirm is disabled before a crop area exists;
  `aspect=1` and `minZoom=1` are passed; the zoom slider is labelled "Zoom", changes the zoom, and has percent
  `aria-valuetext`; confirm calls `cropToSquarePng(imageSrc, area)` and then `onConfirm(result)`; confirm is disabled
  while busy; a rejected crop shows the `cropFailed` alert and stays; Back calls `onBack`; the instructions are linked
  with `aria-describedby`.
- **`src/components/__tests__/HostIconPicker.test.tsx`**: `vi.mock('../HostIconCropper')` with a stub showing
  `imageSrc` and "Confirm crop" / "Back" buttons that call `onConfirm({file: croppedFile, previewUrl:
  'data:image/png;base64,AAA'})` / `onBack()`. `vi.mock('../../utils/iconCrop', …)` so `loadImage` resolves with set
  dimensions.
  - Replace "stages a valid image as a pending upload and closes" with: a valid file opens the crop step with the
    file's `data:` URL, sends **no** API call, and does not call `onPendingChange` yet. Confirming calls
    `onPendingChange({kind:'upload', file: croppedFile, previewUrl})`, where the file is the cropped one and not the
    original, and the dialog closes.
  - Keep the size, type, read-error and cleared-selection tests (still refused before the crop step).
  - New: decode failure → `uploadDecodeFailed` alert and stays on pick; 2049×10 → `uploadDimensionsTooLarge`.
  - New: Back from the file crop returns to pick with nothing staged, and picking the same file again reopens the crop
    step.
  - Rewrite the `HostIconPicker import by link` block:
    - valid link (button) → crop step shows the loading status; `api.previewIconLink` is called once with the trimmed
      URL; `onPendingChange` is not called; no `setHostIcon` call.
    - Enter in the link field does the same.
    - preview resolves → the cropper stub gets `imageSrc === data_url`; confirm → `onPendingChange({kind:'upload',
      …})`; `setHostIcon` is never called with a `link` source.
    - works for a new host (`hostUuid` undefined).
    - each of the six error codes shows its localized alert, plus Try again and Back. Try again calls
      `previewIconLink` a second time and shows the cropper on success.
    - Back while loading returns to pick with the link text kept, and a late resolution does not open the cropper
      (stage nothing).
    - Back from error returns to pick; then choosing a file goes to the file crop step.
    - switching tabs during the crop step and back shows the pick step.
    - empty / non-https hints and the `aria-invalid` / `aria-describedby` wiring are unchanged (keep those tests).
  - Delete "previews a staged link from its own URL with no referrer" (that path no longer exists). Keep the selfh.st
    no-referrer preview test.
- **`src/__tests__/hostIconCropLocales.test.ts`**: §3.7. The existing `src/__tests__/i18n.test.ts` parity test is
  part of the Commit 6 gate.
- **`ProxyHostForm` tests**: no change is expected. `applyPendingIcon('upload')` is already covered. If any existing
  test builds a `{source:'link'}` pending icon, update it (none found with grep).

### 6.3 E2E (Playwright, `--project=firefox`)

The backend cannot reach external https hosts from the test container. So the **preview endpoint is mocked with
`page.route` only for tests that need a successful external fetch.** Refusal tests hit the real backend, and every
Save uses the **real** multipart upload, so the stored result is checked against the real server.

Fixtures: build a non-square PNG in the spec (e.g. 64×32: left half red, right half blue) as a base64 constant, and
its `data:` URL for the mocked preview. Add a helper `pngSize(buf)` that reads the IHDR width and height (bytes
16-23) to check that a stored icon is square.

**`tests/core/proxy-host-icon-link.spec.ts`** (rewritten; header comment describes the new flow and cites PR #2220):

1. *New host: link → crop → confirm → Save stores a square upload icon.* Mock the preview with the 64×32 fixture.
   Assert: the crop step heading "Frame your icon" is shown; the preview request body is `{url: LINK_URL}` and is
   sent exactly once; confirm → the picker closes and `host-icon-preview-image` `src` starts with `data:image/png`;
   Save → a real `POST /proxy-hosts/:uuid/icon` multipart request (no PUT with `source:"link"`). Then
   `GET /api/v1/proxy-hosts/:uuid/icon` gives `source: "upload"`, and the bytes from `/api/v1/auth/host-icons/:uuid`
   are square (`pngSize` width equals height, 32×32).
2. *Existing host, Enter key:* same flow submitted with Enter; Save POSTs a multipart upload; the stored icon is an
   upload.
3. *No second fetch at Save:* track requests. Across the whole flow, exactly one preview request; no browser request
   to `LINK_ORIGIN` at any point (the browser never loads the link itself); zero preview requests after confirm.
4. *Cancel discards:* existing emoji icon → link → crop → confirm → Cancel the host form → no icon POST or PUT; the
   stored icon is still the emoji.
5. *Back from the crop step:* link → crop shown → Back → pick step visible, link field still holds the URL, nothing
   staged, dialog still open.
6. *Preview failure shows a message, Try again recovers:* the first mocked preview gives `502 icon_download_failed`
   and the second succeeds. Assert the alert "Charon couldn't download an image from that link…", then Try again
   shows the cropper, then confirm stages.
7. *Real backend refusal (no mock):* `https://127.0.0.1/icon.png` → the real endpoint answers `400 icon_link_invalid`;
   the alert says "That link can't be used…"; nothing staged.
8. *Client-side checks (unchanged, live since Commit 1):* empty link and `http://` link → hint shown, no preview
   request, nothing staged.
9. *Icon save failure after host save keeps the retry flow:* new host, link → crop → confirm; the mocked icon
   **POST** fails once with `413 icon_too_large` and then succeeds; host created once; the second Save retries only
   the icon.
10. *Keyboard framing (self-contained, no cross-test state):* in one test, open the crop step and confirm without
    moving; record the staged preview's `data:` URL. Reopen the picker, choose the same link (or file) again so the
    crop step starts fresh, focus the crop area, press ArrowRight a few times, raise Zoom from the keyboard (focus the
    slider, ArrowRight), and confirm. The second `data:` URL differs from the first.

**`tests/core/proxy-host-icon.spec.ts`**:

- Update "admin uploads a PNG icon … persists after reload": after `setInputFiles`, expect the crop step, confirm
  with "Use this icon", then Save; stored icon `source: "upload"`.
- New: "a non-square upload is stored square": upload the 64×32 fixture, confirm without moving, Save; the served
  bytes are 32×32.
- New: "Back from the file crop step stages nothing": upload → crop → Back → pick step; Save the form → no icon
  request.
- New: "a file over 2048 pixels on a side is refused before the crop step": build a 2049×1 PNG inline (same pattern
  as the existing 512 KiB and SVG tests; a 1-pixel-high PNG stays tiny), `setInputFiles` → the alert "Icon images
  must be 2048 pixels or smaller on each side." is shown, no crop step, no icon request, nothing staged.
- SVG and over-512 KiB tests stay unchanged (refused before the crop step).

---

## 7. Documentation

### 7.1 `docs/api.md`, Proxy Host Icon section

- PUT row: body union without the `link` variant; remove the "link: …" error list.
- New row: `POST /host-icons/link-preview` | JSON `{"url":"https://example.com/icon.png"}` | `200`
  `{"data_url":"data:image/png;base64,..."}`, `Cache-Control: no-store`, nothing stored | `400 icon_link_invalid`
  (bad body, missing, malformed, not https, or a private/loopback/reserved target); `413 request_too_large`;
  `502 icon_download_failed`; `413 icon_too_large`; `400 icon_type_unsupported`; `400 icon_image_invalid`;
  `400 icon_dimensions_too_large`; `429` when the API rate budget is enabled and spent. A refused link always gets
  the same message; the reason is only in the server log.
- Rewrite **Link icons:** "To use an image from the web, the picker calls `POST /host-icons/link-preview`. `url` must
  be an absolute `https://` address with a public host. Charon downloads it once through its SSRF-safe client (no
  redirects, private and loopback addresses refused, 10 second timeout, body capped at 512 KiB), checks and re-encodes
  it like an upload, and returns the PNG without storing anything. The picker crops it to a square in the browser and
  uploads the result with `POST /proxy-hosts/:uuid/icon` when the host is saved, so a link icon is an ordinary upload
  icon and the link is never kept or fetched again. When the API rate budget is enabled, each preview counts against
  it."
- **Accepted uploads:** add "The picker crops every upload to a square before sending it. The server still checks and
  re-encodes whatever it receives."

### 7.2 `docs/features/app-icons.md` (user-facing, novice tone)

Update **Upload**: "Use a picture from your computer, or paste an https link to a picture on the web. Either way,
Charon shows you the picture in a square frame. Drag it (or use the arrow keys) and use Zoom until the part you want
fills the square, then choose **Use this icon**. …(keep the format and size sentences)… A linked picture is copied
once. Charon does not keep the link." Check whether "The Four Ways" wording still holds (it does: link is part of
Upload).

### 7.3 `ARCHITECTURE.md`

In the outbound-requests paragraph (around line 1125), after the selfh.st sentence, add: "The icon picker's link
preview (`POST /host-icons/link-preview`) is the only icon fetch to a user-chosen address. It accepts only URLs that
pass `security.ValidateIconLink` (https, public addresses only), downloads through `network.NewSafeHTTPClient` with a
512 KiB cap, and returns a re-encoded PNG without storing anything."

### 7.4 `docs/features.md`

One-line edit to the App Icons summary (line ~36): "Choose from a library of self-hosted app icons, upload your own
image or bring one in from a link and frame it in a square, pick a simple symbol with two colors, or use an emoji."

---

## 8. Priorities & Ordering

**Context:** this is not a user-submitted issue. It is new work folded into an already-open feature PR (#2220) before
merge, at the user's request. No open bug or finding competes with it. No critical or high finding was found during
research, so nothing must ship first as its own PR.

Findings from research, and what happens to each:

| ID | Finding | Severity | Decision |
| --- | --- | --- | --- |
| F1 | `docs/features/app-icons.md` and `ARCHITECTURE.md` never mention link import from PR #2220 (`app-icons.md:39-45`, `ARCHITECTURE.md:1125-1128`) | low | In scope: fixed in Commit 9, since this PR changes that feature anyway (plus the one-line `docs/features.md` summary) |
| F2 | `HostIconHandler.Put` answers an oversized body (over `LimitSmallJSONBody`) with `400 icon_source_invalid` instead of the repo-standard `413 request_too_large` (`host_icon_handler.go:137-141`; other handlers use `bindSmallJSON`) | low | Own `fix:` commit (Commit 4): a behavior change, kept out of the `refactor:` removal |
| F3 | `respondIconError`'s default message says "Could not save the icon." for every caller (`host_icon_handler.go:433`) | low | Folded into Commit 3 (the new non-saving caller makes it wrong) |
| F4 | The previous spec (passthrough launcher, #2201/#2202) was never archived before being overwritten here | low | Commit 0 archives it |
| F5 | `putLink` (branch-only, never released) returned `ValidateExternalURL`'s raw text, which names internal hosts, resolved IPs and block reasons | medium (unreleased) | Fixed in Commit 3 by the fixed refusal message in `PreviewLink`. Not described in that commit's subject. `putLink` itself is removed in Commit 7. No advisory: it never shipped. |
| F6 | Outbound link-fetch concurrency is unbounded (decode is capped at 2, fetch is not) | low | Optional semaphore in Commit 3 (§3.5). If skipped, file a low-severity GitHub issue. |

**Order:** Commit 0 → 1 → (2, 3 and 4 are independent; do them in that order for a linear history) → 5 → 6 → 7 → 8 → 9.
Removal (7) comes after the frontend switch (6), so no commit leaves a frontend sending a request the backend refuses.
Nothing out of scope needs a new GitHub issue, except F6 if its optional semaphore is skipped. If implementation turns up a medium or low finding outside this list,
file it as an issue rather than widening the PR.

---

## 9. Acceptance Criteria

1. Picking a valid file or submitting a valid https link always shows the crop step. Nothing is staged until the user
   confirms. No "use as-is" path exists.
2. A file goes into the cropper with no network request. A link causes exactly one `POST /host-icons/link-preview`
   and no browser request to the link's own origin.
3. Confirm stages `{kind:'upload', file: icon.png (image/png, square, ≤256 px), previewUrl: data:image/png…}`. Save
   uploads it with the existing multipart POST. The stored icon is `source: "upload"` and square.
4. Back returns to the pick step without closing the dialog, keeps the link text, cancels any in-flight preview, and
   stages nothing. Cancel on the host form discards a confirmed crop.
5. Every preview failure shows a localized message for its `error_code`, with Try again and Back. No new error codes
   exist.
6. `POST /host-icons/link-preview`: management access only (passthrough 403), not exempt from the API budget (counted
   when it is enabled), writes nothing, `Cache-Control: no-store`, reuses `ValidateIconLink`, `GetCapped` and
   `Normalize` unchanged, parses its body with `bindSmallJSON`, answers every validator refusal with the one fixed
   message (no validator detail in any response), and answers a disconnected client with 499.
6a. An oversized `PUT /proxy-hosts/:uuid/icon` body gets `413 request_too_large`.
7. `putLink`, `iconSourceLink`, the `url` request field and the `{source:'link'}` TS variant are gone. A `source:"link"`
   PUT gets `400 icon_source_invalid`.
8. The cropper's pan and zoom work from the keyboard. Controls are labelled. `react-easy-crop` is in a lazy chunk, and
   the initial-JS gate passes.
9. All 28 locales have the new keys and the updated `linkHint`. Locale tests pass.
10. `docs/api.md`, `docs/features/app-icons.md`, `docs/features.md` and `ARCHITECTURE.md` describe the new flow. The docs site builds with
    `--strict`.
11. Definition of Done (CLAUDE.md) passes: targeted Firefox E2E for both icon specs; `scripts/local-patch-report.sh`;
    CodeQL Go/JS and Trivy (feature change) with zero high/critical; `lefthook run pre-commit`; `make lint-backend`;
    backend and frontend coverage ≥ 85%; `npm run type-check`; `go build ./...` and `npm run build`; no stray debug
    output.

---

## 10. Judgment Calls Made in This Spec (for review)

| # | Decision | Alternatives considered |
| --- | --- | --- |
| D1 | `POST /api/v1/host-icons/link-preview`, JSON body, JSON `{data_url}` response | Raw `image/png` response (breaks the shared Axios error/429 handling and still needs browser data-URL conversion because the CSP refuses `blob:`); GET with `?url=` (the URL would end up in logs) |
| D2 | Malformed preview body → `icon_link_invalid` | `icon_source_invalid` (there is no source field); generic `invalid_request` (a second code set for the UI to map) |
| D3 | Client keeps the 512 KiB / 2048 px pre-crop checks on files and adds decode and dimension checks | Dropping them because the crop output is always small (would quietly loosen the upload caps the design says stay the same) |
| D4 | `minZoom=1`, `restrictPosition`: the frame is always fully inside the image (no transparent padding). `maxZoom=4`. | Letting users zoom out to pad a wide wordmark. That brings letterboxing back, which the design set out to remove. Can be revisited if users ask. |
| D5 | Output side `min(crop width, 256)`; never upscaled | Always 256 (upscaling small crops adds no detail and only enlarges the file) |
| D6 | `useQuery` (cancel on unmount, refetch for Try again) for the preview, not `useMutation` | `useMutation` + a manual `AbortController` and a stale-result guard |
| D7 | Move `UploadPanel` into `HostIconUploadPanel.tsx` | Growing `HostIconPickerPanels.tsx` past 450 lines |
| D8 | Keep `linkUse` ("Use this image") and reuse `useThisIcon` and `common.back` | New labels such as "Next" (more translation churn for no clarity gain) |
| D9 | CSS bundled with `disableAutomaticStylesInjection` | Default `<style>` injection (works today only because the main CSP allows `'unsafe-inline'` styles) |
| D10 | CodeQL barrier row and the `ValidateIconLink` doc comment unchanged | Rewording: nothing in either describes a save |
| D11 | One fixed refusal message for every validator failure; detail logged only | Returning `err.Error()` as `putLink` did (lets management users probe the internal network) |
| D12 | Client disconnect → `c.AbortWithStatus(499)` | Returning without writing (logged as an empty 200 "success") |
| D13 | Host-icon link error mapper in `api/errorBody.ts` | A separate `utils/hostIconErrors.ts` (would split the repo's single error-code mapping home) |

## 11. Shipped State (post-implementation note)

Commits 0-9 plus one unplanned `fix:` commit (a decode-failure message regression caught live while enabling the
Commit 8 E2E suite) are landed on `feat/host-icon-import-by-link`. Supervisor-reviewed against this spec; approved
with two should-fix items, both resolved before merge:

- **F6** (unbounded link-fetch concurrency): the optional semaphore was not built. Filed as GitHub #2223 per this
  spec's own instruction, rather than left unfiled.
- **Missing abort-signal test**: `useIconLinkPreview`'s cancel-on-unmount behavior (§3.6.3, acceptance criterion 4)
  was implemented correctly but unproven; a test was added to `useHostIcon.test.tsx` asserting the captured
  `AbortSignal` is `aborted` after unmount.

Minor drift from this document, left as a record rather than corrected throughout: §3.6.3's `UploadStep` union
shipped with a `step` discriminant (not `kind`, see §3.6.2's table above); the upload/link-import unit tests
described against `HostIconPicker.test.tsx` in §3.6.2 and §6.2 actually live in `HostIconUploadPanel.test.tsx`, moved
there by Commit 2's refactor; `INPUT_CLASS` (§3.6.2) lives in `frontend/src/utils/hostIconPickerClasses.ts`, not
re-exported from `HostIconPickerPanels.tsx`, since exporting a non-component const from a component file fails this
repo's `react-refresh/only-export-components` lint rule.
