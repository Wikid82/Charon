# QA Report: Docs Batch, Management Guard GeoIP Wiring and Signed Build Provenance

- Branch: `chore/docs-batch-2152` (12 commits on `development`, head `ec3012a7a`)
- Date: 2026-12-05
- Spec: `docs/plans/current_spec.md` (#1289, #2066, #2149 docs items, #2188, #2152)
- Scope: docs, Go test cleanups, `AccessListForm` `aria-describedby` fix, GeoIP wiring into the management
  lock-out guard (#2188), SLSA build provenance in `docker-build.yml` and `scripts/ci/cosign-ci.sh`.

## Verdict

**Approved.** Every Definition of Done gate passes. QA added one test to cover the single uncovered changed line
(left uncommitted). There are no blocking findings. The low-severity notes below are informational.

## Gate Results

| Gate | Result | Evidence |
| --- | --- | --- |
| E2E | Not run (by scope) | No UI flow change; the `aria-describedby` fix is covered by a Vitest test. |
| GORM scan | Not run (by scope) | No model, query or migration changes. |
| bats: `cosign-ci.bats`, `docker-build-provenance.bats` | Pass | `1..57`, 0 `not ok` |
| bats: all 34 suites in `scripts/tests/` | Pass | `1..528`, 0 `not ok` |
| actionlint `docker-build.yml` (`timeout 120`) | Pass | exit 0 |
| Local patch report | Pass | Overall 96.3% (26/27), backend 96.3%, frontend 100% (no executable changed lines) |
| Scoped backend tests (handlers, routes, middleware, services) | Pass | `api/handlers` passed in isolation (211.8s); see L1 |
| Backend coverage (`scripts/go-test-coverage.sh`) | Pass | Statements 94.3%, lines 93.3% (gate 87%) |
| Frontend coverage (`scripts/frontend-test-coverage.sh`) | Pass | 379 files, 4755 tests; statements 92.09%, lines 92.94% |
| `npm run type-check` | Pass | exit 0 |
| `npm run build` / `go build ./...` | Pass | both exit 0 |
| `lefthook run pre-commit --all-files` | Pass | all 21 hooks passed |
| CodeQL (`lefthook run codeql`, CLI 2.27.6) | Pass | Go: 0 blocking (1 suppressed); JS: 0 findings; parity check passed |
| Trivy fs, suppressions disabled | Pass | 0 vulnerabilities (any severity) in `agent`, `backend`, `plugins/powerdns` `go.mod`, `frontend/package-lock.json`, `docs-site/requirements.txt` |
| Docs (`sync-docs.sh` + `zensical build --strict`) | Pass | 82 pages synced, "No issues found" |
| `make lint-backend` (full config, gosec) | Pass | `0 issues.` (run after the last QA edit) |
| `make lint-fast` | Pass | `0 issues.` |

The suppression audit was not triggered. The `SECURITY.md` change rewords the provenance paragraph and does not
touch "Known Vulnerabilities", `.trivyignore`, `.grype.yaml` or `audit-ci.json`.

## Review: #2188 GeoIP Wiring into the Management Lock-out Guard

- **Every caller passes the service.** All 8 production `newManagementGuard` call sites pass a GeoIP service:
  `settings_handler.go:66` (through `managementGuard()`), `security_management_handler.go:78`,
  `management_guard.go:140`, `access_list_handler.go:370`, `security_handler.go:375` and `:1154`, and
  `security_trust_handler.go:233`. `refuseAdminAllowList` now takes a guard, so it cannot build one without
  GeoIP.
- **`routes.go` wires every handler.** `settingsHandler`, `securityHandler`, `trustedProxyHandler`,
  `managementAccessHandler` and `accessListHandler` all get `SetGeoIPService(geoipSvc)`.
- **Nil stays fail-open.** `accessService()` always calls `SetGeoIPService(g.geoip)`. A nil `*GeoIPService`
  becomes a non-nil `countryLookup` interface, but `countryAvailable()` calls `GeoIPService.Available()`,
  which is nil-receiver safe and returns false. `evaluateCountry` then fails open before `LookupCountry` is
  reached, so there is no nil dereference. Tested by the "without GeoIP" subtests.
- **Security posture.** The fix tightens behaviour: country lists that the proxy enforces are now also
  enforced by the guard that prevents self-lock-out. Error paths keep returning 500 with a generic message.

## Review: Signed Build Provenance (workflow)

- **Same pinned action.** Both new steps use `actions/attest@1e69f48acb82d1966a394da916b4c1698aa569d6 # v4.2.2`,
  the same pin as the SBOM attestation.
- **Same `if` guard.** `env.TRIGGER_EVENT != 'pull_request' && needs.setup.outputs.is_feature_push != 'true'`
  is used on the attest and verify steps. `TRIGGER_EVENT` resolves `workflow_run` to the originating event, so
  PR-triggered Docker Lint runs also skip. The retry step is gated on `steps.attest-provenance.outcome ==
  'failure'`, which can only happen when the first step ran.
- **Permissions.** No new permissions. `id-token: write` and `attestations: write` already existed on
  `merge-and-publish`; only the comments changed. Workflow-level permissions stay `contents: read`.
- **Verification.** The verify step uses `cosign-ci.sh verify-attestation --type slsaprovenance1
  --predicate-type https://slsa.dev/provenance/v1` with the shared propagation deadline and
  `SIGNER_IDENTITY`. Values pass through `env:`, with no `${{ }}` interpolation inside `run:`.
- **Docs claims.** Docker Hub gets no provenance, as documented. "The nightly image does not have one" holds:
  nightly images come from `nightly-build.yml`, which has no build-provenance step. Pushes to `development`
  also get provenance under the same guard; the wording ("release images") understates this, which is harmless.

## Test Added by QA

`backend/internal/api/handlers/security_trust_handler.go:49` (`TrustedProxyHandler.SetGeoIPService`) was the only
uncovered changed line. I added `TestTrustChange_CountryListUsesGeoIP` to
`backend/internal/api/handlers/management_guard_test.go`. With GeoIP, a trust change from a caller outside the
country management list returns 403 `management_access_would_lock_out`. Without GeoIP, the list fails open (200).
Both subtests pass.

## Findings

No critical, high or medium findings.

- **L1 (low, test reliability).** The first scoped run of `./internal/api/handlers/...` reported `FAIL`
  while it ran alongside the full coverage script. The failing test name was lost to output truncation. The
  package passed on its own (211.8s) and inside the coverage run. This suggests a test that depends on timing
  under CPU load. It cannot be reproduced on demand; watch CI for recurrence before filing.
- **L2 (low, local tooling).** With a stale local CodeQL CLI (2.26.4, repo pin v2.27.6), the Go/JS scans
  failed on query-pack data extensions. `codeql-check-findings.sh` then evaluated old SARIF files from
  Oct 18 and Sep 8 and reported 30 "new" quality warnings in files this branch does not touch. Running
  `scripts/install-codeql.sh` fixed it. Two follow-ups:
  - The findings gate could delete old SARIF output before scanning.
  - `CLAUDE.md` still names `v2.26.0` as the pin in "Troubleshooting CodeQL".
- **L3 (low, formatting).** `gofmt -l` lists 3 pre-existing unformatted test files: the
  `user_handler_changelog_seeding_test.go`, `user_handler_invite_test.go` and `user_handler_lifecycle_test.go`
  files in `backend/internal/api/handlers/`. Neither `backend/.golangci.yml` nor the fast profile enables a
  gofmt formatter, so CI does not flag them. They are left unchanged per the dispatch instructions.
- **L4 (low, test gap).** `routes/management_guard_wiring_test.go` proves only the management-access route's
  wiring end to end. The settings, security and trusted-proxy wiring in `routes.go` is covered at the handler
  level only.
