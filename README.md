<p align="center">
  <img src="https://raw.githubusercontent.com/StyxWorks/charon/refs/heads/main/frontend/public/banner.webp" alt="Charon — self-hosted reverse proxy manager and web UI for Caddy" width="350">
</p>

<h1 align="center">Charon</h1>

<p align="center">
  <strong>Your server, your rules—without the headaches.</strong>
</p>

<p align="center">
  Manage reverse proxies with a clean web interface.<br>
  No config files. No cryptic syntax. No networking degree required.
</p>

Charon has moved. If your image name contains wikid82, change it to styxworks (for example, styxworks/charon). The old image will stop receiving updates on March 31, 2027.

Step-by-step help: [Moving Charon to StyxWorks](https://styxworks.github.io/charon/guides/moving-to-styxworks/)

<p align="center">
  A self-hosted, open-source alternative to Nginx Proxy Manager, Traefik, and hand-written Caddyfiles.<br>
  The friendly web UI for Caddy—automatic HTTPS and built-in security, zero config files.
</p>

<p align="center">
  <a href="https://hub.docker.com/r/styxworks/charon">
    <img src="https://img.shields.io/docker/pulls/styxworks/charon.svg" alt="Docker Pulls">
  </a>
  <a href="https://github.com/StyxWorks/charon/releases">
    <img src="https://img.shields.io/github/v/release/StyxWorks/charon?include_prereleases" alt="Latest Release">
  </a>
  <a href="LICENSE">
    <img src="https://img.shields.io/badge/License-MIT-blue.svg" alt="MIT License">
  </a>
</p>
<p align="center">
<a href="https://app.aikido.dev/audit-report/external/vys4mwK7BOmHeifhnlOz1VIB/request" target="_blank">
    <img src="https://app.aikido.dev/assets/badges/full-light-theme.svg" alt="Aikido Security Audit Report" height="40" />
</a>
</p>

---

## 🚀 Why Charon?

You want your apps online.

You don’t want to edit config files or memorize reverse proxy syntax.

Charon gives you:

- ✅ Automatic HTTPS certificates
- ✅ Clean domain routing
- ✅ Built-in security protection
- ✅ One-click Docker app discovery
- ✅ Live updates without restarts
- ✅ Zero external dependencies
- ✅ One-click bug reports and feature requests, right from the app

If you can use a website, you can run Charon.

---

## 🛡 Built-In Security

Charon includes security features that normally require multiple tools:

- Web Application Firewall (WAF)
- CrowdSec intrusion detection with analytics dashboard
- Access Control Lists (ACLs)
- Rate limiting
- Post-quantum-resistant TLS key exchange (on by default)
- Emergency recovery tools

Secure by default. No extra containers required.

📖 [Learn more about security →](https://styxworks.github.io/charon/security)

---

## ⚡ Quick Start (5 Minutes)

### 1️⃣ Create local `docker-compose.yml`

```yaml
services:
  charon:
    image: styxworks/charon:latest
    container_name: charon
    restart: unless-stopped
    ports:
      - "80:80"
      - "443:443"
      - "443:443/udp"
      - "8080:8080"
    volumes:
      - ./charon-data:/app/data
    environment:
      - TZ=America/New_York
      # Generate with: openssl rand -base64 32
      - CHARON_ENCRYPTION_KEY=your-32-byte-base64-key
    healthcheck:
      test: ["CMD-SHELL", "wget -qO /dev/null http://localhost:8080/api/v1/health || exit 1"]
      interval: 30s
      timeout: 10s
      retries: 3
      start_period: 40s

  orthrus:
    image: styxworks/orthrus:latest
    restart: always
    container_name: orthrus
    # Opt-in: start the agent with `docker compose --profile orthrus up -d` after saving its key (see the secrets section).
    profiles: ["orthrus"]
    environment:
      # User and group the agent runs as. PGID must match your Docker socket's group (see the Orthrus guide).
      - PUID=${PUID}
      - PGID=${PGID}
      - TZ=${TZ}
      # The websocket URL of your Charon instance, e.g. wss://charon.example.com/api/v1/ws/orthrus/connect
      - ORTHRUS_SERVER_URL=${ORTHRUS_SERVER_URL}
      # The agent ID shown when you registered this agent in Charon (Hecate -> Agent -> Add Agent)
      - ORTHRUS_AGENT_ID=${ORTHRUS_AGENT_ID}
      # The agent reads its key from the orthrus_auth_key file (a Compose secret, below) before it drops privileges.
      # Save the key next to this file first: printf '%s' '<your-key>' > orthrus_auth_key && chmod 600 orthrus_auth_key
      - ORTHRUS_AUTH_KEY_FILE=/run/secrets/orthrus_auth_key
    secrets:
      - orthrus_auth_key
    volumes:
      # Read-only access to the host Docker socket. The agent is read-only by default;
      # write access is an explicit per-agent opt-in in Charon (see docs/features/orthrus.md).
      - ${DOCKER_SOCK}:/var/run/docker.sock:ro
    healthcheck:
      # Exec form: the image is scratch (no shell). Runs the agent binary in liveness-check mode.
      test: ["CMD", "/orthrus-agent", "-healthcheck"]
      interval: 30s
      timeout: 5s
      start_period: 15s
      retries: 3

secrets:
  orthrus_auth_key:
    file: ./orthrus_auth_key
```

### 2️⃣ Create remote `docker-compose.yml`

On the remote machine, this is the only service you need. Use the same `.env` file from step 3.

```yaml
services:
  orthrus:
    image: styxworks/orthrus:latest
    restart: always
    container_name: orthrus
    environment:
      # User and group the agent runs as. PGID must match your Docker socket's group (see the Orthrus guide).
      - PUID=${PUID}
      - PGID=${PGID}
      - TZ=${TZ}
      # The websocket URL of your Charon instance, e.g. wss://charon.example.com/api/v1/ws/orthrus/connect
      - ORTHRUS_SERVER_URL=${ORTHRUS_SERVER_URL}
      # The agent ID shown when you registered this agent in Charon (Hecate -> Agent -> Add Agent)
      - ORTHRUS_AGENT_ID=${ORTHRUS_AGENT_ID}
      # The agent reads its key from the orthrus_auth_key file (a Compose secret, below) before it drops privileges.
      # Save the key next to this file first: printf '%s' '<your-key>' > orthrus_auth_key && chmod 600 orthrus_auth_key
      - ORTHRUS_AUTH_KEY_FILE=/run/secrets/orthrus_auth_key
    secrets:
      - orthrus_auth_key
    volumes:
      # Read-only access to the host Docker socket. The agent is read-only by default;
      # write access is an explicit per-agent opt-in in Charon (see docs/features/orthrus.md).
      - ${DOCKER_SOCK}:/var/run/docker.sock:ro
    healthcheck:
      # Exec form: the image is scratch (no shell). Runs the agent binary in liveness-check mode.
      test: ["CMD", "/orthrus-agent", "-healthcheck"]
      interval: 30s
      timeout: 5s
      start_period: 15s
      retries: 3

secrets:
  orthrus_auth_key:
    file: ./orthrus_auth_key
```

### 3️⃣ Create env in same directory as compose file(s)`.env`

```env
# Charon Environment Variables

# Emergency "break-glass" token used to regain access when an ACL locks you out.
# Keep it secret and rotate it periodically. Generate with:
#   openssl rand -hex 32
CHARON_EMERGENCY_TOKEN=

# Orthrus Agent Variables (only the orthrus service above uses these)
# The agent key is not stored here. Save it to a file named orthrus_auth_key next to this file:
#   printf '%s' '<your-key>' > orthrus_auth_key && chmod 600 orthrus_auth_key
# PUID: the user the agent runs as. Leave it at 65532.
# PGID: the group the agent runs as. Set it to your Docker socket's group. Find it with:
#   stat -c '%g' /var/run/docker.sock
# Full explanation: docs/features/orthrus.md#set-the-permissions-puid-pgid-and-tz
# Heads up: the number goes in PGID only. DOCKER_SOCK stays the socket path. Check the number with: getent group <number>
PUID=65532
PGID=
TZ=America/New_York
DOCKER_SOCK=/var/run/docker.sock
ORTHRUS_SERVER_URL=
ORTHRUS_AGENT_ID=
```

> **Recommended: connect Docker with Orthrus.** Orthrus is a small helper that holds the Docker socket so Charon never has to. It is the more secure way to let Charon find your containers, and it works on the same server or a different one. See the [Orthrus guide](docs/features/orthrus.md). Mounting the socket directly (as above) is still fully supported.
>
> **Docker Socket Access:** Charon runs as a non-root user. If you mount the Docker socket for container discovery, the container needs permission to read it. Find your socket's group ID and add it to the compose file:
>
> ```bash
> stat -c '%g' /var/run/docker.sock
> ```
>
> Then add `group_add: ["<gid>"]` under your service (replace `<gid>` with the number from the command above). For example, if the result is `998`:
>
> ```yaml
>     group_add:
>       - "998"
> ```

### 2️⃣ Generate encryption key

```bash
openssl rand -base64 32
```

### 3️⃣ Start Charon

```bash
docker-compose up -d
```

### 4️⃣ Access the dashboard

Open your browser and navigate to `http://localhost:8080`. The first-run page asks for a **setup code**. Find it with this command, then create your admin account:

```bash
docker logs charon | grep "Setup code"
```

```code
http://localhost:8080
```

### Getting Started

Full setup instructions and documentation are available at [https://styxworks.github.io/charon/getting-started](https://styxworks.github.io/charon/getting-started).

--- ## ✨ Top 10 Features

### 🎯 **Point & Click Management**

No config files. No terminal commands. Just click, type your domain name, and you're live. If you can use a website, you can run Charon.

### 🔐 **Automatic HTTPS Certificates**

Free SSL certificates that request, install, and renew themselves. Your sites get the green padlock without you lifting a finger.

### 🌐 **DNS Challenge for Wildcard Certificates**

Secure all your subdomains with a single *.example.com certificate. Supports 15+ DNS providers including Cloudflare, Route53, DigitalOcean, and Google Cloud DNS. Credentials are encrypted and automatically rotated.

### 🛡️ **Enterprise-Grade Security Built In**

Web Application Firewall, rate limiting, geographic blocking, access control lists, and intrusion detection via CrowdSec—with a built-in analytics dashboard showing attack trends, top offenders, and ban history. Protection that "just works."

### 🔐 **Supply Chain Security**

Verifiable builds with digital signatures on every container image and a parts list (SBOM) you can check yourself. Verify what you run with a single command.

### 🌐 **Smart Proxy Headers**

Automatically adds standard headers (X-Real-IP, X-Forwarded-Proto, etc.) so your backend applications see real client IPs, enforce HTTPS correctly, and log accurately—with full backward compatibility for existing hosts.

### 🐳 **Instant Docker Discovery**

Already running apps in Docker? Charon finds them automatically and offers one-click proxy setup. No manual configuration required.

### 📊 **Real-Time Monitoring & Logs**

See exactly what's happening with live request logs, uptime monitoring, and instant notifications when something goes wrong.

### 📥 **Migration Made Easy**

Already invested in another reverse proxy? Bring your work with you by importing your existing configurations with one click:

- **Caddyfile** — Migrate from other Caddy setups
- **Nginx Proxy Manager** — Partial: import an exported NPM JSON file. Direct database import is not supported yet
- **Nginx** — Import from Nginx based configurations (Coming Soon)
- **Traefik** - Import from Traefik based configurations (Coming Soon)
- **CrowdSec** - Import from CrowdSec configurations
- **JSON Import** — Restore from Charon backups or generic JSON configs

### ⚡ **Live Configuration Changes**

Update domains, add security rules, or modify settings instantly—no container restarts needed.* Your sites stay up while you make changes.

### 🌍 **Multi-App Management**

Run dozens of websites, APIs, or services from a single dashboard. Perfect for homelab enthusiasts and small teams managing multiple projects.

### 🚀 **Zero-Dependency Deployment**

One Docker container. No databases to install. No external services required. No complexity—just pure simplicity.

### 💯 **100% Free & Open Source**

No premium tiers. No feature paywalls. No usage limits. Everything you see is yours to use, forever, backed by the MIT license. <sup>* Note: Initial security engine setup (CrowdSec) requires a one-time container restart to initialize the protection layer. All subsequent changes happen live.</sup> **

[Explore All Features →](https://github.com/StyxWorks/charon/blob/main/docs/features.md)**

---

### ⭐️ Star History

<!-- markdownlint-disable MD033 -->
<div align="center">
  <a href="https://www.star-history.com/?repos=StyxWorks%2Fcharon&type=date&legend=top-left">
    <img src="https://api.star-history.com/chart?repos=StyxWorks/charon&type=date&legend=top-left" alt="Star History Chart" width="40%">
  </a>
</div>
<!-- markdownlint-restore -->

---

### 🐛 Get Help

<p align="center">   <a href="https://github.com/StyxWorks/charon/issues">
    <img alt="GitHub issues"
         src="https://img.shields.io/github/issues/StyxWorks/charon"><a href="https://github.com/StyxWorks/charon/issues/new/choose"> <img alt="Open an issue" src="https://img.shields.io/badge/Support-Open%20Issue-blue?logo=github"></a> </p>

---

### ☕ Support This Project

<p align="center">
  <a href="https://github.com/sponsors/Wikid82">
    <img alt="GitHub Sponsors" src="https://img.shields.io/badge/GitHub%20Sponsors-sponsor-EA4AAA?logo=github-sponsors&logoColor=white">
  </a>
  <a href="https://buymeacoffee.com/Wikid82">
    <img alt="Buy Me A Coffee" src="https://img.shields.io/badge/Buy%20Me%20A%20Coffee-donate-yellow?logo=buy-me-a-coffee&logoColor=white">
  </a>
</p>

---

### ❤️ Free & Open Source

Charon is 100% free and open source under the MIT License.

No premium tiers. No locked features. No usage limits.

Built for the self-hosting community.
