# Move Charon to the StyxWorks Organization: Plan

Date: 2026-12-17. Status: **Rev 3.1**. Rev 3 answered the Supervisor's Rev 2 findings and recorded the user's decisions made since Rev 2. Rev 3.1 applies the Rev 3 re-review: Commit 6 now touches no toolchain key input, the notice date is formatted in UTC, the Docker Hub owner check ignores case, A6 must be confirmed before the probe, and the existing i18n parity test is reused.
Scope: post-transfer stabilization and the follow-up PR that moves Charon from the `Wikid82` account to the `StyxWorks` org. Covers code, CI, images, docs, forwarding pages and user communication.

## 0. Current State (verified read-only, 2026-12-17 08:12–08:25 UTC)

| Item | State | Evidence |
| --- | --- | --- |
| Repo transfer | **Done.** Repo is `StyxWorks/charon`, renamed to lowercase during the transfer. Repo id 1098451057, transferred ~07:23 UTC. | `gh api /repos/Wikid82/Charon` returns `StyxWorks/charon` |
| Local `origin` | `https://github.com/StyxWorks/charon.git` | `git remote get-url origin` |
| Hermes v0.4.0 | Published. Its `go.mod` says `module github.com/styxworks/hermes`, and `proxy.golang.org` serves it. | `curl …/@v/v0.4.0.mod` |
| Docker Hub secrets | `DOCKERHUB_STYXWORKS_USERNAME` and `_TOKEN` added at 08:08 and 08:10. The old `DOCKERHUB_*` secrets are kept. | `gh api …/actions/secrets` |
| Docker Hub `styxworks` | **Personal account** (user). One stored credential per registry host means sequential logins (F14). | user |
| `TOOLCHAIN_BOT_TOKEN` | Last updated 2026-11-16, before the transfer. It is a fine-grained PAT owned by Wikid82, so it is not valid for the org repo. | secrets list, `toolchain-image.yml:19` |
| Legacy GHCR images | `ghcr.io/wikid82/{charon,orthrus,charon-toolchain}` are **public**. An anonymous manifest GET returns 200. | `curl ghcr.io/v2/...` |
| Pages | `https://styxworks.github.io/charon/` is up. `wikid82.github.io/Charon/` returns 404. | `curl` |
| CI since transfer | No runs yet. **`nightly-build` is scheduled for 09:00 UTC today.** Development is 21 commits ahead of nightly, so that run will sync and build. | `gh api …/compare/nightly...development` |
| Open PRs | none | `gh pr list` |

### User decisions (fixed)

- Org is `StyxWorks`. Module and image paths use lowercase `styxworks`. The repo name stays **`charon`** (lowercase, as the transfer left it).
- **Dual-publish until 2027-03-31.** After that date the `wikid82/*` names are frozen: no new tags, but nothing is deleted.
- **No workflow disabling and no soak.** Scheduled failures in the window are accepted (section 3).
- **PR into `development`, then merge `development` into `main` with a merge commit.** This releases the features pending in nightly at the same time (approved).
- Docker Hub `styxworks` is a personal account. New secrets live alongside the old ones.
- A short notice is added at the top of the **What's New** dialog. The same line goes in the release notes and the README.

---

## 1. Objectives

1. Get publishing working again from the org repo. Primary images go to `ghcr.io/styxworks/*` and `docker.io/styxworks/*`. Digest-identical, signed and SBOM-attested aliases go to `ghcr.io/wikid82/*` and `docker.io/wikid82/*` until 2027-03-31.
2. Rename Go modules to `github.com/styxworks/charon/{backend,agent,plugins/powerdns}` and move to `github.com/styxworks/hermes v0.4.0`.
3. Help installed versions. Old image names keep updating, old docs URLs forward to the new site, and new versions get a working update check.
4. Tell users in the app, the release notes, the README and the Docker Hub descriptions.

---

## 2. Research Findings

### 2.1 Facts

