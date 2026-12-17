#!/usr/bin/env bash
# publish-legacy-aliases.sh
# Copies an already-published image to the legacy wikid82 names so installs that
# still pull the old names keep receiving updates (until LEGACY_END_DATE).
#
# Shared by docker-build.yml, nightly-build.yml and orthrus-build.yml. It runs as
# the last registry-touching step of the publish job, because the GHCR login
# below replaces the GITHUB_TOKEN login that the primary flow used.
#
# Per registry (docker.io, then ghcr.io):
#   1. docker login with the legacy credential
#   2. docker buildx imagetools create: legacy tags <- primary@DIGEST (same registry, digest preserved)
#   3. confirm the legacy tag resolves to DIGEST
#   4. optional (LEGACY_SIGN_AND_ATTEST=true): cosign sign, and cosign attest of the SBOM
#
# Only release tags (X.Y.Z, vX.Y.Z, X.Y), latest, dev and nightly reach the legacy
# names. Build, sha, branch, PR, feature and dated nightly tags never do.
#
# Credentials:
#   Docker Hub: DOCKERHUB_USERNAME / DOCKERHUB_TOKEN (the pre-move secrets, required).
#   GHCR route B: GHCR_LEGACY_TOKEN, a classic PAT owned by the legacy owner. Used when set.
#   GHCR route A: GITHUB_TOKEN (with GITHUB_ACTOR), when GHCR_LEGACY_TOKEN is empty.
#   Only the literal hosts docker.io and ghcr.io ever receive a token.
#
# Inputs (environment):
#   PRIMARY_IMAGE_NAME       owner/name the primary flow pushed, e.g. styxworks/charon
#   LEGACY_IMAGE_NAME        owner/name for the aliases, e.g. wikid82/charon. Empty freezes them.
#   DIGEST                   sha256:<64 hex>, the manifest-list digest of the primary image
#   TAGS                     newline-separated refs from docker/metadata-action (ghcr.io/... and docker.io/...)
#   EVENT_NAME               github.event_name. Only push, schedule and workflow_dispatch publish.
#   IS_FEATURE_PUSH          optional, "true" skips publishing
#   LEGACY_SIGN_AND_ATTEST   "true" signs and attests the legacy refs; requires SBOM_PATH
#   SBOM_PATH                CycloneDX SBOM file for the attestation
#   LEGACY_PROBE             "true" publishes only the throwaway tag migration-probe (manual dry run)
#   DOCKERHUB_USERNAME, DOCKERHUB_TOKEN, GHCR_LEGACY_TOKEN, GITHUB_TOKEN, GITHUB_ACTOR
#   LEGACY_TODAY             optional YYYY-MM-DD (UTC) seam for the date guard; defaults to today
#   COSIGN_CI                optional path to cosign-ci.sh (test seam)
#   GITHUB_OUTPUT            when set, receives ran=true|false
#
# Exit status: 0 published or intentionally skipped, 1 a registry step failed, 2 usage error.
set -euo pipefail

# Last date on which the legacy names receive new tags.
readonly LEGACY_END_DATE="2027-03-31"
readonly PROBE_TAG="migration-probe"
readonly RELEASE_TAG_RE='^v?[0-9]+\.[0-9]+\.[0-9]+$'
readonly MINOR_TAG_RE='^[0-9]+\.[0-9]+$'
readonly NAME_RE='^[a-z0-9._-]+/[a-z0-9._-]+$'
readonly DIGEST_RE='^sha256:[0-9a-f]{64}$'

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
COSIGN_CI="${COSIGN_CI:-${SCRIPT_DIR}/cosign-ci.sh}"

log() { echo "publish-legacy-aliases: $*"; }
die_usage() { echo "::error::publish-legacy-aliases: $*" >&2; exit 2; }
fail() { echo "::error::publish-legacy-aliases: $*" >&2; exit 1; }

set_ran() {
  if [[ -n "${GITHUB_OUTPUT:-}" ]]; then
    echo "ran=$1" >> "$GITHUB_OUTPUT"
  fi
}

