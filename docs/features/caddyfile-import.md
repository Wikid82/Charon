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
- **Clean-up:** Uploaded files are removed after you import, cancel, or when the import fails.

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

### Overwrite Existing

| Setting | Behavior |
| --- | --- |
| **Off** (default) | Skip hosts that already exist |
| **On** | Replace existing hosts with imported configuration |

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

## Password Prompts (`basic_auth`)

If a site in your Caddyfile has a `basic_auth` line, Charon brings the password prompt across. The username and the scrambled form of the password come with it, so visitors keep using the same login. The password itself is never shown in the preview.

Charon imports a prompt only when it can use it as is. Otherwise it imports the host without the prompt and shows a warning in the import review. Each warning below means the prompt was **not** imported:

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
| "The password prompt's password could not be read; it was not imported." | The stored password is in a form Charon cannot use. | Set a new password on the host after import. |

One more note is informational only: "The password prompt's custom realm name was replaced with the default." The prompt still imports. Charon always shows its own name in the browser's login box.

### What Overwrite Does to a Password Prompt

- **Keep** (or skip): the existing host is left exactly as it was, including its password prompt.
- **Overwrite**: the existing host is replaced with what the file says. If the file has a usable prompt, the host gets that username and password. If the file has no prompt, or the prompt was not imported, **the existing host's password prompt is turned off.** Check the preview before you overwrite a host that is protected.
- If the existing host already uses **Require Charon sign-in**, Charon does not import the prompt onto it. A host can use one lock or the other, not both. That host shows an error in the import results, and the other hosts still import.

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
