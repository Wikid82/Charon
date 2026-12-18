---
title: Features
description: Discover what makes Charon the easiest way to manage your reverse proxy. Explore automatic HTTPS, Docker integration, enterprise security, and more.
---

# Features

Charon makes managing your web applications simple. No command lines, no config files—just a clean interface that lets you focus on what matters: running your apps.

---

## 🎯 Core Features

### 🎯 Point & Click Management

Say goodbye to editing configuration files and memorizing commands. Charon gives you a beautiful web interface where you simply type your domain name, select your backend service, and click save. If you can browse the web, you can manage a reverse proxy.

Whether you're setting up your first website or managing dozens of services, everything happens through intuitive forms and buttons. No terminal required.

Each app can be reached over plain HTTP or over HTTPS. When you choose HTTPS, Charon checks the app's certificate by default. Charon has no option to skip that check, so apps with self-signed certificates should use HTTP.

→ [Learn More](features/web-ui.md)

---

### 🏠 App Launcher for Family & Friends

People you share apps with don't need to learn Charon. Each passthrough account signs in to a "Your apps" page with one tile per app it may open, and a click opens the app. Admins choose which apps each account sees.

→ [Learn More](features/user-accounts.md#passthrough-accounts-your-apps-page)

---

### 🖼️ App Icons

Give each app a picture so it's easy to spot. Choose from a library of self-hosted app icons, upload your own image or bring one in from a link and frame it in a square, pick a simple symbol with two colors, or use an emoji.

→ [Learn More](features/app-icons.md)

---

### 🗂️ Proxy Host Groups

Keep a large list of sites tidy by organizing your proxy hosts into groups. Drag and drop hosts between groups on the Proxy Hosts page, assign a group to several hosts at once, or just pick a group right from a host's create/edit form — whichever is quickest in the moment.

---

### ↪️ Redirection Hosts

Moved your site to a new domain, or retired an old one? Set up a Redirection Host to send visitors from an old address straight to the new one, with a proper HTTP redirect — no backend server, no dead links. Pick a status code (301, 302, 307, or 308), decide whether the original page/path should carry over, and Charon handles the SSL certificate for the old domain just like it would for a Proxy Host.

→ [Learn More](features/redirection-hosts.md)

---

### 🛤️ Path Routing

Run several apps on one domain. Add a Path such as `/deploy` to a proxy host, and only that part of your domain goes to that app. Everything else on the domain keeps going to your main host.

→ [Learn More](features/path-routing.md)

---

### 📑 Duplicate a Proxy Host

Setting up a similar site? Click **Duplicate** on any host to copy all its settings in one go. The copy starts turned off on a placeholder address like `copy.app.example.com`, so change it to your real domain before you turn it on. If the original uses a custom certificate, check that it covers your new domain, since it may not.

→ [Learn More](features/duplicate-proxy-host.md)

---

### 🔐 Automatic HTTPS Certificates

Every website deserves the green padlock. Charon automatically obtains free SSL certificates from Let's Encrypt or ZeroSSL, installs them, and renews them before they expire—all without you lifting a finger.

Your visitors get secure connections, search engines reward you with better rankings, and you never have to think about certificate management again.

→ [Learn More](features/ssl-certificates.md)

---

### 🌐 DNS Challenge for Wildcard Certificates

Need to secure `*.example.com` with a single certificate? Charon now supports DNS challenge authentication, letting you obtain wildcard certificates that cover all your subdomains at once.

**Supported Providers:**

- Cloudflare, AWS Route 53, DigitalOcean, Google Cloud DNS, Azure DNS
- Namecheap, GoDaddy, Hetzner, Vultr, DNSimple

Charon checks the addresses you enter for DNS providers and refuses ones that point back at the Charon host itself or at cloud-internal addresses.

Your credentials are stored securely with encryption, including notification and mail server credentials once you set an encryption key. Key rotation is something you start yourself from the Encryption page. External DNS provider plugins can be limited to a signature list you set, and they run from a verified private copy. More providers are on the roadmap — see the [DNS Providers Guide](guides/dns-providers.md) for details.

→ [Learn More](features/dns-challenge.md)

---

### 🔑 Future-Proof Connection Setup

Every secure (HTTPS) connection starts with your visitor's device and Charon agreeing on a secret key that scrambles the traffic. Today's math for that step is very hard for ordinary computers to crack. A powerful future quantum computer could, in theory, break it.

That creates a risk called "harvest now, decrypt later": someone records encrypted traffic today and tries to unlock it years from now. This is a long-term concern, not a practical threat to typical home or small-business traffic today.

Charon's proxy already uses a post-quantum-resistant key exchange by default, when the visitor's browser supports it (most modern browsers do). Recorded traffic can't be unlocked by breaking that step later. There's nothing to turn on or configure. This protects the key-agreement step only. Website certificates, which prove your site's identity, still use today's standard methods.

---

## 🐕 Cerberus Security Suite

Enterprise-grade protection that "just works." Cerberus bundles multiple security layers into one easy-to-manage system.

### 🔒 How Charon Keeps You Safe

Curious what's actually protecting your server, and why? From automatic HTTPS and encrypted secrets to CrowdSec's neighborhood-watch threat detection and login protection that slows down password guessing, this page walks through Charon's security philosophy in plain language — no jargon required.

→ [Learn More](features/security.md)

---

### 🚦 Login Protection

Charon slows down repeated sign-in attempts automatically, so trying lots of passwords gets nowhere. It also counts password checks made while signed in against each account, not just each device. It's on by default with nothing to set up, and administrators can check its status on the Security page.

→ [Learn More](features/login-protection.md) · [Trusted Proxies](configuration/trusted-proxies.md)

---

### 🧭 Trusted Proxies

Charon trusts only the proxies you list, so it sees your visitors' real addresses and no one can fake them. Add your proxy on the Security page.

→ [Learn More](configuration/trusted-proxies.md)

---

### 🎛️ Security Dashboard Toggles

Control your security modules with a single click. The Security Dashboard provides instant toggles for each security layer:

- **ACL Toggle** — Enable/disable Access Control Lists without editing config files
- **WAF Toggle** — Turn the Web Application Firewall on/off in real-time
- **Rate Limiting Toggle** — Turn on request speed limits for your sites and Charon's management interface instantly

**Key Features:**

- **Instant Updates** — Changes take effect immediately with automatic Caddy config reload
- **Persistent State** — Toggle settings persist across page reloads and container restarts
- **Optimistic UI** — Toggle changes reflect instantly with automatic rollback on failure
- **Performance Optimized** — 60-second cache layer minimizes database queries in middleware

---

### 🕵️ CrowdSec Integration

Protect your applications using behavior-based threat detection powered by a global community of security data. Bad actors get blocked automatically before they can cause harm.

Preset changes are backed up first and rolled back automatically if anything goes wrong, and CrowdSec's downloaded data now survives container recreation.

The CrowdSec file editor no longer lists CrowdSec's account and connection credential files, and backups are shown by name.

→ [Learn More](features/crowdsec.md) • [Setup Guide](guides/crowdsec-setup.md)

---

### 📊 CrowdSec Dashboard

See your security posture at a glance. The CrowdSec Dashboard shows attack trends, active bans, top offenders, and scenario breakdowns—all from within Charon's Security section.

**Highlights:**

- **Summary Cards** — Total bans, active bans, unique IPs, and top scenario at a glance
- **Interactive Charts** — Ban timeline, top attacking IPs, and attack type breakdown
- **Alerts Feed** — Live view of CrowdSec alerts with pagination
- **Time Range Selector** — Filter data by 1 hour, 6 hours, 24 hours, 7 days, or 30 days
- **Export** — Download decisions as CSV or JSON for external analysis

No SSH required. No CLI commands. Just open the Dashboard tab and see what's happening.

→ [Learn More](features/crowdsec.md)

---

### 🔐 Access Control Lists (ACLs)

Define exactly who can access what. Block specific countries, allow only certain IP ranges, or require authentication for sensitive applications. Fine-grained rules give you complete control.

- **Management access:** Choose which lists protect Charon's own interface, separately from your websites.

- **Country database card:** Admins can check, reload, or replace the country map from the Security page, without using a terminal.

→ [Learn More](features/access-control.md)

---

### 🚪 Require Charon Sign-In

Put Charon's own sign-in page in front of any app that has no login of its own. Only Charon users who are allowed on that host get through. Turn it on per proxy host after a one-time setup on the Security page.

→ [Learn More](features/forward-auth.md)

---

### 🔑 Require a Password

Put a simple username and password prompt in front of a proxy host, with no sign-in setup. It is a quick lock for an app you share with a few trusted people. Turn it on in the proxy host editor.

→ [Learn More](features/basic-auth.md)

---

### 🧱 Web Application Firewall (WAF)

Stop common attacks like SQL injection, cross-site scripting (XSS), and path traversal before they reach your applications. Powered by Coraza, the WAF protects your apps from the OWASP Top 10 vulnerabilities.

→ [Learn More](features/waf.md)

---

### 🧹 Request Filtering

Check each request to an app for common attack patterns, such as attempts to reach hidden files or to run commands through a web address. Choose **Block** to refuse matching requests, **Monitor** to only record them, or **Off** per app. New apps start on Block.

→ [Learn More](features/request-filtering.md)

---

### ⏱️ Rate Limiting

Prevent abuse by limiting how many requests a visitor or program can make, to your sites and to Charon's management interface. Stop brute-force attacks, API abuse, and resource exhaustion with simple, configurable limits.

→ [Learn More](features/rate-limiting.md)

---

## �️ Development & Security Tools

### 🔍 GORM Security Scanner

Automated static analysis that detects GORM security issues and common mistakes before they reach production. The scanner identifies ID leak vulnerabilities, exposed secrets, and enforces GORM best practices.

**Key Features:**

- **6 Detection Patterns** — ID leaks, exposed secrets, DTO embedding issues, and more
- **3 Operating Modes** — Report, check, and enforce modes for different workflows
- **Fast Performance** — Scans entire codebase in 2.1 seconds
- **Zero False Positives** — Smart GORM model detection prevents incorrect warnings
- **Lefthook Integration** — Catches issues before they're committed
- **VS Code Task** — Run security scans from the Command Palette

**Detects:**

- Numeric ID exposure in JSON (`json:"id"` on `uint`/`int` fields)
- Exposed API keys, tokens, and passwords
- Response DTOs that inherit model ID fields
- Missing primary key tags and foreign key indexes

**Usage:**

```bash
# Run via VS Code: Command Palette → "Lint: GORM Security Scan"
# Or via lefthook:
lefthook run pre-commit
```

---

### ⚡ Optimized CI Pipelines

Time is valuable. Charon's development workflows are tuned for efficiency, ensuring that security verifications only run when valid artifacts exist.

- **Smart Triggers** — Supply chain checks wait for successful builds
- **Zero Redundancy** — Eliminates wasted runs on push/PR events
- **Stable Feedback** — Reduces false negatives for contributors

→ [See Developer Guide](guides/supply-chain-security-developer-guide.md)

---

## �🛡️ Security & Headers

### 🛡️ HTTP Security Headers

Modern browsers expect specific security headers to protect your users. Charon automatically adds industry-standard headers including:

- **Content-Security-Policy (CSP)** — Prevents code injection attacks
- **Strict-Transport-Security (HSTS)** — Enforces HTTPS connections
- **X-Frame-Options** — Stops clickjacking attacks
- **X-Content-Type-Options** — Prevents MIME-type sniffing

One toggle gives your application the same security posture as major websites.

→ [Learn More](features/security-headers.md)

---

### 🔗 Smart Proxy Headers

Your backend applications need to know the real client IP address, not Charon's. Standard headers like `X-Real-IP`, `X-Forwarded-For`, and `X-Forwarded-Proto` are added automatically, ensuring accurate logging and proper HTTPS enforcement.

→ [Learn More](features/proxy-headers.md)

---

## 🐳 Docker & Integration

### 🐳 Docker Auto-Discovery

Already running apps in Docker? Charon automatically finds your containers and offers one-click proxy setup. No manual configuration, no port hunting—just select a container and go.

Connect Docker with **Orthrus** (recommended: a small helper holds the Docker socket so Charon never does), or mount the Docker socket directly (still fully supported). Works for Docker on the same machine or on other machines, perfect for managing multiple machines from a single dashboard. If no socket is mounted, the "Local (Docker Socket)" choice in the Proxy Host form is greyed out.

→ [Learn More](features/docker-integration.md)

---

### Orthrus — Remote Tunnel Agent

Your HomeLab is behind a firewall? Orthrus is a small agent you install on any remote machine. It dials outward to Charon over a secure connection — no open inbound ports required. Once connected, Charon can discover and proxy Docker containers on that machine just like local ones. The agent runs as a low-privilege user, not as the machine's administrator.

→ [Learn More](features/orthrus.md)

---

### �🔀 Hecate Tunnel & Pathway Manager

Connect servers that sit behind firewalls or NAT routers—no open inbound ports required. Choose how each Source reaches Charon from three simple connection modes, all managed from the Sources page.

**Connection Modes:**

- **Direct** — Type in a hostname or IP address manually
- **Agent** — Pick an Orthrus agent; Charon figures out the address automatically based on the agent's network assignment
- **Provider** — Pick a VPN/tunnel network and a specific device on it directly, without needing an agent

**Provider Management:**

Each tunnel provider (Tailscale, Cloudflare, NetBird, ZeroTier) shows its configured tunnels directly on the provider card. Click the settings icon next to any tunnel to edit it without leaving the page.

**Orthrus Agent + Provider Assignment:**

Each Orthrus agent can be assigned a provider tunnel and a specific device (or public hostname for Cloudflare). Once assigned, Charon remembers the address—so when you add a Source using that agent, the connection details fill in automatically.

A step-by-step install wizard walks you through deploying the Orthrus agent (Docker Compose or Kubernetes). Each Source shows a live status badge so you can see connection health at a glance.

→ [Learn More](features/hecate.md)

---

### �📥 Caddyfile Import

Migrating from another Caddy setup? Import your existing Caddyfile configurations with one click. Your existing work transfers seamlessly—no need to start from scratch.

→ [Learn More](features/caddyfile-import.md)

---

### � Nginx Proxy Manager Import

Migrating from Nginx Proxy Manager? Import the proxy hosts from an NPM JSON export file. Charon carries over domains, upstream servers, SSL forcing, WebSocket, HTTP/2, HSTS, enabled state, and Block Exploits, and shows a preview before committing. Direct database import is not supported yet.

---

### 📄 JSON Configuration Import

Import configurations from generic JSON exports or Charon backup files. Supports both Charon's native export format and Nginx Proxy Manager format with automatic detection. Charon's format also carries each host's enabled state, Block Exploits (with monitor), HTTP/2, HSTS, application, and WAF settings. Advanced config is not imported. Perfect for restoring backups or migrating between Charon instances.

---

### �🔌 WebSocket Support

Real-time applications like chat servers, live dashboards, and collaborative tools work out of the box. Charon handles WebSocket connections automatically with no special configuration needed.

→ [Learn More](features/websocket.md)

---

## 📊 Monitoring & Observability

### 📊 Uptime Monitoring

Know immediately when something goes wrong. Charon continuously monitors your applications and alerts you when a service becomes unavailable. Give each monitor its own check interval, view uptime history and response times at a glance, and let old check history clean itself up automatically on a retention window you choose.

→ [Learn More](features/uptime-monitoring.md)

Planning disk space for many monitors? See [Performance and Sizing](guides/performance-and-sizing.md).

For contributors: how the uptime summary queries behave on large installs is measured in [Database performance](https://github.com/StyxWorks/charon/blob/main/docs/performance/database.md).

### 🗄️ Automatic Database Maintenance

Charon keeps its database small on its own. An older database with a lot of wasted space is optimized automatically at startup, only when it is worthwhile, and your proxies keep running meanwhile. The Database page under Tasks shows the size and, if you like, lets you ask for it at the next restart.

→ [Learn More](database-maintenance.md)

---

### 📋 Real-Time Logs

Watch requests flow through your proxy in real-time. Filter by domain, status code, or time range to troubleshoot issues quickly. All the visibility you need without diving into container logs. Need to look back? The Log Viewer on the Tasks → Logs page lets you browse saved log files — click any column header to sort them, and download a file with one click.

→ [Learn More](features/logs.md)

---

### 📈 Dashboard Statistics

See exactly how your sites are performing — right from the home screen. The Dashboard Statistics section shows request counts, which of your sites are busiest, how your traffic breaks down by response type, and a heads-up when any SSL certificate is getting close to its expiry date.

**Highlights:**

- **Live updates** — Charts refresh automatically as new traffic arrives; no manual refresh needed
- **Traffic overview** — Total requests over the last 24 hours, 7 days, and 30 days
- **Top sites** — Ranked list of your busiest proxy hosts
- **Response health** — Breakdown of successful responses versus errors at a glance
- **Cert expiry warnings** — See which certificates are expiring soon before visitors notice
- **Service health** — A single indicator showing whether stats collection is running normally
- **Privacy-safe** — Visitor IP addresses are never stored; only an anonymized fingerprint is kept

---

### 🔔 Notifications

Get alerted when it matters. Charon sends notifications through Discord, Gotify, Ntfy, Pinglet, Pushover, Slack, Telegram, Email, Custom Webhook, and Web Push providers. Choose a built-in JSON template or write your own to control exactly what your alerts look like, or turn on Web Push for alerts that land right on your phone or computer — no extra app required.

→ [Learn More](features/notifications.md)

---

## 🛠️ Administration

### 👥 User Accounts & Roles

Charon has administrators, who can change anything, and standard users, who manage proxy hosts and can view most settings but can't touch security-sensitive configuration. There's no public sign-up page — an admin adds every account, by email invite or directly, and the first administrator is created during initial setup.

→ [Learn More](features/user-accounts.md)

---

### 💾 Backup & Restore

Your configuration is valuable. Charon makes it easy to backup your entire setup and restore it when needed—whether you're migrating to new hardware or recovering from a problem. Backups include a validated, checksummed archive format, configurable scheduling, optional passphrase encryption, and automatic copies to S3, SFTP, WebDAV, Dropbox, or Google Drive. WebDAV destinations use `https://` unless you allow plain HTTP for that one destination.

→ [Learn More](features/backup-restore.md) • [Connecting Dropbox/Google Drive](features/backup-remote-oauth-setup.md) • [Disaster Recovery Guide](features/disaster-recovery.md)

---

### ⚡ Zero-Downtime Updates

Make changes without interrupting your users. Update domains, modify security rules, or add new services instantly. Your sites stay up while you work—no container restarts needed.

→ [Learn More](features/live-reload.md)

---

### 🌍 Multi-Language Support

Charon speaks your language. The interface is available in English, Spanish, French, German, and Chinese. Switch languages instantly in settings—no reload required.

→ [Learn More](features/localization.md)

---

### 🎨 Themes & Personalization

Make Charon look exactly the way you want. Choose from five built-in themes — Dark, Light, High Contrast Dark, High Contrast Light, and Solarized — or design your own with a full color picker. Your theme is remembered and applied the instant the page loads, with no flicker or flash.

**What you can do:**

- **Theme Gallery** — Open Settings > Appearance to browse all themes as visual preview cards. Hover over any card to see it applied live before you commit to it.
- **Follow System** — Turn this on and Charon automatically switches between light and dark to match your operating system's setting.
- **Custom Colors** — Not happy with the built-in options? Pick any color you like for every part of the interface.
- **Import & Export** — Save your custom theme as a file and share it with others, or load a theme someone else created. Great for backups too.
- **Logo Customization** — Upload your own image or paste a URL to replace the Charon logo in the sidebar with something that feels like home.
- **Banner Image** — Upload a custom banner image (PNG, JPG, GIF, or WebP, up to 5 MB) to display across the top of the app. Preview it before saving, and remove it any time — all from Settings > Appearance.
- **Named Custom Themes** — Build your own color theme from scratch, give it a name, and save it. You can create as many as you like, switch between them, edit them later, or delete ones you no longer need. Find it under Settings > Appearance.

→ [Learn More](features/ui-themes.md)

---

### 🆕 What's New

Never wonder what changed after an update. The next time you log in after Charon updates, a "What's New" popup shows you exactly what's new — new features, fixes, and improvements — since you were last here.

- **Automatic** — Content is generated straight from the release history, so there's never any manual changelog writing to fall behind on
- **Nightly and development too** — Development and nightly builds show the popup too, for releases up to the one they are based on
- **Short and sweet** — The popup shows at most the 3 newest releases you haven't seen yet
- **Your call** — Don't want the popup? Turn it off anytime in Settings > Appearance
- **Revisit anytime** — Missed it, or just want to look back? Click the "What's New" link in Settings > Appearance to browse the full history, 10 releases at a time

---

### 💬 Feedback Widget

Found a bug or have an idea? The feedback button sits in the corner of every page—click it to report a bug or request a feature on GitHub without leaving Charon. No copy-pasting URLs, no digging through bookmarks—just click and go.

→ [Open an Issue](https://github.com/StyxWorks/charon/issues)

---

## 🤖 Automation & API

### 🤖 REST API

Automate everything. Charon's comprehensive REST API lets you manage hosts, certificates, security rules, and settings programmatically. Perfect for CI/CD pipelines, Infrastructure as Code, or custom integrations.

→ [Learn More](features/api.md)

---

## 🔒 Supply Chain Security

### 🔒 Verified Builds

Know exactly what you're running. Charon container images include:

- **Digital signatures** — Verify the image hasn't been tampered with
- **Software Bill of Materials (SBOM)** — A parts list of the software inside the image

Step-by-step checks are in the [Supply Chain Security guide](guides/supply-chain-security-user-guide.md).

→ [Learn More](features/supply-chain-security.md)

---

## 🚀 Deployment

### 🚀 Zero-Dependency Deployment

One container. No external databases. No extra services. Just pull the image and run. Charon includes everything it needs, making deployment as simple as it gets.

→ [Learn More](https://github.com/StyxWorks/charon/blob/main/README.md#quick-start-5-minutes)

---

### 💯 100% Free & Open Source

No premium tiers. No feature paywalls. No usage limits. Everything you see here is yours to use forever, backed by the MIT license.

→ [View on GitHub](https://github.com/StyxWorks/charon)

---

## What's Next?

Ready to get started? Check out our [Quick Start Guide](https://github.com/StyxWorks/charon/blob/main/README.md#quick-start-5-minutes) to have Charon running in minutes.

Have questions? Visit our [Documentation](getting-started.md) or [open an issue](https://github.com/StyxWorks/charon/issues) on GitHub.
