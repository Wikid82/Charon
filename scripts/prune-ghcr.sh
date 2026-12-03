#!/usr/bin/env bash
# shellcheck disable=SC2154  # dry_run, cutoff_ts, build_cutoff_ts come from lib/prune-common.sh
set -euo pipefail
# Command substitutions inherit set -e, so a failed curl or jq inside $(...) aborts the run.
shopt -s inherit_errexit
# prune-ghcr.sh
# Deletes old container images from GitHub Container Registry (GHCR)
# according to retention and protection rules.
#
# Retention classes (see scripts/lib/prune-common.sh):
#   protected - any tag matches PROTECTED_REGEX (semver, latest, main, develop): never deleted
#   attached  - sha256-<digest>[.sig|.att|.sbom] referrer tags: kept while their subject digest
#               is referenced by a retained version, otherwise deleted after BUILD_KEEP_DAYS
#   build     - every tag matches BUILD_TAG_REGEX (build-*, <branch>-<sha>, bare sha):
#               deleted after BUILD_KEEP_DAYS; exempt from the KEEP_LAST_N shield
#   aged      - any other tagged version (nightly-*, pr-*, ...): deleted after KEEP_DAYS,
#               except the KEEP_LAST_N newest
#   untagged  - deleted after KEEP_DAYS when PRUNE_UNTAGGED=true (not subject to KEEP_LAST_N)
#
# Referenced set: every version that is retained is a root. From each root the script
# walks the digests it references (index children, attestation manifests) and its
# referrers (the sha256-<digest> fallback tag), recursively. No version whose digest is
# in that set is ever deleted, whatever its class. If any registry lookup in the walk
# fails or returns something unparseable, the referenced set is incomplete, so the run
# deletes nothing and exits 1.
#
# Exits 1 when any delete is refused or the referenced set could not be built. The GHCR
# versions API reports no size, so no byte accounting is done.

OWNER=${OWNER:-${GITHUB_REPOSITORY_OWNER:-Wikid82}}
IMAGE_NAME=${IMAGE_NAME:-charon}

KEEP_DAYS=${KEEP_DAYS:-30}
KEEP_LAST_N=${KEEP_LAST_N:-30}
BUILD_KEEP_DAYS=${BUILD_KEEP_DAYS:-7}

DRY_RUN=${DRY_RUN:-false}
PRUNE_UNTAGGED=${PRUNE_UNTAGGED:-true}

LOG_PREFIX="[prune-ghcr]"

# shellcheck source=scripts/lib/prune-common.sh
source "$(dirname "${BASH_SOURCE[0]}")/lib/prune-common.sh"

require curl
require jq
require base64
require sha256sum
prune_init_state
load_tag_patterns

echo "$LOG_PREFIX starting with OWNER=$OWNER IMAGE_NAME=$IMAGE_NAME KEEP_DAYS=$KEEP_DAYS BUILD_KEEP_DAYS=$BUILD_KEEP_DAYS KEEP_LAST_N=$KEEP_LAST_N DRY_RUN=$dry_run"
echo "$LOG_PREFIX PROTECTED_REGEX=$PROTECTED_REGEX PRUNE_UNTAGGED=$PRUNE_UNTAGGED"
echo "$LOG_PREFIX BUILD_TAG_REGEX=$BUILD_TAG_REGEX ATTACHED_TAG_REGEX=$ATTACHED_TAG_REGEX"

# Accepted by the registry so it returns indexes and single manifests in their own media type.
MANIFEST_ACCEPT='application/vnd.oci.image.index.v1+json,application/vnd.docker.distribution.manifest.list.v2+json,application/vnd.oci.image.manifest.v1+json,application/vnd.docker.distribution.manifest.v2+json'

# Digests that must never be deleted, filled by ghcr_close_over. Only trusted when
# ghcr_close_over returns 0.
declare -A REFERENCED=()
REG_TOKEN=""

# Request tuning. Tests set GHCR_BACKOFF_BASE=0 so retries never sleep for real.
GHCR_MAX_ATTEMPTS=${GHCR_MAX_ATTEMPTS:-4}
GHCR_BACKOFF_BASE=${GHCR_BACKOFF_BASE:-2}
GHCR_TIMEOUT=${GHCR_TIMEOUT:-30}
# Every HTTP request appends one line here, so the run can report how many it made.
GHCR_REQUEST_LOG=$(mktemp)
trap 'rm -f "$GHCR_REQUEST_LOG"' EXIT

