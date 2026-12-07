#!/usr/bin/env bash
# Guard: every vulnerability suppression with a review date must still be
# current. Enforces the review dates recorded in:
#   - .grype.yaml          structured `expiry` field per ignore entry
#   - .trivyignore         `exp:` / `Review by:` labels in each comment block
#   - SECURITY.md          `review <date>` in each "## Known Vulnerabilities" entry
# and checks that audit-ci.json allowlists (root and frontend/) are readable.
# audit-ci.json carries no date, so it is reported as a notice only.
#
# Past-due or undated entries fail (exit 1). Entries due within WARN_DAYS
# emit a warning. Parse errors (malformed dates, unknown .trivyignore IDs,
# unreadable files) exit 2.
#
# Usage: check-suppression-expiry.sh [--root <dir>]
# Env:   TODAY=YYYY-MM-DD   override for tests (default: date -u +%F)
#        WARN_DAYS=N        warn for entries due within N days (default 14)
# Exit:  0 all entries current; 1 at least one entry past due or undated;
#        2 usage or parse error
set -euo pipefail

usage() {
  # Print the leading comment block (everything after the shebang).
  awk 'NR > 1 && /^#/ { sub(/^# ?/, ""); print; next } NR > 1 { exit }' "$0"
}

# die_usage <message>: parse or usage error, exit 2.
die_usage() {
  echo "ERROR: $1" >&2
  exit 2
}

