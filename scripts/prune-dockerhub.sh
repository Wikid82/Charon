#!/usr/bin/env bash
# shellcheck disable=SC2154  # dry_run, cutoff_ts, build_cutoff_ts come from lib/prune-common.sh
set -euo pipefail
# prune-dockerhub.sh
# Deletes old container images from Docker Hub according to retention and protection rules.
#
# Retention classes (see scripts/lib/prune-common.sh):
#   protected - PROTECTED_REGEX tags (semver, latest, main, develop): never deleted
#   attached  - sha256-<digest>[.sig|.att|.sbom]: kept while the digest belongs to a
#               retained tag, otherwise deleted after BUILD_KEEP_DAYS
#   build     - BUILD_TAG_REGEX tags (build-*, <branch>-<sha>, bare sha, other sha256-*):
#               deleted after BUILD_KEEP_DAYS; exempt from the KEEP_LAST_N shield
#   aged      - everything else (nightly-*, pr-*, ...): deleted after KEEP_DAYS,
#               except the KEEP_LAST_N newest
#
# Exits 1 when any delete is refused, so a token without delete rights fails the
# job instead of being reported as success.
#
# Not implemented: pruning of untagged manifests. Docker Hub's tags API never
# lists them, and no documented, verifiable API exists to enumerate or delete
# them (see docs/ci/container-prune.md).

OWNER=${OWNER:-${GITHUB_REPOSITORY_OWNER:-styxworks}}
IMAGE_NAME=${IMAGE_NAME:-charon}

KEEP_DAYS=${KEEP_DAYS:-30}
KEEP_LAST_N=${KEEP_LAST_N:-30}
BUILD_KEEP_DAYS=${BUILD_KEEP_DAYS:-7}

DRY_RUN=${DRY_RUN:-false}

DOCKERHUB_USERNAME=${DOCKERHUB_USERNAME:-}
DOCKERHUB_TOKEN=${DOCKERHUB_TOKEN:-}

LOG_PREFIX="[prune-dockerhub]"

# shellcheck source=scripts/lib/prune-common.sh
source "$(dirname "${BASH_SOURCE[0]}")/lib/prune-common.sh"

require curl
require jq
prune_init_state
load_tag_patterns

# Refuses to prune a Docker Hub namespace other than the one the credentials own. The
# comparison ignores case, because Docker Hub namespaces are lowercase while OWNER may
# arrive as StyxWorks from the repository context.
if [[ -n "${DOCKERHUB_USERNAME:-}" && "${DOCKERHUB_USERNAME,,}" != "${OWNER,,}" ]]; then
  echo "$LOG_PREFIX ERROR: DOCKERHUB_USERNAME (${DOCKERHUB_USERNAME}) does not match OWNER (${OWNER}); refusing to prune another namespace" >&2
  exit 2
fi

echo "$LOG_PREFIX starting with OWNER=$OWNER IMAGE_NAME=$IMAGE_NAME KEEP_DAYS=$KEEP_DAYS BUILD_KEEP_DAYS=$BUILD_KEEP_DAYS KEEP_LAST_N=$KEEP_LAST_N DRY_RUN=$dry_run"
echo "$LOG_PREFIX PROTECTED_REGEX=$PROTECTED_REGEX"
echo "$LOG_PREFIX BUILD_TAG_REGEX=$BUILD_TAG_REGEX"

