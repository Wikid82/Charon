#!/usr/bin/env bash
# Credits outside contributors in GitHub release notes. It appends a
# marker-delimited "Thanks" section to a published release body, crediting
# people who reported an issue that a shipped PR closes and people who authored
# a shipped PR. Maintainers (OWNER, MEMBER, COLLABORATOR), bots, non-User
# accounts and anything listed in CREDIT_EXCLUDE_LOGINS are never credited.
#
# AG1 (privacy principle): GitHub identities are credited only in GitHub release notes, never read or written into `backend/`, `frontend/src/`, or the in-app What's New changelog pipeline.
#
# Subcommands:
#   resolve-target --event E --event-tag T --version V --mode M --ref R --repo O/N
#   precheck --repo O/N --tag vX.Y.Z --mode M --on-missing skip|fail
#   commit-range --tag vX.Y.Z
#   list-prs --repo O/N --range R                 (stdout: merged PR numbers)
#   fetch-pr-details --repo O/N                   (stdin: PR numbers; stdout: JSON array)
#   build-credits --repo O/N [--exclude L1,L2]    (stdin: PR details; stdout: credit records)
#   mark-first-timers --repo O/N --tag vX.Y.Z     (stdin: credit records)
#   render-section                                (stdin: credit records; stdout: marker block)
#   apply-section --body-file B --section-file S --mode add|replace
#   run --repo O/N --tag vX.Y.Z --mode dry-run|add|replace
#
# Exit status: 0 success or nothing to do, 1 failure, 2 usage or guard error.
# apply-section exits 3 in add mode when the body is already credited.
#
# Test seams: CREDIT_RETRY_ATTEMPTS (4), CREDIT_RETRY_DELAY (15 seconds, doubled
# on each attempt), CREDIT_MAX_BODY (125000 characters). CREDIT_EXCLUDE_LOGINS is
# a comma-separated, case-insensitive denylist of logins that are never credited.
set -euo pipefail

# CLI_NAME prefixes the messages that lib/cli-common.sh prints.
# shellcheck disable=SC2034
readonly CLI_NAME="credit-contributors"
# shellcheck source=lib/cli-common.sh
source "$(dirname "${BASH_SOURCE[0]}")/lib/cli-common.sh"

readonly TAG_RE='^v[0-9]+\.[0-9]+\.[0-9]+$'
readonly VERSION_RE='^[0-9]+\.[0-9]+\.[0-9]+$'
readonly REPO_RE='^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$'
# GitHub's login format. Anything else cannot be safely rendered into markdown.
readonly LOGIN_RE='^[A-Za-z0-9](-?[A-Za-z0-9]){0,38}$'
readonly CREDIT_START='<!-- credit-contributors:start -->'
readonly CREDIT_END='<!-- credit-contributors:end -->'
readonly THANKS_HEADING='## 🙏 Thanks'

CREDIT_RETRY_ATTEMPTS="${CREDIT_RETRY_ATTEMPTS:-4}"
CREDIT_RETRY_DELAY="${CREDIT_RETRY_DELAY:-15}"
CREDIT_MAX_BODY="${CREDIT_MAX_BODY:-125000}"

# shellcheck disable=SC2016  # jq programs use jq's own $variables, not shell ones
readonly PR_QUERY='query($owner: String!, $name: String!, $number: Int!) {
  repository(owner: $owner, name: $name) {
    pullRequest(number: $number) {
      number
      merged
      authorAssociation
      author { login __typename }
      closingIssuesReferences(first: 25) {
        totalCount
        nodes {
          number
          authorAssociation
          author { login __typename }
          repository { nameWithOwner }
        }
      }
    }
  }
}'

