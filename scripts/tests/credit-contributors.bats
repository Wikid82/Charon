#!/usr/bin/env bats
#
# scripts/ci/credit-contributors.sh: target resolution, the release lookup,
# commit and PR lookup, the credit model, first-timer detection, rendering,
# body splicing, the run orchestration (including the re-check race) and the
# AG1 privacy guards. The `gh` binary is a stub on PATH that answers from
# fixture files under $STUB_DIR and logs every call, so no network is used.

load helpers/credit_contributors_fixture

setup() {
  REPO_ROOT="$(cd "$BATS_TEST_DIRNAME/../.." && pwd)"
  SCRIPT="$REPO_ROOT/scripts/ci/credit-contributors.sh"
  STUB_DIR="$BATS_TEST_TMPDIR/stubs"
  BIN="$STUB_DIR/bin"
  mkdir -p "$BIN"
  : > "$STUB_DIR/calls"
  export STUB_DIR
  write_gh_stub
  PATH="$BIN:$PATH"
  export CREDIT_RETRY_ATTEMPTS=3 CREDIT_RETRY_DELAY=0 CREDIT_MAX_BODY=125000
  unset CREDIT_EXCLUDE_LOGINS GITHUB_STEP_SUMMARY STUB_FAIL STUB_FAIL_CODE
  export GIT_AUTHOR_NAME=tester GIT_AUTHOR_EMAIL=tester@example.invalid
  export GIT_COMMITTER_NAME=tester GIT_COMMITTER_EMAIL=tester@example.invalid
  export GIT_AUTHOR_DATE="2026-01-02T03:04:05Z" GIT_COMMITTER_DATE="2026-01-02T03:04:05Z"
  write_release false "Release notes"
}

# The gh stub logs its argv, can be told to fail calls whose argv contains
# $STUB_FAIL (with HTTP code $STUB_FAIL_CODE), and answers from fixture files.
write_gh_stub() {
  cat > "$BIN/gh" <<'STUB'
#!/usr/bin/env bash
printf 'gh %s\n' "${*//$'\n'/ }" >> "$STUB_DIR/calls"
if [[ -n "${STUB_FAIL:-}" && "$*" == *"$STUB_FAIL"* ]]; then
  echo "gh: HTTP ${STUB_FAIL_CODE:-500}: stubbed failure" >&2
  exit 1
fi
case "$*" in
  "release view "*)
    n=$(( $(cat "$STUB_DIR/view-count" 2>/dev/null || echo 0) + 1 ))
    echo "$n" > "$STUB_DIR/view-count"
    f="$STUB_DIR/release-$n.json"
    [[ -f "$f" ]] || f="$STUB_DIR/release.json"
    cat "$f"
    ;;
  "release edit "*)
    args="$*"
    cp "${args##*--notes-file }" "$STUB_DIR/edited.md"
    ;;
  "api graphql "*)
    n=""
    for a in "$@"; do
      case "$a" in number=*) n="${a#number=}" ;; esac
    done
    cat "$STUB_DIR/graphql/$n.json"
    ;;
  "api -X GET search/issues "*)
    q=""
    for a in "$@"; do
      case "$a" in q=*) q="${a#q=}" ;; esac
    done
    login="${q#*author:}"
    login="${login%% *}"
    cat "$STUB_DIR/search/$login.json"
    ;;
  "api repos/"*"/releases/latest"*)
    cat "$STUB_DIR/latest.txt"
    ;;
  "api repos/"*"/commits/"*"/pulls")
    sha="${2#repos/*/commits/}"
    sha="${sha%/pulls}"
    if [[ -f "$STUB_DIR/pulls/$sha.json" ]]; then
      cat "$STUB_DIR/pulls/$sha.json"
    else
      echo '[]'
    fi
    ;;
  *)
    echo "gh stub: unexpected call: $*" >&2
    exit 1
    ;;
esac
STUB
  chmod +x "$BIN/gh"
}

run_cc() {
  run bash "$SCRIPT" "$@"
}

# write_release <true|false> <body> [name]: the release.json the stub serves
# (or release-<name>.json, for a per-view answer).
write_release() {
  jq -cn --argjson d "$1" --arg b "$2" '{isDraft: $d, body: $b}' > "$STUB_DIR/${3:-release}.json"
}

write_pulls() {
  mkdir -p "$STUB_DIR/pulls"
  printf '%s\n' "$2" > "$STUB_DIR/pulls/$1.json"
}

write_graphql() {
  local number
  number="$(jq -r '.number' <<< "$1")"
  mkdir -p "$STUB_DIR/graphql"
  printf '%s\n' "$1" > "$STUB_DIR/graphql/$number.json"
}

write_search() {
  mkdir -p "$STUB_DIR/search"
  printf '%s\n' "$2" > "$STUB_DIR/search/$1.json"
}

