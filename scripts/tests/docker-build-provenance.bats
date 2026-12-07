#!/usr/bin/env bats
#
# .github/workflows/docker-build.yml regression guards for signed build provenance
# (release images, GHCR copy only). actionlint cannot check these wiring rules.

setup() {
  PROJECT_ROOT="$(cd "$BATS_TEST_DIRNAME/../.." && pwd)"
  WORKFLOW="$PROJECT_ROOT/.github/workflows/docker-build.yml"
  JOB_BODY="$BATS_TEST_TMPDIR/merge-and-publish.yml"
  # Only the merge-and-publish job: step names such as "Attest SBOM" must resolve there.
  awk '
    /^  [a-z-]+:$/ { injob = ($0 == "  merge-and-publish:") }
    injob { print }
  ' "$WORKFLOW" > "$JOB_BODY"
}

# step_block <exact step name>: prints one step from the job, from its "- name:" line up to the next step.
step_block() {
  awk -v name="      - name: $1" '
    /^      - name: / { inblock = ($0 == name) }
    inblock { print }
  ' "$JOB_BODY"
}

ATTEST_SHA='actions/attest@1e69f48acb82d1966a394da916b4c1698aa569d6 # v4.2.2'

@test "build provenance is attested with actions/attest, the pinned SHA, and no sbom-path" {
  local block
  block="$(step_block "Attest build provenance")"
  [ -n "$block" ]
  grep -qF "id: attest-provenance" <<< "$block"
  grep -qF "continue-on-error: true" <<< "$block"
  grep -qF "uses: $ATTEST_SHA" <<< "$block"
  grep -qF 'subject-digest: ${{ steps.merge.outputs.digest }}' <<< "$block"
  grep -qF "push-to-registry: true" <<< "$block"
  ! grep -qF "sbom-path" <<< "$block"
}

@test "build provenance attest has the same if guard as the SBOM attest" {
  local provenance_if sbom_if
  provenance_if="$(step_block "Attest build provenance" | grep -F "if:")"
  sbom_if="$(step_block "Attest SBOM" | grep -F "if:")"
  [ -n "$provenance_if" ]
  [ "$provenance_if" = "$sbom_if" ]
}

@test "a retry twin attests build provenance only after the first attempt fails" {
  local block
  block="$(step_block "Attest build provenance (retry)")"
  [ -n "$block" ]
  grep -qF "if: steps.attest-provenance.outcome == 'failure'" <<< "$block"
  grep -qF "uses: $ATTEST_SHA" <<< "$block"
  grep -qF 'subject-digest: ${{ steps.merge.outputs.digest }}' <<< "$block"
  ! grep -qF "sbom-path" <<< "$block"
}

@test "GHCR build provenance is verified with the slsaprovenance1 type inside the shared deadline" {
  local block
  block="$(step_block "Verify build provenance (GHCR)")"
  [ -n "$block" ]
  grep -qF 'COSIGN_CI_PROPAGATION_DEADLINE: ${{ steps.propagation.outputs.deadline }}' <<< "$block"
  grep -qF 'scripts/ci/cosign-ci.sh verify-attestation --image "$IMAGE_REF"' <<< "$block"
  grep -qF -- '--identity "$SIGNER_IDENTITY"' <<< "$block"
  grep -qF -- '--type slsaprovenance1 --predicate-type https://slsa.dev/provenance/v1' <<< "$block"
}

@test "build provenance is not claimed for Docker Hub" {
  [ -z "$(step_block "Attest build provenance (Docker Hub)")" ]
  [ -z "$(step_block "Verify build provenance (Docker Hub)")" ]
}

@test "the job grants id-token and attestations write permissions for provenance" {
  grep -qE '^      id-token: write' "$JOB_BODY"
  grep -qE '^      attestations: write' "$JOB_BODY"
}
