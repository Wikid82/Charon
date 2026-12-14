# Icon crop/pan on upload and link import

## Intent and why

The host icon picker has four sources: selfh.st library, direct upload, Lucide
symbol, and (as of PR #2220) an https image link. Both upload and link accept
an arbitrary raster image with no control over its aspect ratio. Every place
an icon is rendered (launcher tiles, the picker preview, the proxy hosts table
column, uptime cards) shows it in a square box; a non-square source today is
letterboxed into that box at display time (`object-contain`, no actual crop),
so a wide banner-shaped logo renders small with empty padding rather than
filling the square usefully.

Separately, neither upload nor link gives the user a chance to confirm they
picked the right image before it's staged — a mistyped or wrong link, or the
wrong file, is only discovered after the picker closes.

This came out of real usage: finding a square, icon-shaped PNG for a given
self-hosted app isn't always easy, and the first attempt at this (see
conversation history, PR #2220) exposed both problems at once.

**The fix:** a required crop/pan step between choosing an image (by upload or
by link) and staging it. The user sees the actual image, frames a square
region of it, and confirms. That confirmation step is deliberately the only
check-and-balance offered — there is no separate "use as-is" shortcut, even
for an already-square source, because looking at the real image and
confirming the crop *is* the confirmation.

## Goals

- Every upload and every link-sourced icon choice goes through an interactive
  square crop/pan step before it is staged in the picker.
- The crop step works identically whether the host is new (no UUID yet) or
  being edited.
- Nothing is persisted to the server until the host form itself is saved,
  matching every other icon source's existing staging behavior
  (`PendingIcon`/`applyPendingIcon`).
- A link is fetched once it's confirmed as a usable image (to drive the crop
  preview), not only at final Save as PR #2220 shipped. This is an accepted,
  deliberate change in when the SSRF-safe fetch happens (confirmed with the
  user).
- Whatever the browser crops is still validated and re-encoded by the
  server's existing `hosticon.Normalize` pipeline before storage. Cropping is
  a UX convenience, never a trust boundary.

## Non-goals

- Retroactively re-cropping or re-framing an already-saved icon. This only
  applies to a new upload or link choice made going forward.
- Cropping for the selfh.st, Lucide, or emoji sources — those aren't
  arbitrary raster images and aren't affected.
- Any change to how selfh.st or Lucide/emoji icons are chosen, previewed, or
  stored.
- Preserving PR #2220's `source: "link"` stored-request shape. See
  "Approaches" below — this design retires it.

## Anti-goals

(Would make this a failure even if it technically works.)

- Forcing an extra server round-trip for a locally-picked file before the
  user can crop it. A `File` the browser already has in hand must go
  straight into the cropper, no network call.
- Fetching the same link twice (once to preview/crop, once again at Save).
  The bytes the user cropped are what gets uploaded; the server never
  re-fetches the original URL.
- Any weakening of the SSRF protections already built for link fetching
  (`security.ValidateIconLink`, the SSRF-safe client, the size cap). The new
  endpoint this adds reuses them exactly, it does not reimplement them.

## Constraints

- The crop output is always square (1:1). This matches every display
  context in the app (all are fixed-size square boxes) and eliminates the
  letterboxing problem for every icon cropped from here on.
- A link preview requires a backend round-trip regardless of the target
  server's CORS policy: the browser cannot read pixel data from a
  cross-origin image into a canvas without the source opting in via CORS
  headers, which most logo/favicon hosts won't send. Charon's own backend
  must fetch the bytes and hand them back same-origin.
- The existing per-source size/type caps are unchanged: 512 KiB raw download
  cap, PNG/JPEG/WebP only (sniffed, never by filename or header), decided by
  `hosticon.Normalize`.
- Icons render at at most 64px anywhere in the app today (the launcher's own
  tiles). `hosticon.Normalize` already caps stored output at 256px per side.
  There is no case in this app where cropping from a higher-resolution
  source than that would visibly matter, so the preview the user crops from
  can safely *be* the already-normalized, already-capped 256px canonical PNG
  — not the raw original bytes.

## Approaches

**A. Crop always happens, and it replaces PR #2220's link-save-as-is path
entirely.** A file or link always goes through the crop step; the result is
always submitted as a normal cropped-image upload. `source: "link"` as a
distinct stored/request shape is retired — a link, once cropped, is
indistinguishable from an upload. The now-dead `putLink` handler,
`ValidateIconLink`'s only caller, and `iconSourceLink` go away with it.

**B. Crop is additive, link-save-as-is stays as a fast path.** PR #2220's
link flow is untouched; a second, explicit action opts into fetch-then-crop.
Keeps both mechanisms, but means two visibly different ways to add a link
icon, and the confirmation guarantee only holds for whichever one someone
remembers to use.

