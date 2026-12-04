#!/usr/bin/env bash
# shellcheck disable=SC2016 # The install hint prints shell commands, so they stay single-quoted.
# Security Sign Cosign - Execution Script
#
# This script signs Docker images or files using Cosign (Sigstore) v3.
# Supports both keyless (OIDC) and key-based signing.
#
# File signing writes a single Sigstore bundle (<file>.sigstore.json) that holds
# the signature, the signing certificate or public key, and any transparency
# log proof. Cosign v3 no longer writes separate .sig/.pem files.

set -euo pipefail

# Source helper scripts
SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
SKILLS_SCRIPTS_DIR="$(cd "${SCRIPT_DIR}/../scripts" && pwd)"

# shellcheck source=../scripts/_logging_helpers.sh
source "${SKILLS_SCRIPTS_DIR}/_logging_helpers.sh"
# shellcheck source=../scripts/_error_handling_helpers.sh
source "${SKILLS_SCRIPTS_DIR}/_error_handling_helpers.sh"
# shellcheck source=../scripts/_environment_helpers.sh
source "${SKILLS_SCRIPTS_DIR}/_environment_helpers.sh"

PROJECT_ROOT="$(cd "${SCRIPT_DIR}/../../.." && pwd)"

# Set defaults
# Pinned Cosign release (Renovate tracks this line; see renovate.json).
set_default_env "COSIGN_VERSION" "v3.1.6"
# Keyless (1) vs key-based (0) switch for this script. Cosign v3 keyless is the default
# when no --key is passed, so this only selects which branch below runs.
set_default_env "COSIGN_EXPERIMENTAL" "1"
set_default_env "COSIGN_YES" "true"

# Parse arguments
TYPE="${1:-docker}"
TARGET="${2:-}"

if [[ -z "${TARGET}" ]]; then
    log_error "Usage: security-sign-cosign <type> <target>"
    log_error "  type:   docker or file"
    log_error "  target: Docker image tag or file path"
    log_error ""
    log_error "Examples:"
    log_error "  security-sign-cosign docker charon:local"
    log_error "  security-sign-cosign file ./dist/charon-linux-amd64"
    exit 2
fi

# Validate type
case "${TYPE}" in
    docker|file)
        ;;
    *)
        log_error "Invalid type: ${TYPE}"
        log_error "Type must be 'docker' or 'file'"
        exit 2
        ;;
esac

# Check required tools
log_step "ENVIRONMENT" "Validating prerequisites"

if ! command -v cosign >/dev/null 2>&1; then
    log_error "cosign is not installed"
    log_error "Install the pinned release ${COSIGN_VERSION} (Cosign v3 is required)."
    log_error "Supported: Linux and macOS (darwin), amd64 and arm64. Run from a POSIX shell:"
    log_error "  BASE=https://github.com/sigstore/cosign/releases/download/${COSIGN_VERSION}"
    log_error '  OS=$(uname -s | tr "[:upper:]" "[:lower:]")'
    log_error '  ARCH=$(uname -m | sed -e "s/x86_64/amd64/" -e "s/aarch64/arm64/")'
    log_error '  curl -sSfLO "${BASE}/cosign-${OS}-${ARCH}"'
    log_error '  curl -sSfLO "${BASE}/cosign_checksums.txt"'
    log_error '  grep " cosign-${OS}-${ARCH}\$" cosign_checksums.txt | shasum -a 256 -c -'
    log_error '  sudo install -m 0755 "cosign-${OS}-${ARCH}" /usr/local/bin/cosign'
    exit 2
fi

# Cosign v3 writes bundles and drops the v2 --output-signature/--output-certificate
# flags, so an older cosign cannot produce the files this script reports.
COSIGN_INSTALLED_VERSION="$(cosign version 2>/dev/null | sed -n 's/^GitVersion:[[:space:]]*v\{0,1\}//p' | head -n 1 || true)"
COSIGN_INSTALLED_MAJOR="${COSIGN_INSTALLED_VERSION%%.*}"
if [[ ! "${COSIGN_INSTALLED_MAJOR}" =~ ^[0-9]+$ ]]; then
    log_warning "Could not determine the installed cosign version (pinned: ${COSIGN_VERSION})"
elif (( COSIGN_INSTALLED_MAJOR < 3 )); then
    log_error "cosign v${COSIGN_INSTALLED_VERSION} is too old; this script requires Cosign v3"
    log_error "Upgrade to the pinned release: https://github.com/sigstore/cosign/releases/tag/${COSIGN_VERSION}"
    exit 2
elif [[ "${COSIGN_INSTALLED_VERSION}" != "${COSIGN_VERSION#v}" ]]; then
    log_warning "cosign version mismatch - CI pins ${COSIGN_VERSION}, you have v${COSIGN_INSTALLED_VERSION}"
fi

if [[ "${TYPE}" == "docker" ]]; then
    if ! command -v docker >/dev/null 2>&1; then
        log_error "Docker not found - required for image signing"
        log_error "Install from: https://docs.docker.com/get-docker/"
        exit 1
    fi

    if ! docker info >/dev/null 2>&1; then
        log_error "Docker daemon is not running"
        log_error "Start Docker daemon before signing images"
        exit 1
    fi
fi

cd "${PROJECT_ROOT}"

# Determine signing mode
if [[ "${COSIGN_EXPERIMENTAL}" == "1" ]]; then
    SIGNING_MODE="keyless (GitHub OIDC)"
