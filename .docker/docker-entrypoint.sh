#!/bin/sh
set -e

# Entrypoint script to run both Caddy and Charon in a single container
# This simplifies deployment for home users

# Internal state of the hub mirror helper (cscli-hub-mirror.sh). Never taken from the environment: an
# operator-set path here would be deleted at shutdown.
unset CHARON_CSCLI_MIRROR_CONFIG CHARON_CSCLI_MIRROR_FIRST

echo "Starting Charon with integrated Caddy..."

# Child PIDs of the background processes started below. Empty until launched.
APP_PID=""
CADDY_PID=""
# PID of the startup command currently running under run_interruptible (cscli, install script).
# Empty when none is running.
STARTUP_PID=""

# Stop handling: forward stop signals to the real Charon, Caddy and any startup command, and
# wait for each to exit so Charon can run its graceful shutdown (job drain, server shutdown).
# Installed before any long-running work so `docker stop` is honoured during startup too; with
# no children running it exits immediately.
# Usage: shutdown [exit_status]. A requested stop (TERM/INT) exits 0. The wait loop passes a
# non-zero status when a child exits on its own, so the container exits non-zero.
shutdown() {
    _rc="${1:-0}"
    echo "Shutting down..."
    # Charon first, so its graceful shutdown finishes while Caddy is still proxying; then Caddy.
    if [ -n "$APP_PID" ]; then
        kill -TERM "$APP_PID" 2>/dev/null || true
        wait "$APP_PID" 2>/dev/null || true
    fi
    if [ -n "$CADDY_PID" ]; then
        kill -TERM "$CADDY_PID" 2>/dev/null || true
        wait "$CADDY_PID" 2>/dev/null || true
    fi
    if [ -n "$STARTUP_PID" ]; then
        kill -TERM "$STARTUP_PID" 2>/dev/null || true
        wait "$STARTUP_PID" 2>/dev/null || true
    fi
    # Note: CrowdSec process lifecycle is managed by backend handlers
    # The backend will handle graceful CrowdSec shutdown when the container stops
    # Remove the derived hub mirror config (a copy of the cscli settings). There is no EXIT trap, so this is the
    # only cleanup on a stop; a crash leftover is swept by the next startup.
    if command -v hub_mirror_remove >/dev/null 2>&1; then
        hub_mirror_remove
    fi
    exit "$_rc"
}

trap 'shutdown 0' TERM INT

is_root() {
    [ "$(id -u)" -eq 0 ]
}

# Print (one per line) the data files declared by installed CrowdSec hub items
# (`data: - dest_file:` entries in their YAML) that are absent from the data dir (an empty file is legitimate, e.g. an empty blocklist).
# `cscli ... inspect -o json` does not expose declared data files, so the installed item
# files under the config dir are read directly. Prints nothing when everything is present.
# Usage: list_missing_hub_data_files <config_dir> <data_dir>
list_missing_hub_data_files() {
    _cfg="$1"
    _data="$2"
    for _sub in parsers scenarios postoverflows contexts; do
        [ -d "$_cfg/$_sub" ] || continue
        find -L "$_cfg/$_sub" -type f \( -name '*.yaml' -o -name '*.yml' \) -exec grep -h 'dest_file:' {} + 2>/dev/null || true
    done | sed -e 's/^.*dest_file:[[:space:]]*//' -e 's/[[:space:]]*#.*$//' -e "s/[\"']//g" -e 's/[[:space:]]*$//' | sort -u | while IFS= read -r _file; do
        [ -n "$_file" ] || continue
        [ -e "$_data/$_file" ] || echo "$_file"
    done
}

# Start a command in the background, as the charon user when running as root, and store its PID
# in the named variable straight away (no gap between launch and assignment for a stop signal).
# Usage: start_as_charon <PID_VAR> <command> [args...]
# The `&` MUST live inside this function. Writing `run_as_charon cmd &` backgrounds a
# function call, which runs in a subshell, so `$!` would be that subshell's PID and signals
# sent to it would never reach the real process (GH #1655). Here `$!` is the job started
# directly by this shell. gosu execs its target, so that PID is the real process.
start_as_charon() {
    _pid_var="$1"
    shift
    if is_root; then
        gosu charon "$@" &
    else
        "$@" &
    fi
    eval "$_pid_var=\$!"
}

# Run a short command in the foreground as the charon user when running as root.
# Usage: run_as_charon <command> [args...]
run_as_charon() {
    if is_root; then
        gosu charon "$@"
    else
        "$@"
    fi
}

