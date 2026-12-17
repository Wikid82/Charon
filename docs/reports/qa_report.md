# QA Report: Move to the StyxWorks Organization

- Branch: `chore/move-to-styxworks` (10 commits over `origin/development`), head `eb8a0a206`
- Date: 2026-12-17
- Scope: the whole branch (`2a8316216..eb8a0a206`): Go module path move, image names and legacy aliases,
  signature identities, prune scripts, toolchain image move by digest, legacy-owner guard, docs, and the
  What's New image-move notice. Plan: `docs/plans/current_spec.md` (Rev 3.1, Supervisor approved).
- Verdict: **READY after the QA fixes below are committed.** One gate failed on the branch as handed over
  (2 frontend unit tests, finding F-1). QA fixed it in the tree. The suppression audit found 3 stale entries
  (F-2), which QA also removed. No critical or high findings remain open.

## Definition of Done results

| # | Gate | Result | Detail |
|---|---|---|---|
| 1 | Targeted E2E, firefox: `tests/settings/whats-new-changelog.spec.ts`, `tests/core/auth-rate-limit.spec.ts`, `tests/orthrus-agent-install.spec.ts` | PASS | 33/33 (including setup), on an image built from this tree (see E2E environment notes) |
| 1 | Targeted E2E, `--project=security-tests` (firefox locally): `tests/security/geoip-unenforced-alert.spec.ts` | PASS | 4/4: setup, shard setup, and both geoip tests |
| 1.5 | GORM security scan (`--check`) | PASS | 0 issues. Model files changed only by the import-path move |
| 2 | Local patch coverage preflight | PASS | Overall 94.3% (33/35), backend 100% (19/19), frontend 87.5% (14/16), agent n/a. Uncovered: `frontend/src/pages/AccessLists.tsx:300`, `frontend/src/pages/Security.tsx:369` (one link URL line each) |
| 3 | CodeQL + Trivy (local) | Deferred to CI, plus image scans | Branch has no `feat:` commit, so per CLAUDE.md CodeQL is deferred to CI. Grype and Trivy were still run on the built image for the suppression audit: 0 high/critical with suppressions on |
| 4 | `lefthook run pre-commit --all-files` | PASS | All 23 hooks pass. 0 errors. 100 pre-existing `playwright/no-skipped-test` warnings. A plain `lefthook run pre-commit` with nothing staged skips every hook, so `--all-files` was used. QA-edited files were re-checked afterwards |
| 5 | `make lint-backend` (full `.golangci.yml`, gosec on tests) | PASS | 0 issues |
| 5 | `make lint-agent` / `make lint-plugins` | PASS | 0 issues each |
| 6 | Backend coverage (`scripts/go-test-coverage.sh`) | PASS | 94.6% statements, 93.6% lines (gate 87% lines) |
| 6 | Frontend coverage (`scripts/frontend-test-coverage.sh`) | PASS after F-1 | First run: **exit 1**, 2 failed tests. After the fix: 428/428 files, 5366 passed, 2 todo. 92.16% statements, 93.35% lines |
| 7 | `npm run type-check` | PASS | |
| 8 | Builds | PASS | `backend go build ./...`, `agent go build` + `go test ./...`, `plugins/powerdns` build + vet, `frontend npm run build` (initial-chunk check passes) |
| 9 | All `scripts/tests/*.bats` | PASS | 628/628, before and after the QA edits |
| - | Legacy-owner guard (`scripts/ci/check-legacy-owner-refs.sh --all`) | PASS | Re-run after the QA edits |
| - | `scripts/ci/check-no-current-spec-refs.sh --all` | PASS | |
| - | Suppression expiry guard | PASS | 10 dated entries, 0 failing |
| - | npm audit (root, frontend) | PASS | 0 vulnerabilities. Both `audit-ci` allowlists are empty |

## E2E environment notes

- The `docker-rebuild-e2e` skill **cannot build this tree yet**. The Dockerfile now pins
  `ghcr.io/styxworks/charon-toolchain@sha256:49a302c7…`, and that name does not exist until the PR's
  `toolchain-image` run adopts it (`not found` from the registry). The same digest exists under
  `ghcr.io/wikid82/charon-toolchain`. QA built the image with a build-arg override only:
  `docker build --build-arg VERSION=dev --build-arg CHARON_TOOLCHAIN_IMAGE=ghcr.io/wikid82/charon-toolchain -t charon:local .`
  Because the digest is the same, the image content is the same. No files were changed. The changelog fixture
  was injected and then reverted, as the skill does.
- On this host, port 8080 is held by Nextcloud AIO and port 2020 by VS Code port forwarding. The container
  was started with a scratchpad compose override (`127.0.0.1:38081->8080`, `127.0.0.1:32021->2020`, `8180->80`).
  Tests ran with `PLAYWRIGHT_BASE_URL=http://127.0.0.1:38081 EMERGENCY_SERVER_PORT=32021`.
- The Playwright Firefox build (v1586) had to be installed (`npx playwright install firefox`).

## Findings

### F-1 (blocking, fixed in tree): new notice broke two AppearanceSettings unit tests

- Where: `frontend/src/components/dialogs/WhatsNewModal.tsx:64-67` (`ImageMoveNotice` reads `i18n.language`),
  `frontend/src/pages/__tests__/AppearanceSettings.test.tsx:74-111` (the `react-i18next` mock returned only `t`)
