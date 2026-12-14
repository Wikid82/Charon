# QA Report: Duplicate Proxy Host

- Branch: `feat/duplicate-proxy-host` (8 commits on `origin/development`, head `4b13dc010`)
- Date: 2026-12-10
- Scope: new `POST /api/v1/proxy-hosts/:uuid/duplicate` endpoint, Duplicate action in the proxy host list, docs, plus the background-goroutine lifecycle fix (commits 7 and 8)
- Verdict: **NOT READY**. Two blocking items: the CodeQL JS findings gate fails, and the local patch coverage preflight is below its strict 90% overall threshold.

## Definition of Done results

| # | Gate | Result | Detail |
|---|---|---|---|
| 1 | Targeted E2E (`tests/core/proxy-host-duplicate.spec.ts`, firefox) | PASS | 9/9 (setup + E-1..E-8), after rebuilding the E2E image on head `4b13dc010` |
| 1.5 | GORM security scan (`--check`) | PASS | 0 critical, 0 high, 0 medium, 3 info (missing FK index suggestions, including `ProxyHostIcon.ProxyHostID`) |
| 2 | Local patch coverage preflight | **FAIL** | Overall 88.6% vs 90.0% strict threshold. Backend 87.6% (pass, 85), frontend 100%, agent n/a |
| 3a | CodeQL Go | PASS | 1 result, suppressed by an existing reviewed exception; 0 blocking |
| 3b | CodeQL JS | **FAIL** | 1 blocking: `js/automatic-semicolon-insertion` at `frontend/src/api/proxyHosts.ts:273` (see F-1) |
| 3c | Trivy fs (vuln, secret, misconfig; HIGH and CRITICAL) | PASS for this branch | 0 vulns in `backend/go.mod`, `frontend/package-lock.json`, `agent/go.mod`, `plugins/powerdns/go.mod`. Other hits are local-only or pre-existing (see "Informational") |
| 4 | `lefthook run pre-commit --all-files` | PASS | 23/23 hooks, including semgrep, golangci-lint-fast, locales lint, current-spec citation guard. Tree unchanged afterwards |
| 5 | `make lint-backend` (full config with gosec) | PASS | 0 issues. `agent/` and `plugins/` unchanged, so `lint-agent`/`lint-plugins` not required |
| 6a | Backend coverage (`scripts/go-test-coverage.sh`), full suite | PASS | All 54 packages ok, 0 failures. Statement 94.3%, line 93.3% (gate 87%) |
| 6b | Frontend coverage (`scripts/frontend-test-coverage.sh`), full suite | PASS | 419 files, 5219 passed, 2 todo, 0 failures. Lines 93.28%, statements 92.09%, branches 87.22% |
| 7 | `npm run type-check` | PASS | |
| 8 | Builds (`go build ./...`, `npm run build`) | PASS | Chunk check passed |
| 9 | Full test suites | PASS | No failing tests anywhere, pre-existing or new |
| 10 | Cleanup | PASS with one note | No `fmt.Print`, `console.log`, `debugger`, `.only`, skips or TODOs added. One unreachable branch (F-3) |

## Blocking findings

### F-1: CodeQL JS gate fails on `frontend/src/api/proxyHosts.ts` (caused by this branch)

- Rule `js/automatic-semicolon-insertion` (note level), reported at line 273: "90% of all statements in the enclosing script have an explicit semicolon".
- The flagged code (`bulkUpdateGroup`, lines 264-273) predates this branch. The branch added 13 statements with semicolons (97 to 110), which pushed the file over the rule's 90% threshold. The local gate (`scripts/pre-commit-hooks/codeql-check-findings.sh`) is the shared findings gate used by CI (parity check confirms), so CI will block too.
- Fix: make the file consistent. Add `;` at line 142 (`const url = ...`), line 271 (`);`), line 272 (`return data;`) and line 273 (`};`, the closing brace of the `bulkUpdateGroup` arrow const). Re-run `lefthook run codeql`.

### F-2: Patch coverage below the strict local threshold

Overall changed lines: 421, covered 373 (88.6%). Reaching 90% needs about 6 more covered lines (or fewer uncovered lines). Uncovered changed lines:

