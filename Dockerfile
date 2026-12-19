# Multi-stage Dockerfile for Charon with integrated Caddy
# Single container deployment for simplified home user setup

# Build arguments for versioning
ARG VERSION=dev
ARG BUILD_DATE
ARG VCS_REF
# Set BUILD_DEBUG=1 to build with debug symbols (required for Delve debugging)
ARG BUILD_DEBUG=0

# ---- Prebuilt Caddy + CrowdSec toolchain image ----
# Built by .github/workflows/toolchain-image.yml from the caddy-inline /
# crowdsec-inline stages below (--target toolchain-runtime). Bumped by that
# workflow's bot PR when a security-relevant input moves OR the DAILY
# `--no-cache --pull` rebuild produces a new digest. The freshness-guard CI
# check (scripts/verify-toolchain-pin.sh) fails any PR where TAG/DIGEST is
# stale for the current pins.
ARG CHARON_TOOLCHAIN_IMAGE=ghcr.io/styxworks/charon-toolchain
# NOT Renovate-tracked (a content-hash tag has no series to follow, N7) — the
# toolchain-image.yml bot owns these two lines. DIGEST is the arch-independent
# manifest-list (OCI index) digest, so one pin covers linux/amd64 + linux/arm64.
ARG CHARON_TOOLCHAIN_TAG=caddy-crowdsec-0dba02c7c2bbfec9
ARG CHARON_TOOLCHAIN_DIGEST=sha256:ce1f385cd8b68e77f9e6baf49f3b1f64dac0df4aea786d8cc29fd7296eae44e6

# Stage selector — default consumes the prebuilt toolchain image (no compile).
# Fork PRs / bootstrap / offline builds pass
#   --build-arg CADDY_BUILDER_SRC=caddy-inline --build-arg CROWDSEC_BUILDER_SRC=crowdsec-inline
# (e.g. `make build-offline`) to compile from source instead.
ARG CADDY_BUILDER_SRC=toolchain-prebuilt
ARG CROWDSEC_BUILDER_SRC=toolchain-prebuilt

# ---- Pinned Toolchain Versions ----
# renovate: datasource=docker depName=golang versioning=docker
ARG GOLANG_IMAGE=golang:1.27.5-alpine3.25@sha256:8a75a689dd0c842764e6df05ff6d8a06fd2c2824f3668352f747bef28e6b39fa

# renovate: datasource=docker depName=alpine versioning=docker
ARG ALPINE_IMAGE=alpine:3.25.1@sha256:deacde40308b959536d03736c06b3d40e090189155a25fe244ec5c606cf9dc2e

# ---- Shared zlib Pin ----
# zlib is pinned to an exact version so no image silently keeps an older vulnerable build
# from the Alpine base layer (`apk upgrade` alone left Aikido flagging it). Consumed by BOTH
# the final runtime stage and the toolchain-runtime stage (scanned separately as
# ghcr.io/styxworks/charon-toolchain) so the two never drift.
# ZLIB_VERSION feeds scripts/toolchain-key.sh, so a bump rebuilds the prebuilt toolchain image.
# renovate: datasource=apk depName=zlib versioning=loose
ARG ZLIB_VERSION=1.4-r0

# ---- Shared musl Floor (Alpine 3.25 runtime branch only) ----
# musl (libc), musl-dev (headers) and musl-utils all come from the same Alpine `musl` aport.
# This floor applies ONLY to the stages that run on the Alpine 3.25 branch (ALPINE_IMAGE):
# the toolchain-runtime image and the final runtime image. It is a minimum-version floor (`>=`):
# those stages always pull the newest package Alpine publishes and can never install an older one.
#
# It must NOT be applied in the GOLANG_IMAGE builder stages (gosu-builder, backend-builder,
# crowdsec-inline). The golang base is Alpine 3.24, whose repo never publishes a musl above
# 1.2.6-r3, so `xx-apk add "musl-dev>=${MUSL_VERSION}"` is unsatisfiable there and the build
# fails. Builder stages install unversioned `musl-dev musl` and take the newest their branch
# publishes. They are not shipped: the backend and CrowdSec are dynamically linked and run on
# the runtime image's musl. Enforced by scripts/tests/dockerfile-musl-builder-floor.bats.
#
# Renovate (repology, Alpine v3.25 repo) raises the floor once a patched release reaches the
# branch. The `alpine_3_25` repo in depName must follow the ALPINE_IMAGE branch.
# MUSL_VERSION feeds scripts/toolchain-key.sh, so a bump rebuilds the prebuilt toolchain image.
# renovate: datasource=repology depName=alpine_3_25/musl versioning=loose
ARG MUSL_VERSION=1.2.6-r7

# ---- Shared BusyBox Floor ----
# busybox (and its busybox-binsh / busybox-extras / ssl_client siblings) ship in the Alpine base
# layer, which can lag behind the repo's fixed build (CVE-2026-140044 fixed in 1.37.0-r32). Like
# musl, a minimum-version floor: the build always pulls the newest package Alpine publishes.
# Consumed by the toolchain-runtime stage and the final runtime stage.
# BUSYBOX_VERSION feeds scripts/toolchain-key.sh, so a bump rebuilds the prebuilt toolchain image.
# renovate: datasource=repology depName=alpine_3_25/busybox versioning=loose
ARG BUSYBOX_VERSION=1.38.0

# ---- Shared CrowdSec Version ----
# renovate: datasource=github-releases depName=crowdsecurity/crowdsec
ARG CROWDSEC_VERSION=1.8.3

# ---- Shared Go Security Patches ----
# renovate: datasource=github-tags depName=expr-lang/expr extractVersion=^v(?<version>.+)$
ARG EXPR_LANG_VERSION=1.17.8
# renovate: datasource=go depName=golang.org/x/net
ARG XNET_VERSION=0.65.0
# Shared golang.org/x/crypto pin — consumed by BOTH the caddy-builder and the
# crowdsec-builder stages so the two never drift. v0.56.0 also carries the
# golang.org/x/crypto/ssh channel-flood deadlock DoS fixes (GO-2026-6354, GO-2026-6355).
# renovate: datasource=go depName=golang.org/x/crypto
ARG XCRYPTO_VERSION=0.62.0
# Shared golang.org/x/mod pin (GOSUMDB tile-verification bypass, CVE-2026-56864 / CVE-2026-56865;
# fixed in v0.40.0). Must be >= the x/mod that the pinned x/net and x/crypto require (v0.41.0):
# `go get golang.org/x/mod@<older>` is a downgrade and its cascade drags x/net, x/crypto and
# x/text back down with it, silently undoing the pins above.
# renovate: datasource=go depName=golang.org/x/mod
ARG XMOD_VERSION=0.44.0
# renovate: datasource=go depName=github.com/klauspost/compress
ARG KLAUSPOST_COMPRESS_VERSION=1.21.0
# Shared buger/jsonparser pin — consumed by BOTH the caddy-builder and the
# crowdsec-builder stages so the two never drift (GHSA-6g7g-w4f8-9c9x).
# renovate: datasource=go depName=github.com/buger/jsonparser
ARG JSONPARSER_VERSION=1.7.0
# renovate: datasource=go depName=google.golang.org/grpc
ARG GRPC_VERSION=1.83.2
# renovate: datasource=npm depName=npm
ARG NPM_VERSION=12.2.3

