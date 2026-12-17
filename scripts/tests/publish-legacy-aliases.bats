#!/usr/bin/env bats
#
# scripts/ci/publish-legacy-aliases.sh: tag filter, date and event guards, login
# order, credential choice, digest checks and signing, driven by stub docker and
# cosign-ci binaries. No registry is contacted.

setup() {
  REPO_ROOT="$(cd "$BATS_TEST_DIRNAME/../.." && pwd)"
  SCRIPT="$REPO_ROOT/scripts/ci/publish-legacy-aliases.sh"
  PAL_DIR="$BATS_TEST_TMPDIR/pal"
  mkdir -p "$PAL_DIR/bin"
  : > "$PAL_DIR/docker.log"
  : > "$PAL_DIR/cosign.log"

  cat > "$PAL_DIR/bin/docker" <<'STUB'
#!/usr/bin/env bash
set -u
log="$PAL_DIR/docker.log"
if [[ "$1" == login ]]; then
  stdin="$(cat)"
  printf 'login %s stdin=%s\n' "${*:2}" "$stdin" >> "$log"
  exit 0
fi
if [[ "$1 $2 $3" == "buildx imagetools create" ]]; then
  printf 'create %s\n' "$*" >> "$log"
  if [[ -n "${STUB_CREATE_FAIL_HOST:-}" && "$*" == *"${STUB_CREATE_FAIL_HOST}/"* ]]; then
    exit 1
  fi
  exit 0
fi
if [[ "$1 $2 $3" == "buildx imagetools inspect" ]]; then
  printf 'inspect %s\n' "$*" >> "$log"
  printf '{"digest":"%s"}\n' "${STUB_INSPECT_DIGEST:-$DIGEST_VALUE}"
  exit 0
fi
echo "unexpected docker call: $*" >&2
exit 99
STUB
  chmod +x "$PAL_DIR/bin/docker"

  cat > "$PAL_DIR/cosign-ci" <<'STUB'
#!/usr/bin/env bash
printf '%s\n' "$*" >> "$PAL_DIR/cosign.log"
STUB
  chmod +x "$PAL_DIR/cosign-ci"

  SBOM="$BATS_TEST_TMPDIR/sbom.cyclonedx.json"
  printf '{"bomFormat":"CycloneDX"}\n' > "$SBOM"
  GITHUB_OUTPUT="$BATS_TEST_TMPDIR/github_output"
  : > "$GITHUB_OUTPUT"

  DIGEST_VALUE="sha256:$(printf 'b%.0s' {1..64})"
  export PAL_DIR DIGEST_VALUE GITHUB_OUTPUT
  export PATH="$PAL_DIR/bin:$PATH"
  export COSIGN_CI="$PAL_DIR/cosign-ci"
  export PRIMARY_IMAGE_NAME=styxworks/charon LEGACY_IMAGE_NAME=wikid82/charon
  export DIGEST="$DIGEST_VALUE" EVENT_NAME=push LEGACY_TODAY=2026-12-17
  export DOCKERHUB_USERNAME=legacy-user DOCKERHUB_TOKEN=dh-legacy-secret
  export GITHUB_TOKEN=gh-run-secret GITHUB_ACTOR=octocat
  unset GHCR_LEGACY_TOKEN LEGACY_PROBE LEGACY_SIGN_AND_ATTEST SBOM_PATH IS_FEATURE_PUSH STUB_CREATE_FAIL_HOST STUB_INSPECT_DIGEST
  export TAGS="$(release_tags)"
}

# release_tags: the metadata-action output shape for a main-branch release.
release_tags() {
  cat <<'TAGS'
ghcr.io/styxworks/charon:1.2.3
ghcr.io/styxworks/charon:1.2
ghcr.io/styxworks/charon:latest
ghcr.io/styxworks/charon:build-123-amd64
ghcr.io/styxworks/charon:abc1234
ghcr.io/styxworks/charon:sha-abc1234
ghcr.io/styxworks/charon:pr-42
ghcr.io/styxworks/charon:nightly-2026-12-17
ghcr.io/styxworks/charon:nightly
ghcr.io/styxworks/charon:dev
ghcr.io/styxworks/charon:branch-chore-move
ghcr.io/styxworks/charon:beta
ghcr.io/styxworks/charon:sha256-deadbeef.sig
docker.io/styxworks/charon:1.2.3
docker.io/styxworks/charon:1.2
docker.io/styxworks/charon:latest
docker.io/styxworks/charon:build-123-amd64
docker.io/styxworks/charon:nightly-2026-12-17
TAGS
}

run_publish() {
  run bash "$SCRIPT"
}

# created_refs: unique legacy (wikid82) refs named by imagetools create calls.
created_refs() {
  grep '^create ' "$PAL_DIR/docker.log" | tr ' ' '\n' | grep -E '^(ghcr\.io|docker\.io)/wikid82/' | sort -u
}