# Run a slow startup command (cscli hub update/upgrade, install script) as an interruptible
# child: a foreground command would hold off the stop trap until it finished, and `docker stop`
# would then run into its grace period. Returns the command's exit status, so callers keep their
# `if !` / `||` handling under set -e.
run_interruptible() {
    "$@" &
    STARTUP_PID=$!
    _status=0
    wait "$STARTUP_PID" || _status=$?
    STARTUP_PID=""
    return "$_status"
}

# hub mirror helper: cscli_hub (cscli with the mirror retry), hub_mirror_prepare and hub_mirror_remove.
# It needs run_interruptible, so it is sourced after it. Without the helper, cscli_hub runs cscli once, unretried,
# so the startup still works.
CS_HUB_MIRROR_HELPER=/usr/local/lib/charon/cscli-hub-mirror.sh
if [ -r "$CS_HUB_MIRROR_HELPER" ]; then
    # The helper is linted and tested on its own (scripts/cscli_hub_mirror_test.sh), so it is not followed here.
    # shellcheck source=/dev/null
    . "$CS_HUB_MIRROR_HELPER"
else
    # Same two entry points as the helper, for an image without it: every call still names the live config file.
    cscli_cfg() {
        cscli -c "${CHARON_CSCLI_CONFIG:-/etc/crowdsec/config.yaml}" "$@"
    }
    cscli_hub() {
        _budget=$1
        shift
        run_interruptible timeout "$_budget" cscli -c "${CHARON_CSCLI_CONFIG:-/etc/crowdsec/config.yaml}" "$@"
    }
fi

get_group_by_gid() {
    if command -v getent >/dev/null 2>&1; then
        getent group "$1" 2>/dev/null || true
    else
        awk -F: -v gid="$1" '$3==gid {print $0}' /etc/group 2>/dev/null || true
    fi
}

create_group_with_gid() {
    if command -v addgroup >/dev/null 2>&1; then
        addgroup -g "$1" "$2" 2>/dev/null || true
        return
    fi

    if command -v groupadd >/dev/null 2>&1; then
        groupadd -g "$1" "$2" 2>/dev/null || true
    fi
}

add_user_to_group() {
    if command -v addgroup >/dev/null 2>&1; then
        addgroup "$1" "$2" 2>/dev/null || true
        return
    fi

    if command -v usermod >/dev/null 2>&1; then
        usermod -aG "$2" "$1" 2>/dev/null || true
    fi
}

# ============================================================================
# Volume Permission Handling for Non-Root User
# ============================================================================
# When running as non-root user (charon), mounted volumes may have incorrect
# permissions. This section ensures the application can write to required paths.
# Note: This runs as the charon user, so we can only fix owned directories.

# Ensure /app/data exists and is writable (primary data volume)
if [ ! -w "/app/data" ] 2>/dev/null; then
    echo "Warning: /app/data is not writable. Please ensure volume permissions are correct."
    echo "  Run: docker run ... -v charon_data:/app/data ..."
    echo "  Or fix permissions: chown -R 1000:1000 /path/to/volume"
fi

# Ensure /config exists and is writable (Caddy config volume)
if [ ! -w "/config" ] 2>/dev/null; then
    echo "Warning: /config is not writable. Please ensure volume permissions are correct."
fi

# Create required subdirectories in writable volumes
mkdir -p /app/data/caddy 2>/dev/null || true
mkdir -p /app/data/crowdsec 2>/dev/null || true
# Operators can place a GeoLite2-Country.mmdb here to override the database bundled in /app/geoip.
mkdir -p /app/data/geoip 2>/dev/null || true
# Directory of the Caddy admin socket (CHARON_CADDY_ADMIN_API). Only the charon user may enter it.
mkdir -p /app/data/run 2>/dev/null || true

# Fix ownership for the data volume and required subdirectories when running as root.
# This handles rootless Docker environments where the host volume may be owned by the
# host user (mapped to container UID 0), making it inaccessible to the charon user.
if is_root; then
    chown charon:charon /app/data 2>/dev/null || true
    chown charon:charon /config 2>/dev/null || true
    chown -R charon:charon /app/data/caddy 2>/dev/null || true
    chown -R charon:charon /app/data/crowdsec 2>/dev/null || true
    chown -R charon:charon /app/data/geoip 2>/dev/null || true
    chown -R charon:charon /app/data/run 2>/dev/null || true
fi
# mkdir -p above and the image both create the socket directory with the default mode, so the
# 0700 that `caddy-admin prepare` applies to a new directory never takes effect; set it here.
chmod 700 /app/data/run 2>/dev/null || true
# The Caddy config dir holds rollback snapshots with provider credentials; keep it owner-only.
# Pre-existing directories keep their mode across mkdir -p, so this must run on every start.
chmod 700 /app/data/caddy 2>/dev/null || true

