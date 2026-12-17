#!/usr/bin/env bats
#
# Covers scripts/ci/check-legacy-owner-refs.sh, the guard that rejects live
# references to the legacy wikid82 owner outside the allowlist. Each test builds
# an isolated throwaway git repo (with its own allowlist) so the real tree never
# affects the result.

setup() {
  REPO_ROOT="$(cd "$BATS_TEST_DIRNAME/../.." && pwd)"
  SCRIPT_UNDER_TEST="$REPO_ROOT/scripts/ci/check-legacy-owner-refs.sh"

  TMPREPO="$(mktemp -d)"
  git -C "$TMPREPO" init -q
  mkdir -p "$TMPREPO/scripts/ci"
  : >"$TMPREPO/scripts/ci/legacy-owner-refs.allowlist"
}

teardown() {
  rm -rf "$TMPREPO"
}

# write_file <relative-path> <content>: create a file inside the fake repo.
write_file() {
  mkdir -p "$TMPREPO/$(dirname "$1")"
  printf '%s\n' "$2" >"$TMPREPO/$1"
}

# allow <path-glob> <text>: append one allowlist entry to the fake repo.
allow() {
  printf '%s :: %s\n' "$1" "$2" >>"$TMPREPO/scripts/ci/legacy-owner-refs.allowlist"
}

# guard <args...>: run the guard from the fake repo root. Files are staged first
# so `--all` (git ls-files) sees them.
guard() {
  (cd "$TMPREPO" && git add -A && bash "$SCRIPT_UNDER_TEST" "$@")
}

@test "--all passes when no live file mentions the legacy owner" {
  write_file README.md 'Pull ghcr.io/styxworks/charon:latest'
  run guard --all
  [ "$status" -eq 0 ]
  [[ "$output" == *"passed"* ]]
}

@test "--all fails on a live reference and names the file and line" {
  write_file docs/install.md $'intro\ndocker pull ghcr.io/wikid82/charon:latest'
  run guard --all
  [ "$status" -eq 1 ]
  [[ "$output" == *"docs/install.md:2"* ]]
  [[ "$output" == *"::error file=docs/install.md,line=2::"* ]]
}

@test "matching is case-insensitive so Wikid82/Charon is caught" {
  write_file .github/FUNDING.yml 'github: Wikid82'
  run guard --all
  [ "$status" -eq 1 ]
  [[ "$output" == *".github/FUNDING.yml:1"* ]]
}

@test "an allowlisted line passes" {
  write_file .github/FUNDING.yml 'github: Wikid82'
  allow .github/FUNDING.yml 'github: Wikid82'
  run guard --all
  [ "$status" -eq 0 ]
}

@test "a new reference in an allowlisted file still fails on its own line" {
  write_file README.md $'Sponsor: https://github.com/sponsors/Wikid82\nPull ghcr.io/wikid82/charon:latest'
  allow README.md 'https://github.com/sponsors/Wikid82'
  run guard --all
  [ "$status" -eq 1 ]
  [[ "$output" == *"README.md:2"* ]]
  [[ "$output" != *"README.md:1"* ]]
}

@test "an allowlist entry does not cover the same text in another file" {
  write_file docs/a.md 'github: Wikid82'
  write_file docs/b.md 'github: Wikid82'
  allow docs/a.md 'github: Wikid82'
  run guard --all
  [ "$status" -eq 1 ]
  [[ "$output" == *"docs/b.md:1"* ]]
  [[ "$output" != *"docs/a.md:1"* ]]
}

@test "a glob entry covers the matching files" {
  write_file frontend/src/locales/de/translation.json '  "imageMoveNotice": "Charon ist umgezogen. wikid82"'
  write_file frontend/src/locales/fr/translation.json '  "imageMoveNotice": "Charon a déménagé. wikid82"'
  allow 'frontend/src/locales/*/translation.json' '"imageMoveNotice": "'
  run guard --all
  [ "$status" -eq 0 ]
}

@test "historical records are excluded by path" {
  write_file CHANGELOG.md 'wikid82/charon:1.0.0'
  write_file docs/plans/archive/old-spec.md 'wikid82/charon'
  write_file docs/reports/qa.md 'wikid82/charon'
  write_file docs/implementation/notes.md 'wikid82/charon'
  write_file docs/issues/12.md 'wikid82/charon'
  write_file docs/security/vulnerability-analysis-2025.md 'wikid82/charon'
  write_file docs/guides/archive/old.md 'wikid82/charon'
  run guard --all
  [ "$status" -eq 0 ]
}

@test "the guard and its own test are excluded from scanning" {
  write_file scripts/ci/check-legacy-owner-refs.sh 'PATTERN=wikid82'
  write_file scripts/tests/check-legacy-owner-refs.bats 'wikid82'
  run guard --all
  [ "$status" -eq 0 ]
}

@test "--all fails on a stale allowlist entry whose reference is gone" {
  write_file README.md 'Pull ghcr.io/styxworks/charon:latest'
  allow README.md 'https://github.com/sponsors/Wikid82'
  run guard --all
  [ "$status" -eq 1 ]
  [[ "$output" == *"stale legacy owner allowlist entry"* ]]
  [[ "$output" == *"README.md :: https://github.com/sponsors/Wikid82"* ]]
}

@test "explicit file arguments check only those files and skip the stale check" {
  write_file docs/a.md 'wikid82/charon'
  write_file docs/b.md 'clean'
  allow docs/unused.md 'never matches'
  run guard docs/b.md
  [ "$status" -eq 0 ]
  run guard docs/a.md
  [ "$status" -eq 1 ]
  [[ "$output" == *"docs/a.md:1"* ]]
}

@test "a malformed allowlist entry is a usage error" {
  write_file README.md 'clean'
  printf '%s\n' 'README.md no separator here' >>"$TMPREPO/scripts/ci/legacy-owner-refs.allowlist"
  run guard --all
  [ "$status" -eq 2 ]
  [[ "$output" == *"malformed allowlist entry"* ]]
}

@test "a missing allowlist is a usage error" {
  rm -f "$TMPREPO/scripts/ci/legacy-owner-refs.allowlist"
  write_file README.md 'clean'
  run guard --all
  [ "$status" -eq 2 ]
  [[ "$output" == *"allowlist not found"* ]]
}

@test "no arguments prints usage and exits 2" {
  run guard
  [ "$status" -eq 2 ]
  [[ "$output" == *"usage:"* ]]
}
