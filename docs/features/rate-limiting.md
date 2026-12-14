---
title: Rate Limiting
description: Slow down visitors and programs that send too many requests
---

# Rate Limiting

Rate limiting is a speed limit for requests. Think of a turnstile at a stadium: each person can walk through a set number of times per minute. Someone trying to guess thousands of passwords, or a program hammering your site, gets slowed down. Normal visitors never notice.

## What Gets Limited

Charon has **two** limits. One switch turns on both.

| Limit | What it protects | Where you set the numbers |
| ----- | ---------------- | ------------------------- |
| **Proxy limit** | The websites and apps Charon serves to your visitors | The **Rate Limiting** card on the Security page |
| **Management API limit** | Charon's own management interface (every call per client address, from the web page or any program), including calls made with an API key | The **Management API limit** card, on the same page under the switch |

Sign-in attempts have their own always-on protection. See [Login Protection](login-protection.md).

## Turning It On

1. Open the **Security** page.
2. Turn on the **Rate Limiting** switch. This turns on both limits.
3. Check the numbers on each card.

When you turn it on, any number that is not set is filled with the standard values. Numbers you type in the same step are kept.

## The Standard Numbers

| Setting | Standard value | What it means |
| ------- | -------------- | ------------- |
| **Requests** | `100` | How many requests a visitor may send in one window |
| **Window (seconds)** | `60` | The length of the window. `60` means one minute |
| **Burst** | `20` | Management API limit only. How many requests can arrive back to back before the speed limit starts to apply |

The proxy limit uses only Requests and Window. For example, 100 requests every 60 seconds.

## Where the Numbers Come From

For the management API limit, Charon uses the first value it finds in this order:

1. **Saved setting.** A number you saved on the card. The card shows **Saved setting**.
2. **Environment.** A number set when Charon was installed (see the table below). The card shows **Environment**.
3. **Default.** The standard number from the table above. The card shows **Default**.

Click **Use default** to remove your saved number. Charon then falls back to the Environment value if one is set, or to the standard number if not.

The management API limit card warns you if the limit is under one request per second on average. The Charon web page makes many requests on its own, so a limit that low can slow it down.

### Environment Settings

These are for people who start Charon with Docker Compose. Add them under `environment:` in your compose file, then restart Charon.

| Name | What it sets |
| ---- | ------------ |
| `CHARON_SECURITY_RATELIMIT_REQUESTS` | Management API limit: requests per window |
| `CHARON_SECURITY_RATELIMIT_WINDOW` | Management API limit: window length in seconds |
| `CHARON_SECURITY_RATELIMIT_BURST` | Management API limit: burst |
| `CHARON_SECURITY_RATELIMIT_MODE` | Set to `enabled` to start with rate limiting on. Once you use the switch on the Security page, the switch decides |

Older names that start with `CERBERUS_` or `CPM_` still work. These settings only affect the management API limit. The proxy limit numbers come from the Rate Limiting card.

## Who Is Never Limited by the Management API Limit

- **Administrators signed in with their password** are never limited on the Security, Settings, or Config pages. You can always fix a tight limit from the page itself.
- **Signing in is never counted.** Signing in, the check that follows it, and the setup status check are not counted against the management API limit, so a tight limit cannot stop you from signing in again to change it. A wrong password is still throttled by the sign-in protection described above.
- **API keys get no exemption.** A key is always counted, even if it belongs to an administrator.

## Numbers Not Set

If rate limiting is on but the proxy limit's request count or window is empty or zero, Charon does not guess. The Security page shows the proxy limit as not applied, with the reason "thresholds unset", until you enter the numbers.

The management API limit never stops working this way. If its numbers are missing, it uses the standard numbers.

## What a Limited Visitor Sees

A visitor or program that goes over the limit gets a `429 Too Many Requests` response. It is told how many seconds to wait before trying again.

## Visitors Behind a Tunnel or Shared Network

Charon counts each visitor by their own address. It reads that address from your proxy's note only when the proxy is on your trusted list. If your site is reached through a tunnel or a proxy that is not trusted, every visitor can show the same address. They then share one limit, and a busy page can reach it quickly. List the proxy under **Trusted proxies** on the Security page, or raise the **Requests** number to give such visitors more room. See [Trusted Proxies](../configuration/trusted-proxies.md).

## Best Practices

- **Start Generous**: Begin with higher limits and tighten them based on what you see.
- **Watch the Logs**: Look for real users hitting the limit.
- **One Shared Proxy Limit**: The proxy limit uses the same numbers for every proxy host.
- **Combine with the WAF**: Rate limiting plus the Web Application Firewall gives layered protection.

## Related

- [Login Protection](login-protection.md): always-on protection for sign-in attempts
- [Access Control](access-control.md): IP-based access restrictions
- [CrowdSec Integration](crowdsec.md): automatic attacker blocking
- [Back to Features](../features.md)