# jq definitions shared by the credit model and the gating diagnostics. The
# caller passes $repo (lowercase owner/name) and, where needed, $re and $excl.
# shellcheck disable=SC2016  # jq programs use jq's own $variables, not shell ones
readonly JQ_COMMON='
def lk: ascii_downcase;
def gated_assoc: . as $a | ["OWNER", "MEMBER", "COLLABORATOR"] | index($a) != null;
def refs_of_repo: (.closingIssuesReferences.nodes // [])[] | select(((.repository.nameWithOwner // "") | lk) == $repo);
def eligible: .typename == "User" and (.login | test($re));
'

# Turns each credit record into the flat, deterministic model described in the
# credit model. Pure jq: no I/O, so it is tested with fixtures.
# shellcheck disable=SC2016  # jq programs use jq's own $variables, not shell ones
readonly BUILD_JQ='
[ .[] | select(. != null and .merged == true) ] as $prs
| [ $prs[] | {
    number,
    login: (.author.login // ""),
    typename: (.author.__typename // ""),
    assoc: .authorAssociation,
    closes: [refs_of_repo | .number]
  } ] as $authors
| [ $prs[] | refs_of_repo | {
    issue: .number,
    login: (.author.login // ""),
    typename: (.author.__typename // ""),
    assoc: .authorAssociation
  } ] | unique_by(.issue) as $issues
| [ $authors[] | select(eligible) ] as $ea
| [ $issues[] | select(eligible) ] as $ei
| ($ea + $ei) as $erec
| ([ $erec[] | select(.assoc | gated_assoc) | .login | lk ] + $excl | unique) as $blocked
| ([ $erec[] | .login | lk ] | unique - $blocked) as $keys
| [ $keys[] as $k
    | ([ $erec[] | select((.login | lk) == $k) | .login ] | .[0]) as $name
    | ([ $ea[] | select((.login | lk) == $k) | .number ] | unique) as $own
    | [ $ei[] | select((.login | lk) == $k) | .issue as $i
        | ([ $authors[] | select(.closes | index($i) != null) | .number ] | unique) as $closers
        | ($closers - ($closers - $own)) as $mine
        | if ($mine | length) > 0
          then {kind: "fixed", issue: $i, prs: $mine}
          else {kind: "reported", issue: $i, prs: $closers}
          end
      ] as $clauses
    | {
        login: $name,
        first_time: false,
        reported_and_fixed: ([$clauses[] | select(.kind == "fixed") | {issue, prs}] | sort_by(.issue)),
        reported: ([$clauses[] | select(.kind == "reported") | {issue, prs}] | sort_by(.issue)),
        contributed: ($own - [$clauses[] | select(.kind == "fixed") | .prs[]])
      }
  ]
| map(select(((.reported_and_fixed + .reported) | length) > 0 or (.contributed | length) > 0))
| sort_by(.login | lk)
'

# Warnings for input that build-credits drops: a User login in a format GitHub
# never issues. Null PR elements are counted separately in warn_about_input.
# shellcheck disable=SC2016  # jq programs use jq's own $variables, not shell ones
readonly WARN_JQ='
[ .[] | select(. != null)
  | (.author, ((.closingIssuesReferences.nodes // [])[] | .author))
  | select(. != null and .__typename == "User" and (((.login // "") | test($re)) | not))
  | "::warning::skipping a login with an invalid format: \(.login // "<empty>")"
] | unique | .[]
'

# One row per login seen in the PR details, for the dry-run step summary. The
# decision is the outcome build-credits would reach for that login.
# shellcheck disable=SC2016  # jq programs use jq's own $variables, not shell ones
readonly DIAG_JQ='
[ .[] | select(. != null and .merged == true)
  | ([{login: (.author.login // ""), typename: (.author.__typename // ""), assoc: .authorAssociation}]
     + [refs_of_repo | {login: (.author.login // ""), typename: (.author.__typename // ""), assoc: .authorAssociation}])
  | .[] ]
| map(select(.login != ""))
| group_by(.login | lk)
| map({login: .[0].login, typenames: (map(.typename) | unique), assocs: (map(.assoc) | unique)})
| map(. + {decision:
    (if (.typenames | all(. == "User")) | not then "bot"
     elif (.login | test($re)) | not then "invalid"
     elif (.assocs | any(gated_assoc)) then "gated"
     elif (.login | lk | IN($excl[])) then "excluded"
     else "credited" end)})
| sort_by(.login | lk)
| .[]
| "| `\(.login)` | \(.assocs | join(", ")) | \(.typenames | join(", ")) | \(.decision) |"
'

WORK_DIR=""
# Set by release_lookup and gh_lookup_404 (see those functions).
LOOKUP_MISSING=0
RELEASE_STATE=""
RELEASE_BODY_FILE=""

note() {
  echo "${CLI_NAME}: $*" >&2
}

require_repo() {
  [[ "${1:-}" =~ $REPO_RE ]] || die_usage "--repo must be OWNER/NAME: ${1:-<empty>}"
}

require_tag() {
  [[ "${1:-}" =~ $TAG_RE ]] || die_usage "tag must be vX.Y.Z: ${1:-<empty>}"
}

require_mode() {
  case "${1:-}" in
    dry-run | add | replace) ;;
    *) die_usage "--mode must be dry-run, add or replace: ${1:-<empty>}" ;;
  esac
}

# Every GitHub lookup that can be retried goes through here.
credit_retry() {
  retry_cmd --attempts "$CREDIT_RETRY_ATTEMPTS" --delay "$CREDIT_RETRY_DELAY" --backoff -- "$@"
}

# gh_lookup_404 <out-file> <gh args...>: one gh call whose stdout goes to
# <out-file>. An HTTP 404 (or "release not found") is not a failure: it sets
# LOOKUP_MISSING=1 and returns 0, so credit_retry does not retry it. Any other
# failure returns 1 so credit_retry retries it.
gh_lookup_404() {
  local out="$1" err="$1.err"
  shift
  if gh "$@" > "$out" 2> "$err"; then
    rm -f "$err"
    return 0
  fi
  if grep -qiE 'HTTP 404|release not found' "$err"; then
    : > "$out"
    rm -f "$err"
    LOOKUP_MISSING=1
    return 0
  fi
  cat "$err" >&2
  return 1
}

# release_lookup <repo> <tag>: sets RELEASE_STATE to missing, draft or published,
# and RELEASE_BODY_FILE to the body text when the release exists.
release_lookup() {
  local repo="$1" tag="$2" out="$WORK_DIR/release.json"
  LOOKUP_MISSING=0
  credit_retry gh_lookup_404 "$out" release view "$tag" --repo "$repo" --json isDraft,body
  if (( LOOKUP_MISSING )); then
    RELEASE_STATE=missing
    RELEASE_BODY_FILE=""
    return 0
  fi
  if [[ "$(jq -r '.isDraft' "$out")" == true ]]; then
    RELEASE_STATE=draft
  else
    RELEASE_STATE=published
  fi
  RELEASE_BODY_FILE="$WORK_DIR/body.md"
  jq -r '.body // ""' "$out" > "$RELEASE_BODY_FILE"
}

# trim_trailing <text>: removes trailing whitespace.
trim_trailing() {
  local text="$1"
  printf '%s' "${text%"${text##*[![:space:]]}"}"
}

# classify_body <file>: prints one state for the release body.
#   none     no markers and no hand-written heading
#   heading  no markers, but a hand-written "## 🙏 Thanks" heading
#   pair     exactly one start marker followed by one end marker
#   broken   unbalanced, duplicated or misordered markers
classify_body() {
  local file="$1" body starts ends
  body="$(cat "$file")"
  starts="$(grep -cF -- "$CREDIT_START" "$file" || true)"
  ends="$(grep -cF -- "$CREDIT_END" "$file" || true)"
  if (( starts == 0 && ends == 0 )); then
    if grep -qxF -- "$THANKS_HEADING" "$file"; then
      echo heading
    else
      echo none
    fi
  elif (( starts == 1 && ends == 1 )) && [[ "$body" == *"$CREDIT_START"*"$CREDIT_END"* ]]; then
    echo pair
  else
    echo broken
  fi
}

# apply_section <body-file> <section-file> <add|replace>: prints the new body
# and returns 0. In add mode, returns 3 with no output when the body is already
# credited. Refuses (exit 1 via fail) on a hand-written heading in replace mode,
# on broken markers, and on a body over CREDIT_MAX_BODY characters.
apply_section() {
  local body_file="$1" section_file="$2" mode="$3" state body section new length
  state="$(classify_body "$body_file")"
  body="$(trim_trailing "$(cat "$body_file")")"
  section="$(trim_trailing "$(cat "$section_file")")"
  case "$state" in
    none)
      if [[ -n "$body" ]]; then
        new="${body}"$'\n\n'"${section}"
      else
        new="$section"
      fi
      ;;
    heading)
      if [[ "$mode" == add ]]; then
        echo "::warning::hand-written ${THANKS_HEADING} section found without markers; leaving it unchanged" >&2
        return 3
      fi
      fail "hand-written Thanks section found; remove it or add the markers, then re-run"
      ;;
    pair)
      if [[ "$mode" == add ]]; then
        return 3
      fi
      new="${body%%"$CREDIT_START"*}${section}${body#*"$CREDIT_END"}"
      ;;
    *)
      fail "credit markers are unbalanced or duplicated in the release body; repair it by hand"
      ;;
  esac
  new="$(trim_trailing "$new")"
  length="$(printf '%s' "$new" | jq -Rs 'length')"
  (( length <= CREDIT_MAX_BODY )) || fail "new release body would be ${length} characters, over the ${CREDIT_MAX_BODY} limit"
  printf '%s\n' "$new"
}

# exclude_json <csv>: the exclude list as a lowercase JSON array. Blanks and
# surrounding spaces are ignored, so an unset or empty value excludes nobody.
exclude_json() {
  jq -cn --arg s "$1" \
    '$s | split(",") | map(gsub("^\\s+|\\s+$"; "") | ascii_downcase) | map(select(length > 0))'
}

# warn_about_input <details-file>: reports the inputs build-credits drops.
warn_about_input() {
  local input="$1" nulls i
  nulls="$(jq '[.[] | select(. == null)] | length' "$input")"
  for (( i = 0; i < nulls; i++ )); do
    echo "::warning::a PR returned no data (deleted or transferred?); skipping" >&2
  done
  jq -r --arg re "$LOGIN_RE" "$WARN_JQ" "$input" >&2
}

# ---- resolve-target --------------------------------------------------------

print_target() {
  printf 'tag=%s\nmode=%s\non_missing=%s\n' "$1" "$2" "$3"
}

# latest_release_tag <repo>: prints the latest release tag, or nothing on 404.
latest_release_tag() {
  local out="$WORK_DIR/latest-tag"
  LOOKUP_MISSING=0
  credit_retry gh_lookup_404 "$out" api "repos/$1/releases/latest" --jq .tag_name
  if (( LOOKUP_MISSING )); then
    return 0
  fi
  cat "$out"
}

cmd_resolve_target() {
  parse_flags --event --event-tag --version --mode --ref --repo -- "$@"
  local event="${FLAGS[--event]:-}"
  local event_tag="${FLAGS[--event-tag]:-}"
  local version="${FLAGS[--version]:-}"
  local mode="${FLAGS[--mode]:-}"
  local ref="${FLAGS[--ref]:-}"
  local repo="${FLAGS[--repo]:-}"
  local tag
  case "$event" in
    release)
      require_tag "$event_tag"
      print_target "$event_tag" add skip
      ;;
    workflow_run)
      require_repo "$repo"
      tag="$(latest_release_tag "$repo")"
      if [[ -z "$tag" ]]; then
        echo "tag="
        return 0
      fi
      require_tag "$tag"
      print_target "$tag" add skip
      ;;
    workflow_dispatch)
      [[ "$version" =~ $VERSION_RE ]] || die_usage "--version must be X.Y.Z: ${version:-<empty>}"
      require_mode "$mode"
      if [[ "$mode" != dry-run && "$ref" != refs/heads/main ]]; then
        die_usage "${mode} requires --ref refs/heads/main, got: ${ref:-<empty>}"
      fi
      print_target "v${version}" "$mode" fail
      ;;
    *) die_usage "unknown event: ${event:-<empty>}" ;;
  esac
}

# ---- precheck --------------------------------------------------------------

cmd_precheck() {
  parse_flags --repo --tag --mode --on-missing -- "$@"
  local repo="${FLAGS[--repo]:-}" tag="${FLAGS[--tag]:-}" \
    mode="${FLAGS[--mode]:-}" on_missing="${FLAGS[--on-missing]:-}" state
  require_repo "$repo"
  require_tag "$tag"
  require_mode "$mode"
  case "$on_missing" in
    skip | fail) ;;
    *) die_usage "--on-missing must be skip or fail: ${on_missing:-<empty>}" ;;
  esac

  release_lookup "$repo" "$tag"
  case "$RELEASE_STATE" in
    missing | draft)
      if [[ "$on_missing" == fail ]]; then
        fail "release ${tag} not found or still a draft"
      fi
      note "release ${tag} not found or still a draft; it will be credited once published"
      echo "needed=false"
      ;;
    published)
      state="$(classify_body "$RELEASE_BODY_FILE")"
      if [[ "$mode" == add && ( "$state" == pair || "$state" == heading ) ]]; then
        note "${tag} already has a Thanks section; add mode leaves it unchanged"
        echo "needed=false"
      else
        echo "needed=true"
      fi
      ;;
  esac
}

# ---- commit-range ----------------------------------------------------------

cmd_commit_range() {
  parse_flags --tag -- "$@"
  local tag="${FLAGS[--tag]:-}" tags prev="" listed
  require_tag "$tag"
  # Same walk as scripts/generate-changelog.sh: semver-sorted v* tags, and the
  # range starts at the tag immediately before this one.
  tags="$(git tag -l 'v*' --sort=v:refname)"
  if ! grep -qxF -- "$tag" <<< "$tags"; then
    fail "tag ${tag} not found in the local clone; fetch full history with tags"
  fi
  while IFS= read -r listed; do
    if [[ "$listed" == "$tag" ]]; then
      break
    fi
    prev="$listed"
  done <<< "$tags"
  if [[ -n "$prev" ]]; then
    echo "${prev}..${tag}"
  else
    echo "$tag"
  fi
}

# ---- list-prs --------------------------------------------------------------

cmd_list_prs() {
  parse_flags --repo --range -- "$@"
  local repo="${FLAGS[--repo]:-}" range="${FLAGS[--range]:-}"
  local shas="$WORK_DIR/shas" numbers="$WORK_DIR/pr-numbers" sha pulls
  require_repo "$repo"
  [[ -n "$range" ]] || die_usage "--range is required"
  git log --no-merges "$range" --pretty=%H > "$shas" || fail "cannot list commits in range ${range}"
  : > "$numbers"
  while IFS= read -r sha; do
    pulls="$(credit_retry gh api "repos/${repo}/commits/${sha}/pulls")"
    jq -r '.[] | select(.merged_at != null) | .number' <<< "$pulls" >> "$numbers"
  done < "$shas"
  sort -n -u "$numbers"
}

# ---- fetch-pr-details ------------------------------------------------------

cmd_fetch_pr_details() {
  parse_flags --repo -- "$@"
  local repo="${FLAGS[--repo]:-}" owner name number input="$WORK_DIR/fetch-in"
  local raw="$WORK_DIR/fetch-raw" array="$WORK_DIR/fetch-array"
  require_repo "$repo"
  owner="${repo%%/*}"
  name="${repo#*/}"
  cat > "$input"
  : > "$raw"
  while IFS= read -r number; do
    [[ -n "$number" ]] || continue
    credit_retry gh api graphql -f query="$PR_QUERY" -F owner="$owner" -F name="$name" \
      -F number="$number" --jq '.data.repository.pullRequest' >> "$raw"
  done < "$input"
  jq -s '.' "$raw" > "$array"
  jq -r '.[] | select(. != null and ((.closingIssuesReferences.totalCount // 0) > 25))
    | "::warning::PR #\(.number) closes more than 25 issues; only the first 25 are credited"' "$array" >&2
  cat "$array"
}

# ---- build-credits ---------------------------------------------------------

cmd_build_credits() {
  parse_flags --repo --exclude -- "$@"
  local repo="${FLAGS[--repo]:-}" exclude input="$WORK_DIR/build-in" excl
  require_repo "$repo"
  if [[ -n "${FLAGS[--exclude]+set}" ]]; then
    exclude="${FLAGS[--exclude]}"
  else
    exclude="${CREDIT_EXCLUDE_LOGINS:-}"
  fi
  excl="$(exclude_json "$exclude")"
  cat > "$input"
  warn_about_input "$input"
  jq --arg repo "${repo,,}" --arg re "$LOGIN_RE" --argjson excl "$excl" \
    "${JQ_COMMON}${BUILD_JQ}" "$input"
}

# ---- mark-first-timers -----------------------------------------------------

cmd_mark_first_timers() {
  parse_flags --repo --tag -- "$@"
  local repo="${FLAGS[--repo]:-}" tag="${FLAGS[--tag]:-}" iso date records="$WORK_DIR/records"
  local people="$WORK_DIR/people" verdicts="{}" entry login prs_json query result first_time
  require_repo "$repo"
  require_tag "$tag"
  iso="$(git log -1 --format=%cI "$tag")" || fail "cannot read the commit date of ${tag}"
  date="$(date -u -d "$iso" +%Y-%m-%dT%H:%M:%SZ)"
  cat > "$records"
  # People with a PR in this release: their own PRs are contributed plus the
  # fixes for the issues they reported.
  jq -c '.[] | select((.contributed + [.reported_and_fixed[].prs[]]) | length > 0)
    | {login, prs: ((.contributed + [.reported_and_fixed[].prs[]]) | unique)}' "$records" > "$people"
  while IFS= read -r entry; do
    login="$(jq -r '.login' <<< "$entry")"
    prs_json="$(jq -c '.prs' <<< "$entry")"
    query="repo:${repo} is:pr is:merged author:${login} merged:<=${date}"
    result="$(credit_retry gh api -X GET search/issues -f q="$query" -f per_page=100 \
      --jq '{total: .total_count, prs: [.items[].number]}')"
    first_time="$(jq -c --argjson rel "$prs_json" \
      '.total <= ($rel | length) and (all(.prs[]; . as $p | $rel | index($p) != null))' <<< "$result")"
    verdicts="$(jq -c --arg l "$login" --argjson v "$first_time" '. + {($l): $v}' <<< "$verdicts")"
  done < "$people"
  jq --argjson v "$verdicts" 'map(.first_time = ($v[.login] // false))' "$records"
}

# ---- render-section --------------------------------------------------------

cmd_render_section() {
  jq -r --arg start "$CREDIT_START" --arg end "$CREDIT_END" --arg heading "$THANKS_HEADING" '
    def refs($ns): $ns | unique | map("#" + tostring) | join(", ");
    def all_numbers: [.reported_and_fixed[] | .issue, .prs[]] + [.reported[] | .issue, .prs[]] + .contributed;
    def line:
      if .first_time then
        "- 🎉 @\(.login) — first-ever contribution to Charon! Thanks for \(refs(all_numbers))"
      else
        "- @\(.login) " + ([
          (.reported_and_fixed[] | "reported and fixed \(refs([.issue])) (\(refs(.prs)))"),
          (.reported[] | "reported \(refs([.issue])), fixed in this release (\(refs(.prs)))"),
          (if (.contributed | length) > 0 then "contributed \(refs(.contributed))" else empty end)
        ] | join("; "))
      end;
    if length == 0 then [$start, $end]
    else [$start, $heading, ""] + (sort_by(.first_time | not) | map(line)) + [$end]
    end
    | .[]'
}

# ---- apply-section ---------------------------------------------------------

cmd_apply_section() {
  parse_flags --body-file --section-file --mode -- "$@"
  local body_file="${FLAGS[--body-file]:-}" section_file="${FLAGS[--section-file]:-}" \
    mode="${FLAGS[--mode]:-}"
  case "$mode" in
    add | replace) ;;
    *) die_usage "--mode must be add or replace: ${mode:-<empty>}" ;;
  esac
  [[ -f "$body_file" ]] || die_usage "--body-file not found: ${body_file:-<empty>}"
  [[ -f "$section_file" ]] || die_usage "--section-file not found: ${section_file:-<empty>}"
  apply_section "$body_file" "$section_file" "$mode"
}

# ---- diagnostics and run ---------------------------------------------------

# diagnostics_table <repo> <details-file>: the gating table for the step summary.
diagnostics_table() {
  local repo="$1" details="$2" excl
  excl="$(exclude_json "${CREDIT_EXCLUDE_LOGINS:-}")"
  printf '%s\n' '### Gating diagnostics' '' '| Login | Association | Type | Decision |' '| --- | --- | --- | --- |'
  jq -r --arg repo "${repo,,}" --arg re "$LOGIN_RE" --argjson excl "$excl" \
    "${JQ_COMMON}${DIAG_JQ}" "$details"
}

# collect_section <repo> <tag> <out-file>: runs the credit pipeline for one tag.
# Intermediate files stay in WORK_DIR so dry-run can show the gating table.
collect_section() {
  local repo="$1" tag="$2" out="$3" range
  range="$(cmd_commit_range --tag "$tag")"
  cmd_list_prs --repo "$repo" --range "$range" > "$WORK_DIR/prs.txt"
  cmd_fetch_pr_details --repo "$repo" < "$WORK_DIR/prs.txt" > "$WORK_DIR/details.json"
  cmd_build_credits --repo "$repo" < "$WORK_DIR/details.json" > "$WORK_DIR/credits.json"
  cmd_mark_first_timers --repo "$repo" --tag "$tag" < "$WORK_DIR/credits.json" > "$WORK_DIR/marked.json"
  cmd_render_section < "$WORK_DIR/marked.json" > "$out"
}

cmd_run() {
  parse_flags --repo --tag --mode -- "$@"
  local repo="${FLAGS[--repo]:-}" tag="${FLAGS[--tag]:-}" mode="${FLAGS[--mode]:-}"
  local section="$WORK_DIR/section.md" new_body="$WORK_DIR/new-body.md" rc=0 state
  require_repo "$repo"
  require_tag "$tag"
  require_mode "$mode"

  release_lookup "$repo" "$tag"
  if [[ "$RELEASE_STATE" != published ]]; then
    note "release ${tag} not found or still a draft; nothing to credit"
    return 0
  fi
  if [[ "$mode" == add ]]; then
    state="$(classify_body "$RELEASE_BODY_FILE")"
    if [[ "$state" == pair || "$state" == heading ]]; then
      note "${tag} already has a Thanks section; nothing to add"
      return 0
    fi
  fi

  collect_section "$repo" "$tag" "$section"
  if [[ "$mode" == dry-run ]]; then
    cat "$section"
    if [[ -n "${GITHUB_STEP_SUMMARY:-}" ]]; then
      {
        cat "$section"
        echo
        diagnostics_table "$repo" "$WORK_DIR/details.json"
      } >> "$GITHUB_STEP_SUMMARY"
    fi
    return 0
  fi

  if apply_section "$RELEASE_BODY_FILE" "$section" "$mode" > "$new_body"; then
    rc=0
  else
    rc=$?
  fi
  if (( rc == 3 )); then
    note "${tag} already has a Thanks section; nothing to change"
    return 0
  fi

  # Re-check right before the write: a concurrent run may have credited the
  # release since the first lookup (see the workflow concurrency notes).
  release_lookup "$repo" "$tag"
  [[ "$RELEASE_STATE" == published ]] || fail "release ${tag} is no longer published; nothing written"
  rc=0
  if apply_section "$RELEASE_BODY_FILE" "$section" "$mode" > "$new_body"; then
    rc=0
  else
    rc=$?
  fi
  if (( rc == 3 )); then
    note "already credited by a concurrent run; nothing written"
    return 0
  fi
  credit_retry gh release edit "$tag" --repo "$repo" --notes-file "$new_body"
  note "updated the Thanks section of ${tag}"
}

main() {
  (( $# > 0 )) || die_usage "usage: credit-contributors.sh <resolve-target|precheck|commit-range|list-prs|fetch-pr-details|build-credits|mark-first-timers|render-section|apply-section|run> [flags]"
  WORK_DIR="$(mktemp -d)"
  trap 'rm -rf "$WORK_DIR"' EXIT
  local subcommand="$1"
  shift
  case "$subcommand" in
    resolve-target) cmd_resolve_target "$@" ;;
    precheck) cmd_precheck "$@" ;;
    commit-range) cmd_commit_range "$@" ;;
    list-prs) cmd_list_prs "$@" ;;
    fetch-pr-details) cmd_fetch_pr_details "$@" ;;
    build-credits) cmd_build_credits "$@" ;;
    mark-first-timers) cmd_mark_first_timers "$@" ;;
    render-section) cmd_render_section "$@" ;;
    apply-section) cmd_apply_section "$@" ;;
    run) cmd_run "$@" ;;
    *) die_usage "unknown subcommand: ${subcommand}" ;;
  esac
}

main "$@"