| File | Lines | What is uncovered |
|---|---|---|
| `backend/internal/services/proxyhost_duplicate.go` (83.9%, 30 lines) | 71 | `continue` on an empty entry in `validateDuplicateSource` (source `domain_names` with a blank entry, e.g. `"a.example, ,b.example"`) |
| | 89 | Same `continue` in `placeholderDomains` |
| | 165-166 | `copyHostPermissions`: `user_permitted_hosts` table absent |
| | 169-170 | `copyHostPermissions`: Find error |
| | 178-179 | `copyHostPermissions`: Create error |
| | 201-202 | Non-`errPlaceholderTooLong` error from `placeholderDomains`: unreachable, see F-3 |
| | 205-206 | `routeClaimFree` error in `chooseDuplicateDomains` |
| | 245-246 | Locked re-read error (source deleted between preflight and lock; `duplicatePreflightHook` can delete it) |
| | 266-267, 269-270 | `AllDefaultColumns` / `CreateKeepingSent` error for the host |
| | 274-275, 279-280 | Same for locations (source must have locations) |
| | 285-286 | `readHostIcon` error |
| | 291-292, 294-295 | Icon `AllDefaultColumns` / `CreateKeepingSent` error (source must have an icon) |
| | 299-300 | `copyHostPermissions` error propagated |
| `backend/internal/api/handlers/proxy_host_duplicate.go` (91.9%) | 73-75 | `GetByUUID` failure after a successful duplicate (500 path) |
| `backend/internal/services/host_restore.go` (60%) | 181-182 | `deleteHostPermissions` error in `RemoveCreated` |
| | 316-317 | `deleteHostPermissions` Delete error |
| `backend/internal/api/routes/migrate.go` (69.2%) | 35-36 | `AutoMigrate` error return |
| | 40-41 | `keepManagementCountryListsExcludingLocal` error return |
| `backend/internal/services/security_service.go` (80%) | 302-303 | Synchronous `persistAuditWithRetry` error after a failed enqueue |
| | 319 | `tryEnqueueAudit` `default:` (queue full) |
| `backend/internal/services/uptime_service.go` (88.2%) | 903, 908 | Bodies of `GoCheckMonitor` and `GoSyncAndCheckForHost` (handler tests use a fake `hostMonitorSync`, so the real wrappers never run) |
| `backend/internal/api/handlers/remote_server_handler.go` (75%) | 149 | Warn log when `SyncMonitorForRemoteServer` fails inside `uptimeService.Go` |
| `backend/internal/api/routes/routes.go` (98%) | 1094 | `bootstrapUptime` returning on `ctx.Done()` before the 30 s delay |

Cheapest route to 90%: remove the dead branch (F-3), cover the handler 500 path (3 lines), the two `GoCheckMonitor`/`GoSyncAndCheckForHost` bodies, the blank-entry `continue`s, and the `copyHostPermissions` error paths (a GORM callback that fails on `user_permitted_hosts` or a dropped table covers several lines at once). Codecov's CI patch target is 87% ±1%, so CI would pass at 88.6%, but the local strict gate exits 1.

## Non-blocking notes

### F-3: Unreachable branch in `chooseDuplicateDomains`

`backend/internal/services/proxyhost_duplicate.go:200-202`: `placeholderDomains` only returns `nil` or `errPlaceholderTooLong`, and the `errors.Is` check above already handles the latter, so `if err != nil { return "", err }` can never run. Per CLAUDE.md "CLEAN", remove it (or fold it into the `errors.Is` branch). This also removes 2 uncovered lines from F-2.

### Security review of the new endpoint

- Mounted on the `management` group like Create, and classified `CredentialSessionOnly` in `credential_routes.go` (API keys refused), which fits an action that copies raw config and per-user permissions.
- Runs the same `checkHostWrite` gate as Create with `excludeID = 0`, so a non-admin cannot copy admin-only fields (advanced config, DNS provider): `ensureAdminOnlyFieldsUnchanged` compares against a zero stored row.
- Single write-locked transaction, re-read under lock with a forward-name equality check against the DNS preflight (TOCTOU guarded), copy is always disabled, and apply failure removes the copy through `RemoveCreated`.
- Error texts name no stored domain values. No secrets, tokens or Gotify values in the new docs, tests or API examples.
- No new security findings.

### Informational (not caused by this branch, no action for this PR)

- `backend/internal/api/routes/keys/hecate-ca.key`: Trivy secret hit on an untracked, git-ignored file dated 2026-04-27 (a leftover from an old local run, not regenerated by today's suite). Not shipped. The owner may delete it locally.
- `agent/Dockerfile` DS-0002 (no `USER`): pre-existing and documented in the Dockerfile as a deliberate design. `agent/` is untouched here.
- `.claude/worktrees/fix-banner-image` and `fix-renovate-gin-lookup` are stale local worktrees with older `go.mod`/lockfiles (7 and 17 HIGH vulns). They are not part of this branch and not tracked. Removing them would keep future local Trivy runs clean.
- Already-filed follow-ups acknowledged, not re-filed: #2235, #2236, #2240.

## Commands run (all foreground)

`scripts/go-test-coverage.sh`, `scripts/frontend-test-coverage.sh`, `scripts/local-patch-report.sh`, `scripts/scan-gorm-security.sh --check`, `make lint-backend`, `lefthook run pre-commit --all-files`, `lefthook run codeql`, `skill-runner.sh security-scan-trivy vuln,secret,misconfig` (HIGH, CRITICAL), `npm run type-check`, `go build ./...`, `npm run build`, `skill-runner.sh docker-rebuild-e2e`, `npx playwright test tests/core/proxy-host-duplicate.spec.ts --project=firefox`.