# make_history_repo: a repo with tags v0.9.0 and v0.10.0. The v0.10.0 range
# holds a side branch, a merge commit (--no-merges must drop it) and two
# ordinary commits. Sets SHA_MAIN, SHA_SIDE, SHA_MERGE and SHA_REL.
make_history_repo() {
  REPO_DIR="$BATS_TEST_TMPDIR/repo"
  mkdir -p "$REPO_DIR"
  cd "$REPO_DIR" || return 1
  git init -q
  git config commit.gpgsign false
  git commit -q --allow-empty -m "base"
  git tag v0.9.0
  git checkout -q -b side
  git commit -q --allow-empty -m "side work"
  SHA_SIDE="$(git rev-parse HEAD)"
  git checkout -q -
  git commit -q --allow-empty -m "main work"
  SHA_MAIN="$(git rev-parse HEAD)"
  git merge -q --no-ff side -m "merge side"
  SHA_MERGE="$(git rev-parse HEAD)"
  git commit -q --allow-empty -m "release work"
  SHA_REL="$(git rev-parse HEAD)"
  git tag v0.10.0
}

# ---- resolve-target --------------------------------------------------------

@test "resolve-target passes a release tag through as add with skip" {
  run_cc resolve-target --event release --event-tag v1.2.3 --repo StyxWorks/charon
  [ "$status" -eq 0 ]
  [ "$output" = "$(printf 'tag=v1.2.3\nmode=add\non_missing=skip')" ]
}

@test "resolve-target refuses a release tag that is not vX.Y.Z" {
  run_cc resolve-target --event release --event-tag 1.2.3 --repo StyxWorks/charon
  [ "$status" -eq 2 ]
}

@test "resolve-target uses releases/latest for workflow_run" {
  echo "v2.0.0" > "$STUB_DIR/latest.txt"
  run_cc resolve-target --event workflow_run --repo StyxWorks/charon
  [ "$status" -eq 0 ]
  [[ "$output" == *"tag=v2.0.0"* ]]
  [[ "$output" == *"mode=add"* ]]
  grep -q "api repos/StyxWorks/charon/releases/latest" "$STUB_DIR/calls"
}

@test "resolve-target prints an empty tag when there is no latest release" {
  export STUB_FAIL="releases/latest" STUB_FAIL_CODE=404
  run_cc resolve-target --event workflow_run --repo StyxWorks/charon
  [ "$status" -eq 0 ]
  [ "$output" = "tag=" ]
}

@test "resolve-target normalizes a dispatched version to vX.Y.Z" {
  run_cc resolve-target --event workflow_dispatch --version 1.2.3 --mode dry-run --ref refs/heads/feature/x
  [ "$status" -eq 0 ]
  [ "$output" = "$(printf 'tag=v1.2.3\nmode=dry-run\non_missing=fail')" ]
}

@test "resolve-target rejects a dispatched version that is not X.Y.Z" {
  run_cc resolve-target --event workflow_dispatch --version v1.2.3 --mode dry-run --ref refs/heads/main
  [ "$status" -eq 2 ]
}

@test "resolve-target refuses add and replace from a non-main ref" {
  run_cc resolve-target --event workflow_dispatch --version 1.2.3 --mode add --ref refs/heads/feature/x
  [ "$status" -eq 2 ]
  run_cc resolve-target --event workflow_dispatch --version 1.2.3 --mode replace --ref refs/heads/feature/x
  [ "$status" -eq 2 ]
}

@test "resolve-target accepts add from main" {
  run_cc resolve-target --event workflow_dispatch --version 1.2.3 --mode add --ref refs/heads/main
  [ "$status" -eq 0 ]
  [[ "$output" == *"mode=add"* ]]
}

@test "resolve-target rejects an unknown event or mode" {
  run_cc resolve-target --event push --repo StyxWorks/charon
  [ "$status" -eq 2 ]
  run_cc resolve-target --event workflow_dispatch --version 1.2.3 --mode publish --ref refs/heads/main
  [ "$status" -eq 2 ]
}

# ---- precheck --------------------------------------------------------------

@test "precheck says work is needed for a published release without markers" {
  run_cc precheck --repo StyxWorks/charon --tag v1.2.3 --mode add --on-missing skip
  [ "$status" -eq 0 ]
  [ "${lines[-1]}" = "needed=true" ]
}

@test "precheck skips add mode when the markers are already present" {
  write_release false "$(printf 'Notes\n\n<!-- credit-contributors:start -->\n<!-- credit-contributors:end -->')"
  run_cc precheck --repo StyxWorks/charon --tag v1.2.3 --mode add --on-missing skip
  [ "$status" -eq 0 ]
  [ "${lines[-1]}" = "needed=false" ]
}

@test "precheck still asks for work in replace mode when the markers are present" {
  write_release false "$(printf '<!-- credit-contributors:start -->\n<!-- credit-contributors:end -->')"
  run_cc precheck --repo StyxWorks/charon --tag v1.2.3 --mode replace --on-missing skip
  [ "$status" -eq 0 ]
  [ "${lines[-1]}" = "needed=true" ]
}

@test "precheck skips a draft with skip" {
  write_release true ""
  run_cc precheck --repo StyxWorks/charon --tag v1.2.3 --mode add --on-missing skip
  [ "$status" -eq 0 ]
  [ "${lines[-1]}" = "needed=false" ]
}

