#!/usr/bin/env bats
#
# scripts/prune-ghcr.sh — verified deletes and retention classes, driven by a
# stub curl (see helpers/prune_fixture.bash). No network or credentials.

load helpers/prune_fixture

setup() {
  pf_setup
  export GITHUB_TOKEN=secret-token OWNER=o IMAGE_NAME=charon
  export KEEP_DAYS=30 BUILD_KEEP_DAYS=7 KEEP_LAST_N=2 DRY_RUN=false PRUNE_UNTAGGED=true
  export PROTECTED_REGEX='["^v?[0-9]+\\.[0-9]+\\.[0-9]+$","^latest$","^main$","^develop$"]'
  pf_route GET '*/orgs/o/packages/container/charon/versions?per_page=100&page=2' 200 '[]'
  pf_route GET 'https://ghcr.io/token*' 200 '{"token":"registry-token"}'
}
teardown() { pf_teardown; }

# run_prune: any digest a test did not route answers as a childless image manifest, so
# tests only route the manifests whose references they assert on. Specific routes come
# first in the routes file and win. Fallback tags (sha256-*) are not covered and 404.
run_prune() {
  pf_route GET '*/v2/o/charon/manifests/sha256:*' 200 "$(pf_image_json)"
  pf_route GET '*/v2/o/charon/manifests/sha256-*' 404 "$(pf_manifest_unknown)"
  run bash "$PF_ROOT/scripts/prune-ghcr.sh"
}

# pf_manifest_unknown: the registry's 404 body for a digest or tag it does not have.
pf_manifest_unknown() { echo '{"errors":[{"code":"MANIFEST_UNKNOWN","message":"manifest unknown"}]}'; }

# ghcr_manifest REF STATUS [BODY]: routes a registry manifest GET for a digest or fallback tag.
ghcr_manifest() { pf_route GET "*/v2/o/charon/manifests/$1" "$2" "${3:-}"; }

# ghcr_page1_routes: the versions list route for page 1 alone (for tests that declare page 2+).
ghcr_versions_route() {
  pf_route GET "*/orgs/o/packages/container/charon/versions?per_page=100&page=$1" 200 "$2"
}


@test "204 deletes are counted as deleted and exit 0" {
  pf_route GET '*/orgs/o/packages/container/charon/versions?per_page=100&page=1' 200 "$(pf_ghcr_versions_json <<< '11 10 build-abc1234-amd64')"
  pf_route DELETE '*/versions/11' 204
  run_prune
  [ "$status" -eq 0 ]
  grep -q '^TOTAL_DELETED=1$' prune-summary-ghcr.env
  grep -q '^TOTAL_FAILED=0$' prune-summary-ghcr.env
  [[ "$output" != *"≈"* ]]
}

@test "403 is not counted as deleted, is logged, and exits non-zero" {
  pf_route GET '*/orgs/o/packages/container/charon/versions?per_page=100&page=1' 200 "$(pf_ghcr_versions_json <<< '11 10 build-abc1234-amd64')"
  pf_route DELETE '*/versions/11' 403 '{"message":"Forbidden"}'
  run_prune
  [ "$status" -eq 1 ]
  [[ "$output" == *"delete FAILED http=403"* ]]
  [[ "$output" != *"secret-token"* ]]
  grep -q '^TOTAL_DELETED=0$' prune-summary-ghcr.env
  grep -q '^TOTAL_FAILED=1$' prune-summary-ghcr.env
}

@test "404 on delete is treated as already gone" {
  pf_route GET '*/orgs/o/packages/container/charon/versions?per_page=100&page=1' 200 "$(pf_ghcr_versions_json <<< '11 10 build-abc1234-amd64')"
  pf_route DELETE '*/versions/11' 404 '{"message":"Not Found"}'
  run_prune
  [ "$status" -eq 0 ]
  grep -q '^TOTAL_DELETED=1$' prune-summary-ghcr.env
}

@test "build tags expire after 7 days; nightly and pr tags keep the 30 day rule" {
  pf_route GET '*/orgs/o/packages/container/charon/versions?per_page=100&page=1' 200 "$(pf_ghcr_versions_json <<'T'
1 8 build-aaa1111-amd64
2 3 build-bbb2222-amd64
3 9 sha256-abcdef.sbom
4 8 development-1234567
5 6 main-7654321
6 10 abcdef1
7 10 nightly-2026-01-01
8 40 nightly-2026-01-02
9 35 pr-5
T
)"
  pf_route DELETE '*' 204
  KEEP_LAST_N=0 run_prune
  [ "$status" -eq 0 ]
  for id in 1 3 4 6 8 9; do [ "$(pf_deleted_id "$id")" -eq 1 ]; done
  for id in 2 5 7; do [ "$(pf_deleted_id "$id")" -eq 0 ]; done
}

@test "protected tags are never deleted, even alongside build tags" {
  pf_route GET '*/orgs/o/packages/container/charon/versions?per_page=100&page=1' 200 "$(pf_ghcr_versions_json <<'T'
1 400 v1.2.3
2 400 latest
3 400 main
4 400 develop
5 400 1.2.3,build-abc1234-amd64
T
)"
  pf_route DELETE '*' 204
  KEEP_LAST_N=0 run_prune
  [ "$status" -eq 0 ]
  [ "$(pf_deleted)" -eq 0 ]
}

@test "last-N shield protects only non-build tags" {
  pf_route GET '*/orgs/o/packages/container/charon/versions?per_page=100&page=1' 200 "$(pf_ghcr_versions_json <<'T'
1 40 build-aaa1111-amd64
2 41 build-bbb2222-amd64
3 50 pr-1
4 51 pr-2
5 52 pr-3
T
)"
  pf_route DELETE '*' 204
  KEEP_LAST_N=2 run_prune
  [ "$status" -eq 0 ]
  for id in 1 2 5; do [ "$(pf_deleted_id "$id")" -eq 1 ]; done
  for id in 3 4; do [ "$(pf_deleted_id "$id")" -eq 0 ]; done
}

