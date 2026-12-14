---
title: Caddyfile Import
description: Import existing Caddyfile configurations with one click
category: migration
---

# Caddyfile Import

Migrating from another Caddy setup? Import your existing Caddyfile configurations with one click. Your existing work transfers seamlessly—no need to start from scratch.

## Overview

Caddyfile import parses your existing Caddy configuration files and converts them into Charon-managed hosts. This enables smooth migration from standalone Caddy installations, other Caddy-based tools, or configuration backups.

### Supported Configurations

- **Reverse Proxy Sites**: Domain → backend mappings
- **File Server Sites**: Static file hosting configurations
- **TLS Settings**: Certificate paths and ACME settings
- **Headers**: Custom header configurations
- **Redirects**: Redirect rules and rewrites

## Why Use This

### Preserve Existing Work

- Don't rebuild configurations from scratch
- Maintain proven routing rules
- Keep customizations intact

### Reduce Migration Risk

- Preview imports before applying
- Identify conflicts and duplicates
- Rollback if issues occur

### Accelerate Adoption

- Evaluate Charon without commitment
- Run imports on staging first
- Gradual migration at your pace

## How to Import

### Step 1: Access Import Tool

1. Navigate to **Settings** → **Import / Export**
2. Click **Import Caddyfile**

### Step 2: Provide Configuration

Choose one of three methods:

**Paste Content:**

```text
example.com {
    reverse_proxy localhost:3000
}

api.example.com {
    reverse_proxy localhost:8080
}
```

**Upload File:**

- Click **Choose File**
- Select your Caddyfile

**Fetch from URL:**

- Enter URL to raw Caddyfile content
- Useful for version-controlled configurations

### Step 3: Preview and Confirm

The import preview shows:

- **Hosts Found**: Number of site blocks detected
- **Parse Warnings**: Non-fatal issues or unsupported directives
- **Conflicts**: Domains that already exist in Charon

### Step 4: Execute Import

Click **Import** to create hosts. The process handles each host individually—one failure doesn't block others.

### Limits

- **File size:** One Caddyfile import request can be up to **4 MB**. A larger file is refused with a "Request too large" message.
- **Number of files:** A multi-file upload can have at most **64 files**. Send more and Charon refuses the upload before it saves anything.
- **Pending imports expire:** An upload you have not imported yet is kept for **24 hours**. After that, it is removed and you need to upload the file again.
- **A new upload replaces the old one:** If you upload a second file while an earlier upload is still waiting, the earlier one is dropped.
- **Clean-up:** Uploaded files are removed after you import, cancel, or when the import fails. When an import finishes, is cancelled, or expires, Charon also clears the scrambled passwords it held for that import.

## Import Results Modal

After import completes, a summary modal displays:

| Category | Description |
| ---------- | ------------- |
| **Created** | New hosts added to Charon |
| **Updated** | Existing hosts modified (if overwrite enabled) |
| **Skipped** | Hosts skipped due to conflicts or errors |
| **Warnings** | Non-blocking issues to review |

### Example Results

```text
Import Complete

✓ Created: 12 hosts
↻ Updated: 3 hosts
○ Skipped: 2 hosts
⚠ Warnings: 1

Details:
  ✓ example.com → localhost:3000
  ✓ api.example.com → localhost:8080
  ○ old.example.com (already exists, overwrite disabled)
  ⚠ staging.example.com (unsupported directive: php_fastcgi)
```

## Configuration Options

### Overwrite Existing (Replace)

| Setting | Behavior |
| --- | --- |
| **Off** (default) | Skip hosts that already exist |
| **On** | Replace the existing host's traffic settings with the ones from your file |

When **Replace** runs, Charon changes only where traffic goes and the password prompt. Everything else on the host stays as it is.

