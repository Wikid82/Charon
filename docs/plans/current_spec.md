# Duplicate Proxy Host: Implementation Plan

Date: 2026-12-09. Status: **Rev 3** (approved; revised after Supervisor review of Rev 1 and a final Supervisor
re-review of Rev 2, see "Revision history" at the end). Our own feature work, not a user-submitted issue.
Branch: `feat/duplicate-proxy-host`, cut from `origin/development` (which already contains path-prefix routing,
PR #2231). PR target: `development`.
Previous spec (path-prefix routing, GitHub #2222 / PR #2231, merged) archived at
`docs/plans/archive/2026-12-09_path-prefix-routing-2222_spec.md`.

**Goal:** One click on the Proxy Hosts list makes a copy of an existing host: the same upstream, TLS, access rules,
headers, path prefix, locations, group, icon and per-user gateway permissions. The server creates the copy as a new row
with its own UUID, gives it domain names that cannot collide with any existing route, and stores it **turned off**. The
UI then opens the editor on the copy so the user can set its real domain right away.

**Approach (summary):**

- New endpoint `POST /api/v1/proxy-hosts/:uuid/duplicate`, next to the existing `/proxy-hosts/:uuid/icon`
  sub-resource. The body is optional and can carry only `name`.
- New service method `ProxyHostService.DuplicateAsSnapshot`. It runs in one write-locked transaction and through the
  same `checkHostWrite` gate as `Create`, so every existing rule (route uniqueness, location conflicts, forward-target
  policy, sign-in gateway eligibility, admin-only fields, advanced-config limits) applies unchanged.
- Everything attached to the host is copied **by value, wholesale**: the host row, each location row, the icon row and
  the `user_permitted_hosts` rows. Only identity, ownership and state fields are reset. Reflection guards on all three
  models, plus an inventory test over the AutoMigrate list, force an explicit decision for any field or related table
  added later.
- To avoid collisions, the copy gets a **placeholder domain**: a `copy` label goes in front of every domain entry
  (`app.example.com` becomes `copy.app.example.com`, `*.example.com` becomes `*.copy.example.com`). If that is taken,
  the server tries `copy-2`, `copy-3` and so on, up to `copy-50`. The path prefix is copied unchanged.
- The copy is stored with `enabled = false`. Section 3.5 gives the reasons.

---

## 1. Introduction

### 1.1 Objectives

1. Let a user set up a similar host (for example a second app behind the same access list, certificate, headers and
   options) without copying every field by hand.
2. Do it with a **server-side** endpoint. A frontend-only pre-fill cannot copy what the browser does not see:
   `advanced_config` is hidden from non-admins, `proxy_group_id` is `json:"-"`, icons live in their own table, and
   per-user gateway permissions live in the `user_permitted_hosts` join table.
3. Never create a live route by accident, and never fail because the copy collides with the original's route.
4. Keep the copy's protective settings (sign-in gateway, per-user gateway blocks, access list, WAF, security headers,
   block exploits). Never drop them silently, including settings stored outside the `proxy_hosts` row.

### 1.2 Non-goals

- Bulk duplication of several hosts at once.
- Duplicating redirection hosts. They are a separate resource; a follow-up can reuse the same placeholder helper.
- An "enabled" toggle inside the editor. Hosts are still turned on with the list's Status switch.
- Overrides in the request body other than `name`, such as domains or a path. The user changes those in the editor,
  which already validates them. Unknown body keys are refused (Section 3.4.4), so a caller never believes an override
  took effect.
- API-key access. The route is `session_only` (Section 3.6).
- Copying uptime history or request statistics (Section 3.4.1, related-table inventory).

---

## 2. Research Findings

All references were checked against `feat/path-prefix-routing-2222` at `9df550342`, which is the content merged into
`development` as PR #2231 (`15200b5b1`). Rev 2 corrects several Rev 1 line references (`checkHostWrite` is at `:170`,
`createChecked` at `:456`).

### 2.1 Resource naming and routes

| Item | Actual name | Location |
| --- | --- | --- |
| Model | `models.ProxyHost` (table `proxy_hosts`, `id INTEGER PRIMARY KEY AUTOINCREMENT`) | `backend/internal/models/proxy_host.go` |
| Locations | `models.Location`, `ProxyHostID` FK, `OnDelete:CASCADE` (declared on `ProxyHost.Locations`) | `backend/internal/models/location.go` |
| Icon | `models.ProxyHostIcon`, one per host (`proxy_host_id` unique), fields include `Emoji` | `backend/internal/models/proxy_host_icon.go:29-45` |
| Gateway permissions | `User.PermittedHosts []ProxyHost` `many2many:user_permitted_hosts`; join model `models.UserPermittedHost{UserID, ProxyHostID}` (composite PK, **no FK constraint** in the created table) | `backend/internal/models/user.go:83`, `:215-219` |
| Uptime monitor | `models.UptimeMonitor.ProxyHostID *uint` | `backend/internal/models/uptime.go:12-13` |
| AutoMigrate list | inline in `migrateModels` | `backend/internal/api/routes/migrate.go:33-82` |
| Routes | `/api/v1/proxy-hosts`, `/proxy-hosts/:uuid`, `/proxy-hosts/:uuid/icon` | `backend/internal/api/handlers/proxy_host_handler.go:462-473` (`RegisterRoutes`, body cap `limitRequestBody(maxHostRequestBodyBytes)` at `:463`) |
| Credential classes | Map `credentialRouteClasses`; inventory test `backend/internal/api/routes/credential_routes_inventory_test.go` | `backend/internal/api/middleware/credential_routes.go:112-126` |
| Service | `services.ProxyHostService` | `backend/internal/services/proxyhost_service.go` |
| Frontend API | `frontend/src/api/proxyHosts.ts` | `createProxyHost`, `updateProxyHost`, ... |
| Frontend hook | `frontend/src/hooks/useProxyHosts.ts` (`QUERY_KEY = ['proxy-hosts']`) | |
| List page | `frontend/src/pages/ProxyHosts.tsx` (actions column at lines 633-665, `handleEdit` at 203) | |
| Editor | `frontend/src/components/ProxyHostForm.tsx` (`ProxyHostFormProps` at 164) | |

Resources are addressed by UUID (`:uuid`), never by numeric ID. Gin already serves static and parameter segments side
by side under `/proxy-hosts/` (for example `PUT /proxy-hosts/bulk-update-acl` next to `PUT /proxy-hosts/:uuid`), so
`/proxy-hosts/:uuid/duplicate` does not conflict with `POST /proxy-hosts/test`.

### 2.2 What is unique and what is descriptive

| Field | Unique? | Notes |
| --- | --- | --- |
| `uuid` | Yes, `uniqueIndex` | Generated by the server |
| `name` | **No** (plain `index`) | Free text, shown in the list and uptime (`DisplayName`) |
| `domain_names` | **Route-unique together with `path_prefix`** (`checkSameTableRouteConflict`, `domain_uniqueness.go:96`) | Comma-separated, stored canonical (`CanonicalDomainNames`). Each entry is validated by `domainname.Validate` (`domainname.go:33`). Required. |
| `path_prefix` | Part of the route key, compared with `domainname.PathPrefixKey` (case-insensitive) | Cannot be combined with `locations` (`errPathPrefixWithLocations`, `proxyhost_service.go:162`) |
| Domains vs redirection hosts | A proxy host domain must not appear on any redirection host (`checkCrossTableDomainConflict`, `domain_uniqueness.go:62`; today returns an anonymous `errors.New("domain already in use by another host")` at `:72`) | |
| Location paths | A prefix must not equal another host's location path on a shared domain, in either direction (`checkLocationPathConflict`, `:114`) | |

**Key finding: disabled rows count.** `loadHostRoutes` (`domain_uniqueness.go:33`) and `checkLocationPathConflict`
read enabled and disabled rows alike. So turning the copy off is **not** enough to avoid a collision: a copy with the
original's exact domains and path is refused by `checkHostWrite` whatever its `enabled` value. The copy must get a
different route key.

**Legacy domain values.** `domainname.Validate` refuses names over 253 characters, non-punycode Unicode labels, an
embedded `/`, and bracketed IPv6 (`[::1]` does not parse as an IP and fails the label rule). Rows stored before the
validation existed may still hold such entries. They are a problem of the **source**, and no copy label can fix them
(Section 3.3, S1 fix).

### 2.3 The write path the duplicate must reuse

`ProxyHostService.createChecked` (`proxyhost_service.go:456-475`):

1. `WithWriteLock(s.db, &models.ProxyHost{}, ...)` (`database/write_lock.go:24`): a transaction that takes SQLite's
   database-wide write lock with a no-op `UPDATE` before running `fn`. Concurrent callers block on the lock (bounded by
   `busy_timeout(5000)`, `database.go:31`) and then see the winner's committed rows. The app pool is
   `SetMaxOpenConns(1)` (`database.go:222`).
2. `checkHostWrite(tx, host, 0, admin, verdicts)` (`proxyhost_service.go:170`): normalizes the prefix, then runs the
   route, cross-table and location conflict checks, `validateProxyHost`, location target checks, listener and
   forward-target refusal (using `verdicts` from `preflightHostNames`, `forward_preflight.go:120`, which does DNS
   lookups **outside** the lock), `gateway().CheckHostWrite` (`forward_auth_service.go:245`), `ensureCertificateExists`
   (existence only, `certificate_service.go:69`; it never checks that the certificate covers the domains),
   advanced-config normalization, reserved-text and size checks, and `ensureAdminOnlyFieldsUnchanged`.
3. `CreateKeepingSent(tx, host, sentColumns)` (`create_sent.go:53`). GORM replaces a zero value with the column's
   `default:` tag on insert, so a cloned `enabled=false`, `http2_support=false`, `block_exploits=false` or
   `security_headers_enabled=false` would come back as `true` unless the column is listed as "sent". It reads each
   sent value **before** `tx.Create`, then writes them back with a map `Updates` and sets them on the struct.
   `SentDefaultColumns` (`create_sent.go:17`) builds that list from JSON keys; `createChecked` passes `reflect.Bool`.
4. `readProxyHostSnapshot` (`host_restore.go:64`) returns the written host and locations for `RemoveCreated`
   (`host_restore.go:155-188`). `RemoveCreated` today deletes **locations, monitors and the icon** before the host. It
   does **not** delete `user_permitted_hosts` rows.

**Verified pitfall (Rev 1 B1).** GORM marks an untagged integer primary key `HasDefaultValue = true` and
`AutoIncrement = true` (`gorm@v1.31.2/schema/schema.go:338-348`). A "every defaulted column" list built from
`HasDefaultValue` therefore includes `id`. `CreateKeepingSent` would read `ID = 0` before the insert and write it back
afterwards (`UPDATE proxy_hosts SET id = 0 WHERE id = <new>`), and set `dup.ID = 0` on the struct. A local probe on this
branch confirmed it: after the call, `h.ID == 0` and one row with `id = 0` exists. Every later step keyed on the new ID
(locations, icon, permissions, `readProxyHostSnapshot`) would then hit the wrong row. Rev 2 excludes primary-key,
auto-increment and auto-timestamp fields (Section 3.4.2).

**Not reusable: `insertKeepingValues`** (`host_restore.go:105-113`). It inserts and then runs
`Model(row).Select("*").Updates(want)` with `want` copied before the insert. It is built for restores that keep the
**original** IDs. For a fresh row, `want.ID` is 0 and `Select("*")` with a separate destination includes the primary
key, which gives the same `id = 0` rewrite. The duplicate does not use it.

