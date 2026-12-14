---
title: Require Charon Sign-In
description: Put a sign-in screen in front of any app that has no login of its own, using your Charon accounts
category: features
---

# Require Charon Sign-In

Some apps have no login screen of their own, or you do not trust their login.
Turn on **Require Charon sign-in** for one of your proxy hosts and Charon puts its
own sign-in page in front of that app. Only people with a Charon account that is
allowed to use that host get through.

Think of it as a doorman for your app. Visitors show their Charon sign-in first.
The app never sees a visitor who has not signed in.

---

## What Happens When Someone Visits

1. The visitor opens the app's address, for example `https://notes.example.com`.
2. Charon checks whether they are already signed in to Charon on this browser.
3. **If yes and they are allowed in:** the app opens as normal.
4. **If they are not signed in:** Charon sends them to its sign-in page. After
   they sign in, Charon brings them back to the page they first asked for.
5. **If they are signed in but not allowed on this host:** they see an
   "Access denied" page. Charon never tells them what the app is.

Browsers that ask for a page get the sign-in redirect. Other programs that call
the app get a plain "not signed in" answer instead, so their scripts can handle
it.

---

## Who Gets In

- **Administrators** can open every protected host.
- **Standard users** can open a protected host only if an administrator has given
  them access to that host.
- **Passthrough accounts** can sign in only to reach protected apps. They have no
  access to the Charon management screens. See [User Accounts & Roles](user-accounts.md).

---

## What Sharing Means

In **Settings → Users**, each app shows a badge that says what its access list does.

- **Sign-in required** (Require Charon sign-in is on): the list decides who can open
  the app. Anyone not on the list sees "Access denied."
- **Listed only** (Require Charon sign-in is off): the app stays reachable by anyone
  who has its address. The list only decides whether the app appears on a
  passthrough person's **Your apps** page. Turn on sign-in if the list must also
  keep people out.

See [User Accounts & Roles](user-accounts.md#passthrough-accounts-your-apps-page)
for the **Your apps** page.

## Set It Up

There are two steps. Do them in this order. Only administrators can change these
settings.

### Step 1: Set the cookie domain on the Security page

Charon remembers that you have signed in using a small piece of data called a
**cookie**. You tell Charon which part of your domain the cookie belongs to.

1. Open **Security** in the Charon menu.
2. Find the **Sign-in gateway** card.
3. Type your **cookie domain**. This is the shared end of your domain name.
   - If Charon is at `charon.example.com` and your apps are at
     `notes.example.com` and `photos.example.com`, type `example.com`.
   - Every protected app address must end in the cookie domain you type.
4. Save. The card shows **Ready** when everything else it needs is also in place.

If the card lists problems, read each one. Each message says what to change and
where. The most common ones are:

- **The public URL is not set.** Set it in **System Settings**. See
  [Public URL](../configuration/public-url.md).
- **The public URL is not on the cookie domain.** Charon's own address must end
  in the cookie domain too. Use the same shared end for both.
- **Charon and Caddy are not in the same container.** See the limitations below.

### Step 2: Turn it on for a proxy host

1. Open **Proxy Hosts** and edit the host you want to protect.
2. Turn on **Require Charon sign-in**. If the switch is greyed out, the Security
   page card is not **Ready** yet. Finish the setup first.
3. Save the host.

Now the host asks for a Charon sign-in before it shows anything. You can test it
by opening the address in a private browser window. You should land on Charon's
sign-in page.

---

## The Trust Warning: Read This Before You Set a Cookie Domain

The cookie domain works like a shared key. **Every website under that domain can
read Charon's sign-in cookie.**

- If you set the cookie domain to `example.com`, then `example.com`,
  `notes.example.com`, and any other site ending in `example.com` can all see it.
- Only put apps you run and trust under that domain.
- Do not use a shared hosting domain such as `github.io` or a country domain such
  as `co.uk`. Charon refuses these on purpose, because strangers also run sites
  there.
- Do not use an IP address such as `192.168.1.10`. Charon needs a domain name.

---

## What Your App Receives

When a visitor gets through, Charon adds three pieces of information to the
request before it reaches your app. Your app can read them to know who is
visiting.

| Header               | What it holds                                                |
|----------------------|--------------------------------------------------------------|
| `X-Forwarded-User`   | The visitor's email address                                  |
| `X-Forwarded-Groups` | The visitor's Charon role (`admin`, `user` or `passthrough`) |
| `X-Forwarded-Name`   | The visitor's display name                                   |

Charon also protects these values from tampering:

- Any copy of these headers that the visitor sent is thrown away first. Your app
  only ever sees the values Charon sets.
- Charon's sign-in cookie is removed before the request reaches your app, so your
  app never receives it. This also holds for every other app on the cookie domain,
  even one without the sign-in switch on.

Your app still has to be set up to trust these headers. Some apps have a setting
called "trust a reverse proxy header" or "external authentication." Only turn that
on for an app that sits behind Charon.

---

## Limitations

Read these before you rely on the feature.

- **Caddy-based proxy hosts only (for now).** The gateway works with the built-in
  proxy that Charon runs. It does not work with nginx, Traefik, or other proxies
  placed in front of Charon.
- **No bypass list.** Every visitor to a protected host must sign in. You cannot
  exempt a path or an address range yet. If one part of an app must be open to the
  public, put that app on a host without the switch turned on.
- **Browser preflight checks fail.** Some browser apps send a "preflight" check
  before a real request. That check does not carry the sign-in cookie, so Charon
  answers it with "not signed in." Those apps may fail on a protected host. Use a
  host without the switch for them.
- **Charon and Caddy must share one container.** The standard Charon Docker setup
  does this. If you split them across separate containers, protected hosts stop
  working on purpose and answer with an error, rather than letting anyone through.
  The Security page card says so.
- **Maintenance pauses protected hosts.** Most proxy hosts keep working while
  Charon tidies its database. Protected hosts do not. They answer "service
  unavailable" until the tidy-up finishes, because Charon has to check the
  visitor's account first. The app comes back on its own afterwards.
- **A switched-on host can go offline if the setup breaks.** If the cookie domain
  is cleared or the public URL is changed so that the setup no longer works, a host
  with the switch on answers "Sign-in gateway is not available." It does not fall
  back to open access. Fix the problem on the Security page, or turn the switch
  off for that host.
- **Clearing the cookie domain is blocked** while any host still has the switch on.
  Turn the switch off on every host first.
- **Not together with a password prompt.** A host can use Charon sign-in or a simple
  password prompt (see [Require a Password](basic-auth.md)), not both.

---

## Upgrading From an Earlier Version

Earlier Charon versions had a **Require Login** switch on proxy hosts. It looked
like it protected the host, but it did not. Charon did not enforce it.

When you upgrade, Charon turns that old switch off once, on every host that had
it on. Charon writes a warning line to its log and a record in the security
audit log for each host it changed. Open the host, complete the setup above, and
turn **Require Charon sign-in** on again.

---

## Related

- [User Accounts & Roles](user-accounts.md) — who can sign in and what each role can reach
- [Access Control Lists](access-control.md) — another way to limit who can reach a site
- [How Charon Keeps You Safe](security.md) — the bigger security picture
- [Back to Features](../features.md)
