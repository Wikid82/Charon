#!/usr/bin/env bash
# scripts/toolchain-key.sh
#
# Prints the deterministic, content-addressed tag for the prebuilt Caddy +
# CrowdSec toolchain image (spec §3.4.2).
#
#   Output:  caddy-crowdsec-<16 hex>
#
# The tag is a SHA-256 over every security-relevant toolchain input:
#   1. the exact text of the `caddy-inline` Dockerfile stage
#   2. the exact text of the `crowdsec-inline` Dockerfile stage
#   3. the exact text of the `toolchain-runtime` stage (the image actually
#      published as ghcr.io/styxworks/charon-toolchain)
#   4. the resolved default values of every version ARG the stages consume
#      (including the pinned xcaddy plugins, B4 — 2 security/observability
#      plugins plus the 27 caddy-dns/* DNS-01 provider modules and 2 forced
#      transitive libdns/* pins, GitHub #1361), the shared musl floor
#      (MUSL_VERSION) and the shared zlib pin (ZLIB_VERSION) that
#      toolchain-runtime installs (MUSL_VERSION is consumed only there; the
#      GOLANG_IMAGE builder stages never apply it)
#   5. the `tonistiigi/xx` pin line (the digest-pinned golang builder base is
#      the GOLANG_IMAGE ARG, covered by item 4) (N4)
#   6. the shared OpenSSL-strip script (.docker/scripts/strip-openssl.sh) that the
#      toolchain-runtime stage bind-mounts; it is not part of any stage body, so it
#      must be hashed explicitly or a script-only edit would never rebuild the image
#   7. a SCHEMA_VERSION constant (bump to force a global rebuild if this
#      extraction logic itself changes)
#
# Because the stage *bodies* only interpolate ${ARG}, a bump to e.g. CADDY_VERSION
# would not change (1)-(3); (4) is what makes such a bump change the key.
#
# Scan ignore lists (.trivyignore, .grype.yaml) are intentionally NOT inputs:
# they are scan-time filters applied by the Trivy/Grype gates to an already
# built image and never change the image bytes. The toolchain Trivy gate reads
# .trivyignore from the checkout at scan time instead.
#
# Usage:  scripts/toolchain-key.sh [path/to/Dockerfile]

set -euo pipefail

# rev-2: added the two xcaddy plugin pins + the digest-pinned golang base lines
# to the hashed input set.
# rev-3: added the 27 caddy-dns/* DNS-01 provider module version ARGs plus the
# 2 forced-transitive libdns/* version ARGs (LIBDNS_NAMEDOTCOM_VERSION,
# LIBDNS_VERCEL_VERSION) to the hashed input set (GitHub #1361 Commit 2b).
# rev-4: removed sha256 of .trivyignore from the hashed input set. It is a
# scan-time filter that never changes the built image, so editing it must not
# force a toolchain rebuild or a pin bump.
# rev-5: added MUSL_VERSION to the hashed input set. (Historical: crowdsec-inline no longer
# applies this Alpine 3.25 floor, since its golang base is Alpine 3.24; the only stage that
# installs it is toolchain-runtime. See the "Shared musl Floor" block in the Dockerfile.)
# rev-6: added the `toolchain-runtime` stage body and ZLIB_VERSION (the zlib pin
# that stage installs) to the hashed input set (GitHub #2083).
# rev-7: added the shared OpenSSL-strip script (.docker/scripts/strip-openssl.sh)
# that toolchain-runtime bind-mounts, to the hashed input set.
# rev-8: added BUSYBOX_VERSION (the shared busybox floor toolchain-runtime installs).
SCHEMA_VERSION=8

df="${1:-Dockerfile}"
here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"

# shellcheck source=scripts/lib/dockerfile-stage.sh
source "$here/lib/dockerfile-stage.sh"

if [[ ! -f "$df" ]]; then
  echo "toolchain-key: Dockerfile not found: $df" >&2
  exit 2
fi