The handler side (`ProxyHostHandler.Create`, `proxy_host_handler.go:532-672`) then calls `applyOrRestore` with
`RemoveCreated`, sends the `proxy_host` "created" notification (`proxyHostCreatedEventData`), starts
`go h.uptime.SyncAndCheckForHost(host.ID)`, and answers with `NewProxyHostResponse(&host, warnings)` when
`generateForwardHostWarnings` returns warnings (`:663-667`), otherwise with the bare model and `proxyHostFlags`.
`Get` (`:675-685`) answers through `jsonForRoleWithFlags(..., proxyHostFlagsWith(h.leftOutHosts(), isAdmin(c)))`.

### 2.4 Admin-only fields and API keys

- `ensureAdminOnlyFieldsUnchanged` (`host_admin_policy.go:42`) compares `dns_provider_id`, `use_dns_challenge`,
  `advanced_config` and `advanced_config_backup` against the stored row. A new row stores none of them, so a
  **non-admin** create that carries any of them is refused with `ErrAdminOnlyHostField`.
- `Create` refuses an API key when `advanced_config` is set (`middleware.RefuseAPIKeyCaller`). `Update` refuses key
  changes to the access list, security header profile and raw config (`keyChangesProtectedHostFields`).
- Assigning per-user host permissions is an admin action (`user_handler.go` `assignPermittedHosts`, `:546-560`).

### 2.5 Sign-in gateway

`ForwardAuthService.CheckHostWrite` (`forward_auth_service.go:245-283`) refuses `forward_auth_enabled` on a new row
when the gateway is not ready. When a cookie domain is set, it refuses any domain outside that cookie domain, using
`forwardauth.HostWithinCookieDomain` (`backend/internal/security/forwardauth/forwardauth.go:27-37`): a name matches
when it **equals** the cookie domain or **ends with** `.<cookie domain>` (any depth; a leading `*.` is ignored). So
`copy.app.example.com` and `*.copy.example.com` both stay inside a cookie domain of `example.com`. A placeholder under a
different name, such as `.invalid`, would be refused.

### 2.6 Per-user gateway permissions (Rev 1 B2)

`User.CanAccessHost` (`models/user.go:168-193`): admins always pass. Otherwise the user's `PermittedHosts` (rows of
`user_permitted_hosts`) are:

