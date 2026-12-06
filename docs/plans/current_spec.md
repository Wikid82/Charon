# Documentation Batch + Signed Build Provenance: Implementation Plan

Closes #1289, #2066, #2149, #2152, #2188. Branch: `chore/docs-batch-2152` (one PR into `development`, commit slices below).
Date: 2026-12-05. Status: awaiting user review.

**Goal:** Clear four `documentation`-labelled issues in one PR, and make release images carry the signed SLSA build provenance the docs used to promise (#2152, user chose option A).

**Architecture:** #2152 adds one `actions/attest` build-provenance step beside the existing SBOM attestation in `docker-build.yml`'s `merge-and-publish` job and verifies it with the existing `scripts/ci/cosign-ci.sh`. The rest is docs, tests and one accessibility attribute.

**Tech Stack:** GitHub Actions, bash/bats, Go (testify), React/TypeScript (Vitest), Markdown.

## Global Constraints

- Conventional commits; no session attribution. #2152 slice is `feat(security): …` with a vague subject, e.g. `feat(security): publish signed build provenance for release images`.
- Never cite `docs/plans/current_spec.md` from code/tests/scripts/CI.
- Docs live under `docs/`; never edit `docs-site/docs/`. A new troubleshooting file must be added to `docs-site/zensical.toml` nav (list at lines ~49-59) and `bash docs-site/scripts/sync-docs.sh && cd docs-site && zensical build --strict` must pass.
- Vulnerability suppression files are untouched.
- Subagents run every command foreground/blocking and never commit/push; the main session commits.
- Scoped tests only; full suites and CI are for QA/CI.

## Priorities & Ordering

No critical/high findings. Task 3b surfaced #2188 (management lockout guard has no GeoIP service, medium); at the user's direction it is fixed in this PR as its own `fix:` commit, ahead of the 3b test, instead of a separate PR. #2152 is the only other behavioural change. Order: cheap docs first so a CI-pipeline problem in the last slice cannot block them: #1289 → #2066 → #2149 (3b after the #2188 fix) → #2152.

## Review Focus

1. Provenance step on a PR or feature-branch run: must not run (it needs a pushed digest). Guard with the same `if:` as "Attest SBOM".
2. OIDC transient failure ("no tokens available"): same retry-once pattern as the SBOM attest.
3. Docker Hub copy: has the same index digest but no provenance attestation. Docs must say verify against the GHCR copy, not imply Docker Hub carries it.
4. `cosign verify-attestation` rejecting an unknown `--type`: `slsaprovenance1` must be in the script's allowlist and tested.
5. Docs promising provenance for nightly or older releases: they must say "release images built after this change ships".

---

## Task 1: #1289 contributor note on large heredocs (`docs`)

**Files:** Modify `CONTRIBUTING.md` (add a short subsection under "Development Workflow", near the workflow/linting guidance).

- [ ] Add subsection "Large inline heredocs in workflows". Content: `actionlint` v1.7.12's shellcheck integration can hang indefinitely on a large quoted heredoc (`cat > f << 'EOF'`) in a `run:` step; `.github/actionlint.yaml` `ignore:` cannot prevent it and `-shellcheck` is repo-wide only; put large literal content in a checked-in file and `cp` it (precedent: `.github/pages/docs-index.html`, commit a73a3863). No size-check tooling is added (YAGNI, per the issue's "if it ever recurs").
- [ ] Verify: `markdownlint CONTRIBUTING.md` (or `lefthook run pre-commit` on commit) passes.
- [ ] Commit: `docs: note the actionlint hang on large workflow heredocs`. PR body uses `Closes #1289`.

## Task 2: #2066 troubleshooting note for refused forward target names (`docs`)

**Files:**

- Create: `docs/troubleshooting/forward-target-refused-name.md`
- Modify: `docs-site/zensical.toml` (add `"troubleshooting/forward-target-refused-name.md"` to nav after `proxy-admin-address.md`), `docs/features/orthrus.md` (Forward Targets section, ~line 396-414: one-line pointer).

Facts the page must state (verified in code): the proxy log line is `lookup <name> on 127.0.0.11:53: no such host`. Go prints the server from `resolv.conf`, but the query was answered by Charon's loopback name answerer (`backend/internal/network/upstreamdns/answer.go`), which returns an empty answer when every address of the name is one forward targets may not use (`filter(a)` → `refused++`), and Go reports that as `no such host`. Charon's own log carries the matching entry: `Upstream name answer: addresses forward targets may not use were not returned` (fields `count`, `listener`; warnings are rate-limited by `refusedBudget`, so only the first occurrences in a window appear, and the name is not logged). Fix path: compare the name's addresses with the refused ranges in [Forward Targets](../features/orthrus.md#forward-targets); a genuine DNS failure shows no such Charon warning. Write for novice users (CLAUDE.md docs rules), no internals such as file paths.

