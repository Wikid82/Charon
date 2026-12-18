# Notification System

Charon's notification system keeps you informed about important events in your infrastructure. With flexible JSON templates and support for multiple providers, you can customize how and where you receive alerts.

## Overview

Notifications can be triggered by various events:

- **SSL Certificate Events**: Issued, renewed, failed, or expiring soon
- **Uptime Monitoring**: Host status changes (up/down)
- **Security Events**: Requests that Charon itself refuses, such as WAF, CrowdSec, rate limit and access list blocks (see [Security Events](#security-events))
- **System Events**: Configuration changes, backup completions

## Supported Services

| Service | JSON Templates | Native API | Rich Formatting |
| --------- | ---------------- | ------------ | ----------------- |
| **Discord** | ✅ Yes | ✅ Webhooks | ✅ Embeds |
| **Slack** | ✅ Yes | ✅ Webhooks | ✅ Native Formatting |
| **Gotify** | ✅ Yes | ✅ HTTP API | ✅ Priority + Extras |
| **Pushover** | ✅ Yes | ✅ HTTP API | ✅ Priority + Sound |
| **Ntfy** | ✅ Yes | ✅ HTTP API | ✅ Priority + Tags |
| **Pinglet** | ✅ Yes | ✅ HTTP API | ✅ Priority + Level |
| **Telegram** | ✅ Yes | ✅ Bot API | ✅ Rich Text |
| **Custom Webhook** | ✅ Yes | ✅ HTTP API | ✅ Template-Controlled |
| **Web Push** | ✅ Yes | ✅ Browser Push | ✅ Native OS/Browser Notifications |
| **Email** | ❌ No | ✅ SMTP | ✅ HTML Branded Templates |

Additional providers are planned for later staged releases.

### How Notifications Are Sent

- **Your settings stay put.** Each provider keeps the On or Off setting you choose, across restarts and after you restore a backup. At start-up Charon turns off only providers of a type it cannot send to.
- **Sends run in the background.** A notification triggered by a proxy host, domain, certificate or remote server change still goes out if you close the page or move to another page before it finishes.
- **Each send has a time limit.** A send stops after 60 seconds if the destination does not answer. For Web Push, all browsers of one provider share a total limit of 3 minutes.
- **Sends stop at shutdown.** When Charon shuts down, any send still in progress stops.
- **Certificate expiry messages repeat daily.** Expiry and expiring-soon messages go to providers with **Certificates** ticked. Charon sends one for each certificate that is expiring or expired, once a day, for as long as that stays true. An expired certificate that is never replaced keeps sending.

### Security Events

Security events tell you when Charon itself refuses a request. Four kinds exist:

- **Web application firewall**: the firewall blocked a request to one of your sites
- **Access list**: an access list refused a request, either to one of your sites or to Charon's own page. Address blocks on your sites are reported here too.
- **Rate limit**: a rate limit refused a request because the address sent too many
- **CrowdSec**: CrowdSec blocked an address it has flagged

Only requests that Charon refuses count. If your own app answers with a `403` or `429` error, that is normal traffic from your app and no security event is sent.

**Turning them on:**

1. Go to **Settings** → **Notifications**
2. Open the provider you want to use, or click **"Add Provider"**
3. Tick the security events that provider should receive: **Web application firewall**, **Access list**, **Rate limit** and/or **CrowdSec**
4. Save

Every provider type can receive security events, including Discord, Slack, Gotify, Pushover, Ntfy, Pinglet, Telegram, Custom Webhook, Web Push and Email. All four boxes start off. The boxes on each provider are the only control. There is no separate on/off switch anywhere else.

**How alerts are grouped:** one client can cause many refusals in a short time, so Charon groups them:

- For Charon's own page, you get at most one notification per kind each minute.
- For your proxied sites, you get at most one notification per kind every 5 minutes.
- The next notification of that kind tells you how many more refusals happened since the last one, for example: "3 more of this kind since the last notification."

**Timing:** a box you tick starts working within a few seconds. If another provider already receives that kind, the new provider may wait up to one grouping period (1 minute for Charon's page, 5 minutes for proxied sites) before its first notification of that kind.

**Example message** (in the minimal template):

```text
Web application firewall blocked a request: The web application firewall blocked a request from 203.0.113.42 to example.com.
```

> **Providers that already have a box ticked:** a provider with a security event box ticked when you update Charon starts receiving that kind of notification. Nothing else needs to be set up, but review those boxes under **Settings** → **Notifications** so you know which providers will send alerts.

### Email Notifications

Email notifications send HTML-branded alerts directly to one or more email addresses using your SMTP server.

**Setup:**

1. Navigate to **Settings** → **SMTP** and configure your mail server connection
2. Go to **Settings** → **Notifications** and click **"Add Provider"**
3. Select **Email** as the service type
4. Enter one or more recipient email addresses
5. Configure notification triggers and save

Email notifications use built-in HTML templates with Charon branding — no JSON template editing is required.

### Why JSON Templates?

JSON templates give you complete control over notification formatting, allowing you to:

- **Customize appearance**: Use rich embeds, colors, and formatting
- **Add metadata**: Include custom fields, timestamps, and links
- **Optimize visibility**: Structure messages for better readability
- **Integrate seamlessly**: Match your team's existing notification styles

## Keeping Your Tokens and Passwords Safe

Notification provider tokens, the mail server password and Web Push subscription secrets are locked with your encryption key when `CHARON_ENCRYPTION_KEY` is set. To learn how to set and change that key, see [Encryption Key Rotation](key-rotation.md).

Without that key, these values keep working exactly as you entered them. Charon writes one warning to its log at each start, with the number of values stored that way. Set the key and restart Charon to lock them.

After going back to an older version of Charon, enter notification provider tokens and the mail server password again, and have each device subscribe to Web Push again.

## Configuration

### Basic Setup

1. Navigate to **Settings** → **Notifications**
2. Click **"Add Provider"**
3. Select your service type
4. Enter the webhook URL
5. Configure notification triggers
6. Save your provider

Every provider type is set up on this same page, including Gotify and its token. Charon accepts the token here and stores it locked with your encryption key when one is set.

> **Receivers on the same host:** Notification webhooks cannot target loopback addresses (`localhost`, `127.0.0.1`, `::1`). If your receiver runs on the same machine as Charon, use the host's non-loopback address instead (for example its LAN IP or a Docker network hostname).

### JSON Template Support

For JSON-based services (Discord, Slack, Gotify, and Custom Webhook), you can choose from three template options. Email uses its own built-in HTML templates and does not use JSON templates.

#### 1. Minimal Template (Default)

The essentials: message, title, time and event type.

```json
{
  "message": {{toJSON .Message}},
  "title": {{toJSON .Title}},
  "time": {{toJSON .Time}},
  "event": {{toJSON .EventType}}
}
```

**Use when:**

- You want low-noise notifications
- Space is limited (mobile notifications)
- Only essential info is needed

#### 2. Detailed Template

Everything in the minimal template, plus host and service details when the event has them:

```json
{
  "title": {{toJSON .Title}},
  "message": {{toJSON .Message}},
  "time": {{toJSON .Time}},
  "event": {{toJSON .EventType}},
  "host": {{toJSON (index .Data "HostName")}},
  "host_ip": {{toJSON (index .Data "HostIP")}},
  "service_count": {{toJSON (index .Data "ServiceCount")}},
  "services": {{toJSON (index .Data "Services")}},
  "data": {{toJSON .Data}}
}
```

**Use when:**

- You need full event context
- Multiple team members review notifications
- Historical tracking is important

#### 3. Custom Template

Create your own template with complete control over structure and formatting.

**Use when:**

- Standard templates don't meet your needs
- You have specific formatting requirements
- Integrating with custom systems

## Service-Specific Examples

### Discord Webhooks

Discord supports rich embeds with colors, fields, and timestamps.

#### Basic Embed

```json
{
  "embeds": [{
    "title": {{toJSON .Title}},
    "description": {{toJSON .Message}},
    "color": 2326507,
    "timestamp": {{toJSON .Time}}
  }]
}
```

#### Advanced Embed with Fields

```json
{
  "username": "Charon Alerts",
  "avatar_url": "https://example.com/charon-icon.png",
  "embeds": [{
    "title": {{toJSON (printf "🚨 %s" .Title)}},
    "description": {{toJSON .Message}},
    "color": 2326507,
    "timestamp": {{toJSON .Time}},
    "fields": [
      {
        "name": "Event Type",
        "value": {{toJSON .EventType}},
        "inline": true
      }
    ],
    "footer": {
      "text": "Charon Notification System"
    }
  }]
}
```

**Available Discord Colors:**

- `2326507` - Blue (info)
- `15158332` - Red (error)
- `16776960` - Yellow (warning)
- `3066993` - Green (success)

### Slack Webhooks

Slack notifications send messages to a channel using an Incoming Webhook URL.

**Setup:**

1. In Slack, go to **[Your Apps](https://api.slack.com/apps)** → **Create New App** → **From scratch**
2. Under **Features**, select **Incoming Webhooks** and toggle it **on**
3. Click **"Add New Webhook to Workspace"** and choose the channel to post to
4. Copy the Webhook URL (it looks like `https://hooks.slack.com/services/T.../B.../...`)
5. In Charon, go to **Settings** → **Notifications** and click **"Add Provider"**
6. Select **Slack** as the service type
7. Paste your Webhook URL into the **Webhook URL** field
8. Optionally enter a channel display name (e.g., `#alerts`) for easy identification
9. Configure notification triggers and save

> **Security:** Your Webhook URL is stored securely and is never shown in API responses. The settings page only shows a `has_token: true` indicator, so your URL stays private even if someone gains read-only access to the API.

#### Basic Message

```json
{
  "text": {{toJSON (printf "%s: %s" .Title .Message)}}
}
```

#### Formatted Message with Context

```json
{
  "text": {{toJSON (printf "*%s*\n%s\n\n• Event: %s\n• Time: %s" .Title .Message .EventType .Time)}}
}
```

**Slack formatting tips:**

- Use `*bold*` for emphasis
- Use `\n` for line breaks
- Use `•` for bullet points
- Slack automatically linkifies URLs

### Pushover

Pushover delivers push notifications directly to your iOS, Android, or desktop devices.

**Setup:**

1. Create an account at [pushover.net](https://pushover.net) and install the Pushover app on your device
2. From your Pushover dashboard, copy your **User Key**
3. Create a new **Application/API Token** for Charon
4. In Charon, go to **Settings** → **Notifications** and click **"Add Provider"**
5. Select **Pushover** as the service type
6. Enter your **Application API Token** in the token field
7. Enter your **User Key** in the User Key field
8. Configure notification triggers and save

> **Security:** Your Application API Token is stored securely and is never shown in API responses.

#### Basic Message

```json
{
  "title": {{toJSON .Title}},
  "message": {{toJSON .Message}}
}
```

#### Message with Priority

```json
{
  "title": {{toJSON .Title}},
  "message": {{toJSON .Message}},
  "priority": 1
}
```

**Pushover priority levels:**

- `-2` - Lowest (no sound or vibration)
- `-1` - Low (quiet)
- `0` - Normal (default)
- `1` - High (delivered even during quiet hours)

> **Note:** Emergency priority (`2`) is not supported and will be rejected with a clear error.

### Ntfy

Ntfy delivers push notifications to your phone or desktop using a simple HTTP-based publish/subscribe model. Works with the free hosted service at [ntfy.sh](https://ntfy.sh) or your own self-hosted instance.

**Setup:**

1. Pick a topic name (or use an existing one) on [ntfy.sh](https://ntfy.sh) or your self-hosted server
2. In Charon, go to **Settings** → **Notifications** and click **"Add Provider"**
3. Select **Ntfy** as the service type
4. Enter your Topic URL (e.g., `https://ntfy.sh/charon-alerts` or `https://ntfy.example.com/charon-alerts`)
5. (Optional) Add an access token if your topic requires authentication
6. Configure notification triggers and save

> **Security:** Your access token is stored securely and is never shown in API responses.

#### Basic Message

```json
{
  "topic": "charon-alerts",
  "title": {{toJSON .Title}},
  "message": {{toJSON .Message}}
}
```

#### Message with Priority and Tags

```json
{
  "topic": "charon-alerts",
  "title": {{toJSON .Title}},
  "message": {{toJSON .Message}},
  "priority": 4,
  "tags": ["rotating_light"]
}
```

**Ntfy priority levels:**

- `1` - Min
- `2` - Low
- `3` - Default
- `4` - High
- `5` - Max (urgent)

### Pinglet

Pinglet sends alerts to your phone through the Pinglet service at [pinglet.dev](https://pinglet.dev). Think of it as a mailbox: Charon drops each alert into a **topic** (a named mailbox you choose), and Pinglet delivers it to you.

**Step 1: Get your Pinglet details**

1. Go to [pinglet.dev](https://pinglet.dev) and create an account.
2. Choose a **namespace**. This is your account's name on Pinglet, like `acme` in `pinglet.dev/acme/alerts`.
3. Choose a **topic**. This is the mailbox name for these alerts, like `alerts`. Use only lower-case letters, numbers, `-` or `_`, up to 32 characters. The first letter and the last letter must be a letter or number. Pinglet creates the topic the first time Charon sends an alert.
4. Create an **API key** in your Pinglet account. An API key is a password that lets Charon post to your topic. Copy it before you leave the page.

**Step 2: Connect Pinglet in Charon**

1. Go to **Settings** → **Notifications** and click **"Add Provider"**
2. Under **Provider Type**, select **Pinglet**
3. Enter a **Name** (any label, such as "Phone alerts")
4. Enter your **Namespace** and **Topic**
5. Paste your **API key** into the **API key** box. Charon keeps it hidden and never shows it again.
6. Tick the events you want sent to Pinglet, then click **Save**

**Step 3: Send a test**

Click **Send Test Notification** on the Pinglet row. If the test message reaches your phone, you're all set.

#### Advanced options

Open the closed **Advanced** section on the form to change these. You can leave them alone to start.

- **Priority:** how urgent the alert feels. Choose **Default**, **Silent**, **Normal** or **Urgent**.
- **Level:** the kind of alert. Choose **Default**, **Info**, **Success**, **Warning** or **Error**.
- **Custom server URL:** leave this blank to use pinglet.dev. Only fill it in if Pinglet tells you to.

> **Important:** If you change the Custom server URL, Charon asks you to enter the API key again before you can save. This keeps your key from being sent to an address you didn't type in on purpose.

#### Message templates

For Pinglet, Charon offers two built-in templates, **Minimal** and **Detailed**. Minimal sends the title and message. Detailed also adds the host name, host IP address and service count.

> **Note:** Detailed puts its extra details in a `data` field. That field may need a Pinglet Pro account. Free accounts may ignore it or reject the message. If you write your own **custom** template, it must include `"message"`. It may also set `"priority"` or `"level"`, using lower-case values such as `"urgent"` or `"warning"`.

#### Pinglet troubleshooting

**Message:** `Provider rejected authentication. Verify your credentials`

**Solution:** Your API key is wrong, or it was deleted in Pinglet. Create a new API key in your Pinglet account, then edit the provider in Charon and enter the new key.

**Message:** `Pinglet settings are invalid. Edit the provider and check the namespace, topic, server URL and template`

**Solution:** Check each field against the rules in Step 1. A topic must follow the lower-case rule, and a namespace may not contain spaces. If you use a custom template, make sure it includes `"message"`.

#### Going back to an older version of Charon

If you go back to a Charon version that doesn't know about Pinglet, your Pinglet providers stop sending and show as not supported. They are not deleted. Upgrading again usually restarts sending on its own. If a provider shows as disabled after you upgrade, turn it back on yourself.

#### Pinglet notes for administrators

Charon has no on-screen switch to turn off Pinglet sending for everyone. An administrator can turn it off with a settings request to the Charon API, using the setting `feature.notifications.service.pinglet.enabled`:

```json
{"key": "feature.notifications.service.pinglet.enabled", "value": "false"}
```

Send this to `POST /api/v1/settings` while signed in as an administrator. Charon checks this setting before every send, so no restart is needed. To turn Pinglet sending back on, send the same request with `"value": "true"`.

### Web Push

Web Push sends alerts straight to your phone or computer as a native notification — the same kind of pop-up you get from any app — with nothing to install and no third-party account to sign up for. It works right in your browser.

Web Push has two steps: an administrator turns it on for the whole Charon instance (once), and then each person subscribes their own individual devices.

#### Step 1: Turn on Web Push (admin, once)

1. Go to **Settings** → **Notifications**
2. Find the **Web Push** card
3. Enter a **Name** (any label you like, e.g. "Browser Push")
4. Enter a **Contact URI** — this is just a contact address (an email like `mailto:admin@example.com`, or a webpage like `https://example.com`) that the browser's push service may use to reach you if something goes wrong. It's not shown to anyone else.
5. Click **Provision Web Push**

That's it — Web Push is now available for everyone with a Charon account to subscribe to.

> **Note:** This only needs to happen once. There's currently no way to regenerate these keys later — doing so would silently disconnect every device that has already subscribed — so treat this as a one-time setup step rather than something to redo.

#### Step 2: Subscribe your device (every user, on every device)

Once Web Push is turned on, anyone with a Charon account — not just administrators — can subscribe their own browser:

1. Go to **Settings** → **Notifications**
2. In the **Web Push** card, click **Enable push notifications on this device**
3. Your browser will show a permission prompt — click **Allow**
4. Your device now appears in the **Subscribed devices** list, and you'll start receiving alerts there

**What "per-device" means:** each browser you enable this on is its own independent subscription. If you enable it on your phone's browser and your laptop's browser, both receive alerts — turning one off doesn't affect the other. If you switch to a different browser, or clear your browser's site data, that subscription is gone and you'll need to click **Enable push notifications on this device** again from the new browser.

To stop receiving alerts on a device, find it in the **Subscribed devices** list and click the trash icon next to it.

#### Troubleshooting: no permission prompt appeared

If clicking **Enable push notifications on this device** doesn't show a permission prompt, your browser or operating system is blocking notifications at the system level — this happens outside Charon and isn't something Charon controls. Check your browser's site settings and your operating system's notification settings to make sure notifications aren't already blocked for this site.

## Planned Provider Expansion

Additional providers are planned for later staged
releases. This page will be expanded as each provider is validated and released.

## Template Variables

JSON templates can use these variables:

| Variable | Description | Example |
| ---------- | ------------- | --------- |
| `{{.Title}}` | Event title | "Proxy Host Created" |
| `{{.Message}}` | Event message and details | "A new proxy host was successfully created." |
| `{{.EventType}}` | Type of event | `proxy_host`, `remote_server`, `domain`, `cert`, `cert_expiry`, `uptime` |
| `{{.Time}}` | When the notification was sent | "2025-12-24T10:30:00Z" |

Wrap a value in `toJSON`, as in `{{toJSON .Message}}`, and leave out the surrounding quotes. `toJSON` adds them and keeps the result valid when a message contains quotes or several lines.

A variable that is not listed here shows up as `<no value>`.

### Uptime "Down" Details

Uptime alerts about services going down also carry these details. Other events leave them empty (`null`).

| Variable | Description |
| ---------- | ------------- |
| `{{toJSON (index .Data "HostName")}}` | Name of the affected host |
| `{{toJSON (index .Data "HostIP")}}` | Address of the affected host (not included in every alert) |
| `{{toJSON (index .Data "ServiceCount")}}` | Number of services that are down |
| `{{toJSON (index .Data "Services")}}` | List of the services that are down |

> **Note:** The **Preview** button cannot yet show templates that use these details ([#2143](https://github.com/StyxWorks/charon/issues/2143)). Use **Send Test Notification** to check them.

### Security Events

- `{{.Title}}` and `{{.Message}}` - A short title, and a sentence naming the client address and the site it tried to reach
- `{{.EventType}}` - `security_waf`, `security_acl`, `security_rate_limit` or `security_crowdsec`
- `{{.Time}}` - When the notification was sent, for example `2025-12-24T10:30:00Z`

## Webhook and Service Providers

Each service has its own provider type with matching templates. A Discord channel, for example, is set up like this:

```text
Type: discord
URL: https://discord.com/api/webhooks/...
Template: minimal, detailed, or custom
```

To move a provider that uses the generic `webhook` type to a service type:

1. Add a new provider of the service type (for example `discord`)
2. Select a template (minimal, detailed, or custom)
3. Send a test notification
4. Save the new provider, then delete the old one

Every provider type listed in the table above can send notifications, including Gotify and Custom Webhook.

### Review Security Event Boxes

Providers with security event boxes ticked receive security notifications. Open **Settings** → **Notifications** to review those boxes.

## Validation Coverage

Charon's test suite includes payload-focused notification tests to catch
formatting and delivery problems across provider types before release.

### Testing Your Template

Before saving, always test your template:

1. Click **"Send Test Notification"** in the provider form
2. Check your Discord channel
3. Verify formatting, colors, and all fields appear correctly
4. Adjust template if needed
5. Test again until satisfied

## Troubleshooting

### Template Validation Errors

**Error:** `Invalid JSON template`

**Solution:** Validate your JSON using a tool like [jsonlint.com](https://jsonlint.com). Common issues:

- Missing closing braces `}`
- Trailing commas
- Unescaped quotes in strings

**Symptom:** A message shows `<no value>`, or Charon reports invalid JSON

**Solution:** Use only the [template variables](#template-variables) listed above.

### Notification Not Received

**Checklist:**

1. ✅ Provider is enabled
2. ✅ Event type is configured for notifications
3. ✅ Webhook URL is correct
4. ✅ Discord is online
5. ✅ Test notification succeeds
6. ✅ Check Charon logs for errors: `docker logs charon | grep notification`

### Discord Embed Not Showing

**Cause:** Embeds require specific structure.

**Solution:** Ensure your template includes the `embeds` array:

```json
{
  "embeds": [
    {
      "title": {{toJSON .Title}},
      "description": {{toJSON .Message}}
    }
  ]
}
```

## Best Practices

### 1. Start Simple

Begin with the **minimal** template and only customize if you need more information.

### 2. Test Thoroughly

Always test notifications before relying on them for critical alerts.

### 3. Use Color Coding

Consistent colors help quickly identify severity:

- 🔴 Red: Errors, outages
- 🟡 Yellow: Warnings
- 🟢 Green: Success, recovery
- 🔵 Blue: Informational

### 4. Group Related Events

Use separate providers, of any type, for different kinds of events:

- Critical alerts → one provider (with mentions)
- Info notifications → another provider (general channel)
- Security events → a provider for your security channel

### 5. Rate Limit Awareness

Be mindful of service limits:

- **Discord**: 5 requests per 2 seconds per webhook
- **Slack**: 1 request per second per webhook
- **Email**: Subject to your SMTP server's sending limits

### 6. Keep Templates Maintainable

- Document custom templates
- Version control your templates
- Test after service updates

## Advanced Use Cases

### Routing by Event

Create separate providers for different kinds of events:

```text
Provider: Discord Critical
Events: uptime, security
Template: custom, with an @everyone mention

Provider: Discord Info
Events: proxy hosts, certificates
Template: minimal
```

### Conditional Formatting

Use template logic to change the message by event type:

```json
{
  "embeds": [{
    "title": {{toJSON .Title}},
    "description": {{toJSON .Message}},
    "color": {{if eq .EventType "cert_expiry"}}16776960{{else}}2326507{{end}}
  }]
}
```

### Integration with Automation

Forward notifications to automation tools:

```json
{
  "webhook_type": "charon_notification",
  "trigger_workflow": true,
  "data": {
    "event": {{toJSON .EventType}},
    "host": {{toJSON (index .Data "HostName")}},
    "summary": {{toJSON .Message}}
  }
}
```

## Additional Resources

- [Discord Webhook Documentation](https://discord.com/developers/docs/resources/webhook)
- [Charon Security Guide](../security.md)

## Need Help?

- 💬 [Ask in Discussions](https://github.com/StyxWorks/charon/discussions)
- 🐛 [Report Issues](https://github.com/StyxWorks/charon/issues)
- 📖 [View Full Documentation](https://styxworks.github.io/charon/)