# ============================================================================
# Plugin Directory Permission Verification
# ============================================================================
# The PluginLoaderService requires the plugin directory to NOT be world-writable
# (mode 0002 bit must not be set). This is a security requirement to prevent
# malicious plugin injection.
PLUGINS_DIR="${CHARON_PLUGINS_DIR:-/app/plugins}"
if [ -d "$PLUGINS_DIR" ]; then
    # Check if directory is world-writable (security risk)
    # Using find -perm -0002 is more robust than stat regex - handles sticky/setgid bits correctly
    if find "$PLUGINS_DIR" -maxdepth 0 -perm -0002 -print -quit 2>/dev/null | grep -q .; then
        echo "⚠️  WARNING: Plugin directory $PLUGINS_DIR is world-writable!"
        echo "   This is a security risk - plugins could be injected by any user."
        echo "   Attempting to fix permissions (removing world-writable bit)..."
        # Use chmod o-w to only remove world-writable, preserving sticky/setgid bits
        if chmod o-w "$PLUGINS_DIR" 2>/dev/null; then
            echo "   ✓ Fixed: Plugin directory world-writable permission removed"
        else
            echo "   ✗ ERROR: Cannot fix permissions. Please run: chmod o-w $PLUGINS_DIR"
            echo "   Plugin loading may fail due to insecure permissions."
        fi
    else
        echo "✓ Plugin directory permissions OK: $PLUGINS_DIR"
    fi
else
    echo "Note: Plugin directory $PLUGINS_DIR does not exist (plugins disabled)"
fi

# ============================================================================
# Docker Socket Permission Handling
# ============================================================================
# The Docker integration feature requires access to the Docker socket.
# If the container runs as root, we can auto-align group membership with the
# socket GID. If running non-root (default), we cannot modify groups; users
# can enable Docker integration by using a compatible GID / --group-add.

if [ -S "/var/run/docker.sock" ] && is_root; then
    DOCKER_SOCK_GID=$(stat -c '%g' /var/run/docker.sock 2>/dev/null || echo "")
    if [ -n "$DOCKER_SOCK_GID" ] && [ "$DOCKER_SOCK_GID" != "0" ]; then
        # Check if a group with this GID exists
        GROUP_ENTRY=$(get_group_by_gid "$DOCKER_SOCK_GID")
        if [ -z "$GROUP_ENTRY" ]; then
            echo "Docker socket detected (gid=$DOCKER_SOCK_GID) - creating docker group and adding charon user..."
            # Create docker group with the socket's GID
            create_group_with_gid "$DOCKER_SOCK_GID" docker
            # Add charon user to the docker group
            add_user_to_group charon docker
            echo "Docker integration enabled for charon user"
        else
            # Group exists, just add charon to it
            GROUP_NAME=$(echo "$GROUP_ENTRY" | cut -d: -f1)
            echo "Docker socket detected (gid=$DOCKER_SOCK_GID, group=$GROUP_NAME) - adding charon user..."
            add_user_to_group charon "$GROUP_NAME"
            echo "Docker integration enabled for charon user"
        fi
    fi
elif [ -S "/var/run/docker.sock" ]; then
    DOCKER_SOCK_GID=$(stat -c '%g' /var/run/docker.sock 2>/dev/null || echo "unknown")
    echo "Note: Docker socket mounted (GID=$DOCKER_SOCK_GID) but container is running non-root; skipping docker.sock group setup."
    echo "      If Docker discovery is needed, add 'group_add: [\"$DOCKER_SOCK_GID\"]' to your compose service."
    if [ "$DOCKER_SOCK_GID" = "0" ]; then
        if [ "${ALLOW_DOCKER_SOCK_GID_0:-false}" != "true" ]; then
            echo "⚠️  WARNING: Docker socket GID is 0 (root group). group_add: [\"0\"] grants root-group access."
            echo "   Set ALLOW_DOCKER_SOCK_GID_0=true to acknowledge this risk."
        fi
    fi
else
    echo "Note: Docker socket not found. Docker container discovery will be unavailable."
fi

# ============================================================================
# CrowdSec Initialization
# ============================================================================
# Note: CrowdSec agent is not auto-started. Lifecycle is GUI-controlled via backend handlers.

