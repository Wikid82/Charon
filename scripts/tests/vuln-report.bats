#!/usr/bin/env bats
#
# scripts/ci/vuln-report.sh: turns the grype JSON report into severity counts and
# markdown table rows. A missing or malformed report must be an error, never zero.

setup() {
  REPO_ROOT="$(cd "$BATS_TEST_DIRNAME/../.." && pwd)"
  SCRIPT="$REPO_ROOT/scripts/ci/vuln-report.sh"
  REPORT="$BATS_TEST_TMPDIR/vuln-scan.json"
  cat > "$REPORT" <<'JSON'
{
  "matches": [
    {"vulnerability": {"id": "CVE-2026-0002", "severity": "High", "description": "Second | high issue with a pipe", "fix": {"versions": ["1.2.4"]}}, "artifact": {"name": "pkg-b", "version": "1.2.3"}},
    {"vulnerability": {"id": "CVE-2026-0001", "severity": "Critical", "description": "Critical one", "fix": {"versions": []}}, "artifact": {"name": "pkg-a", "version": "0.9.0"}},
    {"vulnerability": {"id": "CVE-2026-0003", "severity": "High", "description": "", "fix": {"versions": []}}, "artifact": {"name": "pkg-c", "version": "2.0.0"}},
    {"vulnerability": {"id": "CVE-2026-0004", "severity": "Medium", "description": "Medium one", "fix": {"versions": []}}, "artifact": {"name": "pkg-d", "version": "3.0.0"}},
    {"vulnerability": {"id": "CVE-2026-0005", "severity": "Negligible", "description": "Not counted", "fix": {"versions": []}}, "artifact": {"name": "pkg-e", "version": "4.0.0"}}
  ]
}
JSON
}

@test "summarize prints one key per severity with counts from the matches" {
  run "$SCRIPT" summarize --input "$REPORT"
  [ "$status" -eq 0 ]
  [ "${lines[0]}" = "CRITICAL_VULNS=1" ]
  [ "${lines[1]}" = "HIGH_VULNS=2" ]
  [ "${lines[2]}" = "MEDIUM_VULNS=1" ]
  [ "${lines[3]}" = "LOW_VULNS=0" ]
}

@test "summarize reports zero for an empty match list, which is a real result" {
  echo '{"matches": []}' > "$REPORT"
  run "$SCRIPT" summarize --input "$REPORT"
  [ "$status" -eq 0 ]
  [ "${lines[0]}" = "CRITICAL_VULNS=0" ]
}

@test "summarize fails when the report file is missing" {
  run "$SCRIPT" summarize --input "$BATS_TEST_TMPDIR/absent.json"
  [ "$status" -eq 1 ]
  [[ "$output" == *"report not found"* ]]
}

@test "summarize fails on invalid JSON instead of reporting zero" {
  echo 'not json' > "$REPORT"
  run "$SCRIPT" summarize --input "$REPORT"
  [ "$status" -eq 1 ]
  [[ "$output" == *"not valid JSON"* ]]
}

@test "summarize fails when the JSON has no matches array" {
  echo '{"descriptor": {}}' > "$REPORT"
  run "$SCRIPT" summarize --input "$REPORT"
  [ "$status" -eq 1 ]
  [[ "$output" == *"no matches array"* ]]
}

@test "details lists one severity sorted by id with the fix version or a placeholder" {
  run "$SCRIPT" details --input "$REPORT" --severity High --limit 20
  [ "$status" -eq 0 ]
  [ "${lines[0]}" = "| CVE-2026-0002 | pkg-b | 1.2.3 | 1.2.4 | Second \\| high issue with a pipe |" ]
  [ "${lines[1]}" = "| CVE-2026-0003 | pkg-c | 2.0.0 | No fix available | N/A |" ]
  [ "${#lines[@]}" -eq 2 ]
}

@test "details truncates long descriptions to 80 characters" {
  long=$(printf 'x%.0s' {1..120})
  jq --arg d "$long" '(.matches[] | select(.vulnerability.severity == "Critical") | .vulnerability.description) = $d' "$REPORT" > "$REPORT.tmp" && mv "$REPORT.tmp" "$REPORT"
  run "$SCRIPT" details --input "$REPORT" --severity Critical --limit 20
  [ "$status" -eq 0 ]
  [[ "${lines[0]}" == "| CVE-2026-0001 | pkg-a | 0.9.0 | No fix available | "*" |" ]]
  desc=$(printf "%s" "${lines[0]}" | cut -d "|" -f 6 | sed "s/^ //; s/ $//")
  [ "${#desc}" -eq 80 ]
}

@test "details honours the limit" {
  run "$SCRIPT" details --input "$REPORT" --severity High --limit 1
  [ "$status" -eq 0 ]
  [ "${#lines[@]}" -eq 1 ]
  [[ "${lines[0]}" == "| CVE-2026-0002 |"* ]]
}

@test "details fails when the report is missing or the severity is unknown" {
  run "$SCRIPT" details --input "$BATS_TEST_TMPDIR/absent.json" --severity High --limit 20
  [ "$status" -eq 1 ]
  run "$SCRIPT" details --input "$REPORT" --severity Bogus --limit 20
  [ "$status" -eq 2 ]
}

@test "unknown subcommands and missing flags are usage errors" {
  run "$SCRIPT" nope
  [ "$status" -eq 2 ]
  run "$SCRIPT" summarize
  [ "$status" -eq 2 ]
}
