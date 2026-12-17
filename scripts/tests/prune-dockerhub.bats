#!/usr/bin/env bats
#
# scripts/prune-dockerhub.sh — verified deletes and retention classes, driven by
# a stub curl (see helpers/prune_fixture.bash). No network or credentials.

load helpers/prune_fixture

setup() {
  pf_setup
  export DOCKERHUB_USERNAME=u DOCKERHUB_TOKEN=secret-token OWNER=u IMAGE_NAME=charon
  export KEEP_DAYS=30 BUILD_KEEP_DAYS=7 KEEP_LAST_N=2 DRY_RUN=false
  export PROTECTED_REGEX='["^v?[0-9]+\\.[0-9]+\\.[0-9]+$","^latest$","^main$","^develop$"]'
  pf_route POST '*/users/login/' 200 '{"token":"jwt"}'
}
teardown() { pf_teardown; }

run_prune() { run bash "$PF_ROOT/scripts/prune-dockerhub.sh"; }


@test "204 deletes are counted as deleted and exit 0" {
  pf_route GET '*/tags?page_size=100&page=1' 200 "$(pf_dockerhub_tags_json <<< 'build-abc1234-amd64 10')"
  pf_route DELETE '*/tags/build-abc1234-amd64/' 204
  run_prune
  [ "$status" -eq 0 ]
  grep -q '^TOTAL_DELETED=1$' prune-summary-dockerhub.env
  grep -q '^TOTAL_FAILED=0$' prune-summary-dockerhub.env
}

@test "403 is not counted as deleted, is logged, and exits non-zero" {
  pf_route GET '*/tags?page_size=100&page=1' 200 "$(pf_dockerhub_tags_json <<< 'build-abc1234-amd64 10')"
  pf_route DELETE '*/tags/*' 403 '{"detail":"access forbidden"}'
  run_prune
  [ "$status" -eq 1 ]
  [[ "$output" == *"delete FAILED http=403"* ]]
  [[ "$output" == *"access forbidden"* ]]
  [[ "$output" != *"secret-token"* ]]
  grep -q '^TOTAL_DELETED=0$' prune-summary-dockerhub.env
  grep -q '^TOTAL_FAILED=1$' prune-summary-dockerhub.env
}

@test "an expired token (401) triggers one re-login and the delete is retried" {
  pf_route GET '*/tags?page_size=100&page=1' 200 "$(pf_dockerhub_tags_json <<< 'build-abc1234-amd64 10')"
  pf_route DELETE '*/tags/build-abc1234-amd64/' 401x1 '{"message":"unauthorized"}'
  pf_route DELETE '*/tags/build-abc1234-amd64/' 204
  run_prune
  [ "$status" -eq 0 ]
  [[ "$output" == *"re-authenticating"* ]]
  [ "$(grep -c '^POST .*/users/login/' "$PF_DIR/calls")" -eq 2 ]
  [ "$(pf_deleted)" -eq 2 ]
  grep -q '^TOTAL_DELETED=1$' prune-summary-dockerhub.env
  grep -q '^TOTAL_FAILED=0$' prune-summary-dockerhub.env
}

@test "a 401 that persists after re-login is retried once, then counted as failed" {
  pf_route GET '*/tags?page_size=100&page=1' 200 "$(pf_dockerhub_tags_json <<< 'build-abc1234-amd64 10')"
  pf_route DELETE '*/tags/*' 401 '{"message":"unauthorized"}'
  run_prune
  [ "$status" -eq 1 ]
  [[ "$output" == *"delete FAILED http=401"* ]]
  [ "$(pf_deleted)" -eq 2 ]
  grep -q '^TOTAL_FAILED=1$' prune-summary-dockerhub.env
}

@test "404 on delete is treated as already gone" {
  pf_route GET '*/tags?page_size=100&page=1' 200 "$(pf_dockerhub_tags_json <<< 'build-abc1234-amd64 10')"
  pf_route DELETE '*/tags/*' 404 '{"message":"not found"}'
  run_prune
  [ "$status" -eq 0 ]
  grep -q '^TOTAL_DELETED=1$' prune-summary-dockerhub.env
  grep -q '^TOTAL_FAILED=0$' prune-summary-dockerhub.env
}