@test "untagged versions follow KEEP_DAYS and PRUNE_UNTAGGED" {
  pf_route GET '*/orgs/o/packages/container/charon/versions?per_page=100&page=1' 200 "$(pf_ghcr_versions_json <<'T'
1 40
2 10
T
)"
  pf_route DELETE '*' 204
  run_prune
  [ "$status" -eq 0 ]
  [ "$(pf_deleted_id 1)" -eq 1 ]
  [ "$(pf_deleted_id 2)" -eq 0 ]
  : > "$PF_DIR/calls"
  PRUNE_UNTAGGED=false run_prune
  [ "$(pf_deleted)" -eq 0 ]
}

@test "dry run lists candidates but issues no DELETE" {
  pf_route GET '*/orgs/o/packages/container/charon/versions?per_page=100&page=1' 200 "$(pf_ghcr_versions_json <<< '11 10 build-abc1234-amd64')"
  pf_route DELETE '*' 204
  DRY_RUN=true run_prune
  [ "$status" -eq 0 ]
  [[ "$output" == *"DRY RUN: would delete"* ]]
  [ "$(pf_deleted)" -eq 0 ]
  grep -q '^TOTAL_CANDIDATES=1$' prune-summary-ghcr.env
  grep -q '^TOTAL_DELETED=0$' prune-summary-ghcr.env
}

@test "digests referenced by a retained index are never deleted (platform and attestation manifests)" {
  pf_route GET '*/orgs/o/packages/container/charon/versions?per_page=100&page=1' 200 "$(pf_ghcr_versions_json <<'T'
1 400 v1.2.3
2 40
3 40
4 40
T
)"
  ghcr_manifest "$(pf_dg 1)" 200 "$(pf_index_json "$(pf_dg 2)" "$(pf_dg 3)")"
  ghcr_manifest "$(pf_dg 2)" 200 "$(pf_image_json)"
  ghcr_manifest "$(pf_dg 3)" 200 "$(pf_image_json)"
  pf_route DELETE '*' 204
  run_prune
  [ "$status" -eq 0 ]
  [ "$(pf_deleted_id 2)" -eq 0 ]
  [ "$(pf_deleted_id 3)" -eq 0 ]
  [ "$(pf_deleted_id 4)" -eq 1 ]
}

@test "referrer manifests and attached tags of a kept release survive; orphans are pruned" {
  pf_route GET '*/orgs/o/packages/container/charon/versions?per_page=100&page=1' 200 "$(pf_ghcr_versions_json <<'T'
1 400 v1.2.3
2 40
5 40 sha256-0000000000000000000000000000000000000000000000000000000000000001
6 40
7 40
8 40 sha256-0000000000000000000000000000000000000000000000000000000000000099
9 3 sha256-0000000000000000000000000000000000000000000000000000000000000098
T
)"
  ghcr_manifest "$(pf_dg 1)" 200 "$(pf_index_json "$(pf_dg 2)")"
  ghcr_manifest "$(pf_dg 2)" 200 "$(pf_image_json)"
  ghcr_manifest "$(pf_digest_tag "$(pf_dg 1)")" 200 "$(pf_index_json "$(pf_dg 6)")"
  ghcr_manifest "$(pf_dg 6)" 200 "$(pf_image_json)"
  pf_route DELETE '*' 204
  run_prune
  [ "$status" -eq 0 ]
  [ "$(pf_deleted_id 7)" -eq 1 ]
  [ "$(pf_deleted_id 8)" -eq 1 ]
  for id in 1 2 5 6 9; do [ "$(pf_deleted_id "$id")" -eq 0 ]; done
}

@test "a tagged candidate whose digest is still referenced by a kept index is kept" {
  pf_route GET '*/orgs/o/packages/container/charon/versions?per_page=100&page=1' 200 "$(pf_ghcr_versions_json <<'T'
1 400 v1.2.3
2 40 nightly-old
T
)"
  ghcr_manifest "$(pf_dg 1)" 200 "$(pf_index_json "$(pf_dg 2)")"
  ghcr_manifest "$(pf_dg 2)" 200 "$(pf_image_json)"
  pf_route DELETE '*' 204
  KEEP_LAST_N=0 run_prune
  [ "$status" -eq 0 ]
  [[ "$output" == *"keep (referenced)"* ]]
  [ "$(pf_deleted)" -eq 0 ]
}

@test "a recent untagged index is a root: its aged children are kept" {
  pf_route GET '*/orgs/o/packages/container/charon/versions?per_page=100&page=1' 200 "$(pf_ghcr_versions_json <<'T'
1 3
2 40
T
)"
  ghcr_manifest "$(pf_dg 1)" 200 "$(pf_index_json "$(pf_dg 2)")"
  ghcr_manifest "$(pf_dg 2)" 200 "$(pf_image_json)"
  pf_route DELETE '*' 204
  run_prune
  [ "$status" -eq 0 ]
  [ "$(pf_deleted)" -eq 0 ]
}

@test "a missing fallback referrer tag (404) means no referrers and orphans are still pruned" {
  pf_route GET '*/orgs/o/packages/container/charon/versions?per_page=100&page=1' 200 "$(pf_ghcr_versions_json <<'T'
1 400 v1.2.3
4 40
T
)"
  ghcr_manifest "$(pf_dg 1)" 200 "$(pf_image_json)"
  pf_route DELETE '*' 204
  run_prune
  [ "$status" -eq 0 ]
  [[ "$output" != *"skipping all deletions"* ]]
  [ "$(pf_deleted_id 4)" -eq 1 ]
}

