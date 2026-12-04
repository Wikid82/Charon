# Shared fixture for scripts/tests/cosign-ci.bats.
#
# Points COSIGN_BIN at a stub that records each call's argv (one line per call)
# in $CS_DIR/calls. Per-call exit codes come from $CS_DIR/codes (space
# separated; the last code repeats), and stdout from $CS_DIR/stdout. With
# CS_WRITE_BUNDLE=1 the stub writes a bundle whose mediaType is CS_MEDIATYPE to
# the path that follows --bundle, so the sign-blob bundle check can be exercised.
# No network and no Sigstore.

cs_setup() {
  CS_DIR="$BATS_TEST_TMPDIR/cosign"
  export CS_DIR
  mkdir -p "$CS_DIR"
  : > "$CS_DIR/calls"
  : > "$CS_DIR/stdout"
  printf '0\n' > "$CS_DIR/codes"
  cat > "$CS_DIR/cosign" <<'STUB'
#!/usr/bin/env bash
set -u
printf '%s\n' "$*" >> "$CS_DIR/calls"
read -r -a codes < "$CS_DIR/codes"
idx=$(( $(wc -l < "$CS_DIR/calls") - 1 ))
(( idx < ${#codes[@]} )) || idx=$(( ${#codes[@]} - 1 ))
cat "$CS_DIR/stdout"
if [[ "${CS_WRITE_BUNDLE:-0}" == 1 ]]; then
  prev=""
  for arg in "$@"; do
    if [[ "$prev" == --bundle ]]; then
      printf '{"mediaType":"%s"}\n' "${CS_MEDIATYPE:-application/vnd.dev.sigstore.bundle.v0.3+json}" > "$arg"
    fi
    prev="$arg"
  done
fi
exit "${codes[$idx]}"
STUB
  chmod +x "$CS_DIR/cosign"
  export COSIGN_BIN="$CS_DIR/cosign"
  export COSIGN_CI_RETRY_DELAY=0 COSIGN_CI_ATTEMPTS=3
  unset COSIGN_CI_ISSUER CS_WRITE_BUNDLE CS_MEDIATYPE
}

# cs_codes <code>...: exit code of each successive cosign call (last one repeats).
cs_codes() { printf '%s\n' "$*" > "$CS_DIR/codes"; }

# cs_stdout <line>...: lines the stub prints on every call.
cs_stdout() { printf '%s\n' "$@" > "$CS_DIR/stdout"; }

cs_calls() { cat "$CS_DIR/calls"; }

cs_call_count() { wc -l < "$CS_DIR/calls" | tr -d ' '; }

# cs_attestation_line <predicateType>: one line of `cosign verify-attestation` output.
cs_attestation_line() {
  local payload
  payload="$(printf '{"predicateType":"%s"}' "$1" | base64 | tr -d '\n')"
  printf '{"payloadType":"application/vnd.in-toto+json","payload":"%s"}\n' "$payload"
}
