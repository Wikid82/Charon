#!/usr/bin/env bash
# scripts/ci/toolchain-determinism-canary.sh
#
# Compare two LOCAL OCI-layout exports of the toolchain-runtime stage and fail
# when their top-level index digests differ. This is the regression canary for
# GitHub #2112: any non-deterministic file in the toolchain image (apk.log was
# the root cause) changes a layer digest, which changes the index digest.
#
# Usage: toolchain-determinism-canary.sh <oci-tar-a> <oci-tar-b>
# Exit:  0 identical index digest
#        1 digests differ (diagnosis printed, ::error annotations emitted)
#        2 usage or tooling error (missing tool, unreadable or malformed layout)
#
# Diagnosis method (the same one that located the apk.log root cause): for each
# platform whose child manifest differs, list the layer digests side by side;
# for each differing layer index, extract both layer tarballs and diff a
# per-file sha256sum listing to name the files whose contents diverge.
#
# Only tar, jq, sha256sum and gzip are required. No registry or network access.

set -euo pipefail

readonly EXIT_SAME=0
readonly EXIT_DIFF=1
readonly EXIT_USAGE=2

die() {
  echo "toolchain-determinism-canary: $*" >&2
  exit "$EXIT_USAGE"
}

for tool in tar jq sha256sum gzip; do
  command -v "$tool" >/dev/null 2>&1 || die "required tool not found: $tool"
done