@test "a failed manifest fetch fails closed: nothing is deleted and the run fails" {
  pf_route GET '*/orgs/o/packages/container/charon/versions?per_page=100&page=1' 200 "$(pf_ghcr_versions_json <<'T'
1 400 v1.2.3
4 40
T
)"
  ghcr_manifest "$(pf_dg 1)" 500 '{"errors":[]}'
  pf_route DELETE '*' 204
  run_prune
  [ "$status" -eq 1 ]
  [[ "$output" == *"skipping all deletions"* ]]
  [ "$(pf_deleted)" -eq 0 ]
}

@test "a failed referrer lookup (not 404) fails closed" {
  pf_route GET '*/orgs/o/packages/container/charon/versions?per_page=100&page=1' 200 "$(pf_ghcr_versions_json <<'T'
1 400 v1.2.3
4 40
T
)"
  ghcr_manifest "$(pf_dg 1)" 200 "$(pf_image_json)"
  ghcr_manifest "$(pf_digest_tag "$(pf_dg 1)")" 503 '{"errors":[]}'
  pf_route DELETE '*' 204
  run_prune
  [ "$status" -eq 1 ]
  [ "$(pf_deleted)" -eq 0 ]
}

@test "an unparseable manifest body fails closed" {
  pf_route GET '*/orgs/o/packages/container/charon/versions?per_page=100&page=1' 200 "$(pf_ghcr_versions_json <<'T'
1 400 v1.2.3
4 40
T
)"
  ghcr_manifest "$(pf_dg 1)" 200 'not json at all'
  pf_route DELETE '*' 204
  run_prune
  [ "$status" -eq 1 ]
  [ "$(pf_deleted)" -eq 0 ]
}

@test "an index listing a malformed digest fails closed" {
  pf_route GET '*/orgs/o/packages/container/charon/versions?per_page=100&page=1' 200 "$(pf_ghcr_versions_json <<'T'
1 400 v1.2.3
4 40
T
)"
  ghcr_manifest "$(pf_dg 1)" 200 "$(pf_index_json 'sha256:zz')"
  pf_route DELETE '*' 204
  run_prune
  [ "$status" -eq 1 ]
  [ "$(pf_deleted)" -eq 0 ]
}

@test "a failed registry token exchange fails closed" {
  pf_reset_routes
  ghcr_versions_route 1 "$(pf_ghcr_versions_json <<'T'
1 400 v1.2.3
4 40
T
)"
  ghcr_versions_route 2 '[]'
  pf_route GET 'https://ghcr.io/token*' 401 '{"errors":[]}'
  pf_route DELETE '*' 204
  run_prune
  [ "$status" -eq 1 ]
  [[ "$output" == *"skipping all deletions"* ]]
  [ "$(pf_deleted)" -eq 0 ]
}

@test "pagination: a retained index on page 2 protects children listed on page 1" {
  pf_reset_routes
  pf_route GET 'https://ghcr.io/token*' 200 '{"token":"registry-token"}'
  ghcr_versions_route 1 "$(pf_ghcr_versions_json <<'T'
2 40
4 40
T
)"
  ghcr_versions_route 2 "$(pf_ghcr_versions_json <<'T'
1 400 v1.2.3
T
)"
  ghcr_versions_route 3 '[]'
  ghcr_manifest "$(pf_dg 1)" 200 "$(pf_index_json "$(pf_dg 2)")"
  ghcr_manifest "$(pf_dg 2)" 200 "$(pf_image_json)"
  pf_route DELETE '*' 204
  run_prune
  [ "$status" -eq 0 ]
  [ "$(pf_deleted_id 2)" -eq 0 ]
  [ "$(pf_deleted_id 4)" -eq 1 ]
}

@test "the registry repository name is lowercased (GHCR rejects mixed case)" {
  export OWNER=Wikid82
  pf_reset_routes
  pf_route GET 'https://ghcr.io/token*' 200 '{"token":"registry-token"}'
  pf_route GET '*/orgs/Wikid82/packages/container/charon/versions?per_page=100&page=1' 200 "$(pf_ghcr_versions_json <<'T'
1 400 v1.2.3
4 40
T
)"
  pf_route GET '*/orgs/Wikid82/packages/container/charon/versions?per_page=100&page=2' 200 '[]'
  pf_route GET '*/v2/wikid82/charon/manifests/'"$(pf_dg 1)" 200 "$(pf_image_json)"
  pf_route GET '*/v2/wikid82/charon/manifests/sha256-*' 404 "$(pf_manifest_unknown)"
  pf_route DELETE '*' 204
  run_prune
  [ "$status" -eq 0 ]
  [ "$(pf_deleted_id 4)" -eq 1 ]
}

@test "dry run walks the referenced set but issues no DELETE" {
  pf_route GET '*/orgs/o/packages/container/charon/versions?per_page=100&page=1' 200 "$(pf_ghcr_versions_json <<'T'
1 400 v1.2.3
2 40
4 40
T
)"
  ghcr_manifest "$(pf_dg 1)" 200 "$(pf_index_json "$(pf_dg 2)")"
  ghcr_manifest "$(pf_dg 2)" 200 "$(pf_image_json)"
  pf_route DELETE '*' 204
  DRY_RUN=true run_prune
  [ "$status" -eq 0 ]
  [[ "$output" == *"DRY RUN: would delete GHCR version id=4"* ]]
  grep -q "manifests/$(pf_dg 1)$" "$PF_DIR/calls"
  [ "$(pf_deleted)" -eq 0 ]
  grep -q '^TOTAL_CANDIDATES=1$' prune-summary-ghcr.env
}

