# QA Report: Send Security Event Notifications to Every Provider Type

- Branch: `fix/security-event-notifications` (10 commits on `a572a35c4`, head `782988aa4`)
- Date: 2026-12-03
- Scope: security event notifications through the shared provider delivery path (every provider type), the
  `charon_stage` access log field that records which part of a proxy host route answered a request, blocked-request
  classification by that field (notifications, Security dashboard, counters), per-kind grouping, the security
  notification settings summary, the CrowdSec box on the provider form, removal of the legacy security notification
  code, docs
- Closes: #2132
- Verdict: **PASS** after one QA fix. QA changed the return type of one internal helper to clear a gosec finding
  (QA-1) and added three unit test cases; every gate is green.

## Commits reviewed

| Commit | Subject |
| --- | --- |
| `d9391a37c` | `test: cover the CrowdSec event box on the notification provider form` |
| `ac7c071ad` | `refactor: name the security notification event kinds in one place` |
| `f19a17455` | `fix: send security event notifications to every provider type` |
| `08b353aee` | `fix: record which part of a proxy host route answered each request in the access log` |
| `3b4cd1c53` | `fix: count only Charon's own blocks as blocked requests` |
| `b2d6431ec` | `fix: send WAF, rate limit, CrowdSec and access list notifications for proxied requests` |
| `0b8a9deb6` | `fix: report security notification settings for every provider type` |
| `58c098f3e` | `fix: remove the legacy security notification code and its settings migration` |
| `56e415cba` | `fix: offer CrowdSec events on the notification provider form` |
| `782988aa4` | `docs: describe security event notifications` |

## Gates

| # | Gate | Result |
| --- | --- | --- |
| 1 | E2E rebuild (`docker-rebuild-e2e`) from the branch tree | PASS |
| 1 | `tests/settings/notifications.spec.ts` + `notifications-payload.spec.ts`, Firefox | PASS: 41 passed, 0 skipped, 0 failed |
| 1 | Security specs, `security-tests` project (Firefox): WAF, rate limit, ACL, ACL + WAF layering, WAF + rate limit, CrowdSec enforcement, management access, Security dashboard, feature toggles, real-time logs | PASS: 79 passed, 1 skipped (existing conditional skip in `system-settings-feature-toggles.spec.ts`) |
| 1 | Access log in the E2E container after the runs | `charon_stage` present on every proxy host entry: 403 `access_list` (18), 429 `rate_limit` (1), `upstream` on 200/401/502 (16); no `charon_stage` in any response header |
| 2 | `./scripts/scan-gorm-security.sh --check` | PASS: 0 critical, 0 high, 0 medium (2 informational) |
| 3 | `bash scripts/local-patch-report.sh` (fresh coverage inputs) | PASS: backend patch 98.3 % (283/288) before QA tests; the 5 uncovered lines in `security_event_notifier.go` are covered by the QA cases below (file 100 % per function) |
| 4 | CodeQL Go + JS (`lefthook run codeql`, CLI 2.27.5) | PASS: Go 1 suppressed (existing `go/cookie-secure-not-set` entry), 0 blocking; JS 0 results; parity check passed |
| 4 | Trivy image scan, `charon:local` rebuilt from the branch, CRITICAL/HIGH, repo `.trivyignore` | PASS: 0 in Alpine, `charon`, `caddy`, `crowdsec`, `cscli`, `gosu` |
| 5 | `lefthook run pre-commit` on every file the PR adds or modifies | PASS: all 13 hooks |
| 6 | `make lint-backend` (full config, gosec), run last | First run: 1 finding in this PR (QA-1, below), fixed by QA. Rerun after every QA edit: PASS, 0 issues |
| 7 | Backend coverage `scripts/go-test-coverage.sh` | PASS: line 93.3 %, statement 94.3 % (gate 87 %); 51 packages ok, 0 failures |
| 7 | Frontend coverage (`test-frontend-coverage`) | PASS: lines 92.9 %; 380 files, 4 740 tests passed, 2 todo, 0 failed |
| 8 | `npm run type-check` | PASS |
| 9 | `go build ./...`, `go vet ./...`, `npm run build` | PASS |
| 10 | `go test -race -timeout 60m ./internal/services/... ./internal/cerberus/...` | PASS: services 760 s, remotestorage, cerberus; no data race |
| 11 | Cleanup scan on added lines (`fmt.Print`, `console.log`, TODO/FIXME, `.only`, skips, commented-out code) | PASS: none |
| 12 | `markdownlint-cli2` on the 5 touched docs | PASS: 0 issues |
| 12 | `docs-site/scripts/sync-docs.sh` | PASS (80 pages synced); `zensical build --strict` not run locally (Zensical not installed); CI must confirm |

The default 10-minute `go test` timeout is too short for `./internal/services/...` under `-race` (about 13 minutes on
this host); the first run stopped at the timeout with no failing test or data race, and the rerun with `-timeout 60m`
passed.

## Tests added by QA

| File | Case | Covers |
| --- | --- | --- |
| `backend/internal/services/security_event_notifier_test.go` | `IPv4 host with port` (in `TestSecurityEventNotifier_NoticeTextFollowsFieldRules`) | IPv4 host literal keeps its canonical form without the port |
| `backend/internal/services/security_event_notifier_test.go` | `access list name is capped` | access list names are cut at `securityListNameMaxLen` |
| `backend/internal/services/log_watcher_security_notifier_test.go` | `TestSecurityEventNotifier_NotifyLogEntryUnblockedEntrySendsNothing` | an entry not counted as blocked is never notified, whatever its stage |

## Security review

- Security notices go through `NotificationService.SendExternal`, which applies the provider's box, the provider's
  enabled flag and the per-type dispatch switch. Sends run in the background with the service lifetime; the refused
  request does not wait.
- The notice text is built from fixed wording plus checked fields (client address parsed as an IP, host and list name
  filtered to an allowed character set and capped); path, query and user agent never reach a notification.
- Events of a kind no provider receives are dropped before grouping; the subscription set is cached for 5 seconds.
- `GET /api/v1/notifications/settings/security` returns `enabled` and four booleans, the same body for every role.
- The unauthenticated `POST /api/v1/security/events` intake route is removed.
- The `charon_stage` value is set by Caddy `vars` handlers and written by `log_append`; it appears only in the access
  log, never in a response header (checked live above).
- No dependency, `SECURITY.md`, `.trivyignore`, `.grype.yaml` or `audit-ci.json` change, so no suppression audit was
  triggered.

## Findings

- **QA-1 (low, CI-blocking, fixed by QA):** `make lint-backend` reported gosec G115 (integer conversion `uint64` to
  `int`) at `backend/internal/services/security_event_notifier.go:273`, in `takeBucket`, which converted the
  `ratelimit.WarnBudget.Take` grouped count to `int`. The pre-commit fast config does not run this rule, so the dev
  gates passed and CI would have failed. Fix: `takeBucket` returns the count as `uint64` unchanged; the message text
  is identical (`%d`). Re-verified with `go build`, `go vet`, the notifier and log watcher tests under `-race`, and a
  clean `make lint-backend`.

No other new findings. Already tracked: #2140 (form label linkage on the other three security boxes, low), #2141 (existing
notification doc wording, low), #2134 (existing `unparam` lint sites, outside this PR), #2137, #2138 (low, after this
PR).

Note for the orchestrator: the `go/cookie-secure-not-set` entry in `codeql-suppressions.yml` has a review date of
2026-12-05. It is outside this PR, but the CodeQL gate will start failing once it lapses.
