# Cosign v3.1.6: Signed Release Assets, SBOM Attestations, and Verification That Runs

Status: REVISION 3. It folds in supervisor review 1 (B1, B2, S1–S4, nits), review 2 (R1–R5) and the user's decision on #2147
(option B: draft release → sign → upload → publish; immutable releases stay on). Date: 2026-12-03.
Base: `development` + `e08734ba6` (Cosign v3.1.6 pin). Branch: `chore/cosign-v3` → one PR into `development`.
No worktrees.

Closes **#2147** and **#2148**. Related: **#2150** (now rated **critical**, separate hotfix PR into `main`, ships
first; §7), **#2151**, **#2152**.

Previous spec archived at `docs/plans/archive/2026-11-06_whats-new-pipeline-build-versions-1873_spec.md`
(PR #1873).

Workflow rule for every new or changed step: trigger context (`github.*`, `needs.*`, `steps.*`, `inputs.*`) reaches
shell code only through `env:`. Never put `${{ }}` inside `run:`.

---

## 1. Introduction

Make every Cosign/Sigstore use in the repo work as intended under Cosign v3.1.6, and prove it:

1. **#2147**: every release gets a CycloneDX SBOM plus its Sigstore bundle (`.sigstore.json`) as release assets.
   They are signed and verified while the release is still a **draft**, and the release is published only after
   that. Releases stay immutable.
2. **#2148**: `cosign attach sbom` is replaced with SBOM attestations on GHCR and Docker Hub, for release/dev and
   nightly images.
3. **Sweep**: every verification runs where it can fail, uses exact identities, and has no
   `continue-on-error`, `|| echo` or `--insecure-ignore-tlog` escape. The user docs show commands that work.

Out of scope, filed: registry prune (#2150, its own PR, first), Orthrus signing (#2151), signed SLSA provenance
(#2152).

---

## 2. Research Findings

### 2.1 How images, releases and signatures are produced today

```text
push main (release PR merged)
 ├─ release-please.yml  → tag vX.Y.Z + published GitHub Release (GITHUB_TOKEN; no assets; immutable once published)
 │                        GITHUB_TOKEN events start no workflows → no `release`/tag-triggered runs anywhere
 └─ docker-build.yml    → setup: detect-release-commit.sh → is_release, version X.Y.Z
     build-amd64/arm64 → merge-and-publish: index digest D on GHCR + Docker Hub (parity-checked)
       ├ syft SBOM (CycloneDX) → actions/attest (GHCR referrer + GitHub attestation API)
       ├ cosign sign GHCR@D, docker.io@D
       └ cosign attach sbom docker.io@D (deprecated, #2148)
 workflow_run "Docker Build" → supply-chain-verify.yml (main's copy): verify-sbom runs; release-gated jobs never run
nightly-build.yml (schedule, main's copy) → index D → SPDX SBOM → cosign sign ×2 → cosign attach sbom docker.io@D
```

### 2.2 Verified facts

All checks used a checksum-verified Cosign v3.1.6 binary and read-only calls against published artifacts.

| # | Check | Result |
| --- | ------- | -------- |
| E1 | `verify-blob --help` | No `--signature`/`--certificate`; has `--bundle`, `--certificate-identity[-regexp]`. |
| E2 | `attach sbom` / `download sbom` help | Both print a deprecation `WARNING` and say to use SBOM attestations instead. |
| E3 | `attest --type` | `... \| spdxjson \| cyclonedx \| ... \| slsaprovenance1 \| custom` |
| E4 | `cosign verify` `ghcr.io \| docker.io/wikid82/charon:{latest,0.51.11,nightly,dev}` | All verify |
| E5 | Signer SANs | Release/`latest`: `https://github.com/Wikid82/Charon/.github/workflows/docker-build.yml@refs/heads/main`; `dev`: `…@refs/heads/development`; scheduled nightly: `…/nightly-build.yml@refs/heads/main` |
| E6 | Image tags | `charon:v0.51.11` → `MANIFEST_UNKNOWN`; `charon:0.51.11` exists |
| E7 | Releases | `v0.51.11` has 0 assets; there has never been a `supply-chain-verify` run with `event=release` |
| E8 | `cosign tree` | GHCR release: signature + CycloneDX attestation referrers. Docker Hub: signature referrer + legacy `.sbom` tag. GHCR `nightly`: signature only |
| E9 | Referrers API | GHCR 404 (fallback tag `sha256-<d>`); Docker Hub 200 (native) |
| E10 | Attestations | `cosign verify-attestation --type cyclonedx` (exact identity) on GHCR 0.51.11 OK; `gh attestation verify` OK for both registries (looked up by digest) |
| E11 | Predicate size | 1,715,236-byte CycloneDX bundle accepted by public Rekor v1 (`dsse` 0.0.1) |
| E12 | Doc identity strings | Lower-case `Wikid82/charon` regexps FAIL (the SAN is case-sensitive); `'.*'` accepts any GitHub signer; `cosign verify <img>` with no identity errors in v3 |
| E13 | Provenance | `verify-attestation --type slsaprovenance` → no match; only unsigned BuildKit provenance exists |
| E14 | `verify-blob --bundle` | Against Sigstore's own bundle: OK. Wrong identity and tampered blob both rejected |
| E15 | Offline key path (netns, no network) | `sign-blob --key --signing-config <empty>` + `verify-blob --key --insecure-ignore-tlog` OK |
| E16 | Cosign v2.6.6 | Verifies v3-made image signatures |
| E17 | Signature loss | GHCR `0.51.1`, `0.51.0`, `0.50.0`: `no signatures found`; Docker Hub `0.50.0` OK; prune run 46219307087 deleted 114 `sha256-*` tags |
| E18 | GitHub API path | `gh attestation verify oci://ghcr.io/wikid82/charon:0.51.0 --repo Wikid82/Charon --signer-workflow Wikid82/Charon/.github/workflows/docker-build.yml --predicate-type https://cyclonedx.org/bom` OK, even after the prune |
| E19 | Orthrus | `no signatures found` |
| E20 | Immutable releases | `GET /repos/Wikid82/Charon/immutable-releases` → `{"enabled":true}`. `gh release verify v0.51.11` → `✓ verified` (GitHub's release attestation already exists) |
| E21 | release-please in the pinned action | `step-security/release-please-action@26a11e19…` (v4.4.1) bundles release-please ^17.3. The bundled config schema has `draft` and `force-tag-creation`. Bundled `createRelease`: when `forceTag`, it first calls `git.createRef refs/tags/<tag>` at the release SHA (a 422 "already exists" is ignored), then `repos.createRelease({draft})` |
| E22 | release-please previous-release lookup | The bundled release iterator keeps only releases where `tagCommit` exists (`.filter(release => !!release.tagCommit)`), and drafts are included. A draft **without** a tag is invisible, and the next release PR would then walk past it (upstream docs say the changelog can include the whole history). With `force-tag-creation` the tag exists at once, so a draft is found like a published release |
| E23 | Consumers of "latest release" / tags | `backend/internal/services/update_service.go:43` calls `…/releases/latest`; the public API never returns drafts, so the update notice appears only after publish. `scripts/generate-changelog.sh:156,182` and `scripts/ci/detect-release-commit.sh:106,169` use git **tags** (`force-tag-creation` keeps today's tag timing). Nothing reads release bodies. No `release`/tag-triggered workflow exists. `caddy-major-monitor.yml` lists upstream Caddy releases (unrelated). There is no auto-versioning workflow; the mention in `weekly-nightly-promotion.yml:439` is stale text (nit, untouched) |
| E24 | 0.48.0 index children | amd64, arm64 and the BuildKit attestation manifest all return 200 today |
| E25 | merge-and-publish duration | Last 5 main runs took 3m43s–5m43s against `timeout-minutes: 10` |

### 2.3 Findings

| ID | Where (file:line) | Evidence | Sev | Fix |
| ---- | ------------------- | ---------- | ----- | ----- |
| F1 (#2147) | `supply-chain-verify.yml:805-899` | Release-gated, so it never runs (E7). No assets (E7). Removed v2 flags (E1). `RELEASE_TAG` unset (`:826-829`). `\|\| exit 0` + `continue-on-error` + it never fails (`:831-898`). Unanchored regexp. Releases are immutable (E20), so assets cannot be added after publish | medium | Commit 4 |
| F2 (#2148) | `docker-build.yml:1415-1421`; `nightly-build.yml:448-454` | Deprecated attach (E2); nightly has no attestation (E8) | low | Commit 3 |
| F3 | `supply-chain-verify.yml:697-803` | Never runs; wrong `v` tag (E6); ignore-tlog fallback (`:738-751`); Docker Hub step can't fail (`:753-762`); placeholder provenance step; unanchored regexps | medium | Commit 5 |
| F4 | `docker-build.yml:1379-1413`; `nightly-build.yml:413-446` | Signed but never verified; four copied retry loops with `${{ }}` in `run:` | low | Commits 2, 5 |
| F5 | `supply-chain-verify.yml:20-26` | Unneeded `id-token`/`attestations: write` | low | Commit 5 |
| F6 | `supply-chain-verify.yml:108-143` | Dispatch tag mapping is wrong for branches; a missing image only warns | low | Commit 5 |
| F7 | `renovate.json:290-305` | Cosign regex captures the `v` while `extractVersion` strips it, unlike the Syft/CodeQL trackers. Likely to write `3.1.7` without the `v` | medium | Commit 1 |
| F8 | `SECURITY.md:355`; user guide `:47,74,104,215,236`; dev guide `:320-321,426`; `features/supply-chain-security.md:51` | Failing or match-all identities (E12) | medium | Commit 6 |
| F9 | same docs + `ARCHITECTURE.md:2233,2246`, instructions `:1288` | No-identity verify; `v1.0.0` tags; `download sbom` on GHCR; non-existent assets; unpinned, unchecksummed installs | medium | Commit 6 |
| F10 | `SECURITY.md`, features, user guide, `ARCHITECTURE.md`, `README.md:257`, `docs/features.md:452` | Claims signed SLSA provenance / L3 (E13) | medium | Commit 6 removes the claims; #2152 |
| F11 | `security-sign-cosign.SKILL.md:169,175,309`; `run.sh:178,219` | Unanchored example identities | low | Commit 6 |
| F12 | `containerization-docker-best-practices.instructions.md:435,438` | `-key` is deprecated | low | Commit 6 |
| F13 | `docker-build.yml:880` | `merge-and-publish` `timeout-minutes: 10`, already up to 5m43s (E25); this PR adds a Docker Hub attest and four verify calls with retries | low | Commits 3, 5 (raise to 20) |
| F14 | `scripts/prune-ghcr.sh:142-150`, `scripts/lib/prune-common.sh:13`, `container-prune.yml` (matrix charon + orthrus) | (a) `^sha256-` tags pruned after 7 days → release signatures/attestations lost (E17). (b) Every untagged version older than `KEEP_DAYS` (30) is deleted with **no reference check**: per-arch children, BuildKit attestation manifests and referrer manifests of kept, protected indexes. 0.48.0 (2026-11-13) children are alive today (E24) and fall past 30 days at the 2026-12-13 run | **critical** | #2150, hotfix PR into `main`, first |
| F15 | `orthrus-build.yml` | Unsigned (E19) | medium | #2151 |

None of these is an exploitable vulnerability in Charon. F14 destroys integrity evidence and release images; it opens
no attack path.

---

## 3. Priorities & Ordering

1. **#2150 / F14 (critical) first, as its own hotfix PR into `main`.**
   - **Stopgap: DONE.** With the user's approval, `container-prune.yml` was disabled and #2150 was labelled critical
     on 2026-12-03. The 2026-12-06 and 2026-12-13 runs therefore will not happen.
   - Keep the workflow disabled until the §7 fix is on `main`. A regex-only change would **not** have been enough,
     because untagged children would still be deleted.
2. **This PR**, in commit order: the Renovate pin fix, then a no-behavior-change foundation, then #2148, #2147, the
   verification fixes, and docs. It has no `feat` commit.
3. **#2152, #2151** (medium) come after; both reuse `scripts/ci/cosign-ci.sh`.

---

## 4. Technical Specifications

### 4.1 `scripts/ci/cosign-ci.sh` (Commit 2)

Bash, `set -euo pipefail`. Exit codes: 0 ok, 1 cosign failure after retries, 2 usage or guard error. Environment
seams: `COSIGN_BIN` (default `cosign`), `COSIGN_CI_ATTEMPTS` (3), `COSIGN_CI_RETRY_DELAY` (15), `COSIGN_CI_ISSUER`
(`https://token.actions.githubusercontent.com`).

| Subcommand | Arguments | Runs | Guards |
| ------------ | ----------- | ------ | -------- |
| `sign` | `--image <ref>@sha256:<64hex>` | `cosign sign --yes` (retry) | Digest-pinned (`^[^@[:space:]]+@sha256:[0-9a-f]{64}$`) |
| `attest` | `--image <digest ref> --predicate F --type cyclonedx\|spdxjson` | `cosign attest --yes --type T --predicate F` (retry) | Digest-pinned; F non-empty valid JSON; type allowlisted; logs F's byte size |
| `verify` | `--image R` + one of `--identity X` / `--identity-regexp ^…$` | `cosign verify … --certificate-oidc-issuer $ISSUER` (retry) | Exactly one identity flag; regexp anchored at both ends; never `--insecure-ignore-tlog` |
| `verify-attestation` | as `verify` + `--type T --predicate-type URI` | `cosign verify-attestation`, then each output line `.payload \| @base64d \| .predicateType` | Empty output or no line matching `URI` → 1 |
| `sign-blob` | `--file F --bundle B` | `cosign sign-blob --yes --bundle B F` (retry) | F exists; B afterwards has `mediaType == application/vnd.dev.sigstore.bundle.v0.3+json` |
| `verify-blob` | `--file F --bundle B` + identity | `cosign verify-blob F --bundle B …` (retry) | Both files exist; identity rules as `verify` |
| `identity-for-tag` | `--tag T --ref R --repo O/R` | prints `identity=…` or `identity_regexp=…` | Mapping below; unknown tag and no `refs/heads/*` ref → 2 |

Mapping (base `https://github.com/<Repo>/.github/workflows/`):

| Tag | Output |
| ----- | -------- |
| `latest`, `main`, `X.Y.Z`, `X.Y` | `identity=<base>docker-build.yml@refs/heads/main` |
| `dev`, `development` | `identity=<base>docker-build.yml@refs/heads/development` |
| `nightly`, `nightly-*` | `identity_regexp=^https://github\.com/<escaped Repo>/\.github/workflows/nightly-build\.yml@refs/heads/(main\|nightly)$` |
| other + `--ref refs/heads/<b>` | `identity=<base>docker-build.yml@refs/heads/<b>` |

Inline (same-job) image verification uses `SIGNER_IDENTITY: ${{ github.server_url }}/${{ github.workflow_ref }}`,
which is the SAN for a non-reusable workflow (E5). Release-asset verification never uses it; see §4.4.

Commit 2 also repoints the bare spec citations in comments: `docker-build.yml:451,453,834` and
`nightly-build.yml:219,279,631` become `§4.x of docs/plans/archive/2026-11-06_whats-new-pipeline-build-versions-1873_spec.md`.
Sections 4.4, 4.5, 4.7 and 4.10 exist there.

### 4.2 Tests: `scripts/tests/cosign-ci.bats` + `scripts/tests/helpers/cosign_fixture.bash`

A stub `cosign` records argv into `$BATS_TEST_TMPDIR/calls`; its exit codes and stdout are scripted.
`COSIGN_CI_RETRY_DELAY=0`. Cases:

1. Tag ref rejected (exit 2, no call). Digest ref signed with `--yes`.
2. Retry: fail, fail, succeed → 0 (3 calls). Always failing → 1 after N calls.
3. `attest`: missing, empty or invalid predicate, or a type not on the allowlist → 2. Otherwise exact argv.
4. `verify`: zero or two identity flags → 2. Unanchored regexp → 2. Default issuer passed. Never
   `--insecure-ignore-tlog`.
5. `verify-attestation`: empty output → 1; wrong `predicateType` → 1; one matching line among several → 0.
6. `sign-blob`: no bundle created → 1; wrong `mediaType` → 1; valid bundle → 0.
7. `verify-blob`: missing file or bundle → 2; argv includes `--bundle`.
8. `identity-for-tag`: every mapping row, plus regex-escaping of a `.` in the repo name.

CI: a new `cosign-ci-tests` job in `quality-checks.yml`, cloned from the prune bats job (`:193-219`): shellcheck,
then bats.

### 4.3 #2148: SBOM attestations (Commit 3)

`docker-build.yml` `merge-and-publish`:

- Replace `Attach SBOM to Docker Hub` with `cosign-ci.sh attest --image docker.io/${IMAGE_NAME}@${DIGEST}
  --predicate sbom.cyclonedx.json --type cyclonedx`, under the same `if:`.
- Keep `actions/attest` for GHCR. Its GitHub-API copy is the source for the release asset (§4.4) and survives
  registry pruning (E18).
- Add `Verify SBOM attestations` on GHCR, and on Docker Hub when `HAS_DOCKERHUB_TOKEN`, with
  `--predicate-type https://cyclonedx.org/bom --identity "$SIGNER_IDENTITY"`.
- Raise `timeout-minutes` from 10 to 20 (F13).

`nightly-build.yml` `build-and-push-nightly`:

- Add `attestations: write`.
- SBOM switches to CycloneDX (D3): `sbom-action format: cyclonedx-json`, fallback `-o cyclonedx-json=…`, and the
  check `.bomFormat=="CycloneDX" and (.components|type=="array")`. Grype is unaffected.
- Add `actions/attest` for GHCR (same pin, plus one retry). Replace the Docker Hub attach with `cosign-ci.sh attest`.
- Add the same verification step.

Consumers of the attached SBOM: no workflow, script, skill or Make target reads `.sbom` tags or calls
`download sbom`. The prune bats use `sha256-abcdef.sbom` only as fixture text. The one doc command is fixed in
Commit 6.

Size: the predicate is about 1.7 MB and the same `dsse` kind is already accepted (E11). `attest` logs the size and
has no fallback.

Multi-arch: everything targets index digest D, which has the same value on both registries (parity is enforced at
`docker-build.yml:1022-1037`).

### 4.4 #2147: draft → sign → upload → publish (Commit 4)

#### 4.4.1 release-please config

`release-please-config.json`, under `packages["."]`:

```json
"draft": true,
"force-tag-creation": true
```

What this does, per the bundled source (E21, E22) and the consumers found (E23):

| Concern | Effect |
| --------- | -------- |
| Tag | Created at the release SHA by `git.createRef` before the draft, the same moment as today. Made with `GITHUB_TOKEN`, so it starts no workflows (none listen for tags anyway) |
| Next-release detection | The draft has a tag, so the release iterator returns it. The changelog and version boundary are unchanged, including while a draft is stuck |
| Release PR labels | Unchanged: the PR is still labelled `autorelease: tagged` when the draft is created, so release-please never re-creates it. If a run dies between tag and release, the re-run ignores the existing tag (422) and creates the release |
| `detect-release-commit.sh` / `generate-changelog.sh` / What's New | They use git tags and the manifest, so nothing changes |
| Update checker (`update_service.go:43`, `/releases/latest`) | It sees the new version only after publish. Users are never told about a release before its signed SBOM exists. A stuck draft means no update notice (visible; see §4.4.4) |
| Images | Unchanged: version tags are pushed by docker-build regardless of release state, as today |
| Release attestation (immutable) | GitHub makes it at publish and covers the assets uploaded while in draft, so `gh release verify-asset` works for the SBOM and the bundle |
| `make_latest` | Set explicitly at publish to `legacy` (date and semver), so publishing an older stuck draft late never steals "latest" |

#### 4.4.2 New reusable workflow `.github/workflows/release-assets.yml`

The SBOM comes from GitHub's attestation API (the exact `actions/attest` predicate, verified against
`docker-build.yml@refs/heads/main`). This removes any dependency on artifact retention, so recovery is possible at
any time.

```yaml
name: Release Assets
on:
  workflow_call:
    inputs:
      version: { type: string, required: true }   # X.Y.Z (release-please `version` output)
      publish: { type: boolean, required: true }
  workflow_dispatch:
    inputs:
      version: { type: string, required: true }
      mode:    { type: choice, options: [dry-run, publish], default: dry-run }
  schedule:
    - cron: '30 10 * * *'   # daily stuck-draft detector only (job `stuck-drafts`)
permissions: {}
```

**Concurrency.** It is set at job level on `sign` and `publish`:
`group: release-assets-${{ inputs.version }}`, `cancel-in-progress: false`. The group key depends only on the
version, so the release-please caller and a manual recovery dispatch for the same version are serialised and never
cancel each other. Different versions run in parallel. The `stuck-drafts` job has no version and uses no group.

**Signer identity.** For a reusable workflow, the certificate SAN is the *called* workflow's ref (`job_workflow_ref`).
The only callers are `release-please.yml`, which runs only on pushes to `main`, and a dispatch from `main`. Both
therefore sign as `https://github.com/Wikid82/Charon/.github/workflows/release-assets.yml@refs/heads/main`. That is
the documented, hard-coded identity. For both a call and a dispatch, `github.ref` is `refs/heads/main`, which is what
the R2 guard below checks.

#### Why release-please.yml calls it (and docker-build does not)

The release only exists once release-please has run. If a release is deferred by `guard-nightly-sequencing`, it is
created on a later push to `main`, and that push is not a release commit for docker-build. Calling from docker-build
would therefore:

- always leave a deferred release stuck as a draft, and
- turn the release commit's docker-build run red on the wait timeout, which also makes `supply-chain-verify`'s
  `workflow_run` path skip it.

Calling from `release-please.yml` only when `release_created == 'true'` covers both the normal and the deferred case
with one caller. It also leaves `docker-build.yml` untouched by #2147. The cost is that the caller has to wait for the
image and its SBOM attestation, because docker-build runs in parallel and takes about 20–30 minutes. That wait is
cheap and bounded. Keeping a second, non-failing docker-build caller would add a second path to reason about and
nothing else, so it is dropped.

**Job `sign`** (`if: github.event_name != 'schedule'`, so the daily cron runs only `stuck-drafts`; `timeout-minutes: 110`; `permissions: contents: read, id-token: write, attestations: read, packages: read`; output
`asset`):

1. Harden runner, checkout (`persist-credentials: false`), install Cosign v3.1.6 (the pinned installer).
2. **Validate:**
   - `version` must match `^[0-9]+\.[0-9]+\.[0-9]+$`, else exit 2.
   - Publish mode (`inputs.publish == true`, or dispatch `mode == publish`) requires `github.ref ==
     'refs/heads/main'`.
   - Set `EXPECTED_IDENTITY`. Publish mode: the hard-coded constant above. Dry-run:
     `https://github.com/${GITHUB_REPOSITORY}/.github/workflows/release-assets.yml@${GITHUB_REF}`.
3. **Wait for the image and its SBOM attestation.** Poll every 60 s, for up to 90 min (step-level `timeout-minutes: 90`, inside the 110-min job):
   - Resolve the digest: `docker buildx imagetools inspect ghcr.io/wikid82/charon:${VERSION} --format '{{json
     .Manifest}}' | jq -r .digest`. Validate it against `^sha256:[0-9a-f]{64}$`.
   - Fetch the attestation: `gh attestation verify oci://ghcr.io/wikid82/charon@${DIGEST} --repo Wikid82/Charon
     --signer-workflow Wikid82/Charon/.github/workflows/docker-build.yml --source-ref refs/heads/main
     --predicate-type https://cyclonedx.org/bom --format json`.

   The step succeeds as soon as both succeed. docker-build pushes the version tag in `merge-and-publish` and attests
   later in the same job, so the attestation check is what proves the image is complete. In the deferred case the
   image already exists, and the step returns at once.

   On timeout: `::error::Image charon:${VERSION} or its SBOM attestation not found after 90 min; check the
   docker-build run for this release commit, then dispatch release-assets.yml from main with version=${VERSION}
   mode=publish.` Exit 1.
4. **Write the SBOM:**
   - Pick the newest attestation by `.verificationResult.statement.predicate.metadata.timestamp`.
   - Write its `.predicate` to `charon-${VERSION}-sbom.cyclonedx.json` and check it is CycloneDX JSON.
5. `cosign-ci.sh sign-blob --file A --bundle A.sigstore.json`.
6. `cosign-ci.sh verify-blob --file A --bundle A.sigstore.json --identity "$EXPECTED_IDENTITY"`.
7. Upload artifact `release-assets-${VERSION}` (A + bundle, retention 30 days).

**Job `publish`** (`permissions: contents: write`), with:

```yaml
needs: sign
if: github.ref == 'refs/heads/main' &&
    (inputs.publish == true || (github.event_name == 'workflow_dispatch' && inputs.mode == 'publish'))
```

The `github.ref` check (R2) is a second guard, in addition to the step-2 validation in `sign`.

1. Harden runner, checkout, install Cosign, download the artifact.
2. **Look up the release:** `gh release view "v${VERSION}" --json isDraft,isImmutable,assets,databaseId`. `gh`
   resolves drafts for a token with push access. A short retry (5× at 10 s) absorbs API lag; when called from
   release-please, the draft already exists.
3. Act on the release state:

| State | Action |
| ------- | -------- |
| not found | `::error::Release vX not found. Dispatch release-assets.yml from main with version=X mode=publish once it exists.` Exit 1 |
| draft | Upload A and B with `gh release upload --clobber`. Download them again from the draft and run `verify-blob` with the **hard-coded** identity. Publish with `gh api -X PATCH repos/$REPO/releases/$ID -f draft=false -f make_latest=legacy`. Then run step 4 |
| published, both assets present | Skip upload (idempotent re-run) and run step 4 |
| published, assets missing | `::error::` "vX was published without signed assets and is immutable; assets cannot be added. Consumers can use the image SBOM attestation (`gh attestation verify …`)." Exit 1 |

4. **Public round-trip:**
   - `gh release download "v${VERSION}" -p "charon-${VERSION}-sbom.cyclonedx.json*"`, then `cosign-ci.sh
     verify-blob` with the hard-coded identity.
   - `gh release verify "v${VERSION}"` and `gh release verify-asset "v${VERSION}" <each asset>`. These check
     GitHub's immutable-release attestation.

**Job `stuck-drafts`** (`if: github.event_name == 'schedule'`; `permissions: contents: read`): runs `gh release list
--json tagName,isDraft,createdAt --limit 50`. Any draft older than **2 h** (longer than the 110-min sign job, so a draft whose caller is still waiting is never flagged) gets an
`::error::` naming it and the recovery dispatch command, and the job fails. It runs daily, alongside the immediate red
release-please run when a caller fails (R3).

**Caller in `release-please.yml`** (the only caller):

- Give the action step `id: release`, and add job outputs to `release-please`:
  `release_created: ${{ steps.release.outputs.release_created }}` and
  `version: ${{ steps.release.outputs.version }}`. For the root path `.`, the bundled `outputReleases` sets
  unprefixed `release_created`, `tag_name` and `version`.
- New job:

```yaml
release-assets:
  needs: release-please
  if: needs.release-please.outputs.release_created == 'true'
  permissions: { contents: write, id-token: write, attestations: read, packages: read }
  uses: ./.github/workflows/release-assets.yml
  with: { version: '${{ needs.release-please.outputs.version }}', publish: true }
```

The callee jobs narrow these permissions: `sign` has no `contents: write`, and `publish` has no `id-token`.
`release-please.yml` runs only on pushes to `main`, so `github.ref` is always `refs/heads/main` here.

`docker-build.yml` is **not** changed by Commit 4, and `merge-and-publish` uploads no SBOM artifact.

**`release-please.yml` must never gain `concurrency` with `cancel-in-progress: true`.** The next push to `main`
would cancel a caller that is still waiting up to 90 min for the image, or is part-way through publishing, and leave a
draft behind. Commit 4 adds a one-line comment above the new job:
`# Do not add cancel-in-progress to this workflow: it would cancel release-assets mid-wait/mid-publish and strand the draft.`
The Commit 4 gate asserts with `yq` that `release-please.yml` has no `cancel-in-progress: true`.

**`supply-chain-verify.yml`:** delete `verify-release-artifacts` (`:805-899`).

**`renovate.json`:** add `release-assets\.yml` to the Cosign manager's `managerFilePatterns`.

#### 4.4.3 Failure modes and recovery (all idempotent)

| Failure | State left | Recovery |
| --------- | ------------ | ---------- |
| docker-build for the release commit failed, or did not mark it as a release | Draft; `sign` times out after 90 min; release-please run red | Fix or re-run docker-build, then re-run the failed jobs or dispatch from main with `mode=publish` |
| `sign` fails (Fulcio/Rekor/attestation API) | Draft, tag, images published; no assets | Re-run failed jobs. Or dispatch from main with `mode=publish` |
| `publish` fails before upload | Draft, no assets | Same |
| Upload partial / round-trip fails | Draft with some or all assets (mutable) | Re-run; `--clobber` replaces them |
| PATCH publish fails | Draft with verified assets | Re-run; the draft branch re-uploads, re-verifies and publishes |
| Release deferred by `guard-nightly-sequencing` | None: the release is created on a later push, and the same run's `release_created` starts the caller, which finds the image already built | Nothing to do |
| Human publishes a draft manually first | Published without assets, immutable | Cannot be repaired; the job fails with guidance. Procedure documented: never publish drafts by hand |

Any draft that is left behind is flagged by the caller's red run straight away, and by the daily `stuck-drafts` job.

### 4.5 Verification that actually runs (Commit 5)

- docker-build and nightly: a `Verify signatures` step after signing runs `cosign-ci.sh verify` on GHCR, and on
  Docker Hub when it has a token, with `--identity "$SIGNER_IDENTITY"`.
- `supply-chain-verify.yml`:
  - Remove the `release:` trigger and the `verify-docker-image` job.
  - Workflow `permissions`: `contents: read, packages: read, security-events: write, pull-requests: write`.
  - Add a dispatch input `tag`. A dispatch from a branch other than main, development or nightly with no input
    fails. A missing image fails on dispatch.
  - New job `verify-signatures` (needs `verify-sbom`, `image_exists == 'true'`, `contents: read, packages: read`):
    `identity-for-tag`; resolve D once; `verify` + `verify-attestation --type cyclonedx` on **both** registries;
    write a summary table.
  - `verify-sbom` exports `tag`.
- `merge-and-publish` `timeout-minutes: 20`, if not already set in Commit 3.

### 4.6 Docs (Commit 6, `docs-writer`)

```bash
# Image (release/latest)
cosign verify ghcr.io/wikid82/charon:0.51.11 \
  --certificate-identity='https://github.com/Wikid82/Charon/.github/workflows/docker-build.yml@refs/heads/main' \
  --certificate-oidc-issuer='https://token.actions.githubusercontent.com'
# Nightly: --certificate-identity-regexp='^https://github\.com/Wikid82/Charon/\.github/workflows/nightly-build\.yml@refs/heads/(main|nightly)$'
# SBOM from the registry
cosign verify-attestation --type cyclonedx <same identity flags> ghcr.io/wikid82/charon:0.51.11 \
  | head -n1 | jq -r .payload | base64 -d | jq .predicate > charon-sbom.cdx.json
# SBOM via the GitHub API (works even when registry referrers are gone)
gh attestation verify oci://ghcr.io/wikid82/charon:0.51.11 --repo Wikid82/Charon \
  --signer-workflow Wikid82/Charon/.github/workflows/docker-build.yml --predicate-type https://cyclonedx.org/bom
# Release asset (releases made after this PR)
gh release download vX.Y.Z -R Wikid82/Charon -p 'charon-*-sbom.cyclonedx.json*'
cosign verify-blob charon-X.Y.Z-sbom.cyclonedx.json --bundle charon-X.Y.Z-sbom.cyclonedx.json.sigstore.json \
  --certificate-identity='https://github.com/Wikid82/Charon/.github/workflows/release-assets.yml@refs/heads/main' \
  --certificate-oidc-issuer='https://token.actions.githubusercontent.com'
gh release verify-asset vX.Y.Z charon-X.Y.Z-sbom.cyclonedx.json -R Wikid82/Charon
```

Files to change:

- `SECURITY.md`
- `docs/features/supply-chain-security.md`
- `docs/guides/supply-chain-security-user-guide.md`
- `docs/guides/supply-chain-security-developer-guide.md`
- `ARCHITECTURE.md` and `.github/instructions/ARCHITECTURE.instructions.md`
- `README.md:257` and `docs/features.md:452`: remove the provenance claims and point to #2152.
- `.claude/skills/security-sign-cosign.SKILL.md` and `run.sh`: anchored identities.
- `containerization-docker-best-practices.instructions.md`: `--key`.
- `CONTRIBUTING.md` (release section): "Releases are created as drafts and published by CI after the signed SBOM is
  attached. Never publish a draft by hand. To recover a stuck draft, dispatch `release-assets.yml` from `main` with
  `mode=publish`."

Also: pinned and checksummed install; the "Cosign v3 required" statement; the Docker Hub `.sbom` change.

---

## 5. Implementation Plan

No application code is touched, so the Playwright, backend and frontend phases do not apply. Owners: `devops` for
Commits 1–5, `docs-writer` for Commit 6, `qa-security` last.

| Commit | Complexity |
| -------- | ------------ |
| 1 Renovate | S |
| 2 Script + bats + refactor | M |
| 3 #2148 | M |
| 4 #2147 (config + reusable workflow + caller) | L |
| 5 Verification | M |
| 6 Docs | M |

---

## 6. Commit Slicing Strategy

**Decision:** one PR, ordered commits. Per-commit gates are **static and local**: they run against that commit's
tree (S3). Dispatch-based runtime proofs (§8) run once, on the final branch head, as a **PR-level gate**. Proving each
commit at runtime would need a pushed branch per commit, which is a GitHub state change, so it is not planned
(D10).

Every commit also has to pass lefthook pre-commit (actionlint, shellcheck, markdownlint). All commands run in the
foreground.

1. **`chore: keep the v prefix when Renovate bumps the Cosign pin`** (F7). Files: `renovate.json`.
   Gate: `npx --yes --package renovate -- renovate-config-validator renovate.json`, and a grep -P check that each
   Cosign pattern captures `3.1.6` in every pinned file.
2. **`refactor: share Cosign CI steps in one tested script`** (F4; no behavior change). Files:
   - `scripts/ci/cosign-ci.sh`, `scripts/tests/cosign-ci.bats`, `scripts/tests/helpers/cosign_fixture.bash`
   - `quality-checks.yml`
   - `docker-build.yml` and `nightly-build.yml`: sign loops → script; citation repoints (§4.1).

   Gate: bats green, `shellcheck --severity=error`, actionlint, and
   `grep -n '§4\.' .github/workflows/docker-build.yml .github/workflows/nightly-build.yml`, where every hit must name
   the archive file.
3. **`fix: publish SBOMs as signed attestations on both registries`** (#2148; body `Closes #2148`; release note:
   Docker Hub `.sbom` attachments → attestations). Files: `docker-build.yml`, `nightly-build.yml`.
   Gate: actionlint; `grep -rn 'attach sbom' .github scripts .claude` empty; `yq` asserts `timeout-minutes == 20` and
   `attestations: write` on the nightly job.
4. **`fix: sign release SBOMs before publishing each release`** (#2147; body `Closes #2147`). Files:
   `release-please-config.json`, `.github/workflows/release-assets.yml` (new), `release-please.yml` (step id, job
   outputs, caller job), `supply-chain-verify.yml` (delete the old job), `renovate.json` (file pattern).
   Gate (static only; no schema-validation step, because the keys were checked once against the bundled schema in
   research E21):
   - actionlint
   - `jq -e '.packages["."].draft == true and .packages["."]["force-tag-creation"] == true'
     release-please-config.json`
   - `yq` asserts:
     - `sign` has no `contents: write`
     - `publish` has no `id-token`
     - `sign.if` is `github.event_name != 'schedule'`, and `stuck-drafts.if` is `github.event_name == 'schedule'`
     - `publish.if` contains `github.ref == 'refs/heads/main'`
     - `release-please.yml` has no `cancel-in-progress: true`, and the warning comment is present (grep)
     - the `release-please.yml` caller's `if` reads `release_created`
     - `docker-build.yml` is unchanged by this commit (`git diff --stat HEAD~1 -- .github/workflows/docker-build.yml`
       empty)
   - `grep -rn -- '--signature\|\.sig"\|\.pem"' .github/workflows` empty
5. **`fix: run image signature checks where they can fail`** (F3–F6). Files: `docker-build.yml`,
   `nightly-build.yml`, `supply-chain-verify.yml`.
   Gate: actionlint; `grep -rn 'insecure-ignore-tlog' .github/workflows` empty; `continue-on-error` in
   `supply-chain-verify.yml` only on the SBOM-action primary step; `yq` shows no `release` trigger.
6. **`docs: correct image and SBOM verification commands for Cosign v3`** (F8–F12). Files: §4.6.
   Gate: `bash docs-site/scripts/sync-docs.sh && cd docs-site && zensical build --strict`; run every §4.6 image/SBOM
   command read-only against `0.51.11`, `latest` and `nightly`; grep shows no lower-case identity regexps.

**PR-level gate** (final head): P1–P3 in §8, then `qa-security`.

**Release-triggering prefixes:** Commits 3, 4 and 5 are `fix:`, so promotion cuts a patch release. That release is
the first real run of the draft → publish path (§8 P6). Commits 1, 2 and 6 trigger no release. Choosing `chore:`
instead (D5) defers that proof to the next release made by something else.

**DoD applicability:** E2E, coverage, GORM, Go and frontend builds do not apply (CI-only change). The rest applies:
bats, shellcheck, actionlint, lefthook, the strict docs build, and CodeQL/Trivy in PR CI.

### Rollback

Each commit reverts on its own. Reverting Commit 2 requires reverting Commits 3–5 first, because they call the
script.

**Reverting Commit 4 has an ordering hazard.** If the config change reaches `main` and is then reverted while a draft
is pending, that draft must be published by dispatch first (or by hand, accepting that it has no assets).

- Published releases with assets are immutable and stay as they are.
- Signatures and attestations already pushed stay valid.
- If a run fails only because Sigstore is unavailable, re-run it. Never bypass.

---

## 7. #2150 first: registry prune, hotfix PR into `main` (critical)

This is not part of this PR. Branch `hotfix/prune-keeps-referenced-manifests`, PR into `main` per the CLAUDE.md
hotfix rule, then back-merged into `development` through the normal flow.

1. **Stopgap: done** on 2026-12-03, with user approval. `container-prune.yml` is disabled and #2150 is labelled
   critical. It stays disabled until step 4 below.
2. **Confirm with `read:packages`:** check whether the 0.48.0 children (`sha256:a071d35d…`, `sha256:5761af69…`,
   attestation manifest `sha256:0d219906…`) and the referrer manifests behind `sha256-43ade650…` are listed as
   untagged versions. The answer sizes the bats fixtures; it does not decide whether to fix.
3. **Fix, for both images in the matrix (charon and orthrus):**
   - (a) Build a **referenced set** before deleting anything. Fetch the manifest of every kept tagged version from
     the registry API (`GET /v2/<repo>/manifests/<tag>`). Add every `.manifests[].digest` (platform children and
     BuildKit attestation manifests). For each kept image digest D, add the fallback index `sha256-<D>` and its
     `.manifests[].digest` (referrer manifests). Recurse one level.
   - (b) Never delete a version whose digest is in the set.
   - (c) Treat `^sha256-[0-9a-f]{64}(\.(sig|att|sbom))?$` as *attached*: keep it while its subject is kept, prune it
     only when the subject is gone.
   - (d) Fail closed: if a manifest fetch fails, skip deleting untagged versions for that run, and log it.
   - Mirror (c) in `prune-dockerhub.sh`.
   - Add bats cases to `prune-ghcr.bats` and `prune-dockerhub.bats` for children, attestation manifests, referrers,
     orphans and fetch failures.
   - Update `docs/ci/container-prune.md:13`.
   - Alternative (D6): a maintained GHCR cleanup action with multi-arch and referrer support.
4. Once the fix is on `main`, dispatch `dry_run=true` there. When it shows no candidates among referenced digests,
   re-enable the workflow (`gh workflow enable`, a user action). While it is disabled, PR and branch images build up
   in the registries; that is accepted.
5. Subject: `fix: keep referenced image manifests and signatures during registry cleanup` (or `fix(security):`, D9).

---

## 8. How to prove it works

What limits the proofs:

- docker-build skips signing on `pull_request`.
- `workflow_run` and `schedule` use `main`'s copy of a workflow.
- nightly-build refuses dispatch outside `nightly`.
- release-please runs only on pushes to `main`.
- Published releases are immutable.

| # | What | How | GitHub state change | When |
| --- | ------ | ----- | --------------------- | ------ |
| P1 | Script logic | PR CI `cosign-ci-tests`; actionlint | none | PR |
| P2 | docker-build sign, Docker Hub attest, GHCR attest, inline verify | `gh workflow run docker-build.yml --ref chore/cosign-v3` | pushes `branch-chore-cosign-v3` and sha tags to both registries, plus Rekor entries (routine CI; they stay until the prune is fixed and re-enabled, or are removed by hand) | PR, **needs user OK** |
| P3 | supply-chain-verify jobs | dispatch `--ref chore/cosign-v3 -f tag=branch-chore-cosign-v3` → green. **Negative:** `-f tag=latest` must fail at the Docker Hub attestation, because it was built before Commit 3 | workflow runs only | PR, **needs user OK** |
| P4 | release-assets `sign` job against real data | `release-assets.yml` is new, so it cannot be dispatched in this repo until it is on the default branch. P4 therefore runs in the **same throwaway scratch repo as P5**, using an unmodified copy of `release-assets.yml` on that repo's default branch: dispatch `-f version=0.51.11 -f mode=dry-run`. It resolves the public `ghcr.io/wikid82/charon:0.51.11` digest and reads the public SBOM attestation (`--repo Wikid82/Charon --signer-workflow Wikid82/Charon/.github/workflows/docker-build.yml`). It then signs and verifies with the scratch repo's identity, `https://github.com/<scratch>/.github/workflows/release-assets.yml@refs/heads/main`. Then download the artifact and run the documented `verify-blob` locally with that identity, and once more with the Charon identity to see it rejected | a scratch repo (workflow run, Rekor entry). Nothing in this repo | PR, **needs user OK** (D11) |
| P5 | `publish` handling of a release-please-shaped draft (lookup, upload/clobber, download from a draft, PATCH publish with `make_latest=legacy`, `gh release verify-asset`) | Run in a throwaway repo with immutable releases enabled, holding a copy of `release-assets.yml` whose `sign` reads a local test SBOM. Create the draft **exactly as the bundled release-please does** (E21): (1) `gh api -X POST repos/<scratch>/git/refs -f ref=refs/tags/v0.0.1 -f sha=<commit>`; (2) `gh api -X POST repos/<scratch>/releases -f tag_name=v0.0.1 -f name=v0.0.1 -f target_commitish=<commit> -f body=test -F draft=true -F prerelease=false`. Then dispatch `mode=publish` with `version=0.0.1`. Repeat the dispatch to prove an idempotent re-run on a published release. Do a third run against a hand-published release without assets to prove the error path | a new scratch repo (tags, releases, Rekor entries). Nothing in this repo | PR, **needs user OK** (D11) |
| P6 | The real release path: release-please draft + `force-tag-creation`; the `release_created` caller; waiting for the image and attestation; publish; `gh release verify-asset`; the next release PR's boundary using the tagged draft | First release after promotion. Checklist: draft created with tag → release-please run's `release-assets` green → release published with 2 assets → §4.6 commands pass → `/releases/latest` = vX.Y.Z → the next release PR's changelog starts after vX.Y.Z | a real release | after promotion |
| P7 | nightly changes | After the development→nightly sync: `gh workflow run nightly-build.yml --ref nightly` | nightly images | after merge, **needs user OK** |

**Left unproven before merge:**

- release-please's actual draft + `force-tag-creation` behaviour in this repo. It is source-verified (E21, E22) but
  not run.
- The caller's 90-min wait against a real docker-build release run, and the deferred-release path. Both rely on the
  same `release_created` output.
- The daily `stuck-drafts` job (schedule uses main's copy, so it runs only after promotion). It can be run once by
  hand by temporarily adding dispatch, but that is not planned.
- The PATCH publish and immutable-release attestation in this repo (P5 proves them only in a scratch repo).
- `release-assets.yml` running in **this** repo at all, including its permissions under the release-please caller
  and the production signing identity `Wikid82/Charon/.github/workflows/release-assets.yml@refs/heads/main`. P4 and
  P5 prove the same file only in the scratch repo, with a different identity. The first real run is the first
  release after promotion (P6).
- The production identities `@refs/heads/main` for new attestations and for release assets.
- The **scheduled and workflow_run `supply-chain-verify` runs** (main's copy, S4). They run only after promotion. In
  the window between the promotion merge and the next nightly, `nightly` lacks Docker Hub attestations, so a
  verification of `nightly` during that window fails (expected; recheck after the next nightly).
- Rekor acceptance of a nightly-sized predicate (mitigated by D3: the same format and size as P2).
- Docker Hub rate limits on the scheduled path.

---

## 9. Error Handling & Edge Cases

- Transient Sigstore, registry or attestation-API errors: bounded retries, then fail. There is no ignore-tlog or
  `|| echo` path.
- Duplicate signatures or attestations from re-runs are harmless. `release-assets` picks the newest SBOM
  attestation deterministically.
- No Docker Hub token: Docker Hub steps are skipped by the existing guard. `supply-chain-verify` requires both
  registries.
- Two releases close together: `release-assets` has a per-version `concurrency` group, and `make_latest=legacy`
  keeps "latest" correct.
- docker-build via the dormant `workflow_run` path: `SIGNER_IDENTITY` follows `github.workflow_ref`. Release assets
  are not involved, because their caller is `release-please.yml`.
- A draft is published only after its assets are verified against the hard-coded identity in the same job.
  `publish.if` and `sign`'s validation both require `refs/heads/main`.
- release-please re-runs after a release was already created: `release_created` is false, so the caller does not
  start again. Recovery is by re-running the failed jobs or by dispatch.

---

## 10. Acceptance Criteria

1. No `cosign attach sbom`, v2 blob flags, `--insecure-ignore-tlog` (outside the air-gapped doc), or unanchored or
   lower-case identity regexps remain in `.github`, `scripts`, `.claude`, `docs` (excluding reports, implementation,
   plans/archive and `CHANGELOG.md`), `SECURITY.md` or `ARCHITECTURE.md`.
2. Release/dev images carry a CycloneDX attestation on both registries that the exact identity verifies. Nightly
   does too after promotion.
3. Every signing job verifies, in the same job, what it signed.
4. Every release after this PR: it is created as a draft with its tag; published only after
   `charon-X.Y.Z-sbom.cyclonedx.json` and `.sigstore.json` pass `verify-blob` against
   `release-assets.yml@refs/heads/main`; `gh release verify-asset` passes; `/releases/latest` points to it. A wrong
   identity is rejected.
5. `supply-chain-verify` has no `release:` trigger and no `continue-on-error` on verification, fails on a missing
   signature or attestation (P3 negative).
8. `release-assets.yml` runs `stuck-drafts` daily and fails on any draft older than 2 h. `publish` cannot run outside `refs/heads/main`.
6. bats pass in CI; the Renovate config validates.
7. The §4.6 commands work as written; the docs site builds with `--strict`.

---

## 11. Open Decisions (user)

| ID | Decision | Recommendation |
| ---- | ---------- | ---------------- |
| D1 | #2147 approach | **Decided: draft → sign → upload → publish** |
| D3 | Nightly SBOM format | CycloneDX |
| D4 | Docker Hub attestation tool | `cosign attest` |
| D5 | Prefix for Commits 3–5 | `fix:` (proves the release path at the next release) |
| D6 | #2150 fix approach (stopgap already done: prune disabled) | Fix our own prune scripts with a referenced-set check rather than adopt a third-party action; grant a `read:packages` token once to size the tests |
| D7 | Signed provenance | Later, #2152 |
| D8 | Asset name | `charon-X.Y.Z-sbom.cyclonedx.json` |
| D9 | `(security)` scope for #2150 | User's call; nothing is exploitable |
| D10 | Runtime proof per commit (needs pushed per-commit branches) vs once on the final head | Once on the final head |
| D11 | Which GitHub-state-changing proofs to allow: P2 and P3 (dispatches in this repo), P4 and P5 (one throwaway scratch repo with immutable releases), P7 (nightly dispatch after merge) | Allow all five. P4 and P5 run only in the scratch repo, because `release-assets.yml` can't be dispatched here before it reaches the default branch |
| D12 | SBOM source for the release asset: GitHub attestation API (chosen; recoverable any time, bound to the image digest) vs a workflow artifact from merge-and-publish | Attestation API |