# ghcr_version ID DAYS NAME [TAGS]: one version object with an explicit digest name.
ghcr_version() {
  jq -n --argjson id "$1" --arg d "$(pf_iso_days_ago "$2")" --arg n "$3" --arg t "${4:-}" \
    '{id:$id,name:$n,created_at:$d,metadata:{container:{tags:($t|split(",")|map(select(length>0)))}}}'
}

# ghcr_versions_page ITEM...: a JSON array from ghcr_version outputs.
ghcr_versions_page() { printf '%s\n' "$@" | jq -s '.'; }

# ghcr_digest_of_body FILE: the sha256 digest of a body as the registry names it.
ghcr_digest_of_body() { echo "sha256:$(sha256sum "$1" | cut -d' ' -f1)"; }

@test "a mid-pagination server error fails the run before any deletion" {
  pf_reset_routes
  pf_route GET 'https://ghcr.io/token*' 200 '{"token":"t"}'
  ghcr_versions_route 1 "$(pf_ghcr_versions_json <<'T'
1 400 v1.2.3
4 40
T
)"
  pf_route GET '*/orgs/o/packages/container/charon/versions?per_page=100&page=2' 500 '{"message":"boom"}'
  pf_route DELETE '*' 204
  GHCR_BACKOFF_BASE=0 run_prune
  [ "$status" -eq 1 ]
  [[ "$output" == *"listing failed"* ]]
  [ "$(pf_deleted)" -eq 0 ]
}

@test "a non-array page (JSON object) fails the run instead of silently dropping pages" {
  pf_reset_routes
  pf_route GET 'https://ghcr.io/token*' 200 '{"token":"t"}'
  ghcr_versions_route 1 "$(pf_ghcr_versions_json <<'T'
1 400 v1.2.3
4 40
T
)"
  ghcr_versions_route 2 '{"total_count":5}'
  pf_route DELETE '*' 204
  run_prune
  [ "$status" -eq 1 ]
  [ "$(pf_deleted)" -eq 0 ]
}

@test "a page whose elements lack id or name fails the run" {
  pf_reset_routes
  pf_route GET 'https://ghcr.io/token*' 200 '{"token":"t"}'
  ghcr_versions_route 1 '[{"id":4,"created_at":"2020-01-01T00:00:00Z"}]'
  pf_route DELETE '*' 204
  run_prune
  [ "$status" -eq 1 ]
  [ "$(pf_deleted)" -eq 0 ]
}

@test "a page 2 failure after a good page 1 deletes nothing, even for orphans on page 1" {
  pf_reset_routes
  pf_route GET 'https://ghcr.io/token*' 200 '{"token":"t"}'
  ghcr_versions_route 1 "$(pf_ghcr_versions_json <<'T'
2 40
4 40
T
)"
  ghcr_versions_route 2 '<html>bad gateway</html>'
  pf_route DELETE '*' 204
  run_prune
  [ "$status" -eq 1 ]
  [ "$(pf_deleted)" -eq 0 ]
}

@test "transient manifest 5xx is retried with backoff, then succeeds" {
  pf_route GET '*/orgs/o/packages/container/charon/versions?per_page=100&page=1' 200 "$(pf_ghcr_versions_json <<'T'
1 400 v1.2.3
2 40
4 40
T
)"
  pf_route GET "*/v2/o/charon/manifests/$(pf_dg 1)" 503x2 '{"errors":[]}'
  ghcr_manifest "$(pf_dg 1)" 200 "$(pf_index_json "$(pf_dg 2)")"
  ghcr_manifest "$(pf_dg 2)" 200 "$(pf_image_json)"
  pf_route DELETE '*' 204
  GHCR_BACKOFF_BASE=0 run_prune
  [ "$status" -eq 0 ]
  [ "$(pf_deleted_id 2)" -eq 0 ]
  [ "$(pf_deleted_id 4)" -eq 1 ]
  [ "$(grep -c "manifests/$(pf_dg 1)$" "$PF_DIR/calls")" -eq 3 ]
}

@test "a manifest that keeps failing with 5xx fails closed after the attempt limit" {
  pf_route GET '*/orgs/o/packages/container/charon/versions?per_page=100&page=1' 200 "$(pf_ghcr_versions_json <<'T'
1 400 v1.2.3
4 40
T
)"
  pf_route GET "*/v2/o/charon/manifests/$(pf_dg 1)" 500 '{"errors":[]}'
  pf_route DELETE '*' 204
  GHCR_MAX_ATTEMPTS=3 GHCR_BACKOFF_BASE=0 run_prune
  [ "$status" -eq 1 ]
  [ "$(grep -c "manifests/$(pf_dg 1)$" "$PF_DIR/calls")" -eq 3 ]
  [ "$(pf_deleted)" -eq 0 ]
}

@test "a 401 on a manifest triggers one token refresh and a retry" {
  pf_reset_routes
  pf_route GET 'https://ghcr.io/token*' 200 '{"token":"t"}'
  pf_route GET '*/orgs/o/packages/container/charon/versions?per_page=100&page=1' 200 "$(pf_ghcr_versions_json <<'T'
1 400 v1.2.3
4 40
T
)"
  pf_route GET '*/orgs/o/packages/container/charon/versions?per_page=100&page=2' 200 '[]'
  pf_route GET "*/v2/o/charon/manifests/$(pf_dg 1)" 401x1 '{"errors":[]}'
  ghcr_manifest "$(pf_dg 1)" 200 "$(pf_image_json)"
  pf_route DELETE '*' 204
  GHCR_BACKOFF_BASE=0 run_prune
  [ "$status" -eq 0 ]
  [ "$(grep -c "^GET https://ghcr.io/token" "$PF_DIR/calls")" -eq 2 ]
  [ "$(pf_deleted_id 4)" -eq 1 ]
}

