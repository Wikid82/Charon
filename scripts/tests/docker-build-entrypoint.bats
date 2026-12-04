#!/usr/bin/env bats
#
# Guards for the CVE-2025-68156 floor check in docker-build.yml and for the image entrypoint.
#
# The published image's entrypoint boots the whole application, so `docker run <image>`
# without `--entrypoint` can hang a CI job. The floor check therefore inspects binaries with
# `docker create` and `docker cp` and never runs the image. Every `docker run` that stays in
# this workflow must name its binary with `--entrypoint`.
#
# WORKFLOW can be overridden to test a different copy of the file (e.g. the version at HEAD).

setup() {
  REPO_ROOT="$(cd "$BATS_TEST_DIRNAME/../.." && pwd)"
  WORKFLOW="${WORKFLOW:-$REPO_ROOT/.github/workflows/docker-build.yml}"
}

# step_block <name>: the YAML lines of one step, from its `- name:` line to the next step or job.
step_block() {
  awk -v name="      - name: $1" '
    index($0, name) == 1 && length($0) == length(name) { inside = 1; print; next }
    inside && (/^      - name: / || /^  [a-zA-Z0-9_-]+:$/) { exit }
    inside { print }
  ' "$WORKFLOW"
}

# step_line <name>: the line number of a step's `- name:` line, empty if absent.
step_line() {
  grep -nFx -- "      - name: $1" "$WORKFLOW" | cut -d: -f1
}

@test "the floor check is one blocking step that runs the script on the merged digest" {
  [ "$(grep -c '^      - name: Verify expr-lang/expr patch floor' "$WORKFLOW")" -eq 1 ]
  block="$(step_block 'Verify expr-lang/expr patch floor in image binaries (CVE-2025-68156)')"
  [[ "$block" == *'scripts/ci/verify-expr-lang-floor.sh --image "$IMAGE_REF"'* ]]
  [[ "$block" == *'IMAGE_REF: ${{ env.GHCR_REGISTRY }}/${{ env.IMAGE_NAME }}@${{ steps.merge.outputs.digest }}'* ]]
}

@test "the floor check has no continue-on-error and no if that could skip it" {
  block="$(step_block 'Verify expr-lang/expr patch floor in image binaries (CVE-2025-68156)')"
  [[ "$block" != *"continue-on-error"* ]]
  [[ "$block" != *"        if: "* ]]
}

@test "the floor check runs before image signing" {
  floor="$(step_line "Verify expr-lang/expr patch floor in image binaries (CVE-2025-68156)")"
  sign="$(step_line 'Sign GHCR Image')"
  [ -n "$floor" ] && [ -n "$sign" ]
  [ "$floor" -lt "$sign" ]
}

@test "the superseded Caddy and CrowdSec verify steps are gone" {
  ! grep -q '^      - name: Verify Caddy Security Patches' "$WORKFLOW"
  ! grep -q '^      - name: Verify CrowdSec Security Patches' "$WORKFLOW"
}

@test "every docker run in docker-build.yml names its binary with --entrypoint" {
  # Any docker run that lacks --entrypoint would execute the image's full entrypoint.
  offenders="$(grep -n 'docker run ' "$WORKFLOW" | grep -v -- '--entrypoint ' || true)"
  [ -z "$offenders" ] || { echo "docker run without --entrypoint:"; echo "$offenders"; return 1; }
}

@test "docker run calls that execute the image are wrapped in a timeout" {
  offenders="$(grep -n 'docker run ' "$WORKFLOW" | grep -v 'timeout ' || true)"
  [ -z "$offenders" ] || { echo "docker run without timeout:"; echo "$offenders"; return 1; }
}
