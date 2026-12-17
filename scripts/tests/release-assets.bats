#!/usr/bin/env bats
#
# scripts/ci/release-assets.sh: version and identity guards, image and
# attestation polling, SBOM selection, release state and stale drafts. The
# `gh` and `docker` binaries are stubs on PATH, so no network is used.

setup() {
  REPO_ROOT="$(cd "$BATS_TEST_DIRNAME/../.." && pwd)"
  SCRIPT="$REPO_ROOT/scripts/ci/release-assets.sh"
  STUB_DIR="$BATS_TEST_TMPDIR/stubs"
  BIN="$STUB_DIR/bin"
  mkdir -p "$BIN"
  : > "$STUB_DIR/calls"
  export STUB_DIR
  PATH="$BIN:$PATH"
  export RELEASE_ASSETS_INTERVAL=0 RELEASE_ASSETS_RETRY_DELAY=0
  export RELEASE_ASSETS_ATTEMPTS=3 RELEASE_ASSETS_LOOKUP_ATTEMPTS=3
  DIGEST="sha256:$(printf 'b%.0s' {1..64})"
  SBOM_NAME="charon-1.2.3-sbom.cyclonedx.json"
  BUNDLE_NAME="charon-1.2.3-sbom.cyclonedx.json.sigstore.json"
}

# stub_bin <name> <body>: installs a stub that logs its argv to $STUB_DIR/calls
# and then runs <body> (which can use $STUB_DIR to keep per-test state).
stub_bin() {
  local name="$1" body="$2"
  cat > "$BIN/$name" <<STUB
#!/usr/bin/env bash
printf '%s %s\n' "$name" "\$*" >> "\$STUB_DIR/calls"
$body
STUB
  chmod +x "$BIN/$name"
}

run_ra() {
  run bash "$SCRIPT" "$@"
}

# ---- check-version ---------------------------------------------------------

@test "check-version accepts X.Y.Z and rejects anything else" {
  run_ra check-version 1.2.3
  [ "$status" -eq 0 ]
  [ "$output" = "1.2.3" ]
  run_ra check-version v1.2.3
  [ "$status" -eq 2 ]
  run_ra check-version 1.2
  [ "$status" -eq 2 ]
  run_ra check-version
  [ "$status" -eq 2 ]
}

# ---- expected-identity -----------------------------------------------------

@test "publish mode returns the hard-coded identity from main" {
  run_ra expected-identity --mode publish --repo StyxWorks/charon --ref refs/heads/main
  [ "$status" -eq 0 ]
  [ "$output" = "https://github.com/StyxWorks/charon/.github/workflows/release-assets.yml@refs/heads/main" ]
}

@test "publish mode refuses any ref other than main" {
  run_ra expected-identity --mode publish --repo StyxWorks/charon --ref refs/heads/development
  [ "$status" -eq 2 ]
  [[ "$output" == *"requires refs/heads/main"* ]]
}

@test "dry-run mode signs as the ref it runs from" {
  run_ra expected-identity --mode dry-run --repo Owner/Scratch --ref refs/heads/main
  [ "$status" -eq 0 ]
  [ "$output" = "https://github.com/Owner/Scratch/.github/workflows/release-assets.yml@refs/heads/main" ]
}

@test "expected-identity rejects an unknown mode and missing dry-run inputs" {
  run_ra expected-identity --mode other --repo Owner/Scratch --ref refs/heads/main
  [ "$status" -eq 2 ]
  run_ra expected-identity --mode dry-run --repo Owner/Scratch
  [ "$status" -eq 2 ]
}

@test "unknown and repeated flags are usage errors" {
  run_ra expected-identity --mode publish --bogus x
  [ "$status" -eq 2 ]
  run_ra expected-identity --mode publish --mode publish
  [ "$status" -eq 2 ]
}

# ---- wait-for-image --------------------------------------------------------

@test "wait-for-image succeeds once the digest and attestation both exist" {
  stub_bin docker 'echo "{\"digest\":\"'"$DIGEST"'\"}"'
  # gh fails on the first poll, then returns one attestation.
  stub_bin gh 'if [[ $(grep -c "^gh " "$STUB_DIR/calls") -le 1 ]]; then exit 1; fi; echo "[{\"verificationResult\":{}}]"'
  run_ra wait-for-image --version 1.2.3 --out-dir "$BATS_TEST_TMPDIR/out"
  [ "$status" -eq 0 ]
  [ "$(cat "$BATS_TEST_TMPDIR/out/digest.txt")" = "$DIGEST" ]
  [ -s "$BATS_TEST_TMPDIR/out/attestations.json" ]
  grep -q -- "attestation verify oci://ghcr.io/styxworks/charon@$DIGEST --repo StyxWorks/charon --signer-workflow StyxWorks/charon/.github/workflows/docker-build.yml --source-ref refs/heads/main --predicate-type https://cyclonedx.org/bom --format json" "$STUB_DIR/calls"
}

