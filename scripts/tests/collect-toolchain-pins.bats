#!/usr/bin/env bats
#
# scripts/ci/collect-toolchain-pins.sh: collects the charon-toolchain pins that registry
# pruning must keep. Runs against a throwaway git repository (no network). Remote refs are
# simulated with update-ref; the fetch step is skipped unless a test needs it.
# Pin lines on stdout are TAB separated: digest, tag, ref. Logs go to stderr with a
# "[collect-toolchain-pins]" prefix, which the pins() helper filters out.

setup() {
  PROJECT_ROOT="$(cd "$BATS_TEST_DIRNAME/../.." && pwd)"
  export PROJECT_ROOT
  REPO="$(mktemp -d)"
  export REPO
  export REPO_DIR="$REPO" TOOLCHAIN_PINS_SKIP_FETCH=1
  git -C "$REPO" init -q -b main
  git -C "$REPO" config user.email test@example.invalid
  git -C "$REPO" config user.name test
}

teardown() { rm -rf "$REPO"; }

run_collect() { run bash "$PROJECT_ROOT/scripts/ci/collect-toolchain-pins.sh"; }

# pins: the stdout pin lines of the last run.
pins() { echo "$output" | grep -v '^\[collect-toolchain-pins\]' || true; }

# hex64 N / hex16 N: digest and tag-suffix fixtures.
hex64() { printf '%064x' "$1"; }
hex16() { printf '%016x' "$1"; }

# write_pin DIGEST_N TAG_N: a Dockerfile with a well-formed toolchain pin.
write_pin() {
  cat > "$REPO/Dockerfile" <<PIN
FROM scratch
ARG CHARON_TOOLCHAIN_IMAGE=ghcr.io/styxworks/charon-toolchain
ARG CHARON_TOOLCHAIN_TAG=caddy-crowdsec-$(hex16 "$2")
ARG CHARON_TOOLCHAIN_DIGEST=sha256:$(hex64 "$1")
PIN
}

# snapshot: stages and commits the worktree; leaves the new commit at HEAD.
snapshot() {
  git -C "$REPO" add -A
  git -C "$REPO" commit -q --allow-empty -m "snapshot $RANDOM"
}

# remote_ref NAME: points refs/remotes/origin/NAME at HEAD, as a fetched remote branch.
remote_ref() { git -C "$REPO" update-ref "refs/remotes/origin/$1" HEAD; }

# base_refs: main and development and nightly and a bot branch, pinning digests 1, 2, 2, 3.
base_refs() {
  write_pin 1 101; snapshot; remote_ref main
  write_pin 2 102; snapshot; remote_ref development
  write_pin 2 102; snapshot; remote_ref nightly
  write_pin 3 103; snapshot; remote_ref bot/bump-toolchain-image-main
}

@test "collects pins from main, development, nightly, bot branches and release tags" {
  base_refs
  write_pin 4 104; snapshot; git -C "$REPO" tag v0.40.0
  run_collect
  [ "$status" -eq 0 ]
  [ "$(pins | grep -c .)" -eq 5 ]
  pins | grep -qF "$(printf 'sha256:%s\tcaddy-crowdsec-%s\trefs/remotes/origin/main' "$(hex64 1)" "$(hex16 101)")"
  pins | grep -qF "$(printf 'sha256:%s\tcaddy-crowdsec-%s\trefs/tags/v0.40.0' "$(hex64 4)" "$(hex16 104)")"
  pins | grep -qF "refs/remotes/origin/bot/bump-toolchain-image-main"
}

@test "a well-formed pin on any other remote branch is protected too" {
  base_refs
  write_pin 9 109; snapshot; remote_ref bot/update-geolite2-checksum
  write_pin 8 108; snapshot; remote_ref feature/something
  run_collect
  [ "$status" -eq 0 ]
  pins | grep -qF "$(printf 'sha256:%s\tcaddy-crowdsec-%s\trefs/remotes/origin/feature/something' "$(hex64 8)" "$(hex16 108)")"
  pins | grep -qF "refs/remotes/origin/bot/update-geolite2-checksum"
}

@test "a failed for-each-ref listing fails closed instead of being swallowed" {
  base_refs
  local real_git
  real_git=$(command -v git)
  mkdir -p "$BATS_TEST_TMPDIR/bin"
  cat > "$BATS_TEST_TMPDIR/bin/git" <<EOF
#!/usr/bin/env bash
for arg in "\$@"; do
  [[ "\$arg" == for-each-ref ]] && exit 1
done
exec "$real_git" "\$@"
EOF
  chmod +x "$BATS_TEST_TMPDIR/bin/git"
  export PATH="$BATS_TEST_TMPDIR/bin:$PATH"
  run_collect
  [ "$status" -eq 2 ]
  [ -z "$(pins)" ]
  [[ "$output" == *"git for-each-ref"*"failed"* ]]
}

@test "a remote branch with no toolchain reference is skipped" {
  base_refs
  printf 'FROM scratch\n' > "$REPO/Dockerfile"; snapshot; remote_ref feature/no-toolchain
  run_collect
  [ "$status" -eq 0 ]
  [[ "$output" == *"skipped refs/remotes/origin/feature/no-toolchain: no toolchain reference"* ]]
  [[ "$(pins)" != *"feature/no-toolchain"* ]]
}

