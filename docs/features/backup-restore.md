---
title: Backup & Restore
description: Easy configuration backup and restoration
---

# Backup & Restore

Your configuration is valuable. Charon makes it easy to backup your entire setup and restore it when needed—whether you're migrating to new hardware or recovering from a problem.

## Overview

Charon provides configuration backups and validated restore functionality. Your proxy hosts, SSL certificates, access lists, users, settings, and CrowdSec configuration are all preserved, so you can recover quickly from a problem or move to new hardware.

Backups are `.zip` archives (optionally encrypted, see [Encrypting Backups](#encrypting-backups) below) stored in the Charon data directory. Every archive includes a manifest with checksums for its contents, so Charon can tell — before touching any live data — whether a file is complete and intact. You can download any backup for off-site storage, or have Charon copy it to remote storage automatically (see [Remote Storage](#remote-storage) below).

## Why Use This

- **Disaster Recovery**: Restore your entire configuration after a failure
- **Migration Made Easy**: Move to new hardware without reconfiguring
- **Change Confidence**: Make changes knowing you can roll back
- **Off-Site Copies**: Push backups to S3, SFTP, WebDAV, Dropbox, or Google Drive automatically

## What Gets Backed Up

| Component | Included |
| ----------- | ---------- |
| **Database** | All proxy hosts, redirects, streams, 404 hosts, DNS provider credentials, remote storage targets, and tunnel configs |
| **SSL Certificates** | Let's Encrypt certificates and custom certificates |
| **Access Lists** | All access control configurations |
| **Users** | User accounts and permissions |
| **Settings** | Application preferences and configurations |
| **CrowdSec Config** | Security settings and custom rules |

## Creating Backups

### Automatic Backups

Charon creates a **scheduled** backup on the interval you configure (daily or weekly presets, or a custom cron expression) — see [Scheduling Backups](#scheduling-backups). It also creates an automatic **pre-restore safety backup** of your current state immediately before every restore, so a bad restore can always be undone; this pre-restore backup is never counted toward your regular retention limit.

Charon also creates an automatic backup right before you **delete a certificate**, so you keep a safety copy of your configuration from that moment. It appears in your backup list labeled **Pre-delete**. Like your other backups, it is encrypted only if you have backup encryption turned on (see [Encrypting Backups](#encrypting-backups)).

If you try to delete a certificate while a backup or restore is still running, Charon shows a conflict message asking you to try again shortly. Wait a moment for the backup or restore to finish, then try the delete again.

Charon does **not** currently create an automatic backup before every general configuration change or before version upgrades — only before a restore or a certificate deletion. If you're about to make a risky change, create a manual backup first.

### Manual Backups

To create a manual backup:

1. Navigate to **Tasks** → **Backups**
2. Click **Create Backup**
3. Optionally check **Encrypt this backup** and set a passphrase (see [Encrypting Backups](#encrypting-backups))
4. Optionally download the backup file for off-site storage

Once you click **Create Backup**, the button shows a spinner with a short status message (like "Archiving files…") that updates as Charon works, and the page tells you when it's finished. This work happens in the background, so it's safe to leave the page open even on a large installation with a lot of data — Charon keeps going until it's done instead of your browser giving up partway through.

## Restoring from Backup

To restore a previous configuration:

1. Navigate to **Tasks** → **Backups**
2. Select the backup to restore from the list
3. Click **Restore**, enter the archive passphrase if it's encrypted
4. Click **Validate** to check the archive is intact before committing (recommended, not required)
5. Click **Restore** to confirm

Charon validates the archive, takes a safety backup of your current state, restores the new data, and reloads Caddy and CrowdSec. Charon also checks that the restored items still link together correctly (for example, a host that points at a certificate or DNS provider that is missing from the backup). Any broken links are fixed during the restore and shown in the log. Just like creating a backup, restoring shows a progress spinner with status messages (like "Rehydrating database…") while Charon works in the background, so a large restore won't make the page look stuck or time out — leave it open and wait for the success message. Most restores finish without any downtime. Occasionally a restore can't finish live and reports that a restart is required to complete it — see [Disaster Recovery: Restart-Required Restores](disaster-recovery.md#restart-required-restores-boot-swap-behavior) for exactly what that means and why it's expected behavior, not a failure. A restore of a backup made with an earlier version of Charon may ask for a restart before it takes effect. Restart Charon once, and everything is restored.

Restore checks stop when an archive unpacks to more than 4 GiB or holds more than 10,000 files, so an oversized archive is refused before anything is changed. Restored data is copied by column name, not by column position.

In the rare case where Charon can't complete the restore at all — for example, disk space or file-permission problems that stop it from even queuing the finish-on-restart step — you'll see a clear error message instead of a false "success." Nothing was restored in that case. See [Disaster Recovery: If a Restore Fails Completely](disaster-recovery.md#if-a-restore-fails-completely) for what to do next.

Have a backup file that isn't in the list — downloaded from remote storage, or from another machine? Use **Upload Backup** on the same page instead of steps 1–2; see [Disaster Recovery](disaster-recovery.md) for the full off-host and legacy-file walkthroughs.

> **Note**: Restoring a backup overwrites your current configuration. Charon takes an automatic safety backup first, but if you're unsure, create your own manual backup before restoring too.

## If Backups Are Failing with a Database Error

In rare cases — usually after an unexpected power loss or a hard shutdown — Charon's database can become damaged. When this happens, backups will fail every time until it's fixed, and the **Backups** page shows a clear warning banner explaining that your database needs attention.

If you see this warning:

1. **Restore from an earlier backup.** If you have a backup from before the problem started, follow the [Restoring from Backup](#restoring-from-backup) steps above — this replaces the damaged database with a working one and clears the warning.
2. **No backup available?** Don't keep making changes in Charon. Get in touch via [GitHub Issues](https://github.com/StyxWorks/charon/issues) for help recovering your data.

This warning only appears on the Backups page, and only when Charon detects a real problem — it won't show up during normal use.

## Backup Retention

Charon keeps a set number of backups so old ones don't fill your disk. It counts backups, not days: you choose how many to keep, and Charon keeps that many of the newest.

- **Your number**: 7 by default, and the smallest you can set is 1. Change it with **Local Retention Count** under **Tasks** → **Backups** → **Backup Schedule**.
- **What counts**: backups you create by hand, scheduled backups, and backups you upload all count toward your number.
- **When cleanup runs**: every time a new backup finishes. If you now have more than your number, Charon removes the oldest ones until you're back at the limit. This includes manual backups, so if you keep 3 and create a fourth by hand, the oldest one is removed right away.
- **Off-site copies**: removing a local backup does not delete the copy you uploaded to remote storage. Charon only forgets its record of that upload. Remote copies have their own limit: Charon keeps the newest 7 uploaded to each remote target by default, and you can change it with **Remote Retention Count** under **Tasks** → **Backups** → **Backup Schedule**.
- **What cleanup never removes**:
  - The backup you just created.
  - A backup that is still being uploaded to remote storage. It waits until the upload finishes.
  - **Pre-restore safety backups**, which Charon makes automatically right before you restore. They don't count toward your number. Delete them yourself from the list once you're sure you don't need them.
  - **Pre-delete backups**, which Charon makes before you delete a certificate. They are kept in their own group and don't count toward your number. Charon keeps only the newest 7 of them.

## Scheduling Backups

Under **Tasks** → **Backups** → **Backup Schedule**, you can:

- Turn automatic backups on or off
- Choose **Daily** or **Weekly**, or drop into a **Custom** cron expression for anything else
- Set the local and remote retention counts described above

## Encrypting Backups

Backup encryption is **off by default**. When enabled, Charon encrypts the entire archive with a passphrase before it's written to disk or uploaded anywhere, using audited, industry-standard passphrase encryption (age/scrypt) — the same category of encryption used to protect files people can't afford to have read by anyone else.

**There is no way to recover an encrypted backup if you lose the passphrase.** Store it in a password manager. See [Disaster Recovery: Lost Your Archive Passphrase?](disaster-recovery.md#lost-your-archive-passphrase-read-this-first) for the full explanation.

Separately from archive encryption, sensitive saved data (DNS provider logins, remote backup settings, tunnel settings, notification provider tokens, the mail server password, Web Push subscription secrets, the backup passphrase, and uploaded certificate private keys) is locked using your `CHARON_ENCRYPTION_KEY`, whether or not you turn on archive encryption. Restoring a backup on a different host requires that host to have the same key — see [Disaster Recovery: The Encryption Key Problem](disaster-recovery.md#the-encryption-key-problem). If you restore a backup made without a key onto a Charon that has one, Charon locks those saved values at that point.

## Remote Storage

Charon can copy every scheduled (and manual) backup to off-site storage automatically. Configure this under **Tasks** → **Backups** → **Remote Storage Targets**:

- **S3**: works with AWS S3 and S3-compatible services (MinIO, Backblaze B2, Cloudflare R2, etc.). **Use SSL** is on by default, so your backups travel over an encrypted connection. If your service only offers a plain connection, untick **Use SSL** and tick **Allow unencrypted connection** on that destination. Your backups and its access keys are then sent without encryption, so use this only on a network you trust. Destinations you saved with **Use SSL** off keep working, and Charon ticks **Allow unencrypted connection** for them automatically (also after restoring an older backup). Their list entry shows **Unencrypted connection** so you can see it at a glance. You can turn **Use SSL** back on at any time.
- **SFTP**: connects to any SSH server; the server's host key must be confirmed once before Charon will send any credentials to it, so a spoofed or replaced server can't intercept your login
- **WebDAV**: connects to any WebDAV server, including self-hosted ones like Nextcloud, ownCloud, or a plain Apache/nginx WebDAV folder — sign in with a username/password or a bearer token. The address must start with `https://` (encrypted). If your server only offers plain `http://`, tick **Allow unencrypted HTTP** on that destination. Your backups and its password are then sent without encryption, so use this only on a network you trust. Destinations you saved with `http://` before this rule keep working, and Charon ticks **Allow unencrypted HTTP** for them automatically (also after restoring an older backup). Their list entry shows **Unencrypted connection** so you can see it at a glance. Deleting a destination also removes its upload history.
- **Dropbox**: click **Connect**, sign in to Dropbox, and approve access — no password ever touches Charon directly (see [Connecting Dropbox or Google Drive](backup-remote-oauth-setup.md) for the one-time setup an admin does first)
- **Google Drive**: same **Connect**-and-approve flow as Dropbox (see [Connecting Dropbox or Google Drive](backup-remote-oauth-setup.md))

Use **Test Connection** after saving a target to confirm Charon can reach it before relying on it. Upload failures never block or fail the underlying backup — they're recorded against that backup's remote-copy status so you can see at a glance whether your off-site copy actually landed.

Dropbox and Google Drive both require a small amount of one-time setup in the provider's own developer console before the **Connect** button will work — this is a per-instance registration step described in [Connecting Dropbox or Google Drive to Charon](backup-remote-oauth-setup.md).

This Beta release does not yet have an in-app "restore straight from a remote target" button — see [Disaster Recovery: Getting a Backup Down From Remote Storage](disaster-recovery.md#getting-a-backup-down-from-remote-storage) for how to fetch a file down manually and restore it.

## Best Practices

1. **Configure a remote storage target** so a local disk failure can't take your backups with it
2. **Test restores** periodically to ensure backups are valid
3. **Backup before changes** when modifying critical configurations
4. **Store your archive passphrase** (if used) in a password manager, not next to the backup file

## Related

- [Connecting Dropbox or Google Drive](backup-remote-oauth-setup.md) — one-time setup for OAuth-based remote storage
- [Disaster Recovery](disaster-recovery.md) — cold restores, moving to new hardware, and recovering from remote storage
- [Encryption Key Rotation](key-rotation.md)
- [Zero-Downtime Updates](live-reload.md)
- [Back to Features](../features.md)
