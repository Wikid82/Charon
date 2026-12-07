#!/usr/bin/env bats
#
# Covers scripts/ci/check-no-current-spec-refs.sh, the guard that rejects new
# citations of docs/plans/current_spec.md from code, tests and CI config. Each
# test builds an isolated throwaway git repo so the real tree never affects
# the result.

setup() {
  REPO_ROOT="$(cd "$BATS_TEST_DIRNAME/../.." && pwd)"
  SCRIPT_UNDER_TEST="$REPO_ROOT/scripts/ci/check-no-current-spec-refs.sh"

  TMPREPO="$(mktemp -d)"
  git -C "$TMPREPO" init -q
}

teardown() {
  rm -rf "$TMPREPO"
}

# write_file <relative-path> <content>: create a file inside the fake repo.
write_file() {
  mkdir -p "$TMPREPO/$(dirname "$1")"
  printf '%s\n' "$2" >"$TMPREPO/$1"
}

# guard <args...>: run the guard from the fake repo root. Files are staged first
# so `--all` (git ls-files) sees them.
guard() {
  (cd "$TMPREPO" && git add -A && bash "$SCRIPT_UNDER_TEST" "$@")
}

@test "--all passes when code cites only durable targets" {
  write_file backend/handler.go '// Behaviour pinned by PR #1340.'
  write_file tests/spec.ts ' * See docs/plans/archive/2026-09-23_redirection-hosts-1367_spec.md §5.'
  run guard --all
  [ "$status" -eq 0 ]
  [[ "$output" == *"passed"* ]]
}

@test "--all fails on a planted reference in backend code and names the replacement" {
  write_file backend/handler.go $'package x\n// see docs/plans/current_spec.md §3.1'
  run guard --all
  [ "$status" -eq 1 ]
  [[ "$output" == *"backend/handler.go:2"* ]]
  [[ "$output" == *"PR #1340"* ]]
  [[ "$output" == *"docs/plans/archive/"* ]]
}

@test "--all fails on references in test files and CI workflows" {
  write_file tests/example.spec.ts ' * @see docs/plans/current_spec.md'
  write_file .github/workflows/ci.yml '# See docs/plans/current_spec.md §4'
  run guard --all
  [ "$status" -eq 1 ]
  [[ "$output" == *"tests/example.spec.ts:1"* ]]
  [[ "$output" == *".github/workflows/ci.yml:1"* ]]
}

@test "catches a wrapped reference whose path is split across comment lines" {
  write_file scripts/tool.sh $'# See docs/plans/\n# current_spec.md for details'
  run guard --all
  [ "$status" -eq 1 ]
  [[ "$output" == *"scripts/tool.sh:2"* ]]
}

@test "--all ignores documentation, workflow-definition and excluded files" {
  write_file docs/plans/notes.md 'See docs/plans/current_spec.md'
  write_file CLAUDE.md 'Planning writes docs/plans/current_spec.md.'
  write_file .claude/agents/planning.md 'Write to docs/plans/current_spec.md.'
  write_file .github/instructions/subagent.instructions.md 'plan_file: "docs/plans/current_spec.md"'
  run guard --all
  [ "$status" -eq 0 ]
}

@test "does not flag archived spec file names or similarly named notes" {
  write_file backend/handler.go '// See docs/plans/archive/current_spec.backup-remote-s3-sftp_2026-07-13.md §3.2'
  write_file scripts/tool.sh '# notes live in docs/plans/current_spec_notes.md'
  run guard --all
  [ "$status" -eq 0 ]
}

@test "file arguments limit the check to the listed files" {
  write_file backend/bad.go '// docs/plans/current_spec.md'
  write_file backend/good.go '// PR #1340'
  run guard backend/good.go
  [ "$status" -eq 0 ]
  run guard backend/bad.go
  [ "$status" -eq 1 ]
  [[ "$output" == *"backend/bad.go:1"* ]]
}

@test "excluded paths passed as arguments are skipped" {
  write_file CLAUDE.md 'docs/plans/current_spec.md'
  run guard CLAUDE.md
  [ "$status" -eq 0 ]
}

@test "binary files are ignored" {
  printf 'docs/plans/current_spec.md\0binary' >"$TMPREPO/blob.dat"
  run guard blob.dat
  [ "$status" -eq 0 ]
}

@test "prints usage and exits 2 when called without arguments" {
  run bash "$SCRIPT_UNDER_TEST"
  [ "$status" -eq 2 ]
  [[ "$output" == *"usage:"* ]]
}
