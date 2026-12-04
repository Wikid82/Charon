#!/usr/bin/env bats
#
# Regression guards for .github/workflows/supply-chain-verify.yml. Docker rejects
# upper-case repository names, and github.repository_owner is "Wikid82", so image
# references must come from the lower-case IMAGE_NAME. Set WORKFLOW to test another copy.

setup() {
  REPO_ROOT="$(cd "$BATS_TEST_DIRNAME/../.." && pwd)"
  WORKFLOW="${WORKFLOW:-$REPO_ROOT/.github/workflows/supply-chain-verify.yml}"
}

@test "image references never come from github.repository_owner" {
  run grep -n 'repository_owner' "$WORKFLOW"
  [ "$status" -eq 1 ]
}

@test "the workflow image name is the lower-case repository, as docker-build publishes it" {
  run grep -n '^  IMAGE_NAME: wikid82/charon$' "$WORKFLOW"
  [ "$status" -eq 0 ]
}

@test "no image reference in the workflow contains an upper-case repository name" {
  run grep -nE '(ghcr\.io|docker\.io)/[a-zA-Z0-9._-]*[A-Z]' "$WORKFLOW"
  [ "$status" -eq 1 ]
}