# Initialize CrowdSec configuration if cscli is present
if command -v cscli >/dev/null; then
    echo "Initializing CrowdSec configuration..."

    # Define persistent paths
    CS_PERSIST_DIR="/app/data/crowdsec"
    CS_CONFIG_DIR="$CS_PERSIST_DIR/config"
    CS_DATA_DIR="$CS_PERSIST_DIR/data"
    CS_LOG_DIR="/var/log/crowdsec"

    # Ensure persistent directories exist (within writable volume)
    mkdir -p "$CS_CONFIG_DIR" 2>/dev/null || echo "Warning: Cannot create $CS_CONFIG_DIR"
    mkdir -p "$CS_DATA_DIR" 2>/dev/null || echo "Warning: Cannot create $CS_DATA_DIR"
    mkdir -p "$CS_PERSIST_DIR/hub_cache"

    # ============================================================================
    # CrowdSec Bouncer Key Persistence Directory
    # ============================================================================
    # Create the persistent directory for bouncer key storage.
    # This directory is inside /app/data which is volume-mounted.
    # The bouncer key will be stored at /app/data/crowdsec/bouncer_key
    echo "CrowdSec bouncer key will be stored at: $CS_PERSIST_DIR/bouncer_key"

    # Fix ownership for key directory if running as root
    if is_root; then
        chown charon:charon "$CS_PERSIST_DIR" 2>/dev/null || true
    fi

    # Log directories are created at build time with correct ownership
    # Only attempt to create if they don't exist (first run scenarios)
    mkdir -p /var/log/crowdsec 2>/dev/null || true
    mkdir -p /var/log/caddy 2>/dev/null || true

    # Initialize persistent config if key files are missing
    if [ ! -f "$CS_CONFIG_DIR/config.yaml" ]; then
        echo "Initializing persistent CrowdSec configuration..."

        # Check if .dist has content
        if [ -d "/etc/crowdsec.dist" ] && find /etc/crowdsec.dist -mindepth 1 -maxdepth 1 -print -quit 2>/dev/null | grep -q .; then
            echo "Copying config from /etc/crowdsec.dist..."
            if ! cp -r /etc/crowdsec.dist/* "$CS_CONFIG_DIR/"; then
                echo "ERROR: Failed to copy config from /etc/crowdsec.dist"
                echo "DEBUG: Contents of /etc/crowdsec.dist:"
                ls -la /etc/crowdsec.dist/
                exit 1
            fi

            # Verify critical files were copied
            if [ ! -f "$CS_CONFIG_DIR/config.yaml" ]; then
                echo "ERROR: config.yaml was not copied to $CS_CONFIG_DIR"
                echo "DEBUG: Contents of $CS_CONFIG_DIR after copy:"
                ls -la "$CS_CONFIG_DIR/"
                exit 1
            fi
            echo "✓ Successfully initialized config from .dist directory"
        elif [ -d "/etc/crowdsec" ] && [ ! -L "/etc/crowdsec" ] && find /etc/crowdsec -mindepth 1 -maxdepth 1 -print -quit 2>/dev/null | grep -q .; then
            echo "Copying config from /etc/crowdsec (fallback)..."
            if ! cp -r /etc/crowdsec/* "$CS_CONFIG_DIR/"; then
                echo "ERROR: Failed to copy config from /etc/crowdsec (fallback)"
                exit 1
            fi
            echo "✓ Successfully initialized config from /etc/crowdsec"
        else
            echo "ERROR: No config source found!"
            echo "DEBUG: /etc/crowdsec.dist contents:"
            ls -la /etc/crowdsec.dist/ 2>/dev/null || echo "  (directory not found or empty)"
            echo "DEBUG: /etc/crowdsec contents:"
            ls -la /etc/crowdsec 2>/dev/null || echo "  (directory not found or empty)"
            exit 1
        fi
    else
        echo "✓ Persistent config already exists: $CS_CONFIG_DIR/config.yaml"
    fi

    # Every cscli call below names this file with -c (the persistent file, not the symlink, so the flag names the
    # file the entrypoint just initialised). Assigned unconditionally: a value from the environment is never trusted.
    CHARON_CSCLI_CONFIG="$CS_CONFIG_DIR/config.yaml"
    export CHARON_CSCLI_CONFIG

    # Verify symlink exists (created at build time)
    # Note: Symlink is created in Dockerfile as root before switching to non-root user
    # Non-root users cannot create symlinks in /etc, so this must be done at build time
    if [ -L "/etc/crowdsec" ]; then
        echo "CrowdSec config symlink verified: /etc/crowdsec -> $CS_CONFIG_DIR"

        # Verify the symlink target is accessible and has config.yaml
        if [ ! -f "/etc/crowdsec/config.yaml" ]; then
            echo "ERROR: /etc/crowdsec/config.yaml is not accessible via symlink"
            echo "DEBUG: Symlink target verification:"
            ls -la /etc/crowdsec 2>/dev/null || echo "  (symlink broken or missing)"
            echo "DEBUG: Directory contents:"
            find "$CS_CONFIG_DIR" -mindepth 1 -maxdepth 1 -exec ls -ld {} + 2>/dev/null | head -10 || echo "  (directory not found)"
            exit 1
        fi
        echo "✓ /etc/crowdsec/config.yaml is accessible via symlink"
    else
        echo "ERROR: /etc/crowdsec symlink not found"
        echo "Expected: /etc/crowdsec -> /app/data/crowdsec/config"
        echo "This indicates a critical build-time issue. Symlink must be created at build time as root."
        echo "DEBUG: Directory check:"
        find /etc -mindepth 1 -maxdepth 1 -name '*crowdsec*' -exec ls -ld {} \; 2>/dev/null || echo "  (no crowdsec entry found)"
        exit 1
    fi

    # Create/update acquisition config for Caddy logs
    if [ ! -f "/etc/crowdsec/acquis.yaml" ] || [ ! -s "/etc/crowdsec/acquis.yaml" ]; then
        echo "Creating acquisition configuration for Caddy logs..."
        cat > /etc/crowdsec/acquis.yaml << 'ACQUIS_EOF'
# Caddy access logs acquisition
# CrowdSec will monitor these files for security events
source: file
filenames:
  - /var/log/caddy/access.log
  - /var/log/caddy/*.log
labels:
  type: caddy
ACQUIS_EOF
    fi

    # Ensure hub directory exists in persistent storage
    mkdir -p /etc/crowdsec/hub

    # Perform variable substitution
    export CFG=/etc/crowdsec
    export DATA="$CS_DATA_DIR"
    export PID=/var/run/crowdsec.pid
    export LOG="$CS_LOG_DIR/crowdsec.log"

    # Process config.yaml and user.yaml with envsubst
    # We use a temp file to avoid issues with reading/writing same file
    for file in /etc/crowdsec/config.yaml /etc/crowdsec/user.yaml; do
        if [ -f "$file" ]; then
            envsubst < "$file" > "$file.tmp" && mv "$file.tmp" "$file"
            chown charon:charon "$file" 2>/dev/null || true
        fi
    done

    # Configure CrowdSec LAPI to use port 8085 to avoid conflict with Charon (port 8080)
    if [ -f "/etc/crowdsec/config.yaml" ]; then
        sed -i 's|listen_uri: 127.0.0.1:8080|listen_uri: 127.0.0.1:8085|g' /etc/crowdsec/config.yaml
        sed -i 's|listen_uri: 0.0.0.0:8080|listen_uri: 127.0.0.1:8085|g' /etc/crowdsec/config.yaml
    fi

    # Update local_api_credentials.yaml to use correct port
    if [ -f "/etc/crowdsec/local_api_credentials.yaml" ]; then
        sed -i 's|url: http://127.0.0.1:8080|url: http://127.0.0.1:8085|g' /etc/crowdsec/local_api_credentials.yaml
        sed -i 's|url: http://localhost:8080|url: http://127.0.0.1:8085|g' /etc/crowdsec/local_api_credentials.yaml
    fi

    # Fix log directory path (ensure it points to /var/log/crowdsec/ not /var/log/)
    sed -i 's|log_dir: /var/log/$|log_dir: /var/log/crowdsec/|g' "$CS_CONFIG_DIR/config.yaml"
    # Also handle case where it might be without trailing slash
    sed -i 's|log_dir: /var/log$|log_dir: /var/log/crowdsec|g' "$CS_CONFIG_DIR/config.yaml"

    # Redirect CrowdSec LAPI database to persistent volume
    # Default path /var/lib/crowdsec/data/crowdsec.db is ephemeral (not volume-mounted),
    # so it is destroyed on every container rebuild. The bouncer API key (stored on the
    # persistent volume at /app/data/crowdsec/) survives rebuilds but the LAPI database
    # that validates it does not — causing perpetual key rejection.
    # Redirecting db_path to the volume-mounted CS_DATA_DIR fixes this.
    sed -i "s|db_path: /var/lib/crowdsec/data/crowdsec.db|db_path: ${CS_DATA_DIR}/crowdsec.db|g" "$CS_CONFIG_DIR/config.yaml"
    if grep -q "db_path:.*${CS_DATA_DIR}" "$CS_CONFIG_DIR/config.yaml"; then
        echo "✓ CrowdSec LAPI database redirected to persistent volume: ${CS_DATA_DIR}/crowdsec.db"
    else
        echo "⚠️  WARNING: Could not verify LAPI db_path redirect — bouncer keys may not survive rebuilds"
    fi

    # Redirect CrowdSec data_dir (hub data files: blocklists, GeoLite2 databases, ...) to the
    # persistent volume. The default /var/lib/crowdsec/data/ lives in the image layer, so after a
    # container recreation the hub items (kept under /etc/crowdsec -> volume) are still installed
    # but their data files are gone, which makes CrowdSec log "unable to init data for file".
    # Idempotent: a config that already points at the volume is left untouched.
    if grep -q "data_dir: /var/lib/crowdsec/data" "$CS_CONFIG_DIR/config.yaml"; then
        sed -i "s|data_dir: /var/lib/crowdsec/data/\?\$|data_dir: ${CS_DATA_DIR}/|" "$CS_CONFIG_DIR/config.yaml"
        # Existing installs: carry over anything an operator kept at the old location
        # (e.g. a mounted volume), without overwriting files already on the volume.
        if [ -d /var/lib/crowdsec/data ] && find /var/lib/crowdsec/data -mindepth 1 -maxdepth 1 -print -quit 2>/dev/null | grep -q .; then
            cp -R -n /var/lib/crowdsec/data/. "$CS_DATA_DIR/" 2>/dev/null || echo "Warning: could not copy existing CrowdSec data files to $CS_DATA_DIR"
        fi
    fi
    if grep -q "data_dir: ${CS_DATA_DIR}/\?\$" "$CS_CONFIG_DIR/config.yaml"; then
        echo "✓ CrowdSec data_dir redirected to persistent volume: ${CS_DATA_DIR}/"
    else
        echo "⚠️  WARNING: Could not verify CrowdSec data_dir redirect — hub data files may not survive container recreation"
    fi

    # Pin the hub branch. Without cscli.hub_branch, every hub command first asks
    # version.crowdsec.net for the latest release and derives the branch from the running version,
    # which hard-fails offline and 404s once the CDN has no branch named after this version.
    # A non-empty hub_branch is used as-is (no lookup). Idempotent: an operator-chosen non-empty
    # value is respected; missing/empty/commented values are set to master.
    if ! grep -Eq '^[[:space:]]+hub_branch:[[:space:]]*[^[:space:]#]' "$CS_CONFIG_DIR/config.yaml"; then
        sed -i '/^[[:space:]]\+hub_branch:/d' "$CS_CONFIG_DIR/config.yaml"
        if grep -q '^cscli:' "$CS_CONFIG_DIR/config.yaml"; then
            sed -i '/^cscli:[[:space:]]*$/a\  hub_branch: master' "$CS_CONFIG_DIR/config.yaml"
        else
            printf '\ncscli:\n  hub_branch: master\n' >>"$CS_CONFIG_DIR/config.yaml"
        fi
    fi
    if grep -Eq '^[[:space:]]+hub_branch:[[:space:]]*[^[:space:]#]' "$CS_CONFIG_DIR/config.yaml"; then
        echo "✓ CrowdSec hub branch pinned: $(sed -n 's/^[[:space:]]*hub_branch:[[:space:]]*//p' "$CS_CONFIG_DIR/config.yaml" | head -n1)"
    else
        echo "⚠️  WARNING: Could not pin cscli.hub_branch — hub commands may depend on version.crowdsec.net"
    fi

    # Verify LAPI configuration was applied correctly
    if grep -q "listen_uri:.*:8085" "$CS_CONFIG_DIR/config.yaml"; then
        echo "✓ CrowdSec LAPI configured for port 8085"
    else
        echo "✗ WARNING: LAPI port configuration may be incorrect"
    fi

    # Machine registration is fast (local DB write) and required for LAPI auth.
    # Always run regardless of environment.
    echo "Registering local machine..."
    cscli_cfg machines add -a --force 2>/dev/null || echo "Warning: Machine registration may have failed"

    # Hub index update and hub item downloads are internet-bound operations (30–120 s).
    # Skip them when CHARON_SECURITY_TESTS_ENABLED=false (non-security CI shards) so the
    # container starts within the health-check window.
    # Production and security-test environments leave this variable unset or true, which
    # preserves the existing behaviour.
    if [ "${CHARON_SECURITY_TESTS_ENABLED}" = "false" ]; then
        echo "⚡ Skipping CrowdSec hub initialization (CHARON_SECURITY_TESTS_ENABLED=false)"
    else
        # Derived cscli config that points the hub at the raw mirror, used by the retry in cscli_hub.
        # Removed again once the hub startup steps are done.
        if command -v hub_mirror_prepare >/dev/null 2>&1 && ! hub_mirror_prepare "$CS_CONFIG_DIR/config.yaml"; then
            echo "⚠️ Hub mirror retry unavailable (the cscli config could not be prepared)."
        fi

        # Always refresh hub index on startup (stale index causes hash mismatch errors on collection install)
        echo "Updating CrowdSec hub index..."
        if ! cscli_hub 60 hub update; then
            echo "⚠️ Hub index update failed (network issue?). Collections may fail to install."
            echo "   CrowdSec will still start with whatever index is cached."
        fi

        # Always ensure required collections are present (idempotent — already-installed items are skipped).
        # Collections are just config files with zero runtime cost when CrowdSec is disabled.
        echo "Ensuring CrowdSec hub items are installed..."
        if [ -x /usr/local/bin/install_hub_items.sh ]; then
            if ! run_interruptible /usr/local/bin/install_hub_items.sh; then
                echo "⚠️ Some hub items may not have installed. CrowdSec can still start."
            fi
        fi

        # Hub items live under /etc/crowdsec (volume) but their data files live in data_dir. If the
        # data files are gone while the items are installed (e.g. the data directory was recreated),
        # `cscli hub upgrade` is the only command that re-downloads them (`install` is a no-op for
        # installed items). It upgrades every installed item, so it runs ONLY in this recovery case,
        # never on a healthy start, is bounded, never forced and never fatal.
        MISSING_HUB_DATA="$(list_missing_hub_data_files "$CS_CONFIG_DIR" "$CS_DATA_DIR")"
        if [ -n "$MISSING_HUB_DATA" ]; then
            echo "⚠️ CrowdSec hub data files missing from $CS_DATA_DIR: $(echo "$MISSING_HUB_DATA" | tr '\n' ' ')"
            echo "Running 'cscli hub upgrade' to restore them (this also upgrades installed hub items)..."
            if ! cscli_hub 120 hub upgrade; then
                echo "⚠️ Hub upgrade failed or timed out. CrowdSec will start, but some detection data may be missing until the next restart."
            fi
            STILL_MISSING="$(list_missing_hub_data_files "$CS_CONFIG_DIR" "$CS_DATA_DIR")"
            if [ -n "$STILL_MISSING" ]; then
                echo "⚠️ CrowdSec hub data files still missing: $(echo "$STILL_MISSING" | tr '\n' ' ')"
            else
                echo "✓ CrowdSec hub data files restored"
            fi
        fi

        # The derived mirror config is not needed past the hub startup steps. Remove it before the ownership fix.
        if command -v hub_mirror_remove >/dev/null 2>&1; then
            hub_mirror_remove
        fi
    fi

    # Fix ownership AFTER cscli commands (they run as root and create root-owned files)
    echo "Fixing CrowdSec file ownership..."
    if is_root; then
        chown -R charon:charon /var/lib/crowdsec 2>/dev/null || true
        chown -R charon:charon /app/data/crowdsec 2>/dev/null || true
        chown -R charon:charon /var/log/crowdsec 2>/dev/null || true
    fi
