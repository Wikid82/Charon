#!/usr/bin/env bats
#
# Covers scripts/ci/apt-install.sh, which disables the Microsoft apt sources that
# GitHub's ubuntu-26.04 runner image ships (and that 403 on `apt-get update`),
# then runs apt-get update and install. Every apt-get and sudo call is stubbed and
# APT_ROOT points at a temp directory, so the host apt configuration is never touched.

setup() {
  REPO_ROOT="$(cd "$BATS_TEST_DIRNAME/../.." && pwd)"
  SCRIPT_UNDER_TEST="$REPO_ROOT/scripts/ci/apt-install.sh"

  TMPROOT="$(mktemp -d)"
  APT_ROOT="$TMPROOT/apt"
  mkdir -p "$APT_ROOT/sources.list.d"
  printf 'deb http://archive.ubuntu.com/ubuntu noble main\n' >"$APT_ROOT/sources.list"

  STUB_BIN="$TMPROOT/bin"
  mkdir -p "$STUB_BIN"
  CALL_LOG="$TMPROOT/calls.log"
  : >"$CALL_LOG"

  # apt-get stub: logs its argv; fails on `update` when APT_UPDATE_FAIL=1 and on
  # `install` when APT_INSTALL_FAIL=1, mirroring the real exit-100 failure mode.
  cat >"$STUB_BIN/apt-get" <<'STUB'
#!/usr/bin/env bash
echo "apt-get $*" >>"$CALL_LOG"
if [[ "$1" == "update" && "${APT_UPDATE_FAIL:-0}" == "1" ]]; then exit 100; fi
if [[ "$1" == "install" && "${APT_INSTALL_FAIL:-0}" == "1" ]]; then exit 100; fi
exit 0
STUB
  chmod +x "$STUB_BIN/apt-get"

  # sudo stub: logs the wrapped command, then runs it without root.
  cat >"$STUB_BIN/sudo" <<'STUB'
#!/usr/bin/env bash
echo "sudo $*" >>"$CALL_LOG"
exec "$@"
STUB
  chmod +x "$STUB_BIN/sudo"

  export APT_ROOT CALL_LOG
  export APT_GET="$STUB_BIN/apt-get"
  export APT_SUDO="$STUB_BIN/sudo"
  export PATH="$STUB_BIN:$PATH"
}

teardown() {
  rm -rf "$TMPROOT"
}

write_microsoft_list() {
  printf 'deb [signed-by=/usr/share/keyrings/microsoft.gpg] https://packages.microsoft.com/ubuntu/26.04/prod resolute main\n' \
    >"$APT_ROOT/sources.list.d/microsoft-prod.list"
}

write_microsoft_deb822() {
  cat >"$APT_ROOT/sources.list.d/microsoft-prod.sources" <<'EOF'
Types: deb
URIs: https://packages.microsoft.com/ubuntu/26.04/prod
Suites: resolute
Components: main
Signed-By: /usr/share/keyrings/microsoft.gpg
EOF
}

@test "fails with usage error when no packages are given" {
  run bash "$SCRIPT_UNDER_TEST"
  [ "$status" -eq 2 ]
  [[ "$output" == *"usage: apt-install.sh <package>..."* ]]
  [ ! -s "$CALL_LOG" ]
}

@test "disables a Microsoft .list source and leaves Ubuntu sources untouched" {
  write_microsoft_list
  run bash "$SCRIPT_UNDER_TEST" bats
  [ "$status" -eq 0 ]
  [ ! -e "$APT_ROOT/sources.list.d/microsoft-prod.list" ]
  [ -e "$APT_ROOT/sources.list.d/microsoft-prod.list.disabled" ]
  [ -e "$APT_ROOT/sources.list" ]
  grep -q "archive.ubuntu.com" "$APT_ROOT/sources.list"
}

@test "disables a Microsoft deb822 .sources source" {
  write_microsoft_deb822
  run bash "$SCRIPT_UNDER_TEST" bats
  [ "$status" -eq 0 ]
  [ ! -e "$APT_ROOT/sources.list.d/microsoft-prod.sources" ]
  [ -e "$APT_ROOT/sources.list.d/microsoft-prod.sources.disabled" ]
}

@test "does not touch sources that do not reference packages.microsoft.com" {
  printf 'Types: deb\nURIs: http://archive.ubuntu.com/ubuntu\nSuites: noble\n' \
    >"$APT_ROOT/sources.list.d/ubuntu.sources"
  run bash "$SCRIPT_UNDER_TEST" bats
  [ "$status" -eq 0 ]
  [ -e "$APT_ROOT/sources.list.d/ubuntu.sources" ]
  [ ! -e "$APT_ROOT/sources.list.d/ubuntu.sources.disabled" ]
  [[ "$output" != *"Disabling"* ]]
}

@test "runs apt-get update before install with all package names" {
  run bash "$SCRIPT_UNDER_TEST" bats shellcheck jq
  [ "$status" -eq 0 ]
  expected="apt-get update
apt-get install -y bats shellcheck jq"
  actual="$(grep -v '^sudo ' "$CALL_LOG")"
  [ "$actual" == "$expected" ]
}

@test "wraps apt-get and source edits in the sudo wrapper" {
  write_microsoft_list
  run bash "$SCRIPT_UNDER_TEST" bats
  [ "$status" -eq 0 ]
  grep -q "^sudo " "$CALL_LOG"
  grep -q "^sudo .*apt-get update" "$CALL_LOG"
  grep -q "^sudo .*apt-get install -y bats" "$CALL_LOG"
}

@test "fails and skips install when apt-get update fails" {
  APT_UPDATE_FAIL=1 run bash "$SCRIPT_UNDER_TEST" bats
  [ "$status" -ne 0 ]
  grep -q "^apt-get update" "$CALL_LOG"
  ! grep -q "apt-get install" "$CALL_LOG"
}

@test "fails when apt-get install fails" {
  APT_INSTALL_FAIL=1 run bash "$SCRIPT_UNDER_TEST" bats
  [ "$status" -ne 0 ]
  grep -q "^apt-get install -y bats" "$CALL_LOG"
}