- `allow_all` (and the default branch): a **blocklist**. A host in the list is denied; every other host is allowed.
- `deny_all` (the default for pass-through accounts, GitHub #2201): an **allowlist**. Only hosts in the list are allowed.

A copy without permission rows would therefore be **open** to every `allow_all` user who was explicitly blocked from
the source, once the copy is enabled. The field reflection guard over `models.ProxyHost` cannot see this, because the
rows live in another table. Rev 2 copies the rows (Section 3.4.1).

Gateway decision cache: `forwardAuthWriteTables` (`backend/internal/api/handlers/forward_auth_decision_cache.go:20-28`)
lists `settings`, `users`, `user_permitted_hosts` and `proxy_hosts`. `watch` (`:76-95`) registers GORM `create`,
`update` and `delete` callbacks that invalidate every cached allow when `tx.Statement.Table` is one of them. Writes made
through the model (`tx.Create(&[]models.UserPermittedHost{...})`, `tx.Where(...).Delete(&models.UserPermittedHost{})`)
resolve `Statement.Table` to `user_permitted_hosts` and trigger it. Raw `tx.Exec` would not (it goes through the raw
callback chain), so the duplicate must not use raw SQL for these rows.

Observed while verifying (not in scope, filed): `DeleteSnapshot` (`proxyhost_service.go:547-574`) leaves a deleted
host's `user_permitted_hosts` rows behind, and the join table has no FK. Because `proxy_hosts.id` is `AUTOINCREMENT`,
IDs are never reused, so the stale rows grant or block nothing. Filed as **#2236** (low). See Section 6.

### 2.7 Caddy generation

`caddy.GenerateConfig` (`caddy/config.go:116`) skips disabled hosts (`config.go:565`, `if !host.Enabled { continue }`),
and the DNS-provider collection in `manager.go:314` skips them too. The manager loads hosts with
`Preload("Locations").Preload("Certificate").Preload("AccessList").Preload("SecurityHeaderProfile").Preload("DNSProvider").Find(&hosts)`
(`manager.go:205`). A disabled copy therefore adds no route, no TLS subject and no ACME order.

### 2.8 Uptime (finding, filed as GitHub #2235)

`UptimeService.SyncMonitors` (`uptime_service.go:219`) and `SyncAndCheckForHost` (`:1417`) create proxy host monitors
with `Enabled: true` whatever `host.Enabled` is, and never sync the flag. A disabled host's monitor checks its public
URL and shows as down. The change from pending to down does not notify (`oldStatus != "pending"`, `:735`). Every copy
this feature makes is disabled, so the problem will show up more often. Filed as **#2235** (medium, open). See
Section 6.

### 2.9 Frontend

- `useProxyHosts` exposes `mutateAsync` wrappers and invalidates `QUERY_KEY` on success. The new mutation follows the
  same pattern.
- `ProxyHosts.tsx` keeps `showForm` and `editingHost` state. `handleEdit(host)` opens `ProxyHostForm` with
  `host={editingHost}`, and `handleSubmit` calls `updateHost(editingHost.uuid, data)`. After a duplicate, the page sets
  `editingHost` to the returned copy, and saving then goes through the normal update path.
- `ProxyHostForm` copies `enabled: host?.enabled ?? true` into its form data (`:195`) and sends it back on save, so a
  saved copy stays disabled until the user turns it on in the list.
- `ProxyHost.certificate_id?: number | string | null` (`frontend/src/api/proxyHosts.ts:53`).
- Locale parity is enforced by tests like `frontend/src/__tests__/pathPrefixLocales.test.ts`, which uses
  `__tests__/utils/localeKeys` across all 28 bundled locales.
- `frontend/src/components/ui/Alert.tsx` exists for an inline notice.

---

## 3. Technical Specifications

### 3.1 EARS requirements

| ID | Type | Requirement |
| --- | --- | --- |
| R1 | Event | **When** an authorized session user sends `POST /api/v1/proxy-hosts/:uuid/duplicate` for an existing host, the system **shall** create a new proxy host with a new server-generated UUID and a new, non-zero row ID. Its configuration is copied from the source as Section 3.4.1 says, and the system answers `201` with the new host. |
| R2 | Ubiquitous | The duplicated host **shall** be stored with `enabled = false`. |
| R3 | Ubiquitous | The duplicated host's `domain_names` **shall** be the source's entries with the label `copy` (attempt 1) or `copy-N` (attempt N, 2 to 50) put in front, as Section 3.3 says, using the lowest attempt whose route claim is free. |
| R4 | Ubiquitous | The duplicated host's `path_prefix`, upstream, TLS, protection, header, group and location settings **shall** equal the source's. Each location row **shall** be a full value copy with only identity, owner and timestamps reset. |
| R5 | Unwanted | **If** every attempt whose placeholder is valid is already taken (or the remaining attempts are too long), **then** the system **shall** answer `409` with `error_code` `duplicate_name_unavailable` and create nothing. |
| R5a | Unwanted | **If** a source domain entry fails `domainname.Validate`, or the attempt-1 placeholder of a valid entry is too long, **then** the system **shall** answer `409` with `error_code` `duplicate_source_domain_invalid` and create nothing. |
| R6 | Unwanted | **If** the copy fails any check that `Create` applies (admin-only fields for a non-admin, gateway not ready, forward target refused, advanced config too large, ...), **then** the system **shall** answer with exactly the status and body `Create` gives for that refusal and create nothing. Protective settings are never dropped to make the copy pass. |
| R7 | Unwanted | **If** the source UUID does not exist, **then** the system **shall** answer `404` `{"error":"proxy host not found"}`. |
| R8 | Unwanted | **If** applying the proxy configuration fails after the insert, **then** the system **shall** remove the copy with its locations, icon, monitors and permission rows (`RemoveCreated`) and answer as `Create` does (`respondProxyApplyFailed`). |
| R9 | Optional | **Where** the body has a non-empty `name`, the copy **shall** use it, trimmed. Otherwise the copy's name is `<source name> (copy)`, or empty when the source name is empty. |
| R10 | Unwanted | **If** the caller authenticates with an API key, **then** the system **shall** answer `403` `session_required` (route class `session_only`). |
| R11 | Event | **When** the user picks **Duplicate** on a row of the Proxy Hosts list, the UI **shall** call the endpoint and, on success, refresh the list and open the editor on the returned copy, with a notice that the copy is off and needs its domain names changed (plus a certificate note when the copy has a custom certificate). |
| R12 | Unwanted | **If** the duplicate request fails, **then** the UI **shall** show the server's `error` text in an error toast and leave the editor closed. |
| R13 | Ubiquitous | Duplicating **shall not** change the source host, its locations, its icon, its permission rows or its monitor. |
| R14 | Ubiquitous | The duplicated host **shall** have exactly the source's `user_permitted_hosts` rows (same user IDs), so `CanAccessHost` gives every non-admin user the same answer for the copy as for the source, in both `allow_all` and `deny_all` modes. |
| R15 | Ubiquitous | The source host **shall** stay editable (domains, path) while copies of it exist, because the copies claim only `copy[-n].` names. |
| R16 | Ubiquitous | The generated Caddy configuration **shall** be identical before and after a duplicate. |

### 3.2 API contract

```text
POST /api/v1/proxy-hosts/:uuid/duplicate
Auth: session cookie or session bearer token (management group); API keys refused (session_only)
Body (optional): absent/empty/whitespace-only, `null`, `{}` or `{"name": "<string>"}`. Unknown keys are refused.
      Content-Type is not checked (same as bindJSON). Cap: maxHostRequestBodyBytes (1 MiB) via the existing
      limitRequestBody middleware on the route.
```

| Status | Body | When |
| --- | --- | --- |
| `201` | Proxy host JSON with the **same shape, flags and role-based redaction as `GET /proxy-hosts/:uuid`** (associations preloaded: `certificate`, `access_list`, `security_header_profile`, `proxy_group`, `locations`). Non-admins get `has_advanced_config` instead of `advanced_config`/`advanced_config_backup`. No `warnings` key (Section 3.4.4 step 6). | Success |
| `400` | `respondInvalidRequest` body (`{"error":..., "error_code":"invalid_request", "fields":[...]}`), identical to a `bindJSON` failure | Malformed JSON, `name` not a string, an unknown key, or trailing data after the JSON value |
| `413` | `respondIfBodyTooLarge` body | Body over the cap |
| `403` | Existing coded admin-only body (`respondAdminOnlyHostError`) | Non-admin, and the source has a DNS provider, DNS challenge or advanced config |
| `403` | `{"error_code":"session_required"}` | API key caller (middleware) |
| `404` | `{"error":"proxy host not found"}` | Unknown UUID |
| `409` | `{"error":"Could not find a free name for the copy. Rename or delete earlier copies (hosts whose domain names start with \"copy\") and try again.","error_code":"duplicate_name_unavailable"}` | R5 |
| `409` | `{"error":"This host's domain names cannot be copied: one is not a valid domain name, or is too long to add a \"copy\" label to. Fix the host's domain names, then try again.","error_code":"duplicate_source_domain_invalid"}` | R5a |
| `409` | `{"error":"The proxy host changed while it was being copied. Try again.","error_code":"duplicate_source_changed"}` | Section 3.4.3 step 3b |
| `4xx` | Same as `Create` via `respondHostWriteError` (forward-target refused, forward-auth refused codes, `advanced_config_too_large`, `reference_missing`, generic 400) | R6 |
| `5xx` | `respondProxyApplyFailed` body | R8 |

Example: the source is `{"name":"Plex","domain_names":"plex.example.com","path_prefix":"/web","enabled":true,...}`, and
the frontend sends the body `{"name":"Plex (copy)"}`. The response is
`201 {"uuid":"<new>","name":"Plex (copy)","domain_names":"copy.plex.example.com","path_prefix":"/web","enabled":false,...}`.

No database schema change. No migration.

### 3.3 Collision avoidance: placeholder domains

**Decision:** keep `name` descriptive (only a suffix), and make the **routable key** unique with a placeholder label put
in front of each domain entry. The path prefix is copied unchanged.

New pure helpers in `backend/internal/services/proxyhost_duplicate.go`:

```go
// maxDuplicateAttempts bounds the copy-label search (copy, copy-2, ... copy-50).
const maxDuplicateAttempts = 50

// duplicateLabel returns "copy" for attempt 1 and "copy-<n>" for attempt n >= 2.
func duplicateLabel(attempt int) string

// validateDuplicateSource returns ErrDuplicateSourceDomainInvalid (wrapped, naming no domain) when any stored entry of
// domainNames fails domainname.Validate. It runs once, before the attempt loop.
func validateDuplicateSource(domainNames string) error

// placeholderDomains returns the canonical domain list of a copy for the given attempt. It returns
// errPlaceholderTooLong when a labelled entry fails domainname.Validate (the only possible cause once the source
// passed validateDuplicateSource: the name grew past 253 characters).
func placeholderDomains(domainNames string, attempt int) (string, error)
```

Per-entry rule (input is the stored canonical list, split on `,`):

| Entry kind | Example in | Attempt 1 out | Attempt 3 out |
| --- | --- | --- | --- |
| Hostname | `app.example.com` | `copy.app.example.com` | `copy-3.app.example.com` |
| Apex / single label | `example.com`, `nas` | `copy.example.com`, `copy.nas` | `copy-3.example.com` |
| Wildcard | `*.example.com` | `*.copy.example.com` | `*.copy-3.example.com` |
| IPv4 / IPv6 literal (`net.ParseIP != nil`) | `10.0.0.5`, `::1` | `copy.invalid` | `copy-3.invalid` |
| Multiple | `a.example.com,b.example.com` | `copy.a.example.com,copy.b.example.com` | same label on every entry |
| Mixed IP + name | `10.0.0.5,app.example.com` | `copy.invalid,copy.app.example.com` | |

The result goes through `CanonicalDomainNames`, so several IP entries fold into one `copy[-n].invalid`.

**Error classification (S1).** The attempt loop distinguishes three causes, so the user gets advice that fits:

| Cause | Detected | Error | Advice |
| --- | --- | --- | --- |
| A source entry fails `domainname.Validate` (over 253 chars, Unicode not in punycode, embedded `/`, `[::1]`, ...) | `validateDuplicateSource`, before the loop | `ErrDuplicateSourceDomainInvalid` -> `409 duplicate_source_domain_invalid` | Fix the source host's domains |
| Valid source, but `copy.<entry>` is over 253 chars | `placeholderDomains` returns `errPlaceholderTooLong` at **attempt 1** | `ErrDuplicateSourceDomainInvalid` | Fix (shorten) the source host's domains; no label can fit |
| `copy` .. `copy-(n-1)` taken and `copy-n.<entry>` is too long (n >= 2) | `errPlaceholderTooLong` at attempt n >= 2 | `ErrDuplicateNameUnavailable` -> `409 duplicate_name_unavailable` | Rename or delete earlier copies (shorter labels free up) |
| All 50 attempts valid but taken | loop end | `ErrDuplicateNameUnavailable` | Same |

Neither message names the offending domain value (no echo of stored data into an error string); the user sees the host's
domains in the editor.

**Why a label in front, not a different TLD or a blank domain:**

| Option | Verdict | Reason |
| --- | --- | --- |
| Blank `domain_names` on a disabled draft | Rejected | `validateProxyHost` requires domains. `FirstDomain`, `PublicURL`, uptime, the launcher, the import conflict checks and the Caddy guard all assume a domain. Making drafts domain-less would weaken invariants that #2231 just settled. |
| Relax uniqueness for disabled rows | Rejected | #2231 deliberately counts disabled rows ("Disabled rows count"). The copy would block the **original's** own edits (the original's update would collide with the copy's claim), and every enable path would need a separate re-check. |
| Change the path prefix (`/copy`) | Rejected | Refused for hosts with locations (`errPathPrefixWithLocations`), changes routing meaning, and still sits on the real domain. |
| Suffix to `.invalid` for every entry | Rejected | `ForwardAuthService.CheckHostWrite` refuses domains outside the cookie domain, so gateway-protected hosts could not be copied at all. |
| **Label in front (`copy.<entry>`)** | **Chosen** | `HostWithinCookieDomain` is a suffix match of any depth (Section 2.5), so every labelled name stays inside the cookie domain the source was inside, and gateway-protected hosts copy without a refusal. The name is valid under `domainname.Validate`, is clearly a placeholder, and the same rule covers hosts with a path prefix, with locations, and with several domains. IP entries, which cannot take a label, fall back to the reserved `.invalid` TLD (RFC 2606). The gateway refuses IP domains anyway. |

**Certificates (corrected from Rev 1, S2).** A front label does **not** generally keep wildcard certificate coverage.
A wildcard covers exactly one label: `*.example.com` covers `copy.example.com` (copy of the apex `example.com`) but
**not** `copy.app.example.com` (copy of `app.example.com`) and **not** `*.copy.example.com` (copy of `*.example.com`).
There is no security gap: the copy is disabled, so Caddy serves no TLS for it (Section 2.7), and the certificate choice
only matters once the user sets the real domain. `checkHostWrite` only checks that the certificate exists, never that it
covers the domains (`ensureCertificateExists`), which is existing behavior for every edit and is unchanged here. The
editor notice gains a line for copies that carry a `certificate_id` (Section 3.7) telling the user to check that the
certificate covers the domain names they enter. The cookie-domain reasoning above is unaffected.

**Free-claim check per attempt** (inside the write lock): the candidate is free when all three existing checks pass:
`checkSameTableRouteConflict(tx, candidate, src.PathPrefix, 0)`,
`checkCrossTableDomainConflict(tx, candidate, &models.RedirectionHost{})` and
`checkLocationPathConflict(tx, candidate, src.PathPrefix, src.Locations, 0)`. A conflict sentinel moves on to the next
attempt. Any other error, such as a DB failure, aborts and rolls back. That needs the cross-table check to return a
sentinel instead of an anonymous `errors.New` (Commit 2). Helper in `domain_uniqueness.go`:

```go
// routeClaimFree reports whether domains+prefix+locations collide with no stored proxy or redirection host.
// Conflict sentinels (errDomainExists, errRouteExists, errLocationPathTaken, errCrossTableDomainTaken) mean "not free";
// any other error is returned.
func routeClaimFree(tx *gorm.DB, domainNames, pathPrefix string, locations []models.Location) (bool, error)
```

**Retry-cap semantics (S3).**

- **Serialization, no naming race.** The whole search, the insert and the related-row copies run inside one
  `WithWriteLock` transaction. SQLite's write lock is database-wide (Section 2.3), so two duplicates of the same source
  run one after the other: the second sees the first's committed `copy.` row and takes `copy-2.`. Neither fails, and
  neither can pick the same label. The second waits at most `busy_timeout` (5 s) for the lock; the first holds it for
  at most 50 × 3 indexed reads plus a handful of inserts.
- **Cap exhausted.** When no attempt is free, `DuplicateAsSnapshot` returns `ErrDuplicateNameUnavailable` from inside
  the transaction callback, so `WithWriteLock` rolls back. Nothing was written yet at that point (the loop runs before
  any insert), and the response is `409`.
- **Global pool for IP-only hosts.** Every IP-only source maps to the same names (`copy.invalid`, `copy-2.invalid`, ...),
  so for a given path prefix, all IP-only copies across the install share one pool of 50. The 51st IP-only copy with
  the same prefix gets `409 duplicate_name_unavailable` until earlier copies are renamed or deleted. This is accepted:
  IP-only proxy hosts are rare, and the message says which hosts to clean up.
- **Freed labels are reused.** The search always starts at attempt 1. After `copy.app.example.com` is renamed or
  deleted, the next duplicate of that source takes `copy.` again, even if `copy-2.` still exists. Labels carry no
  meaning beyond "a free placeholder".

Cost: at most 50 attempts × 3 reads of the host tables, all inside one SQLite transaction. That is negligible at the
expected scale (hundreds of hosts). The common case is one attempt.

Interaction with wildcard hosts: `copy.app.example.com` may fall under another host's `*.app.example.com`. Route
uniqueness matches exact names only (wildcard vs specific is a documented non-goal, `domain_uniqueness.go:170-174`), and
the generator puts exact names ahead of wildcards (`10e931f09`, on `development`; GitHub #2226 is still **open**, see
Section 6). The copy is disabled, so nothing changes until the user enables it. Enabling it without editing would take
that one name away from the wildcard host. The user does that on purpose, and the editor notice tells them to change the
domain first.

### 3.4 Component design: backend

#### 3.4.1 What is copied (field and table disposition)

Every piece of state attached to a host is copied **by Go value copy, wholesale**, and then only identity, ownership
and state fields are reset. A field added to any of these models later is therefore **copied by default**, and a
reflection guard (Section 4, B-T3a/b/c) forces an explicit decision for it. Rev 1 copied locations and the icon through
explicit field lists, and its icon list already missed `ProxyHostIcon.Emoji`; Rev 2 removes every explicit copy list.

**A. `models.ProxyHost` (`cloneForDuplicate`)**: `dup := *src`, then:

| Field(s) | Disposition |
| --- | --- |
| `ID` | `0` (new row; GORM assigns it on insert) |
| `UUID` | `uuid.NewString()` |
| `CreatedAt`, `UpdatedAt` | zero (GORM sets them) |
| `Name` | Section 3.1 R9 |
| `DomainNames` | the chosen placeholder (Section 3.3) |
| `Enabled` | `false` |
| `AdvancedConfigBackup` | `""`. It is the source's edit history, not configuration. Clearing it also stops a non-admin from being refused only because of a stale backup. Documented in `docs/api.md`. |
| `Locations` | `cloneLocationsForDuplicate(src.Locations)` (part B) |
| `Certificate`, `AccessList`, `SecurityHeaderProfile`, `DNSProvider`, `ProxyGroup` (association pointers) | `nil`, so GORM never upserts the referenced rows. The FK IDs are kept. |
| Every other field: `PathPrefix`, `ForwardScheme`, `ForwardHost`, `ForwardPort`, `SSLForced`, `HTTP2Support`, `HSTSEnabled`, `HSTSSubdomains`, `BlockExploits`, `WebsocketSupport`, `Application`, `CertificateID`, `AccessListID`, `AdvancedConfig`, `ForwardAuthEnabled`, `WAFDisabled`, `SecurityHeaderProfileID`, `SecurityHeadersEnabled`, `SecurityHeadersCustom`, `EnableStandardHeaders` (including `nil`), `DNSProviderID`, `UseDNSChallenge`, `ProxyGroupID` | Copied as stored (by the value copy; no code names them) |

`CertificateID` is copied on purpose: the copy should keep the source's TLS choice, and the user changes it in the
editor if the new domain needs another certificate (Section 3.3, Certificates). Let's Encrypt certificates are never
assigned through `certificate_id` (start-up clears them, `routes.go:181`). `ensureCertificateExists` still runs.

**B. `models.Location` (`cloneLocationsForDuplicate`)**: for each `i`, `l := src[i]` (value copy), then reset `ID = 0`,
`UUID = uuid.NewString()`, `ProxyHostID = 0` (set to the new host's ID at insert), `CreatedAt`/`UpdatedAt` zero. Every
other field (today `Path`, `ForwardScheme`, `ForwardHost`, `ForwardPort`) is copied by the value copy. Order is kept.

**C. `models.ProxyHostIcon` (`cloneIconForDuplicate`)**: `icon := *src`, then reset `ID = 0`,
`UUID = uuid.NewString()`, `ProxyHostID = <new host ID>`, `ProxyHost = nil`, `CreatedAt`/`UpdatedAt` zero. Every other
field (today `Source`, `Data`, `SHA256`, `SourceRef`, `LucideName`, `FgColor`, `BgColor`, `Emoji`) is copied. `Data`
is a `[]byte`; the copy may share the backing array because it is only read and then written by the insert. Skipped
when the source has no icon or the table is absent (`readHostIcon` handles both).

**D. `user_permitted_hosts` (`copyHostPermissions`)** (B2): every row with `proxy_host_id = src.ID` is copied with
`ProxyHostID = <new host ID>` and the same `UserID`. This keeps `CanAccessHost` identical for every user in **both**
modes:

- `allow_all` (blocklist): a user blocked from the source is blocked from the copy. Without this, the copy would be open
  to them once enabled. This is the protective case the Rev 1 design dropped.
- `deny_all` (allowlist): a user granted the source is granted the copy. This is parity, not new privilege. Pass-through
  and `deny_all` users can already reach whatever upstream the source points at, and anyone able to edit the copy's
  upstream could already edit the source's upstream with the same rights.

Who may cause this copy: any caller allowed to duplicate (management group, session only). Permission rows are normally
written by admins only. A non-admin duplicate creates rows only as an exact mirror of rows an admin already set for the
source, on a host the caller could create anyway; it cannot add, widen or name any other user or host. Rows are written
through the model (`tx.Create(&rows)`), never raw SQL, so the gateway decision cache hook sees the `user_permitted_hosts`
table and invalidates (Section 2.6). The insert of the `proxy_hosts` row invalidates it as well.

**E. Related-table inventory.** Every table that references `proxy_hosts`, with its decision. The inventory test
(B-T12) fails when the AutoMigrate list gains a table that references `proxy_hosts` and is not in this table:

| Table | How it references `proxy_hosts` | Disposition | Reason |
| --- | --- | --- | --- |
| `locations` | `ProxyHost.Locations` has-many, `proxy_host_id` | **Copied** (B) | Configuration |
| `proxy_host_icons` | `ProxyHostIcon.ProxyHost` belongs-to, `proxy_host_id` | **Copied** (C) | Presentation the user set; a copy should look like its source |
| `user_permitted_hosts` | `User.PermittedHosts` many2many join, `UserPermittedHost.ProxyHostID` | **Copied** (D) | Access control; dropping it opens the copy to blocked users |
| `uptime_monitors` | `UptimeMonitor.ProxyHost` belongs-to, `proxy_host_id` | **Not copied** | Runtime state and history, tied to the source's real URL. The periodic sync creates one for the copy (#2235). |

Out of the inventory's scope, noted for completeness: `request_logs.host_id` is a request **host name** string written by
the stats ingester (`stats_ingester.go:142`), not a reference to `proxy_hosts`; it is history and is not copied.

#### 3.4.2 Foundation helper (`backend/internal/services/create_sent.go`, Commit 2)

```go
// AllDefaultColumns returns the DB names of the columns of model that carry a default value GORM would substitute for
// a zero value on insert, so a value copy can be inserted with CreateKeepingSent and keep its zero values
// (false, "", nil) instead of the defaults. It never returns a primary-key, auto-increment, autoCreateTime or
// autoUpdateTime column: those are assigned by the database or GORM on insert and must not be written back.
func AllDefaultColumns(tx *gorm.DB, model any) ([]string, error)
```

Rule: iterate `stmt.Schema.Fields` directly (not JSON keys, so `json:"-"` fields are covered) and keep a field when
`field.HasDefaultValue && field.DBName != ""` **and not** `field.PrimaryKey || field.AutoIncrement ||
field.AutoCreateTime != 0 || field.AutoUpdateTime != 0`. `SentDefaultColumns` keeps its current contract. Extract the
shared "is this a restorable default column" predicate into one unexported function used by both, so the PK exclusion
also hardens `SentDefaultColumns` (today safe only because `id` is `json:"-"` and never in `sentJSONKeys`).

Results today: `ProxyHost` gives `path_prefix`, `forward_scheme`, `ssl_forced`, `http2_support`, `hsts_enabled`,
`hsts_subdomains`, `block_exploits`, `websocket_support`, `application`, `enabled`, `forward_auth_enabled`,
`waf_disabled`, `security_headers_enabled`, `enable_standard_headers`, `use_dns_challenge`. `Location` gives
`forward_scheme`. `ProxyHostIcon` and `UserPermittedHost` give none. (A local schema probe on this branch listed exactly
these plus `id` for the first three models, which confirms B1.) The tests (B-T8) assert `id` is absent for every model.

#### 3.4.3 New service API (`backend/internal/services/proxyhost_duplicate.go`)

```go
// ErrDuplicateNameUnavailable is returned when no copy label gives a free, valid route claim.
var ErrDuplicateNameUnavailable = errors.New("no free name for the copy")

// ErrDuplicateSourceDomainInvalid is returned when a source domain entry is not valid, or is too long to take a copy
// label. Renaming earlier copies cannot help; the source must be fixed.
var ErrDuplicateSourceDomainInvalid = errors.New("source domain names cannot be copied")

// ErrDuplicateSourceChanged is returned when the source's forward names changed between the
// pre-lock DNS preflight and the locked read.
var ErrDuplicateSourceChanged = errors.New("proxy host changed while it was being copied")

// errPlaceholderTooLong is placeholderDomains' signal that a labelled entry exceeds the name length limit.
var errPlaceholderTooLong = errors.New("placeholder domain too long")

// DuplicateOptions are the caller's optional overrides.
type DuplicateOptions struct {
	// Name replaces the default "<source name> (copy)" when non-nil and non-blank after trimming.
	Name *string
}

// DuplicateAsSnapshot copies the proxy host with sourceUUID into a new, disabled host on behalf of a caller and
// returns the stored state it wrote (for RemoveCreated). admin has the same meaning as in CreateAs.
// Returns gorm.ErrRecordNotFound (wrapped) for an unknown source.
func (s *ProxyHostService) DuplicateAsSnapshot(sourceUUID string, admin bool, opts DuplicateOptions) (ProxyHostSnapshot, error)

// cloneForDuplicate applies the host disposition of Section 3.4.1 A (pure; no DB).
func cloneForDuplicate(src *models.ProxyHost, name, domainNames string) models.ProxyHost

// cloneLocationsForDuplicate applies Section 3.4.1 B (pure).
func cloneLocationsForDuplicate(src []models.Location) []models.Location

// cloneIconForDuplicate applies Section 3.4.1 C (pure).
func cloneIconForDuplicate(src *models.ProxyHostIcon, hostID uint) models.ProxyHostIcon

// copyHostPermissions copies every user_permitted_hosts row of host from to host to, through the model so the
// gateway decision cache hook fires. No-op (does not call tx.Create) when the source has no rows: GORM's Create
// returns gorm.ErrEmptySlice for an empty slice, and the common case is a source with no permission rows at all.
func copyHostPermissions(tx *gorm.DB, from, to uint) error

// deleteHostPermissions removes every user_permitted_hosts row of a host, through the model. Used by RemoveCreated.
func deleteHostPermissions(tx *gorm.DB, hostID uint) error

// duplicateName returns the copy's name from the source name and the optional override.
func duplicateName(sourceName string, override *string) string

// forwardNamesOf already exists at backend/internal/services/forward_preflight.go:90 (used by preflightHostNames
// and import_name_budget.go) and is reused as-is, NOT redeclared here. It returns forward_host followed by each
// location's forward_host AND advancedDialHosts(host.AdvancedConfig); step 3b below relies on that advanced-config
// coverage so an edit to advanced config between the preflight read and the locked read is also caught, rather
// than failing open in refuseForwardTarget (forward_target_policy.go:311).

// duplicatePreflightHook runs between the preflight and the locked read. nil in production; tests set it (B-T7).
var duplicatePreflightHook func()
```

`deleteHostPermissions` lives in `host_restore.go` next to `deleteHostIcon` and `deleteHostMonitors`.

#### 3.4.4 `DuplicateAsSnapshot` algorithm

```text
1. src0 := read source by uuid with Preload("Locations") (outside the lock; for DNS preflight only).
   Not found -> return wrapped gorm.ErrRecordNotFound.
2. probe := cloneForDuplicate(src0, "", src0.DomainNames); verdicts := preflightHostNames(&probe)
   // DNS outside the lock, as Create. Then, if duplicatePreflightHook != nil, call it.
3. WithWriteLock(s.db, &models.ProxyHost{}, func(tx) {
     a. src := re-read source by uuid with Preload("Locations") inside tx. Not found -> ErrRecordNotFound.
     b. If !slices.Equal(forwardNamesOf(src), forwardNamesOf(src0)) -> ErrDuplicateSourceChanged
        (the verdicts only cover src0's names; this avoids the read-outside-the-lock problem tracked in #2024).
     c. validateDuplicateSource(src.DomainNames)                         -> ErrDuplicateSourceDomainInvalid
     d. for attempt := 1..maxDuplicateAttempts:
           domains, err := placeholderDomains(src.DomainNames, attempt)
           errPlaceholderTooLong: attempt == 1 -> ErrDuplicateSourceDomainInvalid; else -> ErrDuplicateNameUnavailable
           free, err := routeClaimFree(tx, domains, src.PathPrefix, src.Locations); err -> return err
           if free { chosen = domains; break }
        none chosen -> ErrDuplicateNameUnavailable        // returned from fn, so the transaction rolls back
     e. dup := cloneForDuplicate(src, duplicateName(src.Name, opts.Name), chosen)
     f. s.checkHostWrite(tx, &dup, 0, admin, verdicts)   // full Create gate (uses dup.Locations); refusals returned unchanged
     g. locs := dup.Locations; dup.Locations = nil       // insert the host alone, then each location explicitly
        hostCols := AllDefaultColumns(tx, &models.ProxyHost{}); CreateKeepingSent(tx, &dup, hostCols)
        // dup.ID is now the new, non-zero ID (B1 fix: id is never in hostCols)
     h. locCols := AllDefaultColumns(tx, &models.Location{})
        for i := range locs { locs[i].ProxyHostID = dup.ID; CreateKeepingSent(tx, &locs[i], locCols) }
     i. if icon := readHostIcon(tx, src.ID); icon != nil {
          c := cloneIconForDuplicate(icon, dup.ID); CreateKeepingSent(tx, &c, AllDefaultColumns(tx, &models.ProxyHostIcon{}))
        }
     j. copyHostPermissions(tx, src.ID, dup.ID)
     k. written = readProxyHostSnapshot(tx, dup.ID)
   })
4. s.invalidateCertCache(); return written
```

Notes:

- Step 3f re-runs the route checks that 3d already passed. That repeat is intended: one gate, no special case.
- Step 3g/h: locations are inserted one by one with their own defaulted-column list instead of through GORM's
  association save, so a location field that has a `default:` tag (today `forward_scheme`, later maybe more) keeps a
  copied zero value. `dup.Locations` is detached only after `checkHostWrite`, which needs them.
- Any error at any step returns from `fn`, so `WithWriteLock` rolls back the whole copy (host, locations, icon,
  permissions). A refusal at step 3f, for example `ErrAdminOnlyHostField` or a `ForwardAuthRefusedError`, therefore
  writes nothing.

#### 3.4.5 `RemoveCreated` change (`host_restore.go:155-188`)

Add `deleteHostPermissions(tx, written.Host.ID)` next to the existing `deleteHostMonitors` / `deleteHostIcon` calls,
before the host row is deleted, and update the doc comment ("deletes the host, its locations, monitors, icon and
permission rows"). For `Create` this is a no-op in practice (a fresh host has no rows unless an admin added some in the
window before a refused apply, and those rows must go with the host anyway). For `Duplicate` it removes the copied rows
on a refused apply (R8). The delete goes through the model, so the decision cache invalidates.

`ProxyHostSnapshot` and `sameStoredState` are **not** extended with permission rows: permission rows are edited through
the user API, and an admin edit of them between the duplicate and a refused apply must not stop the removal of a host
that is going away anyway.

#### 3.4.6 Handler (`backend/internal/api/handlers/proxy_host_duplicate.go`, new file)

```go
// duplicateProxyHostRequest is the optional body of POST /proxy-hosts/:uuid/duplicate.
type duplicateProxyHostRequest struct {
	Name *string `json:"name"`
}

// Duplicate copies a proxy host into a new, disabled host and returns the copy.
func (h *ProxyHostHandler) Duplicate(c *gin.Context)
```

New shared helper in `request_errors.go`, next to `bindJSON`:

```go
// bindOptionalJSON decodes an optional JSON body into obj. An absent or whitespace-only body leaves obj unchanged and
// returns true. Unknown keys and trailing data after the first value are refused. On failure it answers exactly as
// bindJSON does (413 over the body limit, otherwise 400 invalid_request) and returns false.
func bindOptionalJSON(c *gin.Context, obj any) bool
```

Implementation contract (S6): a plain `json.NewDecoder(c.Request.Body)` with `DisallowUnknownFields()`. Emptiness is
detected **only** by the first `Decode` returning `io.EOF` (`errors.Is`). `Content-Length` is never consulted: a chunked
request reports `-1`. After a successful first `Decode`, a second `Decode(&json.RawMessage{})` must return `io.EOF`,
otherwise the body has trailing data and is refused. Errors go through `respondIfBodyTooLarge` then
`respondInvalidRequest(c, err, obj)`, the same pair `bindWith` uses. `bindJSON` (`ShouldBindJSON`) is **not** used
because it turns an empty body into a 400.

Steps:

1. `var req duplicateProxyHostRequest; if !bindOptionalJSON(c, &req) { return }`.
2. `written, err := h.service.DuplicateAsSnapshot(c.Param("uuid"), isAdmin(c), services.DuplicateOptions{Name: req.Name})`.
   - `errors.Is(err, gorm.ErrRecordNotFound)` -> `404 {"error":"proxy host not found"}`
   - `ErrDuplicateNameUnavailable` -> `respondCoded(c, 409, codeDuplicateNameUnavailable, msgDuplicateNameUnavailable, nil)`
   - `ErrDuplicateSourceDomainInvalid` -> `respondCoded(c, 409, codeDuplicateSourceDomainInvalid, msgDuplicateSourceDomainInvalid, nil)`
   - `ErrDuplicateSourceChanged` -> `respondCoded(c, 409, codeDuplicateSourceChanged, msgDuplicateSourceChanged, nil)`
   - otherwise -> `respondHostWriteError(c, err)` (same mapping as Create; R6)
3. `applyOrRestore(ctx, h.caddyManager, func() error { return h.service.RemoveCreated(written) })`, and on failure
   `respondProxyApplyFailed`. The copy is disabled, so the apply adds no route. The apply still runs to keep the rule
   that every host write is followed by an apply, and its rollback matches `Create`.
4. Send the notification exactly as `Create` does: `"proxy_host"`, `"Proxy Host Created"`, using
   `proxyHostCreatedEventData(&written.Host)`. No new template variables.
5. **Do not** call `h.uptime.SyncAndCheckForHost`. The host is disabled, and an immediate check of a placeholder name
   is pointless. The periodic `SyncMonitors` still creates a monitor until #2235 is fixed. Section 6 covers that.
6. Reload with `h.service.GetByUUID(written.Host.UUID)` (preloads) and answer like **`Get`**:
   `jsonForRoleWithFlags(c, http.StatusCreated, *host, proxyHostRedactedFields, proxyHostFlagsWith(h.leftOutHosts(), isAdmin(c)))`.
   **Decision: no `generateForwardHostWarnings` / `NewProxyHostResponse`.** The forward host is the source's, unchanged,
   so the warning is not new; the editor opens next, and saving goes through `Update`, which already returns the
   warnings (`proxy_host_handler.go:898-902`). Using the `Get` shape also gives the client the preloaded associations
   and `leftOutHosts` flags that `Create`'s in-memory response lacks.

New constants next to the existing ones in `permission_helpers.go` (`const (` block at `:82`):
`codeDuplicateNameUnavailable = "duplicate_name_unavailable"`,
`codeDuplicateSourceDomainInvalid = "duplicate_source_domain_invalid"`,
`codeDuplicateSourceChanged = "duplicate_source_changed"`, and their `msg...` texts from Section 3.2.

Route registration in `RegisterRoutes`: `router.POST("/proxy-hosts/:uuid/duplicate", body, h.Duplicate)`.

#### 3.4.7 Credential class

Add `"POST /api/v1/proxy-hosts/:uuid/duplicate": CredentialSessionOnly, // judged: copies a host's full configuration,
including raw config and per-user gateway permissions` to `credentialRouteClasses`. Direct precedent:
`PUT /api/v1/proxy-hosts/bulk-update-acl` and `.../bulk-update-security-headers` are `CredentialSessionOnly`
(`credential_routes.go:115`, `:118`). The inventory test then passes.

### 3.5 Disabled by default: decision and rationale

The copy is stored with `enabled = false` because:

1. **The placeholder is not a name anyone chose.** Enabling it would publish the upstream at `copy.<domain>`, a public
   name the user never decided to expose. For a host behind an access list that is harmless. For a host without one,
   it is an unplanned new entry point to the same service.
2. **No accidental ACME traffic.** Caddy would at once try to get a certificate for `copy.<domain>`, which usually has
   no DNS record and is usually not covered by the source's custom certificate (Section 3.3). Failed validations count
   against Let's Encrypt's failed-validation limit, and they fill the logs. Disabled hosts are left out of TLS subjects
   (`config.go:565`, `manager.go:314`).
3. **Zero blast radius.** The generated Caddy config is the same before and after a duplicate (R16, tested by B-T15).
   Only an explicit edit plus the Status switch makes the copy live, and that path runs the full `checkHostWrite` again.
4. **It matches the mental model of a draft.** The editor opens straight away, and the notice says the copy is off.

Turning the copy off does **not** by itself prevent collisions (Section 2.2: disabled rows count). The placeholder
domain is what prevents them. The two together mean a copy can neither break the original nor go live by accident.

### 3.6 Security considerations

- **Authorization:** same `management` route group as `Create`. A non-admin gets exactly the refusals `Create` would
  give for the same values (admin-only DNS and advanced config), so a duplicate can never copy something the caller
  could not create.
- **API keys:** `session_only` (precedent: `bulk-update-acl`). A key-holder could otherwise use a duplicate to make a
  host that carries raw Caddy config, another host's access list and headers, and its permission rows, which
  `Create`/`Update` limit for keys. Being stricter wins (CLAUDE Governance). It can become `api_key_ok` later, with the
  same `RefuseAPIKeyCaller` checks.
- **Per-user gateway permissions (B2):** copied with the host (Section 3.4.1 D), so a user blocked from the source in
  `allow_all` mode stays blocked from the copy. Without this, the copy would be a bypass of an explicit block as soon as
  it is enabled. Copying is parity, not escalation (D gives the argument for `deny_all` and for non-admin callers).
  Writes go through the model so the gateway decision cache invalidates; the 5 s TTL bounds anything the hook misses.
  On a refused apply, `RemoveCreated` deletes the copied rows. Tests: B-T13 (both modes via `CanAccessHost`), B-T14
  (cache hook sees the table), B-T16 (rollback).
- **No silent drops:** reflection guards over `ProxyHost`, `Location` and `ProxyHostIcon` (B-T3a/b/c) plus the
  related-table inventory (B-T12) fail the build when a new field or a new table referencing `proxy_hosts` has no
  recorded decision.
- **Forward-target policy and the gateway:** re-checked through `checkHostWrite`. Nothing that a stored legacy row
  carries is exempt on the copy. For example, `checkAdvancedConfigSize` always checks a new row, so an over-limit
  legacy config cannot be copied. Legacy invalid domains give `duplicate_source_domain_invalid`.
- **Cookie domain:** front labels stay inside the source's cookie domain (`HostWithinCookieDomain` suffix match), so a
  copy is never moved outside the gateway's cookie scope.
- **Certificates:** no gap. A disabled copy has no TLS; certificate coverage is the user's choice when they set the real
  domain, exactly as for any edit (Section 3.3).
- **Error texts** name no stored domain values.
- **`advanced_config_backup`:** cleared on the copy (Section 3.4.1 A); documented in `docs/api.md`.
- **Redaction:** the response goes through `jsonForRoleWithFlags`, the same as `Get`.
- **GORM:** every query is parameterized. The source is read by `uuid = ?`; related rows by `proxy_host_id = ?`.
  `scripts/scan-gorm-security.sh --check` is required (DoD 1.5).

### 3.7 Component design: frontend

**API** (`frontend/src/api/proxyHosts.ts`):

```ts
/**
 * Copies a proxy host into a new, disabled host with a placeholder domain.
 * @param uuid - The host to copy
 * @param name - Optional name for the copy (the UI sends a localized "<name> (copy)")
 */
export const duplicateProxyHost = async (uuid: string, name?: string): Promise<ProxyHost>
// POST `/proxy-hosts/${uuid}/duplicate` with `name !== undefined ? { name } : {}`
```

**Hook** (`frontend/src/hooks/useProxyHosts.ts`): `duplicateMutation` (`mutationFn: ({ uuid, name }) => duplicateProxyHost(uuid, name)`,
`onSuccess: invalidateQueries(QUERY_KEY)`). Return `duplicateHost: (uuid: string, name?: string) => duplicateMutation.mutateAsync({ uuid, name })`
and `isDuplicating: duplicateMutation.isPending`.

**List page** (`frontend/src/pages/ProxyHosts.tsx`):

- In the `actions` column, put a ghost `Button` labelled `t('proxyHosts.duplicate.action')` between Edit and Delete.
  Its `aria-label` is `t('proxyHosts.duplicate.ariaLabel', { name: hostLabel(host) })`, it uses
  `e.stopPropagation()` like its siblings, and it is `disabled={isDuplicating}`. Widen the column's `minWidth` from
  `140px` to fit three buttons in both `flatColumns` and `groupedColumns` (`:637`, `:675`). Check the width at the
  narrowest supported breakpoint.
- `handleDuplicate(host)`:

  ```ts
  const name = host.name ? t('proxyHosts.duplicate.copyName', { name: host.name }) : undefined
  try {
    const copy = await duplicateHost(host.uuid, name)
    toast.success(t('proxyHosts.duplicate.created'))
    setDuplicatedFrom(hostLabel(host))
    setEditingHost(copy)
    setShowForm(true)
  } catch (err) {
    toast.error(errorMessage(err, t('proxyHosts.duplicate.failed')))   // server `error` text when present
  }
  ```

  Use the project's existing Axios error-text helper. Look for the one the page or form already uses for server
  errors, and do not add a second one (DRY). Clear `duplicatedFrom` wherever `setEditingHost(undefined)` runs:
  `handleAdd`, `handleEdit`, and the form's `onClose`.

**Editor** (`frontend/src/components/ProxyHostForm.tsx`): new optional prop `duplicatedFrom?: string`. When set, render
an info `Alert` at the top of the form with `t('proxyHosts.duplicate.notice', { name: duplicatedFrom })`, and, **only
when `host?.certificate_id` is not null/undefined**, a second line `t('proxyHosts.duplicate.certificateNotice')` (S2).
It is passive guidance about the copy's state, not a nudge (memory: passive UI). No other form behavior changes. Saving
goes through `updateHost` and keeps `enabled: false`.

**i18n** (all 28 locales under `frontend/src/locales/*/translation.json`, translated as in the #2231 Path-field commit):

| Key | English |
| --- | --- |
| `proxyHosts.duplicate.action` | `Duplicate` |
| `proxyHosts.duplicate.ariaLabel` | `Duplicate proxy host {{name}}` |
| `proxyHosts.duplicate.copyName` | `{{name}} (copy)` |
| `proxyHosts.duplicate.created` | `Copy created. It is turned off until you turn it on.` |
| `proxyHosts.duplicate.failed` | `Could not duplicate the proxy host.` |
| `proxyHosts.duplicate.notice` | `This is a copy of {{name}}. It is turned off, and its domain names start with "copy". Enter the domain names it should use, save, then turn it on from the list.` |
| `proxyHosts.duplicate.certificateNotice` | `This copy uses the same custom certificate. Check that the certificate covers the domain names you enter.` |

### 3.8 Data flow

```mermaid
sequenceDiagram
    participant U as User
    participant L as ProxyHosts.tsx
    participant A as api/proxyHosts.ts
    participant H as ProxyHostHandler.Duplicate
    participant S as ProxyHostService
    participant DB as SQLite
    participant C as Caddy Manager

    U->>L: Click "Duplicate" on a row
    L->>A: duplicateProxyHost(uuid, "Plex (copy)")
    A->>H: POST /api/v1/proxy-hosts/:uuid/duplicate
    H->>S: DuplicateAsSnapshot(uuid, admin, opts)
    S->>DB: read source (preflight names, outside lock)
    S->>DB: WithWriteLock: re-read source, validate source domains, pick copy label, checkHostWrite
    S->>DB: insert host, then locations, icon, user_permitted_hosts rows (same tx)
    S-->>H: written snapshot
    H->>C: applyOrRestore (no new route: copy is disabled; RemoveCreated on failure)
    H->>DB: GetByUUID(new uuid) with preloads
    H-->>A: 201 copy (enabled=false, domain copy.<orig>), Get shape
    A-->>L: ProxyHost
    L->>L: invalidate list, open ProxyHostForm(host=copy, duplicatedFrom)
    U->>L: Edit domain, Save (PUT /proxy-hosts/:newUuid)
    U->>L: Turn on with the Status switch (PUT enabled=true)
```

### 3.9 Edge cases

| Case | Behavior |
| --- | --- |
| Source has a path prefix | Copy keeps it. The placeholder domain makes the (domain, prefix) key unique. |
| Source has locations | Value-copied with new UUIDs and the new owner ID. `checkLocationPathConflict` runs against the placeholder domains (no shared domain unless an earlier copy holds them, and then the next attempt is used). |
| Duplicate a copy | `copy.copy.app.example.com`. Predictable, and still valid. |
| Duplicate the same source twice (sequentially or concurrently) | Second gets `copy-2.`; both succeed (write lock serializes). |
| A copy is deleted, then the source is duplicated again | The freed `copy.` label is reused. |
| A redirection host already owns `copy.app.example.com` | Cross-table conflict, so the next attempt is used. |
| Source domain entry invalid (legacy) or `copy.<entry>` over 253 chars | `409 duplicate_source_domain_invalid`. |
| `copy-n.<entry>` over 253 chars after earlier labels were taken | `409 duplicate_name_unavailable`. |
| IP-only host | `copy.invalid` (several IPs fold into one); IP-only copies share one global pool per path prefix. |
| Source has `forward_auth_enabled` and the gateway is not ready | Refused with the existing forward-auth code (R6). The setting is not dropped. |
| Source has per-user blocks (`allow_all`) or grants (`deny_all`) | Copied; `CanAccessHost` gives the same answer for the copy. |
| Non-admin, source has advanced config / DNS provider | `403` admin-only (R6). |
| Non-admin, source has only `advanced_config_backup` | Allowed (backup cleared on the copy). |
| Legacy advanced config over 256 KiB | `400 advanced_config_too_large` (R6). |
| Source deleted or its forward names edited during the request | `404` / `409 duplicate_source_changed`. |
| Source edited (domain, path) while copies exist | Allowed; copies claim only `copy[-n].` names (R15). |
| Source has a custom certificate | Copied; the editor shows the certificate notice. |
| User cancels the editor | The disabled copy stays in the list. The user can delete it like any host. This is intended: the server already created it. |
| User saves the copy with the original's domain and path | Refused by the existing update path (`domain already exists` / `already used by another proxy host`). |
| Caddy apply fails | Copy removed: `RemoveCreated` deletes its locations, monitors, icon and permission rows, then the host; the response is `respondProxyApplyFailed`. |
| Request body is chunked (no Content-Length) | Decoded normally; empty chunked body means no options. |
| Uptime feature on | No immediate check. The periodic sync creates a monitor (shown down) until #2235 lands. |

---

## 4. Implementation Plan

### Phase 1: Playwright tests (spec behavior first, `test.fixme`)

New file `tests/core/proxy-host-duplicate.spec.ts`. Header comment cites this PR's number once it exists. Do not cite
`docs/plans/current_spec.md` (`scripts/ci/check-no-current-spec-refs.sh`). Reuse `tests/fixtures/auth-fixtures`,
`tests/utils/api-helpers` (`caddyProxyOrigin`, `getAuthTokenFromPage`), `tests/utils/wait-helpers`
(`waitForDialog`, `waitForLoadingComplete`, `dismissNewDomainPromptIfPresent`). Set up hosts through the API and clean
them up in `afterEach`.

| ID | Test |
| --- | --- |
| E-1 | Duplicate from the list opens the editor on the copy: notice visible, name `<orig> (copy)`, domain `copy.<orig>`, same forward host/port and Path. The list shows the copy with Status off. |
| E-2 | The source row is unchanged (domain, enabled, path). |
| E-3 | Saving the copy with the source's exact domain and path shows the existing uniqueness error, and the dialog stays open. |
| E-4 | Before it is turned on, a request with `Host: copy.<orig>` does **not** reach the upstream (the generated config did not change). Change the domain, save, turn it on from the list: a request with the new Host header reaches the upstream. |
| E-5 | Duplicating the same source twice gives `copy-2.<orig>`. |
| E-6 | Copy of a host with a Path (`/deploy`) keeps the Path field value. |
| E-7 | Cancel the editor, and the disabled copy remains in the list. |
| E-8 | With a copy present, edit the source's domain and save: success (R15). |

Project: `--project=firefox` (the spec is under `tests/core/`).

### Phase 2: Backend

Files:

| File | Change |
| --- | --- |
| `backend/internal/services/domain_uniqueness.go` | Add `errCrossTableDomainTaken` sentinel (same text `"domain already in use by another host"`) returned by `checkCrossTableDomainConflict`; add `routeClaimFree`. |
| `backend/internal/services/create_sent.go` | Add `AllDefaultColumns`; extract the shared default-column predicate (PK / auto-increment / auto-timestamp excluded) used by it and `SentDefaultColumns`. |
| `backend/internal/api/routes/migrate.go` | Refactor: move the inline model list into `func schemaModels() []any`; `migrateModels` calls `conn.AutoMigrate(schemaModels()...)`. No behavior change. |
| `backend/internal/services/proxyhost_duplicate.go` (new) | Sentinels, `DuplicateOptions`, `duplicateLabel`, `validateDuplicateSource`, `placeholderDomains`, `duplicateName`, `cloneForDuplicate`, `cloneLocationsForDuplicate`, `cloneIconForDuplicate`, `copyHostPermissions`, `duplicatePreflightHook`, `DuplicateAsSnapshot`. Reuses the existing `forwardNamesOf` from `forward_preflight.go` — not redeclared. |
| `backend/internal/services/host_restore.go` | `deleteHostPermissions`; call it from `RemoveCreated`; doc comment. |
| `backend/internal/api/handlers/request_errors.go` | `bindOptionalJSON`. |
| `backend/internal/api/handlers/proxy_host_duplicate.go` (new) | `duplicateProxyHostRequest`, `Duplicate` handler and its error mapping. |
| `backend/internal/api/handlers/proxy_host_handler.go` | Register the route. |
| `backend/internal/api/handlers/permission_helpers.go` | Three code/message constants. |
| `backend/internal/api/middleware/credential_routes.go` | `session_only` entry. |

Unit tests (table-driven, `testify`, in-memory SQLite as existing service tests do, except where a real file DB is
stated):

| ID | File | Covers |
| --- | --- | --- |
| B-T1 | `services/proxyhost_duplicate_test.go` | `placeholderDomains`: hostname, apex, single label, wildcard, IPv4, IPv6, mixed IP+name, multi-entry, attempt 1 vs N; every output passes `domainname.Validate`; a 250-char valid entry gives `errPlaceholderTooLong`. `validateDuplicateSource`: valid list OK; >253-char entry, Unicode label, `a.example.com/x`, `[::1]` each give `ErrDuplicateSourceDomainInvalid`. `duplicateLabel`. `duplicateName` (nil, blank, trimmed override, empty source name). |
| B-T2 | same | `DuplicateAsSnapshot` happy path on a source with two locations, an icon (each icon source kind incl. `emoji`), and permission rows: **`dup.Host.ID != 0` and `!= src.ID`**; the stored row with that ID has the new UUID; new UUIDs on host and locations; **every copied location's `proxy_host_id == dup.Host.ID`**; the copied icon row has `proxy_host_id == dup.Host.ID`, a new UUID, and equal content columns; `enabled=false`; placeholder domain; prefix kept; `advanced_config_backup` cleared; `ProxyGroupID` kept. **Source untouched:** re-read the source row, its locations, icon and permission rows and compare them with `reflect.DeepEqual` to the pre-call reads (timestamps included). No row with `id = 0` exists in `proxy_hosts`, `locations` or `proxy_host_icons`. |
| B-T3a | `services/proxyhost_duplicate_guard_test.go` | **Behavioral** field guard for `ProxyHost`. A reflection helper fills every field of a source with a distinct non-zero value (strings, bools, ints, `*uint`, `*bool`, `[]byte`, `time.Time`, association pointers to zero structs, one-element `Locations`). The test declares `copied`, `reset` (with the expected value: zero, nil, `false`, "", or "new and different") and `cloned` (`Locations`, checked via B-T3b). It asserts (1) `copied ∪ reset ∪ cloned` equals the struct's field set, no overlap; (2) for **every** field in `copied`, `reflect.DeepEqual(src.F, dup.F)` by reflection, so a field listed as copied but reset by the code fails; (3) every field in `reset` has its expected value. No hand-written per-field asserts. |
| B-T3b | same | Same helper and checks for `cloneLocationsForDuplicate` over `models.Location` (`reset`: `ID`, `UUID`, `ProxyHostID`, `CreatedAt`, `UpdatedAt`). |
| B-T3c | same | Same helper and checks for `cloneIconForDuplicate` over `models.ProxyHostIcon` (`reset`: `ID`, `UUID`, `ProxyHostID` = given ID, `ProxyHost` = nil, `CreatedAt`, `UpdatedAt`). The shared helper is generic (`assertCloneDisposition[T any]`), written once (DRY). |
| B-T4 | `services/proxyhost_duplicate_test.go` | Zero-value preservation through the real insert: source with `http2_support=false`, `block_exploits=false`, `security_headers_enabled=false`, `forward_scheme="https"`, `application="none"`, `enable_standard_headers` = nil / false / true, and a location with a non-default `forward_scheme`. Read back with a raw `SELECT enabled, http2_support, enable_standard_headers ... WHERE id = ?` into `sql.NullBool`: `enabled` is `false` (the post-insert `Updates` restored it over the `default:true`), and a nil `EnableStandardHeaders` is stored as **SQL NULL** (`Valid == false`), not `true`. |
| B-T5 | same | Collision walk: an existing `copy.` host (same prefix) gives `copy-2`; a `copy.` host with a **different** prefix does not collide, so `copy.` is used; a redirection host on `copy.` gives `copy-2`; a location-path conflict on `copy.` gives `copy-2`; 50 taken gives `ErrDuplicateNameUnavailable` and nothing is written (row counts of all four related tables unchanged); a source whose `copy.` placeholder is too long gives `ErrDuplicateSourceDomainInvalid`; a source whose `copy.` is taken and whose `copy-2.` is too long gives `ErrDuplicateNameUnavailable`; a source row with a legacy invalid domain inserted with raw SQL gives `ErrDuplicateSourceDomainInvalid`. Freed label: delete the `copy.` host, duplicate again, `copy.` is reused. Two IP-only sources share the pool (`copy.invalid`, then `copy-2.invalid`). |
| B-T6 | same | Refusals pass through unchanged and write nothing: non-admin + advanced config gives `ErrAdminOnlyHostField`; non-admin + only backup is OK; forward-auth source with the gateway not ready gives `*ForwardAuthRefusedError`; over-size advanced config gives `ErrAdvancedConfigTooLarge`; unknown UUID gives `gorm.ErrRecordNotFound`. |
| B-T7 | same | `ErrDuplicateSourceChanged` when the forward names differ between the preflight read and the locked read, using `duplicatePreflightHook` (package-level `var`, set only in tests, restored with `t.Cleanup`). |
| B-T8 | `services/create_sent_test.go` | `AllDefaultColumns`: for `ProxyHost` the exact list of Section 3.4.2 and **`id` absent**; for `Location` exactly `[forward_scheme]` and **`id` absent**; for `ProxyHostIcon` empty. A test-local model with an untagged `uint` PK, a `default:` column and `autoCreateTime`/`autoUpdateTime` fields returns only the `default:` column. A `CreateKeepingSent` round trip with the `Location` list keeps `ID != 0` and a zero-valued defaulted column. `SentDefaultColumns` never returns a PK even when its JSON name is passed. |
| B-T9 | `services/domain_uniqueness_route_test.go` | `checkCrossTableDomainConflict` returns `errCrossTableDomainTaken` (`errors.Is`). Error text unchanged. `routeClaimFree` true / false per sentinel / error passthrough (closed DB). |
| B-T10 | `api/handlers/proxy_host_duplicate_handler_test.go` | `201` in the `Get` shape with preloaded associations and no `warnings` key (even for a Docker-bridge forward host); bodies: absent, empty with `Transfer-Encoding: chunked` (ContentLength `-1`), whitespace, `null`, `{}`, `{"name":"X"}`; `400` for bad JSON, non-string name, unknown key (`{"domain_names":"x"}`), trailing data (`{} {}`); `413` over the cap; `404`; `409` for all three codes; non-admin redaction (`has_advanced_config`); apply failure removes the copy (fake `hostConfigApplier` returning an error); notification sent once; uptime fake **not** called. |
| B-T11 | `api/routes/credential_routes_inventory_test.go` (existing) and `api/routes/api_key_auth_routes_test.go` | Inventory passes with the new entry; an API key on the route gets `403 session_required`. |
| B-T12 | `api/routes/proxy_host_related_tables_test.go` (new) | **Related-table inventory.** Parses every model in `schemaModels()` with GORM's schema parser and collects tables that reference `proxy_hosts`: (a) relationships whose `FieldSchema.Table == "proxy_hosts"` (belongs-to/has-one/has-many into hosts), (b) `has_many`/`has_one` relationships declared **on** `ProxyHost` (into their `FieldSchema.Table`), (c) `JoinTable.Table` of any many2many touching `proxy_hosts`, (d) any model with a `proxy_host_id` column. `ProxyHost`'s own belongs-to references (certificate, access list, ...) are outgoing and excluded. The collected set must equal the test's declared disposition map `{locations: copied, proxy_host_icons: copied, user_permitted_hosts: copied, uptime_monitors: not copied}`; the failure message tells the author to decide the new table's disposition in `services/proxyhost_duplicate.go` and add it to Section 3.4.1 E's successor docs. |
| B-T13 | `services/proxyhost_duplicate_test.go` | Permissions, both modes, through `models.User.CanAccessHost` with `Preload("PermittedHosts")`: an `allow_all` user blocked from the source is **blocked** from the copy; an `allow_all` user not blocked can reach both; a `deny_all` user granted the source is **granted** the copy; a `deny_all` user not granted is denied both; an admin passes both. Source rows unchanged. |
| B-T14 | same | Cache contract: register a test GORM callback after `gorm:create` and `gorm:delete` that records `Statement.Table`; `copyHostPermissions` and `deleteHostPermissions` each record `user_permitted_hosts`. Plus one handler-level test in `forward_auth_decision_cache_test.go`: a duplicate bumps the cache generation. A separate `copyHostPermissions` test on a source with **zero** permission rows must succeed and insert nothing (GORM's `Create` returns `gorm.ErrEmptySlice` for an empty slice, so the common case — a source with no permission rows — must be a no-op, not a `tx.Create` call). |
| B-T15 | `api/handlers/proxy_host_duplicate_handler_test.go` | **R16 / AC5:** load hosts with the manager's preload chain (`manager.go:205`), call `caddy.GenerateConfig` with fixed arguments, `json.Marshal`; run `DuplicateAsSnapshot`; repeat; the two JSON documents are byte-identical. |
| B-T16 | `services/host_restore_test.go` (extend) | `RemoveCreated` on a duplicate's `written` snapshot where the copy has locations, an icon, permission rows and a monitor: all of them and the host are gone; the source's icon and permission rows are intact. `RemoveCreated` after the copy was edited still returns `ErrRestoreSuperseded` and deletes nothing. |
| B-T17 | `services/proxyhost_duplicate_test.go` | **Concurrency (S3)**, on a real file DB from `database.Connect(filepath.Join(t.TempDir(), "dup.db"))` (busy_timeout, one connection): two goroutines duplicate the same source at once (started together with a `sync.WaitGroup` barrier); both return no error; their domains are `{copy.<src>, copy-2.<src>}` (distinct); the host count grew by 2. Run with `-race` in the gate. |
| B-T18 | same | **Source stays editable (R15):** after a duplicate, `Update` the source's domain and path prefix: success; update the source back to the original: success; the copy is unchanged. Deleting the source leaves the copy, its locations, icon and permission rows intact. |

### Phase 3: Frontend

| File | Change |
| --- | --- |
| `frontend/src/api/proxyHosts.ts` | `duplicateProxyHost` |
| `frontend/src/hooks/useProxyHosts.ts` | `duplicateHost`, `isDuplicating` |
| `frontend/src/pages/ProxyHosts.tsx` | Duplicate button, `handleDuplicate`, `duplicatedFrom` state, column widths |
| `frontend/src/components/ProxyHostForm.tsx` | `duplicatedFrom` prop, notice, certificate line |
| `frontend/src/locales/*/translation.json` (28) | 7 keys |

Unit tests (Vitest + Testing Library):

| ID | File | Covers |
| --- | --- | --- |
| F-T1 | `src/api/__tests__/proxyHosts.test.ts` (extend) | POST URL; body `{}` without name, `{name}` with name; returns data. |
| F-T2 | `src/hooks/__tests__/useProxyHosts.test.tsx` (extend) | `duplicateHost` calls the API and invalidates `['proxy-hosts']`; `isDuplicating` toggles. |
| F-T3 | `src/pages/__tests__/ProxyHosts-duplicate.test.tsx` (new) | Button per row with aria-label; click sends the localized copy name (or none for an unnamed host); on success the form opens with the returned host and the notice; on failure an error toast with the server text (incl. `duplicate_source_domain_invalid` text) and no form; the button is disabled while pending; the click does not open the row editor (stopPropagation). |
| F-T4 | `src/components/__tests__/ProxyHostForm-duplicate.test.tsx` (new) | Notice shown only with `duplicatedFrom`; certificate line shown only when `certificate_id` is set; submit sends `enabled: false` for a disabled host. |
| F-T5 | `src/__tests__/duplicateHostLocales.test.ts` (new, same pattern as `pathPrefixLocales.test.ts`) | All 7 keys are non-empty in every locale; `{{name}}` kept in `ariaLabel`, `copyName`, `notice`. |

### Phase 4: Integration and testing (orchestrator / QA, per DoD)

1. `npx playwright test tests/core/proxy-host-duplicate.spec.ts --project=firefox` (also re-run
   `tests/core/proxy-hosts.spec.ts` and `tests/core/proxy-host-path-prefix.spec.ts`, which cover the same list and form).
2. `./scripts/scan-gorm-security.sh --check` (GORM queries added).
3. `bash scripts/local-patch-report.sh`.
4. This is a `feat`, so run CodeQL Go/JS (`lefthook run pre-commit`) and Trivy locally.
5. `make lint-fast`, then `make lint-backend` last.
6. `scripts/go-test-coverage.sh` and `scripts/frontend-test-coverage.sh`: at least 85%, patch coverage included.
7. `cd frontend && npm run type-check && npm run build`; `cd backend && go build ./...`.

All commands run in the foreground, blocking (CLAUDE "Execution Discipline").

### Phase 5: Documentation

| File | Change |
| --- | --- |
| `docs/api.md` | New `POST /proxy-hosts/:uuid/duplicate` section after `DELETE /proxy-hosts/:uuid` (`~:1462`): optional body (`name` only, unknown keys refused), responses, the three `409` codes, session-only note, what is copied (incl. per-user gateway permissions and icon), what is not (uptime monitor, `advanced_config_backup` cleared), placeholder naming and the 50-label cap. |
| `ARCHITECTURE.md` | Add the endpoint to the proxy host endpoint list (`:376-379`); one line under ProxyService on duplication (placeholder domain, disabled by default, related rows copied in one transaction); credential-class table: new session-only route. |
| `docs/features.md` | One short sentence in the proxy host section: duplicate a host, and the copy starts turned off. |
| `docs/features/path-routing.md` | One line: a duplicate keeps the Path and changes only the domain. |
| `docs-site/zensical.toml` | No change (no new file). |

---

## 5. Acceptance Criteria

1. All R1-R16 hold, each proven by at least one test listed in Section 4.
2. E2E E-1 to E-8 pass under `--project=firefox`, with no `test.fixme` left.
3. Backend and frontend coverage are at least 85%, and the patch coverage report shows no uncovered new lines in the
   files listed in Phases 2-3.
4. Zero CRITICAL/HIGH from the GORM scan, CodeQL and Trivy. `make lint-backend`, `npm run type-check` and both builds
   are clean.
5. **The generated Caddy configuration is unchanged by a duplicate:** `caddy.GenerateConfig` over the DB state (loaded
   with the manager's preload chain) produces byte-identical JSON before and after `DuplicateAsSnapshot` (B-T15). E2E
   E-4 confirms the same end to end: a request with `Host: copy.<orig>` does not reach the upstream.
6. No row with `id = 0` is ever written; every copied location, icon and permission row points at the copy's ID (B-T2,
   B-T8).
7. Per-user gateway access to the copy equals access to the source for every user, in both permission modes (B-T13),
   and a refused apply leaves no copied permission rows (B-T16).
8. The three reflection guards and the related-table inventory pass, and each fails when a field or table is added
   without a recorded disposition (verified once by hand during review by adding a dummy field/model locally).
9. Docs updated per Phase 5. Nothing cites `docs/plans/current_spec.md`.

---

## 6. Priorities & Ordering

This is our own new feature work, not a user-submitted issue. Open findings reviewed for impact:

| Finding | Severity | Effect on this feature | Decision |
| --- | --- | --- | --- |
| Rev 1 design gap: per-user permission rows not copied (Supervisor B2) | High (would open blocked hosts) | Part of this feature's own design | **Fixed in this PR's design** (Section 3.4.1 D). Not a separate issue: the gap only exists in the unshipped Rev 1 design. |
| **#2235** (filed by Rev 1): disabled proxy hosts get enabled uptime monitors | Medium | Every copy is disabled, so the periodic sync gives it a monitor that shows as down. It does not notify, so it is cosmetic. | **Not blocking.** Medium, so per CLAUDE it is scheduled after this work. The handler already avoids the immediate check (3.4.6 step 5). Recommended as the **next** PR after this one (own `fix(uptime):` PR into `development`). If the user prefers, it may instead land first as its own PR, since it is small and independent. Not folded in, so the feature PR stays focused. |
| **#2236** (new, filed by Rev 2): deleting a proxy host leaves its `user_permitted_hosts` rows | Low | None on the copy (the copy reads only the live source's rows; IDs are `AUTOINCREMENT`, never reused). | Not blocking. Scheduled after #2235. |
| #2024 Proxy host update merges onto a copy read outside the write lock | Bug (pre-existing, tracked) | The design avoids the same pattern (re-read inside the lock, 3.4.4 step 3b). Post-duplicate edits use the existing update path and are as exposed as any edit. | Not blocking. No change here. |
| #2023 Editing a proxy host does not save changed, added or removed locations | Bug (pre-existing, tracked) | Users who copy a host and then try to edit its **locations** in the editor hit this existing bug. Server-side cloning of locations is unaffected. | Not blocking. Mention in the PR description as a known limitation. Stays scheduled on its own. |
| #1945 Proxy host form leaves an unhandled promise rejection when a save is refused | Bug (pre-existing, tracked) | Path E-3 (saving the copy with a colliding domain) goes through it. The user still sees the error. | Not blocking. E-3 asserts the visible error only. If the unhandled rejection fails the E2E console check, fix #1945 in this PR as its own `fix(frontend):` commit, per DoD item 9. |
| #1984 Hosts with two or more locations fail the config check (500) | Medium (pre-existing, tracked) | A disabled copy is not generated, so duplicating does not trigger it. Enabling such a copy hits it exactly as the original does. | Not blocking. |
| #2226 Wildcard route can shadow a specific host by save order | Medium (pre-existing, tracked) | The code fix `10e931f09` ("route exact host names ahead of wildcard hosts") is on `development`, but **#2226 is still OPEN** (re-verified 2026-12-09): the commit has no closing reference, and issues do not auto-close from `development` anyway. Do not cite it as resolved. See 3.3 for the wildcard interaction. | Not blocking. The orchestrator should close #2226 by hand with a link to `10e931f09` once it confirms the fix, or leave it for the promotion to `main`; this PR does not touch it. |

There are no critical or high **open** findings (the one high item is this feature's own design gap, fixed in the
design), so nothing has to ship before this feature. Order: this PR first, then #2235, then #2236. The other bugs keep
their existing schedule.

---

## 7. Commit Slicing Strategy

**Decision:** one feature, one PR. Branch `feat/duplicate-proxy-host` from `origin/development` and open a PR into
`development`. The commits are small, ordered and logical. Each one builds and passes its own gate, and the PR as a
whole must pass the full DoD before merge. No commit subject uses `(security)` (this is a feature, and the permission
copy is part of its own design, not a fix of shipped behavior). Every subject appears in the public changelog, so
subjects are written for users.

| # | Commit subject | Scope / files | Depends on | Validation gate |
| --- | --- | --- | --- | --- |
| 1 | `test(e2e): add duplicate proxy host specs` | `tests/core/proxy-host-duplicate.spec.ts`, all tests `test.fixme` | none | `npx playwright test tests/core/proxy-host-duplicate.spec.ts --project=firefox` reports them as skipped (not 0 found); lint/type-check of the spec |
| 2 | `refactor(services): name the cross-table domain conflict and list restorable default columns` | `domain_uniqueness.go` (`errCrossTableDomainTaken`, `routeClaimFree`), `create_sent.go` (`AllDefaultColumns`, shared predicate excluding PK/auto-increment/auto-timestamps), `routes/migrate.go` (`schemaModels()`); tests B-T8, B-T9. No behavior change: same error text, same migrated models. | 1 | `go test ./internal/services/... ./internal/api/routes/...`; `make lint-fast` |
| 3 | `feat: duplicate a proxy host through the API` | `proxyhost_duplicate.go`, `host_restore.go` (`deleteHostPermissions`, `RemoveCreated`), `request_errors.go` (`bindOptionalJSON`), `proxy_host_duplicate.go` handler, route registration, code constants, credential class; tests B-T1 to B-T7, B-T10 to B-T18 | 2 | `go test -race ./internal/services/... ./internal/api/...`; `go build ./...`; `./scripts/scan-gorm-security.sh --check`; `make lint-fast` |
| 4 | `feat(frontend): add a Duplicate action to the proxy host list` | API, hook, page, form notice + certificate line, 28 locale files; tests F-T1 to F-T5 | 3 | `npx vitest run` on the touched test files; `npm run type-check`; `npm run build` |
| 5 | `test(e2e): enable the duplicate proxy host tests` | Remove `test.fixme`; adjust selectors to the final UI | 4 | `npx playwright test tests/core/proxy-host-duplicate.spec.ts --project=firefox` green; also `proxy-hosts.spec.ts` and `proxy-host-path-prefix.spec.ts` green |
| 6 | `docs: explain duplicating a proxy host` | `docs/api.md`, `ARCHITECTURE.md`, `docs/features.md`, `docs/features/path-routing.md`; also the archive move of the previous spec and this spec | 5 | `bash docs-site/scripts/sync-docs.sh && cd docs-site && zensical build --strict` |

Full DoD (Phase 4) runs once on the finished branch by `qa-security`, after commit 6.

**Rollback and contingency (PR as a whole):**

- No schema change and no migration, so reverting the merge commit removes the feature cleanly. Copies already
  created are ordinary proxy host rows (with ordinary locations, icon and permission rows) and stay valid after a
  revert. The `RemoveCreated` permission cleanup and the `AllDefaultColumns` PK exclusion are safe to keep or revert.
- If the review rejects the placeholder approach late, only `placeholderDomains`/`validateDuplicateSource` and their
  tests change. The endpoint, UI, related-row copying and disabled default stay the same.
- If the gin router refuses the route (unexpected), fall back to `POST /proxy-hosts/:uuid/copy`. That is the same
  shape, and only the route string and credential key change.
- If `CreateKeepingSent` with `AllDefaultColumns` misbehaves for `*bool` (`enable_standard_headers` NULL), fall back to
  an explicit post-insert `tx.Model(&dup).Select(cols).Updates(map)` inside the same transaction, still with the PK
  excluded. B-T4 decides.
- If the B-T12 schema walk proves brittle for a GORM relationship kind, keep rule (d) (`proxy_host_id` column) and the
  many2many join rule, which together cover all four tables today, and document the narrowing in the test.

---

## 8. Complexity Estimates

| Component | Complexity | Notes |
| --- | --- | --- |
| Placeholder helper + source validation + collision walk | Low-Medium | Pure functions plus 3 existing checks |
| `AllDefaultColumns` + PK exclusion | Low | Pure schema walk; B-T8 pins it |
| `DuplicateAsSnapshot` (lock, re-read, clone, explicit related-row inserts) | Medium | Risk is in zero-value defaults (B-T4) and ID wiring (B-T2) |
| Permission copy + `RemoveCreated` cleanup | Low | Two small model-based helpers; B-T13/14/16 |
| Reflection guards (3 models) + related-table inventory | Medium | One generic guard helper; GORM schema walk |
| Handler + optional-body helper + route + credential class | Low | Mirrors `Create`/`Get` |
| Frontend action + editor notice | Low | Existing state and dialog reused |
| i18n (28 locales, 7 keys) | Low (volume) | Parity test enforces it |
| E2E spec | Medium | Traffic assertions reuse the path-prefix spec's Caddy origin helpers |

---

## Revision history

**Rev 2 (2026-12-09), Supervisor findings on Rev 1:**

| Item | Resolution (section) |
| --- | --- |
| B1 `AllDefaultColumns` included `id` | Verified in GORM source and by a local probe (row stored with `id = 0`). Helper now excludes PK, auto-increment, autoCreateTime and autoUpdateTime fields, shared with `SentDefaultColumns` (3.4.2). Tests: `id` absent for `ProxyHost` and `Location`, test-local model, `dup.ID != 0`, location/icon owner IDs, source untouched (B-T2, B-T8). `insertKeepingValues` explicitly not reused (2.3). |
| B2 `user_permitted_hosts` not copied | Verified `CanAccessHost` blocklist semantics and the cache hook. Rows copied in the same transaction (3.4.1 D); `RemoveCreated` deletes them (3.4.5); both modes tested (B-T13), cache hook tested (B-T14), rollback tested (B-T16); security section updated (3.6). |
| B3 explicit copy lists | Locations and icon are value-copied wholesale (3.4.1 B/C; Rev 1's icon list had already dropped `Emoji`). Three behavioral reflection guards comparing source vs copy by reflection (B-T3a/b/c). Related-table inventory over `schemaModels()` (B-T12, 3.4.1 E). |
| S1 wrong advice for invalid source domains | New `duplicate_source_domain_invalid` code and classification table (3.3, 3.2, R5a); tests in B-T1/B-T5/B-T10. |
| S2 wildcard certificate claim | Corrected (3.3 Certificates); editor certificate line (3.7). |
| S3 retry-cap semantics | Documented (3.3 Retry-cap semantics); concurrency test B-T17. |
| S4 missing tests | B-T18 (source editable), B-T4 (enabled restore, NULL), B-T16 (rollback with icon and permissions). |
| S5 AC5 untestable | Restated as a `caddy.GenerateConfig` comparison (AC5, B-T15, R16). |
| S6 handler details | `bindOptionalJSON` decoder contract (io.EOF only, no ContentLength); response decided as the `Get` shape without warnings (3.4.6). |

Confirmed by Supervisor without change and carried forward: `session_only` (precedent `bulk-update-acl`); clearing
`advanced_config_backup` (now documented in `docs/api.md`); branching, commit slicing and findings triage (#2235 filed
and scheduled after; #2023/#1945/#2024/#1984/#2226 pre-existing and tracked; #2226 re-verified still open).

**Rev 3 (2026-12-09), Supervisor re-review of Rev 2 — approved with two small corrections:**

| Item | Resolution (section) |
| --- | --- |
| C1 `forwardNamesOf` was redeclared in 3.4.3, colliding with the existing function at `forward_preflight.go:90` (which also covers `advancedDialHosts`) | Declaration dropped from 3.4.3 and from the Phase 2 file list; the spec now says explicitly to reuse the existing `forwardNamesOf`, and that 3b's comparison therefore also catches an advanced-config dial change made between the preflight read and the locked read (avoiding a fail-open in `refuseForwardTarget`). |
| C2 `copyHostPermissions` would call `tx.Create` on an empty slice for the common case of a source with no permission rows, and GORM's `Create` returns `gorm.ErrEmptySlice` for that, rolling back every such duplicate | `copyHostPermissions` is now specified as a no-op (no `tx.Create` call) when the source has zero permission rows; B-T14 gains a corresponding test case. |

Rev 2's B1-B3 and S1-S6 resolutions were independently re-verified against the code on this pass and confirmed to hold
(GORM schema field flags for `AllDefaultColumns`; `CanAccessHost` blocklist semantics and `forwardAuthWriteTables` hook
wiring for the permission copy; reflection-guard behavior for the three models; the related-table inventory against
today's `AutoMigrate` list; the `bindOptionalJSON` decoder contract; `#2226` still open; `#2236` filed consistently
with the Findings Triage rules). No further review cycle is required; the plan is approved for implementation.
