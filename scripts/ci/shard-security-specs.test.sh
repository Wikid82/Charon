#!/usr/bin/env bash
# Self-test for scripts/ci/shard-security-specs.sh.
# Run: bash scripts/ci/shard-security-specs.test.sh
set -euo pipefail

here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
repo="$(cd "$here/../.." && pwd)"
script="$here/shard-security-specs.sh"
work="$(mktemp -d)"
trap 'rm -rf "$work"' EXIT
export LC_ALL=C

passed=0
failed=0

check() {
  local name="$1"
  shift
  if "$@"; then
    passed=$((passed + 1))
    echo "ok   - $name"
  else
    failed=$((failed + 1))
    echo "FAIL - $name"
  fi
}

# Runs the script expecting a non-zero exit whose output contains the given text.
expect_failure() {
  local needle="$1" out
  shift
  if out="$("$@" 2>&1)"; then
    echo "expected failure, got success: $*" >&2
    return 1
  fi
  grep -qF -- "$needle" <<<"$out" || {
    echo "failure output did not contain '$needle': $out" >&2
    return 1
  }
}

expect_success() {
  "$@" >/dev/null 2>&1
}

# Fixture tree with two specs and a manifest that covers them, optionally with a line tweak.
make_fixture() {
  local root="$1"
  mkdir -p "$root/tests/security-enforcement" "$root/tests/security"
  printf "test('one', async () => {});\ntest('two', async () => {});\n" >"$root/tests/security-enforcement/a.spec.ts"
  printf "test('only', async () => {});\n" >"$root/tests/security/b.spec.ts"
  printf '1 balanced 2 tests/security-enforcement/a.spec.ts\n2 balanced 1 tests/security/b.spec.ts\n' >"$root/manifest.txt"
}

fixture_run() {
  local root="$1" shard="$2" total="$3"
  SECURITY_SPECS_ROOT="$root" SECURITY_SHARD_MANIFEST="$root/manifest.txt" bash "$script" "$shard" "$total"
}

# 1. The committed manifest covers every real spec exactly once across three shards.
real_union_is_exact() {
  local discovered union
  discovered="$(cd "$repo" && find tests/security-enforcement tests/security -type f \( -name '*.spec.ts' -o -name '*.spec.js' \) | sort)"
  union="$(for s in 1 2 3; do bash "$script" "$s" 3; done | sort)"
  [[ "$discovered" == "$union" ]] || return 1
  [[ -z "$(uniq -d <<<"$union")" ]]
}
check "committed manifest assigns every spec exactly once (3 shards)" real_union_is_exact

# 2. Each real shard is non-empty and the report runs.
check "report succeeds on the committed manifest" expect_success bash "$script" --report

# 3. Fixture: a valid manifest emits the expected lists.
make_fixture "$work/ok"
ok_lists() {
  [[ "$(fixture_run "$work/ok" 1 2)" == "tests/security-enforcement/a.spec.ts" ]] &&
    [[ "$(fixture_run "$work/ok" 2 2)" == "tests/security/b.spec.ts" ]]
}
check "valid fixture manifest emits per-shard lists" ok_lists

# 4. A spec missing from the manifest fails loudly.
make_fixture "$work/unlisted"
printf "test('new', async () => {});\n" >"$work/unlisted/tests/security/new.spec.ts"
check "unlisted spec fails the run" expect_failure "not assigned to a shard" fixture_run "$work/unlisted" 1 2

# 5. A manifest entry for a deleted spec fails loudly.
make_fixture "$work/stale"
printf '2 balanced 1 tests/security/gone.spec.ts\n' >>"$work/stale/manifest.txt"
check "stale manifest entry fails the run" expect_failure "do not exist" fixture_run "$work/stale" 1 2

# 6. A spec listed twice fails loudly.
make_fixture "$work/dup"
printf '2 balanced 2 tests/security-enforcement/a.spec.ts\n' >>"$work/dup/manifest.txt"
check "duplicate manifest entry fails the run" expect_failure "more than once" fixture_run "$work/dup" 1 2

# 7. Pinned entries split across shards fail loudly.
make_fixture "$work/split"
printf '1 pinned 2 tests/security-enforcement/a.spec.ts\n2 pinned 1 tests/security/b.spec.ts\n' >"$work/split/manifest.txt"
check "split pinned chain fails the run" expect_failure "split across shards" fixture_run "$work/split" 1 2

# 8. A malformed line fails loudly.
make_fixture "$work/malformed"
printf '2 balanced tests/security/b.spec.ts\n' >"$work/malformed/manifest.txt"
check "malformed manifest line fails the run" expect_failure "malformed manifest line" fixture_run "$work/malformed" 1 2

# 9. Requesting a shard that the manifest leaves empty fails loudly.
make_fixture "$work/empty"
check "empty shard fails the run" expect_failure "has no specs" fixture_run "$work/empty" 1 3