| # | Finding | Evidence |
| --- | --- | --- |
| F1 | The transfer is done. Git and web URLs redirect. | `gh api`, `curl -I` |
| F2 | **GHCR packages stay with the old owner, and the transfer removes their repo link.** Workflows in the moved repo lose access. | GitHub docs, "About permissions for GitHub Packages", section "About repository transfers" |
| F3 | GHCR supports only **classic** PATs (`write:packages`). | GitHub docs, "Working with the Container registry" |
| F4 | The docs do not say whether "Manage Actions access → Add repository" on a *personal* package accepts an *org-owned* repo. | same page |
| F5 | Pages URLs do not redirect after a transfer. | transfer docs, `curl` |
| F6 | Creating a repo at an old location (`Wikid82/Charon` or `Wikid82/charon`) permanently deletes the transfer redirects. | transfer docs |
| F7 | **In-app update checks have been silently dead since v0.32.7.** That release (`6181c84d7`, 2025-12-24) moved the checker to `network.NewSafeHTTPClient`, whose `MaxRedirects` default is 0 and whose `CheckRedirect` returns `http.ErrUseLastResponse`. The old `/repos/Wikid82/charon/...` URL now returns `301`. The client treats the 301 as the final response, and a non-200 means "no update" (`update_service.go:136-139`). | `git log -S`, `git show v0.32.7:…/safeclient.go` |
| F8 | In-app docs links were already 404 before the move. `DOCS_SITE_URL = …/Charon/docs` adds a `/docs` segment the site never had. The links written as `…/charon/security` 404'd under the old `Charon` repo name, because Pages paths are case-sensitive. | `curl` |
| F9 | Scheduled workflows and `workflow_run` workflows always run the **default-branch** (`main`) copy. A PR cannot exercise them, including `supply-chain-verify`. | GitHub Actions semantics |
| F10 | `security-weekly-rebuild.yml:60` builds `ghcr.io/${{ github.repository_owner }}/charon-toolchain`, which now resolves to uppercase `StyxWorks`. Uppercase is not a valid image reference. `e2e-tests-split.yml:120` has the same pattern, but that `IMAGE_NAME` is **unused** there and will be deleted. | code |
| F11 | `secrets.X \|\| secrets.GITHUB_TOKEN` falls back only when X is **empty**. A secret that is set but no longer authorized (a fine-grained PAT owned by Wikid82) makes the step **fail**. This affects `CHARON_CI_TRIGGER_TOKEN` (`nightly-build.yml:51,63`), `TOOLCHAIN_BOT_TOKEN` and `CHARON_TOKEN` (`renovate_prune.yml`) if they are fine-grained. | Actions expression semantics |
| F12 | Release-please and the promotion workflow open PRs with `GITHUB_TOKEN`. The org-level "allow Actions to create PRs" setting could not be read (it needs `admin:org`). | `gh api` |
| F13 | A new org GHCR package inherits the repo's *access* but not its *visibility*. The first push creates it **private**. | GitHub docs |
| F14 | Docker keeps one credential per registry host. Writing to two namespaces on the same host with different credentials needs sequential logins. | Docker config |
| F15 | `cosign-ci.sh identity-for-tag` (`:294-317`) emits **exact** identities for `latest`, `main`, `X.Y.Z`, `dev` and `development`, and a regexp only for `nightly*`. All of them are built from `--repo`. | code |
| F16 | `scripts/prune-dockerhub.sh` prunes the namespace named by `DOCKERHUB_USERNAME`, not `OWNER` (`:32-33,67`). `container-prune` prunes `charon`, `orthrus` and `charon-toolchain` with `OWNER: github.repository_owner`. | code |
| F17 | `Dockerfile:1275` (final image) and `:1003` (toolchain stage) set `org.opencontainers.image.source` to the old repo. GHCR uses that label to link a package **at the time it is first created**. `orthrus-build.yml:238` sets `vendor=Wikid82`; the orthrus `source` label comes from `docker/metadata-action` and already follows the repo. | code, GitHub docs |
| F18 | `toolchain-image.yml` publishes `:<key>` on same-repo PRs (header comment `:13-14`). The Dockerfile pin is `CHARON_TOOLCHAIN_TAG=caddy-crowdsec-d5fe1d4947f53a08`, `CHARON_TOOLCHAIN_DIGEST=sha256:49a302c7…` (`Dockerfile:22-23`). | code |
| F19 | `docker-build.yml` already has a `workflow_dispatch` trigger (`:38`). A dispatch with `--ref <branch>` runs **that branch's** copy of the workflow. | code, Actions semantics |

### 2.2 Footprint (tracked files mentioning `wikid82`)

| Area | Where | Commit |
| --- | --- | --- |
| Go imports, ~1,245 `.go` files; 3× `go.mod`; `go.work.sum` | backend, agent, plugins/powerdns | 3 |
| `-X` ldflags | `Dockerfile:465-475`, `Makefile:79`. If missed, the version silently shows as `dev`. | 3 |
| CodeQL models | `.github/codeql-custom-model.yml:47-76`, `.github/codeql/extensions/charon-safehttp-models/models/safehttp.model.yml:25-28` | 3 |
| Coverage scripts and stray artifact | `scripts/{go,agent}-test-coverage.sh`. Delete the tracked artifact `backend/user_handler_coverage.txt`; it is a stale coverage dump. | 3 |
| Hermes | 14 `.go` files, `backend/go.mod`/`go.sum`, `scripts/deps/backend/wikid82-hermes.sh` | 8 |
| Image names and labels | `docker-build.yml:64`, `nightly-build.yml:23,529`, `orthrus-build.yml:60,238`, `supply-chain-verify.yml:23`, `Dockerfile:1275-1276` | 1 |
| Identity and verification | `scripts/ci/release-assets.sh:24-27`, `scripts/ci/cosign-ci.sh:294-317` | 2 |
| Prune | `container-prune.yml`, `scripts/prune-{ghcr,dockerhub}.sh:23/30` | 2 |
| Runtime backend | `update_service.go:18-19,41-43` (`repoOwner`/`repoName` are **dead fields**: written, never read), `orthrus_service.go:306` | 4 |
| Runtime frontend | `constants/{docs,links}.ts`, `FeedbackWidget.tsx:8`, hardcoded URLs in `AccessListForm.tsx:238`, `AccessListSelector.tsx:185`, `pages/AccessLists.tsx:299`, `pages/CrowdSecConfig.tsx:425`, `pages/Security.tsx:309,368`; tests incl. `hooks/__tests__/useSystemUpdates.test.tsx:17`, `WhatsNewModal.test.tsx` | 5 |
| Toolchain | `Dockerfile:18,43`, `toolchain-image.yml:97`, `security-weekly-rebuild.yml:60`, `verify-toolchain-pin.sh:54`, `renovate.json:967-969`, comments, bats fixtures | 6 |
| Toolchain key inputs (deferred) | `Dockerfile:1003` label (inside `toolchain-runtime`), `.docker/scripts/strip-openssl.sh:5` comment | next real toolchain bump (C2 issue) |
| Docs | `README.md`, ~91 live `docs/` files, `docs-site/zensical.toml:13-16`, `.docker/**`, `agent/README.md`, `ARCHITECTURE.md`, `SECURITY.md`, `.github/instructions/*`, `.claude/skills/*`, `scripts/release.sh`, `scripts/create_bulk_acl_issues.sh`, `e2e-tests-split.yml:29,68` descriptions | 7 |
| **Kept, allowlisted** | `LICENSE:3` (copyright holder is the person), `.github/FUNDING.yml` and `Layout.tsx:376,385` (personal sponsor links, Q6), `CHANGELOG.md` and `docs/**/archive/**` (history), `LEGACY_*` workflow lines, the identity regexp, the migration guide and the notice; temporarily `Dockerfile:1003` and `.docker/scripts/strip-openssl.sh:5` (toolchain key inputs, until the C2 bump) | 7 (guard) |

