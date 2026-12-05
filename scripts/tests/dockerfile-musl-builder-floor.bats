#!/usr/bin/env bats
#
# Regression guard: stages built FROM GOLANG_IMAGE (golang:*-alpine, Alpine 3.24 repo)
# must NOT apply the shared MUSL_VERSION floor to musl / musl-dev.
#
# MUSL_VERSION tracks the Alpine 3.25 repo (ALPINE_IMAGE branch). The golang builder
# base is on Alpine 3.24, whose repo never publishes that floor, so `xx-apk add
# "musl-dev>=${MUSL_VERSION}"` is unsatisfiable there and the build fails. Builder
# stages must install unversioned musl / musl-dev and let apk pick the newest package
# their own branch publishes. Only Alpine-3.25 stages (toolchain-runtime, final
# runtime) may enforce the floor.

setup() {
  REPO_ROOT="$(cd "$BATS_TEST_DIRNAME/../.." && pwd)"
  DF="$REPO_ROOT/Dockerfile"
  # shellcheck source=scripts/lib/dockerfile-stage.sh
  source "$REPO_ROOT/scripts/lib/dockerfile-stage.sh"
}

# Prints the name of every build stage whose FROM line references ${GOLANG_IMAGE}.
golang_stage_names() {
  awk '
    /^FROM[ \t]/ && /\$\{?GOLANG_IMAGE\}?/ {
      n = split($0, parts, /[ \t]+/)
      for (i = 1; i <= n; i++) if (toupper(parts[i]) == "AS") print parts[i + 1]
    }
  ' "$DF"
}

@test "finds the GOLANG_IMAGE builder stages (guard against a silent empty scan)" {
  run golang_stage_names
  [ "$status" -eq 0 ]
  [[ "$output" == *"gosu-builder"* ]]
  [[ "$output" == *"backend-builder"* ]]
  [[ "$output" == *"crowdsec-inline"* ]]
}

@test "no GOLANG_IMAGE stage applies a version floor or pin to musl or musl-dev" {
  local offenders=""
  local stage body
  while IFS= read -r stage; do
    [[ -n "$stage" ]] || continue
    body="$(extract_stage "$stage" "$DF")"
    # musl or musl-dev followed directly by a version operator, e.g. "musl-dev>=..." or "musl=1.2".
    if grep -Eq '(^|[^A-Za-z0-9_-])musl(-dev)?(>=|<=|>|<|=|~)' <<<"$body"; then
      offenders+="$stage "
    fi
  done < <(golang_stage_names)
  if [[ -n "$offenders" ]]; then
    echo "stages on GOLANG_IMAGE pin musl/musl-dev to a version (unsatisfiable on Alpine 3.24): $offenders" >&2
    return 1
  fi
}

@test "no GOLANG_IMAGE stage re-declares ARG MUSL_VERSION" {
  local offenders=""
  local stage body
  while IFS= read -r stage; do
    [[ -n "$stage" ]] || continue
    body="$(extract_stage "$stage" "$DF")"
    if grep -Eq '^ARG[[:space:]]+MUSL_VERSION([[:space:]]|=|$)' <<<"$body"; then
      offenders+="$stage "
    fi
  done < <(golang_stage_names)
  if [[ -n "$offenders" ]]; then
    echo "stages on GOLANG_IMAGE still declare ARG MUSL_VERSION: $offenders" >&2
    return 1
  fi
}
