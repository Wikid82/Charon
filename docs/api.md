---
title: API Documentation
description: Complete REST API reference for Charon. Includes endpoints for proxy hosts, certificates, security, and more.
---

## API Documentation

Charon REST API documentation. All endpoints return JSON and use standard HTTP status codes.

## Base URL

```text
http://localhost:8080/api/v1
```

## Authentication

Charon accepts two kinds of credential:

- **Session token** (what the web interface uses). Sign in with `POST /api/v1/auth/login`. Charon sets an `auth_token` session cookie. API clients may instead send the token as a bearer header:

  ```http
  Authorization: Bearer <token>
  ```

- **API key** (for scripts and automation). A long-lived key tied to one user account. Send it in the same bearer header: `Authorization: Bearer charon_...`. See [API Keys](#api-keys) below.

Charon reads a session token only from the `Authorization` header or the `auth_token` cookie. A token placed in the address (`?token=...`) is ignored, so a request that carries only that token gets `401 Unauthorized`. Browser connections, including the live log stream, use the cookie. When a request has an `Authorization` header, that header decides the credential and the cookie is ignored.

Public routes: `POST /auth/login`, `GET /auth/verify`, `GET /auth/status`, the setup and invite routes. Every other route requires a valid session or API key. Some routes additionally require the `admin` role, and some accept only a session (see [Sign-In-Only Actions](#sign-in-only-actions)).

### API Keys

An API key is a long random string that starts with `charon_`.

- **Shown once.** The full key appears a single time, right after you generate it. Charon stores only a SHA-256 hash (a one-way scramble of the key), so a copy of Charon's data cannot be used as a key. Lost keys cannot be recovered; generate a new one.
- **One key per user.** An account has at most one key. Generating a new key replaces the old one, and the old key stops working at once. Revoking a key makes it stop working immediately.
- **Acts as the account's role.** A key has the same role as the user it belongs to, so an admin's key can do anything an admin can, except the sign-in-only actions below. Treat a key like a password.
- **Stops with the account.** If the user is disabled or locked, or is deleted, their key stops working.
- **Header only.** A key is recognised only in the `Authorization` header. It is ignored in the address (`?token=...`), in cookies, and by the sign-in gateway check (`GET /auth/verify`). A key cannot sign anyone in, and it cannot refresh a session.
- **Wrong or missing keys** get `401 Unauthorized`.

```bash
curl -H "Authorization: Bearer charon_YOUR_KEY" http://localhost:8080/api/v1/proxy-hosts
```

Each key has its own request budget of 600 requests per 60 seconds by default. A wrong key counts against the sign-in budget for the caller's address. Once that budget is spent, even valid keys from that address get `429 Too Many Requests` until the window passes. See [Rate Limiting](#rate-limiting).

Create, regenerate and revoke keys from the profile panel on the Users page, or with the endpoints in [User Profile and API Key](#user-profile-and-api-key).

#### Sign-In-Only Actions

A key that calls a sign-in-only route gets `403 Forbidden` with the body:

```json
{
  "error": "This action requires signing in with a password",
  "error_code": "session_required"
}
```

Sign-in-only routes are the ones that change secrets or access control. In summary, a key cannot:

- **Manage its own account:** change the password, sign out, refresh the session, change the profile's email or password, or generate, regenerate or revoke an API key. Changing the password does not revoke the API key; revoke the key separately if it may have leaked.
- **Manage users:** create, invite, edit, delete or resend invites to users, or change their permissions.
- **Create, reveal or export secrets:** certificate uploads and private key exports, DNS provider logins and their credentials, notification provider secrets, the CrowdSec bouncer key, remote backup logins, tunnel credentials and agent keys.
- **Set raw proxy configuration:** create a proxy host with advanced (raw Caddy) configuration, or change or clear the advanced configuration of an existing host. Keys can still update every other field of a host, including one that already has advanced configuration, as long as its value is left unchanged.
- **Change a host's access control or headers:** set or change the access list, security header profile, Charon sign-in requirement or password prompt of a proxy host, or create a host with a password prompt, and the bulk versions of those changes.
- **Import configuration:** Caddyfile and JSON host imports, and whole-configuration CrowdSec imports. The host import routes (`/import/...`) answer a key with `401 Unauthorized` rather than the `403` above.
- **Work with backups:** create, download, upload or restore a backup, and change backup destinations or schedules.
- **Change security controls:** the firewall (WAF), rate limits, access list switches, trusted proxies, management access, security header presets, the GeoIP database, manual blocks, and turning security features on or off.
- **Change CrowdSec enforcement:** start or stop CrowdSec, ban or unban an address, change whitelists, log acquisition or the hub, apply or pull presets, and cancel preset jobs. Reading CrowdSec status, alerts and decisions is open to keys.
- **Edit an access list that protects Charon's own interface:** updating or deleting it is refused for keys. Other access lists are open to keys.
- **Change whole-system settings:** app settings, bulk configuration writes, the SMTP password, encryption key rotation, plugin enable/disable and reload, and feature flags. The emergency token and break-glass code are also sign-in only.

Every other route is open to keys, still limited by the role of the key's user. For example, admin-only routes such as the audit log need an admin's key. Routes that are not on the approved list, including any added in a future release, are sign-in only until they are reviewed and explicitly allowed for keys.

`GET /auth/verify` is the check Caddy runs before a host with **Require Charon sign-in** turned on (see [Require Charon Sign-In](features/forward-auth.md)). It is reachable without the normal session middleware and reads only the gateway cookie (`charon_fwd_auth`). It never reads a bearer token or the management session cookie. Its answers:

- `200` when the cookie is valid, the account is allowed on the host, and the request came through Caddy's own self-hop. The response carries `X-Forwarded-User`, `X-Forwarded-Groups` and `X-Forwarded-Name`, which Caddy copies to the app.
- `302` to `{public_url}/login?rd=...` when a browser page is requested without a valid cookie. Requests that are not page loads get `401` instead. Without a public URL, a page load also gets `401`.
- `401` for a missing or invalid cookie, and for a page load when no public URL is configured.
- `403` when the request did not come through Caddy's verified self-hop, when the host is unknown, or when the account is not allowed on that host.

The host is taken from the verified self-hop, not from client-supplied `X-Forwarded-Host` or `X-Original-Host` headers. Hosts are matched exactly, ignoring upper/lower case and port numbers. A stored wildcard such as `*.example.com` covers exactly one extra label (`app.example.com`, but not `a.b.example.com`).

Throttling: a valid gateway cookie is never charged. A cookie that fails verification is charged to the `session` budget for the client address (see [Rate Limiting](#rate-limiting)). Once that budget is spent, the check answers `429` with `Retry-After`.

Audit entries record the actor as `user:<id>` for signed-in users, `emergency` for emergency-token requests, and the client address otherwise.

## Response Format

### Success Response

```json
{
  "uuid": "550e8400-e29b-41d4-a716-446655440000",
  "name": "Example",
  "created_at": "2025-01-18T10:00:00Z"
}
```

### Error Response

```json
{
  "error": "Resource not found",
  "code": 404
}
```

## Status Codes

| Code | Description |
| ------ | ------------- |
| 200 | Success |
| 201 | Created |
| 204 | No Content (successful deletion) |
| 400 | Bad Request (validation error) |
| 404 | Not Found |
| 500 | Internal Server Error |

## Endpoints

### Metrics (Prometheus)

Expose internal counters for scraping.

```http
GET /metrics
```

No authentication required. Primary security metrics:

```text
charon_waf_requests_total
charon_waf_blocked_total
charon_crowdsec_requests_total
charon_crowdsec_blocked_total
charon_url_validation_total
charon_ssrf_blocks_total
charon_url_test_duration_seconds
charon_ratelimit_evictions_total
```

The `*_blocked_total` counters count requests blocked on your proxied sites, read from the access log when the block can be identified there (not every block can be yet, so treat them as a lower bound). The `*_requests_total` counters count only requests to Charon's management API. `charon_waf_monitored_total` has been removed.

`charon_ratelimit_evictions_total` has a `limiter` label. Today only the API rate limiter (`limiter="api"`) reports into it; it counts clients dropped at that limiter's 10,000-client cap.

---

### Health Check

Check API health status.

```http
GET /health
```

**Response 200:**

```json
{
  "status": "ok"
}
```

---

### Security Suite (Cerberus)

#### Status

```http
GET /security/status
```

Returns enabled flag plus modes for each module.

The `config_apply` object reports the most recent proxy apply: `status` (`applied`, `failed` or `unknown`), `success`, `applied_at` and `available`. Only administrators also get `error_msg`, the message from Caddy when the apply failed. Credential values in that message appear as `[redacted]` and the message is cut to at most 2 KiB. Other management users do not receive the `error_msg` key.

The `waf` and `rate_limit` objects also report the applied state from the last successful configuration apply: `enforced` (true when every eligible host has the module's handler; omitted when no host is eligible or no apply has completed), `reason` (why a host has no handler, when one does), and for `waf` `unprotected_hosts` (the number of eligible hosts without a WAF handler). These fields are omitted when the stored report does not match the current on/off state of the module.

The `reason` value is one of these:

- `no_ruleset`: the WAF is on, but no rule set exists yet.
- `ruleset_not_selected`: rule sets exist, but none is chosen for the host.
- `ruleset_unavailable`: the chosen rule set has rules but no file ready to load.
- `ruleset_empty`: the chosen rule set has no rules (for example, only comments), so nothing is loaded. Edit the rule set to add a rule.
- `thresholds_unset`: the rate limit is on, but its request count or time window is not set. See the rate limit rules under Upsert below.

#### Get Global Security Config

```http
GET /security/config
```

Response 200 (no config yet): `{ "config": null }`

#### Upsert Global Security Config

```http
POST /security/config
Content-Type: application/json
```

Only the fields present in the request body are changed. Every other stored setting keeps its current value.

- A field that is **omitted**, or set to `null`, keeps its stored value.
- An explicit empty string (`""`), `0` or `false` is applied. Use these to clear a text setting or turn a setting off.
- A body with no settable field (for example `{}`) changes nothing.
- `crowdsec_mode` is accepted for compatibility and checked for a valid value, but it is not stored. Turn CrowdSec on or off with the CrowdSec switch instead.
- Every value that is sent is checked before anything is saved. The allowed range for each setting is listed under [Allowed Values](#allowed-values) below.

Request Body (example; only these two fields change):

```json
{
  "admin_whitelist": "198.51.100.10,203.0.113.0/24",
  "waf_mode": "monitor"
}
```

Response 200: `{ "config": { ... } }`. The `config` object is the stored row after the save, with every field.

#### Allowed Values

Every value is checked before anything is written. If a value in the request is outside its allowed range or format, the whole save is refused with `400`, the message names the setting that is wrong, and nothing is stored.

- **`waf_paranoia_level`**: a whole number from `1` to `4`. `0` is not allowed.
- **`rate_limit_requests`**: a whole number from `0` to `100000`.
- **`rate_limit_burst`**: a whole number from `0` to `10000`.
- **`rate_limit_window_sec`**: a whole number of seconds from `0` to `86400` (one day).
- **`rate_limit_mode`**: exactly `""`, `disabled` or `enabled`, in lowercase. Other spellings, such as `Enabled`, are refused.
- **`rate_limit_bypass_list`**: a comma-separated list of IP addresses or CIDR ranges (a range such as `203.0.113.0/24`). Blank entries are skipped. An empty value clears the list.
- **`crowdsec_api_url`**: empty, or an absolute `http://` or `https://` address that includes a host name.

For the three rate limit numbers, `0` means not set.

A value that is already saved is accepted when it is sent back unchanged. A read, edit one field, and save cycle therefore works even when a stored value is outside the ranges above.

#### Module Switches and Rule Sets

The WAF and rate limit switches are set through the same save:

- **`waf_mode`**: `block` or `monitor` turns the WAF on. `disabled` turns it off. An empty string clears the saved choice, so Charon uses its default. Any other value is refused with `400` and the code `invalid_waf_mode`.
- **`rate_limit_enable`**: `true` turns the rate limit on and `false` turns it off. If a save sends only `rate_limit_mode`, the value `enabled` turns it on, any other non-empty value turns it off, and an empty value clears the saved choice.
- **An unchanged value changes nothing.** A switch is written only when the value sent differs from the value already saved in the config. A read, edit one field, and save cycle therefore never turns a module on or off. To turn the WAF on when its saved mode is already `block` but the WAF is off, use `POST /security/waf/enable` or `PATCH /security/waf` instead.
- **Turning a module on also turns on the security framework**, unless the same request also sends `"enabled": false`.
- **Turning Cerberus on or off with the feature switch** (`PUT /feature-flags`) applies to the proxy straight away. If the proxy refuses the change, Charon restores the previous value and answers `500`. Adding or deleting a WAF exclusion works the same way.
- **Rate limit numbers.** When the rate limit is turned on, any request count, time window or burst that is not set is filled with the standard values: 100 requests, a 60 second window and a burst of 20. Numbers sent in the same request are kept. A value of `0` counts as not set, so it is filled the same way.
- **`waf_rules_source`** (the rule set the WAF uses) must be empty, the name of an existing rule set, or an `http://` or `https://` address. Any other name is refused with `422` and the code `waf_rules_source_unknown`. A value that is already saved is always accepted, so unrelated saves do not fail.
- **If the proxy cannot apply the change**, Charon restores the values from before the save and answers `500` with the message `Failed to reload configuration`.

Coded errors include a readable message and a machine-readable `error_code`:

```json
{
  "error": "That rule set does not exist. Choose one from the list.",
  "error_code": "waf_rules_source_unknown"
}
```

**Security Considerations**:

Charon checks webhook URLs in security settings before saving them. These destinations are not accepted:

- Private IP ranges (10.0.0.0/8, 172.16.0.0/12, 192.168.0.0/16)
- Cloud metadata endpoints (169.254.169.254)
- Loopback addresses (127.0.0.0/8)
- Link-local addresses

**Error Response**:

```json
{
  "error": "Invalid webhook URL: URL resolves to a private IP address (blocked for security)"
}
```

**Example Valid URL**:

```json
{
  "webhook_url": "https://webhook.example.com/receive"
}
```

#### Enable Cerberus

```http
POST /security/enable
```

Payload (optional break-glass token):

```json
{ "break_glass_token": "abcd1234" }
```

#### Disable Cerberus

```http
POST /security/disable
```

Payload (required if not localhost):

```json
{ "break_glass_token": "abcd1234" }
```

#### Generate Break-Glass Token

```http
POST /security/breakglass/generate
```

Response 200: `{ "token": "plaintext-token-once" }`

#### List Security Decisions

```http
GET /security/decisions?limit=50
```

Response 200: `{ "decisions": [ ... ] }`

#### Create Manual Decision

```http
POST /security/decisions
Content-Type: application/json
```

Payload:

```json
{ "ip": "203.0.113.5", "action": "block", "details": "manual temporary block" }
```

#### List Rulesets

```http
GET /security/rulesets
```

Response 200: `{ "rulesets": [ ... ] }`

#### Upsert Ruleset

```http
POST /security/rulesets
Content-Type: application/json
```

Payload:

```json
{
  "name": "my-first-rules",
  "source_url": "https://example.com/my-rules.txt",
  "mode": "detection",
  "content": "SecRule REQUEST_URI \"@contains /blocked-example\" \"id:100001,phase:1,deny,status:403\""
}
```

`content` must contain at least one rule line (a line that starts with `SecRule`, `SecAction` or `Include`). Empty content, or content with only comments or settings lines, is refused.

`source_url` is optional. It is stored for reference only. Charon does not download it.

Response 200: `{ "ruleset": { ... } }`

Response 400 when the rule set has no rules:

```json
{
  "error": "A rule set needs at least one rule. Add a SecRule line.",
  "error_code": "ruleset_empty"
}
```

#### Delete Ruleset

```http
DELETE /security/rulesets/:id
```

The `:id` can be the rule set's UUID or its numeric ID. A rule set that the WAF is using (the one chosen as the rule set source) cannot be deleted: the response is `409` with the code `waf_ruleset_in_use`. Choose another rule set first.

Response 200: `{ "deleted": true }`

---

#### Trusted Proxies

The proxy-layer trust list, shown on the Security page as **Trusted proxies**. Loopback is always trusted and is not stored. All paths are under `/api/v1`.

| Method and path | Who | What it does |
| --- | --- | --- |
| `GET /security/trusted-proxies` | Management users | Returns the list in force, its source (`setting`, `environment` or `default`), the entries that were ignored, the always-trusted ranges and the warnings. Non-administrators get only `has_proxies`. |
| `PUT /security/trusted-proxies` | Admin | Body `{"proxies": ["172.18.0.5", "172.18.0.0/16"]}`. An empty list trusts loopback only. Each entry is checked before anything is saved. |
| `DELETE /security/trusted-proxies` | Admin | Removes the saved list, so the environment list or the loopback default applies again. |

A refused entry returns `400` with `error_code` `trusted_proxy_invalid` or `trusted_proxy_too_broad`, and an `entry` field that names it. Too many entries (more than 64) returns `trusted_proxies_too_many`. A change that would lock you out of Charon's own interface returns `403` with `management_access_would_lock_out`. If the proxy cannot apply the new list, the previous list is restored and the reply is `500`.

#### Management Access

The access lists that protect Charon's own interface, shown on the Access Lists page as **Management access**. All paths are under `/api/v1`.

| Method and path | Who | What it does |
| --- | --- | --- |
| `GET /security/management-access` | Management users | Returns the chosen lists (`uuid`, `name`, `type`, `enabled`) and `enforced`, which is true when access control is on and at least one chosen list is enabled. |
| `PUT /security/management-access` | Admin | Body `{"list_uuids": ["..."]}`. An empty list means not restricted. |

Errors: `400` with `management_list_unknown` (names the `uuid`) or `access_list_invalid`; `403` with `management_access_would_lock_out` when the change would lock you out. Deleting an access list that is chosen here returns `409` with `access_list_in_use`. Replacing or reloading the country database returns `409` with `management_access_would_lock_out` when the calling admin would be refused, and the old database stays in use.

---

#### GeoIP Database (Country Lists)

Used by the Security page's Country database (GeoIP) card. All paths are under `/api/v1`.

| Method and path | Who | What it does |
| --- | --- | --- |
| `GET /security/geoip/status` | Management users | Source, status, build date, size, and whether the database can be replaced. |
| `POST /security/geoip/reload` | Admin | Reloads the database file and applies the proxy configuration. |
| `POST /security/geoip/lookup` | Admin | Body `{"ip_address": "..."}`. Returns the country for an address. |
| `POST /security/geoip/database` | Admin | Replaces the uploaded copy. Multipart form with one part named `file` (a `.mmdb` file, 32 MiB at most). |
| `DELETE /security/geoip/database` | Admin | Removes the uploaded copy and goes back to the included copy. |
| `POST /access-lists/self-check` | Admin | Checks an unsaved country list draft against the address you are using now. Nothing is saved. |
| `GET /notifications/alerts` | Management users | Lists active alerts, such as country lists that are not enforced. |

Errors carry a fixed `error` message and an `error_code`, such as `geoip_too_large`, `geoip_wrong_type` or `geoip_busy`. Replacing or removing the database from a browser session is refused with `cross_origin_refused` unless the request comes from Charon's own page. Every change is written to the audit log.

### Require Charon Sign-In (Sign-in Gateway)

Settings for the sign-in gateway, used by the Security page and by Charon's own sign-in page. Paths are under `/api/v1`.

| Method and path | Who | What it does |
| --- | --- | --- |
| `GET /security/forward-auth` | Management users | Returns `cookie_domain`, `public_url`, `ready`, `problems` (each with a `code` and `message`) and `protected_hosts` (the number of hosts with the switch on). |
| `PUT /security/forward-auth` | Admin | Body `{"cookie_domain": "example.com"}`. An empty string clears the domain. The field is required. Returns the same shape as `GET`. |
| `POST /auth/forward-auth/session` | Signed-in users | Issues the gateway cookie for the caller, scoped to the cookie domain. Optional body `{"rd": "https://app.example.com/"}`. Answers `{"redirect": "..."}` with the return URL when `rd` names an enabled protected host using `https` (or `http` for a host without a certificate), and `null` otherwise. |

Errors from `PUT /security/forward-auth` carry an `error_code`:

- `400` `invalid_cookie_domain`: not a registrable domain or a subdomain of one. IP addresses, single names and public suffixes such as `co.uk` or `github.io` are refused.
- `409` `forward_auth_hosts_enabled`: clearing the domain while a host still has the switch on.
- `409` `forward_auth_domain_mismatch`: a protected host or the public URL is outside the new domain. The reply lists the affected `hosts` (`uuid` and `name`).
- `500` when the proxy cannot apply the change. The previous domain is restored.

`POST /auth/forward-auth/session` answers `409` with `error_code` `forward_auth_not_configured` until the gateway is ready. A proxy host write that turns the switch on is refused with `400` and one of `forward_auth_not_ready`, `forward_auth_ip_domain`, `forward_auth_domain_outside_cookie_domain` or `forward_auth_self_upstream`.

Throttling: the session route draws on the `session` budget, like the other `/auth` routes.

### User Profile and API Key

#### Get Profile

Returns the signed-in user's profile. Works with a session or an API key. The key itself is never returned.

```http
GET /user/profile
Authorization: Bearer <token>
```

```json
{
  "id": 1,
  "email": "you@example.com",
  "name": "Jane Doe",
  "role": "admin",
  "has_api_key": true,
  "api_key_prefix": "charon_Ab3dE",
  "api_key_created_at": "2026-12-01T10:00:00Z",
  "api_key_last_used_at": "2026-12-06T08:30:00Z",
  "auth_method": "session"
}
```

- `has_api_key`: `false` when the user has no key. The key fields are then empty (`api_key_created_at` and `api_key_last_used_at` are `null`).
- `api_key_prefix`: the first 12 characters of the key, enough to tell keys apart.
- `api_key_last_used_at`: when the key was last used, refreshed at most once a minute. `null` until the first use.
- `auth_method`: `session` or `api_key`, showing which credential made this request.

#### Generate or Regenerate API Key

Creates a new key and replaces any existing one. The old key stops working at once. Sign-in only: a key cannot replace itself.

```http
POST /user/api-key
Authorization: Bearer <session token>
```

Response `200 OK`:

```json
{
  "api_key": "charon_...",
  "api_key_prefix": "charon_Ab3dE",
  "api_key_created_at": "2026-12-06T08:45:00Z"
}
```

The `api_key` value is returned only in this response. The response is marked `no-store`, so browsers and proxies do not keep it. Store it when you receive it.

#### Revoke API Key

Removes the user's key so that no key works for that user. Revoking when no key exists also succeeds. Sign-in only.

```http
DELETE /user/api-key
Authorization: Bearer <session token>
```

Response `200 OK`: `{"has_api_key": false}`

---

### Application URL Endpoints

#### Validate Application URL

Validates that a URL is properly formatted for use as the application's public URL.

```http
POST /settings/validate-url
Content-Type: application/json
Authorization: Bearer <admin-token>
```

**Request Body:**

```json
{
  "url": "https://charon.example.com"
}
```

**Required Fields:**

- `url` (string) - The URL to validate

**Response 200 (Valid URL):**

```json
{
  "valid": true,
  "normalized": "https://charon.example.com"
}
```

**Response 200 (Valid with Warning):**

```json
{
  "valid": true,
  "normalized": "http://charon.example.com",
  "warning": "Using http:// instead of https:// is not recommended for production environments"
}
```

**Response 400 (Invalid URL):**

```json
{
  "valid": false,
  "error": "URL must start with http:// or https:// and cannot include path components"
}
```

**Response 403:**

```json
{
  "error": "Admin access required"
}
```

**Validation Rules:**

- URL must start with `http://` or `https://`
- URL cannot include path components (e.g., `/admin`)
- Trailing slashes are automatically removed
- Port numbers are allowed (e.g., `:8080`)
- Warning is returned if using `http://` (insecure)

**Examples:**

```bash
# Valid HTTPS URL
curl -X POST http://localhost:8080/api/v1/settings/validate-url \
  -H "Content-Type: application/json" \
  -d '{"url": "https://charon.example.com"}'

# Valid with port
curl -X POST http://localhost:8080/api/v1/settings/validate-url \
  -H "Content-Type: application/json" \
  -d '{"url": "https://charon.example.com:8443"}'

# Invalid - no protocol
curl -X POST http://localhost:8080/api/v1/settings/validate-url \
  -H "Content-Type: application/json" \
  -d '{"url": "charon.example.com"}'

# Invalid - includes path
curl -X POST http://localhost:8080/api/v1/settings/validate-url \
  -H "Content-Type: application/json" \
  -d '{"url": "https://charon.example.com/admin"}'
```

---

#### Preview User Invite URL

Generates a preview of the invite URL that would be sent to a user, without actually creating the invitation.

```http
POST /users/preview-invite-url
Content-Type: application/json
Authorization: Bearer <admin-token>
```

**Request Body:**

```json
{
  "email": "newuser@example.com"
}
```

**Required Fields:**

- `email` (string) - Email address for the preview

**Response 200 (Configured):**

```json
{
  "preview_url": "https://charon.example.com/accept-invite?token=SAMPLE_TOKEN_PREVIEW",
  "base_url": "https://charon.example.com",
  "is_configured": true,
  "email": "newuser@example.com",
  "warning": false,
  "warning_message": ""
}
```

**Response 200 (Not Configured):**

```json
{
  "preview_url": "http://localhost:8080/accept-invite?token=SAMPLE_TOKEN_PREVIEW",
  "base_url": "http://localhost:8080",
  "is_configured": false,
  "email": "newuser@example.com",
  "warning": true,
  "warning_message": "Application URL not configured. The invite link may not be accessible from external networks."
}
```

**Response 400:**

```json
{
  "error": "email is required"
}
```

**Response 403:**

```json
{
  "error": "Admin access required"
}
```

**Field Descriptions:**

- `preview_url` - Complete invite URL with sample token
- `base_url` - The base URL being used (configured or fallback)
- `is_configured` - Whether Application URL is configured in settings
- `email` - Email address from the request (echoed back)
- `warning` - Boolean indicating if there's a configuration warning
- `warning_message` - Human-readable warning (empty if no warning)

**Use Cases:**

1. **Pre-flight check:** Verify invite URLs before creating users
2. **Configuration validation:** Confirm Application URL is set correctly
3. **UI preview:** Show users what invite link will look like
4. **Testing:** Validate invite flow without creating actual invitations

**Examples:**

```bash
# Preview invite URL
curl -X POST http://localhost:8080/api/v1/users/preview-invite-url \
  -H "Content-Type: application/json" \
  -d '{"email": "admin@example.com"}'

# Response when configured:
{
  "preview_url": "https://charon.example.com/accept-invite?token=SAMPLE_TOKEN_PREVIEW",
  "base_url": "https://charon.example.com",
  "is_configured": true,
  "email": "admin@example.com",
  "warning": false,
  "warning_message": ""
}
```

**JavaScript Example:**

```javascript
const previewInvite = async (email) => {
  const response = await fetch('http://localhost:8080/api/v1/users/preview-invite-url', {
    method: 'POST',
    headers: {
      'Content-Type': 'application/json',
      'Authorization': 'Bearer <admin-token>'
    },
    body: JSON.stringify({ email })
  });

  const data = await response.json();

  if (data.warning) {
    console.warn(data.warning_message);
    console.log('Configure Application URL in System Settings');
  } else {
    console.log('Invite URL:', data.preview_url);
  }
};

previewInvite('newuser@example.com');
```

**Python Example:**

```python
import requests

def preview_invite(email, api_base='http://localhost:8080/api/v1'):
    response = requests.post(
        f'{api_base}/users/preview-invite-url',
        headers={'Content-Type': 'application/json'},
        json={'email': email}
    )

    data = response.json()

    if data.get('warning'):
        print(f"Warning: {data['warning_message']}")
    else:
        print(f"Invite URL: {data['preview_url']}")

    return data

preview_invite('admin@example.com')
```

---

#### Resend User Invite

Resend an invitation email to a pending user. Generates a new invite token and sends it to the user's email address.

```http
POST /users/:id/resend-invite
Authorization: Bearer <admin-token>
```

**Parameters:**

- `id` (path) - User ID (numeric)

**Response 200:**

```json
{
  "email_sent": true,
  "invite_url": "https://charon.example.com/accept-invite?token=abc123...",
  "expires_at": "2026-01-31T12:00:00Z"
}
```

**Response 400:**

```json
{
  "error": "User is not in pending status"
}
```

**Response 403:**

```json
{
  "error": "Admin access required"
}
```

**Response 404:**

```json
{
  "error": "User not found"
}
```

**Use Cases:**

- User didn't receive the original invitation email
- Invite token has expired and needs renewal
- User lost or deleted the invitation email

**Example:**

```bash
curl -X POST http://localhost:8080/api/v1/users/42/resend-invite \
  -H "Authorization: Bearer <admin-token>"
```

**JavaScript Example:**

```javascript
const resendInvite = async (userId) => {
  const response = await fetch(`http://localhost:8080/api/v1/users/${userId}/resend-invite`, {
    method: 'POST',
    headers: {
      'Authorization': 'Bearer <admin-token>'
    }
  });

  const data = await response.json();

  if (data.email_sent) {
    console.log('Invitation resent successfully');
  } else {
    console.log('New invite created, but email could not be sent');
    console.log('Invite URL:', data.invite_url);
  }

  return data;
};

resendInvite(42);
```

---

#### Update User

Update a user's name, email, role, enabled state, or password.

```http
PUT /users/:id
Content-Type: application/json
Authorization: Bearer <token>
```

**Request Body (all fields optional):**

```json
{
  "name": "Jane Doe",
  "password": "a-new-password",
  "current_password": "the-old-password"
}
```

**Password changes:**

- Changing your **own** password requires `current_password`.
- An administrator resetting **another** user's password does not need it.
- Any password change ends that user's existing sessions. If you change your own password this way, you are signed out and need to sign in again.

---

#### User Host Access

Proxy hosts are referenced by their `uuid`. Numeric host IDs are never accepted or returned. These endpoints are administrator-only.

Affected endpoints: `POST /users` (create), `POST /users/invite` (invite), and `PUT /users/:id/permissions` (update).

```http
PUT /users/:id/permissions
Content-Type: application/json
Authorization: Bearer <admin-token>
```

**Request Body:**

```json
{
  "permission_mode": "deny_all",
  "permitted_host_uuids": ["3f9c2a1e-8b7d-4c6e-9a10-2d5f6b7c8d9e"]
}
```

**Fields:**

- `permitted_host_uuids` (string array) - UUIDs of the proxy hosts the exceptions apply to. Entries are trimmed and de-duplicated. An explicit empty array clears the list.
- The create and invite requests accept the same `permitted_host_uuids` field. Omitting it means no exceptions.

**Validation:**

- A request that still sends the removed numeric `permitted_hosts` field (even as `null`) is rejected.
- A value that is not a UUID, or a UUID that matches no proxy host, is rejected.
- A rejected request returns `400` with `{"error": "..."}` and changes nothing. A partial list is never saved.

**Response fields for users (`GET /users/:id`, `GET /users`):**

- `permitted_host_uuids` (string array, sorted, never `null`) replaces the former numeric `permitted_hosts` list. Full proxy host objects are not included.

```json
{
  "id": 2,
  "uuid": "7a1e0c3b-5d2f-4e8a-b9c1-6f0d2e4a8b7c",
  "email": "jane@example.com",
  "permission_mode": "deny_all",
  "permitted_host_uuids": ["3f9c2a1e-8b7d-4c6e-9a10-2d5f6b7c8d9e"]
}
```

---

#### Test URL Connectivity

Test if a public URL is reachable from the server. Private and reserved addresses are not accepted.

```http
POST /settings/test-url
Content-Type: application/json
Authorization: Bearer <admin-token>
```

**Request Body:**

```json
{
  "url": "https://api.example.com"
}
```

**Required Fields:**

- `url` (string) - The URL to test for connectivity

**Response 200 (Reachable):**

```json
{
  "reachable": true,
  "latency": 145
}
```

**Response 200 (Unreachable):**

```json
{
  "reachable": false,
  "error": "connection timeout after 5s"
}
```

**Response 200 (Address Not Accepted):**

```json
{
  "reachable": false,
  "latency": 0,
  "error": "connection to private ip addresses is blocked for security (detected: 192.168.x.x)"
}
```

**Response 400 (Invalid URL):**

```json
{
  "error": "invalid URL format"
}
```

**Response 403 (Admin Required):**

```json
{
  "error": "Admin access required"
}
```

**Field Descriptions:**

- `reachable` - Boolean indicating if the URL is accessible
- `latency` - Response time in milliseconds
- `error` - Why the URL could not be reached (only present on failure)

**Address Checks:**

1. **DNS resolution** - The hostname is resolved with a 3-second timeout
2. **Private and reserved ranges** are not accepted:
   - RFC 1918 private networks (`10.0.0.0/8`, `172.16.0.0/12`, `192.168.0.0/16`)
   - Loopback addresses (`127.0.0.0/8`, `::1/128`)
   - Link-local addresses (`169.254.0.0/16`, `fe80::/10`)
   - IPv6 Unique Local Addresses (`fc00::/7`)
   - Multicast and other reserved ranges
3. **Cloud metadata endpoints** such as `169.254.169.254` are not accepted
4. **Connection-time check** - Addresses are checked again when the request is made
5. **Admin only** - Requires an authenticated admin user

**Use Cases:**

1. **Webhook validation:** Verify webhook endpoints before saving
2. **Application URL testing:** Confirm configured URLs are reachable
3. **Integration setup:** Test external service connectivity
4. **Health checks:** Verify upstream service availability

**Examples:**

```bash
# Test a public URL
curl -X POST http://localhost:8080/api/v1/settings/test-url \
  -H "Content-Type: application/json" \
  -H "Authorization: Bearer <admin-token>" \
  -d '{"url": "https://api.github.com"}'

# Response:
{
  "reachable": true,
  "latency": 152
}

# A private address is not accepted
curl -X POST http://localhost:8080/api/v1/settings/test-url \
  -H "Content-Type: application/json" \
  -H "Authorization: Bearer <admin-token>" \
  -d '{"url": "http://192.168.1.1"}'

# Response:
{
  "reachable": false,
  "latency": 0,
  "error": "connection to private ip addresses is blocked for security (detected: 192.168.x.x)"
}
```

**JavaScript Example:**

```javascript
const testURL = async (url) => {
  const response = await fetch('http://localhost:8080/api/v1/settings/test-url', {
    method: 'POST',
    headers: {
      'Content-Type': 'application/json',
      'Authorization': 'Bearer <admin-token>'
    },
    body: JSON.stringify({ url })
  });

  const data = await response.json();

  if (data.reachable) {
    console.log(`✓ ${url} is reachable (${data.latency}ms)`);
  } else {
    console.error(`✗ ${url} failed: ${data.error}`);
  }

  return data;
};

testURL('https://api.example.com');
```

**Python Example:**

```python
import requests

def test_url(url, api_base='http://localhost:8080/api/v1'):
    response = requests.post(
        f'{api_base}/settings/test-url',
        headers={
            'Content-Type': 'application/json',
            'Authorization': 'Bearer <admin-token>'
        },
        json={'url': url}
    )

    data = response.json()

    if response.status_code == 403:
        print('Admin access required')
    elif data.get('reachable'):
        print(f"✓ {url} is reachable ({data['latency']}ms)")
    else:
        print(f"✗ {url} failed: {data['error']}")

    return data

test_url('https://api.github.com')
```

**Security Considerations:**

- Only admin users can access this endpoint
- Private addresses and cloud metadata endpoints are never accepted
- The address is resolved and checked before the request, and again when connecting
- Requests have a short timeout and a small redirect limit

---

### SSL Certificates

#### List All Certificates

```http
GET /certificates
```

**Response 200:**

```json
[
  {
    "id": 1,
    "uuid": "cert-uuid-123",
    "name": "My Custom Cert",
    "provider": "custom",
    "domains": "example.com, www.example.com",
    "expires_at": "2026-01-01T00:00:00Z",
    "created_at": "2025-01-01T10:00:00Z"
  }
]
```

#### Upload Certificate

```http
POST /certificates/upload
Content-Type: multipart/form-data
```

**Request Body:**

- `name` (required) - Certificate name
- `certificate_file` (required) - Certificate file (.crt or .pem)
- `key_file` (required) - Private key file (.key or .pem)

**Response 201:**

```json
{
  "id": 1,
  "uuid": "cert-uuid-123",
  "name": "My Custom Cert",
  "provider": "custom",
  "domains": "example.com"
}
```

#### Delete Certificate

Delete a certificate. Requires that the certificate is not currently in use by any proxy hosts.

```http
DELETE /certificates/:id
```

**Parameters:**

- `id` (path) - Certificate ID (numeric)

**Response 200:**

```json
{
  "message": "certificate deleted"
}
```

**Response 400:**

```json
{
  "error": "invalid id"
}
```

**Response 409:**

```json
{
  "error": "certificate is in use by one or more proxy hosts"
}
```

**Response 500:**

```json
{
  "error": "failed to delete certificate"
}
```

**Note:** A backup is automatically created before deletion. The certificate files are removed from disk along with the database record.

#### Bulk Delete Certificates

Delete several certificates in one request. This endpoint is admin-only; other roles receive `403 Forbidden`. A single backup is taken before any deletion, so a batch of up to 200 certificates does not trigger one backup per certificate. Certificates in use, or not found, are reported in `failed` and do not stop the rest of the batch.

```http
POST /certificates/bulk-delete
```

**Request body:**

```json
{
  "uuids": ["3f2b8c1e-5a4d-4e7f-9b1a-2c3d4e5f6a7b"]
}
```

`uuids` must contain between 1 and 200 valid UUIDs. UUIDs are accepted case-insensitively and normalized to lowercase canonical form in the response. Duplicates are ignored.

**Response 200:**

```json
{
  "deleted": ["3f2b8c1e-5a4d-4e7f-9b1a-2c3d4e5f6a7b"],
  "failed": [{ "uuid": "9a8b7c6d-1e2f-4a3b-8c4d-5e6f7a8b9c0d", "reason": "in_use" }]
}
```

`reason` is one of `in_use`, `not_found` or `error`.

**Response 400:** `{"error": "invalid request"}` for a malformed body, or `{"error": "uuids must contain between 1 and 200 entries"}` / `{"error": "uuids must contain valid UUIDs"}`.

**Response 500:** `{"error": "failed to create backup before deletion"}`. Nothing is deleted in this case.

**Response 507:** `{"error": "insufficient disk space for backup"}`. Nothing is deleted in this case.

#### Export Certificate

Download a certificate, optionally with its private key, as a file.

```http
POST /certificates/:uuid/export
```

**Parameters:**

- `uuid` (path) - Certificate UUID

**Request Body:**

- `format` - Export file format
- `include_key` (boolean) - Include the private key in the export
- `pfx_password` - Password to protect the exported PFX file (PFX format only)
- `password` - Your own account password (required when `include_key` is `true`)

**Response 200:** The certificate file as a download.

**Response 403:** Returned when `include_key` is `true` and the password is missing or wrong, or the caller is not an admin.

**Notes:**

- Exporting a private key (`include_key: true`) requires an admin account and that admin's own account password.
- A wrong or missing password is rejected with 403. Each password check counts against the `login` [rate limit](#rate-limiting), and once that limit is reached the endpoint returns 429.
- Emergency-bypass sessions cannot export private keys, but they can still export certificates without the key.

---

### Proxy Hosts

#### List All Proxy Hosts

```http
GET /proxy-hosts
```

**Response 200:**

```json
[
  {
    "uuid": "550e8400-e29b-41d4-a716-446655440000",
    "domain_names": "example.com, www.example.com",
    "forward_scheme": "http",
    "forward_host": "localhost",
    "forward_port": 8080,
    "ssl_forced": false,
    "http2_support": true,
    "hsts_enabled": false,
    "hsts_subdomains": false,
    "block_exploits": true,
    "block_exploits_monitor": false,
    "websocket_support": false,
    "enabled": true,
    "enable_standard_headers": true,
    "locations": [],
    "created_at": "2025-01-18T10:00:00Z",
    "updated_at": "2025-01-18T10:00:00Z"
  }
]
```

#### Get Proxy Host

```http
GET /proxy-hosts/:uuid
```

**Parameters:**

- `uuid` (path) - Proxy host UUID

**Response 200:**

```json
{
  "uuid": "550e8400-e29b-41d4-a716-446655440000",
  "domain_names": "example.com",
  "forward_scheme": "https",
  "forward_host": "backend.internal",
  "forward_port": 9000,
  "ssl_forced": true,
  "websocket_support": false,
  "enabled": true,
  "enable_standard_headers": true,
  "created_at": "2025-01-18T10:00:00Z",
  "updated_at": "2025-01-18T10:00:00Z"
}
```

**Response 404:**

```json
{
  "error": "Proxy host not found"
}
```

#### Create Proxy Host

```http
POST /proxy-hosts
Content-Type: application/json
```

**Request Body:**

```json
{
  "domain_names": "new.example.com",
  "forward_scheme": "http",
  "forward_host": "localhost",
  "forward_port": 3000,
  "ssl_forced": false,
  "http2_support": true,
  "hsts_enabled": false,
  "hsts_subdomains": false,
  "block_exploits": true,
  "block_exploits_monitor": false,
  "websocket_support": false,
  "enabled": true,
  "enable_standard_headers": true,
  "locations": [
    {
      "path": "/api",
      "forward_scheme": "http",
      "forward_host": "api-server",
      "forward_port": 8000
    }
  ]
}
```

**Required Fields:**

- `domain_names` - Domain name(s), comma-separated
- `forward_host` - Target hostname or IP, without a scheme or port (see [Save checks](#save-checks))
- `forward_port` - Target port number. Send a whole number (`8080`) or text holding a whole number (`"8080"`). Any other value is refused with `400`.

**Optional Fields:**

- `forward_scheme` - Default: `"http"`
- `ssl_forced` - Default: `false`
- `http2_support` - Default: `true`
- `hsts_enabled` - Default: `false`
- `hsts_subdomains` - Default: `false`
- `block_exploits` - Default: `true`. Turns request filtering on or off. Together with `block_exploits_monitor` it sets one of three states:

  | `block_exploits` | `block_exploits_monitor` | State |
  | --- | --- | --- |
  | `false` | any | **Off**: no check. The monitor value is kept but has no effect. |
  | `true` | `false` | **Block**: matching requests get `403 Forbidden` and never reach the app. |
  | `true` | `true` | **Monitor**: matching requests are recorded in the security log and still reach the app. |

  `block_exploits=false` with `block_exploits_monitor=true` is treated as Off. Switching `block_exploits` back on for such a host (for example with bulk apply) puts it in Monitor. The host form clears both flags when Off is chosen.
- `block_exploits_monitor` - Default: `false`. When `true` (and `block_exploits` is `true`), matching requests are recorded instead of refused. A value that is not a true or false boolean is ignored, and the stored value stays as it was.
- `websocket_support` - Default: `false`
- `enabled` - Default: `true`
- `enable_standard_headers` - Default: `true` (for new hosts), `false` (for existing hosts migrated from older versions)
  - When `true`: Adds X-Real-IP, X-Forwarded-Proto, X-Forwarded-Host, X-Forwarded-Port headers
  - When `false`: Old behavior (headers only added for WebSocket or application-specific needs)
- `locations` - Default: `[]`. Custom paths that send part of the site to another upstream. Each entry takes the same fields as an update (see [Update Proxy Host](#update-proxy-host)). Create ignores any `uuid` sent in an entry and gives each location a new one.
- `basic_auth_enabled` - Default: `false`. Turns on the password prompt (see below). Only usable from a signed-in session, not an API key.
- `basic_auth_username` - Default: `""`. The shared username for the password prompt. Required when the prompt is on. Up to 64 printable characters, with no spaces, colons (`:`) or curly braces. Sending `""` on an update also clears the stored password.
- `basic_auth_password` - Default: absent. Write-only: it is never returned. Absent or `""` keeps the stored password. A new password must be 8 characters or more and at most 72 bytes. Turning the prompt on needs a password, either stored already or sent in the same request.

Every proxy host response carries a read-only `basic_auth_password_set` boolean (`true` when a password is stored). Responses never include the password or its stored scrambled form.

**Password prompt errors:** a write that breaks these rules answers `400` with an `error_code` and a message that never contains the submitted password or username:

- `basic_auth_username_required`: the prompt is on, or a password is being set, but there is no username.
- `basic_auth_username_invalid`: the username has a space, colon, curly brace or other disallowed character, or is longer than 64 characters.
- `basic_auth_password_required`: the prompt is turned on but no password is stored or sent.
- `basic_auth_password_too_short`: the new password has fewer than 8 characters.
- `basic_auth_password_too_long`: the new password is more than 72 bytes. Accents and emoji use more than one byte each.
- `basic_auth_forward_auth_conflict`: the host also has **Require Charon sign-in** on. A host can use only one of the two.
- `basic_auth_self_upstream`: the host forwards to Charon itself. The password prompt cannot protect Charon.

**Response 201:**

```json
{
  "uuid": "550e8400-e29b-41d4-a716-446655440001",
  "domain_names": "new.example.com",
  "forward_scheme": "http",
  "forward_host": "localhost",
  "enable_standard_headers": true,
  "forward_port": 3000,
  "locations": [],
  "created_at": "2025-01-18T10:05:00Z",
  "updated_at": "2025-01-18T10:05:00Z"
}
```

**Response 400:**

```json
{
  "error": "domain names is required"
}
```

**Response 400 (forward target not allowed):** A forward target, location target or advanced-configuration upstream that Charon does not accept returns this. The same response applies to updates.

```json
{
  "error": "This forward target is not allowed.",
  "error_code": "forward_target_refused"
}
```

#### Save checks

These checks run on create, update and duplicate. They look only at values the request adds or changes, so a value the request leaves as it is is saved without them.

- **Forward port:** a whole number from 1 to 65535. Applies to the host's `forward_port` and to each location's `forward_port`.
- **Forward host:** a host name or IP address with no `http://` or `https://`, no port and no path. Letters, digits, dots, hyphens and underscores are allowed in a host name, and at least one letter or digit is required. A bare IPv6 address (`2001:db8::5`) is accepted. For the host itself, a bracketed IPv6 address (`[2001:db8::5]`) is refused. A location accepts both forms.
- **Location path:** the rules in [Update Proxy Host](#update-proxy-host).
- **Locations per host:** at most 100. A save that adds locations above 100 is refused. A host that already has more than 100 keeps saving as long as the count does not grow.

Each refused value answers `400` with one of these texts:

| Problem | Text in `error` |
| --- | --- |
| Host port out of range | `invalid forward_port: must be between 1 and 65535` |
| Location port out of range | `invalid location forward_port: must be between 1 and 65535` |
| Port that is not a whole number | `invalid forward_port: must be an integer` |
| Host with a scheme, port or path | `forward host must be a host name or IP address without a scheme or port; use the scheme and port fields` |
| Location path that is not valid | `location path must start with / and name a sub-path, such as /api, using only letters, digits and - . _ ~ ! $ & ' ( ) + , ; = : @ /` |
| Location path with empty, `.` or `..` parts | `location path cannot contain empty, "." or ".." segments` |
| Location path over 256 characters | `location path must be 256 characters or fewer` |
| Location path with reserved text or Charon's emergency reset path | `location path contains reserved text` or `this location path is reserved for Charon's emergency reset` |
| Two locations with the same path | `two locations of this host use the same path` |
| More than 100 locations | `a proxy host can have at most 100 locations` |
| Host with a path prefix and locations | `a proxy host with a path cannot also have custom locations` |
| Forward target that Charon does not accept | `error_code` `forward_target_refused` (see [Create Proxy Host](#create-proxy-host)) |

Responses for a host with a forward address in a private range, or in the shared address space `100.64.0.0/10` used by some VPNs and carrier networks, include a `warnings` entry for `forward_host`. The entry is advisory and does not stop the save.

#### Update Proxy Host

```http
PUT /proxy-hosts/:uuid
Content-Type: application/json
```

**Parameters:**

- `uuid` (path) - Proxy host UUID

**Request Body:** (all fields optional)

Send only the fields you want to change. A field you leave out keeps its stored value.

```json
{
  "domain_names": "updated.example.com",
  "forward_port": 8081,
  "ssl_forced": true,
  "locations": [
    {
      "uuid": "7c9e6679-7425-40de-944b-e07fc1f90ae7",
      "path": "/api",
      "forward_scheme": "http",
      "forward_host": "api-server",
      "forward_port": 9000
    },
    {
      "path": "/static",
      "forward_scheme": "http",
      "forward_host": "files",
      "forward_port": 8080
    }
  ]
}
```

- `forward_port` takes the same forms as on create (a whole number or text holding one).
- `domain_names` is the comma-separated list of domain names.

**Locations**

`locations` is the list of custom paths on this host. Each entry has these fields:

- `path` - The path, such as `/api`. The same rules apply as to the host's path prefix: it must start with `/`, may use letters, digits and `- . _ ~ ! $ & ' ( ) + , ; = : @ /`, may not contain empty, `.` or `..` parts, and may be at most 256 characters. A trailing `/` is removed, so `/api/` is saved as `/api`. `/` on its own is refused.
- `forward_scheme` - `http` or `https`. Empty means `http`.
- `forward_host` - The host name or IP address to send these requests to.
- `forward_port` - A port from 1 to 65535.
- `uuid` - Optional. Use the `uuid` of an existing location of this host to keep that location.

What the `locations` field does on update:

- **Omitted or `null`:** the stored locations are kept as they are.
- **`[]`:** every location of the host is removed.
- **A list:** the host ends up with exactly the locations in the list. An entry whose `uuid` is one of this host's locations updates that location. Any other entry, with no `uuid` or with a `uuid` that is not one of this host's, is added as a new location with a new `uuid`. A stored location that is not in the list is removed.
- An entry that matches a stored location and changes none of its path, scheme, host or port keeps the stored values exactly.

A host with a path prefix cannot have locations. For such a host, a list with at least one entry is refused with `400`, and an empty list is accepted.

**Response 200:**

```json
{
  "uuid": "550e8400-e29b-41d4-a716-446655440000",
  "domain_names": "updated.example.com",
  "forward_port": 8081,
  "ssl_forced": true,
  "locations": [
    {
      "uuid": "7c9e6679-7425-40de-944b-e07fc1f90ae7",
      "path": "/api",
      "forward_scheme": "http",
      "forward_host": "api-server",
      "forward_port": 9000,
      "created_at": "2025-01-18T10:00:00Z",
      "updated_at": "2025-01-18T10:10:00Z"
    },
    {
      "uuid": "1b4e28ba-2fa1-11d2-883f-0016d3cca427",
      "path": "/static",
      "forward_scheme": "http",
      "forward_host": "files",
      "forward_port": 8080,
      "created_at": "2025-01-18T10:10:00Z",
      "updated_at": "2025-01-18T10:10:00Z"
    }
  ],
  "updated_at": "2025-01-18T10:10:00Z"
}
```

**Response 400:** a value the update adds or changes breaks one of the [Save checks](#save-checks), or a forward target is refused. The response is the same shape as the create errors.

**Response 404:**

```json
{
  "error": "proxy host not found"
}
```

**Response 409:** another request kept changing this host's forward targets while the save was being checked. Charon retries the save a few times first. This answer means the targets kept changing, so reload the host and try again.

```json
{
  "error": "the proxy host was changed by another request; reload and try again",
  "error_code": "proxy_host_changed"
}
```

**Response 500:** one of two cases.

- Charon could not read or write the stored host or its locations. Nothing is changed.

  ```json
  {
    "error": "Could not save the proxy host."
  }
  ```

- Caddy refused the new configuration. The previous host and its locations are kept. Administrators also get Caddy's reason in the text. Other callers get a fixed text.

  ```json
  {
    "error": "Failed to apply configuration (previous settings kept)",
    "error_code": "proxy_apply_failed"
  }
  ```

#### Delete Proxy Host

```http
DELETE /proxy-hosts/:uuid
```

**Parameters:**

- `uuid` (path) - Proxy host UUID

**Response 204:** No content

**Response 404:**

```json
{
  "error": "Proxy host not found"
}
```

#### Duplicate Proxy Host

```http
POST /proxy-hosts/:uuid/duplicate
Content-Type: application/json
```

Creates a copy of an existing host. The source host is not changed.

- The copy is **turned off** (`enabled: false`).
- Its domain names are **placeholders**: each one gets a `copy.` label in front, so `app.example.com` becomes `copy.app.example.com`. If that name is taken, Charon tries `copy-2.`, `copy-3.`, and so on, up to `copy-50.`.
- The copy keeps the same upstream, path prefix, certificate choice, access lists, security headers, sign-in gateway settings and per-user gateway permissions, locations, and icon.
- The uptime monitor is not copied, and the advanced config backup is cleared on the copy.
- Only a signed-in session can call this endpoint. API keys receive `403` with `error_code: "session_required"`.

**Parameters:**

- `uuid` (path) - Source proxy host UUID

**Request Body:** (optional)

The body may be left out, sent empty, or sent as `null` or `{}`. The only accepted field is `name`:

```json
{
  "name": "Plex (copy)"
}
```

- `name` - Optional display name for the copy. Must be a string. Any other field is refused with `400`.

**Response 201:**

Returns the new host in the same shape as [Get Proxy Host](#get-proxy-host), with a new `uuid`, `enabled: false`, and the placeholder domain.

```json
{
  "uuid": "550e8400-e29b-41d4-a716-446655440002",
  "name": "Plex (copy)",
  "domain_names": "copy.plex.example.com",
  "forward_scheme": "http",
  "forward_host": "localhost",
  "forward_port": 32400,
  "path_prefix": "/web",
  "enabled": false,
  "created_at": "2025-01-18T10:20:00Z",
  "updated_at": "2025-01-18T10:20:00Z"
}
```

Before you can use the copy, change its domain to a real one with `PUT /proxy-hosts/:uuid`, then enable it.

**Error responses:**

| Status | Body | When |
| --- | --- | --- |
| `400` | `{"error": "...", "error_code": "invalid_request", "fields": [...]}` | Malformed JSON, `name` is not a string, an unknown field is sent, or extra data follows the JSON |
| `403` | `{"error_code": "session_required"}` | Called with an API key |
| `403` | Admin-only error | A non-admin duplicates a host that uses a DNS provider, a DNS challenge, or advanced config |
| `404` | `{"error": "proxy host not found"}` | No host has that UUID |
| `409` | See below | The copy cannot be made (three codes) |
| `413` | Body-too-large error | The request body is over 1 MiB |
| `5xx` | Proxy apply-failed error | Charon could not apply the new configuration. The copy is removed again, so nothing is left behind |

Other `4xx` errors are the same ones `POST /proxy-hosts` returns for that problem, such as a refused forward target. The copy is never created with protection settings removed to get around them.

**`409` error codes:**

- `duplicate_name_unavailable` - Charon could not find a free `copy`, `copy-2`, ... `copy-50` name for the domain. Rename or delete earlier copies (hosts whose domain names start with `copy`) and try again. Nothing is created.

  ```json
  {
    "error": "Could not find a free name for the copy. Rename or delete earlier copies (hosts whose domain names start with \"copy\") and try again.",
    "error_code": "duplicate_name_unavailable"
  }
  ```

- `duplicate_source_domain_invalid` - One of the source host's domain names is not a valid domain name, or is too long to add a `copy` label to. Fix the source host's domain names and try again. Nothing is created.
- `duplicate_source_changed` - The source host was changed while the copy was being made. Try again.

---

#### Proxy Host Icon

Each proxy host has at most one icon, shown on the pass-through launcher and on uptime cards. Admins and users may manage icons (the same access as the proxy host itself). Image icons are stored as a PNG that Charon re-encodes, so the uploaded or downloaded bytes are never kept. Responses name the proxy host by `host_uuid`, never by the icon's own identifier.

| Method and path | Body | Success | Errors |
| --- | --- | --- | --- |
| `GET /host-icons/library?q=<text>&limit=<n>` | none | `200` `{"icons":[{"reference","name","preview_url"}],"attribution":{"text","license":"CC BY 4.0","url"}}` | `400` `icon_query_invalid` (empty after trimming, over 64 characters, or with control characters); `503` `icon_library_unavailable` |
| `POST /host-icons/link-preview` | JSON `{"url":"https://example.com/icon.png"}` | `200` `{"data_url":"data:image/png;base64,..."}` with `Cache-Control: no-store`; nothing is stored | `400` `icon_link_invalid` (bad body, missing, malformed, not `https`, or a private, loopback or reserved target); `413` `request_too_large`; `502` `icon_download_failed`; `413` `icon_too_large`; `400` `icon_type_unsupported`; `400` `icon_image_invalid`; `400` `icon_dimensions_too_large`; `429` when the API rate budget is enabled and spent |
| `GET /proxy-hosts/:uuid/icon` | none | `200` `{"host_uuid","icon","updated_at"}` | `404` `icon_not_found`; `404` host not found |
| `PUT /proxy-hosts/:uuid/icon` | JSON, tagged on `source`: `{"source":"selfhst","reference":"jellyfin"}` \| `{"source":"lucide","lucide_name":"gift","fg_color":"#ffffff","bg_color":"#7c3aed"}` \| `{"source":"emoji","emoji":"🎁"}` | `200`, same as GET | `400` `icon_source_invalid` (missing, `upload`, unknown, or fields of another source present); selfhst: `400` `icon_reference_invalid`, `502` `icon_download_failed`, `400` `icon_image_invalid`, `400` `icon_type_unsupported`, `503` `icon_library_unavailable`; lucide: `400` `icon_lucide_name_invalid`, `400` `icon_color_invalid`; emoji: `400` `icon_emoji_invalid` |
| `POST /proxy-hosts/:uuid/icon` | multipart, file field `icon` | `200`, same as GET | `413` `icon_too_large` (file over 512 KiB); `400` `icon_missing`; `400` `icon_type_unsupported` (SVG and other types are refused); `400` `icon_dimensions_too_large`; `400` `icon_image_invalid` |
| `DELETE /proxy-hosts/:uuid/icon` | none | `200` `{"message":"Icon removed"}` (also when there was no icon) | `404` host not found |

**Accepted uploads:** PNG, JPEG or WebP, detected from the file's content. At most 512 KiB, at most 2048 pixels on each side and 4 million pixels in total. Larger images are scaled down to fit 256 × 256. The picker crops every upload to a square before sending it. The server still checks and re-encodes whatever it receives, so the crop is a convenience, not a trust boundary.

**Link icons:** The picker calls `POST /host-icons/link-preview` to show a linked picture in its square cropper. `url` must be an absolute `https://` address with a public host; `http` and other schemes are refused before any request is made. Charon downloads the image once through its SSRF-safe client (no redirects, private and loopback addresses refused, 10 second timeout, body capped at 512 KiB), checks and re-encodes it like an upload, and returns the PNG as a `data:` URL without storing anything. Every refused address gets the same `icon_link_invalid` response, whatever the reason. The reason is written only to the server log and is never returned, on purpose, so the endpoint cannot be used to learn what is on your private network. The picker crops the picture to a square in the browser, and the cropped result is uploaded through `POST /proxy-hosts/:uuid/icon` when the host is saved. A link icon is therefore an ordinary upload icon from the server's point of view: the link itself is never kept or fetched again. When the API rate budget is enabled, each preview call counts against it.

**Lucide icons:** `lucide_name` is a lowercase, hyphenated Lucide icon name (shape checked only; the client validates it against the bundled icon set and falls back to a letter avatar on an unknown name). `fg_color`/`bg_color` are `#rrggbb` hex, case-insensitive on input and stored lowercase.

**Emoji icons:** `emoji` must be exactly one grapheme cluster (so multi-codepoint emoji such as flags and ZWJ sequences are accepted as a single icon, not rejected as "too long"), at most 64 bytes, with surrounding whitespace trimmed. Control and bidi-override characters are rejected.

Any successful `PUT`/`POST` replaces the whole icon row: switching a host from an image source to Lucide or emoji (or back) clears every column of the source it replaces.

**`IconView`:** the `icon` object is `{"source": ..., ...}` with only the fields of its source. `selfhst` and `upload` carry `url` (a same-origin path such as `/api/v1/auth/host-icons/<uuid>?v=<8 hex characters>`); `selfhst` on the management routes also carries `source_ref`; `lucide` carries `lucide_name`, `fg_color`, `bg_color`; `emoji` carries `emoji`. Lucide and emoji icons have no `url` — `GET /api/v1/auth/host-icons/:uuid` 404s for them, since there are no image bytes to serve.

**Search ranking** for `library`: exact name or reference first, then prefixes, then substring matches in name, reference or tags. `limit` defaults to 24 and is clamped to 1 to 50.

Selfh.st icons are downloaded only from the fixed selfh.st CDN address, and only for a reference that is in the library index.

---

### Remote Servers

> These endpoints manage what the web interface calls **Sources**. The URL paths and field names keep the original `remote-servers` wording.

#### List All Remote Servers

```http
GET /remote-servers
```

**Query Parameters:**

- `enabled` (optional) - Filter by enabled status (`true` or `false`)

**Response 200:**

```json
[
  {
    "uuid": "660e8400-e29b-41d4-a716-446655440000",
    "name": "Docker Registry",
    "provider": "docker",
    "host": "registry.local",
    "port": 5000,
    "reachable": true,
    "last_checked": "2025-01-18T09:55:00Z",
    "enabled": true,
    "created_at": "2025-01-18T09:00:00Z",
    "updated_at": "2025-01-18T09:55:00Z"
  }
]
```

#### Get Remote Server

```http
GET /remote-servers/:uuid
```

**Parameters:**

- `uuid` (path) - Remote server UUID

**Response 200:**

```json
{
  "uuid": "660e8400-e29b-41d4-a716-446655440000",
  "name": "Docker Registry",
  "provider": "docker",
  "host": "registry.local",
  "port": 5000,
  "reachable": true,
  "enabled": true
}
```

#### Create Remote Server

```http
POST /remote-servers
Content-Type: application/json
```

**Request Body:**

```json
{
  "name": "Production API",
  "provider": "generic",
  "host": "api.prod.internal",
  "port": 8080,
  "enabled": true
}
```

**Required Fields:**

- `name` - Server name
- `host` - Hostname or IP
- `port` - Port number

**Optional Fields:**

- `provider` - One of: `generic`, `docker`, `kubernetes`, `aws`, `gcp`, `azure` (default: `generic`)
- `enabled` - Default: `true`

**Response 201:**

```json
{
  "uuid": "660e8400-e29b-41d4-a716-446655440001",
  "name": "Production API",
  "provider": "generic",
  "host": "api.prod.internal",
  "port": 8080,
  "reachable": false,
  "enabled": true,
  "created_at": "2025-01-18T10:15:00Z"
}
```

#### Update Remote Server

```http
PUT /remote-servers/:uuid
Content-Type: application/json
```

**Request Body:** (all fields optional)

```json
{
  "name": "Updated Name",
  "port": 8081,
  "enabled": false
}
```

**Response 200:**

```json
{
  "uuid": "660e8400-e29b-41d4-a716-446655440000",
  "name": "Updated Name",
  "port": 8081,
  "enabled": false,
  "updated_at": "2025-01-18T10:20:00Z"
}
```

#### Delete Remote Server

```http
DELETE /remote-servers/:uuid
```

**Response 204:** No content

#### Test Remote Server Connection

Test connectivity to a remote server.

```http
POST /remote-servers/:uuid/test
```

**Parameters:**

- `uuid` (path) - Remote server UUID

**Response 200:**

```json
{
  "reachable": true,
  "address": "registry.local:5000",
  "latency_ms": 12,
  "timestamp": "2025-01-18T10:25:00Z"
}
```

**Response 200 (unreachable):**

```json
{
  "reachable": false,
  "address": "offline.server:8080",
  "error": "Could not connect to the target.",
  "timestamp": "2025-01-18T10:25:00Z"
}
```

**Response 400 (address not allowed):**

```json
{
  "error": "This destination is not allowed.",
  "error_code": "destination_refused"
}
```

**Response 429 (too many tests):** The response includes a `Retry-After` header with the number of seconds to wait. See [Connection Test Limit](#connection-test-limit).

**Note:** This endpoint updates the `reachable` and `last_checked` fields on the remote server. The error text is the same for every reason a connection fails, so it does not say which rule or port was involved.

---

#### Connection Test Limit

Each account can run 10 connection tests per minute. The limit is shared by the proxy host connection test (`POST /proxy-hosts/test`) and the remote server tests. A request over the limit gets `429` with a `Retry-After` header, and no connection is attempted.

### Docker Status

#### Local Docker Availability

```http
GET /docker/status
```

Reports whether the local Docker socket is usable. Requires a signed-in user with management access (passthrough users get 403). Takes no parameters. An unavailable Docker is a normal answer, so this endpoint returns 200 in every case.

**Response 200:**

```json
{
  "available": false,
  "reason": "socket_missing",
  "message": "No Docker socket is mounted into Charon."
}
```

- `available` - `true` when the local daemon answered, or answered too slowly to tell (`slow`)
- `reason` - One of: `ok`, `socket_missing`, `permission_denied`, `unreachable`, `slow`
- `message` - Short, safe description. It never includes paths, user IDs or group IDs.

The probe gives up after 2 seconds. A timeout reports `available: true` with reason `slow`, so a busy daemon is not treated as missing.

---

### Stored Credentials

Notification provider tokens, the mail server password and Web Push subscription secrets are never returned by the API. Provider responses show `has_token` instead, and the mail server password is shown as `********`.

- **`POST /notifications/providers/test`** answers `400` with `error_code` `PROVIDER_CREDENTIAL_UNREADABLE` when a saved credential cannot be opened with the keys Charon is set up with. Enter the credential again on the provider, then test again.
- **The mail server password** is changed only through `/settings/smtp`. The general settings endpoints (`POST /settings` and `PATCH /config`) answer `400` with `error_code` `use_typed_smtp_settings_endpoint` when asked to change `smtp_password` or `smtp_password_enc`.
- **`GET /crowdsec/console/status`** does not include a key field. The Console enrollment key is used once, to enroll, and is not kept.

### Live Logs & Notifications

#### Stream Live Logs (WebSocket)

Connect to a WebSocket stream of live security logs. This endpoint uses WebSocket protocol for real-time bidirectional communication.

Each user may hold 8 live streams open at once, and Charon allows 64 across all users. The live log, Cerberus log, Hecate log and stats streams share these limits. A connection over the limit is accepted and then closed with close code `1013` (Try Again Later) and the reason `stream_limit_reached`. Clients should not reconnect automatically on that code.

```http
GET /api/v1/logs/live
Upgrade: websocket
```

**Query Parameters:**

- `level` (optional) - Filter by log level. Values: `debug`, `info`, `warn`, `error`
- `source` (optional) - Filter by log source. Values: `cerberus`, `waf`, `crowdsec`, `acl`

**WebSocket Connection:**

```javascript
const ws = new WebSocket('ws://localhost:8080/api/v1/logs/live?source=cerberus&level=error');

ws.onmessage = (event) => {
  const logEntry = JSON.parse(event.data);
  console.log(logEntry);
};

ws.onerror = (error) => {
  console.error('WebSocket error:', error);
};

ws.onclose = () => {
  console.log('Connection closed');
};
```

**Message Format:**

Each message received from the WebSocket is a JSON-encoded `LogEntry`:

```json
{
  "level": "error",
  "message": "WAF blocked request from 203.0.113.42",
  "timestamp": "2025-12-09T10:30:45Z",
  "source": "waf",
  "fields": {
    "ip": "203.0.113.42",
    "rule_id": "942100",
    "request_uri": "/api/users?id=1' OR '1'='1",
    "severity": "CRITICAL"
  }
}
```

**Field Descriptions:**

- `level` - Log severity: `debug`, `info`, `warn`, `error`
- `message` - Human-readable log message
- `timestamp` - ISO 8601 timestamp (RFC3339 format)
- `source` - Component that generated the log (e.g., `cerberus`, `waf`, `crowdsec`)
- `fields` - Additional structured data specific to the event type

**Connection Lifecycle:**

- Server sends a ping every 30 seconds to keep connection alive
- Client should respond to pings or connection may timeout
- Server closes connection if client stops reading
- Client can close connection by calling `ws.close()`

**Error Handling:**

- If upgrade fails, returns HTTP 400 with error message
- Authentication required (when auth is implemented)
- Rate limiting: see the [Rate Limiting](features/rate-limiting.md) page for which limits apply to the management API.

**Example: Filter for critical WAF events only**

```javascript
const ws = new WebSocket('ws://localhost:8080/api/v1/logs/live?source=waf&level=error');
```

---

#### Get Security Notification Settings

Reports which security event kinds are sent. A kind counts as sent when at least one enabled notification provider has its box for that kind ticked. The response holds no provider details. To see which providers receive what, open **Settings** → **Notifications**.

```http
GET /api/v1/notifications/settings/security
```

The deprecated path `GET /api/v1/security/notifications/settings` returns the same body and adds deprecation headers.

**Response 200:**

```json
{
  "enabled": true,
  "security_waf_enabled": true,
  "security_acl_enabled": false,
  "security_rate_limit_enabled": false,
  "security_crowdsec_enabled": true
}
```

**Field Descriptions:**

- `enabled` - `true` when at least one of the four security event kinds is sent to at least one provider
- `security_waf_enabled` - `true` when at least one provider receives web application firewall events
- `security_acl_enabled` - `true` when at least one provider receives access list events, including address block events
- `security_rate_limit_enabled` - `true` when at least one provider receives rate limit events
- `security_crowdsec_enabled` - `true` when at least one provider receives CrowdSec events

**Response 500:**

```json
{
  "error": "Failed to retrieve settings"
}
```

---

#### Update Security Notification Settings (Retired)

This endpoint does not change any setting. Administrators get `410 Gone`, and other roles get `403 Forbidden`. Tick security events on each provider instead, under **Settings** → **Notifications**.

```http
PUT /api/v1/notifications/settings/security
```

The deprecated path `PUT /api/v1/security/notifications/settings` behaves the same way.

**Response 410:**

```json
{
  "error": "legacy_security_settings_deprecated",
  "message": "Use provider Notification Events.",
  "code": "LEGACY_SECURITY_SETTINGS_DEPRECATED"
}
```

---

### Import Workflow

#### Check Import Status

Check if there's an active import session.

```http
GET /import/status
```

**Response 200 (no session):**

```json
{
  "has_pending": false
}
```

**Response 200 (active session):**

```json
{
  "has_pending": true,
  "session": {
    "uuid": "770e8400-e29b-41d4-a716-446655440000",
    "filename": "Caddyfile",
    "state": "reviewing",
    "created_at": "2025-01-18T10:30:00Z",
    "updated_at": "2025-01-18T10:30:00Z"
  }
}
```

#### Get Import Preview

Get preview of hosts to be imported (only available when session state is `reviewing`).

```http
GET /import/preview
```

**Response 200:**

```json
{
  "hosts": [
    {
      "domain": "example.com",
      "forward_host": "localhost",
      "forward_port": 8080,
      "forward_scheme": "http"
    },
    {
      "domain": "api.example.com",
      "forward_host": "backend",
      "forward_port": 9000,
      "forward_scheme": "https"
    }
  ],
  "conflicts": [
    "example.com already exists"
  ],
  "errors": []
}
```

**Response 404:**

```json
{
  "error": "No active import session"
}
```

#### Upload Caddyfile

Upload a Caddyfile for import.

```http
POST /import/upload
Content-Type: application/json
```

**Request Body:**

```json
{
  "content": "example.com {\n    reverse_proxy localhost:8080\n}",
  "filename": "Caddyfile"
}
```

**Required Fields:**

- `content` - Caddyfile content

**Optional Fields:**

- `filename` - Original filename (default: `"Caddyfile"`)

**Response 201:**

```json
{
  "session": {
    "uuid": "770e8400-e29b-41d4-a716-446655440000",
    "filename": "Caddyfile",
    "state": "parsing",
    "created_at": "2025-01-18T10:35:00Z"
  }
}
```

**Response 400:**

```json
{
  "error": "content is required"
}
```

#### Upload Multiple Caddyfiles

Upload multiple Caddyfiles in a single request. Useful for importing configurations from multiple site files.

```http
POST /import/upload-multi
Content-Type: application/json
```

**Request Body:**

```json
{
  "files": [
    {
      "filename": "example.com.Caddyfile",
      "content": "example.com {\n    reverse_proxy localhost:8080\n}"
    },
    {
      "filename": "api.example.com.Caddyfile",
      "content": "api.example.com {\n    reverse_proxy localhost:9000\n}"
    }
  ]
}
```

**Required Fields:**

- `files` - Array of file objects (minimum 1)
  - `filename` (string, required) - Original filename
  - `content` (string, required) - Caddyfile content

**Response 200:**

```json
{
  "hosts": [
    {
      "domain": "example.com",
      "forward_host": "localhost",
      "forward_port": 8080,
      "forward_scheme": "http"
    },
    {
      "domain": "api.example.com",
      "forward_host": "localhost",
      "forward_port": 9000,
      "forward_scheme": "http"
    }
  ],
  "conflicts": [],
  "errors": [],
  "warning": ""
}
```

**Response 400 (validation error):**

```json
{
  "error": "files is required and must contain at least one file"
}
```

**Response 400 (parse error with warning):**

```json
{
  "error": "Caddyfile uses file_server which is not supported for import",
  "warning": "file_server directive detected - static file serving is not supported"
}
```

**TypeScript Example:**

```typescript
interface CaddyFile {
  filename: string;
  content: string;
}

const uploadCaddyfilesMulti = async (files: CaddyFile[]): Promise<ImportPreview> => {
  const { data } = await client.post<ImportPreview>('/import/upload-multi', { files });
  return data;
};

// Usage
const files = [
  { filename: 'site1.Caddyfile', content: 'site1.com { reverse_proxy :8080 }' },
  { filename: 'site2.Caddyfile', content: 'site2.com { reverse_proxy :9000 }' }
];
const preview = await uploadCaddyfilesMulti(files);
```

#### Commit Import

Commit the import after resolving conflicts.

```http
POST /import/commit
Content-Type: application/json
```

**Request Body:**

```json
{
  "session_uuid": "770e8400-e29b-41d4-a716-446655440000",
  "resolutions": {
    "example.com": "overwrite",
    "api.example.com": "keep"
  }
}
```

**Required Fields:**

- `session_uuid` - Active import session UUID
- `resolutions` - Map of domain to resolution strategy

**Resolution Strategies:**

- `"keep"` - Keep existing configuration, skip import
- `"overwrite"` - Replace existing with imported configuration
- `"skip"` - Same as keep

**Response 200:**

```json
{
  "imported": 2,
  "skipped": 1,
  "failed": 0
}
```

**Response 400:**

```json
{
  "error": "Invalid session or unresolved conflicts"
}
```

#### Cancel Import

Cancel an active import session.

```http
DELETE /import/cancel?session_uuid=770e8400-e29b-41d4-a716-446655440000
```

**Query Parameters:**

- `session_uuid` - Active import session UUID

**Response 204:** No content

---

## Launcher Access Checks

Both routes identify proxy hosts by their **UUID**, never by a numeric ID. They are available to every signed-in role, and API keys may call them.

### `GET /auth/accessible-hosts`

Lists the proxy hosts the caller may open from the app launcher: enabled hosts with at least one non-wildcard domain that the caller's permission mode allows. Sorted by name, case-insensitively.

**Response 200:**

```json
{
  "hosts": [
    {
      "uuid": "6f1c8a2e-0000-4000-8000-000000000001",
      "name": "Audiobooks",
      "url": "https://audiobooks.example.com",
      "icon": { "source": "selfhst", "url": "/api/v1/auth/host-icons/6f1c8a2e-0000-4000-8000-000000000001?v=3fa9c2d1" }
    },
    {
      "uuid": "2d7a9c10-0000-4000-8000-000000000002",
      "name": "Gift manager",
      "url": "https://gifts.example.com",
      "icon": { "source": "lucide", "lucide_name": "gift", "fg_color": "#ffffff", "bg_color": "#7c3aed" }
    },
    {
      "uuid": "51c0e7b4-0000-4000-8000-000000000003",
      "name": "Recipes",
      "url": "http://recipes.lan",
      "icon": { "source": "emoji", "emoji": "🍲" }
    },
    {
      "uuid": "9b2e4f60-0000-4000-8000-000000000004",
      "name": "Notes",
      "url": "http://notes.lan",
      "icon": null
    }
  ],
  "permission_mode": "deny_all"
}
```

- Each host carries `uuid`, `name`, `url` and `icon`. `url` is `https://` when the host forces SSL and `http://` otherwise, followed by the host's first non-wildcard domain. `name` is the host name, or that domain when the host name is blank.
- `icon` is `null` when the host has no icon. Otherwise it has a `source` and only that source's fields:
  - `selfhst` and `upload`: `url`, a same-origin path that serves the picture (`GET /auth/host-icons/:uuid`). The `?v=` value changes whenever the picture changes.
  - `lucide`: `lucide_name`, `fg_color` and `bg_color` (both `#rrggbb`). The browser draws the icon; no request is made.
  - `emoji`: `emoji`, one emoji character.
- The numeric `id` and `domain_names` were removed in v0 with no deprecation window.

### `GET /auth/check-host/:uuid`

Reports whether the caller may open one proxy host.

**Path Parameters:**

- `uuid` - The proxy host UUID

**Response 200:**

```json
{ "host_uuid": "6f1c8a2e-0000-4000-8000-000000000001", "can_access": true }
```

**Response 404:** `{"error": "Proxy host not found"}` when no host has that UUID. This applies in every permission mode, so an unknown UUID never answers `can_access: true`.

The `host_id` field from earlier versions was removed.

### `GET /auth/host-icons/:uuid`

Serves the stored PNG icon of one proxy host. `:uuid` is the proxy host UUID. A `<img>` tag on the launcher requests this URL with the sign-in cookie.

**Response 200:** the PNG bytes, with `Content-Type: image/png`, `X-Content-Type-Options: nosniff`, `Content-Security-Policy: default-src 'none'; sandbox`, `Cache-Control: private, max-age=86400` and `ETag: "<sha256>"`. A matching `If-None-Match` gets `304`.

**Response 404:** `{"error": "Icon not found", "error_code": "icon_not_found"}`. The same response is returned when the host does not exist, when a passthrough account may not open it (not granted, or disabled), when the host has no image icon, and when its icon is a Lucide or emoji icon. A caller therefore cannot tell these cases apart.

Admin and user roles may read any host's icon. A passthrough account may read only the icons of enabled hosts that are granted to it.

This route is not throttled by the sign-in limiter. When the opt-in API rate limit is on, each image request counts against the budget. That is accepted on purpose: icons are cached by the browser for a day, so a repeat visit sends no icon requests.

---

## Rate Limiting

Two independent limiters can answer `429 Too Many Requests`. Both use the same response:

```http
HTTP/1.1 429 Too Many Requests
Retry-After: 60
Content-Type: application/json; charset=utf-8

{"error":"Too many requests. Please wait before trying again."}
```

`Retry-After` is an integer number of seconds (at least 1). The body never echoes request data.

### Login protection (always on)

A per-client token bucket in front of `/api/v1/auth/*` and every route that verifies an account password.

- **`login`** (default 10 requests per 600 s, burst 10, one token per 60 s): `POST /auth/login`, and every password check: `POST /auth/change-password`, `POST /user/profile` (email change only), `PUT /users/:id` (own password), `POST /certificates/:uuid/export` (with `include_key`), `POST /invite/accept`, `POST /security/enable` and `POST /security/disable` (with `break_glass_token`).
- **`session`** (default 60 requests per 60 s): `POST /auth/refresh`, `GET /auth/status`, `GET /invite/validate`, `POST /auth/change-password` (the request itself, in addition to the `login` check), and any future `/auth` route.
- **`api_key`** (default 600 requests per 60 s, per key): every request that authenticates with a profile API key (`Authorization: Bearer charon_...`) draws on its own key's budget, so an automation key cannot exhaust the `session` or `login` budgets. A presented key that does not match is charged to `login` instead. Once `login` is spent, a presented key answers `429` without a lookup, so valid keys are also refused until the window clears. A key whose user is disabled, locked or deleted is treated the same as an unmatched key.

Budgets are set with `CHARON_AUTH_RATELIMIT_APIKEY_REQUESTS` (default `600`) and `CHARON_AUTH_RATELIMIT_APIKEY_WINDOW` (default `60` seconds).

All password verifications from one client share the `login` bucket. A signed-in caller's password checks also draw on a separate per-account bucket with the same numbers. That bucket follows the account to any address and is never shared between accounts. A break-glass request that carries no code is not charged. `GET /auth/me`, `POST /auth/logout`, `GET /auth/accessible-hosts`, `GET /auth/check-host/:uuid` and `GET /auth/host-icons/:uuid` are not throttled. `GET /auth/verify` (the sign-in gateway check) is not charged for a valid cookie, but a cookie that fails verification is charged to the `session` budget (see [Require Charon Sign-In](#require-charon-sign-in-sign-in-gateway)). Valid emergency bypass requests, `/api/v1/emergency/*` and the Tier-2 server are never throttled.

Password checks answer `429` with `Retry-After` once their bucket is spent. A password-checking route that has no sign-in protection configured answers `503` with `{"error": "Sign-in protection is unavailable"}` instead of checking the password. This does not happen in a normal install. `POST /security/enable` answers `409` with `error_code: security_config_changed` if the stored break-glass setting changed while the code was being checked. Retry the request.

Clients are identified by the resolved client address (IPv4 per address, IPv6 per /64). Each bucket tracks up to 10,000 clients; when it is full, the client seen least recently is dropped and starts again with a full budget. Behind a reverse proxy, configure `CHARON_TRUSTED_PROXIES` so the real client is used; see [Trusted Proxies](configuration/trusted-proxies.md). Budgets are configurable through the `CHARON_AUTH_RATELIMIT_*` environment variables; see [Login Protection](features/login-protection.md). State is in memory and resets on restart.

### API rate limiter (opt-in)

The Cerberus rate limiter, off by default, defaults to 100 requests per 60 s with a burst of 20 per client when enabled. It is turned on and off with the Rate Limiting switch, together with the proxy limit. It counts every `/api/v1` call per client address, with or without a credential. These calls are exempt:

- Requests from an administrator signed in with a password to `/api/v1/security`, `/api/v1/settings` and `/api/v1/config`.
- Exactly three routes, matched by method and route, for callers that do not present an API key: `POST /api/v1/auth/login` (counted by the `login` budget above), `GET /api/v1/auth/me` (the session check after sign-in) and `GET /api/v1/setup` (the setup status). A spent limit therefore cannot lock an administrator out of signing in to change it.

API keys are never exempt. `/api/v1/auth/verify` and every other route are counted.

The numbers can be read and saved with the endpoints below. Each value is taken from a saved setting, then from the `CHARON_SECURITY_RATELIMIT_REQUESTS`, `CHARON_SECURITY_RATELIMIT_WINDOW` and `CHARON_SECURITY_RATELIMIT_BURST` environment variables, then from the defaults.

- **Saved numbers are checked.** `security.rate_limit.requests`, `security.rate_limit.window` and `security.rate_limit.burst` are checked when they are saved through `POST /api/v1/settings`, `PATCH /api/v1/config` or `PUT /api/v1/security/api-rate-limit`. Each must be a whole number from 1 up to its maximum: requests 100000, window 86400 (seconds), burst 10000. An empty value means "not set" and is allowed. A value outside those limits is refused with `400` and `"error_code": "invalid_rate_limit_setting"`.
- **A saved budget that cannot be applied falls back to the defaults.** The limiter then uses 100 requests per 60 s with a burst of 20 and keeps limiting. If even those defaults cannot be applied, the request answers `503` with `{"error": "Rate limiting is unavailable"}`. It is never passed through without a limit.
- **Clients dropped at the cap are counted.** The limiter tracks up to 10,000 clients. Each client dropped to make room increments `charon_ratelimit_evictions_total` with the label `limiter="api"` (see [Metrics](#metrics-prometheus)).

### Management API limit settings

These endpoints read and save the numbers behind the Management API limit card. Only administrators can use them.

#### Read the limit

```http
GET /api/v1/security/api-rate-limit
```

API keys can call this endpoint. Example response:

```json
{
  "enabled": true,
  "requests": 100,
  "window_sec": 60,
  "burst": 20,
  "sources": {"requests": "default", "window_sec": "default", "burst": "default"},
  "bounds": {"max_requests": 100000, "max_window_sec": 86400, "max_burst": 10000}
}
```

- `enabled`: whether the Rate Limiting switch is on.
- `requests`, `window_sec`, `burst`: the values in force now.
- `sources`: where each value comes from. `setting` is a saved value, `environment` is a `CHARON_SECURITY_RATELIMIT_*` variable, and `default` is the built-in value.
- `bounds`: the largest value each field accepts. The smallest is `1`.

#### Save the limit

```http
PUT /api/v1/security/api-rate-limit
Content-Type: application/json

{"requests": 200, "window_sec": null, "burst": 40}
```

Each field works the same way:

- **Left out**: unchanged.
- **`null`**: the saved value is removed, so the value falls back to the environment variable or the default.
- **A whole number** from `1` up to the bound: saved.

The whole body is checked before anything is saved. A success returns the same object as the GET call.

Sign-in with a password is required. An API key is refused with `403` and the code `session_required`.

Errors:

- `400` with `"error_code": "invalid_rate_limit_setting"`: a number is outside its bounds. Nothing is saved.
- `400` with `"error_code": "invalid_rate_limit_setting"` and a message that the setting must be a whole number: a field is not a number, such as text or `true`. Nothing is saved.

Each saved change is recorded in the audit log.

### Login protection status

```http
GET /security/login-protection
```

Admin only. Returns the effective settings and how Charon sees the caller.

```json
{
  "enabled": true,
  "login":   { "requests": 10, "window_seconds": 600 },
  "session": { "requests": 60, "window_seconds": 60 },
  "trusted_proxy_count": 1,
  "caller_client_key": "203.0.113.7",
  "caller_client_scope": "public",
  "untrusted_forwarded_headers": {
    "local":  { "count": 3, "last_seen": "2026-09-24T10:11:12Z", "last_peer": "172.18.0.5", "last_peer_scope": "private" },
    "public": { "count": 0, "last_seen": null, "last_peer": "", "last_peer_scope": "" }
  }
}
```

- `trusted_proxy_count` is the number of entries in the effective (validated) trusted-proxy list.
- `caller_client_key` and `caller_client_scope` (`loopback`, `private` or `public`) show the client identity Charon uses for the current request.
- `untrusted_forwarded_headers` counts requests that carried `X-Forwarded-For` or `X-Real-IP` from a peer that is not a trusted proxy, kept separately for local (loopback or private) and public peers. `last_seen` is `null` while `count` is 0.

## Pagination

🚧 Pagination is not yet implemented.

Future pagination:

```http
GET /proxy-hosts?page=1&per_page=20
```

## Filtering and Sorting

🚧 Advanced filtering is not yet implemented.

Future filtering:

```http
GET /proxy-hosts?enabled=true&sort=created_at&order=desc
```

## Webhooks

🚧 Webhooks are not yet implemented.

Future webhook events:

- `proxy_host.created`
- `proxy_host.updated`
- `proxy_host.deleted`
- `remote_server.unreachable`
- `import.completed`

## SDKs

No official SDKs yet. The API follows REST conventions and can be used with any HTTP client.

### JavaScript/TypeScript Example

```typescript
const API_BASE = 'http://localhost:8080/api/v1';

// List proxy hosts
const hosts = await fetch(`${API_BASE}/proxy-hosts`).then(r => r.json());

// Create proxy host
const newHost = await fetch(`${API_BASE}/proxy-hosts`, {
  method: 'POST',
  headers: { 'Content-Type': 'application/json' },
  body: JSON.stringify({
    domain: 'example.com',
    forward_host: 'localhost',
    forward_port: 8080
  })
}).then(r => r.json());

// Test remote server
const testResult = await fetch(`${API_BASE}/remote-servers/${uuid}/test`, {
  method: 'POST'
}).then(r => r.json());
```

### Python Example

```python
import requests

API_BASE = 'http://localhost:8080/api/v1'

# List proxy hosts
hosts = requests.get(f'{API_BASE}/proxy-hosts').json()

# Create proxy host
new_host = requests.post(f'{API_BASE}/proxy-hosts', json={
    'domain': 'example.com',
    'forward_host': 'localhost',
    'forward_port': 8080
}).json()

# Test remote server
test_result = requests.post(f'{API_BASE}/remote-servers/{uuid}/test').json()
```

## Support

For API issues or questions:

- GitHub Issues: <https://github.com/StyxWorks/charon/issues>
- Discussions: <https://github.com/StyxWorks/charon/discussions>
