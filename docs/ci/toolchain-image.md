# Bundled proxy toolchain image — operator runbook

`ghcr.io/styxworks/charon-toolchain` is a multi-arch prebuilt image holding the
custom **Caddy v2** binary (built with `xcaddy` + in-place transitive-dependency
security patches) and the custom **CrowdSec** agent (`crowdsec` + `cscli`). The
app `Dockerfile` `COPY --from`s these instead of recompiling them (~14 min) on
every CI image build.

## How it fits together

| Piece | Role |
| --- | --- |
| `Dockerfile` `caddy-inline` / `crowdsec-inline` stages | The single source of truth for the build recipe. Compiled only by the toolchain workflow and the fork/offline fallback. |
| `Dockerfile` `toolchain-runtime` stage | `docker buildx build --target toolchain-runtime` → the publishable image. |
| `Dockerfile` `ARG CHARON_TOOLCHAIN_TAG` / `CHARON_TOOLCHAIN_DIGEST` | The pin. `DIGEST` is the arch-independent manifest-list (OCI index) digest. Bot-owned — do **not** hand-edit. |
| `Dockerfile` `ARG CADDY_BUILDER_SRC` / `CROWDSEC_BUILDER_SRC` | Selector: `toolchain-prebuilt` (default) or `caddy-inline` / `crowdsec-inline`. |
| `scripts/toolchain-key.sh` | Prints `caddy-crowdsec-<16hex>` — a content hash of the two inline stage bodies + every consumed version ARG (incl. the two pinned xcaddy plugins) + the digest-pinned `golang`/`xx` bases + a `SCHEMA_VERSION`. Scan ignore lists (`.trivyignore`, `.grype.yaml`) are deliberately not inputs: they don't change image bytes. |
| `scripts/verify-toolchain-pin.sh` | Required PR check. Failure-closed on trusted same-repo runs: needs `regctl` + `GHCR_READ_TOKEN`, resolves `:$KEY` in GHCR, and asserts the pinned digest matches. A fork PR degrades to a tag-only check with a `::warning::`. |
| `scripts/lib/dockerfile-stage.sh` | Shared `extract_stage` used by both scripts. |
| `.github/workflows/toolchain-image.yml` | Builds / publishes / scans. |
| `.github/workflows/security-weekly-rebuild.yml` | `workflow_call`s the above for the Tuesday full rebuild + MEDIUM/LOW JSON report. |
| `.github/workflows/build-offline.yml` | Advisory canary (weekly + `Dockerfile`/`Makefile` PR paths, amd64-only). Builds the app image via the `caddy-inline` / `crowdsec-inline` path — i.e. `make build-offline` — so the fork/air-gapped fallback can't rot unnoticed. Not a required check. |

## Determinism

The build sets `--provenance=false --sbom=false`, a **fixed**
`SOURCE_DATE_EPOCH` (`1700000000`), and `rewrite-timestamp=true`, intended so
that an unchanged recipe reproduces an identical manifest-list digest.

The digest is a function of the key **plus** the Alpine package set that the
version floors (`>=`) on `musl`, `musl-utils` and `busybox` resolve to at build
time. A forced `--no-cache --pull` rebuild therefore legitimately moves the
digest when Alpine publishes newer builds that match those floors, and only
then. A layer-cached build and a forced rebuild of the same key with the same
package set produce the same digest.