- [ ] Write the page with sections: What you see, What it means, How to check, How to fix.
- [ ] Add nav entry and the orthrus.md pointer.
- [ ] Verify: `bash docs-site/scripts/sync-docs.sh && cd docs-site && zensical build --strict` exits 0.
- [ ] Commit: `docs: explain the proxy log message for a refused forward target name`. `Closes #2066`.

## Task 3: #2149 follow-ups (six items, one commit each where practical)

**3a docs (items 1, 4)**

- `ARCHITECTURE.md` ~916: replace "The local network rule above" with a link/name of the section that holds the rule (~line 640; use its exact heading). ~917 Seeding bullet: add that `KeepManagementCountryListsExcludingLocal` runs once on upgrade, triggered when the `exclude_local_network` column is absent before `AutoMigrate`, and what it does (read the function in `backend/internal/` first; describe it accurately, do not guess). Mirror in `.github/instructions/ARCHITECTURE.instructions.md` if it carries the same text.
- `docs/features/access-control.md` (~line 106 list) and `docs/cerberus.md:275`: add the IPv4 link-local range `169.254.x.x` to the plain-word range lists, matching `network.LocalNetworkCIDRs()`.
- Commit: `docs: describe the local-network upgrade step and link-local range`.

**3b handler lockout test (item 2) and the #2188 fix it exposed**

