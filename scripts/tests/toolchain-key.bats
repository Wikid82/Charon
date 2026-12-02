#!/usr/bin/env bats
#
# scripts/toolchain-key.sh — determinism & sensitivity (spec §7).
#
#   * stable across a whitespace-only reformat OUTSIDE the two inline stages
#   * changes when a `go get` line INSIDE caddy-inline changes
#   * changes when a tracked ARG default (CADDY_VERSION / CADDY_GEOIP2_VERSION) moves
#   * changes when the digest-pinned golang base moves
#   * changes when the tonistiigi/xx pin moves
#   * changes when the ALPINE_IMAGE pin moves
#   * changes when the shared MUSL_VERSION floor moves
#   * changes when the shared ZLIB_VERSION pin moves (GitHub #2083)
#   * changes when the toolchain-runtime stage body changes (GitHub #2083)
#   * changes when the shared OpenSSL-strip script (.docker/scripts) changes
#   * does NOT change when .trivyignore changes (scan-time filter, not an input)
#   * works when no .trivyignore file exists (it is not a required input)
#   * fails loudly if stage extraction breaks

load helpers/toolchain_fixture

setup()    { tf_setup; }
teardown() { tf_teardown; }

key_of() { bash "$TF_ROOT/scripts/toolchain-key.sh" "$TF_DF"; }

@test "prints a caddy-crowdsec-<16hex> tag" {
  run key_of
  [ "$status" -eq 0 ]
  [[ "$output" =~ ^caddy-crowdsec-[0-9a-f]{16}$ ]]
}

@test "deterministic: two runs on the same Dockerfile agree" {
  a="$(key_of)"
  b="$(key_of)"
  [ "$a" = "$b" ]
}

@test "stable across a whitespace reformat OUTSIDE the inline stages" {
  before="$(key_of)"
  # Add blank lines / trailing space to the global ARG block and the final stage,
  # none of which is part of caddy-inline / crowdsec-inline.
  printf '\n\n# a new trailing comment\n' >> "$TF_DF"
  sed -i '1a # extra header comment' "$TF_DF"
  after="$(key_of)"
  [ "$before" = "$after" ]
}

@test "changes when a go get line INSIDE caddy-inline changes" {
  before="$(key_of)"
  export TF_CADDY_GET_LINE='    _retry go get golang.org/x/net@v9.9.9; \'
  tf_write_dockerfile
  after="$(key_of)"
  [ "$before" != "$after" ]
}

@test "changes when the CADDY_VERSION default is bumped" {
  before="$(key_of)"
  export TF_CADDY_VERSION=2.11.5
  tf_write_dockerfile
  after="$(key_of)"
  [ "$before" != "$after" ]
}

@test "changes when the CADDY_GEOIP2_VERSION plugin pin is bumped (B4)" {
  before="$(key_of)"
  export TF_GEOIP2_VERSION='v0.0.0-20270101000000-abcdefabcdef'
  tf_write_dockerfile
  after="$(key_of)"
  [ "$before" != "$after" ]
}

@test "changes when the digest-pinned golang base moves (N4)" {
  before="$(key_of)"
  export TF_GOLANG_DIGEST='sha256:1111111111111111111111111111111111111111111111111111111111111111'
  tf_write_dockerfile
  after="$(key_of)"
  [ "$before" != "$after" ]
}

@test "changes when the tonistiigi/xx pin moves (N4)" {
  before="$(key_of)"
  export TF_XX_PIN='tonistiigi/xx:1.9.1@sha256:1111111111111111111111111111111111111111111111111111111111111111'
  tf_write_dockerfile
  after="$(key_of)"
  [ "$before" != "$after" ]
}

@test "changes when the ALPINE_IMAGE pin moves" {
  before="$(key_of)"
  export TF_ALPINE_IMAGE='alpine:3.25.0@sha256:2222222222222222222222222222222222222222222222222222222222222222'
  tf_write_dockerfile
  after="$(key_of)"
  [ "$before" != "$after" ]
}

@test "changes when the shared MUSL_VERSION floor is bumped" {
  before="$(key_of)"
  export TF_MUSL_VERSION=1.2.6-r6
  tf_write_dockerfile
  after="$(key_of)"
  [ "$before" != "$after" ]
}