@test "precheck treats a 404 as missing, skips it with skip, and does not retry" {
  export STUB_FAIL="release view" STUB_FAIL_CODE=404
  run_cc precheck --repo StyxWorks/charon --tag v1.2.3 --mode add --on-missing skip
  [ "$status" -eq 0 ]
  [ "${lines[-1]}" = "needed=false" ]
  [[ "$output" == *"it will be credited once published"* ]]
  [ "$(grep -c 'release view' "$STUB_DIR/calls")" -eq 1 ]
}

@test "precheck fails a 404 with fail" {
  export STUB_FAIL="release view" STUB_FAIL_CODE=404
  run_cc precheck --repo StyxWorks/charon --tag v1.2.3 --mode add --on-missing fail
  [ "$status" -eq 1 ]
}

@test "precheck fails a draft when dispatched with fail" {
  write_release true ""
  run_cc precheck --repo StyxWorks/charon --tag v1.2.3 --mode add --on-missing fail
  [ "$status" -eq 1 ]
}

@test "precheck retries other gh failures and then exits 1" {
  export STUB_FAIL="release view" STUB_FAIL_CODE=500
  run_cc precheck --repo StyxWorks/charon --tag v1.2.3 --mode add --on-missing skip
  [ "$status" -eq 1 ]
  [ "$(grep -c 'release view' "$STUB_DIR/calls")" -eq 3 ]
}

# ---- commit-range ----------------------------------------------------------

@test "commit-range finds the previous tag with semver sort" {
  make_history_repo
  run_cc commit-range --tag v0.10.0
  [ "$status" -eq 0 ]
  [ "$output" = "v0.9.0..v0.10.0" ]
}

@test "commit-range uses the bare tag for the first tag" {
  make_history_repo
  run_cc commit-range --tag v0.9.0
  [ "$status" -eq 0 ]
  [ "$output" = "v0.9.0" ]
}

@test "commit-range fails for a tag missing from the clone" {
  make_history_repo
  run_cc commit-range --tag v9.9.9
  [ "$status" -eq 1 ]
}

# ---- list-prs --------------------------------------------------------------

@test "list-prs keeps merged PRs, dedupes across commits and drops merge commits" {
  make_history_repo
  write_pulls "$SHA_MAIN" '[{"number":10,"merged_at":"2026-01-01T00:00:00Z"},{"number":11,"merged_at":null}]'
  write_pulls "$SHA_SIDE" '[{"number":10,"merged_at":"2026-01-01T00:00:00Z"}]'
  write_pulls "$SHA_REL" '[{"number":12,"merged_at":"2026-01-01T00:00:00Z"}]'
  write_pulls "$SHA_MERGE" '[{"number":99,"merged_at":"2026-01-01T00:00:00Z"}]'
  run_cc list-prs --repo StyxWorks/charon --range v0.9.0..v0.10.0
  [ "$status" -eq 0 ]
  [ "$output" = "$(printf '10\n12')" ]
  run grep -q "$SHA_MERGE" "$STUB_DIR/calls"
  [ "$status" -ne 0 ]
}

@test "list-prs retries a failing gh call and then exits 1" {
  make_history_repo
  export STUB_FAIL="/commits/" STUB_FAIL_CODE=500
  run_cc list-prs --repo StyxWorks/charon --range v0.9.0..v0.10.0
  [ "$status" -eq 1 ]
  [ "$(grep -c '/commits/' "$STUB_DIR/calls")" -eq 3 ]
}

# ---- fetch-pr-details ------------------------------------------------------

@test "fetch-pr-details passes the owner/name split and PR number as typed fields" {
  write_graphql "$(pr_json 10 alice User NONE)"
  write_graphql "$(pr_json 12 bob User NONE)"
  printf '10\n12\n' > "$BATS_TEST_TMPDIR/numbers"
  run bash -c "bash '$SCRIPT' fetch-pr-details --repo StyxWorks/charon < '$BATS_TEST_TMPDIR/numbers'"
  [ "$status" -eq 0 ]
  [ "$(jq 'length' <<< "$output")" -eq 2 ]
  grep -q -- "-F owner=StyxWorks" "$STUB_DIR/calls"
  grep -q -- "-F name=charon" "$STUB_DIR/calls"
  grep -q -- "-F number=10" "$STUB_DIR/calls"
}

@test "fetch-pr-details warns when a PR closes more than 25 issues" {
  write_graphql "$(pr_json 10 alice User NONE | jq -c '.closingIssuesReferences.totalCount = 30')"
  echo 10 > "$BATS_TEST_TMPDIR/numbers"
  run bash -c "bash '$SCRIPT' fetch-pr-details --repo StyxWorks/charon < '$BATS_TEST_TMPDIR/numbers'"
  [ "$status" -eq 0 ]
  [[ "$output" == *"::warning::PR #10 closes more than 25 issues; only the first 25 are credited"* ]]
}

