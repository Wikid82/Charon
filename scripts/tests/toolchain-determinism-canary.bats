#!/usr/bin/env bats
#
# scripts/ci/toolchain-determinism-canary.sh — synthetic OCI layouts (GitHub #2112).
#
#   * identical layouts exit 0
#   * a layer whose file content differs exits 1 and names the file
#   * a missing tarball argument exits 2
#   * a tarball without index.json exits 2

SCRIPT="${BATS_TEST_DIRNAME}/../ci/toolchain-determinism-canary.sh"

# descriptor <layout-src> <file> <mediaType> [platform-json]
# Copies <file> into the layout's blobs/sha256 directory and prints its OCI
# descriptor as compact JSON.
descriptor() {
  local src="$1" file="$2" media="$3" platform="${4:-null}" hex size
  hex="$(sha256sum "$file" | cut -d' ' -f1)"
  size="$(wc -c <"$file")"
  cp "$file" "$src/blobs/sha256/$hex"
  jq -cn --arg m "$media" --arg d "sha256:$hex" --argjson s "$size" --argjson p "$platform" \
    '{mediaType: $m, digest: $d, size: $s} + (if $p == null then {} else {platform: $p} end)'
}

# make_layout <name> <apk-log-content>
# Writes $BATS_TEST_TMPDIR/<name>.tar: one platform (linux/amd64), two layers.
# Layer 1 carries usr/bin/caddy; layer 2 carries var/log/apk.log with the given
# content. Tars are built with fixed mtime and owner so identical inputs give
# byte-identical layers.
make_layout() {
  local name="$1" apk_log="$2"
  local src="$BATS_TEST_TMPDIR/$name-layout" stage1="$BATS_TEST_TMPDIR/$name-l1" stage2="$BATS_TEST_TMPDIR/$name-l2"
  rm -rf "$src" "$stage1" "$stage2"
  mkdir -p "$src/blobs/sha256" "$stage1/usr/bin" "$stage2/var/log"
  echo "caddy-binary" >"$stage1/usr/bin/caddy"
  printf '%s' "$apk_log" >"$stage2/var/log/apk.log"

  local layer
  for n in 1 2; do
    local stage="$BATS_TEST_TMPDIR/$name-l$n"
    layer="$BATS_TEST_TMPDIR/$name-layer$n.tar.gz"
    tar --sort=name --mtime=@0 --owner=0 --group=0 --numeric-owner -cf - -C "$stage" . | gzip -n >"$layer"
  done

  local cfg="$BATS_TEST_TMPDIR/$name-config.json" platform='{"os":"linux","architecture":"amd64"}'
  printf '{"architecture":"amd64","os":"linux"}' >"$cfg"
  local config_desc l1 l2 manifest_file manifest_desc index_file index_desc
  config_desc="$(descriptor "$src" "$cfg" application/vnd.oci.image.config.v1+json)"
  l1="$(descriptor "$src" "$BATS_TEST_TMPDIR/$name-layer1.tar.gz" application/vnd.oci.image.layer.v1.tar+gzip)"
  l2="$(descriptor "$src" "$BATS_TEST_TMPDIR/$name-layer2.tar.gz" application/vnd.oci.image.layer.v1.tar+gzip)"

  manifest_file="$BATS_TEST_TMPDIR/$name-manifest.json"
  jq -cn --argjson c "$config_desc" --argjson l "[$l1,$l2]" \
    '{schemaVersion: 2, mediaType: "application/vnd.oci.image.manifest.v1+json", config: $c, layers: $l}' \
    >"$manifest_file"
  manifest_desc="$(descriptor "$src" "$manifest_file" application/vnd.oci.image.manifest.v1+json "$platform")"

  index_file="$BATS_TEST_TMPDIR/$name-index-blob.json"
  jq -cn --argjson m "$manifest_desc" \
    '{schemaVersion: 2, mediaType: "application/vnd.oci.image.index.v1+json", manifests: [$m]}' \
    >"$index_file"
  index_desc="$(descriptor "$src" "$index_file" application/vnd.oci.image.index.v1+json)"

  jq -cn --argjson i "$index_desc" '{schemaVersion: 2, manifests: [$i]}' >"$src/index.json"
  tar -cf "$BATS_TEST_TMPDIR/$name.tar" -C "$src" index.json blobs
}

setup() {
  make_layout a "apk log line from build A
"
  make_layout b "apk log line from build A
"
  make_layout c "apk log line from build B (different wall clock)
"
}

@test "identical layouts exit 0" {
  run bash "$SCRIPT" "$BATS_TEST_TMPDIR/a.tar" "$BATS_TEST_TMPDIR/b.tar"
  [ "$status" -eq 0 ]
  [[ "$output" == *"identical index digest"* ]]
}

@test "a layer whose file content differs exits 1 and names the file" {
  run bash "$SCRIPT" "$BATS_TEST_TMPDIR/a.tar" "$BATS_TEST_TMPDIR/c.tar"
  [ "$status" -eq 1 ]
  [[ "$output" == *"::error title=Toolchain determinism::"* ]]
  [[ "$output" == *"var/log/apk.log"* ]]
  [[ "$output" == *"layer 1"* ]]
  # Only the differing layer is named; the untouched binary layer is not.
  [[ "$output" != *"usr/bin/caddy"* ]]
}

@test "a missing tar argument exits 2" {
  run bash "$SCRIPT" "$BATS_TEST_TMPDIR/a.tar"
  [ "$status" -eq 2 ]
  [[ "$output" == *"usage:"* ]]
}

@test "a tarball without index.json exits 2" {
  mkdir -p "$BATS_TEST_TMPDIR/no-index/blobs/sha256"
  echo "junk" >"$BATS_TEST_TMPDIR/no-index/blobs/sha256/junk"
  tar -cf "$BATS_TEST_TMPDIR/no-index.tar" -C "$BATS_TEST_TMPDIR/no-index" blobs
  run bash "$SCRIPT" "$BATS_TEST_TMPDIR/a.tar" "$BATS_TEST_TMPDIR/no-index.tar"
  [ "$status" -eq 2 ]
  [[ "$output" == *"no index.json"* ]]
}
