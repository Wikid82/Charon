# Security Policy

## Supported Versions

We release security updates for the following versions:

| Version | Supported          |
| ------- | ------------------ |
| < 1.0   | ::white_check_mark:|

## Reporting a Vulnerability

To report a security issue, use
[GitHub Private Security Advisories](https://github.com/Wikid82/charon/security/advisories/new)
or open a [GitHub Issue](https://github.com/Wikid82/Charon/issues) for non-sensitive disclosures.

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
**digest-pinned, multi-arch** image `ghcr.io/wikid82/charon-toolchain` and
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

Last reviewed: 2026-12-02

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

---

### [HIGH] SQLite 3.53.4 (Alpine `sqlite` CLI) · CVE-2026-119373 / 119374 / 119379 / 119586

| Field | Value |
| --- | --- |
| **ID** | CVE-2026-119373, CVE-2026-119374, CVE-2026-119379, CVE-2026-119586 |
| **Severity** | High |
| **Status** | Awaiting Upstream (suppressed in `.trivyignore` + `.grype.yaml`) |

**What**
Heap buffer overflows in SQLite FTS5 and the session extension, plus command injection in the
`sqlite3` shell `.recover` command. Fixed upstream in SQLite 3.54.0; Alpine has not packaged it.

**How**
Charon's backend uses pure-Go SQLite and never loads Alpine's libsqlite3. The Alpine packages
exist only for the operator-run `sqlite3` CLI (database recovery), which touches only the
operator's own database. Review 2027-01-01; remove once Alpine ships sqlite ≥ 3.54.

---

### [MEDIUM] CVE-2025-60876 · BusyBox wget HTTP Request Smuggling

| Field | Value |
| --- | --- |
| **ID** | CVE-2025-60876 |
| **Severity** | Medium · 6.5 |
| **Status** | Awaiting Upstream (suppressed in `.trivyignore` + `.grype.yaml`) |

**What**
BusyBox wget through 1.37 accepts raw CR/LF and other C0 control bytes in the HTTP
request-target, allowing request line splitting and header injection (CWE-284).

**Who**

- Discovered by: Automated scan (Grype)
- Reported: 2026-03-24; re-surfaced on the 2026-09-04 nightly scan against the Alpine 3.24.1 base
- Affects: Container runtime environment; Charon does not invoke busybox wget in application logic

**Where**

- Component: Alpine 3.24.1 base image (`busybox` / `busybox-binsh` / `busybox-extras` /
  `ssl_client` 1.37.0-r31)
- Versions affected: All Charon images using an Alpine base with busybox ≤ 1.37.0 (no patched
  APK published yet)

**When**

- Discovered: 2026-03-24
- Disclosed (if public): Public (NVD, 2026-08)
- Target fix: When Alpine Security publishes a patched busybox APK for the v3.24 branch

**How**
The flaw is in the `wget` applet acting as an HTTP *client*. Charon invokes busybox wget in
exactly two places, both with static, non-attacker-controlled URLs: the Dockerfile
`HEALTHCHECK` (`wget … http://localhost:8080/api/v1/health`) and the build-time GeoLite2
download. No runtime code path passes user input to busybox wget — Charon's own outbound HTTP
goes through the Go backend's `net/http`. EPSS 0.29% (21st percentile).

**Planned Remediation**
Monitor Alpine v3.24 for a patched busybox APK. No immediate action required — the vulnerable
code path is not exercised. Suppressed in `.trivyignore` and `.grype.yaml`; review 2027-01-01,
remove both entries once a patched APK ships and a rebuild scans clean.

---

### [HIGH] CVE-2026-32286 · pgproto3 DoS via Negative DataRow Field Length

| Field | Value |
| --- | --- |
| **ID** | CVE-2026-32286 |
| **Severity** | High · 7.5 |
| **Status** | Awaiting Upstream |

**What**
`github.com/jackc/pgproto3/v2` v2.3.3 — `DataRow.Decode` does not validate field length
before allocation. A malicious or compromised PostgreSQL server can send a DataRow message
with a negative field length to trigger a panic or excessive memory allocation, causing denial
of service (CWE-400).

**Who**

- Discovered by: Automated scan (Trivy image scan)
- Reported: 2026-05-20
- Affects: Charon deployments connecting to an untrusted PostgreSQL server (non-default)

**Where**

- Component: `github.com/jackc/pgproto3/v2` v2.3.3 (transitive Go dependency)
- Versions affected: pgproto3/v2 < patched version

**When**

- Discovered: 2026-05-20
- Disclosed (if public): Public
- Target fix: When upstream publishes a patched release

**How**
Exploitation requires a malicious or compromised PostgreSQL server to send a crafted DataRow
message. Charon's default installation uses SQLite and does not connect to PostgreSQL. Users
deploying Charon with a PostgreSQL backend (non-standard configuration) may be exposed if the
database server is untrusted. EPSS score not yet available.

**Planned Remediation**
Monitor <https://github.com/jackc/pgproto3> for a fix release. Upgrade the indirect dependency
once a patched version is available. Pre-existing; not introduced by PR #1031.

Re-verified 2026-07-29 (this entry's original `.trivyignore`/`.grype.yaml` review date had
lapsed): confirmed directly against upstream `go.mod` files that `jackc/pgproto3` is still
archived at v2.3.3 (no new tags) and that CrowdSec v1.7.8 — the current pin and latest stable
release — as well as v1.8.0-rc1 (latest including pre-releases) both still resolve
`github.com/jackc/pgx/v4 v4.18.3` → `github.com/jackc/pgproto3/v2 v2.3.3`. No migration to
pgx/v5 has landed upstream. Risk assessment unchanged. Suppression renewed in `.trivyignore` and
`.grype.yaml`; next review 2027-01-01, aligned with the two duplicate-root-cause advisories
(GHSA-jqcq-xjh3-6g23, GHSA-x6gf-mpr2-68h6) covering the same underlying bug.

---

### [LOW] CVE-2026-41889 · pgx/v4 Panic via Crafted PostgreSQL Wire Payload

| Field | Value |
| --- | --- |
| **ID** | CVE-2026-41889 (GHSA-j88v-2chj-qfwx) |
| **Severity** | Low · 3.7 |
| **Status** | Awaiting Upstream |

**What**
`github.com/jackc/pgx/v4` may panic when decoding a crafted PostgreSQL wire payload,
which can cause a denial-of-service condition in affected clients.

**Who**

- Discovered by: Automated scan (Trivy image scan)
- Reported: 2026-05-25
- Affects: Deployments using PostgreSQL-backed CrowdSec code paths (non-default)

**Where**

- Component: `github.com/jackc/pgx/v4` (transitive dependency in bundled CrowdSec components)
- Versions affected: pgx/v4 prior to upstream remediation

**When**

- Discovered: 2026-05-25
- Disclosed (if public): Public
- Target fix: When upstream dependencies migrate to a patched path (pgx/v5)

**How**
Exploitation requires a crafted PostgreSQL protocol payload delivered to an affected pgx/v4
decode path. Charon defaults to SQLite, so standard deployments do not expose this path.

**Planned Remediation**
Track upstream CrowdSec dependency updates and remove suppression once pgx/v4 is no longer
present in bundled components.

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

Use the exact, case-sensitive identity of the workflow that built the image (Cosign v3.1.6):

```bash
cosign verify ghcr.io/wikid82/charon:0.51.11 \
  --certificate-identity='https://github.com/Wikid82/Charon/.github/workflows/docker-build.yml@refs/heads/main' \
  --certificate-oidc-issuer='https://token.actions.githubusercontent.com'
```

Nightly images are signed by `nightly-build.yml` and need the nightly identity pattern given in the
User Guide. Successful verification confirms the image came from the official repository's build.

#### Inspect the SBOM

```bash
# Check the SBOM attestation on the GHCR image
gh attestation verify oci://ghcr.io/wikid82/charon:0.51.11 --repo Wikid82/Charon \
  --signer-workflow Wikid82/Charon/.github/workflows/docker-build.yml \
  --predicate-type https://cyclonedx.org/bom
```

Release-asset SBOM files and their checks are described in the User Guide; they apply to releases
made after they were introduced. Build-origin records (SLSA provenance) are not published yet
(see #2152).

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
    image: wikid82/charon:latest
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
    image: wikid82/orthrus:latest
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

**Last Updated**: 2026-12-02
