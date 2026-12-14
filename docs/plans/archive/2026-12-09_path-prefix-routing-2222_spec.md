# Path-Prefix Routing for Proxy Hosts: Implementation Plan

GitHub #2222 (user-submitted, labelled `critical`). Date: 2026-12-09. Status: **Rev 4**. Rev 2 addressed the
Supervisor's "approve with changes" review (items 1-8 plus the non-blocking suggestions). Rev 3 fixes stale references
after #2221 merged (commit `4f841daf9` on `development`, PR #2229). Rev 4 adds the same-host reordering rows (Section
3.4.3 rows 6 and 7). Every line reference and function name below was
re-checked against `feat/path-prefix-routing-2222`, which is branched from that commit. Changelogs are in Sections 9-11.
Previous spec (icon crop/pan, PR #2220, merged) archived at
`docs/plans/archive/2026-12-08_icon-crop-pan_spec.md`.

**Goal:** A proxy host can match a domain **and** an optional path prefix. Several proxy hosts can share one domain
with different prefixes, each going to its own upstream, while a host without a prefix (the domain's "main host")
serves everything else. Example from the issue: `site.example.com/deploy` goes to a webhook container,
`site.example.com/oauth` to an OAuth helper, and everything else on `site.example.com` to the main site.

**Approach (summary):** a new `path_prefix` column on `ProxyHost`, kept fully separate from `domain_names`. The
service normalizes and validates it, and route uniqueness becomes "(domain, path prefix)". The generator emits it as a
sibling `path` matcher next to `host` and puts every path-matched route ahead of the host-only routes:

- Recovery routes come first, unconditionally.
- Then the remaining path routes, longest first.
- Host-only routes follow, exact hosts before wildcards (this fixes #2226).

Each domain has exactly one TLS owner. The pre-flight validator accepts several path routes per host (this fixes
GitHub #1984). The generator drops colliding routes one at a time instead of failing the whole apply. The frontend adds an
optional "Path" field with passive notes about HTTPS ownership and missing protections.

---

## 1. Introduction

### 1.1 Objectives

1. `ProxyHost.PathPrefix` (`json:"path_prefix"`), empty by default. Empty means today's route shape for that host: a
   host-only match with no `path` key.
2. A non-empty prefix produces `"match": [{"host": [...], "path": ["/deploy", "/deploy/*"]}]`.
3. Path-matched routes precede host-only routes. The recovery route is always first, and a longer prefix beats a
   shorter one.
4. The server validates the prefix and returns plain `{"error": "..."}` responses, the same way domain errors are
   returned. The form mirrors the main rules for fast feedback.
5. Same domain with different prefixes is allowed. Same domain with the same prefix (case-insensitive) is refused. Every
   path that checks route uniqueness uses the same rule: create, update, delete-undo, and import overwrite.
6. TLS issuance, wildcard and IP-literal domains keep working. A prefix never changes a certificate subject, and each
   domain gets exactly one TLS policy from exactly one owner.
7. One bad row (a collision written by a direct DB edit) never blocks the whole apply.

### 1.2 Non-goals (explicit)

- **`RedirectionHost` gets no path prefix.** A redirection host redirects a whole domain. A path-scoped redirect is a
  different feature (should the rest of the path be appended, and so on), and the repro does not need it. The
  cross-table rule is unchanged: a redirection host owns its whole domain, so no proxy host may share it, with or
  without a prefix.
- **No prefix stripping.** The upstream receives the full original path (`/deploy/hook`), as Locations do today.
- **Locations are not reworked.** This PR adds only the shared matcher helper, one validation rule (a prefixed host
  cannot have Locations), collision checks between Locations and prefixes (service and generator), and the validator
  fix for #1984. #2023, #2174 and #2227 stay separate.
- **Importers do not learn to read paths.** The Caddyfile, NPM and JSON importers keep creating hosts with an empty
  prefix. They **do** change in one way: an overwrite only targets a host without a prefix (Section 3.3.6).
- **No per-path gateway permissions** (Section 3.6, #2228).

---

## 2. Research Findings

### 2.1 Current data flow (Context First map)

| Stage | Where | Notes |
| --- | --- | --- |
| Entry | `POST /api/v1/proxy-hosts` binds the body into `models.ProxyHost` (`proxy_host_handler.go`, around 560-620). `PUT /:uuid` loads the stored host with `GetByUUID` (which preloads `Locations`), then copies only the payload keys it knows (lines 680-830). | A new model field binds on create automatically. On update it must be added to the key copy. Because `GetByUUID` preloads Locations, `host.Locations` holds the stored set when `locations` is absent from the payload, so the R8 check also covers updates. |
| Transformation | `ProxyHostService.checkHostWrite` (`proxyhost_service.go:165`) runs the uniqueness checks **before** `validateProxyHost`. | A path must be normalized before uniqueness (Section 3.3.2). |
| Uniqueness | `services/domain_uniqueness.go` `domainsOverlap` reads every row (enabled or not). Callers: create and update (`checkHostWrite`), delete-undo (`ReinsertDeleted`, `host_restore.go:204`), redirection-host writes and restore (cross-table). | Every proxy-host same-table caller becomes route-aware. |
| Import overwrite | `findOverlappingHost` (`api/handlers/import_conflicts.go:36`). Overwrite callers: `import_handler.go:883`, `json_import_handler.go:298, 367`, `npm_import_handler.go:220`. Conflict detection: `import_conflicts.go:51`. | Returns the first host sharing any domain, which could be a prefixed host (Section 3.3.6). |
| Persistence | `models.ProxyHost`, migrated by `migrateModels` (`api/routes/migrate.go:34`). | Adding the field to the struct is enough. The `AutoMigrate` list already has `&models.ProxyHost{}` and needs **no** edit. |
| Config generation | `caddy.GenerateConfig` (`caddy/config.go:43`). Redirect routes first (`BuildRedirectRoutes`, `redirect_routes.go:58`, called at `config.go:472`), then proxy hosts newest-first (`config.go:496`). Per host: Location routes (`config.go:661-681`), an optional recovery route (`config.go:733-755`, emitted only when `isSelfUpstream(dial)`), then the main route (`config.go:761-767`). Ghost Host: `dedupeAndTrackDomains` (`redirect_routes.go:27-51`, called at `config.go:511` and `redirect_routes.go:68`), keyed by domain only. Since #2221 it also skips, with a Warn, any entry failing `domainname.Validate` (`redirect_routes.go:36-39`). It returns `isIPOnly`, used at `config.go:517` and `redirect_routes.go:72`. | No specificity ordering. A second host on a domain is dropped today. |
| Pre-flight | `caddy.Validate` (`validator.go:87-130`), called from `Manager.ApplyConfig` (`manager.go:588`). | Refuses a second path route on the same host. This is the root cause of #1984, and it would also refuse the issue's `/deploy` + `/oauth` scenario. |
| TLS | `classifyACMEDomains` (`config.go:166-196`) is called once per host, in input order. It applies lower-case + trim only, then the merged #2221 filter `domainname.Validate(d) == nil` (`config.go:178`). | Not deduplicated across hosts. No trailing-dot strip **before** validation, so a legacy `example.com.` entry is dropped today (Section 3.4.3 row 5). |
| Exit | `ProxyHostResponse` / `NewProxyHostResponse` (`proxy_host_handler.go:36-147`) list fields explicitly. | The new field must be added. |

### 2.2 The #2221 dependency (merged)

GitHub #2221 merged into `development` as `4f841daf9` (PR #2229). This branch starts from it. What exists now:

- **`backend/internal/domainname/domainname.go`** is a dependency-free package with `domainname.Validate(domain string)
  error`. It refuses a scheme, port, path, query, fragment, userinfo, whitespace and Unicode labels, and allows one
  leading `*.` and IP literals. The error is `invalid domain name %q: use a bare hostname or IP address without a
  scheme, port or path`. Tests are in `domainname_test.go`.
- **`backend/internal/services/domain_name_validation.go`:**
  - `validateDomainNames` (line 18) loops `domainname.Validate` over `CanonicalDomainNames(...)`, so it normalizes
    first, then validates.
  - `WarnInvalidStoredDomainNames` (line 40) runs at startup and logs one Warn per bad stored entry (text at line 81).
    It uses `normalizeDomain` (line 70). Rows are never rewritten.
- `ValidateHostname` is removed. `validateProxyHost` (`proxyhost_service.go:75`) calls `validateDomainNames` at
  line 88. `validateRedirectionHost` does the same.
- **The generator guard is merged:**
  - `dedupeAndTrackDomains` (`redirect_routes.go:36-39`) skips, with a Warn, any entry failing `domainname.Validate`
    before it can claim a domain.
  - `classifyACMEDomains` (`config.go:178`) keeps such entries out of every TLS policy.
  - Tests: `backend/internal/caddy/legacy_domain_names_test.go`.
  - So a stored `https://site.example.com/deploy` row no longer reaches Caddy as a TLS subject or host matcher. This
    plan's premise (the workaround is gone and harmless) holds.

What this plan takes from it, and must preserve:

- `site.example.com/deploy` in `domain_names` is refused. `path_prefix` is the only way to route by path. The two
  fields share no parsing and no storage.
- `NormalizePathPrefix` follows `domainname.Validate`'s shape: a pure function with fixed messages, surfaced through
  `respondHostWriteError` as a 400.
- **The generator rewrites in Sections 3.4.4 and 3.4.5 keep the merged guard.** Invalid entries are still skipped with
  the Warn, never claim a route key, and never reach a TLS policy. **Order:** normalize first
  (`domainname.NormalizeDomain`: trim, lower-case, strip one trailing dot), **then** validate (`domainname.Validate`).
  That matches the service path (`CanonicalDomainNames` then `Validate`). The current generator validates before
  stripping the trailing dot, which drops a legacy `example.com.` entry the service would accept. The behavior change
  is recorded as Section 3.4.3 row 5.

**Path-field hints added by this PR (Commit 5, backend):**

1. `domainname.Validate`: when the refused entry contains `/`, the error carries one more fixed sentence: `To send
   only part of a site to this host, put the domain here and the path (such as /deploy) in the Path field.`
   `domainname_test.go` asserts it. Because the hint is in `Validate` itself, `services.validateDomainNames` (API 400s)
   inherits it with no wrapper.
2. `warnInvalidDomainNamesIn` (`domain_name_validation.go:81`): the Warn text adds `Move the path into the host's Path
   field.` when the entry contains `/`.
3. The generator's skip-Warn (today `redirect_routes.go:37`, after Commit 4 inside `claimRoutes`) gets the same sentence
   when the entry contains `/`.

**Real migration scenario (not hypothetical):** the reporter's live instance had `domain_names =
https://smftestsite.hatfieldhosted.com/oath` and `.../deploy` rows. One was already removed from his database by hand
as an emergency unblock. Upgraded users with such rows need a documented path (Phase 5): edit the row, put the bare
domain in Domain Names and `/deploy` in Path, and save. If a host-only host for the domain already exists, no domain
conflict occurs, because the prefixes differ. No automatic rewrite: #2221 decided against silently changing user data,
and this plan keeps that decision.

### 2.3 Existing path machinery (why not reuse Locations)

| | Locations (rejected) | `path_prefix` on ProxyHost (chosen) |
| --- | --- | --- |
| Matches the issue's request ("a separate Path field") | No, a nested list editor | Yes |
| Per-path security settings | Inherits the parent's settings. A GitHub webhook behind the parent's sign-in gateway cannot work. | Own settings per route |
| Uptime monitor, launcher entry, icon, name | No | Yes |
| Current health | #1984, #2023, #2174, #2227; no UI | New code, fully validated |

### 2.4 Other consumers of `domain_names`

| Consumer | File | Impact |
| --- | --- | --- |
| Uptime URL and name | `services/uptime_service.go:229-240, 1166-1168, 1441-1442` via `PublicURL` / `DisplayName` | Both include the prefix (Section 3.2). |
| Launcher URL and name | `services/launcher.go:42-60` | Same. |
| Delete-undo | `services/host_restore.go:204` `ReinsertDeleted` | **Must change.** Today it calls domain-only `checkSameTableDomainConflict`, so undoing the delete of a prefixed host (or of a main host on a domain that still has prefixed hosts) would always fail as "superseded". It becomes route-aware (Section 3.3.5). |
| Restore of update/create snapshots | `host_restore.go` (row-level restore, `RemoveCreated`) | The column travels with the row; no uniqueness check is involved. Unaffected. |
| Import overwrite and conflict listing | `import_conflicts.go`, `import_handler.go:883`, `json_import_handler.go:298, 367`, `npm_import_handler.go:220` | **Must change** (Section 3.3.6). |
| Gateway authorization | `api/handlers/auth_forward_auth.go:183` | Domain-level, fails closed (Section 3.6, #2228). |
| Stats name lookup | `services/stats_service.go:155-170` | Main host's name wins (Section 3.4.8). |
| Certificate "in use" | `services/certificate_service.go:352` | Unaffected. |

### 2.5 Caddy semantics relied on

- Routes run in array order, and the first matching terminal route ends the request. Matchers in one set are AND-ed.
- The `path` matcher matches the **cleaned, unescaped, case-folded** request path, and a trailing `*` is a prefix
  wildcard. The upstream still receives the raw request URI. Matrix parameters (`;x=y`) are not stripped. Section 3.8
  explains why this means a path host is not a security boundary.
- `["/deploy", "/deploy/*"]` matches `/deploy`, `/deploy/` and `/deploy/a/b`, **not** `/deployment`. The issue's literal
  `"/deploy*"` would also match `/deployment`. This plan uses the segment-boundary form, like Locations do
  (`config.go:674`). This is open question 1.

---

## 3. Technical Specifications

### 3.1 EARS requirements

| ID | Type | Requirement |
| --- | --- | --- |
| R1 | Ubiquitous | Each proxy host shall have a `path_prefix` string, empty by default. |
| R2 | Event | When a proxy host is written with a non-empty `path_prefix`, the service shall normalize it (Section 3.3.1) and refuse an invalid value with a 400. |
| R3 | State | While `path_prefix` is empty, the host's own route shall have no `path` key. |
| R4 | State | While `path_prefix` is `P`, the host's route shall match its domains AND `path = [P, P + "/*"]`. |
| R5 | Ubiquitous | Server route order shall be: redirect routes; recovery routes; other path routes by descending key (ties: exact host before wildcard, then newest first); host-only routes (exact before wildcard, then newest first); catch-all. |
| R6 | Unwanted | If another proxy host shares a domain and has the same prefix key, then any create, update, delete-undo or import write shall be refused. |
| R7 | Unwanted | If a redirection host shares a domain, then the proxy host write shall be refused (unchanged). |
| R8 | Unwanted | If a host has a non-empty prefix and any Locations (sent or stored), then the write shall be refused. |
| R9 | Unwanted | If a prefix key equals a Location path key of another proxy host on a shared domain (either direction), then the write shall be refused. |
| R10 | Unwanted | If a prefix is equal to, or lies under, a reserved recovery path, then the write shall be refused. |
| R11 | Ubiquitous | Each normalized domain shall be in at most one TLS policy, decided by its TLS owner (Section 3.4.5). |
| R12 | Unwanted | If two generated routes would claim the same host and path key, then the generator shall keep the newer one, skip the other with a Warn, and complete the apply. |
| R13 | Ubiquitous | The pre-flight shall accept routes for one host with different path sets, and refuse identical matcher sets and path routes placed after the host's catch-all. |
| R14 | Ubiquitous | The form shall show an optional "Path" field. Every host label shall include the prefix. The form shall show passive text for HTTPS ownership and for protections the main host has that this host lacks. |

### 3.2 Data model and API contract

`backend/internal/models/proxy_host.go`, after `DomainNames`:

```go
// PathPrefix limits the host to requests whose path is PathPrefix or lies under it ("/deploy" matches "/deploy" and
// "/deploy/..."). Empty means every path. Stored as normalized by the service.
PathPrefix string `json:"path_prefix" gorm:"not null;default:''"`
```

- **Migration:** GORM adds `path_prefix TEXT NOT NULL DEFAULT ''`. Existing rows read `''`. No backfill, no
  `migrate.go` change, no index.
- `HasPathPrefix() bool`.
- `PublicURL(domain)` appends `PathPrefix`.
- `DisplayName(domain)` returns `Name`, or `domain + PathPrefix` when `Name` is empty, so uptime monitor and launcher
  names tell two hosts on one domain apart. Doc comments are updated.
- **Shared route-identity helpers go in `backend/internal/domainname`.** That package was created by #2221 so that
  `services` and `caddy` share one definition. Its package doc is extended to cover route identity.
  - `domainname.NormalizeDomain(d string) string` **moves** there from `services/domain_uniqueness.go:97`
    (`normalizeDomain`: trim, lower-case, strip one trailing dot). Callers to update:
    - `services/domain_uniqueness.go:107, 122` (`splitDomains`, `CanonicalDomainNames`);
    - `services/domain_name_validation.go:70` (`warnInvalidDomainNamesIn`);
    - `services/redirectionhost_service.go:62` (self-redirect guard).
  - `domainname.PathPrefixKey(p string) string` lower-cases a stored prefix. Caddy's path matcher is case-insensitive.
  - Result: one normalization for uniqueness, Ghost Host and route keys, and TLS classification.

API (existing endpoints, one new field, snake_case):

| Endpoint | Change |
| --- | --- |
| `POST /api/v1/proxy-hosts` | Optional `"path_prefix"`. Omitted or `""` means none. |
| `PUT /api/v1/proxy-hosts/:uuid` | Optional `"path_prefix"`. Present (even `""`) replaces the value; absent keeps it. Copied right after `domain_names` (`proxy_host_handler.go:697`). A non-string value returns `400 {"error": "path_prefix must be a string"}`. |
| All read and write responses | `ProxyHostResponse.PathPrefix string \`json:"path_prefix"\`` (never `omitempty`). |
| Permissions | Open to standard users like `domain_names`. Not admin-only, not API-key-protected, not redacted. |
| Create notification | **Decision:** add a `"Path"` key holding `util.SanitizeForLog(host.PathPrefix)` (empty string when none) to the `proxy_host` "created" payload at `proxy_host_handler.go:641`. Templates that do not use it ignore it, because the payload is a `map[string]any` rendered by name. `"Domains"` is unchanged, so existing templates keep working. Test: the payload carries the key. |

Generated route for the issue's example:

```json
{ "match": [ { "host": ["site.example.com"], "path": ["/deploy", "/deploy/*"] } ],
  "handle": [ "...same pipeline as any proxy host..." ], "terminal": true }
```

Errors (`400 {"error": msg}` via the existing `respondHostWriteError` fallthrough; fixed texts, never echo input):

| Sentinel (`services`) | Message |
| --- | --- |
| `ErrPathPrefixForm` | `path must start with / and contain only letters, digits and - . _ ~ ! $ & ' ( ) + , ; = : @ /` |
| `ErrPathPrefixSegments` | `path cannot contain empty, "." or ".." segments` |
| `ErrPathPrefixTooLong` | `path must be 256 characters or fewer` |
| `ErrPathPrefixReserved` | `path contains reserved text` |
| `ErrPathPrefixRecovery` | `this path is reserved for Charon's emergency reset` |
| `errPathPrefixWithLocations` | `a proxy host with a path cannot also have custom locations` |
| `errRouteExists` | `this domain and path are already used by another proxy host` |
| `errLocationPathTaken` | `this path is already used by a custom location on the same domain` |
| `errDomainExists` (unchanged) | `domain already exists` (still used when both prefixes are empty) |

### 3.3 Backend service design

#### 3.3.1 `backend/internal/services/path_prefix.go` (new)

```go
const MaxPathPrefixLen = 256

// NormalizePathPrefix trims a path prefix and returns its stored form. "" and "/" return "" (every path).
func NormalizePathPrefix(raw string) (string, error)
```

Comparisons use `domainname.PathPrefixKey` (Section 3.2), so the service and the generator share one key.
`NormalizePathPrefix` stays in `services` because it depends on `selfhop` and `caddy.ResetRecoveryPaths()`. The rules,
in order:

1. Apply `TrimSpace`. An empty result returns `""`.
2. More than 256 bytes returns `ErrPathPrefixTooLong`.
3. A first byte other than `/` returns `ErrPathPrefixForm`. This refuses `https://...`, `site.example.com/deploy` and
   `deploy`.
4. Any byte outside `A-Z a-z 0-9 - . _ ~ ! $ & ' ( ) + , ; = : @ /` returns `ErrPathPrefixForm`. This refuses `?`, `#`,
   `*`, `%` (percent-encoding is out of scope in v1), `{`, `}`, `\`, whitespace, control characters and non-ASCII.
5. Strip trailing `/`. An empty result returns `""`.
6. An empty, `.` or `..` segment returns `ErrPathPrefixSegments`.
7. `selfhop.ContainsReservedText` returns `ErrPathPrefixReserved`.
8. **R10:** for each recovery path `r` (exported from `caddy` as `caddy.ResetRecoveryPaths()`, a copy of
   `resetRecoveryPaths`), if `PathPrefixKey(p) == key(r)` or `key(p)` starts with `key(r) + "/"`, return
   `ErrPathPrefixRecovery`. Prefixes *above* a recovery path (`/api`, `/emergency`) stay allowed, because the recovery
   route always sorts first (Section 3.4.2).

The stored value keeps the user's letter case.

#### 3.3.2 `checkHostWrite` (`proxyhost_service.go`, about line 165 after #2221)

```text
1. host.PathPrefix, err = NormalizePathPrefix(host.PathPrefix)
2. if host.PathPrefix != "" && len(host.Locations) > 0 -> errPathPrefixWithLocations        // R8, create + update (stored set preloaded)
3. checkSameTableRouteConflict(tx, host.DomainNames, host.PathPrefix, excludeID)            // R6
4. checkCrossTableDomainConflict(tx, host.DomainNames, &models.RedirectionHost{})             // R7, unchanged
5. checkLocationPathConflict(tx, host.DomainNames, host.PathPrefix, host.Locations, excludeID) // R9
6. s.validateProxyHost(host) ... unchanged
```

Trusted internal entry points (`Create`, `Update`, and `UpdateImported` used by importers) all pass through here.

#### 3.3.3 Uniqueness (`domain_uniqueness.go`): two functions, one row loader

There is no boolean-flag function:

```go
// hostRouteRow is one stored row's claim: its domains and its path prefix ("" for tables without the column).
type hostRouteRow struct { ID uint; DomainNames string; PathPrefix string }

// loadHostRoutes reads the claims of every row of table except excludeID (when > 0). A table without a path_prefix
// column (RedirectionHost) is read with every PathPrefix "".
func loadHostRoutes(db *gorm.DB, table any, excludeID uint) ([]hostRouteRow, error)

// domainsOverlap (existing name, now built on loadHostRoutes): any shared domain, whatever the prefixes.
func domainsOverlap(db *gorm.DB, domainNames string, table any, excludeID uint) (bool, error)

// routesOverlap: a shared domain AND the same PathPrefixKey.
func routesOverlap(db *gorm.DB, domainNames, pathPrefix string, table any, excludeID uint) (bool, error)

// checkSameTableRouteConflict wraps routesOverlap for the ProxyHost table: errDomainExists for an empty prefix
// (today's message), errRouteExists otherwise.
func checkSameTableRouteConflict(db *gorm.DB, domainNames, pathPrefix string, excludeID uint) error

// checkLocationPathConflict implements R9 in both directions (Section 3.1).
func checkLocationPathConflict(db *gorm.DB, domainNames, pathPrefix string, locations []models.Location, excludeID uint) error
```

- The cross-table checks keep calling `domainsOverlap` (redirects own the whole domain, in both directions).
- `checkSameTableDomainConflict` stays only for `RedirectionHostService`.
- All rows count, enabled or not (unchanged behavior, open question 2).
- Overlapping but different prefixes are allowed. Wildcard-vs-specific overlap stays a non-goal, as before.

#### 3.3.4 Handler (`proxy_host_handler.go`)

- Add the response field, the update key copy and the notification `"Path"` key (Section 3.2).
- No other handler logic changes. The standard-user path is covered by a test (Section 4).

#### 3.3.5 Delete-undo (`host_restore.go:204`, `ReinsertDeleted`)

Replace

```go
checkSameTableDomainConflict(tx, snap.Host.DomainNames, &models.ProxyHost{}, 0)
```

with

```go
checkSameTableRouteConflict(tx, snap.Host.DomainNames, snap.Host.PathPrefix, 0)
checkLocationPathConflict(tx, snap.Host.DomainNames, snap.Host.PathPrefix, snap.Locations, 0)
```

Both are wrapped in `ErrRestoreSuperseded` exactly as today. The cross-table check is unchanged. Section 2.4's earlier
"restore unaffected" claim is corrected: only row-level update and create restores are unaffected.

#### 3.3.6 Import overwrite (`import_conflicts.go`)

- `findOverlappingHost` gains the rule "only hosts with `PathPrefix == ""`". The doc comment says so. Imported hosts
  never carry a prefix, so an overwrite must target the domain's main host, never a prefixed one. Overwriting a prefixed
  host would reset its prefix to `""` and collide with the real main host.
- `detectImportConflicts` uses the same function, so the review screen compares against the main host. A domain served
  only by prefixed hosts is **not** listed as a conflict. The import then creates a host-only main host alongside them,
  which is valid.
- The four overwrite callers need no change, because they call the function.

### 3.4 Caddy config generation (`caddy/config.go`, `redirect_routes.go`)

#### 3.4.1 Shared matcher helper

```go
// pathPrefixMatch returns [prefix, prefix + "/*"]: the prefix and everything below it, at a segment boundary.
func pathPrefixMatch(prefix string) []string
```

Locations switch to it. The output is byte-identical.

#### 3.4.2 Route order

The proxy-host loop fills two buckets of `keyedRoute{route, key, kind, wildcard, seq}` (`seq` is the newest-first
position):

| Bucket | Contents | Sort |
| --- | --- | --- |
| `pathRoutes` | Recovery routes (`kind = recovery`), Location routes, main routes of prefixed hosts | Commit 4: 1. `kind == recovery` first, **always**. 2. `key` (longest `Path` entry with trailing `/*` removed) descending. 3. `seq`. Commit 4b inserts "exact host before wildcard" between 2 and 3. |
| `hostRoutes` | Main routes of host-only hosts | Commit 4: `seq` (newest first, exactly as today). Commit 4b: exact host before wildcard (a route is "wildcard" when every host in its matcher starts with `*.`), then `seq`. |

Final order: `redirectRoutes`, `pathRoutes`, `hostRoutes`, then the catch-all.

Recovery routes go first unconditionally because a prefixed host such as `/emergency` sits above a recovery path.
Without this rule, the same key length or a newer host could send the reset request (and its token) to the wrong
upstream. R10 also refuses prefixes equal to or under a recovery path. Test: a prefixed host whose key ties the
recovery path's key length on the same domain still sorts after the recovery route. The cost of this rule is row 4 in
Section 3.4.3.

**Exact-before-wildcard (#2226, folded in as Commit 4b):** the bucket split changes how a wildcard host's routes sit
relative to another host's routes (Section 3.4.3). That makes #2226 hard to separate from this design, so this PR fixes
it in its own commit. Commit 4 alone keeps newest-first ties in both buckets, so each commit's equivalence gate
asserts only its own rows. Without 4b, a newer `*.example.com` main route still shadows the specific
`app.example.com` main route.

#### 3.4.3 Behavior change for existing installs (documented, with a migration-safety argument)

Old order: per host, newest first: `[N loc, N recovery, N main, N-1 loc, N-1 main, ...]`. New order: `[all recovery,
all loc and prefix routes sorted, all main routes sorted]`. Within one host, today's emission order is `[Locations in
stored order, recovery route, main route]`. A request's destination changes in exactly two kinds of case:

- **Across hosts:** a route of one host can match a request meant for another host. Domains are unique across
  host-only hosts (service rule), so this needs wildcard overlap. That gives rows 1-4.
- **Within one host, no wildcard needed:** the new sort puts recovery first, then the remaining path routes longest key
  first. So a host's own routes change order when two of its path routes can both match one request. Today that
  happens only through nested Locations (row 6) or a Location at or above a recovery path on a self-upstream host
  (row 7). Path routes of one host with equal keys keep their stored order: `seq` includes the Location index, and the
  sort is stable.

Row 5 is a normalization change, not an ordering change.

| # | Situation (existing install) | Old result | New result | Changed by |
| --- | --- | --- | --- | --- |
| 1 | Newer `*.example.com` (host-only), older `app.example.com` with Location `/api` | `app.example.com/api` reaches the wildcard upstream (#2226) | reaches `app`'s Location upstream | Commit 4 |
| 2 | Newer `*.example.com`, older `app.example.com` | `app.example.com/` reaches the wildcard (#2226) | reaches `app` | Commit 4b |
| 2b | Newer `*.example.com` with Location `/x`, older `app.example.com` with Location `/x` | `app.example.com/x` reaches the wildcard's Location | reaches `app`'s Location | Commit 4b |
| 3 | Older `*.example.com` with Location `/x`, newer `app.example.com` | `app.example.com/x` reaches `app` | reaches the **wildcard's Location** `/x` | Commit 4 |
| 4 | Older `*.example.com` whose upstream is Charon itself (so it has a recovery route), newer non-Charon `app.example.com` | `app.example.com/emergency/security-reset` (and `/api/v1/emergency/security-reset`) reaches `app`'s upstream | reaches Charon's reset endpoint through the wildcard's recovery route | Commit 4 |
| 5 | Legacy stored entry with a trailing dot (`example.com.`) | skipped by the generator (validated before the dot is stripped) and not served | normalized to `example.com`, validated, served and classified like the service would store it | Commit 4 |
| 6 | One host with Locations stored as `/a` then `/a/b` (nested), no wildcard | `/a/b/x` reaches `/a`'s upstream (`/a/*` is emitted first, in stored order) | reaches `/a/b`'s upstream (longest key first) | Commit 4 |
| 7 | One host whose own upstream is Charon (so it has a recovery route) and an unvalidated Location (#2227) at or above a recovery path, such as `/api`, `/emergency` or `/emergency/security-reset` | `/api/v1/emergency/security-reset` (or `/emergency/security-reset`) reaches that Location's upstream | reaches Charon's reset endpoint through the host's recovery route | Commit 4 |
| - | No wildcard overlap, no nested Locations, no Location at or above a recovery path on a self-upstream host, no trailing-dot entries | unchanged | unchanged | - |

Notes:

- Row 3 is the least intuitive case. A path route on a wildcard beats a specific host's catch-all. It follows the single
  rule "a path route is more specific than a host-only route".
- Row 4 is not a security hole. The reset endpoint does its own token and management-network checks, and the request
  only reaches it when the wildcard host already forwards to Charon. It is still a routing change, so it is documented.
- Row 6 is arguably a fix (the most specific Location now wins), but it changes where requests go, so it is listed.
- Row 7 is not a security hole either, and it is an intentional, documented routing change. The reset endpoint does
  its own token and management-network checks, and the host already forwards to Charon. It extends the existing intent
  (`ARCHITECTURE.md:786`: "the recovery route (when present) is evaluated before the main route") to the host's
  Locations too. A Location such as `/api` can no longer capture the reset paths.
- The user docs state the ordering rule. The release-note line in the PR body lists rows 1-7.
- Existing Caddy tests that assert absolute route positions **may be updated** to the new order. The test comment
  cites `GitHub #2222` (or `#2226` for rows 2 and 2b), never the spec file.
- Tests that assert where a request ends up must keep their expectations, except for these rows. Each commit's
  equivalence gate asserts only the rows in its own "Changed by" column.

#### 3.4.4 Prefixed host route, recovery, and route-key collisions (R12)

- Main route: `Match{Host: matchHosts}`, plus `Path: pathPrefixMatch(host.PathPrefix)` when prefixed. Same handler
  pipeline for both.
- Recovery route: only for host-only hosts.
- Locations of a prefixed host (only possible through a DB edit) are skipped with a Warn.
- **Unified route-key tracking.** `dedupeAndTrackDomains` (`redirect_routes.go:27`) is replaced by

  ```go
  // claimRoutes returns the entries of domainNames this route may serve and registers their route keys in claimed.
  // isIPOnly keeps dedupeAndTrackDomains' meaning: true when no claimed entry is a DNS name (callers check
  // len(claimedDomains) == 0 first, as today at config.go:513 and redirect_routes.go:69).
  func claimRoutes(domainNames, pathKey string, claimed map[string]bool, resourceType, resourceID string) (claimedDomains []string, isIPOnly bool)
  ```

  For each comma-separated entry, in this order:
  1. `d := domainname.NormalizeDomain(raw)`; skip it if empty.
  2. If `domainname.Validate(d)` fails, Warn (the merged #2221 skip message) and skip it. **It never claims a route
     key.** This preserves the guard from `redirect_routes.go:36-39`.
  3. If `routeKey(d, pathKey)` is already in `claimed`, Warn ("Ghost Host") and skip it.
  4. Otherwise register the key and keep `d`.

  The `isIPOnly` callers (`config.go:517`, `redirect_routes.go:72`) are unchanged. `routeKey(d, "")` is just `d`, so
  redirect and host-only claims keep today's map contents. It is used for:
  - redirect hosts (`pathKey ""`);
  - host-only main routes (`""`);
  - prefixed main routes (`domainname.PathPrefixKey(prefix)`);
  - **each Location route** (`domainname.PathPrefixKey(loc.Path)`, no trailing-slash trim — `/api/` and `/api` are
    distinct keys, since they already emit distinct matcher arrays and HEAD routes them to separate Locations),
    registered for the domains its host claimed (passed as `strings.Join(claimedDomains, ",")`, since `claimRoutes`
    takes a `domainNames string`).

  Iteration across resources/hosts is newest-first, so the **newest host's claim wins over an older host's, and the
  older one is skipped with a Warn**. That is the existing Ghost Host convention (`config.go:476-494`), applied to
  path keys. Within one host, a host's own Locations are processed in stored order, so a same-host collision (two
  Locations whose keys coincide, e.g. matching case-folded paths) resolves **first-stored-wins** — this is not a
  contradiction of "newest wins," which only governs cross-host/cross-resource claims; it is simply the order a
  single host's Locations are walked in. A Location whose domains are all claimed is not emitted. A prefixed host
  whose domains are all claimed is not emitted, and it shows in `leftOut` as today. Result: the generator never emits
  two routes with identical matcher sets, so the R13 duplicate check cannot refuse a whole apply because of one bad
  row.
  - **Empty-path Location:** an empty `loc.Path` claims a route key too (the implementation uses a distinct sentinel
    since `""` could collide with `routeKey(d, "")`'s host-only form) and keeps its historical behavior as a bare
    catch-all for its host (matcher `["", "/*"]`), sorting last among that host's path routes but still ahead of the
    main route — unchanged from HEAD. Any Location stored after an empty-path Location on the same host is already
    unreachable on HEAD (the catch-all is terminal), so it is dropped; this changes no live route.
- After `BuildRedirectRoutes`, `redirectDomains := maps.Clone(claimed)`. Any prefixed host or Location route on a
  domain in `redirectDomains` is skipped with a Warn (path routes would otherwise sort in front of the redirect's
  catch-all).
- Processing order inside the loop is unchanged (newest first). The buckets only change emission order.

#### 3.4.5 TLS ownership and classification (R11)

`classifyACMEDomains` changes:

1. **Normalize, then validate, then key.** Each entry is `d := domainname.NormalizeDomain(raw)` (trim, lower-case,
   strip trailing dot). It is dropped if empty or if `domainname.Validate(d)` fails. **This keeps the merged #2221
   filter** from `config.go:178`, now applied after normalization, as the service path does. `classified
   map[string]bool` is keyed by `d`, and subjects are emitted in that form, so `Example.com.` and `example.com` cannot
   land in two policies (row 5 of Section 3.4.3).
2. **Order** (explicit and deterministic, not input order):
   1. Redirection hosts, newest first.
   2. Host-only proxy hosts, newest first.
   3. Prefixed proxy hosts, newest first.

   Redirects go first because the Ghost Host check already gives a redirect the routing for its domain (its routes are
   built first). So the resource that serves the domain also owns its certificate. This **resolves** the existing quirk
   where, for a legacy or DB-edited proxy host + redirect pair on one domain, the proxy host decided TLS while the
   redirect's route won. The service forbids such pairs, so only legacy rows are affected. Prefixed hosts go last, so
   the main host (or the redirect) owns the domain whenever one exists.
3. **Wildcard decision first:** `hasWildcard` and the DNS-provider check run on the host's **full** list of valid
   normalized entries (step 1) **before** already-classified domains are dropped. The host's remaining domains then go into the bucket that
   decision picked. A host's leftover domains can no longer move from DNS-01 to HTTP-01 just because a sibling domain
   was owned elsewhere.
4. `ipSubjects` is passed through `dedupeDomains`.

**TLS owner rule for certificates and DNS settings.** For each domain, the TLS owner is the first resource that
classifies it. A prefixed host's `certificate_id`, `dns_provider_id` and `use_dns_challenge` are **ignored** for every
domain it does not own:

- Its custom certificate goes into `customCerts` only when it owns at least one of its domains. So two different custom
  certificates never load for one name because of a prefixed host.
- No server-side refusal: the settings stay valid and take effect if the main host is later deleted (the prefixed host
  then becomes owner).
- The form shows this passively (Section 3.5.3).
- Test: a main host and a prefixed host on one domain with different custom certificates load only the main host's
  certificate.

#### 3.4.6 Wildcards and IP literals

A prefix on `*.example.com` or on an IP literal is allowed. Ordering follows Section 3.4.2.

#### 3.4.7 Validator (`validator.go`), fixes #1984

`matcherKey(host, paths)` is the host plus its sorted, case-folded path list (`""` when none).

- Identical key on one host: `duplicate route for host %s`.
- Different path sets on one host: allowed. This covers two Locations, `/deploy` + `/oauth` + main, recovery + main,
  and a Location next to a recovery route on the same host.
- A path route for host H after H's catch-all: `path route for host %s follows its catch-all route`.

Thanks to R12 the generator never triggers either error. They guard against generator regressions, and they fail
before any `/load` call, so nothing stalls.

#### 3.4.8 Small consumers

`StatsService` selects `path_prefix`. A host-only host's name wins for its domains.

### 3.5 Frontend design

#### 3.5.1 API type

`path_prefix?: string` on `ProxyHost` in `frontend/src/api/proxyHosts.ts` (optional, so existing fixtures need no
change).

#### 3.5.2 `frontend/src/utils/pathPrefix.ts` (new)

- `pathPrefixError(value): PathPrefixErrorKey | null` mirrors server rules 3-8. The recovery paths are a constant
  that a test keeps in sync with the server list.
- `hostRouteLabel(domain, pathPrefix?)`.
- `findMainHost(hosts, domainNames, excludeUuid?)` returns the host-only host sharing a domain (the newest by
  `updated_at` when several match through legacy data), or null.

#### 3.5.3 Form (`ProxyHostForm.tsx`)

- `buildInitialFormData`: `path_prefix: host?.path_prefix || ''`.
- The field goes right after Domain Names (line 996): label "Path (optional)", `id="path-prefix"`, placeholder
  `/deploy`, help text, inline error (`role="alert"`) on blur and submit. An invalid value blocks submit and focuses
  the field.
- **Passive notes** (plain muted text, no banners, badges, toasts or buttons, per the passive-UI convention), shown
  only when a prefix is set and `findMainHost` finds a main host (the form already has the host list via
  `useProxyHosts`):
  - HTTPS ownership: "HTTPS for this domain is taken from the main host, {name}." It replaces the earlier generic note.
    The certificate and DNS fields stay editable. Their values take effect only if this host owns the domain.
  - Missing protections: "The main host uses {list}. This path does not, so requests to it skip those checks." Shown
    only when the main host has one of the following that this form state lacks:
    - sign-in gateway (`forward_auth_enabled`);
    - access list (`access_list_id`);
    - exploit blocking (`block_exploits`);
    - WAF not disabled (`!waf_disabled`);
    - a security header profile.

    CrowdSec and rate limiting are global and apply to every host, so they are not listed.
- **Prefill on create (decision: yes):** on a **new** host, the first time a prefix is entered and a main host is
  found, copy those five protection fields from the main host into the form once, unless the user already changed them
  (tracked by a `touchedProtection` set). Nothing is prompted. The passive note then lists nothing, or explains any the
  user later turns off. This keeps the "secure with zero effort" default. The GitHub-webhook case means turning the
  gateway off for that host, which the docs show. Edits of existing hosts never prefill.
- Not admin-only. `withoutAdminOnlyFields` is unchanged.

#### 3.5.4 Labels

`hostRouteLabel` is used in:

- `ProxyHosts.tsx:529-545`: the domain column and its link;
- the seven `host.name || host.domain_names` uses (`ProxyHosts.tsx:240, 430, 623, 638, 650, 941, 1423`), folded into
  one local `hostLabel(host)` (DRY);
- `UsersPage.tsx:91-99`;
- `CertificateDetailDialog.tsx:122`.

`compareHosts.ts` tie-breaks on `path_prefix` (main host first).

#### 3.5.5 i18n

New keys under `proxyHosts.pathPrefix`:

- `label`, `placeholder`, `help`;
- `tlsOwner` (with `{{name}}`), `missingProtections` (with `{{list}}`);
- `protection.gateway`, `protection.accessList`, `protection.blockExploits`, `protection.waf`,
  `protection.securityHeaders`;
- `errorStart`, `errorChars`, `errorSegments`, `errorLength`, `errorRecovery`.

They go into all 28 locales, with a parity test modelled on `src/__tests__/connectionTestLocales.test.ts`.

### 3.6 Known limitation: gateway permissions are per domain

`authorizeHost` requires permission on every gateway-enabled host matching the domain. This fails closed. A request
only reaches the verify endpoint when its own route has the gateway on. Documented; #2228 tracks per-path permissions.

### 3.7 Edge cases

| Case | Behavior |
| --- | --- |
| Existing rows after upgrade | `path_prefix = ''`. Routing is unchanged, except Section 3.4.3 rows 1-7. |
| `"/"`, `"   "` | Stored `""`. |
| `"/deploy/"` | Stored `/deploy`. |
| `"/Deploy"` vs stored `"/deploy"` on the same domain | `errRouteExists`. |
| `deploy`, `https://x/deploy`, `/deploy?x`, `/deploy#a`, `/deploy*`, `/a%20b`, `/a b`, `/a//b`, `/a/../b`, `/{x}` | 400. |
| `/emergency/security-reset`, `/emergency/security-reset/x`, `/API/v1/emergency/security-reset` | `ErrPathPrefixRecovery`. |
| `/api`, `/emergency` | Allowed; the recovery route still sorts first. |
| 257 bytes | `ErrPathPrefixTooLong`. |
| Only prefixed hosts on a domain | Other paths reach the catch-all 404. |
| Disabled prefixed host | Not routed; still counted for uniqueness. |
| Prefix + Locations (sent or stored) | `errPathPrefixWithLocations`. |
| Undo delete of a prefixed host while the main host exists | Succeeds (route-aware). |
| Undo delete while another host took the same domain + prefix | `ErrRestoreSuperseded`. |
| Import overwrite on a domain with a main host and prefixed hosts | Overwrites the main host only; prefixed hosts untouched. |
| Import onto a domain with only prefixed hosts | No conflict listed; creates a main host. |
| DB-edited collision (Location `/x` on the main host and a prefixed host `/x`) | The newest claim is emitted, the other is skipped with a Warn, and the apply succeeds. |
| Legacy `site.example.com/deploy` row in `domain_names` | Skipped by the merged #2221 generator guard (now inside `claimRoutes` and the TLS classification), so it never reaches Caddy. The startup Warn and the generator skip-Warn mention the Path field (Commit 5). Docs give the fix steps. |
| Uptime on a webhook path | URL includes the prefix. A 404/405 to GET shows as down; the docs suggest unticking "Add uptime monitor". |

### 3.8 Security considerations

- **A path host is a routing tool, not a security boundary.** Caddy matches the cleaned, unescaped, case-folded path,
  while the upstream gets the raw URI (matrix `;` parameters intact). When a prefixed host and the main host point at
  the **same backend app**, a request such as `/Deploy/..;/admin` can be matched by one route but read differently by
  the app. Protections must therefore be set on every host that reaches a sensitive app. The docs say this plainly
  (Phase 5), and the form's passive note and prefill (Section 3.5.3) cover the common case.
- **Expectation gap (Supervisor item 7):** a prefixed host does not inherit the main host's gateway, access list, WAF
  or header profile. This is not privilege escalation, since anyone able to create it can already edit the main host.
  The gap is closed through UX: create-time prefill, the passive note, and a docs warning.
- Placeholders and reserved text are refused, and `proxyLiteral` stays as defense in depth.
- Recovery routes keep their exact paths, always sort first, and cannot be overlapped by a prefix (R10).
- No new endpoint or privilege. No `(security)` commit scope: this is a feature, and #2226's fix is a routing bug fix.

---

## 4. Implementation Plan

### Phase 1: Playwright tests (`test.fixme`)

New file `tests/core/proxy-host-path-prefix.spec.ts` (`--project=firefox`). `TestDataManager.createProxyHost` gets an
optional `pathPrefix` field. It uses `fetchFromContainer` / `execInContainer` as `proxy-host-upstream-names.spec.ts`
does.

| Test | Asserts |
| --- | --- |
| routes a path prefix to its own upstream | The main host goes to an unreachable port (502), and `/deploy` goes to `upstream-echo:8080`. `D/deploy/hook` returns 200 with the echo body; `D/` and `D/deployment` return 502. |
| orders the path route first | In `caddy-admin get /config/`, the `/deploy` route index is lower than D's host-only route. |
| form saves and shows the path | The list shows `D/deploy`, and reopening the host shows `/deploy`. |
| form refuses an invalid path | `deploy` shows the inline error, and no request is sent. |
| duplicate domain + path is refused | The server message is shown. |
| prefill and passive note | The main host has the gateway on. A new prefixed host on D shows the gateway prefilled on; turning it off shows the passive note text. |
| empty path keeps today's route | No `path` key. |

### Phase 2: Backend unit tests (TDD, in the commit that adds the code)

| File | Covers |
| --- | --- |
| `services/path_prefix_test.go` (new) | Every rule and every input row of Section 3.7, including the recovery cases. |
| `models/proxy_host_test.go` | `PublicURL`, `DisplayName` with a prefix, `HasPathPrefix`. |
| `domainname/domainname_test.go` (extend #2221's) | `NormalizeDomain` (moved, including the trailing dot), `PathPrefixKey`; the Path-field hint sentence on an entry containing `/` and its absence otherwise. |
| `services/domain_uniqueness_test.go` | `loadHostRoutes` (with and without the column), `domainsOverlap` unchanged, `routesOverlap`, `checkSameTableRouteConflict` messages, `checkLocationPathConflict` in both directions. |
| `services/proxyhost_path_prefix_test.go` (new) | Create and update: normalization, R6-R10; update with `locations` absent but stored (R8); clearing a prefix; a disabled duplicate is refused; **a standard user (`admin=false`) can set and change `path_prefix`**. |
| `services/host_restore_test.go` (extend) | **Delete-undo**: a prefixed host comes back while the main host exists; the main host comes back while prefixed hosts exist; superseded on the same domain + prefix; superseded on a Location path collision. |
| `api/handlers/import_conflicts_test.go` and `import_handler` tests | **Import overwrite on a shared domain** targets the main host, not a newer prefixed host; a domain with only prefixed hosts has no conflict; JSON and NPM overwrite paths through the same helper. |
| `api/handlers/proxy_host_handler_path_prefix_test.go` (new) | Create round-trip; update present / absent / `""` / non-string; response always has the field; notification payload has `"Path"`; a standard user's request is accepted. |
| `services/domain_name_validation_test.go` (extend #2221's) | The `/` hint reaches the API error through `validateDomainNames`; the startup Warn text carries its hint. |
| `caddy/legacy_domain_names_test.go`, `caddy/redirect_routes_test.go` (port) | Today they call `dedupeAndTrackDomains` directly. Ported to `claimRoutes` with the same assertions: an invalid entry is skipped with the Warn and claims no key, `isIPOnly` is unchanged, and the TLS filter is kept. New case: a legacy `example.com.` entry is now normalized and served (row 5). Generator skip-Warn hint for entries containing `/` (Commit 5). |
| `caddy/validator_test.go` | Two Locations (#1984); `/deploy` + `/oauth` + main; **a Location and a recovery route on the same host**; exact duplicate refused; path-after-catch-all refused; recovery + main. |
| `caddy/config_path_prefix_test.go` (new) | Match shape; bucket order for the issue scenario; longest-first; **recovery-route tie** (a prefixed host with equal key length on the same domain sorts after recovery); recovery skipped for a prefixed self-upstream; exact-before-wildcard in both buckets; R12 collisions (two prefixed hosts with the same key, a Location vs a prefix, two Locations with the same path), each emitting the newest only, with the apply's `Validate` passing; prefixed host on a redirect domain skipped; TLS: one policy per domain, **trailing-dot and mixed-case spellings classified once**, redirect > main > prefixed ownership, wildcard decision on the full list, **custom-cert conflict** (only the owner's certificate loaded), `ipSubjects` deduped. |
| `caddy` golden and equivalence tests | **Byte-identity** only for single-host fixtures with at most one path route (one Location or one recovery route), and multi-host fixtures with no path routes at all. **Routing equivalence** for everything else (multi-host fixtures with any Location or recovery route, multi-Location hosts, hosts with both Locations and a recovery route, wildcard overlap): `caddymatchtest.SelectRoute` over a host x path matrix (each fixture domain, plus a sibling under each wildcard, x `/`, each Location path, each Location sub-path, each recovery path, `/unknown`). Before and after must reach the same upstream, except the Section 3.4.3 rows. Each of those is asserted explicitly in the commit that changes it: rows 1, 3, 4, 5, 6 and 7 in Commit 4; rows 2 and 2b in Commit 4b. The matrix fixtures include a wildcard self-upstream host (row 4), a trailing-dot legacy entry (row 5), a host with nested Locations stored as `/a` then `/a/b` (row 6), and a self-upstream host with an `/api` Location and an `/emergency` Location (row 7). **Exception:** "byte-identity" for a no-path multi-host fixture covers the generated route set, not the relative emission order of two host-only routes whose domains do not overlap. Commit 4b's exact-before-wildcard tie-break can swap such a pair's order with no routing consequence (no request matches both), so a pure order change of this kind is an accepted golden update in that commit, not a violation of the rule. |
| `caddy/caddymatchtest` | `path` matcher model (exact, `/*` suffix, case-insensitive) and `SelectRoute(t, configJSON, host, path)`. |
| `services/stats_service_test.go` | The main host's name wins. |

### Phase 3: Frontend tests

| File | Covers |
| --- | --- |
| `utils/__tests__/pathPrefix.test.ts` | `pathPrefixError` matches the server table (including recovery); `hostRouteLabel`; `findMainHost`; the recovery-path constant matches a fixture of the server list. |
| `components/__tests__/ProxyHostForm-path-prefix.test.tsx` | Field, help, inline error blocks submit; payload; TLS-owner note; missing-protections note (each protection); prefill on create only, once, respecting touched fields; no prefill on edit; standard-user form sends `path_prefix`. |
| `pages/__tests__/ProxyHosts-path-prefix.test.tsx` | Domain column and link; distinct aria-labels; sort. |
| `__tests__/pathPrefixLocales.test.ts` | All keys in all locales, with the placeholders kept. |

### Phase 4: Integration

Remove `test.fixme`. Run `npx playwright test tests/core/proxy-host-path-prefix.spec.ts tests/core/proxy-hosts.spec.ts
--project=firefox` in the foreground. Run `./scripts/scan-gorm-security.sh --check`. Then hand the full DoD to
`qa-security`.

### Phase 5: Documentation

- New `docs/features/path-routing.md`, added to the nav "Core" list in `docs-site/zensical.toml` (line 26):
  - the issue's example;
  - segment-boundary matching and no prefix stripping;
  - the ordering rule ("a path route beats a host-only route; the most specific path wins; exact hosts beat
    wildcards");
  - HTTPS comes from the main host;
  - uniqueness;
  - **security warning**: a path host has its own protections, prefill on create, not a security boundary when
    sharing a backend app;
  - the gateway limitation;
  - the uptime tip;
  - **Migrating a `site.example.com/deploy` domain entry**: the steps from Section 2.2.
- `docs/features.md` gets one paragraph. `ARCHITECTURE.md:772` documents the route buckets, order and TLS owner.
  `docs/api.md` and `docs/features/api.md` get the field. `docs/database-schema.md` gets the column.
- Release-note text for the routing changes in Section 3.4.3 rows 1-7 goes in the PR body for the changelog.
- Run `bash docs-site/scripts/sync-docs.sh && cd docs-site && zensical build --strict` in the foreground.

---

## 5. Acceptance Criteria

1. Phase 1 E2E passes under `--project=firefox`, including live routing.
2. Upgrade needs no manual step. Single-host fixtures with at most one path route, and multi-host fixtures with no
   path routes at all, are byte-identical. All other fixtures (multi-host fixtures with any Location or recovery
   route, multi-Location hosts, Locations plus a recovery route, wildcard overlap) route identically per the
   equivalence matrix, except the documented Section 3.4.3 rows 1-7.
3. The API carries `path_prefix`. Invalid values return the 400 texts in Section 3.2.
4. R6 holds on create, update, delete-undo and import. Import overwrite never targets a prefixed host.
5. The issue's scenario routes `/deploy/x`, `/oauth/cb` and `/` to the three intended upstreams (`SelectRoute`).
6. Two Locations on one host pass the pre-flight (#1984). A wildcard host no longer shadows a specific one (#2226).
7. Each normalized domain is in exactly one TLS policy, and only its owner's custom certificate loads.
8. A DB-edited route collision does not fail the apply.
9. The recovery route wins over any prefixed host on its domain.
10. The full Definition of Done passes: targeted E2E, GORM scan, patch report, CodeQL Go/JS + Trivy (`feat`),
    `lefthook run pre-commit`, `make lint-backend`, coverage at or above 85 % on both sides, `npm run type-check`,
    builds, zero failing tests.

---

## 6. Priorities & Ordering

| Order | Item | Severity | Decision |
| --- | --- | --- | --- |
| 0 | #2221 domain field validation | critical bug | **Done.** Merged into `development` as `4f841daf9` (PR #2229), generator guard included. This branch is cut from it. Not part of this PR's commits. |
| 1 | **#2222 path-prefix routing (this plan)** | user-submitted, `critical` | Branch `feat/path-prefix-routing-2222`, one PR. |
| 1a | #1984 two Locations fail the config check | medium | Folded in (Commit 3). The validator rewrite is required for #2222. PR body: `Fixes #1984`. |
| 1b | #2226 wildcard host can shadow a specific host | medium | **Folded in** (Commit 4b, own `fix(caddy):` commit). The new bucket order changes wildcard/Location interplay (Section 3.4.3), so fixing ordering in one place is cleaner than shipping a half-changed order. PR body: `Fixes #2226`. If review prefers to keep it out, drop Commit 4b and keep the Section 3.4.3 rows as a documented behavior change. |
| 2 | #2023, #2174 Locations | medium | After this PR. |
| 3 | #2227 Location paths unvalidated | low | After #2023; reuses `NormalizePathPrefix`. The `security` label (added automatically) was removed after triage: not exploitable, since only an editor of the host sets it and the route only matches that host's own domains. A comment on the issue records this. |
| 4 | #2228 per-path gateway permissions | low | Backlog; needs its own security review. Public is fine: it describes a fail-closed limitation, not a bypass. |
| 5 | Prefix stripping toggle | enhancement | File if users ask after release. |

---

## 7. Commit Slicing Strategy

**Decision:** one feature, one PR (`feat/path-prefix-routing-2222` into `development`). Each commit builds and passes
its own gate. Dev agents run scoped tests only, in the foreground. `qa-security` runs the full DoD at the end. No
intermediate commit accepts a prefix that the generator cannot honor: the field exists from Commit 2, but the service
refuses any non-empty prefix until Commit 5 enables it, after the generator supports it.

| # | Commit subject | Scope and files | Depends on | Gate | Size |
| --- | --- | --- | --- | --- | --- |
| 1 | `test(e2e): specify path-prefix routing for proxy hosts` | `tests/core/proxy-host-path-prefix.spec.ts` (`test.fixme`), `tests/utils/TestDataManager.ts` | `development` at `4f841daf9` (#2221 merged) | The spec lists as fixme with no errors | S |
| 2 | `refactor: add the path prefix field and shared route helpers` | `models/proxy_host.go` (field, `HasPathPrefix`, `PublicURL`, `DisplayName`) + `models/proxy_host_test.go`; `domainname/domainname.go` (`NormalizeDomain` moved from `services/domain_uniqueness.go:97`, `PathPrefixKey`, package doc) + `domainname/domainname_test.go`; moved-function callers in `services/domain_uniqueness.go` (107, 122), `services/domain_name_validation.go` (70), `services/redirectionhost_service.go` (62); `services/proxyhost_service.go` (**temporary** guard: non-empty `PathPrefix` returns `path prefixes are not supported yet`), `caddy/config.go` (`pathPrefixMatch`), `caddymatchtest` path model + `SelectRoute`, golden + equivalence fixtures captured on the unchanged generator | 1 | `go test ./internal/models/ ./internal/domainname/ ./internal/services/ ./internal/caddy/...` | M |
| 3 | `fix(caddy): allow several path routes for one host in the config check` | `validator.go`, `validator_test.go` | 2 | `go test ./internal/caddy/ -run Validat` | S |
| 4 | `feat(caddy): route path-prefixed proxy hosts ahead of their domain's main route` | `config.go` (buckets, recovery-first sort, prefixed match, recovery skip, `claimRoutes` with Location keys keeping the merged invalid-entry skip, redirect-domain skip, TLS owner/classification with normalize-then-validate keeping the `domainname.Validate` filter, `ipSubjects`), `redirect_routes.go` (`claimRoutes` replaces `dedupeAndTrackDomains`, `isIPOnly` kept), `config_path_prefix_test.go`, **ported** `legacy_domain_names_test.go` and `redirect_routes_test.go`, position-asserting tests updated per Section 3.4.3 | 3 | `go test ./internal/caddy/...`; golden + equivalence pass with only rows 1, 3, 4, 5, 6, 7 changed | L |
| 4b | `fix(caddy): route exact host names ahead of wildcard hosts` | `config.go` (exact-before-wildcard tie-break in the host-only bucket and the non-recovery path-route bucket — explicitly excluded between two recovery routes, which keep comparing newest-first between themselves, since recovery ordering is already settled by its own unconditional rule and this tie-break is scoped to rows 2/2b only), tests for #2226 | 4 | `go test ./internal/caddy/...`; equivalence passes with only rows 2 and 2b changed | S |
| 5 | `feat: accept and validate a path prefix on proxy hosts` | `services/path_prefix.go` (+test), remove the temporary guard, `checkHostWrite`, `domain_uniqueness.go` (`loadHostRoutes`, `routesOverlap`, `checkSameTableRouteConflict`, `checkLocationPathConflict`), `host_restore.go` (`ReinsertDeleted`), `import_conflicts.go` (`findOverlappingHost`), **`domainname/domainname.go` + `domainname_test.go`** (Path-field hint in `Validate`), `domain_name_validation.go` + test (startup Warn hint), `caddy/redirect_routes.go` + `legacy_domain_names_test.go` (generator skip-Warn hint), `proxy_host_handler.go` (response, update key, notification `"Path"`), `stats_service.go`, all related tests | 4b | `go test ./internal/models/ ./internal/services/ ./internal/api/handlers/`; `./scripts/scan-gorm-security.sh --check` | M |
| 6 | `feat(frontend): add a Path field to the proxy host editor` | `api/proxyHosts.ts`, `utils/pathPrefix.ts`, `ProxyHostForm.tsx` (field, notes, prefill), `ProxyHosts.tsx` (`hostLabel`), `UsersPage.tsx`, `CertificateDetailDialog.tsx`, `compareHosts.ts`, 28 locales, tests | 5 | Targeted `npx vitest run ...`, `npm run type-check`, `npm run lint` | M |
| 7 | `test(e2e): enable the path-prefix routing tests` | Remove `test.fixme` | 6 | Targeted Playwright run (Phase 4) | S |
| 8 | `docs: explain path-prefix routing` | Docs files of Phase 5, `zensical.toml` nav | 7 | `zensical build --strict` | S |

Subjects avoid `(security)`. No `!` or BREAKING footers (v0). No session links or IDs. The PR body lists `Fixes #2222`,
`Fixes #1984`, `Fixes #2226` and one release-note line covering Section 3.4.3 rows 1-7. Rows 4 and 7 are described as a routing
change for hosts that forward to Charon (the reset paths now always reach the reset endpoint, which keeps its own checks). Row 6 is described as the most specific Location now winning. Row 5 is described as
legacy trailing-dot domain entries now being served.

### Rollback and contingency

- **Revert the whole PR:** the column remains and is ignored by the old code. Prefixed hosts would then look host-only
  and collide with their main hosts. The old Ghost Host check keeps the config loadable (newest wins), but routing for
  those domains would be wrong. Revert notes must say to disable prefixed hosts first.
- **Commit 3** is safe to keep alone (it only relaxes a wrong refusal). **Commit 4b** can be reverted on its own: it
  restores the old wildcard order.
- **Commit 4 is the risky one.** If any equivalence-matrix row outside Section 3.4.3 changes, stop and re-plan. Never
  regenerate fixtures to make it pass.

---

## 8. Decisions Confirmed by User (2026-12-09)

1. Segment boundary (`["/deploy", "/deploy/*"]`), not the issue's literal `"/deploy*"` — approved.
2. Uniqueness checked across disabled hosts too, not "enabled only" as the issue phrased it — approved.
3. Percent-encoded paths refused in v1 — approved.
4. Prefill of protections on create — approved. User was told explicitly this means their GitHub webhook/OAuth
   path hosts will inherit the main host's sign-in gateway and must have it manually turned off, since GitHub
   cannot authenticate through it.

No open questions remain. Spec is final pending Supervisor re-approval.

---

## 9. Rev 2 changelog (Supervisor review)

| Item | Change |
| --- | --- |
| 1 Golden test | Byte-identity limited to single-host and no-path fixtures. A routing-equivalence matrix via `SelectRoute` covers the rest. Section 3.4.3 documents the order change. Position-asserting tests may be updated. #2226 folded in as Commit 4b. |
| 2 Recovery shadowing | Recovery routes sort first unconditionally. R10 refuses prefixes equal to or under recovery paths. A tie test was added. |
| 3 Delete-undo | `ReinsertDeleted` is route-aware and Location-aware (Section 3.3.5). The "restore unaffected" claim was corrected. Tests added. |
| 4 Import overwrite | `findOverlappingHost` matches only hosts without a prefix (Section 3.3.6). The "no importer changes" non-goal was corrected. Tests added. |
| 5 TLS | `NormalizeDomain` key; explicit order (redirect, main, prefixed, each newest first; the redirect-first deviation is explained as resolving the pre-existing quirk); wildcard decision on the full list; TLS-owner rule ignores a prefixed host's certificate and DNS settings on unowned domains, with passive form text; tests added. |
| 6 Collisions | Unified `claimRoutes` with Location keys. The newer claim wins (the existing Ghost Host convention), the other is skipped with a Warn, and the apply never fails. Tests added. |
| 7 Protection gap | Passive missing-protections note, prefill on create, docs warning, and the "not a security boundary" normalization note (Section 3.8). |
| 8 #2221 | Section 2.2 re-verified against the branch. Path-field hints in the validation error and the startup Warn (Commit 5, backend). Migration docs for real legacy rows. Generator-guard gap flagged, with a Commit 0 fallback (superseded in Rev 3: the guard merged with #2221). |
| Non-blocking | Field in the foundation commit behind a temporary guard; two functions plus a shared row loader instead of a boolean flag; `DisplayName` includes the prefix; R8 on update confirmed (stored Locations preloaded); firm notification decision; E2E enablement split from docs; all listed tests added; #2227 triaged (security label removed, comment posted). |

## 10. Rev 3 changelog (Supervisor final pass: stale references after #2221 merged)

| Item | Change |
| --- | --- |
| A. Stale #2221 references | Section 2.2 rewritten for the merged state. The rule is `domainname.Validate` in `backend/internal/domainname/domainname.go`; `services.validateDomainNames` loops over it. The generator guard is merged (`redirect_routes.go:36-39`, `config.go:178`, `legacy_domain_names_test.go`). Commit 0 deleted. Section 3.7 "Legacy row" now says the merged guard skips it. Priorities row 0 marked done. The Path-field hint moved into `domainname.Validate` (plus the startup Warn and the generator skip-Warn), with `domainname.go`/`domainname_test.go` in Commit 5. |
| B. Preserve the guard | `claimRoutes` (Section 3.4.4) and the TLS classification (Section 3.4.5) state they keep the invalid-entry skip and the `domainname.Validate` filter. Order fixed to normalize then validate. `claimRoutes` returns `(claimedDomains, isIPOnly)` with unchanged meaning. `legacy_domain_names_test.go` and `redirect_routes_test.go` are ported in Commit 4. |
| C. Recovery-first routing change | Section 3.4.3 row 4 added (wildcard self-upstream recovery route now catches the reset paths of a specific non-Charon host). It is not a security hole: the endpoint keeps its own checks. Row 5 added (legacy trailing-dot entries now served). Every row names its commit (4: rows 1, 3, 4, 5; 4b: rows 2, 2b). The path-bucket exact-before-wildcard tie-break moved to 4b, so each commit's equivalence gate asserts only its own rows. |
| Polish | `NormalizeDomain` and `PathPrefixKey` live in `domainname` (not `models`). The moved-function callers (`domain_uniqueness.go:107, 122`, `domain_name_validation.go:70`, `redirectionhost_service.go:62`) are listed in Commit 2. Line references updated to the post-merge code (`GenerateConfig` 43, host loop 496, recovery route 733-755, `BuildRedirectRoutes` 58, `checkHostWrite` 165, `ReinsertDeleted` 193/204, Location matcher 674). Test comments cite `GitHub #2222`/`#2226`, never the spec file. |

## 11. Rev 4 changelog (Supervisor Rev 3 pass: same-host reordering)

| Item | Change |
| --- | --- |
| Premise | Section 3.4.3 now names both kinds of destination change: across hosts (wildcard overlap, rows 1-4) and within one host with no wildcard (recovery-first plus longest-key-first reorders a host's own path routes, rows 6-7). Equal-key path routes of one host keep stored order (stable sort, Location index in `seq`). |
| New rows | Row 6: nested Locations `/a` then `/a/b` on one host now send `/a/b/x` to `/a/b`. Row 7: on a self-upstream host, an unvalidated Location at or above a recovery path (`/api`, `/emergency`) no longer captures the reset paths. The reset endpoint keeps its own token and management-network checks, so this is a documented routing change, not a hole. Both are changed by Commit 4. |
| Enumerations | Commit 4 gate (rows 1, 3, 4, 5, 6, 7), Phase 2 equivalence row, PR-body release-note line (rows 1-7), and acceptance criterion 2 updated. |
| Byte-identity | Narrowed in Phase 2 and acceptance criterion 2 to single-host fixtures with at most one path route, and multi-host fixtures with no path routes at all. Everything else (including any multi-host fixture with a Location or recovery route) goes through the equivalence matrix, which gains a nested-Location fixture and a self-upstream host with `/api` and `/emergency` Locations. |
| Polish | Section 3.4.4: a Location claim passes `strings.Join(claimedDomains, ",")` to `claimRoutes`. Section numbering closed up (Frontend is now 3.5, then 3.6 gateway limitation, 3.7 edge cases, 3.8 security), with all cross-references updated. |
