#!/usr/bin/env bats
#
# scripts/ci/cosign-ci.sh: argument guards, exact cosign argv, retry policy and
# post-sign checks, driven by a stub cosign (see helpers/cosign_fixture.bash).

load helpers/cosign_fixture

setup() {
  cs_setup
  REPO_ROOT="$(cd "$BATS_TEST_DIRNAME/../.." && pwd)"
  DIGEST_REF="ghcr.io/wikid82/charon@sha256:$(printf 'a%.0s' {1..64})"
  IMAGE="ghcr.io/wikid82/charon:latest"
  ISSUER="https://token.actions.githubusercontent.com"
  IDENT="https://github.com/Wikid82/Charon/.github/workflows/docker-build.yml@refs/heads/main"
  PREDICATE="$BATS_TEST_TMPDIR/sbom.cyclonedx.json"
  BLOB="$BATS_TEST_TMPDIR/charon-1.2.3-sbom.cyclonedx.json"
  BUNDLE="$BATS_TEST_TMPDIR/charon-1.2.3-sbom.cyclonedx.json.sigstore.json"
  printf '{"bomFormat":"CycloneDX"}\n' > "$PREDICATE"
  printf 'sbom' > "$BLOB"
}

run_ci() {
  run bash "$REPO_ROOT/scripts/ci/cosign-ci.sh" "$@"
}

@test "no subcommand prints usage and exits 2" {
  run_ci
  [ "$status" -eq 2 ]
  [[ "$output" == *"usage:"* ]]
}

@test "unknown subcommand exits 2 without calling cosign" {
  run_ci frobnicate
  [ "$status" -eq 2 ]
  [ "$(cs_call_count)" -eq 0 ]
}

@test "unknown flag exits 2 without calling cosign" {
  run_ci sign --image "$DIGEST_REF" --bogus value
  [ "$status" -eq 2 ]
  [ "$(cs_call_count)" -eq 0 ]
}

@test "a repeated flag exits 2" {
  run_ci sign --image "$DIGEST_REF" --image "$DIGEST_REF"
  [ "$status" -eq 2 ]
  [ "$(cs_call_count)" -eq 0 ]
}

@test "sign rejects a tag reference without calling cosign" {
  run_ci sign --image "$IMAGE"
  [ "$status" -eq 2 ]
  [ "$(cs_call_count)" -eq 0 ]
}

@test "sign requires --image" {
  run_ci sign
  [ "$status" -eq 2 ]
  [ "$(cs_call_count)" -eq 0 ]
}

@test "sign signs a digest-pinned reference with --yes" {
  run_ci sign --image "$DIGEST_REF"
  [ "$status" -eq 0 ]
  [ "$(cs_calls)" = "sign --yes $DIGEST_REF" ]
}

@test "sign retries transient failures and succeeds on the third attempt" {
  cs_codes 1 1 0
  run_ci sign --image "$DIGEST_REF"
  [ "$status" -eq 0 ]
  [ "$(cs_call_count)" -eq 3 ]
}

@test "sign exits 1 after every attempt fails" {
  cs_codes 1
  run_ci sign --image "$DIGEST_REF"
  [ "$status" -eq 1 ]
  [ "$(cs_call_count)" -eq 3 ]
}

@test "retry count follows COSIGN_CI_ATTEMPTS" {
  export COSIGN_CI_ATTEMPTS=2
  cs_codes 1
  run_ci sign --image "$DIGEST_REF"
  [ "$status" -eq 1 ]
  [ "$(cs_call_count)" -eq 2 ]
}

@test "attest rejects a tag reference without calling cosign" {
  run_ci attest --image "$IMAGE" --predicate "$PREDICATE" --type cyclonedx
  [ "$status" -eq 2 ]
  [ "$(cs_call_count)" -eq 0 ]
}

@test "attest rejects a missing predicate file" {
  run_ci attest --image "$DIGEST_REF" --predicate "$BATS_TEST_TMPDIR/absent.json" --type cyclonedx
  [ "$status" -eq 2 ]
  [ "$(cs_call_count)" -eq 0 ]
}

@test "attest rejects an empty predicate file" {
  : > "$BATS_TEST_TMPDIR/empty.json"
  run_ci attest --image "$DIGEST_REF" --predicate "$BATS_TEST_TMPDIR/empty.json" --type cyclonedx
  [ "$status" -eq 2 ]
  [ "$(cs_call_count)" -eq 0 ]
}

