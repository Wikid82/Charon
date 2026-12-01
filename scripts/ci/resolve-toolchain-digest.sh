#!/usr/bin/env bash
# scripts/ci/resolve-toolchain-digest.sh
#
# Print the manifest-list (OCI index) digest that <image>:<tag> currently
# resolves to in the registry, e.g. `sha256:0112e1...`.
#
# Exits 1 (printing nothing on stdout) when the tag does not resolve, so callers
# can tell "not published" apart from a real digest:
#
#   if digest="$(bash scripts/ci/resolve-toolchain-digest.sh "$IMAGE" "$KEY")"; then ...
#
# Used by .github/workflows/toolchain-image.yml both to decide whether to build
# and, crucially, to re-resolve the tag right before the pin is written. Two
# runs can publish the same content-addressed tag (e.g. a push-triggered build
# and the forced weekly rebuild); the registry keeps whichever pushed last, so
# the pin must come from the registry, not from the writing run's own build.
#
# Requires `docker buildx` (already logged in to the registry for private
# images) and `jq`.

set -euo pipefail

if [[ $# -ne 2 || -z "$1" || -z "$2" ]]; then
  echo "usage: $(basename "$0") <image> <tag>" >&2
  exit 2
fi

image="$1"
tag="$2"

if ! raw="$(docker buildx imagetools inspect "${image}:${tag}" --format '{{json .Manifest}}' 2>/dev/null)"; then
  exit 1
fi

digest="$(jq -r '.digest // empty' <<<"$raw" 2>/dev/null || true)"
if [[ ! "$digest" =~ ^sha256:[0-9a-f]{64}$ ]]; then
  exit 1
fi

echo "$digest"
