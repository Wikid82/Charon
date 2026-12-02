# QA Report: Security Settings, Header Profiles and the Proxy in Step

- Branch: `fix/security-settings-apply` (11 commits on `origin/development` `dcc3af009`, head `4ce5a8ef3`)
- Date: 2026-12-02
- Scope: saves the proxy refuses are put back (rule sets, access lists, `security.*` settings, module switches),
  header profile edits applied to the hosts that use them, header profiles addressed by `uuid` (API, UI, bulk
  apply), CrowdSec start and stop refresh the security settings cache, the emergency reset clears the management
  access choice, switch writes answer the stored setting, the settings response type, docs
- Closes: #2019, #2020, #1971, #1966, #1982, #1973, #1968
- Verdict: **PASS** after QA fixes. Every gate is green. The QA changes (five full-lint findings, seven frontend
  lint warnings and one new backend test file, listed below) are left for the main session to commit.

## Commits reviewed

| Commit | Subject | Body |
| --- | --- | --- |
| `bc5b29c35` | `test: cover header profile edits, deletes, bulk apply and the emergency reset choice` | empty |
| `383844b58` | `refactor: share the restore steps of refused proxy applies` | empty |
| `996bf6203` | `fix: put back rule set, access list and security setting saves the proxy refuses` | empty |
| `765d1f91d` | `fix: apply header profile edits and address profiles by uuid` | empty |
| `80290a4a8` | `fix: refresh the security settings cache when CrowdSec starts or stops` | empty |
| `4c5f6bcec` | `fix: keep the emergency reset's management access choice cleared` | empty |
| `fef25888c` | `fix: answer security switch writes with the stored setting` | empty |
| `7f72fd06b` | `fix: edit, delete and bulk-apply header profiles by uuid` | empty |
| `34c5aed2d` | `fix: describe the boolean flags in the settings response type` | empty |
| `c0886cc6e` | `test: enable the header profile and emergency reset cases` | empty |
| `4ce5a8ef3` | `docs: describe what the emergency reset clears and when header profile edits apply` | empty |

No subject carries a `(security)` scope, a `!` marker or a `BREAKING CHANGE` footer. No subject uses contrast
wording. History is linear on the tip of `origin/development`. **Merge with "Create a merge commit"**.

## Gate results

| Gate | Command | Result |
| --- | --- | --- |
| E2E image | `.claude/skills/scripts/skill-runner.sh docker-rebuild-e2e` | Rebuilt from the branch tip |
| E2E (security) | `npx playwright test tests/security/security-headers.spec.ts tests/security-enforcement/security-headers-enforcement.spec.ts tests/security-enforcement/emergency-reset.spec.ts --project=security-tests` | 35 passed, no `test.fixme` left |
| E2E (core) | `npx playwright test tests/core/proxy-hosts.spec.ts --project=firefox` | 46 passed, bulk-apply profile case included |
| GORM scan | `./scripts/scan-gorm-security.sh --check` | 0 critical, 0 high, 0 medium, 2 info |
| Patch coverage | `bash scripts/local-patch-report.sh` (strict) | Overall 92.3%, backend 91.7%, frontend 100% |
| Backend coverage | `scripts/go-test-coverage.sh` | 93.3% lines, 94.3% statements, all packages pass |
| Frontend coverage | `scripts/frontend-test-coverage.sh` | 92.91% lines, all tests pass |
| Lefthook | `lefthook run pre-commit` on every changed file | Pass (after the frontend lint fixes) |
| CodeQL | `lefthook run codeql --all-files` (CLI 2.27.5) | Go: 1 result, suppressed, outside this PR. JS: 0 |
| Trivy (repo) | `skill-runner.sh security-scan-trivy` | 0 high or critical in tracked files (see below) |
| Trivy (image) | `trivy image` on the rebuilt `charon:local` | 0 critical; 3 high, all accepted and tracked (see below) |
| Type check | `npx tsc --noEmit` | Pass |
| Full backend lint | `make lint-backend` (gosec included), run last | 0 issues |

