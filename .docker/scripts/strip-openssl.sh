#!/bin/sh
# .docker/scripts/strip-openssl.sh
#
# SHARED build-time step for the Dockerfile stages that must ship without OpenSSL:
# `toolchain-runtime` (the published ghcr.io/wikid82/charon-toolchain carrier image)
# and the final runtime stage. Both stages run this via
# `RUN --mount=type=bind,...`, so the script is never copied into an image.
#
# Nothing shipped in these images calls OpenSSL at runtime: the Go binaries (Charon,
# Caddy, CrowdSec, cscli) use crypto/tls and read the CA bundle from
# ca-certificates-bundle, which has no OpenSSL dependency. The only consumers were
# apk itself and busybox ssl_client, so callers must run this AFTER every apk or
# HTTPS use in their stage. apk is removed by design: a running container cannot
# install packages, so build a child image to add any.
#
# The assertion fails the build if any libssl/libcrypto file survives in the image.
# Any change to this file changes the toolchain key (scripts/toolchain-key.sh hashes it).

set -eu

apk del --no-cache ssl_client apk-tools libapk libssl3 libcrypto3

leftovers="$(find / -xdev \( -name 'libssl*' -o -name 'libcrypto*' \) 2>/dev/null || true)"
if [ -n "$leftovers" ]; then
    echo "ERROR: OpenSSL files remain in the image:" >&2
    echo "$leftovers" >&2
    exit 1
fi
echo "Verified no libssl/libcrypto files remain in the image"