# ---- build-credits ---------------------------------------------------------

build_credits() {
  export FIXTURE
  run bash -c 'printf "%s" "$FIXTURE" | bash "$0" build-credits --repo StyxWorks/charon "$@"' "$SCRIPT" "$@"
}

# credits_json: the stdout of the last build_credits call, without warnings.
credits_json() {
  grep -v '^::warning::' <<< "$output" || true
}

@test "build-credits credits the reporter of a maintainer-authored fix (live #2338/#2329 case)" {
  FIXTURE="$(details_json "$(pr_json 2338 Maintainer1 User MEMBER 2329:PixelPusherDE:User:NONE)")"
  build_credits
  [ "$status" -eq 0 ]
  [ "$(jq -r '.[0].login' <<< "$(credits_json)")" = PixelPusherDE ]
  [ "$(jq 'length' <<< "$(credits_json)")" -eq 1 ]
  [ "$(jq -c '.[0].reported' <<< "$(credits_json)")" = '[{"issue":2329,"prs":[2338]}]' ]
  [ "$(jq -c '.[0].first_time' <<< "$(credits_json)")" = false ]
}

@test "build-credits gates OWNER and COLLABORATOR authors" {
  FIXTURE="$(details_json "$(pr_json 1 Owner User OWNER)" "$(pr_json 2 Collab User COLLABORATOR)")"
  build_credits
  [ "$status" -eq 0 ]
  [ "$(credits_json)" = "[]" ]
}

@test "build-credits credits CONTRIBUTOR, FIRST_TIMER, FIRST_TIME_CONTRIBUTOR and NONE with first_time false" {
  FIXTURE="$(details_json "$(pr_json 1 alice User CONTRIBUTOR)" "$(pr_json 2 bob User FIRST_TIMER)" \
    "$(pr_json 3 carol User FIRST_TIME_CONTRIBUTOR)" "$(pr_json 4 dave User NONE)")"
  build_credits
  [ "$status" -eq 0 ]
  [ "$(jq 'length' <<< "$(credits_json)")" -eq 4 ]
  [ "$(jq '[.[] | select(.first_time == false)] | length' <<< "$(credits_json)")" -eq 4 ]
}

@test "build-credits drops Bot, Mannequin, null and [bot]-suffixed authors" {
  FIXTURE="$(details_json "$(pr_json 1 dependabot Bot NONE)" "$(pr_json 2 ghost Mannequin NONE)" \
    "$(pr_json 3 '' User NONE)" "$(pr_json 4 'github-actions[bot]' User NONE)")"
  build_credits
  [ "$status" -eq 0 ]
  [ "$(credits_json)" = "[]" ]
}

@test "build-credits warns about and drops a User login in an invalid format" {
  FIXTURE="$(details_json "$(pr_json 1 bad_name User NONE)")"
  build_credits
  [ "$status" -eq 0 ]
  [ "$(credits_json)" = "[]" ]
  [[ "$output" == *"::warning::skipping a login with an invalid format: bad_name"* ]]
}

@test "build-credits skips an issue that belongs to another repository" {
  FIXTURE="$(details_json "$(pr_json 5 eve User NONE 7:frank:User:NONE:other/repo)")"
  build_credits
  [ "$status" -eq 0 ]
  [ "$(jq 'length' <<< "$(credits_json)")" -eq 1 ]
  [ "$(jq -c '.[0] | [.reported_and_fixed, .reported, .contributed]' <<< "$(credits_json)")" = '[[],[],[5]]' ]
}

@test "build-credits records reporter and author of the same issue as reported_and_fixed" {
  FIXTURE="$(details_json "$(pr_json 20 frank User NONE 21:frank:User:NONE)")"
  build_credits
  [ "$status" -eq 0 ]
  [ "$(jq -c '.[0].reported_and_fixed' <<< "$(credits_json)")" = '[{"issue":21,"prs":[20]}]' ]
  [ "$(jq -c '.[0].contributed' <<< "$(credits_json)")" = '[]' ]
  [ "$(jq -c '.[0].reported' <<< "$(credits_json)")" = '[]' ]
}

@test "build-credits drops a login gated on one item even if eligible on another" {
  FIXTURE="$(details_json "$(pr_json 31 gina User MEMBER 30:gina:User:NONE)")"
  build_credits
  [ "$status" -eq 0 ]
  [ "$(credits_json)" = "[]" ]
}

@test "build-credits merges logins that differ only by case" {
  FIXTURE="$(details_json "$(pr_json 40 Hank User NONE)" "$(pr_json 41 hank User NONE)")"
  build_credits
  [ "$status" -eq 0 ]
  [ "$(jq 'length' <<< "$(credits_json)")" -eq 1 ]
  [ "$(jq -r '.[0].login' <<< "$(credits_json)")" = Hank ]
  [ "$(jq -c '.[0].contributed' <<< "$(credits_json)")" = '[40,41]' ]
}