@test "a remote branch whose toolchain pin is unreadable warns and protects every toolchain digest it mentions" {
  base_refs
  {
    printf 'FROM scratch\n'
    printf 'ARG CHARON_TOOLCHAIN_TAG=caddy-crowdsec-%s\n' "$(hex16 55)"
    printf 'ARG CHARON_TOOLCHAIN_DIGEST=sha256:%s\n' "$(hex64 55)"
    printf 'ARG CHARON_TOOLCHAIN_DIGEST=sha256:%s\n' "$(hex64 56)"
    printf '# base image sha256:%s is not the toolchain\n' "$(hex64 57)"
  } > "$REPO/Dockerfile"
  snapshot; remote_ref feature/broken-pin
  run_collect
  [ "$status" -eq 0 ]
  [[ "$output" == *"WARNING: refs/remotes/origin/feature/broken-pin: toolchain pin unreadable"* ]]
  pins | grep -qF "sha256:$(hex64 55)"
  pins | grep -qF "sha256:$(hex64 56)"
  [[ "$(pins)" != *"$(hex64 57)"* ]]
  pins | grep -qF "refs/remotes/origin/feature/broken-pin"
}

@test "a remote branch whose Dockerfile is unreadable is skipped with a warning, not fatal" {
  base_refs
  git -C "$REPO" checkout -q --orphan nodockerfile
  git -C "$REPO" rm -q -f Dockerfile 2>/dev/null || true
  snapshot; remote_ref feature/no-dockerfile
  run_collect
  [ "$status" -eq 0 ]
  [[ "$output" == *"skipped refs/remotes/origin/feature/no-dockerfile: no readable Dockerfile"* ]]
  [[ "$output" != *"toolchain pin unreadable"* ]]
}

@test "a release tag that never mentions the toolchain predates it and is skipped" {
  base_refs
  printf 'FROM scratch\n' > "$REPO/Dockerfile"; snapshot; git -C "$REPO" tag v0.1.0
  run_collect
  [ "$status" -eq 0 ]
  [[ "$(pins)" != *"refs/tags/v0.1.0"* ]]
  [[ "$output" == *"skipped refs/tags/v0.1.0: predates the toolchain image"* ]]
}

@test "a release tag that mentions the toolchain but has no digest pin fails closed" {
  base_refs
  printf 'FROM scratch\n# built from ghcr.io/styxworks/charon-toolchain\n' > "$REPO/Dockerfile"
  snapshot; git -C "$REPO" tag v0.40.0
  run_collect
  [ "$status" -eq 2 ]
  [[ "$output" == *"refs/tags/v0.40.0: toolchain pin missing or unparseable"* ]]
  [ -z "$(pins)" ]
}

@test "a missing expected ref fails closed" {
  write_pin 1 101; snapshot; remote_ref main
  write_pin 2 102; snapshot; remote_ref development
  write_pin 3 103; snapshot; remote_ref bot/bump-toolchain-image-main
  run_collect
  [ "$status" -eq 2 ]
  [[ "$output" == *"expected ref refs/remotes/origin/nightly is missing"* ]]
  [ -z "$(pins)" ]
}

@test "a malformed digest on an expected ref fails closed" {
  base_refs
  printf 'FROM scratch\nARG CHARON_TOOLCHAIN_TAG=caddy-crowdsec-%s\nARG CHARON_TOOLCHAIN_DIGEST=sha256:abc\n' \
    "$(hex16 101)" > "$REPO/Dockerfile"
  snapshot; remote_ref main
  run_collect
  [ "$status" -eq 2 ]
  [[ "$output" == *"refs/remotes/origin/main: toolchain pin missing or unparseable"* ]]
}

@test "two DIGEST lines fail closed (ambiguous pin)" {
  base_refs
  write_pin 1 101
  printf 'ARG CHARON_TOOLCHAIN_DIGEST=sha256:%s\n' "$(hex64 7)" >> "$REPO/Dockerfile"
  snapshot; remote_ref main
  run_collect
  [ "$status" -eq 2 ]
  [[ "$output" == *"refs/remotes/origin/main: toolchain pin missing or unparseable"* ]]
}

@test "a quoted digest is not a well-formed pin and fails closed" {
  base_refs
  write_pin 1 101
  sed -i 's/^ARG CHARON_TOOLCHAIN_DIGEST=\(.*\)$/ARG CHARON_TOOLCHAIN_DIGEST="\1"/' "$REPO/Dockerfile"
  snapshot; remote_ref main
  run_collect
  [ "$status" -eq 2 ]
  [[ "$output" == *"refs/remotes/origin/main: toolchain pin missing or unparseable"* ]]
}

@test "a bot branch without a pin fails closed" {
  base_refs
  printf 'FROM scratch\n' > "$REPO/Dockerfile"; snapshot; remote_ref bot/bump-toolchain-image-nightly
  run_collect
  [ "$status" -eq 2 ]
  [[ "$output" == *"refs/remotes/origin/bot/bump-toolchain-image-nightly: toolchain pin missing or unparseable"* ]]
}

@test "a shallow checkout fails closed" {
  base_refs
  shallow="$(mktemp -d)"
  git clone -q --depth 1 "file://$REPO" "$shallow/clone"
  REPO_DIR="$shallow/clone" run_collect
  rm -rf "$shallow"
  [ "$status" -eq 2 ]
  [[ "$output" == *"shallow"* ]]
}

@test "a failed fetch fails closed" {
  base_refs
  unset TOOLCHAIN_PINS_SKIP_FETCH
  TOOLCHAIN_PINS_REMOTE=no-such-remote run_collect
  [ "$status" -eq 2 ]
  [[ "$output" == *"git fetch from no-such-remote failed"* ]]
}