fi

# CrowdSec Lifecycle Management:
# CrowdSec configuration is initialized above (symlinks, directories, hub updates)
# However, the CrowdSec agent is NOT auto-started in the entrypoint.
# Instead, CrowdSec lifecycle is managed by the backend handlers via GUI controls.
# This makes CrowdSec consistent with other security features (WAF, ACL, Rate Limiting).
# Users enable/disable CrowdSec using the Security dashboard toggle, which calls:
#   - POST /api/v1/admin/crowdsec/start (to start the agent)
#   - POST /api/v1/admin/crowdsec/stop (to stop the agent)
# This approach provides:
#   - Consistent user experience across all security features
#   - No environment variable dependency
#   - Real-time control without container restart
#   - Proper integration with Charon's security orchestration
echo "CrowdSec configuration initialized. Agent lifecycle is GUI-controlled."

# Start Caddy in the background with initial empty config
# The admin API is a unix socket, not a TCP port. The binary supplies the admin.listen value
# (CHARON_CADDY_ADMIN_API, default unix socket) and clears a socket left by an earlier run.
# Caddy runs as the charon user for security.
CHARON_BIN=/app/charon
ADMIN_LISTEN="$(run_as_charon "$CHARON_BIN" caddy-admin listen)"
run_as_charon "$CHARON_BIN" caddy-admin prepare
echo "{\"admin\":{\"listen\":\"$ADMIN_LISTEN\"},\"apps\":{}}" > /config/caddy.json
# Use JSON config directly; no adapter needed
start_as_charon CADDY_PID caddy run --config /config/caddy.json
echo "Caddy started (PID: $CADDY_PID)"

