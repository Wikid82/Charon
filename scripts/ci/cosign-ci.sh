#!/usr/bin/env bash
# Shared Cosign v3 steps for the image and release workflows.
#
# Subcommands (flags are required unless noted):
#   sign                --image <ref>@sha256:<64 hex>
#   attest              --image <digest ref> --predicate <file> --type cyclonedx|spdxjson
#   verify              --image <ref> (--identity <id> | --identity-regexp ^...$)
#   verify-attestation  --image <ref> (--identity | --identity-regexp) --type <t> --predicate-type <uri>
#   sign-blob           --file <file> --bundle <file>
#   verify-blob         --file <file> --bundle <file> (--identity | --identity-regexp)
#   identity-for-tag    --tag <tag> --repo <owner/name> [--ref refs/heads/<branch>]
#
# Exit status: 0 success, 1 cosign failure after retries (or a failed post-check),
# 2 usage or guard error. Transient Sigstore errors are retried up to
# COSIGN_CI_ATTEMPTS times, waiting COSIGN_CI_RETRY_DELAY seconds between tries.
# Verification never ignores the transparency log.
#
# Environment seams (defaults shown): COSIGN_BIN=cosign, COSIGN_CI_ATTEMPTS=3,
# COSIGN_CI_RETRY_DELAY=15, COSIGN_CI_ISSUER=https://token.actions.githubusercontent.com
set -euo pipefail

COSIGN_BIN="${COSIGN_BIN:-cosign}"
COSIGN_CI_ATTEMPTS="${COSIGN_CI_ATTEMPTS:-3}"
COSIGN_CI_RETRY_DELAY="${COSIGN_CI_RETRY_DELAY:-15}"
COSIGN_CI_ISSUER="${COSIGN_CI_ISSUER:-https://token.actions.githubusercontent.com}"

readonly GITHUB_BASE="https://github.com"
readonly BUNDLE_MEDIA_TYPE="application/vnd.dev.sigstore.bundle.v0.3+json"
readonly DIGEST_REF_RE='^[^@[:space:]]+@sha256:[0-9a-f]{64}$'
readonly REPO_RE='^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$'
readonly RELEASE_TAG_RE='^[0-9]+\.[0-9]+(\.[0-9]+)?$'
readonly ATTESTATION_TYPES="cyclonedx spdxjson"

die_usage() {
  echo "cosign-ci: $*" >&2
  exit 2
}

fail() {
  echo "cosign-ci: $*" >&2
  exit 1
}

