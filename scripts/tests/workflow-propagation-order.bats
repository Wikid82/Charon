#!/usr/bin/env bats
#
# Guard for the post-push signing order in the image build workflows. Every step that
# pushes a signature or attestation must run before the shared propagation window starts,
# and every verify step must run after it. Otherwise a slow registry listing can consume
# the window while a push is still pending, and the verify step fails on a push that
# would have succeeded. Also pins the window length and the job timeouts that must fit it.
#
# Steps are classified by their content, not their names. A step's block runs from its
# `- name:` line to the next step or job key.

WORKFLOWS=(
  ".github/workflows/docker-build.yml"
  ".github/workflows/nightly-build.yml"
)

setup() {
  REPO_ROOT="$(cd "$BATS_TEST_DIRNAME/../.." && pwd)"
  CLASSIFIER="$BATS_TEST_TMPDIR/classify.awk"
  cat > "$CLASSIFIER" <<'AWK'
# Prints "<line> <kind>" for each classified step: window, push (sign or attest), or verify.
function flush() {
  if (start) {
    if (win) print start, "window"
    else if (push) print start, "push"
    if (verify) print start, "verify"
  }
}
/^      - name: / { flush(); start = NR; win = push = verify = 0; next }
/^  [a-zA-Z]/ { flush(); start = 0; next }
start && /id: propagation/ { win = 1 }
start && /cosign-ci\.sh (sign|attest) / { push = 1 }
start && /actions\/attest@/ { push = 1 }
start && /cosign-ci\.sh verify/ { verify = 1 }
END { flush() }
AWK
}

# classify <file>: "<line> <kind>" rows for the steps that take part in the ordering.
classify() {
  awk -f "$CLASSIFIER" "$REPO_ROOT/$1"
}

# first_line <kind> <classified output>: the first line number of that kind, empty if none.
kind_lines() {
  awk -v k="$1" '$2 == k { print $1 }' <<< "$2"
}

# job_timeout <file> <job>: the timeout-minutes value of a job, empty if unset.
job_timeout() {
  awk -v job="$2" '/^  [a-zA-Z0-9_-]+:$/ { j = $1 } j == job":" && /^    timeout-minutes:/ { print $2; exit }' "$REPO_ROOT/$1"
}

@test "each workflow has exactly one propagation window and at least one push and one verify step" {
  for wf in "${WORKFLOWS[@]}"; do
    rows="$(classify "$wf")"
    [ "$(kind_lines window "$rows" | wc -l)" -eq 1 ] || { echo "$wf: expected one window"; return 1; }
    [ -n "$(kind_lines push "$rows")" ] || { echo "$wf: no push step found"; return 1; }
    [ -n "$(kind_lines verify "$rows")" ] || { echo "$wf: no verify step found"; return 1; }
  done
}

@test "every sign and attest push step runs before the propagation window starts" {
  for wf in "${WORKFLOWS[@]}"; do
    rows="$(classify "$wf")"
    window="$(kind_lines window "$rows")"
    for line in $(kind_lines push "$rows"); do
      [ "$line" -lt "$window" ] || { echo "$wf: push step at line $line runs after the window at $window"; return 1; }
    done
  done
}

@test "every verify step runs after the propagation window starts" {
  for wf in "${WORKFLOWS[@]}"; do
    rows="$(classify "$wf")"
    window="$(kind_lines window "$rows")"
    for line in $(kind_lines verify "$rows"); do
      [ "$line" -gt "$window" ] || { echo "$wf: verify step at line $line runs before the window at $window"; return 1; }
    done
  done
}

@test "the propagation window is 900 seconds in both workflows" {
  for wf in "${WORKFLOWS[@]}"; do
    grep -q 'deadline=$(( $(date +%s) + 900 ))' "$REPO_ROOT/$wf" || { echo "$wf: window is not 900 seconds"; return 1; }
  done
}

@test "the job timeouts leave margin for a full 900 second window" {
  [ "$(job_timeout .github/workflows/docker-build.yml merge-and-publish)" -ge 35 ]
  [ "$(job_timeout .github/workflows/nightly-build.yml build-and-push-nightly)" -ge 45 ]
}