---

## 3. Breakage Window (now → `development` merged into `main`)

The user chose to disable nothing. These failures are **expected and accepted**. None of them deletes or corrupts a published release.

| When (UTC) | Workflow | Expected result | Harm |
| --- | --- | --- | --- |
| **Today 09:00** | `nightly-build` | Fails. Either the checkout/push with `CHARON_CI_TRIGGER_TOKEN` fails (if it is fine-grained, F11), or the GHCR push to `wikid82/charon` is denied (F2). If the token works, the sync may still push `development` to `nightly` before the build fails. | No new nightly image. `docker.io/wikid82/charon:nightly` might update while GHCR does not (assumption A9). |
| Any push to `development`, `main` or `nightly`, and any same-repo PR build on the current workflows | `docker-build`, `orthrus-build`, `toolchain-image` | GHCR push denied (F2) | Builds red. The merge freeze (B0) avoids this. |
| Sun 12-20 03:00 | `container-prune` | GHCR jobs look at `ghcr.io/StyxWorks/*`, which is empty or uppercase, so they no-op or fail. Docker Hub still prunes `wikid82/*` with the old credentials, as before. | none |
| Mon 12-21 00:00 | `supply-chain-verify` | Identity built from `StyxWorks/charon`, but the images were signed by `Wikid82/Charon`, so verification fails | red run |
| Tue 12-22 12:00 | `security-weekly-rebuild` | Invalid uppercase reference (F10) | red run |
| Next release | `release-assets` | Hardcoded old identity | Release assets missing until fixed |
| Any bot PR | release-please, promotion, toolchain bot | Fails if the org blocks Actions-created PRs (F12) or if `TOOLCHAIN_BOT_TOKEN` is unauthorized (F11) | no bot PRs |
| Ongoing | Pages, in-app links | `wikid82.github.io` returns 404 | Forwarding site (A8) |
| Ongoing (since v0.32.7) | In-app update check | Always says "no update" | Cannot be fixed in installed versions. Old image names keep updating (Watchtower and similar tools still work). Notice in What's New for anyone who upgrades. Forward fix in Commit 4. |

**Keeping it short.** Freeze merges, do Part A while the PR is being built, put Commits 1–2 first, then merge `development` into `main` the same day the PR merges. Scheduled and `workflow_run` workflows run from `main` (F9), so they are fixed only once `main` has the changes.

---

## 4. Technical Specifications

### 4.1 Image naming

Every publishing workflow declares the names once, as lowercase literals:

```yaml
env:
  IMAGE_NAME: styxworks/charon        # primary
  LEGACY_IMAGE_NAME: wikid82/charon   # aliases until 2027-03-31; '' freezes them
```

Orthrus uses `styxworks/orthrus` and `wikid82/orthrus`. The guard in Commit 7 rejects any other owner string in workflows.

**Tags on legacy names.** Legacy names get only what existing installs pull:

- release tags (`X.Y.Z`, `vX.Y.Z`, `X.Y`, and the other semver variants metadata-action emits today)
- `latest`
- the rolling `dev` and `nightly` tags

They never get `build-*`, `sha256-*`, `<branch>-<sha>`, `pr-*`, feature tags or dated `nightly-*` tags. Legacy tags then grow only by releases, and release tags are protected from pruning anyway.

### 4.2 Legacy publishing step

One helper, `scripts/ci/publish-legacy-aliases.sh`, is shared by `docker-build`, `nightly-build` and `orthrus-build` (DRY). It runs in the merge/publish job as **the last registry-touching steps**. Order:

1. The primary flow runs unchanged against the new names: per-arch push, manifest merge, GitHub attestations, cosign sign, Docker Hub SBOM attest. Logins are `ghcr.io` with `GITHUB_TOKEN` and `docker.io` with `DOCKERHUB_STYXWORKS_*`.
   **Docker Hub primary is required:** the secrets exist. The `HAS_DOCKERHUB_TOKEN` skip stays only for fork PRs; on non-fork events a missing secret is an error.
2. **Docker Hub legacy.**
   - Run `docker login docker.io` with the old `DOCKERHUB_USERNAME`/`DOCKERHUB_TOKEN`. This replaces the styxworks credential (F14), so nothing after this step may write to `docker.io/styxworks`.
   - Run `docker buildx imagetools create --tag docker.io/wikid82/charon:<t> … docker.io/styxworks/charon@<digest>`. Source and target are on the **same registry**, so blobs are mounted across repos. The source is public, and pulling it with the wikid82 login works.
   - Then run `cosign-ci.sh sign` and `cosign-ci.sh attest` (SBOM) on `docker.io/wikid82/charon@<digest>`.
3. **GHCR legacy, same host.**
   - Route A: keep the `GITHUB_TOKEN` login.
   - Route B: `docker login ghcr.io -u wikid82` with `GHCR_LEGACY_TOKEN`. This replaces the `GITHUB_TOKEN` login, which is why this step comes after every primary GHCR write. The classic PAT can read the org package (the user is an org owner, and `write:packages` implies `read:packages`) and can write the wikid82 package.
   - Then:
     - `imagetools create --tag ghcr.io/wikid82/charon:<t> … ghcr.io/styxworks/charon@<digest>`
     - `cosign-ci.sh sign` on the legacy ref
     - `cosign-ci.sh attest` (SBOM) on the legacy ref
     - `actions/attest` with `subject-name: ghcr.io/wikid82/charon` and `push-to-registry: true`

     The last two keep parity with today's GHCR SBOM attestation.
4. The step runs only when `LEGACY_IMAGE_NAME != ''`, the event is `push` or `schedule` or `workflow_dispatch`, and the date is on or before 2027-03-31 (a date guard, so the freeze happens even if C4 is forgotten). It **fails the job** on error. Users on old names must not silently stop getting updates.