**Decided: Approach A.** The user confirmed explicitly: crop always happens,
even for an already-correct image, because looking at it and confirming the
crop is the point. Approach B's opt-in path would make that guarantee
unreliable and isn't worth the extra UI surface.

**Sequencing:** PR #2220 (`feat/host-icon-import-by-link`) is still open and
unmerged as of this design. This work lands as more commits on that same
branch/PR, before it ever merges — not as a follow-up PR reverting shipped
behavior. `source: "link"` never reached a stored row (every link-sourced
icon was already persisted as plain `IconSourceUpload` even before this
design), so there is no data migration or back-compat concern either way;
the sequencing only affects how the commits and PR description are framed,
not the code.

## Decided design

**Flow, both entry points:**

1. User picks a file, or pastes and the link looks like a plausible https
   URL (same client-side empty/non-https checks PR #2220 already built,
   kept as-is — they still fire before any network call for a link).
2. The picker's Upload tab swaps from "pick a source" to a crop/pan step,
   in place, within the same dialog (not a new modal):
   - **File:** the browser reads it locally (as today, via `FileReader`) and
     hands it straight to the cropper. No network call.
   - **Link:** the browser calls the new preview endpoint (below). While
     that's in flight, the crop step shows a loading state. On failure, it
     shows the same error-code-driven messaging the rest of the icon flow
     already uses (`icon_link_invalid`, `icon_download_failed`,
     `icon_too_large`, `icon_type_unsupported`, `icon_image_invalid`,
     `icon_dimensions_too_large` — this is the first point any of these can
     surface for a link, instead of only after Save) and lets the user
     retry the link or go back and pick a file instead.
3. The user drags to pan and adjusts zoom within a fixed 1:1 crop frame.
4. Confirming re-encodes the framed square to a PNG client-side (canvas) and
   stages it as a normal `kind: 'upload'` `PendingIcon` (see
   `HostIconPicker.tsx`) — a cropped link is staged exactly like a cropped
   file from here on; there is no `kind: 'set', request.source: 'link'`
   anymore. The existing preview-on-the-form-row, Cancel-discards-everything,
   and icon-retry-after-save behaviors all keep working unchanged, since
   they already operate on `kind: 'upload'` for any cropped result.
5. A "back" action from the crop step returns to "pick a source" without
   closing the whole dialog (goes back to step 1, discarding whatever was
   fetched/read for the abandoned attempt).

**New backend endpoint** (exact route path and response shape are left to
the implementer): validates and fetches a link's bytes for preview, without
storing anything. Reuses `security.ValidateIconLink` and `hosticon.GetCapped`
exactly as `putLink` does today, then runs the result through the existing
`hosticon.Normalize` (same decode/dimension/re-encode pipeline every other
image source already goes through), and returns the resulting canonical PNG
bytes to the browser. Every existing `Normalize` failure mode maps to the
same error codes already defined for upload/link failures — no new error
taxonomy.

This endpoint performs a live outbound fetch per call and must stay under
the existing management API rate budget (unlike `GET
/auth/host-icons/:uuid`, which PR #2219 exempted because it's a repeated,
no-network, access-checked read of already-stored bytes — this is the
opposite: a fresh SSRF-surface network call per request, and must remain
rate-limited).

**Retired:** `putLink`, `security.ValidateIconLink`'s only caller, the
`iconSourceLink`/`"link"` request source, and their tests — all removed,
replaced by the flow above. `docs/api.md`'s "Link icons" section is rewritten
to describe the new preview-then-upload shape instead of a stored `source:
"link"` request.

**Crop UI implementation (builder's call, recommended default):** an
existing, small, widely-used crop library (`react-easy-crop` or equivalent)
rather than hand-rolled drag/zoom math, consistent with this repo's
leverage-over-custom convention. A 1:1 fixed aspect ratio, pannable and
zoomable, confirm/back actions matching the flow above.

## What's left to the builder

- Exact route, method, and request/response shape of the new link-preview
  endpoint (JSON+base64 vs. raw binary response; whether it needs a request
  body validation struct of its own or reuses an existing one).
- Exact crop library choice and its integration details (dependency version,
  bundle size check, accessibility of its drag/zoom controls — keyboard
  support matters here, consistent with the rest of this app).
- Exact UI copy for the crop step's loading/error/back states, following
  this repo's i18n conventions (all 28 locales, 5 fully-maintained for
  parity).
- Full test plan: backend unit tests for the new endpoint (mirroring the
  removed `putLink` tests' coverage of validation/size/type/dimension
  failures, now against the preview endpoint instead), frontend component
  tests for the crop step's states, and E2E coverage replacing
  `tests/core/proxy-host-icon-link.spec.ts`'s now-outdated assumptions (it
  currently asserts a `{source:"link", url}` PUT body, which no longer
  exists after this change).
- Whether the crop library needs a production bundle-size check against this
  repo's existing frontend build budget.
