# QA Report: HTTPS Upstreams Use TLS

- Branch: `fix/https-upstreams` (4 commits on `origin/development` `0c2ed188c`, head `44af69846`)
- Date: 2026-12-02
- Scope: Caddyfile import scheme, forward scheme validation, TLS transport for HTTPS upstreams, one-time scheme
  reset at start-up and after restore, docs
- Verdict: **PASS** after one lint fix. All gates green. Changes made during QA (a lint fix, two comment-only
  tidy-ups and two test additions, listed below) are left uncommitted.

## Commits reviewed

| Commit | Subject | Body |
|---|---|---|
| `ede2830eb` | `fix: set the upstream scheme of Caddyfile imports from the upstream address` | empty |
| `62529ddbc` | `fix: accept only http or https as the forward scheme` | empty |
| `b9c29e2eb` | `fix(security): harden upstream connection settings` | empty (verified with `git log --format=%B -1`) |
| `44af69846` | `docs: explain the HTTPS upstream scheme and its certificate check` | empty |

History is linear on `0c2ed188c` with no merge commits. `origin/development` has one newer commit
(`03fbf7d43`, a frontend dependency bump); `git merge-tree` reports a clean merge. **Merge with "Create a merge
commit"**; do not squash or rebase.

## Behavior verified (code review)

- Importer: the forward scheme comes from the adapted `reverse_proxy` transport (`tls` object present means
  `https`), also for handlers nested in subroutes. Extra TLS options on an imported upstream add a host warning.
  `ssl_forced` stays tied to the site.
- Validation: the service trims and lowercases the scheme, maps empty to `http`, and answers 400
  `forward scheme must be http or https` for any other value, for hosts and each custom location.
- Generator: an `https` scheme adds `{"protocol":"http","tls":{}}` to the `reverse_proxy` handler. No option that
  skips the certificate check was added anywhere in non-test code. Other stored values produce no transport.
- One-time reset: `MigrateForwardSchemes` is gated by the settings marker `migration.forward_scheme_tls_upstreams`,
  runs in one transaction, uses `UpdateColumn` (does not change `updated_at`), and runs before the first Caddy apply.
- Restore: the same reset is registered as a restore fix-up; fix-ups run before the Caddy reload in the restore
  pipeline (`backup_restore_safe.go`).
- Charon's own API as upstream: an `https` scheme keeps the plain transport and the hop headers, on the main route,
  the reset route and custom locations, and logs one warning per route per config generation.

## Container gates (throwaway `b801qa-*` containers on the rootless daemon, removed afterwards)

| Gate | Steps | Result |
|---|---|---|
| G1 upgrade | Booted the pre-change image to create the schema, seeded hosts with `https` and ` HTTPS `, a host with `http`, and an `https` custom location, then booted the new image on the same volume | **PASS**. One Info line: `Upstream scheme set to http for 2 proxy hosts and 1 custom locations`. All rows `http`, `updated_at` unchanged, marker written. Two further restarts logged nothing more. An `https` choice made after the marker was kept across restarts. The `http` host was untouched. |
| G2 generated config | Read the running Caddy config through the admin socket | **PASS**. `http` host and location: transport carries only the resolver Charon adds at load, no `tls`. `https` host and location: `tls: {}` plus the resolver; zero certificate-check skip keys in the whole config. Wire check: an `https` host pointing at a self-signed TLS app answered 502 with `tls: failed to verify certificate: x509: certificate signed by unknown authority`; an `http` host to a plain app answered 200. |
| G3 restore | Took a backup on the pre-change image holding `https` values and no marker, upgraded (boot reset ran), restored that backup through the API | **PASS**. Restore job `completed`, `caddy_reloaded: true`; the fix-up logged the same Info line and all restored rows are `http` with the marker present. Converse: a backup taken after the marker, holding an `https` choice, kept `https` on restore and logged nothing. |
| G4 Charon's own API | Host `127.0.0.1:8080` and a custom location `localhost:8080`, both `https` | **PASS**. Both routes (and the host's reset route) carry no `tls` and keep the hop headers; requests through both answered 200. One warning per route: `HTTPS is not used for Charon's own API, which serves HTTP; the connection stays on HTTP`. |

