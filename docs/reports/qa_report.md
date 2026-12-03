# QA Report: Local Network Visitors on Country Allow-Lists

- Branch: `fix/country-lists-local-network` (9 commits on `63b5e63e5`, head `257fc5ea5`)
- Date: 2026-12-03
- Scope: per-list `exclude_local_network` switch on country allow-lists (model, Caddy config generation, access list
  evaluator, management access guard), the one-time upgrade step that keeps country allow-lists protecting Charon's
  own interface refusing local network visitors, the start-up log line that names carried-over access lists, single
  addresses in the admin whitelist on every settings path, country list type detection on Charon's own interface,
  the "Allow local network visitors" switch in the access list form, docs
- Closes: #1895, #1980
- Verdict: **PASS** after one QA fix. QA made a test-only fix for a timing-dependent assertion (QA-1); every gate is
  green.

## Commits reviewed

| Commit | Subject |
| --- | --- |
| `057997a97` | `test: cover local network visitors on country allow-lists` |
| `5f35f298d` | `refactor: normalize access list fields in one helper` |
| `b147dfb39` | `fix: let country allow-lists admit local network visitors` |
| `3f1fa134f` | `fix: name the access lists carried over to Charon's own interface in the start-up log` |
| `31babfb9b` | `fix: accept single addresses in the admin whitelist on every settings path` |
| `a1f196562` | `fix: treat country allow-lists as allow-lists on Charon's own interface` |
| `0339f2008` | `fix: offer the local network switch on country allow-lists` |
| `7a8bba61e` | `docs: describe local network visitors on country allow-lists` |
| `257fc5ea5` | `docs: correct the upgrade log wording for country allow-lists` |

## Gates

| # | Gate | Result |
| --- | --- | --- |
| 1 | E2E rebuild (`docker-rebuild-e2e`) from the branch tree (previous image predated commit `0339f2008`) | PASS |
| 1 | `acl-enforcement`, `access-lists-crud`, `security-headers-enforcement`, `geoip-unenforced-alert`, `security-tests` project | PASS: 76 passed, 0 failed |
| 2 | `./scripts/scan-gorm-security.sh --check` | PASS: 0 critical, 0 high, 0 medium (2 informational) |
| 3 | `bash scripts/local-patch-report.sh`, baseline `63b5e63e5...HEAD` | PASS: overall 92.1 % (70/76), backend 91.4 %, frontend 100 %; uncovered lines are database-error returns in `migrate.go` (86-87, 106-107) and `management_access.go` (156-157) |
| 4 | CodeQL Go + JS (`lefthook run codeql`, CLI 2.27.5) | PASS: Go 1 suppressed (existing `go/cookie-secure-not-set` entry), 0 blocking; JS 0 results; parity check passed |
| 4 | Trivy image scan, `charon:local` rebuilt from the branch, CRITICAL/HIGH, repo `.trivyignore` | PASS: 0 in Alpine and every binary |
| 5 | `lefthook run pre-commit` on every file the PR adds or modifies, plus the QA fix | PASS: all 13 hooks (e2e-lint warning only for the intentional GeoIP-unavailable `test.skip` guard) |
| 6 | `make lint-backend` (full config, gosec), run last, after the QA edit | PASS: 0 issues |
| 6 | `npm run lint`, `npm run lint:locales` | PASS: 0 errors; 27 locale warnings are existing `whatsNew`/`errors` key gaps, none from this PR |
| 7 | Backend coverage `scripts/go-test-coverage.sh` | Coverage PASS: statement 94.3 % (gate 87 %). One test failure under full-suite load (QA-1), fixed by QA |
| 7 | Frontend coverage `scripts/frontend-test-coverage.sh` | PASS: statements 92.1 %, lines 92.9 %; 380 files, 4 755 tests passed, 2 todo, 0 failed |
| 8 | `npm run type-check` | PASS |
| 9 | `go build ./...`, `npm run build` | PASS |
| 10 | `go test -race -count=1 ./internal/caddy/... ./internal/services/... ./internal/api/handlers/... ./internal/api/routes/... ./internal/models/...` (after the QA fix) | PASS: all packages ok, no data race |
| 11 | Cleanup scan on added lines (`fmt.Print`, `console.log`, TODO/FIXME, `.only`, `.fixme`, skips, commented-out code) | PASS: no `test.fixme` left; only the intentional GeoIP-unavailable `test.skip` guard |
| 12 | `markdownlint-cli2` on `docs/features/access-control.md`, `docs/cerberus.md`, `ARCHITECTURE.md` | PASS: 0 issues |
| 12 | `docs-site/scripts/sync-docs.sh` | PASS (80 pages synced); `zensical build --strict` not run locally (Zensical not installed); CI must confirm |

## Security review

- Caddy config generation and the access list evaluator read the same `exclude_local_network` flag, so the IP tester,
  self-check and management-access lock-out guard match what Caddy enforces (parity tests cover both values).
- The upgrade step runs only when the column is absent before AutoMigrate, on the pinned migration connection, and
  only sets the safer "refuse local" value on country allow-lists already chosen for Charon's own interface. A second
  start does not run it again (pinned by test).
- The new column is a boolean with a `false` default (`gorm:"default:false"`); the GORM scan reports no findings.
- No dependency, `SECURITY.md`, `.trivyignore`, `.grype.yaml` or `audit-ci.json` change, so no suppression audit was
  triggered.

## Findings

- **QA-1 (low, CI-blocking, fixed by QA):** `TestMigrateSchema_UpgradeKeepsManagementCountryListsExcludingLocalNetwork`
  failed in the full coverage run (`migrate_local_network_test.go:63`, 8 unexpected log entries) and passed alone, in
  the package alone, and in the package under `-race`. The test hooks the process-wide logger and asserted that no
  entry at all was written during the second migration; background services started by other tests in the package
  (through `Register`) can write to that logger at any time under load. Fix: the test and the fresh-database test now
  assert only on the upgrade step's own log message (helper `upgradeStepEntries`), the same pattern the services
  tests use (`seedLogEntries`). Production code is unchanged. Re-verified 10 times under `-race`, in the broad
  `-race` pass, and with a clean `make lint-backend`.

No other new findings. Already tracked: #2145, #2146, #2149 (low, outside this PR), #2134 (existing lint sites).

Note for the orchestrator: the `go/cookie-secure-not-set` entry in `codeql-suppressions.yml` has a review date of
2026-12-05. It is outside this PR, but the CodeQL gate will start failing once it lapses.