@test "a hanging request is bounded by a timeout and the run fails closed" {
  pf_route GET '*/orgs/o/packages/container/charon/versions?per_page=100&page=1' 200 "$(pf_ghcr_versions_json <<'T'
1 400 v1.2.3
4 40
T
)"
  ghcr_manifest "$(pf_dg 1)" 000
  pf_route DELETE '*' 204
  GHCR_MAX_ATTEMPTS=2 GHCR_BACKOFF_BASE=0 run_prune
  [ "$status" -eq 1 ]
  [ "$(pf_deleted)" -eq 0 ]
}

@test "the run reports how many GitHub and registry requests it made, including dry runs" {
  pf_route GET '*/orgs/o/packages/container/charon/versions?per_page=100&page=1' 200 "$(pf_ghcr_versions_json <<'T'
1 400 v1.2.3
4 40
T
)"
  pf_route DELETE '*' 204
  DRY_RUN=true run_prune
  [ "$status" -eq 0 ]
  [[ "$output" =~ requests\ issued:\ [0-9]+ ]]
  [ "$(pf_deleted)" -eq 0 ]
}

@test "a root version with a missing name aborts the run with no deletions" {
  pf_route GET '*/orgs/o/packages/container/charon/versions?per_page=100&page=1' 200 "$(ghcr_versions_page \
    "$(ghcr_version 1 400 "$(pf_dg 1)" v1.2.3 | jq 'del(.name)')" \
    "$(ghcr_version 4 40 "$(pf_dg 4)")")"
  pf_route DELETE '*' 204
  run_prune
  [ "$status" -eq 1 ]
  [ "$(pf_deleted)" -eq 0 ]
}

@test "a candidate with a malformed name is kept, not deleted" {
  pf_route GET '*/orgs/o/packages/container/charon/versions?per_page=100&page=1' 200 "$(ghcr_versions_page \
    "$(ghcr_version 1 400 "$(pf_dg 1)" v1.2.3)" \
    "$(ghcr_version 4 40 not-a-digest)" \
    "$(ghcr_version 5 40 "$(pf_dg 5)")")"
  ghcr_manifest "$(pf_dg 1)" 200 "$(pf_image_json)"
  pf_route DELETE '*' 204
  run_prune
  [ "$status" -eq 0 ]
  [ "$(pf_deleted_id 4)" -eq 0 ]
  [ "$(pf_deleted_id 5)" -eq 1 ]
  [[ "$output" == *"keep (unverified digest)"* ]]
}

@test "nested indexes are walked: a child index's children are kept" {
  pf_route GET '*/orgs/o/packages/container/charon/versions?per_page=100&page=1' 200 "$(pf_ghcr_versions_json <<'T'
1 400 v1.2.3
2 40
3 40
9 40
T
)"
  ghcr_manifest "$(pf_dg 1)" 200 "$(pf_index_json "$(pf_dg 2)")"
  ghcr_manifest "$(pf_dg 2)" 200 "$(pf_index_json "$(pf_dg 3)")"
  ghcr_manifest "$(pf_dg 3)" 200 "$(pf_image_json)"
  pf_route DELETE '*' 204
  run_prune
  [ "$status" -eq 0 ]
  [ "$(pf_deleted_id 2)" -eq 0 ]
  [ "$(pf_deleted_id 3)" -eq 0 ]
  [ "$(pf_deleted_id 9)" -eq 1 ]
}

@test "a referrer of a referrer is kept while its chain hangs off a retained subject" {
  pf_route GET '*/orgs/o/packages/container/charon/versions?per_page=100&page=1' 200 "$(pf_ghcr_versions_json <<'T'
1 400 v1.2.3
6 40
7 40
8 40
T
)"
  ghcr_manifest "$(pf_dg 1)" 200 "$(pf_image_json)"
  ghcr_manifest "$(pf_digest_tag "$(pf_dg 1)")" 200 "$(pf_index_json "$(pf_dg 6)")"
  ghcr_manifest "$(pf_dg 6)" 200 "$(pf_image_json)"
  ghcr_manifest "$(pf_digest_tag "$(pf_dg 6)")" 200 "$(pf_index_json "$(pf_dg 7)")"
  ghcr_manifest "$(pf_dg 7)" 200 "$(pf_image_json)"
  pf_route DELETE '*' 204
  run_prune
  [ "$status" -eq 0 ]
  [ "$(pf_deleted_id 6)" -eq 0 ]
  [ "$(pf_deleted_id 7)" -eq 0 ]
  [ "$(pf_deleted_id 8)" -eq 1 ]
}

@test "the referrer index of a retained subject is itself protected from deletion" {
  local index_body index_digest
  index_body=$(pf_index_json "$(pf_dg 6)")
  printf '%s' "$index_body" > "$PF_DIR/fallback-index.json"
  index_digest=$(ghcr_digest_of_body "$PF_DIR/fallback-index.json")
  pf_route GET '*/orgs/o/packages/container/charon/versions?per_page=100&page=1' 200 "$(ghcr_versions_page \
    "$(ghcr_version 1 400 "$(pf_dg 1)" v1.2.3)" \
    "$(ghcr_version 10 40 "$index_digest")" \
    "$(ghcr_version 11 40 "$(pf_dg 11)")")"
  ghcr_manifest "$(pf_dg 1)" 200 "$(pf_image_json)"
  ghcr_manifest "$(pf_digest_tag "$(pf_dg 1)")" 200 "$index_body"
  pf_route DELETE '*' 204
  run_prune
  [ "$status" -eq 0 ]
  [ "$(pf_deleted_id 10)" -eq 0 ]
  [ "$(pf_deleted_id 11)" -eq 1 ]
}

