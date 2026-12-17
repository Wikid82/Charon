#!/usr/bin/env bats
#
# Tests for scripts/ci/verify-expr-lang-floor.sh (CVE-2025-68156). docker and go are stubs:
# the docker stub serves binaries from a per-test fixture directory and logs every call,
# and the go stub prints canned `go version -m` output keyed by binary name.

SCRIPT_REL="scripts/ci/verify-expr-lang-floor.sh"
DIGEST_REF="ghcr.io/styxworks/charon@sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

setup() {
  REPO_ROOT="$(cd "$BATS_TEST_DIRNAME/../.." && pwd)"
  SCRIPT="$REPO_ROOT/$SCRIPT_REL"
  STUBS="$BATS_TEST_TMPDIR/stubs"
  FIXTURES="$BATS_TEST_TMPDIR/fixtures"
  GO_OUTPUTS="$BATS_TEST_TMPDIR/go-outputs"
  export DOCKER_LOG="$BATS_TEST_TMPDIR/docker.log"
  export FIXTURES GO_OUTPUTS
  mkdir -p "$STUBS" "$FIXTURES" "$GO_OUTPUTS"
  : > "$DOCKER_LOG"

  cat > "$STUBS/docker" <<'STUB'
#!/usr/bin/env bash
echo "docker $*" >> "$DOCKER_LOG"
case "$1" in
  pull) [[ "${STUB_PULL_FAIL:-}" == 1 ]] && exit 1; exit 0 ;;
  create) [[ "${STUB_CREATE_FAIL:-}" == 1 ]] && exit 1; echo "cid-test"; exit 0 ;;
  cp)
    src="${2#*:}"
    name="$(basename "$src")"
    [[ -f "$FIXTURES/$name" ]] || { echo "Error: no such file $src" >&2; exit 1; }
    cp "$FIXTURES/$name" "$3"
    ;;
  rm) exit 0 ;;
  run) echo "docker run must never be called" >&2; exit 99 ;;
  *) exit 2 ;;
esac
STUB
  cat > "$STUBS/go" <<'STUB'
#!/usr/bin/env bash
[[ "$1" == version && "$2" == -m ]] || exit 2
name="$(basename "$3")"
[[ -f "$GO_OUTPUTS/$name" ]] || { echo "$3: no build info" >&2; exit 1; }
cat "$GO_OUTPUTS/$name"
STUB
  chmod +x "$STUBS/docker" "$STUBS/go"
  export PATH="$STUBS:$PATH"
  export DOCKER_BIN="$STUBS/docker" GO_BIN="$STUBS/go"

  # Default: every binary present, caddy without expr-lang, cscli and crowdsec at the floor.
  add_binary caddy
  add_binary crowdsec
  add_binary cscli
  go_dump caddy ""
  go_dump crowdsec "v1.17.8"
  go_dump cscli "v1.17.8"
}

# add_binary <name>: makes the binary available to the docker stub's cp.
add_binary() {
  echo "fixture for $1" > "$FIXTURES/$1"
}

# go_dump <name> <expr version> [replacement version]: canned `go version -m` output. An empty
# expr version omits the dep line. A replacement argument adds a `=>` line under the dep.
go_dump() {
  local name="$1" version="$2" replacement="${3:-}"
  {
    printf '%s: go1.25.1\n' "/usr/bin/$name"
    printf '\tpath\tgithub.com/example/app/cmd\n'
    printf '\tmod\tgithub.com/example/app\tv1.0.0\th1:mod\n'
    if [[ -n "$version" ]]; then
      printf '\tdep\tgithub.com/expr-lang/expr\t%s\th1:dep\n' "$version"
      if [[ -n "$replacement" ]]; then
        printf '\t=>\tgithub.com/expr-lang/expr\t%s\th1:repl\n' "$replacement"
      fi
    fi
    printf '\tdep\tgithub.com/other/thing\tv2.3.4\th1:other\n'
  } > "$GO_OUTPUTS/$name"
}

@test "passes when crowdsec and cscli embed a patched expr-lang and caddy omits it" {
  run bash "$SCRIPT" --image "$DIGEST_REF"
  [ "$status" -eq 0 ]
  [[ "$output" == *"CVE-2025-68156 floor check passed"* ]]
  [[ "$output" == *"does not embed github.com/expr-lang/expr; nothing to check"* ]]
}

@test "passes when caddy embeds exactly the floor version" {
  go_dump caddy "v1.17.7"
  run bash "$SCRIPT" --image "$DIGEST_REF"
  [ "$status" -eq 0 ]
  [[ "$output" == *"v1.17.7 (>= v1.17.7)"* ]]
}

@test "accepts a version above v1.17.x such as v1.18.0, which a v1.17-only pattern would reject" {
  go_dump cscli "v1.18.0"
  go_dump crowdsec "v1.18.0"
  run bash "$SCRIPT" --image "$DIGEST_REF"
  [ "$status" -eq 0 ]
}

@test "rejects a pre-release of the floor version" {
  go_dump cscli "v1.17.7-0.20250101000000-abcdef123456"
  run bash "$SCRIPT" --image "$DIGEST_REF"
  [ "$status" -ne 0 ]
  [[ "$output" == *"below the patched floor"* ]]
}

@test "rejects caddy that embeds a pre-release below the floor such as v1.17.0-6" {
  go_dump caddy "v1.17.0-6"
  run bash "$SCRIPT" --image "$DIGEST_REF"
  [ "$status" -ne 0 ]
  [[ "$output" == *"below the patched floor"* ]]
}

