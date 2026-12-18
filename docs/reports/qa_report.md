# QA Report: Pinglet Notification Provider

- **Branch:** `feat/pinglet` (12 commits on top of `development`, `a3dc3abfb..0e264cb12`)
- **Spec:** `docs/plans/pinglet_provider_spec.md` (§5 security, §6 test plan, §9 gates, §13 notes)
- **Date:** 2026-12-18
- **Verdict:** **Pass for code, tests, lint and static security.** Merge still waits on the §6.4 live smoke test with a real Pinglet key and on CI (E2E and container scans). One documentation deliverable is missing (see Findings).

## Definition of Done results

| # | Gate | Result | Numbers / notes |
| --- | --- | --- | --- |
| 1 | Playwright E2E (targeted, firefox) | **Deferred to CI** | The local E2E container cannot start on this host because port 8080 is held by an unrelated container. The user decided E2E runs only in CI. Static checks pass: `npx playwright test tests/settings/pinglet-notification-provider.spec.ts tests/settings/notifications-payload.spec.ts --project=firefox --list` lists 27 tests in 3 files; `npm run typecheck:e2e` passes; eslint on both specs passes. |
| 1.5 | GORM security scan | **Pass** | `./scripts/scan-gorm-security.sh --check`: 0 critical, 0 high, 0 medium, 3 info (existing missing-index suggestions, not in this diff). `Pinglet` is `gorm:"-"`. |
| 2 | Local patch coverage | **Pass** | Overall 97.3% (469/482), backend 97.1% (373/384), frontend 98.0% (96/98). See "Uncovered changed lines". |
| 3 | CodeQL Go + JS | **Pass** | `lefthook run codeql` (CLI 2.27.6): Go 1 result, already suppressed (`auth_handler.go:210`, unrelated, review date 2027-01-01); JS 0 results; 0 blocking. Parity check passes. |
| 3 | Trivy container scan | **Deferred to CI** | `make trivy` runs `aquasec/trivy` in Docker; Docker commands are not allowed in this session and `trivy` is not installed on the host. Substitute: `grype dir:backend` with an empty ignore list found **no findings for any `go.mod` dependency**, including `github.com/styxworks/hermes v0.5.0`. Its only hits came from a stale, git-ignored 2025 binary (`backend/api`, old module path, go1.25.4) and esbuild in `node_modules`, neither part of this branch. `govulncheck` could not load the packages (the installed binary predates go1.27); CI runs it. |
| 4 | `lefthook run pre-commit --all-files` | **Pass** | All 23 hooks pass, including golangci-lint-fast, semgrep (0 findings), frontend lint, locales lint, type-check, e2e-lint and current-spec-citation-guard. |
| 5 | Staticcheck / `make lint-fast` | **Pass** | 0 issues (backend and agent). |
| 5 | `make lint-backend` (full gosec, run last) | **Pass after fix** | First run: 4 gosec G101 findings in test fixtures added by this branch. Fixed (see "QA edits"). Final run after the last edit: **0 issues**. |
| 6 | Backend coverage | **Pass** | `scripts/go-test-coverage.sh`: 94.6% statements, 93.7% lines (gate 87%). Zero failing tests. `internal/services` 93.4%, `internal/api/handlers` 94.1%, `internal/models` 97.5%. |
| 6 | Frontend coverage | **Pass** | `scripts/frontend-test-coverage.sh`: 432 files, 5435 passed, 2 todo, 0 failed. Statements 92.26%, branches 87.55%, functions 89.38%, lines 93.42% (gate 87%). |
| 7 | Type safety | **Pass** | `npm run type-check` clean. |
| 8 | Builds | **Pass** | `npm run build` (initial chunk check passes); `go build ./...`; `go vet -tags pinglet_live ./internal/services/`. |
| 9 | All tests green | **Pass** | No failures in either suite. |
| 10 | Clean-up | **Pass** | No stray debug output in the diff. Test runs left no stray changes (`backend/internal/changelog/data/changelog.json` unchanged). |
| - | Frontend `npm run lint` | **Pass** | 0 warnings (`--max-warnings 0`). |
| - | `npm run lint:locales` | **Pass** | 0 errors; 27 `i18n-json/identical-keys` key-order warnings that already exist on `development`. None involve Pinglet keys. |
| - | current_spec citation check | **Pass** | `scripts/ci/check-no-current-spec-refs.sh --all` passes. |

### Uncovered changed lines (all defensive, none blocking)

| File | Lines | What they are |
| --- | --- | --- |
| `backend/internal/services/notify_pinglet.go` | 179-180, 341-342, 354-355, 408-409 | `url.Parse` failure on an already-validated URL, preview render error wrap, `json.Marshal` failures on plain maps or structs. Not reachable without fault injection. |
| `backend/internal/services/notify_pinglet.go` | 327 | Preview falls back to the minimal template when the template is neither built-in nor custom with config. Reachable; an optional follow-up test. |
| `backend/internal/services/notification_service.go` | 718, 749 | `storePingletSettings` error return (marshal of a fixed struct) and a legacy wrap. |
| `frontend/src/pages/Notifications.tsx` | 797 | `updateMutation` `onError` toast. |
| `frontend/src/components/notifications/pingletSettings.ts` | 52 | One helper branch. |

## QA edits (left in the working tree, not committed)

Test-only annotations, following the repo's existing `#nosec G101 -- <reason>` convention. These fixtures are fake values, not credentials:

- `backend/internal/api/handlers/notification_provider_handler_test.go:768` (`tokenWriteOnlyMessage` response text)
- `backend/internal/api/handlers/notification_provider_validation_response_test.go:86` and `:123` (`https://example.com/not-slack`)
- `backend/internal/services/notification_provider_validation_error_test.go:57` (same URL)