@test "a legacy sha256-<digest>.sig tag with a retained subject is kept; an orphaned one is pruned" {
  pf_route GET '*/orgs/o/packages/container/charon/versions?per_page=100&page=1' 200 "$(pf_ghcr_versions_json <<'T'
1 400 v1.2.3
5 40 sha256-0000000000000000000000000000000000000000000000000000000000000001.sig
8 40 sha256-0000000000000000000000000000000000000000000000000000000000000099.sig
T
)"
  ghcr_manifest "$(pf_dg 1)" 200 "$(pf_image_json)"
  pf_route DELETE '*' 204
  run_prune
  [ "$status" -eq 0 ]
  [ "$(pf_deleted_id 5)" -eq 0 ]
  [ "$(pf_deleted_id 8)" -eq 1 ]
}

# A retained index lists a child the registry no longer has. The child is not in the versions
# listing either (a deleted version is not listed), as with orthrus 0.32.7 in #2150's dry run.
dangling_fixture() {
  pf_route GET '*/orgs/o/packages/container/charon/versions?per_page=100&page=1' 200 "$(pf_ghcr_versions_json <<'T'
1 400 v1.2.3
4 40
T
)"
  ghcr_manifest "$(pf_dg 1)" 200 "$(pf_index_json "$(pf_dg 2)")"
  ghcr_manifest "$(pf_dg 2)" 404 "$(pf_manifest_unknown)"
  pf_route DELETE '*' 204
}

@test "a child 404 MANIFEST_UNKNOWN under a fetched index is a dangling reference: warned, kept, run continues" {
  dangling_fixture
  run_prune
  [ "$status" -eq 0 ]
  [[ "$output" == *"dangling reference"* ]]
  [[ "$output" == *"$(pf_dg 2) is listed by $(pf_dg 1)"* ]]
  [ "$(pf_deleted_id 2)" -eq 0 ]
  [ "$(pf_deleted_id 4)" -eq 1 ]
  [[ "$output" == *"GHCR dangling references: 1"* ]]
}

@test "a dangling child still consults its own sha256 referrer tag" {
  dangling_fixture
  ghcr_manifest "$(pf_digest_tag "$(pf_dg 2)")" 200 "$(pf_index_json "$(pf_dg 6)")"
  ghcr_manifest "$(pf_dg 6)" 200 "$(pf_image_json)"
  pf_route GET '*/orgs/o/packages/container/charon/versions?per_page=100&page=1' 200 "$(pf_ghcr_versions_json <<'T'
1 400 v1.2.3
6 40
4 40
T
)"
  run_prune
  [ "$status" -eq 0 ]
  [ "$(pf_deleted_id 6)" -eq 0 ]
}

@test "a root 404 MANIFEST_UNKNOWN fails closed (only children may dangle)" {
  pf_route GET '*/orgs/o/packages/container/charon/versions?per_page=100&page=1' 200 "$(pf_ghcr_versions_json <<'T'
1 400 v1.2.3
4 40
T
)"
  ghcr_manifest "$(pf_dg 1)" 404 "$(pf_manifest_unknown)"
  pf_route DELETE '*' 204
  run_prune
  [ "$status" -eq 1 ]
  [ "$(pf_deleted)" -eq 0 ]
}

@test "a child 404 with any body other than MANIFEST_UNKNOWN fails closed" {
  pf_route GET '*/orgs/o/packages/container/charon/versions?per_page=100&page=1' 200 "$(pf_ghcr_versions_json <<'T'
1 400 v1.2.3
4 40
T
)"
  ghcr_manifest "$(pf_dg 1)" 200 "$(pf_index_json "$(pf_dg 2)")"
  ghcr_manifest "$(pf_dg 2)" 404 '{"errors":[{"code":"NAME_UNKNOWN","message":"name unknown"}]}'
  pf_route DELETE '*' 204
  run_prune
  [ "$status" -eq 1 ]
  [ "$(pf_deleted)" -eq 0 ]
}

@test "a child 404 with an empty body fails closed" {
  pf_route GET '*/orgs/o/packages/container/charon/versions?per_page=100&page=1' 200 "$(pf_ghcr_versions_json <<'T'
1 400 v1.2.3
4 40
T
)"
  ghcr_manifest "$(pf_dg 1)" 200 "$(pf_index_json "$(pf_dg 2)")"
  ghcr_manifest "$(pf_dg 2)" 404 ''
  pf_route DELETE '*' 204
  run_prune
  [ "$status" -eq 1 ]
  [ "$(pf_deleted)" -eq 0 ]
}

@test "a child that keeps answering 401, 403, 429 or 5xx fails closed without a dangling pass" {
  for code in 403 429 500; do
    pf_reset_routes
    pf_route GET 'https://ghcr.io/token*' 200 '{"token":"registry-token"}'
    pf_route GET '*/orgs/o/packages/container/charon/versions?per_page=100&page=1' 200 "$(pf_ghcr_versions_json <<'T'
1 400 v1.2.3
4 40
T
)"
    pf_route GET '*/orgs/o/packages/container/charon/versions?per_page=100&page=2' 200 '[]'
    ghcr_manifest "$(pf_dg 1)" 200 "$(pf_index_json "$(pf_dg 2)")"
    ghcr_manifest "$(pf_dg 2)" "$code" '{"errors":[]}'
    pf_route DELETE '*' 204
    : > "$PF_DIR/calls"
    GHCR_MAX_ATTEMPTS=2 GHCR_BACKOFF_BASE=0 run_prune
    [ "$status" -eq 1 ] || { echo "code $code did not fail closed"; false; }
    [ "$(pf_deleted)" -eq 0 ]
  done
}