# 10. Out-of-range shard index is rejected.
check "shard index above total is rejected" expect_failure "outside 1..2" fixture_run "$work/ok" 3 2

# 11. A generated manifest for the real tree passes validation and keeps the chain together.
generated="$work/generated.txt"
bash "$script" --generate 3 >"$generated"
generated_is_valid() {
  SECURITY_SHARD_MANIFEST="$generated" bash "$script" 1 3 >/dev/null &&
    SECURITY_SHARD_MANIFEST="$generated" bash "$script" 2 3 >/dev/null &&
    SECURITY_SHARD_MANIFEST="$generated" bash "$script" 3 3 >/dev/null
}
check "generated manifest validates against the real tree" generated_is_valid

# 12. The break-glass chain members all land in one shard.
chain_in_one_shard() {
  local shards
  shards="$(awk '$2 == "pinned" {print $1}' "$repo/scripts/ci/security-shard-manifest.txt" | sort -u)"
  [[ "$(wc -l <<<"$shards")" -eq 1 ]] &&
    grep -q "tests/security-enforcement/zzzz-break-glass-recovery.spec.ts" "$repo/scripts/ci/security-shard-manifest.txt"
}
check "break-glass chain is pinned to one shard" chain_in_one_shard

# Fixture helpers for the shard 1 pre-step cases. The generator needs the real pinned chain
# files to exist, so these copy the real security spec trees and add a fake pre-step spec.
copy_real_specs() {
  local root="$1"
  mkdir -p "$root/tests"
  cp -R "$repo/tests/security-enforcement" "$repo/tests/security" "$root/tests/"
}

# Writes a spec file at $1 with $2 top-level test() calls (0 writes an empty file).
make_spec() {
  local path="$1" count="$2" k
  mkdir -p "$(dirname "$path")"
  for ((k = 0; k < count; k++)); do
    printf "test('case %d', async () => {});\n" "$k"
  done >"$path"
}

# Writes the shard 1 pre-step spec with $2 top-level test() calls.
make_prestep() {
  make_spec "$1/tests/integration/multi-feature-workflows.spec.ts" "$2"
}

# Shrinks every spec in the tree to one test, so each pinned chain member weighs 1.
flatten_specs() {
  local f
  while IFS= read -r f; do
    make_spec "$f" 1
  done < <(find "$1/tests" -name '*.spec.ts')
}

generate_run() {
  SECURITY_SPECS_ROOT="$1" bash "$script" --generate "$2"
}

report_run() {
  SECURITY_SPECS_ROOT="$1" SECURITY_SHARD_MANIFEST="$1/manifest.txt" bash "$script" --report
}

# 13. A pre-step seeds shard 1 so balanced specs stay off it. The real tree cannot show this
# (its pinned chain already outweighs every other shard), so the fixture flattens the real
# specs to weight 1 and adds 12 heavy balanced specs. Without seeding, shard 1 takes one of
# them once shards 2 and 3 pass its chain weight. The fixture's free weight is about 180, so a
# 200-weight pre-step puts shard 1 out of reach of every balanced spec.
prestep_seeds_shard_1() {
  local root="$work/prestep-gen" baseline seeded k
  copy_real_specs "$root"
  flatten_specs "$root"
  for ((k = 1; k <= 12; k++)); do
    make_spec "$root/tests/security/extra-$k.spec.ts" 10
  done
  make_prestep "$root" 0 # empty file: weight_of floors at 1, so this is no seeding
  baseline="$(generate_run "$root" 3)"
  make_prestep "$root" 200
  seeded="$(generate_run "$root" 3)"
  grep -q '^1 balanced ' <<<"$baseline" || {
    echo "baseline generate put no balanced spec on shard 1; fixture does not discriminate" >&2
    return 1
  }
  ! grep -q '^1 balanced ' <<<"$seeded"
}
check "pre-step weight seeds shard 1 before balanced placement" prestep_seeds_shard_1

# 14. --report prints the pre-step line and the shard 1 total with the pre-step weight.
make_fixture "$work/report"
make_prestep "$work/report" 3
report_prints_prestep() {
  local out
  out="$(report_run "$work/report")"
  grep -qxF "shard 1: 1 specs, weight 2 (+3 pre-step)" <<<"$out" &&
    grep -qxF "shard 1 pre-step: +3 (tests/integration/multi-feature-workflows.spec.ts)" <<<"$out" &&
    grep -qxF "shard 2: 1 specs, weight 1" <<<"$out"
}
check "report prints the shard 1 pre-step line" report_prints_prestep

# 15. A missing pre-step spec fails generate loudly.
copy_real_specs "$work/no-prestep"
check "generate fails when a pre-step spec is missing" expect_failure "pre-step spec missing: tests/integration/multi-feature-workflows.spec.ts" generate_run "$work/no-prestep" 3

echo
echo "passed: $passed, failed: $failed"
[[ "$failed" -eq 0 ]]