**Why re-sign instead of `cosign copy`.** Cosign v3 may store signatures as OCI referrers. Whether `cosign copy` carries those is unverified (A2). Explicit sign and attest calls are deterministic and use the already-tested `cosign-ci.sh`. All legacy signatures carry the **new** identity (`StyxWorks/charon`).

### 4.3 Legacy GHCR credential: route A, then B

| Route | Setup | CI credential | Risk |
| --- | --- | --- | --- |
| **A** (preferred) | Package settings at `https://github.com/users/Wikid82/packages/container/{charon,orthrus}/settings` → *Manage Actions access* → *Add repository* → `StyxWorks/charon`, **Write** | `GITHUB_TOKEN` | none. **Unverified (F4, A1).** |
| **B** (fallback) | Classic PAT owned by Wikid82, `write:packages` only, **expires 2027-03-31**, saved as repo secret `GHCR_LEGACY_TOKEN` | exposed only in the legacy step's `env`; never on `pull_request` | Reaches all Wikid82 packages until expiry |

The helper picks `GHCR_LEGACY_TOKEN` if it is set, otherwise `GITHUB_TOKEN`.

**Probe (Commit 1 gate).** Commit 1 adds a `legacy_probe` boolean input to `docker-build.yml`'s existing `workflow_dispatch` trigger. Claude runs `gh workflow run docker-build.yml --ref chore/move-to-styxworks -f legacy_probe=true`, and F19 means the branch's own workflow copy runs. With `legacy_probe=true` the run publishes only the throwaway tag `migration-probe` to all four names and runs the full legacy step (copy, sign, attest). Then:

- Verify the four refs: same digest, and `cosign verify` passes.
- Delete the probe tags: by hand on Docker Hub and in the GHCR package UI (user), or leave them for `container-prune` on the primary names.

`migration-probe` does not match `PROTECTED_REGEX`.

### 4.4 Identity and verification (F15)

- `cosign-ci.sh identity-for-tag` **always emits `identity_regexp=`** during the transition. The regexp is anchored and accepts both owners for each branch:

  ```text
  ^https://github\.com/(Wikid82/Charon|StyxWorks/charon)/\.github/workflows/docker-build\.yml@refs/heads/main$
  ```

  `development` and `nightly-build` follow the same shape. The feature-ref branch stays an exact identity under `--repo`, because feature tags are always built post-move.
- The legacy owner is a single constant, `LEGACY_REPO="Wikid82/Charon"`. Setting it to `''` at C4 brings back exact identities for the new repo.
- Callers already handle both `identity=` and `identity_regexp=` (`supply-chain-verify.yml:692-701`).
- New bats cases in `scripts/tests/cosign-ci.bats`:
  - Each tag class (`latest`, `X.Y.Z`, `vX.Y.Z`, `dev`, `nightly`, `nightly-*`) produces a regexp that matches an **old-owner** fixture SAN and a **new-owner** fixture SAN.
  - The regexp rejects `https://github.com/Evil/Charon/...` and an unanchored suffix such as `…main.evil`.
  - With `LEGACY_REPO=''`, the output is an exact identity.
- `scripts/ci/release-assets.sh:24-27` moves to `StyxWorks/charon` and `ghcr.io/styxworks/charon`. It checks only post-move releases.
- **The PR cannot exercise `supply-chain-verify`** (F9). Its gate is: (a) the bats cases above, and (b) after `development` is merged into `main`, `gh workflow run supply-chain-verify.yml` on `main` (C1).

### 4.5 Pruning (F16)

- `container-prune.yml`:
  - GHCR jobs use `OWNER: styxworks` (a literal) for `charon`, `orthrus` and `charon-toolchain`.
  - Docker Hub jobs get `DOCKERHUB_USERNAME: ${{ secrets.DOCKERHUB_STYXWORKS_USERNAME }}` and `DOCKERHUB_TOKEN: ${{ secrets.DOCKERHUB_STYXWORKS_TOKEN }}`.
- `scripts/prune-{ghcr,dockerhub}.sh` default `OWNER` is `styxworks`. The Docker Hub script gets a guard that refuses to run when `${DOCKERHUB_USERNAME,,}` ≠ `${OWNER,,}`. The comparison is **case-insensitive**, because Docker Hub namespaces are lowercase while `OWNER` may arrive as `StyxWorks`. This stops it pruning the wrong namespace. Bats cases cover a match that differs only by case, and a mismatch.
- **Legacy names are never pruned again.**
  - They receive only protected or rolling tags (4.1).
  - Their existing `build-*`/PR leftovers older than 30 days were already pruned weekly up to now.
  - **`ghcr.io/wikid82/charon-toolchain` is never deleted.** Every commit before this PR pins it by digest, so rebuilding an old release depends on it.

### 4.6 Toolchain image: copy by digest (F18)

There is no rebuild. The PR keeps `CHARON_TOOLCHAIN_TAG` and `CHARON_TOOLCHAIN_DIGEST` unchanged and only changes `ARG CHARON_TOOLCHAIN_IMAGE` to `ghcr.io/styxworks/charon-toolchain`.

`toolchain-image.yml` gains an **adopt** path before its rebuild check:

- If `${TOOLCHAIN_IMAGE}:${KEY}` is missing and `ghcr.io/wikid82/charon-toolchain:${KEY}` exists, run:

  ```text
  docker buildx imagetools create --tag ${TOOLCHAIN_IMAGE}:${KEY} ghcr.io/wikid82/charon-toolchain@${PINNED_DIGEST}
  ```

  The copy is by digest, so the digest stays the same. The source is public; anonymous pull was verified.
- The copy runs with `GITHUB_TOKEN` in a same-repo PR run, so the new package is created by, and linked to, `StyxWorks/charon`.
- No pin change is needed, so neither a bot commit nor `TOOLCHAIN_BOT_TOKEN` is needed for this PR.
- The adopt path is removed on the next real toolchain bump (C2 follow-up issue).

