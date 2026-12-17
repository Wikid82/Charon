#!/usr/bin/env bash
# Helpers for .github/workflows/release-assets.yml (#2147): version and identity
# checks, polling for the image and its SBOM attestation, SBOM selection, release
# state and stuck-draft detection. Each subcommand prints its result to stdout and
# reports problems on stderr.
#
# Subcommands:
#   check-version <X.Y.Z>
#   asset-names --version <X.Y.Z>
#   expected-identity --mode publish|dry-run --repo <owner/name> --ref <ref>
#   wait-for-image --version <X.Y.Z> --out-dir <dir>
#   pick-sbom                       (attestation JSON on stdin)
#   lookup-release --version <X.Y.Z> --out <file>
#   release-state --version <X.Y.Z> [--file <json>]   (no file, or an empty one, means no release)
#   stale-drafts [--now <epoch>] [--max-age <seconds>]   (gh release list JSON on stdin)
#   retry --attempts <N> --delay <seconds> -- <command...>
#
# Exit status: 0 success, 1 failure (timeout, missing data, invalid release state),
# 2 usage or guard error. Seams for tests: RELEASE_ASSETS_INTERVAL (60),
# RELEASE_ASSETS_ATTEMPTS (90), RELEASE_ASSETS_LOOKUP_ATTEMPTS (5),
# RELEASE_ASSETS_RETRY_DELAY (10).
set -euo pipefail

readonly UPSTREAM_REPO="StyxWorks/charon"
readonly IMAGE="ghcr.io/styxworks/charon"
readonly SIGNER_WORKFLOW="StyxWorks/charon/.github/workflows/docker-build.yml"
readonly PUBLISH_IDENTITY="https://github.com/StyxWorks/charon/.github/workflows/release-assets.yml@refs/heads/main"
readonly PREDICATE_TYPE="https://cyclonedx.org/bom"
readonly VERSION_RE='^[0-9]+\.[0-9]+\.[0-9]+$'
readonly DIGEST_RE='^sha256:[0-9a-f]{64}$'
readonly DEFAULT_MAX_DRAFT_AGE=7200

RELEASE_ASSETS_INTERVAL="${RELEASE_ASSETS_INTERVAL:-60}"
RELEASE_ASSETS_ATTEMPTS="${RELEASE_ASSETS_ATTEMPTS:-90}"
RELEASE_ASSETS_LOOKUP_ATTEMPTS="${RELEASE_ASSETS_LOOKUP_ATTEMPTS:-5}"
RELEASE_ASSETS_RETRY_DELAY="${RELEASE_ASSETS_RETRY_DELAY:-10}"

die_usage() {
  echo "release-assets: $*" >&2
  exit 2
}

fail() {
  echo "release-assets: $*" >&2
  exit 1
}

# Names of the two release assets for a version. The bundle name follows the
# Cosign v3 convention of appending .sigstore.json to the blob name.
sbom_name() { printf 'charon-%s-sbom.cyclonedx.json\n' "$1"; }
bundle_name() { printf 'charon-%s-sbom.cyclonedx.json.sigstore.json\n' "$1"; }

require_version() {
  [[ "$1" =~ $VERSION_RE ]] || die_usage "version must be X.Y.Z: ${1:-<empty>}"
}

