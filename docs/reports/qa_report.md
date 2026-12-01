# QA Report: Stored Notification, Mail and Web Push Credentials

- Branch: `fix/encrypt-stored-credentials` (8 commits on `origin/development`, head `48a8ed713`)
- Plan: `docs/plans/pr_fsecrets_encryption_plan.md`, sections 4.7 (edge cases), 6 (commit gates) and 7 (test
  plan, container gates, Definition of Done)
- Scope: notification provider tokens, the mail server password and Web Push subscription keys are stored with the
  encryption key service when `CHARON_ENCRYPTION_KEY` is set, are moved at start-up and after a live restore, and are
  covered by key rotation, the encryption page and the backup key flag; without a key they keep working and a
  start-up warning gives the count; the general settings API refuses the mail password with
  `use_typed_smtp_settings_endpoint`; a provider test with a credential that cannot be opened answers
  `PROVIDER_CREDENTIAL_UNREADABLE`; the CrowdSec console enrollment key is used to enroll and is not kept, stored
  copies are removed at start-up and after a restore, and the status answer has no `key_present`.
- Images under test: `charon:local` built from the head above, and `wikid82/charon:dev` (`0.51.9+dev.2ab6428`, an
  ancestor of `origin/development`) as the previous release. All gate containers, volumes and the network were
  throwaway (`prfsqa-*`, published on `127.0.0.1` high ports, rootless daemon) and were removed afterwards. Only
  generated fixture values were used. The live containers `charon`, `charon-dev` and `orthrus-dev` were not touched.
- Toolchain: Go 1.27.4, CodeQL CLI 2.27.5.
- Date: 2026-12-01.

## Verdict

**Not approved yet.** One blocking item: the local CodeQL Go scan reports three new results on log calls in changed
files (see "Blocking"). Every other test suite, build, lint, scan and container gate that was run passes. Test-only
changes made during QA are listed below.

## Blocking

- CodeQL Go (`lefthook run codeql`, findings check): three new results in `backend/internal/crypto/rotation_service.go`,
  `backend/internal/services/stored_secret_seal.go` and `backend/internal/services/notify_webpush_adapter.go`. The
  logged values are counts and key version numbers; the scanner flags them because of the names of the fields they
  come from. The findings gate fails on them locally and in CI. Needs a change in application code (or a reviewed
  entry in `codeql-suppressions.yml`); handed back to the main session.

## Definition of Done

| Gate | Result |
| --- | --- |
| Playwright, firefox: `tests/settings/notifications.spec.ts`, `tests/settings/smtp-settings.spec.ts` | 50 passed |
| Playwright, firefox: `tests/security/crowdsec-console-enrollment.spec.ts`, `tests/e2e/notifications-webpush.spec.ts` | 7 passed |
| Playwright, security-tests: `tests/security/crowdsec-console-enrollment.spec.ts`, `tests/security-enforcement/zzz-security-ui/encryption-management.spec.ts` | 55 passed, 3 skipped (no next key in the test container), 1 failed: the "clearing fails" toast case tracked in issue 2099; passes on an isolated re-run |
| GORM security scan (`./scripts/scan-gorm-security.sh --check`) | 0 critical, 0 high, 0 medium (2 informational) |
| Local patch coverage (`bash scripts/local-patch-report.sh`) | backend 96.9% of 418 changed lines after the QA tests (76.8% before them); frontend and agent: no measured changed lines |
| Backend coverage (`scripts/go-test-coverage.sh`) | 94.3% statements, 93.2% lines, no failures |
| Frontend coverage (`scripts/frontend-test-coverage.sh`) | 92.06% statements, 92.91% lines; 380 files, 4735 tests passed |
| CodeQL JS (`lefthook run codeql`) | no results |
| CodeQL Go (`lefthook run codeql`) | 3 new results, see "Blocking" |
| `lefthook run pre-commit --all-files` | all hooks pass after the QA change to `CrowdSecConfig.spec.tsx` (frontend lint failed before it) |
| `go build ./...` | pass |
| Frontend `npm run type-check`, `npm run build`, full ESLint | pass |
| `make lint-backend` (run last) | 0 issues after the QA changes below |
| Trivy | left to CI (plan section 7) |

## Patch coverage detail (after the QA tests)

| File | Patch coverage | Uncovered changed lines |
| --- | ---: | --- |
| `backend/internal/crypto/rotation_service.go` | 50.0% | 535, 549, 554 |
| `backend/internal/api/handlers/notification_provider_handler.go` | 66.7% | 104-105 |
| `backend/internal/models/webpush_subscription.go` | 66.7% | 54-55 |
| `backend/internal/crypto/stores.go` | 81.8% | 201-202 |
| `backend/internal/crowdsec/console_enroll.go` | 89.5% | 475-476 |
| `backend/internal/api/routes/routes.go` | 92.3% | 377-378 |

All remaining uncovered lines are error returns.

## Container gates