@test "a 401 refresh made deep in the walk persists: later requests use the new token" {
  pf_reset_routes
  pf_route GET 'https://ghcr.io/token*' 200x1 '{"token":"token-one"}'
  pf_route GET 'https://ghcr.io/token*' 200 '{"token":"token-two"}'
  pf_route GET '*/orgs/o/packages/container/charon/versions?per_page=100&page=1' 200 "$(pf_ghcr_versions_json <<'T'
1 400 v1.2.3
2 40
3 40
4 40
T
)"
  pf_route GET '*/orgs/o/packages/container/charon/versions?per_page=100&page=2' 200 '[]'
  ghcr_manifest "$(pf_dg 1)" 200 "$(pf_index_json "$(pf_dg 2)" "$(pf_dg 3)")"
  ghcr_manifest "$(pf_dg 2)" 401x1 '{"errors":[]}'
  ghcr_manifest "$(pf_dg 2)" 200 "$(pf_image_json)"
  ghcr_manifest "$(pf_dg 3)" 200 "$(pf_image_json)"
  pf_route DELETE '*' 204
  GHCR_BACKOFF_BASE=0 run_prune
  [ "$status" -eq 0 ]
  grep -q "/manifests/$(pf_dg 3) token-two$" "$PF_DIR/auth"
  ! grep -q "/manifests/$(pf_dg 3) token-one$" "$PF_DIR/auth"
  [ "$(pf_deleted_id 4)" -eq 1 ]
}

@test "the walk prints progress and the candidate and keep lines carry the version digest" {
  pf_route GET '*/orgs/o/packages/container/charon/versions?per_page=100&page=1' 200 "$(pf_ghcr_versions_json <<'T'
1 400 v1.2.3
2 40
4 40
T
)"
  ghcr_manifest "$(pf_dg 1)" 200 "$(pf_index_json "$(pf_dg 2)")"
  ghcr_manifest "$(pf_dg 2)" 200 "$(pf_image_json)"
  pf_route DELETE '*' 204
  DRY_RUN=true run_prune
  [ "$status" -eq 0 ]
  [[ "$output" == *"GHCR walk done: 2 digests protected"* ]]
  [[ "$output" == *"candidate (untagged): id=4 digest=$(pf_dg 4)"* ]]
  [[ "$output" == *"keep (protected): id=1 digest=$(pf_dg 1)"* ]]
}

@test "a child that is in the versions listing but answers MANIFEST_UNKNOWN fails closed" {
  pf_route GET '*/orgs/o/packages/container/charon/versions?per_page=100&page=1' 200 "$(pf_ghcr_versions_json <<'T'
1 400 v1.2.3
2 40
4 40
T
)"
  ghcr_manifest "$(pf_dg 1)" 200 "$(pf_index_json "$(pf_dg 2)")"
  ghcr_manifest "$(pf_dg 2)" 404 "$(pf_manifest_unknown)"
  pf_route DELETE '*' 204
  run_prune
  [ "$status" -eq 1 ]
  [[ "$output" == *"is in the versions listing but answers MANIFEST_UNKNOWN"* ]]
  [ "$(pf_deleted)" -eq 0 ]
}

# pins_route LINE...: PIN_COLLECTOR prints these "digest<TAB>tag<TAB>ref" lines.
pins_route() {
  printf '%s\n' "$@" > "$PF_DIR/pins.tsv"
  printf '#!/usr/bin/env bash\ncat %q\n' "$PF_DIR/pins.tsv" > "$PF_DIR/collector.sh"
  export PIN_COLLECTOR="$PF_DIR/collector.sh"
}

# pins_fail: PIN_COLLECTOR fails the way the collector does when history is incomplete.
pins_fail() {
  printf '#!/usr/bin/env bash\necho "[collect-toolchain-pins] ERROR: shallow" >&2\nexit 2\n' > "$PF_DIR/collector.sh"
  export PIN_COLLECTOR="$PF_DIR/collector.sh"
}

# pin_line DIGEST TAG REF: one collector output line.
pin_line() { printf 'sha256:%s\t%s\t%s' "$1" "$2" "$3"; }
toolchain_tag() { printf 'caddy-crowdsec-%016x' "$1"; }

@test "a digest pinned by a ref is kept even when old and untagged" {
  pf_route GET '*/orgs/o/packages/container/charon/versions?per_page=100&page=1' 200 "$(pf_ghcr_versions_json <<'T'
1 40 caddy-crowdsec-0000000000000001
2 400
4 40
T
)"
  pins_route "$(pin_line "$(printf '%064x' 2)" "$(toolchain_tag 1)" refs/remotes/origin/main)"
  ghcr_manifest "$(pf_dg 2)" 200 "$(pf_image_json)"
  pf_route DELETE '*' 204
  run_prune
  [ "$status" -eq 0 ]
  [ "$(pf_deleted_id 2)" -eq 0 ]
  [ "$(pf_deleted_id 4)" -eq 1 ]
  [[ "$output" == *"keep (referenced)"* ]]
}

@test "a version carrying a pinned caddy-crowdsec key tag is kept, even when its digest is not pinned" {
  pf_route GET '*/orgs/o/packages/container/charon/versions?per_page=100&page=1' 200 "$(pf_ghcr_versions_json <<T
1 400 v1.2.3
3 40 $(toolchain_tag 7)
4 40
T
)"
  pins_route "$(pin_line "$(printf '%064x' 1)" "$(toolchain_tag 7)" refs/remotes/origin/development)"
  ghcr_manifest "$(pf_dg 1)" 200 "$(pf_image_json)"
  pf_route DELETE '*' 204
  run_prune
  [ "$status" -eq 0 ]
  [ "$(pf_deleted_id 3)" -eq 0 ]
  [ "$(pf_deleted_id 4)" -eq 1 ]
  [[ "$output" == *"keep (pinned tag)"* ]]
}

