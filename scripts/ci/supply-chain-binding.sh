#!/usr/bin/env bash
# Binds the image that a tag points to at verification time to the build that
# triggered the verification. A tag such as `latest` can point at a newer build
# than the one whose workflow_run started the check; that newer build may not be
# signed yet. Each image carries its source commit in the OCI revision label, set by
# docker-build.yml, so the label is the link.
#
# Subcommands:
#   image-revision --image <ref>
#       Pulls the image and prints its org.opencontainers.image.revision label.
#   bind-check --image <ref> --expected-sha <40 hex>
#       Prints `match` when the label equals the expected commit, or
#       `mismatch:<actual label>` otherwise. Exit 0 for both results.
#
# Exit status: 0 result printed, 1 the label or pull is unavailable (never reported as
# a result), 2 usage error.
set -euo pipefail

readonly REVISION_LABEL="org.opencontainers.image.revision"
readonly SHA_RE='^[0-9a-f]{40}$'

die_usage() {
  echo "supply-chain-binding: $*" >&2
  exit 2
}

fail() {
  echo "supply-chain-binding: $*" >&2
  exit 1
}

# parse_flags <allowed flag>... -- "$@": fills FLAGS. Unknown, repeated or value-less
# flags are usage errors.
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

cmd_image_revision() {
  parse_flags --image -- "$@"
  local image="${FLAGS[--image]:-}"
  [[ -n "$image" ]] || die_usage "--image is required"
  docker pull --quiet "$image" >/dev/null || fail "could not pull ${image}"
  local label
  label="$(docker inspect --format "{{ index .Config.Labels \"${REVISION_LABEL}\" }}" "$image")"
  if [[ -z "$label" || "$label" == "<no value>" ]]; then
    fail "${image} has no ${REVISION_LABEL} label"
  fi
  echo "$label"
}

cmd_bind_check() {
  parse_flags --image --expected-sha -- "$@"
  local image="${FLAGS[--image]:-}" expected="${FLAGS[--expected-sha]:-}"
  [[ -n "$image" ]] || die_usage "--image is required"
  [[ "$expected" =~ $SHA_RE ]] || die_usage "--expected-sha must be 40 lowercase hex characters"
  local actual
  actual="$(cmd_image_revision --image "$image")" || exit 1
  if [[ "$actual" == "$expected" ]]; then
    echo match
  else
    echo "mismatch:${actual}"
  fi
}

main() {
  (( $# > 0 )) || die_usage "usage: supply-chain-binding.sh <image-revision|bind-check> [flags]"
  local subcommand="$1"
  shift
  case "$subcommand" in
    image-revision) cmd_image_revision "$@" ;;
    bind-check) cmd_bind_check "$@" ;;
    *) die_usage "unknown subcommand: ${subcommand}" ;;
  esac
}

main "$@"