ROOT=""
while (($#)); do
  case "$1" in
    -h | --help)
      usage
      exit 0
      ;;
    --root)
      [[ $# -ge 2 ]] || die_usage "--root requires a directory argument"
      ROOT="$2"
      shift 2
      ;;
    *)
      die_usage "unknown argument: $1 (see --help)"
      ;;
  esac
done

if [[ -z "$ROOT" ]]; then
  ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
fi

TODAY="${TODAY:-$(date -u +%F)}"
WARN_DAYS="${WARN_DAYS:-14}"

DATE_RE='^[0-9]{4}-[0-9]{2}-[0-9]{2}$'

is_strict_date() {
  [[ $1 =~ $DATE_RE ]]
}

is_strict_date "$TODAY" || die_usage "TODAY must be YYYY-MM-DD, got '$TODAY'"
[[ $WARN_DAYS =~ ^[0-9]+$ ]] || die_usage "WARN_DAYS must be a non-negative integer, got '$WARN_DAYS'"

WARN_LIMIT="$(date -u -d "$TODAY + $WARN_DAYS days" +%F)"

for tool in yq jq date; do
  command -v "$tool" >/dev/null 2>&1 || die_usage "$tool is required"
done

FAILURES=0
CHECKED=0

# report_error <title> <message>: GitHub Actions error annotation, counted as a failure.
report_error() {
  echo "::error title=$1::$2"
  FAILURES=$((FAILURES + 1))
}

# check_due <entry> <date>: classify one suppression entry against TODAY.
# An empty date is undated. Malformed dates exit 2. Must run in the main shell
# (not a command substitution) so die_usage terminates the script.
check_due() {
  local entry="$1" date="$2"
  CHECKED=$((CHECKED + 1))
  if [[ -z $date ]]; then
    report_error "Suppression review undated" \
      "$entry is undated; add a review date (expiry / exp: / Review by: / review <date>) per CLAUDE.md \"Vulnerability Suppression Hygiene\""
    return
  fi
  is_strict_date "$date" || die_usage "malformed review date '$date' for $entry (expected YYYY-MM-DD)"
  if [[ $date < $TODAY ]]; then
    report_error "Suppression review overdue" \
      "$entry review date $date has passed; re-verify per CLAUDE.md \"Vulnerability Suppression Hygiene\" and re-date or remove it"
  elif [[ $date < $WARN_LIMIT || $date == "$WARN_LIMIT" ]]; then
    echo "::warning title=Suppression review due soon::$entry review date $date is due within $WARN_DAYS days; re-verify per CLAUDE.md \"Vulnerability Suppression Hygiene\""
  fi
}

# yaml_to_json <file> <jq-filter>: YAML to JSON for the selected filter.
# Tries mikefarah syntax first, then kislyuk syntax (same order as
# scripts/security/codeql-findings-gate.sh).
yaml_to_json() {
  local file="$1" filter="$2" out
  if out="$(yq eval -o=json "$filter" "$file" 2>/dev/null)"; then
    printf '%s' "$out"
    return 0
  fi
  if out="$(yq -o=json "$filter" "$file" 2>/dev/null)"; then
    printf '%s' "$out"
    return 0
  fi
  if out="$(yq "$filter" "$file" 2>/dev/null)"; then
    printf '%s' "$out"
    return 0
  fi
  return 1
}

require_file() {
  [[ -f $1 ]] || die_usage "required file missing: $1"
}

check_grype() {
  local file="$ROOT/.grype.yaml" json rows vuln pkg expiry
  require_file "$file"
  json="$(yaml_to_json "$file" '.')" || die_usage "could not parse $file as YAML"
  rows="$(jq -r '(.ignore // [])[] | [(.vulnerability // "(no vulnerability)"), (.package.name // "any"), ((.expiry // "") | tostring)] | @tsv' <<<"$json")" \
    || die_usage "$file: ignore must be a list of mappings"
  while IFS=$'\t' read -r vuln pkg expiry; do
    [[ -n $vuln ]] || continue
    check_due ".grype.yaml: $vuln [$pkg]" "$expiry"
  done <<<"$rows"
}

# trivy_flush: check every vulnerability ID in the current block against the
# block's due date, then reset block state.
TRIVY_BLOCK_DUE=""
TRIVY_BLOCK_HAS_ENTRIES=0
TRIVY_BLOCK_VULNS=()

trivy_flush() {
  local item
  # Items are "<line>|<ID>"; IDs never contain whitespace or "|".
  for item in "${TRIVY_BLOCK_VULNS[@]}"; do
    check_due ".trivyignore:${item%%|*}: ${item#*|}" "$TRIVY_BLOCK_DUE"
  done
  TRIVY_BLOCK_DUE=""
  TRIVY_BLOCK_HAS_ENTRIES=0
  TRIVY_BLOCK_VULNS=()
}

# trivy_note_date <date>: keep the earliest label-anchored date in the block.
trivy_note_date() {
  local date="$1"
  is_strict_date "$date" || die_usage "malformed review date '$date' in .trivyignore (expected YYYY-MM-DD)"
  if [[ -z $TRIVY_BLOCK_DUE || $date < $TRIVY_BLOCK_DUE ]]; then
    TRIVY_BLOCK_DUE="$date"
  fi
}

check_trivyignore() {
  local file="$ROOT/.trivyignore" lineno=0 line trimmed
  local vuln_re='^(CVE-[0-9]{4}-[0-9]{4,}|GHSA(-[0-9a-z]{4}){3}|GO-[0-9]{4}-[0-9]{4,}|AVD-[A-Z]+-[0-9]+)$'
  require_file "$file"
  while IFS= read -r line || [[ -n $line ]]; do
    lineno=$((lineno + 1))
    # Strip leading and trailing whitespace (including CR).
    trimmed="${line#"${line%%[![:space:]]*}"}"
    trimmed="${trimmed%"${trimmed##*[![:space:]]}"}"

    if [[ -z $trimmed ]]; then
      trivy_flush
      continue
    fi

    if [[ $trimmed == \#* ]]; then
      # A new comment run after entry lines starts a new block.
      if ((TRIVY_BLOCK_HAS_ENTRIES)); then
        trivy_flush
      fi
      # Only the first date directly after each label counts; other dates on
      # the line (parentheticals, corrections) are ignored.
      if [[ $trimmed =~ ^#[[:space:]]*exp:[[:space:]]*([0-9]{4}-[0-9]{1,2}-[0-9]{1,2}) ]]; then
        trivy_note_date "${BASH_REMATCH[1]}"
      fi
      if [[ $trimmed =~ ^#[[:space:]]*[Rr]eview\ by:[[:space:]]*([0-9]{4}-[0-9]{1,2}-[0-9]{1,2}) ]]; then
        trivy_note_date "${BASH_REMATCH[1]}"
      fi
      continue
    fi

    TRIVY_BLOCK_HAS_ENTRIES=1
    if [[ $trimmed == */* ]]; then
      # Path entry (for example .cache/ or a key file): no review date required.
      continue
    fi
    if [[ $trimmed =~ $vuln_re ]]; then
      TRIVY_BLOCK_VULNS+=("$lineno|$trimmed")
      continue
    fi
    die_usage "unrecognized .trivyignore entry at line $lineno: $trimmed"
  done <"$file"
  trivy_flush
}

# security_flush: evaluate the pending "### " entry. A no-op when no entry is open.
SECURITY_HEADING=""
SECURITY_BODY=""
SECURITY_OPEN=0

security_flush() {
  local match token
  if ((SECURITY_OPEN)); then
    # First "review [by:] <date>" in the body. "Last reviewed:", "Reported:",
    # "Discovered:" and parenthetical dates never match because the date must
    # directly follow the review label.
    match="$(printf '%s' "$SECURITY_BODY" |
      grep -oiE '\breview([[:space:]]+by)?:?[[:space:]]+[0-9]{4}-[0-9]{1,2}-[0-9]{1,2}' | head -n 1)" || true
    token=""
    if [[ -n $match ]]; then
      token="${match##*[[:space:]]}"
    fi
    check_due "SECURITY.md: $SECURITY_HEADING" "$token"
  fi
  SECURITY_OPEN=0
  SECURITY_HEADING=""
  SECURITY_BODY=""
}

check_security_md() {
  local file="$ROOT/SECURITY.md" line local_heading in_section=0 found_section=0
  require_file "$file"
  while IFS= read -r line || [[ -n $line ]]; do
    # Level-2 heading: ends the current section. "###" never matches here
    # because the character after "##" must be whitespace.
    # Capture the heading text before security_flush: the date validator's
    # own =~ match overwrites BASH_REMATCH.
    if [[ $line =~ ^##[[:space:]]+(.*)$ ]]; then
      local_heading="${BASH_REMATCH[1]}"
      security_flush
      in_section=0
      if [[ $local_heading == "Known Vulnerabilities" ]]; then
        in_section=1
        found_section=1
      fi
      continue
    fi
    ((in_section)) || continue
    if [[ $line =~ ^###[[:space:]]+(.*)$ ]]; then
      local_heading="${BASH_REMATCH[1]}"
      security_flush
      SECURITY_HEADING="$local_heading"
      SECURITY_OPEN=1
      continue
    fi
    if ((SECURITY_OPEN)); then
      SECURITY_BODY+="$line"$'\n'
    fi
  done <"$file"
  security_flush
  ((found_section)) || die_usage "no '## Known Vulnerabilities' section in $file"
}

# check_audit_ci <file>: notice only; audit-ci allowlists carry no date.
check_audit_ci() {
  local file="$1" count
  require_file "$file"
  count="$(jq -r '(.allowlist // []) | length' "$file")" || die_usage "could not parse $file as JSON"
  if ((count > 0)); then
    echo "::notice title=audit-ci allowlist::${file#"$ROOT"/} has $count allowlisted advisories; no expiry field, so not date-checked"
  fi
}

check_grype
check_trivyignore
check_security_md
check_audit_ci "$ROOT/audit-ci.json"
check_audit_ci "$ROOT/frontend/audit-ci.json"

echo "Suppression expiry check (TODAY=$TODAY, WARN_DAYS=$WARN_DAYS): $CHECKED dated entries checked, $FAILURES failing."
if ((FAILURES > 0)); then
  exit 1
fi
exit 0
