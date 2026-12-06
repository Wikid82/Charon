# QA Report: CI Reliability Bundle (#1483, #1506, #2091, #2112, #2119)

- Branch: `fix/ci-reliability-bundle` (10 commits on `origin/development`, head `87a4e979a`)
- Date: 2026-12-06
- Scope: `fix(ci):` only. Covers CI workflows, shell tooling and bats suites, Makefile and lefthook targets, the
  security E2E shard manifest, and small backend changes (`internal/network` `LookupHostIPs`, `internal/utils`
  URL tester, test hardening). No new user-facing feature surface.

## Verdict

**GO.** Every Definition of Done gate in scope passed. QA made no code changes and found no blocking or non-blocking
defects.

## Results

| Area | Command | Result |
|---|---|---|
| Lefthook pre-commit | `lefthook run pre-commit --all-files` | PASS: 23/23 hooks, including semgrep, golangci-lint-fast, go-vet (backend, agent, plugins), suppression-expiry, shellcheck, actionlint |
| Backend unit tests | `cd backend && go test ./...` | PASS: 0 failures |
| Backend coverage | `bash scripts/go-test-coverage.sh` | PASS: 94.3% statements, 93.3% lines (gate 87%) |
| Frontend coverage | `bash scripts/frontend-test-coverage.sh` | PASS: 92.94% lines, 92.09% statements (gate 87%). Run only to supply lcov for the patch report; the PR has no frontend changes. |
| Patch coverage preflight | `bash scripts/local-patch-report.sh` | PASS: 8/8 changed backend lines covered (100%). Both artifacts present. |
| Full lint incl. gosec | `make lint-backend`, `make lint-agent`, `make lint-plugins` | PASS: 0 issues each. `lint-plugins` exists and loads the powerdns packages with 8 linters, gosec among them. |
| Builds | `go build ./...` in `backend/`, `agent/`, `plugins/powerdns/` | PASS |
| Bats suites | toolchain-determinism-canary (4), dockerfile-musl-builder-floor (3), go-work-modules (7), check-scanner-module-coverage (13), check-suppression-expiry (20), `scripts/security/tests/codeql-findings-gate.bats` (11) | PASS: 58/58 |
| Shard tests | `bash scripts/ci/shard-security-specs.test.sh` | PASS: 15/15 |
| CodeQL parity | `bash scripts/ci/check-codeql-parity.sh` | PASS |
| Security E2E sharding | `bash scripts/ci/shard-security-specs.sh --report scripts/ci/security-shard-manifest.txt` | PASS: shard 1 251+14 pre-step = 265, shard 2 264, shard 3 264. A separate diff confirms the manifest lists all 65 specs under `tests/security*` exactly once. |
| GORM scan | n/a | SKIPPED: the diff touches no `backend/internal/models`, GORM queries or migrations |
| CodeQL / Trivy | n/a | DEFERRED to CI: change is `fix(ci):` with no new feature surface (DoD step 3) |
| Cleanup | grep of `git diff origin/development...HEAD` | PASS: no `fmt.Print*`, `console.log`, TODO/FIXME or commented-out code added |

## Coverage of touched packages

- `backend/internal/network`: 98.5%. `LookupHostIPs` is 100% covered.
- `backend/internal/utils`: 91.0%. `TestURLConnectivity` 100%, `resolveAllowedIP` 90.5%, `testURLConnectivity` 87.6%.
- `backend/internal/security`: 97.1%.

## Security notes

- No Gotify tokens or secrets in the diff. Semgrep `p/secrets` reported 0 findings.
- The branch changes no suppression entries. The new `check-suppression-expiry` lefthook hook passes on the current
  `SECURITY.md`, `.trivyignore`, `.grype.yaml` and `audit-ci.json` files.