@test "build tags expire after 7 days; nightly and pr tags keep the 30 day rule" {
  pf_route GET '*/tags?page_size=100&page=1' 200 "$(pf_dockerhub_tags_json <<'T'
build-aaa1111-amd64 8
build-bbb2222-amd64 3
sha256-abcdef.sbom 9
development-1234567 8
main-7654321 6
abcdef1 10
nightly-2026-01-01 10
nightly-2026-01-02 40
pr-5 35
T
)"
  pf_route DELETE '*' 204
  KEEP_LAST_N=0 run_prune
  [ "$status" -eq 0 ]
  for t in build-aaa1111-amd64 sha256-abcdef.sbom development-1234567 abcdef1 nightly-2026-01-02 pr-5; do
    [ "$(pf_deleted_tag "$t")" -eq 1 ]
  done
  for t in build-bbb2222-amd64 main-7654321 nightly-2026-01-01; do
    [ "$(pf_deleted_tag "$t")" -eq 0 ]
  done
}

@test "protected tags are never deleted, however old" {
  pf_route GET '*/tags?page_size=100&page=1' 200 "$(pf_dockerhub_tags_json <<'T'
v1.2.3 400
1.2.3 400
latest 400
main 400
develop 400
T
)"
  pf_route DELETE '*' 204
  KEEP_LAST_N=0 run_prune
  [ "$status" -eq 0 ]
  [ "$(pf_deleted)" -eq 0 ]
}

@test "last-N shield protects only non-build tags" {
  pf_route GET '*/tags?page_size=100&page=1' 200 "$(pf_dockerhub_tags_json <<'T'
build-aaa1111-amd64 40
build-bbb2222-amd64 41
pr-1 50
pr-2 51
pr-3 52
T
)"
  pf_route DELETE '*' 204
  KEEP_LAST_N=2 run_prune
  [ "$status" -eq 0 ]
  # Both old build tags go despite being the "newest" overall; the 2 newest pr tags are shielded.
  [ "$(pf_deleted_tag build-aaa1111-amd64)" -eq 1 ]
  [ "$(pf_deleted_tag build-bbb2222-amd64)" -eq 1 ]
  [ "$(pf_deleted_tag pr-3)" -eq 1 ]
  [ "$(pf_deleted_tag pr-1)" -eq 0 ]
  [ "$(pf_deleted_tag pr-2)" -eq 0 ]
}

@test "dry run lists candidates but issues no DELETE" {
  pf_route GET '*/tags?page_size=100&page=1' 200 "$(pf_dockerhub_tags_json <<< 'build-abc1234-amd64 10')"
  pf_route DELETE '*' 204
  DRY_RUN=true run_prune
  [ "$status" -eq 0 ]
  [[ "$output" == *"DRY RUN: would delete"* ]]
  [ "$(pf_deleted)" -eq 0 ]
  grep -q '^TOTAL_CANDIDATES=1$' prune-summary-dockerhub.env
  grep -q '^TOTAL_DELETED=0$' prune-summary-dockerhub.env
}

@test "login failure exits non-zero" {
  : > "$PF_DIR/routes"
  pf_route POST '*/users/login/' 401 '{"detail":"bad credentials"}'
  run_prune
  [ "$status" -eq 1 ]
  grep -q '^TOTAL_FAILED=1$' prune-summary-dockerhub.env
}

@test "malformed BUILD_TAG_REGEX is rejected" {
  BUILD_TAG_REGEX='not-json' run_prune
  [ "$status" -eq 1 ]
}

# Docker Hub digests for the attached-tag tests. hex64 N is a digest whose tag name is sha256-<hex>.
hub_attached_tag() { pf_digest_tag "$(pf_dg "$1")"; }

@test "attached sha256 tags follow their subject; orphans past BUILD_KEEP_DAYS are pruned" {
  pf_route GET '*/tags?page_size=100&page=1' 200 "$(pf_dockerhub_digest_tags_json <<T
v1.2.3 40 $(pf_dg 1)
$(hub_attached_tag 1) 40 $(pf_dg 2)
$(hub_attached_tag 99) 40 $(pf_dg 99)
$(hub_attached_tag 98) 3 $(pf_dg 98)
T
)"
  pf_route DELETE '*' 204
  run_prune
  [ "$status" -eq 0 ]
  [ "$(pf_deleted_tag "$(hub_attached_tag 99)")" -eq 1 ]
  [ "$(pf_deleted_tag "$(hub_attached_tag 1)")" -eq 0 ]
  [ "$(pf_deleted_tag "$(hub_attached_tag 98)")" -eq 0 ]
}

@test "a listing without digests fails closed for attached tags" {
  pf_route GET '*/tags?page_size=100&page=1' 200 "$(pf_dockerhub_digest_tags_json <<T
v1.2.3 40 -
$(hub_attached_tag 99) 40 -
T
)"
  pf_route DELETE '*' 204
  run_prune
  [ "$status" -eq 1 ]
  [[ "$output" == *"skipping attached tags"* ]]
  [ "$(pf_deleted_tag "$(hub_attached_tag 99)")" -eq 0 ]
}