@test "wait-for-image treats a malformed digest as not ready" {
  stub_bin docker 'echo "{\"digest\":\"not-a-digest\"}"'
  stub_bin gh 'echo "[{\"verificationResult\":{}}]"'
  run_ra wait-for-image --version 1.2.3 --out-dir "$BATS_TEST_TMPDIR/out"
  [ "$status" -eq 1 ]
  [ "$(grep -c '^gh ' "$STUB_DIR/calls")" -eq 0 ]
}

@test "wait-for-image fails after the polling budget with recovery guidance" {
  stub_bin docker 'echo "{\"digest\":\"'"$DIGEST"'\"}"'
  stub_bin gh 'exit 1'
  run_ra wait-for-image --version 1.2.3 --out-dir "$BATS_TEST_TMPDIR/out"
  [ "$status" -eq 1 ]
  [ "$(grep -c '^gh ' "$STUB_DIR/calls")" -eq 3 ]
  [[ "$output" == *"dispatch release-assets.yml from main with version=1.2.3 mode=publish"* ]]
}

@test "wait-for-image fails when the attestation list is empty" {
  stub_bin docker 'echo "{\"digest\":\"'"$DIGEST"'\"}"'
  stub_bin gh 'echo "[]"'
  run_ra wait-for-image --version 1.2.3 --out-dir "$BATS_TEST_TMPDIR/out"
  [ "$status" -eq 1 ]
}

# ---- pick-sbom -------------------------------------------------------------

@test "pick-sbom returns the predicate of the newest attestation" {
  cat > "$BATS_TEST_TMPDIR/atts.json" <<JSON
[
 {"verificationResult":{"statement":{"predicate":{"bomFormat":"CycloneDX","components":[],"metadata":{"timestamp":"2026-12-01T00:00:00Z"},"serialNumber":"old"}}}},
 {"verificationResult":{"statement":{"predicate":{"bomFormat":"CycloneDX","components":[],"metadata":{"timestamp":"2026-12-03T00:00:00Z"},"serialNumber":"new"}}}}
]
JSON
  run bash "$SCRIPT" pick-sbom < "$BATS_TEST_TMPDIR/atts.json"
  [ "$status" -eq 0 ]
  [[ "$output" == *"\"serialNumber\": \"new\""* ]]
}

@test "pick-sbom rejects an empty list and a non-CycloneDX predicate" {
  run bash -c "echo '[]' | bash '$SCRIPT' pick-sbom"
  [ "$status" -eq 1 ]
  run bash -c "echo '[{\"verificationResult\":{\"statement\":{\"predicate\":{\"spdxVersion\":\"SPDX-2.3\",\"packages\":[]}}}}]' | bash '$SCRIPT' pick-sbom"
  [ "$status" -eq 1 ]
  [[ "$output" == *"not CycloneDX"* ]]
}

# ---- lookup-release --------------------------------------------------------

@test "lookup-release writes the release JSON when gh succeeds" {
  stub_bin gh 'echo "{\"isDraft\":true,\"assets\":[]}"'
  run_ra lookup-release --version 1.2.3 --out "$BATS_TEST_TMPDIR/release.json"
  [ "$status" -eq 0 ]
  grep -q '"isDraft":true' "$BATS_TEST_TMPDIR/release.json"
  grep -q -- 'release view v1.2.3 --json isDraft,isImmutable,assets,databaseId' "$STUB_DIR/calls"
}

@test "lookup-release treats a persistent not-found as absent" {
  stub_bin gh 'echo "release not found" >&2; exit 1'
  run_ra lookup-release --version 1.2.3 --out "$BATS_TEST_TMPDIR/release.json"
  [ "$status" -eq 0 ]
  [ ! -s "$BATS_TEST_TMPDIR/release.json" ]
  [ "$(grep -c '^gh ' "$STUB_DIR/calls")" -eq 3 ]
}

@test "lookup-release fails on other API errors" {
  stub_bin gh 'echo "HTTP 500" >&2; exit 1'
  run_ra lookup-release --version 1.2.3 --out "$BATS_TEST_TMPDIR/release.json"
  [ "$status" -eq 1 ]
}

# ---- release-state ---------------------------------------------------------

state_for() {
  printf '%s' "$1" > "$BATS_TEST_TMPDIR/release.json"
  run_ra release-state --version 1.2.3 --file "$BATS_TEST_TMPDIR/release.json"
}

@test "release-state reports absent when there is no release" {
  run_ra release-state --version 1.2.3
  [ "$status" -eq 0 ]
  [ "$output" = "absent" ]
  run_ra release-state --version 1.2.3 --file "$BATS_TEST_TMPDIR/missing.json"
  [ "$output" = "absent" ]
}

@test "release-state reports draft regardless of assets" {
  state_for "{\"isDraft\":true,\"isImmutable\":false,\"assets\":[{\"name\":\"$SBOM_NAME\"},{\"name\":\"$BUNDLE_NAME\"}]}"
  [ "$output" = "draft" ]
}

@test "release-state reports complete for a published release with both assets" {
  state_for "{\"isDraft\":false,\"isImmutable\":true,\"assets\":[{\"name\":\"$SBOM_NAME\"},{\"name\":\"$BUNDLE_NAME\"}]}"
  [ "$output" = "complete" ]
}

