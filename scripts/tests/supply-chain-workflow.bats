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
  run grep -n '^  IMAGE_NAME: styxworks/charon$' "$WORKFLOW"
  [ "$status" -eq 0 ]
}

@test "no image reference in the workflow contains an upper-case repository name" {
  run grep -nE '(ghcr\.io|docker\.io)/[a-zA-Z0-9._-]*[A-Z]' "$WORKFLOW"
  [ "$status" -eq 1 ]
}

@test "the anchore scan writes its report to the pinned VULN_REPORT path" {
  run grep -n 'output-file: \${{ env.VULN_REPORT }}' "$WORKFLOW"
  [ "$status" -eq 0 ]
}

@test "no step reads the action's default results.json or results.sarif names" {
  run grep -nE 'results\.(json|sarif)' "$WORKFLOW"
  [ "$status" -eq 1 ]
}

@test "vulnerability counts come from the script and never default to zero" {
  run grep -nE 'vuln-report\.sh summarize' "$WORKFLOW"
  [ "$status" -eq 0 ]
  run grep -nE '\|\| echo "?0"?' "$WORKFLOW"
  [ "$status" -eq 1 ]
}

@test "signature verification runs whenever the image exists, even if the SBOM job failed" {
  run grep -n "if: \${{ !cancelled() && needs.verify-sbom.outputs.image_exists == 'true'" "$WORKFLOW"
  [ "$status" -eq 0 ]
}

@test "the PR comment reports a failed scan instead of counts" {
  run grep -n 'SCAN_OUTCOME' "$WORKFLOW"
  [ "$status" -eq 0 ]
  [ "${#lines[@]}" -ge 3 ]
}
