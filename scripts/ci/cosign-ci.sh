#!/usr/bin/env bash
# Shared Cosign v3 steps for the image and release workflows.
#
# Subcommands (flags are required unless noted):
#   sign                --image <ref>@sha256:<64 hex>
#   attest              --image <digest ref> --predicate <file> --type <t>
#   verify              --image <ref> (--identity <id> | --identity-regexp ^...$)
#   verify-attestation  --image <ref> (--identity | --identity-regexp) --type <t> --predicate-type <uri>
#                       <t> is cyclonedx, spdxjson or slsaprovenance1. Release workflows only
#                       attest SBOMs with attest; slsaprovenance1 is for verification, because
#                       build provenance is attested by actions/attest in docker-build.yml.
#   sign-blob           --file <file> --bundle <file>
#   verify-blob         --file <file> --bundle <file> (--identity | --identity-regexp)
#   identity-for-tag    --tag <tag> --repo <owner/name> [--ref refs/heads/<branch>]
#
# Exit status: 0 success, 1 cosign failure after retries (or a failed post-check),
# 2 usage or guard error. Transient Sigstore errors are retried up to
# COSIGN_CI_ATTEMPTS times, waiting COSIGN_CI_RETRY_DELAY seconds between tries. verify and
# verify-attestation also wait out "not visible yet" errors (a registry listing a new
# signature late) until the propagation deadline, then fail. They never skip.
# Verification never ignores the transparency log.
#
# Environment seams (defaults shown): COSIGN_BIN=cosign, COSIGN_CI_ATTEMPTS=3,
# COSIGN_CI_RETRY_DELAY=15, COSIGN_CI_ISSUER=https://token.actions.githubusercontent.com,
# COSIGN_CI_PROPAGATION_TIMEOUT=0 (seconds), COSIGN_CI_PROPAGATION_DEADLINE (epoch seconds, optional),
# COSIGN_CI_PROPAGATION_MAX_DELAY=60, COSIGN_CI_CALL_TIMEOUT=120.
set -euo pipefail

COSIGN_BIN="${COSIGN_BIN:-cosign}"
COSIGN_CI_ATTEMPTS="${COSIGN_CI_ATTEMPTS:-3}"
COSIGN_CI_RETRY_DELAY="${COSIGN_CI_RETRY_DELAY:-15}"
COSIGN_CI_ISSUER="${COSIGN_CI_ISSUER:-https://token.actions.githubusercontent.com}"
# Propagation budget for verify and verify-attestation (0 = off). The deadline, when set,
# is an absolute epoch second shared by every verify step in a job, so steps do not stack budgets.
COSIGN_CI_PROPAGATION_TIMEOUT="${COSIGN_CI_PROPAGATION_TIMEOUT:-0}"
COSIGN_CI_PROPAGATION_DEADLINE="${COSIGN_CI_PROPAGATION_DEADLINE:-}"
COSIGN_CI_PROPAGATION_MAX_DELAY="${COSIGN_CI_PROPAGATION_MAX_DELAY:-60}"
COSIGN_CI_CALL_TIMEOUT="${COSIGN_CI_CALL_TIMEOUT:-120}"

readonly GITHUB_BASE="https://github.com"
# Repository that published images before the move to StyxWorks. Its signatures carry the
# old workflow identity, so identity-for-tag accepts both owners while this is set. Set it
# to '' after the legacy names are frozen (2027-03-31) to get exact identities for --repo.
readonly LEGACY_REPO="Wikid82/Charon"
readonly BUNDLE_MEDIA_TYPE="application/vnd.dev.sigstore.bundle.v0.3+json"
readonly DIGEST_REF_RE='^[^@[:space:]]+@sha256:[0-9a-f]{64}$'
readonly REPO_RE='^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$'
readonly RELEASE_TAG_RE='^v?[0-9]+\.[0-9]+(\.[0-9]+)?$'
# Predicate types accepted by --type. slsaprovenance1 is the SLSA build provenance
# attestation written by actions/attest and verified after release pushes.
readonly ATTESTATION_TYPES="cyclonedx spdxjson slsaprovenance1"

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

