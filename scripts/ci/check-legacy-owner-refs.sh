#!/usr/bin/env bash
# Rejects live references to the legacy `wikid82` owner (GitHub, GHCR and Docker
# Hub names) outside the allowlist in scripts/ci/legacy-owner-refs.allowlist.
# Charon moved to StyxWorks; the only legitimate remaining mentions are the
# personal sponsor links, the copyright line, the pre-move identity notes and the
# legacy alias plumbing. Historical records are excluded by path.
#
# Usage (run from the repository root):
#   scripts/ci/check-legacy-owner-refs.sh <file>...   check the given files
#   scripts/ci/check-legacy-owner-refs.sh --all        check every tracked file
#                                                      (also fails on stale
#                                                      allowlist entries)
#
# Exit status: 0 when clean, 1 when a reference is found or an entry is stale,
# 2 on usage or allowlist format error.
set -euo pipefail

# Matched case-insensitively, so `Wikid82/Charon` and `wikid82/charon` both count.
PATTERN='wikid82'
ALLOWLIST="${LEGACY_OWNER_ALLOWLIST:-scripts/ci/legacy-owner-refs.allowlist}"

# Historical records describe the past and must keep the old names. This guard
# and its test name the pattern to detect it, and the allowlist names it too.
is_excluded() {
  case "$1" in
    CHANGELOG.md | docs/implementation/* | docs/issues/* | docs/analysis/* | docs/superpowers/specs/* | docs/plans/* | docs/reports/*) return 0 ;;
    docs/security/vulnerability-analysis-*) return 0 ;;
    */archive/* | archive/*) return 0 ;;
    scripts/ci/check-legacy-owner-refs.sh | scripts/tests/check-legacy-owner-refs.bats) return 0 ;;
    scripts/ci/legacy-owner-refs.allowlist) return 0 ;;
  esac
  return 1
}

# Parallel arrays: allow_paths[i] is a glob, allow_texts[i] is literal text, and
# allow_used[i] records that the entry matched at least one live line.
allow_paths=()
allow_texts=()
allow_used=()

load_allowlist() {
  if [[ ! -f "$ALLOWLIST" ]]; then
    echo "legacy owner allowlist not found: ${ALLOWLIST}" >&2
    exit 2
  fi

  local line
  while IFS= read -r line || [[ -n "$line" ]]; do
    [[ -z "$line" || "$line" == \#* ]] && continue
    if [[ "$line" != *" :: "* ]]; then
      echo "malformed allowlist entry (expected '<path> :: <text>'): ${line}" >&2
      exit 2
    fi
    allow_paths+=("${line%% :: *}")
    allow_texts+=("${line#* :: }")
    allow_used+=(0)
  done <"$ALLOWLIST"
}

# is_allowed <file> <line-text>: true when an entry covers this exact line.
is_allowed() {
  local file="$1" text="$2" i
  for i in "${!allow_paths[@]}"; do
    # The path is a glob on purpose; the text is matched literally.
    # shellcheck disable=SC2053
    if [[ "$file" == ${allow_paths[$i]} && "$text" == *"${allow_texts[$i]}"* ]]; then
      allow_used[i]=1
      return 0
    fi
  done
  return 1
}

if [[ $# -eq 0 ]]; then
  echo "usage: $0 <file>... | --all" >&2
  exit 2
fi

load_allowlist

check_all=false
if [[ "$1" == "--all" ]]; then
  check_all=true
  mapfile -t candidates < <(git ls-files)
else
  candidates=("$@")
fi

violations=0
for file in "${candidates[@]}"; do
  is_excluded "$file" && continue
  [[ -f "$file" ]] || continue

  # grep -I skips binary files; no match (exit 1) is the normal clean case.
  while IFS= read -r hit; do
    line_no="${hit%%:*}"
    text="${hit#*:}"
    is_allowed "$file" "$text" && continue
    echo "::error file=${file},line=${line_no}::${file}:${line_no} references the legacy wikid82 owner outside the allowlist. Use styxworks instead. If the reference is intentionally kept (sponsor link, pre-move identity, migration notice), add an exact entry to scripts/ci/legacy-owner-refs.allowlist."
    echo "${file}:${line_no}: legacy wikid82 owner reference outside the allowlist."
    violations=$((violations + 1))
  done < <(grep -I -n -i -F -- "$PATTERN" "$file" || true)
done

# A stale entry means its reference is gone; keeping it would leave a hole for
# the next reference that happens to match the same text.
stale=0
if [[ "$check_all" == true ]]; then
  for i in "${!allow_paths[@]}"; do
    if [[ "${allow_used[i]}" -eq 0 ]]; then
      echo "::error::stale legacy owner allowlist entry (no live line matches, delete it): ${allow_paths[$i]} :: ${allow_texts[$i]}"
      echo "stale allowlist entry: ${allow_paths[$i]} :: ${allow_texts[$i]}"
      stale=$((stale + 1))
    fi
  done
fi

if [[ $violations -gt 0 || $stale -gt 0 ]]; then
  echo "legacy owner check failed: ${violations} reference(s) outside the allowlist, ${stale} stale allowlist entr(ies)." >&2
  exit 1
fi

echo "legacy owner check passed."