- Evidence: `TypeError: Cannot read properties of undefined (reading 'language')` in "clicking the revisit link
  opens the browse-mode What's New modal" and "closing the browse-mode modal (Close button) hides it again".
  `frontend-test-coverage.sh` exited 1.
- Root cause: the component is correct, since the real `useTranslation()` always returns `i18n`. The test
  mock was incomplete.
- Fix: the mock now also returns `i18n: { language: 'en' }`. The file passes 36/36, and the full frontend gate passes.
- Process note: this failure reached QA after implementation and Supervisor review. Dev agents run scoped
  tests only, and this test file sits outside the files the notice commit touched.

### F-2 (suppression hygiene, fixed in tree): stale vulnerability suppressions

`SECURITY.md` changed on this branch, so the mandatory audit ran. The image was built from this tree,
and both scan DBs were from 2026-12-16/17.

- Grype with `ignore: []`: CVE-2026-38755 (busybox 1.38.0-r10) and GHSA-mgcc/4w3g/vvm8 (go-jose v3.0.5 in Caddy).
- Trivy without `--ignorefile`: CVE-2026-116585/116586/116587 (go-jose). Alpine 3.25.1 OS packages: 0 findings.
- Not reported by either scanner, so removed from `SECURITY.md`, `.trivyignore` and `.grype.yaml` together:
  - CVE-2026-119586: sqlite is now 3.54.1-r1. Both grype entries (`sqlite`, `sqlite-libs`) were removed.
  - CVE-2026-38753 and CVE-2026-38754: busybox is now 1.38.0-r10.
- Kept: CVE-2026-38755. Grype still matches it, and the entry is narrowed to that single CVE in all three
  files. Also kept: the go-jose set, which both scanners still report.
- `scripts/tests/check-suppression-expiry.bats` test 20 asserts on the live tree. Its counts were updated
  from 18 to 10 entries.
- After the edits: `grype -c .grype.yaml --fail-on high` exits 0, and Trivy `--severity HIGH,CRITICAL --exit-code 1` exits 0.
- Heads-up: every remaining suppression expires on 2027-01-01. The expiry guard's 14-day warning window
  opens on 2026-12-18.

### F-3 (medium, CI sequencing, needs no code change): first PR run fails until the toolchain is adopted

- Where: `Dockerfile:18` now points at `ghcr.io/styxworks/charon-toolchain`.
  `quality-checks.yml` `verify-toolchain-pin` and the `docker-build.yml` / e2e builds have no ordering
  against `toolchain-image.yml`, which runs the adopt step.
- Effect: on the PR's first push, every job that pulls the toolchain fails with "does not resolve in GHCR"
  until `toolchain-image` has adopted `:caddy-crowdsec-d5fe1d4947f53a08`.
- Action: after the `toolchain-image` run succeeds, re-run the failed jobs. This is a one-time effect of the move.

### F-4 (medium, decision for the user): `charon-toolchain` visibility under StyxWorks

- Where: plan step B3 makes `charon` and `orthrus` public, but not `charon-toolchain`. The legacy
  `ghcr.io/wikid82/charon-toolchain` was public.
- Effect: if the adopted package stays private, local `docker build .` fails for anyone without GHCR
  read access to the org. That includes the `docker-rebuild-e2e` skill and contributors. CI is not
  affected because it logs in with `GITHUB_TOKEN`.
- Suggested action: make `ghcr.io/styxworks/charon-toolchain` public in step B3, as the legacy one was.

### Token destination audit: PASS

Every credential is sent only to a literal host:

- `docker login` / `docker/login-action`: `ghcr.io` and `docker.io` (literals or `GHCR_REGISTRY`/`DOCKERHUB_REGISTRY`
  env literals).
- `scripts/ci/publish-legacy-aliases.sh`: `docker login docker.io` / `ghcr.io` only. It uses `--password-stdin`
  and never puts a token on the command line.
- `scripts/prune-ghcr.sh`: `ghcr.io/token`, `ghcr.io/v2/...` and `api.github.com`. `docker-build.yml` PR-files
  lookup: `api.github.com`. `nightly-build.yml` digest lookup: `ghcr.io`. `verify-toolchain-pin.sh`: `regctl`
  login to `ghcr.io`.
- One exception that predates this branch: `scripts/prune-dockerhub.sh:61-63,99,227` sends the Docker Hub
  credential and JWT to `hub.docker.com`. That is Docker Hub's own API host and is required for tag
  listing and deletion, but it is not the literal `docker.io`. The branch only added the namespace-owner check there.
- Cosign uses GitHub OIDC for Sigstore and no stored secret.
- No token, `Authorization` header or credential was added to backend or frontend code. The new update-check
  and agent URLs carry no auth.

## Files changed by QA (uncommitted)

- `frontend/src/pages/__tests__/AppearanceSettings.test.tsx` (F-1)
- `SECURITY.md`, `.trivyignore`, `.grype.yaml`, `scripts/tests/check-suppression-expiry.bats` (F-2)
- `docs/reports/qa_report.md` (this report)

Suggested commits: `test: give the AppearanceSettings i18n mock a language for the image-move notice` and
`chore: drop suppressions for CVEs fixed in the current Alpine packages`.
