#!/usr/bin/env bats
#
# .github/workflows/container-prune.yml regression guards that actionlint cannot catch.

setup() {
  PROJECT_ROOT="$(cd "$BATS_TEST_DIRNAME/../.." && pwd)"
  WORKFLOW="$PROJECT_ROOT/.github/workflows/container-prune.yml"
}

# GitHub Actions evaluates `cond && a || b` as a truthy-or-falsy select. A literal 0 is falsy,
# so `cond && 0 || 1` always yields 1 and the toolchain job would check out shallow.
@test "toolchain checkout uses the string '0' for fetch-depth, not a falsy literal" {
  grep -qF "fetch-depth: \${{ matrix.image == 'charon-toolchain' && '0' || '1' }}" "$WORKFLOW"
  local falsy_zero
  falsy_zero=$(grep -cE '&& 0 \|\|' "$WORKFLOW" || true)
  [ "$falsy_zero" -eq 0 ]
}

# Both prune jobs act on the styxworks namespaces. A repository-context owner would prune
# whatever owner the run happens in, and the Docker Hub job must use the StyxWorks credentials.
@test "prune jobs use the literal styxworks owner and the StyxWorks Docker Hub secrets" {
  [ "$(grep -c '^      OWNER: styxworks$' "$WORKFLOW")" -eq 2 ]
  ! grep -q 'OWNER: \${{ github.repository_owner }}' "$WORKFLOW"
  grep -qF 'DOCKERHUB_USERNAME: ${{ secrets.DOCKERHUB_STYXWORKS_USERNAME }}' "$WORKFLOW"
  grep -qF 'DOCKERHUB_TOKEN: ${{ secrets.DOCKERHUB_STYXWORKS_TOKEN }}' "$WORKFLOW"
  ! grep -q 'secrets.DOCKERHUB_TOKEN' "$WORKFLOW"
}
