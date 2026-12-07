---
title: User Accounts & Roles
description: How people sign in to Charon, who is allowed to change what, and how new accounts get added
category: features
---

# User Accounts & Roles

Charon keeps a short, simple list of who is allowed to sign in. There is no public
"create an account" page — every account is set up on purpose by someone who
already has access. That means a stranger who finds your Charon login screen has
nothing to do there but look at it.

---

## The Kinds of Account

**Administrator**

The full-control account. An admin can change anything: security settings
(the firewall, CrowdSec, access lists, security headers), certificates and the
credentials used to get them, DNS provider logins, SSH connection details for
Sources, tunnels and agents, app settings, plugins, and the user list
itself. The very first account you create when you set Charon up is an
administrator.

**Standard user**

A day-to-day account for adding and managing proxy hosts and redirection hosts.
A standard user can still *open* most settings pages and see how things are
configured — the certificates list, the access lists, the DNS providers, and so
on — but the buttons that change security-sensitive configuration are for admins
only. If a standard user tries one anyway, Charon simply refuses it.

Here is what a standard user can and cannot do:

- **Can:** add, edit and delete proxy hosts and redirection hosts.
- **Can:** run **Test Connection** on a proxy host to check its forward target.
- **Can:** see a plain message when the proxy refuses a change. Administrators also see the proxy's technical detail.
- **Cannot:** choose a DNS provider or turn on the DNS challenge for a host. Those
  fields are greyed out with a short note. A standard user can still save a host
  as long as those two settings stay as they are.
- **Cannot:** edit a proxy host's advanced Caddy configuration. The proxy host
  form shows a short note where the editor would be, and saving the host keeps
  the existing configuration.
- **Cannot:** add, change, delete, or run a manual check on uptime monitors. They
  can still see the monitor list, each monitor's status and its history.
- **Cannot see sensitive details:** notification web addresses (webhook URLs) and
  their settings, a proxy host's advanced configuration, and DNS credential
  details such as the last error message and zone filter. Charon hides these on
  the page and leaves them out of the information it sends to a standard user's
  browser. Charon still shows whether a notification address is set.
- **Cannot see these hidden security details:** the admin allow-list, the rate
  limit bypass list, the CrowdSec API address, the mail server details (host, port,
  username, sender address and encryption), and the text inside each WAF rule set.
  Charon shows each of these as hidden instead of its value. Standard users still
  see the names of the WAF rule sets.

Some limits apply to every account, administrators included:

- Charon will not list the containers on a remote server that has been switched
  off. Turn the server back on first.
