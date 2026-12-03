# Container Registry Prune

`.github/workflows/container-prune.yml` runs weekly (Sundays 03:00 UTC, or manually) and
prunes the `charon` and `orthrus` images on GHCR and Docker Hub using
`scripts/prune-ghcr.sh` and `scripts/prune-dockerhub.sh` (shared helpers in
`scripts/lib/prune-common.sh`).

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
something unparseable, the set is incomplete, so the run deletes nothing and exits 1. Docker Hub
prune only deletes tags, never manifests, so there the only rule is that an attached tag stays while its subject
digest belongs to a retained tag; if the tag listing is incomplete or carries no digests, attached
tags are left alone and the run exits 1.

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
- Tests: `bats scripts/tests/prune-*.bats` (stub `curl`, no network).