Earlier builds were not reproducible because apk-tools 3 writes a wall-clock
timestamp into `/var/log/apk.log` on every `apk add`/`apk del`
([#2112](https://github.com/StyxWorks/charon/issues/2112)). Every `apk` call in
the `toolchain-runtime` stage and in `.docker/scripts/strip-openssl.sh` must
pass `--no-logfile`. The strip script fails the build if the log still exists.
A reproducibility canary (added in the next commit of the #2112 fix) rebuilds
the image on every build and proves this.

The toolchain image is an internal build *input* — the app image's own
provenance/SBOM attestations (in `docker-build.yml`) are separate and unaffected.

## Concurrent publishers

Several runs can publish the same `:<key>` tag: a push-triggered build, a
same-repo PR, a manual dispatch, and the forced daily/weekly rebuild. The
registry keeps whichever pushed last. Two guards keep the Dockerfile pin in
step with it:

- **Per-key build lock.** The `toolchain-key` job computes the key first, and
  `build-toolchain` takes the job-level concurrency group
  `toolchain-publish-<key>` across every branch and caller. A second run of the
  same key waits. If it isn't forced, it then finds the tag published and reuses
  that digest.
- **Write-time re-resolve.** `sync-pin-on-pr` and `open-bump-pr` re-resolve
  `:<key>` in GHCR right before writing the pin (warning if it moved), instead
  of trusting their own build's digest. So whichever bump is written last
  carries the digest that is actually published.

Before these guards, a push build on `development` and the weekly forced rebuild
raced on 2026-12-01. The bump PR (#2110) pinned the losing digest, and
`verify-toolchain-pin` failed on every downstream check.

## Triggers

| Event | Behaviour |
| --- | --- |
| `schedule` (daily 06:00 UTC) | `--no-cache --pull` deterministic rebuild + blocking Trivy CRITICAL/HIGH gate + `:trivy-toolchain` SARIF. If the digest moved → opens `bot/bump-toolchain-image-development` (base `development`) and enables auto-merge on it (see [Auto-merge of bot PRs](#auto-merge-of-bot-prs)). |
| `workflow_dispatch` (`force_rebuild=true` default) | Same as `schedule`, on the branch it was dispatched from. Use this for an urgent out-of-band refresh. Auto-merge applies on `development` and `nightly`; on `main` the PR waits for a manual merge. |
| `pull_request` touching a tracked input | **Skip-if-already-published:** if `:$KEY` already exists in GHCR, reuse that digest and do not rebuild. Same-repo PRs that genuinely moved a pin get the two-line `TAG`/`DIGEST` bump pushed onto the PR branch by `sync-pin-on-pr`; the push uses `TOOLCHAIN_BOT_TOKEN`, so checks (including `verify-toolchain-pin`) start on the new head automatically. Forks build `cacheonly` (recipe-compile validation only). |
| `workflow_call` (from `security-weekly-rebuild.yml`) | Forced deterministic rebuild + full report. |

## Trust model for pull request builds

Pull requests that change the toolchain recipe (the `pull_request` paths in
`toolchain-image.yml`) publish the toolchain image. This is deliberate. Publishing from the PR lets the
required pin check (`scripts/verify-toolchain-pin.sh`, wrapped by the
`.github/actions/verify-toolchain-pin` composite action and also run as a
fail-fast gate in the `setup` job of `docker-build.yml`, the `build` job of
`e2e-tests-split.yml`, the prebuilt path of the `build-charon-image` action,
and ahead of the sharded suites in `quality-checks.yml`
and `codecov-upload.yml`) confirm the digest, and
lets `sync-pin-on-pr` commit the new digest back to the PR branch, so the pin
change is reviewed with the recipe change.

What limits this:

- **Same repository only.** The publish step, the GHCR login and the pin push run
  only when the pull request's head repository is this repository. Fork PRs build
  cache-only, never log in to the registry, and never receive the bot token.
- **Content-derived tag.** The tag is `:<key>`, and `<key>` is a hash of the
  recipe (see `scripts/toolchain-key.sh`). A tag therefore names the recipe that
  produced it. The main and development builds use the digest that is committed
  in the `Dockerfile`, not a tag lookup.
- **Pin visible in the diff.** The digest change is a line in the `Dockerfile`
  inside the PR diff. Merging is the point where the digest becomes what `main`
  and `development` builds use.
- **Scoped token.** The bot token is a fine-grained token without Workflows
  permission, used only for the checkout and push in the pin jobs. It is never in
  a step that builds or runs code from the pull request.

Residual risk: anyone with write access to this repository can publish a
`:<key>` image from a branch before review. The image is not used by any build
until its pin is merged. Revisit this model (for example, publish only after
merge) if people without write access are ever granted same-repository pull
request rights.

## Common tasks

### Force an immediate refresh (e.g. an urgent upstream fix in a pinned dep)

1. Bump the relevant `ARG` in the `Dockerfile` (this changes `toolchain-key.sh`).
2. `gh workflow run toolchain-image.yml -f force_rebuild=true` — publishes
   `:<newkey>` and (off the PR path) opens `bot/bump-toolchain-image-<branch>`.
3. On `development` or `nightly` the bot PR auto-merges once its checks pass. On
   `main`, merge the bot PR by hand. On your own PR, let `sync-pin-on-pr` bump the
   pin; the freshness check then runs on its own.

### Respond to the daily-rebuild failure issue (`🚨 Toolchain image rebuild ... failed`)

1. Open the linked run. The blocking Trivy CRITICAL/HIGH gate or a compile
   failure is the usual cause.
2. For a new CRITICAL/HIGH in a bundled binary: add an explicit
   `go get <dep>@<fixed>` pin in the relevant inline stage (the stages already
   carry ~40), or a justified `.trivyignore` entry with an `exp:` review date.
3. `workflow_dispatch` the workflow again. On `development` or `nightly` the
   resulting bot PR auto-merges; on `main`, merge it by hand.

### Respond to a `verify-toolchain-pin` PR failure

The message tells you the recomputed key vs the pinned tag. Either:

- your PR legitimately changed a tracked input → `workflow_dispatch`
  `toolchain-image.yml` (or push and let `sync-pin-on-pr` handle it), then bump
  `CHARON_TOOLCHAIN_TAG` / `CHARON_TOOLCHAIN_DIGEST`; or
- the pin was hand-edited / is stale → restore it to the bot-owned value.

### Roll back the whole feature

Revert the single merged commit. The `charon-toolchain` digests stay in GHCR until the
weekly prune ages out the ones no ref pins (`container-prune.yml`; see
`docs/ci/container-prune.md`, "charon-toolchain pins"). The `Dockerfile` returns to
inline `caddy-builder` / `crowdsec-builder` with `--no-cache-filter`;
`security-weekly-rebuild.yml` returns to its prior behaviour. Security posture is
identical to before, and the app image content is byte-identical (same recipe).

## Bot token (`TOOLCHAIN_BOT_TOKEN`)

GitHub does not start workflow runs for events caused by `GITHUB_TOKEN`. Pushes
and PRs made with it therefore get no checks, and `verify-toolchain-pin` would
stay red on the stale head until someone re-ran it by hand. The bot-writing
steps use a fine-grained PAT stored as the repository Actions secret
`TOOLCHAIN_BOT_TOKEN` instead:

- `sync-pin-on-pr`: checkout and push of the two-line pin bump onto a same-repo PR branch.
- `open-bump-pr`: the `create-pull-request` step (branch push + PR) and the
  `Enable auto-merge` step that follows it (`gh pr merge --auto --merge`).

The secret is never used in build steps or in steps that run PR code, and fork
PRs never reach these jobs (same-repo guard) or receive the secret.

**Required PAT settings** (resource owner `StyxWorks`, repository `StyxWorks/charon` only):

| Permission | Level |
| --- | --- |
| Contents | Read and write |
| Pull requests | Read and write |
| Actions | Read and write |
| Metadata | Read |
| Workflows | **None** (deliberately omitted; the bot only edits `Dockerfile`) |

Auto-merge needs no permission beyond the table above: `gh pr merge` uses
Contents and Pull requests write. It also needs the repository setting
*Allow auto-merge* (Settings, General, Pull Requests), which is enabled on
`StyxWorks/charon`. A PAT with Workflows permission is not needed and must not
be added for this.

**Rotation (annual):** create a new fine-grained PAT with the same settings and a
one-year expiry, replace the `TOOLCHAIN_BOT_TOKEN` secret value (Settings, Secrets
and variables, Actions), then revoke the old token. Put the expiry on your calendar.

**If it is missing or expired:** the jobs do not fail. A missing secret falls back
to `GITHUB_TOKEN` with a `TOOLCHAIN_BOT_TOKEN missing` warning, and pins are still
bumped, but checks do not start on the bot commit or bot PR, so re-run
`verify-toolchain-pin` by hand. An expired or revoked (but present) token makes the
checkout/push fail with an authentication error; rotate it as above. A missing
token also skips auto-merge with an `Auto-merge not enabled` warning, so merge
the bot PR by hand. An expired or revoked token makes `Enable auto-merge` log
`Could not enable auto-merge` as a warning. The bot PR is still open, so merge
it by hand.

## Auto-merge of bot PRs

`open-bump-pr` enables auto-merge (`gh pr merge --auto --merge`) on the digest-bump
PR it opens, except when the target is `main`:

- **`development` and `nightly`:** the PR merges itself once its required checks
  pass. The required check that matters is `Verify Supply Chain`, which blocks the
  PR if the app image has a CRITICAL/HIGH finding. The PR body's checklist is
  informational here, not a manual gate. (`development` has no review requirement.)
- **`main`:** no auto-merge. Merging there changes the shipped binaries, so a
  maintainer merges the PR by hand after checking it.

The step uses the PAT, not `GITHUB_TOKEN`. A merge made with `GITHUB_TOKEN` would
not start the push workflows that run on the target branch afterwards. If the
secret is missing or the enable call fails, the workflow logs a warning and the
PR stays open for a manual merge. The job does not fail.

**Loop guard:** the PAT push now triggers a new run on the PR head. That run
recomputes the same key, finds the pin already fresh and exits without pushing.
If the head is already the bot's own `chore(docker): sync toolchain image pin`
commit and the pin is still stale, the job fails instead of pushing again. Bot
digest-bump PRs (`bot/bump-toolchain-image*`) are skipped by `sync-pin-on-pr`.

**Stale-run guard:** the key and digest are computed for the commit the run
built, but the sync job checks out the branch *tip*. If a newer commit landed
while the build was running, the job logs a notice and exits without pushing; the
run for the newer head owns the pin. Without this, a slow run for an old head
could stamp its stale key onto the new tip, which the loop guard above would then
refuse to repair.

## One-time bootstrap notes

- The GHCR package `charon-toolchain` is created on the first publish and is
  **private**. GHCR auto-links packages pushed by Actions to the source repo, so
  same-repo workflows pull it with `GITHUB_TOKEN` + `permissions: packages: read`
  - an explicit `docker login ghcr.io`. A maintainer may optionally flip it to
  public — not required.
- `Dockerfile:` `COPY scripts/ /app/scripts/` copies the whole `scripts/`
  directory into the runtime image. The build-only helpers this feature adds —
  `scripts/toolchain-key.sh`, `scripts/verify-toolchain-pin.sh`,
  `scripts/lib/dockerfile-stage.sh`, and `scripts/tests/` — are **excluded from
  the image context via `.dockerignore`** (they run from a plain checkout in
  `toolchain-image.yml` / `quality-checks.yml`, never from inside a container).
  No `.gitignore` change (source files, must be committed); no `.codecov.yml`
  change (shell/bats/YAML carry no Go/TS coverage).