@test "rejects crowdsec embedding a version below the floor" {
  go_dump crowdsec "v1.17.6"
  run bash "$SCRIPT" --image "$DIGEST_REF"
  [ "$status" -ne 0 ]
  [[ "$output" == *"/usr/local/bin/crowdsec embeds"* ]]
}

@test "rejects cscli that does not embed expr-lang at all" {
  go_dump cscli ""
  run bash "$SCRIPT" --image "$DIGEST_REF"
  [ "$status" -ne 0 ]
  [[ "$output" == *"/usr/local/bin/cscli does not embed"* ]]
}

@test "rejects crowdsec that does not embed expr-lang at all" {
  go_dump crowdsec ""
  run bash "$SCRIPT" --image "$DIGEST_REF"
  [ "$status" -ne 0 ]
  [[ "$output" == *"/usr/local/bin/crowdsec does not embed"* ]]
}

@test "uses the version from a replace line when the dep line is replaced" {
  go_dump cscli "v1.16.0" "v1.17.8"
  run bash "$SCRIPT" --image "$DIGEST_REF"
  [ "$status" -eq 0 ]
  [[ "$output" == *"embeds github.com/expr-lang/expr v1.17.8"* ]]
}

@test "rejects a replace that points at an old version even when the dep line is new" {
  go_dump cscli "v1.17.8" "v1.17.2"
  run bash "$SCRIPT" --image "$DIGEST_REF"
  [ "$status" -ne 0 ]
  [[ "$output" == *"below the patched floor"* ]]
}

@test "rejects a replace to a local path because the version cannot be verified" {
  printf '%s: go1.25.1\n\tdep\tgithub.com/expr-lang/expr\tv1.17.8\th1:dep\n\t=>\t../local/expr\n' "/usr/local/bin/cscli" > "$GO_OUTPUTS/cscli"
  run bash "$SCRIPT" --image "$DIGEST_REF"
  [ "$status" -ne 0 ]
  [[ "$output" == *"local path"* ]]
}

@test "rejects an unparseable expr-lang version" {
  go_dump cscli "latest"
  run bash "$SCRIPT" --image "$DIGEST_REF"
  [ "$status" -ne 0 ]
  [[ "$output" == *"unparseable version"* ]]
}

@test "fails when a checked binary is not a Go binary" {
  rm -f "$GO_OUTPUTS/crowdsec"
  run bash "$SCRIPT" --image "$DIGEST_REF"
  [ "$status" -ne 0 ]
  [[ "$output" == *"is not a Go binary"* ]]
}

@test "fails when caddy is missing from the image" {
  rm -f "$FIXTURES/caddy"
  run bash "$SCRIPT" --image "$DIGEST_REF"
  [ "$status" -ne 0 ]
  [[ "$output" == *"could not copy /usr/bin/caddy"* ]]
}

@test "fails when cscli is missing from the image" {
  rm -f "$FIXTURES/cscli"
  run bash "$SCRIPT" --image "$DIGEST_REF"
  [ "$status" -ne 0 ]
  [[ "$output" == *"could not copy /usr/local/bin/cscli"* ]]
}

@test "fails when the image cannot be pulled" {
  STUB_PULL_FAIL=1 run bash "$SCRIPT" --image "$DIGEST_REF"
  [ "$status" -ne 0 ]
  [[ "$output" == *"could not pull"* ]]
}

@test "fails when the container cannot be created" {
  STUB_CREATE_FAIL=1 run bash "$SCRIPT" --image "$DIGEST_REF"
  [ "$status" -ne 0 ]
  [[ "$output" == *"could not create a container"* ]]
}

@test "fails when the Go toolchain is missing" {
  GO_BIN="$BATS_TEST_TMPDIR/no-such-go" run bash "$SCRIPT" --image "$DIGEST_REF"
  [ "$status" -ne 0 ]
  [[ "$output" == *"Go toolchain"* ]]
}

@test "requires an image referenced by digest" {
  run bash "$SCRIPT" --image "ghcr.io/styxworks/charon:latest"
  [ "$status" -ne 0 ]
  [[ "$output" == *"referenced by digest"* ]]
}

@test "requires the --image argument" {
  run bash "$SCRIPT"
  [ "$status" -eq 2 ]
  [[ "$output" == *"usage:"* ]]
}

@test "removes the container on success and on failure" {
  run bash "$SCRIPT" --image "$DIGEST_REF"
  [ "$status" -eq 0 ]
  grep -q '^docker rm -f cid-test$' "$DOCKER_LOG"

  : > "$DOCKER_LOG"
  go_dump cscli "v1.17.6"
  run bash "$SCRIPT" --image "$DIGEST_REF"
  [ "$status" -ne 0 ]
  grep -q '^docker rm -f cid-test$' "$DOCKER_LOG"
}

@test "never runs the image, so the entrypoint and application do not boot" {
  run bash "$SCRIPT" --image "$DIGEST_REF"
  [ "$status" -eq 0 ]
  ! grep -q '^docker run' "$DOCKER_LOG"
}

@test "pulls and creates by digest for linux/amd64" {
  run bash "$SCRIPT" --image "$DIGEST_REF"
  [ "$status" -eq 0 ]
  grep -q "^docker pull --platform linux/amd64 $DIGEST_REF\$" "$DOCKER_LOG"
  grep -q "^docker create --pull=never --platform linux/amd64 $DIGEST_REF\$" "$DOCKER_LOG"
}