- Add `TestAccessListHandler_ManagementLockoutOnLocalSwitchOff` (name flexible) next to existing `management_access_would_lock_out` handler tests (`backend/internal/api/handlers/management_guard.go:24` defines the code; find the access-list update handler test file). Scenario: management-assigned geo allow-list with `exclude_local_network=false`; PUT turning it to `true` for a request from a local-network client that would be locked out → response carries `management_access_would_lock_out`. Red/green: confirm it fails if the guard is bypassed.
- Verify: `cd backend && go test ./internal/api/handlers -run <name> -count=1`.
- Commit: `test: cover the management lockout response for the local-network switch`.
- Commits: `fix: wire the GeoIP service into the management lockout guard` (Closes #2188, red test first, then fix), which also carries the 3b test (`test:` slice for item 2 is folded into it).
**3c stale admin-whitelist tests (item 3)**

- Delete `TestValidateAdminWhitelist` (`settings_handler_helpers_test.go:30`) and `TestValidateAdminWhitelist_Strictness` (`settings_wave3_test.go:61`) from handlers after confirming `services/security_config_validation_test.go:10` covers every case (move any uncovered cases there first). Rename `TestSettingsHandlerWave4_PatchConfig_InvalidAdminWhitelistFromSync` (`settings_wave4_test.go:178`) to describe what it asserts (refused by the earlier check); read the test to pick the name.
- Verify: `go test ./internal/api/handlers ./internal/services -run 'AdminWhitelist|Wave4' -count=1`; `make lint-fast`.
- Commit: `test: remove duplicate admin whitelist tests and fix a stale test name`.

**3d accessibility (item 5)**

- `frontend/src/components/AccessListForm.tsx`: give the "Allow local network visitors" switch's help text an `id` and link it via `aria-describedby` on the control. Follow how other fields in the file/shared components do it.
- Test (Vitest, `AccessListForm` test file): assert the switch's `aria-describedby` equals the help text element id.
- Verify: `cd frontend && npx vitest run <AccessListForm test file>` and `npm run type-check`.
- Commit: `fix: link the local network switch help text to its control`.

**3e test consolidation (item 6)**

- Move `NormalizeAccessList` tests from `access_list_service_test.go` into `access_list_normalize_test.go` unchanged (helpers moved with them if only used there).
- Verify: `go test ./internal/services -run NormalizeAccessList -count=1` (same test count before/after).
- Commit: `refactor(test): consolidate NormalizeAccessList tests`. Then `Closes #2149` in PR body.

## Task 4: #2152 signed build provenance (`feat(security)`)

**Files:**

- Modify: `.github/workflows/docker-build.yml` (`merge-and-publish`), `scripts/ci/cosign-ci.sh` (line 42 allowlist; header comment line 6/8), `scripts/tests/cosign-ci.bats`.
- Create: `scripts/tests/docker-build-provenance.bats` (workflow guard, pattern of `scripts/tests/prune-workflow.bats`).
- Docs: `SECURITY.md` (~293), `docs/features/supply-chain-security.md` (~19, plus verify commands block), `docs/guides/supply-chain-security-user-guide.md` ("What Is Not Available Yet" row ~176, and a new verification step), `ARCHITECTURE.md` (~2236 and the "SLSA Build L3" wording: state the level actually achieved, "SLSA Build L2": GitHub-hosted runner + signed provenance; do not claim L3), `.github/instructions/ARCHITECTURE.instructions.md:1277`, `docs/guides/supply-chain-security-developer-guide.md` (ensure it does not describe local `security-slsa-provenance` output as what releases ship), `.claude/skills/security-slsa-provenance.SKILL.md` description lines (state it is a local dev helper, not the release pipeline).

**Interfaces:** `scripts/ci/cosign-ci.sh verify-attestation --image <ref> --identity <id> --type slsaprovenance1 --predicate-type https://slsa.dev/provenance/v1`.

- [ ] **Step 1 (red): bats.** In `cosign-ci.bats` add `verify-attestation accepts --type slsaprovenance1` (stub cosign prints one envelope whose payload's `predicateType` is `https://slsa.dev/provenance/v1`; expect success output `verified https://slsa.dev/provenance/v1 attestation on <image>`). In `docker-build-provenance.bats` assert, on `docker-build.yml`: a step "Attest build provenance" uses `actions/attest` with no `sbom-path`, `push-to-registry: true`, `subject-digest: ${{ steps.merge.outputs.digest }}`, has the same `if:` as "Attest SBOM", a "(retry)" twin exists, and a "Verify build provenance (GHCR)" step passes `--type slsaprovenance1`. Run `bats scripts/tests/cosign-ci.bats scripts/tests/docker-build-provenance.bats`; expect FAIL.
- [ ] **Step 2: script.** Add `slsaprovenance1` to `ATTESTATION_TYPES`; update header comments. Note `cmd_attest` also accepts the allowlist; acceptable (documented as verify-only use).
- [ ] **Step 3: workflow.** After the SBOM attest pair add "Attest build provenance" (`id: attest-provenance`, `continue-on-error: true`) and "Attest build provenance (retry)" (`if: steps.attest-provenance.outcome == 'failure'`), copying the SBOM steps minus `sbom-path` (same pinned `actions/attest` SHA, same `subject-name`/`subject-digest`/`push-to-registry`). After the SBOM verify steps add "Verify build provenance (GHCR)" using `COSIGN_CI_PROPAGATION_DEADLINE`, `$SIGNER_IDENTITY`, `--type slsaprovenance1 --predicate-type https://slsa.dev/provenance/v1`. GHCR only: Docker Hub gets no provenance (Review Focus 3). Permissions already include `id-token: write`/`attestations: write`; update their comments to mention provenance. Raise `timeout-minutes` only if the existing 35 leaves under ~5 minutes of margin; justify in the commit body.
- [ ] **Step 4: green + lint.** `bats` run above passes; `actionlint .github/workflows/docker-build.yml` clean (watch for the #1289 hang: run with a timeout).
- [ ] **Step 5: docs.** Replace every "not published / tracked in #2152" statement with the real behaviour: release images built after this change ship carry signed provenance on the GHCR copy; verify with `gh attestation verify oci://ghcr.io/wikid82/charon:<ver> --repo Wikid82/Charon --signer-workflow Wikid82/Charon/.github/workflows/docker-build.yml --predicate-type https://slsa.dev/provenance/v1` and `cosign verify-attestation --type slsaprovenance1 --certificate-identity=<exact workflow identity used in the existing Step 2> --certificate-oidc-issuer=https://token.actions.githubusercontent.com <image>`. Keep the "what's not available yet" table row, rewritten: "Build-origin record: images built after this change ships; GHCR copy only; not the nightly image or older releases." Keep user-guide language plain. `grep -rn '#2152' --include=*.md .` must return no stale "tracked in" lines.
- [ ] **Step 6: verify.** `bash docs-site/scripts/sync-docs.sh && cd docs-site && zensical build --strict`; `bash scripts/ci/check-no-current-spec-refs.sh`.
- Commits: (a) `test: expect signed provenance on release images` (red bats), (b) `feat(security): publish signed build provenance for release images` (script + workflow), (c) `docs: document how to verify build provenance`. `Closes #2152` in PR body.

**Proof limits:** the workflow step cannot run before merge (PR runs skip attestation). It is proven on the first `development` push after merge by the in-job verify step; the PR body must say so, and the user-facing docs wording ("images built after this change ships") stays accurate either way. If that verify step fails post-merge, fix forward as a `fix(ci)` commit.

## Definition of Done (QA, once at the end)

`qa-security`: bats files above; handler/services scoped Go tests, then `scripts/go-test-coverage.sh`; `make lint-backend` (Go test edits); frontend scoped Vitest + `scripts/frontend-test-coverage.sh` + `npm run type-check`; `scripts/local-patch-report.sh`; `lefthook run pre-commit`. E2E not applicable (no UI flow change beyond an `aria` attribute). Security scans run locally because Task 4 is `feat(security)`.

## PR

Single PR into `development`, title `docs: batch documentation follow-ups and publish signed build provenance`, body lists the four `Closes #…` lines and the proof-limits note. No attribution lines.