else
    SIGNING_MODE="key-based"

    # Validate key and password are provided for key-based signing
    if [[ -z "${COSIGN_PRIVATE_KEY:-}" ]]; then
        log_error "COSIGN_PRIVATE_KEY environment variable is required for key-based signing"
        log_error "Set COSIGN_EXPERIMENTAL=1 for keyless signing, or provide COSIGN_PRIVATE_KEY"
        exit 2
    fi
fi

log_info "Signing mode: ${SIGNING_MODE}"

# Sign based on type
case "${TYPE}" in
    docker)
        log_step "COSIGN" "Signing Docker image: ${TARGET}"

        # Verify image exists
        if ! docker image inspect "${TARGET}" >/dev/null 2>&1; then
            log_error "Docker image not found: ${TARGET}"
            log_error "Build or pull the image first"
            exit 1
        fi

        # Sign the image
        if [[ "${COSIGN_EXPERIMENTAL}" == "1" ]]; then
            # Keyless signing
            log_info "Using keyless signing (OIDC)"
            if ! cosign sign --yes "${TARGET}" 2>&1 | tee cosign-sign.log; then
                log_error "Failed to sign image with keyless mode"
                log_error "Check that you have valid GitHub OIDC credentials"
                cat cosign-sign.log >&2 || true
                rm -f cosign-sign.log
                exit 1
            fi
            rm -f cosign-sign.log
        else
            # Key-based signing
            log_info "Using key-based signing"

            # Write private key to temporary file
            TEMP_KEY=$(mktemp)
            trap 'rm -f "${TEMP_KEY}"' EXIT
            echo "${COSIGN_PRIVATE_KEY}" > "${TEMP_KEY}"

            # Sign with key
            if [[ -n "${COSIGN_PASSWORD:-}" ]]; then
                export COSIGN_PASSWORD
            fi

            if ! cosign sign --yes --key "${TEMP_KEY}" "${TARGET}" 2>&1 | tee cosign-sign.log; then
                log_error "Failed to sign image with key"
                cat cosign-sign.log >&2 || true
                rm -f cosign-sign.log
                exit 1
            fi
            rm -f cosign-sign.log
        fi

        log_success "Image signed successfully"
        log_info "Signature pushed to registry"

        # Show verification command
        if [[ "${COSIGN_EXPERIMENTAL}" == "1" ]]; then
            log_info "Verification command:"
            log_info "  cosign verify ${TARGET} \\"
            log_info "    --certificate-identity='https://github.com/USER/REPO/.github/workflows/WORKFLOW.yml@refs/heads/BRANCH' \\"
            log_info "    --certificate-oidc-issuer='https://token.actions.githubusercontent.com'"
        else
            log_info "Verification command:"
            log_info "  cosign verify ${TARGET} --key cosign.pub"
        fi
        ;;

    file)
        log_step "COSIGN" "Signing file: ${TARGET}"

        # Verify file exists
        if [[ ! -f "${TARGET}" ]]; then
            log_error "File not found: ${TARGET}"
            exit 1
        fi

        BUNDLE_FILE="${TARGET}.sigstore.json"

        # Sign the file; --bundle writes signature, certificate/public key and tlog proof
        if [[ "${COSIGN_EXPERIMENTAL}" == "1" ]]; then
            # Keyless signing
            log_info "Using keyless signing (OIDC)"
            if ! cosign sign-blob --yes \
                --bundle="${BUNDLE_FILE}" \
                "${TARGET}" 2>&1 | tee cosign-sign.log; then
                log_error "Failed to sign file with keyless mode"
                log_error "Check that you have valid GitHub OIDC credentials"
                cat cosign-sign.log >&2 || true
                rm -f cosign-sign.log
                exit 1
            fi
            rm -f cosign-sign.log

            log_success "File signed successfully"
            log_info "Bundle: ${BUNDLE_FILE}"

            # Show verification command
            log_info "Verification command:"
            log_info "  cosign verify-blob ${TARGET} \\"
            log_info "    --bundle ${BUNDLE_FILE} \\"
            log_info "    --certificate-identity='https://github.com/USER/REPO/.github/workflows/WORKFLOW.yml@refs/heads/BRANCH' \\"
            log_info "    --certificate-oidc-issuer='https://token.actions.githubusercontent.com'"
        else
            # Key-based signing
            log_info "Using key-based signing"

            # Write private key to temporary file
            TEMP_KEY=$(mktemp)
            trap 'rm -f "${TEMP_KEY}"' EXIT
            echo "${COSIGN_PRIVATE_KEY}" > "${TEMP_KEY}"

            # Sign with key
            if [[ -n "${COSIGN_PASSWORD:-}" ]]; then
                export COSIGN_PASSWORD
            fi

            if ! cosign sign-blob --yes \
                --key "${TEMP_KEY}" \
                --bundle="${BUNDLE_FILE}" \
                "${TARGET}" 2>&1 | tee cosign-sign.log; then
                log_error "Failed to sign file with key"
                cat cosign-sign.log >&2 || true
                rm -f cosign-sign.log
                exit 1
            fi
            rm -f cosign-sign.log

            log_success "File signed successfully"
            log_info "Bundle: ${BUNDLE_FILE}"

            # Show verification command
            log_info "Verification command:"
            log_info "  cosign verify-blob ${TARGET} \\"
            log_info "    --bundle ${BUNDLE_FILE} \\"
            log_info "    --key cosign.pub"
        fi
        ;;
esac

log_success "Signing complete"
exit 0