# Allow pinning Caddy version - Renovate will update this
# Build the most recent Caddy 2.x release (keeps major pinned under v3).
# Setting this to '2' tells xcaddy to resolve the latest v2.x tag so we
# avoid accidentally pulling a v3 major release. Renovate can still update
# this ARG to a specific v2.x tag when desired.
## Try to build the requested Caddy v2.x tag (Renovate can update this ARG).
## If the requested tag isn't available, fall back to a known-good v2.11.6 build.
# renovate: datasource=go depName=github.com/caddyserver/caddy/v2
ARG CADDY_VERSION=2.11.9
ARG CADDY_PATCH_SCENARIO=B
# renovate: datasource=go depName=github.com/greenpau/caddy-security
ARG CADDY_SECURITY_VERSION=1.8.1
# renovate: datasource=go depName=github.com/corazawaf/coraza-caddy/v2
ARG CORAZA_CADDY_VERSION=2.7.1
# coraza WAF override: coraza-caddy v2.6.1 requires coraza v3.7.0, which carries a CVE
# fixed in v3.8.1. Pinned in the Stage 2 patch block; drop once coraza-caddy requires >=3.8.1.
# renovate: datasource=go depName=github.com/corazawaf/coraza/v3
ARG CORAZA_VERSION=3.8.1
# xcaddy plugins that previously resolved "latest" at build time (B4). Pinned so
# a toolchain-key.sh input moves when the plugin does. All values are bare
# (no leading `v`); the `--with` lines add the `v`. Renovate tracks each via
# the datasource=go marker.
# renovate: datasource=go depName=github.com/zhangjiayin/caddy-geoip2
ARG CADDY_GEOIP2_VERSION=1.4.0
# renovate: datasource=go depName=github.com/mholt/caddy-ratelimit
ARG CADDY_RATELIMIT_VERSION=0.1.0
# ---- DNS-01 Challenge Provider Modules (github.com/caddy-dns/*) ----
# Curated set of 27 DNS provider modules compiled into xcaddy so
# backend/pkg/dnsprovider/builtin/*.go's BuildCaddyConfig() output (module ID
# "dns.providers.<name>") actually resolves at Caddy admin-API /load time.
# Fixes GitHub #1361. 10 have full Charon backend/UI support (existing
# built-in providers); 17 are Caddy-module-only, tracked for backend/UI in
# GitHub #1374. Notes below cover an upstream import-path gotcha (hetzner /v2 path) and five
# modules pinned to pseudo-versions (no upstream tags). Three modules from
# the original 30-module curated set — civo, exoscale, transip — are
# excluded here: verified via the Docker build validation gate to be
# currently un-buildable alongside this set (see the "blocked upstream" note
# further down) because MVS forces the
# shared github.com/libdns/libdns module to v1.1.1 project-wide and none of
# the three has an upstream release compatible with that floor.
# renovate: datasource=go depName=github.com/caddy-dns/cloudflare
ARG CADDY_DNS_CLOUDFLARE_VERSION=0.2.4
# renovate: datasource=go depName=github.com/caddy-dns/route53
ARG CADDY_DNS_ROUTE53_VERSION=1.6.3
# renovate: datasource=go depName=github.com/caddy-dns/digitalocean
ARG CADDY_DNS_DIGITALOCEAN_VERSION=0.0.0-20250606074528-04bde2867106
# renovate: datasource=go depName=github.com/caddy-dns/googleclouddns
ARG CADDY_DNS_GOOGLECLOUDDNS_VERSION=1.1.0
# renovate: datasource=go depName=github.com/caddy-dns/azure
ARG CADDY_DNS_AZURE_VERSION=0.7.0
# renovate: datasource=go depName=github.com/caddy-dns/namecheap
ARG CADDY_DNS_NAMECHEAP_VERSION=1.0.0
# renovate: datasource=go depName=github.com/caddy-dns/godaddy
ARG CADDY_DNS_GODADDY_VERSION=1.2.0
# renovate: datasource=go depName=github.com/caddy-dns/hetzner/v2
ARG CADDY_DNS_HETZNER_VERSION=2.0.1
# renovate: datasource=go depName=github.com/caddy-dns/vultr
ARG CADDY_DNS_VULTR_VERSION=0.0.0-20250723121531-55bf3e9768be
# renovate: datasource=go depName=github.com/caddy-dns/dnsimple
ARG CADDY_DNS_DNSIMPLE_VERSION=0.0.0-20260303131243-0433343c5610
# renovate: datasource=go depName=github.com/caddy-dns/ovh
ARG CADDY_DNS_OVH_VERSION=1.1.1
# renovate: datasource=go depName=github.com/caddy-dns/gandi
ARG CADDY_DNS_GANDI_VERSION=1.2.1
# renovate: datasource=go depName=github.com/caddy-dns/linode
ARG CADDY_DNS_LINODE_VERSION=0.8.0
# renovate: datasource=go depName=github.com/caddy-dns/porkbun
ARG CADDY_DNS_PORKBUN_VERSION=0.3.1
# renovate: datasource=go depName=github.com/caddy-dns/netlify
ARG CADDY_DNS_NETLIFY_VERSION=1.2.0
# renovate: datasource=go depName=github.com/caddy-dns/desec
ARG CADDY_DNS_DESEC_VERSION=1.1.1
# renovate: datasource=go depName=github.com/caddy-dns/scaleway
ARG CADDY_DNS_SCALEWAY_VERSION=0.2.2
# renovate: datasource=go depName=github.com/caddy-dns/duckdns
ARG CADDY_DNS_DUCKDNS_VERSION=0.5.0
# renovate: datasource=go depName=github.com/caddy-dns/dnsmadeeasy
ARG CADDY_DNS_DNSMADEEASY_VERSION=1.2.0
# renovate: datasource=go depName=github.com/caddy-dns/namedotcom
ARG CADDY_DNS_NAMEDOTCOM_VERSION=0.1.2
# renovate: datasource=go depName=github.com/caddy-dns/namesilo
ARG CADDY_DNS_NAMESILO_VERSION=0.0.0-20260219111433-e646346d8db8
# renovate: datasource=go depName=github.com/caddy-dns/rfc2136
ARG CADDY_DNS_RFC2136_VERSION=1.0.0
# renovate: datasource=go depName=github.com/caddy-dns/powerdns
ARG CADDY_DNS_POWERDNS_VERSION=1.0.2
# renovate: datasource=go depName=github.com/caddy-dns/inwx
ARG CADDY_DNS_INWX_VERSION=0.4.1
# renovate: datasource=go depName=github.com/caddy-dns/loopia
ARG CADDY_DNS_LOOPIA_VERSION=1.0.1
# renovate: datasource=go depName=github.com/caddy-dns/bunny
ARG CADDY_DNS_BUNNY_VERSION=1.2.0
# renovate: datasource=go depName=github.com/caddy-dns/vercel
ARG CADDY_DNS_VERCEL_VERSION=0.0.2
# NOTE: transip, exoscale, and civo were dropped from this module set (build
# gate discovery, GitHub #1361) — the "blocked upstream" category explains why. All three are currently un-buildable
# alongside the rest of this set: MVS resolves the shared
# github.com/libdns/libdns module to v1.1.1 project-wide (the floor required
# by caddy-dns/route53, linode, netlify, desec, scaleway, dnsmadeeasy,
# powerdns, inwx, loopia), and none of the three has an upstream release
# that is both libdns-v1.1.1-compatible and resolvable under its current Go
# import path. Do not re-add them without re-verifying upstream first.
# ---- Forced transitive libdns/<provider> bumps (build-gate discovery) ----
# Same libdns v1.1.1-project-wide-floor issue as above. caddy-dns/namedotcom
# @v0.1.2 and caddy-dns/vercel@v0.0.2 each pin an old, incompatible
# libdns/<provider> release in their own go.mod, and neither caddy-dns
# wrapper repo has a newer tag that bumps it (verified against each repo's
# tags API). Their underlying libdns/<provider> libraries DO have newer,
# libdns-v1.1.1-compatible releases upstream, so force xcaddy to pull those
# instead via extra --with entries (xcaddy runs `go get` for every --with
# module, whether or not it's a real Caddy plugin) placed immediately after
# the corresponding caddy-dns/* --with line in the build command below.
# renovate: datasource=go depName=github.com/libdns/namedotcom
ARG LIBDNS_NAMEDOTCOM_VERSION=0.9.0
# renovate: datasource=go depName=github.com/libdns/vercel
ARG LIBDNS_VERCEL_VERSION=0.1.0
# Forced transitive pin: caddy-dns/dnsimple -> libdns/dnsimple -> dnsimple-go/v10
# resolves to v10.0.0 by default (flagged by supply-chain scanners). Applied via
# `go get` in the Stage 2 patch block — NOT an xcaddy `--with`, since xcaddy adds a
# blank import of the module root and dnsimple-go/v10 has no root package.
ARG CADDY_DNS_DNSIMPLE_GO_VERSION=10.0.0
## When an official caddy image tag isn't available on the host, use a
## plain Alpine base image and overwrite its caddy binary with our
## xcaddy-built binary in the later COPY step. This avoids relying on
## upstream caddy image tags while still shipping a pinned caddy binary.
## Alpine 3.23 base to reduce glibc CVE exposure and image size.

# Patch known CVEs in Alpine's SQLite and SQLite-libs packages when fix is published upstream. 
# CVE-2026-119591, CVE-2026-119372, CVE-2026-119378, CVE-2026-119375, CVE-2026-119371, CVE-2026-119376, CVE-2026-119377
# Renovate tracking requires a matching rule for apk
# renovate: datasource=apk depName=sqlite
ARG SQLITE_VERSION=3.54.1-r1

# ---- Cross-Compilation Helpers ----
# renovate: datasource=docker depName=tonistiigi/xx
FROM --platform=$BUILDPLATFORM tonistiigi/xx:1.10.0@sha256:40fe21f44bb8cddf1eb1226db190d0a984118f62ee02a91b77d99448d28264a6 AS xx

# ---- Gosu Builder ----
# Build gosu from source to avoid CVEs from Debian's pre-compiled version (Go 1.19.8)
# This fixes 22 HIGH/CRITICAL CVEs in stdlib embedded in Debian's gosu package
# CVEs fixed: CVE-2023-24531, CVE-2023-24540, CVE-2023-29402, CVE-2023-29404,
#             CVE-2023-29405, CVE-2024-24790, CVE-2025-22871, and 15 more
FROM --platform=$BUILDPLATFORM ${GOLANG_IMAGE} AS gosu-builder
COPY --from=xx / /

WORKDIR /tmp/gosu

ARG TARGETPLATFORM
ARG TARGETOS
ARG TARGETARCH
# renovate: datasource=github-releases depName=tianon/gosu
ARG GOSU_VERSION=1.17

# hadolint ignore=DL3018
RUN apk add --no-cache git clang lld
# hadolint ignore=DL3059
# hadolint ignore=DL3018
# Install both musl-dev (headers) and musl (runtime library) for cross-compilation linker.
# Unversioned on purpose: this builder runs on the Alpine 3.24 golang base, so the
# Alpine 3.25 MUSL_VERSION floor cannot be satisfied here (see "Shared musl Floor").
RUN xx-apk add --no-cache gcc musl-dev musl

# Clone and build gosu from source with modern Go
# Retry: survive transient network failures during clone.
RUN for _attempt in 1 2 3; do \
        git clone --depth 1 --branch "${GOSU_VERSION}" https://github.com/tianon/gosu.git . && break; \
        [ "${_attempt}" -lt 3 ] || exit 1; \
        echo "git clone gosu attempt ${_attempt}/3 failed; retrying in $((_attempt * 15))s..." >&2; \
        rm -rf ./.git ./*; \
        sleep $((_attempt * 15)); \
    done

# Pin golang.org/x/sys to a patched version for scanner hygiene (GO-2026-5024 / CVE-2026-39824).
# Upstream tianon/gosu@1.17's own go.sum resolves golang.org/x/sys to v0.13.0, which Grype/GitHub
# code scanning flags. The vulnerable code (NewNTUnicodeString overflow) lives only in
# golang.org/x/sys/windows; gosu is Unix-only and this stage only cross-compiles Linux targets
# (CGO_ENABLED=0 xx-go build below), so the flagged code path is never compiled into this binary.
# Fixed regardless, since it's cheap and keeps the scanner quiet. Pinned to v0.46.0 (above the
# advisory's v0.44.0 fix floor) to match the same x/sys version already used by the Delve debug
# stage below (Dockerfile:199) for this identical advisory. Do NOT bump GOSU_VERSION instead:
# upstream tag 1.19's go.mod actually requires an OLDER golang.org/x/sys v0.1.0.
#
# Also pin github.com/moby/sys/user to v0.4.1 (CVE-2026-61801: unbounded parsing of user and
# group database files). gosu is the only shipped binary that links this module; upstream
# tag 1.17 resolves it to v0.1.0.
RUN for _attempt in 1 2 3; do \
        go get golang.org/x/sys@v0.46.0 github.com/moby/sys/user@v0.4.1 && go mod tidy && go mod verify && break; \
        [ "${_attempt}" -lt 3 ] || exit 1; \
        echo "golang.org/x/sys pin attempt ${_attempt}/3 failed; retrying in $((_attempt * 15))s..." >&2; \
        sleep $((_attempt * 15)); \
    done

# Build gosu for target architecture with patched Go stdlib
# hadolint ignore=DL3059
RUN --mount=type=cache,target=/root/.cache/go-build \
    --mount=type=cache,target=/go/pkg/mod \
    CGO_ENABLED=0 xx-go build -v -ldflags '-s -w' -o /gosu-out/gosu . && \
    xx-verify /gosu-out/gosu

# ---- Frontend Builder ----
# Build the frontend using the BUILDPLATFORM to avoid arm64 musl Rollup native issues
# renovate: datasource=docker depName=node
FROM --platform=$BUILDPLATFORM node:26.15.1-alpine3.25@sha256:5f34ae846dc28d3666d2929d94301a3cf79ca946c36f467525ee869dfb171e33 AS frontend-builder
RUN npm install -g npm@${NPM_VERSION} && npm cache clean --force
WORKDIR /app/frontend

# Copy frontend package files
COPY frontend/package*.json ./

# Build-time project version (propagated from top-level build-arg)
ARG VERSION=dev

# Vite 8: Rolldown native bindings auto-resolved per platform via optionalDependencies
ARG NPM_VERSION
# hadolint ignore=DL3017
RUN apk upgrade --no-cache && \
    npm install -g npm@${NPM_VERSION} --no-fund --no-audit \
        --fetch-retries=5 --fetch-retry-mintimeout=10000 && \
    npm cache clean --force

# Patch CVE-2026-33671: picomatch ReDoS (fixed in 4.0.4) — bundled in Node.js 24.15.0 npm toolchain.
# Remove when a patched Node.js 24 image is available.
# hadolint ignore=DL3059
RUN npm install -g picomatch@4.0.4 --no-fund --no-audit \
        --fetch-retries=5 --fetch-retry-mintimeout=10000

# Patch CVE-2026-12151: undici DoS via unbounded memory (fixed in 6.27.0) — bundled in Node.js 24.17.0 npm.
# Remove when a patched Node.js 24 image ships undici >=6.27.0.
# hadolint ignore=DL3059
RUN npm install -g undici@6.27.0 --no-fund --no-audit \
        --fetch-retries=5 --fetch-retry-mintimeout=10000

RUN npm ci --ignore-scripts --fetch-retries=5 --fetch-retry-mintimeout=10000

# Copy frontend source and build.
# Sync package.json to the release version for semver builds; skip for
# non-semver values like "dev", which npm version rejects. Build metadata such as
# X.Y.Z+pr.N is not part of npm's version, so npm gets only X.Y.Z (any leading "v"
# is stripped too).
COPY frontend/ ./
RUN --mount=type=cache,target=/app/frontend/node_modules/.cache \
    if echo "${VERSION}" | grep -Eq '^v?[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.-]+)?(\+|$)'; then \
        PKG_VERSION="${VERSION%%+*}" && \
        npm version "${PKG_VERSION#v}" --no-git-tag-version --allow-same-version; \
    fi && \
    npm run build

# ---- Backend Builder ----
FROM --platform=$BUILDPLATFORM ${GOLANG_IMAGE} AS backend-builder
# Copy xx helpers for cross-compilation
COPY --from=xx / /

WORKDIR /app/backend

SHELL ["/bin/ash", "-o", "pipefail", "-c"]

# Install build dependencies
# xx-apk installs packages for the TARGET architecture
ARG TARGETPLATFORM
ARG TARGETARCH
ARG SQLITE_VERSION
# hadolint ignore=DL3018
RUN apk add --no-cache git clang lld
# hadolint ignore=DL3059
# hadolint ignore=DL3018
# Install musl (headers + runtime) and gcc for cross-compilation linker
# The musl runtime library and gcc crt/libgcc are required by the linker.
# Unversioned on purpose: this builder runs on the Alpine 3.24 golang base, so the
# Alpine 3.25 MUSL_VERSION floor cannot be satisfied here (see "Shared musl Floor").
RUN xx-apk add --no-cache gcc musl-dev musl sqlite-dev

# Ensure the ARM64 musl loader exists for qemu-aarch64 cross-linking
# Without this, the linker fails with: qemu-aarch64: Could not open '/lib/ld-musl-aarch64.so.1'
RUN set -eux; \
    if [ "$TARGETARCH" = "arm64" ]; then \
        LOADER="/lib/ld-musl-aarch64.so.1"; \
        LOADER_PATH="$LOADER"; \
        if [ ! -e "$LOADER" ]; then \
            FOUND="$(find / -path '*/ld-musl-aarch64.so.1' -type f 2>/dev/null | head -n 1)"; \
            if [ -n "$FOUND" ]; then \
                mkdir -p /lib; \
                ln -sf "$FOUND" "$LOADER"; \
                LOADER_PATH="$FOUND"; \
            fi; \
        fi; \
        echo "Using musl loader at: $LOADER_PATH"; \
        test -e "$LOADER"; \
    fi

