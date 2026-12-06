#!/usr/bin/env bats
#
# .github/workflows/nightly-build.yml regression guards for the validation dispatch job.
# supply-chain-verify resolves the `nightly` tag, so it must only be dispatched after the
# image build has pushed the new image (otherwise it verifies the previous one).

setup() {
  PROJECT_ROOT="$(cd "$BATS_TEST_DIRNAME/../.." && pwd)"
  WORKFLOW="$PROJECT_ROOT/.github/workflows/nightly-build.yml"
  JOB_BODY="$BATS_TEST_TMPDIR/trigger-nightly-validation.yml"
  awk '
    /^  [a-z-]+:$/ { injob = ($0 == "  trigger-nightly-validation:") }
    injob { print }
  ' "$WORKFLOW" > "$JOB_BODY"
}

@test "validation dispatch waits for the nightly image build" {
  grep -qE '^    needs: \[.*build-and-push-nightly.*\]' "$JOB_BODY"
}

@test "validation dispatch still runs when the image build fails" {
  grep -qE '^    if: always\(\) &&' "$JOB_BODY"
}

@test "supply-chain-verify is dispatched only after a successful image build" {
  grep -q "IMAGE_BUILD_RESULT: \${{ needs.build-and-push-nightly.result }}" "$JOB_BODY"
  # Not in the unconditional list; added only inside the success branch.
  run awk '/const workflows = \[/,/\];/' "$JOB_BODY"
  [[ "$output" != *supply-chain-verify.yml* ]]
  grep -q "IMAGE_BUILD_RESULT === 'success'" "$JOB_BODY"
}
