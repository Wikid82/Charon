# Plugin Security Guide

This guide covers security configuration and deployment patterns for Charon's plugin system. For general plugin installation and usage, see [Custom Plugins](./custom-plugins.md).

## Overview

Charon supports external DNS provider plugins via Go's plugin system. Because plugins execute **in-process** with full memory access, they must be treated as trusted code.

Managing plugins at runtime — enabling, disabling, reloading, or unloading them — requires an **administrator account**. Standard users can see which plugins are installed but cannot change which ones are active.

This guide explains how to:

- Configure signature-based allowlisting
- Deploy plugins securely in containers
- Understand how Charon checks and loads plugin files

---

## Plugin Signature Allowlisting

Charon supports SHA-256 signature verification to ensure only approved plugins are loaded.

### Environment Variable

```bash
CHARON_PLUGIN_SIGNATURES='{"pluginname": "sha256:..."}'
```

**Key format**: Plugin name **without** the `.so` extension.

The same list is used at start-up, when you reload plugins, and when you enable a plugin.

### Behavior Matrix

| `CHARON_PLUGIN_SIGNATURES` Value | Behavior |
| ---------------------------------- | ---------- |
| Unset or empty (`""`) | **Permissive mode** — All plugins are loaded (backward compatible) |
| Set to `{}` | **Strict block-all** — No external plugins are loaded |
| Set with entries | **Allowlist mode** — Only listed plugins with matching signatures are loaded |
| Set, but not valid JSON, or a value does not start with `sha256:` | **Block-all** — No external plugins are loaded until you fix the value and restart. The log shows an error |

### Private Plugin Cache

When a plugin passes the checks, Charon copies the verified file into a private folder and loads that copy. By default the folder is `plugin-cache` inside your data folder (`/app/data/plugin-cache` in the container). Each copy can only be read and run by its owner, and the folder is kept private to the Charon user.

| Variable | What it does | Default |
| --- | --- | --- |
| `CHARON_PLUGIN_CACHE_DIR` | Folder for those private copies. Use it if the data folder does not allow running program files | `<data folder>/plugin-cache` |

If the cache folder is mounted with `noexec` (it does not allow running program files), the plugin does not load. The status and the log name `CHARON_PLUGIN_CACHE_DIR`. Point that variable at a folder that allows it, then restart Charon. Charon never loads the original file as a fallback.

### Examples

**Permissive mode (default)**:

```bash
# Unset — all plugins load without verification
unset CHARON_PLUGIN_SIGNATURES
```

**Strict block-all**:

```bash
# Empty object — no external plugins will load
export CHARON_PLUGIN_SIGNATURES='{}'
```

**Allowlist specific plugins**:

```bash
# Only powerdns and custom-provider plugins are allowed
export CHARON_PLUGIN_SIGNATURES='{"powerdns": "sha256:a1b2c3d4...", "custom-provider": "sha256:e5f6g7h8..."}'
```

---

## Generating Plugin Signatures

To add a plugin to your allowlist, compute its SHA-256 signature:

```bash
sha256sum myplugin.so | awk '{print "sha256:" $1}'
```

**Example output**:

```text
sha256:a1b2c3d4e5f6g7h8i9j0k1l2m3n4o5p6q7r8s9t0u1v2w3x4y5z6a7b8c9d0e1f2
```

Use this value in your `CHARON_PLUGIN_SIGNATURES` JSON:

```bash
export CHARON_PLUGIN_SIGNATURES='{"myplugin": "sha256:a1b2c3d4e5f6g7h8i9j0k1l2m3n4o5p6q7r8s9t0u1v2w3x4y5z6a7b8c9d0e1f2"}'
```

> **⚠️ Important**: The key is the plugin name **without** `.so`. Use `myplugin`, not `myplugin.so`.

---

## Building Compatible Plugins