# is_not_visible_yet <stderr text>: true when cosign reports that a signature or
# attestation has not reached the registry yet. Any certificate identity failure stays
# a hard failure: cosign wraps those in "no matching attestations" or "no matching
# signatures" too, so the wrapper text alone must not earn a retry.
is_not_visible_yet() {
  local text="$1" identity_miss
  for identity_miss in "expected identities matched" "failed to verify certificate identity" \
                       "CertificateIdentity found" "expected SAN value"; do
    [[ "$text" == *"$identity_miss"* ]] && return 1
  done
  [[ "$text" == *"no signatures found"* ||
     "$text" == *"no matching attestations"* ||
     "$text" == *"none of the attestations matched the predicate type"* ]]
}

# run_cosign_attempts <budget: 1|0> <cosign args>...
# Runs cosign and prints the successful attempt's stdout. Stderr of every attempt
# is replayed to our stderr after it finishes, so failures stay visible.
#   budget 0: up to COSIGN_CI_ATTEMPTS tries, COSIGN_CI_RETRY_DELAY seconds apart.
#   budget 1: "not visible yet" errors and timed-out calls are retried with capped
#             backoff until the propagation deadline, then the step fails. Other
#             errors still get the bounded attempts. Each call is bounded by
#             COSIGN_CI_CALL_TIMEOUT so a hang cannot consume the whole window.
run_cosign_attempts() {
  local budget="$1"
  shift
  local deadline="" budget_on=0
  if [[ "$budget" == 1 ]]; then
    if [[ -n "$COSIGN_CI_PROPAGATION_DEADLINE" ]]; then
      deadline="$COSIGN_CI_PROPAGATION_DEADLINE"
      budget_on=1
    elif (( COSIGN_CI_PROPAGATION_TIMEOUT > 0 )); then
      deadline=$(( $(date +%s) + COSIGN_CI_PROPAGATION_TIMEOUT ))
      budget_on=1
    fi
  fi

  local hard_failures=0 pending=0 output errfile message rc now delay remaining
  while :; do
    errfile="$(mktemp)"
    if (( budget_on )); then
      output="$(timeout --kill-after=10 "$COSIGN_CI_CALL_TIMEOUT" "$COSIGN_BIN" "$@" 2>"$errfile")" && rc=0 || rc=$?
    else
      output="$("$COSIGN_BIN" "$@" 2>"$errfile")" && rc=0 || rc=$?
    fi
    message="$(cat "$errfile")"
    cat "$errfile" >&2
    rm -f "$errfile"

    if (( rc == 0 )); then
      [[ -n "$output" ]] && printf '%s\n' "$output"
      return 0
    fi

    if (( budget_on )) && { (( rc == 124 )) || is_not_visible_yet "$message"; }; then
      now=$(date +%s)
      if (( now >= deadline )); then
        echo "cosign ${1:-} still not visible after the propagation budget; failing" >&2
        return 1
      fi
      # Backoff doubles from COSIGN_CI_RETRY_DELAY, capped, and never sleeps past the deadline.
      delay=$(( COSIGN_CI_RETRY_DELAY * (1 << (pending < 8 ? pending : 8)) ))
      (( delay > COSIGN_CI_PROPAGATION_MAX_DELAY )) && delay="$COSIGN_CI_PROPAGATION_MAX_DELAY"
      remaining=$(( deadline - now ))
      (( delay > remaining )) && delay="$remaining"
      pending=$(( pending + 1 ))
      echo "cosign ${1:-} not visible yet (wait ${pending}); retrying in ${delay}s..." >&2
      sleep "$delay"
      continue
    fi

    hard_failures=$(( hard_failures + 1 ))
    if (( hard_failures >= COSIGN_CI_ATTEMPTS )); then
      echo "cosign ${1:-} failed after ${COSIGN_CI_ATTEMPTS} attempts" >&2
      return 1
    fi
    echo "cosign attempt ${hard_failures}/${COSIGN_CI_ATTEMPTS} failed; retrying in ${COSIGN_CI_RETRY_DELAY}s..." >&2
    sleep "$COSIGN_CI_RETRY_DELAY"
  done
}

