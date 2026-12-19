#!/bin/bash
#
# Usage: charon_dep_update.sh [go|npm|docs|all]
#   go   - bash scripts/deps/charon_dep_update.sh go
#   npm  - bash scripts/deps/charon_dep_update.sh npm
#   docs - bash scripts/deps/charon_dep_update.sh docs (docs-site Zensical requirements)
#   all  - update everything (default)
# Run from the repo root; the script resolves its own location.

set -euo pipefail

REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
PHASE="${1:-all}"

case "$PHASE" in
    go|npm|docs|all) ;;
    *)
        echo "Usage: $0 [go|npm|docs|all]" >&2
        exit 1
        ;;
esac

# ---------------------------------------------------------------------------
# Go modules
# ---------------------------------------------------------------------------

update_go() {
    GOPATH_BIN="$(go env GOPATH)/bin"
    export PATH="$GOPATH_BIN:$PATH"
    command -v govulncheck >/dev/null || go install golang.org/x/vuln/cmd/govulncheck@latest

    GO_MODULES=(
        "$REPO_ROOT/backend"
        "$REPO_ROOT/agent"
        "$REPO_ROOT/plugins/powerdns"
    )

    for MODULE in "${GO_MODULES[@]}"; do
        echo "============================================================================"
        echo "Updating: $MODULE"
        echo "============================================================================"

        cd "$MODULE" || exit 1

        # Update go/toolchain directives so Renovate's golang updates have nothing to do
        go get go@latest toolchain@latest
        # -t includes test-only dependencies, which Renovate also tracks
        go get -u -t ./...
        go mod tidy
        go mod verify

        # Always (re)install after the toolchain bump above, not just when missing:
        # a staticcheck/govulncheck binary built with the old toolchain can fail to
        # parse export data from a newer one (e.g. "export data version N is greater
        # than maximum supported version"). Installing here picks up the just-bumped
        # go directive so the tool is built with a matching toolchain.
        go install honnef.co/go/tools/cmd/staticcheck@latest
        go install golang.org/x/vuln/cmd/govulncheck@latest

        go vet ./...
        go build ./...
        go test ./...
        govulncheck ./...

        echo "Done: $MODULE"
    done

    cd "$REPO_ROOT" || exit 1
    go work sync

    echo ""
    echo "All Go module dependencies updated successfully."
}

# ---------------------------------------------------------------------------
# npm modules
# ---------------------------------------------------------------------------

