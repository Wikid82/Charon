#!/usr/bin/env bats
#
# Guard for GitHub issue #2177: no `${{ }}` expression may appear inside a `run:`
# block. Expressions are interpolated into the script text before bash runs, so a
# value that contains quotes or `$()` becomes code. Passing the value through the
# step's `env:` keeps it as data. Comments inside a run block count too, so they
# cannot drift back in.
#
# The extractor is a small awk pass over the raw YAML (no yq in CI). It treats a
# `run:` key as starting a block that continues over more-indented or blank lines.

setup() {
  REPO_ROOT="$(cd "$BATS_TEST_DIRNAME/../.." && pwd)"
  EXTRACTOR="$BATS_TEST_TMPDIR/run-expressions.awk"
  cat > "$EXTRACTOR" <<'AWK'
# Prints "<line number>: <text>" for every line of a run block that contains "${{".
{
  line = $0
  if (inrun) {
    if (line ~ /^[ \t]*$/) {
      if (line ~ /\$\{\{/) print NR": "line
      next
    }
    match(line, /^ */)
    if (RLENGTH > runind) {
      if (line ~ /\$\{\{/) print NR": "line
      next
    }
    inrun = 0
  }
  if (line ~ /^ *run:/) {
    pre = line
    sub(/run:.*/, "", pre)
    runind = length(pre)
    inrun = 1
    if (line ~ /\$\{\{/) print NR": "line
  }
}
AWK
}

# run_expressions <file>: the offending lines, empty when the file is clean.
run_expressions() {
  awk -f "$EXTRACTOR" "$1"
}

@test "the extractor flags expressions inside run blocks, including comments and single-line runs" {
  fixture="$BATS_TEST_TMPDIR/fixture.yml"
  cat > "$fixture" <<'YAML'
steps:
  - name: Bad block
    env:
      SAFE: ${{ github.sha }}
    run: |
      echo "${{ github.actor }}"

      # ${{ steps.x.outputs.y }} in a comment
      echo done
  - name: Bad single line
    run: echo "${{ github.ref }}"
  - name: Clean
    run: |
      echo "$SAFE"
YAML
  run run_expressions "$fixture"
  [ "$status" -eq 0 ]
  [ "${#lines[@]}" -eq 3 ]
  [[ "${lines[0]}" == "6: "* ]]
  [[ "${lines[1]}" == "8: "* ]]
  [[ "${lines[2]}" == "11: "* ]]
}

@test "docker-build.yml has no expression inside any run block" {
  run run_expressions "$REPO_ROOT/.github/workflows/docker-build.yml"
  [ -z "$output" ]
}

@test "nightly-build.yml has no expression inside any run block" {
  run run_expressions "$REPO_ROOT/.github/workflows/nightly-build.yml"
  [ -z "$output" ]
}

@test "credit-contributors.yml has no expression inside any run block" {
  run run_expressions "$REPO_ROOT/.github/workflows/credit-contributors.yml"
  [ -z "$output" ]
}
