---
title: Path Routing — Send Parts of a Domain to Different Apps
description: Use one domain for several apps by sending each web address path (such as /deploy) to its own backend
category: features
---

# Path Routing — Send Parts of a Domain to Different Apps

Think of a big office building. It has one street address, but different doors lead to different rooms. The front door goes to the shop, and a side door marked "Deliveries" goes to the warehouse office. Path Routing works the same way for your website: one domain, with different "doors" (paths) leading to different apps.

---

## What Problem Does This Solve?

Say your domain is `mysite.com` and it shows a static website. You also run two small helper services:

- A **webhook** that rebuilds your site when you publish changes.
- An **OAuth helper** that finishes the "Sign in with GitHub" process for another app.

Both helpers need their own web address, but you don't want to buy a new domain for each one. With Path Routing, you can send:

| Web address | Goes to |
| --- | --- |
| `mysite.com` | Your main website |
| `mysite.com/deploy` | The webhook that rebuilds your site |
| `mysite.com/oauth` | The OAuth helper |

Anything that doesn't match `/deploy` or `/oauth` keeps going to your main website.

---

## Before You Start

- You already have a **main host** for your domain. This is the normal proxy host with no path set (for example, `mysite.com` pointing at your website).
- The app you want to route to (such as the webhook) is running and reachable from Charon.

---

## Step by Step: Add a Path Host

**Step 1: Make sure your main host exists.**

1. Go to **Proxy Hosts** and click **Add Proxy Host**.
2. Under **Domain Names**, type `mysite.com`.
3. Leave **Path (optional)** empty.
4. Pick the backend (your website) and click **Save**.

**Step 2: Add the webhook path.**

1. Click **Add Proxy Host** again.
2. Under **Domain Names**, type the **same** domain: `mysite.com`.
3. In the **Path (optional)** field, type `/deploy`.
4. Pick the backend for the webhook and click **Save**.

**Step 3: Repeat for other paths.**

Do the same for `/oauth`, using the same domain and a different backend.

**Step 4: Test it.**

- Open `mysite.com/deploy`. You should reach the webhook service.
- Open `mysite.com`. You should still see your main website.

---

## Security Settings Are Copied for You

When you create a path host for a domain that already has a main host, Charon copies the main host's protection settings into the new host's form. These are:

- The sign-in gateway
- An access list
- Request filtering (the **Block Exploits** setting, see [Request Filtering](request-filtering.md))
- The web application firewall
- A security header profile

You will see these already turned on in the form. The copy happens **only once, when you first create the host**, and only after you type a path. Editing an existing host never copies anything again.

### When to Turn Off the Sign-In Gateway

The sign-in gateway asks people to sign in before they can see a page. That's great for your own pages, but it blocks outside services.

**If you're setting up a webhook or API endpoint that an external service calls** (such as GitHub calling your `/deploy` webhook), you will likely need to **turn off the sign-in gateway on that path host** after you create it. GitHub cannot type a password into a sign-in page, so it would be blocked.

Only turn it off for paths that outside services use. Keep it on for anything you open yourself in a browser.

### What the Passive Note Means

Under the form, you may see a short note such as "The main host uses the sign-in gateway. This path does not, so requests to it skip those checks." This is information, not an error. It tells you which protections this path does **not** have compared to the main host. You can ignore it if that's what you intended, or turn the protection on if you want it.

---

## HTTPS Comes From the Main Host

Only one host per domain decides the HTTPS certificate: the **main host** (the one with no path). A path host uses that same certificate.

This means the certificate and HTTPS fields on a path host are shown, but they don't change anything unless that host is the one that owns the domain. The form shows a note such as "HTTPS for this domain is taken from the main host, mysite.com." If you want to change HTTPS settings for the domain, edit the main host.

---

## Rules for the Path Field

- **Start with a slash.** Write `/deploy`, not `deploy`.
- **Only the path.** Don't type the whole address. Write `/deploy`, not `mysite.com/deploy` or `https://mysite.com/deploy`.
- **No special characters.** Don't use spaces, question marks (`?`), hash signs (`#`), or asterisks (`*`).
- **Each path leads to one host.** Two hosts can share a domain as long as their paths are different. You cannot have two hosts with the same domain **and** the same path. This is still true if one of them is turned off.
- **A path covers everything under it.** `/deploy` matches `/deploy`, `/deploy/`, and `/deploy/anything`. It does **not** match `/deployment`.
- **The most specific path wins.** A path such as `/deploy` is checked before the main domain.
- **Your app sees the full address.** When someone visits `mysite.com/deploy/hook`, your webhook receives `/deploy/hook`, including the `/deploy` part. Make sure your app expects that.

---

## Good to Know: Uptime Monitoring

Uptime monitoring checks a web address and tells you if it's down. For a path host, the check uses the full address with the path. A webhook usually doesn't answer a simple visit, so the monitor may report it as down even though it works.

If that happens, turn off uptime monitoring for that path host.

---

## A Note on Security

A path host is a way to **send traffic** to an app. It is not a security wall. Each host has its own protection settings.

If your main host and a path host send traffic to the **same** app, give both of them the same protections. Don't assume one host protects the other.

---

## Upgrading From an Older Version: Fix Entries in Domain Names

Some people previously worked around this missing feature by typing a path into **Domain Names**, such as `mysite.com/deploy`. That was never a valid domain, and Charon now refuses it. Older entries like this can cause problems for your other sites, so fix them now.

If you see a message telling you to put the path in the Path field, this is the fix.

**To fix an entry:**

1. Go to **Proxy Hosts** and open the host that has the path in its domain.
2. In **Domain Names**, delete everything after the domain, and delete any `https://` at the start. You should be left with just `mysite.com`.
3. In **Path (optional)**, type the path, such as `/deploy`.
4. Click **Save**.
5. Open the web address in your browser to check that it still works.

**Two things to check:**

- Make sure you have a **main host** for the bare domain (`mysite.com`, with no path). If you don't, create one, or your main site will stop working.
- If you had several paths, such as `/deploy` and `/oauth`, each one needs its own host. Fix each one the same way.

---

## Troubleshooting

| What you see | What to do |
| --- | --- |
| An error about the path format | Make sure the path starts with `/`, has no spaces or special characters, and isn't a full web address. |
| A message telling you to put the path in the Path field | Move the path out of **Domain Names** and into **Path (optional)**. |
| An error saying the domain and path are already used | Another host (even a turned-off one) already uses that combination. Change the path, or edit or delete the other host. |
| The path works but your app shows an error | Check that your app expects the full path, including `/deploy`. |

---

## Related Guides

- [Duplicate a Proxy Host](duplicate-proxy-host.md) to copy a host that has a path. The copy keeps the path, so you only need to change its domain.
- [Redirection Hosts](redirection-hosts.md) for sending an old domain to a new one.
- [Forward Auth (sign-in gateway)](forward-auth.md) for more on the sign-in gateway.