- **Taken from your file:** the app address and connection type, whether the host forces HTTPS, websocket support, and the password prompt (see [Password Prompts](#password-prompts-basic_auth)).
- **Kept on the host:** the domain names, the name (unless you type a different name in the review), switched on or off, the access list, Charon sign-in, security headers, advanced settings, extra locations, and the certificate.

### Import Disabled Hosts

Create hosts but leave them disabled for review before enabling.

### TLS Handling

| Source TLS Setting | Charon Behavior |
| -------------------- | ----------------- |
| ACME configured | Enable Let's Encrypt |
| Custom certificates | Create host, flag for manual cert upload |
| No TLS | Create HTTP-only host |

### Connection Type to Your App (Upstream Scheme)

Charon picks each host's connection type from the address written after `reverse_proxy`:

| Your Caddyfile says | Charon sets the scheme to |
| -------------------- | ------------------------- |
| `reverse_proxy app:8080` | `http` (even if the site itself is served over HTTPS) |
| `reverse_proxy https://app:8443` | `https` |

If the site adds custom TLS options for the app (such as skipping the certificate check or using a custom certificate authority), Charon still imports the host as `https`. It adds a warning to the import review saying those options are not supported, and it checks the app's certificate with the default settings.

### Which App Charon Uses

Some sites send requests to more than one app. Charon imports the main app, which is the first address that receives all of the site's requests.

- If a site sends only some requests to an app, such as `/api/*`, and has no main app, the site is **not imported**. The import review shows a warning.
- If a site also sends some requests to a different app, Charon imports only the main app and shows a warning.
- Sign-in checks written with `forward_auth` are skipped. Charon uses the app behind the check. The import review may also show the "Part of this site could not be read" notice for these sites. This is expected, so you can ignore it if the site uses a sign-in check.

| Warning you see | What it means | What to do |
| --- | --- | --- |
| "Some requests to this site go to a different app; only the main app was imported." | The site sends some requests to a second app. | Set up the second app on the host after import, if you need it. |
| "This site sends only some requests to an app, so it was not imported." | Every request is limited to some paths, and there is no main app. | Set up the host by hand in Charon. |

## Password Prompts (`basic_auth`)

If a site in your Caddyfile has a `basic_auth` line, Charon brings the password prompt across. The username and the scrambled form of the password come with it, so visitors keep using the same login. The password itself is never shown in the preview.

Charon imports a prompt only when it can use it as is. If it cannot, Charon imports the host without the prompt and shows a warning in the import review. Each warning below means the prompt was **not** imported:

| Warning you see | What it means | What to do |
| --- | --- | --- |
| "A password prompt in this site could not be read; none was imported." | Charon could not read the prompt in the file. | Check the file, or set the prompt up on the host after import. |
| "Several password prompts found; none was imported. Set one up on the host after import." | The same site has more than one prompt. | Set one prompt on the host after import. |
| "A password prompt on only some paths is not supported; it was not imported. The whole site is unprotected until you set one up." | The prompt covers only some paths, such as `/admin/*`. Charon's prompt covers the whole host. | Set up a prompt on the host after import, or the site stays open. |
| "This sign-in method is not supported and was not imported." | The prompt uses a sign-in method other than the simple username and password kind. | Set up a prompt on the host after import. |
| "Passwords hashed with *name* are not supported; the password prompt was not imported." | The password is scrambled with a method other than bcrypt. | Set up a new prompt on the host after import. |
| "A password prompt with several accounts was not imported. Charon supports one username per host." | The prompt lists more than one username and password. | Set up one username on the host after import. |
| "A password prompt without an account was not imported." | The prompt has no username and password in it. | Add one on the host after import. |
| "The password prompt's username is not supported (no spaces, colons or braces, at most 64 characters); it was not imported." | The username uses a character Charon does not allow. | Set a simpler username on the host after import. |
| "The password prompt's password could not be read; it was not imported." | The scrambled password in the file is not valid, so Charon cannot use it. | Set a password on the host after import. |
| "Part of this site could not be read, so any password prompt in that part was not imported. Check the host after import." | Some parts of the site use settings Charon cannot fully read, such as named routes. Sign-in checks written with `forward_auth` also show this notice. | Check the host after import. For a `forward_auth` sign-in check, this notice is expected. |
| "A password prompt in this site could not be imported. Set a password on the host after import." | The file had a prompt Charon could not import (for example a prompt on only some paths). | Set a password on the host after import. A new host is created switched off, so switch it on once the password is set. |

One more note is informational only: "The password prompt's custom realm name was replaced with the default." The prompt still imports. Charon always shows its own name in the browser's login box.

**New hosts start switched off.** If a new host's prompt could not be imported, Charon creates the host switched off, so it does not open until you finish setting it up. Set a password on the host, then switch it on.

**Replaced hosts stay on.** When you replace an existing host and its prompt could not be imported, the host is switched off only if it has no password prompt and no Charon sign-in to keep. Otherwise it stays switched on with the lock it already has. When the host is switched off this way, the import review shows: "This host is switched off because the password prompt from the file could not be imported."

### What Replace Does to a Password Prompt

- **Keep** (or skip): the existing host is left exactly as it was, including its password prompt.
- **Replace**: if the file has a prompt that can be imported, the host gets that username and password. If the file has no prompt, or its prompt could not be imported, the host keeps its current password prompt. Check the preview before you replace a host that is protected.
- If the existing host already uses **Require Charon sign-in**, Charon does not add the prompt from the file. A host can use one lock or the other, not both. The import review says so.

## Migration from Other Caddy Setups

### From Caddy Standalone

1. Locate your Caddyfile (typically `/etc/caddy/Caddyfile`)
2. Copy contents or upload file
3. Import into Charon
4. Verify hosts work correctly
5. Point DNS to Charon
6. Decommission old Caddy

### From Other Management Tools

Export Caddyfile from your current tool, then import into Charon. Most Caddy-based tools provide export functionality.

### Partial Migrations

Import specific site blocks by editing the Caddyfile before import. Remove sites you want to migrate later or manage separately.

## Limitations

Some Caddyfile features require manual configuration after import:

- Custom plugins/modules
- Complex matcher expressions
- Snippet references (imported inline)
- Global options (applied separately)
- Custom TLS options for an app, such as skipping its certificate check or a custom certificate authority (Charon checks the certificate with its default settings)
- Password prompts that cover only part of a site, or that Charon cannot use as is (see [Password Prompts](#password-prompts-basic_auth))
- Sites that use named routes, `invoke`, or `handle_response` are only partly readable. Charon imports what it can and shows a warning, so check those hosts after import.

## Troubleshooting

| Issue | Solution |
| ------- | ---------- |
| Parse error | Check Caddyfile syntax validity |
| Missing hosts | Ensure site blocks have valid domains |
| TLS warnings | Configure certificates manually post-import |
| Duplicate domains | Enable overwrite or rename in source |
| Request too large | The file is over 4 MB, or the multi-file upload has more than 64 files. Split the configuration into smaller files and import them one at a time |

## Related

- [Web UI](web-ui.md) - Managing imported hosts
- [SSL Certificates](ssl-certificates.md) - Certificate configuration
- [Back to Features](../features.md)