@test "an incomplete tag listing fails closed for attached tags" {
  : > "$PF_DIR/routes"
  pf_route POST '*/users/login/' 200 '{"token":"jwt"}'
  pf_route GET '*/tags?page_size=100&page=1' 200 "$(pf_dockerhub_digest_tags_json more <<T
v1.2.3 40 $(pf_dg 1)
$(hub_attached_tag 99) 40 $(pf_dg 99)
T
)"
  pf_route GET '*/tags?page_size=100&page=2' 500 'upstream error'
  pf_route DELETE '*' 204
  run_prune
  [ "$status" -eq 1 ]
  [[ "$output" == *"skipping attached tags"* ]]
  [ "$(pf_deleted_tag "$(hub_attached_tag 99)")" -eq 0 ]
}

@test "pagination follows next and stops on the last page without requesting past it" {
  pf_route GET '*/tags?page_size=100&page=1' 200 "$(pf_dockerhub_digest_tags_json more 3 <<T
v1.2.3 40 $(pf_dg 1)
$(hub_attached_tag 99) 40 $(pf_dg 99)
T
)"
  pf_route GET '*/tags?page_size=100&page=2' 200 "$(pf_dockerhub_digest_tags_json <<T
build-abc1234-amd64 10 $(pf_dg 2)
T
)"
  pf_route DELETE '*' 204
  run_prune
  [ "$status" -eq 0 ]
  [ "$(grep -c 'page=3' "$PF_DIR/calls")" -eq 0 ]
  [ "$(pf_deleted_tag "$(hub_attached_tag 99)")" -eq 1 ]
  [[ "$output" != *"listing failed"* ]]
}

@test "a non-results error body on a middle page fails the listing even when next is absent" {
  pf_route GET '*/tags?page_size=100&page=1' 200 "$(pf_dockerhub_digest_tags_json more <<T
v1.2.3 40 $(pf_dg 1)
T
)"
  pf_route GET '*/tags?page_size=100&page=2' 403 '{"message":"pagination offset too large for anonymous requests"}'
  pf_route DELETE '*' 204
  run_prune
  [ "$status" -eq 1 ]
  [[ "$output" == *"listing failed on page 2"* ]]
}

@test "the failure summary names listing and delete problems accurately" {
  pf_route GET '*/tags?page_size=100&page=1' 200 "$(pf_dockerhub_tags_json <<< 'build-abc1234-amd64 10')"
  pf_route DELETE '*/tags/build-abc1234-amd64/' 403 '{"detail":"no"}'
  run_prune
  [ "$status" -eq 1 ]
  [[ "$output" == *"DOCKERHUB_TOKEN lacks Delete permission"* ]]
  [[ "$output" == *"tag listing"* ]]
}

@test "a listing that collects fewer tags than the first page's count is incomplete" {
  : > "$PF_DIR/routes"
  pf_route POST '*/users/login/' 200 '{"token":"jwt"}'
  pf_route GET '*/tags?page_size=100&page=1' 200 "$(pf_dockerhub_digest_tags_json more 5 <<T
v1.2.3 40 $(pf_dg 1)
$(hub_attached_tag 99) 40 $(pf_dg 99)
T
)"
  pf_route GET '*/tags?page_size=100&page=2' 200 "$(pf_dockerhub_digest_tags_json <<T
build-abc1234-amd64 10 $(pf_dg 2)
T
)"
  pf_route DELETE '*' 204
  run_prune
  [ "$status" -eq 1 ]
  [[ "$output" == *"returned 3 of 5 tags"* ]]
  [ "$(pf_deleted_tag "$(hub_attached_tag 99)")" -eq 0 ]
}

@test "refuses to prune when DOCKERHUB_USERNAME does not match OWNER, before any network call" {
  export OWNER=styxworks DOCKERHUB_USERNAME=wikid82
  run_prune
  [ "$status" -eq 2 ]
  [[ "$output" == *"refusing to prune another namespace"* ]]
  [ ! -s "$PF_DIR/calls" ]
}

@test "matches DOCKERHUB_USERNAME to OWNER regardless of case" {
  export OWNER=StyxWorks DOCKERHUB_USERNAME=styxworks
  run_prune
  [[ "$output" != *"refusing to prune another namespace"* ]]
  [[ "$output" == *"starting with OWNER=StyxWorks"* ]]
}

@test "OWNER defaults to styxworks when neither OWNER nor GITHUB_REPOSITORY_OWNER is set" {
  unset OWNER GITHUB_REPOSITORY_OWNER
  export DOCKERHUB_USERNAME=styxworks
  run_prune
  [[ "$output" == *"starting with OWNER=styxworks"* ]]
}
