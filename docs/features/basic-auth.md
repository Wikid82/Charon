---
title: Require a Password
description: Put a simple username and password prompt in front of one of your apps, with no sign-in setup needed
category: features
---

# Require a Password

Some apps have no login screen, or you want an extra lock on one of them. Turn on
**Require a password** for one of your proxy hosts and Charon asks every visitor for
a username and password before the app opens. The browser shows its own small login
box. Visitors type the details you chose and the app opens.

Think of it as a lock on the front door with one shared key. Anyone who knows the
username and password gets in. Anyone who does not, does not.

---

## When to Use It

Charon has three ways to limit who can reach an app. Pick the one that fits.

| Option | Best for | Who gets in |
| --- | --- | --- |
| **Require a password** (this page) | A quick lock on an app, for one or two people you trust | Anyone who knows the username and password |
| **[Require Charon sign-in](forward-auth.md)** | Apps shared with family or friends who each have their own Charon account | Only Charon users you have allowed on that host |
| **[Access control lists](access-control.md)** | Limiting by network address, such as "only from my home network" | Visitors whose address is on the allowed list |

Use **Require a password** when you want something quick and do not need separate
accounts for each person. If you want each person to have their own login, use
**Require Charon sign-in** instead.

A host can use one of these two locks at a time, not both. See
[Require Charon Sign-In](forward-auth.md) for why.

---

## Turn It On

You do this in the proxy host editor, on the Charon web page.

1. Open **Proxy Hosts** and click the host you want to protect. Its editor opens.
2. Find the **Require a password** switch and turn it on.
3. Type a **Username**. Keep it simple, such as `family`. Spaces, colons (`:`), and
   curly braces (`{` and `}`) are not allowed. Use at most 64 characters.
4. Type a **Password**. Use at least 8 characters. Use at most 72 bytes, which is
   about 72 plain letters. Accents and emoji count as more than one byte, so use
   fewer of them.
5. Save the host.

Now open the app's address in a private browser window. The browser shows a box
asking for a username and password. Enter the details you chose to reach the app.

If the switch is greyed out, turn off **Require Charon sign-in** on the same host
first. The two cannot be on together.

---

## Good to Know

- **Without HTTPS, the password is sent unencrypted.** Anyone watching the network
  between you and the app could read it. If a host shows the note "Without HTTPS,
  the password is sent unencrypted," turn on HTTPS for that host first. See
  [Automatic HTTPS Certificates](ssl-certificates.md).
- **Some apps may not work behind this prompt.** Apps and mobile clients that send
  their own login header may fail once this prompt is in front of them. Use a host
  without the prompt for those apps, or let the app handle its own login.
- **Charon stores a scrambled version of the password.** It never keeps the password
  itself, so it cannot show it to you again. If you forget it, type a new one.
- **Charon does not pass the password on.** Once a visitor gets through, the app
  does not receive the username or password.

---

## Change or Remove the Password

Open the host in **Proxy Hosts** and edit it.

- **Change only other settings** (such as the name): leave the **Password** box
  empty. The current password stays the same.
- **Set a new password:** type it into the **Password** box. It replaces the old one.
  Use at least 8 characters. The old password stops working right away.
- **Remove the prompt:** untick **Require a password** and save. Anyone can open the
  app again without a password.

---

## Who Can Set It

Turning this on, changing the username or password, and removing it all happen on the
Charon web page, in the proxy host editor.

**API keys cannot set or change it.** A key that automates Charon can create and
edit hosts, but it cannot add or change a password prompt. Use the web page for
that. See [API Documentation](../api.md) if you are building your own tools.

---

## Limitations

- **Caddy-based proxy hosts only.** The prompt works with the built-in proxy that
  Charon runs.
- **One username per host.** Every visitor uses the same shared login. For separate
  logins per person, use [Require Charon sign-in](forward-auth.md).
- **Not for Charon itself.** You cannot put a password prompt in front of Charon's
  own page. Charon already has its own sign-in for that.
- **Whole host, not part of it.** The prompt covers the whole host. You cannot
  protect only one path such as `/admin`.

---

## Related

- [Require Charon Sign-In](forward-auth.md) — a sign-in page with a separate login for each person
- [Access Control Lists](access-control.md) — limit by network address
- [How Charon Keeps You Safe](security.md) — the bigger security picture
- [Back to Features](../features.md)
