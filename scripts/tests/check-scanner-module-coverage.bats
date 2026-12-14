#!/usr/bin/env bats
#
# Covers scripts/ci/check-scanner-module-coverage.sh against synthetic repo
# trees. Each test builds a minimal tree (go.work, CI workflow, Makefile,
# scanner scripts, go.mod files) under TREE and breaks exactly one invariant.

setup() {
  REPO_ROOT="$(cd "$BATS_TEST_DIRNAME/../.." && pwd)"
  SCRIPT_UNDER_TEST="$REPO_ROOT/scripts/ci/check-scanner-module-coverage.sh"

  TREE="$(mktemp -d)"
  build_passing_tree "$TREE"
}

teardown() {
  rm -rf "$TREE"
}

# golangci_step <module>: a CI golangci-lint step pointing at <module>.
golangci_step() {
  cat <<EOF
      - name: Run golangci-lint ($1)
        uses: step-security/golangci-lint-action@2697867e9c204558ca23d0decdd0039dc21f2b93 # v9.3.0
        with:
          version: v2.15.0
          working-directory: $1
          args: --timeout=10m

EOF
}

# build_passing_tree <dir>: every module covered by every scanner.
build_passing_tree() {
  local dir="$1"
  mkdir -p "$dir/.github/workflows" "$dir/scripts/pre-commit-hooks" "$dir/scripts/lib" \
    "$dir/backend" "$dir/agent" "$dir/plugins/powerdns"

  printf 'go 1.27.5\n\nuse (\n\t./agent\n\t./backend\n\t./plugins/powerdns\n)\n' >"$dir/go.work"

  {
    echo "name: quality"
    echo "jobs:"
    echo "  backend-quality:"
    echo "    steps:"
    golangci_step backend
    golangci_step agent
    golangci_step plugins/powerdns
  } >"$dir/.github/workflows/quality-checks.yml"

  cat >"$dir/Makefile" <<'EOF'
lint-backend:
	docker run --rm -v $(PWD):/app -w /app/backend golangci/golangci-lint:v2.15.0 golangci-lint run ./...

lint-agent:
	docker run --rm -v $(PWD):/app -w /app/agent golangci/golangci-lint:v2.15.0 golangci-lint run ./...

lint-plugins:
	docker run --rm -v $(PWD):/app -w /app/plugins/powerdns golangci/golangci-lint:v2.15.0 golangci-lint run ./...
EOF

  cat >"$dir/scripts/pre-commit-hooks/semgrep-scan.sh" <<'EOF'
#!/usr/bin/env bash
if [[ $# -gt 0 ]]; then
  TARGETS=("$@")
else
  TARGETS=(Dockerfile backend agent plugins frontend/src scripts .github/workflows)
fi
EOF

  local hook
  for hook in golangci-lint-fast.sh codeql-go-scan.sh; do
    cat >"$dir/scripts/pre-commit-hooks/$hook" <<'EOF'
#!/usr/bin/env bash
ROOT_DIR="$(git rev-parse --show-toplevel)"
# shellcheck source=../lib/go-work-modules.sh
source "$ROOT_DIR/scripts/lib/go-work-modules.sh"
EOF
  done

  printf 'module example.com/backend\n\nrequire gorm.io/gorm v1.31.2\n' >"$dir/backend/go.mod"
  printf 'module example.com/agent\n' >"$dir/agent/go.mod"
  printf 'module example.com/powerdns\n' >"$dir/plugins/powerdns/go.mod"
}

run_guard() {
  run bash "$SCRIPT_UNDER_TEST" "$TREE"
}

@test "passing tree: every module covered by every scanner exits 0" {
  run_guard
  [ "$status" -eq 0 ]
  [[ "$output" == *"Scanner module coverage check passed"* ]]
  [[ "$output" != *"::error"* ]]
}

@test "missing CI golangci-lint step for a module fails" {
  {
    echo "name: quality"
    echo "jobs:"
    echo "  backend-quality:"
    echo "    steps:"
    golangci_step backend
    golangci_step agent
  } >"$TREE/.github/workflows/quality-checks.yml"

  run_guard
  [ "$status" -eq 1 ]
  [[ "$output" == *"::error title=Scanner module coverage::"* ]]
  [[ "$output" == *"CI golangci-lint step (quality-checks.yml) does not cover plugins/powerdns"* ]]
}

@test "working-directory outside a golangci step does not count as coverage" {
  {
    echo "name: quality"
    echo "jobs:"
    echo "  backend-quality:"
    echo "    steps:"
    golangci_step backend
    golangci_step agent
    cat <<'EOF'
      - name: Build and test PowerDNS plugin
        working-directory: plugins/powerdns
        run: make plugin-powerdns

EOF
  } >"$TREE/.github/workflows/quality-checks.yml"

  run_guard
  [ "$status" -eq 1 ]
  [[ "$output" == *"does not cover plugins/powerdns"* ]]
}

@test "missing Makefile lint target for a module fails" {
  sed -i '/lint-plugins:/,$d' "$TREE/Makefile"

  run_guard
  [ "$status" -eq 1 ]
  [[ "$output" == *"Makefile lint-* target (docker -w /app/plugins/powerdns) does not cover plugins/powerdns"* ]]
}

@test "missing Semgrep default target for a module fails" {
  sed -i 's/ plugins / /' "$TREE/scripts/pre-commit-hooks/semgrep-scan.sh"

  run_guard
  [ "$status" -eq 1 ]
  [[ "$output" == *"Semgrep default TARGETS"* ]]
  [[ "$output" == *"does not cover plugins/powerdns"* ]]
}

@test "a Semgrep override assignment does not count as default coverage" {
  cat >"$TREE/scripts/pre-commit-hooks/semgrep-scan.sh" <<'EOF'
#!/usr/bin/env bash
TARGETS=("$@")
TARGETS=(Dockerfile backend agent)
EOF

  run_guard
  [ "$status" -eq 1 ]
  [[ "$output" == *"does not cover plugins/powerdns"* ]]
}

@test "non-backend module depending on gorm fails with the scan extension hint" {
  printf 'module example.com/powerdns\n\nrequire gorm.io/gorm v1.31.2\n' >"$TREE/plugins/powerdns/go.mod"

  run_guard
  [ "$status" -eq 1 ]
  [[ "$output" == *"GORM scanner does not cover plugins/powerdns"* ]]
  [[ "$output" == *"extend scripts/scan-gorm-security.sh SCAN_DIR"* ]]
}

@test "backend may depend on gorm without a GORM finding" {
  run_guard
  [ "$status" -eq 0 ]
  [[ "$output" != *"GORM scanner"* ]]
}

@test "pre-commit hook not sourcing the shared go.work list fails" {
  sed -i '/go-work-modules.sh/d' "$TREE/scripts/pre-commit-hooks/golangci-lint-fast.sh"

  run_guard
  [ "$status" -eq 1 ]
  [[ "$output" == *"scripts/pre-commit-hooks/golangci-lint-fast.sh does not cover go.work modules"* ]]
}

@test "codeql-go-scan not sourcing the shared go.work list fails" {
  sed -i '/go-work-modules.sh/d' "$TREE/scripts/pre-commit-hooks/codeql-go-scan.sh"

  run_guard
  [ "$status" -eq 1 ]
  [[ "$output" == *"scripts/pre-commit-hooks/codeql-go-scan.sh does not cover go.work modules"* ]]
}

@test "missing required file fails before any module check" {
  rm -f "$TREE/Makefile"

  run_guard
  [ "$status" -eq 1 ]
  [[ "$output" == *"Missing required file: Makefile"* ]]
}

@test "go.work with no modules fails" {
  printf 'go 1.27.5\n' >"$TREE/go.work"

  run_guard
  [ "$status" -eq 1 ]
  [[ "$output" == *"go.work lists no modules"* ]]
}

@test "--help prints usage and exits 0" {
  run bash "$SCRIPT_UNDER_TEST" --help
  [ "$status" -eq 0 ]
  [[ "$output" == *"Usage: check-scanner-module-coverage.sh"* ]]
}
