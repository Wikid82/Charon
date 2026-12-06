#!/usr/bin/env bash
# Shared go.work module list. Sourced by scripts that need every Go workspace
# module (CodeQL staging, extraction-parity baselines, the findings gate). Do
# not execute directly: it only defines functions.

# go_work_modules [root] -> prints the go.work `use` directories (no leading
# ./), one per line, sorted. Root defaults to the git repository top level.
#
# Uses `go work edit -json` when a Go toolchain and jq are available. Otherwise
# falls back to an awk parse of go.work itself, because some CI jobs (for
# example the Semgrep container) ship without Go.
go_work_modules() {
    local root="${1:-}"
    if [[ -z "$root" ]]; then
        root="$(git rev-parse --show-toplevel)"
    fi
    local gowork="$root/go.work"
    if [[ ! -f "$gowork" ]]; then
        echo "go_work_modules: no go.work at $root" >&2
        return 1
    fi

    if command -v go >/dev/null 2>&1 && command -v jq >/dev/null 2>&1; then
        go work edit -json "$gowork" | jq -r '.Use[].DiskPath | ltrimstr("./")' | sort
        return
    fi

    # Fallback: handles both `use ( ... )` blocks and single-line `use ./x`
    # directives, strips trailing // comments, quotes and surrounding blanks.
    awk '
        function emit(s) {
            sub(/\/\/.*$/, "", s)
            gsub(/"/, "", s)
            gsub(/^[ \t]+|[ \t]+$/, "", s)
            if (s != "") {
                sub(/^\.\//, "", s)
                print s
            }
        }
        /^[ \t]*use[ \t]*\([ \t]*(\/\/.*)?$/ { inblock = 1; next }
        inblock && /^[ \t]*\)/ { inblock = 0; next }
        inblock { emit($0); next }
        /^[ \t]*use[ \t]+/ {
            line = $0
            sub(/^[ \t]*use[ \t]+/, "", line)
            emit(line)
        }
    ' "$gowork" | sort
}