**Key-input rule (verified 2026-12-17).** `scripts/toolchain-key.sh` hashes:

- the `caddy-inline`, `crowdsec-inline` and `toolchain-runtime` stage bodies;
- the version ARGs;
- the `xx` pin;
- `.docker/scripts/strip-openssl.sh`.

Commit 6 must leave **all of these byte-identical**, or the key changes and the copy-by-digest gate breaks. On a scratch copy of the Dockerfile:

- changing `ARG CHARON_TOOLCHAIN_IMAGE` (`:18`) and the comment at `:43` (outside the stages) left the key at `caddy-crowdsec-d5fe1d4947f53a08`;
- additionally changing the `image.source` label at `:1003`, which sits inside `toolchain-runtime`, changed the key to `caddy-crowdsec-7433c8c202d96095`.

Commit 6 changes only files and lines that are not key inputs:

- `Dockerfile:18` `ARG CHARON_TOOLCHAIN_IMAGE` and the comment at `:43`;
- `toolchain-image.yml:97`, plus the adopt path;
- `security-weekly-rebuild.yml:60`: replace `github.repository_owner` with the literal `styxworks` (F10);
- `scripts/verify-toolchain-pin.sh:54`;
- `renovate.json:967-969`;
- the comments in `build-offline.yml`, `.github/actions/build-charon-image/action.yml` and `scripts/toolchain-key.sh`'s header (a comment in the script, not a hashed input);
- the bats fixtures.

**Deferred to the next real toolchain bump**, recorded in the C2 follow-up issue: the `Dockerfile:1003` `image.source` label and the comment in `.docker/scripts/strip-openssl.sh:5`. Both are key inputs, and the next bump rebuilds the image anyway. The guard in Commit 7 allowlists those two lines until then.

### 4.7 Runtime changes (backend, Commit 4)

- `update_service.go`:
  - `apiURL` becomes `https://api.github.com/repos/StyxWorks/charon/releases/latest`.
  - **Delete the dead `repoOwner`/`repoName` fields.**
  - The default client gets `network.WithMaxRedirects(1)` plus a `CheckRedirect` wrapper, via a new unexported helper:

    ```go
    func githubAPIRedirectPolicy(next func(*http.Request, []*http.Request) error) func(*http.Request, []*http.Request) error
    ```

    The wrapper allows a hop only to `https://api.github.com`, then calls the existing SSRF check.
  - Tests:
    - a same-host 301 is followed and parsed;
    - a redirect to a foreign host is refused;
    - a second hop is refused;
    - a non-200 response gives `Available: false`.
- `orthrus_service.go:306` becomes `agentImageRepo = "styxworks/orthrus"`. This is safe because the same release publishes `styxworks/orthrus:X.Y.Z` (Commit 1). Update the snippet tests.

### 4.8 Frontend (Commit 5), including the What's New notice

- `constants/links.ts`: `GITHUB_REPO_URL = 'https://github.com/StyxWorks/charon'`.
- `constants/docs.ts`: `DOCS_SITE_URL = 'https://styxworks.github.io/charon'`. **This drops `/docs` (F8).**
- Add named constants for every hardcoded docs URL and use them in the six components listed in 2.2. Each URL path ends with `/`, which avoids the Pages 301 seen for paths without a trailing slash.
- Add a test that fails if any constant contains `/docs/`, `wikid82` or uppercase `Charon`.
- **What's New notice.**
  - A new `ImageMoveNotice` component in `WhatsNewModal.tsx`. It renders **above the release entries** in both **status** mode and **browse** mode (`BrowseChangelogDialog`). It uses the existing `Alert`-style UI, not a new pattern.
  - Key `whatsNew.imageMoveNotice` (en):

    > Charon has moved. If your image name contains wikid82, change it to styxworks (for example, styxworks/charon). The old image will stop receiving updates on March 31, 2027.

  - Translated into **all 28 locales** under `frontend/src/locales/*/translation.json`. Do not fall back to English.
  - The date comes from a constant, `LEGACY_IMAGE_END_DATE = '2027-03-31'` in `constants/links.ts`. It is formatted with `new Intl.DateTimeFormat(i18n.language, { dateStyle: 'long', timeZone: 'UTC' })` on `new Date('2027-03-31T00:00:00Z')`, and the resulting **string** is passed as the interpolation value `{{date}}`. Formatting in UTC keeps a negative-offset zone from showing March 30.
  - A unit test pins `process.env.TZ` or mocks `Intl` to `America/Los_Angeles` and asserts the English output contains `March 31, 2027`.
  - Tests in `WhatsNewModal.test.tsx`:
    - the notice is present and comes before the first entry in status mode;
    - the same in browse mode;
    - it is present in the loading, error and empty browse states.
  - Locale parity: add `'whatsNew.imageMoveNotice'` to the existing `it.each` list in `frontend/src/__tests__/i18n.test.ts:84` (the "locale parity" suite). Do not add a new test file. Also assert every locale's string contains `{{date}}`.
- Update the test fixtures that hold old URLs: `useSystemUpdates.test.tsx`, `WhatsNewModal.test.tsx`, `FeedbackWidget`, `Layout`, `LoginProtectionCard`, `NotificationCenter`, `docs.test.ts`.
- `Layout.tsx` sponsor links stay as they are (Q6).

### 4.9 Forwarding site (outside this repo)

A user site, `Wikid82/wikid82.github.io`, serves every path that no project site claims (A3). It never uses an old repo location (F6).

`404.html` (catch-all) and `index.html` run an inline script with case-insensitive matching:

| Pattern | Target |
| --- | --- |
| `^/charon(?:/docs)?(?:/(.*))?$` | `https://styxworks.github.io/charon/$1` |
| `^/hermes(?:/(.*))?$` | `https://styxworks.github.io/hermes/$1` |