Suggested commit: `test(notifications): annotate fake credential fixtures for gosec`.

## Security review of the Pinglet diff

| Check | Result | Evidence |
| --- | --- | --- |
| API key never in a response | Pass | `NotificationProvider.Token` is `json:"-"`. `presentProvider` sets `has_token`, clears `Token` and builds `pinglet` from `service_config`, which never holds the key (`pingletServiceConfig` has no key field). Test: `TestNotificationProviderHandler_CreatePinglet_ReturnsTypedSettingsWithoutTheKey`. |
| Key never in logs or errors | Pass | Validation messages are fixed strings. Hermes errors are key-free. `TestPingletDispatch_FailureLogsNeverContainTheKeyOrBearer` captures logs and the error from a 401 send and asserts neither the key nor `Bearer` appears. |
| Key never in the preview | Pass | `renderPingletPreview` uses only the template, message data and priority/level defaults from the request's `pinglet`. |
| Non-admin redaction | Pass | `notificationProviderRedactedFields` now includes `pinglet` with `url`, `config`, `service_config` and `legacy_url`; `has_url` and `has_token` remain. Test: `TestNotificationProviderHandler_ListRedactsPingletSettingsForNonAdmins`. |
| Write-only token on `/test` and `/preview` | Pass | `rejectCredentialInBody` rejects any non-blank body `token` with `TOKEN_WRITE_ONLY` and a generic message, whatever `type` claims. This also closes the missing Ntfy case (F2). |
| Key re-entry on host change | Pass | `preparePingletUpdate` requires a new key when the effective host (lower-cased, with port) changes or the stored config cannot be read. Tests: `TestUpdateProvider_PingletHostChangeWithoutKeyIsRejected`, `...WithCorruptStoredConfigRequiresKey`, and the handler variant. |
| SSRF at save | Pass | `normalizePingletBaseURL` rejects userinfo, query, fragment and non-HTTPS (HTTP only under the test/dev opt-in), then runs `notifyURLValidator` (private and loopback blocked). |
| SSRF at send | Pass | Dispatch goes through the shared notify transport wrapper (URL validator plus dial-time IP checks). The `url` column is display-only and never read (`TestPingletDispatch_NeverUsesTheURLColumn`). |
| Redirects do not forward Authorization | Pass | `TestPingletRedirect_DoesNotForwardAuthorization` (127.0.0.1 to localhost, `CHARON_NOTIFY_MAX_REDIRECTS=1`). |
| `service_config` only for Pinglet | Pass | The handler copies `pinglet` only when the request type is Pinglet. Create stores it only for Pinglet. Update adds `service_config` to `updates` only for Pinglet. Type changes on update are still blocked. Tests: `TestUpdateProvider_NonPingletDoesNotWriteServiceConfig`, `TestUpdateProvider_WebPushRowKeepsItsServiceConfig`, `TestCreateProvider_NonPingletKeepsPresetServiceConfig`, `TestProvisionWebPush_StoresAndReadsServiceConfigAfterPingletSupport`, `TestNotificationProviderHandler_PingletIgnoredForOtherTypes`. |
| Header injection | Pass | `validatePingletAPIKey` rejects whitespace and control characters and caps the key at 256 characters. |
| Secrets in fixtures and the live test | Pass | Fixtures use obvious fake sequential-hex keys (`pinglet_0123…`). `pinglet_live_test.go` reads the key only from the environment, never prints it, and fails rather than skips when a variable is missing. It sits behind the `pinglet_live` build tag, so CI never builds it. |
| Gotify token review | Pass | No tokens in logs, artifacts, examples or query strings in this diff. |
| Suppression hygiene | Not triggered | `SECURITY.md`, `.trivyignore`, `.grype.yaml` and `audit-ci.json` are unchanged on this branch. |

No critical, high or medium security findings.

## Findings

| ID | Severity | Finding | Remediation |
| --- | --- | --- | --- |
| Q1 | Low (docs) | `docs/issues/pinglet-notification-provider-manual-testing.md`, listed as a new file in spec §7, does not exist. The §6.4 checklist has no home outside the plan. | Dispatch `docs-writer` to create it from spec §6.4, modelled on the Ntfy manual-testing doc. |
| Q2 | Low (docs) | The live test reads `PINGLET_LIVE_KEY`, `PINGLET_LIVE_NAMESPACE` and `PINGLET_LIVE_TOPIC` (`backend/internal/services/pinglet_live_test.go:7,40-42`), but spec §6.1 names `PINGLET_API_KEY`, `PINGLET_NAMESPACE` and `PINGLET_TOPIC`. The test's own header comment is correct. | Use the test's names in the manual-testing doc (Q1). No code change. |
| Q3 | Info | `presentProvider` compares `p.Type == "pinglet"` exactly (`notification_provider_handler.go`). This is safe today because create always stores the type lower-cased and update cannot change it. | None required. |

## Deferred to CI or the user

1. **Playwright E2E** (`pinglet-notification-provider.spec.ts`, `notifications-payload.spec.ts` and the full cross-browser suite): port 8080 conflict on this host, user decision.
2. **Trivy image scan and govulncheck**: these need Docker or a go1.27-built govulncheck, neither available here. CI runs both on every PR.
3. **§6.4 live smoke test (merge blocker)**: needs the user's real Pinglet key. Run `cd backend && PINGLET_LIVE_KEY=… PINGLET_LIVE_NAMESPACE=… PINGLET_LIVE_TOPIC=… go test -tags pinglet_live ./internal/services/ -run TestPingletLive -v`, then the UI checks against the PR image. Record the results here.
