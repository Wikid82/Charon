#!/usr/bin/env bats
#
# Covers scripts/ci/check-suppression-expiry.sh against synthetic repo roots
# built under $BATS_TEST_TMPDIR. Each test starts from a fully current tree and
# changes exactly the file or line under test. The last case runs against the
# real repository files and documents their current reality.

setup() {
  REPO_ROOT="$(cd "$BATS_TEST_DIRNAME/../.." && pwd)"
  SCRIPT_UNDER_TEST="$REPO_ROOT/scripts/ci/check-suppression-expiry.sh"

  TREE="$BATS_TEST_TMPDIR/tree"
  mkdir -p "$TREE/frontend"
  write_passing_tree "$TREE"

  export TODAY=2026-12-05
  unset WARN_DAYS
}

# write_passing_tree <root>: every source current as of 2026-12-05.
write_passing_tree() {
  local root="$1"
  cat >"$root/.grype.yaml" <<'EOF'
ignore:
  - vulnerability: CVE-2026-1111
    package:
      name: sqlite
      type: apk
    expiry: "2027-01-01"
EOF
  cat >"$root/.trivyignore" <<'EOF'
# Review by: 2027-01-01
# exp: 2027-01-01
CVE-2026-2222
EOF
  cat >"$root/SECURITY.md" <<'EOF'
# Security

## Build Integrity

Not a vulnerability entry.

## Known Vulnerabilities

Last reviewed: 2026-12-04

---

### [HIGH] CVE-2026-3333 · example package

**Planned Remediation**
Suppressed in `.trivyignore`; review 2027-01-01, remove once patched.

## Security Features

Unrelated section.
EOF
  printf '{\n  "high": true,\n  "allowlist": []\n}\n' >"$root/audit-ci.json"
  printf '{\n  "high": true,\n  "allowlist": []\n}\n' >"$root/frontend/audit-ci.json"
}

teardown() {
  rm -rf "$BATS_TEST_TMPDIR/tree"
}

# run_guard [extra args]: run the script against $TREE.
run_guard() {
  run bash "$SCRIPT_UNDER_TEST" --root "$TREE" "$@"
}

@test "1 all current: exit 0" {
  run_guard
  [ "$status" -eq 0 ]
  [[ "$output" != *"::error"* ]]
}

@test "2 grype past due: exit 1 and names vulnerability and package" {
  sed -i 's/2027-01-01/2026-11-01/' "$TREE/.grype.yaml"
  run_guard
  [ "$status" -eq 1 ]
  [[ "$output" == *".grype.yaml: CVE-2026-1111 [sqlite]"* ]]
}

@test "3 grype entry without expiry: exit 1 undated" {
  sed -i '/expiry:/d' "$TREE/.grype.yaml"
  run_guard
  [ "$status" -eq 1 ]
  [[ "$output" == *"undated"* ]]
  [[ "$output" == *".grype.yaml: CVE-2026-1111 [sqlite]"* ]]
}

@test "4 grype comment with an old free-text date is ignored: exit 0" {
  cat >"$TREE/.grype.yaml" <<'EOF'
ignore:
  # Reviewed 2020-01-01 by an earlier audit; this comment must never be parsed.
  - vulnerability: CVE-2026-1111
    package:
      name: sqlite
    expiry: "2027-01-01"
EOF
  run_guard
  [ "$status" -eq 0 ]
}

@test "5 trivy block with exp past due: exit 1 names line and ID" {
  cat >"$TREE/.trivyignore" <<'EOF'
# exp: 2026-11-01
CVE-2026-2222
EOF
  run_guard
  [ "$status" -eq 1 ]
  [[ "$output" == *".trivyignore:2: CVE-2026-2222"* ]]
}

@test "6 trivy block with earlier Review by than exp: earlier captured date wins" {
  cat >"$TREE/.trivyignore" <<'EOF'
# exp: 2027-01-01
# Review by: 2026-11-15
CVE-2026-2222
EOF
  run_guard
  [ "$status" -eq 1 ]
  [[ "$output" == *"2026-11-15"* ]]
  [[ "$output" == *".trivyignore:3: CVE-2026-2222"* ]]
}

@test "7 trivy bracketed date after Review by is ignored: exit 0" {
  cat >"$TREE/.trivyignore" <<'EOF'
# Review by: 2027-01-01 (re-verified still present 2026-12-02)
CVE-2026-2222
EOF
  run_guard
  [ "$status" -eq 0 ]
}

@test "8 trivy bracketed later date does not rescue an earlier label date: exit 1" {
  cat >"$TREE/.trivyignore" <<'EOF'
# Review by: 2026-11-01 (next check 2027-06-01)
CVE-2026-2222
EOF
  run_guard
  [ "$status" -eq 1 ]
  [[ "$output" == *"2026-11-01"* ]]
}

@test "9 trivy path entry without a date is classified as a path: exit 0" {
  cat >"$TREE/.trivyignore" <<'EOF'
.cache/
backend/internal/api/routes/keys/hecate-ca.key
EOF
  run_guard
  [ "$status" -eq 0 ]
}