# parse_flags <allowed flag>... -- "$@": fills FLAGS. Unknown, repeated or
# value-less flags are usage errors.
declare -A FLAGS=()
parse_flags() {
  FLAGS=()
  local -a allowed=()
  while (( $# > 0 )) && [[ "$1" != -- ]]; do
    allowed+=("$1")
    shift
  done
  if (( $# > 0 )); then
    shift
  fi
  while (( $# > 0 )); do
    local flag="$1" known=0 allowed_flag
    [[ "$flag" == --* ]] || die_usage "unexpected argument: ${flag}"
    (( $# >= 2 )) || die_usage "missing value for ${flag}"
    for allowed_flag in "${allowed[@]}"; do
      if [[ "$allowed_flag" == "$flag" ]]; then
        known=1
      fi
    done
    (( known )) || die_usage "unknown flag: ${flag}"
    [[ -z "${FLAGS[$flag]+set}" ]] || die_usage "flag given twice: ${flag}"
    FLAGS["$flag"]="$2"
    shift 2
  done
}

cmd_check_version() {
  require_version "${1:-}"
  echo "$1"
}

# Publish mode is only ever the hard-coded identity, and only from main. A dry
# run signs as whichever release-assets.yml ref it runs from.
cmd_expected_identity() {
  parse_flags --mode --repo --ref -- "$@"
  local mode="${FLAGS[--mode]:-}" repo="${FLAGS[--repo]:-}" ref="${FLAGS[--ref]:-}"
  case "$mode" in
    publish)
      [[ "$ref" == refs/heads/main ]] || die_usage "publish mode requires refs/heads/main, got: ${ref:-<empty>}"
      echo "$PUBLISH_IDENTITY"
      ;;
    dry-run)
      [[ -n "$repo" && -n "$ref" ]] || die_usage "dry-run needs --repo and --ref"
      echo "https://github.com/${repo}/.github/workflows/release-assets.yml@${ref}"
      ;;
    *) die_usage "--mode must be publish or dry-run" ;;
  esac
}

# Polls until the image tag resolves to a digest AND GitHub holds the SBOM
# attestation that docker-build.yml produced for that digest. docker-build pushes
# the tag before it attests, so the attestation is what proves the image is complete.
cmd_wait_for_image() {
  parse_flags --version --out-dir -- "$@"
  local version="${FLAGS[--version]:-}" out_dir="${FLAGS[--out-dir]:-}"
  require_version "$version"
  [[ -n "$out_dir" ]] || die_usage "--out-dir is required"
  mkdir -p "$out_dir"

  local attempt digest
  for (( attempt = 1; attempt <= RELEASE_ASSETS_ATTEMPTS; attempt++ )); do
    digest="$(docker buildx imagetools inspect "${IMAGE}:${version}" --format '{{json .Manifest}}' 2>/dev/null \
      | jq -r '.digest // empty' 2>/dev/null || true)"
    if [[ "$digest" =~ $DIGEST_RE ]] \
      && gh attestation verify "oci://${IMAGE}@${digest}" --repo "$UPSTREAM_REPO" \
        --signer-workflow "$SIGNER_WORKFLOW" --source-ref refs/heads/main \
        --predicate-type "$PREDICATE_TYPE" --format json > "${out_dir}/attestations.json" 2>/dev/null \
      && jq -e 'type == "array" and length > 0' "${out_dir}/attestations.json" >/dev/null 2>&1; then
      printf '%s\n' "$digest" > "${out_dir}/digest.txt"
      echo "image ${IMAGE}:${version} is ${digest} with an SBOM attestation"
      return 0
    fi
    if (( attempt < RELEASE_ASSETS_ATTEMPTS )); then
      sleep "$RELEASE_ASSETS_INTERVAL"
    fi
  done
  fail "image ${IMAGE}:${version} or its SBOM attestation not found after ${RELEASE_ASSETS_ATTEMPTS} polls; check the docker-build run for this release commit, then dispatch release-assets.yml from main with version=${version} mode=publish"
}

# Prints the SBOM asset name, then its Sigstore bundle name, one per line.
cmd_asset_names() {
  parse_flags --version -- "$@"
  local version="${FLAGS[--version]:-}"
  require_version "$version"
  sbom_name "$version"
  bundle_name "$version"
}

# Chooses the newest CycloneDX SBOM from the attestations, and prints it.
cmd_pick_sbom() {
  local sbom
  sbom="$(jq -c 'max_by(.verificationResult.statement.predicate.metadata.timestamp) | .verificationResult.statement.predicate' 2>/dev/null || true)"
  if [[ -z "$sbom" || "$sbom" == null ]]; then
    fail "no SBOM attestation found in the input"
  fi
  if ! jq -e 'type == "object" and .bomFormat == "CycloneDX" and (.components | type == "array")' <<< "$sbom" >/dev/null; then
    fail "the newest SBOM attestation is not CycloneDX JSON"
  fi
  jq . <<< "$sbom"
}

# Retries `gh release view` to absorb API lag right after a release is created.
# A release that still does not exist is written as an empty file (absent).
cmd_lookup_release() {
  parse_flags --version --out -- "$@"
  local version="${FLAGS[--version]:-}" out="${FLAGS[--out]:-}"
  require_version "$version"
  [[ -n "$out" ]] || die_usage "--out is required"

  local attempt err="$out.err"
  for (( attempt = 1; attempt <= RELEASE_ASSETS_LOOKUP_ATTEMPTS; attempt++ )); do
    if gh release view "v${version}" --json isDraft,isImmutable,assets,databaseId > "$out" 2> "$err"; then
      return 0
    fi
    if (( attempt < RELEASE_ASSETS_LOOKUP_ATTEMPTS )); then
      sleep "$RELEASE_ASSETS_RETRY_DELAY"
    fi
  done
  if grep -qi 'not found' "$err"; then
    : > "$out"
    return 0
  fi
  cat "$err" >&2
  fail "could not read release v${version}"
}

# Prints one word: absent, draft, complete (published with both assets) or
# incomplete (published without them, which is immutable and cannot be repaired).
cmd_release_state() {
  parse_flags --version --file -- "$@"
  local version="${FLAGS[--version]:-}" file="${FLAGS[--file]:-}"
  require_version "$version"
  if [[ -z "$file" || ! -s "$file" ]]; then
    echo absent
    return 0
  fi
  if [[ "$(jq -r '.isDraft' "$file")" == true ]]; then
    echo draft
    return 0
  fi
  if jq -e --arg sbom "$(sbom_name "$version")" --arg bundle "$(bundle_name "$version")" \
      '[.assets[].name] | contains([$sbom, $bundle])' "$file" >/dev/null; then
    echo complete
  else
    echo incomplete
  fi
}

# Lists published-or-draft releases that are still drafts after the max age.
# Prints a ::error:: line with the recovery dispatch for each one, and exits 1
# if any were found.
cmd_stale_drafts() {
  parse_flags --now --max-age -- "$@"
  local now="${FLAGS[--now]:-$(date +%s)}" max_age="${FLAGS[--max-age]:-$DEFAULT_MAX_DRAFT_AGE}"
  [[ "$now" =~ ^[0-9]+$ && "$max_age" =~ ^[0-9]+$ ]] || die_usage "--now and --max-age must be integers"

  local cutoff=$(( now - max_age )) tag found=0
  while IFS= read -r tag; do
    [[ -n "$tag" ]] || continue
    found=1
    local version="${tag#v}"
    echo "::error::Draft ${tag} is older than $(( max_age / 3600 )) h. Recover with: gh workflow run release-assets.yml --ref main -f version=${version} -f mode=publish"
  done < <(jq -r --argjson cutoff "$cutoff" \
    '.[] | select(.isDraft == true) | select((.createdAt | fromdateiso8601) < $cutoff) | .tagName')
  if (( found )); then
    fail "stale release drafts found"
  fi
  echo "no stale release drafts"
}

# retry --attempts N --delay S -- <command...>: runs the command until it succeeds, at most N
# times, waiting S seconds between tries. Used for the release attestation, which can
# appear shortly after publish.
cmd_retry() {
  local attempts="" delay=""
  while (( $# > 0 )) && [[ "$1" != -- ]]; do
    (( $# >= 2 )) || die_usage "missing value for $1"
    case "$1" in
      --attempts) attempts="$2" ;;
      --delay) delay="$2" ;;
      *) die_usage "unknown flag: $1" ;;
    esac
    shift 2
  done
  (( $# > 0 )) || die_usage "retry needs -- followed by a command"
  shift
  [[ "$attempts" =~ ^[1-9][0-9]*$ ]] || die_usage "--attempts must be a positive integer"
  [[ "$delay" =~ ^[0-9]+$ ]] || die_usage "--delay must be a non-negative integer"
  (( $# > 0 )) || die_usage "missing command after --"

  local attempt
  for (( attempt = 1; attempt <= attempts; attempt++ )); do
    if "$@"; then
      return 0
    fi
    if (( attempt < attempts )); then
      echo "attempt ${attempt}/${attempts} failed; retrying in ${delay}s" >&2
      sleep "$delay"
    fi
  done
  fail "command failed after ${attempts} attempts: $*"
}

main() {
  (( $# > 0 )) || die_usage "usage: release-assets.sh <check-version|asset-names|expected-identity|wait-for-image|pick-sbom|lookup-release|release-state|stale-drafts|retry> [flags]"
  local subcommand="$1"
  shift
  case "$subcommand" in
    check-version) cmd_check_version "$@" ;;
    asset-names) cmd_asset_names "$@" ;;
    expected-identity) cmd_expected_identity "$@" ;;
    wait-for-image) cmd_wait_for_image "$@" ;;
    pick-sbom) cmd_pick_sbom "$@" ;;
    lookup-release) cmd_lookup_release "$@" ;;
    release-state) cmd_release_state "$@" ;;
    stale-drafts) cmd_stale_drafts "$@" ;;
    retry) cmd_retry "$@" ;;
    *) die_usage "unknown subcommand: ${subcommand}" ;;
  esac
}

main "$@"