@test "attest rejects a predicate that is not valid JSON" {
  printf 'not json {' > "$BATS_TEST_TMPDIR/broken.json"
  run_ci attest --image "$DIGEST_REF" --predicate "$BATS_TEST_TMPDIR/broken.json" --type cyclonedx
  [ "$status" -eq 2 ]
  [ "$(cs_call_count)" -eq 0 ]
}

@test "attest rejects a predicate type that is not on the allowlist" {
  run_ci attest --image "$DIGEST_REF" --predicate "$PREDICATE" --type slsaprovenance1
  [ "$status" -eq 2 ]
  [ "$(cs_call_count)" -eq 0 ]
}

@test "attest runs cosign attest with the exact argv and logs the predicate size" {
  run_ci attest --image "$DIGEST_REF" --predicate "$PREDICATE" --type cyclonedx
  [ "$status" -eq 0 ]
  [ "$(cs_calls)" = "attest --yes --type cyclonedx --predicate $PREDICATE $DIGEST_REF" ]
  [[ "$output" == *"$(wc -c < "$PREDICATE" | tr -d ' ') bytes"* ]]
}

@test "verify rejects zero identity flags" {
  run_ci verify --image "$IMAGE"
  [ "$status" -eq 2 ]
  [ "$(cs_call_count)" -eq 0 ]
}

@test "verify rejects both identity flags" {
  run_ci verify --image "$IMAGE" --identity "$IDENT" --identity-regexp '^https://x$'
  [ "$status" -eq 2 ]
  [ "$(cs_call_count)" -eq 0 ]
}

@test "verify rejects an identity regexp that is not anchored at both ends" {
  run_ci verify --image "$IMAGE" --identity-regexp '^https://github\.com/.*'
  [ "$status" -eq 2 ]
  run_ci verify --image "$IMAGE" --identity-regexp '.*/docker-build\.yml$'
  [ "$status" -eq 2 ]
  [ "$(cs_call_count)" -eq 0 ]
}

@test "verify passes the exact identity and the default issuer, never ignoring the tlog" {
  run_ci verify --image "$IMAGE" --identity "$IDENT"
  [ "$status" -eq 0 ]
  [ "$(cs_calls)" = "verify $IMAGE --certificate-identity $IDENT --certificate-oidc-issuer $ISSUER" ]
  [ "$(grep -c -- '--insecure-ignore-tlog' "$CS_DIR/calls")" -eq 0 ]
}

@test "verify passes an anchored identity regexp as --certificate-identity-regexp" {
  run_ci verify --image "$IMAGE" --identity-regexp '^https://github\.com/Wikid82/Charon/.*$'
  [ "$status" -eq 0 ]
  [ "$(cs_calls)" = "verify $IMAGE --certificate-identity-regexp ^https://github\.com/Wikid82/Charon/.*$ --certificate-oidc-issuer $ISSUER" ]
}

@test "verify honours a COSIGN_CI_ISSUER override" {
  export COSIGN_CI_ISSUER="https://issuer.example.test"
  run_ci verify --image "$IMAGE" --identity "$IDENT"
  [ "$status" -eq 0 ]
  [[ "$(cs_calls)" == *"--certificate-oidc-issuer https://issuer.example.test" ]]
}

@test "verify-attestation fails when cosign prints nothing" {
  cs_stdout ""
  run_ci verify-attestation --image "$IMAGE" --identity "$IDENT" \
    --type cyclonedx --predicate-type https://cyclonedx.org/bom
  [ "$status" -eq 1 ]
}

@test "verify-attestation fails when no attestation has the wanted predicateType" {
  cs_stdout "$(cs_attestation_line https://spdx.dev/Document)"
  run_ci verify-attestation --image "$IMAGE" --identity "$IDENT" \
    --type cyclonedx --predicate-type https://cyclonedx.org/bom
  [ "$status" -eq 1 ]
}

@test "verify-attestation succeeds when one of several attestations matches" {
  cs_stdout "$(cs_attestation_line https://spdx.dev/Document)" \
    "$(cs_attestation_line https://cyclonedx.org/bom)"
  run_ci verify-attestation --image "$IMAGE" --identity "$IDENT" \
    --type cyclonedx --predicate-type https://cyclonedx.org/bom
  [ "$status" -eq 0 ]
  [ "$(cs_calls)" = "verify-attestation $IMAGE --certificate-identity $IDENT --certificate-oidc-issuer $ISSUER --type cyclonedx" ]
}

@test "sign-blob requires an existing file" {
  run_ci sign-blob --file "$BATS_TEST_TMPDIR/absent" --bundle "$BUNDLE"
  [ "$status" -eq 2 ]
  [ "$(cs_call_count)" -eq 0 ]
}

