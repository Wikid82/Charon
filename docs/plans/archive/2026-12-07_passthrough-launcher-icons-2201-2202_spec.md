# Passthrough App Launcher + Passthrough Redirect Fix: Implementation Plan

Closes #2201, #2202. Branch: `feat/passthrough-launcher-2201` (one PR into `development`, commit slices below).
Date: 2026-12-07. Status: Supervisor-approved, awaiting user sign-off. (Rev 2: Supervisor required changes R1–R7 and
suggestions folded in; D5 resolved by the user on 2026-12-07; scope addition: Lucide and emoji icon sources, uptime
card icon. Rev 3: Supervisor required changes N1–N3 and suggestions folded in. Rev 4: Supervisor's last two wording
fixes on the C9 bundle gate, N1's module-identity check and its size-tolerance rationale, applied directly by the
orchestrator per Supervisor's note that these did not need another review round.)

**Goal:** Send passthrough users to their own page on every admin route, and turn that page into an app launcher:
one tile (icon + name) for each enabled, non-wildcard proxy host the account may open. Admins pick the icon in the
proxy host form from one of four sources: the selfh.st icon set, an uploaded file, a Lucide icon with two colours,
or a single emoji. For the two image sources Charon keeps its own processed copy; the other two are stored as a
small text reference and drawn by the browser. Also switch the two remaining numeric-ID auth endpoints to UUIDs
(#2202).

**Architecture (summary):**

- **Frontend redirect fix:** one `RequireRole allowed={['admin','user']}` guard wraps the admin `Layout` route, so
  every admin page sends passthrough users to `/passthrough`. The sign-in page sends users to the internal page they
  first asked for, or to their role's home page.
- **Icons:** a new `proxy_host_icons` table holds at most one icon row per proxy host. The row's `source` says
  which of four kinds it is. **Image sources** (`selfhst`, `upload`) store one processed PNG (at most 256×256) as a
  BLOB. Every input image is decoded and re-encoded to PNG by Go code, so stored bytes are never the bytes a user
  supplied. SVG is never accepted. **Glyph sources** (`lucide`, `emoji`) store no bytes: a Lucide icon name plus a
  foreground and background colour, or one emoji. The React launcher draws them itself. Because all icons are in the
  database, backups carry them with no change to the backup code.
- **selfh.st library:** the backend fetches the selfh.st index and WebP files only from one hard-coded jsDelivr
  base URL, through `network.NewSafeHTTPClient` (no redirects, private addresses blocked, size-capped). A download
  is allowed only for a `reference` that is present in the cached index.
- **Launcher data:** `GET /api/v1/auth/accessible-hosts` returns, for each host, its UUID, name, launch URL and an
  `icon` object or null. For image sources the object carries a same-origin URL; image bytes come from
  `GET /api/v1/auth/host-icons/:uuid`, which applies the same access check. For glyph sources the object carries
  the name and colours, or the emoji, inline, so no extra request is made.

**Tech Stack:** Go (Gin, GORM; new direct dependencies `golang.org/x/image` and `github.com/rivo/uniseg`), SQLite,
React 18 + TanStack Query + Vitest + `lucide-react` (already a dependency; `lucide-react/dynamic` is new to the
codebase), Playwright.

---

## 1. Introduction

### 1.1 Problem (#2201, bug)

After sign-in a passthrough user lands on `/`. That is the admin dashboard shell: the menu is empty and its data
calls return 403. Only routes wrapped in `RequireRole` redirect (`frontend/src/App.tsx`). The index route and most
other routes do not. The server is correct: `middleware.RequireManagementAccess` refuses these users on management
routes. The problem is that the UI shows the wrong screen.

### 1.2 Feature (#2201)

Passthrough users are mostly non-technical family and friends. Their landing page becomes a launcher. It shows one
tile (icon + name) for each app they may open, and a click opens the app. A visit that started at an app still
returns to that app after sign-in.

### 1.3 Contract cleanup (#2202)

`GET /api/v1/auth/check-host/:hostId` takes a numeric ID, and `accessible-hosts` returns numeric IDs. Both switch
to UUIDs.

### 1.4 Objectives

1. Passthrough users never see the admin shell (any URL under the `Layout` route).
2. A launcher shows each enabled, non-wildcard host the account may open, with its icon or a first-letter fallback.
3. The proxy host form can set, replace and remove an icon from four sources: selfh.st search, an upload, a Lucide
   icon with foreground and background colours, or a single emoji.
4. Charon serves icons only from its own database (images) or its own bundle (Lucide glyphs). The launcher page
   contacts no third party.
5. New passthrough accounts start with nothing granted. Existing accounts are unchanged.
6. The permissions screen explains what a grant means with **Require Charon sign-in** on and with it off.
7. No numeric proxy host IDs reach the client from the auth endpoints.

### 1.5 Explicitly deferred (from the issue's "Possible later additions"; not built in this PR)

| Deferred item | Why it is safe to defer | Tracking |
| --- | --- | --- |
| Custom launcher labels and ordering | The launcher sorts by name, case-insensitive; the data model needs no change to add an order later | Comment on #2201 at merge (do not close the idea) |
| Per-host "do not show in launcher" setting | Admins can already hide a host by not granting it (deny_all) | Same |
| Show icons in the admin proxy host list | `GET /api/v1/proxy-hosts/:uuid/icon` (metadata) and the image route make it a pure frontend addition later | Same |

The orchestrator files **one** follow-up issue, "Launcher later additions", listing these three when the PR merges.
That way #2201 can close without losing them.

---

## 2. Research Findings

### 2.1 Frontend routing and auth (as is)

| File | Finding |
| --- | --- |
| `frontend/src/App.tsx` | `/` route = `SetupGuard > RequireAuth > Layout > Outlet`. `RequireRole` wraps only `hecate/agent`, `security/audit-logs`, `security/crowdsec`, `security/encryption`, `settings` (admin+user), `settings/users`, `tasks/database`. `/passthrough` = `RequireAuth > PassthroughLanding`. |
| `frontend/src/components/RequireRole.tsx` | Redirects a disallowed passthrough user to `/passthrough` and any other disallowed role to `/`. Reusable as is. |
| `frontend/src/components/RequireAuth.tsx` | Unauthenticated → `<Navigate to="/login" state={{ from: location }} />`. **`Login.tsx` never reads `state.from`**: the "preserve destination" state is dropped (folded in, see §9). |
| `frontend/src/pages/Login.tsx` | `finishSignIn`: with `rd` it calls `POST /auth/forward-auth/session` and `window.location.assign(redirect)`. Otherwise it always calls `navigate('/')`. |
| `frontend/src/components/Layout.tsx:184-186` | `.filter(item => { if (user?.role === 'passthrough') return false ...` becomes dead once the layout is guarded. |
| `frontend/src/context/AuthContextValue.ts` | `login: (token?) => Promise<void>`: the caller cannot read the role it just signed in with. |
| `frontend/src/pages/PassthroughLanding.tsx` | Static welcome card + logout. Becomes the launcher. |
| Role literal `'admin' \| 'user' \| 'passthrough'` | Repeated in `api/users.ts` (×2), `AuthContextValue.ts`, `RequireRole.tsx`, `UsersPage.tsx` (×3): DRY candidate. |
| `frontend/src/pages/UsersPage.tsx:573` | `showApiKeySection = isSelf && authUser?.role !== 'passthrough'`. A passthrough user can never render `UsersPage` (route is admin-only), so this check is dead. |

### 2.2 Backend (as is)

| File | Finding |
| --- | --- |
| `backend/internal/api/handlers/auth_handler.go:405-447` `GetAccessibleHosts` | Loads all `enabled` hosts and filters with `user.CanAccessHost(host.ID)`. Returns `{"id": <uint>, "name", "domain_names"}` + `permission_mode`. |
| `auth_handler.go:449-482` `CheckHostAccess` | Parses `:hostId` with `strconv.ParseUint`. **Defect:** an unknown ID under `allow_all` returns `can_access: true`, because the host is never looked up. Fixed by the UUID switch (unknown UUID → 404). |
| `backend/internal/api/routes/routes.go:560-570` | `authSession` group (auth + same-origin + credential policy), reachable by passthrough. `management` group = `RequireManagementAccess`. |
| `backend/internal/api/middleware/auth_rate_limit.go:63-74` | `authRouteClasses` table; an inventory test fails for unclassified `/auth` routes. |
| `backend/internal/api/middleware/credential_routes.go` | `credentialRouteClasses` table; an inventory test fails for any unlisted `/api/v1` route. |
| `backend/internal/models/user.go:82,168` | `PermissionMode` default `allow_all`; `CanAccessHost(id uint)`; admin always true. |
| `backend/internal/api/handlers/user_handler.go:616-619, 726-729` | `CreateUser` and `InviteUser` each default `PermissionMode` to `"allow_all"` (duplicate), and **neither validates the value**: `"foo"` is stored and later treated as allow_all by `CanAccessHost`'s default branch. Folded in (§9). |
| `frontend/src/pages/UsersPage.tsx:113` | The invite modal starts `permissionMode` at `'allow_all'` and always sends it, so a backend default change alone would not reach the UI. |
| `backend/internal/api/handlers/auth_forward_auth.go:186-219` `authorizeHost` | Gateway enforcement: a host with `ForwardAuthEnabled=false` accepts any signed-in user; with it on, `CanAccessHost` is enforced. This is the "grant is enforced vs. only listed" behaviour the permissions screen must explain. |
| `backend/internal/services/uptime_service.go:229-240, 1182-1192, ~1472` | The same "first domain + `SSLForced` → scheme" URL building appears three times. DRY into a model method that the launcher also uses. `uptime_service.go:1192` also has the "`Name`, else first domain" display-name fallback (`newName`), which the launcher needs too: DRY into `ProxyHost.DisplayName()`. |
| `backend/internal/api/handlers/image_upload_handler.go` | Logo/banner upload: `MaxBytesReader`, 512-byte sniff via `http.DetectContentType`, PNG/JPEG/WebP only, **SVG rejected** ("too many XSS vectors"). It writes to `data/uploads/`, served by `router.Static("/uploads")`. |
| `image_upload_handler.go:53-91` (defects) | **Not to be copied as is.** (1) `MaxBytesReader(maxImageSize+1)` wraps the whole multipart body, so multipart headers eat into the limit and the file's own size is never isolated. (2) The decoded file's length is never checked. (3) The `io.ReadAll` error is mapped to 413, but the reader cap already failed earlier inside `ParseMultipartForm`, so that 413 branch can't fire. (4) The handler never calls `MultipartForm.RemoveAll()`, and nothing else does: `net/http`'s `finishRequest` only cleans the `MultipartForm` of the *original* `*http.Request`, but the global `BaseChain` runs `middleware.RequestID()` (`middleware/request_origin.go:172-178`), which replaces `c.Request` with a shallow copy (`request_id.go:26`, `c.Request.WithContext(ctx)`). `ParseMultipartForm` sets `MultipartForm` on that copy, so the server sees nil and removes nothing. Any file part that spills to disk is leaked today (rare for logo/banner, but real). The helper's deferred `RemoveAll()` is therefore the **only** cleanup, not a backup. Fixed by the shared helper in §3.4.5. (1)-(3) are minor in practice for logo/banner (a few hundred bytes of framing), so they are fixed in the refactor commit, not filed separately. |
| `backend/internal/database/integrity.go:17,71` | `ReferenceRules` must list every declared foreign key ("12 declared references"). `backend/internal/api/routes/reference_rules_test.go` `TestReferenceRules_MatchDeclaredReferences` and `TestReferenceRules_MatchPreviousReleaseDatabase` compare it with `PRAGMA foreign_key_list` after migration, so a new FK table without a rule fails CI. |
| `backend/internal/services/host_restore.go:23,126,157` | `ProxyHostSnapshot{Host, Locations}`. `DeleteSnapshot` (`proxyhost_service.go:573`) returns it; `proxy_host_handler.go:906` calls `ReinsertDeleted(before)` when the Caddy apply after a delete fails. `RemoveCreated` undoes a refused create (`proxy_host_handler.go:600`). Anything deleted with the host that is not in the snapshot is lost on a refused delete. |
| `backend/internal/cerberus/rate_limit.go:153-195`, `routes.go:468` | `RateLimitMiddleware` covers all of `/api/v1`, **opt-in** (`RateLimitEnabled`: off unless the admin turns it on). Budget per client IP, standard 100 req / 60 s, burst 20 (`models/security_config.go:13-15`). Exempt list `routes/api_budget_exempt.go` is "the minimum an administrator needs to sign in again". |
| `docs/api.md:2161` | Already names `GET /auth/accessible-hosts` and `GET /auth/check-host/:hostId` (as not auth-throttled). Must change with C3. |
| `frontend/package.json` `lucide-react ^1.88.0` | Imported statically in ~120 files. `lucide-react/dynamic` exports `DynamicIcon` (`name`, `fallback`), `iconNames` and `dynamicIconImports` (one lazy chunk per icon, ~2500 icons); not used anywhere yet. `vite.config.ts:53` `manualChunks` puts **every** `node_modules/lucide-react` module into `vendor-ui`, which would pull all dynamically imported icons into that eagerly loaded chunk; this rule must exclude the per-icon modules (§3.5.7). |
| `frontend/src/components/ProxyGroupForm.tsx:159`, `theme/CustomColorPicker.tsx:72` | Existing `<input type="color">` patterns the Lucide colour fields reuse. |
| `backend/internal/services/backup_service.go:1364-1400` `writeV2Archive` | Archives only the DB, `caddy/` and `crowdsec/`. **`data/uploads/` is not backed up** (filed as #2212). This is why icons go in the DB, not on disk. |
| `backend/internal/api/routes/migrate.go:34` | The AutoMigrate model list lives here (CLAUDE.md says `routes.go`; the real location is `routes/migrate.go`). The handler test template list is in `backend/internal/api/handlers/testdb.go`. |
| `backend/internal/network/safeclient.go:710` | `NewSafeHTTPClient(opts...)`: no proxy env, private and loopback addresses blocked by default, redirects refused by default, timeouts. |
| `backend/internal/api/middleware/security.go:78-92` | UI CSP `img-src 'self' data: https:`. Same-origin icon URLs need no CSP change. |

### 2.3 E2E (as is)

- `tests/core/proxy-host-forward-auth.spec.ts:609-631` ("a foreign rd is ignored…") signs in as the passthrough
  user and asserts `url.pathname === "/"`. It must expect `/passthrough`.
- `tests/settings/user-lifecycle.spec.ts:773-835` asserts the passthrough redirect from `/settings/users` and the
  old landing copy (`/do not have access to the management interface/i`). The copy assertions change with the
  redesign.
- Rate-limit route tests reference `check-host/1` / `:hostId`
  (`backend/internal/api/routes/auth_rate_limit_routes_test.go:216`, `middleware/auth_rate_limit_test.go:141,207`).

### 2.4 selfh.st icon set (verified 2026-12-07)

- Index: `https://cdn.jsdelivr.net/gh/selfhst/icons@main/index.json` (~0.9 MB, 3083 entries). Fields: `Name`,
  `Reference`, `SVG`, `PNG`, `WebP`, `Light`, `Dark`, `Category`, `Tags`, `CreatedAt`.
- Every entry has `PNG: "Yes"` and `WebP: "Yes"`. Every `Reference` matches `^[a-z0-9][a-z0-9-]*$`; the longest is
  37 characters.
- WebP file: `https://cdn.jsdelivr.net/gh/selfhst/icons@main/webp/<reference>.webp` (e.g. jellyfin 7.5 KB,
  `image/webp`).
- License **CC BY 4.0**: attribution is required. The picker shows "Icons from selfh.st (CC BY 4.0)" with a link,
  and the docs page repeats it.

### 2.5 Locale parity

`frontend/src/__tests__/i18n.test.ts` "locale parity" requires identical key sets in `en/de/es/fr/zh` for the
listed roots, which include `proxyHosts`. New `proxyHosts.icon.*` keys therefore go into all five. `passthrough`
and `users.grantMeaning*` are added to that parity list in this PR, so all five locales stay in step.

---

## 3. Technical Specifications

### 3.1 EARS requirements

| ID | Requirement |
| --- | --- |
| R1 | **When** an authenticated user with role `passthrough` navigates to any route under the admin `Layout`, the UI **shall** replace the location with `/passthrough`. |
| R2 | **When** a sign-in completes without a usable `rd`, the UI **shall** navigate to `location.state.from` if it is an internal path (starts with `/`, not `//`, not `/login`), else to `/passthrough` for passthrough users and `/` otherwise. R1 still applies after that navigation. |
| R3 | **When** sign-in completes with an `rd` the gateway accepts, the UI **shall** leave for that URL (unchanged behaviour, all roles). |
| R4 | **When** an admin creates or invites a user with role `passthrough` and no `permission_mode`, the server **shall** store `deny_all`. Other roles default to `allow_all`. An invalid `permission_mode` **shall** return 400. |
| R5 | **When** the invite modal's role changes, the UI **shall** reset the permission mode to the role default (`deny_all` for passthrough). |
| R6 | The launcher **shall** list exactly the hosts that are `enabled`, have at least one non-wildcard domain, and pass `CanAccessHost` for the caller, sorted by display name (case-insensitive). |
| R7 | Each launcher tile **shall** link to `scheme://<first non-wildcard domain>`, where scheme is `https` if `ssl_forced` else `http` (same rule as uptime monitors). |
| R8 | **While** a host has no icon (or its image fails to load, or its Lucide name is unknown to the bundle), its tile **shall** show the first character of its display name, uppercased. |
| R9 | **When** an admin or user uploads an icon, the server **shall** accept only PNG, JPEG or WebP (by content sniffing), at most 512 KiB (file bytes, not counting multipart framing), at most 2048×2048 and 4 megapixels (4,194,304 pixels). It **shall** reject a larger file with 413 `icon_too_large`, and SVG and everything else with 400 and an `error_code`. |
| R10 | **When** an admin or user picks a selfh.st icon, the server **shall** fetch only `<fixed base>/webp/<reference>.webp` for a reference present in the cached index, and **shall** never follow redirects or fetch a client-supplied URL. |
| R11 | The server **shall** decode every accepted image (upload or selfh.st) and store only a re-encoded PNG no larger than 256×256. |
| R12 | `GET /api/v1/auth/host-icons/:uuid` **shall** serve the stored PNG with `Content-Type: image/png`, `X-Content-Type-Options: nosniff`, `Content-Security-Policy: default-src 'none'; sandbox`, `Cache-Control: private, max-age=86400`, and an `ETag`. It answers 404 when the caller may not open the host, the host has no icon, or the icon is a glyph source (no bytes), so a host the caller may not open cannot be told apart from one without an image icon. |
| R13 | **When** a proxy host is deleted, its icon row **shall** be deleted in the same transaction. **When** that delete is refused (the Caddy apply fails and the host is put back), the icon row **shall** be put back too, with its original id and UUID. |
| R14 | `check-host` and `accessible-hosts` **shall** use host UUIDs only. An unknown UUID on `check-host` **shall** return 404. |
| R15 | The permissions screen **shall** state, for each host, whether the grant is enforced (Require Charon sign-in on) or only controls listing (off). |
| R16 | **When** an admin or user picks a Lucide icon, the server **shall** accept a name matching `^[a-z0-9]+(-[a-z0-9]+)*$` (at most 64 characters) and two colours matching `^#[0-9a-f]{6}$` (case-insensitive in, stored lowercase), and **shall** store them as text with no image bytes. The launcher **shall** draw the glyph from Charon's own bundle; an unknown name **shall** fall back to the letter avatar. |
| R17 | **When** an admin or user picks an emoji, the server **shall** accept exactly one grapheme cluster of at most 64 bytes that contains at least one emoji/symbol code point and no control, format or bidi characters other than ZWJ (U+200D), variation selector-16 (U+FE0F), keycap (U+20E3) and tag characters (U+E0020–U+E007F), and **shall** store it as text. The launcher **shall** render it as text. |

### 3.2 Database schema

New model `backend/internal/models/proxy_host_icon.go`:

**Schema decision (four sources):** one table, one row per host, a `source` discriminator, and nullable
source-specific columns. Rejected alternatives: a table per source (four tables, four FK rules, a join or four
lookups on every launcher listing, for at most four short columns each); a JSON column (no column-level validation,
and SQLite JSON queries in GORM are awkward). A single row also keeps "one icon per host" a plain unique index, and
switching source is one upsert that clears the other source's columns.

```go
// IconSource says which kind of icon a ProxyHostIcon row holds and which columns are filled.
type IconSource string

const (
	IconSourceSelfhst IconSource = "selfhst" // image: Data, SHA256, SourceRef (selfh.st reference)
	IconSourceUpload  IconSource = "upload"  // image: Data, SHA256
	IconSourceLucide  IconSource = "lucide"  // glyph: LucideName, FgColor, BgColor
	IconSourceEmoji   IconSource = "emoji"   // glyph: Emoji
)

// IsImage reports whether the source stores PNG bytes that Charon encoded itself (see internal/hosticon).
func (s IconSource) IsImage() bool

// ProxyHostIcon is the launcher icon for one proxy host. Image sources hold a PNG that Charon encoded itself; the
// original upload or download is never stored. Glyph sources hold only text that the browser draws.
type ProxyHostIcon struct {
	ID          uint       `json:"-" gorm:"primaryKey"`
	UUID        string     `json:"-" gorm:"uniqueIndex;not null"` // server-side identity only; never sent to clients
	ProxyHostID uint       `json:"-" gorm:"uniqueIndex;not null"`
	ProxyHost   *ProxyHost `json:"-" gorm:"foreignKey:ProxyHostID;constraint:OnDelete:CASCADE"`
	Source      IconSource `json:"-" gorm:"size:16;not null"`
	Data        []byte     `json:"-" gorm:"type:blob"`                 // image sources only; NULL otherwise
	SHA256      string     `json:"-" gorm:"column:sha256;size:64"`     // hex of Data; ETag and cache-busting version; "" for glyphs
	SourceRef   string     `json:"-" gorm:"size:64"`                   // selfh.st reference; "" otherwise
	LucideName  string     `json:"-" gorm:"size:64"`                   // lucide only
	FgColor     string     `json:"-" gorm:"size:7"`                    // lucide only, "#rrggbb" lowercase
	BgColor     string     `json:"-" gorm:"size:7"`                    // lucide only, "#rrggbb" lowercase
	Emoji       string     `json:"-" gorm:"size:64"`                   // emoji only, one grapheme cluster
	CreatedAt   time.Time  `json:"-"`
	UpdatedAt   time.Time  `json:"-"`
}

// Validate checks that exactly the columns of Source are filled (shape only; content rules live in internal/hosticon).
func (i *ProxyHostIcon) Validate() error
```

- Every JSON tag is `json:"-"`: handlers never serialise the model, they build the `IconView` in §3.3.1, so neither
  the BLOB nor the icon's own UUID can reach a client by accident (R7).
- `SHA256` carries an explicit `gorm:"column:sha256"`, because the summaries query in §3.3.1 names the column in
  SQL and GORM's default naming would otherwise decide it (R7).
- `Validate()` is the model-level invariant (C4, table-tested): image source → `Data` non-empty, `SHA256` 64 hex,
  glyph columns empty, and `SourceRef` set for `selfhst` but empty for `upload`; `lucide` → `LucideName`, `FgColor`, `BgColor` set, `Data`/`SHA256`/`SourceRef`/`Emoji`
  empty; `emoji` → only `Emoji` set; unknown source → error. `HostIconService.Set` calls it before writing.
- Register in `backend/internal/api/routes/migrate.go` right after `&models.ProxyHost{}` (FK dependency). Add it to
  both AutoMigrate lists in `backend/internal/api/handlers/testdb.go`.
- **Integrity reference rule (required, CI-blocking):** `backend/internal/database/integrity.go` gets a table
  constant `TableProxyHostIcons = "proxy_host_icons"` and a new `ReferenceRules` entry
  `{Child: TableProxyHostIcons, Column: "proxy_host_id", Parent: TableProxyHosts, ParentColumn: "id", Action: RepairDeleteRow}`.
  The table-names comment changes from "12 declared references" to "13 declared references". Without it
  `TestReferenceRules_MatchDeclaredReferences` and `TestReferenceRules_MatchPreviousReleaseDatabase`
  (`backend/internal/api/routes/reference_rules_test.go`) fail. `RepairDeleteRow` is right: an icon row whose host
  is gone has no meaning.
- **`models.ProxyHost` is not changed.** No association field is added to `ProxyHost`, so no existing query can
  preload a BLOB by accident. The existing full-object `PUT /proxy-hosts/:uuid` cannot overwrite icon state.
- No data migration: existing hosts have no icon row and show the letter fallback.
- Size bound: ≤256×256 PNG is typically under 60 KB, so 100 image icons add roughly 6 MB to the DB and the
  backup. Glyph rows add under 200 bytes each.
- **Backup/restore:** nothing to change in `backup_service.go`. The implementation **must** add two service tests
  next to `backup_restore_pre_release_tunnel_test.go`: (a) a backup with icon rows (one per source) restores them unchanged; (b) restoring a
  backup taken before this table existed succeeds and leaves zero icons (no error). If (b) shows that rehydrate
  fails on a table missing from the archive, fix it in the same commit (C4). That is the same root cause: a new
  table must be restorable from older backups.

### 3.3 API design

All error bodies use `gin.H{"error": "...", "error_code": "..."}`. All fields are snake_case.

#### 3.3.1 Changed: `GET /api/v1/auth/accessible-hosts` (authSession; all roles)

Response 200:

```json
{
  "hosts": [
    {
      "uuid": "6f1c…",
      "name": "Audiobooks",
      "url": "https://audiobooks.example.com",
      "icon": { "source": "selfhst", "url": "/api/v1/auth/host-icons/6f1c…?v=3fa9c2d1" }
    },
    {
      "uuid": "2d7a…",
      "name": "Gift manager",
      "url": "https://gifts.example.com",
      "icon": { "source": "lucide", "lucide_name": "gift", "fg_color": "#ffffff", "bg_color": "#7c3aed" }
    },
    { "uuid": "51c0…", "name": "Recipes", "url": "https://recipes.example.com", "icon": { "source": "emoji", "emoji": "🍲" } },
    { "uuid": "9b2e…", "name": "Notes", "url": "http://notes.lan", "icon": null }
  ],
  "permission_mode": "deny_all"
}
```

- Removed: `id` (#2202) and `domain_names` (replaced by `url`; v0 contract, so no deprecation window). Note it in
  the PR body; API keys can call this route (`CredentialAPIKeyOK`).
- `name`: `host.DisplayName(host.LaunchDomain())` (§3.4.4).
- `icon` is the shared **`IconView`** (also used by the management routes in §3.3.4), a tagged union on `source`
  with only that source's fields present (`omitempty`):

  | `source` | Fields | Launcher renders |
  | --- | --- | --- |
  | `selfhst`, `upload` | `url` (versioned same-origin path) | `<img src=url>` |
  | `lucide` | `lucide_name`, `fg_color`, `bg_color` | `DynamicIcon` from Charon's bundle, no request to `/api` |
  | `emoji` | `emoji` | text node |

  A nested object is used instead of flat `icon_*` fields so that the TypeScript type is a discriminated union
  (`switch (icon.source)`) and no field is meaningful for only some values of a sibling field.

  ```go
  // IconView is the client view of a host's icon. Only the fields of Source are set.
  type IconView struct {
  	Source     models.IconSource `json:"source"`
  	URL        string            `json:"url,omitempty"`         // image sources
  	SourceRef  string            `json:"source_ref,omitempty"`  // selfhst only; management responses only (see below)
  	LucideName string            `json:"lucide_name,omitempty"`
  	FgColor    string            `json:"fg_color,omitempty"`
  	BgColor    string            `json:"bg_color,omitempty"`
  	Emoji      string            `json:"emoji,omitempty"`
  }
  ```

  The launcher view leaves `source_ref` empty (a passthrough user has no use for it); the management view fills it
  so the picker can show which selfh.st entry is selected.
- `?v=` is the first 8 hex characters of `SHA256`, so a changed image gets a new URL (long cache, no stale image).
- Filtering per R6, implemented in a new service function (§3.4.3). **Three queries in total:** (1) the user with
  `PermittedHosts`; (2) the enabled hosts; (3) `HostIconService.Views`: `SELECT i.proxy_host_id, h.uuid, i.source,
  i.sha256, i.lucide_name, i.fg_color, i.bg_color, i.emoji FROM proxy_host_icons i JOIN proxy_hosts h ON h.id =
  i.proxy_host_id WHERE i.proxy_host_id IN ?`, which never selects `data`. (The join is for the uptime summary,
  §3.3.5, which has no host rows loaded; the launcher could do without it but shares the function.)
- **Rate limit (decision D12, R5 from review):** the opt-in API rate limit (`cerberus.RateLimitMiddleware`, per
  client IP, standard 100 req / 60 s, burst 20) counts launcher requests. A launcher load costs `1 + N_image`
  counted requests: `accessible-hosts` plus one per **image** icon (`auth/me` and `setup` are already exempt;
  Lucide/emoji tiles and the JS chunks for Lucide glyphs are not `/api/v1` requests). **Decision: accept it; do not
  add `host-icons` to `apiBudgetExemptRoutes`.** Reasons: (a) the limit is off unless the admin turns it on;
  (b) image URLs are versioned and served `Cache-Control: private, max-age=86400`, so a repeat visit within a day
  sends no icon requests at all, only `accessible-hosts`; (c) burst 20 covers 19 image tiles on a cold load from
  one address; (d) a 429 on an icon degrades to the letter avatar through the `<img onError>` path, the page and
  every link still work; (e) the exempt list is deliberately "the minimum to sign in", and a per-tile image route
  does not belong there. Backing evidence: a handler test asserts the exact `Cache-Control` and `ETag` headers;
  `LauncherTile` Vitest asserts the letter fallback on `onError`; a routes test asserts `apiBudgetExemptRoutes`
  is unchanged (still the three sign-in routes). `docs/features/app-icons.md` says: "If you turn on the API rate
  limit and a household shares one internet address, a first visit with more than about 19 picture icons may show
  some letters instead; they fill in on the next visit. Lucide and emoji icons are never affected."

#### 3.3.2 Changed: `GET /api/v1/auth/check-host/:uuid` (authSession; all roles)

- The route parameter is renamed from `:hostId` to `:uuid`. The host is looked up by UUID; not found → 404
  `{"error":"Proxy host not found"}`.
- Response 200: `{"host_uuid": "6f1c…", "can_access": true}`. `host_id` is removed.
- Update both route tables: `authRouteClasses` key `"GET /api/v1/auth/check-host/:uuid"` (Exempt) and
  `credentialRouteClasses` (APIKeyOK). Also update the rate-limit tests in §2.3.

#### 3.3.3 New: `GET /api/v1/auth/host-icons/:uuid` (authSession; all roles)

- `:uuid` is the **proxy host** UUID.
- Access: caller role ≠ passthrough → allowed. Passthrough → the host must be enabled and
  `CanAccessHost(host.ID)` must be true. Anything else → 404 (R12). A glyph-source icon (`lucide`, `emoji`) → 404:
  there are no bytes, and the launcher never requests this route for one.
- 200 body: PNG bytes, with the headers in R12 plus `ETag: "<sha256>"`. A matching `If-None-Match` → 304.
- Classes: `authRouteClasses` → `AuthRateLimitExempt` (a launcher loads one per image tile; the route reads data
  only). `credentialRouteClasses` → `CredentialAPIKeyOK`. Not in `apiBudgetExemptRoutes` (D12).
- Served with the auth cookie, which `<img>` requests carry because the request is same-origin
  (`middleware/auth.go` reads the `auth_token` cookie).

#### 3.3.4 New management routes (`management` group: admin + user, same as proxy host CRUD)

| Method + path | Body | 200 response | Errors |
| --- | --- | --- | --- |
| `GET /api/v1/host-icons/library?q=<text>&limit=<n>` | none | `{"icons":[{"reference":"jellyfin","name":"Jellyfin","preview_url":"https://cdn.jsdelivr.net/gh/selfhst/icons@main/webp/jellyfin.webp"}],"attribution":{"text":"Icons from selfh.st","license":"CC BY 4.0","url":"https://selfh.st/icons/"}}` | 400 `icon_query_invalid` (q is empty after trim, over 64 chars, or has control characters); 503 `icon_library_unavailable` (index could not be fetched and nothing is cached) |
| `GET /api/v1/proxy-hosts/:uuid/icon` | none | `{"host_uuid":"6f1c…","icon":IconView,"updated_at":"…"}` (`icon.url` = same versioned path as on the launcher; `icon.source_ref` filled for selfh.st) | 404 `icon_not_found`; 404 host not found |
| `PUT /api/v1/proxy-hosts/:uuid/icon` | JSON (`LimitSmallJSONBody`), tagged on `source`: `{"source":"selfhst","reference":"jellyfin"}` \| `{"source":"lucide","lucide_name":"gift","fg_color":"#ffffff","bg_color":"#7c3aed"}` \| `{"source":"emoji","emoji":"🎁"}` | same as GET | 400 `icon_source_invalid` (missing, `upload`, or unknown; uploads use POST); fields of another source present → 400 `icon_source_invalid`. selfhst: 400 `icon_reference_invalid` (fails the regex or not in the index), 502 `icon_download_failed`, 400 `icon_image_invalid`, 503 `icon_library_unavailable`. lucide: 400 `icon_lucide_name_invalid`, 400 `icon_color_invalid`. emoji: 400 `icon_emoji_invalid`. |
| `POST /api/v1/proxy-hosts/:uuid/icon` | multipart, field `icon` | same as GET | 413 `icon_too_large` (file over 512 KiB, or request body over 512 KiB + 64 KiB framing headroom); 400 `icon_type_unsupported` (incl. SVG, with a message naming PNG/JPEG/WebP); 400 `icon_image_invalid`; 400 `icon_dimensions_too_large` |
| `DELETE /api/v1/proxy-hosts/:uuid/icon` | none | `{"message":"Icon removed"}` (idempotent: 200 even when no icon) | 404 host not found |

- The response carries `host_uuid` (the **proxy host** UUID from the path), never the icon row's own UUID (R7:
  no route accepts the icon UUID, and two different UUIDs in one body invite confusion).
- Any successful PUT/POST replaces the whole row: setting an emoji on a host that had an upload clears `data`,
  `sha256` and `source_ref`, and so on (enforced by `ProxyHostIcon.Validate`).
- Credential classes: all five `CredentialAPIKeyOK`, consistent with `PUT /proxy-hosts/:uuid`.
- `limit`: default 24, clamped to 1..50.
- **Search ranking:** case-insensitive. Exact name or reference match first, then prefix, then substring of name,
  reference or tags. Ties sort by name.
- **Suggestion from host name:** there is no separate endpoint. The frontend calls `library?q=<host name>&limit=1`
  when the picker opens on a host without an icon and shows the result as "Suggested".
- Audit: set/remove icon writes a security audit entry the same way other proxy host mutations do. The implementer
  reuses whichever audit helper `ProxyHostHandler.Update` uses; verify in `proxy_host_handler.go`. The audit
  detail names the source (and selfh.st reference or Lucide name), never image bytes.

#### 3.3.5 Changed: `GET /api/v1/uptime/monitors/summary` (management; admin + user)

- `MonitorSummary` (`backend/internal/services/uptime_summary_service.go:48`) gains
  `Icon *IconView \`json:"icon"\``: the launcher-style view (no`source_ref`) of the linked proxy host's icon, or
  `null` when the monitor has no `proxy_host_id` or the host has no icon. Additive field; nothing removed.
- Filled by one extra query, `HostIconService.Views(ctx, hostIDs)` (§3.4.2), the same function the launcher uses,
  over the `proxy_host_id`s of the loaded monitors. The image URL is the same `/api/v1/auth/host-icons/:uuid?v=…`;
  admin and user roles pass that route's access check (§3.3.3).
- The summary is cached for 30 s (`uptimeSummaryCacheTTL`), so a changed icon shows on the uptime page within
  30 s. Accepted: no cross-service cache invalidation is added for a cosmetic field.

### 3.4 Component design: backend

#### 3.4.1 New package `backend/internal/hosticon/`

`normalize.go`:

```go
const (
	MaxUploadBytes       = 512 << 10   // 512 KiB, applied to uploads and downloads
	MaxSourceSide        = 2048        // reject before full decode
	MaxSourcePixels      = 2048 * 2048 // 4,194,304 px; a full decode is at most ~16 MiB as NRGBA
	OutputMaxSide        = 256
	maxConcurrentDecodes = 2           // process-wide cap on full decodes in flight
)

var (
	ErrUnsupportedType = errors.New("unsupported image type")
	ErrInvalidImage    = errors.New("image could not be decoded")
	ErrTooLarge        = errors.New("image exceeds size limit")
	ErrDimensions      = errors.New("image dimensions exceed limit")
)

// Normalize validates raw image bytes and returns a PNG Charon encoded itself, scaled to fit OutputMaxSide.
// It waits for a decode slot; a cancelled ctx returns ctx.Err() without decoding.
func Normalize(ctx context.Context, raw []byte) ([]byte, error)
```

Steps: (1) `len(raw) > MaxUploadBytes` → `ErrTooLarge`. (2) `http.DetectContentType(raw[:min(512,len)])` must be
`image/png`, `image/jpeg` or `image/webp`, otherwise `ErrUnsupportedType`. SVG sniffs as `text/xml` or `text/plain`
and fails here. (3) `image.DecodeConfig` with the matching decoder registered (stdlib `image/png`, `image/jpeg`,
`golang.org/x/image/webp`); over the side or pixel limit → `ErrDimensions`. (4) Acquire a slot of a package-level
semaphore (`chan struct{}` of size `maxConcurrentDecodes`; `select` on `ctx.Done()`), then full `image.Decode`.
(5) If either side is over 256, scale with `golang.org/x/image/draw.CatmullRom` into an `image.NRGBA` that keeps the
aspect ratio. (6) `png.Encode` with `png.BestCompression`; release the slot. Wrap errors as
`fmt.Errorf("decode icon: %w", ErrInvalidImage)` and so on.

The limits are smaller than the logo/banner path on purpose: an icon is drawn at 64 px, so a 2048 px source loses
nothing, and the smaller limit plus the decode cap bound worst-case memory to about 2 × 16 MiB regardless of how many
requests arrive at once.

`glyph.go` (glyph sources, C7; no image code, no I/O):

```go
var (
	lucideNamePattern = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`) // max 64 chars checked separately
	colorPattern      = regexp.MustCompile(`^#[0-9a-fA-F]{6}$`)

	ErrLucideName = errors.New("invalid Lucide icon name")
	ErrColor      = errors.New("invalid colour")
	ErrEmoji      = errors.New("invalid emoji")
)

// NormalizeLucide validates a Lucide icon reference and returns it with colours lowercased.
func NormalizeLucide(name, fg, bg string) (string, string, string, error)
// NormalizeEmoji validates that s is exactly one emoji grapheme cluster (R17) and returns it trimmed.
func NormalizeEmoji(s string) (string, error)
```

- `NormalizeLucide` does **not** check the name against Lucide's icon list: the backend does not ship that list,
  and names change across `lucide-react` upgrades. The picker offers only names from the bundled `iconNames`, and
  the launcher falls back to the letter avatar for a name the bundle does not know (R16). The regex is enough to
  keep the value inert (it is only ever passed as a `name` prop to `DynamicIcon`, a key lookup).
- `NormalizeEmoji`: `strings.TrimSpace`; `len(s)` in 1..64 (64, not 32: a 7-code-point ZWJ sequence can be 35 bytes); `uniseg.GraphemeClusterCount(s) == 1`
  (`github.com/rivo/uniseg`, new direct dependency, MIT, used by most Go terminal libraries); every rune must be
  outside `unicode.C` (control, format, private use, surrogates; Go's `unicode.C` does not include unassigned code points) **except** U+200D, U+FE0F, U+20E3 and
  U+E0020–U+E007F; and at least one rune is in `unicode.So` or the cluster ends in U+20E3 (keycaps such as `1️⃣`).
  This rejects plain letters and digits, bidi overrides (U+202E is `Cf`), zero-width tricks and multi-character
  strings. Table tests: `🎁`, `👨‍👩‍👧‍👦` (ZWJ family), `👍🏽` (skin tone), `🇩🇪` (flag), `🏴󠁧󠁢󠁳󠁣󠁴󠁿` (tag
  sequence), `1️⃣` accepted; `""`, `"a"`, `"ab"`, `"🎁🎁"`, `"‮🎁"`, `"🎁\u0000"`, a 65-byte string rejected.

`library.go`:

```go
const selfhstBaseURL = "https://cdn.jsdelivr.net/gh/selfhst/icons@main" // the only host icons are fetched from

var referencePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,63}$`)

type LibraryEntry struct { Reference, Name string; tags string }

type Library struct {
	client      *http.Client  // network.NewSafeHTTPClient(WithTimeout(10s)); no redirects
	baseURL     string        // selfhstBaseURL in production; tests override via newLibraryForTest
	now         func() time.Time
	mu          sync.Mutex    // guards the fields below; never held during network I/O
	entries     []LibraryEntry
	byRef       map[string]LibraryEntry
	fetched     time.Time
	lastFailure time.Time     // when the last refresh failed; drives the retry backoff
	inflight    chan struct{} // non-nil while a refresh runs; closed when it ends
	ttl         time.Duration // 24h
	retryAfter  time.Duration // 5m
}

func NewLibrary() *Library
func (l *Library) Search(ctx context.Context, q string, limit int) ([]LibraryEntry, error)
func (l *Library) Fetch(ctx context.Context, reference string) ([]byte, error) // returns Normalize()d PNG
func (l *Library) PreviewURL(reference string) string
```