@test "build-credits drops an unmerged PR" {
  FIXTURE="$(details_json "$(pr_json 50 ivan User NONE | jq -c '.merged = false')")"
  build_credits
  [ "$status" -eq 0 ]
  [ "$(credits_json)" = "[]" ]
}

@test "build-credits skips a null PR element with a warning and keeps the rest" {
  FIXTURE="$(details_json "null" "$(pr_json 60 judy User NONE)")"
  build_credits
  [ "$status" -eq 0 ]
  [[ "$output" == *"::warning::a PR returned no data"* ]]
  [ "$(jq -r '.[0].login' <<< "$(credits_json)")" = judy ]
}

@test "build-credits sorts records by lowercased login" {
  FIXTURE="$(details_json "$(pr_json 70 zed User NONE)" "$(pr_json 71 Alpha User NONE)")"
  build_credits
  [ "$status" -eq 0 ]
  [ "$(jq -r '[.[].login] | join(",")' <<< "$(credits_json)")" = "Alpha,zed" ]
}

@test "build-credits returns [] for empty input" {
  FIXTURE="[]"
  build_credits
  [ "$status" -eq 0 ]
  [ "$(credits_json)" = "[]" ]
}

# ---- exclude list ----------------------------------------------------------

@test "build-credits drops a CREDIT_EXCLUDE_LOGINS login even when its association is NONE" {
  FIXTURE="$(details_json "$(pr_json 80 Maintainer1 User NONE)" "$(pr_json 81 other User NONE)")"
  export CREDIT_EXCLUDE_LOGINS=" maintainer1 ,x"
  build_credits
  [ "$status" -eq 0 ]
  [ "$(jq -r '[.[].login] | join(",")' <<< "$(credits_json)")" = other ]
}

@test "build-credits --exclude matches case-insensitively and ignores spaces" {
  FIXTURE="$(details_json "$(pr_json 82 Maintainer1 User CONTRIBUTOR)")"
  build_credits --exclude "  MAINTAINER1 , x "
  [ "$status" -eq 0 ]
  [ "$(credits_json)" = "[]" ]
}

@test "an empty or unset exclude list excludes nobody" {
  FIXTURE="$(details_json "$(pr_json 83 alice User NONE)")"
  export CREDIT_EXCLUDE_LOGINS=""
  build_credits
  [ "$(jq 'length' <<< "$(credits_json)")" -eq 1 ]
  unset CREDIT_EXCLUDE_LOGINS
  build_credits
  [ "$(jq 'length' <<< "$(credits_json)")" -eq 1 ]
}

# ---- mark-first-timers -----------------------------------------------------

@test "mark-first-timers reads the tag date from git and bounds the search by it" {
  make_history_repo
  write_search alice '{"total":1,"prs":[2345]}'
  echo '[{"login":"alice","first_time":false,"reported_and_fixed":[],"reported":[],"contributed":[2345]}]' > "$BATS_TEST_TMPDIR/records.json"
  run bash -c "bash '$SCRIPT' mark-first-timers --repo StyxWorks/charon --tag v0.10.0 < '$BATS_TEST_TMPDIR/records.json'"
  [ "$status" -eq 0 ]
  [ "$(jq -r '.[0].first_time' <<< "$output")" = true ]
  grep -q -- "author:alice" "$STUB_DIR/calls"
  grep -q -- "repo:StyxWorks/charon is:pr is:merged" "$STUB_DIR/calls"
  grep -q -- "merged:<=2026-01-02T03:04:05Z" "$STUB_DIR/calls"
}

@test "mark-first-timers gives false when a PR outside the release is merged earlier" {
  make_history_repo
  write_search bob '{"total":2,"prs":[100,2350]}'
  echo '[{"login":"bob","first_time":false,"reported_and_fixed":[],"reported":[],"contributed":[2350]}]' > "$BATS_TEST_TMPDIR/records.json"
  run bash -c "bash '$SCRIPT' mark-first-timers --repo StyxWorks/charon --tag v0.10.0 < '$BATS_TEST_TMPDIR/records.json'"
  [ "$status" -eq 0 ]
  [ "$(jq -r '.[0].first_time' <<< "$output")" = false ]
}

@test "mark-first-timers gives false when the search total exceeds the release count" {
  make_history_repo
  write_search carol '{"total":101,"prs":[2345]}'
  echo '[{"login":"carol","first_time":false,"reported_and_fixed":[],"reported":[],"contributed":[2345]}]' > "$BATS_TEST_TMPDIR/records.json"
  run bash -c "bash '$SCRIPT' mark-first-timers --repo StyxWorks/charon --tag v0.10.0 < '$BATS_TEST_TMPDIR/records.json'"
  [ "$status" -eq 0 ]
  [ "$(jq -r '.[0].first_time' <<< "$output")" = false ]
}

@test "mark-first-timers does not query a reporter-only person" {
  make_history_repo
  echo '[{"login":"dave","first_time":false,"reported_and_fixed":[],"reported":[{"issue":2329,"prs":[2338]}],"contributed":[]}]' > "$BATS_TEST_TMPDIR/records.json"
  run bash -c "bash '$SCRIPT' mark-first-timers --repo StyxWorks/charon --tag v0.10.0 < '$BATS_TEST_TMPDIR/records.json'"
  [ "$status" -eq 0 ]
  [ "$(jq -r '.[0].first_time' <<< "$output")" = false ]
  run grep -q "author:dave" "$STUB_DIR/calls"
  [ "$status" -ne 0 ]
}