if [[ $# -ne 2 || -z "$1" || -z "$2" ]]; then
  echo "usage: $(basename "$0") <oci-tar-a> <oci-tar-b>" >&2
  exit "$EXIT_USAGE"
fi

TAR_A="$1"
TAR_B="$2"
for f in "$TAR_A" "$TAR_B"; do
  [[ -f "$f" ]] || die "not a file: $f"
done

WORK="$(mktemp -d)"
trap 'rm -rf "$WORK"' EXIT

# top_digest <oci-tar>: print the digest of manifests[0] in the tarball's
# index.json (the top-level image index).
top_digest() {
  local tar="$1" index digest
  index="$(tar -xOf "$tar" index.json 2>/dev/null)" \
    || die "no index.json inside $tar (not an OCI layout tarball?)"
  digest="$(jq -r '.manifests[0].digest // empty' <<<"$index")" \
    || die "unparseable index.json inside $tar"
  [[ -n "$digest" ]] || die "index.json inside $tar has no manifests[0].digest"
  printf '%s\n' "$digest"
}

digest_a="$(top_digest "$TAR_A")" || exit "$EXIT_USAGE"
digest_b="$(top_digest "$TAR_B")" || exit "$EXIT_USAGE"

if [[ "$digest_a" == "$digest_b" ]]; then
  echo "Toolchain determinism: identical index digest ($digest_a)"
  exit "$EXIT_SAME"
fi

# blob_path <layout-dir> <digest>: print the path of a blob in an extracted
# layout, failing when the algorithm is not sha256 or the blob is absent.
blob_path() {
  local dir="$1" digest="$2" path
  [[ "$digest" == sha256:* ]] || die "unsupported digest algorithm: $digest"
  path="$dir/blobs/sha256/${digest#sha256:}"
  [[ -f "$path" ]] || die "blob $digest is missing from layout $dir"
  printf '%s\n' "$path"
}

# platform_entries <image-index-blob>: one "<os>/<arch>/<variant>\t<digest>"
# line per child manifest. Entries without a platform (attestations) are keyed
# as "unknown/unknown/".
platform_entries() {
  jq -r '.manifests[]
    | [((.platform.os // "unknown") + "/" + (.platform.architecture // "unknown")
        + "/" + (.platform.variant // "")), .digest]
    | @tsv' "$1"
}

# layer_listing <layout-dir> <layer-digest> <stage-dir> <out-file>: extract one
# layer (gzip or plain tar) and write "sha256  ./path" lines for every regular
# file, sorted by path. Symlinks and directories are not hashed.
layer_listing() {
  local layer stage="$3" out="$4"
  layer="$(blob_path "$1" "$2")"
  mkdir -p "$stage"
  if gzip -t "$layer" 2>/dev/null; then
    gzip -dc "$layer" | tar -xf - -C "$stage"
  else
    tar -xf "$layer" -C "$stage"
  fi
  (cd "$stage" && find . -type f -print0 | sort -z | xargs -0 -r sha256sum) >"$out"
}

# changed_paths <listing-a> <listing-b>: print the paths whose hash differs or
# that exist in only one listing. Paths start at column 67 (64-hex digest, two
# spaces), so names containing spaces are preserved.
changed_paths() {
  awk '
    FILENAME == ARGV[1] { a[substr($0, 67)] = substr($0, 1, 64); next }
    { b[substr($0, 67)] = substr($0, 1, 64) }
    END {
      for (p in a) if (!(p in b) || a[p] != b[p]) print p
      for (p in b) if (!(p in a)) print p
    }' "$1" "$2" | sort
}

# diagnose_layer <platform> <index> <dir-a> <layer-a> <dir-b> <layer-b> <tag>:
# print the per-file diff for one differing layer and emit ::error annotations
# naming each differing file.
diagnose_layer() {
  local platform="$1" index="$2" dir_a="$3" layer_a="$4" dir_b="$5" layer_b="$6" tag="$7"
  local list_a="$WORK/$tag-a.sha256" list_b="$WORK/$tag-b.sha256" changed path
  layer_listing "$dir_a" "$layer_a" "$WORK/$tag-stage-a" "$list_a"
  layer_listing "$dir_b" "$layer_b" "$WORK/$tag-stage-b" "$list_b"
  echo "  layer $index: per-file sha256sum diff (a -> b)"
  diff -u --label "a/layer-$index" --label "b/layer-$index" "$list_a" "$list_b" || true
  changed="$(changed_paths "$list_a" "$list_b")"
  if [[ -z "$changed" ]]; then
    echo "  layer $index: no file content differences; the layer tarball differs in tar metadata (mtime, owner, mode) or entry order"
    return 0
  fi
  while IFS= read -r path; do
    echo "::error title=Toolchain determinism::platform $platform layer $index: file differs: $path"
  done <<<"$changed"
}

# diagnose_platform <platform> <digest-a> <digest-b> <dir-a> <dir-b>: compare the
# child manifests of one platform, print their layer digests side by side and
# diagnose every layer whose digest differs.
diagnose_platform() {
  local platform="$1" manifest_a manifest_b i count
  local -a layers_a=() layers_b=()
  manifest_a="$(blob_path "$4" "$2")"
  manifest_b="$(blob_path "$5" "$3")"
  mapfile -t layers_a < <(jq -r '.layers[].digest' "$manifest_a")
  mapfile -t layers_b < <(jq -r '.layers[].digest' "$manifest_b")

  echo "Platform $platform: manifest $2 (a) vs $3 (b)"
  count=${#layers_a[@]}
  if ((${#layers_b[@]} > count)); then count=${#layers_b[@]}; fi
  for ((i = 0; i < count; i++)); do
    local la="${layers_a[i]:--}" lb="${layers_b[i]:--}" mark="  "
    [[ "$la" == "$lb" ]] || mark="!="
    printf '  %s layer %2d  a=%-72s  b=%s\n' "$mark" "$i" "$la" "$lb"
  done

  for ((i = 0; i < count; i++)); do
    [[ "${layers_a[i]:--}" == "${layers_b[i]:--}" ]] && continue
    if [[ -z "${layers_a[i]:-}" || -z "${layers_b[i]:-}" ]]; then
      echo "::error title=Toolchain determinism::platform $platform: layer count differs (a=${#layers_a[@]}, b=${#layers_b[@]})"
      continue
    fi
    diagnose_layer "$platform" "$i" "$4" "${layers_a[i]}" "$5" "${layers_b[i]}" \
      "${platform//\//_}-$i"
  done
}

echo "::error title=Toolchain determinism::index digest differs: a=$digest_a b=$digest_b"
echo "Diagnosing non-determinism between $TAR_A and $TAR_B"

DIR_A="$WORK/layout-a"
DIR_B="$WORK/layout-b"
mkdir -p "$DIR_A" "$DIR_B"
tar -xf "$TAR_A" -C "$DIR_A" || die "could not extract $TAR_A"
tar -xf "$TAR_B" -C "$DIR_B" || die "could not extract $TAR_B"

index_a="$(blob_path "$DIR_A" "$digest_a")"
index_b="$(blob_path "$DIR_B" "$digest_b")"

declare -A child_b=()
while IFS=$'\t' read -r platform digest; do
  child_b["$platform"]="$digest"
done < <(platform_entries "$index_b")

declare -A seen=()
while IFS=$'\t' read -r platform digest_pa; do
  seen["$platform"]=1
  if [[ -z "${child_b[$platform]:-}" ]]; then
    echo "::error title=Toolchain determinism::platform $platform present only in a"
    continue
  fi
  if [[ "$digest_pa" == "${child_b[$platform]}" ]]; then
    echo "Platform $platform: manifest identical ($digest_pa)"
    continue
  fi
  diagnose_platform "$platform" "$digest_pa" "${child_b[$platform]}" "$DIR_A" "$DIR_B"
done < <(platform_entries "$index_a")

for platform in "${!child_b[@]}"; do
  [[ -n "${seen[$platform]:-}" ]] || echo "::error title=Toolchain determinism::platform $platform present only in b"
done

exit "$EXIT_DIFF"