# Install Delve (cross-compile for target) — debug builds only.
# Security: dlv is only installed when BUILD_DEBUG=1.  Production images (BUILD_DEBUG=0,
# the default) receive a harmless stub so the unconditional COPY below still succeeds,
# but no Delve binary with an unpatched golang.org/x/sys/windows (NewNTUnicodeString
# string-length overflow, CVE-2026-39824 / GO-2026-5024, fixed in v0.44.0+) is shipped.
# When dlv IS needed, we build it inside a temporary module that pins
# golang.org/x/sys to the patched version used by the rest of the project.
# renovate: datasource=go depName=github.com/go-delve/delve
ARG DLV_VERSION=1.28.0
# hadolint ignore=DL3059,DL4006
RUN if [ "$BUILD_DEBUG" = "1" ]; then \
        echo "DEBUG build: installing Delve v${DLV_VERSION} with patched golang.org/x/sys..."; \
        mkdir -p /tmp/dlv-install && cd /tmp/dlv-install && \
        go mod init dlv_install && \
        go get golang.org/x/sys@v0.46.0 && \
        CGO_ENABLED=0 GOFLAGS="-mod=mod" xx-go install github.com/go-delve/delve/cmd/dlv@v${DLV_VERSION} && \
        DLV_PATH=$(find /go/bin -name dlv -type f | head -n 1) && \
        if [ -n "$DLV_PATH" ] && [ "$DLV_PATH" != "/go/bin/dlv" ]; then \
            mv "$DLV_PATH" /go/bin/dlv; \
        fi && \
        xx-verify /go/bin/dlv && \
        cd / && rm -rf /tmp/dlv-install; \
    else \
        echo "Production build: skipping Delve install (GO-2026-5024 mitigation)"; \
        printf '#!/bin/sh\necho "Delve not available in production builds. Rebuild with BUILD_DEBUG=1." >&2\nexit 1\n' \
            > /go/bin/dlv && chmod +x /go/bin/dlv; \
    fi

# Copy Go module files
COPY backend/go.mod backend/go.sum ./
# Retry: survive transient module proxy failures (e.g. stream INTERNAL_ERROR).
RUN --mount=type=cache,target=/go/pkg/mod \
    for _attempt in 1 2 3; do \
        go mod download && break; \
        [ "${_attempt}" -lt 3 ] || exit 1; \
        echo "go mod download attempt ${_attempt}/3 failed; retrying in $((_attempt * 15))s..." >&2; \
        sleep $((_attempt * 15)); \
    done

# Copy backend source
COPY backend/ ./

# Build arguments passed from main build context
ARG VERSION=dev
ARG VCS_REF=unknown
ARG BUILD_DATE=unknown
ARG BUILD_DEBUG=0

# Build the Go binary with version information injected via ldflags
# xx-go handles CGO and cross-compilation flags automatically
# Note: Go 1.26 defaults to gold linker for ARM64, but clang doesn't support -fuse-ld=gold
# Use lld for ARM64 cross-linking; keep bfd for amd64 to preserve prior behavior
# PIE is required for arm64 cross-linking with lld to avoid relocation conflicts under
# QEMU emulation and improves security posture.
# When BUILD_DEBUG=1, we preserve debug symbols (no -s -w) and disable optimizations
# for Delve debugging. Otherwise, strip symbols for smaller production binaries.
RUN --mount=type=cache,target=/root/.cache/go-build \
    --mount=type=cache,target=/go/pkg/mod \
    EXT_LD_FLAGS="-fuse-ld=bfd"; \
    BUILD_MODE=""; \
    if [ "$TARGETARCH" = "arm64" ]; then \
        EXT_LD_FLAGS="-fuse-ld=lld"; \
        BUILD_MODE="-buildmode=pie"; \
    fi; \
    if [ "$BUILD_DEBUG" = "1" ]; then \
        echo "Building with debug symbols for Delve..."; \
        CGO_ENABLED=1 CC=xx-clang CXX=xx-clang++ xx-go build ${BUILD_MODE} \
            -gcflags="all=-N -l" \
            -ldflags "-extldflags=${EXT_LD_FLAGS} \
                      -X github.com/styxworks/charon/backend/internal/version.Version=${VERSION} \
                      -X github.com/styxworks/charon/backend/internal/version.GitCommit=${VCS_REF} \
                      -X github.com/styxworks/charon/backend/internal/version.BuildTime=${BUILD_DATE}" \
            -o charon ./cmd/api; \
    else \
        echo "Building optimized production binary..."; \
        CGO_ENABLED=1 CC=xx-clang CXX=xx-clang++ xx-go build ${BUILD_MODE} \
            -ldflags "-s -w -extldflags=${EXT_LD_FLAGS} \
                      -X github.com/styxworks/charon/backend/internal/version.Version=${VERSION} \
                      -X github.com/styxworks/charon/backend/internal/version.GitCommit=${VCS_REF} \
                      -X github.com/styxworks/charon/backend/internal/version.BuildTime=${BUILD_DATE}" \
            -o charon ./cmd/api; \
    fi

# ---- Caddy Builder (inline / from-source) ----
# Build Caddy from source to ensure we use the latest Go version and dependencies
# This fixes vulnerabilities found in the pre-built Caddy images (e.g. CVE-2025-59530, stdlib issues)
#
# This stage is the single source of truth for the Caddy build recipe. On the
# default app-build path its output is NOT recompiled — it is COPY --from'd out
# of the digest-pinned toolchain image (see the toolchain-prebuilt / caddy-builder
# selector stages further down). It is compiled here only by
# .github/workflows/toolchain-image.yml (--target toolchain-runtime) and on the
# fork / bootstrap / offline fallback path.
#
# N4: GOLANG_IMAGE (top of file) is the single digest-pinned golang reference for every
# Go builder stage; a silent upstream base rebuild is caught by toolchain-key.sh.
# Renovate refreshes the digest in one place.
FROM --platform=$BUILDPLATFORM ${GOLANG_IMAGE} AS caddy-inline
ARG TARGETOS
ARG TARGETARCH
ARG CADDY_VERSION
ARG CADDY_PATCH_SCENARIO
ARG CADDY_SECURITY_VERSION
ARG CORAZA_CADDY_VERSION
ARG CORAZA_VERSION
ARG CADDY_GEOIP2_VERSION
ARG CADDY_RATELIMIT_VERSION
ARG CADDY_DNS_CLOUDFLARE_VERSION
ARG CADDY_DNS_ROUTE53_VERSION
ARG CADDY_DNS_DIGITALOCEAN_VERSION
ARG CADDY_DNS_GOOGLECLOUDDNS_VERSION
ARG CADDY_DNS_AZURE_VERSION
ARG CADDY_DNS_NAMECHEAP_VERSION
ARG CADDY_DNS_GODADDY_VERSION
ARG CADDY_DNS_HETZNER_VERSION
ARG CADDY_DNS_VULTR_VERSION
ARG CADDY_DNS_DNSIMPLE_VERSION
ARG CADDY_DNS_OVH_VERSION
ARG CADDY_DNS_GANDI_VERSION
ARG CADDY_DNS_LINODE_VERSION
ARG CADDY_DNS_PORKBUN_VERSION
ARG CADDY_DNS_NETLIFY_VERSION
ARG CADDY_DNS_DESEC_VERSION
ARG CADDY_DNS_SCALEWAY_VERSION
ARG CADDY_DNS_DUCKDNS_VERSION
ARG CADDY_DNS_DNSMADEEASY_VERSION
ARG CADDY_DNS_NAMEDOTCOM_VERSION
ARG CADDY_DNS_NAMESILO_VERSION
ARG CADDY_DNS_RFC2136_VERSION
ARG CADDY_DNS_POWERDNS_VERSION
ARG CADDY_DNS_INWX_VERSION
ARG CADDY_DNS_LOOPIA_VERSION
ARG CADDY_DNS_BUNNY_VERSION
ARG CADDY_DNS_VERCEL_VERSION
ARG LIBDNS_NAMEDOTCOM_VERSION
ARG LIBDNS_VERCEL_VERSION
ARG CADDY_DNS_DNSIMPLE_GO_VERSION
# renovate: datasource=go depName=github.com/caddyserver/xcaddy
ARG XCADDY_VERSION=0.4.7
ARG EXPR_LANG_VERSION
ARG XNET_VERSION
ARG XCRYPTO_VERSION
ARG XMOD_VERSION
ARG KLAUSPOST_COMPRESS_VERSION
ARG JSONPARSER_VERSION
ARG GRPC_VERSION
ARG CROWDSEC_VERSION

