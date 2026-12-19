#!/usr/bin/env bats
#
# scripts/ci/lib/cli-common.sh: flag parsing, usage and failure messages, and the
# retry loop with optional backoff. Each test sources the lib in a fresh bash, so
# nothing leaks between tests. `sleep` is a stub on PATH that logs its delays
# instead of waiting.

setup() {
  REPO_ROOT="$(cd "$BATS_TEST_DIRNAME/../.." && pwd)"
  LIB="$REPO_ROOT/scripts/ci/lib/cli-common.sh"
  RELEASE_ASSETS="$REPO_ROOT/scripts/ci/release-assets.sh"
  STUB_BIN="$BATS_TEST_TMPDIR/bin"
  SLEEP_LOG="$BATS_TEST_TMPDIR/sleeps"
  mkdir -p "$STUB_BIN"
  : > "$SLEEP_LOG"
  cat > "$STUB_BIN/sleep" <<STUB
#!/usr/bin/env bash
echo "\$1" >> "$SLEEP_LOG"
STUB
  chmod +x "$STUB_BIN/sleep"
  PATH="$STUB_BIN:$PATH"
  export PATH
}

# lib_run <script body>: runs the body in a fresh bash after sourcing the lib with
# CLI_NAME set to "clitest".
lib_run() {
  run bash -c "set -euo pipefail; CLI_NAME=clitest; source '$LIB'; $1"
}

# flaky_cmd <succeed-on-attempt>: a command that fails until its Nth call, counting
# calls in $BATS_TEST_TMPDIR/flaky.count.
flaky_cmd() {
  cat > "$BATS_TEST_TMPDIR/flaky.sh" <<SCRIPT
#!/usr/bin/env bash
n=\$(( \$(cat "$BATS_TEST_TMPDIR/flaky.count" 2>/dev/null || echo 0) + 1 ))
echo "\$n" > "$BATS_TEST_TMPDIR/flaky.count"
(( n >= $1 ))
SCRIPT
  chmod +x "$BATS_TEST_TMPDIR/flaky.sh"
}

# ---- parse_flags -----------------------------------------------------------

@test "parse_flags fills FLAGS for allowed flags with values" {
  lib_run 'parse_flags --mode --repo -- --mode publish --repo Owner/Name; echo "${FLAGS[--mode]} ${FLAGS[--repo]}"'
  [ "$status" -eq 0 ]
  [ "$output" = "publish Owner/Name" ]
}

@test "parse_flags resets FLAGS between calls" {
  lib_run 'parse_flags --mode -- --mode a; parse_flags --mode -- ; echo "[${FLAGS[--mode]:-unset}]"'
  [ "$status" -eq 0 ]
  [ "$output" = "[unset]" ]
}

@test "parse_flags rejects an unknown flag with exit 2" {
  lib_run 'parse_flags --mode -- --bogus x'
  [ "$status" -eq 2 ]
  [[ "$output" == "clitest: unknown flag: --bogus" ]]
}

@test "parse_flags rejects a repeated flag with exit 2" {
  lib_run 'parse_flags --mode -- --mode a --mode b'
  [ "$status" -eq 2 ]
  [[ "$output" == "clitest: flag given twice: --mode" ]]
}

@test "parse_flags rejects a value-less flag with exit 2" {
  lib_run 'parse_flags --mode -- --mode'
  [ "$status" -eq 2 ]
  [[ "$output" == "clitest: missing value for --mode" ]]
}

@test "parse_flags rejects a bare argument with exit 2" {
  lib_run 'parse_flags --mode -- publish'
  [ "$status" -eq 2 ]
  [[ "$output" == "clitest: unexpected argument: publish" ]]
}

# ---- die_usage and fail ----------------------------------------------------

@test "die_usage prefixes the message with CLI_NAME and exits 2" {
  lib_run 'die_usage "bad input"'
  [ "$status" -eq 2 ]
  [ "$output" = "clitest: bad input" ]
}

@test "fail prefixes the message with CLI_NAME and exits 1" {
  lib_run 'fail "broken"'
  [ "$status" -eq 1 ]
  [ "$output" = "clitest: broken" ]
}

