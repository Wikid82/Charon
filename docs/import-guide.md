---
title: Import Your Old Caddy Setup
description: Guide to importing existing Caddyfile configurations into Charon. Migrate your reverse proxy setup without starting from scratch.
---

## Import Your Old Caddy Setup

Already using Caddy? You can bring your existing configuration into Charon instead of starting from scratch.

---

## What Gets Imported?

Charon reads your Caddyfile and creates proxy hosts for you automatically. It understands:

- ✅ Domain names
- ✅ Reverse proxy addresses
- ✅ SSL settings
- ✅ Multiple domains per site

---

## How to Import

### Step 1: Go to the Import Page

Click **"Import Caddy Config"** in the sidebar.

### Step 2: Choose Your Method

**Option A: Upload a File**

- Click "Choose File"
- Select your Caddyfile
- Click "Upload"

**Option B: Paste Text**

- Click the "Paste" tab
- Copy your Caddyfile contents
- Paste them into the box
- Click "Parse"

### Step 3: Review What Was Found

Charon shows you a preview:

```text
Found 3 sites:
✅ example.com → localhost:3000
✅ api.example.com → localhost:8080
⚠️  files.example.com → (file server - not supported)
```

Green checkmarks = will import
Yellow warnings = can't import (but tells you why)

### Step 4: Handle Conflicts

If you already have a proxy for `example.com`, Charon asks what to do:

- **Keep Existing** — Don't import this one, keep what you have
- **Overwrite** — Replace your current config with the imported one
- **Skip** — Same as "Keep Existing"

Choose what makes sense for each conflict.

### Step 5: Click "Import"

Charon creates proxy hosts for everything you selected. Done!

### Size and Time Limits

- **Caddyfile:** Up to 4 MB per import, and up to 64 files if you upload several at once. A pending upload is kept for 24 hours. A new upload replaces an older pending one.
- **JSON and Nginx Proxy Manager files:** Up to 8 MB per file. A preview must be imported within one hour, after which you need to upload the file again. Charon keeps at most 4 previews at a time.

---

## Example: Simple Caddyfile

**Your Caddyfile:**

```caddyfile
blog.example.com {
    reverse_proxy localhost:3000
}

api.example.com {
    reverse_proxy https://backend:8080
}
```

**What Charon creates:**

- Proxy host: `blog.example.com` → `http://localhost:3000`
- Proxy host: `api.example.com` → `https://backend:8080`

---

## What Doesn't Work (Yet)

Some Caddy features can't be imported:

### File Servers

```caddyfile
static.example.com {
    file_server
    root * /var/www
}
```

**Why:** Charon only handles reverse proxies, not static files.

**Solution:** Keep this in a separate Caddyfile or use a different tool for static hosting.

### Path-Based Routing

```caddyfile
example.com {
    route /api/* {
        reverse_proxy localhost:8080
    }
    route /web/* {
        reverse_proxy localhost:3000
    }
}
```

**Why:** Charon treats each domain as one proxy, not multiple paths.

**Solution:** Create separate subdomains instead:

- `api.example.com` → localhost:8080
- `web.example.com` → localhost:3000

### Environment Variables

```caddyfile
{$DOMAIN} {
    reverse_proxy {$BACKEND}
}
```

**Why:** Charon doesn't know what your environment variables are.

**Solution:** Replace them with actual values before importing.

### Import Statements

```caddyfile
import snippets/common.caddy
```

**Why:** Charon needs the full config in one file.

**Solution:** Combine all files into one before importing.

---

## Tips for Successful Imports

### 1. Simplify First

Remove unsupported directives before importing. Focus on just the reverse_proxy parts.

### 2. Test with One Site

Import a single site first to make sure it works. Then import the rest.

### 3. Keep a Backup

Don't delete your original Caddyfile. Keep it as a backup just in case.

### 4. Review Before Committing

Always check the preview carefully. Make sure addresses and ports are correct.

---

## Troubleshooting

### "No hosts found"

**Problem:** Your Caddyfile only has file servers or other unsupported features.

**Solution:** Add at least one `reverse_proxy` directive or add sites manually through the UI.

### "Parse error"

**Problem:** Your Caddyfile has syntax errors.

**Solution:**

1. Run `caddy validate --config Caddyfile` on your server
2. Fix any errors it reports
3. Try importing again

### "Some hosts failed to import"

**Problem:** Some sites have unsupported features.

**Solution:** Import what works, add the rest manually through the UI.

### "Request too large"

**Problem:** The file is bigger than the limit (4 MB for Caddyfile, 8 MB for JSON or Nginx Proxy Manager), or you uploaded more than 64 Caddyfile files at once.

**Solution:** Remove sites you don't need, or split the file and import each part on its own.

---

## After Importing

Once imported, you can:

- Edit any proxy host through the UI
- Add SSL certificates (automatic with Let's Encrypt)
- Add security features
- Delete ones you don't need

Everything is now managed by Charon!

---

## What About Nginx Proxy Manager?

Charon can import an Nginx Proxy Manager export file. Open the **Import NPM** page, upload your export file, check the preview, then confirm the import. The file must be 8 MB or smaller, and you must finish the import within one hour of the preview. Reading the database directly is not supported yet, so use the JSON export.

For each host, the import carries over the domain names, upstream address and port, SSL forcing, WebSocket support, HTTP/2, HSTS (with subdomains), the enabled state, and the Block Exploits setting. A host with no Block Exploits setting in the file is created in Block mode. Caching, custom locations, access list links, and advanced nginx config are not imported. The preview lists them so you can review them.

When you choose to overwrite an existing host, the host keeps its existing switches.

If you can't use the import, you can also:

1. Look at which domains point where in your Nginx Proxy Manager
2. Add them manually through Charon's UI (it's pretty quick)

---

## Need Help?

**[Ask on GitHub Discussions](https://github.com/StyxWorks/charon/discussions)** — Bring your Caddyfile and we'll help you figure out how to import it.