- Charon will not send a proxy target to its own internal ports, to link-local
  addresses, or to cloud instance service addresses. Point the target at your
  app's address instead. The full list is in
  [Forward Targets](orthrus.md#forward-targets).
- Connection tests are limited to 10 per minute for each account. Every account
  gets the same failure message for an address that cannot be reached. See
  [Diagnosing a Failed Connection Test](../guides/remote-docker-setup.md#diagnosing-a-failed-connection-test).

A few areas are admin-only even to look at, because they show sensitive detail:
the CrowdSec control panel, the audit log, the remote agent management page, and
encryption management. Standard users don't see those in the menu.

---

## Passthrough Accounts: Your Apps Page

A **passthrough** account is for family members and friends who only need to open
a few of your apps. It has no access to Charon's management screens, so it never
shows the admin menu.

After signing in, a passthrough account lands on **Your apps**. This page shows one
tile for each app the administrator has shared with that account. Each tile has the
app's icon and name. Click a tile to open the app.

- **Nothing is shared by default.** A new passthrough account starts with no apps.
  An administrator must pick the apps it can open. Accounts created before this
  change keep the access they already had.
- **What sharing means depends on the app's sign-in setting.** With **Require Charon
  sign-in** on for an app, only the people who have been given access can get in.
  With it off, anyone with the app's address can open it, and sharing only decides
  whether the app appears on the person's **Your apps** page. See
  [Require Charon Sign-In](forward-auth.md#what-sharing-means).
- **Icons** are picked by an administrator. See [App Icons](app-icons.md).
- **Signing out** is the sign-out button on the **Your apps** page.

---

## Adding Someone New

New accounts are always created by an existing administrator, in
**Settings → Users**. There are two ways:

1. **Invite by email** — Charon emails the person a one-time link. They click it,
   pick their own password, and they're in.
2. **Create directly** — the admin fills in the name, email, and a starting
   password and hands it over.

Either way, the admin chooses whether the new person is an administrator, a
standard user, or a passthrough account. A passthrough account starts with no apps
shared, so the admin then picks which apps it can open.

**Invite links**

- An invite link works once. The first successful use creates the account. Any
  later use of the same link is refused, even when several people try at the
  same moment.
- An invite link expires after 48 hours.
- Sending an invite again replaces the old link, so the old link stops working
  straight away.
- A pending invite can be sent again, including after its link has run out.
- If an administrator sets a password for someone who has not accepted their
  invite yet, that invite link stops working. The person signs in with the
  password the administrator set, once an administrator turns the account on.
  Setting the password does not turn the account on.
- Accepting an invite counts toward the same sign-in allowance per address as
  signing in. Opening an invite link is checked too, with its own allowance that
  does not use up your sign-in tries. See [Login Protection](./login-protection.md).
- Invite links are stored in scrambled form (a one-way fingerprint, called a hash,
  the same idea used for passwords). Someone who looks inside Charon's data finds
  only fingerprints, and those cannot be used as invite links.
- Invite links that were already sent keep working. Charon converts them the
  first time it starts with this version.
- If you go back to an older version of Charon, invites that are still pending
  must be sent again. Older versions do not recognize the new links.

---

## Passwords and Sign-In

- **Same message every time.** If a sign-in doesn't work, the login page shows
  the same "invalid credentials" message, whatever the reason. The sign-in
  screen doesn't show an account's lock status.
- **Locks.** After 5 wrong passwords an account is locked for 15 minutes. Once
  the lock has expired, the count of wrong tries starts again from zero.
- **Changing your password signs out your other devices.** Use
  **Change Password** and Charon ends your other sessions, while you stay signed
  in on the device you used.
- **Resetting someone else's password.** An administrator can set a new
  password for another person without knowing the old one. That person is
  signed out everywhere and signs in with the new password. Changing your own
  password through the Users API needs your current password, and signs you out
  so you sign in again.

---

## The Very First Account

The first time you open a brand-new Charon, it shows a first-run page and asks
for a **setup code** before it lets you create the starting administrator
account. That's the only time an account is created without an existing admin
doing it.

- **Finding the code:** Charon makes the code when it starts and writes it to
  its log. Run `docker logs charon | grep "Setup code"` to see it. Full steps are
  in [Create Your First Account](../getting-started.md#create-your-first-account-setup-code).
- **One code, one use:** The code stops working as soon as the first account
  exists. A restart while no accounts exist issues a new code, and only the
  newest code works.
- **Wrong codes:** After 5 wrong tries, Charon makes you wait about a minute
  before each new try.
- **Existing installs:** If you already have accounts, nothing changes and you
  never see this page.

Once that account exists, the first-run page is gone for good and all further
accounts go through **Settings → Users**.

---

## API Keys for Scripts and Automation

An API key lets a script or tool talk to Charon on your behalf without typing
your password. Think of it as a spare key to your own account that you can hand to
a helper program. It is optional. You only need one if you write scripts or use
a tool that asks for one.

**Create or replace your key**

1. Open the **Users** page (**Settings → Users**).
2. Find the **My Profile** section and the **API Key** panel.
3. Click **Generate API Key** (or **Regenerate API Key** if you already have one).
4. Confirm in the dialog.
5. Copy the key from the box that appears. **It is shown only once.** Charon keeps
   a scrambled copy that cannot be turned back into the key, so if you close the
   box without copying it, click **Regenerate API Key** to make a new one.

**Check your key**

The panel shows the first few characters of your key (the prefix), when it was
made, and when it was last used. Use the prefix to tell your keys apart. You will
never see the full key again.

**Replace or stop your key**

- **Regenerate:** makes a brand-new key. The old key stops working immediately, so
  update your script first or expect it to fail.
- **Revoke API Key:** stops every program that uses the key straight away. Use
  this if a key may have leaked. Revoking does not affect your password or your
  signed-in browser.
- **Changing your password does not revoke your key.** If your password changes
  and the key may have leaked too, revoke the key separately.

**What a key can do**

- A key works with the same permissions you have. An administrator's key can do
  what an administrator can.
- Some actions always need your password and a normal browser sign-in. A key is
  refused for these, even if you are an administrator. Examples are changing your
  password, managing other users, creating or exporting certificate keys, changing
  security settings or CrowdSec enforcement, changing a proxy host's raw
  configuration, and making or restoring backups. The full list is in
  [API Documentation](../api.md#sign-in-only-actions).
- A key that is used too often is paused for a short time. See
  [Login Protection](login-protection.md).

**If a user is disabled**

When an administrator turns off someone's account, or locks it, that person's key
stops working too. It starts working again only when the account is turned back on.
Deleting an account removes its key along with it.

**After an upgrade**

Earlier versions of Charon kept a place for keys that never worked. When this
version starts, it removes those old, unused entries. Your panel therefore shows
**No API key has been generated.** Click **Generate API Key** to make a new one.

---

## Signing In to Protected Apps

When an administrator turns on **Require Charon sign-in** for an app (see
[Require Charon Sign-In](forward-auth.md)), people reach that app by signing in to
Charon first. How that works depends on the account:

- **Administrator:** can open every protected app.
- **Standard user:** can open a protected app only if an administrator has given
  them access to that app's proxy host. Otherwise they see an "Access denied"
  page. Their other Charon permissions do not change.
- **Passthrough:** a Charon account that exists only to reach protected apps. It
  has no access to the Charon management screens, so signing in shows the app, not
  the Charon menu.

A signed-in browser stays signed in to protected apps for up to 24 hours, the same
as a Charon session. Signing out of Charon also ends access to protected apps.

---

## Related

- [How Charon Keeps You Safe](./security.md) — the bigger security picture
- [Access Control Lists](./access-control.md) — decide who can reach your proxied sites
- [Back to Features](../features.md)
