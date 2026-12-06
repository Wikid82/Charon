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
# REPRODUCIBILITY (#2112): apk-tools 3 appends a wall-clock timestamp line to
# /var/log/apk.log on every apk add/del. buildx `rewrite-timestamp=true` clamps file
# mtimes but not file contents, so that log made otherwise identical builds differ.
# Every apk call in the callers' stages (and the `apk del` below) must pass
# `--no-logfile`. The guard after the `apk del` fails the build if a log still exists.
#
# The assertion fails the build if any libssl/libcrypto file survives in the image.
# Any change to this file changes the toolchain key (scripts/toolchain-key.sh hashes it).

set -eu

apk del --no-cache --no-logfile ssl_client apk-tools libapk libssl3 libcrypto3

[ ! -e /var/log/apk.log ] || { echo "ERROR: /var/log/apk.log present (non-reproducible)"; exit 1; }

leftovers="$(find / -xdev \( -name 'libssl*' -o -name 'libcrypto*' \) 2>/dev/null || true)"
if [ -n "$leftovers" ]; then
    echo "ERROR: OpenSSL files remain in the image:" >&2
    echo "$leftovers" >&2
    exit 1
fi
echo "Verified no libssl/libcrypto files remain in the image"