ghcr_github_auth() { echo "Authorization: Bearer $GITHUB_TOKEN"; }
ghcr_registry_auth() { echo "Authorization: Bearer $REG_TOKEN"; }

# ghcr_get <auth_fn> <reauth_fn|""> <outfile> <url> [curl args...]
# Authenticated GET with bounded retries: transport failures (000), 429 and 5xx back off
# exponentially for up to GHCR_MAX_ATTEMPTS requests. A 401 runs <reauth_fn> once and retries.
# Prints the final HTTP status; the body is written to outfile.
ghcr_get() {
  local auth_fn="$1" reauth_fn="$2" out="$3" url="$4" code attempt refreshed=false
  shift 4
  for (( attempt = 1; attempt <= GHCR_MAX_ATTEMPTS; attempt++ )); do
    echo request >> "$GHCR_REQUEST_LOG"
    code=$(curl -sS --max-time "$GHCR_TIMEOUT" -o "$out" -w '%{http_code}' \
      -H "$("$auth_fn")" "$@" "$url") || code=000
    if [[ "$code" == "401" && -n "$reauth_fn" && "$refreshed" == false ]]; then
      refreshed=true
      echo "$LOG_PREFIX credential rejected (http=401); refreshing and retrying" >&2
      "$reauth_fn" || break
      continue
    fi
    case "$code" in
      000|429|5??)
        if (( attempt < GHCR_MAX_ATTEMPTS )); then
          sleep $(( GHCR_BACKOFF_BASE * (1 << (attempt - 1)) ))
          continue
        fi
        ;;
    esac
    break
  done
  printf '%s' "$code"
}

# ghcr_list_all_versions_json <orgs|users>
# Prints every version as one JSON array. Returns 3 when the namespace does not exist (a
# genuine 404 Not Found) and 1 on any other failure: a transport error, a non-200 status, a
# page that is not an array of {id, name} objects, or a failed merge. A partial listing is
# never printed, because a lost page can hide the roots of retained digests.
ghcr_list_all_versions_json() {
  local namespace_type="$1" page=1 url code body count all='[]'
  body=$(mktemp)
  while :; do
    url="https://api.github.com/${namespace_type}/${OWNER}/packages/container/${IMAGE_NAME}/versions?per_page=100&page=$page"
    code=$(ghcr_get ghcr_github_auth "" "$body" "$url" \
      -H "Accept: application/vnd.github+json" -H "X-GitHub-Api-Version: 2022-11-28")

    if [[ "$code" == "404" ]] && jq -e '.message == "Not Found"' "$body" >/dev/null 2>&1; then
      rm -f "$body"
      return 3
    fi
    if [[ "$code" != "200" ]]; then
      echo "$LOG_PREFIX GHCR ${namespace_type} versions page $page failed (http=$code)" >&2
      rm -f "$body"
      return 1
    fi
    if ! jq -e 'type == "array" and all(.[]; type == "object" and has("id") and has("name"))' "$body" >/dev/null 2>&1; then
      echo "$LOG_PREFIX GHCR ${namespace_type} versions page $page is not a list of versions" >&2
      rm -f "$body"
      return 1
    fi

    count=$(jq -r 'length' "$body")
    if (( count == 0 )); then
      break
    fi
    if ! all=$(jq -c -s '.[0] + .[1]' <(printf '%s' "$all") "$body"); then
      echo "$LOG_PREFIX GHCR ${namespace_type} versions page $page could not be merged" >&2
      rm -f "$body"
      return 1
    fi
    page=$((page + 1))
  done

  rm -f "$body"
  printf '%s' "$all"
}

# ghcr_registry_token: exchanges the GITHUB_TOKEN for a pull-scoped registry token.
# Returns 1 when no token comes back.
ghcr_registry_token() {
  local auth resp
  auth=$(printf '%s:%s' "$OWNER" "$GITHUB_TOKEN" | base64 -w0)
  resp=$(curl -sS --max-time "$GHCR_TIMEOUT" -H "Authorization: Basic $auth" \
    "https://ghcr.io/token?service=ghcr.io&scope=repository:${OWNER,,}/${IMAGE_NAME}:pull" || true)
  REG_TOKEN=$(echo "$resp" | jq -r '.token // empty' 2>/dev/null || true)
  [[ -n "$REG_TOKEN" ]]
}

