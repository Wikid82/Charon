# Container Registry Prune

`.github/workflows/container-prune.yml` runs weekly (Sundays 03:00 UTC, or manually) and
prunes the `charon` and `orthrus` images on GHCR and Docker Hub, and the `charon-toolchain`
image on GHCR only, using `scripts/prune-ghcr.sh` and `scripts/prune-dockerhub.sh` (shared
helpers in `scripts/lib/prune-common.sh`).

## charon-toolchain pins (GHCR only)

`ghcr.io/styxworks/charon-toolchain` (tags `caddy-crowdsec-<hash>`, `YYYYMMDD`, `latest`) is
consumed by digest from the app `Dockerfile`, so a pruned digest breaks a rebuild of any release
that pins it. `scripts/ci/collect-toolchain-pins.sh` collects every pin from `origin/main`,
`origin/development`, `origin/nightly`, each `origin/bot/bump-toolchain-image*` branch and every
release tag, and it leniently protects every other remote branch (feature, fix and other bot
branches). Its digests and their `caddy-crowdsec-<hash>` key tags are protected, together with
everything they reference (platform children, attestations, signatures).

- A release tag whose `Dockerfile` never mentions the toolchain predates it and is skipped
  (logged). A tag or expected branch that mentions it but has no single well-formed
  `ARG CHARON_TOOLCHAIN_TAG` / `ARG CHARON_TOOLCHAIN_DIGEST` pair fails closed.
- Fails closed (no deletions for the toolchain image, exit 1) when the checkout is shallow
  (`fetch-depth: 0` is set for this matrix entry), a fetch fails, an expected branch is
  missing, or any pin is absent, duplicated, quoted or malformed.
- Other remote branches (lenient, never fail the run): a well-formed pin is protected; a branch
  with no toolchain reference, or no readable `Dockerfile`, is skipped (logged); a branch that
  mentions the toolchain with an unreadable pin warns and protects every `sha256:` digest its
  `Dockerfile` mentions for the toolchain.
- A pinned digest that is not in the GHCR listing is a warning naming the refs that pin it,
  not a failure, so one stale pin cannot block pruning.
- Retention otherwise follows the table above: `caddy-crowdsec-*` and `YYYYMMDD` tags are aged
  (`KEEP_DAYS`, newest `KEEP_LAST_N` shielded). The toolchain job overrides `BUILD_TAG_REGEX`
  to `["^build-","^sha256-"]`, because the default bare-hex rule would classify date tags as
  build class.
- Not covered: pins that exist only in refs that are not on `origin` (local branches, forks,
  unpushed work). Such a digest can be pruned after `KEEP_DAYS`; a rebuild of that work then needs
  a rebuild of the toolchain (`toolchain-image.yml`).

## Retention policy

| Class | Matches | Retention |
| --- | --- | --- |
| Protected | `PROTECTED_REGEX`: semver (`1.2.3`, `v1.2.3`), `latest`, `main`, `develop` | Never pruned. On GHCR, a version with any protected tag is kept. |
| Attached | `sha256-<64 hex>` with an optional `.sig`, `.att` or `.sbom` suffix (signatures, attestations, referrer lists) | Kept while the digest it refers to is retained (see below). Otherwise `BUILD_KEEP_DAYS` (default 7). Exempt from the keep-last-N shield. |
| Per-build | `BUILD_TAG_REGEX`: `build-*`, other `sha256-*`, `development-<sha>`, `main-<sha>`, `development-<runid>`, bare 7-40 char hex | `BUILD_KEEP_DAYS` (default 7). Exempt from the keep-last-N shield, so the limit is absolute. |
| Everything else | `nightly-*`, `pr-*`, `dev`, `beta`, ... | `KEEP_DAYS` (default 30), except the `KEEP_LAST_N` (default 30) newest. |
| Untagged (GHCR) | versions with no tags | `KEEP_DAYS` when `PRUNE_UNTAGGED=true`. |

### Referenced images are never deleted (GHCR)

Before deleting anything, the GHCR prune builds the set of digests that retained versions
depend on: platform manifests, BuildKit attestation manifests, and referrers (signatures and
attestations) listed by the `sha256-<digest>` fallback tag, walked recursively. Any version
whose digest is in that set is kept, whatever its tags. If any registry lookup fails or returns
something unparseable, the set is incomplete, so the run deletes nothing and exits 1.

Registry requests use a 30 second timeout and retry transport errors, 429 and 5xx with backoff
(4 attempts). A 401 refreshes the registry token once. The log prints walk progress every 50
digests and the total request count at the end, for dry runs too.

**Dangling references.** A retained index can list a child that GHCR no longer has (a 404 with
`MANIFEST_UNKNOWN`). Such a child is logged as a warning naming the index it came from, kept in the
referenced set, and counted in `GHCR dangling references: N` in the summary. Only a child of an
index the walk fetched successfully qualifies, and the child must not be in the versions listing: a
listed digest that answers `MANIFEST_UNKNOWN` is an inconsistency and fails closed. A 404 on a
retained root, a 404 with any other body, and every other failure still fail closed.

**Log lines** for GHCR keep and candidate decisions include `digest=sha256:...`, so a dry run can be
checked against the children of a release.

Docker Hub prune only deletes tags, never manifests. An attached tag stays while its subject digest
belongs to a retained tag. Pagination follows the `next` field and stops on the last page, which
has `next: null`. The first page's `count` is the listing's total; collecting fewer tags than that
makes the listing incomplete. A page that is not a results list (for example an error body) makes the listing
incomplete: attached tags are then left alone and the run exits 1. Docker Hub's public tag objects
carry a top-level `digest` and `images[].digest`.

Job timeouts: GHCR 60 minutes (the charon walk took about 20 minutes in run 47207334764), Docker Hub
30 minutes.

`workflow_dispatch` inputs: `keep_days`, `build_keep_days`, `keep_last_n`, `dry_run`.

## Verified deletes

Each delete checks the HTTP status. 2xx counts as deleted; 404 counts as already gone.
Anything else (for example 403) is logged as `delete FAILED http=<code>`, counted in
`TOTAL_FAILED`, and the script exits 1 after writing `prune-summary-*.env`. The workflow
summary shows a Failed column.

If Docker Hub deletes fail with 403, the `DOCKERHUB_TOKEN` access token lacks delete
rights; create a token with **Read, Write, Delete** permission.

## Known limitations

- Docker Hub untagged manifests are not pruned. Docker Hub's tags API never lists them and
  no documented API to enumerate or delete individual manifest digests could be verified
  (`/v2/repositories/{ns}/{repo}/images` and `/manifests/{digest}` return 404, and the
  published Hub API spec has neither).
- GHCR's versions API reports no size, so GHCR runs report counts only.
- The toolchain image is not on Docker Hub (`toolchain-image.yml` publishes to GHCR only), so
  it has no Docker Hub prune.
- Tests: `bats scripts/tests/prune-*.bats` (stub `curl`, no network).