@test "an empty LEGACY_IMAGE_NAME freezes the legacy names: no registry calls and ran=false" {
  LEGACY_IMAGE_NAME='' run_publish
  [ "$status" -eq 0 ]
  [[ "$output" == *"frozen"* ]]
  [ ! -s "$PAL_DIR/docker.log" ]
  grep -qx 'ran=false' "$GITHUB_OUTPUT"
}

@test "pull_request events never publish legacy aliases" {
  EVENT_NAME=pull_request run_publish
  [ "$status" -eq 0 ]
  [ ! -s "$PAL_DIR/docker.log" ]
  grep -qx 'ran=false' "$GITHUB_OUTPUT"
}

@test "workflow_dispatch and schedule publish like push" {
  EVENT_NAME=workflow_dispatch run_publish
  [ "$status" -eq 0 ]
  grep -qx 'ran=true' "$GITHUB_OUTPUT"
  : > "$PAL_DIR/docker.log"
  EVENT_NAME=schedule run_publish
  [ "$status" -eq 0 ]
  grep -qx 'ran=true' "$GITHUB_OUTPUT"
}

@test "feature-branch pushes are skipped" {
  IS_FEATURE_PUSH=true run_publish
  [ "$status" -eq 0 ]
  [ ! -s "$PAL_DIR/docker.log" ]
}

@test "the date guard publishes on 2027-03-31 and freezes from 2027-04-01" {
  LEGACY_TODAY=2027-03-31 run_publish
  [ "$status" -eq 0 ]
  grep -qx 'ran=true' "$GITHUB_OUTPUT"
  : > "$PAL_DIR/docker.log"
  : > "$GITHUB_OUTPUT"
  LEGACY_TODAY=2027-04-01 run_publish
  [ "$status" -eq 0 ]
  [[ "$output" == *"frozen after 2027-03-31"* ]]
  [ ! -s "$PAL_DIR/docker.log" ]
  grep -qx 'ran=false' "$GITHUB_OUTPUT"
}

@test "only release, minor, latest, dev and nightly tags reach the legacy names" {
  run_publish
  [ "$status" -eq 0 ]
  refs="$(created_refs)"
  [[ "$refs" == *"docker.io/wikid82/charon:1.2.3"* ]]
  [[ "$refs" == *"ghcr.io/wikid82/charon:1.2"* ]]
  [[ "$refs" == *"ghcr.io/wikid82/charon:latest"* ]]
  [[ "$refs" == *"ghcr.io/wikid82/charon:dev"* ]]
  [[ "$refs" == *"ghcr.io/wikid82/charon:nightly"* ]]
  [[ "$refs" != *":build-"* ]]
  [[ "$refs" != *":abc1234"* ]]
  [[ "$refs" != *":sha-"* ]]
  [[ "$refs" != *":pr-"* ]]
  [[ "$refs" != *":nightly-2026"* ]]
  [[ "$refs" != *":branch-"* ]]
  [[ "$refs" != *":beta"* ]]
  [[ "$refs" != *"sha256-"* ]]
}

@test "the v-prefixed release tag and the minor tag are both copied, once per registry" {
  TAGS="$(printf '%s\n' 'ghcr.io/styxworks/charon:v1.2.3' 'docker.io/styxworks/charon:v1.2.3' 'ghcr.io/styxworks/charon:1.2.3' 'docker.io/styxworks/charon:1.2.3')" run_publish
  [ "$status" -eq 0 ]
  [ "$(grep -c 'create .*docker.io/wikid82/charon:v1.2.3' "$PAL_DIR/docker.log")" -eq 1 ]
  [ "$(grep -c 'create .*ghcr.io/wikid82/charon:1.2.3' "$PAL_DIR/docker.log")" -eq 1 ]
}

@test "probe mode publishes only migration-probe" {
  TAGS="$(printf '%s\n' 'ghcr.io/styxworks/charon:migration-probe' 'ghcr.io/styxworks/charon:latest' 'docker.io/styxworks/charon:migration-probe')" \
    LEGACY_PROBE=true run_publish
  [ "$status" -eq 0 ]
  refs="$(created_refs)"
  [ "$refs" = "$(printf '%s\n' 'docker.io/wikid82/charon:migration-probe' 'ghcr.io/wikid82/charon:migration-probe')" ]
}

@test "probe mode does not allow migration-probe outside a probe run" {
  TAGS="ghcr.io/styxworks/charon:migration-probe" run_publish
  [ "$status" -eq 0 ]
  [[ "$output" == *"no tags for the legacy names"* ]]
  [ "$(grep -c '^create ' "$PAL_DIR/docker.log")" -eq 0 ]
}