@test "mark-first-timers ignores the FIRST_TIME_CONTRIBUTOR association and decides from history" {
  make_history_repo
  write_search erin '{"total":3,"prs":[1,2,2345]}'
  export FIXTURE
  FIXTURE="$(details_json "$(pr_json 2345 erin User FIRST_TIME_CONTRIBUTOR)")"
  run bash -c "printf '%s' \"\$FIXTURE\" | bash '$SCRIPT' build-credits --repo StyxWorks/charon | bash '$SCRIPT' mark-first-timers --repo StyxWorks/charon --tag v0.10.0"
  [ "$status" -eq 0 ]
  [ "$(jq -r '.[0].first_time' <<< "$output")" = false ]
}

@test "mark-first-timers retries a failing search and then exits 1" {
  make_history_repo
  export STUB_FAIL="search/issues" STUB_FAIL_CODE=500
  echo '[{"login":"alice","first_time":false,"reported_and_fixed":[],"reported":[],"contributed":[2345]}]' > "$BATS_TEST_TMPDIR/records.json"
  run bash -c "bash '$SCRIPT' mark-first-timers --repo StyxWorks/charon --tag v0.10.0 < '$BATS_TEST_TMPDIR/records.json'"
  [ "$status" -eq 1 ]
  [ "$(grep -c 'search/issues' "$STUB_DIR/calls")" -eq 3 ]
}

# ---- render-section --------------------------------------------------------

render() {
  export RECORDS
  run bash -c "printf '%s' \"\$RECORDS\" | bash '$SCRIPT' render-section"
}

@test "render-section formats each clause shape exactly" {
  RECORDS='[
    {"login":"PixelPusherDE","first_time":false,"reported_and_fixed":[],"reported":[{"issue":2329,"prs":[2338]}],"contributed":[]},
    {"login":"someuser","first_time":false,"reported_and_fixed":[{"issue":2301,"prs":[2310]}],"reported":[],"contributed":[]},
    {"login":"otheruser","first_time":false,"reported_and_fixed":[],"reported":[],"contributed":[2350]}
  ]'
  render
  [ "$status" -eq 0 ]
  [ "${lines[2]}" = "- @PixelPusherDE reported #2329, fixed in this release (#2338)" ]
  [ "${lines[3]}" = "- @someuser reported and fixed #2301 (#2310)" ]
  [ "${lines[4]}" = "- @otheruser contributed #2350" ]
}

@test "render-section joins several clauses with a semicolon and a space" {
  RECORDS='[
    {"login":"a","first_time":false,"reported_and_fixed":[],"reported":[{"issue":10,"prs":[12]}],"contributed":[15]},
    {"login":"b","first_time":false,"reported_and_fixed":[{"issue":20,"prs":[21]}],"reported":[{"issue":22,"prs":[23]}],"contributed":[]}
  ]'
  render
  [ "${lines[2]}" = "- @a reported #10, fixed in this release (#12); contributed #15" ]
  [ "${lines[3]}" = "- @b reported and fixed #20 (#21); reported #22, fixed in this release (#23)" ]
}

@test "render-section gives first-timers a sparkle line and sorts them to the top, stably" {
  RECORDS='[
    {"login":"bob","first_time":false,"reported_and_fixed":[],"reported":[],"contributed":[2350]},
    {"login":"zed","first_time":true,"reported_and_fixed":[],"reported":[],"contributed":[2346,2345]},
    {"login":"alpha","first_time":true,"reported_and_fixed":[],"reported":[{"issue":2329,"prs":[2338]}],"contributed":[]}
  ]'
  render
  [ "${lines[2]}" = "- 🎉 @zed — first-ever contribution to Charon! Thanks for #2345, #2346" ]
  [ "${lines[3]}" = "- 🎉 @alpha — first-ever contribution to Charon! Thanks for #2329, #2338" ]
  [ "${lines[4]}" = "- @bob contributed #2350" ]
}

@test "render-section wraps the block in markers with the heading, and empty input yields markers only" {
  RECORDS='[{"login":"a","first_time":false,"reported_and_fixed":[],"reported":[],"contributed":[1]}]'
  render
  [ "${lines[0]}" = "<!-- credit-contributors:start -->" ]
  [ "${lines[1]}" = "## 🙏 Thanks" ]
  [ "${lines[-1]}" = "<!-- credit-contributors:end -->" ]
  RECORDS='[]'
  render
  [ "$status" -eq 0 ]
  [ "$output" = "$(printf '<!-- credit-contributors:start -->\n<!-- credit-contributors:end -->')" ]
}

# ---- apply-section ---------------------------------------------------------