caddy_stage="$(extract_stage caddy-inline "$df")"
crowdsec_stage="$(extract_stage crowdsec-inline "$df")"
# toolchain-runtime has no build step, so it skips the sanity loop below;
# extract_stage still fails loudly (exit 3) if the stage is missing.
runtime_stage="$(extract_stage toolchain-runtime "$df")"

# The OpenSSL-strip script is bind-mounted by toolchain-runtime (not inlined), so its
# content is a key input in its own right. Resolved relative to this script, which
# lives in scripts/ next to the .docker/ tree.
strip_script="$here/../.docker/scripts/strip-openssl.sh"
if [[ ! -f "$strip_script" ]]; then
  echo "toolchain-key: missing bind-mounted script: $strip_script" >&2
  exit 3
fi

# Sanity: each stage must be non-trivial and actually build a binary. Guards
# against a future edit that removes a stage or breaks extraction (spec §3.10).
for pair in "caddy-inline:$caddy_stage" "crowdsec-inline:$crowdsec_stage"; do
  name="${pair%%:*}"
  body="${pair#*:}"
  if [[ "$(printf '%s\n' "$body" | wc -l)" -lt 20 ]] \
     || ! grep -Eq 'go build|xx-go build' <<<"$body"; then
    echo "toolchain-key: stage '$name' extraction looks wrong (too short or no build step)" >&2
    exit 3
  fi
done

# ARG names whose default values feed the key. Keep in sync with spec §2.2 / §3.4.2.
arg_re='^ARG (GOLANG_IMAGE|ALPINE_IMAGE|CROWDSEC_VERSION|EXPR_LANG_VERSION|XNET_VERSION|XCRYPTO_VERSION|XMOD_VERSION|KLAUSPOST_COMPRESS_VERSION|JSONPARSER_VERSION|GRPC_VERSION|CADDY_VERSION|CADDY_PATCH_SCENARIO|CADDY_SECURITY_VERSION|CORAZA_CADDY_VERSION|CADDY_GEOIP2_VERSION|CADDY_RATELIMIT_VERSION|CADDY_DNS_CLOUDFLARE_VERSION|CADDY_DNS_ROUTE53_VERSION|CADDY_DNS_DIGITALOCEAN_VERSION|CADDY_DNS_GOOGLECLOUDDNS_VERSION|CADDY_DNS_AZURE_VERSION|CADDY_DNS_NAMECHEAP_VERSION|CADDY_DNS_GODADDY_VERSION|CADDY_DNS_HETZNER_VERSION|CADDY_DNS_VULTR_VERSION|CADDY_DNS_DNSIMPLE_VERSION|CADDY_DNS_OVH_VERSION|CADDY_DNS_GANDI_VERSION|CADDY_DNS_LINODE_VERSION|CADDY_DNS_PORKBUN_VERSION|CADDY_DNS_NETLIFY_VERSION|CADDY_DNS_DESEC_VERSION|CADDY_DNS_SCALEWAY_VERSION|CADDY_DNS_DUCKDNS_VERSION|CADDY_DNS_DNSMADEEASY_VERSION|CADDY_DNS_NAMEDOTCOM_VERSION|CADDY_DNS_NAMESILO_VERSION|CADDY_DNS_RFC2136_VERSION|CADDY_DNS_POWERDNS_VERSION|CADDY_DNS_INWX_VERSION|CADDY_DNS_LOOPIA_VERSION|CADDY_DNS_BUNNY_VERSION|CADDY_DNS_VERCEL_VERSION|LIBDNS_NAMEDOTCOM_VERSION|LIBDNS_VERCEL_VERSION|CADDY_DNS_DNSIMPLE_GO_VERSION|MUSL_VERSION|ZLIB_VERSION|BUSYBOX_VERSION)='

key="$(
  {
    echo "schema=$SCHEMA_VERSION"
    printf '%s\n' "$caddy_stage"
    printf '%s\n' "$crowdsec_stage"
    printf '%s\n' "$runtime_stage"
    cat "$strip_script"
    grep -E "$arg_re" "$df"
    grep -E 'tonistiigi/xx:' "$df"
  } | sha256sum | cut -c1-16
)"

printf 'caddy-crowdsec-%s\n' "$key"
