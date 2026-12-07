#!/usr/bin/env bash
# Rejects citations of docs/plans/current_spec.md from code, tests, scripts and
# CI configuration. That file is overwritten for every feature, so a citation
# silently points at the wrong document once the next spec lands.
#
# Usage (run from the repository root):
#   scripts/ci/check-no-current-spec-refs.sh <file>...   check the given files
#   scripts/ci/check-no-current-spec-refs.sh --all        check every tracked file
#
# Exit status: 0 when clean, 1 when a reference is found, 2 on usage error.
set -euo pipefail

# Matches the file name even when a wrapped comment splits the directory
# ("docs/plans/" on one line, "current_spec.md" on the next).
PATTERN='current_spec\.md'

# Workflow definitions that create or consume the file are legitimate, as are
# the documentation trees themselves. This guard and its test are excluded
# because they must name the pattern to detect it.
is_excluded() {
  case "$1" in
    docs/* | docs-site/* | .claude/* | .agents/* | .github/agents/* | .github/instructions/*) return 0 ;;
    CLAUDE.md | GEMINI.md | ARCHITECTURE.md | .gitignore) return 0 ;;
    scripts/ci/check-no-current-spec-refs.sh | scripts/tests/check-no-current-spec-refs.bats) return 0 ;;
  esac
  return 1
}

if [[ $# -eq 0 ]]; then
  echo "usage: $0 <file>... | --all" >&2
  exit 2
fi

if [[ "$1" == "--all" ]]; then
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
    echo "::error file=${file},line=${line_no}::${file}:${line_no} cites docs/plans/current_spec.md, which is rewritten for every feature. Cite a durable target instead: a PR or issue number (e.g. 'PR #1340' or 'GitHub #1361'), or a specific archived spec under docs/plans/archive/. If neither exists, drop the citation and make the comment self-explanatory. See CLAUDE.md, 'Citing Plans and Specs'."
    echo "${file}:${line_no}: cites docs/plans/current_spec.md (rewritten per feature). Cite a PR/issue number or an archived spec under docs/plans/archive/ instead."
    violations=$((violations + 1))
  done < <(grep -I -n -E "$PATTERN" -- "$file" || true)
done

if [[ $violations -gt 0 ]]; then
  echo "current_spec citation check failed: ${violations} reference(s) found." >&2
  exit 1
fi

echo "current_spec citation check passed."
