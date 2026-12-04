# QA Report: Cosign v3.1.6, Signed Release Assets and SBOM Attestations

- Branch: `chore/cosign-v3` (14 commits on `origin/development`, head `5111722d3`)
- Date: 2026-12-03
- Spec: `docs/plans/current_spec.md` (closes #2147, #2148)
- Scope: CI workflows, shell helpers and bats suites, `renovate.json`, `release-please-config.json`, suppression
  files, docs.

## Verdict

**Approved.** The first pass requested changes for one blocking defect (D1) and four smaller findings. The fix
commits resolve all of them:

- `2ca094ceb`: D1 and D3, plus a regression bats suite wired into `quality-checks.yml`.
- `26bb550e4`: D4.
- `5111722d3`: D2.

The re-verification below ran against the real public images (read-only) and passed every affected gate. No
exploitable security issue was found. D5 (optional hardening and a transition note) remains, with no action
required.

## Scope Confirmation

`git diff --name-only origin/development...HEAD` lists no file under `backend/`, `frontend/` or `agent/`, and no
`.go`, `.ts`, `.tsx` or `.css` file. So the Go and frontend unit suites, coverage gates,
`scripts/local-patch-report.sh` (no changed lines to report), the GORM scan, type-check, builds and Playwright
were not run. None of them covers any changed line. CodeQL and Trivy source scans are left to CI because the
branch has no `feat:` commit. `make lint-backend` (full golangci with gosec) passed with 0 issues on the first
pass. Since then, no Go file has changed and QA edited only this report, so it was not re-run.

## Checks Run (final head `5111722d3`)

| Check | Result |
| --- | --- |
| bats: `cosign-ci`, `release-assets`, `supply-chain-binding`, `supply-chain-workflow` (new) | 78/78 pass |
| bats (related): `check-no-current-spec-refs`, `detect-release-commit`, `check-nightly-sequencing`, `generate-changelog`, `prune-workflow` | 52/52 pass |
| shellcheck `--severity=error` (as CI runs it) on the 3 scripts; the new bats file at warning level | clean |
| actionlint, all workflows | clean |
| YAML parse of `.grype.yaml`, `supply-chain-verify.yml`, `quality-checks.yml` | valid |
| `renovate-config-validator --strict renovate.json` (first pass; unchanged since) | validated |
| `lefthook run pre-commit` on all branch files | all hooks pass, working tree unchanged |
| `check-no-current-spec-refs.sh --all` | pass |
| docs-site `sync-docs.sh` + `zensical build --strict` (scratch venv) | pass, no issues |
| `make lint-backend` (first pass; no Go changes since) | 0 issues |
| Diff scan for tokens and secrets (Gotify, PATs, keys) | none |

## Re-verification of the Findings

### D1 (HIGH): mixed-case image references: RESOLVED

What changed:

- `supply-chain-verify.yml` sets a workflow-level `IMAGE_NAME: wikid82/charon` and builds every GHCR and Docker
  Hub reference from it. Those are the image check, the SBOM action and its Syft fallback, the digest, the binding
  check, and both signature and both attestation steps.
- `repository_owner` no longer appears in the file.
- `scripts/tests/supply-chain-workflow.bats` guards against both regressions: `repository_owner` appearing again,
  or an upper-case `ghcr.io/` or `docker.io/` reference. The suite runs in the `cosign-ci-tests` CI job.

I ran the workflow's steps by hand against the public `latest` image, read-only, with a checksum-verified Cosign
v3.1.6:

| Step | Result |
| --- | --- |
| Image check: `docker manifest inspect ghcr.io/wikid82/charon:latest` | exists (before the fix: `invalid reference format`) |
| Digest via `imagetools inspect` | `sha256:accc8e69…5b64d4`, the same digest on `docker.io/wikid82/charon:latest` |
| `identity-for-tag --tag latest --ref refs/heads/main` | `docker-build.yml@refs/heads/main` |
| Revision label used by the binding check | present (`fb58f519…`, 40 hex) |
| Signature, GHCR | pass |
| Signature, Docker Hub | pass |
| SBOM attestation, GHCR | pass |
| SBOM attestation, Docker Hub | **fails, as expected**: `none of the attestations matched the predicate type: cyclonedx, found: https://sigstore.dev/cosign/sign/v1` |

Why the Docker Hub attestation fails, and why that is acceptable:

- Today's `latest` was built before #2148, so on Docker Hub it carries only a signature and the legacy
  `cosign attach sbom` tag. There is no attestation yet.
- The job therefore fails on old images, which is the intended negative result of spec proof P3.
- In real use the window is short. `supply-chain-verify` uses `main`'s copy, so `verify-signatures` starts only
  after promotion. The promotion push to `main` rebuilds and republishes `latest` (`docker-build.yml:434`) with
  the new attestation steps.
- The one remaining risk: if that main build were skipped, the Monday scheduled run would fail on the old
  `latest`. A release note is worth adding (see D5).

### D2 (MEDIUM): withdrawn advisory still suppressed: RESOLVED

- GHSA-x6gf-mpr2-68h6 / CVE-2026-4427 (withdrawn 2026-03-30) is removed from `.grype.yaml`, `.trivyignore` and
  `SECURITY.md`, along with all its cross-references. A repo-wide grep finds no remaining mention in the
  suppression files or in either `audit-ci.json`.
- Alias consistency for the remaining pgproto3/pgx entries, from a re-scan of the `latest` image with
  suppressions disabled:
  - Grype reports **GHSA-jqcq-xjh3-6g23** as the primary ID, with **CVE-2026-32286** as a related ID. It also
    reports GHSA-j88v-2chj-qfwx with CVE-2026-41889. This explains why CVE-2026-32286 did not appear as a
    primary Grype ID in the dev agent's run.
  - **Trivy reports CVE-2026-32286** (`github.com/jackc/pgproto3/v2`, HIGH) and CVE-2026-41889 (LOW). It uses
    CVE IDs, not GHSA IDs.
  - Both IDs of each pair stay suppressed in `.grype.yaml` (`:184`/`:260`, `:317`/`:329`) and in
    `.trivyignore`, so they are in sync as the hygiene rule requires.
- Re-scan with the repo's suppressions applied:
  - Trivy with `--ignorefile .trivyignore`: 0 unsuppressed findings.
  - Grype with `-c .grype.yaml`: 18 ignored and 0 HIGH/CRITICAL. Medium/low `sqlite` findings remain. They were
    never suppressed and existed before this branch.
- Every remaining entry was reported by at least one scanner, and none has passed its expiry (`2027-01-01`).

### D3 (LOW): `${{ }}` inside `run:`: RESOLVED

Every expression left in `supply-chain-verify.yml` is in an `env:` block or a `with:`, `name:` or `outputs`
key. None is inside `run:`. The tag, outcomes, run URL and image reference now reach the shell only through
`env:`. The original pattern was not exploitable (first-pass analysis: only actors with write access control the
tag), so no advisory is needed.

### D4 (LOW): docs nits: RESOLVED

- In `security-sign-cosign.SKILL.md` Example 3, each step now has its own `env:` with `DIGEST`, `IMAGE` and
  `SIGNER_IDENTITY`. The image is the lower-case `ghcr.io/wikid82/charon`, there is no `${{ }}` in `run:`, and
  references are quoted.
- User Guide Step 3 now describes the stderr verification note correctly. The command still produces
  `Format: CycloneDX 1.7  Parts: 1727` on 0.51.11.

### D5 (LOW): open, no action required

- `release-assets.yml` sets `GH_TOKEN` at job level. Optional hardening: scope it to the steps that call `gh`.
- Transition: images built before #2148 fail the Docker Hub attestation check until they are rebuilt (see D1).
  Worth a release note.

## Out-of-Scope Findings for the Orchestrator

Image references are built from `github.repository_owner` in two more places. Neither file is part of this
branch; file an issue for each if they are not lower-cased downstream:

- `security-weekly-rebuild.yml:60`
- `e2e-tests-split.yml:120`

## Security Review Summary

These conclusions from the first pass are unchanged.

- **Permissions**:
  - `release-assets.yml`: `permissions: {}` at workflow level. `sign` has `id-token: write` and only reads
    otherwise. `publish` has `contents: write` and `attestations: read`. `stuck-drafts` has `contents: write`,
    which it needs only to see drafts, and the workflow documents that.
  - The caller in `release-please.yml` grants a matching superset.
  - `supply-chain-verify.yml` dropped `id-token` and `attestations: write`. `verify-signatures` is read-only.
- **Injection**:
  - All trigger context reaches the shell through `env:`.
  - `inputs.version` and dispatch tags are validated.
  - Identity regexps must be anchored with `^` and `$`.
- **Signing**:
  - Publishing happens only from `refs/heads/main`, enforced by two separate guards.
  - The SBOM that gets signed comes only from an attestation that `gh attestation verify` checked against
    `docker-build.yml` on main.
  - No verification step has `continue-on-error`, `|| echo` or `--insecure-ignore-tlog`.
- **Triggers**: The `release:` trigger was removed and no `pull_request_target` was added. Jobs run by
  `workflow_run` check out the default branch with `persist-credentials: false`.
- **Secrets**: The diff contains no secrets.
