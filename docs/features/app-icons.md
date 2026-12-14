---
title: App Icons
description: Give each of your apps a picture so it is easy to spot on your Charon app page and uptime page
category: features
---

# App Icons

An icon is a small picture next to an app's name. Icons make your apps easy to
recognize at a glance, on the **Your apps** page that family and friends see, and
on the uptime page that you check.

Icons are optional. An app with no icon shows its first letter in a colored square
instead.

---

## Add or Change an Icon

1. Open **Proxy Hosts** and click the app you want to change, or click **Add Host**.
2. Under the **Name** field, find **Icon** and click **Change icon**.
3. Pick one of the four tabs (see below). Each tab shows a preview of the icon.
4. Click **Use this icon**. The icon is not saved yet.
5. Click **Save** on the host form. Your icon is now saved with the app.

To remove an icon, click **Remove icon**, then click **Save**.

---

## The Four Ways to Pick an Icon

**Library**

Search for an app by name, for example "jellyfin" or "photos". Charon shows matching
icons from the [selfh.st](https://selfh.st/icons/) collection of icons for
self-hosted apps. When the app has no icon yet, Charon suggests one that matches its
name. Use this first if your app is a well-known program.

**Upload**

Use a picture from your computer, or paste an `https` link to a picture on the web.
Either way, Charon shows the picture in a square frame. Drag the picture (or use the
arrow keys) and use **Zoom** until the part you want fills the square, then choose
**Use this icon**.

Accepted formats are PNG, JPEG and WebP. SVG files are not accepted. Each file must
be 512 KB or smaller. Charon shrinks the picture to fit in a 256 × 256 square and
keeps its own copy, so the original file is not stored. A linked picture is copied
once. Charon does not keep the link.

**Symbol**

No logo for your app? Pick a simple symbol from a large set, then choose a
**Foreground** colour (the symbol) and a **Background** colour (the square behind it).
Charon warns you, without blocking you, when the two colors are too close to read
easily.

**Emoji**

Type one emoji, such as 🎁 or 🍲. Your computer's emoji keyboard works too. Only one
emoji is accepted.

---

## Where Icons Show Up

- **Your apps page** for passthrough accounts. Each app they can open has a tile
  with its icon and name. See [User Accounts & Roles](user-accounts.md#passthrough-accounts-your-apps-page).
- **Uptime monitor cards.** Each card shows the icon of the app it watches. The
  uptime page may take up to about 30 seconds to show a new icon.

---

## Privacy: Where Icon Data Comes From

Only the Library tab and a pasted picture link contact outside services. Charon uses
[jsDelivr](https://www.jsdelivr.com/), a free file-delivery service, to get the
selfh.st collection.

1. **The Charon server** downloads the list of library icons, and the icon you
   choose, from jsDelivr. This only happens when an administrator searches the
   Library or picks a library icon. After that, Charon keeps its own copy of the
   icon, and the copy is what your apps page shows.
2. **Your browser** loads the small preview pictures in the Library tab directly
   from jsDelivr while that tab is open. Only administrators see this.
3. **The Charon server** downloads a picture from a link you paste, once, from the
   address you typed. Charon does not keep the link.
4. **Passthrough users' browsers never contact a third party.** Their icons come
   from Charon itself. Symbol and emoji icons involve no outside contact at all.

The selfh.st icons are licensed under **CC BY 4.0**. The Library tab shows this
credit: "Icons from selfh.st, licensed CC BY 4.0." Please keep the credit if you
share your Charon setup with others.

---

## Good to Know

- **Picture icons and the API rate limit.** If you turn on the API rate limit (see
  [Rate Limiting](rate-limiting.md)) and a household shares one internet address,
  a first visit with more than about 19 picture icons may show some letters
  instead. They fill in on the next visit. Symbol and emoji icons are never
  affected.
- **Backups include your icons.** They are saved with the rest of Charon's data.

---

## Related

- [User Accounts & Roles](user-accounts.md) — who sees your apps page
- [Web Interface](web-ui.md) — creating and editing proxy hosts
- [Back to Features](../features.md)