@test "sign-blob fails when cosign writes no bundle" {
  run_ci sign-blob --file "$BLOB" --bundle "$BUNDLE"
  [ "$status" -eq 1 ]
  [ ! -e "$BUNDLE" ]
}

@test "sign-blob fails on a bundle with the wrong mediaType" {
  export CS_WRITE_BUNDLE=1 CS_MEDIATYPE="application/vnd.dev.sigstore.bundle+json;version=0.1"
  run_ci sign-blob --file "$BLOB" --bundle "$BUNDLE"
  [ "$status" -eq 1 ]
}

@test "sign-blob succeeds with a v0.3 bundle and the exact argv" {
  export CS_WRITE_BUNDLE=1
  run_ci sign-blob --file "$BLOB" --bundle "$BUNDLE"
  [ "$status" -eq 0 ]
  [ "$(cs_calls)" = "sign-blob --yes --bundle $BUNDLE $BLOB" ]
}

@test "verify-blob rejects a missing file or bundle" {
  run_ci verify-blob --file "$BLOB" --bundle "$BUNDLE" --identity "$IDENT"
  [ "$status" -eq 2 ]
  printf '{}\n' > "$BUNDLE"
  run_ci verify-blob --file "$BATS_TEST_TMPDIR/absent" --bundle "$BUNDLE" --identity "$IDENT"
  [ "$status" -eq 2 ]
  [ "$(cs_call_count)" -eq 0 ]
}

@test "verify-blob passes --bundle, the identity and the default issuer" {
  printf '{}\n' > "$BUNDLE"
  run_ci verify-blob --file "$BLOB" --bundle "$BUNDLE" --identity "$IDENT"
  [ "$status" -eq 0 ]
  [ "$(cs_calls)" = "verify-blob $BLOB --bundle $BUNDLE --certificate-identity $IDENT --certificate-oidc-issuer $ISSUER" ]
}

@test "identity-for-tag maps release tags to the main docker-build identity" {
  local tag
  for tag in latest main 0.51.11 0.51; do
    run_ci identity-for-tag --tag "$tag" --repo Wikid82/Charon
    [ "$status" -eq 0 ]
    [ "$output" = "identity=$IDENT" ]
  done
}

@test "identity-for-tag maps dev tags to the development identity" {
  local tag
  for tag in dev development; do
    run_ci identity-for-tag --tag "$tag" --repo Wikid82/Charon
    [ "$status" -eq 0 ]
    [ "$output" = "identity=https://github.com/Wikid82/Charon/.github/workflows/docker-build.yml@refs/heads/development" ]
  done
}

@test "identity-for-tag maps nightly tags to an anchored identity regexp" {
  local tag
  for tag in nightly nightly-abc1234; do
    run_ci identity-for-tag --tag "$tag" --repo Wikid82/Charon
    [ "$status" -eq 0 ]
    [ "$output" = 'identity_regexp=^https://github\.com/Wikid82/Charon/\.github/workflows/nightly-build\.yml@refs/heads/(main|nightly)$' ]
  done
}

@test "identity-for-tag escapes the dots in the repository name" {
  run_ci identity-for-tag --tag nightly --repo Owner/My.Repo
  [ "$status" -eq 0 ]
  [ "$output" = 'identity_regexp=^https://github\.com/Owner/My\.Repo/\.github/workflows/nightly-build\.yml@refs/heads/(main|nightly)$' ]
}

@test "identity-for-tag uses the given branch for other tags" {
  run_ci identity-for-tag --tag feature-x --ref refs/heads/feature/x --repo Wikid82/Charon
  [ "$status" -eq 0 ]
  [ "$output" = "identity=https://github.com/Wikid82/Charon/.github/workflows/docker-build.yml@refs/heads/feature/x" ]
}

@test "identity-for-tag rejects an unknown tag without a branch ref" {
  run_ci identity-for-tag --tag v0.51.11 --repo Wikid82/Charon
  [ "$status" -eq 2 ]
  run_ci identity-for-tag --tag feature-x --ref refs/tags/v1 --repo Wikid82/Charon
  [ "$status" -eq 2 ]
}

@test "identity-for-tag rejects a malformed repository and a missing tag" {
  run_ci identity-for-tag --tag latest --repo "bad repo"
  [ "$status" -eq 2 ]
  run_ci identity-for-tag --tag "" --repo Wikid82/Charon
  [ "$status" -eq 2 ]
}