@test "the Docker Hub copy logs in with the legacy credential before any legacy write" {
  run_publish
  [ "$status" -eq 0 ]
  first_login="$(grep -n '^login ' "$PAL_DIR/docker.log" | head -1)"
  [[ "$first_login" == *"login docker.io --username legacy-user --password-stdin stdin=dh-legacy-secret"* ]]
  dh_create=$(grep -n '^create .*docker.io/wikid82' "$PAL_DIR/docker.log" | head -1 | cut -d: -f1)
  gh_login=$(grep -n '^login ghcr.io' "$PAL_DIR/docker.log" | head -1 | cut -d: -f1)
  gh_create=$(grep -n '^create .*ghcr.io/wikid82' "$PAL_DIR/docker.log" | head -1 | cut -d: -f1)
  [ "$dh_create" -gt 1 ]
  [ "$gh_login" -gt "$dh_create" ]
  [ "$gh_create" -gt "$gh_login" ]
}

@test "route A uses GITHUB_TOKEN for ghcr.io when GHCR_LEGACY_TOKEN is unset" {
  run_publish
  [ "$status" -eq 0 ]
  [[ "$output" == *"route A"* ]]
  grep -q '^login ghcr.io --username octocat --password-stdin stdin=gh-run-secret$' "$PAL_DIR/docker.log"
}

@test "route B uses GHCR_LEGACY_TOKEN as the legacy owner when it is set" {
  GHCR_LEGACY_TOKEN=classic-pat run_publish
  [ "$status" -eq 0 ]
  [[ "$output" == *"route B"* ]]
  grep -q '^login ghcr.io --username wikid82 --password-stdin stdin=classic-pat$' "$PAL_DIR/docker.log"
  ! grep -q 'gh-run-secret' "$PAL_DIR/docker.log"
}

@test "a missing Docker Hub legacy credential fails before any copy" {
  DOCKERHUB_TOKEN='' run_publish
  [ "$status" -eq 1 ]
  [[ "$output" == *"DOCKERHUB_TOKEN is empty"* ]]
  [ "$(grep -c '^create ' "$PAL_DIR/docker.log")" -eq 0 ]
}

@test "a denied GHCR copy names both routes and fails the job" {
  STUB_CREATE_FAIL_HOST=ghcr.io run_publish
  [ "$status" -eq 1 ]
  [[ "$output" == *"route A"* && "$output" == *"route B"* ]]
}

@test "a legacy tag that resolves to a different digest fails" {
  STUB_INSPECT_DIGEST="sha256:$(printf 'c%.0s' {1..64})" run_publish
  [ "$status" -eq 1 ]
  [[ "$output" == *"expected ${DIGEST_VALUE}"* ]]
}

@test "signing and attesting are off by default" {
  run_publish
  [ "$status" -eq 0 ]
  [ ! -s "$PAL_DIR/cosign.log" ]
}

@test "with LEGACY_SIGN_AND_ATTEST the legacy refs are signed and SBOM-attested on both registries" {
  LEGACY_SIGN_AND_ATTEST=true SBOM_PATH="$SBOM" run_publish
  [ "$status" -eq 0 ]
  grep -qx "sign --image docker.io/wikid82/charon@${DIGEST_VALUE}" "$PAL_DIR/cosign.log"
  grep -qx "attest --image docker.io/wikid82/charon@${DIGEST_VALUE} --predicate $SBOM --type cyclonedx" "$PAL_DIR/cosign.log"
  grep -qx "sign --image ghcr.io/wikid82/charon@${DIGEST_VALUE}" "$PAL_DIR/cosign.log"
  grep -qx "attest --image ghcr.io/wikid82/charon@${DIGEST_VALUE} --predicate $SBOM --type cyclonedx" "$PAL_DIR/cosign.log"
}

@test "signing without an SBOM is a usage error before any registry call" {
  LEGACY_SIGN_AND_ATTEST=true SBOM_PATH="$BATS_TEST_TMPDIR/absent.json" run_publish
  [ "$status" -eq 2 ]
  [ ! -s "$PAL_DIR/docker.log" ]
}

@test "a digest that is not sha256 with 64 hex characters is a usage error" {
  DIGEST=sha256:short run_publish
  [ "$status" -eq 2 ]
  [ ! -s "$PAL_DIR/docker.log" ]
}

@test "a legacy name equal to the primary name is a usage error" {
  LEGACY_IMAGE_NAME=styxworks/charon run_publish
  [ "$status" -eq 2 ]
}

@test "a primary name with uppercase letters is a usage error" {
  PRIMARY_IMAGE_NAME=StyxWorks/charon run_publish
  [ "$status" -eq 2 ]
}

@test "the script names the literal registry hosts it sends tokens to" {
  grep -qF 'docker login docker.io' "$SCRIPT"
  grep -qF 'docker login ghcr.io' "$SCRIPT"
}