A plugin only loads if it was built the same way as Charon itself: `CGO_ENABLED=1 go build -buildmode=plugin`, with no `-trimpath`, `-race` or `-cover`, using the same Go version and the same dependency versions as the Charon binary. Rebuilding always produces a new checksum, so update your allowlist afterwards. See the [plugin development guide](https://github.com/StyxWorks/charon/blob/main/docs/development/plugin-development.md#building-plugins).

## Outgoing Connections

Plugins that call outside services should use Charon's validated helpers (see the plugin development guide). Charon refuses connections to a few internal-only address ranges.

## Container Deployment Recommendations

### Read-Only Plugin Mount (Critical)

**Always mount the plugin directory as read-only in production**:

```yaml
# docker-compose.yml
services:
  charon:
    image: charon:latest
    volumes:
      - ./plugins:/app/plugins:ro  # Read-only mount
    environment:
      - CHARON_PLUGINS_DIR=/app/plugins
      - CHARON_PLUGIN_SIGNATURES={"powerdns": "sha256:..."}
```

This keeps plugin files from being changed while Charon runs. Charon also loads its own verified copy (see [Private Plugin Cache](#private-plugin-cache)), so a changed original is not loaded until it is checked again at the next start-up, reload or enable.

### Non-Root Execution

Run Charon as a non-root user:

```yaml
# docker-compose.yml
services:
  charon:
    image: charon:latest
    user: "1000:1000"  # Non-root user
    # ...
```

Or in Dockerfile:

```dockerfile
FROM charon:latest
USER charon
```

### Directory Permissions

Plugin folders must **not** be writable by group or others. Charon checks this at start-up, on reload and on enable.

| Item | Permission | Result |
| --- | --- | --- |
| Plugin folder | `755` or stricter | ✅ Allowed |
| Plugin folder | Writable by group or others (for example `775` or `777`) | ❌ Refused. The message asks you to set the folder to mode `755` |
| Plugin file | `644`, `444` or stricter | ✅ Allowed |
| Plugin file | Writable by group or others (for example `664` or `666`) | ❌ Refused, and the status says why |
| Plugin file | A symbolic link, or larger than 256 MiB | ❌ Refused |

**Set secure permissions**:

```bash
chmod 755 /path/to/plugins
chmod 644 /path/to/plugins/*.so
```

### Complete Secure Deployment Example

```yaml
# docker-compose.production.yml
services:
  charon:
    image: charon:latest
    user: "1000:1000"
    read_only: true
    security_opt:
      - no-new-privileges:true
    volumes:
      - ./plugins:/app/plugins:ro
      - ./data:/app/data
    environment:
      - CHARON_PLUGINS_DIR=/app/plugins
      - CHARON_PLUGIN_SIGNATURES={"powerdns": "sha256:abc123..."}
    tmpfs:
      - /tmp
```

---

## Keeping Plugin Files Trustworthy

Charon reads each plugin file once, checks it, and loads the verified copy. To keep your setup simple and predictable:

### 1. Read-Only Mounts (Recommended)

Mount the plugin directory as read-only (`:ro`). Nothing inside the container can then replace a plugin file.

### 2. Atomic File Replacement for Updates

When updating plugins, use atomic operations to avoid partial writes:

```bash
# 1. Copy new plugin to temporary location
cp new_plugin.so /tmp/plugin.so.new

# 2. Atomically replace the old plugin
mv /tmp/plugin.so.new /app/plugins/plugin.so

# 3. Restart Charon to reload plugins
docker compose restart charon
```

> **⚠️ Warning**: `cp` writes straight into the plugin folder, so a half-written file can be picked up. Use `mv` as shown above.

### Bundled PowerDNS Plugin Was Rebuilt

The bundled PowerDNS plugin has been rebuilt. If you pin plugin signatures with `CHARON_PLUGIN_SIGNATURES`, recompute the SHA-256 (`sha256sum powerdns.so`) and update the allowlist. Until you do, the PowerDNS provider will not load.

### 3. Update Signatures After Each Plugin Change

After updating plugins, update your `CHARON_PLUGIN_SIGNATURES` with the new hash before restarting, reloading or enabling the plugin.

---

## Troubleshooting

### Checking if a Plugin Loaded

**Check startup logs**:

```bash
docker compose logs charon | grep -i plugin
```

**Expected success output**:

```text
INFO Loaded DNS provider plugin type=powerdns name="PowerDNS" version="1.0.0"
INFO Loaded 1 external DNS provider plugins (0 failed)
```

**If using allowlist**:

```text
INFO Plugin signature allowlist enabled with 2 entries
```

**Via API**:

```bash
curl http://localhost:8080/api/admin/plugins \
  -H "Authorization: Bearer YOUR-TOKEN"
```

### Common Error Messages

#### `plugin not in allowlist`

**Cause**: The plugin filename (without `.so`) is not in `CHARON_PLUGIN_SIGNATURES`.

**Solution**: Add the plugin to your allowlist:

```bash
# Get the signature
sha256sum powerdns.so | awk '{print "sha256:" $1}'

# Add to environment
export CHARON_PLUGIN_SIGNATURES='{"powerdns": "sha256:YOUR_HASH_HERE"}'
```

#### `signature mismatch for plugin`

**Cause**: The plugin file's SHA-256 hash doesn't match the allowlist.

**Solution**:

1. Verify you have the correct plugin file
2. Re-compute the signature: `sha256sum plugin.so`
3. Update `CHARON_PLUGIN_SIGNATURES` with the correct hash

#### `plugin folder is group- or world-writable`

**Cause**: The plugin folder can be changed by people other than its owner (mode `775`, `777` or similar). No plugin loads from it.

**Solution**: Set the folder to mode `755` and the plugin files to `644`, then reload plugins or restart Charon:

```bash
chmod 755 /path/to/plugins
chmod 644 /path/to/plugins/*.so
```

#### `CHARON_PLUGIN_SIGNATURES is not valid`

**Cause**: The environment variable is not valid JSON, or one of its values does not start with `sha256:`. **No external plugin loads** while this is wrong, so the built-in providers keep working and the log shows an error.

**Solution**: Fix the value, then restart Charon. Validate your JSON:

```bash
echo '{"powerdns": "sha256:abc123"}' | jq .
```

Common issues:

- Missing quotes around keys or values
- Trailing commas
- Single quotes instead of double quotes

#### `Could not load the plugin from ... set CHARON_PLUGIN_CACHE_DIR`

**Cause**: The private plugin folder does not allow running program files (for example, a `noexec` mount).

**Solution**: Set `CHARON_PLUGIN_CACHE_DIR` to a folder that allows it, then restart Charon. See [Private Plugin Cache](#private-plugin-cache).

#### Permission denied when loading plugin

**Cause**: File permissions too restrictive or ownership mismatch.

**Solution**:

```bash
# Check current permissions
ls -la /path/to/plugins/

# Fix permissions
chmod 644 /path/to/plugins/*.so
chown charon:charon /path/to/plugins/*.so
```

### Debugging Checklist

1. **Is the plugin directory configured?**

   ```bash
   echo $CHARON_PLUGINS_DIR
   ```

2. **Does the plugin file exist?**

   ```bash
   ls -la $CHARON_PLUGINS_DIR/*.so
   ```

3. **Are directory permissions secure?**

   ```bash
   stat -c "%a %n" $CHARON_PLUGINS_DIR
   # Should be 755 or stricter
   ```

4. **Is the signature correct?**

   ```bash
   sha256sum $CHARON_PLUGINS_DIR/myplugin.so
   ```

5. **Is the JSON valid?**

   ```bash
   echo "$CHARON_PLUGIN_SIGNATURES" | jq .
   ```

---

## Security Implications

### What Plugins Can Access

Plugins run **in-process** with Charon and have access to:

| Resource | Access Level |
| ---------- | -------------- |
| System memory | Full read/write |
| Database credentials | Full access |
| API tokens and secrets | Full access |
| File system | Charon's permissions |
| Network | Unrestricted outbound |

### Risk Assessment

| Risk | Mitigation |
| ------ | ------------ |
| Malicious plugin code | Signature allowlisting, code review |
| Plugin replacement attack | Read-only mounts, atomic updates |
| World-writable directory | Automatic permission verification |
| Supply chain compromise | Verify plugin source, pin signatures |

### Best Practices Summary

1. ✅ **Enable signature allowlisting** in production
2. ✅ **Mount plugin directory read-only** (`:ro`)
3. ✅ **Run as non-root user**
4. ✅ **Use strict directory permissions** (`0755` or stricter)
5. ✅ **Verify plugin source** before deployment
6. ✅ **Update signatures** after plugin updates
7. ❌ **Never use permissive mode** in production
8. ❌ **Never install plugins from untrusted sources**

---

## See Also

- [Custom Plugins](./custom-plugins.md) — Plugin installation and usage
- [Security Policy](https://github.com/StyxWorks/charon/blob/main/SECURITY.md) — Security reporting and policies
- Plugin Development Guide (internal document) — Building custom plugins