- Index: `GET baseURL + "/index.json"`, body capped with `io.LimitReader` at 8 MiB (`+1` byte detects overflow →
  error). Decode into a slim struct (`Name`, `Reference`, `Tags`). Drop entries whose reference fails
  `referencePattern`.
- **Shared refresh (single-flight, detached):** `ensureIndex(ctx)` takes `mu`, and if the index is fresh, returns
  it. If a refresh is in flight, it releases `mu` and waits on `inflight` **or** `ctx.Done()`, so a waiter whose own
  request is cancelled leaves without affecting anyone else. Otherwise it starts one refresh goroutine on its own
  `context.WithTimeout(context.Background(), 10*time.Second)` (not the caller's context, so one cancelled admin
  request cannot fail every other waiter), stores `inflight`, releases `mu`, and waits the same way. The goroutine
  stores the result (or `lastFailure`) under `mu` and closes `inflight`.
- **Failure backoff:** while `now - lastFailure < retryAfter` (5 min), no new refresh starts: a stale cached copy
  is served (warning logged once per failed attempt), or with no cache `ErrLibraryUnavailable` is returned at once.
  An offline Charon therefore costs one 10 s attempt per 5 min, not one per keystroke-debounced search.
- `Fetch`: the reference must match the pattern **and** be in `byRef` (`ErrUnknownReference`). The URL is
  `baseURL + "/webp/" + reference + ".webp"` (built only from the constant and a validated reference). Non-200 →
  `ErrDownloadFailed`. Body capped at `MaxUploadBytes+1`. Then `Normalize(ctx, body)`. The icon download itself
  uses the request context, so a cancelled request stops it.
