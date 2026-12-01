# QA Report: Sign-in Limits, Invite Links and Session Tokens

- Branch: `fix/sign-in-limits` (12 commits on `origin/development` `bbf6a12bd`, head `589816144`)
- Plan: `docs/plans/pr27_auth_throttling_plan.md`, sections 4.8 (edge cases), 6 (commit gates) and 7 (test plan,
  container gates, Definition of Done)
- Scope: password checks made by a signed-in account draw on a per-account budget as well as the per-address sign-in
  budget; password-checking routes answer 503 when sign-in protection is not configured; the API rate limit keeps a
  working budget and its settings are checked on write; break-glass checks count toward the sign-in budget; invite
  link checks are limited per client; invite links are stored in hashed form, with links issued by earlier releases
  moved at start-up; the session token is read from the `Authorization` header or the `auth_token` cookie only;
  sign-in limiter evictions are counted and reported.
- Images under test: `charon:local` built from the head above, and `wikid82/charon:dev` (`0.51.9+dev.d4159e0`, an
  ancestor of `origin/development`) as the previous release. All gate containers, volumes and the network were
  throwaway (`pr27qa-*`, published on `127.0.0.1` high ports, rootless daemon) and were removed afterwards. Only
  generated fixture values were used. The live containers `charon`, `charon-dev` and `orthrus-dev` were not touched.
  No proxy hosts were created.
- Toolchain: Go 1.27.4, CodeQL CLI 2.27.5, golangci-lint 2.14.0.
- Date: 2026-12-01.

## Verdict

**Approved**, subject to the main session's review of the items reported to it directly. Every test suite, build,
lint, scan and container gate that was run passes. Test-only and CI-configuration changes made during QA are listed
below.

## Definition of Done

| Gate | Result |
| --- | --- |
| Playwright, firefox: `tests/core/auth-rate-limit.spec.ts`, `tests/core/account-credentials.spec.ts` | 17 passed, none skipped (the per-account and invite cases ran, first attempt) |
| Playwright, security-tests: `tests/security-enforcement/auth-api-enforcement.spec.ts`, `tests/security/websocket-connection-token.spec.ts`, `tests/security-enforcement/public-registration-removed.spec.ts`, `tests/security-enforcement/zzzz-break-glass-recovery.spec.ts` | 17 passed (setup included) |
| GORM security scan (`./scripts/scan-gorm-security.sh --check`) | 0 critical, 0 high, 0 medium; 2 informational index suggestions on unchanged code |
| Backend coverage (`scripts/go-test-coverage.sh`, 40 minute package timeout) | all packages pass; line coverage 93.2 % (gate 87 %) |
| Frontend coverage (`scripts/frontend-test-coverage.sh`, run as input for the patch report; no frontend change) | pass; lines 92.91 % |
| Local patch coverage (`scripts/local-patch-report.sh`) | backend 93.6 % of 249 changed lines before QA tests; see below |
| CodeQL Go and JS (`lefthook run codeql`) | Go: one result, the known `go/cookie-secure-not-set` on the session cookie helper, covered by `codeql-suppressions.yml` after its line range was moved (see below). JS: none |
| `lefthook run pre-commit --all-files` | all hooks pass except `golangci-lint-fast`, which flagged one QA test helper; fixed, then `make lint-backend` is clean |
| `cd backend && go build ./...` | pass |
| Frontend type check | pass (pre-commit hook); no frontend source change, so `npm run build` was not repeated |
| `make lint-backend` (run last, after every QA edit) | first run: 4 gocritic findings in committed tests (three `http.NoBody` and one unnamed result pair); fixed, re-run: 0 issues |
| Trivy | deferred to CI (no new feature surface) |

## Patch coverage follow-up

Uncovered changed lines from the first patch report and how they were handled:

| File | Lines | Handling |
| --- | --- | --- |
| `backend/internal/api/routes/routes.go` | 293, 295-296 | New `routes/invite_backfill_register_test.go`: start-up moves a stored invite link, and a refused update leaves start-up running |
| `backend/internal/services/invite_backfill.go` | 25-26, 45-46, 51-52 | New test: a refused row update returns an error and leaves the row as it was |
| `backend/internal/api/handlers/security_handler.go` | 599, 602-604 | New tests: enable with a code and no stored row is counted; an unreadable config answers 500 with a fixed message |
| `backend/internal/services/auth_service.go` | 189 | New test: a read failure during a password change is reported as neither "not found" nor "wrong password" |
| `backend/internal/api/middleware/auth_rate_limit.go` | 163-164 | Not reachable: the account limiter is built from the same values as the login limiter, which fails first |

