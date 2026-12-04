#!/usr/bin/env bash
# collect-toolchain-pins.sh
# Prints every charon-toolchain digest that registry pruning must keep pullable, one TAB
# separated line per pin: digest, tag, ref. A pin is the Dockerfile's
#   ARG CHARON_TOOLCHAIN_TAG=caddy-crowdsec-<16 hex>
#   ARG CHARON_TOOLCHAIN_DIGEST=sha256:<64 hex>
# pair. Refs collected, strict (fail closed on a missing or malformed pin):
#   - origin/main, origin/development, origin/nightly: must pin
#   - origin/bot/bump-toolchain-image*: open bump PR branches, must pin
#   - every release tag: a tag whose Dockerfile never mentions the toolchain image predates it
#     and is skipped (logged); a tag that mentions it must pin
# Every other remote branch is lenient: a well-formed pin is protected; a branch with no
# toolchain reference is skipped; a branch that mentions the toolchain but has an unreadable
# pin warns and protects each toolchain digest it mentions (tag "-"). Lenient refs never fail.
#
# Fails closed: exits 2 and prints nothing on stdout when the history cannot be read in full,
# a strict ref is missing, or any strict Dockerfile's pin is absent, duplicated, quoted or
# malformed. Callers must then delete nothing for the toolchain image.
#
# Environment:
#   REPO_DIR                       repository to read (default: current directory)
#   TOOLCHAIN_PINS_REMOTE          remote to fetch and read (default: origin)
#   TOOLCHAIN_PINS_SKIP_FETCH=1    do not fetch first (tests only)

set -euo pipefail

REPO_DIR=${REPO_DIR:-.}
REMOTE=${TOOLCHAIN_PINS_REMOTE:-origin}
LOG_PREFIX="[collect-toolchain-pins]"
EXPECTED_BRANCHES=(main development nightly)
BOT_BRANCH_PATTERN='bot/bump-toolchain-image*'

die() {
  echo "$LOG_PREFIX ERROR: $*" >&2
  exit 2
}

git_in_repo() { git -C "$REPO_DIR" "$@"; }

# list_refs <for-each-ref pattern...>: prints the matching ref names. A failed listing is fatal:
# captured in a variable (never a process substitution, which would swallow the exit status).
list_refs() {
  local refs
  refs=$(git_in_repo for-each-ref --format='%(refname)' "$@") \
    || die "git for-each-ref $* failed; the pins cannot be read in full"
  printf '%s\n' "$refs"
}

# read_pin <ref>: prints "digest<TAB>tag" for the ref's Dockerfile.
# Returns 3 when the Dockerfile never mentions the toolchain image (a pre-toolchain tag).
# Returns 1 when the Dockerfile is unreadable or its pin is not exactly one well-formed pair.
read_pin() {
  local ref="$1" dockerfile
  local -a digest_lines tag_lines
  dockerfile=$(git_in_repo show "$ref:Dockerfile" 2>/dev/null) || return 1
  if ! grep -qE 'CHARON_TOOLCHAIN|charon-toolchain' <<< "$dockerfile"; then
    return 3
  fi
  mapfile -t digest_lines < <(grep -E '^ARG CHARON_TOOLCHAIN_DIGEST=' <<< "$dockerfile" || true)
  mapfile -t tag_lines < <(grep -E '^ARG CHARON_TOOLCHAIN_TAG=' <<< "$dockerfile" || true)
  if (( ${#digest_lines[@]} != 1 || ${#tag_lines[@]} != 1 )); then
    return 1
  fi
  local digest="${digest_lines[0]#ARG CHARON_TOOLCHAIN_DIGEST=}"
  local tag="${tag_lines[0]#ARG CHARON_TOOLCHAIN_TAG=}"
  if ! [[ "$digest" =~ ^sha256:[0-9a-f]{64}$ && "$tag" =~ ^caddy-crowdsec-[0-9a-f]{16}$ ]]; then
    return 1
  fi
  printf '%s\t%s\n' "$digest" "$tag"
}

pins=""
declare -A seen_refs=()

# add_lenient_pin <ref>: never fails. See the header for the policy.
add_lenient_pin() {
  local ref="$1" line rc=0 dockerfile digest
  if ! dockerfile=$(git_in_repo show "$ref:Dockerfile" 2>/dev/null); then
    echo "$LOG_PREFIX skipped $ref: no readable Dockerfile" >&2
    return 0
  fi
  line=$(read_pin "$ref") || rc=$?
  case "$rc" in
    0)
      pins+="$line"$'\t'"$ref"$'\n'
      ;;
    3)
      echo "$LOG_PREFIX skipped $ref: no toolchain reference" >&2
      ;;
    *)
      echo "$LOG_PREFIX WARNING: $ref: toolchain pin unreadable; protecting the toolchain digests it mentions" >&2
      while IFS= read -r digest; do
        [[ -n "$digest" ]] && pins+="$digest"$'\t-\t'"$ref"$'\n'
      done < <(grep -E 'CHARON_TOOLCHAIN|charon-toolchain' <<< "$dockerfile" \
        | grep -oE 'sha256:[0-9a-f]{64}' | sort -u || true)
      ;;
  esac
}

