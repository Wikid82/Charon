# Security

Charon runs the front door to your home server — so keeping that door locked is not an optional feature, it's the whole point. This page explains, in plain language, how Charon keeps you and your apps safe. No jargon, no CVE numbers, just the big picture.

Looking for exact details on what changed in a specific update? Open the **"What's New"** popup (Settings > Appearance) and check its **Security** section. Each release lists its security fixes there, when it has any. That's the place for release-by-release specifics. This page is the general "here's how we keep you safe, always" story.

## Our Philosophy: Safe by Default

You shouldn't need to be a security expert to run a secure server. Every protection described below is either turned on automatically or just a single click away — no config files, no command line, no guesswork.

## How Charon Protects You

### 🔐 Every Website Gets a Lock (Automatic HTTPS)

Charon automatically gets, installs, and renews free security certificates for every site you add — the same "padlock" you see on banking and shopping websites. You never have to think about expired certificates again.

### 🔑 Your Secrets Stay Secret (Encryption)

Your passwords and API keys are stored as one-way scrambles, so they can't be read back even by someone with direct access to Charon's storage. Other sensitive settings you store in Charon, like credentials for your DNS provider or a notification webhook, are encrypted before they're saved, so they can't be read in plain text either. Backups can optionally be locked with your own passphrase too, so a copied backup file is useless without it.

### 🕵️ A Neighborhood Watch for Your Server (CrowdSec)

CrowdSec is like a neighborhood watch for the internet. It recognizes the tell-tale signs of an attacker — someone guessing passwords, scanning for weaknesses, and so on — and automatically blocks them. Because it shares threat information with a global community of other CrowdSec users, Charon often blocks an attacker before they've even tried anything against *your* server.

### 🧹 A Filter for Common Attack Patterns (Request Filtering)

Charon can check each request to an app for common attack patterns, such as attempts to reach hidden files or to run commands through a web address. Matching requests are refused with a plain `403 Forbidden` answer, or only recorded if you prefer to watch first. It is on by default for new apps, and you can switch it off or to monitor-only for any app. [Learn more](request-filtering.md).

### 🚪 A Bouncer at Charon's Own Door (Login Protection)

Charon slows down anyone who tries to sign in too many times, too fast, so guessing passwords gets nowhere. It is on by default, and emergency recovery access is never slowed down. If you reach Charon through another proxy, tell Charon which one to trust so it can see your visitors' real addresses. [Learn more](login-protection.md).

### 🧱 A Guard That Reads Every Request (Web Application Firewall)

The Web Application Firewall inspects incoming traffic for common attack patterns — the kind used to break into poorly-secured websites — and blocks them before they ever reach your app.

### 📋 A Guest List for Each App (Access Control Lists)

Want only certain people (or certain countries) to reach a site? Access Control Lists let you set an allow list or a block list per app, so you decide exactly who's let in.

### ⏱️ Slowing Down Troublemakers (Rate Limiting)

If someone starts hammering one of your sites with requests — trying to break in or just overloading it — rate limiting steps in and slows them down automatically, keeping the app available for everyone else.

### 🪪 Security Badges Modern Browsers Expect (Security Headers)

Charon automatically adds the security "badges" that modern web browsers look for on every site, the same ones large, professional websites use. One toggle gives your apps that same polished, trustworthy security posture.

### 📦 Verified, Tamper-Proof Deliveries (Supply Chain Security)

Every official release of Charon is digitally signed and comes with a complete parts list of everything inside it. That means you — or anyone — can verify that the copy of Charon you're running is exactly what the Charon team built, with nothing added or swapped along the way.

### 🔓 Locked Down Out of the Box (Container Hardening)

Charon doesn't run with full administrator rights inside its container — it uses only the narrow permissions it actually needs. That way, even in the unlikely event something goes wrong, the damage it could do is limited from the start.

### 🧭 Checking Where Your Sites Send Traffic (Forward Target Checks)

When one of your sites sends visitors to an app, Charon checks the address of that app. It refuses addresses that should never be reached through your site, such as cloud service addresses and the ports Charon uses for itself. The check applies when you save the site and every time the site connects to a name, so a name that later points somewhere else is still checked. [Learn more](orthrus.md#forward-targets).

The Security page shows one small line of muted text when these name checks are not running: "Upstream name checks are not running. Forward target names are checked when a host is saved." Your sites keep working, and addresses given as plain IP numbers are still checked. Restart Charon to try again. If the line stays, check the log for the reason.

## Reporting a Security Issue

Found something that looks like a security problem? We want to know. See [SECURITY.md](https://github.com/StyxWorks/charon/blob/main/SECURITY.md) for how to report it privately and safely.

## Learn More

- [CrowdSec Integration](crowdsec.md)
- [Web Application Firewall](waf.md)
- [Access Control Lists](access-control.md)
- [Rate Limiting](rate-limiting.md)
- [Security Headers](security-headers.md)
- [Supply Chain Security](supply-chain-security.md)

## Need Help?

- 💬 [Ask in Discussions](https://github.com/StyxWorks/charon/discussions)
- 🐛 [Report Issues](https://github.com/StyxWorks/charon/issues)
- 📖 [View Full Documentation](https://styxworks.github.io/charon/)
