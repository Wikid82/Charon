# QA Report: Keep Notification Providers Enabled Across Restarts and Finish Sends After the Request

- Branch: `fix/notification-delivery` (7 commits on `380466aaa`, head `b3dbe48ea`)
- Date: 2026-12-03
- Scope: one shared list of supported provider types, start-up and post-restore reconciliation that keeps supported
  providers' `enabled` setting (and repairs rows the earlier start-up disable switched off), sends detached from the
  request context but stopped at shutdown, Web Push not counting a cancelled send as a failure plus a 3-minute fan-out
  limit, `cert_expiry` events dispatched to providers with certificate events, removal of the dead security
  notification settings write path (backend and frontend), docs
- Closes: #2103, #2104, #2101
- Verdict: **PASS**. Every gate is green. QA made no code changes.

## Commits reviewed

| Commit | Subject |
| --- | --- |
| `6f40c3df8` | `refactor: share one list of notification provider types` |
| `2473ac766` | `fix: keep notification providers enabled across restarts` |
| `90f56c114` | `fix: finish notification sends after the request that started them` |
| `be1922159` | `fix: send certificate expiry notifications to providers with certificate events` |
| `28e9e94fe` | `refactor: remove the unused security notification settings write path` |
| `a08bc154b` | `refactor: remove unused security notification settings hooks` |
| `b3dbe48ea` | `docs: describe notification delivery across restarts and page actions` |

No subject carries a `(security)` scope, a `!` marker or a `BREAKING CHANGE` footer.

## Gates

| # | Gate | Result |
| --- | --- | --- |
| 0 | E2E image rebuild (`docker-rebuild-e2e`) | Done. The running image predated the commits, so it was rebuilt from `b3dbe48ea` first |
| 1 | Playwright, firefox: `tests/settings/notifications.spec.ts`, `tests/settings/notifications-payload.spec.ts` | PASS, 38/38, 0 flaky (matches the pre-change baseline) |
| 1.5 | GORM scan `./scripts/scan-gorm-security.sh --check` | PASS, 0 critical, 0 high, 0 medium, 2 info (missing FK index suggestions in `models/user.go`, not in this PR) |
| 2 | Local patch report (`origin/development...HEAD`) | PASS, overall/backend 96.4% (132/137), frontend 0 changed lines. Uncovered: `notification_service.go` 180-181 (exported wrapper, covered from the handlers package), 359 (defensive branch); `notification_provider_states.go` 125-126 (negative branch of `absDuration`) |
| 3a | CodeQL Go + JS (`lefthook run codeql`, CLI 2.27.5) | PASS. Go: 1 pre-existing suppressed result (`auth_handler.go`, not in this PR). JS: 0 results |
| 3b | Trivy filesystem (CRITICAL,HIGH) | PASS for tracked files: `backend/go.mod`, `frontend/package-lock.json` and the rest of the tree 0. Hits only in untracked, gitignored paths (see findings) |
| 3c | Trivy image `charon:local` (CRITICAL,HIGH) | PASS under repo policy: `app/charon` 0; 1 HIGH in the bundled `caddy` binary (go-jose CVE-2026-116587, no fixed version), already in `.trivyignore`, not introduced here |
| 4 | `lefthook run pre-commit` over every file the PR adds or modifies | PASS, 11/11 hooks ran (semgrep 0 findings, golangci-lint-fast, go vet, tsc, eslint, markdownlint) |
| 5 | `make lint-backend` (full config, gosec on all files), run last | PASS, 0 issues. The three `unparam` findings tracked in #2134 do not reproduce (`unparam` is not enabled in `backend/.golangci.yml`). `agent/` not changed |
| 6 | Coverage | PASS. Backend 94.3% statements / 93.3% lines (gate 87% lines). Frontend 92.9% lines, 92.04% statements, 86.89% branches |
| 7 | `npm run type-check` | PASS |
| 8 | `go build ./...`, `npm run build` | PASS |
| 9 | Full suites | PASS. All backend packages under `-race` (coverage script, 30m timeout; `internal/services` 855s, `internal/api/handlers` 962s, no data races). Frontend 380 files, 4738 tests, 0 failures. New send-lifecycle, reconciliation and `cert_expiry` tests re-run `-race -count=10 -shuffle=on`; new handler and route tests `-race -count=5`: all pass |
| 10 | Clean-up scan of the PR diff (debug prints, `console.log`, commented code, TODOs) | PASS, none found |

Gotify token review: PASS. New fixtures use placeholder values only (`token-value`, `...-token` webhook paths), no
token appears in a URL query string, log field or docs example, and the 410 endpoint test sends the token only in a
request body.

## Review notes

- Shutdown: `WithLifetime(ctx)` receives `appCtx` from `cmd/api/main.go`, which `appCancel()` ends at shutdown, so
  detached sends stop with the server. `context.AfterFunc` registration is released once every send of a
  `SendExternal` call has finished, so no registration outlives its sends.
- Each send has its own 60 s limit; Web Push sends share a 3-minute limit per provider, and subscriptions not reached
  are skipped without a failure count. `context.Canceled` no longer counts toward pruning; a deadline still does.
- Reconciliation runs in one transaction, matches the earlier start-up disable only by its exact `migration_error`
  text plus `updated_at`/`last_migrated_at` within 2 s, and logs each re-enabled provider at Warn. The trade-off that an
  admin disable at the same moment cannot be told apart is pinned by a test and disclosed in
  `docs/features/notifications.md` ("After Updating Charon").
- The removed security notification settings endpoint still answers 410 Gone (new
  `security_notifications_gone_test.go`).
- Docs claim that certificate expiry messages repeat daily matches the 24 h ticker in
  `CertificateService` and both expired and expiring-soon paths.

## Findings outside this PR

| Severity | Finding | Suggested action |
| --- | --- | --- |
| Low | Stale worktree checkouts under `.claude/worktrees/` (`fix-banner-image`, `fix-renovate-gin-lookup`) still hold old lockfiles (7 + 17 HIGH each) and a copy of the local Hecate CA key, which add noise to Trivy filesystem scans. Untracked; not in git. Also flagged in the previous QA report. | Remove them locally, or add `.claude/worktrees` to the Trivy skill's skip list. |
| Low | The Trivy filesystem skill reports `backend/internal/api/routes/keys/hecate-ca.key` (untracked, gitignored local dev key) even though the path is listed in `.trivyignore`, so the skill exits non-zero on a clean tree. | Make the skill honour `.trivyignore` for secret paths, or skip the path explicitly. |
| Low | `scripts/pre-commit-hooks/codeql-js-scan.sh` deletes `test-results/` and `frontend/coverage/`, which removes the patch report artifacts and frontend coverage when run after them. | Have the scan exclude those paths through the CodeQL config instead of deleting them, or document the run order. |
| Info | Plain `go test -race ./internal/services/... ./internal/api/handlers/...` hits the stock 10 m timeout locally (no hang: tests running at the deadline had run 0 s). The coverage script already uses 30 m. | Use `-timeout=30m` for manual race runs, or add it to `make test-race`. |
| Info | `codeql-suppressions.yml` entry for `go/cookie-secure-not-set` has a review date of 2026-12-05. | Re-review on schedule. |