Fixture note: a first G2 attempt put two custom locations on one host; Caddy validation refused it with
`duplicate host with paths`. That is the open issue #1984 (two or more locations on one host fail the config check),
unrelated to this PR; the fixture was reduced to one location per host.

## Definition of Done

| Gate | Command | Result |
|---|---|---|
| E2E image | `.claude/skills/scripts/skill-runner.sh docker-rebuild-e2e` | Rebuilt, healthy |
| Targeted E2E (firefox) | `npx playwright test tests/integration/proxy-certificate.spec.ts --project=firefox` | 17 passed |
| Targeted E2E (firefox) | `npx playwright test tests/core/proxy-hosts.spec.ts --project=firefox` | 45 passed; no config-load errors in the E2E container log |
| Backend coverage | `scripts/go-test-coverage.sh` | 94.3% statements, 93.3% lines (gate 87%); caddy 97.7%, services 93.0%, routes 96.7%, handlers 93.5%; no failures |
| Frontend coverage | `scripts/frontend-test-coverage.sh` | 380 files, 4735 tests passed; 92.06% statements (no frontend diff). A first run failed on a coverage temp-file read while CodeQL ran in parallel; the rerun passed. |
| Patch coverage | `bash scripts/local-patch-report.sh` | Overall 91.8% (89/97), backend 91.8%, pass. The 8 uncovered lines were the reset's error branches; the QA test below covers them (targeted profile: `forward_scheme_migration.go` 100%). |
| GORM scan | `./scripts/scan-gorm-security.sh --check` | 0 critical, 0 high, 0 medium; passed |
| CodeQL | `lefthook run codeql` | Go: 1 result, suppressed (`go/cookie-secure-not-set`, `auth_handler.go:187`); JS: 0. Parity check passed. |
| Pre-commit | `lefthook run pre-commit --all-files` | 20 of 20 hooks passed |
| Full lint | `make lint-backend` (run last) | First run: 2 `govet` `shadow` findings in `forward_scheme_migration.go` (inner `err` shadowing the named return; not in the fast pre-commit config). Fixed (item 4 below); rerun after the last code edit: 0 issues. |
| Build | `cd backend && go build ./...` | passed |

## Changes made during QA (uncommitted)

1. `backend/internal/caddy/types.go`: restored the space in the `ReverseProxyHandler` doc comment
   (`// application: "none", ...`), which commit `b9c29e2eb` had dropped. Comment only.
2. `backend/internal/services/forward_scheme_migration_test.go`: reworded the `seedSchemeHost` comment; added
   `TestMigrateForwardSchemes_FailedStepChangesNothing` (fails the host update, the location update and the marker
   write in turn; expects the error, every stored scheme kept and no marker).
3. `backend/internal/api/routes/forward_scheme_startup_test.go` (new):
   `TestRegisterWithDeps_SetsStoredHTTPSSchemesToHTTPOnce` pins the start-up call (seeded `https` host and location
   become `http`, marker written, one Info line; `http` host untouched). Confirmed it fails when the start-up call
   is removed and passes with it.

4. `backend/internal/services/forward_scheme_migration.go`: renamed the two inner error variables (`countErr`,
   `markerErr`) so they do not shadow the named return; no behavior change. The migration tests (including the
   failure-step test from item 2) and the routes start-up test pass after the change.

Note: `lefthook run pre-commit --all-files` staged items 1 and 2 in the git index; items 3 and 4 are not staged.

## Follow-ups and notes

- The CodeQL suppression for `go/cookie-secure-not-set` has `review_by: "2026-12-05"`. It must be re-reviewed and
  extended (dated note in `reason`, per the file's convention) or it starts blocking local and CI CodeQL gates.
- The plan's commit table lists a routes test for the restore fix-up registration. No accessor exposes registered
  fix-ups from the routes package; G3 proves the registration at runtime and the start-up call is pinned by the new
  routes test.
- The self-upstream warning is logged per route per config generation: a host whose main route and a custom
  location both point at Charon's own API with `https` logs it twice per generation.
- Trivy: deferred to CI (`fix:` scope, no new feature surface).