- The base URL is not configurable at runtime (no env var, no setting). Tests use an unexported constructor in an
  `export_test.go` file with an `httptest` server, `network.WithAllowLocalhost()` and an injectable clock. Tests:
  concurrent searches cause one index fetch; a cancelled waiter returns `ctx.Err()` while the others still get the
  index; after a failure, a search within 5 min makes no request (counting handler) and one after 5 min does.

#### 3.4.2 New service `backend/internal/services/host_icon_service.go`

```go
type HostIconService struct{ db *gorm.DB }

var ErrHostNotFound = errors.New("proxy host not found")

func NewHostIconService(db *gorm.DB) *HostIconService
// Set replaces the host's icon with icon (Source and that source's fields set; Data already normalised).
func (s *HostIconService) Set(hostID uint, icon models.ProxyHostIcon) (*models.ProxyHostIcon, error) // upsert by proxy_host_id
func (s *HostIconService) Get(hostID uint) (*models.ProxyHostIcon, error)  // includes Data
func (s *HostIconService) Meta(hostID uint) (*models.ProxyHostIcon, error) // Omit("data")
func (s *HostIconService) Delete(hostID uint) error
// Views returns the launcher-style IconView of each listed host that has an icon. One query, joined to proxy_hosts
// for the UUID; never selects data. Used by the launcher (§3.4.3) and the uptime summary (§3.3.5).
func (s *HostIconService) Views(ctx context.Context, hostIDs []uint) (map[uint]IconView, error)
// ViewOf builds the IconView of one row; withSourceRef is true for management responses.
func ViewOf(hostUUID string, icon *models.ProxyHostIcon, withSourceRef bool) IconView
func IconURL(hostUUID, version string) string // "/api/v1/auth/host-icons/<uuid>?v=<version>"
```

