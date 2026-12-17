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
  run_ci attest --image "$DIGEST_REF" --predicate "$PREDICATE" --type spdx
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

@test "verify-attestation accepts --type slsaprovenance1 for build provenance" {
  cs_stdout "$(cs_attestation_line https://slsa.dev/provenance/v1)"
  run_ci verify-attestation --image "$IMAGE" --identity "$IDENT" \
    --type slsaprovenance1 --predicate-type https://slsa.dev/provenance/v1
  [ "$status" -eq 0 ]
  [ "$output" = "verified https://slsa.dev/provenance/v1 attestation on $IMAGE" ]
  [ "$(cs_calls)" = "verify-attestation $IMAGE --certificate-identity $IDENT --certificate-oidc-issuer $ISSUER --type slsaprovenance1" ]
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

# identity_regexp_of <output>: the regexp part of an identity_regexp= line.
identity_regexp_of() { printf '%s' "${1#identity_regexp=}"; }

@test "identity-for-tag maps release tags to an anchored regexp for the main docker-build identity" {
  for tag in latest 1.2.3 v1.2.3 1.2; do
    run_ci identity-for-tag --tag "$tag" --repo StyxWorks/charon
    [ "$status" -eq 0 ]
    [ "$output" = 'identity_regexp=^https://github\.com/(Wikid82/Charon|StyxWorks/charon)/\.github/workflows/docker-build\.yml@refs/heads/main$' ]
  done
}

@test "identity-for-tag maps main tags to the same main docker-build regexp" {
  run_ci identity-for-tag --tag main --repo StyxWorks/charon
  [ "$status" -eq 0 ]
  [ "$output" = 'identity_regexp=^https://github\.com/(Wikid82/Charon|StyxWorks/charon)/\.github/workflows/docker-build\.yml@refs/heads/main$' ]
}

@test "identity-for-tag maps dev tags to the development docker-build regexp" {
  for tag in dev development; do
    run_ci identity-for-tag --tag "$tag" --repo StyxWorks/charon
    [ "$status" -eq 0 ]
    [ "$output" = 'identity_regexp=^https://github\.com/(Wikid82/Charon|StyxWorks/charon)/\.github/workflows/docker-build\.yml@refs/heads/development$' ]
  done
}

@test "identity-for-tag maps nightly tags to an anchored identity regexp" {
  for tag in nightly nightly-2026-12-17 nightly-abc1234; do
    run_ci identity-for-tag --tag "$tag" --repo StyxWorks/charon
    [ "$status" -eq 0 ]
    [ "$output" = 'identity_regexp=^https://github\.com/(Wikid82/Charon|StyxWorks/charon)/\.github/workflows/nightly-build\.yml@refs/heads/(main|nightly)$' ]
  done
}

@test "every tag class accepts a new-owner SAN and an old-owner SAN, and rejects a foreign owner or an unanchored suffix" {
  local -a cases=(
    "latest|docker-build.yml|main"
    "1.2.3|docker-build.yml|main"
    "v1.2.3|docker-build.yml|main"
    "dev|docker-build.yml|development"
    "nightly|nightly-build.yml|main"
    "nightly-2026-12-17|nightly-build.yml|nightly"
  )
  local case tag workflow branch re
  for case in "${cases[@]}"; do
    IFS='|' read -r tag workflow branch <<< "$case"
    run_ci identity-for-tag --tag "$tag" --repo StyxWorks/charon
    [ "$status" -eq 0 ]
    re="$(identity_regexp_of "$output")"
    [[ "https://github.com/StyxWorks/charon/.github/workflows/${workflow}@refs/heads/${branch}" =~ $re ]]
    [[ "https://github.com/Wikid82/Charon/.github/workflows/${workflow}@refs/heads/${branch}" =~ $re ]]
    ! [[ "https://github.com/Evil/Charon/.github/workflows/${workflow}@refs/heads/${branch}" =~ $re ]]
    ! [[ "https://github.com/Wikid82/Charon/.github/workflows/${workflow}@refs/heads/${branch}.evil" =~ $re ]]
  done
}

@test "identity-for-tag escapes the dots in the repository name" {
  run_ci identity-for-tag --tag nightly --repo Owner/My.Repo
  [ "$status" -eq 0 ]
  [ "$output" = 'identity_regexp=^https://github\.com/(Wikid82/Charon|Owner/My\.Repo)/\.github/workflows/nightly-build\.yml@refs/heads/(main|nightly)$' ]
}

@test "identity-for-tag accepts only the repo when it is the legacy repo itself" {
  run_ci identity-for-tag --tag latest --repo Wikid82/Charon
  [ "$status" -eq 0 ]
  [ "$output" = 'identity_regexp=^https://github\.com/Wikid82/Charon/\.github/workflows/docker-build\.yml@refs/heads/main$' ]
}

@test "with LEGACY_REPO empty, identity-for-tag emits exact identities for --repo" {
  sed "s|^readonly LEGACY_REPO=.*|readonly LEGACY_REPO=''|" "$REPO_ROOT/scripts/ci/cosign-ci.sh" > "$BATS_TEST_TMPDIR/cosign-ci-exact.sh"
  run bash "$BATS_TEST_TMPDIR/cosign-ci-exact.sh" identity-for-tag --tag latest --repo StyxWorks/charon
  [ "$status" -eq 0 ]
  [ "$output" = 'identity=https://github.com/StyxWorks/charon/.github/workflows/docker-build.yml@refs/heads/main' ]
  run bash "$BATS_TEST_TMPDIR/cosign-ci-exact.sh" identity-for-tag --tag dev --repo StyxWorks/charon
  [ "$output" = 'identity=https://github.com/StyxWorks/charon/.github/workflows/docker-build.yml@refs/heads/development' ]
}

@test "identity-for-tag uses the given branch for other tags" {
  run_ci identity-for-tag --tag feature-x --ref refs/heads/feature/x --repo Wikid82/Charon
  [ "$status" -eq 0 ]
  [ "$output" = "identity=https://github.com/Wikid82/Charon/.github/workflows/docker-build.yml@refs/heads/feature/x" ]
}

@test "identity-for-tag rejects an unknown tag without a branch ref" {
  run_ci identity-for-tag --tag feature-x --repo Wikid82/Charon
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

# Propagation budget: verify and verify-attestation keep retrying "not visible yet"
# errors until a deadline, so a Docker Hub referrer listed late does not fail the build.
NOT_VISIBLE="Error: no signatures found"
PREDICATE_MISS="Error: none of the attestations matched the predicate type: https://cyclonedx.org/bom, found: https://spdx.dev/Document"
IDENTITY_MISS="Error: no matching signatures: none of the expected identities matched what was in the certificate"

@test "a not-visible error keeps retrying past the bounded attempts within the budget" {
  export COSIGN_CI_PROPAGATION_TIMEOUT=60 COSIGN_CI_ATTEMPTS=2
  cs_codes 1 1 1 1 0
  cs_stderr "$NOT_VISIBLE"
  run_ci verify --image "$IMAGE" --identity "$IDENT"
  [ "$status" -eq 0 ]
  [ "$(cs_call_count)" -eq 5 ]
  [[ "$output" == *"$NOT_VISIBLE"* ]]
}

@test "the budget hard-fails at its deadline and never reports success" {
  export COSIGN_CI_PROPAGATION_TIMEOUT=2 COSIGN_CI_RETRY_DELAY=1
  cs_codes 1
  cs_stderr "$NOT_VISIBLE"
  run_ci verify --image "$IMAGE" --identity "$IDENT"
  [ "$status" -eq 1 ]
  [[ "$output" == *"still not visible after the propagation budget"* ]]
  [ "$(cs_call_count)" -ge 2 ]
  [ "$(cs_call_count)" -lt 10 ]
}

@test "a shared deadline bounds the whole verify phase" {
  export COSIGN_CI_PROPAGATION_DEADLINE=$(( $(date +%s) + 2 )) COSIGN_CI_RETRY_DELAY=1
  cs_codes 1
  cs_stderr "$NOT_VISIBLE"
  run_ci verify --image "$IMAGE" --identity "$IDENT"
  [ "$status" -eq 1 ]
  [[ "$output" == *"still not visible after the propagation budget"* ]]
}

@test "an already expired shared deadline makes one attempt and then fails, never skips" {
  export COSIGN_CI_PROPAGATION_DEADLINE=$(( $(date +%s) - 5 ))
  cs_codes 1
  cs_stderr "$NOT_VISIBLE"
  run_ci verify --image "$IMAGE" --identity "$IDENT"
  [ "$status" -eq 1 ]
  [ "$(cs_call_count)" -eq 1 ]
}

@test "an identity mismatch is not treated as a propagation delay" {
  export COSIGN_CI_PROPAGATION_TIMEOUT=60
  cs_codes 1
  cs_stderr "$IDENTITY_MISS"
  run_ci verify --image "$IMAGE" --identity "$IDENT"
  [ "$status" -eq 1 ]
  [ "$(cs_call_count)" -eq 3 ]
}

@test "unrelated errors use the bounded attempts even when a budget is set" {
  export COSIGN_CI_PROPAGATION_TIMEOUT=60 COSIGN_CI_ATTEMPTS=2
  cs_codes 1
  cs_stderr "Error: unauthorized: authentication required"
  run_ci verify --image "$IMAGE" --identity "$IDENT"
  [ "$status" -eq 1 ]
  [ "$(cs_call_count)" -eq 2 ]
}

@test "a hung call is bounded by COSIGN_CI_CALL_TIMEOUT and counts as pending" {
  export COSIGN_CI_PROPAGATION_TIMEOUT=60 COSIGN_CI_CALL_TIMEOUT=1
  cs_codes 1 0
  cs_call_sleep 1 5
  local start=$SECONDS
  run_ci verify --image "$IMAGE" --identity "$IDENT"
  [ "$status" -eq 0 ]
  [ "$(cs_call_count)" -eq 2 ]
  # The hung call is killed after about 1s; it must not wait for the full 5s sleep.
  (( SECONDS - start < 4 ))
}

@test "verify-attestation retries a predicate-type miss that is not visible yet" {
  export COSIGN_CI_PROPAGATION_TIMEOUT=60
  cs_codes 1 0
  cs_call_stderr 1 "$PREDICATE_MISS"
  cs_stdout "$(cs_attestation_line https://cyclonedx.org/bom)"
  run_ci verify-attestation --image "$IMAGE" --identity "$IDENT" \
    --type cyclonedx --predicate-type https://cyclonedx.org/bom
  [ "$status" -eq 0 ]
  [ "$(cs_call_count)" -eq 2 ]
}

@test "sign never uses the propagation budget" {
  export COSIGN_CI_PROPAGATION_TIMEOUT=60
  cs_codes 1
  cs_stderr "$NOT_VISIBLE"
  run_ci sign --image "$DIGEST_REF"
  [ "$status" -eq 1 ]
  [ "$(cs_call_count)" -eq 3 ]
}

@test "without a budget a not-visible error keeps the bounded attempts" {
  cs_codes 1
  cs_stderr "$NOT_VISIBLE"
  run_ci verify --image "$IMAGE" --identity "$IDENT"
  [ "$status" -eq 1 ]
  [ "$(cs_call_count)" -eq 3 ]
}

@test "non-integer budget and call-timeout settings are usage errors" {
  COSIGN_CI_PROPAGATION_TIMEOUT=ten run_ci verify --image "$IMAGE" --identity "$IDENT"
  [ "$status" -eq 2 ]
  COSIGN_CI_CALL_TIMEOUT=0 run_ci verify --image "$IMAGE" --identity "$IDENT"
  [ "$status" -eq 2 ]
  [ "$(cs_call_count)" -eq 0 ]
}

@test "a real v3.1.7 identity mismatch is not retried as a propagation delay" {
  export COSIGN_CI_PROPAGATION_TIMEOUT=60
  cs_codes 1
  cs_stderr "Error: no matching attestations: failed to verify certificate identity: no matching CertificateIdentity found, last error: expected SAN value \"https://github.com/Wikid82/Charon/.github/workflows/release-assets.yml@refs/heads/main\", got \"https://github.com/Wikid82/Charon/.github/workflows/docker-build.yml@refs/heads/main\""
  run_ci verify-attestation --image "$IMAGE" --identity "$IDENT" \
    --type cyclonedx --predicate-type https://cyclonedx.org/bom
  [ "$status" -eq 1 ]
  [ "$(cs_call_count)" -eq 3 ]
}