An empty `$1` means the site root. The script keeps `search` and `hash`, uses `location.replace`, adds `noindex`, and shows a plain fallback link plus a link to `https://github.com/StyxWorks/charon` for paths it does not recognize. It has no third-party scripts.

Test table for the drafted script (Claude runs it in the scratchpad with node, using a pure `mapPath()` function):

| Input | Output |
| --- | --- |
| `/Charon` | `/charon/` |
| `/charon/` | `/charon/` |
| `/Charon/docs` | `/charon/` |
| `/Charon/docs/getting-started` | `/charon/getting-started` |
| `/Charon/docs/troubleshooting/geoip-database` | `/charon/troubleshooting/geoip-database` (the shipped GeoIP link) |
| `/charon/security` | `/charon/security` |
| `/Hermes/x` | `/hermes/x` |
| `/other` | fallback page |

### 4.10 Error handling and edge cases

| Case | Handling |
| --- | --- |
| Legacy push denied | `::error::` naming routes A and B; the job fails |
| Fork PRs | No legacy step, no new secrets. The Docker Hub skip applies only to forks. |
| After 2027-03-31 | The date guard skips the legacy step with a `::notice::` |
| New GHCR packages private (F13) | B3 makes them public. The Commit 1 gate pulls anonymously. |
| Old snippets reference `wikid82/orthrus:X.Y.Z` | Still served until 2027-03-31 and kept afterwards (frozen, not deleted) |

---

## 5. Implementation Phases

| Phase | Content | Size |
| --- | --- | --- |
| 1. Playwright | No new flow. Update the specs that assert URLs (`git grep -il wikid82 tests`). Add a What's New notice assertion to the existing What's New spec, if one exists. Targeted, firefox. | S |
| 2. Backend | Module rename (mechanical), update checker, Orthrus constant | M |
| 3. Frontend | Link constants, notice, 28 locales, tests | M |
| 4. CI | Dual publish, legacy helper, identities, prune, toolchain adopt | **L** |
| 5. Docs | README, docs, docs-site, compose files, migration guide, forwarding site, announcements | M |

---

## 6. Commit Slicing Strategy

**Decision:** one PR, branch `chore/move-to-styxworks` → `development`, merged only when complete. Afterwards, `development` is merged into `main` with a merge commit (user-approved). Several commits are `fix:`, which triggers builds and a release.

| # | Message | Scope / files | Depends on | Validation gate |
| --- | --- | --- | --- | --- |
| 1 | `fix(ci): publish images under styxworks with legacy wikid82 aliases` | `docker-build.yml` (`IMAGE_NAME`, `LEGACY_IMAGE_NAME`, `legacy_probe` input, required Docker Hub primary), `nightly-build.yml:23,529`, `orthrus-build.yml:60` and **vendor label `:238` → StyxWorks**, `supply-chain-verify.yml:23`, **`Dockerfile:1275-1276` labels → StyxWorks/charon** (this commit first creates the packages, F17), delete unused `IMAGE_NAME` at `e2e-tests-split.yml:120`; new `scripts/ci/publish-legacy-aliases.sh` plus `scripts/tests/publish-legacy-aliases.bats` | A5, A6 | actionlint; bats (tag filter excludes `nightly-*`/`build-*`/`pr-*`, date guard, credential choice, login order); PR CI `docker-build` green; **probe dispatch** (4.3): four refs with the same digest, `cosign verify` and SBOM attestation verify on all four; anonymous pull of `ghcr.io/styxworks/charon:migration-probe` (after B3) |
| 2 | `fix(ci): verify signatures for both repo owners and prune only styxworks` | `scripts/ci/cosign-ci.sh` (+ bats per 4.4), `scripts/ci/release-assets.sh` (+ bats), `container-prune.yml`, `scripts/prune-{ghcr,dockerhub}.sh` (+ bats incl. username≠owner guard) | 1 | bats green; shellcheck. `supply-chain-verify` is **not** run on the PR (F9); it is checked at C1. |
| 3 | `refactor: move Go modules to github.com/styxworks/charon` | 3× `go.mod`, `go.work`/`go.work.sum`, all imports, `Dockerfile:465-475` `-X`, `Makefile:79`, CodeQL models, coverage scripts, `renovate.json:1006`, `.claude/skills/*`; delete `backend/user_handler_coverage.txt` | — | `go build`, `go vet` and `go test ./...` per module; `gofmt -l` empty; `git grep -i 'github.com/wikid82/charon'` returns zero outside the allowlist; a built image reports the real version; the CodeQL PR check shows no new alerts |
| 4 | `fix: point update checks and agent snippets at StyxWorks` | `update_service.go` (+ test), `orthrus_service.go` (+ test) | 3 | scoped `go test ./internal/services/...` |
| 5 | `fix(frontend): move links to the StyxWorks site and announce the new image name` | 4.8 file list, 28 locale files, tests, affected Playwright specs | — | `npm run type-check`; scoped vitest; locale parity; targeted Playwright (firefox) |
| 6 | `chore(ci): move the toolchain image to ghcr.io/styxworks by digest` | non-key-input files only (4.6) and bats fixtures | 1 | **`bash scripts/toolchain-key.sh` still prints `caddy-crowdsec-d5fe1d4947f53a08`**; `git diff --exit-code -- .docker/scripts/strip-openssl.sh`; PR `toolchain-image` run adopts `:<key>` at the **same digest**; `verify-toolchain-pin` green; `CHARON_TOOLCHAIN_TAG` and `CHARON_TOOLCHAIN_DIGEST` unchanged |
| 7 | `docs: move links, image names and guides to StyxWorks` | 2.2 docs row; new `docs/guides/moving-to-styxworks.md` (+ nav in `docs-site/zensical.toml`); README notice line (same text as 4.8); new guard `scripts/ci/check-legacy-owner-refs.sh` (+ bats) wired into `quality-checks.yml`, allowlist from 2.2 | 1–6 | `bash docs-site/scripts/sync-docs.sh && cd docs-site && zensical build --strict`; guard green |
| 8 | `deps: move to github.com/styxworks/hermes v0.4.0` | 14 `.go` files, `backend/go.mod`/`go.sum`, `go.work.sum`, rename the deps script to `styxworks-hermes.sh`; review the Hermes v0.3.14 → v0.4.0 changes beyond the path | 3 | backend `go build`/`go test ./...` incl. notify adapter tests; `git grep -i 'wikid82/hermes'` returns zero outside the allowlist |