skip() {
  echo "::notice::publish-legacy-aliases: $*"
  set_ran false
  exit 0
}

# is_legacy_tag <tag>: true when the tag may reach a legacy name.
is_legacy_tag() {
  local tag="$1"
  if [[ "${LEGACY_PROBE:-false}" == "true" ]]; then
    [[ "$tag" == "$PROBE_TAG" ]]
    return
  fi
  case "$tag" in
    latest|dev|nightly) return 0 ;;
  esac
  [[ "$tag" =~ $RELEASE_TAG_RE || "$tag" =~ $MINOR_TAG_RE ]]
}

# collect_legacy_tags: sets LEGACY_TAGS to the unique, allowed tags found in TAGS.
LEGACY_TAGS=()
collect_legacy_tags() {
  local ref tag registry prefix seen=" "
  LEGACY_TAGS=()
  while IFS= read -r ref; do
    [[ -n "$ref" ]] || continue
    for registry in ghcr.io docker.io; do
      prefix="${registry}/${PRIMARY_IMAGE_NAME}:"
      if [[ "$ref" == "${prefix}"* ]]; then
        tag="${ref#"$prefix"}"
        if is_legacy_tag "$tag" && [[ "$seen" != *" $tag "* ]]; then
          seen+="$tag "
          LEGACY_TAGS+=("$tag")
        fi
      fi
    done
  done <<< "${TAGS:-}"
}

# copy_to_registry <registry host> <login function> <tag>...
# Creates each legacy tag from the primary digest, then checks the digest.
copy_to_registry() {
  local registry="$1" login_fn="$2"
  shift 2
  local -a tag_args=()
  local tag first_tag="$1"
  for tag in "$@"; do
    tag_args+=(--tag "${registry}/${LEGACY_IMAGE_NAME}:${tag}")
  done

  "$login_fn"

  if ! docker buildx imagetools create "${tag_args[@]}" "${registry}/${PRIMARY_IMAGE_NAME}@${DIGEST}"; then
    if [[ "$registry" == "ghcr.io" ]]; then
      fail "copy to ${registry}/${LEGACY_IMAGE_NAME} was denied. Check route A (Actions access on the legacy package) or route B (GHCR_LEGACY_TOKEN)."
    fi
    fail "copy to ${registry}/${LEGACY_IMAGE_NAME} failed"
  fi

  local resolved
  resolved="$(docker buildx imagetools inspect "${registry}/${LEGACY_IMAGE_NAME}:${first_tag}" --format '{{json .Manifest}}' | jq -r '.digest')"
  if [[ "$resolved" != "$DIGEST" ]]; then
    fail "${registry}/${LEGACY_IMAGE_NAME}:${first_tag} resolves to ${resolved:-<none>}, expected ${DIGEST}"
  fi
  log "copied $# tag(s) to ${registry}/${LEGACY_IMAGE_NAME} at ${DIGEST}"
}

# sign_and_attest <registry host>: keyless signature and SBOM attestation of the legacy ref.
sign_and_attest() {
  local ref="$1/${LEGACY_IMAGE_NAME}@${DIGEST}"
  "$COSIGN_CI" sign --image "$ref"
  "$COSIGN_CI" attest --image "$ref" --predicate "$SBOM_PATH" --type cyclonedx
}

login_docker_hub() {
  [[ -n "${DOCKERHUB_TOKEN:-}" ]] || fail "DOCKERHUB_TOKEN is empty; the legacy Docker Hub alias needs the pre-move credential"
  [[ -n "${DOCKERHUB_USERNAME:-}" ]] || fail "DOCKERHUB_USERNAME is empty; the legacy Docker Hub alias needs the pre-move credential"
  printf '%s' "$DOCKERHUB_TOKEN" | docker login docker.io --username "$DOCKERHUB_USERNAME" --password-stdin
}