## Changes made during QA

1. Full backend lint (`make lint-backend`, CI configuration) found five issues in files this PR changes:
   - `backend/internal/services/security_service.go`: two `govet shadow` findings in
     `UpsertRuleSetAsSnapshot`; the inner errors are named `createErr` and `saveErr`.
   - `backend/internal/api/handlers/security_headers_handler.go`: two `gocritic importShadow` findings (locals named
     `errors` shadow the `errors` package the uuid lookup imports); the locals in `ValidateCSP` and
     `validateCSPString` are named `problems`. The JSON key `errors` is unchanged.
   - `backend/internal/api/handlers/security_ruleset_apply_restore_test.go:111`: `staticcheck S1030`, uses
     `res.Body.Bytes()`.
2. Frontend lint (`npm run lint`, `--max-warnings 0`) failed with seven warnings in files this PR changes:
   import order of `../utils/settingsMap` in `Layout.tsx`, `AppearanceSettings.tsx`, `ProxyHosts.tsx`,
   `SystemSettings.tsx` and `utils/__tests__/settingsMap.test.ts` (`eslint --fix`), and an `import()` type
   annotation in `components/__tests__/Layout.test.tsx` (uses `typeof settingsApi`).
3. New `backend/internal/api/handlers/settings_security_key_save_test.go`: the `security.*` single-key save path
   had no test for its success path with a Cerberus cache or for its store failures. Three tests cover the cache
   drop and single apply on success, a failed setting write (500 `Failed to save setting`, no apply, nothing
   stored) and a failed default-row allow-list write (500 `Failed to update security config`, both values kept).
   This raises overall patch coverage from 89.2% to 92.3% (the strict local gate is 90%).

## Security review

- Saves the proxy refuses: every writer runs the write in a write-locked transaction, then `applyOrRestore`; the
  restore is compare-and-restore, so a newer concurrent write is kept. Rule set, access list and header profile
  answers use generic text (`Failed to reload configuration`, `proxy_apply_failed`).
- `services/row_restore.go`: every query uses bound parameters. `DeleteRowAsSnapshot` takes the query text from
  its caller; the only callers pass the constants `"id = ?"` and `"uuid = ?"`.
- Header profile routes accept a `uuid` only; any other value answers 404 `profile not found`. The bulk request
  resolves the profile through the same resolver as the single-host form; an unknown `uuid` answers 400.
- Emergency reset stores an empty management set and keeps the row, so the start-up seed does not choose lists
  again. The docs describe this.
- No Gotify token appears in the changed code, tests, logs or docs.

## Scanner notes (not introduced by this PR)

- Trivy repository scan: the only high findings are in files git does not track: stale checkouts under
  `.claude/worktrees/` and a local, gitignored `backend/internal/api/routes/keys/hecate-ca.key`. The tracked
  `go.mod` and `package-lock.json` have no high or critical findings.
- Trivy image scan: `go-jose/v3` in the bundled Caddy (CVE-2026-116587, accepted in `.grype.yaml`, missing from
  `.trivyignore`, tracked in #1979) and `pgproto3/v2` in the bundled CrowdSec binaries (CVE-2026-32286, accepted in
  `.trivyignore`). This PR changes no dependency.
- CodeQL: the one Go result (`go/cookie-secure-not-set`, `auth_handler.go`) is suppressed in
  `codeql-suppressions.yml` with a review date of 2026-12-05.

## Remaining uncovered changed lines (accepted)

- `services/management_access.go:117-118,126` and `emergency_handler.go:319-320`: the error branch of
  `json.Marshal` on a string slice, which cannot fail.
- `settings_handler.go:521-523,525-526`: the invalid allow-list and permission branches of the save error
  responder; the request is validated before the write, so these are defensive.
- A few store-error branches in `security_service.go`, `access_list_service.go`, `row_restore.go` and
  `security_module_writers.go`.

## Blocking issues

None.