make_section() {
  printf '%s\n' '<!-- credit-contributors:start -->' '## 🙏 Thanks' '' '- @new contributed #7' '<!-- credit-contributors:end -->' > "$BATS_TEST_TMPDIR/section.md"
}

apply() {
  run bash "$SCRIPT" apply-section --body-file "$BATS_TEST_TMPDIR/body.md" \
    --section-file "$BATS_TEST_TMPDIR/section.md" --mode "$1"
}

@test "apply-section appends the section after the body with one blank line" {
  make_section
  printf 'Notes\n' > "$BATS_TEST_TMPDIR/body.md"
  apply add
  [ "$status" -eq 0 ]
  [ "$output" = "$(printf 'Notes\n\n<!-- credit-contributors:start -->\n## 🙏 Thanks\n\n- @new contributed #7\n<!-- credit-contributors:end -->')" ]
}

@test "apply-section trims trailing whitespace from the body" {
  make_section
  printf 'Notes   \n\n\n' > "$BATS_TEST_TMPDIR/body.md"
  apply add
  [ "$status" -eq 0 ]
  [ "${lines[0]}" = "Notes" ]
}

@test "apply-section add leaves an existing block alone (exit 3, no output)" {
  make_section
  printf 'Notes\n\n<!-- credit-contributors:start -->\nold\n<!-- credit-contributors:end -->\n' > "$BATS_TEST_TMPDIR/body.md"
  apply add
  [ "$status" -eq 3 ]
  [ -z "$output" ]
}

@test "apply-section replace swaps only the block and keeps text before and after" {
  make_section
  printf 'Before text\n\n<!-- credit-contributors:start -->\nold block\n<!-- credit-contributors:end -->\n\nAfter text\n' > "$BATS_TEST_TMPDIR/body.md"
  apply replace
  [ "$status" -eq 0 ]
  [[ "$output" == "Before text"* ]]
  [[ "$output" == *"- @new contributed #7"* ]]
  [[ "$output" != *"old block"* ]]
  [[ "$output" == *"After text" ]]
}

@test "apply-section refuses a hand-written heading in replace mode and leaves it alone in add mode" {
  make_section
  printf 'Notes\n\n## 🙏 Thanks\n\n- hand written\n' > "$BATS_TEST_TMPDIR/body.md"
  apply add
  [ "$status" -eq 3 ]
  apply replace
  [ "$status" -eq 1 ]
  [[ "$output" == *"hand-written Thanks section found"* ]]
}

@test "apply-section refuses unbalanced or duplicate markers in both modes" {
  make_section
  printf 'x\n<!-- credit-contributors:start -->\n' > "$BATS_TEST_TMPDIR/body.md"
  apply add
  [ "$status" -eq 1 ]
  apply replace
  [ "$status" -eq 1 ]
  printf '<!-- credit-contributors:start -->\n<!-- credit-contributors:end -->\n<!-- credit-contributors:start -->\n<!-- credit-contributors:end -->\n' > "$BATS_TEST_TMPDIR/body.md"
  apply replace
  [ "$status" -eq 1 ]
  apply add
  [ "$status" -eq 1 ]
}

@test "apply-section refuses a body over CREDIT_MAX_BODY" {
  make_section
  printf 'Notes\n' > "$BATS_TEST_TMPDIR/body.md"
  CREDIT_MAX_BODY=20 apply add
  [ "$status" -eq 1 ]
  [[ "$output" == *"over the 20 limit"* ]]
}

# ---- run -------------------------------------------------------------------

@test "run skips a draft or a missing release without any edit" {
  make_history_repo
  write_release true ""
  run_cc run --repo StyxWorks/charon --tag v0.10.0 --mode add
  [ "$status" -eq 0 ]
  run grep -q "release edit" "$STUB_DIR/calls"
  [ "$status" -ne 0 ]
  export STUB_FAIL="release view" STUB_FAIL_CODE=404
  run_cc run --repo StyxWorks/charon --tag v0.10.0 --mode add
  [ "$status" -eq 0 ]
  run grep -q "release edit" "$STUB_DIR/calls"
  [ "$status" -ne 0 ]
}

@test "run in add mode with markers present makes exactly one gh call" {
  make_history_repo
  write_release false "$(printf 'Notes\n\n<!-- credit-contributors:start -->\n<!-- credit-contributors:end -->')"
  run_cc run --repo StyxWorks/charon --tag v0.10.0 --mode add
  [ "$status" -eq 0 ]
  [ "$(wc -l < "$STUB_DIR/calls")" -eq 1 ]
}