- **No network or image work inside the write lock.** The database has one connection, so a 10 s fetch or a decode
  inside `WithWriteLock` would stall every other write. The handler downloads/decodes (`Library.Fetch`,
  `hosticon.Normalize`) or validates (`NormalizeLucide`, `NormalizeEmoji`) first, then calls `Set` with the
  finished row. `Set` only computes `SHA256` (image sources), calls `icon.Validate()`, and writes.
- `Set` runs in `WithWriteLock(s.db, &models.ProxyHostIcon{}, …)`, matching the pattern in
  `proxyhost_service.go`. Inside the transaction it first re-reads the host by id; if the host is gone (deleted
  while the icon was being fetched) it returns `ErrHostNotFound`, which the handler maps to 404, instead of
  surfacing a raw foreign-key error. It generates a UUID on insert and keeps the existing UUID on replace, and
  writes every column with `Select("*")` so a source switch clears the previous source's columns.
- **Delete (R13):** `ProxyHostService.DeleteSnapshot` reads the icon row (with `Data`) into the snapshot, then runs
  an explicit `tx.Where("proxy_host_id = ?", id).Delete(&models.ProxyHostIcon{})` before the host delete. The FK
  cascade backs this up; it is not the only guard, because the delete has to hold even if FK enforcement is ever
  paused. Unit test: deleting a host removes its icon.