# Refuses to run if any git worktree's node_modules (root or frontend) is a
# symlink pointing outside that worktree's own tree. A dev agent working in a
# worktree has been observed to symlink its frontend/node_modules to this
# checkout's real one, to reuse already-installed packages instead of running
# its own `npm install`. The `rm -rf node_modules` below then deletes *through*
# that symlink, wiping the target directory's real contents (this checkout's
# packages) while npm reifies a fresh, independent node_modules back in the
# worktree — silently corrupting whichever checkout the packages were still
# needed in. Catch that up front instead of letting `rm -rf` follow a stale
# symlink into another worktree's install.
check_no_foreign_node_modules_symlinks() {
    local worktree_path sub nm_path target
    while IFS= read -r worktree_path; do
        [ -z "$worktree_path" ] && continue
        for sub in "" "frontend"; do
            nm_path="$worktree_path${sub:+/$sub}/node_modules"
            [ -L "$nm_path" ] || continue
            target="$(cd "$(dirname "$nm_path")" && readlink -f "$(basename "$nm_path")" 2>/dev/null || true)"
            case "$target" in
                "$worktree_path"/*) continue ;;  # symlink stays inside its own worktree; fine
            esac
            echo "ERROR: $nm_path is a symlink to $target, outside its own worktree ($worktree_path)." >&2
            echo "Running this script would 'rm -rf' through it and corrupt that target." >&2
            echo "Fix it first: remove the symlink and run a real 'npm install' in $worktree_path instead." >&2
            exit 1
        done
    done < <(git -C "$REPO_ROOT" worktree list --porcelain | awk '/^worktree /{print $2}')
}

update_npm() {
    check_no_foreign_node_modules_symlinks

    echo "============================================================================"
    echo "Updating Global npm Environment"
    echo "============================================================================"

    echo "Current local versions (npm / npx):"
    npm -v && npx -v

    echo "Latest available npm version on registry: "
    npm view npm version

    echo "Installing latest global npm..."
    npm install -g npm@latest
    echo ""

# The global prefix's bin dir can sit behind the Node manager's bundled npm
# on PATH (fnm/nvm), so the upgrade above would be invisible. Put it first.
NPM_GLOBAL_BIN="$(npm prefix -g)/bin"
export PATH="$NPM_GLOBAL_BIN:$PATH"
hash -r
echo "Now using npm $(npm -v) ($(command -v npm))"

    export PATH="/usr/share/nodejs/corepack/shims:$PATH"

    NPM_MODULES=(
        "$REPO_ROOT"
        "$REPO_ROOT/frontend"
    )

    for MODULE in "${NPM_MODULES[@]}"; do
        echo "============================================================================"
        echo "Updating: $MODULE"
        echo "============================================================================"

        cd "$MODULE" || exit 1

        # Update prod, dev, optional, peer, and packageManager dependencies.
        # Exclude typescript: it aliases @typescript/typescript6, the API that
        # typescript-eslint imports until it supports TS 7. TS 7 itself (tsc) is
        # the @typescript/native alias, which is deliberately still updated.
        # Exclude @types/eslint-plugin-jsx-a11y: 6.10.1+ regressed to a real
        # eslint@^9 dependency (vs. the types-only @types/eslint@* in 6.10.0),
        # reintroducing GHSA-mh99-v99m-4gvg (brace-expansion DoS). Keep
        # exact-pinned to 6.10.0 until upstream ships a fixed release.
        npx --yes npm-check-updates -u --reject typescript,@types/eslint-plugin-jsx-a11y

        # Also update flat (string-valued) entries in the "overrides" section.
        # npm-check-updates excludes "overrides" from its default --dep list, so
        # packages declared there (e.g. smol-toml, js-yaml, markdown-it) are
        # silently skipped without this extra pass.
        #
        # The frontend package.json contains nested object overrides
        # (e.g. { "eslint-plugin-react-hooks": { "eslint": "^x.y" } }) which
        # cause ncu to crash when --dep overrides is used without a filter, and
        # it has no flat overrides left to update — so
        # there's nothing left to safely update there; skip frontend entirely.
        if [ "$MODULE" != "$REPO_ROOT/frontend" ]; then
            # Root package.json has only flat string overrides — safe to update all
            # except js-yaml, which has breaking changes in v6+; keep pinned to ^5.
            #
            # Update one package at a time: ncu throws an unhandled "Overlapping
            # edit" rejection (a known upstream bug) when --dep overrides is
            # asked to rewrite more than one entry in the same pass.
            OVERRIDE_PACKAGES="$(node -e "console.log(Object.keys(require('./package.json').overrides || {}).join('\n'))")"
            while IFS= read -r PKG; do
                [ -z "$PKG" ] && continue
                [ "$PKG" = "js-yaml" ] && continue
                if ! npx --yes npm-check-updates -u --dep overrides --filter "$PKG"; then
                    # Some override packages (observed: markdown-it) hit a
                    # reproducible ncu "Overlapping edit" crash regardless of
                    # the one-at-a-time workaround above. Fall back to a
                    # direct registry lookup, preserving the existing range
                    # prefix (^ or ~), so the update isn't lost.
                    echo "npm-check-updates crashed on override '$PKG' (known upstream bug); falling back to direct registry lookup" >&2
                    CURRENT="$(node -e "console.log(require('./package.json').overrides['$PKG'])")"
                    PREFIX="$(echo "$CURRENT" | grep -o '^[\^~]' || true)"
                    LATEST="$(npm view "$PKG" version)"
                    npm pkg set "overrides.$PKG=${PREFIX}${LATEST}"
                fi
            done <<< "$OVERRIDE_PACKAGES"
        fi

        rm -rf node_modules package-lock.json
        npm install
        npm dedupe
        npm run --if-present build
        npm run --if-present type-check
        # Both modules gate on their own audit-ci.json rather than a blanket
        # --audit-level: root's allowlist is empty today, frontend's allowlists
        # exactly one known-unfixable finding (eslint-plugin-jsx-a11y's real
        # dependency on minimatch@3.1.5 -> brace-expansion@1.1.16,
        # GHSA-mh99-v99m-4gvg — see SECURITY.md). Any other new high/critical
        # finding in either module still fails the script.
        npm run audit:ci
        npm audit fix || true
        npm outdated || true

        echo "Done: $MODULE"
    done

    echo ""
    echo "All npm dependencies updated successfully."
}

# ---------------------------------------------------------------------------
# Docs site (Zensical) requirements
# ---------------------------------------------------------------------------

update_docs() {
    DOCS_SITE="$REPO_ROOT/docs-site"
    REQUIREMENTS="$DOCS_SITE/requirements.txt"
    VENV="$DOCS_SITE/.venv"

    echo "============================================================================"
    echo "Updating: $REQUIREMENTS"
    echo "============================================================================"

    [ -d "$VENV" ] || python3 -m venv "$VENV"
    "$VENV/bin/python" -m pip install --quiet --upgrade pip

    # Rewrite each exact pin (pkg==x.y.z) to the latest release on PyPI;
    # comments and blank lines are preserved.
    while IFS= read -r LINE; do
        if [[ "$LINE" =~ ^([A-Za-z0-9._-]+)==([^[:space:]#]+) ]]; then
            PKG="${BASH_REMATCH[1]}"
            LATEST="$("$VENV/bin/python" -I -c "
import json, sys, urllib.request
with urllib.request.urlopen('https://pypi.org/pypi/' + sys.argv[1] + '/json', timeout=30) as r:
    print(json.load(r)['info']['version'])
" "$PKG")"
            echo "$PKG: ${BASH_REMATCH[2]} -> $LATEST" >&2
            echo "$PKG==$LATEST"
        else
            echo "$LINE"
        fi
    done < "$REQUIREMENTS" > "$REQUIREMENTS.new"
    mv "$REQUIREMENTS.new" "$REQUIREMENTS"

    "$VENV/bin/python" -m pip install --quiet --upgrade -r "$REQUIREMENTS"

    # Verify the site still builds with the new version (same as the docs deploy workflow).
    bash "$DOCS_SITE/scripts/sync-docs.sh"
    (cd "$DOCS_SITE" && "$VENV/bin/zensical" build --strict)

    echo ""
    echo "Docs site requirements updated successfully."
}

# ---------------------------------------------------------------------------
# Dispatch
# ---------------------------------------------------------------------------

case "$PHASE" in
    go) update_go ;;
    npm) update_npm ;;
    docs) update_docs ;;
    all) update_go && update_npm && update_docs ;;
esac