@test "run dry-run prints the section and writes the gating table to the step summary, never editing" {
  make_history_repo
  write_pulls "$SHA_REL" '[{"number":2338,"merged_at":"2026-01-01T00:00:00Z"}]'
  write_graphql "$(pr_json 2338 Maintainer1 User MEMBER 2329:PixelPusherDE:User:NONE)"
  export GITHUB_STEP_SUMMARY="$BATS_TEST_TMPDIR/summary.md"
  run_cc run --repo StyxWorks/charon --tag v0.10.0 --mode dry-run
  [ "$status" -eq 0 ]
  [[ "$output" == *"- @PixelPusherDE reported #2329, fixed in this release (#2338)"* ]]
  [[ "$output" != *"Maintainer1"* ]]
  grep -qF '| `Maintainer1` | MEMBER | User | gated |' "$GITHUB_STEP_SUMMARY"
  grep -qF '| `PixelPusherDE` | NONE | User | credited |' "$GITHUB_STEP_SUMMARY"
  run grep -q "release edit" "$STUB_DIR/calls"
  [ "$status" -ne 0 ]
}

@test "run add on a published release without markers calls gh release edit once with the expected body" {
  make_history_repo
  write_release false "Release notes"
  write_pulls "$SHA_REL" '[{"number":2338,"merged_at":"2026-01-01T00:00:00Z"}]'
  write_graphql "$(pr_json 2338 Maintainer1 User MEMBER 2329:PixelPusherDE:User:NONE)"
  run_cc run --repo StyxWorks/charon --tag v0.10.0 --mode add
  [ "$status" -eq 0 ]
  [ "$(grep -c 'release edit' "$STUB_DIR/calls")" -eq 1 ]
  [ "$(cat "$STUB_DIR/edited.md")" = "$(printf 'Release notes\n\n<!-- credit-contributors:start -->\n## 🙏 Thanks\n\n- @PixelPusherDE reported #2329, fixed in this release (#2338)\n<!-- credit-contributors:end -->')" ]
}

@test "run add exits 0 without writing when a concurrent run credits the release before the re-check" {
  make_history_repo
  write_release false "Release notes" release-1
  write_release false "$(printf '<!-- credit-contributors:start -->\n<!-- credit-contributors:end -->')" release-2
  run_cc run --repo StyxWorks/charon --tag v0.10.0 --mode add
  [ "$status" -eq 0 ]
  [[ "$output" == *"already credited by a concurrent run"* ]]
  run grep -q "release edit" "$STUB_DIR/calls"
  [ "$status" -ne 0 ]
}

@test "run replace rewrites from the fresh body read at the re-check" {
  make_history_repo
  write_release false "Release notes" release-1
  write_release false "$(printf 'Kept\n\n<!-- credit-contributors:start -->\n- @old reported #1\n<!-- credit-contributors:end -->')" release-2
  write_pulls "$SHA_REL" '[{"number":2338,"merged_at":"2026-01-01T00:00:00Z"}]'
  write_graphql "$(pr_json 2338 Maintainer1 User MEMBER 2329:PixelPusherDE:User:NONE)"
  run_cc run --repo StyxWorks/charon --tag v0.10.0 --mode replace
  [ "$status" -eq 0 ]
  [ "$(grep -c 'release edit' "$STUB_DIR/calls")" -eq 1 ]
  grep -qF -- "- @PixelPusherDE reported #2329, fixed in this release (#2338)" "$STUB_DIR/edited.md"
  run grep -qF "@old" "$STUB_DIR/edited.md"
  [ "$status" -ne 0 ]
  grep -qF "Kept" "$STUB_DIR/edited.md"
}

@test "run writes nothing when any lookup fails" {
  make_history_repo
  write_release false "Release notes"
  export STUB_FAIL="/commits/" STUB_FAIL_CODE=500
  run_cc run --repo StyxWorks/charon --tag v0.10.0 --mode add
  [ "$status" -eq 1 ]
  run grep -q "release edit" "$STUB_DIR/calls"
  [ "$status" -ne 0 ]
}

# ---- AG1 guards (privacy: GitHub identities stay in GitHub release notes) ---

# release_body_leaks <dir>: non-test Go files that both call the GitHub API host
# and decode a release body field. Empty output means no leak.
release_body_leaks() {
  find "$1" -name '*.go' ! -name '*_test.go' -print0 \
    | xargs -0 -r grep -lF 'api.github.com' \
    | xargs -r grep -lF 'json:"body'
}

@test "AG1: no credit-contributors reference in the app, the changelog pipeline or the frontend source" {
  run grep -rlE 'credit[-_]contributors' \
    "$REPO_ROOT/backend" "$REPO_ROOT/frontend/src" \
    "$REPO_ROOT/scripts/generate-changelog.sh" "$REPO_ROOT/scripts/ci/check-changelog-data.sh"
  [ -z "$output" ]
}

@test "AG1: the credit script never references the in-app changelog data" {
  run grep -qF 'changelog.json' "$SCRIPT"
  [ "$status" -ne 0 ]
}

@test "AG1: no backend Go file reads a GitHub release body" {
  [ -z "$(release_body_leaks "$REPO_ROOT/backend")" ]
}

@test "AG1: the release-body guard flags a Go file that has both api.github.com and a body tag" {
  local fixture="$BATS_TEST_TMPDIR/leak"
  mkdir -p "$fixture"
  printf 'package x\n// api.github.com\ntype R struct { Body string `json:"body"` }\n' > "$fixture/leak.go"
  [ -n "$(release_body_leaks "$fixture")" ]
}
