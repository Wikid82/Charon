#!/usr/bin/env bash
# Shared CLI helpers for scripts/ci/*.sh: flag parsing, usage and failure
# messages, and a retry loop. Extracted from release-assets.sh once a second
# CI helper needed the same logic (CLAUDE.md "DRY after the second occurrence").
#
# Intended usage: set CLI_NAME to the calling script's name, then source this
# file. Its functions read CLI_NAME to prefix their messages, so the sourcing
# script must set it before calling any of them. This file only defines
# functions and sets FLAGS; it does not set -euo pipefail (the sourcing script
# controls that).

# FLAGS receives the values parse_flags reads, keyed by flag name.
declare -A FLAGS=()

# die_usage <message>: reports a usage error on stderr and exits 2.
die_usage() {
  echo "${CLI_NAME}: $*" >&2
  exit 2
}

# fail <message>: reports a failure on stderr and exits 1.
fail() {
  echo "${CLI_NAME}: $*" >&2
  exit 1
}

# parse_flags <allowed flag>... -- "$@": fills FLAGS. Every flag takes exactly one
# value. Unknown, repeated, value-less or non-flag arguments are usage errors.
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

# retry_cmd --attempts N --delay S [--backoff] -- <command...>: runs the command
# until it succeeds, at most N times, waiting S seconds between tries. With
# --backoff the wait doubles after each failed try. Exits 2 on a usage error and
# 1 when every attempt fails.
retry_cmd() {
  local attempts="" delay="" backoff=0
  while (( $# > 0 )) && [[ "$1" != -- ]]; do
    if [[ "$1" == --backoff ]]; then
      backoff=1
      shift
      continue
    fi
    (( $# >= 2 )) || die_usage "missing value for $1"
    case "$1" in
      --attempts) attempts="$2" ;;
      --delay) delay="$2" ;;
      *) die_usage "unknown flag: $1" ;;
    esac
    shift 2
  done
  (( $# > 0 )) || die_usage "retry needs -- followed by a command"
  shift
  [[ "$attempts" =~ ^[1-9][0-9]*$ ]] || die_usage "--attempts must be a positive integer"
  [[ "$delay" =~ ^[0-9]+$ ]] || die_usage "--delay must be a non-negative integer"
  (( $# > 0 )) || die_usage "missing command after --"

  local attempt
  for (( attempt = 1; attempt <= attempts; attempt++ )); do
    if "$@"; then
      return 0
    fi
    if (( attempt < attempts )); then
      echo "attempt ${attempt}/${attempts} failed; retrying in ${delay}s" >&2
      sleep "$delay"
      if (( backoff )); then
        delay=$(( delay * 2 ))
      fi
    fi
  done
  fail "command failed after ${attempts} attempts: $*"
}