- **Refused delete puts the icon back (R2 from review):** `ProxyHostSnapshot` (`host_restore.go:23`) gains
  `Icon *models.ProxyHostIcon`. Only `DeleteSnapshot` fills it, through a new `readHostIcon(tx, id)` helper;
  `readProxyHostSnapshot` (used by update/create rollback comparisons) does not load it, so no BLOB is read on
  every host update. `storedStateOf` sets `Icon = nil`, so `sameStoredState` never compares icons (icon state is
  not part of a host's configuration and is changed only through the icon routes). `ReinsertDeleted`, after the
  host and locations are re-inserted, deletes any `proxy_host_icons` row for that host id (defensive, like the
  locations) and, when `snap.Icon != nil`, re-inserts it with `insertKeepingValues` (original `id`, `uuid`,
  `data`, `sha256`, timestamps). Test (`host_restore_test.go` + handler test): a delete whose Caddy apply fails
  leaves the icon row byte-identical (same id, UUID, SHA256), and `GET /auth/host-icons/:uuid` still serves it.
- **Refused create (symmetry):** `RemoveCreated` (`host_restore.go:126`) also runs
  `tx.Where("proxy_host_id = ?", id).Delete(&models.ProxyHostIcon{})` before deleting the host, for the same
  reason it already deletes monitors: something may have attached to the new host before the refusal (here, an
  icon PUT racing the create's Caddy apply). Without it the host delete would fail on the FK or, with FK paused,
  leave an orphan. Test: a refused create with an icon set in between removes both.

#### 3.4.3 Launcher listing `backend/internal/services/launcher.go`

```go
type LauncherHost struct {
	UUID string    `json:"uuid"`
	Name string    `json:"name"`
	URL  string    `json:"url"`
	Icon *IconView `json:"icon"` // null when the host has no icon
}

// LauncherHosts lists the hosts user may open from the launcher (R6, R7).
func LauncherHosts(ctx context.Context, db *gorm.DB, icons *HostIconService, user *models.User) ([]LauncherHost, error)
```

`IconView` (§3.3.1) lives in `backend/internal/services/host_icon_service.go` next to `ViewOf`.

`GetAccessibleHosts` becomes: load the user with `PermittedHosts` → `LauncherHosts` → JSON. On error, use
`respondInternalError` (existing helper) instead of an ad-hoc message.

#### 3.4.4 Model helpers (foundation, C4)

`backend/internal/models/proxy_host.go`:

```go
// LaunchDomain returns the first domain that is not a wildcard, or "" when every domain is a wildcard.
func (h *ProxyHost) LaunchDomain() string
// PublicURL returns scheme://domain for the given domain: https when SSLForced, else http.
func (h *ProxyHost) PublicURL(domain string) string
// FirstDomain returns the first trimmed domain ("" when none).
func (h *ProxyHost) FirstDomain() string
// DisplayName returns Name, or domain when Name is blank.
func (h *ProxyHost) DisplayName(domain string) string
```

Replace the three copies in `uptime_service.go` with `host.PublicURL(host.FirstDomain())`, and the `newName`
fallback (`uptime_service.go:1189-1192`) with `host.DisplayName(host.FirstDomain())`. The launcher calls
`host.DisplayName(host.LaunchDomain())`. `DisplayName` takes the fallback domain as a parameter, like `PublicURL`,
because the two callers deliberately differ: uptime uses the first domain (wildcard included) and the launcher the
first non-wildcard one. Uptime behaviour does not change, so the existing uptime tests stay green.

`backend/internal/models/user.go`:

```go
func (m PermissionMode) IsValid() bool
// DefaultPermissionMode is the mode a new account gets when none is requested: pass-through accounts start with
// nothing granted (GitHub #2201); other roles keep allow_all.
func DefaultPermissionMode(role UserRole) PermissionMode
```

`backend/internal/api/handlers/user_handler.go`: a new helper
`resolveNewUserPermissionMode(role models.UserRole, requested string) (models.PermissionMode, bool)` replaces both
duplicated blocks. Invalid → 400 `{"error":"Invalid permission mode"}`.

#### 3.4.5 Handler `backend/internal/api/handlers/host_icon_handler.go`

```go
type HostIconHandler struct {
	hosts   *services.ProxyHostService
	icons   *services.HostIconService
	library hosticon.IconLibrary // interface {Search; Fetch; PreviewURL} so handler tests use a fake
	db      *gorm.DB             // user + permitted-host load for Serve
}

func NewHostIconHandler(db *gorm.DB, hosts *services.ProxyHostService, icons *services.HostIconService, lib hosticon.IconLibrary) *HostIconHandler
func (h *HostIconHandler) RegisterManagementRoutes(r *gin.RouterGroup) // library + 4 proxy-hosts/:uuid/icon routes
func (h *HostIconHandler) Serve(c *gin.Context)                          // GET /auth/host-icons/:uuid
```

- **Multipart reading, shared helper with the existing defects fixed (C4):** extract the read sequence from
  `ImageUploadHandler.UploadAsset` into `backend/internal/api/handlers/multipart_upload.go`, but **fix** the four
  defects listed in §2.2 rather than copy them:

  ```go
  // multipartHeadroom is the room allowed on top of the file for multipart boundaries and part headers.
  const multipartHeadroom = 64 << 10

  // ErrFileTooLarge reports a file (or request body) over the limit; callers answer 413.
  var ErrFileTooLarge = errors.New("file too large")

  // readMultipartFile reads one file field of at most maxBytes from a multipart request. It never keeps temp files.
  func readMultipartFile(c *gin.Context, field string, maxBytes int64) ([]byte, error)
  ```

  1. `c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, maxBytes+multipartHeadroom)`, so framing does
     not eat into the file's own limit.
  2. `ParseMultipartForm(maxBytes)`; immediately `defer` a cleanup that calls `c.Request.MultipartForm.RemoveAll()`
     when the form is non-nil (temp files removed on every path). This cleanup is **required**, not
     defense-in-depth: because `middleware.RequestID()` swaps `c.Request` for a `WithContext` copy, `net/http`'s own
     `finishRequest` cleanup never sees this form (§2, `image_upload_handler.go` row, defect (4)). It matters most for icons: the in-memory cap is
     512 KiB but the body may reach ~576 KiB, so a file part can spill to a temp file. The helper's temp-file test
     (below) must run through a gin router that has `middleware.RequestID()` installed (the same as `BaseChain`), not
     a bare test router, so this exact path is exercised and cannot silently regress.
  3. An error that `errors.As` to `*http.MaxBytesError` → `ErrFileTooLarge`. A missing field → a distinct
     `errMissingField` (400).
  4. Read the file with `io.ReadAll(io.LimitReader(file, maxBytes+1))`, then **check `len(data) > maxBytes`** →
     `ErrFileTooLarge`. This is the check that actually isolates the file's own size.

  The caller sniffs the content type from the returned bytes. Logo/banner keep their messages and status codes
  (`ErrFileTooLarge` → 413 "file exceeds 2 MB limit"); their existing tests stay the regression guard, plus new
  helper tests in `multipart_upload_test.go`: exactly `maxBytes` accepted; `maxBytes+1` rejected with
  `ErrFileTooLarge`; a body over `maxBytes+headroom` rejected with `ErrFileTooLarge`; missing field; temp files
  removed (a form over the in-memory threshold leaves no `multipart-*` file in `os.TempDir()`, checked with
  `t.Setenv("TMPDIR", t.TempDir())`, request sent through a gin engine with `middleware.RequestID()` installed). For icons, `ErrFileTooLarge` maps to 413 `icon_too_large`; C6 handler tests
  assert an upload of exactly 512 KiB (a valid PNG padded with a trailing ancillary chunk) is accepted and 512 KiB +
  1 byte is rejected with 413 `icon_too_large`.
- Map the `hosticon` sentinel errors (including `ErrLucideName`, `ErrColor`, `ErrEmoji`),
  `services.ErrHostNotFound` and `ErrFileTooLarge` to the HTTP codes in §3.3.4 with one `respondIconError(c, err)`
  function.
- **PUT body:** one request struct with `source` plus every source's fields; the handler switches on `source` and
  rejects fields of another source with 400 `icon_source_invalid` (strict, so a client bug can't send a half-mixed
  body that silently drops data). Order per source: validate → (selfh.st: `Library.Fetch`) → `Set`.
- Routes are wired in `routes.go`. Management: `hostIconHandler.RegisterManagementRoutes(management)`. authSession:
  `authSession.GET("/host-icons/:uuid", hostIconHandler.Serve)`. Gin resolves
  `/proxy-hosts/:uuid/icon` alongside the existing `/proxy-hosts/:uuid` and the static siblings. Add a route
  resolution test like `routes_backup_test.go`.

### 3.5 Component design: frontend

#### 3.5.1 Types and API

- `frontend/src/api/users.ts` (**C4**): export `type UserRole = 'admin' | 'user' | 'passthrough'` and use it
  everywhere the literal is repeated (§2.1), including `AuthContextValue.ts`'s `User.role`.
- `frontend/src/api/users.ts` (**C5**): export `defaultPermissionMode(role: UserRole): PermissionMode` (mirrors the
  server's `DefaultPermissionMode`; used by the invite modal, §3.5.6) + unit test.
- New `frontend/src/api/hostIconTypes.ts` (**C9**): the `IconView` discriminated union, shared by the launcher, the
  picker and the uptime card:

  ```ts
  export type IconView =
    | { source: 'selfhst' | 'upload'; url: string; source_ref?: string }
    | { source: 'lucide'; lucide_name: string; fg_color: string; bg_color: string }
    | { source: 'emoji'; emoji: string }

  export type SetIconRequest =
    | { source: 'selfhst'; reference: string }
    | { source: 'lucide'; lucide_name: string; fg_color: string; bg_color: string }
    | { source: 'emoji'; emoji: string }
  ```

- New `frontend/src/api/launcher.ts`:
  `getAccessibleHosts(): Promise<{ hosts: LauncherHost[]; permission_mode: PermissionMode }>`,
  `checkHostAccess(uuid: string)`. Add `checkHostAccess` only if something calls it. Nothing does today, so **do
  not add it** (YAGNI). The backend route stays for API clients.
- New `frontend/src/api/hostIcons.ts`: `searchIconLibrary(q, limit)`, `getHostIcon(uuid)` (returns
  `{ host_uuid, icon, updated_at } | null`, null on 404), `setHostIcon(uuid, req: SetIconRequest)` (one PUT for
  selfh.st, Lucide and emoji), `uploadHostIcon(uuid, file)`, `deleteHostIcon(uuid)`.
- `frontend/src/api/uptime.ts` (**C11**): `MonitorSummary` gains `icon?: IconView | null`.
- Hooks: `frontend/src/hooks/useLauncher.ts` (`useAccessibleHosts`) and `frontend/src/hooks/useHostIcon.ts`
  (`useHostIcon(uuid)`, `useIconLibrarySearch(q)` with `useDebouncedValue` 300 ms and `enabled: q.trim().length > 0`,
  plus mutations that invalidate `['host-icon', uuid]`, `['accessible-hosts']` and `['uptimeSummary']`; the server-side summary cache may still serve the old icon for up to 30 s, §3.3.5).

#### 3.5.2 Routing (bug fix)

`frontend/src/App.tsx`:

```tsx
<Route path="/" element={
  <SetupGuard>
    <RequireAuth>
      <RequireRole allowed={['admin', 'user']}>
        <Layout><Outlet /></Layout>
      </RequireRole>
    </RequireAuth>
  </SetupGuard>
}>
```

- Remove `RequireRole allowed={['admin','user']}` from the `settings` route (now redundant). Keep the admin-only
  guards; they still redirect the `user` role to `/`.
- `frontend/src/components/Layout.tsx`: delete the passthrough filter line and its comment.
- `/passthrough` stays `RequireAuth` only. Admins and users may open it to preview what a passthrough user sees, so
  no role guard is added there.
- `frontend/src/pages/UsersPage.tsx:573`: simplify to `const showApiKeySection = isSelf` (the passthrough branch is
  unreachable). Update the matching unit test.

#### 3.5.3 Sign-in destination

- `AuthContextValue.ts`: `login: (token?: string) => Promise<User | null>`. `AuthContext.tsx` returns the fetched
  user (or null). Existing callers that ignore the value still compile.
- New pure helper `frontend/src/utils/postLoginPath.ts`:
  `postLoginPath(from: unknown, role: User['role'] | undefined): string` implements R2. It is typed with
  `User['role']` (from `AuthContextValue.ts`), not `UserRole`, because C2 lands before the `UserRole` export (C4);
  after C4 the two are the same type, so nothing changes. It is internal-only: it accepts a `Location`-like
  `{pathname, search, hash}` whose pathname starts with `/`, does not start with `//`, contains no `\` and no
  control characters (U+0000–U+001F, U+007F), and is not `/login`, `/setup` or `/accept-invite`. Browsers treat
  `\` like `/` in some URL positions (`/\evil.example` can become protocol-relative), so it is refused as defense
  in depth even though `navigate()` keeps paths same-origin. Tests cover `//x`, `/\x`, `/%0d`-decoded control
  characters, `/login?x`, a non-object `from`, and each role's home.
- `Login.tsx` `finishSignIn(signedInUser)`: the `rd` branch is unchanged. The fallback becomes
  `navigate(postLoginPath(location.state?.from, signedInUser?.role ?? user?.role), { replace: true })`. The
  already-signed-in `rd` path passes `user`.

#### 3.5.4 Launcher page `frontend/src/pages/PassthroughLanding.tsx` (rewrite)

- Header: Charon logo, heading `passthrough.title` ("Your apps"), user name, and the logout button (kept). The
  heading keeps `tabIndex={-1}` focus-on-mount.
- Body: `useAccessibleHosts()`.
  - Loading → skeleton grid.
  - Error → `Alert` with `passthrough.loadError` and a retry button.
  - Empty → `passthrough.empty` ("No apps have been shared with you yet. Ask the person who runs this server.").
  - Otherwise a responsive grid (`grid-cols-2 sm:grid-cols-3 md:grid-cols-4`) of `LauncherTile`.
- New `frontend/src/components/LauncherTile.tsx`: an `<a href={safeHref(url)}>` that wraps a 64×64 icon and the
  name. It opens in the same tab (non-technical users; the back button returns). The icon is
  `<HostIconGlyph icon={icon} size={64} fallback={<LetterAvatar name={name} />} />` (§3.5.7), decorative
  (`alt=""`/`aria-hidden`), because the link text is the name. Without an icon, when the image `onError`s, or when a
  Lucide name is unknown to the bundle, it shows the letter avatar: the first grapheme of the name uppercased, with
  a background colour derived from a hash of the name.
- `safeHref`: render the anchor only if `new URL(url).protocol` is `http:` or `https:`; otherwise render a disabled
  tile. This is defense in depth; the server already builds the URL.
- Sorting comes from the server (R6). The client does not sort again.
- Passive UI: no banners and no nudges (memory note "Passive UI, No Nudges").

#### 3.5.5 Icon picker `frontend/src/components/HostIconPicker.tsx` (new), used by `ProxyHostForm.tsx`

- Place it directly under the Name field.
- Props: `{ hostUuid?: string; hostName: string; pending: PendingIcon | null; onPendingChange(p): void }`, where

  ```ts
  type PendingIcon =
    | { kind: 'set'; request: SetIconRequest; preview: IconView } // selfh.st, Lucide, emoji (one PUT)
    | { kind: 'upload'; file: File; previewUrl: string }          // object URL, revoked on change/unmount
    | { kind: 'remove' }
  ```

- Shows the current icon (`useHostIcon(hostUuid)`, drawn with `HostIconGlyph`) or the letter fallback, plus a
  **Change** button and a **Remove** button. **Change** opens a dialog (`components/ui/Dialog.tsx`) with four tabs
  (`components/ui/Tabs.tsx`), in this order, each ending in a live preview tile at launcher size:
  1. **Library** (selfh.st): search box (prefilled with `hostName`), a "Suggested" first result when the host has
     no icon, a result grid (thumbnail via `preview_url` with `referrerPolicy="no-referrer"`), and the CC BY
     attribution line. On 503 the tab shows the "can't be reached right now" message and points to the other tabs.
  2. **Upload**: `<input type="file" accept="image/png,image/jpeg,image/webp">`. The client pre-checks size
     (≤512 KiB) and type for fast feedback; the server is the authority.
  3. **Symbol** (Lucide): a search box over `iconNames` from `lucide-react/dynamic` (substring match on the
     kebab-case name with `-` treated as a space, first 60 results, rendered with `DynamicIcon` in a plain grid; at 60
     items no virtualisation is needed); a **Foreground** and **Background** colour field, each a row of 8 preset swatches
     taken from the app's Tailwind palette plus `<input type="color">` for a custom value (same pattern as
     `ProxyGroupForm.tsx:159`). Defaults: foreground `#ffffff`, background `#4f46e5`. A non-blocking hint appears
     under the preview when the WCAG contrast ratio of the two colours is below 3:1 ("These colours may be hard to
     tell apart"); it is information, not a validation error.
  4. **Emoji**: a single text input (`maxLength` not used, because emoji lengths vary in UTF-16) that keeps only
     the first grapheme (`Intl.Segmenter`, `granularity: 'grapheme'`) and shows the preview; the OS emoji keyboard
     is the picker (no emoji-picker dependency). A client pre-check mirrors R17 loosely (one grapheme, contains an
     `\p{Extended_Pictographic}` or keycap); the server is the authority.
  - Choosing in any tab sets `pending` and closes the dialog; nothing is saved until the form is saved.
- The Library and Upload tabs keep the existing hardening path on the server unchanged; the Symbol and Emoji tabs
  send only text.
- The choice stays pending until the form is saved. `ProxyHostForm`'s submit chain then:
  1. Saves the host (existing call).
  2. If `pending` is set, calls the icon endpoint with the saved host's UUID. For new hosts the UUID comes from the
     create response.
  3. If the icon call fails after the host saved, shows `toast.error(t('proxyHosts.icon.saveFailedHostSaved'))` and
     keeps the host. The host save is not rolled back.
- Library thumbnails load directly from jsDelivr in the **admin's** browser only (Design Decision D5, resolved).
  The launcher never does this. Lucide glyphs come from Charon's own bundle in every view.
- Keep the picker logic in its own component and hook. `ProxyHostForm.tsx` is already 1757 lines, so it gets only
  the field, the pending state and the submit-chain call.

#### 3.5.6 Permissions explanation (R15)

`frontend/src/pages/UsersPage.tsx` `HostAccessList`:

- Each host row gets a small badge: `users.grantEnforced` ("Sign-in required") when `forward_auth_enabled`, else
  `users.grantListedOnly` ("Listed only").
- A short paragraph above the list (`users.grantMeaningHelp`) says: "With Require Charon sign-in on, this list
  decides who can open the app. With it off, the app stays reachable by anyone who has its address and this list
  only decides whether it appears on the person's app page."
- The paragraph is shown in both the invite modal and the permissions modal (shared component, so one change).
- Invite modal: `setRole` handler also calls `setPermissionMode(defaultPermissionMode(newRole))` and clears
  `selectedHostUuids` (R5).

#### 3.5.7 Shared icon renderer `frontend/src/components/HostIconGlyph.tsx` (new, C9)

One component draws an `IconView` everywhere (launcher tile, picker preview, uptime card), so there is one icon
system on the client:

```tsx
interface HostIconGlyphProps {
  icon: IconView | null | undefined
  size: number                 // px; 64 launcher, 40 picker, 24 uptime card
  fallback: ReactNode          // shown for null, image error, or unknown Lucide name; may be null
}
```

- `selfhst`/`upload` → `<img src={icon.url} alt="" width/height={size} loading="lazy" onError={showFallback}>`,
  `object-contain`. The `src` is used only if it starts with `/api/v1/auth/host-icons/` (defense in depth; the
  server builds it).
- `lucide` → a rounded square `style={{ backgroundColor: bg, color: fg }}` holding
  `<DynamicIcon name={lucide_name} size={size * 0.6} aria-hidden fallback={() => fallback} />`. Colours are
  re-checked against `^#[0-9a-f]{6}$` on the client and replaced by the defaults if they fail. React applies `style`
  through the CSSOM, and the UI CSP already allows inline styles (`style-src 'self' 'unsafe-inline'`), so no CSP
  change. `lucide_name` is checked with `iconNames.includes(...)` (lazy-loaded with the component) before
  rendering; an unknown name renders `fallback`.
- `emoji` → `<span aria-hidden style={{ fontSize: size * 0.7 }}>{icon.emoji}</span>` inside the same
  rounded square (neutral `bg-gray-100 dark:bg-gray-700`, `overflow-hidden`, so a cluster with stacked combining
  marks cannot paint outside the box). Plain React text: escaped, no HTML.
- **Bundle:** `HostIconGlyph`'s Lucide branch is split into `LucideGlyph.tsx` and loaded with `React.lazy`, so the
  `lucide-react/dynamic` map is fetched only on pages that show a Lucide icon. `vite.config.ts` `manualChunks` must
  stop forcing every `node_modules/lucide-react` module into `vendor-ui`. Four kinds of module must stay out of it:
  the per-icon modules (`/dist/esm/icons/`), the ~152 KB icon map (`dynamicIconImports.mjs`, both the root re-export
  and `dist/esm/`), the package entry `lucide-react/dynamic.mjs`, and `dist/esm/DynamicIcon.mjs`. The last two
  import `dynamicIconImports.mjs` statically, so leaving either in `vendor-ui` (loaded on every page) would make
  `vendor-ui` pull the map in eagerly. The `vendor-ui` rule therefore becomes a path-based exclusion (simpler and
  more predictable than a `getModuleInfo` importer check):

  ```ts
  const isLazyLucide = (id: string) =>
    id.includes('node_modules/lucide-react/') &&
    (id.includes('/dist/esm/icons/') ||
      id.includes('dynamicIconImports') ||
      id.includes('DynamicIcon') ||
      id.includes('/lucide-react/dynamic'))
  // vendor-ui: @radix-ui, or lucide-react && !isLazyLucide(id)
  ```

  Excluded modules fall through to Rolldown's default chunking, so the map, `DynamicIcon` and each per-icon module
  land only in the lazy `LucideGlyph` graph (statically imported icons still end up in the chunks that use them;
  shared helpers such as `Icon.mjs`/`createLucideIcon.mjs` stay in `vendor-ui`). **C9 gate** (on `npm run build`
  output, scripted in the commit's validation, not by eye): (1) collect the initial chunk set: every
  `<script type="module">` and `<link rel="modulepreload">` in `dist/index.html`, plus the static imports of those
  chunks, transitively; (2) check by module identity, not by searching minified text — `vite.config.ts:43` already
  sets `build.sourcemap: true`, so read each initial chunk's `.js.map` and fail if any entry in `sources` matches
  `isLazyLucide`, or (equivalently) read `chunk.moduleIds` from a small `generateBundle` plugin; searching the built
  JS for the strings `dynamicIconImports`/`DynamicIcon` is not reliable, since minification can rename the first and
  Vite's preload-dependency helper can legitimately write the second into an importing chunk's strings even when
  nothing loads eagerly. This is the final version of the gate — the two earlier drafts (growth-bound on `vendor-ui`
  alone, then text-search on the full initial set) were each shown not to catch the real failure mode; (3) the
  total size of the initial set must not grow, measured against the build from C9's
  parent commit, by more than a bound well below the ~152 KB map (for example ≤ 10 KB) — excluding
  `locales/en/translation.json` from the comparison, or sizing the bound to absorb it, since C9 legitimately adds
  new `proxyHosts.icon.*` translation strings there and that file is imported directly by `src/i18n.ts:6`, making it
  part of the initial set regardless of this feature's lazy-loading. A size check on `vendor-ui` alone is not
  enough: `vendor-ui` shrinks when per-icon modules leave it, even if it still statically imports a separate chunk
  holding the map.

#### 3.5.8 Uptime monitor card icon `frontend/src/pages/Uptime.tsx` `MonitorCard` (C11)

Display-only: the card shows the linked proxy host's icon when one is set, using `monitor.icon` from the summary
(§3.3.5) and `HostIconGlyph`. No new requests beyond the image URL for image sources.

**Current layout** (`Uptime.tsx:110-255`): the card is `p-4` with a 4 px status-coloured left border. Row 1
(`flex items-center justify-between mb-4`): the name `h3` (`text-lg`, `flex-1 min-w-0 truncate`) on the left; on
the right a `shrink-0` cluster of the status badge (`min-w-[90px]` pill), and for managers the refresh and settings
buttons. Row 2: URL link, type chip, 24 h uptime chip. Row 3: a two-column grid (latency, last check). Row 4: the
heartbeat bar. Cards sit in a `grid-cols-1 md:grid-cols-2 lg:grid-cols-3` grid.

**Change (row 1 only):**

- Wrap the icon and the `h3` in a new left group `div.flex items-center gap-2 flex-1 min-w-0`; the `h3` keeps
  `min-w-0 truncate` (it no longer needs `flex-1` itself, the group has it).
- The icon is `HostIconGlyph size={24}` with `shrink-0 rounded`, vertically centred. 24 px fits inside the 28 px
  line box of `text-lg`, so row height and the card's total height do not change.
- The name loses 32 px of width (24 px icon + 8 px gap) and truncates that much sooner; on a 3-column desktop card
  the name area goes from roughly 190 px to 158 px. To keep a truncated name readable, the `h3` gets
  `title={monitor.name}`.
- Nothing else moves: the status badge, buttons, the status border, rows 2-4 keep their position and size. Row 2 is
  **not** indented under the name; it stays flush left, as today.
- **No icon → the row renders as today**, with no placeholder: when `monitor.icon` is null the `h3` is rendered
  exactly as now (no wrapper), and `fallback={null}` is passed for the icon case. Image error or unknown Lucide name also renders
  nothing. Reason for not using the launcher's letter avatar here: on the uptime page the name is the primary
  label and is already shown in full beside it, many monitors (TCP, manual, remote server) can never have an icon,
  and a letter on only some cards would add noise without adding identity. The launcher differs because the tile
  *is* the icon.
- Tests (`Uptime*.test.tsx`): a card with an image icon renders the `img` with the host-icons URL; with a Lucide
  icon renders an svg; with an emoji renders the text; with `icon: null` the card's row 1 markup equals today's
  (snapshot of the header row), and an image `onError` removes the icon.

### 3.6 Data flow

```mermaid
sequenceDiagram
  participant B as Passthrough browser
  participant UI as Charon SPA
  participant API as Charon API
  participant DB as SQLite
  B->>UI: open https://charon/ (or any admin path)
  UI->>UI: RequireAuth → RequireRole(admin,user) → Navigate /passthrough
  UI->>API: GET /auth/accessible-hosts (cookie)
  API->>DB: user+permitted, enabled hosts, icon views (no blobs): 3 queries
  API-->>UI: hosts[{uuid,name,url,icon}]
  Note over UI: lucide / emoji tiles render from the inline icon fields: no request
  UI->>API: GET /auth/host-icons/:uuid?v=… (per image tile; browser-cached 24h)
  API->>DB: icon row (CanAccessHost re-checked)
  API-->>UI: image/png (nosniff, CSP sandbox)
  B->>B: click tile → https://app.example.com
  Note over B: If the host enforces sign-in and no gateway cookie exists, the existing<br/>gateway redirects to /login?rd=…, Login sees the signed-in user and returns to the app (R3)
```

```mermaid
sequenceDiagram
  participant A as Admin browser
  participant API as Charon API
  participant CDN as cdn.jsdelivr.net (fixed)
  A->>API: GET /host-icons/library?q=jellyfin
  API->>CDN: GET /gh/selfhst/icons@main/index.json (cached 24h, ≤8 MiB)
  API-->>A: icons[{reference,name,preview_url}] + attribution
  A->>CDN: thumbnails (admin browser only, no-referrer; D5)
  A->>API: PUT /proxy-hosts/:uuid/icon {source:"selfhst",reference:"jellyfin"}
  API->>API: regex + index membership
  API->>CDN: GET /gh/selfhst/icons@main/webp/jellyfin.webp (no redirects, ≤512 KiB)
  API->>API: Normalize → PNG ≤256px (outside the DB write lock)
  API->>API: Set: write lock → host exists? → upsert proxy_host_icons
  API-->>A: {host_uuid,icon,updated_at}
  A->>API: PUT /proxy-hosts/:uuid/icon {source:"lucide",lucide_name:"gift",fg_color,bg_color}
  API->>API: NormalizeLucide (regex, colours) → Set (no network, no image code)
  API-->>A: {host_uuid,icon,updated_at}
```

### 3.7 Security considerations (new feature surface: file handling + outbound fetch)

**Surface by source.** Only the two image sources handle files or reach the network; their hardening below is
unchanged by the Lucide/emoji addition, which is purely additive.

| Source | File handling | Outbound fetch | Stored / served |
| --- | --- | --- | --- |
| `selfhst` | decode + re-encode | server → fixed jsDelivr base (admin-triggered) | PNG bytes, served by `host-icons` |
| `upload` | decode + re-encode | none | PNG bytes, served by `host-icons` |
| `lucide` | **none** | **none** | ≤64-char name + two `#rrggbb` strings; drawn from Charon's own bundle |
| `emoji` | **none** | **none** | one validated grapheme (≤64 bytes); rendered as React text |

| Risk | Mitigation | Test |
| --- | --- | --- |
| Stored script via SVG or a polyglot file | SVG and every non-PNG/JPEG/WebP type are refused by sniffing, not by extension or client Content-Type. Every accepted image is **decoded and re-encoded** to PNG by Go, so user bytes are never stored or served. Served with `nosniff` and `CSP: default-src 'none'; sandbox`, and always as `image/png`. | `hosticon` table tests: SVG with `<script>`, SVG without script, HTML, GIF, PNG with trailing HTML payload (output must not contain it), truncated PNG, valid PNG/JPEG/WebP |
| Decompression bomb / memory exhaustion | 512 KiB file cap (checked on the file's own bytes, with a separate framing headroom on the body), `MaxBytesReader` before parsing, `DecodeConfig` caps of 2048 px per side and 4 MP **before** full decode, and at most 2 full decodes in flight process-wide | Tests: 10000×10000 PNG (small file) → `ErrDimensions`; 2049×1 → `ErrDimensions`; exactly 512 KiB accepted, +1 byte → 413; a third concurrent `Normalize` waits and honours ctx cancellation |
| Multipart temp files left on disk during processing | Shared helper defers `MultipartForm.RemoveAll()`. This is the only cleanup: `middleware.RequestID()` replaces `c.Request` with a `WithContext` copy, so `net/http`'s `finishRequest` never sees the form | Helper test with `TMPDIR` set to a test directory, a part large enough to spill to disk, run through a router with `middleware.RequestID()` installed; asserts the directory is empty afterwards |
| Glyph value injection (Lucide name, colours, emoji) | Strict server validation (§3.4.1 `glyph.go`): name regex, colour regex, one emoji grapheme with no control/format/bidi characters. The client only ever uses the name as a lookup key into the bundled `dynamicIconImports` map (never in a URL or `import()` path built from user text), colours only through React's `style` object after a client re-check, and the emoji as a React text node. No `dangerouslySetInnerHTML` anywhere. | `glyph_test.go` table; Vitest: `HostIconGlyph` with `lucide_name: "../x"` / `"constructor"` renders the fallback; colour `"red;background:url(x)"` replaced by the default; emoji with `<script>` text rendered inert |
| Bidi / spoofing via emoji next to the name | Bidi controls (`Cf`) refused by R17; the emoji is in its own box, not concatenated into the name | `glyph_test.go` |
| SSRF via the library | Hard-coded base URL constant. Reference must match the regex **and** be in the fetched index. No client-supplied URL is accepted anywhere. `NewSafeHTTPClient` blocks private and loopback addresses and refuses redirects. Bodies are capped. | Tests: `../x`, `a/b`, `%2e%2e`, uppercase, a reference not in the index, a redirect response (refused), an oversized body, a 404 |
| Resource exhaustion on index fetch | 8 MiB cap, 10 s timeout, single-flight refresh on a detached context, 5 min backoff after a failure, 24 h TTL, stale copy served on failure, no network I/O inside the DB write lock | Tests: concurrent searches trigger one fetch (counting `httptest` handler); cancelled waiter; backoff window |
| Information leak through icon serving | Passthrough callers get 404 for hosts they may not open or that are disabled (same response as "no icon"). The launcher's inline glyph fields are only included for hosts the caller may open (same filter as R6). | Handler tests for each role and mode |
| Third-party tracking | The launcher loads only same-origin URLs and Charon's own JS chunks. Only the admin picker shows CDN thumbnails (D5, resolved). | Vitest: `HostIconGlyph` img `src` is always the API path |
| `javascript:` link | The server builds `url` from the domain with an http/https scheme; the client `safeHref` checks the scheme again | Vitest |
| Path traversal | No filesystem writes at all (DB storage). The `:uuid` params are looked up, never joined into paths. | n/a |
| Privilege | Icon mutation is in the `management` group, so passthrough is refused by `RequireManagementAccess`. Serving re-checks `CanAccessHost`. | Route tests: passthrough → 403 on management icon routes |
| Supply chain | New direct dependencies `golang.org/x/image` (Go project, BSD-3) and `github.com/rivo/uniseg` (MIT, widely used). No new npm dependency (`lucide-react` is already one). Run `make trivy`, `govulncheck` (skill `security-scan-go-vuln`) and CodeQL Go+JS during QA, because this is a new feature surface. | QA gate |
| Refused delete drops the icon | Snapshot carries the icon row; `ReinsertDeleted` restores it with original ids (R13) | `host_restore_test.go` + handler test |

**Commit scope:** these commits use plain `feat:`/`fix:`, **not** `(security)`. This is a new feature designed
defensively, not a fix for a vulnerability or a new protective mechanism, so the `(security)` scope does not apply
(CLAUDE.md `(security)` SCOPE rule).

### 3.8 Error handling and edge cases

| Case | Behaviour |
| --- | --- |
| Host has only wildcard domains | Not on the launcher. The icon can still be set (harmless). |
| First domain is a wildcard, second is not | Launch URL uses the second domain (first non-wildcard). This is a deliberate reading of "link to the first". |
| Host disabled | Not listed; icon route returns 404 for passthrough |
| Host name blank | Display name = launch domain |
| Admin opens `/passthrough` | Sees every enabled non-wildcard host (`CanAccessHost` is always true for admin) |
| Passthrough with legacy `allow_all` | Sees all enabled hosts except the ones blocked (unchanged semantics, R4 affects new accounts only) |
| Role changed later to passthrough via update | Mode kept as is (the issue says existing accounts stay as they are) |
| Charon offline, admin searches | 503 `icon_library_unavailable` (at most one 10 s attempt per 5 min) → the Library tab shows "The icon library can't be reached right now. You can upload an image or pick a symbol or emoji instead." The other three tabs still work. |
| Icon set and host save in the same form, icon fails | Host saved; toast says the icon was not saved; the picker keeps the pending choice so a retry is one click |
| Same icon re-picked | Upsert; the SHA256 is unchanged, so the version is unchanged and no cache churn |
| Switch from an image icon to Lucide/emoji (or back) | One upsert writes every column; the old source's columns (incl. `data`) are cleared. A stale browser-cached image URL is never requested again, because the launcher no longer emits it. |
| Lucide name removed or renamed in a later `lucide-react` upgrade | Launcher, picker and uptime card show the letter avatar (or nothing on the uptime card); the admin can pick again. No server change needed. |
| Emoji not supported by the viewer's OS font | Shows the OS's missing-glyph box; acceptable (cosmetic). The docs suggest common emoji. |
| Host deleted while an icon is being fetched | `Set` re-checks the host inside its transaction → 404 `Proxy host not found` |
| Host delete refused (Caddy apply fails) | Host, locations and icon row all restored with their original ids (R13) |
| Many image icons behind one address with the API rate limit on | Excess icons on a cold load get 429 and show letters; next visit served from browser cache (D12) |
| Restore of an older backup | Zero icons, no error (§3.2 test) |
| Image `onError` on launcher | Letter fallback |
| `rd` present but rejected, passthrough | Lands on `/passthrough` (R2) |

---

## 4. Implementation Plan (phases)

### Phase 1: Playwright specs (`test.fixme` until their commit lands)

New `tests/core/passthrough-launcher.spec.ts` (firefox project). The fixture creates an admin-side setup through
the API: four enabled hosts (A granted, B not granted, C wildcard-only granted, E granted), one disabled granted
host D, and a passthrough user with `deny_all` + grants {A, C, D, E}. Tests:

1. `passthrough sign-in without rd lands on /passthrough` (enabled in C2).
2. `passthrough user is sent to /passthrough from /, /proxy-hosts, /settings, /tasks/backups` (C2).
3. `admin sign-in returns to the page first requested` (goto `/certificates` signed out → login → `/certificates`)
   (C2).
4. `launcher lists only granted, enabled, non-wildcard hosts with the right link`: tiles A and E visible, A with
   `href` = `http(s)://<A's first domain>`; B, C, D absent (C10).
5. `a host without an icon shows its first letter` (C10).
6. `an uploaded icon appears on the launcher`: the admin uploads a PNG fixture via the API, and the passthrough
   tile's `img` src starts with `/api/v1/auth/host-icons/` and the image loads (naturalWidth > 0) (C10).
7. `a Lucide icon and an emoji icon render on the launcher without an icon request`: the admin sets A to Lucide
   `gift` with two colours and E to an emoji via the API; tile A contains an `svg` with the chosen colours, tile E
   contains the emoji text, and no request to `/api/v1/auth/host-icons/` is made for either (C10).
8. `a new passthrough user created without a permission mode sees the empty state` (C5 backend + C10 page;
   enabled in C10).

New `tests/core/proxy-host-icon.spec.ts`:

9. `admin uploads a PNG icon in the proxy host form and it persists after reload` (C9).
10. `an SVG upload is refused with a message naming the accepted formats` (C9; the client pre-check is bypassed by
    setting the file through `setInputFiles` with a `.png` name but SVG content, so the server path is what's
    asserted).
11. `admin picks a Lucide symbol with colours and it persists after reload` (C9).
12. `admin picks an emoji and it persists after reload` (C9).
13. `removing the icon restores the letter fallback` (C9).

New test in the existing `tests/monitoring/uptime-monitoring.spec.ts` (it already covers `monitor-card`):

14. `an uptime card shows its proxy host's icon, and a card without one is unchanged` (C11).

Updated:

- `tests/core/proxy-host-forward-auth.spec.ts` "a foreign rd is ignored…": expect `url.pathname === "/passthrough"`
  (fixme in C1, enabled in C2).
- `tests/settings/user-lifecycle.spec.ts` passthrough block: replace the old landing copy assertions with the
  launcher heading + empty state (C10).

selfh.st search is **not** covered in E2E: it needs live internet from the backend. Go `httptest` tests cover it
(C6), and Vitest with a mocked API covers the picker (C9).

Fixtures: add `tests/fixtures/icons/icon.png` (small valid PNG) and `tests/fixtures/icons/evil.svg` (SVG with a
`<script>`). Check `.gitignore`/`.dockerignore` don't exclude `tests/fixtures/icons/`.

### Phase 2: Backend (C3, C4, C5-API, C6, C7, C8, C11-API)

See the commit table. TDD per `backend-dev` (red/green per function).

### Phase 3: Frontend (C2, C4-types, C5-UI, C9, C10, C11-UI)

See the commit table.

### Phase 4: Integration and testing

Enable every fixme. Run targeted E2E (firefox): the two new specs, `tests/monitoring/uptime-monitoring.spec.ts`,
`proxy-host-forward-auth.spec.ts`, `user-lifecycle.spec.ts`. `tests/security-enforcement/authorization-rbac.spec.ts`
runs under `--project=security-tests` **only if** C3/C6/C7 touched route-group membership (they add routes, so QA
runs it once).

### Phase 5: Documentation

**`docs/api.md` (R4 from review): updated in the same commit as each contract change**, so the API reference is
never behind the code at any commit:

| Commit | `docs/api.md` change |
| --- | --- |
| C3 | Document `GET /auth/check-host/:uuid` (UUID param, 404 for unknown host, `host_uuid` in the response) and the reshaped `GET /auth/accessible-hosts` (`uuid`, no `id`/`domain_names`). Fix the `:hostId` mention in the rate-limiting paragraph (`docs/api.md:2161`). |
| C6 | New `GET /auth/host-icons/:uuid` (access rule, headers, 404 cases, not auth-throttled, counted by the opt-in API budget) and the management icon routes `GET/PUT/POST/DELETE /proxy-hosts/:uuid/icon` and `GET /host-icons/library` with the selfh.st PUT body, error codes and the `IconView` shape. |
| C7 | The Lucide and emoji PUT bodies and their error codes. |
| C8 | `accessible-hosts` gains `url` and `icon` (`IconView`). |
| C11 | `GET /uptime/monitors/summary` gains `icon`. |

User-facing docs (C12):

- `docs/features/user-accounts.md`: the passthrough section describes the app page; new accounts start with nothing
  granted; what a grant means with sign-in on vs. off.
- `docs/features/forward-auth.md`: one paragraph linking to the above (grant enforcement).
- New `docs/features/app-icons.md`: the four icon sources (library, upload, symbol, emoji) and when to use which
  ("no logo exists? pick a symbol and two colours, or an emoji"); supported image formats and size; the icon on
  uptime cards; the rate-limit note from D12; **privacy, naming both outside contacts explicitly:** (1) the Charon
  server fetches the selfh.st index and the chosen icon from jsDelivr, only when an admin searches or picks a
  library icon; (2) the admin's browser loads search thumbnails directly from jsDelivr while the Library tab is
  open; (3) passthrough users' browsers never contact a third party; symbol and emoji icons involve no outside
  contact at all. selfh.st CC BY 4.0 attribution. Add it to the `nav` in `docs-site/zensical.toml` (the directory
  is already in the manifest). Run `bash docs-site/scripts/sync-docs.sh && cd docs-site && zensical build --strict`.
- `docs/features.md`: one line + link.
- `ARCHITECTURE.md`: new `internal/hosticon` package in the directory tree; the `proxy_host_icons` table (four
  sources); the new outbound integration (fixed jsDelivr base, admin-triggered only) in the integration/outbound
  section.

---

## 5. Priorities & Ordering

**In scope:**

| Item | Kind | Severity | Source |
| --- | --- | --- | --- |
| #2201 redirect bug (passthrough lands on the admin shell) | bug | low (labelled), user-visible | Open issue filed by the owner, treated as user-submitted |
| #2201 launcher feature | feat | n/a | Same issue |
| Lucide and emoji icon sources | feat (scope addition) | n/a | User request after the first draft (2026-12-07) |
| Proxy host icon on uptime monitor cards | feat (scope addition, display only) | n/a | User request after the first draft (2026-12-07) |
| #2202 numeric IDs on two auth endpoints | contract fix | low | Open issue; rolled in at the user's explicit instruction |
| Login ignores `RequireAuth`'s `state.from` | bug, same root cause as the destination requirement in #2201 | low | Found in research (`Login.tsx` `navigate('/')`) |
| `check-host` returns `can_access: true` for unknown numeric IDs under `allow_all` | bug, removed by the #2202 change | low | Found in research (`auth_handler.go:449-482`) |
| `CreateUser`/`InviteUser` don't validate `permission_mode`, and duplicate the default | bug + DRY, in the exact code C5 changes | low | Found in research (`user_handler.go:616,726`) |
| Logo/banner multipart reading: size not isolated to the file, unreachable 413 branch, temp files that spill to disk are genuinely leaked (no `RemoveAll()`, and `RequestID()`'s request copy defeats `net/http`'s own cleanup) | defects in code this PR shares (C4 helper); the leak is rare but real | low | Supervisor review (`image_upload_handler.go:53-91`) |
| Dead passthrough branches (`Layout.tsx` filter, `settings` guard, `UsersPage.tsx:573`) | cleanup required by the fix | n/a | Issue text + research |
| Uptime URL-building triplicate and display-name fallback | DRY refactor, reused by the launcher | n/a | Research + Supervisor review |
| `docs/api.md` documents the old `:hostId` contract | stale docs, changed by C3 | low | Supervisor review |

**Order inside the PR:** bug fixes come before the feature work (CLAUDE.md Findings Triage). C2 lands the redirect
and destination fix. C3 lands #2202 and the `check-host` defect. Only then does feature foundation (C4) start. The
two scope additions (Lucide/emoji, uptime card icon) are part of the same feature and follow the image-icon work
they build on. No critical or high findings came up, so nothing has to ship as a separate PR first.

**Searched for other passthrough-user findings:**

- Orchestrator (before planning): GitHub issues mentioning "passthrough", `RequireRole`, `accessible-hosts`,
  `App.tsx`, `Layout.tsx`. Only #2201 and #2202 found.
- Planner: `grep -rn passthrough frontend/src` (every role check listed in §2.1); backend `RequireManagementAccess`,
  `rejectPassthrough`, `CanAccessHost` callers; gateway `authorizeHost`; E2E specs referencing passthrough;
  `gh issue list` for logo/uploads backup and permission-mode validation. Results: the in-scope rows above, plus
  one unrelated finding.

**Filed out of scope (not in this PR):**

- **#2212**: uploaded logo and banner images are not in backups (`backup_service.go` `writeV2Archive` archives
  only the DB, `caddy/` and `crowdsec/`). Low. It shaped decision D1 (icons in the DB), but fixing it belongs to the
  Appearance/backup area, not this feature.

---

## 6. Commit Slicing Strategy

**Decision:** one feature PR, `feat/passthrough-launcher-2201` → `development`, with **twelve** ordered commits
(rev 1 had ten; the Lucide/emoji sources get their own backend commit C7, and the uptime card icon its own commit
C11). Every commit builds and passes its gate. No part of this needs a second PR. The PR body ends with "Closes #2201, closes #2202" and contains no session links or IDs.

| # | Commit message | Scope / files | Depends on | Validation gate |
| --- | --- | --- | --- | --- |
| C1 | `test: specify the passthrough launcher, icons and redirect in E2E` | New `tests/core/passthrough-launcher.spec.ts`, `tests/core/proxy-host-icon.spec.ts`, new test 14 in `tests/monitoring/uptime-monitoring.spec.ts`, fixtures under `tests/fixtures/icons/`. In `proxy-host-forward-auth.spec.ts` the foreign-rd expectation becomes `/passthrough`, marked `test.fixme`. All new tests `test.fixme`. | none | `npx playwright test tests/core/passthrough-launcher.spec.ts tests/core/proxy-host-icon.spec.ts tests/monitoring/uptime-monitoring.spec.ts --project=firefox --list` lists the tests; type-check of `tests/` passes |
| C2 | `fix: send pass-through users to their own page from every admin route` | `App.tsx` (layout guard, settings guard removed), `Layout.tsx` (filter removed), `AuthContext*.ts(x)` (`login` returns user), new `utils/postLoginPath.ts` (typed with `User['role']`, rejects `\` and control characters) + test, `Login.tsx`, `UsersPage.tsx:573` cleanup, Vitest for `App` routing (passthrough at `/` and `/proxy-hosts` → `/passthrough`; user role at `/settings` still renders), `Login` (state.from honoured; foreign `from` ignored; role home), `Layout.test.tsx` update. Un-fixme E2E 1-3 and the forward-auth foreign-rd test. | C1 | Vitest for the touched files; targeted E2E: `passthrough-launcher.spec.ts` (tests 1-3) + `proxy-host-forward-auth.spec.ts`, firefox; `npm run type-check` |
| C3 | `fix: use proxy host UUIDs on the access check endpoints` | `auth_handler.go` (`CheckHostAccess` by UUID + 404; `GetAccessibleHosts` emits `uuid`, drops `id` and `domain_names`; `url` and `icon` come in C8); `routes.go` (`:uuid`); `auth_rate_limit.go`, `credential_routes.go` keys; tests in `handlers/auth_handler*_test.go`, `routes/auth_rate_limit_routes_test.go`, `middleware/auth_rate_limit_test.go`; **`docs/api.md`** for both routes (§4 Phase 5 table) | none | `go test ./internal/api/handlers/ ./internal/api/middleware/ ./internal/api/routes/ -run 'Auth`\|`CheckHost`\|`Accessible`\|`Credential`\|`RateLimit'` |
| C4 | `refactor: add proxy host icon storage and shared upload and host helpers` | `models/proxy_host_icon.go` (four-source model, `IconSource`, `Validate`, explicit `column:sha256`) + test; **`database/integrity.go`** `TableProxyHostIcons` + `ReferenceRules` entry + "13 declared references" comment; **`database/integrity_test.go`** `require.Len(t, ReferenceRules, 12)` → `13`; `routes/migrate.go`, `handlers/testdb.go`; `models/proxy_host.go` `LaunchDomain/PublicURL/FirstDomain/DisplayName` + tests; `uptime_service.go` uses them (URL triplicate and `newName`); `models/user.go` `IsValid`/`DefaultPermissionMode` + tests; `handlers/multipart_upload.go` (fixed helper, §3.4.5) + tests, `image_upload_handler.go` uses it; `services/host_icon_service.go` (`Set` with in-tx host check and `ErrHostNotFound`, `Get`, `Meta`, `Delete`, `Views`, `ViewOf`, `IconView`) + tests; `host_restore.go` (`ProxyHostSnapshot.Icon`, `readHostIcon`, `storedStateOf` clears it, `ReinsertDeleted` restores it, `RemoveCreated` deletes it) + `DeleteSnapshot` icon read/delete + tests; backup restore tests (§3.2); `frontend/src/api/users.ts` `UserRole` type and replacements. No user-visible behaviour change (logo/banner: the 2 MB limit now applies to the file itself rather than to file + framing). | C3 | `go test ./internal/models/ ./internal/services/ -run 'ProxyHost`\|`Icon`\|`Uptime`\|`Backup.*Restore`\|`PermissionMode`\|`Restore`\|`Snapshot'`; `go test ./internal/api/routes/ -run ReferenceRules`; `go test ./internal/database/`; `go test ./internal/api/handlers/ -run 'Multipart`\|`ImageUpload`\|`Logo`\|`Banner'`; migrate idempotency tests; `./scripts/scan-gorm-security.sh --check`; `npm run type-check` |
| C5 | `feat: start new pass-through accounts with no apps granted` | `user_handler.go` (`resolveNewUserPermissionMode`, used by Create + Invite, 400 on invalid) + tests; `frontend/src/api/users.ts` `defaultPermissionMode` + test; `UsersPage.tsx` invite role→mode reset; `HostAccessList` grant badges + help text; locale keys `users.grant*` in en/de/es/fr/zh; parity list adds `users.grantMeaningHelp`, `users.grantEnforced`, `users.grantListedOnly`; Vitest for UsersPage | C4 | `go test ./internal/api/handlers/ -run 'CreateUser`\|`InviteUser'`; Vitest `users.test.ts`, `UsersPage*`, `i18n.test.ts` |
| C6 | `feat: process and store proxy host icons from uploads or the selfh.st set` | `go get golang.org/x/image`; new `internal/hosticon/{normalize,library}.go` + tests (security table in §3.7, httptest CDN, decode cap, refresh backoff and detached context); `handlers/host_icon_handler.go` + tests (GET/PUT `selfhst`/POST/DELETE `proxy-hosts/:uuid/icon`, `library`, `Serve`; 512 KiB exact accepted, +1 byte → 413 `icon_too_large`; `host_uuid` in responses; refused-delete keeps the icon end to end; `Cache-Control`/`ETag`; `apiBudgetExemptRoutes` unchanged); `routes.go` wiring; both route tables; route-resolution test; `docs/api.md` | C4 | `go test ./internal/hosticon/ ./internal/api/routes/ ./internal/api/middleware/`; `go test ./internal/api/handlers/ -run 'HostIcon`\|`ProxyHost.*Delete'`; `make lint-fast` |
| C7 | `feat: let admins pick a Lucide symbol or an emoji as a proxy host icon` | `go get github.com/rivo/uniseg`; new `internal/hosticon/glyph.go` + table tests (R16, R17); `host_icon_handler.go` PUT branches for `lucide`/`emoji`, strict per-source body check, error codes + handler tests (incl. switching image → glyph clears `data`, glyph host → `Serve` 404); `docs/api.md` | C6 | `go test ./internal/hosticon/ -run 'Glyph`\|`Lucide`\|`Emoji'`; `go test ./internal/api/handlers/ -run HostIcon`; `make lint-fast` |
| C8 | `feat: return launch address and icon for accessible hosts` | `services/launcher.go` + tests (R6/R7 table: wildcard first, all wildcard, disabled, blank name, allow_all vs deny_all, admin; one host of each icon source; asserts three queries, no `data` selected); `GetAccessibleHosts` uses it + handler test of the full JSON shape; `docs/api.md` | C3, C7 | `go test ./internal/services/ -run 'Launcher`\|`HostIcon'`; `go test ./internal/api/handlers/ -run Accessible` |
| C9 | `feat: choose a proxy host icon from four sources in the host form` | `api/hostIconTypes.ts`, `api/hostIcons.ts` + tests, `hooks/useHostIcon.ts` + tests, new `components/HostIconGlyph.tsx` + `LucideGlyph.tsx` (lazy) + tests (§3.5.7 incl. hostile values), `components/HostIconPicker.tsx` + tests (four tabs: library search, suggestion, attribution, 503 message; upload pre-check; Lucide search, colours, contrast hint; emoji grapheme handling; remove), `ProxyHostForm.tsx` field + submit chain (create and edit; icon failure after host save), `vite.config.ts` `manualChunks` change, locale keys `proxyHosts.icon.*` ×5 locales. Un-fixme E2E 9-13. | C7 | Vitest for the new files and `ProxyHostForm*`; `i18n.test.ts`; `npm run build` with the initial-chunk check (no `dynamicIconImports`/`DynamicIcon`/per-icon module in any chunk `index.html` loads or preloads, initial JS total not grown; §3.5.7); targeted E2E `proxy-host-icon.spec.ts`, firefox |
| C10 | `feat: show granted apps on the pass-through page` | `api/launcher.ts` + test, `hooks/useLauncher.ts` + test, `PassthroughLanding.tsx` rewrite + test (loading/error/empty/grid/logout/focus), `LauncherTile.tsx` + test (`safeHref`, letter fallback, image `onError`, unknown Lucide name, emoji), `passthrough.*` keys ×5 locales and parity list entry; `user-lifecycle.spec.ts` copy update. Un-fixme E2E 4-8. | C2, C8, C9 | Vitest for the touched files; targeted E2E `passthrough-launcher.spec.ts` + `user-lifecycle.spec.ts`, firefox |
| C11 | `feat: show the proxy host icon on its uptime monitor card` | Backend: `uptime_summary_service.go` `MonitorSummary.Icon` filled through `HostIconService.Views` + tests (linked host with each source, no icon, non-host monitor, cache path); `docs/api.md`. Frontend: `api/uptime.ts` type, `Uptime.tsx` `MonitorCard` header row per §3.5.8 + tests. Un-fixme E2E 14. | C8, C9 | `go test ./internal/services/ -run 'UptimeSummary'`; Vitest `Uptime*`; targeted E2E `tests/monitoring/uptime-monitoring.spec.ts`, firefox |
| C12 | `docs: document the app page and proxy host icons` | §4 Phase 5 user-facing list; `ARCHITECTURE.md`; zensical nav | C11 | `bash docs-site/scripts/sync-docs.sh && cd docs-site && zensical build --strict`; markdownlint via lefthook |

**Ordering rationale:** C2 and C3 are the bug fixes and land first (see §5). C3 has no frontend part, because no
frontend code calls those endpoints today. The new frontend client arrives in C10 already UUID-based. C4 is pure
foundation (including every schema column, so the table is created once and never altered within the PR), so
C5–C8 each add one backend behaviour. C7 is separate from C6 because it is a different kind of input (validated
text, no files, no network) with its own dependency and tests, and so that C6's security-critical image path
reviews on its own. The frontend commits (C9, C10) follow the backend they call. **C11 (uptime card) is its own
commit** rather than part of C9 or C10: it touches files no other commit touches (`uptime_summary_service.go`,
`Uptime.tsx`), spans backend and frontend for one small behaviour, and depends on both `HostIconService.Views` (added in C4, first used by the launcher in C8)
and `HostIconGlyph` (C9), so it is the first point where it can land; keeping it separate also makes it trivial to
drop from the PR if review objects, without touching the launcher.

**Rollback / contingency:**

- The PR merges to `development` with a merge commit and soaks on nightly before promotion (user preference).
  Reverting the merge removes everything. The `proxy_host_icons` table left behind by a revert is harmless: unused,
  and AutoMigrate never drops it. Its `ReferenceRules` entry goes with the revert. On a database that keeps the
  table, the FK cascade still removes icon rows with their host; if an orphan ever existed, `MigrateWithIntegrity`
  would only log it (`ReportReferenceCheck`; repair and check problems never fail start-up), so it stays inert.
- If the selfh.st part runs into trouble late (e.g. a CDN contract change), C6 can ship with the library routes
  returning 503 `icon_library_unavailable` while upload stays usable. Uploads, Lucide, emoji and the launcher do
  not depend on the library, so the PR still meets #2201 without it. This is a contingency only; the plan is to
  ship all four.
- If the Lucide bundle-size check in C9 cannot be met, the Symbol tab ships with a curated list of ~200 statically
  imported icons instead of `lucide-react/dynamic`; the stored data and API are unchanged.
- C11 can be reverted alone (additive `icon` field and one header row).
- `GET accessible-hosts` drops `id`/`domain_names`. v0 policy: no breaking marker. The PR body names the change for
  API-key users.

---

## 7. Design Decisions (for review)

| ID | Decision | Alternatives considered | Why |
| --- | --- | --- | --- |
| D1 | Icons are stored in a **new `proxy_host_icons` table** (BLOB for image sources) | (a) files in `data/uploads/` like logo/banner; (b) a column on `proxy_hosts` | (a) is not in backups today (#2212) and needs path handling; (b) would load blobs on every host query and could be overwritten by the full-object host PUT. A separate table is backed up and restored automatically, and keeps host queries lean. |
| D2 | **Re-encode every image icon to PNG (≤256 px)**; never store user bytes | Sniff-and-store (logo pattern); SVG sanitising | Re-encoding neutralises polyglots and metadata, gives the launcher one size, and removes the need for an SVG sanitiser. There is no battle-tested Go SVG sanitiser, and the project's existing stance (logo/banner) is to reject SVG. |
| D3 | **SVG rejected outright** for uploads; library downloads use **WebP only** | Sanitise SVG (strip `<script>`, `on*`, `href=javascript:`, `<foreignObject>`) | Sanitiser bypasses are a known class. Every selfh.st entry has WebP. Users with only an SVG can convert it; the error message says which formats work. |
| D4 | Library access = **fixed jsDelivr base constant + reference regex + index membership + safe client** | Configurable mirror URL; fetch any pasted URL | The issue limits downloads to the icon source. Any configurability would reopen SSRF. A mirror setting can be a later issue if users ask. |
| D5 | **Resolved by the user on 2026-12-07:** admin icon-search thumbnails load **directly from jsDelivr** in the admin's browser (`referrerPolicy="no-referrer"`); there is **no Charon proxy endpoint** for previews. Only the icon the admin finally picks is downloaded, re-encoded and stored by Charon. The launcher page itself never contacts a third party. | Proxy thumbnails through Charon (`GET /host-icons/library/:reference/preview` with an LRU) | Proxying means up to 24 backend fetches per search for a screen only admins see, while they are actively searching a third-party catalogue. The issue's privacy goal is about the launcher. Not planned. |
| D6 | **Layout-level `RequireRole(['admin','user'])`** inside `RequireAuth`; `/passthrough` stays open to all signed-in roles | A new `RequireManagementRole` component; a role guard on `/passthrough` | It reuses the existing component and its passthrough → `/passthrough` redirect. Admins can preview the launcher. |
| D7 | Post-login destination: **`state.from` (internal only) → role home**, with `rd` still first | Always `/passthrough` for passthrough | `state.from` was already being set and silently dropped. Honouring it is the internal half of "return to where you started"; the gateway `rd` is the app half. |
| D8 | Launch URL uses **`ssl_forced` → https else http** (existing uptime rule), first **non-wildcard** domain | Always https | Matches the existing behaviour (DRY with uptime). Caddy redirects to https on hosts that serve it anyway. |
| D9 | Icon-on-new-host is a **second call after the host is created**; icon failure does not roll back the host | Accept the icon inside the host create payload | Keeps the large host create/update handlers untouched and the multipart path separate. |
| D10 | **No `(security)` scope** on these commits | `feat(security)` on C6 | It is a defensively designed new feature, not a vulnerability fix or protective mechanism (CLAUDE.md rule). |
| D11 | New accounts: **server default by role** + **UI resets mode on role change**; invalid mode → 400 | UI-only default | The API is used directly (E2E, API keys), so the server must own the default. |
| D12 | **Launcher image requests stay under the opt-in API budget**; `host-icons` is not added to `apiBudgetExemptRoutes` | Exempt `GET /auth/host-icons/:uuid` | See §3.3.1: the limit is opt-in, image URLs are browser-cached for 24 h, burst 20 covers ~19 image tiles per cold load, a 429 degrades to the letter avatar, and the exempt list is reserved for the sign-in minimum. Lucide/emoji tiles cost no requests. |
| D13 | **Four icon sources in one table** with a `source` discriminator and nullable per-source columns, validated by `ProxyHostIcon.Validate` | Table per source; JSON column; store Lucide icons as rendered PNGs | One row per host keeps "one icon per host" a unique index and a source switch a single upsert. Rendering Lucide to PNG on the server would add an SVG rasteriser (new surface) and lose crispness; storing a name + two colours keeps it inert text. |
| D14 | **Lucide names validated by shape on the server, by membership on the client** | Embed Lucide's name list in the backend | The list changes with `lucide-react` upgrades; a server copy would drift. Unknown names are harmless (a key lookup that misses) and fall back to the letter avatar. |
| D15 | **Uptime card shows the icon only when one is set; no letter placeholder** | Reuse the launcher's letter avatar for consistency | The card already shows the full name as its heading, many monitor types can never have an icon, and a letter on only some cards adds noise. The launcher tile is different: there the icon *is* the identity. |

---

## 8. Acceptance Criteria

1. A passthrough user who signs in at `/login` (no `rd`) ends on `/passthrough`. Typing `/`, `/proxy-hosts`,
   `/settings` or `/tasks/backups` also ends on `/passthrough`.
2. An admin signed out at `/certificates` signs in and lands on `/certificates`.
3. Gateway sign-in with a valid `rd` still returns to the app; with a foreign `rd` a passthrough user lands on
   `/passthrough`.
4. The launcher shows exactly the granted, enabled, non-wildcard hosts, sorted by name, each linking to its first
   non-wildcard domain with the right scheme. A host without an icon shows its initial. The empty state shows when
   nothing is granted.
5. On the launcher page, every request goes to the Charon origin (verified in E2E 6 by asserting the `img` src
   prefix, and in E2E 7 by asserting no icon request is made for Lucide/emoji tiles).
6. The proxy host form can set an icon from selfh.st search (with a suggestion and attribution), upload a
   PNG/JPEG/WebP ≤512 KiB, pick a Lucide symbol with foreground and background colours, pick a single emoji, and
   remove it. SVG and other types are refused with a clear message. The choice survives reload.
7. Icons are in a newly created backup's database and come back after restore. Restoring a pre-feature backup works.
   A proxy host delete refused by a failed Caddy apply keeps its icon.
8. New passthrough users (API or UI) get `deny_all` with no hosts. Existing users are unchanged. An invalid
   `permission_mode` gets 400.
9. The permissions screen shows "Sign-in required" / "Listed only" per host and the help text.
10. `check-host/:uuid` and `accessible-hosts` expose no numeric IDs. An unknown UUID gets 404. `docs/api.md`
    matches the new contracts.
11. An uptime card whose proxy host has an icon shows it at the left of the name row; every other card looks
    exactly as before.
12. Dead code is removed: the Layout passthrough filter, the `settings` admin+user guard, the `UsersPage.tsx:573`
    passthrough branch, the duplicate permission-mode defaults, the uptime URL triplicate and the uptime
    display-name fallback.
13. The full Definition of Done (§10) passes.

---

## 9. Risks

| Risk | Likelihood | Mitigation |
| --- | --- | --- |
| jsDelivr/selfh.st changes the index format or path | low | The index parser tolerates extra fields. Missing fields cause a 503 with a clear message; the other three sources keep working. Unit tests pin the parsed shape. |
| `golang.org/x/image` or `rivo/uniseg` vuln/licence issue | low | BSD-3 (Go team) and MIT (widely used). QA runs govulncheck + Trivy. |
| Live restore does not handle a table absent from an older archive | medium (unverified) | §3.2 test (b) is mandatory in C4; fix in the same commit if it fails. |
| Existing E2E specs that sign in as passthrough and expect `/` elsewhere | low | `grep -rn passthrough tests/` found only the two specs in §2.3. QA re-greps before enabling. |
| `ProxyHostForm` submit-chain regressions | medium | Icon logic isolated in `HostIconPicker` + hook. Existing `ProxyHostForm*` Vitest suites must stay green. |
| Admin-only CDN thumbnails blocked by a stricter future CSP | low | The picker falls back to names without thumbnails (img `onError` hides the image). A Charon preview proxy is not planned (D5 resolved). |
| `lucide-react/dynamic` bloats the bundle or breaks under the `manualChunks` rule | medium | §3.5.7 chunk rule + `React.lazy` + the C9 size gate; contingency of a curated static list (§6). |
| A `lucide-react` upgrade renames an icon an admin picked | low | Letter fallback (D14); the admin re-picks. |
| Uptime card header layout regressions on narrow cards | low | Only row 1 changes; header-row snapshot for the no-icon case; name gets a `title` tooltip. |

---

## 10. Definition of Done (CLAUDE.md gates; QA runs the full set once, dev agents run scoped tests only)

All commands run in the foreground, blocking.

- [ ] **E2E (targeted, firefox):** `npx playwright test tests/core/passthrough-launcher.spec.ts tests/core/proxy-host-icon.spec.ts tests/core/proxy-host-forward-auth.spec.ts tests/settings/user-lifecycle.spec.ts tests/monitoring/uptime-monitoring.spec.ts --project=firefox`.
      Also `npx playwright test tests/security-enforcement/authorization-rbac.spec.ts --project=security-tests`
      (routes added to the management and auth groups). A run reporting zero tests is a failure.
- [ ] **GORM security scan:** `./scripts/scan-gorm-security.sh --check` → zero CRITICAL/HIGH (new model + queries).
- [ ] **Patch coverage preflight:** `bash scripts/local-patch-report.sh` → `test-results/local-patch-report.{md,json}`.
- [ ] **Security scans (new feature surface → run locally):** CodeQL Go + JS via `lefthook run codeql` (or the
      `security-scan-codeql` skill), `make trivy`, govulncheck (`security-scan-go-vuln` skill). Zero high/critical.
- [ ] **Lefthook:** `lefthook run pre-commit` clean.
- [ ] **Lint:** `make lint-fast`, then `make lint-backend` (full golangci-lint incl. gosec on all files) after the
      last edit.
- [ ] **Coverage:** `scripts/go-test-coverage.sh` ≥85%, `scripts/frontend-test-coverage.sh` ≥85%, zero failures.
- [ ] **Type safety:** `cd frontend && npm run type-check`.
- [ ] **Build:** `cd backend && go build ./...`; `cd frontend && npm run build`.
- [ ] **Docs build:** `bash docs-site/scripts/sync-docs.sh && cd docs-site && zensical build --strict`.
- [ ] **Hygiene:** no debug output, no commented-out code; `scripts/ci/check-no-current-spec-refs.sh` passes (code
      cites `GitHub #2201` / `#2202`, never this file).
- [ ] **Follow-up issue** "Launcher later additions" filed (§1.5) when the PR merges.