# hadolint ignore=DL3018
RUN apk add --no-cache bash git
# hadolint ignore=DL3062
# Retry: survive transient module proxy / sum.golang.org network failures.
RUN --mount=type=cache,target=/go/pkg/mod \
    for _attempt in 1 2 3; do \
        go install github.com/caddyserver/xcaddy/cmd/xcaddy@v${XCADDY_VERSION} && break; \
        [ "${_attempt}" -lt 3 ] || exit 1; \
        echo "go install xcaddy attempt ${_attempt}/3 failed; retrying in $((_attempt * 15))s..." >&2; \
        sleep $((_attempt * 15)); \
    done

# Build Caddy for the target architecture with security plugins.
# Two-stage approach: xcaddy generates go.mod, we patch it, then build from scratch.
# This ensures the final binary is compiled with fully patched dependencies.
# NOTE: Keep patching deterministic and explicit. Avoid silent fallbacks.
# hadolint ignore=SC2016
RUN --mount=type=cache,target=/root/.cache/go-build \
    --mount=type=cache,target=/go/pkg/mod \
    bash -c 'set -e; \
        # Retry helper: survive transient network failures (module proxy or
        # sum.golang.org timeouts) without weakening checksum verification.
        # 3 attempts with incremental backoff (15s, 30s).
        _retry() { \
            local _attempt; \
            for _attempt in 1 2 3; do \
                "$@" && return 0; \
                if [ "${_attempt}" -lt 3 ]; then \
                    echo "Attempt ${_attempt}/3 failed: $*; retrying in $((_attempt * 15))s..." >&2; \
                    sleep $((_attempt * 15)); \
                fi; \
            done; \
            echo "ERROR: command failed after 3 attempts: $*" >&2; \
            return 1; \
        }; \
        # Defensively undo a stale IPEquals forward-patch that a PRE-2026-09
        # Dockerfile revision may have left in the shared module cache (the live
        # patch now lives on a /tmp copy, see the bouncer block below). Guarded on
        # the bad form actually being present so steady-state builds never write
        # the shared cache here — BuildKit runs the two arches concurrently over a
        # shared `--mount=type=cache,target=/go/pkg/mod`, and an unconditional
        # `sed -i` would race xcaddy Stage 1 on the other arch.
        _GOMC="$(go env GOMODCACHE)"; \
        for _PF in \
            "${_GOMC}/github.com/hslatman/caddy-crowdsec-bouncer@v0.12.1/internal/bouncer/live.go" \
            "${_GOMC}/github.com/crowdsecurity/go-cs-bouncer@v0.0.14/live_bouncer.go"; do \
            if [ -f "${_PF}" ] && grep -q "IPEquals: value," "${_PF}"; then \
                chmod +w "${_PF}"; \
                sed -i "s/IPEquals: value,/IPEquals: \&value,/g" "${_PF}"; \
            fi; \
        done; \
        echo "Using Caddy target version: v${CADDY_VERSION}"; \
        echo "Using Caddy patch scenario: ${CADDY_PATCH_SCENARIO}"; \
        export XCADDY_SKIP_CLEANUP=1; \
        echo "Stage 1: Generate go.mod with xcaddy..."; \
        # Run xcaddy to generate the build directory and go.mod
        _retry env GOOS=$TARGETOS GOARCH=$TARGETARCH xcaddy build v${CADDY_VERSION} \
            --with github.com/caddyserver/caddy/v2@v${CADDY_VERSION} \
            --with github.com/greenpau/caddy-security@v${CADDY_SECURITY_VERSION} \
            --with github.com/corazawaf/coraza-caddy/v2@v${CORAZA_CADDY_VERSION} \
            --with github.com/hslatman/caddy-crowdsec-bouncer@v0.12.1 \
            --with github.com/zhangjiayin/caddy-geoip2@v${CADDY_GEOIP2_VERSION} \
            --with github.com/mholt/caddy-ratelimit@v${CADDY_RATELIMIT_VERSION} \
            --with github.com/caddy-dns/cloudflare@v${CADDY_DNS_CLOUDFLARE_VERSION} \
            --with github.com/caddy-dns/route53@v${CADDY_DNS_ROUTE53_VERSION} \
            --with github.com/caddy-dns/digitalocean@v${CADDY_DNS_DIGITALOCEAN_VERSION} \
            --with github.com/caddy-dns/googleclouddns@v${CADDY_DNS_GOOGLECLOUDDNS_VERSION} \
            --with github.com/caddy-dns/azure@v${CADDY_DNS_AZURE_VERSION} \
            --with github.com/caddy-dns/namecheap@v${CADDY_DNS_NAMECHEAP_VERSION} \
            --with github.com/caddy-dns/godaddy@v${CADDY_DNS_GODADDY_VERSION} \
            --with github.com/caddy-dns/hetzner/v2@v${CADDY_DNS_HETZNER_VERSION} \
            --with github.com/caddy-dns/vultr@v${CADDY_DNS_VULTR_VERSION} \
            --with github.com/caddy-dns/dnsimple@v${CADDY_DNS_DNSIMPLE_VERSION} \
            --with github.com/caddy-dns/ovh@v${CADDY_DNS_OVH_VERSION} \
            --with github.com/caddy-dns/gandi@v${CADDY_DNS_GANDI_VERSION} \
            --with github.com/caddy-dns/linode@v${CADDY_DNS_LINODE_VERSION} \
            --with github.com/caddy-dns/porkbun@v${CADDY_DNS_PORKBUN_VERSION} \
            --with github.com/caddy-dns/netlify@v${CADDY_DNS_NETLIFY_VERSION} \
            --with github.com/caddy-dns/desec@v${CADDY_DNS_DESEC_VERSION} \
            --with github.com/caddy-dns/scaleway@v${CADDY_DNS_SCALEWAY_VERSION} \
            --with github.com/caddy-dns/duckdns@v${CADDY_DNS_DUCKDNS_VERSION} \
            --with github.com/caddy-dns/dnsmadeeasy@v${CADDY_DNS_DNSMADEEASY_VERSION} \
            --with github.com/caddy-dns/namedotcom@v${CADDY_DNS_NAMEDOTCOM_VERSION} \
            --with github.com/libdns/namedotcom@v${LIBDNS_NAMEDOTCOM_VERSION} \
            --with github.com/caddy-dns/namesilo@v${CADDY_DNS_NAMESILO_VERSION} \
            --with github.com/caddy-dns/rfc2136@v${CADDY_DNS_RFC2136_VERSION} \
            --with github.com/caddy-dns/powerdns@v${CADDY_DNS_POWERDNS_VERSION} \
            --with github.com/caddy-dns/inwx@v${CADDY_DNS_INWX_VERSION} \
            --with github.com/caddy-dns/loopia@v${CADDY_DNS_LOOPIA_VERSION} \
            --with github.com/caddy-dns/bunny@v${CADDY_DNS_BUNNY_VERSION} \
            --with github.com/caddy-dns/vercel@v${CADDY_DNS_VERCEL_VERSION} \
            --with github.com/libdns/vercel@v${LIBDNS_VERCEL_VERSION} \
            --output /tmp/caddy-initial; \
        # Find the build directory created by xcaddy
        BUILDDIR=$(ls -td /tmp/buildenv_* 2>/dev/null | head -1); \
        if [ ! -d "$BUILDDIR" ] || [ ! -f "$BUILDDIR/go.mod" ]; then \
            echo "ERROR: Build directory not found or go.mod missing"; \
            exit 1; \
        fi; \
        echo "Found build directory: $BUILDDIR"; \
        cd "$BUILDDIR"; \
        echo "Stage 2: Apply security patches to go.mod..."; \
        # Patch ALL dependencies BEFORE building the final binary
        # These patches fix CVEs in transitive dependencies
        # Renovate tracks these via regex manager in renovate.json
        _retry go get github.com/expr-lang/expr@v${EXPR_LANG_VERSION}; \
        # renovate: datasource=go depName=github.com/hslatman/ipstore      
        _retry go get github.com/hslatman/ipstore@v0.5.0; \
        # renovate: datasource=go depName=github.com/go-chi/chi/v5
        _retry go get github.com/go-chi/chi/v5@v5.5.0; \
        # GO-2026-6909: add crewjam/saml to build to path vul once one is available.
        # renovate: datasource=go depName=github.com/crewjam/saml
        _retry go get github.com/crewjam/saml@v0.6.3; \
        _retry go get golang.org/x/crypto@v${XCRYPTO_VERSION}; \
        _retry go get golang.org/x/net@v${XNET_VERSION}; \
        _retry go get github.com/klauspost/compress@v${KLAUSPOST_COMPRESS_VERSION}; \
        # grpc-go HTTP/2 DATA-frame memory-exhaustion DoS (CVE-2026-84304), plus the
        # earlier GHSA-hrxh-6v49-42gf xDS RBAC / HTTP/2 fixes. Affects /usr/bin/caddy
        # (transitive dependency). Fixed at v1.83.1.
        _retry go get google.golang.org/grpc@v${GRPC_VERSION}; \
        # coraza WAF CVE (fixed in v3.8.1). Transitive via coraza-caddy, which requires
        # v3.7.0. Affects /usr/bin/caddy.
        _retry go get github.com/corazawaf/coraza/v3@v${CORAZA_VERSION}; \
        # CVE-2026-34986: go-jose JOSE/JWT validation bypass
        # renovate: datasource=go depName=github.com/go-jose/go-jose/v3
        _retry go get github.com/go-jose/go-jose/v3@v3.0.5; \
        # renovate: datasource=go depName=github.com/go-jose/go-jose/v4
        _retry go get github.com/go-jose/go-jose/v4@v4.1.9; \
        # renovate: datasource=go depName=go.opentelemetry.io/otel/sdk
        _retry go get go.opentelemetry.io/otel/sdk@v1.48.0; \
        # renovate: datasource=go depName=go.opentelemetry.io/otel/exporters/otlp/otlplog/otlploghttp
        _retry go get go.opentelemetry.io/otel/exporters/otlp/otlplog/otlploghttp@v0.24.0; \
        # renovate: datasource=go depName=go.opentelemetry.io/otel/exporters/otlp/otlplog/otlploggrpc
        _retry go get go.opentelemetry.io/otel/exporters/otlp/otlplog/otlploggrpc@v0.24.0; \
        # renovate: datasource=go depName=go.opentelemetry.io/otel/exporters/stdout/stdoutlog
        _retry go get go.opentelemetry.io/otel/exporters/stdout/stdoutlog@v1.48.0; \
        # renovate: datasource=go depName=go.opentelemetry.io/otel/exporters/otlp/otlpmetric/otlpmetrichttp
        _retry go get go.opentelemetry.io/otel/exporters/otlp/otlpmetric/otlpmetrichttp@v1.48.0; \
        # renovate: datasource=go depName=go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracehttp
        _retry go get go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracehttp@v1.48.0; \
        # CVE-2026-41889: SQL Injection via placeholder confusion with dollar quoted string literals
        # renovate: datasource=go depName=github.com/jackc/pgx/v5
        _retry go get github.com/jackc/pgx/v5@v5.13.0; \
        # GO-2026-7029
        # renovate: datasource=go depName=github.com/emersion/go-smtp
        _retry go get github.com/emersion/go-smtp@v0.26.0; \
        # renovate: datasource=go depName=github.com/russellhaering/goxmldsig
        _retry go get github.com/russellhaering/goxmldsig@v1.6.1; \
        # CVE-2026-32952: go-ntlmssp DoS via malicious NTLM challenge response
        # Affects /usr/bin/caddy (transitive dependency). Fix available at v0.1.1.
        # renovate: datasource=go depName=github.com/smallstep/certificates
        _retry go get github.com/smallstep/certificates@v0.31.0; \
        # renovate: datasource=go depName=github.com/Azure/go-ntlmssp
        _retry go get github.com/Azure/go-ntlmssp@v0.1.1; \
        _retry go get github.com/buger/jsonparser@v${JSONPARSER_VERSION}; \
        # CVE-2026-44982 (GHSA-rw47-hm26-6wr7): CrowdSec AppSec silently drops HTTP request
        # body for chunked/HTTP-2 requests, bypassing WAF body inspection rules.
        # caddy-crowdsec-bouncer@v0.12.1 was built against crowdsec v1.6.3 whose
        # DecisionsListOpts fields were *string; v1.7.8 changed them to plain string.
        # The source-level incompatibility is patched below via local copy + go.mod replace.
        # Remove once bouncer ships against crowdsec >= v1.7.8.
        _retry go get github.com/crowdsecurity/crowdsec@v${CROWDSEC_VERSION}; \
        # CVE-2026-56864 / CVE-2026-56865: golang.org/x/mod/sumdb GOSUMDB tile-verification bypass
        # (a colluding GOPROXY+GOSUMDB pair could forge sumdb tiles / serve module content outside
        # the transparency log). Affects /usr/bin/caddy — go mod tidys MVS resolution otherwise
        # lands on an older, vulnerable version. Fix available at v0.40.0. Same pattern as the
        # crowdsec-builder pin below.
        _retry go get golang.org/x/mod@v${XMOD_VERSION}; \
        # Re-assert x/crypto, x/net after the x/mod pin: any downgrade cascade from the
        # x/mod / OpenTelemetry go gets must not leave them below the pinned CVE floor.
        _retry go get golang.org/x/crypto@v${XCRYPTO_VERSION} golang.org/x/net@v${XNET_VERSION}; \
        _retry go get github.com/dnsimple/dnsimple-go/v10@v${CADDY_DNS_DNSIMPLE_GO_VERSION}; \
        if [ "${CADDY_PATCH_SCENARIO}" = "A" ]; then \
            # Rollback scenario: keep explicit nebula pin if upstream compatibility regresses.
            # NOTE: smallstep/certificates (pulled by caddy-security stack) currently
            # uses legacy nebula APIs removed in nebula v1.10+, which causes compile
            # failures in authority/provisioner. Keep this pinned to a known-compatible
            # v1.9.x release until upstream stack supports nebula v1.10+.
            # renovate: datasource=go depName=github.com/slackhq/nebula
            _retry go get github.com/slackhq/nebula@v1.12.0; \
        elif [ "${CADDY_PATCH_SCENARIO}" = "B" ] || [ "${CADDY_PATCH_SCENARIO}" = "C" ]; then \
            # Default PR-2 posture: retire explicit nebula pin and use upstream resolution.
            echo "Skipping nebula pin for scenario ${CADDY_PATCH_SCENARIO}"; \
        else \
            echo "Unsupported CADDY_PATCH_SCENARIO=${CADDY_PATCH_SCENARIO}"; \
            exit 1; \
        fi; \
        # Final re-pin: enforce requested Caddy core version after plugin/security updates.
        _retry go get github.com/caddyserver/caddy/v2@v${CADDY_VERSION}; \
        # Final re-pin: grpc-go (CVE-2026-84304). MUST come after the OpenTelemetry
        # go.get block above: `go get .../otlp*http@v0.19.0 / v1.43.0` is a *downgrade*,
        # and go gets downgrade cascade drags google.golang.org/grpc back down to the
        # v1.83.0-dev that otel v1.43.0 requires (v1.83.1 => v1.83.0-dev => v1.83.0 in
        # the build log), silently undoing the earlier pin. Re-pinning here — with grpc
        # named on the command line so it is held fixed — and letting `go mod tidy`
        # settle MVS keeps the shipped /usr/bin/caddy on the fixed v1.83.1. Same
        # "final re-pin after plugin updates" pattern as the Caddy-core line above.
        _retry go get google.golang.org/grpc@v${GRPC_VERSION}; \
        # Final re-pin: coraza WAF CVE (fixed in v3.8.1). Transitive via coraza-caddy, which requires
        # v3.7.0. Affects /usr/bin/caddy.
        _retry go get github.com/corazawaf/coraza/v3@v${CORAZA_VERSION}; \
        # Final re-pin: x/crypto + x/net (CVE floor). Later downgrading `go get`s (OpenTelemetry,
        # x/mod) cascade through x/ modules; re-asserting last, then tidy, keeps them fixed.
        _retry go get golang.org/x/crypto@v${XCRYPTO_VERSION} golang.org/x/net@v${XNET_VERSION}; \
        # Clean up go.mod and ensure all dependencies are resolved
        _retry go mod tidy; \
        # Patch DecisionsListOpts API: crowdsec v1.7.8 changed fields (IPEquals, ScopeEquals,
        # etc.) from *string to plain string. caddy-crowdsec-bouncer@v0.12.1 and its transitive
        # dep go-cs-bouncer@v0.0.14 still use the old pointer form.
        # Strategy: copy modules to ephemeral /tmp dirs and use go.mod replace directives.
        # This avoids modifying the shared BuildKit module cache, which would corrupt xcaddy
        # Stage 1 of subsequent builds (where these modules are compiled with crowdsec v1.6.x).
        _retry go mod download github.com/hslatman/caddy-crowdsec-bouncer@v0.12.1; \
        BOUNCER_CACHE="${_GOMC}/github.com/hslatman/caddy-crowdsec-bouncer@v0.12.1"; \
        BOUNCER_LOCAL="/tmp/bouncer-patched"; \
        rm -rf "${BOUNCER_LOCAL}"; \
        cp -r "${BOUNCER_CACHE}/." "${BOUNCER_LOCAL}/"; \
        chmod -R +w "${BOUNCER_LOCAL}"; \
        sed -i "s/IPEquals: &value,/IPEquals: value,/g" "${BOUNCER_LOCAL}/internal/bouncer/live.go"; \
        # go-cs-lib >= v0.0.25 (pulled in by crowdsec >= v1.8) made version.DetectOS return
        # three values; caddy-crowdsec-bouncer v0.12.1 still destructures two. Keep ipstore
        # at v0.5.0+ so MVS does not silently downgrade the bouncer to v0.11.0 (which masked this).
        sed -i "s/osName, osVersion := version.DetectOS()/osName, osVersion, _ := version.DetectOS()/g" "${BOUNCER_LOCAL}/internal/metrics/metrics.go"; \
        echo "Patched caddy-crowdsec-bouncer at ${BOUNCER_LOCAL}"; \
        go mod edit -replace "github.com/hslatman/caddy-crowdsec-bouncer@v0.12.1=${BOUNCER_LOCAL}"; \
        GO_CS_CACHE="${_GOMC}/github.com/crowdsecurity/go-cs-bouncer@v0.0.14"; \
        if [ -d "${GO_CS_CACHE}" ]; then \
            GO_CS_LOCAL="/tmp/go-cs-bouncer-patched"; \
            rm -rf "${GO_CS_LOCAL}"; \
            cp -r "${GO_CS_CACHE}/." "${GO_CS_LOCAL}/"; \
            chmod -R +w "${GO_CS_LOCAL}"; \
            sed -i "s/IPEquals: &value,/IPEquals: value,/g" "${GO_CS_LOCAL}/live_bouncer.go"; \
            sed -i "s/ScopeEquals: &value,/ScopeEquals: value,/g" "${GO_CS_LOCAL}/live_bouncer.go"; \
            sed -i "s/ValueEquals: &value,/ValueEquals: value,/g" "${GO_CS_LOCAL}/live_bouncer.go"; \
            sed -i "s/TypeEquals: &value,/TypeEquals: value,/g" "${GO_CS_LOCAL}/live_bouncer.go"; \
            sed -i "s/RangeEquals: &value,/RangeEquals: value,/g" "${GO_CS_LOCAL}/live_bouncer.go"; \
            sed -i "s/osName, osVersion := version.DetectOS()/osName, osVersion, _ := version.DetectOS()/g" "${GO_CS_LOCAL}/metrics.go"; \
            echo "Patched go-cs-bouncer at ${GO_CS_LOCAL}"; \
            go mod edit -replace "github.com/crowdsecurity/go-cs-bouncer@v0.0.14=${GO_CS_LOCAL}"; \
        fi; \
        # Hard assertion: fail if module graph resolves to a different Caddy core version.
        ACTUAL_CADDY_VERSION="$(go list -m -f "{{.Version}}" github.com/caddyserver/caddy/v2)"; \
        if [ "$ACTUAL_CADDY_VERSION" != "v${CADDY_VERSION}" ]; then \
            echo "ERROR: Resolved Caddy version ${ACTUAL_CADDY_VERSION} does not match target v${CADDY_VERSION}"; \
            exit 1; \
        fi; \
        echo "Verified Caddy module version: ${ACTUAL_CADDY_VERSION}"; \
        echo "Dependencies patched successfully"; \
        # Remove any temporary binaries from initial xcaddy run
        rm -f /tmp/caddy-initial; \
        echo "Stage 3: Build final Caddy binary with patched dependencies..."; \
        # Build the final binary from scratch with the fully patched go.mod
        # This ensures no vulnerable metadata is embedded
        GOOS=$TARGETOS GOARCH=$TARGETARCH go build -o /usr/bin/caddy \
            -ldflags "-w -s" -trimpath -tags "nobadger,nomysql,nopgx" .; \
        echo "Build successful with patched dependencies"; \
        # Verify the binary exists and is executable (no execution to avoid hang)
        test -x /usr/bin/caddy || exit 1; \
        echo "Caddy binary verified"; \
        # Assert the shipped binary embeds cel.dev/cel-go >= v0.29 (GHSA-gcjh-h69q-9w9g).
        # Caddy >= v2.11.5 moved from github.com/google/cel-go to cel.dev/cel-go and
        # natively uses the v0.29+ interpreter API, so no source patch or pin is needed;
        # this guards against a regression to a vulnerable (< v0.29) cel-go.
        go version -m /usr/bin/caddy | grep -E "cel\.dev/cel-go[[:space:]]+v0\.(29|[3-9][0-9])\.|cel\.dev/cel-go[[:space:]]+v[1-9][0-9]*\." || { echo "ERROR: /usr/bin/caddy did not embed cel.dev/cel-go >= v0.29"; go version -m /usr/bin/caddy | grep "cel-go" || true; exit 1; }; \
        echo "Verified /usr/bin/caddy embeds cel.dev/cel-go >= v0.29"; \
        # Assert the shipped binary embeds the fixed grpc-go (CVE-2026-84304). The
        # OpenTelemetry downgrade block is prone to dragging grpc back to v1.83.0; fail
        # the build loudly rather than ship a silently-regressed binary.
        go version -m /usr/bin/caddy | grep -E "google\.golang\.org/grpc[[:space:]]+v${GRPC_VERSION}[[:space:]]" || { echo "ERROR: /usr/bin/caddy did not embed grpc-go v${GRPC_VERSION} (CVE-2026-84304)"; go version -m /usr/bin/caddy | grep "google.golang.org/grpc" || true; exit 1; }; \
        echo "Verified /usr/bin/caddy embeds grpc-go v${GRPC_VERSION}"; \
        # Assert the shipped binary embeds the fixed coraza (>= v3.8.1 CVE fix).
        go version -m /usr/bin/caddy | grep -E "github\.com/corazawaf/coraza/v3[[:space:]]+v${CORAZA_VERSION}[[:space:]]" || { echo "ERROR: /usr/bin/caddy did not embed coraza v${CORAZA_VERSION}"; go version -m /usr/bin/caddy | grep "corazawaf/coraza" || true; exit 1; }; \
        echo "Verified /usr/bin/caddy embeds coraza v${CORAZA_VERSION}"; \
        # Assert the shipped binary embeds golang.org/x/net and x/crypto at or above the pinned
        # versions. A downgrading `go get` earlier in this recipe once silently dragged x/net back
        # below the CVE fix; fail the build loudly instead of shipping it.
        for pin in "golang.org/x/net:${XNET_VERSION}" "golang.org/x/crypto:${XCRYPTO_VERSION}"; do \
            mod="${pin%%:*}"; want="v${pin#*:}"; \
            got="$(go version -m /usr/bin/caddy | grep -E "^[[:space:]]+dep[[:space:]]+${mod}[[:space:]]" | awk "{print \$3}")"; \
            if [ -z "$got" ] || [ "$(printf "%s\\n%s\\n" "$want" "$got" | sort -V | head -n1)" != "$want" ]; then \
                echo "ERROR: /usr/bin/caddy embeds ${mod} ${got:-<none>}, below pinned ${want}"; \
                exit 1; \
            fi; \
            echo "Verified /usr/bin/caddy embeds ${mod} ${got} (>= ${want})"; \
        done; \
        # Clean up temporary build directories
        rm -rf /tmp/buildenv_* /tmp/caddy-initial'