# ghcr_fetch_manifest <reference> <outfile>
# GETs /v2/<owner>/<image>/manifests/<reference> (a digest or a tag) with retries. Prints
# the HTTP status; the body goes to outfile.
ghcr_fetch_manifest() {
  ghcr_get ghcr_registry_auth ghcr_registry_token "$2" \
    "https://ghcr.io/v2/${OWNER,,}/${IMAGE_NAME}/manifests/$1" -H "Accept: $MANIFEST_ACCEPT"
}

# ghcr_child_digests <json-file>
# Prints the digests listed in an index's or referrer list's .manifests. Returns 1 when
# the document is not an object, .manifests is not an array, or a digest is malformed.
ghcr_child_digests() {
  jq -e 'type == "object"
    and ((.manifests // []) | type == "array")
    and all((.manifests // [])[]; (.digest // "") | test("^sha256:[0-9a-f]{64}$"))' \
    "$1" >/dev/null 2>&1 || return 1
  jq -r '(.manifests // [])[].digest' "$1"
}

# ghcr_references <digest>
# Prints the digests that <digest> references directly: its index children (platform and
# attestation manifests), its referrers listed by the sha256-<hex> fallback tag, and the
# referrer index's own digest (computed from its bytes), which is a manifest in the registry
# too. A missing fallback tag (404) means no referrers. Returns 1 on any failure.
ghcr_references() {
  local digest="$1" code manifest referrers children status=0
  manifest=$(mktemp)
  referrers=$(mktemp)
  children=$(mktemp)

  code=$(ghcr_fetch_manifest "$digest" "$manifest")
  if [[ "$code" != "200" ]] || ! ghcr_child_digests "$manifest" > "$children" 2>/dev/null; then
    echo "$LOG_PREFIX GHCR manifest $digest unavailable or unparseable (http=$code)" >&2
    status=1
  fi

  if (( status == 0 )); then
    code=$(ghcr_fetch_manifest "${digest/:/-}" "$referrers")
    case "$code" in
      200)
        if ! ghcr_child_digests "$referrers" >> "$children" 2>/dev/null; then
          echo "$LOG_PREFIX GHCR referrer list for $digest is unparseable" >&2
          status=1
        else
          echo "sha256:$(sha256sum "$referrers" | cut -d' ' -f1)" >> "$children"
        fi
        ;;
      404) ;;
      *)
        echo "$LOG_PREFIX GHCR referrer lookup for $digest failed (http=$code)" >&2
        status=1
        ;;
    esac
  fi

  if (( status == 0 )); then
    cat "$children"
  fi
  rm -f "$manifest" "$referrers" "$children"
  return $status
}

# ghcr_close_over <digest>...
# Adds every digest reachable from the given digests to REFERENCED, walking references
# recursively with an index into the queue. Returns 1 on the first failure; REFERENCED is
# then incomplete and must not be used.
ghcr_close_over() {
  local -a queue=("$@")
  local i=0 digest refs child
  while (( i < ${#queue[@]} )); do
    digest="${queue[i]}"
    i=$((i + 1))
    if ! [[ "$digest" =~ ^sha256:[0-9a-f]{64}$ ]]; then
      echo "$LOG_PREFIX GHCR referenced set holds a malformed digest: '$digest'" >&2
      return 1
    fi
    [[ -n "${REFERENCED[$digest]:-}" ]] && continue
    REFERENCED[$digest]=1
    refs=$(ghcr_references "$digest") || return 1
    while IFS= read -r child; do
      [[ -n "$child" ]] && queue+=("$child")
    done <<< "$refs"
  done
  return 0
}

# ghcr_subject_retained <tag>...
# Succeeds when an attached tag's subject digest is in the referenced set.
ghcr_subject_retained() {
  local tag subject
  for tag in "$@"; do
    subject=$(attached_subject "$tag")
    if [[ -n "$subject" && -n "${REFERENCED[$subject]:-}" ]]; then
      return 0
    fi
  done
  return 1
}

action_delete_ghcr() {
  echo "$LOG_PREFIX -> GHCR cleanup for $OWNER/$IMAGE_NAME (dry-run=$dry_run)"

  if [[ -z "${GITHUB_TOKEN:-}" ]]; then
    echo "$LOG_PREFIX GITHUB_TOKEN not set; skipping GHCR cleanup"
    return
  fi

  local all total namespace_type="orgs" rc=0
  all=$(ghcr_list_all_versions_json orgs) || rc=$?
  if (( rc == 3 )) || { (( rc == 0 )) && [[ "$(echo "$all" | jq -r 'length')" == "0" ]]; }; then
    namespace_type="users"
    rc=0
    all=$(ghcr_list_all_versions_json users) || rc=$?
    if (( rc == 3 )); then
      rc=0
      all='[]'
    fi
  fi
  if (( rc != 0 )); then
    echo "$LOG_PREFIX ERROR: GHCR version listing failed; no deletions this run" >&2
    TOTAL_FAILED=$((TOTAL_FAILED + 1))
    return
  fi

  total=$(echo "$all" | jq -r 'length')
  if [[ -z "$total" || "$total" == "0" ]]; then
    echo "$LOG_PREFIX GHCR: no versions found (or insufficient access)."
    return
  fi

  echo "$LOG_PREFIX GHCR: fetched $total versions total"

  # Rows are TSV: id, created_at, created_ts, digest, tags_csv. Only the last field may be
  # empty: read collapses repeated tabs, so an empty middle field would shift the rest.
  local -a rows
  mapfile -t rows < <(echo "$all" | jq -r 'map({
      id: .id,
      created_at: .created_at,
      created_ts: (.created_at | fromdateiso8601),
      digest: (.name // "-"),
      tags_csv: ((.metadata.container.tags // []) | join(","))
    })
    | sort_by(.created_ts) | reverse | .[]
    | [.id, .created_at, .created_ts, .digest, .tags_csv] | @tsv')

  # Pass 1: apply the retention policy, newest first so the KEEP_LAST_N shield covers
  # the newest aged versions. Every retained version is a root of the referenced set;
  # attached tags wait for pass 3 because their fate depends on that set.
  local -a roots=() attached=() candidates=()
  local kept_aged=0 row id created created_ts digest tags_csv class display_tags
  local -a tags
  for row in "${rows[@]}"; do
    IFS=$'\t' read -r id created created_ts digest tags_csv <<< "$row"
    tags=()
    [[ -n "$tags_csv" ]] && IFS=',' read -ra tags <<< "$tags_csv"
    class=$(classify_tags "${tags[@]}")
    display_tags="${tags_csv:-<none>}"

    case "$class" in
      protected)
        echo "$LOG_PREFIX keep (protected): id=$id tags=$display_tags created=$created"
        roots+=("$digest")
        continue
        ;;
      attached)
        attached+=("$row")
        continue
        ;;
      build)
        if (( created_ts >= build_cutoff_ts )); then
          echo "$LOG_PREFIX keep (recent build): id=$id tags=$display_tags created=$created"
          roots+=("$digest")
          continue
        fi
        ;;
      untagged)
        if [[ "${PRUNE_UNTAGGED,,}" != "true" ]]; then
          echo "$LOG_PREFIX keep (untagged disabled): id=$id created=$created"
          roots+=("$digest")
          continue
        fi
        if (( created_ts >= cutoff_ts )); then
          echo "$LOG_PREFIX keep (recent): id=$id tags=$display_tags created=$created"
          roots+=("$digest")
          continue
        fi
        ;;
      *)
        if (( kept_aged < KEEP_LAST_N )); then
          kept_aged=$((kept_aged + 1))
          echo "$LOG_PREFIX keep (last_n): id=$id tags=$display_tags created=$created"
          roots+=("$digest")
          continue
        fi
        if (( created_ts >= cutoff_ts )); then
          echo "$LOG_PREFIX keep (recent): id=$id tags=$display_tags created=$created"
          roots+=("$digest")
          continue
        fi
        ;;
    esac
    candidates+=("$class"$'\t'"$row")
  done

  # Pass 2: build the referenced set from every root. Any failure means it is incomplete,
  # and an incomplete set cannot prove that a candidate is unreferenced, so nothing is deleted.
  if ! ghcr_registry_token; then
    echo "$LOG_PREFIX ERROR: could not obtain a GHCR registry token; referenced set incomplete, skipping all deletions" >&2
    TOTAL_FAILED=$((TOTAL_FAILED + 1))
    return
  fi
  if ! ghcr_close_over "${roots[@]}"; then
    echo "$LOG_PREFIX ERROR: referenced set incomplete (${#REFERENCED[@]} digests resolved before the failure); skipping all deletions" >&2
    TOTAL_FAILED=$((TOTAL_FAILED + 1))
    return
  fi
  echo "$LOG_PREFIX referenced set: ${#REFERENCED[@]} digests protected from deletion"

  # Pass 3: attached tags live as long as their subject. Orphans follow BUILD_KEEP_DAYS.
  for row in "${attached[@]}"; do
    IFS=$'\t' read -r id created created_ts digest tags_csv <<< "$row"
    IFS=',' read -ra tags <<< "$tags_csv"
    if ghcr_subject_retained "${tags[@]}"; then
      echo "$LOG_PREFIX keep (attached to retained subject): id=$id tags=$tags_csv created=$created"
    elif (( created_ts >= build_cutoff_ts )); then
      echo "$LOG_PREFIX keep (recent build): id=$id tags=$tags_csv created=$created"
    else
      candidates+=("attached"$'\t'"$row")
    fi
  done

  # Pass 4: delete candidates, except any whose digest is referenced by a retained version.
  local candidate
  for candidate in "${candidates[@]}"; do
    IFS=$'\t' read -r class id created created_ts digest tags_csv <<< "$candidate"
    display_tags="${tags_csv:-<none>}"
    # A version without a valid digest cannot be checked against the referenced set, so it stays.
    if ! [[ "$digest" =~ ^sha256:[0-9a-f]{64}$ ]]; then
      echo "$LOG_PREFIX keep (unverified digest): id=$id tags=$display_tags created=$created"
      continue
    fi
    if [[ -n "${REFERENCED[$digest]:-}" ]]; then
      echo "$LOG_PREFIX keep (referenced): id=$id tags=$display_tags created=$created"
      continue
    fi

    echo "$LOG_PREFIX candidate ($class): id=$id tags=$display_tags created=$created"
    TOTAL_CANDIDATES=$((TOTAL_CANDIDATES + 1))

    if $dry_run; then
      echo "$LOG_PREFIX DRY RUN: would delete GHCR version id=$id"
    else
      echo "$LOG_PREFIX deleting GHCR version id=$id"
      registry_delete "GHCR version id=$id" 0 \
        "https://api.github.com/${namespace_type}/${OWNER}/packages/container/${IMAGE_NAME}/versions/$id" \
        -H "Authorization: Bearer $GITHUB_TOKEN" \
        -H "Accept: application/vnd.github+json" \
        -H "X-GitHub-Api-Version: 2022-11-28"
    fi
  done
}

# Main
action_delete_ghcr
echo "$LOG_PREFIX GHCR requests issued: $(wc -l < "$GHCR_REQUEST_LOG")"

echo "$LOG_PREFIX SUMMARY: total_candidates=${TOTAL_CANDIDATES} total_deleted=${TOTAL_DELETED} total_failed=${TOTAL_FAILED}"
echo "$LOG_PREFIX SUMMARY_HUMAN: candidates=${TOTAL_CANDIDATES} deleted=${TOTAL_DELETED} failed=${TOTAL_FAILED}"

{
  echo "TOTAL_CANDIDATES=${TOTAL_CANDIDATES}"
  echo "TOTAL_DELETED=${TOTAL_DELETED}"
  echo "TOTAL_FAILED=${TOTAL_FAILED}"
} > prune-summary-ghcr.env

if (( TOTAL_FAILED > 0 )); then
  echo "$LOG_PREFIX ERROR: ${TOTAL_FAILED} delete(s) failed or the referenced set was incomplete; check the token has packages: write on this package and that the registry is reachable" >&2
  exit 1
fi

echo "$LOG_PREFIX done"
