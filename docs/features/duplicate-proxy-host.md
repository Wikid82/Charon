---
title: Duplicate a Proxy Host — Copy Settings for a Similar Site
description: Make a copy of a proxy host with all its settings, then point the copy at a new domain name
category: features
---

# Duplicate a Proxy Host — Copy Settings for a Similar Site

Think of a photocopy of a filled-in form. You already did the work of filling it in, so you copy it and change only the name at the top. Duplicating a proxy host works the same way: Charon copies all the settings of one site, and you change only the domain name.

---

## What Problem Does This Solve?

Say you already have `photos.example.com` set up with your own sign-in page, a custom security setup, and a few extra rules. You want a second photo site with the same protection. Typing every setting again is slow, and it's easy to forget one.

Duplicate does it in one click.

---

## What Gets Copied

The copy keeps almost everything from the original:

- The app it points to (the address and port)
- The path, if the original uses one (such as `/web`)
- The certificate choice, access lists, and security header settings
- The sign-in gateway settings and the list of users allowed through it
- Extra locations and the app icon

The original host is never changed.

---

## What Does Not Get Copied

- **Uptime monitoring.** The copy starts without a monitor. If you want one, turn it on for the copy after you set its real domain.

---

## Step by Step: Make a Copy

**Step 1: Open the list.**

1. Go to **Proxy Hosts**.
2. Find the host you want to copy.

**Step 2: Click Duplicate.**

1. On that row, click **Duplicate**.
2. Charon creates the copy and opens it in the editor right away.

**Step 3: Read the notice.**

A notice at the top of the editor explains three things:

- This is a copy.
- It is turned off.
- Its domain name is a placeholder that you need to change.

**Step 4: Type your real domain name.**

1. In **Domain Names**, replace the placeholder with your real address, such as `photos2.example.com`.
2. Click **Save**.

**Step 5: Turn it on.**

1. Go back to **Proxy Hosts**.
2. Flip the copy's switch to **On**.

Your new site is live.

---

## About the Placeholder Name

Charon adds `copy.` in front of your domain, so `photos.example.com` becomes `copy.photos.example.com`. If that name is already used by another copy, Charon tries `copy-2.`, then `copy-3.`, and so on.

The placeholder is only a stand-in. Charon will not turn the copy on for you, and the copy does nothing for visitors until you give it a real domain and switch it on.

---

## Important: Check the Certificate

**If the original host uses a custom certificate, check it before you turn the copy on.**

A custom certificate proves that a domain name belongs to you. It only works for the names it was made for. A certificate made for `photos.example.com` will not cover `copy.photos.example.com`, and it may not cover your new domain either.

When the copy uses a custom certificate, the editor shows a reminder. To fix it:

1. Check that the certificate covers the domain name you typed.
2. If it does not, pick a certificate that does.
3. Save, then turn the copy on.

---

## Good to Know

- **Standard users** cannot duplicate a host that uses a DNS provider, a DNS challenge, or advanced settings. Ask an admin to make that copy.
- **You can duplicate a host that has a path.** The copy keeps the path, so you only need to change the domain name. See [Path Routing](path-routing.md).

---

## Troubleshooting

| What you see | What to do |
| --- | --- |
| "Could not find a free name for the copy" | Too many copies already use the `copy` names for this domain. Rename or delete some of the old copies, then try again. |
| "This host's domain names cannot be copied" | One of the original's domain names is not valid. Open the original, fix its domain names, and try again. |
| "The proxy host changed while it was being copied" | Someone edited the original at the same moment. Click **Duplicate** again. |

---

## Related Guides

- [Path Routing](path-routing.md) for running several apps on one domain.
- [SSL Certificates](ssl-certificates.md) for how Charon gets and renews certificates.
