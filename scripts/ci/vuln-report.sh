#!/usr/bin/env bash
# Reads the grype JSON report written by the vulnerability scan in
# .github/workflows/supply-chain-verify.yml and turns it into severity counts and
# markdown table rows for the job summary and the PR comment.
#
# A missing, malformed or unexpected report is an error. It must never be read as
# "zero vulnerabilities", which is what a silent fallback would report.
#
# Subcommands:
#   summarize --input <report.json>
#       Prints CRITICAL_VULNS=n, HIGH_VULNS=n, MEDIUM_VULNS=n, LOW_VULNS=n, one per
#       line, in the form written to GITHUB_ENV.
#   details --input <report.json> --severity <Critical|High|Medium|Low> --limit <n>
#       Prints one markdown table row per match of that severity, sorted by CVE/GHSA id.
#
# Exit status: 0 success, 1 the report is missing, not JSON, or has no matches array,
# 2 usage error.
set -euo pipefail

readonly SEVERITIES=(Critical High Medium Low)
readonly DESCRIPTION_MAX=80

die_usage() {
  echo "vuln-report: $*" >&2
  exit 2
}

fail() {
  echo "vuln-report: $*" >&2
  exit 1
}

# require_report <file>: the file must exist, parse as JSON and carry a matches array.
require_report() {
  local file="$1"
  [[ -f "$file" ]] || fail "report not found: ${file}"
  jq -e . "$file" >/dev/null 2>&1 || fail "report is not valid JSON: ${file}"
  jq -e '.matches | type == "array"' "$file" >/dev/null 2>&1 || fail "report has no matches array: ${file}"
}

cmd_summarize() {
  local input=""
  while (( $# > 0 )); do
    case "$1" in
      --input)
        (( $# >= 2 )) || die_usage "missing value for --input"
        input="$2"
        shift 2
        ;;
      *) die_usage "unknown argument: $1" ;;
    esac
  done
  [[ -n "$input" ]] || die_usage "summarize requires --input"

  require_report "$input"
  local severity key count
  for severity in "${SEVERITIES[@]}"; do
    count=$(jq --arg s "$severity" '[.matches[] | select(.vulnerability.severity == $s)] | length' "$input")
    key=$(printf '%s' "$severity" | tr '[:lower:]' '[:upper:]')
    echo "${key}_VULNS=${count}"
  done
}

cmd_details() {
  local input="" severity="" limit=""
  while (( $# > 0 )); do
    case "$1" in
      --input)
        (( $# >= 2 )) || die_usage "missing value for --input"
        input="$2"
        shift 2
        ;;
      --severity)
        (( $# >= 2 )) || die_usage "missing value for --severity"
        severity="$2"
        shift 2
        ;;
      --limit)
        (( $# >= 2 )) || die_usage "missing value for --limit"
        limit="$2"
        shift 2
        ;;
      *) die_usage "unknown argument: $1" ;;
    esac
  done
  [[ -n "$input" && -n "$severity" && -n "$limit" ]] || die_usage "details requires --input, --severity and --limit"

  local known=0 candidate
  for candidate in "${SEVERITIES[@]}"; do
    [[ "$candidate" == "$severity" ]] && known=1
  done
  (( known )) || die_usage "unknown severity: ${severity}"
  [[ "$limit" =~ ^[1-9][0-9]*$ ]] || die_usage "--limit must be a positive integer"

  require_report "$input"
  # Pipes and newlines would break the markdown table, so they are escaped here.
  jq -r --arg s "$severity" --argjson n "$limit" --argjson max "$DESCRIPTION_MAX" '
    def cell: gsub("\n"; " ") | gsub("\\|"; "\\|");
    [.matches[] | select(.vulnerability.severity == $s)]
    | sort_by(.vulnerability.id)
    | limit($n; .[])
    | "| \(.vulnerability.id | cell) | \(.artifact.name | cell) | \(.artifact.version | cell) | \((.vulnerability.fix.versions[0] // "No fix available") | cell) | \(((.vulnerability.description // "") | .[0:$max]) as $d | if $d == "" then "N/A" else $d | cell end) |"
  ' "$input"
}

main() {
  local subcommand="${1:-}"
  if (( $# > 0 )); then
    shift
  fi
  case "$subcommand" in
    summarize) cmd_summarize "$@" ;;
    details) cmd_details "$@" ;;
    *) die_usage "usage: vuln-report.sh summarize --input FILE | details --input FILE --severity SEV --limit N" ;;
  esac
}

main "$@"
