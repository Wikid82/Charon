#!/usr/bin/env bats
#
# scripts/ci/supply-chain-binding.sh: binds a tag's current image to the build that
# triggered the verification, using the OCI revision label. `docker` is a stub on PATH.

setup() {
  REPO_ROOT="$(cd "$BATS_TEST_DIRNAME/../.." && pwd)"
  SCRIPT="$REPO_ROOT/scripts/ci/supply-chain-binding.sh"
  STUB_DIR="$BATS_TEST_TMPDIR/stubs"
  mkdir -p "$STUB_DIR/bin"
  PATH="$STUB_DIR/bin:$PATH"
  export STUB_DIR
  IMAGE="ghcr.io/styxworks/charon@sha256:$(printf 'c%.0s' {1..64})"
  SHA_A="$(printf 'a%.0s' {1..40})"
  SHA_B="$(printf 'b%.0s' {1..40})"
  # docker pull succeeds; docker inspect prints the label file's contents.
  cat > "$STUB_DIR/bin/docker" <<'STUB'
#!/usr/bin/env bash
case "$1" in
  pull) [[ -z "${DOCKER_PULL_FAIL:-}" ]] || { echo "pull denied" >&2; exit 1; }; exit 0 ;;
  inspect) cat "$STUB_DIR/label" ;;
  *) exit 1 ;;
esac
STUB
  chmod +x "$STUB_DIR/bin/docker"
  printf '%s\n' "$SHA_A" > "$STUB_DIR/label"
}

run_bind() {
  run bash "$SCRIPT" "$@"
}

@test "image-revision prints the revision label of the image" {
  run bash "$SCRIPT" image-revision --image "$IMAGE"
  [ "$status" -eq 0 ]
  [ "$output" = "$SHA_A" ]
}

@test "image-revision fails when the label is missing" {
  printf '<no value>\n' > "$STUB_DIR/label"
  run bash "$SCRIPT" image-revision --image "$IMAGE"
  [ "$status" -eq 1 ]
  [[ "$output" == *"no org.opencontainers.image.revision label"* ]]
}

@test "image-revision fails when the image cannot be pulled" {
  DOCKER_PULL_FAIL=1 run bash "$SCRIPT" image-revision --image "$IMAGE"
  [ "$status" -eq 1 ]
}

@test "bind-check reports match when the label equals the triggering commit" {
  run_bind bind-check --image "$IMAGE" --expected-sha "$SHA_A"
  [ "$status" -eq 0 ]
  [ "$output" = "match" ]
}

@test "bind-check reports the actual revision when a newer build owns the tag" {
  run_bind bind-check --image "$IMAGE" --expected-sha "$SHA_B"
  [ "$status" -eq 0 ]
  [ "$output" = "mismatch:$SHA_A" ]
}

@test "bind-check propagates a label or pull failure instead of reporting a result" {
  printf '<no value>\n' > "$STUB_DIR/label"
  run_bind bind-check --image "$IMAGE" --expected-sha "$SHA_A"
  [ "$status" -eq 1 ]
  [[ "$output" != *match* ]]
}

@test "bind-check rejects a malformed expected SHA and a missing image" {
  run_bind bind-check --image "$IMAGE" --expected-sha "not-a-sha"
  [ "$status" -eq 2 ]
  run_bind bind-check --expected-sha "$SHA_A"
  [ "$status" -eq 2 ]
}

@test "unknown subcommands and flags exit 2" {
  run_bind frobnicate
  [ "$status" -eq 2 ]
  run_bind image-revision --image "$IMAGE" --bogus x
  [ "$status" -eq 2 ]
}
