# QA Report: Pass-Through App Launcher, Proxy Host Icons and Redirect Fix

- Branch: `feat/passthrough-launcher-2201` (15 commits on `development`, head `f3f1cc38b`)
- Date: 2026-12-07
- Spec: `docs/plans/current_spec.md` (GitHub #2201, #2202; R1-R17, D1-D15)
- Scope: pass-through redirect fix, app launcher landing page, four-source proxy host icons (selfh.st, upload,
  Lucide, emoji) normalized to PNG on the server, host icon on uptime monitor cards, new pass-through accounts
  start with no apps granted.

## Verdict

**Ready for PR into `development`.** Every Definition of Done gate passes after the in-tree fixes listed below.
QA found and fixed two failing tests, one stale E2E fixture and two blocking CodeQL findings, and added tests to
cover icon error paths. Nothing needs to go back to a dev agent. All QA changes are left uncommitted.

## Gate Results

| # | Gate | Result |
| --- | --- | --- |
| 0 | E2E image rebuild (`docker-rebuild-e2e`) | Rebuilt. The old image predated `5c46bc552` and `f3f1cc38b`. |
| 1 | Playwright, `--project=firefox`: `passthrough-launcher`, `proxy-host-icon`, `proxy-host-forward-auth`, `uptime-monitoring`, `user-lifecycle` | Pass after fix F1. `proxy-host-forward-auth.spec.ts` 13/13 on rerun. No `test.fixme` or `.skip` left in the feature specs. |
| 1.5 | GORM scan (`scan-gorm-security.sh --check`) | Pass. 0 CRITICAL, 0 HIGH, 0 MEDIUM. One INFO about `ProxyHostIcon.ProxyHostID` is a false positive: the column already has `uniqueIndex`. |
| 2 | Local patch coverage (`local-patch-report.sh`) | Pass. Overall 93.8%, backend 94.2%, frontend 92.8%. The first run used Dec 6 coverage inputs, so it was rerun after fresh coverage (see note N1). |
| 3 | CodeQL Go + JS (`lefthook run codeql`) | Pass after fix F4. 0 blocking. One existing suppressed entry (`go/cookie-secure-not-set`, documented). |
| 3 | Trivy image scan (HIGH/CRITICAL, `charon:local`) | Pass. 0 with `.trivyignore`. Unsuppressed: only CVE-2026-116587 (go-jose, bundled Caddy), already in SECURITY.md. See note N2. |
| 3 | govulncheck (new deps `golang.org/x/image v0.48.0`, `github.com/rivo/uniseg v0.4.7`) | No vulnerabilities found. |
| 4 | `lefthook run pre-commit --all-files` | 23/23 hooks pass. Semgrep: 361 rules, 557 files, 0 findings. |
| 5 | `make lint-backend` (full config, gosec on all files), run last | 0 issues. `agent/` and `plugins/` are unchanged. |
| 6 | Backend coverage (`go-test-coverage.sh`) | 94.3% statements (gate 87%). 0 failures. |
| 6 | Frontend coverage (`frontend-test-coverage.sh`) | 93.13% lines (gate 85%). 5058 passed, 0 failed, 2 todo. Passes after fixes F2 and F3. |
| 7 | `npm run type-check` | Pass. |
| 8 | `go build ./...`, `npm run build` | Pass. The postbuild bundle gate passes and finds 14 initial files. |
| 9 | Failing tests | None remaining. |
| 10 | Debug leftovers in the diff | None (`console.log`, `fmt.Print`, `debugger`, `.only` all absent). |

## Fixes Made In-Tree by QA

| ID | File | What and why |
| --- | --- | --- |
| F1 | `tests/core/proxy-host-forward-auth.spec.ts` | **Stale E2E fixture (would fail CI).** R4 (`a6fe1f236`) correctly makes new pass-through users start in `deny_all` with no hosts. The gateway spec still assumed the old `allow_all` default, so "a valid gateway cookie reaches the upstream" got 403 and the serial describe skipped the remaining 7 scenarios. The setup now sets `allow_all` explicitly through `PUT /users/:id/permissions` after creating the user, and the header comments are updated. Product behavior is unchanged. |
| F2 | `frontend/src/pages/__tests__/Security.enforcement.test.tsx` | **Test that depends on the host it runs on.** The Security page renders `ForwardAuthCard`, but the test never mocked `api/forwardAuth`, so the status request left jsdom for a real `http://localhost:80`. On this host the live dev Charon answers there with 200 HTML, which became the card's `data`, so `data.problems.length` threw. In CI nothing listens on that port, so the test passed there only by luck. The test now mocks `getForwardAuthStatus`. This bug predates the branch, and none of the code involved changed in this PR. |
| F3 | `frontend/src/components/__tests__/HostIconPicker.test.tsx` | **Flaky test in new code.** "stages a valid image as a pending upload" asserted `onPendingChange` right after `user.upload`, but the preview is read with async `FileReader` (`5c46bc552`). It failed in one of two full-suite runs. The assertion is now wrapped in `waitFor`. |
| F4a | `backend/internal/services/proxyhost_service.go` (`DeleteSnapshot`) | **CodeQL `go/useless-assignment-to-field` (blocking in the local gate).** This was a false positive, since `before = snap` reads the field. The icon is now read into a local variable and assigned to `before.Icon` after the delete. Behavior is the same, the data flow is clearer, and the existing snapshot and icon tests still pass. |
| F4b | `frontend/scripts/check-initial-chunks.mjs` (+ test) | **CodeQL `js/bad-tag-filter` (blocking).** The tag regexes missed upper-case `<SCRIPT>`/`<LINK>`. The bundle gate only parses Vite's own `index.html` and is not a sanitizer, but tag and attribute names are case-insensitive in HTML. Added the `i` flag to the tag and attribute patterns, plus a test case with upper-case tags. |
| T1 | `backend/internal/services/host_restore_icon_failure_test.go` (new) | Storage-failure tests for the icon steps of `DeleteSnapshot`, `RemoveCreated` and `ReinsertDeleted` (icon read, icon delete, location insert, icon re-insert). They check that each failure rolls back. |
| T2 | `backend/internal/api/handlers/host_icon_handler_errors_test.go` (new) | Malformed PUT JSON, empty upload, storage errors on save, delete, serve and host lookup (500 without storage detail), a pass-through caller with no user row (404), and the `respondIconError` mappings for host-gone, size and unknown errors. |
| T3 | `backend/internal/hosticon/normalize_test.go` | Covers the portrait branch of `scaleToFit` (128x512 becomes 64x256). |

## Security Review

- **Icon pipeline:** The type is decided by content sniffing (PNG/JPEG/WebP only). The header must agree with
  the sniffed type, dimensions are checked before the full decode, and decodes are bounded by a semaphore. Every
  image is re-encoded to PNG, so SVG and polyglots are never stored or served. The served icon has
  `X-Content-Type-Options: nosniff`, `Content-Security-Policy: default-src 'none'; sandbox`, `Cache-Control:
  private`, and a body of `image/png` bytes only.
- **Upload limits:** `http.MaxBytesReader` caps the body before multipart parsing, the file is checked against
  512 KiB, and temporary multipart files are always removed.
- **Access control:** Management icon routes are on the management group, so pass-through accounts are refused.
  `/auth/host-icons/:uuid` returns the same 404 for an unknown host, a host the caller is not granted, a disabled
  host, a missing icon and a glyph icon, so it reveals nothing. The launcher lists only enabled, granted hosts and
  builds URLs from the stored domain, skipping wildcard domains.
- **IDs:** Icon rows never serialize (`json:"-"`). Responses carry the proxy host UUID only.
- **Frontend:** No `dangerouslySetInnerHTML`. Emoji and Lucide icons render as React text and components. The one
  new `target="_blank"` link has `rel="noopener noreferrer"`.
- **Gotify token review:** Not applicable. No notification code, logs or fixtures in this diff contain tokens.
- **SECURITY.md Known Vulnerabilities:** Nothing in this PR reintroduces or overlaps the listed items (go-jose
  in bundled Caddy, Alpine SQLite CLI, BusyBox). The PR adds no Alpine packages and does not touch Caddy's JOSE
  use. The two new Go modules have no known vulnerabilities. No suppression files were changed, so the mandatory
  suppression audit is not triggered.

## Notes (non-blocking)

- **N1, stale patch-coverage inputs:** `local-patch-report.sh` reads whatever `backend/coverage.txt` and
  `frontend/coverage/lcov.info` exist. Its first run used Dec 6 files and reported only 164 changed lines.
  Also, `frontend-test-coverage.sh` does not refresh `lcov.info` when any test fails, so a failing run silently
  leaves stale data. Always run both coverage scripts before the preflight.
- **N2, local Trivy snap:** The snap-packaged `trivy` cannot read `/projects/Charon/.trivyignore` (snap
  confinement) and silently ignores it. That makes a suppressed CVE look new. Copy the ignore file under `$HOME`
  or use the containerized Trivy. Also, local Trivy (DB refreshed today) no longer reports CVE-2026-116585 or
  CVE-2026-116586, and does not report the SQLite or BusyBox IDs. Unsuppressed Grype still reports SQLite,
  BusyBox and `GHSA-mgcc-cww5-fp2q`, but not the two go-jose panics either. The 2026-12-04 correction in
  `.trivyignore` explains why those were re-added, so nothing was changed here. The next scheduled suppression
  audit should re-check them.
- **N3, unreachable check:** In `hosticon.checkDimensions`, the `w*h > MaxSourcePixels` branch cannot fire while
  `MaxSourcePixels == MaxSourceSide²`. It is harmless defense in depth if the constants diverge, so it was left
  as is.
- **N4, remaining patch gaps:** These are mostly unreachable error branches: the PNG encode failure, the
  sniff/decoder format mismatch, selfh.st index and network error branches in `library.go`, and the
  `testdb.go` helper. Patch coverage is well above the gate.
