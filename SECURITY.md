# Security Policy

## Supported Versions

We release security updates for the following versions:

| Version | Supported          |
| ------- | ------------------ |
| < 1.0   | ::white_check_mark:|

## Reporting a Vulnerability

To report a security issue, use
[GitHub Private Security Advisories](https://github.com/StyxWorks/charon/security/advisories/new)
or open a [GitHub Issue](https://github.com/StyxWorks/charon/issues) for non-sensitive disclosures.

Please include a description, reproduction steps, impact assessment, and a non-destructive proof of
concept where possible.

We will acknowledge your report within **48 hours** and provide a remediation timeline within
**7 days**. Reporters are credited in release notes with their consent. We do not pursue legal
action against good-faith security researchers. Please allow **90 days** from initial report before
public disclosure.

---

## Build Integrity — Bundled Caddy / CrowdSec Toolchain

Charon ships a custom Caddy v2 binary (built with `xcaddy` + in-place
transitive-dependency security patches) and a custom CrowdSec agent, built from
source. Both are produced by `.github/workflows/toolchain-image.yml` into the
**digest-pinned, multi-arch** image `ghcr.io/styxworks/charon-toolchain` and
`COPY --from`'d into the app image — the compile does **not** run on the app
build hot path.

Keeping those bundled binaries patched is mechanised by:

- a **daily** deterministic `--no-cache --pull` rebuild of the toolchain image
  with a **blocking** Trivy CRITICAL/HIGH gate; a new digest or finding opens a
  `feat(security)` bot PR and a failure opens a tracked issue;
- `scripts/verify-toolchain-pin.sh` — a **required, failure-closed** per-PR check
  that fails if the Dockerfile's pinned toolchain tag/digest is stale for the
  current pinned inputs (the two inline stage bodies, every consumed version ARG
  including the two now-pinned xcaddy plugins, the digest-pinned `golang`/`xx`
  bases, and `.trivyignore`).

**Scope, stated precisely.** This covers **pinned-dependency** drift (any tracked
ARG or literal `go get x@vN` in the recipe) and **base-image** drift. It does
**not** close the pre-existing gap where an upstream *security fix to a
genuinely unpinned transitive Go dependency* is not picked up because nothing
raises the MVS lower bound — that is unchanged, and is closed only by a human
adding an explicit `go get <dep>@<fixed>` pin (the recipe already carries ~40).

Fork PRs, first-run bootstrap, and offline builds compile the byte-for-byte
identical recipe from source (`--build-arg CADDY_BUILDER_SRC=caddy-inline
--build-arg CROWDSEC_BUILDER_SRC=crowdsec-inline`, or `make build-offline`) — not
weaker, just slower and unpinned. See `docs/ci/toolchain-image.md`.

---

## Known Vulnerabilities

Last reviewed: 2026-12-17

---

### [HIGH] GHSA-4w3g-jfj2-cw2q / GHSA-vvm8-gf78-28g4 / GHSA-mgcc-cww5-fp2q · go-jose/v3 DoS (bundled Caddy)

| Field | Value |
| --- | --- |
| **ID** | CVE-2026-116585 / CVE-2026-116586 / CVE-2026-116587 |
| **Severity** | High |
| **Status** | Awaiting Upstream (suppressed in `.trivyignore` + `.grype.yaml`) |

**What**
`github.com/go-jose/go-jose/v3` v3.0.5 can panic on crafted JWE/JSON input and consume excessive
CPU when parsing JWKs with oversized RSA parameters (denial of service).

**Where**

- Component: `/usr/bin/caddy` (transitive dependency); no v3 patch exists — fixed only in go-jose v4
- Target fix: when Caddy or its plugins move to go-jose v4 ≥ 4.1.6

**How**
Charon does not feed untrusted JWE/JWK input to the bundled Caddy's go-jose code in a standard
deployment. Review 2027-01-01; remove the suppressions once a rebuild scans clean.

*(2026-12-04 correction: GHSA-4w3g-jfj2-cw2q and GHSA-vvm8-gf78-28g4 were briefly removed earlier
the same day after Grype's scan of the toolchain SBOM didn't surface them — that was a Grype
CVE-DB matching gap on this package, not a real fix. Trivy's PR image gate on the rebuilt Alpine
3.25 image, PR #2166, confirmed both are still present in the shipped Caddy binary; restored
here, in `.trivyignore`, and in `.grype.yaml`.)*

---

### [HIGH] CVE-2026-38755 · BusyBox ash DoS

| Field | Value |
| --- | --- |
| **ID** | CVE-2026-38755 |
| **Severity** | High |
| **Status** | Awaiting Upstream (suppressed in `.trivyignore` + `.grype.yaml`) |

**What**
A heap overflow in the BusyBox `ash` shell (`evalcommand()`, `shell/ash.c`) allows a denial of
service via crafted shell input. Grype still reports it against busybox 1.38.0-r10 (2026-12-17);
Trivy no longer does.

**Who**

- Discovered by: Automated scan (Grype) on the Alpine 3.25 toolchain-image rebuild
- Reported: 2026-12-04
- Affects: Container runtime environment; Charon does not pass untrusted input to busybox ash/awk

**Where**

- Component: Alpine 3.25 base image (`busybox` / `busybox-binsh` / `busybox-extras` 1.38.0-r10)
- Versions affected: Busybox 1.38.0-r10 (Grype match)

**When**

- Discovered: 2026-12-04
- Disclosed (if public): Public (NVD)
- Target fix: When Alpine Security publishes a patched busybox APK

**How**
The flaw requires feeding a crafted shell command to busybox's `ash`. `/bin/sh` (ash) is used at
runtime only to run the static `.docker/docker-entrypoint.sh` (container `ENTRYPOINT`), whose
content and arguments are not attacker-controlled. No runtime code path hands untrusted shell
source to busybox.

**Planned Remediation**
Monitor Alpine for a patched busybox APK. No immediate action required — the vulnerable code
paths are not exercised. Suppressed in `.trivyignore` and `.grype.yaml`; review 2027-01-01,
remove once a patched APK ships and a rebuild scans clean.

---

### [HIGH] CVE-2026-119586 · SQLite (arm64 only)

| Field | Value |
| --- | --- |
| **ID** | CVE-2026-119586 |
| **Severity** | High |
| **Status** | Open on arm64 only (amd64 images ship the fixed build, enforced by a floor) |

**What**
SQLite (`sqlite-libs` / `sqlite` 3.54.1-r0) in the Alpine v3.25 aarch64 base layer. The fixed build
is 3.54.1-r1, which Alpine has not published for aarch64 yet.

**How**
Not yet assessed for reachability in Charon. Review 2027-01-01.

**Planned Remediation**
Remove this entry once Alpine publishes `sqlite` 3.54.1-r1 for aarch64 and an arm64 rebuild scans clean.

---

### [HIGH] CVE-2026-38753 · BusyBox (arm64 only)

| Field | Value |
| --- | --- |
| **ID** | CVE-2026-38753 |
| **Severity** | High |
| **Status** | Open on arm64 only (amd64 images ship the fixed build, enforced by a floor) |

**What**
BusyBox (`busybox` / `busybox-binsh` / `busybox-extras` 1.38.0-r9) in the Alpine v3.25 aarch64 base
layer. The fixed build is 1.38.0-r10, which Alpine has not published for aarch64 yet.

**How**
Not yet assessed for reachability in Charon. Review 2027-01-01.

**Planned Remediation**
Remove this entry once Alpine publishes `busybox` 1.38.0-r10 for aarch64 and an arm64 rebuild scans clean.

---

## Security Features

### Server-Side Request Forgery (SSRF) Protection

Charon implements industry-leading **5-layer defense-in-depth** SSRF protection to prevent
attackers from using the application to access internal resources or cloud metadata.

#### Protected Against

- **Private network access** (RFC 1918: 10.0.0.0/8, 172.16.0.0/12, 192.168.0.0/16)
- **Cloud provider metadata endpoints** (AWS, Azure, GCP: 169.254.169.254)
- **Localhost and loopback addresses** (127.0.0.0/8, ::1/128)
- **Link-local addresses** (169.254.0.0/16, fe80::/10)
- **IPv6-mapped IPv4 bypass attempts** (::ffff:127.0.0.1)
- **Protocol bypass attacks** (file://, ftp://, gopher://, data:)

#### Defense Layers

1. **URL Format Validation**: Scheme, syntax, and structure checks
2. **DNS Resolution**: Hostname resolution with timeout protection
3. **IP Range Validation**: ALL resolved IPs checked against 13+ CIDR blocks
4. **Connection-Time Validation**: Re-validation at TCP dial (prevents DNS rebinding)
5. **Redirect Validation**: Each redirect target validated before following

#### Protected Features

- Security notification webhooks
- Custom webhook notifications
- CrowdSec hub synchronization
- External URL connectivity testing (admin-only)

#### Learn More

- [SSRF Protection Guide](docs/security/ssrf-protection.md)
- [Manual Test Plan](docs/issues/ssrf-manual-test-plan.md)
- [QA Audit Report](docs/reports/qa_ssrf_remediation_report.md)

---

### Authentication & Authorization

- **JWT-based authentication**: Secure token-based sessions
- **Session management**: Automatic expiration and renewal
- **Secure cookie attributes**: HttpOnly, Secure (HTTPS), SameSite
- **Role-based access control**: Three roles — `admin`, `user`, and `passthrough`
  (forward-auth identity only, no management access).
  - **`admin`** is required for all administrative and infrastructure operations:
    CrowdSec controls, DNS-provider credentials and ACME, certificate export,
    access-list / security-header / domain changes, tunnel-provider and remote
    agent configuration, SSH remote-server configuration, application settings,
    feature flags, plugin enable/disable, notification test/preview, audit-log
    viewing, and encryption management.
  - **`user`** covers day-to-day proxy-host management. A `user` may open and read
    most configuration screens, but every state-changing action on the areas
    above is rejected (`403 Forbidden`).
  - Enforcement is structural: privileged API routes are mounted on an
    admin-only route group (`RequireManagementAccess` + `RequireRole(admin)`),
    distinct from the group that serves the read views behind non-admin screens.
    A deny-by-default test in CI fails the build if a new state-changing route is
    added without an explicit authorization decision.
- **Account creation is admin-controlled**: there is no public self-registration
  endpoint — it is not a configuration toggle, it is simply not exposed. The
  first administrator is created through the one-time `/setup` screen on a fresh
  instance; every account after that is created by an existing admin, either via
  an email invite link or by adding the user directly.

### Data Protection

- **Database encryption**: Sensitive data encrypted at rest
- **Secure credential storage**: Hashed passwords, encrypted API keys
- **Input validation**: All user inputs sanitized and validated
- **Output encoding**: XSS protection via proper encoding

### Infrastructure Security

- **Non-root by default**: Charon runs as an unprivileged user (`charon`, uid 1000) inside the
  container. The Orthrus agent also runs unprivileged: it drops root privileges at startup and runs as
  a low-privilege user (default uid/gid 65532, set with `PUID` and `PGID`), with its extra group
  memberships cleared. Running it as root requires an explicit, deliberate opt-in. Docker socket access is
  granted via a minimal supplemental group matching the host socket's GID — never by running as root. If the
  socket GID is `0` (root group), Charon requires explicit opt-in before granting access. Connecting Docker
  through Orthrus (recommended) avoids mounting the socket into Charon at all; the direct mount remains supported.
- **Container isolation**: Docker-based deployment
- **Minimal attack surface**: Alpine Linux base image
- **Dependency scanning**: Regular Trivy and govulncheck scans
- **No unnecessary services**: Single-purpose container design

### Web Application Firewall (WAF)

- **Coraza WAF integration**: OWASP Core Rule Set support
- **Rate limiting**: Protection against brute-force and DoS
- **IP allowlisting/blocklisting**: Network access control
- **CrowdSec integration**: Collaborative threat intelligence

---

## Supply Chain Security

Charon signs its container images when they are built, so you can confirm an image came from
Charon's official build workflow and was not changed afterwards. Each build also records a
Software Bill of Materials (SBOM), a list of the software parts inside the image.

Step-by-step checks for non-developers are in the
[Supply Chain Security User Guide](docs/guides/supply-chain-security-user-guide.md).

### Verification Commands

#### Verify Container Image Signature

Use the exact, case-sensitive identity of the workflow that built the image (Cosign v3.1.7):

```bash
cosign verify ghcr.io/styxworks/charon:latest \
  --certificate-identity='https://github.com/StyxWorks/charon/.github/workflows/docker-build.yml@refs/heads/main' \
  --certificate-oidc-issuer='https://token.actions.githubusercontent.com'
```

Images released before the move to StyxWorks (`ghcr.io/wikid82/charon`) were signed under the old identity. Check them with `--certificate-identity='https://github.com/Wikid82/Charon/.github/workflows/docker-build.yml@refs/heads/main'` and the old image name. Newer images carry `StyxWorks/charon`.

Nightly images are signed by `nightly-build.yml` and need the nightly identity pattern given in the
User Guide. Successful verification confirms the image came from the official repository's build.

#### Inspect the SBOM

```bash
# Check the SBOM attestation on the GHCR image
gh attestation verify oci://ghcr.io/styxworks/charon:latest --repo StyxWorks/charon \
  --signer-workflow StyxWorks/charon/.github/workflows/docker-build.yml \
  --predicate-type https://cyclonedx.org/bom
```

Release-asset SBOM files and their checks are described in the User Guide; they apply to releases
made after they were introduced. Build-origin records (SLSA provenance) are attached to release images
built after this change ships, on the GHCR copy only. Older releases and the nightly image do not have one.

### Transparency Log (Rekor)

All signatures are recorded in the public Sigstore Rekor transparency log:
<https://search.sigstore.dev/>

### Digest Pinning Policy

**Scope (Required):**

- CI workflows: `.github/workflows/*.yml`
- CI compose files: `.docker/compose/*.yml`
- CI helper actions with container refs: `.github/actions/**/*.yml`

CI workflows and CI compose files MUST use digest-pinned images for third-party services.
Tag+digest pairs are preferred for human-readable references with immutable resolution.
Self-built images MUST propagate digests to downstream jobs and tests.

**Local Development Exceptions:**

Local-only overrides (e.g., `CHARON_E2E_IMAGE`, `CHARON_IMAGE`, `CHARON_DEV_IMAGE`) MAY use tags
for developer iteration. Tag-only overrides MUST NOT be used in CI contexts.

**Documented Exceptions & Compensating Controls:**

1. **Go toolchain shim** (`golang.org/dl/goX.Y.Z@latest`) — Uses `@latest` to install the shim;
   compensated by the target toolchain version being pinned in `go.work` with Renovate tracking.
2. **Unpinnable dependencies** — Require documented justification; prefer vendor checksums or
   signed releases; keep SBOM/vulnerability scans in CI.

### Learn More

- [User Guide](docs/guides/supply-chain-security-user-guide.md)
- [Developer Guide](docs/guides/supply-chain-security-developer-guide.md)
- [Sigstore Documentation](https://docs.sigstore.dev/)

---

## Security Audits & Scanning

### Automated Scanning

| Tool | Purpose |
| ------ | --------- |
| Trivy | Container image vulnerability scanning |
| CodeQL | Static analysis for Go and JavaScript |
| Semgrep | Static analysis for security anti-patterns (Go, JS/TS, React, secrets, Dockerfile) |
| govulncheck | Go module vulnerability scanning |
| golangci-lint (gosec) | Go code linting |
| npm audit | Frontend dependency scanning |

### Scanning Workflows

**Docker Build & Scan** (`.github/workflows/docker-build.yml`) — runs on every commit to `main`,
`development`, and `feature/beta-release`, and on all PRs targeting those branches. Performs Trivy
scanning, generates an SBOM, creates SBOM attestations, and uploads SARIF results to the GitHub
Security tab.

**Supply Chain Verification** (`.github/workflows/supply-chain-verify.yml`) — triggers
automatically via `workflow_run` after a successful docker-build. Runs SBOM completeness checks,
Grype vulnerability scans, and checks that the image signatures and SBOM attestations verify on GHCR and Docker Hub.

**Weekly Security Rebuild** (`.github/workflows/security-weekly-rebuild.yml`) — runs every Sunday
at 02:00 UTC. Performs a full no-cache rebuild, scans for all severity levels, and retains JSON
artifacts for 90 days.

**PR-Specific Scanning** — extracts and scans only the Charon application binary on each pull
request. Fails the PR if CRITICAL or HIGH vulnerabilities are found in application code.

**Semgrep SAST Scan** (`.github/workflows/semgrep.yml`) — runs on every push and pull request to
`main`, `nightly`, and `development`, on manual dispatch, and weekly on Mondays at 04:00 UTC. Scans
the full repository inside a pinned `semgrep/semgrep` container using the `p/golang`,
`p/javascript`, `p/typescript`, `p/react`, `p/secrets`, and `p/dockerfile` rulesets — the same
rule configs, exclusions, and ERROR/WARNING severity gate developers already run locally via
`scripts/pre-commit-hooks/semgrep-scan.sh`. Uploads SARIF results to the GitHub Security tab and
fails the build on any blocking finding.

### Manual Reviews

- Security code reviews for all major features
- Peer review of security-sensitive changes
- Third-party security audits (planned)

---

## Security Best Practices

### Deployment Recommendations

1. **Use HTTPS**: Always deploy behind a reverse proxy with TLS
2. **Restrict Admin Access**: Limit admin panel to trusted IPs
3. **Regular Updates**: Keep Charon and dependencies up to date
4. **Secure Webhooks**: Only use trusted webhook endpoints
5. **Strong Passwords**: Enforce password complexity policies
6. **Backup Encryption**: Encrypt backup files before storage
7. **Account Creation**: Create accounts only through the initial `/setup` screen
   and the admin-controlled invite / add-user flow. There is no public
   registration endpoint to disable — it is not exposed at all — so no toggle
   needs hardening here.

### Configuration Hardening

```yaml
services:
  charon:
    image: styxworks/charon:latest
    restart: unless-stopped
    environment:
      - CHARON_ENV=production
      - LOG_LEVEL=info
    volumes:
      - ./charon-data:/app/data:rw
      # Optional. Orthrus is the recommended, more secure way to connect Docker (no socket mount in Charon).
    networks:
      - charon-internal
    cap_drop:
      - ALL
    cap_add:
      - NET_BIND_SERVICE
    security_opt:
      - no-new-privileges:true
    read_only: true
    tmpfs:
      - /tmp:noexec,nosuid,nodev

  orthrus:
    image: styxworks/orthrus:latest
    restart: always
    container_name: orthrus
    # Opt-in: start the agent with `docker compose --profile orthrus up -d` after saving its key (see the secrets section).
    profiles: ["orthrus"]
    environment:
      # User and group the agent runs as. PGID must match your Docker socket's group (see docs/features/orthrus.md).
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

secrets:
  orthrus_auth_key:
    file: ./orthrus_auth_key
```

### Gotify Token Hygiene

Gotify application tokens are secrets and must be handled with strict confidentiality.

- Never echo, print, log, or return token values in API responses or errors.
- Never expose tokenized endpoint query strings (e.g., `...?token=...`) in logs, diagnostics,
  examples, screenshots, tickets, or reports.
- Always redact query parameters in diagnostics and examples before display or storage.
- Use write-only token inputs in operator workflows and UI forms.
- Store tokens only in environment variables or a dedicated secret manager.
- Validate Gotify endpoints over HTTPS only.
- Rotate tokens immediately on suspected exposure.

### Network Security

- **Firewall Rules**: Only expose necessary ports (80, 443, 8080)
- **VPN Access**: Use VPN for admin access in production
- **Fail2Ban**: Consider fail2ban for brute-force protection
- **Intrusion Detection**: Enable CrowdSec for threat detection

---

## Security Hall of Fame

We recognize security researchers who help improve Charon:

<!-- Add contributors here -->
@EQSTLab

---

**Last Updated**: 2026-12-04
