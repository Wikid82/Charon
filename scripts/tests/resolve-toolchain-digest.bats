#!/usr/bin/env bats
#
# scripts/ci/resolve-toolchain-digest.sh — registry tag -> manifest-list digest.
#
#   tag resolves to a valid digest      -> exit 0, digest on stdout
#   docker inspect fails (no such tag)  -> exit 1, empty stdout
#   manifest JSON has no digest         -> exit 1
#   digest is not a sha256 hex value    -> exit 1
#   wrong argument count / empty arg    -> exit 2

setup() {
  SCRIPT="$BATS_TEST_DIRNAME/../ci/resolve-toolchain-digest.sh"
  STUB_DIR="$(mktemp -d)"
  # Stub `docker` so no registry is touched. STUB_MODE picks the behaviour and
  # STUB_ARGS_FILE records the arguments for assertion.
  cat >"$STUB_DIR/docker" <<'EOF'
#!/usr/bin/env bash
echo "$*" >"$STUB_ARGS_FILE"
case "$STUB_MODE" in
  ok)        echo '{"mediaType":"application/vnd.oci.image.index.v1+json","digest":"sha256:0112e11136a3710318b19688259becbe56f814a088e05147efed24a6a0bb3602","size":1234}' ;;
  missing)   echo "ERROR: not found" >&2; exit 1 ;;
  nodigest)  echo '{"mediaType":"application/vnd.oci.image.index.v1+json"}' ;;
  baddigest) echo '{"digest":"sha256:nothex"}' ;;
esac
EOF
  chmod +x "$STUB_DIR/docker"
  export PATH="$STUB_DIR:$PATH"
  export STUB_ARGS_FILE="$STUB_DIR/args"
}

teardown() { rm -rf "$STUB_DIR"; }

@test "published tag: prints its digest and inspects <image>:<tag>" {
  export STUB_MODE=ok
  run bash "$SCRIPT" ghcr.io/styxworks/charon-toolchain caddy-crowdsec-5b61cefa8dba4099
  [ "$status" -eq 0 ]
  [ "$output" = "sha256:0112e11136a3710318b19688259becbe56f814a088e05147efed24a6a0bb3602" ]
  [[ "$(cat "$STUB_ARGS_FILE")" == "buildx imagetools inspect ghcr.io/styxworks/charon-toolchain:caddy-crowdsec-5b61cefa8dba4099 "* ]]
}

@test "unpublished tag: exit 1 with nothing on stdout" {
  export STUB_MODE=missing
  run bash "$SCRIPT" ghcr.io/styxworks/charon-toolchain caddy-crowdsec-deadbeefdeadbeef
  [ "$status" -eq 1 ]
  [ -z "$output" ]
}

@test "manifest without a digest: exit 1" {
  export STUB_MODE=nodigest
  run bash "$SCRIPT" ghcr.io/styxworks/charon-toolchain some-tag
  [ "$status" -eq 1 ]
  [ -z "$output" ]
}

@test "malformed digest: exit 1" {
  export STUB_MODE=baddigest
  run bash "$SCRIPT" ghcr.io/styxworks/charon-toolchain some-tag
  [ "$status" -eq 1 ]
  [ -z "$output" ]
}

@test "missing or empty arguments: usage error, exit 2" {
  export STUB_MODE=ok
  run bash "$SCRIPT" ghcr.io/styxworks/charon-toolchain
  [ "$status" -eq 2 ]
  run bash "$SCRIPT" "" some-tag
  [ "$status" -eq 2 ]
}
