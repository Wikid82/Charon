---
title: Request Filtering
description: Refuse or watch requests that look like common attack patterns, one app at a time
---

# Request Filtering

Request filtering checks every visitor request to one of your apps for common attack patterns. Examples include a request that tries to open a hidden settings file, or one that hides a database command inside a web address. You choose what happens for each app:

- **Off**: no check is made.
- **Monitor (log only)**: matching requests are written to the Security log, and they still reach your app.
- **Block**: matching requests get a `403 Forbidden` answer, and they never reach your app.

New apps start on **Block**. Apps that already had the setting on stay on Block, and apps that had it off stay Off.

## What It Checks

Requests are sorted into these groups:

- **Climbing out of a folder**: web addresses that use `../` to reach files outside the app, such as system files.
- **Hidden and sensitive files**: requests for settings files, Git history, saved passwords and the system password list.
- **Unusual request types**: request types that are only used for probing, such as `TRACE`.
- **Hidden characters in a path**: special invisible characters that can trick a file path.
- **Security scanner tools**: browser identity names that belong to known security scanners.
- **Commands in the address or headers**: requests that try to run a command such as `whoami` or `cat`.
- **Database commands in the address**: requests that try to run SQL, the language databases use, such as `UNION SELECT`.
- **Scripts in the address**: `<script>` tags, `javascript:` links and similar script tricks.
- **Lookup tricks for Java apps**: text that tries to make a Java-based app fetch or run something.

The filter looks at the web address, including the part after the question mark, the request type, and the browser identity and referring-page headers. It does **not** look inside request bodies, such as the data in a form you submit or a file you upload. The [Web Application Firewall](waf.md) is a deeper, optional layer that you set up with rule sets.

## Start With Monitor

Monitor lets you see what Block would stop, without stopping anything. On a new setup, start with Monitor:

1. Open **Proxy Hosts** and click **Edit** on the app.
2. Under **Block Exploits**, choose **Monitor (log only)**, then save.
3. Use the app as you normally would for a few days. Sign in, browse, and upload a file or two.
4. Open the **Security** page and scroll to the live log at the bottom of the page. Entries marked **Would block** are the requests Block would have refused.
5. If nothing you rely on shows up as **Would block**, switch the app to **Block**.
6. If something you need does show up, read [Known False Positives](#known-false-positives) below, then switch that app to Monitor or Off.

Monitor is not protection. An app on Monitor lets every request through.

## Known False Positives

A false positive is a normal request that the filter wrongly flags. These are the cases we know about:

- **Torrent trackers**: torrent apps send binary codes that can look like hidden-character tricks. You will see them as refused requests on a Block app.
- **Database tools in the browser**: tools such as Grafana, Adminer or phpMyAdmin put raw database queries in the web address.
- **Code search**: searching for code with angle brackets, such as `List<Object>`, can look like a script trick.
- **Names that end in dots**: folders or files whose names end in several dots, such as `Volume 1...`.
- **File browsers**: apps that show a container's system folders, such as `/files/rootfs/etc/passwd`.
- **Relative redirects**: links that go to another page with `../` in the address, such as `?next=../dashboard`.
- **Searches for filter words**: searching for the words `union select` or `javascript:`.
- **Literal `%00` text**: a web address that contains the text `%00` as data.
- **Sync and Git apps**: file-sync apps and Git web viewers that keep their own files in hidden dot-folders near the top of the address.
- **Scanner-like names**: the Zenmap scanner front end, whose browser identity contains the word `nmap`.
- **Pipes and semicolons in search text**: a search or tag list with a `|` or `;` followed by a common command word and a space, such as a tag list like `rock|cat videos`.
- **Shell paths in queries**: terminal-style apps that pass a shell path such as `/bin/zsh` in a query.
- **Text that starts with an angle bracket**: an address that begins with `<` followed by a word such as `object` or `embedded`, such as `<objects` or `<mathematics>` in code-search text.

If one of these affects an app you use, set that app to **Monitor (log only)** or **Off** (see [Switch an App to Monitor or Off](#switch-an-app-to-monitor-or-off)).

**What to do:** if a normal app misbehaves on Block, open **Proxy Hosts**, click **Edit**, and choose **Monitor (log only)**. If the app works again, you have found a false positive. Leave the app on Monitor, or set it to **Off** if you prefer, and keep the rest of your apps on Block.

## Switch an App to Monitor or Off

1. Open **Proxy Hosts** and click **Edit** on the app.
2. Under **Block Exploits**, choose **Monitor (log only)** or **Off**.
3. Click **Save**.

Choosing **Off** skips the check for that app. It also clears the Monitor choice, so turning the setting back on starts the app on Block.

To change many apps at once, use **Bulk Apply** on the Proxy Hosts page. Turning the setting on keeps each app's own Block or Monitor choice. Turning it off sets each app to Off.

## Where You See Entries

The live log at the bottom of the **Security** page shows these entries:

- Refused requests show a red **blocked** entry with the source **Request filter**.
- Monitor matches show a **Would block** entry with the same source. The request still reached your app.
- The **Blocked only** checkbox hides Monitor entries and shows only refused requests.

A visitor who is refused sees only the word `Forbidden`. The filter does not explain which pattern it matched. Request filter refusals do not send notifications.

## CrowdSec and the Request Filter

If you use [CrowdSec](crowdsec.md), it reads the same access log, so it sees these requests too. Refused requests can count toward CrowdSec's probing detection. If an address keeps hitting false positives, CrowdSec can ban it for a while. To lift a ban, open **Security**, go to **Live Decisions**, and choose **Unban**. A Monitor app lets requests through, so it does not add refusals.

## What This Does Not Cover

- **Request bodies** (form data and uploads) are not checked.
- **Charon's emergency recovery link** is never filtered, whatever the setting. See [Emergency Setup](../configuration/emergency-setup.md).
- **Your apps' own logins and permissions** still apply as usual. The filter is an extra layer, not a replacement for strong passwords and updates.

## Learn More

- [Web Application Firewall](waf.md)
- [CrowdSec Integration](crowdsec.md)
- [Real-Time Logs](logs.md)
- [Security Overview](security.md)