# ---- CrowdSec Builder (inline / from-source) ----
# Build CrowdSec from source to ensure we use Go 1.26.3+ and avoid stdlib vulnerabilities
# (CVE-2025-58183, CVE-2025-58186, CVE-2025-58187, CVE-2025-61729)
#
# Like caddy-inline, this is the single source of truth for the CrowdSec build
# recipe. Compiled by toolchain-image.yml and the fork/offline fallback only; the
# default app build COPY --from's its output out of the pinned toolchain image.
FROM --platform=$BUILDPLATFORM ${GOLANG_IMAGE} AS crowdsec-inline
COPY --from=xx / /

WORKDIR /tmp/crowdsec

ARG TARGETPLATFORM
ARG TARGETOS
ARG TARGETARCH
ARG CROWDSEC_VERSION
ARG EXPR_LANG_VERSION
ARG XNET_VERSION
ARG XCRYPTO_VERSION
ARG XMOD_VERSION
ARG KLAUSPOST_COMPRESS_VERSION
ARG JSONPARSER_VERSION
ARG GRPC_VERSION

# hadolint ignore=DL3018
RUN apk add --no-cache git clang lld
# hadolint ignore=DL3059
# hadolint ignore=DL3018
# Install both musl-dev (headers) and musl (runtime library) for cross-compilation linker.
# Unversioned on purpose: this builder runs on the Alpine 3.24 golang base, so the
# Alpine 3.25 MUSL_VERSION floor cannot be satisfied here (see "Shared musl Floor").
RUN xx-apk add --no-cache gcc musl-dev musl