@test "10 trivy unrecognized entry: exit 2 names the line" {
  cat >"$TREE/.trivyignore" <<'EOF'
# exp: 2027-01-01
FOO-123
EOF
  run_guard
  [ "$status" -eq 2 ]
  [[ "$output" == *"unrecognized .trivyignore entry at line 2: FOO-123"* ]]
}

@test "11 trivy AVD entry without a date: exit 1 undated" {
  cat >"$TREE/.trivyignore" <<'EOF'
AVD-DS-0001
EOF
  run_guard
  [ "$status" -eq 1 ]
  [[ "$output" == *"undated"* ]]
  [[ "$output" == *".trivyignore:1: AVD-DS-0001"* ]]
}

@test "12 SECURITY.md lowercase review date with comma is parsed: exit 0, then 2027-01-01 counts as due" {
  # The default fixture body already reads "review 2027-01-01," (lowercase, comma).
  run_guard
  [ "$status" -eq 0 ]

  TODAY=2027-01-02 run_guard
  [ "$status" -eq 1 ]
  [[ "$output" == *"review date 2027-01-01 has passed"* ]]
}

@test "13 SECURITY.md Review by past due: exit 1 names the heading" {
  cat >"$TREE/SECURITY.md" <<'EOF'
## Known Vulnerabilities

### [HIGH] CVE-2026-3333 · example package

Review by: 2026-11-01

## Security Features
EOF
  run_guard
  [ "$status" -eq 1 ]
  [[ "$output" == *"SECURITY.md: [HIGH] CVE-2026-3333 · example package"* ]]
}

@test "14 SECURITY.md Reported and Discovered dates are never review dates: exit 0" {
  cat >"$TREE/SECURITY.md" <<'EOF'
## Known Vulnerabilities

### [HIGH] CVE-2026-3333 · example package

- Discovered by: Automated scan
- Reported: 2026-01-01
- Discovered: 2026-01-01

Review 2027-01-01; remove once patched.

## Security Features
EOF
  TODAY=2026-12-05 run_guard
  [ "$status" -eq 0 ]
}

@test "15 SECURITY.md with only Reported and Discovered dates: exit 1 undated" {
  cat >"$TREE/SECURITY.md" <<'EOF'
## Known Vulnerabilities

### [HIGH] CVE-2026-3333 · example package

- Reported: 2026-01-01
- Discovered: 2026-01-01

## Security Features
EOF
  run_guard
  [ "$status" -eq 1 ]
  [[ "$output" == *"undated"* ]]
  [[ "$output" == *"SECURITY.md: [HIGH] CVE-2026-3333 · example package"* ]]
}

@test "16 SECURITY.md preamble Last reviewed is not an entry date: exit 0" {
  cat >"$TREE/SECURITY.md" <<'EOF'
## Known Vulnerabilities

Last reviewed: 2020-01-01

### [HIGH] CVE-2026-3333 · example package

Review 2027-01-01; remove once patched.

## Security Features
EOF
  run_guard
  [ "$status" -eq 0 ]
}

@test "17 entry due within WARN_DAYS: exit 0 with a warning annotation" {
  sed -i 's/2027-01-01/2026-12-10/' "$TREE/.grype.yaml"
  run_guard
  [ "$status" -eq 0 ]
  [[ "$output" == *"::warning title=Suppression review due soon::"* ]]
}

@test "18 malformed date: exit 2 names the entry" {
  sed -i 's/2027-01-01/2027-1-1/' "$TREE/.grype.yaml"
  run_guard
  [ "$status" -eq 2 ]
  [[ "$output" == *"malformed review date '2027-1-1'"* ]]
  [[ "$output" == *"CVE-2026-1111"* ]]
}

@test "19 TODAY override is respected" {
  TODAY=2026-12-05 run_guard
  [ "$status" -eq 0 ]

  TODAY=2027-01-02 run_guard
  [ "$status" -eq 1 ]
}

@test "20 live tree: real repository files report their current state" {
  # Documents reality rather than asserting a clean tree. At 2026-12-05 every
  # suppression dated 2027-01-01 is current (none due within 14 days). At
  # 2027-01-02 all 18 dated suppressions (8 grype, 7 trivy, 3 SECURITY.md) have
  # passed their review date and fail the guard.
  run env TODAY=2026-12-05 bash "$SCRIPT_UNDER_TEST"
  [ "$status" -eq 0 ]
  [[ "$output" == *"18 dated entries checked, 0 failing."* ]]

  run env TODAY=2027-01-02 bash "$SCRIPT_UNDER_TEST"
  [ "$status" -eq 1 ]
  [[ "$output" == *"18 dated entries checked, 18 failing."* ]]
  [[ "$output" == *".trivyignore:18: CVE-2026-116587"* ]]
  [[ "$output" == *"SECURITY.md: [HIGH] CVE-2026-38753 / CVE-2026-38754 / CVE-2026-38755"* ]]
}
