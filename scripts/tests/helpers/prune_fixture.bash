# Shared fixture for the prune-*.sh bats tests.
#
# Puts a stub `curl` first on PATH. The stub answers from a routes file
# ($PF_DIR/routes), one rule per line:  METHOD|URL glob|HTTP status|body file
# The first matching rule wins; no match answers 404. A status written as
# "401x1" answers that status for the first N matching calls, then the rule is
# skipped so a later rule can answer (e.g. an expired token that works on retry). Every call is appended to
# $PF_DIR/calls as "METHOD URL" so tests can assert what was (not) deleted.

pf_setup() {
  PF_ROOT="$(cd "$BATS_TEST_DIRNAME/../.." && pwd)"
  export PF_ROOT
  PF_DIR="$(mktemp -d)"
  mkdir -p "$PF_DIR/bin" "$PF_DIR/work"
  : > "$PF_DIR/routes"
  : > "$PF_DIR/calls"
  : > "$PF_DIR/auth"
  cat > "$PF_DIR/bin/curl" <<'STUB'
#!/usr/bin/env bash
method=GET out="" write="" url="" bearer=""
while (( $# )); do
  case "$1" in
    -X) method="$2"; shift 2 ;;
    -o) out="$2"; shift 2 ;;
    -w) write="$2"; shift 2 ;;
    -H) [[ "$2" == "Authorization: Bearer "* ]] && bearer="${2#Authorization: Bearer }"; shift 2 ;;
    --data-binary|-d) shift 2 ;;
    -*) shift ;;
    *) url="$1"; shift ;;
  esac
done
echo "$method $url" >> "$PF_DIR/calls"
# Bearer tokens are recorded per request so tests can check which credential was used.
[[ -n "$bearer" ]] && echo "$url $bearer" >> "$PF_DIR/auth"
code=404 body='{"message":"no route"}'
n=0
while IFS='|' read -r m glob c f; do
  n=$((n + 1))
  [[ -z "$m" ]] && continue
  # shellcheck disable=SC2053
  if [[ "$m" == "$method" && "$url" == $glob ]]; then
    if [[ "$c" == *x* ]]; then
      hits=$(cat "$PF_DIR/hits.$n" 2>/dev/null || echo 0)
      if (( hits >= ${c#*x} )); then continue; fi
      echo $((hits + 1)) > "$PF_DIR/hits.$n"
      c="${c%x*}"
    fi
    code="$c"
    if [[ -n "$f" ]]; then body=$(cat "$f"); else body=''; fi
    break
  fi
done < "$PF_DIR/routes"
if [[ -n "$out" ]]; then
  printf '%s' "$body" > "$out"
  [[ "$write" == *http_code* ]] && printf '%s' "$code"
else
  printf '%s' "$body"
fi
exit 0
STUB
  chmod +x "$PF_DIR/bin/curl"
  export PF_DIR
  export PATH="$PF_DIR/bin:$PATH"
  cd "$PF_DIR/work" || return 1
}

pf_teardown() { rm -rf "$PF_DIR"; }

# pf_route METHOD GLOB CODE [BODY]
pf_route() {
  local body_file=""
  if [[ -n "${4:-}" ]]; then
    body_file="$PF_DIR/body.$RANDOM$RANDOM"
    printf '%s' "$4" > "$body_file"
  fi
  printf '%s|%s|%s|%s\n' "$1" "$2" "$3" "$body_file" >> "$PF_DIR/routes"
}

pf_iso_days_ago() { date -u -d "$1 days ago" +%Y-%m-%dT%H:%M:%SZ; }

# Docker Hub tags page from lines "name days_ago digest" (digest "-" omits it). Arguments:
# "more" TOTAL marks a page followed by another (next is a URL, count is the whole listing's
# TOTAL); the default is the last page (next is null, count is this page's length).
pf_dockerhub_digest_tags_json() {
  local name days digest next='null' total=""
  if [[ "${1:-}" == more ]]; then
    next='"https://hub.docker.com/v2/repositories/u/charon/tags?page=2&page_size=100"'
    total="${2:-}"
  fi
  while read -r name days digest; do
    [[ -z "$name" ]] && continue
    jq -n --arg n "$name" --arg d "$(pf_iso_days_ago "$days")" --arg g "$digest" \
      '($g != "-") as $has | {name:$n,last_updated:$d,digest:(if $has then $g else null end),
        images:[{size:1000,digest:(if $has then $g else null end)}]}'
  done | jq -s --argjson next "$next" --arg total "$total" \
    '{count: (if $total == "" then length else ($total | tonumber) end), next: $next, previous: null, results: .}'
}

# Docker Hub tags page from lines "name days_ago".
pf_dockerhub_tags_json() {
  local name days
  while read -r name days; do
    [[ -z "$name" ]] && continue
    jq -n --arg n "$name" --arg d "$(pf_iso_days_ago "$days")" \
      '{name:$n,last_updated:$d,images:[{size:1000}]}'
  done | jq -s '{count: length, next: null, previous: null, results: .}'
}

# pf_dg N: the manifest digest of GHCR version N in fixtures (sha256:<64 hex>).
pf_dg() { printf 'sha256:%064x' "$1"; }

# pf_digest_tag DIGEST: the OCI referrer fallback tag for a digest (sha256:<hex> -> sha256-<hex>).
pf_digest_tag() { echo "${1/:/-}"; }

# GHCR versions page from lines "id days_ago tag,tag" (tags may be empty).
# Each version's digest is pf_dg <id>, which is what GHCR reports in "name".
pf_ghcr_versions_json() {
  local id days tags
  while read -r id days tags; do
    [[ -z "$id" ]] && continue
    jq -n --argjson id "$id" --arg d "$(pf_iso_days_ago "$days")" --arg t "${tags:-}" \
      --arg name "$(pf_dg "$id")" \
      '{id:$id,name:$name,created_at:$d,metadata:{container:{tags:($t|split(",")|map(select(length>0)))}}}'
  done | jq -s '.'
}

# pf_index_json DIGEST...: an OCI image index listing the given manifest digests.
pf_index_json() {
  printf '%s\n' "$@" | jq -R . | jq -s \
    '{schemaVersion:2,mediaType:"application/vnd.oci.image.index.v1+json",manifests:map({digest:.,mediaType:"application/vnd.oci.image.manifest.v1+json"})}'
}

# pf_image_json: a minimal image manifest (no child manifests).
pf_image_json() {
  echo '{"schemaVersion":2,"mediaType":"application/vnd.oci.image.manifest.v1+json","config":{},"layers":[]}'
}

pf_deleted() { grep -c '^DELETE ' "$PF_DIR/calls" || true; }

# pf_deleted_id ID / pf_deleted_tag TAG: how many DELETEs hit a GHCR version id or Docker Hub tag.
# Use these in assertions (`[ "$(pf_deleted_id 2)" -eq 0 ]`); a leading `!` does not fail a bats test.
pf_deleted_id() { grep -c "^DELETE .*/versions/$1\$" "$PF_DIR/calls" || true; }
pf_deleted_tag() { grep -c "^DELETE .*/tags/$1/\$" "$PF_DIR/calls" || true; }

# pf_reset_routes: drops every route so a test can declare its own registry state.
pf_reset_routes() { : > "$PF_DIR/routes"; }
