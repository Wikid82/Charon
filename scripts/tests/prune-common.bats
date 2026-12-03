#!/usr/bin/env bats
#
# scripts/lib/prune-common.sh — tag classification shared by the GHCR and Docker Hub prunes.

hex64=$(printf '%064d' 7)

setup() {
  PF_ROOT="$(cd "$BATS_TEST_DIRNAME/../.." && pwd)"
  export LOG_PREFIX="[test]"
  unset PROTECTED_REGEX BUILD_TAG_REGEX ATTACHED_TAG_REGEX
  # shellcheck source=/dev/null
  source "$PF_ROOT/scripts/lib/prune-common.sh"
  load_tag_patterns
}

@test "no tags is untagged" {
  run classify_tags
  [ "$output" = untagged ]
}

@test "a release tag protects the version even alongside an attached tag" {
  run classify_tags v1.2.3 "sha256-$hex64"
  [ "$output" = protected ]
}

@test "sha256 subject tags, including signature, attestation and SBOM suffixes, are attached" {
  for t in "sha256-$hex64" "sha256-$hex64.sig" "sha256-$hex64.att" "sha256-$hex64.sbom"; do
    run classify_tags "$t"
    [ "$output" = attached ]
  done
}

@test "an attached tag next to build tags is attached" {
  run classify_tags "sha256-$hex64" build-abc1234-amd64
  [ "$output" = attached ]
}

@test "an attached tag next to an aged tag is aged" {
  run classify_tags "sha256-$hex64" nightly-2026-01-01
  [ "$output" = aged ]
}

@test "sha256 tags that are not a 64-hex subject stay build class" {
  run classify_tags sha256-abcdef.sbom
  [ "$output" = build ]
}

@test "per-build and aged tags keep their classes" {
  run classify_tags build-abc1234-amd64
  [ "$output" = build ]
  run classify_tags nightly-2026-01-01
  [ "$output" = aged ]
}

@test "attached_subject returns the digest an attached tag refers to" {
  run attached_subject "sha256-$hex64.att"
  [ "$output" = "sha256:$hex64" ]
}

@test "attached_subject is empty for non-attached tags" {
  run attached_subject build-abc1234-amd64
  [ -z "$output" ]
}