# Wait for Caddy to be ready
echo "Waiting for Caddy admin API..."
i=1
while [ "$i" -le 30 ]; do
    if run_as_charon "$CHARON_BIN" caddy-admin get /config/ >/dev/null 2>&1; then
        echo "Caddy is ready!"
        break
    fi
    i=$((i+1))
    sleep 1
done

# Start Charon management application
# Drop privileges to charon user before starting the application
# This maintains security while allowing Docker socket access via group membership
# Note: When running as root, we use gosu; otherwise we run directly.
echo "Starting Charon management application..."
DEBUG_FLAG=${CHARON_DEBUG:-$CPMP_DEBUG}
DEBUG_PORT=${CHARON_DEBUG_PORT:-${CPMP_DEBUG_PORT:-2345}}

# Determine binary path
bin_path=/app/charon
if [ ! -f "$bin_path" ]; then
    bin_path=/app/cpmp
fi

if [ "$DEBUG_FLAG" = "1" ]; then
    # Verify that /usr/local/bin/dlv is a real Delve binary, not the production stub
    # (production images ship a shell stub that exits 1 to satisfy the COPY instruction
    # without embedding the vulnerable golang.org/x/sys < v0.27.0 — GO-2026-5024).
    # Real Delve exits 0 on `dlv version`; the stub exits 1.
    if ! /usr/local/bin/dlv version >/dev/null 2>&1; then
        echo "Note: Delve not available in this image (production build, GO-2026-5024 mitigation)."
        echo "   Running Charon directly. To enable remote debugging, rebuild with:"
        echo "   docker build --build-arg BUILD_DEBUG=1 ..."
        start_as_charon APP_PID "$bin_path"
    # Check if binary has debug symbols (required for Delve)
    # objdump -h lists section headers; .debug_info is present if DWARF symbols exist
    elif command -v objdump >/dev/null 2>&1; then
        if ! objdump -h "$bin_path" 2>/dev/null | grep -q '\.debug_info'; then
            echo "⚠️  WARNING: Binary lacks debug symbols (DWARF info stripped)."
            echo "   Delve debugging will NOT work with this binary."
            echo "   To fix, rebuild with: docker build --build-arg BUILD_DEBUG=1 ..."
            echo "   Falling back to normal execution (without debugger)."
            start_as_charon APP_PID "$bin_path"
        else
            echo "✓ Debug symbols detected. Running Charon under Delve (port $DEBUG_PORT)"
            start_as_charon APP_PID /usr/local/bin/dlv exec "$bin_path" --headless --listen=":$DEBUG_PORT" --api-version=2 --accept-multiclient --continue --log --
        fi
    else
        # objdump not available, try to run Delve anyway with a warning
        echo "Note: Cannot verify debug symbols (objdump not found). Attempting Delve..."
        start_as_charon APP_PID /usr/local/bin/dlv exec "$bin_path" --headless --listen=":$DEBUG_PORT" --api-version=2 --accept-multiclient --continue --log --
    fi
