# QA Report: Proxy Host Icon Crop/Pan Step and Link Preview

- Branch: `feat/host-icon-import-by-link` (21 commits on `development`, base `5b282d309`, head `4dd5368e5`)
- Date: 2026-12-08
- Scope: mandatory crop/pan step for upload and https-link icon sources, new `POST /api/v1/host-icons/link-preview`
  endpoint, new frontend dependency `react-easy-crop@6.2.5`
- Verdict: **PASS**. All Definition of Done gates pass. The three blockers found during QA (B1-B3) are fixed and
  verified. Nothing is outstanding.

## Gate Results

| # | Gate | Result | Evidence |
|---|---|---|---|
| 1 | Playwright E2E (firefox) | PASS | E2E image rebuilt at HEAD first. `tests/core/proxy-host-icon-link.spec.ts` + `tests/core/proxy-host-icon.spec.ts`: 25 passed, 0 skipped, 0 failed. The later commits (`f02b59e1c`, `4dd5368e5`) change only a backend route-policy map and Go tests, so the E2E run still applies |
| 1.5 | GORM security scan | SKIPPED (valid) | The diff from `5b282d309` touches no `backend/internal/models/**`, migrations or GORM queries |
| 2 | Local patch coverage preflight | PASS | Overall 191/191 (100%), backend 53/53, frontend 138/138 |
| 3a | CodeQL Go + JS (`lefthook run codeql`) | PASS | Go: 1 result, pre-existing and suppressed (`auth_handler.go:210`, review by 2027-01-01). JS: 0 |
| 3b | Trivy (`charon:local` at HEAD, HIGH/CRITICAL, vuln + secret) | PASS | 0 findings |
| 3c | `npm audit --omit=dev` | PASS | 0 vulnerabilities, includes `react-easy-crop@6.2.5` |
| 4 | `lefthook run pre-commit --all-files` | PASS | 23/23 hooks passed, semgrep 0 findings |
| 5 | `make lint-backend` (full config, gosec on all files incl. tests) | PASS | Re-run at `4dd5368e5`: `0 issues.` `agent/`, `plugins/` untouched |
| 6a | Backend coverage (`scripts/go-test-coverage.sh`) | PASS | Exit 0 at `4dd5368e5`. Line 93.3%, statement 94.4% (gate 87%). Zero failures, no data races. `internal/api/routes` passed under `-race` in 264 s while `make lint-backend` ran alongside, the same load that exposed B3 |
| 6b | Frontend coverage (`scripts/frontend-test-coverage.sh`) | PASS | Exit 0. 411 files / 5125 tests passed (2 todo). Lines 93.2% |
| 7 | `npm run type-check` | PASS | |
| 8 | Build (`go build ./...`, `npm run build`) | PASS | |
| 9 | Zero test failures | PASS | Backend and frontend suites fully green |
| 10 | Cleanup | PASS | No debug prints, `.only`/`.skip`, or commented-out code in the branch diff |

## Resolved Findings

- **B1 (HIGH)**: the new link-preview route was missing from the credential route inventory. Fixed in `f02b59e1c`
  (`backend/internal/api/middleware/credential_routes.go:128`, `CredentialAPIKeyOK`, consistent with the other
  host-icon routes).
- **B2 (MEDIUM)**: `HostIconHandler.Put` and `HostIconHandler.PreviewLink` were missing from `bindHandlerMethods`.
  Fixed in `f02b59e1c` (`backend/internal/api/routes/request_errors_routes_test.go:46`).
- **B3 (MEDIUM, existed before this branch)**: an intermittent data race. About 82 route tests passed a
  never-cancelled `context.Background()` to `Register`/`RegisterWithDeps`. That left `applyInitialCaddyConfig`
  goroutines running, and when they timed out they wrote into later tests' captured logger buffers. Fixed in
  `4dd5368e5`: every such call now passes `t.Context()`, and the Cerberus switch-warning tests now use the package's
  `isolatedMemoryDSN` helper. No `Register(context.Background()` call sites remain. The remaining
  `context.Background()` uses in the package are cancelled contexts or synchronous calls.

## Security Review Notes (non-blocking)

- Link preview validates the URL (`security.ValidateIconLink`), fetches through `network.NewSafeHTTPClient` with a
  10 s timeout, and returns one generic refusal message. The validator's detail is only logged, through
  `util.SanitizeForLog`.
- The missing fetch-concurrency limit (supervisor finding F6) is tracked in GitHub #2223.
- No Gotify tokens or token-bearing URLs in the branch diff, tests, or docs.
- No suppression files changed, so no suppression audit was required.
