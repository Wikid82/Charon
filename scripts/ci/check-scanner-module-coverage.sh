#!/usr/bin/env bash
# Guard: every Go workspace module listed in go.work must be covered by each
# Go scanner that the CI workflow and the local tooling rely on. Without this
# check a new go.work member (for example plugins/powerdns) can be silently
# skipped by one scanner while every other scanner reports green.
#
# Checks, per module `m` returned by go_work_modules:
#   1. quality-checks.yml has a golangci-lint step with `working-directory: m`.
#   2. The Makefile has a lint-* target whose docker invocation uses `-w /app/m`.
#   3. semgrep-scan.sh default TARGETS contains `m` or its top-level component.
#   4. Only `backend` may depend on gorm.io/ (the GORM scan covers backend only).
#
# Checks run once (not per module):
#   5. golangci-lint-fast.sh and codeql-go-scan.sh source
#      scripts/lib/go-work-modules.sh, so their module list comes from go.work.
#
# Usage: check-scanner-module-coverage.sh [repo-root]
#   repo-root defaults to the git repository top level.
set -euo pipefail

usage() {
  # Print the leading comment block (everything after the shebang).
  awk 'NR > 1 && /^#/ { sub(/^# ?/, ""); print; next } NR > 1 { exit }' "$0"
}

case "${1:-}" in
  -h | --help)
    usage
    exit 0
    ;;
esac

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
# shellcheck source=../lib/go-work-modules.sh
source "${SCRIPT_DIR}/../lib/go-work-modules.sh"

REPO_ROOT="${1:-$(git rev-parse --show-toplevel)}"
cd "$REPO_ROOT"

WORKFLOW=".github/workflows/quality-checks.yml"
MAKEFILE="Makefile"
SEMGREP_SCRIPT="scripts/pre-commit-hooks/semgrep-scan.sh"
GOLANGCI_FAST_SCRIPT="scripts/pre-commit-hooks/golangci-lint-fast.sh"
CODEQL_GO_SCRIPT="scripts/pre-commit-hooks/codeql-go-scan.sh"
GORM_OWNER_MODULE="backend"

FAILURES=0

# report <message>: emit a GitHub Actions error annotation and count the failure.
report() {
  echo "::error title=Scanner module coverage::$1"
  FAILURES=$((FAILURES + 1))
}

# has_golangci_step <module>: true when a golangci-lint-action step in the CI
# workflow sets `working-directory: <module>`. The window is the step block,
# which ends at the next `- name:` header.
has_golangci_step() {
  awk -v want="working-directory: $1" '
    /^[[:space:]]*- name:/ { in_lint = 0 }
    /step-security\/golangci-lint-action/ { in_lint = 1; next }
    in_lint {
      line = $0
      sub(/^[[:space:]]+/, "", line)
      if (line == want) found = 1
    }
    END { exit !found }
  ' "$WORKFLOW"
}

# has_lint_target_for <module>: true when a lint-* Makefile target runs a
# docker container with `-w /app/<module>`. Recipe lines belong to the most
# recent non-indented target header.
has_lint_target_for() {
  awk -v needle="-w /app/$1 " '
    /^[A-Za-z0-9_.-]+[[:space:]]*:/ { in_lint = ($0 ~ /^lint[A-Za-z0-9_-]*[[:space:]]*:/); next }
    in_lint && index($0, needle) { found = 1 }
    END { exit !found }
  ' "$MAKEFILE"
}

# semgrep_default_targets: prints the default TARGETS=( ... ) list, skipping
# the "$@" override assignment.
semgrep_default_targets() {
  grep -E '^[[:space:]]*TARGETS=\([^"$)]' "$SEMGREP_SCRIPT" | head -n 1 |
    sed -E 's/^[[:space:]]*TARGETS=\(//; s/\).*$//'
}

# semgrep_covers <module>: true when a default TARGETS entry is the module or
# its top-level directory component.
semgrep_covers() {
  local targets tok
  targets="$(semgrep_default_targets)"
  for tok in $targets; do
    tok="${tok%/}"
    if [[ "$tok" == "$1" || "$tok" == "${1%%/*}" ]]; then
      return 0
    fi
  done
  return 1
}

# --- Required files ---
for required in "$WORKFLOW" "$MAKEFILE" "$SEMGREP_SCRIPT" "$GOLANGCI_FAST_SCRIPT" "$CODEQL_GO_SCRIPT"; do
  if [[ ! -f "$required" ]]; then
    report "Missing required file: $required"
  fi
done
if [[ "$FAILURES" -gt 0 ]]; then
  exit 1
fi

# --- Module list from go.work (single source of truth) ---
# An empty go.work `use` block makes go_work_modules fail (jq cannot iterate
# null), so an unreadable list and an empty list are reported together: either
# way there is nothing to verify, and passing silently would hide drift.
MODULES_RAW="$(go_work_modules "$REPO_ROOT" 2>/dev/null)" || MODULES_RAW=""
if [[ -z "$MODULES_RAW" ]]; then
  report "go.work lists no modules (or could not be read) at $REPO_ROOT/go.work; nothing to verify"
  exit 1
fi
mapfile -t MODULES <<<"$MODULES_RAW"

# --- Per-module checks ---
for module in "${MODULES[@]}"; do
  has_golangci_step "$module" || report "CI golangci-lint step (quality-checks.yml) does not cover $module"
  has_lint_target_for "$module" || report "Makefile lint-* target (docker -w /app/$module) does not cover $module"
  semgrep_covers "$module" || report "Semgrep default TARGETS ($SEMGREP_SCRIPT) does not cover $module"

  if [[ "$module" != "$GORM_OWNER_MODULE" && -f "$module/go.mod" ]] && grep -q 'gorm\.io/' "$module/go.mod"; then
    report "GORM scanner does not cover $module: gorm.io/ dependency found in $module/go.mod; extend scripts/scan-gorm-security.sh SCAN_DIR"
  fi
done

# --- Once-per-repo checks: pre-commit scanners must read the shared module list ---
for script in "$GOLANGCI_FAST_SCRIPT" "$CODEQL_GO_SCRIPT"; do
  grep -Eq '^[[:space:]]*source[[:space:]].*go-work-modules\.sh' "$script" ||
    report "$script does not cover go.work modules: must source scripts/lib/go-work-modules.sh"
done

if [[ "$FAILURES" -gt 0 ]]; then
  echo "Scanner module coverage check failed with $FAILURES finding(s)" >&2
  exit 1
fi

echo "Scanner module coverage check passed (${#MODULES[@]} go.work modules: ${MODULES[*]})"