# run_cosign_with_retry <cosign args>...: bounded attempts, used by sign, attest and blobs.
run_cosign_with_retry() {
  run_cosign_attempts 0 "$@"
}

# run_cosign_verify <cosign args>...: verification after a push, honouring the
# propagation budget when one is configured.
run_cosign_verify() {
  run_cosign_attempts 1 "$@"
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
  run_cosign_verify verify "$image" "${IDENTITY_ARGS[@]}"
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
  output="$(run_cosign_verify verify-attestation "$image" "${IDENTITY_ARGS[@]}" --type "$type")" || return 1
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

# owner_pattern <repo>: the repository as a regexp fragment. While LEGACY_REPO is set and
# differs from <repo>, the fragment is a group that matches either owner.
owner_pattern() {
  local repo="$1"
  if [[ -n "$LEGACY_REPO" && "$LEGACY_REPO" != "$repo" ]]; then
    printf '(%s|%s)' "${LEGACY_REPO//./\\.}" "${repo//./\\.}"
  else
    printf '%s' "${repo//./\\.}"
  fi
}

# print_branch_identity <repo> <workflow file> <ref>: the certificate identity of a workflow on
# a branch. During the transition it is an anchored regexp that accepts both owners; with
# LEGACY_REPO empty it is the exact identity for <repo>.
print_branch_identity() {
  local repo="$1" workflow="$2" ref="$3"
  if [[ -n "$LEGACY_REPO" ]]; then
    printf 'identity_regexp=^%s/%s/\\.github/workflows/%s@%s$\n' \
      "${GITHUB_BASE//./\\.}" "$(owner_pattern "$repo")" "${workflow//./\\.}" "${ref//./\\.}"
  else
    printf 'identity=%s/%s/.github/workflows/%s@%s\n' "$GITHUB_BASE" "$repo" "$workflow" "$ref"
  fi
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
    print_branch_identity "$repo" docker-build.yml refs/heads/main
  elif [[ "$tag" == dev || "$tag" == development ]]; then
    print_branch_identity "$repo" docker-build.yml refs/heads/development
  elif [[ "$tag" == nightly || "$tag" == nightly-* ]]; then
    printf 'identity_regexp=^%s/%s/\\.github/workflows/nightly-build\\.yml@refs/heads/(main|nightly)$\n' \
      "${GITHUB_BASE//./\\.}" "$(owner_pattern "$repo")"
  elif [[ "$ref" == refs/heads/?* ]]; then
    printf 'identity=%s\n' "${docker_build}@${ref}"
  else
    die_usage "no identity mapping for tag '${tag}' without a refs/heads/* --ref"
  fi
}

main() {
  [[ "$COSIGN_CI_ATTEMPTS" =~ ^[1-9][0-9]*$ ]] || die_usage "COSIGN_CI_ATTEMPTS must be a positive integer"
  [[ "$COSIGN_CI_PROPAGATION_TIMEOUT" =~ ^[0-9]+$ ]] || die_usage "COSIGN_CI_PROPAGATION_TIMEOUT must be a non-negative integer"
  [[ "$COSIGN_CI_PROPAGATION_MAX_DELAY" =~ ^[1-9][0-9]*$ ]] || die_usage "COSIGN_CI_PROPAGATION_MAX_DELAY must be a positive integer"
  [[ "$COSIGN_CI_CALL_TIMEOUT" =~ ^[1-9][0-9]*$ ]] || die_usage "COSIGN_CI_CALL_TIMEOUT must be a positive integer"
  [[ -z "$COSIGN_CI_PROPAGATION_DEADLINE" || "$COSIGN_CI_PROPAGATION_DEADLINE" =~ ^[0-9]+$ ]] || die_usage "COSIGN_CI_PROPAGATION_DEADLINE must be epoch seconds"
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