@test "release-state reports incomplete for a published release missing an asset" {
  state_for "{\"isDraft\":false,\"isImmutable\":true,\"assets\":[{\"name\":\"$SBOM_NAME\"}]}"
  [ "$output" = "incomplete" ]
}

# ---- stale-drafts ----------------------------------------------------------

NOW=1800000000

@test "stale-drafts passes when no draft is older than the limit" {
  # Created 10 min before NOW, which is inside the 2 h limit.
  created="$(date -u -d "@$(( NOW - 600 ))" +%Y-%m-%dT%H:%M:%SZ)"
  run bash -c "echo '[{\"tagName\":\"v1.2.3\",\"isDraft\":true,\"createdAt\":\"$created\"}]' | bash '$SCRIPT' stale-drafts --now $NOW"
  [ "$status" -eq 0 ]
}

@test "stale-drafts flags an old draft with the recovery dispatch and fails" {
  # Created 3 h before NOW, which is past the 2 h limit.
  created="$(date -u -d "@$(( NOW - 10800 ))" +%Y-%m-%dT%H:%M:%SZ)"
  run bash -c "echo '[{\"tagName\":\"v1.2.3\",\"isDraft\":true,\"createdAt\":\"$created\"}]' | bash '$SCRIPT' stale-drafts --now $NOW"
  [ "$status" -eq 1 ]
  [[ "$output" == *"::error::Draft v1.2.3 is older than 2 h"* ]]
  [[ "$output" == *"gh workflow run release-assets.yml --ref main -f version=1.2.3 -f mode=publish"* ]]
}

@test "stale-drafts ignores old published releases" {
  run bash -c "echo '[{\"tagName\":\"v1.2.2\",\"isDraft\":false,\"createdAt\":\"2020-01-01T00:00:00Z\"}]' | bash '$SCRIPT' stale-drafts --now $NOW"
  [ "$status" -eq 0 ]
}

@test "stale-drafts rejects non-integer limits" {
  run bash -c "echo '[]' | bash '$SCRIPT' stale-drafts --now abc"
  [ "$status" -eq 2 ]
}

@test "unknown subcommands exit 2" {
  run_ra frobnicate
  [ "$status" -eq 2 ]
}

# ---- asset-names -----------------------------------------------------------

@test "asset-names prints the SBOM and its bundle name" {
  run_ra asset-names --version 1.2.3
  [ "$status" -eq 0 ]
  [ "$output" = "$(printf '%s\n%s' "$SBOM_NAME" "$BUNDLE_NAME")" ]
  run_ra asset-names --version 1.2
  [ "$status" -eq 2 ]
}

# ---- retry -----------------------------------------------------------------

# flaky_cmd <succeed-on-attempt>: a command that fails until its Nth call, counting
# calls in $BATS_TEST_TMPDIR/flaky.count.
flaky_cmd() {
  cat > "$BATS_TEST_TMPDIR/flaky.sh" <<SCRIPT
#!/usr/bin/env bash
n=\$(( \$(cat "$BATS_TEST_TMPDIR/flaky.count" 2>/dev/null || echo 0) + 1 ))
echo "\$n" > "$BATS_TEST_TMPDIR/flaky.count"
(( n >= $1 ))
SCRIPT
  chmod +x "$BATS_TEST_TMPDIR/flaky.sh"
}

@test "retry returns at once when the command succeeds" {
  flaky_cmd 1
  run_ra retry --attempts 5 --delay 0 -- "$BATS_TEST_TMPDIR/flaky.sh"
  [ "$status" -eq 0 ]
  [ "$(cat "$BATS_TEST_TMPDIR/flaky.count")" -eq 1 ]
}

@test "retry succeeds on a later attempt" {
  flaky_cmd 3
  run_ra retry --attempts 5 --delay 0 -- "$BATS_TEST_TMPDIR/flaky.sh"
  [ "$status" -eq 0 ]
  [ "$(cat "$BATS_TEST_TMPDIR/flaky.count")" -eq 3 ]
}

@test "retry gives up after the given number of attempts" {
  flaky_cmd 99
  run_ra retry --attempts 5 --delay 0 -- "$BATS_TEST_TMPDIR/flaky.sh"
  [ "$status" -eq 1 ]
  [ "$(cat "$BATS_TEST_TMPDIR/flaky.count")" -eq 5 ]
  [[ "$output" == *"failed after 5 attempts"* ]]
}

@test "retry rejects a missing command, bad counts and unknown flags" {
  run_ra retry --attempts 5 --delay 0
  [ "$status" -eq 2 ]
  run_ra retry --attempts 0 --delay 0 -- true
  [ "$status" -eq 2 ]
  run_ra retry --attempts 5 --delay -1 -- true
  [ "$status" -eq 2 ]
  run_ra retry --attempts 5 --bogus 1 -- true
  [ "$status" -eq 2 ]
  run_ra retry --attempts
  [ "$status" -eq 2 ]
}