else
    start_as_charon APP_PID "$bin_path"
fi
echo "Charon started (PID: $APP_PID)"

echo "Charon is running!"
echo "  - Management UI: http://localhost:8080"
echo "  - Caddy Proxy: http://localhost:80, https://localhost:443"
echo "  - Caddy Admin API: unix socket inside the container (not exposed over TCP)"

# Wait loop: exit when either process dies, then shut down the other.
while kill -0 "$APP_PID" 2>/dev/null && kill -0 "$CADDY_PID" 2>/dev/null; do
    sleep 1
done

# Reap the process that exited and capture its status. `|| EXIT_RC=$?` keeps set -e from
# aborting here. The process kill -0 can no longer see is the one that exited.
EXIT_RC=0
if kill -0 "$APP_PID" 2>/dev/null; then
    wait "$CADDY_PID" || EXIT_RC=$?
    echo "Caddy exited (status $EXIT_RC), initiating shutdown..."
else
    wait "$APP_PID" || EXIT_RC=$?
    echo "Charon exited (status $EXIT_RC), initiating shutdown..."
fi
# A child that exits on its own is never a clean stop, so a zero status becomes failure.
if [ "$EXIT_RC" -eq 0 ]; then
    EXIT_RC=1
fi
shutdown "$EXIT_RC"