# add_pin <ref> <must-pin: yes|no>
add_pin() {
  local ref="$1" must_pin="$2" line rc=0
  line=$(read_pin "$ref") || rc=$?
  case "$rc" in
    0)
      pins+="$line"$'\t'"$ref"$'\n'
      ;;
    3)
      if [[ "$must_pin" == yes ]]; then
        die "$ref: toolchain pin missing or unparseable (no toolchain reference at all)"
      fi
      echo "$LOG_PREFIX skipped $ref: predates the toolchain image" >&2
      ;;
    *)
      die "$ref: toolchain pin missing or unparseable"
      ;;
  esac
}

# Shallow history cannot prove which tags predate the toolchain image or what branches pin.
if [[ "$(git_in_repo rev-parse --is-shallow-repository 2>/dev/null || echo unknown)" != "false" ]]; then
  die "checkout is shallow or not a git repository; fetch full history (fetch-depth: 0)"
fi

if [[ "${TOOLCHAIN_PINS_SKIP_FETCH:-}" != "1" ]]; then
  git_in_repo fetch --quiet --prune --tags "$REMOTE" "+refs/heads/*:refs/remotes/$REMOTE/*" \
    || die "git fetch from $REMOTE failed; the pins cannot be read in full"
fi

for branch in "${EXPECTED_BRANCHES[@]}"; do
  ref="refs/remotes/$REMOTE/$branch"
  git_in_repo rev-parse --verify --quiet "$ref" >/dev/null \
    || die "expected ref $ref is missing"
  add_pin "$ref" yes
done

bot_refs=$(list_refs "refs/remotes/$REMOTE/$BOT_BRANCH_PATTERN")
while IFS= read -r ref; do
  [[ -z "$ref" ]] && continue
  seen_refs[$ref]=1
  add_pin "$ref" yes
done <<< "$bot_refs"

for branch in "${EXPECTED_BRANCHES[@]}"; do
  seen_refs[refs/remotes/$REMOTE/$branch]=1
done

tag_refs=$(list_refs refs/tags)
while IFS= read -r ref; do
  [[ -n "$ref" ]] && add_pin "$ref" no
done <<< "$tag_refs"

remote_refs=$(list_refs "refs/remotes/$REMOTE/")
while IFS= read -r ref; do
  [[ -z "$ref" || "$ref" == "refs/remotes/$REMOTE/HEAD" || -n "${seen_refs[$ref]:-}" ]] && continue
  add_lenient_pin "$ref"
done <<< "$remote_refs"

sorted=$(sort -u <<< "$pins" | grep . || true)
distinct=$(cut -f1 <<< "$sorted" | sort -u | grep -c . || true)
echo "$LOG_PREFIX ${distinct} distinct toolchain digests pinned across $(grep -c . <<< "$sorted") references" >&2
printf '%s\n' "$sorted"