After that, the full Definition of Done runs once through `qa-security`, and the Supervisor reviews the implementation.
No session links or IDs appear in commits or the PR (CLAUDE.md).

### Rollback

- **Code:** revert the PR's merge commit, then revert the `development` → `main` merge if it has already happened. Images under `styxworks` are harmless and stay.
- **Legacy publishing only:** set `LEGACY_IMAGE_NAME: ''`.
- **Transfer back to `Wikid82`:** possible, because no repo exists at the old name. It would need this PR reverted and the `styxworks` packages re-linked. Not recommended once users have switched.
- **Forwarding site:** archive `Wikid82/wikid82.github.io`. It has no effect on Charon.

---

## 7. Runbook

### Done

Transfer (~07:23 UTC), local `origin`, Hermes v0.4.0, Docker Hub styxworks secrets.

### Part A: now, in parallel with the PR work

| # | Who | Step |
| --- | --- | --- |
| B0 | User | **Merge freeze** on `development`, `main` and `nightly`, including Renovate automerge (pause the app or use the Dependency Dashboard). No workflows are disabled (user decision). Today's 09:00 nightly failure is accepted (section 3). |
| A3 | User (web UI) | Org → Actions → General: enable *Allow GitHub Actions to create and approve pull requests* and match the old workflow permissions. Org → Packages: allow **public** packages. Org → Personal access tokens: allow fine-grained tokens, and keep classic tokens allowed. |
| A4 | User (web UI) | Reissue `TOOLCHAIN_BOT_TOKEN` as fine-grained with resource owner **StyxWorks**, repo `charon`. Check `CHARON_TOKEN`, `CHARON_CI_TRIGGER_TOKEN`, `RENOVATE_TOKEN` and `ADD_TO_PROJECT_PAT`; reissue each one that is fine-grained (F11 means they fail rather than fall back). |
| A5 | User (web UI) | Try legacy GHCR route A (4.3) for `charon` and `orthrus`. If `StyxWorks/charon` cannot be added, create the route-B classic token (`write:packages` only, **expires 2027-03-31**) as `GHCR_LEGACY_TOKEN`. |
| A6 | User (Docker Hub), **must be confirmed before the B2 probe** | Confirm `styxworks/charon` and `styxworks/orthrus` exist and are **public**, and that the token has Read & Write. Write the repo descriptions. |
| A7 | User (web UI) | Install Renovate, Codecov, Claude and any other apps on the org for `charon`. Move the `PROJECT_URL` project if it is personal. |
| A8 | User, content drafted by Claude | Create the `Wikid82/wikid82.github.io` forwarding site (4.9). **Never create `Wikid82/Charon` or `Wikid82/charon`.** |
| A9 | User, text drafted by Claude | Add the notice line (4.8 wording) at the top of the `wikid82/charon` and `wikid82/orthrus` Docker Hub descriptions, and in a pinned issue or Discussion. |

### Part B: the PR

| # | Who | Step |
| --- | --- | --- |
| B1 | Claude | Create the branch and delegate Commits 1–8 in order, each with its gate. Commits 3–5 and 8 need none of Part A and can start now. |
| B2 | Claude | Push and open the PR into `development`. **Run the probe dispatch (4.3) only after the user confirms A6 (Docker Hub repos public, token Read & Write) and A5 (route chosen).** The probe writes to all four names, so an unconfirmed A6 would make it fail or create a private Docker Hub repo. |
| B3 | User (web UI) | Once the first PR build creates `ghcr.io/styxworks/{charon,orthrus}` (and Commit 6 creates `charon-toolchain`), set `charon` and `orthrus` **public**. Check that all three show `StyxWorks/charon` under *Manage Actions access*. |
| B4 | Claude | Supervisor review, then `qa-security` DoD, then fixes. |
| B5 | Claude (with approval) | Merge the PR into `development` (merge commit). Then open and merge **`development` → `main` with "Create a merge commit"** (never squash), and sync `nightly`. This releases the pending features at the same time. |

### Part C: after `main` has the changes

| # | Who | Step |
| --- | --- | --- |
| C1 | Claude | Run the verification in section 9 on the release. Dispatch `supply-chain-verify` on `main` (F9). |
| C2 | Claude | Lift the freeze. File the follow-up issue **"Finish the toolchain move on the next real bump"** with three items: remove the adopt path, update the `Dockerfile:1003` `image.source` label, and update the `.docker/scripts/strip-openssl.sh:5` comment. The bump changes the key anyway, then drop the guard allowlist entries for those two lines. |
| C3 | User + Claude | Release notes start with the notice line. Link the migration guide. |
| C4 | User + Claude, **2027-03-31** | Freeze the legacy names: set `LEGACY_IMAGE_NAME: ''` (the date guard already stops publishing), `LEGACY_REPO=''`, delete `GHCR_LEGACY_TOKEN` (it has expired anyway), keep the old Docker Hub secrets only if still needed, update the Docker Hub descriptions to "frozen", and remove the What's New notice in the next release. Keep every legacy image. |

---

## 8. Priorities & Ordering