# ---- retry_cmd -------------------------------------------------------------

@test "retry_cmd returns at once when the command succeeds" {
  flaky_cmd 1
  lib_run "retry_cmd --attempts 5 --delay 0 -- '$BATS_TEST_TMPDIR/flaky.sh'"
  [ "$status" -eq 0 ]
  [ "$(cat "$BATS_TEST_TMPDIR/flaky.count")" -eq 1 ]
  [ ! -s "$SLEEP_LOG" ]
}

@test "retry_cmd stops at the first success within the attempt budget" {
  flaky_cmd 3
  lib_run "retry_cmd --attempts 5 --delay 0 -- '$BATS_TEST_TMPDIR/flaky.sh'"
  [ "$status" -eq 0 ]
  [ "$(cat "$BATS_TEST_TMPDIR/flaky.count")" -eq 3 ]
}

@test "retry_cmd makes exactly N attempts then fails with exit 1" {
  flaky_cmd 99
  lib_run "retry_cmd --attempts 4 --delay 0 -- '$BATS_TEST_TMPDIR/flaky.sh'"
  [ "$status" -eq 1 ]
  [ "$(cat "$BATS_TEST_TMPDIR/flaky.count")" -eq 4 ]
  [[ "$output" == *"clitest: command failed after 4 attempts"* ]]
}

@test "retry_cmd waits the same delay between tries without --backoff" {
  flaky_cmd 99
  lib_run "retry_cmd --attempts 4 --delay 3 -- '$BATS_TEST_TMPDIR/flaky.sh'"
  [ "$status" -eq 1 ]
  [ "$(cat "$SLEEP_LOG")" = "$(printf '3\n3\n3')" ]
}

@test "retry_cmd doubles the delay on each attempt with --backoff" {
  flaky_cmd 99
  lib_run "retry_cmd --attempts 4 --delay 1 --backoff -- '$BATS_TEST_TMPDIR/flaky.sh'"
  [ "$status" -eq 1 ]
  [ "$(cat "$BATS_TEST_TMPDIR/flaky.count")" -eq 4 ]
  [ "$(cat "$SLEEP_LOG")" = "$(printf '1\n2\n4')" ]
}

@test "retry_cmd accepts --backoff in any flag position before --" {
  flaky_cmd 99
  lib_run "retry_cmd --backoff --attempts 3 --delay 2 -- '$BATS_TEST_TMPDIR/flaky.sh'"
  [ "$status" -eq 1 ]
  [ "$(cat "$SLEEP_LOG")" = "$(printf '2\n4')" ]
}

@test "retry_cmd rejects a missing command, bad counts and unknown flags with exit 2" {
  lib_run 'retry_cmd --attempts 5 --delay 0'
  [ "$status" -eq 2 ]
  lib_run 'retry_cmd --attempts 0 --delay 0 -- true'
  [ "$status" -eq 2 ]
  lib_run 'retry_cmd --attempts 5 --delay -1 -- true'
  [ "$status" -eq 2 ]
  lib_run 'retry_cmd --attempts 5 --bogus 1 -- true'
  [ "$status" -eq 2 ]
  lib_run 'retry_cmd --attempts'
  [ "$status" -eq 2 ]
  lib_run 'retry_cmd --attempts 5 --delay 0 --'
  [ "$status" -eq 2 ]
}

# ---- release-assets.sh retry wrapper ---------------------------------------

@test "release-assets retry refuses --backoff with exit 2" {
  run bash "$RELEASE_ASSETS" retry --attempts 3 --delay 0 --backoff -- true
  [ "$status" -eq 2 ]
  [[ "$output" == *"unknown flag: --backoff"* ]]
}

@test "release-assets retry still retries without --backoff" {
  flaky_cmd 2
  run bash "$RELEASE_ASSETS" retry --attempts 3 --delay 5 -- "$BATS_TEST_TMPDIR/flaky.sh"
  [ "$status" -eq 0 ]
  [ "$(cat "$SLEEP_LOG")" = "5" ]
}