# login_ghcr: route B when GHCR_LEGACY_TOKEN is set, otherwise route A.
login_ghcr() {
  if [[ -n "${GHCR_LEGACY_TOKEN:-}" ]]; then
    log "GHCR legacy login: route B (GHCR_LEGACY_TOKEN)"
    printf '%s' "$GHCR_LEGACY_TOKEN" | docker login ghcr.io --username "${LEGACY_IMAGE_NAME%%/*}" --password-stdin
    return
  fi
  [[ -n "${GITHUB_TOKEN:-}" ]] || fail "neither GHCR_LEGACY_TOKEN (route B) nor GITHUB_TOKEN (route A) is set"
  log "GHCR legacy login: route A (GITHUB_TOKEN)"
  printf '%s' "$GITHUB_TOKEN" | docker login ghcr.io --username "${GITHUB_ACTOR:-github-actions}" --password-stdin
}

main() {
  PRIMARY_IMAGE_NAME="${PRIMARY_IMAGE_NAME:-}"
  LEGACY_IMAGE_NAME="${LEGACY_IMAGE_NAME:-}"
  [[ "$PRIMARY_IMAGE_NAME" =~ $NAME_RE ]] || die_usage "PRIMARY_IMAGE_NAME must be lowercase owner/name: ${PRIMARY_IMAGE_NAME:-<empty>}"

  if [[ -z "$LEGACY_IMAGE_NAME" ]]; then
    skip "LEGACY_IMAGE_NAME is empty; the legacy names are frozen"
  fi
  [[ "$LEGACY_IMAGE_NAME" =~ $NAME_RE ]] || die_usage "LEGACY_IMAGE_NAME must be lowercase owner/name: ${LEGACY_IMAGE_NAME}"
  [[ "$LEGACY_IMAGE_NAME" != "$PRIMARY_IMAGE_NAME" ]] || die_usage "LEGACY_IMAGE_NAME must differ from PRIMARY_IMAGE_NAME"

  case "${EVENT_NAME:-}" in
    push|schedule|workflow_dispatch) ;;
    *) skip "event '${EVENT_NAME:-<empty>}' does not publish legacy aliases" ;;
  esac
  [[ "${IS_FEATURE_PUSH:-false}" != "true" ]] || skip "feature-branch pushes do not publish legacy aliases"

  local today="${LEGACY_TODAY:-$(date -u +%F)}"
  [[ "$today" =~ ^[0-9]{4}-[0-9]{2}-[0-9]{2}$ ]] || die_usage "LEGACY_TODAY must be YYYY-MM-DD: ${today}"
  if [[ "$today" > "$LEGACY_END_DATE" ]]; then
    skip "legacy aliases were frozen after ${LEGACY_END_DATE}"
  fi

  [[ "${DIGEST:-}" =~ $DIGEST_RE ]] || die_usage "DIGEST must be sha256:<64 hex>: ${DIGEST:-<empty>}"
  if [[ "${LEGACY_SIGN_AND_ATTEST:-false}" == "true" ]]; then
    [[ -s "${SBOM_PATH:-}" ]] || die_usage "SBOM_PATH must name a non-empty SBOM when LEGACY_SIGN_AND_ATTEST=true"
  fi

  collect_legacy_tags
  if (( ${#LEGACY_TAGS[@]} == 0 )); then
    skip "no tags for the legacy names on this ref"
  fi
  log "legacy tags: ${LEGACY_TAGS[*]}"

  # Docker Hub first: its login replaces the pre-move credential that the primary
  # flow used, so nothing after this may write to docker.io/${PRIMARY_IMAGE_NAME}.
  copy_to_registry docker.io login_docker_hub "${LEGACY_TAGS[@]}"
  if [[ "${LEGACY_SIGN_AND_ATTEST:-false}" == "true" ]]; then
    sign_and_attest docker.io
  fi

  copy_to_registry ghcr.io login_ghcr "${LEGACY_TAGS[@]}"
  if [[ "${LEGACY_SIGN_AND_ATTEST:-false}" == "true" ]]; then
    sign_and_attest ghcr.io
  fi

  log "published legacy aliases for ${LEGACY_IMAGE_NAME} at ${DIGEST}"
  set_ran true
}

main "$@"
