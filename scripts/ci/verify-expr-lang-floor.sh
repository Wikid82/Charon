#!/usr/bin/env bash
# Verifies that the Go binaries shipped in a Charon image embed expr-lang/expr at or above
# the patched floor for CVE-2025-68156.
#
# The image is never executed: no `docker run`, so the entrypoint and the application
# never boot. Each binary is copied out of a stopped container and inspected with
# `go version -m`, which reads the module build info embedded at compile time.
#
# Checks:
#   /usr/bin/caddy          may omit expr-lang/expr; if it embeds it, the version must be >= floor
#   /usr/local/bin/crowdsec must embed expr-lang/expr at >= floor
#   /usr/local/bin/cscli    must embed expr-lang/expr at >= floor
#
# Any failure (pull, create, copy, inspection, missing Go toolchain, unparseable version,
# or a version below the floor) exits non-zero. Containers and temporary files are removed
# on every exit path.
#
# Usage: verify-expr-lang-floor.sh --image <registry/repo@sha256:digest>
#
# Environment overrides (used by the bats tests):
#   DOCKER_BIN  docker client to call (default: docker)
#   GO_BIN      Go toolchain to call (default: go)

set -euo pipefail

# Patched floor. Fixed here on purpose: it tracks the CVE fix, not the Dockerfile pin.
readonly EXPR_LANG_FLOOR="v1.17.7"
readonly EXPR_LANG_MODULE="github.com/expr-lang/expr"
readonly IMAGE_PLATFORM="linux/amd64"
readonly DOCKER_BIN="${DOCKER_BIN:-docker}"
readonly GO_BIN="${GO_BIN:-go}"

CID=""
WORK=""

cleanup() {
  local rc=$?
  if [[ -n "$CID" ]]; then
    "$DOCKER_BIN" rm -f "$CID" >/dev/null 2>&1 || true
  fi
  if [[ -n "$WORK" ]]; then
    rm -rf "$WORK"
  fi
  exit "$rc"
}

die() {
  echo "::error::$*" >&2
  exit 1
}

usage() {
  echo "usage: $0 --image <registry/repo@sha256:digest>" >&2
  exit 2
}

# parse_semver <version>: prints "major minor patch prerelease" (prerelease empty when absent).
# Build metadata (+incompatible, +meta) is ignored. Returns 1 when the version is not semver.
parse_semver() {
  local version="$1"
  local re='^v([0-9]+)\.([0-9]+)\.([0-9]+)(-[0-9A-Za-z.-]+)?(\+[0-9A-Za-z.-]+)?$'
  [[ "$version" =~ $re ]] || return 1
  printf '%s %s %s %s\n' "${BASH_REMATCH[1]}" "${BASH_REMATCH[2]}" "${BASH_REMATCH[3]}" "${BASH_REMATCH[4]#-}"
}

# version_meets_floor <version>: returns 0 when at or above EXPR_LANG_FLOOR, 1 when below,
# 2 when the version cannot be parsed. Core numbers compare numerically; at an equal core a
# pre-release sorts below the release, as in semver.
version_meets_floor() {
  local got floor
  got="$(parse_semver "$1")" || return 2
  floor="$(parse_semver "$EXPR_LANG_FLOOR")"
  local -a g f
  read -r -a g <<< "$got"
  read -r -a f <<< "$floor"
  local i
  for i in 0 1 2; do
    if ((10#${g[i]} > 10#${f[i]})); then return 0; fi
    if ((10#${g[i]} < 10#${f[i]})); then return 1; fi
  done
  # Equal core: a pre-release (g[3] non-empty) is below the release floor.
  if [[ -n "${g[3]:-}" ]]; then return 1; fi
  return 0
}

# expr_lang_version <go version -m output>: prints the effective expr-lang/expr version.
# A `=>` replace line that follows the dep line overrides it. Prints nothing when the module
# is absent, and "local-replace" when it is replaced by a path with no version.
expr_lang_version() {
  awk -v mod="$EXPR_LANG_MODULE" '
    $1 == "dep" && $2 == mod && !found { version = $3; found = 1; pending = 1; next }
    pending && $1 == "=>" {
      version = ($3 == "") ? "local-replace" : $3
      pending = 0
      next
    }
    { pending = 0 }
    END { if (found) print version }
  '
}

# check_binary <image path> <must embed expr-lang: yes|no>
check_binary() {
  local path="$1" must_embed="$2"
  local name out version rc
  name="$(basename "$path")"
  local file="$WORK/$name"

  echo ""
  echo "==> ${path}"
  if ! "$DOCKER_BIN" cp "${CID}:${path}" "$file" >/dev/null; then
    die "could not copy ${path} out of the image"
  fi

  if ! out="$("$GO_BIN" version -m "$file" 2>&1)"; then
    die "${path} is not a Go binary with build info: ${out}"
  fi

  version="$(expr_lang_version <<< "$out")"
  if [[ -z "$version" ]]; then
    if [[ "$must_embed" == "yes" ]]; then
      die "${path} does not embed ${EXPR_LANG_MODULE}; cannot confirm the CVE-2025-68156 fix"
    fi
    echo "✅ ${path} does not embed ${EXPR_LANG_MODULE}; nothing to check (CVE-2025-68156 not applicable)"
    return 0
  fi
  if [[ "$version" == "local-replace" ]]; then
    die "${path} replaces ${EXPR_LANG_MODULE} with a local path; the version cannot be verified"
  fi

  rc=0
  version_meets_floor "$version" || rc=$?
  case "$rc" in
    0) echo "✅ ${path} embeds ${EXPR_LANG_MODULE} ${version} (>= ${EXPR_LANG_FLOOR})" ;;
    1) die "${path} embeds ${EXPR_LANG_MODULE} ${version}, below the patched floor ${EXPR_LANG_FLOOR} (CVE-2025-68156)" ;;
    *) die "${path} embeds ${EXPR_LANG_MODULE} with an unparseable version: ${version}" ;;
  esac
}

main() {
  local image=""
  while [[ $# -gt 0 ]]; do
    case "$1" in
      --image)
        [[ $# -ge 2 ]] || usage
        image="$2"
        shift 2
        ;;
      *) usage ;;
    esac
  done
  [[ -n "$image" ]] || usage
  # Digest-only: the check must inspect exactly the image that will be signed and published.
  [[ "$image" == *@sha256:* ]] || die "image must be referenced by digest (registry/repo@sha256:...): ${image}"

  command -v "$GO_BIN" >/dev/null 2>&1 || die "Go toolchain (${GO_BIN}) is required to read binary build info"
  command -v "$DOCKER_BIN" >/dev/null 2>&1 || die "docker is required"

  trap cleanup EXIT
  WORK="$(mktemp -d)"

  echo "==> Pulling ${image} (${IMAGE_PLATFORM})"
  if ! "$DOCKER_BIN" pull --platform "$IMAGE_PLATFORM" "$image" >/dev/null; then
    die "could not pull ${image}"
  fi
  if ! CID="$("$DOCKER_BIN" create --pull=never --platform "$IMAGE_PLATFORM" "$image")"; then
    die "could not create a container from ${image}"
  fi

  check_binary /usr/bin/caddy no
  check_binary /usr/local/bin/crowdsec yes
  check_binary /usr/local/bin/cscli yes

  echo ""
  echo "✅ CVE-2025-68156 floor check passed (expr-lang/expr >= ${EXPR_LANG_FLOOR})"
}

main "$@"