# parse_flags <allowed flag>... -- "$@": fills the FLAGS map. Unknown, repeated
# or value-less flags are usage errors.
declare -A FLAGS=()
parse_flags() {
  FLAGS=()
  local -a allowed=()
  while (( $# > 0 )) && [[ "$1" != -- ]]; do
    allowed+=("$1")
    shift
  done
  if (( $# > 0 )); then
    shift
  fi
  while (( $# > 0 )); do
    local flag="$1" known=0 allowed_flag
    [[ "$flag" == --* ]] || die_usage "unexpected argument: ${flag}"
    (( $# >= 2 )) || die_usage "missing value for ${flag}"
    for allowed_flag in "${allowed[@]}"; do
      if [[ "$allowed_flag" == "$flag" ]]; then
        known=1
      fi
    done
    (( known )) || die_usage "unknown flag: ${flag}"
    [[ -z "${FLAGS[$flag]+set}" ]] || die_usage "flag given twice: ${flag}"
    FLAGS["$flag"]="$2"
    shift 2
  done
}

require_digest_ref() {
  [[ "$1" =~ $DIGEST_REF_RE ]] || die_usage "image must be a digest reference (name@sha256:<64 hex>): ${1:-<empty>}"
}

require_attestation_type() {
  case " ${ATTESTATION_TYPES} " in
    *" $1 "*) ;;
    *) die_usage "--type must be one of: ${ATTESTATION_TYPES}" ;;
  esac
}

# A certificate identity regexp must be anchored at both ends, so a partial
# match can never pass verification.
require_anchored_regexp() {
  [[ "$1" == ^* && "$1" == *'$' ]] || die_usage "identity regexp must be anchored with ^ and \$: $1"
}

# identity_args: sets IDENTITY_ARGS from exactly one of --identity or
# --identity-regexp, plus the OIDC issuer.
IDENTITY_ARGS=()
identity_args() {
  local identity regexp
  identity="${FLAGS[--identity]:-}"
  regexp="${FLAGS[--identity-regexp]:-}"
  if [[ -n "$identity" && -n "$regexp" ]] || [[ -z "$identity" && -z "$regexp" ]]; then
    die_usage "exactly one of --identity or --identity-regexp is required"
  fi
  if [[ -n "$regexp" ]]; then
    require_anchored_regexp "$regexp"
    IDENTITY_ARGS=(--certificate-identity-regexp "$regexp")
  else
    IDENTITY_ARGS=(--certificate-identity "$identity")
  fi
  IDENTITY_ARGS+=(--certificate-oidc-issuer "$COSIGN_CI_ISSUER")
}

# run_cosign_with_retry <cosign args>...: runs cosign up to COSIGN_CI_ATTEMPTS
# times. Stdout of the successful attempt is printed; retry notices go to stderr.
run_cosign_with_retry() {
  local attempt output
  for (( attempt = 1; attempt <= COSIGN_CI_ATTEMPTS; attempt++ )); do
    if output="$("$COSIGN_BIN" "$@")"; then
      [[ -n "$output" ]] && printf '%s\n' "$output"
      return 0
    fi
    if (( attempt < COSIGN_CI_ATTEMPTS )); then
      echo "cosign attempt ${attempt}/${COSIGN_CI_ATTEMPTS} failed; retrying in ${COSIGN_CI_RETRY_DELAY}s..." >&2
      sleep "$COSIGN_CI_RETRY_DELAY"
    fi
  done
  echo "cosign ${1:-} failed after ${COSIGN_CI_ATTEMPTS} attempts" >&2
  return 1
}

cmd_sign() {
  parse_flags --image -- "$@"
  local image="${FLAGS[--image]:-}"
  require_digest_ref "$image"
  run_cosign_with_retry sign --yes "$image"
}

cmd_attest() {
  parse_flags --image --predicate --type -- "$@"
  local image="${FLAGS[--image]:-}" predicate="${FLAGS[--predicate]:-}" type="${FLAGS[--type]:-}"
  require_digest_ref "$image"
  require_attestation_type "$type"
  [[ -f "$predicate" ]] || die_usage "predicate file not found: ${predicate:-<empty>}"
  [[ -s "$predicate" ]] || die_usage "predicate file is empty: ${predicate}"
  jq -e . "$predicate" >/dev/null 2>&1 || die_usage "predicate is not valid JSON: ${predicate}"
  echo "attesting ${type} predicate ${predicate} ($(wc -c < "$predicate" | tr -d ' ') bytes)"
  run_cosign_with_retry attest --yes --type "$type" --predicate "$predicate" "$image"
}

cmd_verify() {
  parse_flags --image --identity --identity-regexp -- "$@"
  local image="${FLAGS[--image]:-}"
  [[ -n "$image" ]] || die_usage "--image is required"
  identity_args
  run_cosign_with_retry verify "$image" "${IDENTITY_ARGS[@]}"
}

cmd_verify_attestation() {
  parse_flags --image --identity --identity-regexp --type --predicate-type -- "$@"
  local image type wanted
  image="${FLAGS[--image]:-}"
  type="${FLAGS[--type]:-}"
  wanted="${FLAGS[--predicate-type]:-}"
  [[ -n "$image" ]] || die_usage "--image is required"
  require_attestation_type "$type"
  [[ -n "$wanted" ]] || die_usage "--predicate-type is required"
  identity_args

  local output line predicate_type found=0
  output="$(run_cosign_with_retry verify-attestation "$image" "${IDENTITY_ARGS[@]}" --type "$type")" || return 1
  [[ -n "$output" ]] || fail "cosign returned no attestations for ${image}"
  # Each line is an envelope whose base64 payload is an in-toto statement.
  while IFS= read -r line; do
    [[ -n "$line" ]] || continue
    predicate_type="$(jq -r '.payload | @base64d | fromjson | .predicateType' <<< "$line")" \
      || fail "could not decode an attestation payload for ${image}"
    if [[ "$predicate_type" == "$wanted" ]]; then
      found=1
    fi
  done <<< "$output"
  (( found )) || fail "no attestation with predicateType ${wanted} on ${image}"
  echo "verified ${wanted} attestation on ${image}"
}

cmd_sign_blob() {
  parse_flags --file --bundle -- "$@"
  local file="${FLAGS[--file]:-}" bundle="${FLAGS[--bundle]:-}"
  [[ -f "$file" ]] || die_usage "file not found: ${file:-<empty>}"
  [[ -n "$bundle" ]] || die_usage "--bundle is required"
  run_cosign_with_retry sign-blob --yes --bundle "$bundle" "$file" >/dev/null
  [[ -f "$bundle" ]] || fail "cosign wrote no bundle at ${bundle}"
  jq -e --arg type "$BUNDLE_MEDIA_TYPE" '.mediaType == $type' "$bundle" >/dev/null 2>&1 \
    || fail "bundle ${bundle} does not have mediaType ${BUNDLE_MEDIA_TYPE}"
  echo "signed ${file} into ${bundle}"
}

cmd_verify_blob() {
  parse_flags --file --bundle --identity --identity-regexp -- "$@"
  local file="${FLAGS[--file]:-}" bundle="${FLAGS[--bundle]:-}"
  [[ -f "$file" ]] || die_usage "file not found: ${file:-<empty>}"
  [[ -f "$bundle" ]] || die_usage "bundle not found: ${bundle:-<empty>}"
  identity_args
  run_cosign_with_retry verify-blob "$file" --bundle "$bundle" "${IDENTITY_ARGS[@]}"
}

# Prints the certificate identity that a published tag is signed under. Release
# tags come from docker-build.yml on main, dev tags from development, nightly
# tags from the scheduled nightly-build.yml on main or nightly.
cmd_identity_for_tag() {
  parse_flags --tag --ref --repo -- "$@"
  local tag="${FLAGS[--tag]:-}" ref="${FLAGS[--ref]:-}" repo="${FLAGS[--repo]:-}"
  [[ -n "$tag" ]] || die_usage "--tag is required"
  [[ "$repo" =~ $REPO_RE ]] || die_usage "--repo must be OWNER/NAME: ${repo:-<empty>}"

  local base="${GITHUB_BASE}/${repo}/.github/workflows/"
  local docker_build="${base}docker-build.yml"
  if [[ "$tag" == latest || "$tag" == main || "$tag" =~ $RELEASE_TAG_RE ]]; then
    printf 'identity=%s\n' "${docker_build}@refs/heads/main"
  elif [[ "$tag" == dev || "$tag" == development ]]; then
    printf 'identity=%s\n' "${docker_build}@refs/heads/development"
  elif [[ "$tag" == nightly || "$tag" == nightly-* ]]; then
    local escaped_repo="${repo//./\\.}"
    printf 'identity_regexp=%s\n' \
      "^${GITHUB_BASE//./\\.}/${escaped_repo}/\\.github/workflows/nightly-build\\.yml@refs/heads/(main|nightly)\$"
  elif [[ "$ref" == refs/heads/?* ]]; then
    printf 'identity=%s\n' "${docker_build}@${ref}"
  else
    die_usage "no identity mapping for tag '${tag}' without a refs/heads/* --ref"
  fi
}

main() {
  [[ "$COSIGN_CI_ATTEMPTS" =~ ^[1-9][0-9]*$ ]] || die_usage "COSIGN_CI_ATTEMPTS must be a positive integer"
  (( $# > 0 )) || die_usage "usage: cosign-ci.sh <sign|attest|verify|verify-attestation|sign-blob|verify-blob|identity-for-tag> [flags]"
  local subcommand="$1"
  shift
  case "$subcommand" in
    sign) cmd_sign "$@" ;;
    attest) cmd_attest "$@" ;;
    verify) cmd_verify "$@" ;;
    verify-attestation) cmd_verify_attestation "$@" ;;
    sign-blob) cmd_sign_blob "$@" ;;
    verify-blob) cmd_verify_blob "$@" ;;
    identity-for-tag) cmd_identity_for_tag "$@" ;;
    *) die_usage "unknown subcommand: ${subcommand}" ;;
  esac
}

main "$@"