Each new test was confirmed to execute the listed lines with a targeted coverage profile.

## Container gates

| Gate | Steps | Result |
| --- | --- | --- |
| G1 upgrade | Previous release: set up an admin, issue two invites, take a backup, stop. PR image on the same volume | One Info line "Hashed legacy invite tokens" with count 2; `invite_token` empty and `invite_token_hash` set on both rows; the link issued by the previous release validates (200), is accepted (200) and the invitee signs in (200); a restart logs no second line. Pass |
| G2 rollback | Previous release started on a copy of the upgraded volume | The link moved at upgrade answers 404 on the previous release; the invites stay pending, so an administrator resends them (matches the documented release note). Pass |
| G3 per-account | `CHARON_TRUSTED_PROXIES` set to the gate network; wrong current password on `POST /api/v1/auth/change-password` with `X-Forwarded-For` values from two addresses | Admin: 5 + 5 answered 400, the next attempt from a third, unused address answered 429 with `Retry-After`; a second account from that third address answered 400; the second account from the first address got the address's remaining 5 attempts, then 429. Pass |
| G4 session token | `GET /api/v1/auth/me` and the live log socket | `?token=` alone: 401 on both; `Authorization` header: 200; `auth_token` cookie: 200, and the log socket upgrades (101). The browser stream is covered by the websocket spec above. Pass |
| G5 break-glass | Generate a code; `POST /api/v1/security/disable` from a non-loopback forwarded address | 10 wrong codes answered 401, the 11th 429 with `Retry-After`; the correct code from another address was refused (429) while the account budget was spent and accepted (200) once a token refilled; a request without a code answered 401 and was not counted. Pass |
| G6 invite validate | 61 rapid `GET /api/v1/invite/validate` from one address | 61 answered 404, the next 429 with `Retry-After`; an accept from the same address right afterwards answered normally (404 for an unknown link); an empty token answered 400. Pass |
| G7 settings | `POST /api/v1/settings` for `security.rate_limit.requests` with `abc`, `0`, `-1`, `100001`, empty, `100`; `PATCH /api/v1/config` with a non-numeric burst | 400 `invalid_rate_limit_setting` for the four invalid values and the batch update; empty and `100` accepted. Pass |
| G8 restore | Restore the previous release's backup (with a pending invite) on the PR image | Restore completes with "restart required"; after the restart the start-up line reports count 2 and the restored invite link validates (200). Pass |
| Secret handling | Searched the PR container log for the fixture passwords, break-glass code, invite links and session tokens; searched error answers from all gates | None found in the log or in any error answer. Database file results were reported to the main session |

## Changes made during QA (uncommitted)

- `backend/internal/api/routes/invite_backfill_register_test.go` (new): start-up invite link handling.
- `backend/internal/services/invite_backfill_test.go`: refused row update case.
- `backend/internal/services/auth_service_test.go`: read failure during a password change.
- `backend/internal/api/handlers/security_handler_breakglass_test.go`: enable with no stored row and with an
  unreadable config.
- `backend/internal/api/routes/routes_test.go`: one comment reworded.
- `backend/internal/api/middleware/auth_rate_limit_test.go`: three requests use `http.NoBody` (gocritic).
- `backend/internal/api/handlers/security_handler_breakglass_test.go`: the helper `breakGlassHandler` names its results (gocritic).
- `.github/codeql/codeql-suppressions.yml`: the line range of the session cookie entry ends at 195 instead of 185,
  because a setter added to `auth_handler.go` moved the cookie call to line 187; the findings gate failed on the stale
  range. The entry's `review_by` date is 2026-12-05.

## Notes

- The branch was rebased onto `origin/development` while the first coverage run was in progress; coverage, the patch
  report, the image and every later gate were run on the rebased head.
- One coverage run had three mail service TLS tests fail while a second test process wrote the same shared test
  certificate file. The three tests pass when run alone, and the clean full run passed.
- The sign-in budget refills one attempt per minute with the default settings (10 per 10 minutes), so `Retry-After`
  values of about 60 seconds are expected.
- A restart issues a new signing key when none is configured, so sessions from before the restart answer 401; this is
  unchanged behaviour and only affected the order of the gate steps.