@test "children of a pinned index are protected through the walk" {
  pf_route GET '*/orgs/o/packages/container/charon/versions?per_page=100&page=1' 200 "$(pf_ghcr_versions_json <<'T'
1 40
2 40
4 40
T
)"
  pins_route "$(pin_line "$(printf '%064x' 1)" "$(toolchain_tag 1)" refs/tags/v0.40.0)"
  ghcr_manifest "$(pf_dg 1)" 200 "$(pf_index_json "$(pf_dg 2)")"
  ghcr_manifest "$(pf_dg 2)" 200 "$(pf_image_json)"
  pf_route DELETE '*' 204
  run_prune
  [ "$status" -eq 0 ]
  [ "$(pf_deleted_id 1)" -eq 0 ]
  [ "$(pf_deleted_id 2)" -eq 0 ]
  [ "$(pf_deleted_id 4)" -eq 1 ]
}

@test "a pinned digest that is not in the registry warns, names its refs, and does not block the run" {
  pf_route GET '*/orgs/o/packages/container/charon/versions?per_page=100&page=1' 200 "$(pf_ghcr_versions_json <<'T'
1 400 v1.2.3
4 40
T
)"
  pins_route "$(pin_line "$(printf '%064x' 9)" "$(toolchain_tag 9)" refs/remotes/origin/nightly)" \
    "$(pin_line "$(printf '%064x' 1)" "$(toolchain_tag 1)" refs/remotes/origin/main)"
  ghcr_manifest "$(pf_dg 1)" 200 "$(pf_image_json)"
  pf_route DELETE '*' 204
  run_prune
  [ "$status" -eq 0 ]
  [[ "$output" == *"pinned toolchain digest sha256:$(printf '%064x' 9) (pinned by refs/remotes/origin/nightly) is not in the GHCR versions listing"* ]]
  [[ "$output" == *"::warning::"*"is not in the GHCR versions listing"* ]]
  [ "$(pf_deleted_id 4)" -eq 1 ]
  [[ "$output" == *"GHCR toolchain pins missing from registry: 1"* ]]
}

@test "a failed pin collection deletes nothing and exits 1" {
  pf_route GET '*/orgs/o/packages/container/charon/versions?per_page=100&page=1' 200 "$(pf_ghcr_versions_json <<'T'
1 400 v1.2.3
4 40
T
)"
  pins_fail
  ghcr_manifest "$(pf_dg 1)" 200 "$(pf_image_json)"
  pf_route DELETE '*' 204
  run_prune
  [ "$status" -eq 1 ]
  [[ "$output" == *"toolchain pin collection failed"* ]]
  [ "$(pf_deleted)" -eq 0 ]
}

@test "a dry run with pins issues no DELETE and reports the protected digests" {
  pf_route GET '*/orgs/o/packages/container/charon/versions?per_page=100&page=1' 200 "$(pf_ghcr_versions_json <<'T'
1 400 v1.2.3
2 40
4 40
T
)"
  pins_route "$(pin_line "$(printf '%064x' 2)" "$(toolchain_tag 2)" refs/remotes/origin/main)"
  ghcr_manifest "$(pf_dg 1)" 200 "$(pf_image_json)"
  ghcr_manifest "$(pf_dg 2)" 200 "$(pf_image_json)"
  pf_route DELETE '*' 204
  DRY_RUN=true run_prune
  [ "$status" -eq 0 ]
  [ "$(pf_deleted)" -eq 0 ]
  [[ "$output" == *"toolchain pins: 1 distinct digests"* ]]
  [[ "$output" == *"DRY RUN: would delete GHCR version id=4"* ]]
}

@test "without a pin collector (charon, orthrus) a caddy-crowdsec tag is not special" {
  unset PIN_COLLECTOR
  pf_route GET '*/orgs/o/packages/container/charon/versions?per_page=100&page=1' 200 "$(pf_ghcr_versions_json <<T
1 400 v1.2.3
3 40 $(toolchain_tag 7)
T
)"
  ghcr_manifest "$(pf_dg 1)" 200 "$(pf_image_json)"
  pf_route DELETE '*' 204
  KEEP_LAST_N=0 run_prune
  [ "$status" -eq 0 ]
  [ "$(pf_deleted_id 3)" -eq 1 ]
}

@test "toolchain date tags fall in the aged class under the toolchain build regex" {
  export BUILD_TAG_REGEX='["^build-","^sha256-"]'
  pf_route GET '*/orgs/o/packages/container/charon/versions?per_page=100&page=1' 200 "$(pf_ghcr_versions_json <<'T'
1 400 v1.2.3
2 10 20261203
3 40 20261001
T
)"
  ghcr_manifest "$(pf_dg 1)" 200 "$(pf_image_json)"
  pf_route DELETE '*' 204
  KEEP_LAST_N=0 run_prune
  [ "$status" -eq 0 ]
  [ "$(pf_deleted_id 2)" -eq 0 ]
  [ "$(pf_deleted_id 3)" -eq 1 ]
}

@test "with the default build regex a bare 8-digit date tag is build class and expires after 7 days" {
  pf_route GET '*/orgs/o/packages/container/charon/versions?per_page=100&page=1' 200 "$(pf_ghcr_versions_json <<'T'
1 400 v1.2.3
2 10 20261203
T
)"
  ghcr_manifest "$(pf_dg 1)" 200 "$(pf_image_json)"
  pf_route DELETE '*' 204
  KEEP_LAST_N=0 run_prune
  [ "$status" -eq 0 ]
  [ "$(pf_deleted_id 2)" -eq 1 ]
}

@test "OWNER defaults to styxworks when neither OWNER nor GITHUB_REPOSITORY_OWNER is set" {
  unset OWNER GITHUB_REPOSITORY_OWNER
  run_prune
  [[ "$output" == *"starting with OWNER=styxworks"* ]]
}
