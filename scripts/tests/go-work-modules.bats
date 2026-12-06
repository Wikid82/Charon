#!/usr/bin/env bats
#
# Covers scripts/lib/go-work-modules.sh. The primary path uses the real
# `go work edit -json`; the fallback path runs with a PATH that has no `go`,
# so it exercises the awk parser that CI jobs without a Go toolchain use.

setup() {
  REPO_ROOT="$(cd "$BATS_TEST_DIRNAME/../.." && pwd)"
  LIB="$REPO_ROOT/scripts/lib/go-work-modules.sh"
  # shellcheck source=/dev/null
  source "$LIB"

  FIXTURE_ROOT="$BATS_TEST_TMPDIR/ws"
  mkdir -p "$FIXTURE_ROOT"

  # Shim PATH for the fallback tests: only what the awk parser needs, and no go.
  SHIM="$BATS_TEST_TMPDIR/shim"
  mkdir -p "$SHIM"
  ln -s "$(command -v awk)" "$SHIM/awk"
  ln -s "$(command -v sort)" "$SHIM/sort"
  BASH_BIN="$(command -v bash)"
}

write_gowork() {
  printf '%s\n' "$1" >"$FIXTURE_ROOT/go.work"
}

# Runs go_work_modules through a bash with no go on PATH (fallback parser).
run_fallback() {
  run env PATH="$SHIM" "$BASH_BIN" -c 'source "$1"; go_work_modules "$2"' _ "$LIB" "$FIXTURE_ROOT"
}

@test "block use form lists every module sorted without the leading ./" {
  write_gowork 'go 1.27.4

use (
	./plugins/powerdns
	./backend
	./agent
)'

  run go_work_modules "$FIXTURE_ROOT"

  [ "$status" -eq 0 ]
  [ "$output" = $'agent\nbackend\nplugins/powerdns' ]
}

@test "single-line use directive is parsed" {
  write_gowork 'go 1.27.4

use ./backend'

  run go_work_modules "$FIXTURE_ROOT"

  [ "$status" -eq 0 ]
  [ "$output" = "backend" ]
}

@test "defaults the root to the git repository top level" {
  write_gowork 'go 1.27.4

use (
	./backend
	./agent
)'
  git -C "$FIXTURE_ROOT" init -q

  cd "$FIXTURE_ROOT"
  run go_work_modules

  [ "$status" -eq 0 ]
  [ "$output" = $'agent\nbackend' ]
}

@test "fails when go.work is missing" {
  run go_work_modules "$BATS_TEST_TMPDIR/does-not-exist"

  [ "$status" -ne 0 ]
  [[ "$output" == *"no go.work"* ]]
}

@test "fallback parser (no go on PATH) handles the block use form" {
  write_gowork 'go 1.27.4

use (
	./plugins/powerdns
	./backend
	./agent
)'

  run_fallback

  [ "$status" -eq 0 ]
  [ "$output" = $'agent\nbackend\nplugins/powerdns' ]
}

@test "fallback parser (no go on PATH) handles the single-line use form" {
  write_gowork 'go 1.27.4

use ./backend'

  run_fallback

  [ "$status" -eq 0 ]
  [ "$output" = "backend" ]
}

@test "fallback parser ignores comments, blank lines and quoted paths" {
  write_gowork 'go 1.27.4

use (
	// the API server
	./backend // main module
	"./agent"

)'

  run_fallback

  [ "$status" -eq 0 ]
  [ "$output" = $'agent\nbackend' ]
}