| Finding | Severity | Handling |
| --- | --- | --- |
| F2: all publishing broken | **Critical** | Commits 1–2 first; freeze (B0) |
| F7: update checks dead since v0.32.7 | **High** | Forward fix in Commit 4, plus the What's New notice for anyone who upgrades. **CLAUDE.md wants high findings fixed in their own PR.** This one is caused by the move and edits the same URL, so it stays here as its own `fix:` commit unless the user says otherwise (Q8). |
| F11/F12: tokens and org settings | High (ops) | A3–A4 before merge |
| F10, F15, F16: scheduled CI | High (CI) | Commits 2 and 6. Failures in the window are accepted (user decision). |
| F8: in-app docs links already 404 | Medium | Folded into Commit 5 (same constants) |
| Dead `repoOwner`/`repoName` fields, unused `e2e-tests-split` `IMAGE_NAME`, stray `backend/user_handler_coverage.txt` | Low | Deleted in Commits 4, 1 and 3 (CLEAN rule) |
| Hermes path | Low | Commit 8 |

Order: B0 and Part A now. Commits 3, 4, 5 and 8 can start right away, and Commits 1, 2 and 6 follow once A5 and A6 are done. Then B2–B5, then Part C. A8 and A9 can happen any time.
No findings are left to file as issues, apart from the toolchain-adopt cleanup issue filed at C2.

---

## 9. Verification

1. After the `main` merge: `docker-build`, `nightly-build` (or a dispatch on `nightly`), `orthrus-build` and `release-assets` are green.
2. Logged out, `docker pull` works for the release tag of `ghcr.io/styxworks/charon`, `docker.io/styxworks/charon`, `ghcr.io/wikid82/charon` and `docker.io/wikid82/charon`, and for the same four `orthrus` refs. `docker buildx imagetools inspect <ref> --format '{{json .Manifest}}' | jq -r .digest` returns the **same digest** for all four.
3. `cosign verify <ref> --certificate-identity-regexp '^https://github\.com/StyxWorks/charon/\.github/workflows/docker-build\.yml@refs/heads/main$' --certificate-oidc-issuer https://token.actions.githubusercontent.com` passes for all four refs. `cosign verify-attestation --type cyclonedx` passes for all four.
4. `gh attestation verify oci://ghcr.io/wikid82/charon@<digest> --repo StyxWorks/charon` passes.
5. `supply-chain-verify`, dispatched on `main`, is green for both `latest` (new identity) and an older release (old identity).
6. The new container reports its real version. The update check returns `latest_version`.
7. The What's New dialog shows the notice above the entries in status and browse modes, in English and in one other locale.
8. In a browser, `https://wikid82.github.io/Charon/docs/troubleshooting/geoip-database` lands on `https://styxworks.github.io/charon/troubleshooting/geoip-database/`. `/charon/security` and `/hermes/` also forward.
9. `scripts/ci/check-legacy-owner-refs.sh` passes.
10. The next release-please PR and the next toolchain bot PR open and start checks. The next Sunday `container-prune` is green.

---

## 10. Acceptance Criteria

- Until 2027-03-31, every release is published at four addresses per image, with the same digest, signed and SBOM-attested.
- Live code, CI and docs mention `wikid82` only where allowlisted.
- Go modules use `github.com/styxworks/charon/*`, and Hermes is `github.com/styxworks/hermes v0.4.0`.
- The update checker uses `StyxWorks/charon` and tolerates one `api.github.com` redirect. The dead fields are gone.
- In-app docs links resolve. The What's New notice shows in all locales. Old `wikid82.github.io` links forward.
- The full Definition of Done passes in CI.

---

## 11. Unverified Assumptions

| # | Assumption | How to verify |
| --- | --- | --- |
| A1 | A personal GHCR package can grant Actions Write to an org-owned repo (route A) | A5 plus the probe |
| A2 | `cosign copy` carries cosign v3 referrer-stored signatures. This plan does not rely on it; it re-signs instead. | not needed |
| A3 | A `wikid82.github.io` user site serves its `404.html` for `/Charon/…`, `/charon/…` and `/hermes/…` | A8 browser check |
| A4 | The new org allows classic PATs by default | A3 settings page |
| A5 | A GHCR package created by `imagetools create` under `GITHUB_TOKEN` in a same-repo PR run is linked to `StyxWorks/charon`, even though the copied manifest carries the old `image.source` label | B3 check of *Manage Actions access* |
| A6 | `imagetools create` across repos on the same registry preserves the manifest-list digest and mounts blobs using only the target credential, with a public source | probe |
| A7 | Nothing outside this repo imports `github.com/Wikid82/charon/*` | low risk |
| A8 | Codecov keeps mapping uploads after the app is installed on the org | first PR upload |
| A9 | Whether today's 09:00 nightly leaves `docker.io/wikid82/charon:nightly` updated while GHCR stays stale (partial publish) | check the run after 09:00 |
| A10 | (Resolved) `frontend/src/__tests__/i18n.test.ts` has a locale-parity `it.each`. Commit 5 extends it. | verified |

---

## 12. Open Questions (user only)

- **Q3.** Are `CHARON_TOKEN`, `CHARON_CI_TRIGGER_TOKEN`, `RENOVATE_TOKEN` and `ADD_TO_PROJECT_PAT` classic or fine-grained? Is the project behind `PROJECT_URL` personal?
- **Q4.** If route A fails, is the classic `GHCR_LEGACY_TOKEN` acceptable? It covers all Wikid82 packages until it expires on 2027-03-31.
- **Q6.** Should `FUNDING.yml` and the `Layout.tsx` sponsor links stay pointed at your personal Wikid82 accounts? (This plan keeps them.)
- **Q8.** Should the update-checker fix stay in this PR, or ship as its own PR as CLAUDE.md's rule for high findings says?
- **Q9.** Is it OK to create `Wikid82/wikid82.github.io` for the forwarding pages?
- **Q10.** Should the What's New notice also go out to users who never open the dialog, for example as a one-time banner? Not planned; the dialog was the user's choice.

Answered since Rev 2:

- Q1: repo name `charon` is kept.
- Q2: Docker Hub `styxworks` is a personal account.
- Q5: end date is 2027-03-31.
- Q7: `development` is merged into `main` with a merge commit, with no soak.
