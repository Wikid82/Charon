# Per-Host Basic Auth: Implementation Plan

Date: 2026-12-13. Status: **Rev 3** (text corrections after the Supervisor's final pass on Rev 2; design approved).
Source: GitHub #2247 "Per-host Basic Auth" (user-submitted, labels `backend`, `caddy`, `feature`; Basic Features epic).
Also closes GitHub #2258 "Caddyfile importer silently drops basic_auth directives on import" (folded in with user
approval, see §7).
Branch: `feat/per-host-basic-auth`, cut from `origin/development` **after** the separate security fix
(§7, F1) has merged into `development`. PR target: `development`. PR title: `feat: per-host basic auth (#2247)`.
Previous spec (duplicate proxy host, PR #2241, merged) archived at
`docs/plans/archive/2026-12-13_duplicate-proxy-host_spec.md`.

**Goal:** A novice user opens a proxy host, ticks **Require a password**, types a username and a password, and saves.
From then on Caddy asks every visitor of that host for that username and password before the request reaches the app.
No SSO setup, no access list, no Charon user account is needed. A Caddyfile that already protects a site with
`basic_auth` keeps that protection when imported.

**Approach (summary):**

- Three new persisted columns on `proxy_hosts`: `basic_auth_enabled`, `basic_auth_username`, `basic_auth_password_hash`
  (bcrypt, `json:"-"`), plus one computed, non-persisted response flag `basic_auth_password_set`.
- The plaintext password is a **write-only** request field (`basic_auth_password`). The handler removes it from the
  payload before anything else touches the payload, validates it, hashes it with the existing `models.HashPassword`
  (bcrypt, default cost 10), and drops it. It is never stored, logged, echoed, or returned.
- Caddy gets the stored bcrypt hash through its native `http.handlers.authentication` / `http_basic` provider, emitted as
  the last security pre-handler of each route of the host, followed by a `headers` handler that deletes the
  `Authorization` header so the upstream never sees the gate credentials.
- The form gets a small, self-contained `ProxyHostBasicAuthSection` component in the protection area of
  `ProxyHostForm.tsx`.
- The Caddyfile importer maps a single-account bcrypt `http_basic` handler onto the three new fields, and warns
  (never drops silently) for every shape it cannot map.

## What changed in Rev 2 (summary for reviewers)

| Item | Change |
| ------ | -------- |
| RC1 | All snapshot-handling hardening removed from this PR (now a separate, privately tracked `fix(security):` PR that lands first). Rev 1 §3.4.5 removed (later sections renumbered), AC8 and §6 R5 reworded, PR template line removed, §7 F1 re-triaged. |
| RC2 | Apply order fixed (username, then password); a password sent while the resulting username is empty is refused with `basic_auth_username_required`; `checkBasicAuth` enforces "hash non-empty ⇒ username non-empty". §3.3.3, §3.4.1, §3.7, tests. |
| RC3 | `takeBasicAuthInput` replaced by `extractBasicAuthPassword` (before marshal) + `services.ApplyBasicAuthInput` (after the host is built). Type-check locations stated for Create and Update. §3.4.2. |
| RC4 | API-key Create carrying any gate setting is refused (session-only, matching "Create, reveal or export secrets"). Duplicate is already `CredentialSessionOnly`; decision and tests stated. §3.4.2, §3.6. |
| RC5 | `forward_auth_enabled` added to `keyChangesProtectedHostFields` in the API commit (user decision). §3.4.2, §7, §8. |
| RC6 | `docs/api.md`, `ARCHITECTURE.md` (stage marks, API-key non-table checks, new subsection), `docs/features/forward-auth.md` added to the docs commit. |
| Factual | `codedErrorMessage` scope stated exactly (§3.5.4); username rule lives only in `models` (§3.4.1); F2 range corrected to `config.go:819-820`. |
| Suggestions | All five adopted (commit order swap; both-gates legacy row defined; enforcement-report count; extra E1/redaction assertions; self-upstream check extended to custom locations). |
| #2258 | Importer support added as its own commit (§3.8, Commit 6); F3 moved from "deferred" to in-scope. |

---

## 1. Introduction

### 1.1 Objectives

| # | Objective |
| --- | ----------- |
| O1 | A per-host username/password gate, enforced by Caddy, independent of forward-auth SSO and access lists. |
| O2 | Password stored only as a bcrypt hash; plaintext and hash never appear in any proxy host API response, log line, or notification. |
| O3 | Editing a host without retyping the password keeps the current password ("leave blank to keep"). |
| O4 | Clear, novice-friendly validation and errors (coded, translated). |
| O5 | Fail closed: a host flagged as protected but missing usable credentials never serves its upstream unauthenticated. |
| O6 | No regression in existing routing, recovery route, forward-auth, ACL, WAF, CrowdSec, rate limit, or path-prefix behavior. |
| O7 | Importing a Caddyfile never silently removes password protection (#2258). |

### 1.2 Non-goals (explicitly out of scope for this PR)

- Multiple accounts per host (a "user list"). One username/password pair per host only. A later feature can add an
  account table without breaking this API (see Risks, R8). Multi-account Caddyfile blocks are warned about on import.
- Basic auth on custom locations independently of the host (locations inherit the host's gate; see 3.4.3).
- Basic auth on redirection hosts.
- Bulk-enable basic auth from the host list.
- Importing argon2id-hashed or path-scoped `basic_auth` blocks (warned about, not mapped; see 3.8).
- Carrying the hash in Charon's own JSON export (the hash is `json:"-"`; exports never carry secrets).
- Any change to Caddy config snapshot handling (separate security PR, §7 F1).

---

## 2. Research Findings

### 2.1 Existing BasicAuth in the emergency server

`backend/internal/server/emergency_server.go:164-172` uses `gin.BasicAuth(gin.Accounts{username: password})` with a
**plaintext** password from `CHARON_EMERGENCY_USERNAME` / `CHARON_EMERGENCY_PASSWORD`
(`backend/internal/config/config.go:130-134`). There is **no hashing** there, so there is no hashing approach to reuse
from it, and it cannot be reused for per-host traffic anyway (per-host traffic is served by Caddy, not Gin).

The project's reusable password hashing lives in `backend/internal/models/user.go:96-109`:

```go
func HashPassword(password string) (string, error)            // bcrypt.DefaultCost (10)
func HashPasswordCost(password string, cost int) (string, error)
```

Per the DRY rule, the per-host gate reuses `models.HashPassword`. bcrypt is also exactly what Caddy's `http_basic`
provider verifies natively (`{"algorithm": "bcrypt"}` is its default hasher), so no format translation is needed.

### 2.2 `ProxyHost` model

`backend/internal/models/proxy_host.go`. Conventions observed:

- Booleans: `json:"snake_case" gorm:"default:false"` (e.g. `ForwardAuthEnabled`, `WAFDisabled`).
- Non-null strings with an empty default: `gorm:"not null;default:''"` (e.g. `PathPrefix`).
- Never-exposed fields: `json:"-"` (e.g. `ID`, `ProxyGroupID`).
- Computed, non-persisted response fields elsewhere use `gorm:"-"` (e.g. `backup_remote_copy.go:15-16`,
  `notification_config.go:23-25`).
- No existing per-host credential exists. The closest secret-handling precedents are `User.PasswordHash` (bcrypt)
  and `EmergencyToken` (hash).

### 2.3 GORM security scan

`scripts/scan-gorm-security.sh` Pattern 5 (`detect_exposed_secrets`, lines 277-307, scans `internal/models` only) flags
as **CRITICAL** any field matching `(APIKey|Secret|Token|Password|Hash)\s+string` that lacks `json:"-"`.
`BasicAuthPasswordHash string` therefore **must** carry `json:"-"` (it does in this design). `BasicAuthUsername string`
and `BasicAuthPasswordSet bool` do not match the pattern. The importer's `ParsedHost` (in `internal/caddy`) is outside
the scan's scope; its handling of the hash is specified in 3.8.

### 2.4 Create / update / duplicate API flow

`backend/internal/api/handlers/proxy_host_handler.go`:

- **Create** (`:533-673`): binds a `map[string]any`, resolves UUID references, `json.Marshal(payload)` (`:591`) and
  `json.Unmarshal` into `models.ProxyHost` (`:597`); a type mismatch there answers 400 through `respondInvalidRequest`.
  The only API-key gate on Create today is `host.AdvancedConfig != "" && middleware.RefuseAPIKeyCaller(c)` (`:607-609`).
  Then `h.service.CreateAsSnapshot(&host, isAdmin(c), requestKeys(payload)...)`, `applyOrRestore`, and
  `jsonForRole(c, 201, host, ...)` (the **model** is serialized directly, so `json:"-"` is the primary redaction
  barrier) or `NewProxyHostResponse` when there are warnings.
- **Update** (`:689-908`): partial update over the stored row, field by field (`if v, ok := payload["x"].(T); ok`;
  `forward_auth_enabled` at `:770-773` silently ignores a non-bool), then
  `keyChangesProtectedHostFields(&stored, host) && middleware.RefuseAPIKeyCaller(c)` (`:873`), then `UpdateAsSnapshot`.
- **`keyChangesProtectedHostFields`** (`:1294-1301`) covers `AdvancedConfig`, `AccessListID`, `SecurityHeaderProfileID`
  only. `forward_auth_enabled` is not yet in that list; this PR adds it alongside the new gate fields (§7 F5).
- **Duplicate** (`proxy_host_duplicate.go:38`): `POST /api/v1/proxy-hosts/:uuid/duplicate` is already
  `CredentialSessionOnly` in `middleware/credential_routes.go:120` ("copies a host's full configuration"), so an API
  key is refused with `403 session_required` before the handler runs.
- **Responses**: `ProxyHostResponse` (`:36-74`) is an explicit field list used only when warnings exist;
  `NewProxyHostResponse` (`:110-150`) copies fields one by one.
- **Errors**: `respondHostWriteError` (`permission_helpers.go:99-118`) maps typed service errors to coded JSON via
  `respondCoded(c, status, code, msg, extra)` (`crowdsec_preset_handler.go:267`), producing `{"error", "error_code"}`.
  The forward-auth gate uses `*services.ForwardAuthRefusedError{Code, Message}` + `respondForwardAuthRefused`.
- **Role redaction**: `jsonForRole` returns the item **unchanged for administrators**; derived flags are added only
  for non-admins (`permission_helpers.go:135-172`). So a "password is set" indicator cannot be a role flag; it must be
  a field on the serialized value.

`backend/internal/services/proxyhost_service.go`:

- `checkHostWrite` (`:170-224`) runs every validation inside the write-locked transaction, including
  `validateProxyHost` (`:75-130`) and `s.gateway().CheckHostWrite(...)` (forward-auth prerequisites).
- `ForwardAuthService.CheckHostWrite` (`forward_auth_service.go:262-282`) refuses a self-upstream host by testing
  `isSelfUpstream` on the host's own target **and every custom location's target** (`:274-281`).
- `updateChecked` writes with `Select("*").Updates(host)`; `gorm:"-"` fields are ignored by it.
- `cloneForDuplicate` (`proxyhost_duplicate.go`) value-copies every field, so a duplicate inherits new fields by default.
- Snapshot / restore (`host_restore.go`) reads and writes full rows (`Select("*")`), so the new columns round-trip.
- Import writes go through `CreateImported` / `UpdateImported` (`import_name_budget.go:67-76`) →
  `createChecked` / `updateChecked` → `checkHostWrite`, so imported gates get the same validation as API writes.

### 2.5 Caddy config generation

`backend/internal/caddy/config.go` builds Caddy **JSON** (not a Caddyfile). Per host (`:562-870`):

```text
prefixHandlers = [stageLog] + headerHandlers + securityHandlers      // decision, crowdsec, waf, rate_limit, acl
handlers       = [block_exploits] + [forward_auth...] + [advanced handlers]
main route     = prefixHandlers + handlers + [stage upstream, reverse_proxy]
location route = prefixHandlers + handlers + [stage upstream, reverse_proxy(loc)]
recovery route = [stageLog] + headerHandlers + handlers + [stage upstream, reverse_proxy]   // self-upstream hosts only
```

- Stage marks (`stage_marks.go`) tag each handler group with `charon_stage` in the access log;
  `appendStaged(list, stage, h)` appends a mark then a handler.
- The **recovery route** (`:814-841`) intentionally skips `securityHandlers` so the emergency reset endpoint stays
  reachable through a self-proxy.
- `identityHeaderRemoval()` (`forward_auth.go:56-61`) already builds a `{"handler":"headers","request":{"delete":[...]}}`
  handler; this is the second occurrence of that shape, so it gets consolidated (DRY).
- `forwardAuthUnavailableHandler()` (`forward_auth.go:46`) is the existing fail-closed precedent, and
  `report.ForwardAuth.record(reason == "", reason)` (`config.go:712`) counts gateway hosts in the
  `EnforcementReport` (`enforcement_report.go:28-71`, `ModuleEnforcement{Eligible, Protected, Reason}`).
- This PR does not change Caddy config snapshot handling (§7 F1).
- Access-log classification (`services/log_watcher.go:281-335`): a **401** is already classified as
  `source: "auth"`, `level: "warn"`, `details.auth_failure = true`, so failed basic-auth attempts show up in the
  security log without further change.
- Uptime checks (`services/uptime_check.go:149`) treat 401 as "up", so enabling basic auth does not flip monitors to down.

### 2.6 Caddy `http_basic` provider (verified against the pinned Caddy v2.11.9 source)

`modules/caddyhttp/caddyauth/basicauth.go`:

- JSON: `{"handler":"authentication","providers":{"http_basic":{"accounts":[{"username","password"}],"hash":{"algorithm":"bcrypt"},"realm":"...","hash_cache":{}}}}`.
- `password` beginning with `$` is taken as a Modular Crypt Format hash directly; any other value is base64-decoded
  (the legacy encoded-hash form). Caddy **never** accepts a plaintext password there. bcrypt hashes from
  `golang.org/x/crypto/bcrypt` begin with `$2a$`.
- Username and password are passed through `caddy.NewReplacer().ReplaceKnown(...)` at provision time, so `{...}`
  placeholder text in a username would be expanded. The username validator therefore rejects `{` and `}`.
- Empty username or password fails provisioning ("username and password are required"), which would fail the whole
  config load. Charon must never emit an account with an empty field (see fail-closed design, 3.4.4).
- Unknown usernames are compared against a fake hash, so timing does not reveal valid usernames.
- `hash_cache` caches successful verifications in memory, avoiding a ~50-100 ms bcrypt compare on every request
  (every page asset of a protected app re-sends credentials).
- The Caddyfile `basic_auth [<matcher>] [<hash_algorithm> [<realm>]] { <username> <hashed_password> ... }` directive
  adapts to exactly this handler (`hash.algorithm` is `bcrypt` unless `argon2id` is named). The Caddyfile adapter
  merges adjacent directives that share the same (empty) matcher set into one route, so an unscoped `basic_auth` plus
  `reverse_proxy` lands in one `handle` list; a path-scoped `basic_auth /admin/*` becomes its own subroute route with
  a `match`. The exact shape is pinned by a golden fixture captured from the pinned binary (3.8, Commit 6).

### 2.7 Caddyfile importer (#2258)

`backend/internal/caddy/importer.go`:

- `ParseCaddyfile` runs `caddy adapt` and `ExtractHosts` (`:250-376`) walks the adapted JSON.
- `extractHandlers` (`:200-248`) flattens a `subroute` by reading **only its first route** and copies only `handler`,
  `upstreams`, `headers`, `transport` (no `providers`, no `match`).
- In the handler loop (`:352-357`) `rewrite` and `file_server` add a warning; an `authentication` handler is ignored
  with no warning (#2258). `ParsedHost` (`:97-107`) has no auth fields.
- `ConvertToProxyHosts` (`:389-410`) builds `models.ProxyHost` values; it is shared by the Caddyfile, NPM and JSON
  import handlers. Only the Caddyfile path ever fills auth data.
- The parsed result is persisted in `ImportSession.ParsedData` (`import_handler.go:400,635`) and **re-read at Commit**
  (`:818`); the preview response returns the same `ImportResult` (`import_handler.go:~196`). `ParsedHost.RawJSON`
  already echoes the whole adapted route (including any `http_basic` hash) to the preview today; the frontend never
  reads `raw_json` (#2260, deferred).
- Import routes are session-only and `Commit` calls `requireAdmin` (`:793`).

### 2.8 Frontend

- Form: `frontend/src/components/ProxyHostForm.tsx` (1,973 lines). Protection toggles live at `:1644-1714`
  (`block_exploits`, `websocket_support`, `enable_standard_headers`, `forward_auth_enabled`).
  `ProtectionField` / `missingProtectionKeys` (`:131-162`) warn a path-prefixed host that it lacks protections the
  domain's main host has. Submit at `:721-805`; errors are mapped by
  `permissionsErrorMessage ?? forwardAuthHostErrorMessage ?? connectionTestErrorMessage`.
- API client and types: `frontend/src/api/proxyHosts.ts` (`interface ProxyHost`).
- Hooks: `frontend/src/hooks/useProxyHosts.ts` (create/update mutations, `invalidateQueries`). No hook change is needed
  beyond types.
- Coded error maps: `frontend/src/api/errorBody.ts` has about ten code maps read through `getApiErrorCode`
  (`:13`) in two shapes: **array/record-of-codes with a bespoke body** (`CROWDSEC_CODED_MESSAGES`, `WAF_CODED_MESSAGES`
  with a fallback string, `ACCESS_LIST_*`, `REDIRECTION_*`, `SETUP_*`, `TRUSTED_PROXY_*`, `PERMISSIONS_*`,
  `CONNECTION_TEST_*`, `HOST_ICON_LINK_*`) and **`Record<code, i18nKey>` + `Object.keys` lookup + `t(map[code])`**
  (`FORWARD_AUTH_SETTINGS_CODE_KEYS`, `FORWARD_AUTH_HOST_CODE_KEYS`, `:327-366`). 3.5.4 states which ones change.
- i18n: 28 locales under `frontend/src/locales/*/translation.json`; locale-parity tests use
  `frontend/src/__tests__/utils/localeKeys` (pattern: `frontend/src/__tests__/duplicateHostLocales.test.ts`).
- Existing per-feature form tests: `frontend/src/components/__tests__/ProxyHostForm-forward-auth.test.tsx` etc.

### 2.9 E2E infrastructure

`tests/core/proxy-host-forward-auth.spec.ts` already drives proxied traffic through Caddy with an
`APIRequestContext` aimed at `caddyProxyOrigin(page)` (`tests/utils/api-helpers.ts:322`) plus an explicit `Host`
header, against the `upstream-headers` compose service (`e2e/header-echo.cgi`, echoes `HTTP_*` headers). The basic-auth
spec reuses exactly this pattern. Specs under `tests/core/` run under `--project=firefox`. The E2E container ships the
real Caddy binary, so a Caddyfile upload through the import API exercises `caddy adapt` end to end.

---

## 3. Technical Specifications

### 3.1 Entities, Actions, Relationships, Scenarios (EARS)

**Entities**

| Entity | Description |
| -------- | ------------- |
| Proxy host | Existing `models.ProxyHost`; gains the basic-auth gate fields. |
| Gate credentials | One username + one bcrypt password hash per host. |
| Visitor | Anyone requesting the host's domain (and path prefix) through Caddy. |
| Editor | A signed-in Charon user who may edit the host (admin, or a user with host permission). API keys may not set or change gate fields. |
| Importer | An administrator importing a Caddyfile. |

**Requirements (EARS form)**

| ID | Type | Requirement |
| ---- | ------ | ------------- |
| R1 | Ubiquitous | The system shall store the gate password only as a bcrypt hash (produced by `models.HashPassword`, or taken verbatim from an imported bcrypt hash that passes `models.ValidBasicAuthPasswordHash`). |
| R2 | Ubiquitous | The system shall never include `basic_auth_password` or the password hash in any proxy host API response, log entry, notification, or error message. |
| R3 | Event-driven | When an editor saves a host with `basic_auth_enabled = true`, the system shall require a valid username and either a new valid password or an already stored hash. |
| R4 | Event-driven | When an editor saves a host and sends no `basic_auth_password` (absent, `null` or `""`), the system shall keep the stored hash unchanged. |
| R5 | Event-driven | When an editor sends a non-empty `basic_auth_password` and the resulting username is non-empty, the system shall validate it (8 runes minimum, 72 bytes maximum), hash it, and replace the stored hash. |
| R6 | Event-driven | When an editor sets `basic_auth_username` to `""`, the system shall clear the stored hash too, and refuse the save if `basic_auth_enabled` is true. |
| R6a | Unwanted behavior | If an editor sends a non-empty `basic_auth_password` while the username that results from the same request is empty, then the system shall refuse the save with `basic_auth_username_required` and shall not hash the password. |
| R6b | Ubiquitous | The system shall never persist a host whose hash is non-empty while its username is empty (enforced in `checkBasicAuth`, so it covers API, import and restore-through-service paths). |
| R7 | State-driven | While a host has `basic_auth_enabled = true` and usable credentials, Caddy shall answer every request on the host's main route and custom location routes without valid credentials with `401` and `WWW-Authenticate: Basic realm="Restricted"`. |
| R8 | State-driven | While a host has `basic_auth_enabled = true` and usable credentials, Caddy shall remove the `Authorization` request header after a successful check, before any later handler and the upstream. |
| R9 | Unwanted behavior | If a host has `basic_auth_enabled = true` but no usable credentials in storage (e.g. direct DB edit), then the generator shall emit a fail-closed `503` handler for that host instead of an authentication handler, count it in the enforcement report, and shall not fail the whole config. |
| R10 | Unwanted behavior | If an editor enables both `basic_auth_enabled` and `forward_auth_enabled`, then the system shall refuse the save with `basic_auth_forward_auth_conflict`. |
| R10a | State-driven | While a stored row has both gates on (legacy or manual DB edit), the generator shall emit **both** gates (basic auth in the security pre-handlers, forward auth after `block_exploits`), so a visitor must pass both; it shall never drop either. |
| R11 | Unwanted behavior | If an editor enables basic auth on a host whose own upstream **or any custom location's upstream** is Charon itself, then the system shall refuse the save with `basic_auth_self_upstream`. |
| R12 | Unwanted behavior | If an API-key caller's update changes any gate field (`basic_auth_enabled`, `basic_auth_username`, the hash) or `forward_auth_enabled`, then the system shall refuse it (`keyChangesProtectedHostFields` → `RefuseAPIKeyCaller`). |
| R12a | Unwanted behavior | If an API-key caller's create carries a gate setting (`basic_auth_enabled: true`, a non-empty `basic_auth_username`, or a non-empty `basic_auth_password`), then the system shall refuse it with `403` before hashing. |
| R12b | Ubiquitous | `POST /proxy-hosts/:uuid/duplicate` shall stay session-only; a session duplicate copies the gate (including the hash). |
| R13 | Optional feature | Where a host is self-upstream and has a recovery route, the recovery route shall not carry the basic-auth handler (it already skips all security pre-handlers). Combined with R11 this is defensive only. |
| R14 | State-driven | While basic auth is disabled, the stored username and hash shall be kept, so turning it back on does not require retyping the password. |
| R15 | Event-driven | When an imported Caddyfile site carries exactly one unscoped `http_basic` account with a valid bcrypt hash and a valid username, the importer shall set `basic_auth_enabled = true`, the username, and the hash verbatim (no re-hashing). |
| R16 | Unwanted behavior | If an imported site carries an `authentication` handler the importer cannot map (several accounts, argon2id or another algorithm, path-scoped, an invalid username, a non-bcrypt or undecodable hash, another provider), then the importer shall add a warning to that host and shall not set any gate field. |

### 3.2 Database Schema

New columns on `proxy_hosts`, added by the existing `AutoMigrate(&models.ProxyHost{})` call in
`backend/internal/api/routes/routes.go` (no new model, no manual migration):

| Column | Type (SQLite) | Null | Default | Notes |
| -------- | --------------- | ------ | --------- | ------- |
| `basic_auth_enabled` | `numeric` (bool) | not null | `false` | Gate switch. |
| `basic_auth_username` | `text` | not null | `''` | Trimmed. Validated charset (3.3.3). |
| `basic_auth_password_hash` | `text` | not null | `''` | bcrypt MCF string (`$2a$10$...`, 60 chars). |

Existing rows migrate to `false / '' / ''`, which is "no gate": zero behavior change on upgrade.

**Model change** (`backend/internal/models/proxy_host.go`), after the forward-auth block:

```go
// Basic auth gate: one username and password that Caddy checks before the upstream. Independent of forward auth.
// The password is stored only as a bcrypt hash and is never serialized.
BasicAuthEnabled      bool   `json:"basic_auth_enabled" gorm:"default:false"`
BasicAuthUsername     string `json:"basic_auth_username" gorm:"not null;default:''"`
BasicAuthPasswordHash string `json:"-" gorm:"not null;default:''"`
// BasicAuthPasswordSet reports whether a hash is stored. Computed (AfterFind / RefreshBasicAuthState), never persisted.
BasicAuthPasswordSet bool `json:"basic_auth_password_set" gorm:"-"`
```

New model code in a new file `backend/internal/models/proxy_host_basic_auth.go`. **This file is the single home of the
username and hash rules**; the service, the generator and the importer call it, none re-implements it.

```go
// Gate limits. The minimum matches the Charon account password policy (binding:"min=8"); the byte maximum is
// bcrypt's input limit, past which golang.org/x/crypto/bcrypt returns ErrPasswordTooLong. The hash cost cap keeps an
// imported hash from making every failed guess cost seconds of CPU.
const (
    BasicAuthPasswordMinLength = 8   // counted in runes
    BasicAuthPasswordMaxBytes  = 72  // counted in bytes
    BasicAuthUsernameMaxLength = 64
    BasicAuthMaxHashCost       = 14
)

// ValidBasicAuthUsername reports whether username is 1-64 printable ASCII characters (0x21-0x7E) without ':', '{'
// or '}'. The only implementation of the username rule.
func ValidBasicAuthUsername(username string) bool

// ValidBasicAuthPasswordHash reports whether hash is a bcrypt MCF hash ($2a$/$2b$/$2y$) that bcrypt.Cost accepts,
// with a cost no higher than BasicAuthMaxHashCost. The only implementation of the hash rule.
func ValidBasicAuthPasswordHash(hash string) bool

// SetBasicAuthPassword hashes plaintext with HashPassword and stores the hash. Length policy is checked by the caller
// (services.ApplyBasicAuthInput) so the coded error stays in the service layer.
func (h *ProxyHost) SetBasicAuthPassword(plaintext string) error

// ClearBasicAuthCredentials empties the username and the hash.
func (h *ProxyHost) ClearBasicAuthCredentials()

// BasicAuthCredentialsUsable reports whether the stored pair can be handed to Caddy: ValidBasicAuthUsername and
// ValidBasicAuthPasswordHash both hold.
func (h *ProxyHost) BasicAuthCredentialsUsable() bool

// RefreshBasicAuthState recomputes BasicAuthPasswordSet from the hash. Client input for the flag is never trusted.
func (h *ProxyHost) RefreshBasicAuthState()

// AfterFind keeps BasicAuthPasswordSet in step with the stored hash on every read, including preloads.
func (h *ProxyHost) AfterFind(_ *gorm.DB) error
```

`SetBasicAuthPassword` mirrors `User.SetPassword` (`user.go:111-118`) and must call `HashPassword`, not
`bcrypt` directly. (Rev 1's `HasBasicAuthCredentials` is replaced by `BasicAuthCredentialsUsable`, which the generator
uses directly; no local predicate in `caddy`.)

### 3.3 API Design

No new endpoints. Existing endpoints gain fields:

- `POST /api/v1/proxy-hosts`
- `PUT /api/v1/proxy-hosts/:uuid`
- `GET /api/v1/proxy-hosts`, `GET /api/v1/proxy-hosts/:uuid` (read-only fields)
- `POST /api/v1/proxy-hosts/:uuid/duplicate` (session-only; copy carries the gate; see 3.6)
- `POST /api/v1/import/commit` (Caddyfile import; see 3.8)

#### 3.3.1 Request fields

| Field | Type | Create | Update | Meaning |
| ------- | ------ | -------- | -------- | --------- |
| `basic_auth_enabled` | boolean | optional (default `false`) | optional (absent = unchanged) | Gate switch. |
| `basic_auth_username` | string | optional | optional (absent = unchanged; `""` clears username **and** hash) | Trimmed before validation. |
| `basic_auth_password` | string, **write-only** | optional | optional (absent, `null` or `""` = keep stored hash) | Plaintext; hashed then discarded. |
| `basic_auth_password_set` | boolean | ignored | ignored | Read-only; any client value is overwritten. |

API-key callers: on Create, a gate setting (`basic_auth_enabled: true`, non-empty username, non-empty password) is
refused with `403` (`RefuseAPIKeyCaller`); sending the defaults (`false`, `""`) is allowed so read-modify-write scripts
keep working. On Update, any change to a gate field or to `forward_auth_enabled` is refused.

#### 3.3.2 Response fields (all proxy host responses, every role)

```json
{
  "uuid": "6c0b...",
  "name": "Staging",
  "domain_names": "staging.example.com",
  "basic_auth_enabled": true,
  "basic_auth_username": "alice",
  "basic_auth_password_set": true
}
```

Never present: `basic_auth_password`, `basic_auth_password_hash`. `ProxyHostResponse` / `NewProxyHostResponse`
(warnings path) gain `BasicAuthEnabled`, `BasicAuthUsername`, `BasicAuthPasswordSet`, and **not** the hash.

#### 3.3.3 Validation rules

Two phases, first failure wins within each.

**Phase A: handler, before the write lock and before any hashing** (cheap checks first, bcrypt last):

| # | Rule | Error | HTTP |
| --- | ------ | ------- | ------ |
| A1 | `basic_auth_password` present and neither string nor `null` | `{"error":"basic_auth_password must be a string"}` | 400 |
| A2 | Update: `basic_auth_enabled` present and not bool / `basic_auth_username` present and not string. Create: same mismatch fails `json.Unmarshal` into the model | `{"error":"basic_auth_enabled must be a boolean"}` / `{"error":"basic_auth_username must be a string"}` (Update); existing `respondInvalidRequest` body (Create) | 400 |
| A3 | API key, Create carrying a gate setting | `403` from `RefuseAPIKeyCaller` | 403 |
| A4 | Username sent, non-empty after trim, `!models.ValidBasicAuthUsername` | `basic_auth_username_invalid` | 400 |
| A5 | Non-empty password sent, resulting username empty (R6a) | `basic_auth_username_required` | 400 |
| A6 | Non-empty password < 8 runes | `basic_auth_password_too_short` | 400 |
| A7 | Non-empty password > 72 bytes | `basic_auth_password_too_long` | 400 |
| A8 | Update: API key and `keyChangesProtectedHostFields` true (runs after apply, so it sees the new hash) | `403` from `RefuseAPIKeyCaller` | 403 |

A4-A7 happen inside `services.ApplyBasicAuthInput` (3.4.1); A1-A3 and A8 in the handler.

**Phase B: service, `checkBasicAuth` inside `checkHostWrite`** (authoritative; also covers imports):

| # | Rule | Error code (HTTP 400) | English message |
| --- | ------ | ------------------------ | ----------------- |
| B1 | Username non-empty and invalid | `basic_auth_username_invalid` | "The username can use letters, numbers and symbols, but no spaces, colons or braces, and at most 64 characters." |
| B2 | Hash non-empty and username empty (R6b), or enabled and username empty | `basic_auth_username_required` | "Enter a username for the password prompt." |
| B3 | Hash non-empty and `!models.ValidBasicAuthPasswordHash` | `basic_auth_password_required` | "Enter a password for the password prompt." (the stored hash is unusable; a new password replaces it) |
| B4 | Enabled and hash empty | `basic_auth_password_required` | same |
| B5 | `basic_auth_enabled && forward_auth_enabled` | `basic_auth_forward_auth_conflict` | "Choose either the password prompt or Charon sign-in for this host, not both." |
| B6 | Enabled and host or any location upstream is Charon itself | `basic_auth_self_upstream` | "The password prompt cannot protect Charon itself. Charon has its own sign-in." |

Phase A messages for A4-A7: A6 "The password must be at least 8 characters."; A7 "The password is too long. Use at
most 72 bytes (fewer if it has accents or emoji)."; A4 and A5 reuse the B1/B2 text.

Username charset: printable ASCII `0x21-0x7E`, excluding `:` (forbidden in Basic credentials by RFC 7617), `{` and
`}` (Caddy placeholder syntax, 2.6). 1-64 characters. ASCII-only keeps behavior identical across browsers, which
disagree on the encoding of non-ASCII Basic credentials. The password charset is unrestricted (any UTF-8); only length
is checked. bcrypt (~50-100 ms) never runs while holding `WithWriteLock`.

#### 3.3.4 Error response shape

```json
{ "error": "The password must be at least 8 characters.", "error_code": "basic_auth_password_too_short" }
```

The message never contains the submitted value.

### 3.4 Component Design: Backend

#### 3.4.1 Service: `backend/internal/services/proxyhost_basic_auth.go` (new)

```go
// BasicAuthRefusedError is a coded refusal of a host's basic-auth gate settings. The handler answers 400 with Code as
// error_code. Message never contains the submitted password or username.
type BasicAuthRefusedError struct{ Code, Message string }
func (e *BasicAuthRefusedError) Error() string

const (
    BasicAuthRefusedUsernameRequired    = "basic_auth_username_required"
    BasicAuthRefusedUsernameInvalid     = "basic_auth_username_invalid"
    BasicAuthRefusedPasswordRequired    = "basic_auth_password_required"
    BasicAuthRefusedPasswordTooShort    = "basic_auth_password_too_short"
    BasicAuthRefusedPasswordTooLong     = "basic_auth_password_too_long"
    BasicAuthRefusedForwardAuthConflict = "basic_auth_forward_auth_conflict"
    BasicAuthRefusedSelfUpstream        = "basic_auth_self_upstream"
)

// BasicAuthInput is what a request asked for. Username nil means "not sent" (Update keeps the stored one).
// Password "" means "keep the stored hash".
type BasicAuthInput struct {
    Username *string
    Password string
}

// ApplyBasicAuthInput applies a request's gate input to host in a fixed order, before the write lock:
//  1. Username (when sent): trim; "" clears username and hash (R6); otherwise models.ValidBasicAuthUsername or
//     basic_auth_username_invalid.
//  2. Password (when non-empty): refused with basic_auth_username_required when host.BasicAuthUsername is now empty
//     (R6a); length checks; host.SetBasicAuthPassword.
// It does not touch BasicAuthEnabled. Nothing is hashed when any earlier step fails.
func ApplyBasicAuthInput(host *models.ProxyHost, in BasicAuthInput) error

// checkBasicAuth validates the gate state of host inside checkHostWrite (Phase B of 3.3.3). It runs for every
// write, so imports and restores that go through the service are checked too. A disabled gate with no hash and a
// valid or empty username always passes.
func (s *ProxyHostService) checkBasicAuth(host *models.ProxyHost) error
```

There is **no** service-level username validator: `ApplyBasicAuthInput` and `checkBasicAuth` call
`models.ValidBasicAuthUsername` / `models.ValidBasicAuthPasswordHash` directly. The rule lives in `models` only.

Wiring in `proxyhost_service.go` / `forward_auth_service.go`:

- `checkHostWrite` calls `s.checkBasicAuth(host)` right after `s.gateway().CheckHostWrite(...)` (`:201`).
- **DRY refactor (self-upstream):** extract the two loops at `forward_auth_service.go:274-281` into
  `func (s *ForwardAuthService) targetsSelf(host *models.ProxyHost) bool` (host target or any location target).
  `CheckHostWrite` and `checkBasicAuth` both call it, so basic auth checks custom locations too (suggestion 5 adopted;
  no known limitation remains). Existing forward-auth self-upstream tests must pass unchanged.
- `createChecked` and `updateChecked` call `host.RefreshBasicAuthState()` after the write so the in-memory host the
  handler serializes reports the real state, overriding any client-supplied `basic_auth_password_set`.

#### 3.4.2 Handler: `backend/internal/api/handlers/proxy_host_basic_auth.go` (new) + `proxy_host_handler.go`

```go
// extractBasicAuthPassword removes basic_auth_password from payload and returns it. It always deletes the key, even
// when the value has the wrong type, so no later step (marshal round-trip, requestKeys, error paths, logs) can carry
// the plaintext. sent is false for an absent key or JSON null. err is non-nil for any other non-string value.
func extractBasicAuthPassword(payload map[string]any) (password string, sent bool, err error)

// basicAuthUsernameInput reads basic_auth_username from an Update payload. username is nil when the key is absent;
// err is non-nil when the value is not a string.
func basicAuthUsernameInput(payload map[string]any) (username *string, err error)

// createCarriesBasicAuth reports whether a Create asks for a gate: enabled, a non-empty username, or a non-empty
// password. Default values are not a gate setting.
func createCarriesBasicAuth(host *models.ProxyHost, passwordSent bool, password string) bool

// respondBasicAuthRefused answers a *services.BasicAuthRefusedError with respondCoded(400). It reports whether it
// answered. Lives in permission_helpers.go next to respondForwardAuthRefused.
func respondBasicAuthRefused(c *gin.Context, err error) bool
```

**Create** (exact order):

1. Existing UUID-reference resolution.
2. `pw, pwSent, err := extractBasicAuthPassword(payload)`; on `err` → 400 (A1). **Must run before**
   `json.Marshal(payload)` at `:591`.
3. Existing marshal/unmarshal round-trip (`:591-600`). `basic_auth_enabled` / `basic_auth_username` type mismatches
   fail here with the existing `respondInvalidRequest` 400 (A2). `basic_auth_password_set` from the client is
   unmarshalled but later overwritten by `RefreshBasicAuthState`.
4. Existing AdvancedConfig API-key gate, then **new**: `if createCarriesBasicAuth(&host, pwSent, pw) &&
   middleware.RefuseAPIKeyCaller(c) { return }` (A3, before any hashing).
5. `services.ApplyBasicAuthInput(&host, services.BasicAuthInput{Username: &host.BasicAuthUsername, Password: pw})`;
   on error → `respondHostWriteError` (coded 400). (Username "" on Create just clears an empty hash.)
6. Existing `CreateAsSnapshot` → `checkBasicAuth` (Phase B).

**Update** (exact order):

1. At the top of payload handling (right after binding, before any field is read): `extractBasicAuthPassword`
   (A1). Then `basicAuthUsernameInput` (A2) and the strict `basic_auth_enabled` bool check (A2).
2. After `forward_auth_enabled` (`:770-773`): `host.BasicAuthEnabled = v` when sent;
   `services.ApplyBasicAuthInput(host, services.BasicAuthInput{Username: username, Password: pw})`.
3. `keyChangesProtectedHostFields(&stored, host)` (`:873`) now also compares `ForwardAuthEnabled`,
   `BasicAuthEnabled`, `BasicAuthUsername`, `BasicAuthPasswordHash` (A8). Doc comment rewritten to: "reports whether
   an update changes raw Caddy configuration or any sign-in or access-control setting of a host (access list,
   security header profile, Charon sign-in, password prompt)". So that an API key never makes the server run
   bcrypt, step 2 is preceded by a cheap pre-check whose condition is the **value**, not `sent`:
   `if pw != "" && middleware.RefuseAPIKeyCaller(c) { return }`, before `ApplyBasicAuthInput`. (`sent` is true for
   any non-null string, including `""`; an API key that re-sends `basic_auth_password: ""` is the keep-current-password
   no-op of R4 and must pass.) A non-empty password always changes the hash (fresh salt), so this pre-check refuses
   exactly what A8 would refuse later.
4. Existing `UpdateAsSnapshot` → `checkBasicAuth` (Phase B).

**Other wiring:**

- `respondHostWriteError` (`permission_helpers.go:99`) gets `respondBasicAuthRefused` next to
  `respondForwardAuthRefused`, using `errors.As(err, &refused)` with `var refused *services.BasicAuthRefusedError`.
- `ProxyHostResponse` / `NewProxyHostResponse` add the three read fields (3.3.2).
- **Duplicate:** no code change. The route is `CredentialSessionOnly` (`credential_routes.go:120`); a session caller
  (admin, or a user with permission on the source host, who could edit the gate anyway) gets a copy that carries the
  gate and hash. Tests pin both facts (Phase 4, backend unit tests, `handlers/proxy_host_basic_auth_test.go`).
- **Bulk endpoints** (`bulk-update-acl`, `-group`, `-security-headers`) never touch gate fields; no change.
- No change to `proxyHostRedactedFields`: the hash is excluded by `json:"-"` at the type level, which covers every
  serializer (lists, details, duplicates, bulk responses, and the admin path where `jsonForRole` returns the value
  unchanged).
- Forward-auth on **Create** by an API key stays allowed: enabling a protection is not a weakening, matching how
  `access_list_id` is treated on Create today. Only Update (where a key could switch protection off) is gated.

#### 3.4.3 Caddy generation: `backend/internal/caddy/basic_auth.go` (new)

```go
const (
    stageBasicAuth = "basic_auth"   // added to stage_marks.go const block
    basicAuthRealm = "Restricted"   // constant: never derived from user text
    // ReasonBasicAuthUnusable (enforcement_report.go) means a password-prompt host had no usable stored
    // credentials, so it fails closed with a 503.
)

// basicAuthHandlers returns the gate handlers of a host and whether the gate was built: the stage mark, Caddy's
// http_basic authentication handler with the stored bcrypt hash, and removal of the Authorization header. It returns
// nil, false when the gate is off. A host whose gate is on but whose credentials fail
// host.BasicAuthCredentialsUsable() gets the stage mark and the fail-closed handler instead (R9).
func basicAuthHandlers(host *models.ProxyHost) (handlers []Handler, built bool)

// basicAuthUnavailableHandler answers 503 for a gate host with unusable stored credentials.
func basicAuthUnavailableHandler() Handler
```

Emitted JSON for an enabled host:

```json
[
  { "handler": "vars", "charon_stage": "basic_auth" },
  {
    "handler": "authentication",
    "providers": {
      "http_basic": {
        "accounts": [ { "username": "alice", "password": "$2a$10$N9qo8uLOickgx2ZMRZoMye..." } ],
        "hash": { "algorithm": "bcrypt" },
        "realm": "Restricted",
        "hash_cache": {}
      }
    }
  },
  { "handler": "headers", "request": { "delete": ["Authorization"] } }
]
```

**Placement** (`config.go`, after the ACL block at `:685`, before security headers):

```go
if host.BasicAuthEnabled {
    baHandlers, built := basicAuthHandlers(&host)
    reason := ""
    if !built {
        reason = ReasonBasicAuthUnusable
    }
    report.BasicAuth.record(built, reason) // record keeps only the first reason; no new helper needed
    securityHandlers = append(securityHandlers, baHandlers...)
}
```

`EnforcementReport` gains `BasicAuth ModuleEnforcement` (suggestion 3 adopted). It is passive data only: no new UI,
banner or notification in this PR (project convention: passive info, no nudges). The warn log of 3.4.4 accompanies a
fail-closed host.

Consequences, all intended:

- Runs after address blocks, CrowdSec, WAF, rate limit and ACL, so rate limiting throttles password guessing when
  enabled, and blocked IPs never reach the bcrypt compare.
- Runs after `headerHandlers`, so 401 responses still carry the host's security headers.
- Lives in `prefixHandlers`, so it applies to the main route **and every custom location route** of the host.
- Not on the **recovery route**, which omits `securityHandlers` by design (R13).
- Independent of Cerberus / global security toggles: it is appended whenever the host's switch is on.
- **Both gates on (R10a, suggestion 2 adopted):** the generator does not special-case it. Basic auth sits in
  `prefixHandlers`, forward auth in `handlers` after `block_exploits`; the visitor must pass both. The forward-auth
  cookie is a cookie, not `Authorization`, so stripping `Authorization` does not break it. Pinned by a unit test.

**DRY refactor**: introduce `requestHeaderRemoval(names ...string) Handler` in `basic_auth.go` and rewrite
`identityHeaderRemoval()` as `requestHeaderRemoval(forwardAuthIdentityHeaders...)`. Existing forward-auth tests must
still pass unchanged.

**Recovery-route comment fix (F2)** (`config.go:819-820`): the comment says the recovery route carries "the advanced
configuration marks and the upstream mark only", but it carries all of `handlers` (block exploits, forward-auth when
built, advanced handlers). Correct the comment (no behavior change).

#### 3.4.4 Fail-closed behavior

| Stored state | Generated handlers | Report |
| -------------- | -------------------- | -------- |
| `enabled = false` | none | not counted |
| `enabled = true`, `host.BasicAuthCredentialsUsable()` | mark + authentication + header removal | eligible, protected |
| `enabled = true`, anything else | mark + `static_response` 503 "This site is temporarily unavailable." + warn log naming the host UUID only | eligible, not protected, `ReasonBasicAuthUnusable` |

#### 3.4.5 Logging

- No log line may contain `basic_auth_password`, the hash, or the username at info level or above. The warn log of
  3.4.4 names only `host.UUID`. Import warnings (3.8) never contain the hash.
- Security log classification needs no change (401 is already `source: "auth"`). `charon_stage = "basic_auth"` is
  stored in `SecurityLogEntry.Stage` for the 401s, which lets the UI/filters tell gate failures from upstream 401s.
  `blockKindForStage` is intentionally **not** extended: a 401 challenge is not a block (the LogWatcher only counts
  403/429 as blocks anyway).

### 3.5 Component Design: Frontend

#### 3.5.1 Types: `frontend/src/api/proxyHosts.ts`

```ts
export interface ProxyHost {
  // ...existing
  basic_auth_enabled?: boolean;
  basic_auth_username?: string;
  /** Read-only. True when a password hash is stored; the password itself is never returned. */
  basic_auth_password_set?: boolean;
  /** Write-only. Sent only when the user typed a new password; never present in responses. */
  basic_auth_password?: string;
}
```

#### 3.5.2 Component: `frontend/src/components/ProxyHostBasicAuthSection.tsx` (new)

Extracted to keep `ProxyHostForm.tsx` from growing (it is already ~2,000 lines).

```ts
export interface ProxyHostBasicAuthSectionProps {
  enabled: boolean
  username: string
  password: string                 // local form state only
  passwordSet: boolean             // from the loaded host
  forwardAuthEnabled: boolean      // disables the toggle with a hint when true
  sslForced: boolean               // shows a passive "sent unencrypted without HTTPS" note when false
  onEnabledChange: (enabled: boolean) => void
  onUsernameChange: (username: string) => void
  onPasswordChange: (password: string) => void
}
```

Behavior:

- Checkbox `data-testid="basic-auth-toggle"`, label "Require a password" with the same `CircleHelp` tooltip pattern
  as the neighbors. Disabled with an inline note while forward auth is on; the forward-auth toggle gets the mirror
  treatment (disabled with a note while basic auth is on).
- When enabled, reveal:
  - Username input `id="basic-auth-username"`, `autoComplete="off"`, `maxLength={64}`.
  - Password input `id="basic-auth-password"`, `type="password"` with a show/hide button (`aria-label` translated),
    `autoComplete="new-password"`. Placeholder: "Leave blank to keep the current password" when `passwordSet`,
    otherwise "At least 8 characters".
  - Client-side inline errors mirroring 3.3.3 (length in runes / UTF-8 bytes via `TextEncoder`, username charset,
    password typed while username empty). Server errors remain authoritative.
  - Passive notes (no banners, no nudges): when `!sslForced`, "Without HTTPS, the password is sent unencrypted.";
    always, "Apps or mobile clients that send their own login header may not work behind this prompt."
- Placed directly after the forward-auth block (`ProxyHostForm.tsx:1683-1713`).

#### 3.5.3 Form wiring: `frontend/src/components/ProxyHostForm.tsx`

- `buildInitialFormData`: `basic_auth_enabled: host?.basic_auth_enabled ?? false`,
  `basic_auth_username: host?.basic_auth_username ?? ''`. Password is a separate `useState('')`; it is **never**
  seeded from the host.
- `handleSubmit`: build `submitPayload` with `basic_auth_password` only when the password state is non-empty; always
  delete `basic_auth_password_set` from the payload. Client validation runs before `setLoading(true)`; on failure,
  focus the offending input and return.
- Error mapping in the catch: `permissionsErrorMessage ?? forwardAuthHostErrorMessage ?? basicAuthHostErrorMessage ??
  connectionTestErrorMessage`.
- `ProtectionField` / `missingProtectionKeys`: add `basicAuth` to the **missing-protection warning** for path hosts
  (`main.basic_auth_enabled && !form.basic_auth_enabled`), but do **not** add it to the create-time prefill: the path
  host cannot inherit the main host's hash, and prefilling `enabled` without a password would always fail validation.
- Duplicate flow: the editor opened on a copy shows `passwordSet = true` (the copy carries the hash), so "leave blank
  to keep" works there too.

#### 3.5.4 Error messages: `frontend/src/api/errorBody.ts`

Scope, stated exactly: the new helper replaces the lookup body of the maps that already have the
**`Record<code, i18nKey>` + `t(map[code])` shape**, and only those: `FORWARD_AUTH_HOST_CODE_KEYS`
(`forwardAuthHostErrorMessage`, `:364-367`), the new `BASIC_AUTH_HOST_CODE_KEYS`, and the plain path of
`FORWARD_AUTH_SETTINGS_CODE_KEYS` (`forwardAuthSettingsErrorMessage`, `:350-357`, which keeps its one interpolated
special case before falling back to the helper). The other maps (`CROWDSEC_*`, `WAF_*`, `ACCESS_LIST_*`,
`REDIRECTION_*`, `SETUP_*`, `TRUSTED_PROXY_*`, `PERMISSIONS_*`, `CONNECTION_TEST_*`, `HOST_ICON_LINK_*`) have
different bodies (fallback strings, interpolation, bespoke key derivation) and are **not** touched in this PR;
converting them is a separate refactor that would widen the diff without serving this feature.

```ts
/** Translated text for an error whose error_code is a key of keys, or null for any other error. */
function codedErrorMessage<K extends string>(err: unknown, t: TFunction, keys: Readonly<Record<K, string>>): string | null

const BASIC_AUTH_HOST_CODE_KEYS = {
  basic_auth_username_required: 'proxyHosts.basicAuth.errors.usernameRequired',
  basic_auth_username_invalid: 'proxyHosts.basicAuth.errors.usernameInvalid',
  basic_auth_password_required: 'proxyHosts.basicAuth.errors.passwordRequired',
  basic_auth_password_too_short: 'proxyHosts.basicAuth.errors.passwordTooShort',
  basic_auth_password_too_long: 'proxyHosts.basicAuth.errors.passwordTooLong',
  basic_auth_forward_auth_conflict: 'proxyHosts.basicAuth.errors.forwardAuthConflict',
  basic_auth_self_upstream: 'proxyHosts.basicAuth.errors.selfUpstream',
} as const;

export function basicAuthHostErrorMessage(err: unknown, t: TFunction): string | null
```

#### 3.5.5 i18n

New keys under `proxyHosts.basicAuth.*` (`toggleLabel`, `toggleHelp`, `username`, `password`, `passwordPlaceholderNew`,
`passwordPlaceholderKeep`, `showPassword`, `hidePassword`, `httpWarning`, `clientHeaderNote`, `forwardAuthExclusive`,
`errors.*` x7) and `proxyHosts.pathPrefix.protection.basicAuth`, plus `proxyHosts.forwardAuth.basicAuthExclusive`
for the mirrored note. Added to **all 28** locale files with real translations; English is the source of truth.
Import warnings (3.8) are English backend strings, like the existing `rewrite` / `file_server` warnings.

### 3.6 Data Flow

```text
Editor (ProxyHostForm)                         Backend                                      Caddy
──────────────────────                         ───────                                      ─────
PUT /proxy-hosts/:uuid
{basic_auth_enabled:true,
 basic_auth_username:"alice",
 basic_auth_password:"s3cret-pass"}  ───────►  Update handler
                                               ├─ extractBasicAuthPassword (delete plaintext from payload; type check)
                                               ├─ basicAuthUsernameInput / enabled bool check (type checks)
                                               ├─ API key + password sent → 403 (no hashing)
                                               ├─ ApplyBasicAuthInput: username (trim, validate) → password
                                               │     (username non-empty, length, bcrypt via models.HashPassword)
                                               ├─ keyChangesProtectedHostFields (API key → 403)
                                               ├─ UpdateAsSnapshot → checkHostWrite → checkBasicAuth (Phase B)
                                               ├─ write row (hash persisted), RefreshBasicAuthState
                                               ├─ applyOrRestore → GenerateConfig
                                               │     securityHandlers += [mark, authentication, del Authorization]
                                               │                                          ──────► POST /load
                                               └─ 200 {…, basic_auth_enabled:true,
                                                       basic_auth_username:"alice",
                                                       basic_auth_password_set:true}
Visitor ──── GET https://staging.example.com ─────────────────────────────────────────────► 401 + WWW-Authenticate
Visitor ──── GET (Authorization: Basic alice:…) ──────────────────────────────────────────► bcrypt OK (cached)
                                                                                            → strip Authorization
                                                                                            → reverse_proxy upstream
```

Duplicate: session-only route. `cloneForDuplicate` value-copies `BasicAuthEnabled`, `BasicAuthUsername`,
`BasicAuthPasswordHash`, so the (disabled) copy keeps the same gate. This is the safe default (a copy never silently
loses protection), needs no code change, and gets a test.

Backup/restore: the SQLite backup carries the hash; restore brings it back. No change.

Import: see 3.8.

### 3.7 Error Handling and Edge Cases

| Case | Behavior |
| ------ | ---------- |
| Enable with username but no password on a host that never had one | 400 `basic_auth_password_required` |
| Edit an enabled host, password left blank | Hash kept; gate unchanged |
| Change only the username, password blank | Username changes, hash kept (new pair = new username + old password) |
| Clear the username (`""`) while disabled, no password | Username and hash cleared; `basic_auth_password_set` becomes false |
| `{"basic_auth_username":"", "basic_auth_password":"newpass123"}` (any enabled state) | 400 `basic_auth_username_required` (A5); nothing hashed; stored row unchanged |
| Username absent, stored username empty, password sent (e.g. a host that never had a gate) | 400 `basic_auth_username_required` (A5) |
| Stored row with hash but empty username (manual DB edit), any save | 400 `basic_auth_username_required` (B2) until a username is set or the hash is cleared |
| Disable the gate | Username and hash kept (R14); Caddy emits no auth handler |
| Password of 8 emoji (32 bytes) | Accepted (8 runes, 32 bytes) |
| Password of 73 ASCII bytes | 400 `basic_auth_password_too_long` |
| Username `"bob:x"`, `"{env.X}"`, `"a b"`, 65 chars | 400 `basic_auth_username_invalid` |
| Client sends `basic_auth_password_set: true` with no password | Ignored; recomputed from the hash |
| Client sends `basic_auth_password_hash` | Ignored (`json:"-"`, never unmarshalled) |
| `basic_auth_password: 123` (number) | 400 "basic_auth_password must be a string"; key already removed from payload |
| `basic_auth_password: null` | Treated as not sent (keep hash) |
| Update `basic_auth_enabled: "yes"` | 400 "basic_auth_enabled must be a boolean" |
| Forward auth + basic auth | 400 `basic_auth_forward_auth_conflict` |
| Stored row with both gates on (legacy) | Both gates emitted (R10a); next save is refused until one is turned off |
| Upstream or a custom location upstream is Charon itself | 400 `basic_auth_self_upstream` |
| API key Create with `basic_auth_enabled: true` or a username/password | 403 (A3), nothing hashed |
| API key Create with `basic_auth_enabled: false`, `basic_auth_username: ""` | Allowed (defaults) |
| API key Update changing any gate field or `forward_auth_enabled` | 403 via `middleware.RefuseAPIKeyCaller` |
| API key Update re-sending unchanged gate values / unchanged `forward_auth_enabled` | Allowed (not a change) |
| API key Update with `basic_auth_password: ""` plus unrelated changes (e.g. a new `name`) | Allowed: `""` is the keep-current-password no-op (R4); the pre-check tests `pw != ""`, not `sent`; hash unchanged |
| API key `POST /:uuid/duplicate` | 403 `session_required` (route is session-only) |
| DB row enabled but empty or invalid hash (manual edit) | Host route answers 503; config still loads for other hosts; counted in report |
| Path-prefixed host with the gate | Gate applies to that path route only; main host unaffected; form warns when the main host has a gate and the path host does not |
| Host with custom locations | Gate applies to every location route (shared `prefixHandlers`) |
| CORS preflight `OPTIONS` without credentials | 401 (standard Basic-auth behavior; documented) |
| Uptime monitor for a gated host | 401 counts as "up" (existing `uptime_check.go:149`) |
| Caddy apply fails | Existing `applyOrRestore` restores the previous row, including the previous hash |
| Import cases | See 3.8.3 |

### 3.8 Caddyfile import of `basic_auth` (#2258)

#### 3.8.1 Parsing

Changes in `backend/internal/caddy/importer.go` plus a new `backend/internal/caddy/importer_basic_auth.go`:

```go
// importedBasicAuth is what a site's authentication handlers map to.
type importedBasicAuth struct {
    Username     string
    PasswordHash string
}

// findBasicAuth walks the whole handle tree of a site route (every subroute route, not only the first one, and
// nested subroutes) and looks at every "authentication" handler. It returns the mapping when there is exactly one
// mappable handler, and the warnings for anything it could not map. It never returns both.
func findBasicAuth(handle []*CaddyHandler) (auth *importedBasicAuth, warnings []string)

// importedBasicAuthHash returns a bcrypt hash usable by Charon from an http_basic account password: a "$..." value
// as-is; any other value base64-decoded (Caddy's legacy encoded-hash form). ok is false unless the result passes
// models.ValidBasicAuthPasswordHash.
func importedBasicAuthHash(password string) (hash string, ok bool)
```

`CaddyHandler` gains `Providers map[string]any \`json:"providers,omitempty"\``, and the existing subroute flattening in
`extractHandlers` is **not** changed (its first-route-only reverse-proxy discovery is a separate, pre-existing
limitation, #2261, deferred). `findBasicAuth` does its own full walk over the raw `route.Handle` and the subroute `routes`
(including each nested route's `match`), so it sees auth handlers wherever the adapter put them.

Mapping rules (all must hold, otherwise warn and map nothing):

| Check | Warning text when it fails (host-scoped, English, never contains the hash) |
| ------- | ---------------------------------------------------------------------------- |
| Exactly one `authentication` handler in the site | "Several password prompts found; none was imported. Set one up on the host after import." |
| It is in a route without `match` (applies to the whole site) | "A password prompt on only some paths is not supported; it was not imported. The whole site is unprotected until you set one up." |
| Its only provider is `http_basic` | "This sign-in method is not supported and was not imported." |
| `hash.algorithm` is absent or `bcrypt` | "Passwords hashed with `<algorithm>` are not supported; the password prompt was not imported." (algorithm name is a Caddy keyword, not secret) |
| Exactly one account | "A password prompt with several accounts was not imported. Charon supports one username per host." |
| `models.ValidBasicAuthUsername(username)` | "The password prompt's username is not supported (no spaces, colons or braces, at most 64 characters); it was not imported." |
| `importedBasicAuthHash(password)` ok | "The password prompt's password could not be read; it was not imported." |

A custom `realm` is not kept (Charon uses the constant `Restricted`); mapping still succeeds and adds the info warning
"The password prompt's custom realm name was replaced with the default."

**Plaintext in the directive:** Caddy never accepts a plaintext password in `basic_auth` (2.6): a value that does not
start with `$` is the legacy base64-encoded hash. The importer therefore decodes it and accepts it only if it is a
bcrypt hash; it **never** hashes such a value as if it were a password. Doing so would set a password nobody knows
(the base64 text) and lock every visitor out, or worse, create a guessable one. The coordinator's suggested
"hash it like the API does" path is deliberately not implemented for this reason; the warning path covers it.

#### 3.8.2 Carrying the result to Commit

`ParsedHost` gains:

```go
BasicAuthEnabled  bool   `json:"basic_auth_enabled,omitempty"`
BasicAuthUsername string `json:"basic_auth_username,omitempty"`
// BasicAuthPasswordHash must survive ImportSession.ParsedData (stored JSON, re-read at Commit), so it has a JSON
// name. Every response that includes "preview" strips it through previewJSON (below).
BasicAuthPasswordHash string `json:"basic_auth_password_hash,omitempty"`
```

- `ImportResult.ForPreview() ImportResult` (in `caddy/importer_basic_auth.go`) returns a copy with
  `BasicAuthPasswordHash` blanked on every host; the stored `ParsedData` keeps the hash.
- **Chosen approach: one helper for every preview response.** New in `import_handler.go`:

  ```go
  // previewJSON is the only value any import response may put under "preview". It strips per-host secrets
  // (ImportResult.ForPreview) so no branch, present or future, can return the stored basic-auth hash.
  func previewJSON(result *caddy.ImportResult) caddy.ImportResult
  ```

  **Every response that includes `preview`** uses it. Today that is seven sites in `import_handler.go`: `:204`
  (`GetPreview`, DB session), `:258` (`GetPreview`, transient mount), `:378` (`Upload`, file_server-only 400 with
  preview + warning), `:384` (`Upload`, no-sites 400), `:417` (`Upload`, success), `:576` (`UploadMulti`,
  file_server-only 400), `:651` (`UploadMulti`, success). Each `"preview": result` / `"preview": transient` becomes
  `"preview": previewJSON(result)` (nil-safe). A handler test asserts no `basic_auth_password_hash` key on the success
  path, on the `GetPreview` session path, and specifically on the **file_server-only 400 path** (`:378`; the
  Caddyfile has a `basic_auth` site plus a `file_server`-only site).
- The frontend preview type is `{ domain_names: string; [key: string]: unknown }`, so the two new non-secret fields
  need no frontend change.
- `ConvertToProxyHosts` copies the three fields onto `models.ProxyHost`. NPM and JSON paths never set them, so they
  are unaffected.
- `ImportHandler.Commit` → `CreateImported` / `UpdateImported` → `checkHostWrite` → `checkBasicAuth` re-validates the
  imported state (B1-B6). A host refused there (e.g. self-upstream, or forward auth already on for an `overwrite`)
  shows up in the existing per-host commit `errors` list; other hosts still import.
- On `overwrite`, `UpdateImported` writes a fresh struct over the existing host (today's semantics for every field),
  so an imported site with no `basic_auth` turns an existing gate off, as it does for other flags. This PR keeps those
  semantics (changing `overwrite` to merge would be a separate behavior change); the preview lists the host as an
  overwrite and `docs/features/caddyfile-import.md` states that overwrite replaces the password prompt too.

`ParsedHost.RawJSON` keeps echoing the adapted route (including any hash) in the preview, as it does today; that
pre-existing exposure is tracked as #2260 (deferred) and not widened by this PR.

#### 3.8.3 Import edge cases

| Imported site | Result |
| --------------- | -------- |
| `basic_auth { alice $2a$14$... }` + `reverse_proxy app:80` | Host imported with gate on, username `alice`, hash verbatim |
| `basic_auth bcrypt "My realm" { alice $2a$... }` | Gate imported; info warning about the realm |
| `basic_auth { alice JDJhJDE0JC4uLg== }` (base64 of a bcrypt hash) | Decoded; gate imported |
| `basic_auth { alice notahash }` | Warning; no gate fields set |
| `basic_auth argon2id { ... }` | Warning; no gate fields set |
| Two accounts | Warning; no gate fields set |
| `basic_auth /admin/* { ... }` | Warning (path-scoped); no gate fields set |
| bcrypt cost above 14 | Warning (password could not be read); no gate fields set |
| Username `bob smith` or `{env.U}` | Warning; no gate fields set |
| Site with forward auth already on in Charon, `overwrite` with `basic_auth` | Commit error for that host: `basic_auth_forward_auth_conflict` |

### 3.9 Documentation

Commit 9 updates:

- `docs/features/basic-auth.md` (new, novice-facing): what it is, when to use it vs. Charon sign-in vs. access lists,
  how to turn it on, HTTPS note, apps that send their own login header, how to change/remove the password, API keys
  cannot set or change it.
- `docs/features.md`: short entry linking to it.
- `docs-site/zensical.toml`: add `features/basic-auth.md` to the **Security** nav group (the sync fails otherwise).
- `docs/api.md`:
  - Proxy host field list (~`:1386`, "Optional Fields"): add `basic_auth_enabled` (default `false`),
    `basic_auth_username` (default `""`; `""` on update also clears the stored password), `basic_auth_password`
    (write-only; absent/empty keeps the stored password; 8 characters to 72 bytes), and a note that responses carry
    the read-only `basic_auth_password_set` flag and never the password or its hash; list the seven `error_code`s.
  - API-key session-only list (~`:68`): extend the "Change a host's access control or headers" bullet to "set or
    change the access list, security header profile, Charon sign-in requirement or password prompt of a proxy host,
    or create a host with a password prompt".
- `ARCHITECTURE.md`:
  - Stage marks paragraph (~`:1224`): add `basic_auth` to the list of marks, stating it is **not** a block stage (its
    401 challenges are never counted as blocks).
  - API Keys "Non-table checks" sentence (~`:1171`): "a proxy host refuses key changes to its raw advanced
    configuration, access list, security header profile, Charon sign-in requirement and password prompt, and key
    creates that set a password prompt".
  - New subsection "Per-Host Basic Auth" after "Sign-In Gateway" (~`:1281`, before "Emergency Break-Glass Protocol"):
    storage (bcrypt via `models.HashPassword`, `json:"-"`, computed `basic_auth_password_set`), pipeline position
    (last security pre-handler, before `BlockExploits`), `Authorization` stripping, fail-closed 503 + enforcement
    report count, recovery-route exclusion, mutual exclusion with the gateway, API-key rules, Caddyfile import mapping.
    Also add the basic-auth stage to the per-route pipeline order list in "Sign-In Gateway" step 2.
- `docs/features/forward-auth.md` "Limitations": one bullet, "**Not together with a password prompt.** A host can use
  Charon sign-in or a simple password prompt (see Per-host password), not both."
- `docs/features/caddyfile-import.md`: `basic_auth` support, the warning cases, and the `overwrite` behavior.

No new env vars, no Dockerfile change, no `.gitignore` / `.dockerignore` / `.codecov.yml` change (new files live in
already-covered directories).

---

## 4. Implementation Plan

### Phase 1: Playwright tests (spec behavior, `test.fixme`)

New file `tests/core/proxy-host-basic-auth.spec.ts` (runs under `--project=firefox`). Same structure as
`tests/core/proxy-host-forward-auth.spec.ts`: fixtures under `ba-<timestamp>.example.test`, upstream
`upstream-headers:8080`, traffic through `caddyProxyOrigin(page)` with an explicit `Host` header, `maxRedirects: 0`.
Serial describe; hosts deleted in `afterAll`.

| # | Scenario | Assertions |
| --- | ---------- | ------------ |
| E1 | Novice flow: open the host form, tick **Require a password**, enter username + password, save | Toast success; `GET /api/v1/proxy-hosts/:uuid` has `basic_auth_enabled: true`, the username, `basic_auth_password_set: true`; **no key starting with `basic_auth_password` other than `basic_auth_password_set`** in that body, in the `GET /api/v1/proxy-hosts` list entry, and in the same detail fetched as a non-admin user with host permission (created through the API in `beforeAll`, same helper as the permissions specs); none of the three bodies contains the typed password |
| E2 | Request without credentials | 401, `WWW-Authenticate` starts with `Basic realm="Restricted"` |
| E3 | Wrong password | 401 |
| E4 | Correct credentials | 200 from the echo upstream; echoed headers contain **no** `HTTP_AUTHORIZATION` |
| E5 | Edit the host, change only the name, leave password blank | Old credentials still give 200 |
| E6 | Edit the host, set a new password | Old credentials 401, new credentials 200 |
| E7 | Untick **Require a password**, save | No credentials → 200 |
| E8 | Validation: tick, enter a 5-character password, save | Inline error visible, no request sent |
| E9 | Mutual exclusion | Note visible; basic-auth toggle disabled when forward auth is on (skip the forward-auth part if the gateway is not ready, same readiness probe as the forward-auth spec) |
| E10 | Import (#2258): upload a Caddyfile site `ba-import-<ts>.example.test` with `basic_auth { alice <bcrypt of a known password> }` and `reverse_proxy upstream-headers:8080` through the import API, commit | Preview host has `basic_auth_enabled: true` and no `basic_auth_password_hash`; after commit, no credentials → 401, correct credentials → 200 |

All wrapped in `test.fixme` in Commit 2; flipped to `test` in Commit 8. E10 is the authoritative check that the real
`caddy adapt` output matches the importer's expectations.

### Phase 2: Backend

| Task | Files | Complexity |
| ------ | ------- | ------------ |
| B1 Model fields, constants, methods, `AfterFind`, `ValidBasicAuthUsername`, `ValidBasicAuthPasswordHash` | `models/proxy_host.go`, `models/proxy_host_basic_auth.go` (+ `_test.go`) | S |
| B2 Caddy handlers, placement, fail-closed, report count, header-removal refactor, comment fix | `caddy/basic_auth.go` (+ `_test.go`), `caddy/config.go`, `caddy/forward_auth.go`, `caddy/stage_marks.go`, `caddy/enforcement_report.go` | M |
| B3 Service validation + coded error + `ApplyBasicAuthInput` + `targetsSelf` refactor | `services/proxyhost_basic_auth.go` (+ `_test.go`), `services/proxyhost_service.go`, `services/forward_auth_service.go` | M |
| B4 Handler input, partial update, API-key Create/Update gates incl. `forward_auth_enabled`, coded errors, response struct | `handlers/proxy_host_basic_auth.go`, `handlers/proxy_host_handler.go`, `handlers/permission_helpers.go`, `handlers/proxy_host_basic_auth_test.go` | M |
| B5 Importer mapping and warnings, preview redaction | `caddy/importer.go`, `caddy/importer_basic_auth.go` (+ `_test.go`, golden fixture under `caddy/testdata/`), `handlers/import_handler.go` (+ test) | M |

### Phase 3: Frontend

| Task | Files | Complexity |
| ------ | ------- | ------------ |
| F1 Types | `api/proxyHosts.ts` | S |
| F2 `codedErrorMessage` (forward-auth maps + basic-auth map only) | `api/errorBody.ts` (+ tests in `api/__tests__/`) | S |
| F3 Section component | `components/ProxyHostBasicAuthSection.tsx` (+ `components/__tests__/ProxyHostBasicAuthSection.test.tsx`) | M |
| F4 Form wiring, mutual exclusion, missing-protection warning | `components/ProxyHostForm.tsx` (+ `components/__tests__/ProxyHostForm-basic-auth.test.tsx`) | M |
| F5 Locales (28) + parity test | `locales/*/translation.json`, `__tests__/basicAuthLocales.test.ts` | M (volume) |

### Phase 4: Integration and testing

**Backend unit tests**

- `models/proxy_host_basic_auth_test.go`: `SetBasicAuthPassword` produces a hash that `bcrypt.CompareHashAndPassword`
  accepts and that differs from the plaintext; `ClearBasicAuthCredentials`; `BasicAuthCredentialsUsable` truth table;
  `AfterFind` sets `BasicAuthPasswordSet` on read; `json.Marshal(host)` contains `basic_auth_password_set` and never
  the hash string nor a `basic_auth_password_hash` key; `ValidBasicAuthUsername` table (valid, empty, colon, braces,
  space, non-ASCII, 64 vs 65 chars); `ValidBasicAuthPasswordHash` table (`$2a$`/`$2b$`/`$2y$` valid, cost 15 refused,
  `$argon2id$` refused, garbage, empty).
- `services/proxyhost_basic_auth_test.go`: every row of Phase A (A4-A7) and Phase B; apply order: username then
  password; `{username:"", password:"newpass123"}` → `basic_auth_username_required` and the stored hash is unchanged
  byte-for-byte and `HashPassword` was not called (assert via the host's hash field staying equal); password with
  absent username on a host with empty username → same; hash-without-username row → B2; keep-hash on blank password;
  username `""` clears hash; disabled gate keeps credentials; forward-auth conflict; self-upstream on the host target
  **and** on a custom location target; existing forward-auth self-upstream tests unchanged after `targetsSelf`;
  duplicate carries the gate (`cloneForDuplicate`).
- `handlers/proxy_host_basic_auth_test.go`: create with gate → 201, response has the three read fields and no
  secret keys, DB row has a bcrypt hash; update with blank password keeps the hash byte-for-byte; update with new
  password changes it; non-string / `null` password; non-bool enabled and non-string username on Update; each coded
  error → 400 with the right `error_code`; `extractBasicAuthPassword` removes the key even on type error (payload
  inspected after the call); **API key**: Create with enabled / username / password → 403 and no row written; Create
  with defaults → 201; Update changing each gate field → 403; Update changing `forward_auth_enabled` (true→false and
  false→true) → 403; Update re-sending unchanged values → 200; Update with `basic_auth_password: ""` and a new `name` → 200 with the hash unchanged byte-for-byte; Update with a new password → 403 without hashing;
  **Duplicate** by API key → 403 `session_required` (through the real credential middleware); duplicate by session
  copies the hash (DB check) and the response lacks it; admin and non-admin responses both lack the hash; warnings
  path (`NewProxyHostResponse`) includes the read fields; **role redaction helpers** (suggestion 4): call
  `redactForRole` / `redactListForRole` (`permission_helpers.go:139-162`) on a host whose `BasicAuthPasswordHash` is
  set, once with an admin context (item returned unchanged, then marshalled) and once with a non-admin context
  (`redactItem` path), and assert neither encoded output contains the hash or a `basic_auth_password_hash` key; every response body
  never contains the submitted plaintext (`!strings.Contains(body, plaintext)`).
- `caddy/basic_auth_test.go`: disabled → no handlers, not counted; enabled → exact JSON of 3.4.3 (mark,
  authentication with `$2a$` hash, `bcrypt`, realm, `hash_cache`, header removal), report protected; unusable
  credentials (empty hash, empty username, non-bcrypt hash) → 503 handler, report eligible-not-protected with
  `ReasonBasicAuthUnusable`, other hosts still generated; placement after the ACL handler and before
  `block_exploits` in the main route; present on custom location routes; absent from the recovery route of a
  self-upstream host; path-prefixed host gets it on its path route only; **both gates on** → basic-auth handlers in
  the prefix and forward-auth handlers after `block_exploits`, both present. Existing forward-auth tests pass after the
  `requestHeaderRemoval` refactor.
- Config validity: one test that runs the generated config through the package's structural validator
  (`caddy.Validate`, `validator.go:15`). That validator accepts unknown handlers and Caddy is not a Go dependency of
  `backend/`, so it cannot prove Caddy provisions `http_basic`; E2-E4 are the authoritative check. The unit test pins
  the exact JSON against the field names verified in 2.6.
- `caddy/importer_basic_auth_test.go`: golden fixture `caddy/testdata/import_basic_auth_adapted.json` captured from
  the pinned Caddy v2.11.9 binary in the E2E image (`caddy adapt --adapter caddyfile`) for: unscoped single account,
  base64 legacy hash, two accounts, path-scoped, argon2id, custom realm. `ExtractHosts` on each: the mapping case
  populates `BasicAuthEnabled`, `BasicAuthUsername`, `BasicAuthPasswordHash` (equal to the fixture hash), no warning
  except the realm info; each unmappable case adds exactly its warning and sets no gate field; no warning string
  contains the hash; a site without `authentication` gets neither fields nor warnings; existing importer tests pass
  unchanged. `ConvertToProxyHosts` copies the three fields; `ForPreview` blanks only the hash.
- `handlers/import_handler_test.go` (extend): preview JSON has `basic_auth_enabled` and no `basic_auth_password_hash`
  on the `Upload` success path, the `GetPreview` session path, and the **file_server-only 400 path** (`:378`);
  `previewJSON(nil)` is safe;
  commit creates a host with the hash from `ParsedData`; commit of a self-upstream gated site reports a per-host error.

**Frontend unit tests (Vitest)**

- `ProxyHostBasicAuthSection.test.tsx`: fields hidden until toggled; placeholder switches on `passwordSet`;
  show/hide button toggles `type`; inline errors for short/long password, bad username, password with empty
  username; disabled with note when `forwardAuthEnabled`; HTTP warning only when `!sslForced`.
- `ProxyHostForm-basic-auth.test.tsx`: create submits the three fields; edit with blank password omits
  `basic_auth_password`; `basic_auth_password_set` never submitted; server `error_code` mapped to translated text;
  forward-auth toggle disabled while basic auth is on and vice versa; path host shows the `basicAuth` missing
  protection warning and is not prefilled.
- `errorBody` tests: `codedErrorMessage`, `basicAuthHostErrorMessage`, and unchanged behavior of
  `forwardAuthHostErrorMessage` / `forwardAuthSettingsErrorMessage` (including its interpolated case).
- `basicAuthLocales.test.ts`: every new key non-empty in all 28 locales.

**Targeted E2E (local)**: `npx playwright test tests/core/proxy-host-basic-auth.spec.ts --project=firefox`, plus the
regression neighbors `tests/core/proxy-host-forward-auth.spec.ts`, `tests/core/proxy-host-path-prefix.spec.ts` and the
existing Caddyfile import spec(s) under `tests/` that cover `/import/upload` (identified by `grep -rl "import/upload"
tests/`). Full-suite and cross-browser runs are CI-only.

### Phase 5: Documentation and deployment

As listed in 3.9 (Commit 9).

---

## 5. Acceptance Criteria

- [ ] AC1: A host can be created and edited with the gate through the UI and the API, per 3.3.
- [ ] AC2: No proxy host API response (any role, any endpoint returning proxy hosts, including list, detail,
      duplicate, warnings and admin load-error paths) contains the plaintext password, the hash, or a
      `basic_auth_password_hash` key. Import preview responses carry no `basic_auth_password_hash`. Verified by handler
      tests and E1/E10.
- [ ] AC3: Caddy enforces the gate on the main route and all custom-location routes; 401 without/with wrong
      credentials, 200 with correct ones; the upstream never receives `Authorization` (E2-E4).
- [ ] AC4: Blank password on edit keeps the stored hash; a new password replaces it (E5, E6). A password sent with an
      empty resulting username is refused and nothing is hashed.
- [ ] AC5: All seven coded refusals are returned and translated in 28 locales.
- [ ] AC6: Fail-closed 503 for unusable stored credentials; other hosts unaffected; counted in the enforcement report.
- [ ] AC7: `./scripts/scan-gorm-security.sh --check` reports zero CRITICAL/HIGH findings.
- [ ] AC8: This PR does not modify Caddy snapshot writing. It is branched from (or rebased onto) a `development` that
      already contains the separate security fix (§7 F1), and that fix's tests stay green here.
- [ ] AC9: API keys cannot create a host with a gate, change any gate field, change `forward_auth_enabled`, or
      duplicate a host (Phase 4, backend unit tests, `handlers/proxy_host_basic_auth_test.go`).
- [ ] AC10: Importing a Caddyfile with a mappable `basic_auth` block yields a gated host (E10); every unmappable shape
      yields a per-host warning and no gate fields; #2258 closed by the PR.
- [ ] AC11: Definition of Done (CLAUDE.md) passes: targeted E2E, GORM scan, local patch report, CodeQL Go/JS + Trivy
      (this is a `feat`, so run locally), `lefthook run pre-commit`, `make lint-backend`, backend and frontend
      coverage >= 85%, `npm run type-check`, both builds, zero failing tests.
- [ ] AC12: Docs per 3.9 updated (`docs/api.md`, `ARCHITECTURE.md` three places, `forward-auth.md`,
      `caddyfile-import.md`, new `basic-auth.md`, features index, nav); docs site builds with `--strict`.

---

## 6. Risks and Mitigations

| # | Risk | Mitigation |
| --- | ------ | ------------ |
| R1 | bcrypt compare on every request slows protected apps (each asset re-sends credentials) | `hash_cache: {}` in the provider; Caddy caches successful checks in memory (bounded, random eviction). Imported hashes capped at cost 14. |
| R2 | Brute force against the gate | Rate limiting (when enabled) and CrowdSec run before the gate; bcrypt cost 10 slows offline and online guessing; 401s are logged as `source: "auth"` with `charon_stage = basic_auth` so CrowdSec/log review can see them. Documented recommendation to keep Cerberus rate limiting on. |
| R3 | Credentials sent in clear over HTTP | Passive warning in the form when SSL is not forced; doc note. Not blocked: LAN dev setups are a stated use case. |
| R4 | Upstream apps that use `Authorization` themselves (bearer-token APIs, apps with their own Basic auth, mobile clients) break behind the gate | Documented note in the form and docs; Charon itself is refused (R11). |
| R5 | Hash present in Caddy's loaded config and in import session data | bcrypt hashes are designed to be stored at rest; the Caddy admin API is a unix socket / loopback; import sessions are admin-only and swept; preview responses strip the hash through `previewJSON` (the pre-existing `raw_json` echo is tracked as #2260). |
| R6 | Invalid account data fails the whole Caddy load | Validated at write time (API and import); generator re-checks with the same `models` predicates and emits a per-host 503 instead of a bad account (R9). |
| R7 | Conflicts with forward auth semantics | Mutually exclusive at write time and in the UI; a legacy row with both gets both (R10a), never neither. |
| R8 | Future multi-account requirement | API fields are scoped (`basic_auth_*`); a later `basic_auth_accounts` table can be added and the single pair migrated into it without changing the generator's output shape (accounts array). Multi-account imports already warn. |
| R9 | `AfterFind` hook surprises (cost on large preloads) | Trivial (one string length check); covered by a test; documented on the field. |
| R10 | The adapted Caddyfile shape differs from what the importer expects | Golden fixture captured from the pinned binary; E10 runs real `caddy adapt`; any unexpected shape falls to a warning, never to silent loss. |
| R11 | Adding `forward_auth_enabled` to the API-key protected fields changes behavior for scripts that toggle it with a key | Intended, consistent with the other access-control fields; `docs/api.md` updated; unchanged values still pass. |

---

## 7. Priorities & Ordering

GitHub #2247 is a **user-submitted issue**, so it comes first unless a critical/high finding outranks it. One
pre-existing high finding (F1) does, and is being fixed first in its own PR.

| ID | Finding | Where | Severity | Decision |
| ---- | --------- | ------- | ---------- | ---------- |
| F1 | Pre-existing security finding in Caddy config snapshot handling, independent of this feature (details kept private per CLAUDE.md). | `backend/internal/caddy/` | High (user-rated) | **Re-triaged in Rev 2 as a pre-existing security finding**, tracked in a private security advisory. The fix is in an open, separate `fix(security):` PR into `development` that **must merge before Commit 1**. This PR does **not** touch snapshot handling, makes no claim about it, and is branched from a `development` that already contains the fix. |
| F2 | Recovery-route comment says it carries only marks, but it carries all host `handlers`. Comment drift, no behavior issue. | `backend/internal/caddy/config.go:819-820` | Low | **Fold into this PR** (Commit 4): we edit this function's neighborhood and depend on the recovery-route contract. |
| F3 | The Caddyfile importer silently drops `authentication` (`basic_auth`) handlers, so an imported password-protected site becomes public with no warning. | `backend/internal/caddy/importer.go:352-357` | Medium | Filed as **GitHub #2258**. **Now in scope (user decision, Rev 2):** Commit 6 maps mappable blocks onto the new fields and warns for every other shape. The PR description says `Closes #2258`. It depends on this PR's schema (Commit 3) and validation (Commit 5), so it cannot ship earlier. |
| F4 | Emergency server Basic Auth compares a plaintext env password (`gin.BasicAuth`). Gin compares in constant time and the value is operator-supplied config. | `backend/internal/server/emergency_server.go:166-170` | None | No action; noted so reviewers do not re-raise it. |
| F5 | `forward_auth_enabled` is not yet in `keyChangesProtectedHostFields`, so it is not among the host fields an API key may not change on Update; added here alongside the new gate fields. | `backend/internal/api/handlers/proxy_host_handler.go:1297-1301` | Pre-existing | **Folded into this PR with user approval** (Commit 5, the API commit), because that commit already edits the same function to add the basic-auth fields; per CLAUDE.md a bug fix may proceed together with feature commits that touch the same code. The commit subject stays neutral (describes protecting all sign-in and access-control fields from API-key writes). |
| F6 | The Caddyfile import preview returns `raw_json` (the whole adapted route, including any `http_basic` hash) although the frontend never reads it. Admin-only, the uploader's own file content. | `backend/internal/caddy/importer.go:361-367`, `import_handler.go` preview responses | Low | **Filed as #2260, deferred** (public; admin-only echo of the user's own upload): drop `raw_json` from preview responses or stop storing it. Scheduled after this PR. Not widened here: this PR only strips its own new `basic_auth_password_hash` field. |
| F7 | `extractHandlers` reads only the first route of a `subroute`, so a site whose `reverse_proxy` sits in a later subroute route (e.g. after a path-scoped directive) is skipped on import without a clear reason. | `backend/internal/caddy/importer.go:200-248` | Medium | **Filed as #2261, deferred**, scheduled after this PR. This PR's `findBasicAuth` does its own full walk so #2258 does not depend on #2261. |

**Order:**

1. F1 security fix (separate open `fix(security):` PR into `development`) — must merge first.
2. This PR (#2247 + #2258 + F5 + F2), branched from a `development` that already contains the step 1 fix.
3. #2260 (F6) and #2261 (F7), filed and deferred, scheduled afterwards.

---

## 8. Commit Slicing Strategy

**Decision:** one feature, one PR. Branch `feat/per-host-basic-auth` → PR into `development`, titled
`feat: per-host basic auth (#2247)`. Merged only when complete (merge commit; every subject below is published in
the changelog, so subjects are written for end users). No commit uses the `(security)` scope: this is a new
access-control feature plus an import fix, not a vulnerability fix (F1 ships in its own PR).

**Order rationale (suggestion 1 adopted):** Caddy enforcement (Commit 4) lands **before** the API write path
(Commit 5). Because the PR merges as a merge commit and keeps every intermediate commit, no commit in history then has
an API that accepts an enabled gate Caddy ignores. Rev 1's commit 4 (API) is now Commit 5 and still carries the F5 /
RC5 fold; Rev 1's commit 5 (Caddy) is now Commit 4.

| # | Commit subject | Scope | Files | Depends on | Validation gate |
| --- | ---------------- | ------- | ------- | ------------ | ----------------- |
| 1 | `docs: plan per-host basic auth` | Archive the previous spec, add this spec | `docs/plans/archive/2026-12-13_duplicate-proxy-host_spec.md`, `docs/plans/current_spec.md` | F1 PR merged into `development` | `bash scripts/ci/check-no-current-spec-refs.sh --all` passes |
| 2 | `test(e2e): add per-host basic auth specs` | E1-E10 as `test.fixme` | `tests/core/proxy-host-basic-auth.spec.ts` | 1 | `npx playwright test tests/core/proxy-host-basic-auth.spec.ts --project=firefox` lists the tests as skipped (not zero tests); lint clean |
| 3 | `refactor: prepare proxy hosts for a password gate` | Model fields + methods + `AfterFind` + `ValidBasicAuthUsername` + `ValidBasicAuthPasswordHash`; `requestHeaderRemoval` refactor; `targetsSelf` refactor; frontend `ProxyHost` type fields; `codedErrorMessage` for the forward-auth maps. No behavior change; new read-only response fields (`basic_auth_enabled`, `basic_auth_username`, `basic_auth_password_set`) appear on proxy host responses and default to off/empty; nothing acts on them yet | `models/proxy_host.go`, `models/proxy_host_basic_auth.go` (+test), `caddy/forward_auth.go`, `caddy/basic_auth.go` (helper only), `services/forward_auth_service.go`, `frontend/src/api/proxyHosts.ts`, `frontend/src/api/errorBody.ts` + tests | 1 | `go test ./internal/models/... ./internal/caddy/... ./internal/services/...`; `./scripts/scan-gorm-security.sh --check` zero CRITICAL/HIGH; `npx vitest run src/api/__tests__`; `npm run type-check` |
| 4 | `feat: enforce the per-host password in Caddy` | Generator handlers, placement, fail-closed, stage mark, enforcement-report count, both-gates behavior, recovery-route comment (F2). Inert for users until Commit 5 (no write path sets the fields yet) | `caddy/basic_auth.go` (+test), `caddy/config.go`, `caddy/stage_marks.go`, `caddy/enforcement_report.go` | 3 | `go test ./internal/caddy/...`; existing forward-auth, recovery-route, path-prefix, routing-matrix tests unchanged and green; `cd backend && go build ./...` |
| 5 | `feat: set a per-host password through the API` | Service validation (`checkBasicAuth`, `ApplyBasicAuthInput`, coded error), handler Create/Update (`extractBasicAuthPassword`, type checks, apply order), API-key protection of all sign-in and access-control fields (gate fields **and** `forward_auth_enabled`, F5) on Update and gate settings on Create, coded error response, response struct. Commit body: "API keys can no longer change a host's sign-in or password-prompt settings, or create a host with a password prompt." | `services/proxyhost_basic_auth.go` (+test), `services/proxyhost_service.go`, `handlers/proxy_host_basic_auth.go`, `handlers/proxy_host_handler.go`, `handlers/permission_helpers.go`, `handlers/proxy_host_basic_auth_test.go` | 4 | `go test ./internal/services/... ./internal/api/handlers/...` (scoped runs by `backend-dev`); `make lint-fast` |
| 6 | `fix: keep password protection when importing a Caddyfile (#2258)` | `findBasicAuth`, `importedBasicAuthHash`, `CaddyHandler.Providers`, `ParsedHost` fields, `ForPreview`, `ConvertToProxyHosts` mapping, `previewJSON` used by all seven preview response sites, golden fixture | `caddy/importer.go`, `caddy/importer_basic_auth.go` (+test), `caddy/testdata/import_basic_auth_adapted.json`, `handlers/import_handler.go`, `handlers/import_handler_test.go` (or a new `import_handler_basic_auth_test.go`) | 5 | `go test ./internal/caddy/... ./internal/api/handlers/...`; existing importer tests unchanged and green; `make lint-fast` |
| 7 | `feat: add a password prompt option to the proxy host form` | Section component, form wiring, mutual exclusion, missing-protection warning, `basicAuthHostErrorMessage`, 28 locales | `components/ProxyHostBasicAuthSection.tsx` (+test), `components/ProxyHostForm.tsx`, `components/__tests__/ProxyHostForm-basic-auth.test.tsx`, `api/errorBody.ts` (+test), `locales/*/translation.json`, `__tests__/basicAuthLocales.test.ts` | 5 | `npx vitest run` on the touched test files; `npm run type-check`; `npm run build` |
| 8 | `test(e2e): enable per-host basic auth specs` | Flip `test.fixme` → `test` (E1-E10) | `tests/core/proxy-host-basic-auth.spec.ts` | 6, 7 | Targeted firefox run of the basic-auth, forward-auth, path-prefix and Caddyfile-import specs, all green |
| 9 | `docs: explain per-host basic auth` | Everything in 3.9 | `docs/features/basic-auth.md`, `docs/features.md`, `docs-site/zensical.toml`, `docs/api.md`, `ARCHITECTURE.md`, `docs/features/forward-auth.md`, `docs/features/caddyfile-import.md` | 6, 7 | `bash docs-site/scripts/sync-docs.sh && cd docs-site && zensical build --strict` |

After Commit 9, `qa-security` runs the full Definition of Done once (GORM scan, patch report, CodeQL Go/JS, Trivy,
`lefthook run pre-commit`, `make lint-backend`, coverage scripts, builds) and writes `docs/reports/qa_report.md`.
Any fixes land as additional `fix:`/`test:` commits in the same PR.

**Rollback and contingency**

- The whole PR reverts cleanly with one `git revert -m 1 <merge>`; the three new columns stay in existing databases
  (AutoMigrate never drops columns) and are inert without the code (no generator reads them), so a revert never
  exposes or breaks anything. Hosts that had the gate on become ungated after a revert, which must be called out in
  the revert PR description. A revert also removes `forward_auth_enabled` from the API-key protected fields (F5) and
  undoes #2258; the revert PR must re-open #2258 and re-add the F5 change on its own.
- Commits 3-6 are backend-only and safe to land before the UI; if the frontend slips, the PR simply stays open
  (no partial-feature merge).
- If Caddy rejects the provider shape in CI, the contingency is the base64-encoded hash form (Caddy still accepts
  it), toggled in `basicAuthHandlers` only.
- If the golden fixture shows `caddy adapt` nests auth differently than 2.6 states, only `findBasicAuth` changes;
  unrecognized shapes already fall to warnings.
- If the F1 security PR slips, this PR waits for it: Commit 1 is not started until that fix is merged, and the
  branch is cut from a `development` that already contains it. This PR never absorbs the fix.

**PR description template** (no session links or IDs):

```text
feat: per-host basic auth (#2247)

Adds an optional username/password prompt to each proxy host, enforced by Caddy.

- New fields: basic_auth_enabled, basic_auth_username, write-only basic_auth_password,
  read-only basic_auth_password_set. The password is stored only as a bcrypt hash and is
  never returned.
- Caddy: http_basic authentication after the other security pre-handlers; the
  Authorization header is removed before the upstream; unusable stored credentials fail
  closed with 503.
- API keys cannot set or change a host's sign-in or password-prompt settings.
- Caddyfile import keeps single-account bcrypt basic_auth blocks and warns about any
  basic_auth block it cannot import, instead of dropping it silently.
- Form: "Require a password" section; exclusive with Charon sign-in.

Closes #2247. Closes #2258.
```

---

## Revision history

- Rev 1 (2026-12-13): initial draft.
- Rev 2 (2026-12-13): Supervisor review RC1-RC6, factual fixes, all five suggestions adopted, #2258 folded in as
  Commit 6, F1 re-triaged to the separate security PR, F5 (API-key `forward_auth_enabled`) folded into Commit 5,
  commit order swapped (Caddy before API), F6/F7 added as new follow-up issues.
- Rev 3 (2026-12-13): text corrections from the Supervisor's final pass: disclosure tidy-ups (§2.5, R5), F1 status
  and branching made consistent, F6/F7 now cite #2260/#2261, neutral F5 wording, `previewJSON` covers all seven
  preview responses, API-key password pre-check tests `pw != ""`, cross-reference fixes, Commit 3 wording, inline
  reason in the report snippet. No design or scope change.