# Clone CrowdSec source
# Retry: survive transient network failures during clone.
RUN for _attempt in 1 2 3; do \
        git clone --depth 1 --branch "v${CROWDSEC_VERSION}" https://github.com/crowdsecurity/crowdsec.git . && break; \
        [ "${_attempt}" -lt 3 ] || exit 1; \
        echo "git clone crowdsec attempt ${_attempt}/3 failed; retrying in $((_attempt * 15))s..." >&2; \
        rm -rf ./.git ./*; \
        sleep $((_attempt * 15)); \
    done

# Patch dependencies to fix CVEs in transitive dependencies
# This follows the same pattern as Caddy's dependency patches
# Each fetch is retried to survive transient module proxy / sum.golang.org
# network failures without weakening checksum verification.
RUN set -e; \
    _retry() { \
        for _attempt in 1 2 3; do \
            "$@" && return 0; \
            if [ "${_attempt}" -lt 3 ]; then \
                echo "Attempt ${_attempt}/3 failed: $*; retrying in $((_attempt * 15))s..." >&2; \
                sleep $((_attempt * 15)); \
            fi; \
        done; \
        echo "ERROR: command failed after 3 attempts: $*" >&2; \
        return 1; \
    }; \
    _retry go get github.com/expr-lang/expr@v${EXPR_LANG_VERSION}; \
    # golang.org/x/crypto/ssh channel-flood deadlock DoS (GO-2026-6354 / CVE-2026-78662
    # and GO-2026-6355 / CVE-2026-56855). Affects /usr/local/bin/crowdsec and
    # /usr/local/bin/cscli (transitive dependency). Fixed at v0.56.0. Pinned via the
    # shared XCRYPTO_VERSION build-arg so this stays aligned with the caddy-builder pin
    # instead of drifting behind on a hard-coded literal.
    # renovate: datasource=go depName=golang.org/x/crypto
    _retry go get golang.org/x/crypto@v${XCRYPTO_VERSION}; \
    _retry go get golang.org/x/net@v${XNET_VERSION}; \
    _retry go get github.com/klauspost/compress@v${KLAUSPOST_COMPRESS_VERSION}; \
    # grpc-go HTTP/2 DATA-frame memory-exhaustion DoS (CVE-2026-84304), plus the earlier
    # GHSA-hrxh-6v49-42gf xDS RBAC / HTTP/2 fixes. Affects /usr/local/bin/crowdsec and
    # /usr/local/bin/cscli (transitive dependency). Fixed at v1.83.1.
    _retry go get google.golang.org/grpc@v${GRPC_VERSION}; \
    # renovate: datasource=github-tags depName=jackc/pgx
    _retry go get github.com/jackc/pgx/v5@v5.13.0; \
    # renovate: datasource=go depName=go.opentelemetry.io/otel
    _retry go get go.opentelemetry.io/otel@v1.48.0; \
    # GHSA-xmrv-pmrh-hhx2: AWS SDK v2 event stream injection
    # renovate: datasource=go depName=github.com/aws/aws-sdk-go-v2/aws/protocol/eventstream
    _retry go get github.com/aws/aws-sdk-go-v2/aws/protocol/eventstream@v1.8.1; \
    # renovate: datasource=go depName=github.com/aws/aws-sdk-go-v2/service/cloudwatchlogs
    _retry go get github.com/aws/aws-sdk-go-v2/service/cloudwatchlogs@v1.96.0; \
    _retry go get github.com/aws/aws-sdk-go-v2/service/kinesis@v1.43.7; \
    _retry go get github.com/aws/aws-sdk-go-v2/service/s3@v1.102.1; \
    # CVE-2026-32952: go-ntlmssp DoS via malicious NTLM challenge response
    # Affects /usr/local/bin/cscli (transitive dependency). Fix available at v0.1.1.
    # renovate: datasource=go depName=github.com/Azure/go-ntlmssp
    _retry go get github.com/Azure/go-ntlmssp@v0.1.1; \
    # renovate: datasource=go depName=github.com/quic-go/quic-go
    _retry go get github.com/quic-go/quic-go@v0.66.0; \
    _retry go get github.com/buger/jsonparser@v${JSONPARSER_VERSION}; \
    _retry go get github.com/getkin/kin-openapi@v0.153.0; \
    # CVE-2026-56864 / CVE-2026-56865: golang.org/x/mod/sumdb GOSUMDB tile-verification bypass
    # (a colluding GOPROXY+GOSUMDB pair could forge sumdb tiles / serve module content outside
    # the transparency log). Affects /usr/local/bin/crowdsec and /usr/local/bin/cscli — go mod
    # tidy's MVS resolution otherwise lands on v0.38.0. Fix available at v0.40.0.
    _retry go get golang.org/x/mod@v${XMOD_VERSION}; \
    # Re-assert x/crypto, x/net after the x/mod pin: the x/mod pin is a downgrade-prone `go get`
    # whose cascade must not leave them below the pinned CVE floor (see XMOD_VERSION).
    _retry go get golang.org/x/crypto@v${XCRYPTO_VERSION} golang.org/x/net@v${XNET_VERSION}; \
    _retry go mod tidy

# Fix compatibility issues with expr-lang v1.17.7
# In v1.17.7, program.Source() returns file.Source struct instead of string
# The upstream fix is in main branch but not yet released
RUN sed -i 's/string(program\.Source())/program.Source().String()/g' pkg/exprhelpers/debugger.go

# Build CrowdSec binaries for target architecture with patched dependencies
# hadolint ignore=DL3059
RUN --mount=type=cache,target=/root/.cache/go-build \
    --mount=type=cache,target=/go/pkg/mod \
    CGO_ENABLED=1 xx-go build -o /crowdsec-out/crowdsec \
        -ldflags "-s -w -X github.com/crowdsecurity/go-cs-lib/version.Version=v${CROWDSEC_VERSION}" \
        ./cmd/crowdsec && \
    xx-verify /crowdsec-out/crowdsec

# hadolint ignore=DL3059
RUN --mount=type=cache,target=/root/.cache/go-build \
    --mount=type=cache,target=/go/pkg/mod \
    CGO_ENABLED=1 xx-go build -o /crowdsec-out/cscli \
        -ldflags "-s -w -X github.com/crowdsecurity/go-cs-lib/version.Version=v${CROWDSEC_VERSION}" \
        ./cmd/crowdsec-cli && \
    xx-verify /crowdsec-out/cscli

# Assert the shipped binaries embed golang.org/x/net and x/crypto at or above the pinned versions.
# A downgrading `go get` earlier in the recipe once silently dragged x/net back below the CVE fix;
# fail the build loudly instead of shipping it.
# hadolint ignore=DL3059
RUN set -e; \
    for bin in /crowdsec-out/crowdsec /crowdsec-out/cscli; do \
        for pin in "golang.org/x/net:${XNET_VERSION}" "golang.org/x/crypto:${XCRYPTO_VERSION}"; do \
            mod="${pin%%:*}"; want="v${pin#*:}"; \
            got="$(go version -m "$bin" | grep -E "^[[:space:]]+dep[[:space:]]+${mod}[[:space:]]" | awk "{print \$3}")"; \
            if [ -z "$got" ] || [ "$(printf "%s\\n%s\\n" "$want" "$got" | sort -V | head -n1)" != "$want" ]; then \
                echo "ERROR: $bin embeds ${mod} ${got:-<none>}, below pinned ${want}"; \
                exit 1; \
            fi; \
            echo "Verified $bin embeds ${mod} ${got} (>= ${want})"; \
        done; \
    done

# Copy config files
RUN mkdir -p /crowdsec-out/config && \
    cp -r config/* /crowdsec-out/config/ || true

# ---- Toolchain image assembly target (built by toolchain-image.yml) ----
# NOT part of the app build graph — nothing FROMs it here. `docker buildx build
# --target toolchain-runtime` produces the publishable multi-arch image that the
# default app build then COPY --from's. The binaries land at the SAME paths the
# inline stages produce, so the final-stage COPY --from lines need no change.
FROM ${ALPINE_IMAGE} AS toolchain-runtime
ARG CHARON_TOOLCHAIN_TAG
ARG ZLIB_VERSION
ARG MUSL_VERSION
ARG BUSYBOX_VERSION
# Pin zlib and floor musl/busybox so the published toolchain image does not carry stale base-layer builds.
# hadolint ignore=DL3018
# --no-logfile is REQUIRED on every apk call in this stage: apk-tools 3 otherwise writes a wall-clock
# timestamp into /var/log/apk.log, which breaks build reproducibility (#2112). See strip-openssl.sh.
RUN apk add --no-cache --no-logfile --upgrade "zlib=${ZLIB_VERSION}" "musl>=${MUSL_VERSION}" "musl-utils>=${MUSL_VERSION}" "busybox>=${BUSYBOX_VERSION}"
# Same OpenSSL/apk removal as the runtime stage (shared script, see .docker/scripts/strip-openssl.sh).
# The shipped binaries are Go and never call OpenSSL, so the carrier image has no reason to ship it.
RUN --mount=type=bind,source=.docker/scripts,target=/tmp/charon-build,ro \
    sh /tmp/charon-build/strip-openssl.sh
COPY --from=caddy-inline    /usr/bin/caddy          /usr/bin/caddy
COPY --from=crowdsec-inline /crowdsec-out/crowdsec  /crowdsec-out/crowdsec
COPY --from=crowdsec-inline /crowdsec-out/cscli     /crowdsec-out/cscli
COPY --from=crowdsec-inline /crowdsec-out/config    /crowdsec-out/config
# Provenance: `docker inspect` on the toolchain image shows the content key;
# image.source links the GHCR package to the repo so same-repo CI can pull it.
LABEL io.charon.toolchain.key="${CHARON_TOOLCHAIN_TAG}" \
      org.opencontainers.image.source="https://github.com/Wikid82/charon"

# ---- Prebuilt toolchain (default source for caddy-builder / crowdsec-builder) ----
# Digest-pinned OCI index; BuildKit auto-selects the child matching $TARGETPLATFORM.
# Contains /usr/bin/caddy and /crowdsec-out/{crowdsec,cscli,config} at the SAME
# paths the inline stages produce, so the final-stage COPY --from lines are
# unchanged. Pruned from the graph (never pulled) when *_BUILDER_SRC=*-inline.
FROM ${CHARON_TOOLCHAIN_IMAGE}@${CHARON_TOOLCHAIN_DIGEST} AS toolchain-prebuilt

# ---- Effective builder stages: prebuilt image OR inline compile ----
# `FROM ${ARG} AS name` where the ARG resolves to a prior stage name is valid
# BuildKit; the unreferenced alternative is pruned and never built/pulled.
# On the default (prebuilt) path caddy-inline / crowdsec-inline are not in the
# graph, so the retargeted `--no-cache-filter caddy-inline,crowdsec-inline` in CI
# is a no-op there and live only on the fork/offline inline path (B5). The
# pin<->digest binding on the default path is enforced by
# scripts/verify-toolchain-pin.sh (wired as a required check in Commit 3).
FROM ${CADDY_BUILDER_SRC}    AS caddy-builder
FROM ${CROWDSEC_BUILDER_SRC} AS crowdsec-builder

# ---- Final Runtime with Caddy ----
FROM ${ALPINE_IMAGE}
WORKDIR /app

# Install runtime dependencies for Charon, including bash for maintenance scripts
# Note: gosu is now built from source (see gosu-builder stage) to avoid CVEs from Debian's pre-compiled version
# Explicitly upgrade packages to fix security vulnerabilities
#
# renovate: datasource=repology depName=alpine_3_25/libxml2 versioning=loose
ARG LIBXML2_VERSION=2.13.9-r5
#
# zlib: exact-version pin is declared globally (ZLIB_VERSION, top of file) and shared with
# the toolchain-runtime stage.
ARG ZLIB_VERSION
#
# musl: minimum-version floor is declared globally (MUSL_VERSION, top of file). Alpine 3.25 runtime
# branch only; the GOLANG_IMAGE builder stages do not apply it (see "Shared musl Floor").
ARG MUSL_VERSION
# busybox (busybox, busybox-binsh, busybox-extras): minimum-version floor for the final runtime
# stage. A separate ARG from BUSYBOX_VERSION (top of file) on purpose: that ARG feeds
# scripts/toolchain-key.sh, and raising it would force a toolchain image rebuild and pin bump.
# Fixed build for CVE-2026-38753 is 1.38.0-r10; the base image layer can ship r9.
# renovate: datasource=repology depName=alpine_3_25/busybox versioning=loose
ARG BUSYBOX_RUNTIME_VERSION=1.38.0-r13
#
# ca-certificates-bundle is a minimum-version floor so the image always carries a Mozilla bundle that
# distrusts the compromised eMudhra intermediates' roots (Oct 2026) even when the base image
# layer is stale; Renovate (repology, Alpine v3.25 repo) raises the floor as newer bundles ship.
# Only the bundle is installed: the ca-certificates package adds update-ca-certificates tooling
# that depends on OpenSSL, and nothing in the runtime image needs it (see the OpenSSL removal below).
# renovate: datasource=repology depName=alpine_3_25/ca-certificates versioning=loose
ARG CA_CERTIFICATES_VERSION=20261020-r0
# hadolint ignore=DL3018

ARG SQLITE_VERSION

# sqlite-libs / sqlite and busybox / busybox-extras are installed in the --upgrade step below, so a
# stale cached base layer cannot satisfy them (the --upgrade step always runs in this layer).
# The fixed builds (busybox 1.38.0-r10, sqlite 3.54.1-r1) are floors on amd64 only. Alpine v3.25
# aarch64 has no fixed build yet (see SECURITY.md, Known Vulnerabilities), so arm64 takes the newest
# package Alpine publishes. The amd64 floors also cover CVE-2026-119586 (SQLite) and CVE-2026-38753 (BusyBox).
ARG TARGETARCH
RUN apk add --no-cache --no-logfile \
    bash "ca-certificates-bundle>=${CA_CERTIFICATES_VERSION}" tzdata gettext libcap libcap-utils \
    c-ares "libxml2>=${LIBXML2_VERSION}" "zlib=${ZLIB_VERSION}" \
    && if [ "${TARGETARCH}" = "amd64" ]; then \
         BUSYBOX_FLOOR=">=${BUSYBOX_RUNTIME_VERSION}"; SQLITE_FLOOR=">=${SQLITE_VERSION}"; \
       else \
         BUSYBOX_FLOOR=""; SQLITE_FLOOR=""; \
       fi \
    && apk add --no-cache --no-logfile --upgrade "musl>=${MUSL_VERSION}" "musl-utils>=${MUSL_VERSION}" \
    "busybox${BUSYBOX_FLOOR}" "busybox-extras${BUSYBOX_FLOOR}" \
    "sqlite-libs${SQLITE_FLOOR}" "sqlite${SQLITE_FLOOR}" \
    # CVE-2026-34743: xz-libs DoS via buffer overflow in index decoding (fixed in 5.8.3-r0)
    xz-libs

# Copy gosu binary from gosu-builder (built with Go 1.26+ to avoid stdlib CVEs)
COPY --from=gosu-builder /gosu-out/gosu /usr/sbin/gosu
RUN chmod +x /usr/sbin/gosu

# Security: Create non-root user and group for running the application
# This follows the principle of least privilege (CIS Docker Benchmark 4.1)
RUN addgroup -g 1000 -S charon && \
    adduser -u 1000 -S -G charon -h /app -s /sbin/nologin charon

SHELL ["/bin/ash", "-o", "pipefail", "-c"]

# Download MaxMind GeoLite2 Country database
# Note: In production, users should provide their own MaxMind license key
# This uses the publicly available GeoLite2 database
# In CI, timeout quickly rather than retrying to save build time
# The download is checked against GEOLITE2_COUNTRY_SHA256; a mismatch only prints a warning because the upstream copy
# changes between hash updates. A failed or empty download prints a warning and writes the marker
# /app/geoip/.missing so the runtime can report it. The database lives in /app/geoip, outside the data volume, so a
# volume mounted over /app/data does not hide it. Operators can place a newer copy in /app/data/geoip, which takes
# precedence. The build does not fail: the image then ships without a database and country access lists refuse requests.
ARG GEOLITE2_COUNTRY_SHA256=1d68d040664933d2282fa9acecdb972a88e1eb9bb88944043f14a9d8b3951f59
RUN mkdir -p /app/geoip && \
    db=/app/geoip/GeoLite2-Country.mmdb && \
    if [ "$CI" = "true" ] || [ "$CI" = "1" ]; then \
        echo "⏱️  CI detected - quick download (10s timeout, no retries)"; \
        wget_opts="-T 10"; \
    else \
        echo "Local - full download (30s timeout, 3 retries)"; \
        wget_opts="-T 30 -t 4"; \
    fi && \
    if wget -qO "$db" $wget_opts "https://github.com/P3TERX/GeoLite.mmdb/raw/download/GeoLite2-Country.mmdb" \
        && [ -s "$db" ]; then \
        if echo "${GEOLITE2_COUNTRY_SHA256}  $db" | sha256sum -c - >/dev/null 2>&1; then \
            echo "✅ GeoIP downloaded and checksum verified"; \
        else \
            echo "WARNING: GeoLite2-Country checksum differs from GEOLITE2_COUNTRY_SHA256 (the upstream copy was updated); keeping the downloaded database." >&2; \
        fi; \
    else \
        echo "WARNING: GeoLite2-Country database not bundled (download failed or empty)." >&2; \
        echo "WARNING: The image has no GeoIP database. Country access lists will refuse requests until one is provided in /app/data/geoip or at CHARON_GEOIP_DB_PATH." >&2; \
        rm -f "$db"; \
        touch /app/geoip/GeoLite2-Country.mmdb.placeholder /app/geoip/.missing; \
    fi && \
    chown -R charon:charon /app/geoip

# Remove OpenSSL (libcrypto3/libssl3) and apk tooling from the runtime image. The rationale and the
# leftover assertion live in the shared script (also used by toolchain-runtime); the script is bind-mounted
# so it never lands in the image. Must stay after the GeoLite download above, the last apk/HTTPS use here.
RUN --mount=type=bind,source=.docker/scripts,target=/tmp/charon-build,ro \
    sh /tmp/charon-build/strip-openssl.sh

# Copy Caddy binary from caddy-builder (overwriting the one from base image)
COPY --from=caddy-builder /usr/bin/caddy /usr/bin/caddy

# Allow non-root to bind privileged ports (80/443) securely
RUN setcap 'cap_net_bind_service=+ep' /usr/bin/caddy

# N5 — app-side sanity check on the toolchain-provided Caddy binary. On the
# prebuilt path the "does it embed the fixed cel-go / grpc-go" assertions ran
# only when the toolchain image was built, so a wrong / rolled-back
# CHARON_TOOLCHAIN_DIGEST (or a hand-edited pin) would sail through silently.
# The final stage has no Go toolchain, so instead assert the binary loads and
# exposes the four custom plugins the recipe adds — a wrong-arch or stale-recipe
# image fails here immediately. The authoritative embed-version checks remain in
# caddy-inline (run by toolchain-image.yml) and docker-build.yml's post-build step.
# The list goes to a temp file, not a pipe: under pipefail, `printf | grep -q` can
# report a present module as missing (grep exits early, printf gets SIGPIPE).
RUN set -e; \
    mods_file="$(mktemp)"; \
    if ! /usr/bin/caddy list-modules >"$mods_file" 2>&1; then \
        echo "ERROR: 'caddy list-modules' failed"; cat "$mods_file"; rm -f "$mods_file"; exit 1; \
    fi; \
    for m in http.handlers.rate_limit http.handlers.crowdsec http.handlers.geoip2 http.handlers.waf; do \
        grep -qxF "$m" "$mods_file" \
            || { echo "ERROR: toolchain caddy binary missing expected module: $m"; cat "$mods_file"; rm -f "$mods_file"; exit 1; }; \
    done; \
    rm -f "$mods_file"; \
    echo "Verified toolchain caddy binary exposes rate_limit / crowdsec / geoip2 / waf(coraza)"

# Copy CrowdSec binaries from the crowdsec-builder stage (built with Go 1.26.3+)
# This ensures we don't have stdlib vulnerabilities from older Go versions
COPY --from=crowdsec-builder /crowdsec-out/crowdsec /usr/local/bin/crowdsec
COPY --from=crowdsec-builder /crowdsec-out/cscli /usr/local/bin/cscli

# N5 — app-side sanity check on the toolchain-provided cscli binary: it must run,
# emit its recognisable version block, and report the pinned CrowdSec version.
# The version is injected via the go-cs-lib/version.Version -X ldflag in the
# crowdsec-inline stage; `-X` on a nonexistent symbol is silently ignored, so the
# "version: v${CROWDSEC_VERSION}" assertion fails the build if that ever no-ops
# again. A wrong-arch / stale-recipe image fails this immediately.
# A global ARG is not visible inside a stage without redeclaring it.
ARG CROWDSEC_VERSION
RUN set -e; \
    /usr/local/bin/cscli version >/tmp/cscli-v.txt 2>&1 \
        || { echo "ERROR: toolchain cscli is not runnable"; cat /tmp/cscli-v.txt; exit 1; }; \
    grep -q 'Constraint_api' /tmp/cscli-v.txt \
        || { echo "ERROR: toolchain cscli version output not recognised"; cat /tmp/cscli-v.txt; exit 1; }; \
    grep -q "^version: v${CROWDSEC_VERSION}\$" /tmp/cscli-v.txt \
        || { echo "ERROR: toolchain cscli does not report version v${CROWDSEC_VERSION} (version ldflag no-op or wrong pin)"; cat /tmp/cscli-v.txt; exit 1; }; \
    rm -f /tmp/cscli-v.txt; \
    echo "Verified toolchain cscli runs (GoVersion: $(/usr/local/bin/cscli version 2>&1 | sed -n 's/^GoVersion: //p'))"
# Copy CrowdSec configuration files to .dist directory (will be used at runtime)
COPY --from=crowdsec-builder /crowdsec-out/config /etc/crowdsec.dist
# Verify config files were copied successfully
RUN if [ ! -f /etc/crowdsec.dist/config.yaml ]; then \
        echo "WARNING: config.yaml not found in /etc/crowdsec.dist"; \
        echo "Available files in /etc/crowdsec.dist:"; \
        ls -la /etc/crowdsec.dist/ 2>/dev/null || echo "Directory empty or missing"; \
    else \
        echo "✓ config.yaml found in /etc/crowdsec.dist"; \
    fi

# Verify CrowdSec binaries and configuration
RUN chmod +x /usr/local/bin/crowdsec /usr/local/bin/cscli 2>/dev/null || true; \
    if [ -x /usr/local/bin/cscli ]; then \
        echo "CrowdSec installed (built from source with Go 1.26):"; \
        cscli version || echo "CrowdSec version check failed"; \
        echo ""; \
        echo "Configuration source: /etc/crowdsec.dist"; \
        ls -la /etc/crowdsec.dist/ | head -10 || echo "ERROR: /etc/crowdsec.dist directory not found"; \
    else \
        echo "CrowdSec not available for this architecture"; \
    fi

# Create required CrowdSec directories in runtime image
# NOTE: Do NOT create /etc/crowdsec here - it must be a symlink created at runtime by non-root user
RUN mkdir -p /var/lib/crowdsec/data /var/log/crowdsec /var/log/caddy \
             /app/data/crowdsec/config /app/data/crowdsec/data && \
    chown -R charon:charon /var/lib/crowdsec /var/log/crowdsec \
                           /app/data/crowdsec

# Ensure config.yaml exists in .dist (required for runtime)
# Skip cscli config restore at build time (no valid /etc/crowdsec at this stage)
# The runtime entrypoint will handle config initialization from .dist
RUN if [ ! -f /etc/crowdsec.dist/config.yaml ]; then \
        echo "⚠️  WARNING: config.yaml not in /etc/crowdsec.dist after builder COPY"; \
        echo "   This file is critical for CrowdSec initialization at runtime"; \
    else \
        echo "✓ /etc/crowdsec.dist/config.yaml verified"; \
    fi

# Copy CrowdSec configuration templates from source
COPY configs/crowdsec/acquis.yaml /etc/crowdsec.dist/acquis.yaml
COPY configs/crowdsec/install_hub_items.sh /usr/local/bin/install_hub_items.sh

# Make CrowdSec scripts executable
RUN chmod +x /usr/local/bin/install_hub_items.sh

# Copy Go binary from backend builder
COPY --from=backend-builder --chown=charon:charon /app/backend/charon /app/charon
RUN ln -s /app/charon /app/cpmp || true
# Copy Delve stub/binary from backend-builder.
# Security (GO-2026-5024): production builds (BUILD_DEBUG=0) receive a harmless shell
# stub that prints an error and exits 1 — no golang.org/x/sys/windows binary vulnerable
# to CVE-2026-39824 (NewNTUnicodeString string-length overflow, fixed in v0.44.0+, GO-2026-5024)
# is present in production images.  Debug builds (BUILD_DEBUG=1) receive the real dlv
# compiled against golang.org/x/sys v0.46.0 (patched).
COPY --from=backend-builder /go/bin/dlv /usr/local/bin/dlv

# Copy frontend build from frontend builder
COPY --from=frontend-builder --chown=charon:charon /app/frontend/dist /app/frontend/dist

# Copy startup script
COPY .docker/docker-entrypoint.sh /docker-entrypoint.sh
RUN chmod +x /docker-entrypoint.sh

# Hub mirror retry helper, sourced by the startup script (sourced, not executed, so no chmod)
COPY .docker/cscli-hub-mirror.sh /usr/local/lib/charon/cscli-hub-mirror.sh

# Copy utility scripts (used for DB recovery and maintenance)
COPY --chown=charon:charon scripts/ /app/scripts/
RUN chmod +x /app/scripts/db-recovery.sh

# Set default environment variables
ENV CHARON_ENV=production \
    CHARON_DB_PATH=/app/data/charon.db \
    CHARON_FRONTEND_DIR=/app/frontend/dist \
    CHARON_CADDY_CONFIG_DIR=/app/data/caddy \
    CHARON_HTTP_PORT=8080 \
    CHARON_CROWDSEC_CONFIG_DIR=/app/data/crowdsec \
    CHARON_PLUGINS_DIR=/app/plugins
# Create necessary directories
RUN mkdir -p /app/data /app/data/caddy /app/data/run /config /app/data/crowdsec && \
    chmod 700 /app/data/run && \
    chmod 700 /app/data/caddy

# Security: Create plugins directory with secure permissions
# Mode 0755: owner rwx, group rx, other rx (NOT world-writable)
# This satisfies the PluginLoaderService security check (mode & 0002 == 0)
RUN mkdir -p /app/plugins && chmod 755 /app/plugins

# Security: Set ownership of all application directories to non-root charon user.
# The large /app payloads (binary, frontend, scripts, GeoIP DB) are chowned where they are
# created (COPY --chown / the GeoIP RUN) — a recursive chown of /app here would re-store
# them in a second layer on every release. Only the small, root-created dirs need it.
# Note: /etc/crowdsec will be created as a symlink at runtime, not owned directly
# Note: /app/plugins has 755 permissions (NOT world-writable) for security
RUN chown charon:charon /app/data && \
    chown -R charon:charon /app/data/caddy /app/data/run /app/data/crowdsec /app/plugins /app/frontend /config /var/log/crowdsec /var/log/caddy && \
    chown -R charon:charon /etc/crowdsec.dist 2>/dev/null || true && \
    chown -R charon:charon /var/lib/crowdsec 2>/dev/null || true

# Re-declare build args for LABEL usage
ARG VERSION=dev
ARG BUILD_DATE
ARG VCS_REF

# OCI image labels for version metadata
LABEL org.opencontainers.image.title="Charon (CPMP legacy)" \
      org.opencontainers.image.description="Web UI for managing Caddy reverse proxy configurations" \
      org.opencontainers.image.version="${VERSION}" \
      org.opencontainers.image.created="${BUILD_DATE}" \
      org.opencontainers.image.revision="${VCS_REF}" \
    org.opencontainers.image.source="https://github.com/StyxWorks/charon" \
    org.opencontainers.image.url="https://github.com/StyxWorks/charon" \
    org.opencontainers.image.vendor="charon" \
      org.opencontainers.image.licenses="MIT"

# Expose ports
EXPOSE 80 443 443/udp 8080

# Security: Add healthcheck to monitor container health
# Verifies the Charon API is responding correctly
HEALTHCHECK --interval=30s --timeout=10s --start-period=4m --retries=3 \
    CMD wget -q -O /dev/null http://localhost:8080/api/v1/health || exit 1

# Create CrowdSec symlink as root before switching to non-root user
# This symlink allows CrowdSec to use persistent storage at /app/data/crowdsec/config
# while maintaining the expected /etc/crowdsec path for compatibility
RUN ln -sf /app/data/crowdsec/config /etc/crowdsec

# Security: Run the container as non-root by default.
USER charon

# Use custom entrypoint to start both Caddy and Charon
ENTRYPOINT ["/docker-entrypoint.sh"]