# Docker Hub JWTs are short-lived and a large prune outlasts one, so login is a
# function: registry_delete re-runs it when a delete comes back 401.
hub_token=""
dockerhub_login() {
  hub_token=$(printf '{"username":"%s","password":"%s"}' "$DOCKERHUB_USERNAME" "$DOCKERHUB_TOKEN" | \
    curl -sS -X POST -H "Content-Type: application/json" --data-binary @- \
    https://hub.docker.com/v2/users/login/ | jq -r '.token' 2>/dev/null || true)
  [[ -n "$hub_token" && "$hub_token" != "null" ]]
}

dockerhub_auth_header() { echo "Authorization: JWT $hub_token"; }

# shellcheck disable=SC2034  # read by registry_delete in lib/prune-common.sh
REGISTRY_AUTH_HEADER_FN=dockerhub_auth_header
# shellcheck disable=SC2034  # read by registry_delete in lib/prune-common.sh
REGISTRY_REAUTH_FN=dockerhub_login

action_delete_dockerhub() {
  echo "$LOG_PREFIX -> Docker Hub cleanup for ${DOCKERHUB_USERNAME:-<unset>}/$IMAGE_NAME (dry-run=$dry_run)"

  if [[ -z "${DOCKERHUB_USERNAME:-}" || -z "${DOCKERHUB_TOKEN:-}" ]]; then
    echo "$LOG_PREFIX Docker Hub credentials not set; skipping Docker Hub cleanup"
    return
  fi

  local page page_size all resp total expected_total="" collected list_incomplete=false
  local row tag_name last_updated bytes digests_csv last_ts class subject digest
  local kept_aged=0
  local -a digests_list=()
  local -a rows=() attached=() candidates=()
  local -A retained_digests=()

  if ! dockerhub_login; then
    echo "$LOG_PREFIX Failed to obtain Docker Hub token; aborting Docker Hub cleanup" >&2
    TOTAL_FAILED=$((TOTAL_FAILED + 1))
    return
  fi

  page=1
  page_size=100
  all='[]'
  while :; do
    resp=$(curl -sS -H "Authorization: JWT $hub_token" \
      "https://hub.docker.com/v2/repositories/${DOCKERHUB_USERNAME}/${IMAGE_NAME}/tags?page_size=$page_size&page=$page" || true)

    # Only a page that parses and carries a results array can end the listing. Anything else
    # (transport error, error body) leaves the listing incomplete.
    if ! echo "$resp" | jq -e '(.results | type) == "array"' >/dev/null 2>&1; then
      echo "$LOG_PREFIX Docker Hub tag listing failed on page $page" >&2
      list_incomplete=true
      break
    fi
    if (( page == 1 )); then
      expected_total=$(echo "$resp" | jq -r '.count // empty')
    fi
    if [[ "$(echo "$resp" | jq -r '.results | length')" == "0" ]]; then
      break
    fi

    all=$(jq -s '.[0] + .[1].results' <(echo "$all") <(echo "$resp"))
    # The API sets "next" to null on the last page; requesting past it returns an error body.
    if [[ -z "$(echo "$resp" | jq -r '.next // empty')" ]]; then
      break
    fi
    page=$((page + 1))
  done
  # The first page reports the listing's total. Collecting fewer tags than that means pages
  # were lost, so the listing is incomplete.
  collected=$(echo "$all" | jq -r 'length')
  if [[ "$expected_total" =~ ^[0-9]+$ ]] && (( collected < expected_total )); then
    echo "$LOG_PREFIX Docker Hub tag listing returned $collected of $expected_total tags" >&2
    list_incomplete=true
  fi
  if [[ "$list_incomplete" == true ]]; then
    TOTAL_FAILED=$((TOTAL_FAILED + 1))
  fi

  total=$(echo "$all" | jq -r 'length')
  if [[ -z "$total" || "$total" == "0" ]]; then
    echo "$LOG_PREFIX Docker Hub: no tags found"
    return
  fi

  echo "$LOG_PREFIX Docker Hub: fetched $total tags total"

  # Rows are TSV: name, last_updated, bytes, digests (comma list, may be empty). Only the
  # last field may be empty: read collapses repeated tabs.
  mapfile -t rows < <(echo "$all" | jq -r 'sort_by(.last_updated) | reverse | .[]
    | [.name, .last_updated, ((.images // []) | map(.size // 0) | add // 0),
       ([.digest] + [(.images // [])[].digest] | map(select(. != null and . != "")) | join(","))]
    | @tsv')

  # Pass 1: apply the retention policy, newest first so the KEEP_LAST_N shield covers the
  # newest aged tags. Digests of retained tags form the set that attached tags are checked
  # against. Attached tags are deferred to pass 2.
  for row in "${rows[@]}"; do
    IFS=$'\t' read -r tag_name last_updated bytes digests_csv <<< "$row"
    last_ts=$(date -d "$last_updated" +%s 2>/dev/null || echo 0)
    class=$(classify_tags "$tag_name")

    case "$class" in
      attached)
        attached+=("$row")
        continue
        ;;
      protected)
        echo "$LOG_PREFIX keep (protected): tag=$tag_name last_updated=$last_updated"
        ;;
      build)
        if (( last_ts >= build_cutoff_ts )); then
          echo "$LOG_PREFIX keep (recent build): tag=$tag_name last_updated=$last_updated"
        else
          candidates+=("$class"$'\t'"$row")
          continue
        fi
        ;;
      *)
        if (( kept_aged < KEEP_LAST_N )); then
          kept_aged=$((kept_aged + 1))
          echo "$LOG_PREFIX keep (last_n): tag=$tag_name last_updated=$last_updated"
        elif (( last_ts >= cutoff_ts )); then
          echo "$LOG_PREFIX keep (recent): tag=$tag_name last_updated=$last_updated"
        else
          candidates+=("$class"$'\t'"$row")
          continue
        fi
        ;;
    esac
    IFS=',' read -ra digests_list <<< "$digests_csv"
    for digest in "${digests_list[@]}"; do
      [[ -n "$digest" ]] && retained_digests["$digest"]=1
    done
  done

  # Pass 2: an attached tag is kept while its subject digest belongs to a retained tag, and
  # is otherwise pruned after BUILD_KEEP_DAYS. The retained set is only trusted when the
  # listing is complete and carries digests. Otherwise attached tags are left alone.
  if (( ${#attached[@]} > 0 )); then
    if [[ "$list_incomplete" == true || ${#retained_digests[@]} -eq 0 ]]; then
      echo "$LOG_PREFIX ERROR: cannot tell which attached tags are still referenced (listing incomplete or no digests); skipping attached tags" >&2
      TOTAL_FAILED=$((TOTAL_FAILED + 1))
    else
      for row in "${attached[@]}"; do
        IFS=$'\t' read -r tag_name last_updated bytes digests_csv <<< "$row"
        last_ts=$(date -d "$last_updated" +%s 2>/dev/null || echo 0)
        subject=$(attached_subject "$tag_name")
        if [[ -n "$subject" && -n "${retained_digests[$subject]:-}" ]]; then
          echo "$LOG_PREFIX keep (attached to retained subject): tag=$tag_name last_updated=$last_updated"
        elif (( last_ts >= build_cutoff_ts )); then
          echo "$LOG_PREFIX keep (recent build): tag=$tag_name last_updated=$last_updated"
        else
          candidates+=("attached"$'\t'"$row")
        fi
      done
    fi
  fi

  # Pass 3: delete candidates.
  local candidate
  for candidate in "${candidates[@]}"; do
    IFS=$'\t' read -r class tag_name last_updated bytes digests_csv <<< "$candidate"
    echo "$LOG_PREFIX candidate ($class): tag=$tag_name last_updated=$last_updated"
    TOTAL_CANDIDATES=$((TOTAL_CANDIDATES + 1))
    TOTAL_CANDIDATES_BYTES=$((TOTAL_CANDIDATES_BYTES + bytes))

    if $dry_run; then
      echo "$LOG_PREFIX DRY RUN: would delete Docker Hub tag=$tag_name (approx ${bytes} bytes)"
    else
      echo "$LOG_PREFIX deleting Docker Hub tag=$tag_name (approx ${bytes} bytes)"
      registry_delete "Docker Hub tag=$tag_name" "$bytes" \
        "https://hub.docker.com/v2/repositories/${DOCKERHUB_USERNAME}/${IMAGE_NAME}/tags/${tag_name}/"
    fi
  done
}

# Main
action_delete_dockerhub

echo "$LOG_PREFIX SUMMARY: total_candidates=${TOTAL_CANDIDATES} total_candidates_bytes=${TOTAL_CANDIDATES_BYTES} total_deleted=${TOTAL_DELETED} total_deleted_bytes=${TOTAL_DELETED_BYTES} total_failed=${TOTAL_FAILED}"
echo "$LOG_PREFIX SUMMARY_HUMAN: candidates=${TOTAL_CANDIDATES} candidates_size=$(human_readable "${TOTAL_CANDIDATES_BYTES}") deleted=${TOTAL_DELETED} deleted_size=$(human_readable "${TOTAL_DELETED_BYTES}") failed=${TOTAL_FAILED}"

{
  echo "TOTAL_CANDIDATES=${TOTAL_CANDIDATES}"
  echo "TOTAL_CANDIDATES_BYTES=${TOTAL_CANDIDATES_BYTES}"
  echo "TOTAL_DELETED=${TOTAL_DELETED}"
  echo "TOTAL_DELETED_BYTES=${TOTAL_DELETED_BYTES}"
  echo "TOTAL_FAILED=${TOTAL_FAILED}"
} > prune-summary-dockerhub.env

if (( TOTAL_FAILED > 0 )); then
  echo "$LOG_PREFIX ERROR: ${TOTAL_FAILED} failure(s): a refused delete (a 401 or 403 on a delete means DOCKERHUB_TOKEN lacks Delete permission or was revoked), a login failure, an incomplete tag listing, or attached tags skipped. The FAILED, listing failed and skipping lines above name the cause." >&2
  exit 1
fi

echo "$LOG_PREFIX done"