@test "changes when the shared BUSYBOX_VERSION floor is bumped" {
  before="$(key_of)"
  export TF_BUSYBOX_VERSION=1.37.0-r33
  tf_write_dockerfile
  after="$(key_of)"
  [ "$before" != "$after" ]
}

@test "changes when the shared ZLIB_VERSION pin is bumped" {
  before="$(key_of)"
  export TF_ZLIB_VERSION=1.4-r1
  tf_write_dockerfile
  after="$(key_of)"
  [ "$before" != "$after" ]
}

@test "changes when the toolchain-runtime stage body changes" {
  before="$(key_of)"
  export TF_RUNTIME_APK_LINE='RUN apk add --no-cache --upgrade "zlib=${ZLIB_VERSION}" "musl>=${MUSL_VERSION}" "musl-utils>=${MUSL_VERSION}"'
  tf_write_dockerfile
  after="$(key_of)"
  [ "$before" != "$after" ]
}

@test "stable when the tonistiigi/xx and ALPINE_IMAGE pins are re-emitted unchanged" {
  before="$(key_of)"
  # Re-write the fixture with the exact same (default) xx / alpine pins.
  export TF_XX_PIN='tonistiigi/xx:1.9.0@sha256:c64defb9ed5a91eacb37f96ccc3d4cd72521c4bd18d5442905b95e2226b0e707'
  export TF_ALPINE_IMAGE='alpine:3.24.1@sha256:28bd5fe8b56d1bd048e5babf5b10710ebe0bae67db86916198a6eec434943f8b'
  tf_write_dockerfile
  after="$(key_of)"
  [ "$before" = "$after" ]
}

@test "does NOT change when a .trivyignore entry is added" {
  before="$(key_of)"
  printf 'another-cve\n' >> "$TF_ROOT/.trivyignore"
  after="$(key_of)"
  [ "$before" = "$after" ]
}

@test "does NOT change when a .trivyignore comment is edited" {
  printf '# exp: 2026-01-01 original note\nsome-cve-id\n' > "$TF_ROOT/.trivyignore"
  before="$(key_of)"
  printf '# exp: 2027-06-01 re-verified, extended review date\nsome-cve-id\n' > "$TF_ROOT/.trivyignore"
  after="$(key_of)"
  [ "$before" = "$after" ]
}

@test "works when no .trivyignore file exists (not a required input)" {
  rm -f "$TF_ROOT/.trivyignore"
  run key_of
  [ "$status" -eq 0 ]
  [[ "$output" =~ ^caddy-crowdsec-[0-9a-f]{16}$ ]]
}

@test "key with and without .trivyignore is identical" {
  with="$(key_of)"
  rm -f "$TF_ROOT/.trivyignore"
  without="$(key_of)"
  [ "$with" = "$without" ]
}

@test "fails loudly when a required inline stage is missing" {
  sed -i 's/ AS caddy-inline/ AS caddy-scratch/' "$TF_DF"
  run key_of
  [ "$status" -ne 0 ]
  [[ "$output" == *"caddy-inline"* ]]
}

@test "fails loudly when the toolchain-runtime stage is missing" {
  sed -i 's/ AS toolchain-runtime/ AS toolchain-scratch/' "$TF_DF"
  run key_of
  [ "$status" -ne 0 ]
  [[ "$output" == *"toolchain-runtime"* ]]
}

@test "fails loudly when stage extraction is truncated to a stub" {
  # Blank the caddy-inline body down to just the FROM line.
  awk '
    /AS caddy-inline$/ { print; skip=1; next }
    skip && /^FROM / { skip=0 }
    skip { next }
    { print }
  ' "$TF_DF" > "$TF_DF.new" && mv "$TF_DF.new" "$TF_DF"
  run key_of
  [ "$status" -ne 0 ]
  [[ "$output" == *"extraction looks wrong"* || "$output" == *"caddy-inline"* ]]
}

@test "changes when the shared OpenSSL-strip script changes" {
  before="$(key_of)"
  printf '# a script-only edit\n' >> "$TF_ROOT/.docker/scripts/strip-openssl.sh"
  after="$(key_of)"
  [ "$before" != "$after" ]
}

@test "fails loudly when the shared OpenSSL-strip script is missing" {
  rm -f "$TF_ROOT/.docker/scripts/strip-openssl.sh"
  run key_of
  [ "$status" -eq 3 ]
  [[ "$output" == *"strip-openssl.sh"* ]]
}