| Gate | Check | Result |
| --- | --- | --- |
| G1 | Previous release with a key: Gotify provider pointed at the `prfsqa-sink` receiver, mail password, Web Push provider and one subscription, console enrollment attempt (fails at the CrowdSec Central API step; the stored copy was written) | all values stored as entered on the previous release |
| G1 | Branch image on the same volume with the same key | Info line "Stored notification and mail credentials moved to the encryption key" (2 provider tokens, 1 subscription, 1 mail password); Info line "Cleared stored console enrollment keys" (1); `token`, `auth` and `smtp_password` empty; `token_enc`, `auth_enc` and `smtp_password_enc` set; enrollment copy empty; the fixture values absent from the database file, the WAL and the container log |
| G1 | Provider test send | reaches the receiver with the token in the `X-Gotify-Key` header |
| G1 | Restart | no further moving or clearing lines |
| G2 | Previous release without a key, then the branch image without a key | Warn line with count 4; enrollment copy cleared; values kept as entered; test send reaches the receiver |
| G2 | Restart of the same volume with a key | values moved (2, 1, 1) |
| G3 | `CHARON_ENCRYPTION_KEY_NEXT` set, rotation run | the three stores report every row rotated to the next version; a second run rotates nothing |
| G3 | Key promoted (new key current, old key in `CHARON_ENCRYPTION_KEY_V1`) | old key shows 0 in use and removable; test send reaches the receiver; a Web Push send opens the signing key and the subscription key and stops at the destination check for the fake push address |
| G4 | Backup taken on the previous release, restored on the branch image | restart required (the backup has fewer columns); after the restart the values are moved and the enrollment copy is cleared |
| G4 | Backup taken on a keyless branch container, uploaded and restored live onto a keyed branch container | restored live without a restart; the restore fix-up moved the values (2, 1, 1); test send reaches the receiver |
| G5 | `GET /api/v1/admin/crowdsec/console/status` after G1 | no `key_present` field; the CrowdSec page check is covered by the Playwright specs above |
| Extra | General settings API writes of `smtp_password` (`POST /api/v1/settings`) and `smtp_password_enc` (`PATCH /api/v1/config`) | 400 `use_typed_smtp_settings_endpoint` |
| Extra | `GET /api/v1/settings`, `GET /api/v1/settings/smtp` | mail password shown as `********` only |
| Extra | Container started with a different key | start-up Warn lines name the stores and row ids only; provider list keeps `has_token: true`; test send answers 400 `PROVIDER_CREDENTIAL_UNREADABLE`; entering the Gotify token and the mail password again clears every unreadable count |

### Recovering Web Push after its signing key cannot be opened

With a key that does not open the stored values, these steps restored Web Push:

1. Delete the Web Push provider (`DELETE /api/v1/notifications/providers/<id>`, or delete it on the Notifications page).
2. Provision it again (`POST /api/v1/notifications/providers/webpush/provision`). The new signing key is stored with
   the current key.
3. Remove the old subscriptions (`DELETE /api/v1/notifications/providers/webpush/subscriptions/<id>`); they stay in
   the subscription list and on the encryption page as unreadable until removed.
4. Subscribe each browser again (the public key changed, so old browser subscriptions do not work anyway).

### Test send to the receiver

The URL check allows the receiver only on `127.0.0.1` with `CHARON_ENV=development` and `CHARON_NOTIFY_ALLOW_HTTP=true`,
so the `prfsqa-sink` receiver shared the Charon container's network namespace and listened on `127.0.0.1:9999`. A
receiver on its own address in the Docker network is refused by the URL check.

## Commit and text checks

- Exactly one `(security)` subject; its body is empty.
- No advisory or scanner identifiers in commit messages.
- Added lines contain none of the reserved words listed in the plan, apart from one crypto parameter name in the
  shared helpers (the plan's own signatures use it).
- Added docs describe behaviour only.

## Changes made during QA

- `backend/internal/services/stored_secret_seal_paths_test.go` (new): the data fix with two stored forms and
  unreadable values for subscriptions and the mail password, missing tables, failing seals and rejected writes.
  Raised backend patch coverage from 76.8% to 96.9%, above the 87% Codecov patch target.
- `backend/internal/services/mail_secret_paths_test.go` (new): mail password save with a failing seal and rejected
  writes.
- `backend/internal/services/notification_secret_paths_test.go` (new): provider create and update with a failing
  seal, a Slack update while the stored URL cannot be opened, dispatch with an unreadable token, Web Push
  registration with a failing seal, and a subscription that cannot be opened being skipped without a failure count.
- `backend/internal/services/stored_secret_test.go`: named results on the test cipher's encrypt method (full backend
  lint, `gocritic unnamedResult`).
- `frontend/src/pages/__tests__/CrowdSecConfig.spec.tsx`: `findByText` instead of `waitFor` plus `getByText` in the
  status test (ESLint `testing-library/prefer-find-by` blocked the pre-commit frontend lint).

## Observations

- Notification providers other than Discord that were created after a start are marked deprecated and turned off at
  the next start; seen in every gate after a restart (existing behaviour on `development`). Handed to the main
  session to track.
- After provider events (for example creating a domain), the Gotify send to the receiver failed with "connection
  failed" while the provider test send succeeded at the same time. Not traced further; handed to the main session.
- Backups made before the upgrade keep the values as they were stored then; only the live database and later backups
  hold the encrypted form.
