# Pinglet Notification Provider: Implementation Spec

Date: 2026-12-18. Status: **Rev 3, revised after Supervisor review of Rev 2. Pending Supervisor re-review and user approval.**
Branch: `feat/pinglet` → PR into `development` (this is a `feat`, so it gets its own branch and PR per `CLAUDE.md`).
Upstream: Hermes `v0.5.0` (`github.com/styxworks/hermes`, tag commit `cb53f35`), `providers/pinglet` (Hermes PR #117, registered as `"pinglet"`).

**Spec location:** this plan lives in `docs/plans/pinglet_provider_spec.md`, not `docs/plans/current_spec.md`, because `current_spec.md` currently holds the pending StyxWorks organisation-move plan. When the org-move work lands (or when implementation of this plan starts, whichever the orchestrator decides), this file is moved into `current_spec.md` or archived under `docs/plans/archive/`. Code, tests and CI must not cite either path (`scripts/ci/check-no-current-spec-refs.sh`); cite the PR number instead.

---

## 0. Review Responses (Rev 2 → Rev 3)

Every finding was checked against the code at `HEAD` (`d6391806c`) and the Hermes `v0.5.0` module cache before it was applied.

| Finding | Verified? | Resolution |
| --- | --- | --- |
| **B1** downgrade behaviour wrong | Yes. `notification_provider_states.go:91-95` leaves unsupported rows in `migrated`/`deprecated` untouched. Reconcile runs at start-up (`routes.go:573`) and as a restore fixup (`routes.go:535`). | §3.4.5, §7, §9 rollback and R8 rewritten for both cases (row reconciled vs. never reconciled). New reconcile + dispatch test in §6.1. |
| **B2** CreateProvider and `service_config` | Yes. `ProvisionWebPush` presets `ServiceConfig` and calls `CreateProvider` (`webpush_provider_service.go:91-110`). | §3.3 and §3.4.2 state the service-layer rule: `ServiceConfig` is set only for `pinglet`, never cleared or overwritten for other types, in Create **and** Update. New `ProvisionWebPush` regression test. |
| **B3** legacy validation message | Yes. Handler `:207` and `:268` return the fixed `"Notification provider validation failed"` with no `field`. | §3.5: legacy wraps carry exactly that `Message` with empty `Field`, and `field` is omitted when empty. A byte-for-byte test pins it. |
| **B4a** `generic` alias | Yes. `notification_service.go:183` accepts `generic`; `notification_service_json_test.go:25` asserts it. | Kept as an explicit legacy alias in `supportsJSONTemplates`, so the existing test stays unmodified (§3.4.1). |
| **B4b** case sensitivity | Yes. `ProviderTypeHasToken` uses a bare `switch providerType` (`:838-844`). | Noted in §3.4.1 as an intentional, tested broadening (also adds trimming to `supportsJSONTemplates`). Every current caller passes an already-lower-cased type, so no response changes. |
| **B4c** Web Push token in the UI | Yes. Frontend chains (`notifications.ts:67`, `Notifications.tsx:45,167,284`) exclude `webpush`. | Frontend flag renamed `userEntersToken`, `false` for `webpush` (§4.1). Backend `HasToken` stays `true` for `webpush`. |
| **B5** DNS in save-time validation | Yes. `security.ValidateExternalURL` calls `resolver.LookupIP` (`url_validator.go:329-333`). | Chosen: inject `validatePingletBaseURLFunc` (same pattern as `validateDiscordProviderURLFunc`), stubbed in unit tests. Save keeps the full SSRF check (§3.4.2, §6.1). |
| S1 classification | Yes (`pinglet.go:102-145,191-243`). | §3.4.3 rewritten: prefix match on the `pinglet` prefix followed by a space plus `invalid json payload`, placed after the URL, status and outbound branches. `PROVIDER_TEST_VALIDATION_FAILED` noted as existing. |
| S2 case sensitivity of payload enums | Yes (`normalizeEnum` vs `checkPayloadEnum`). | §3.4.2 mirrors it; `"Urgent"` test case added. |
| S3 preview drift guard | Yes (`webhook/preview.go:21`, `RenderTemplate` flat map at `notification_service.go:640-682`). | §3.4.6: preview uses `webhook.RenderPreview` with a `notify.Message`; the drift guard compares parsed JSON. |
| S4 preview data source | Yes (handler `:411-415` unmarshals the raw body into the model). | §3.3 and §3.4.6: preview reads `pinglet` from the request body (unsaved form), never `service_config`. |
| S5 redirect hostnames | Accepted. | §6.1: redirect from `127.0.0.1` to `localhost`. |
| S6 type-agnostic token guard | Yes (`Test` keys on `req.Type`, `:319-338`; `Preview` already checks `raw["token"]` but always says "Gotify token"). | Commit 4 now depends only on Commit 2. Generic message; `notification_coverage_test.go:337,512` updated in Commit 4. `TokenLabel`/`ProviderTokenLabel` dropped (no longer needed). |
| S7 live test location | Accepted. | Moved to `backend/internal/services/pinglet_live_test.go` (§6.1). |
| S8 frontend label/placeholder chains | Yes (`Notifications.tsx:257,286,296`; chain at `:27`, not `:24`). | §2.4 and §4.1 corrected; `PROVIDER_TYPE_META` gains `tokenLabelKey`, `tokenPlaceholderKey`, `urlPlaceholder`. |
| S9 key kept on host change | Accepted. | §3.3 and §3.4.2: Pinglet requires the key again when the effective base URL host changes. Related hardening of other providers is F8 (reported privately). |
| S10 small inaccuracies | Yes (`Engine` is `json:"engine,omitempty"` and empty on create). | 201 example fixed; branch is `feat/pinglet` throughout; spec location explained above. |
| S11 `pinglet` as source of truth | Accepted. | §3.3. |
| New finding: feature flags handler | **Partly.** `defaultFlags` (`feature_flags_handler.go:35-57`) and `upsertFlags` (`:182-187`) confirmed. But "kill switch only via direct settings-table edit" is not quite right: the admin-only generic `POST /api/v1/settings` (`routes.go:778`, `settings_handler.go:372`) has no `feature.` restriction, so an admin can also flip it through the API. There is no UI for it. | Added as F7 (low). §9 and Q8 state the kill switch plainly: admin API call or DB edit, no UI, not via `/feature-flags`. |
| Decisions Q1 to Q8 | n/a | Recorded in §12 as "recommended, pending user confirmation". |
| Scope ruling (Commits 3 and 4 stay) | n/a | Kept. Commit 3 leaves every existing test unmodified except the two `isProviderValidationError` unit tests, which are deleted with the matcher (strict-matcher ruling, §3.5). |
| Additional finding while verifying B3 | Yes. `CreateProvider` returns `"slack webhook URL is required"` (`notification_service.go:705`), which `isProviderValidationError` does not match, so a Slack create without a webhook URL answers **500 `PROVIDER_CREATE_FAILED`**. | Added as F9 (low, filed as an issue). Commit 3 deliberately does **not** wrap it, to stay no-behaviour-change. |

---

## 1. Introduction

### 1.1 Goal

Add **Pinglet** (<https://pinglet.dev>, a hosted push service similar to ntfy) as a notification provider type in Charon. An admin adds a provider with a namespace, a topic and an API key. Charon then sends the events that provider subscribes to (proxy hosts, certificates, uptime, security events and so on) through the Hermes `pinglet` sender, the same way Ntfy works today.

### 1.2 Objectives

1. Move to Hermes `v0.5.0`, with no behaviour change in that commit.
2. Store Pinglet settings as structured fields. Do not pack them into the URL. The API key is stored encrypted, is write-only, and the API reports it only through `has_token`.
3. Add a feature flag, `feature.notifications.service.pinglet.enabled`, that defaults to on, as the Ntfy rollout did.
4. Route the optional custom base URL through Charon's existing outbound URL checks (`notify_client_adapter.go`).
5. Support security event routing, built-in and custom templates, test sends, previews, backup and restore, and key rotation, all through the existing paths.
6. Before merge, require a **live smoke test against the real Pinglet service** with a real key. Hermes has never sent to production Pinglet.

### 1.3 Non-goals

- Self-hosted Pinglet. Pinglet documents no self-hosted deployment. The base URL is an advanced or testing override only.
- Changing the priority or level automatically per event type. See Q4.
- Changing how other providers preview templates. That is finding F4, filed as its own issue.
- Fixing the feature-flags endpoint's incomplete flag list (F7) or F8 (reported privately).

---

## 2. Research Findings

### 2.1 Hermes v0.4.0 → v0.5.0 diff (verified)

`gh api repos/StyxWorks/hermes/compare/v0.4.0...v0.5.0`, plus a `diff -rq` of both module-cache trees:

| Area | Change | Impact on Charon |
| --- | --- | --- |
| `providers/pinglet/*` | **Added** (`pinglet.go`, `register.go`, tests) | Linked only when Charon blank-imports it |
| `providers/all/all.go` | Adds the pinglet import | None. Charon deliberately does not import `providers/all` |
| `message.go` | Doc comment only | None |
| `go.mod` | **Unchanged** (no new dependencies) | `go.sum` gains only the two `v0.5.0` hash lines |
| `transport/`, `render`, other providers | **Unchanged** | None |
| Docs, CI, settings | Changed | None |

`go list -m -json github.com/styxworks/hermes@v0.5.0` resolves through the proxy (commit `cb53f35`). **The bump is additive and safe on its own.**

### 2.2 Hermes Pinglet sender contract (`providers/pinglet`, v0.5.0)

Registry keys (`register.go`): `transport` (required `*transport.Wrapper`), `namespace`, `topic`, `api_key` (all required), and the optional `base_url`, `priority`, `level`, `template`, `custom_template`.

Checks done inside `Send` (all at send time, in this order, `pinglet.go:98-176`):

| Field | Rule | Error text (verbatim) |
| --- | --- | --- |
| `namespace` | Required. Only `[A-Za-z0-9._~-]`, not `.` or `..` | `pinglet namespace is not configured`, `pinglet namespace is invalid` |
| `topic` | Required. `^[a-z0-9]([a-z0-9_-]{0,30}[a-z0-9])?$` | `pinglet topic is not configured`, `pinglet topic must be 1-32 characters …` |
| `api_key` | Required, non-empty after trimming. Sent as `Authorization: Bearer <key>`. Format `pinglet_` + 64 hex is documented but **not checked**. Never in errors. | `pinglet API key is not configured` |
| `priority` (config) | `silent`/`normal`/`urgent`, **case-insensitive** (`normalizeEnum` lower-cases). Empty = omitted. | `pinglet priority %q is not supported` (echoes the value) |
| `level` (config) | `info`/`success`/`warning`/`error`, **case-insensitive**. Empty = omitted. | `pinglet level %q is not supported` (echoes the value) |
| `base_url` | Default `https://pinglet.dev`. Must parse and have a host. No userinfo, query or fragment. Trailing `/` trimmed. Final URL re-checked by the wrapper's `URLValidator`. | `pinglet base URL is invalid`, `pinglet base URL must not contain userinfo, a query or a fragment` |
| Rendered payload | Must be a JSON object | `invalid JSON payload: …` (**no `pinglet` prefix**) |
| | Non-empty string `message` (or alias `body`) | `pinglet payload must include a 'message' field` |
| | A template-supplied `priority`/`level` must be an allowed value, **case-sensitive** (`checkPayloadEnum`), and it **wins** over the configured default | `pinglet payload "priority" is not a supported value` |
| Transport | Wrapper errors are wrapped | `failed to send pinglet notification: …` |

Built-in templates (`pinglet.go:24-25`):

```text
minimal:  {"message": {{toJSON .Message}}{{if .Title}}, "title": {{toJSON .Title}}{{end}}}
detailed: … plus {{if .Data}}, "data": {{toJSON .Data}}{{end}}
```

Hermes unmarshals the rendered payload into `map[string]any`, adds defaults, and **re-marshals** it (`json.Marshal`, so keys come out sorted) before sending. Target URL: `{base}/{PathEscape(ns)}/{PathEscape(topic)}`, POST, `Content-Type: application/json`. The response body (a share link) is discarded.

Transport behaviour, shared and unchanged: status ≥ 400 is an error, reported as `provider returned status N[: hint]`. 429, 5xx and network errors are retried (Charon sets `MaxAttempts: 3`, backoff 200 ms to 2 s). **`Retry-After` is not honoured.**

Hermes integration caveat: *"Your `http.Client`/`CheckRedirect` must not re-add `Authorization` on a cross-host redirect."* Charon's `network.NewSafeHTTPClient` (`internal/network/safeclient.go:739`) follows no redirects by default (`CHARON_NOTIFY_MAX_REDIRECTS=0`), and when redirects are allowed it never adds headers back. Go's `net/http` drops `Authorization` when the redirect goes to a different hostname (a same-hostname, different-port redirect keeps it). **No change is needed.** We pin this with a test (§6.1).

### 2.3 Current state map for the provider feature (Context First)

```text
ENTRY             TRANSFORMATION                              PERSISTENCE                         EXIT
-----             --------------                              -----------                         ----
Notifications.tsx  api/notifications.ts                        models.NotificationProvider         List/Create/Update JSON
 ProviderForm  --> sanitizeProviderForWriteAction --> HTTP --> (notification_providers table)  --> (HasToken computed, Token
 (react-hook-form)  (token kept only for token types)          token / token_enc (sealed)            cleared; url/config/
                                                               url, config, template,               service_config redacted
POST/PUT /api/v1/notifications/providers                       service_config (text JSON),          for non-admins)
 handlers.NotificationProviderHandler.Create/Update             notify_* booleans, enabled,
  notificationProviderUpsertRequest.toModel()                   engine, migration_state
   (never copies service_config)
  services.NotificationService.CreateProvider/UpdateProvider
   - allowlist (isSupportedNotificationProviderType)
   - discord/slack URL checks, custom template RenderPreview
   - sealProviderToken (crypto.VersionedCipher)
 services.ProvisionWebPush --> CreateProvider (ServiceConfig preset by the server)

DISPATCH: event --> SendExternal(eventType,...) --> providerReceives (allowlist + checkbox + feature flag)
          --> dispatchViaNotify --> providerWithCredential (opens token) --> buildNotifySender
          --> providerConfigMap (per-type column mapping) + resolveTemplateFields
          --> notify.New(type, cfg) --> Sender.Send --> transport.Wrapper (notifyURLValidator + SafeHTTPClient)
TEST:     POST /notifications/providers/test {id} --> load row --> TestProvider --> testProviderViaNotify
PREVIEW:  POST /notifications/providers/preview {raw body} --> unmarshal into model --> RenderTemplate (legacy flat map)
SECURITY: SecurityEventSubscriptions / security_event_notifier --> providerReceives (type-agnostic)
RECONCILE: start-up (routes.go:573 EnsureNotifyOnlyProviderMigration) and restore fixup (routes.go:535)
          --> ReconcileNotificationProviderStates --> reconcileProviderUpdates
KEYS:     key rotation re-seals token_enc via crypto/stores.go:74 ("notification_provider_tokens")
```

### 2.4 Places that list provider types today (all need Pinglet)

| # | Location | What it decides |
| --- | --- | --- |
| B1 | `services/notification_service.go:181` `supportsJSONTemplates` (also accepts the legacy alias `generic`) | template path |
| B2 | `services/notification_service.go:190` `isSupportedNotificationProviderType` | allowlist, the single gate |
| B3 | `services/notification_service.go:205` `isDispatchEnabled` | feature flag and its default |
| B4 | `services/notification_service.go:838` `ProviderTypeHasToken` (case-sensitive today) | whether the type has a credential |
| B5 | `services/notification_feature_flags.go` | flag key constants |
| B6 | `services/notify_providers_import.go` | blank imports (deliberately not `providers/all`) |
| B7 | `services/notify_provider_adapter.go:103` `providerConfigMap` | column → registry-key mapping |
| B8 | `services/notification_service_registry_consistency_test.go` | literal copy of B2 |
| B9 | `handlers/notification_provider_handler.go:319-338` | `TOKEN_WRITE_ONLY` guard on test, keyed on client `type` (**ntfy missing**, F2) |
| F1 | `frontend/src/api/notifications.ts:3` `SUPPORTED_NOTIFICATION_PROVIDER_TYPES` | UI allowlist |
| F2 | `frontend/src/api/notifications.ts:67` token-type chain (excludes `webpush`) | write sanitizer |
| F3 | `frontend/src/pages/Notifications.tsx:27` | `isSupportedProviderType` (template section / deprecated badge) |
| F4 | `frontend/src/pages/Notifications.tsx:45,167,284` (3 token chains, exclude `webpush`) | token reset, token field visibility |
| F5 | `frontend/src/pages/Notifications.tsx:257` | URL placeholder ternary chain |
| F6 | `frontend/src/pages/Notifications.tsx:286,296` | token label and token placeholder ternary chains |

That is 9 backend places and 9 frontend chains for each new provider. The `CLAUDE.md` DRY rule applies, so this PR first moves them into one metadata table per side (Commit 3).

### 2.5 Precedent for typed per-type settings

`NotificationProvider.ServiceConfig` (`gorm:"type:text"`, `json:"service_config,omitempty"`) already holds a **typed JSON struct per provider type**: Web Push keeps `webpushServiceConfig{VAPIDPublicKey, VAPIDSubject}` there (`webpush_provider_service.go:91`, `notify_webpush_adapter.go:29`). It is in `notificationProviderRedactedFields`, so non-admins never receive it.

Who writes it today:

- The handler **never** does: `notificationProviderUpsertRequest` has no `service_config` field and `toModel()` (`notification_provider_handler.go:54-73`) does not set it.
- `ProvisionWebPush` **does**, through `CreateProvider` with `ServiceConfig` preset (`webpush_provider_service.go:96-110`). `CreateProvider` must keep passing it through unchanged.
- `UpdateProvider` never writes it (not in its `updates` map, `notification_service.go:790`).

---

## 3. Technical Specifications

### 3.1 Data model decision

| Option | Description | Pros | Cons |
| --- | --- | --- | --- |
| **A. Reuse URL + Token** | `url = https://pinglet.dev/{ns}/{topic}`, parsed on dispatch. `token` = API key. | No schema or API change | Priority, level and base URL have nowhere to go except query parameters, which Hermes rejects on `base_url`. Parsing has to undo path escaping. Users must build a URL that Pinglet's own UI shows as two fields. Errors are hard to tie to one field. |
| **B. New dedicated columns** | `pinglet_namespace`, `pinglet_topic`, `pinglet_base_url`, `pinglet_priority`, `pinglet_level` | Explicit, can be queried | Five columns on a shared table used by one type. Needs an AutoMigrate column add. Encrypted columns must stay last, so ordering gets awkward. Any downgrade leaves the columns behind. |
| **C. Typed JSON in the existing `service_config` column** *(recommended, pending user confirmation, Q1)* | `service_config = {"namespace","topic","base_url","priority","level"}` through a Go struct. API key in the existing sealed `token`. API exposes a typed `pinglet` object. | **No migration.** Follows the Web Push precedent. Non-admin redaction already exists. The key reuses the existing encryption, key rotation (`crypto/stores.go:74`), `has_token` and backup handling. | Not indexable (not needed). A typed API object has to be mapped to and from a JSON string. Requires the B2 service-layer rule (§3.4.2) so the shared column is never clobbered. |

**Recommendation: Option C, plus a server-derived display URL.**

- `token` holds the **API key** (sealed, write-only, reported as `has_token`). An empty value on update keeps the stored key, **except** when the effective base URL host changes (§3.4.2 rule 6).
- `service_config` holds `pingletServiceConfig` JSON. It is always built on the server from a checked typed request. **Raw client JSON is never stored.**
- `url` holds a **derived, display-only** value `{base_url or https://pinglet.dev}/{namespace}/{topic}`, recomputed on every create and update. Any `url` the client sends is ignored. Dispatch **never reads it** (pinned by a test). This keeps the provider list display (`Notifications.tsx:968`), the non-admin `has_url` flag, the test handler's "configuration incomplete" check and the reconcile `legacy_url` audit working with no Pinglet special cases.
- `template` and `config` keep their current meaning.

If the user prefers B, only Commit 5's persistence layer changes. The API contract below works for both.

### 3.2 Database schema

**No schema change.** No AutoMigrate edits in `internal/api/routes/migrate.go` or `routes.go`.

| Column | Pinglet meaning |
| --- | --- |
| `type` | `"pinglet"` |
| `url` | derived display URL (never used for dispatch) |
| `token` / `token_enc` / `token_key_version` | API key (sealed by `sealProviderToken`) |
| `service_config` | `{"namespace":"acme","topic":"alerts","priority":"urgent"}` |
| `template` / `config` | `minimal` \| `detailed` \| `custom` (+ custom body) |
| `notify_*` | unchanged event subscriptions, including the security events |
| `engine` / `migration_state` | empty on create, set to `notify_v1` / `migrated` at the next reconcile (start-up or restore) |

Go struct (`backend/internal/services/notify_pinglet.go`):

```go
// pingletServiceConfig is the JSON stored in NotificationProvider.ServiceConfig for Type="pinglet".
type pingletServiceConfig struct {
    Namespace string `json:"namespace"`
    Topic     string `json:"topic"`
    BaseURL   string `json:"base_url,omitempty"`
    Priority  string `json:"priority,omitempty"` // "", silent, normal, urgent (stored lower-case)
    Level     string `json:"level,omitempty"`    // "", info, success, warning, error (stored lower-case)
}
```

API and model type (`backend/internal/models/notification_provider.go`, computed, not stored):

```go
// PingletSettings is the typed view of a Pinglet provider's ServiceConfig. Not persisted.
type PingletSettings struct {
    Namespace string `json:"namespace"`
    Topic     string `json:"topic"`
    BaseURL   string `json:"base_url"`
    Priority  string `json:"priority"`
    Level     string `json:"level"`
}
// on NotificationProvider:
Pinglet *PingletSettings `json:"pinglet,omitempty" gorm:"-"`
```

### 3.3 API contract

All routes already exist. No new endpoints.

**Source of truth for clients:** the typed `pinglet` object is the only Pinglet settings field clients read or write. Admin responses also carry the raw `service_config` string (it is already returned to admins for every type), but the frontend does not read it and must not parse it. Non-admins receive neither.

#### `POST /api/v1/notifications/providers` (admin)

```json
{
  "name": "Pinglet alerts",
  "type": "pinglet",
  "token": "pinglet_<64 hex>",
  "pinglet": {
    "namespace": "acme",
    "topic": "charon-alerts",
    "base_url": "",
    "priority": "urgent",
    "level": "warning"
  },
  "template": "minimal",
  "config": "",
  "enabled": true,
  "notify_proxy_hosts": true, "notify_certs": true, "notify_uptime": true,
  "notify_remote_servers": true, "notify_domains": true,
  "notify_security_waf_blocks": true, "notify_security_acl_denies": false,
  "notify_security_rate_limit_hits": false, "notify_security_crowdsec_decisions": false
}
```

- `pinglet` is **required** when `type == "pinglet"` and **ignored** for every other type.
- The handler still never copies `service_config` from a request. In the service layer, `ServiceConfig` is **set only for `pinglet`** and is **never cleared or overwritten for any other type** (so `ProvisionWebPush`'s server-built value passes through `CreateProvider` unchanged). See §3.4.2.
- `token` is required on create for Pinglet.
- A client `url` is ignored for Pinglet (the server derives it).

`201 Created` (admin view; `engine` and `migration_state` are omitted because they are empty until the next reconcile):

```json
{
  "id": "6f0c…", "name": "Pinglet alerts", "type": "pinglet",
  "url": "https://pinglet.dev/acme/charon-alerts",
  "has_token": true,
  "pinglet": { "namespace": "acme", "topic": "charon-alerts", "base_url": "", "priority": "urgent", "level": "warning" },
  "service_config": "{\"namespace\":\"acme\",…}",
  "template": "minimal", "config": "", "enabled": true, "...": "..."
}
```

The API key is never in any response (`Token` has `json:"-"` and is cleared). Non-admin `GET` responses redact `url`, `config`, `service_config`, `legacy_url` **and `pinglet`**. They keep `has_url` and `has_token`.

#### `PUT /api/v1/notifications/providers/:id` (admin)

Same body. `pinglet` is required and replaces the stored settings completely. `type` cannot change (existing `PROVIDER_TYPE_IMMUTABLE`). An empty or missing `token` **keeps** the stored key, **unless the effective base URL host changes** (empty `base_url` means `pinglet.dev`; comparison is on the lower-cased hostname and port). Then a new key is required, and an empty `token` returns `400 PROVIDER_VALIDATION_FAILED` with `field: "token"` and `error: "Enter the API key again when changing the server URL"`. Namespace, topic, priority and level changes do not require re-entry (same destination host).

#### Validation errors: `400`

A structured validation error (§3.5). The response keeps the existing shape and adds `field` **only when the error names one**:

```json
{ "error": "Topic must be 1-32 characters of a-z, 0-9, '-' or '_', starting and ending with a letter or digit",
  "code": "PROVIDER_VALIDATION_FAILED", "category": "validation", "field": "pinglet.topic", "request_id": "…" }
```

Existing (Discord, Slack, template) validation failures keep their current response exactly: `{"error":"Notification provider validation failed","code":"PROVIDER_VALIDATION_FAILED","category":"validation","request_id":…}`, with no `field` key.

| `field` | Rule (checked server-side on create and update) |
| --- | --- |
| `pinglet` | object present for type `pinglet` |
| `pinglet.namespace` | trimmed, 1 to 128 characters (Charon's own cap, Q2), `[A-Za-z0-9._~-]+`, not `.` or `..` |
| `pinglet.topic` | trimmed, the Hermes topic regex |
| `pinglet.base_url` | optional. If set: structural checks (parses, has a host, no userinfo, query or fragment, `https` or `http` only when `resolveNotifyAllowHTTP()`), then `validatePingletBaseURLFunc` (default: `notifyURLValidator`, which resolves DNS and blocks private and loopback addresses) |
| `pinglet.priority` | `""` or silent/normal/urgent, case-insensitive (lower-cased before storing), as Hermes `normalizeEnum` |
| `pinglet.level` | `""` or info/success/warning/error, case-insensitive (lower-cased before storing) |
| `token` | on create: required. On update: required when the base URL host changes. Any value: trimmed, non-empty, at most 256 characters, no whitespace or control characters. No `pinglet_`+64 hex enforcement (Q3) |
| `config` (template `custom`) | renders to valid JSON (existing check) **and** is a JSON object with a non-empty string `message` or `body`, and any `priority`/`level` key is a string with an exactly-matching (case-sensitive) allowed value, as Hermes `checkPayloadEnum` |

Error messages are fixed strings and **never echo the value** the user sent (unlike Hermes's `%q` enum errors).

#### `POST /api/v1/notifications/providers/test` (admin)

Unchanged contract (`{id, type}`). Any non-empty `token` in the body is rejected with `400 TOKEN_WRITE_ONLY` and the message `"Provider credentials are accepted only on provider create/update"`, **whatever `type` the body claims** (Commit 4). Classification: §3.4.3.

#### `POST /api/v1/notifications/providers/preview` (admin)

Same type-agnostic `TOKEN_WRITE_ONLY` guard and message as `/test`. For `type: "pinglet"`, the preview renders the **Pinglet payload shape** (§3.4.6) and applies the `priority`/`level` defaults from the **request body's `pinglet` object** (the unsaved form). It never reads `service_config` or a stored row; an absent `pinglet` means no defaults.

### 3.4 Backend component design

#### 3.4.1 Provider type metadata (Commit 3: refactor, no behaviour change)

New `backend/internal/services/notification_provider_types.go`:

```go
// providerTypeSpec is Charon's policy for one provider type. The table is the single
// source of truth for the allowlist, template support, credential handling and feature flags.
type providerTypeSpec struct {
    JSONTemplates bool   // dispatched through the JSON-template notify path
    HasToken      bool   // carries a sealed credential in token/token_enc (true for webpush: server-generated VAPID key)
    FlagKey       string // "" = always dispatchable (discord)
    FlagDefault   bool
}

var notificationProviderTypes = map[string]providerTypeSpec{ /* discord … webpush; pinglet added in Commit 5 */ }

// legacyJSONTemplateAliases are type names accepted by supportsJSONTemplates but not by the allowlist.
// "generic" predates the allowlist and is still asserted by notification_service_json_test.go.
var legacyJSONTemplateAliases = map[string]bool{"generic": true}

func lookupProviderType(providerType string) (providerTypeSpec, bool) // lower-cases and trims
func SupportedNotificationProviderTypes() []string                     // sorted, for tests and docs
```

- `supportsJSONTemplates`, `isSupportedNotificationProviderType`, `isDispatchEnabled`, `ProviderTypeHasToken` and `IsSupportedNotificationProviderType` keep their signatures and become thin lookups. `supportsJSONTemplates` returns `spec.JSONTemplates || legacyJSONTemplateAliases[normalized]`, so `notification_service_json_test.go` (including the `generic` case at `:25`) passes unmodified.
- **Intentional broadening (B4b):** `ProviderTypeHasToken` is case-sensitive today (bare `switch providerType`), and `supportsJSONTemplates` lower-cases but does not trim. Both now go through `lookupProviderType`, which lower-cases and trims. Every current caller already passes a normalized type (`CreateProvider` normalizes at entry, `UpdateProvider` uses the stored type, dispatch uses stored rows), so no observable response changes. `notification_provider_types_test.go` pins the new behaviour (`"Gotify"` and `" ntfy "` → true) and the commit message mentions it.
- `notification_service_registry_consistency_test.go` loops over `SupportedNotificationProviderTypes()` instead of a literal list, removing copy B8, and still catches a missing blank import.
- Handler DRY: `presentProvider(p *models.NotificationProvider)` sets `HasToken`, clears `Token`, and (from Commit 5) fills in `Pinglet`. It replaces the repeated lines in `List`, `Create` and `Update`.
- `ProviderValidationError` (§3.5) replaces the substring matching in `isProviderValidationError`.

#### 3.4.2 Pinglet settings (Commit 5): `backend/internal/services/notify_pinglet.go`

```go
const pingletDefaultBaseURL = "https://pinglet.dev"

// validatePingletBaseURLFunc is a test hook for the network part of base URL validation
// (DNS resolution and private/loopback blocking). Production uses notifyURLValidator, the same
// check the transport wrapper applies at dispatch. Unit tests replace it so they never touch DNS.
var validatePingletBaseURLFunc = func(rawURL string, allowHTTP bool) error {
    _, err := notifyURLValidator(rawURL, allowHTTP)
    return err
}

// normalizePingletSettings trims, lower-cases priority/level, applies every check in §3.3
// (structural base URL checks first, then validatePingletBaseURLFunc) and returns the struct to
// persist. Errors are *ProviderValidationError with a pinglet.* Field.
func normalizePingletSettings(s models.PingletSettings, allowHTTP bool) (pingletServiceConfig, error)

// pingletDisplayURL derives the read-only url column value.
func pingletDisplayURL(cfg pingletServiceConfig) string

// pingletEffectiveHost returns the lower-cased host[:port] of cfg.BaseURL, or of pingletDefaultBaseURL when empty.
func pingletEffectiveHost(cfg pingletServiceConfig) string

// parsePingletServiceConfig decodes a stored row. Fails closed (error) on empty or invalid JSON.
func parsePingletServiceConfig(raw string) (pingletServiceConfig, error)

// pingletSettingsView converts the stored config into the API view (for presentProvider).
func pingletSettingsView(raw string) *models.PingletSettings

// validatePingletAPIKey applies the token rules in §3.3.
func validatePingletAPIKey(key string) error

// validatePingletPayload checks a rendered custom template: JSON object, non-empty string
// message|body, and priority/level, if present, are strings that exactly match an allowed value
// (case-sensitive, as Hermes checkPayloadEnum). Mirrors Hermes v0.5.0 Send so a bad template is
// rejected on save rather than failing every dispatch.
func validatePingletPayload(rendered string) error
```

Case sensitivity mirrors Hermes exactly: the configured `priority`/`level` are case-insensitive and stored lower-case; template-supplied values are case-sensitive (`"Urgent"` in a template is rejected, `"Urgent"` in the form is stored as `urgent`).

The namespace and topic patterns are package-level `regexp.MustCompile` values with a comment naming the Hermes version they mirror. Finding F5 asks Hermes for an exported `pinglet.Validate(Config)` / preview helper; once that ships, these mirrors are deleted.

**Service-layer rules in `NotificationService.CreateProvider` / `UpdateProvider`:**

1. **Non-Pinglet types: `ServiceConfig` is not touched.** `CreateProvider` neither sets, clears nor overwrites `provider.ServiceConfig` for any type other than `pinglet`, so `ProvisionWebPush`'s preset value is stored as given. `UpdateProvider`'s `updates` map is unchanged for every non-Pinglet type. (The handler never copies `service_config` from requests, so for user-created rows of other types it is already empty.)
2. Pinglet only: `normalizePingletSettings(*provider.Pinglet, resolveNotifyAllowHTTP())`. A nil `Pinglet` returns a validation error for field `pinglet`.
3. Pinglet only: `provider.ServiceConfig = json.Marshal(cfg)` and `provider.URL = pingletDisplayURL(cfg)`.
4. On create, `validatePingletAPIKey` requires a non-empty key. On update, a replacement key is checked when present.
5. For a `custom` template, after the existing `webhook.RenderPreview`, run `validatePingletPayload` on the rendered output.
6. **Update, key re-entry on host change:** parse `existing.ServiceConfig`. If it fails to parse, or `pingletEffectiveHost(old) != pingletEffectiveHost(new)`, and no replacement token was sent, return `&ProviderValidationError{Field: "token", Message: "Enter the API key again when changing the server URL"}`. This keeps a stored key from being sent to a host it was not entered for.
7. `UpdateProvider` adds `"service_config"` to its `updates` map **only when `provider.Type == "pinglet"`**.

Handler changes (`notification_provider_handler.go`):

- `notificationProviderUpsertRequest` gains `Pinglet *models.PingletSettings json:"pinglet,omitempty"`. `toModel()` copies it **only when `strings.EqualFold(strings.TrimSpace(r.Type), "pinglet")`**; it still never sets `ServiceConfig`.
- `notificationProviderRedactedFields` gains `"pinglet"`.
- `presentProvider` fills in `Pinglet = pingletSettingsView(p.ServiceConfig)` for Pinglet rows.

#### 3.4.3 Dispatch wiring (Commit 6)

- **These land in Commit 5, not Commit 6**, because the persistence path needs the allowlist and the consistency test needs the import as soon as the allowlist entry exists:
  - `notify_providers_import.go`: add `_ "github.com/styxworks/hermes/providers/pinglet"`.
  - `notification_feature_flags.go`: `FlagPingletServiceEnabled = "feature.notifications.service.pinglet.enabled"`.
  - Metadata table entry: `"pinglet": {JSONTemplates: true, HasToken: true, FlagKey: FlagPingletServiceEnabled, FlagDefault: true}`.
  - Between Commits 5 and 6, a saved Pinglet provider would be dispatched with only the generic config keys, and Hermes would fail closed with "pinglet namespace is not configured" (logged, nothing sent). The commits are never released separately, so this is acceptable.
- `providerConfigMap` becomes `func providerConfigMap(provider models.NotificationProvider, w *transport.Wrapper, template, customTemplate string) (map[string]any, error)`. The Pinglet case parses `ServiceConfig` (an error makes `buildNotifySender` fail, so nothing is sent with partial settings) and sets `namespace`, `topic`, `base_url`, `priority`, `level`, and `api_key ← provider.Token`. Callers are updated. The doc comment's field-mapping list gains the Pinglet line.
- `resolveTemplateFields`: for `pinglet` (a new type with no legacy consumers) **pass `detailed` through** to Hermes's Pinglet-native detailed template instead of translating it to `legacyDetailedTemplate` (whose `time`, `event`, `host` top-level keys Pinglet does not document accepting).
- Message `Data` for Pinglet: `notifyMessageDataFromLegacyFlatMap` always returns four keys, often `nil`, and `Services` is a list. Pinglet's `data` takes **flat scalars**. Add:

  ```go
  // pingletMessageData keeps only non-nil string, bool and number values from the legacy extras and
  // flattens Services ([]string or []any of scalars) into a ", "-joined string.
  // Returns nil when nothing remains, so Hermes leaves "data" out.
  func pingletMessageData(data map[string]any) map[string]any
  ```

  `dispatchViaNotify` (and the preview, §3.4.6) choose the data builder by type through `notifyMessageDataFor(providerType string, data map[string]any) map[string]any`.
- **Test-failure classification (`classifyProviderTestFailure`).** Add one branch **after** the existing URL, status-code and outbound/transport branches and before the Slack branches, so transport failures (which Hermes wraps as `failed to send pinglet notification: …` and which carry `provider returned status N` or the outbound markers) keep their existing codes. The branch matches the lower-cased error text when it:
  - **starts with** the `pinglet` prefix followed by a space (covers `pinglet namespace …`, `pinglet topic …`, `pinglet api key …`, `pinglet priority … is not supported`, `pinglet level … is not supported`, `pinglet base url is invalid`, `pinglet base url must not contain …`, `pinglet payload …`), or
  - **starts with** `invalid json payload` (Hermes's un-prefixed render error; Pinglet is the only provider in Charon's import set that emits it at this layer, and the message is equally accurate for any JSON-template provider).

  It returns the **existing** code `PROVIDER_TEST_VALIDATION_FAILED` (already used for Slack at `:144-148`), category `validation`, and the fixed message "Pinglet settings are invalid. Edit the provider and check the namespace, topic, server URL and template". It never echoes the Hermes text (the enum errors contain the raw value). Using a prefix match rather than `contains` means `failed to send pinglet notification: …` can never be misread as a settings error. `marshal pinglet payload` and anything else fall through to `PROVIDER_TEST_FAILED`.
- Logging: unchanged. `dispatchViaNotify` logs `provider` (`SanitizeForLog(Name)`) and the error. Hermes guarantees errors never contain the key. **Never** log the provider struct, `ServiceConfig` or the config map.

#### 3.4.4 Security event routing

Nothing Pinglet-specific. `providerReceives` (allowlist, checkbox and flag) is type-agnostic and drives both `SendExternal` and `SecurityEventSubscriptions`. Tests assert that a Pinglet provider with `notify_security_waf_blocks=true` turns `SecurityEventSubscriptions().WAF` on and receives a WAF event.

#### 3.4.5 Backup, restore, downgrade and key rotation

- Backup copies the whole DB, so `service_config` and the sealed `token_enc` travel with it.
- Restoring onto **this** version: the restore fixup `ReconcileNotificationProviderStates` sees a supported type, sets `migrated` if needed, and keeps `enabled` as it is.
- **Downgrading, or restoring onto an older Charon that does not know `pinglet`.** What happens depends on whether the row was reconciled on the new build. Reconcile runs at start-up and on restore; a new row has an empty `migration_state` until then.

  | Row state when the old build reconciles | Old build behaviour | After upgrading again |
  | --- | --- | --- |
  | **`migrated`** (the usual case: the new build restarted, or a restore ran, after the row was created) | `reconcileProviderUpdates` leaves terminal rows alone (`notification_provider_states.go:91-95`). The row stays `enabled=true`, `migrated`. It is **never dispatched**, because `providerReceives` checks the allowlist first (`notification_service.go:262-266`), and it does not count towards security-event subscriptions. The old UI shows it with the deprecated / non-dispatch badges based on its type (`Notifications.tsx:27,940-960`), and the old `UpdateProvider` refuses to save it. | The row is supported again and still `enabled=true`, so it **resumes sending immediately** with no admin action. |
  | **`""`** (created and never reconciled, e.g. downgraded before any restart) | Marked `deprecated` with `migration_error = unsupportedProviderTypeText` and **disabled**. | Reconcile marks it `migrated` but does **not** re-enable it (only rows with the start-up-disable marker are repaired), so it stays disabled until an admin turns it on. |

  No data is lost in either case. The release notes and `docs/features/notifications.md` say: "If you go back to a Charon version without Pinglet, Pinglet providers stop sending and show as not supported. Upgrading again usually resumes them automatically; if one shows as disabled, turn it back on."
- Key rotation: `crypto/stores.go:74` re-seals `notification_providers.token_enc` for every row whatever its type, so Pinglet keys are covered.

#### 3.4.6 Preview (Commit 6)

`NotificationService.RenderTemplate` gets a Pinglet branch that does **not** use the legacy flat-map renderer (`notification_service.go:640-682`):

1. **Data source:** the handler already unmarshals the raw request body into `models.NotificationProvider` (`notification_provider_handler.go:411-415`). With the new `pinglet` JSON tag, `provider.Pinglet` holds the unsaved form's settings. `ServiceConfig` and the DB are never read. A nil `Pinglet` means no defaults.
2. Build a `notify.Message` from the handler's flat payload: `Title ← payload["Title"]`, `Body ← payload["Message"]`, `EventType ← payload["EventType"]`, `Data ← notifyMessageDataFor("pinglet", payload)`.
3. Pick the template: local copies of the Hermes built-ins (`pingletPreviewMinimalTemplate`, `pingletPreviewDetailedTemplate`) for `minimal`/`detailed`, or `provider.Config` for `custom`.
4. Render with `webhook.RenderPreview(tmpl, msg)` (`hermes providers/webhook/preview.go:21`), which uses the same `render.TemplateData` shape (nested `.Data`) as the real sender.
5. Run `validatePingletPayload`, then apply the lower-cased `priority`/`level` defaults when the payload lacks those keys, and re-marshal with `json.Marshal` (sorted keys, as Hermes does). Return the re-marshalled text and the parsed map.

**Drift guard:** a unit test sends the same `notify.Message` and settings through the real Hermes sender to an `httptest.Server`, captures the request body, and compares it to the preview output **as parsed JSON** (`json.Unmarshal` both into `any`, then `assert.Equal`), not as strings. Cases: minimal with and without title, detailed with and without data, custom with and without template `priority`, configured defaults. A Hermes bump that changes the payload shape fails CI. Both template copies go away with F5.

### 3.5 Error handling

```go
// ProviderValidationError is a user-correctable provider configuration error. Field names the
// API field ("pinglet.topic", "token", "config"), or is empty for legacy errors; Message is a fixed,
// value-free string returned to the client verbatim.
type ProviderValidationError struct{ Field, Message string; Err error }
func (e *ProviderValidationError) Error() string // Message, plus ": " + Err.Error() when Err != nil (for logs only)
func (e *ProviderValidationError) Unwrap() error

// legacyProviderValidationMessage is the response text every pre-Pinglet validation failure returns today.
const legacyProviderValidationMessage = "Notification provider validation failed"
```

Handler: `respondProviderValidationError(c, *ProviderValidationError)` builds the same `gin.H` as `respondSanitizedProviderError` (`error`, `code: PROVIDER_VALIDATION_FAILED`, `category: validation`, `request_id` when present) and adds `"field"` **only when `Field != ""`**. `Create` and `Update` use `errors.As`.

**Legacy wraps (Commit 3, byte-identical responses):** every error that `isProviderValidationError` matches today is wrapped at its source as `&ProviderValidationError{Message: legacyProviderValidationMessage, Err: original}` with an empty `Field`:

| Today's matched substring | Source wrapped in Commit 3 |
| --- | --- |
| `invalid custom template` (incl. `failed to parse/render template`, `rendered template` inside it) | `CreateProvider` / `UpdateProvider` custom-template `RenderPreview` check |
| `invalid Discord webhook URL` | `validateDiscordProviderURL` callers in `CreateProvider` / `UpdateProvider` |
| `invalid Slack webhook URL` | `validateSlackURL` callers in `CreateProvider` / `UpdateProvider` |

Errors not matched today (for example `slack webhook URL is required`, F9) are **not** wrapped, so their current 500 response is unchanged. `isProviderValidationError` and its substring list are **deleted** in Commit 3 (every source it matches today is wrapped at one call site: Discord URL, Slack URL, custom template; no fallback is kept). Its two unit tests (`TestIsProviderValidationError`, `TestIsProviderValidationError_Comprehensive`) are deleted with it, replaced by `errors.As` tests. A handler test per row of the table above asserts the full JSON body is exactly what it is today (keys `error`, `code`, `category`, `request_id`, and **no** `field`). All other existing handler tests stay unmodified and green.

Pinglet errors (Commit 5) use their own field-specific messages.

| Scenario | Behaviour |
| --- | --- |
| Stored `service_config` corrupt or empty on dispatch | `buildNotifySender` errors. A warning is logged (provider name only). No send. Test endpoint returns `PROVIDER_TEST_FAILED`. |
| Stored `service_config` corrupt on update | Treated as a host change: the key must be entered again (§3.4.2 rule 6). |
| Stored key cannot be opened (rotated key missing) | Existing `ErrProviderCredentialUnreadable` → `PROVIDER_CREDENTIAL_UNREADABLE` |
| Pinglet returns 401 or 403 | `PROVIDER_TEST_AUTH_REJECTED`. Dispatch logs an error. No retry. |
| Pinglet returns 429 or 5xx | Wrapper retries up to 3 times, then errors (R3) |
| Base URL resolves to a private or loopback address | Rejected at save (`pinglet.base_url`, via `validatePingletBaseURLFunc`) and again at dispatch by the wrapper's `URLValidator` (catches DNS rebinding) |
| DNS for the base URL fails at save | Rejected at save (`pinglet.base_url`, "Server URL could not be resolved or is not allowed") |
| Flag `feature.notifications.service.pinglet.enabled=false` | `providerReceives` false. No dispatch. CRUD still works (same as Ntfy). |

---

## 4. Frontend Design

### 4.1 Provider metadata (Commit 3, frontend part)

`frontend/src/api/notifications.ts`:

```ts
type UrlPlaceholder = { i18nKey: string } | { literal: string };

interface ProviderTypeMeta {
  userEntersToken: boolean;      // the form shows a credential field (false for webpush: its key is server-generated)
  jsonTemplates: boolean;
  tokenLabelKey?: string;        // i18n key for the credential label (required when userEntersToken)
  tokenPlaceholderKey?: string;  // i18n key for the credential placeholder (required when userEntersToken)
  urlPlaceholder: UrlPlaceholder;
}

export const PROVIDER_TYPE_META = {
  discord:  { userEntersToken: false, jsonTemplates: true, urlPlaceholder: { literal: 'https://discord.com/api/webhooks/...' } },
  gotify:   { userEntersToken: true,  jsonTemplates: true, tokenLabelKey: 'notificationProviders.gotifyToken',
              tokenPlaceholderKey: 'notificationProviders.gotifyTokenPlaceholder', urlPlaceholder: { literal: 'https://gotify.example.com/message' } },
  pushover: { userEntersToken: true,  jsonTemplates: true, tokenLabelKey: 'notificationProviders.pushoverApiToken',
              tokenPlaceholderKey: 'notificationProviders.pushoverApiTokenPlaceholder', urlPlaceholder: { i18nKey: 'notificationProviders.pushoverUserKeyPlaceholder' } },
  webpush:  { userEntersToken: false, jsonTemplates: true, urlPlaceholder: { literal: 'https://example.com/webhook' } },
  // … webhook, email, telegram, slack, ntfy with today's exact strings; pinglet added in Commit 7
} as const satisfies Record<string, ProviderTypeMeta>;

export const SUPPORTED_NOTIFICATION_PROVIDER_TYPES = Object.keys(PROVIDER_TYPE_META) as …;
export const providerUserEntersToken = (t?: string) => …;
export const providerSupportsJSONTemplates = (t?: string) => …;
export const providerTokenLabelKey = (t?: string) => …;      // falls back to gotifyToken, as today's chain does
export const providerTokenPlaceholderKey = (t?: string) => …; // falls back to gotifyTokenPlaceholder
export const providerUrlPlaceholder = (t: TFunction, type?: string) => string;
```

The values reproduce today's chains exactly, including fallbacks (`Notifications.tsx:257` falls back to the webhook literal; `:286`/`:296` fall back to the Gotify keys; the stored-token placeholder `gotifyTokenKeepPlaceholder` still wins when `has_token`). `userEntersToken` is `false` for `webpush`, matching every current frontend token chain; the backend's `HasToken` for `webpush` stays `true` because the server-generated VAPID key is still a sealed credential.

Replaced chains (9): `notifications.ts:3` (allowlist derived from the meta keys) and `:67` (sanitizer), `Notifications.tsx:27` (`isSupportedProviderType`), `:45`, `:167`, `:284` (token chains), `:257` (URL placeholder), `:286` (token label), `:296` (token placeholder). The `isGotify`/`isTelegram`/… booleans that remain for type-specific blocks (`:158-164`) stay. No new i18n keys in Commit 3. Existing vitest suites pass unchanged.

### 4.2 Types (Commit 7)

```ts
export type PingletPriority = '' | 'silent' | 'normal' | 'urgent';
export type PingletLevel = '' | 'info' | 'success' | 'warning' | 'error';
export interface PingletSettings { namespace: string; topic: string; base_url: string; priority: PingletPriority; level: PingletLevel; }
// NotificationProvider gains: pinglet?: PingletSettings;
```

`sanitizeProviderForWriteAction` keeps `pinglet` only for `type === 'pinglet'` and removes it for every other type. It also removes `url` for Pinglet, because the server derives it. The frontend never reads `service_config`.

Meta entry: `pinglet: { userEntersToken: true, jsonTemplates: true, tokenLabelKey: 'notificationProviders.pingletApiKey', tokenPlaceholderKey: 'notificationProviders.pingletApiKeyPlaceholder', urlPlaceholder: { literal: '' } }` (the URL field is hidden for Pinglet).

### 4.3 Component: `frontend/src/components/notifications/PingletProviderFields.tsx` (new)

Notifications.tsx is already over 1,000 lines, so the Pinglet fields go in their own component. It takes the parent form's `register`, `control` and `errors` (react-hook-form).

| Element | `data-testid` | Notes |
| --- | --- | --- |
| Namespace input (required) | `provider-pinglet-namespace` | pattern `^[A-Za-z0-9._~-]+$`, max 128, not `.`/`..`. Help text: "The namespace your API key belongs to (the `acme` in pinglet.dev/acme/alerts)". |
| Topic input (required) | `provider-pinglet-topic` | Hermes topic regex. Help: "Lower-case letters, numbers, - or _. Created on first send." |
| API key (password, write-only) | reuses `provider-gotify-token` | Label and placeholder from the meta keys. Required when `!initialData?.has_token` **or** when the Custom server URL's host differs from `initialData.pinglet.base_url`'s (empty = pinglet.dev), with the help line "Enter the API key again when changing the server URL". Keeps the stored-token hint otherwise. Soft hint (not an error) if the value does not start with `pinglet_`. |
| Advanced `<details>` (closed by default) | `provider-pinglet-advanced` | holds the three controls below |
| Priority select | `provider-pinglet-priority` | Options: Default, Silent, Normal, Urgent |
| Level select | `provider-pinglet-level` | Options: Default, Info, Success, Warning, Error |
| Custom server URL | `provider-pinglet-base-url` | optional, `validateUrl`. Help: "Leave blank to use pinglet.dev." |

`ProviderForm` changes:

- The `<option value="pinglet">` uses `t('notificationProviders.pinglet')`.
- The generic URL block is hidden when `type === 'pinglet'`, as for Web Push. The URL is derived.
- `PingletProviderFields` renders when `type === 'pinglet'`.
- The token block uses `providerUserEntersToken`.
- The JSON template section stays visible. For Pinglet, the Minimal and Detailed preset buttons set **Pinglet-shaped, `toJSON`-escaped** examples (`{"message": {{toJSON .Message}}, "title": {{toJSON .Title}}}`), and a help line says that custom templates must include `"message"`, may set `"priority"`/`"level"` (lower-case values), and that Detailed's `data` field is a Pinglet Pro feature.
- The preview request includes the form's current `pinglet` object so defaults are previewed before saving.
- `useEffect` reset: `pinglet` defaults to `{namespace:'', topic:'', base_url:'', priority:'', level:''}`, merged with `initialData.pinglet` when editing.
- The list row shows `provider.url` (the derived URL) as today.

### 4.4 i18n

New keys under `notificationProviders.`: `pinglet`, `pingletNamespace`, `pingletNamespaceHelp`, `pingletNamespaceInvalid`, `pingletTopic`, `pingletTopicHelp`, `pingletTopicInvalid`, `pingletApiKey`, `pingletApiKeyPlaceholder`, `pingletApiKeyFormatHint`, `pingletApiKeyReenterHint`, `pingletAdvanced`, `pingletPriority`, `pingletLevel`, `pingletDefaultOption`, `pingletBaseUrl`, `pingletBaseUrlHelp`, `pingletTemplateHelp`, plus the option labels (`pingletPrioritySilent|Normal|Urgent`, `pingletLevelInfo|Success|Warning|Error`). Added to **all 28 locales** in `frontend/src/locales/*/translation.json` (English text for untranslated locales where that is existing practice). New `frontend/src/__tests__/pingletLocales.test.ts` reuses `missingLocaleKeys` from `__tests__/utils/localeKeys` (pattern of `connectionTestLocales.test.ts`) and asserts `[]`.

---

## 5. Security Considerations

| Concern | Mitigation |
| --- | --- |
| **Secret storage** | API key sealed through `sealProviderToken` (`crypto.VersionedCipher`), or legacy plaintext only when no key is configured (existing behaviour for every token type). `BeforeSave` fails closed if not sealed. Key rotation covered by `crypto/stores.go:74`. |
| **Secret exposure** | `Token json:"-"`. Responses carry only `has_token`. `/test` and `/preview` reject any non-empty body `token` regardless of claimed type (`TOKEN_WRITE_ONLY`). The key never appears in `service_config`, `url` or `pinglet`. Unit test: marshal a Pinglet provider response and assert the key string is absent. Playwright: GET body and DOM never contain it. |
| **Key sent to a new destination** | Changing the effective base URL host requires re-entering the key (§3.4.2 rule 6), so an edit cannot redirect a stored key to another host. |
| **Log redaction** | Only `SanitizeForLog(Name)` and Hermes errors are logged; Hermes errors are key-free by contract. Test captures logger output during a failed Pinglet dispatch (401 from httptest) and asserts neither the key nor `Bearer` appears. QA greps container logs during the live smoke test for `pinglet_`. |
| **Error echo** | Hermes enum errors echo the raw value (`%q`); Charon's classifier and save-time messages are fixed strings. |
| **SSRF (base URL)** | Checked twice: at save (structural checks + `validatePingletBaseURLFunc` → `notifyURLValidator`: HTTPS only unless `CHARON_ENV=test` or the development opt-in, private and loopback blocked, CGNAT allowed as today) and at every send (wrapper `URLValidator` + `SafeHTTPClient` dial-time IP checks, which defeat DNS rebinding). Userinfo, query and fragment rejected. Namespace and topic are limited to unreserved characters (`.`/`..` rejected). |
| **Header injection** | Key: no whitespace or control characters. Go's `net/http` also rejects invalid header values. |
| **Redirects** | Default 0. When an operator allows some, the safe client re-validates each hop and Go removes `Authorization` on a different-hostname redirect. A test pins this (`127.0.0.1` → `localhost`, `CHARON_NOTIFY_MAX_REDIRECTS=1`). |
| **Authorisation** | Create, update, delete, test and preview stay admin-only. Non-admin list redaction adds `pinglet`. |
| **Template injection** | Built-ins and Pinglet presets use `toJSON`. Custom templates are validated on save. Hermes re-parses and re-marshals before sending. |
| **GORM security scan** | **Triggered** (`backend/internal/models/**` changes and a new `updates` key in `UpdateProvider`). `./scripts/scan-gorm-security.sh --check` must report zero CRITICAL/HIGH. |
| **Commit scope** | Not a security fix: use plain `feat(notifications):`, not `(security)`. |

---

## 6. Test Plan

All commands run in the **foreground** and block until they finish (`CLAUDE.md` Execution Discipline). Dev agents run only scoped tests. QA runs the full DoD gates once.

### 6.1 Backend unit tests (`go test ./internal/services/... ./internal/api/handlers/... ./internal/models/...`)

| File | Cases |
| --- | --- |
| `services/notification_provider_types_test.go` (new, Commit 3) | Table covers every type. `supportsJSONTemplates` (including `generic` → true), `isSupported…`, `ProviderTypeHasToken` and `isDispatchEnabled` (flag on, off, missing → default) give the same answers as before for all 9 existing types, then for Pinglet (Commit 5). Pins the broadening: `ProviderTypeHasToken("Gotify")` and `(" ntfy ")` → true. |
| `services/notification_service_registry_consistency_test.go` | Derived from `SupportedNotificationProviderTypes()`. Pinglet registered. |
| `services/notification_service_json_test.go` | **Unmodified** in Commit 3 (still asserts `generic`). |
| `services/notification_provider_states_test.go` (B1) | A row of a type the build does not support (fixture type `"futuretype"`), `migration_state="migrated"`, `enabled=true`: reconcile leaves every column unchanged; `SendExternal` does not dispatch to it (httptest server receives nothing); `SecurityEventSubscriptions` ignores it. Companion: same type with `migration_state=""` → `deprecated`, `enabled=false`. |
| `services/notify_pinglet_test.go` (new) | `validatePingletBaseURLFunc` **stubbed** in every case except the explicitly named real-validator cases, so no test touches DNS. `normalizePingletSettings`: valid input; namespace empty, `.`, `..`, `a b`, `ns/x`, 129 characters; topic `-a`, `A`, 33 characters, `a_b-c`; priority/level `"URGENT"` → `urgent`, bad values; base URL with userinfo, query, fragment, `http` when allowHTTP is false, trailing slash; stub returning an error → `pinglet.base_url` error; stub called with the trimmed URL. Real-validator cases use IP literals only (`https://10.0.0.1` rejected, `https://127.0.0.1` rejected when allowHTTP is false), which `LookupIP` answers without a network query. Also `pingletDisplayURL`, `pingletEffectiveHost` (empty → `pinglet.dev`, case folding, port), `parsePingletServiceConfig` (empty/corrupt → error), `validatePingletAPIKey` (empty, whitespace, 257 characters, valid), `validatePingletPayload` (missing message, `body` alias, non-string message, `"priority":"urgent"` ok, **`"priority":"Urgent"` rejected**, non-string level, valid), `pingletMessageData` (all nil → nil, Services flattened, nested map dropped). |
| `services/notification_service_test.go` | CreateProvider/UpdateProvider for Pinglet: key sealed (`TokenEnc` set when a cipher is configured), `ServiceConfig` built from typed input, client `URL` overwritten, missing `Pinglet` → validation error, update with empty token keeps the key when the host is unchanged (namespace/topic change only), **update changing base URL host with empty token → `field: token` error**, update with a new key and new host succeeds, update with corrupt stored config and empty token → `token` error, custom template without `message` rejected. **Regressions (B2):** UpdateProvider on a Web Push row never touches `service_config`; CreateProvider on a non-Pinglet type with a preset `ServiceConfig` stores it unchanged. |
| `services/webpush_provider_service_test.go` (B2) | `ProvisionWebPush` still stores its `service_config` through `CreateProvider` and it reads back (`VAPIDPublicKey`, `VAPIDSubject`) after Commit 5. |
| `services/notify_provider_adapter_test.go` | `providerConfigMap` Pinglet keys (api_key from the opened Token). Corrupt ServiceConfig → error. `resolveTemplateFields("detailed")` passes through for Pinglet, still translates for Discord. **End to end** through `buildNotifySender` + real wrapper + `httptest.Server` (`CHARON_ENV=test`): path `/acme/alerts`, `Authorization: Bearer <key>`, body for minimal, detailed (with and without data), custom, defaults vs template override. **Dispatch ignores the `url` column.** |
| `services/notification_service_template_test.go` | Preview drift guard (§3.4.6), compared as parsed JSON. Preview reads `Pinglet` defaults from the passed provider, never `ServiceConfig` (set `ServiceConfig` to conflicting values and assert they are ignored). |
| `services/notify_client_adapter_test.go` | Redirect from a server reached as `127.0.0.1` to a server reached as `localhost` (distinct hostnames) does not forward `Authorization` (`CHARON_NOTIFY_MAX_REDIRECTS=1`). |
| `services/security_event_notifier_test.go` / `notification_security_summary_test.go` | Pinglet subscribed to WAF → summary true, WAF event reaches the httptest server. Flag off → not dispatched, summary false. |
| `services/notification_service_send_context_test.go` or new | Log capture: a failed Pinglet send logs neither the key nor `Bearer`. |
| `handlers/notification_provider_handler_test.go` | **Commit 3:** for each legacy wrap source (custom template, Discord URL, Slack URL) on create and update, the full JSON body equals today's (no `field` key). **Commit 4:** `TOKEN_WRITE_ONLY` on `/test` and `/preview` for a body `token` with `type` set to each token type, to `discord`, to `""` and to an unknown value; message is the generic text; token value absent from the body. **Commit 5+:** create/update Pinglet happy path (`pinglet` present, `has_token: true`, no key in body); validation 400 with `field`; non-admin list redacts `pinglet`/`url`/`service_config`, keeps `has_url`/`has_token`; `pinglet` ignored for a Discord create (no `service_config` written). Classification table: each Hermes message in §2.2 → `PROVIDER_TEST_VALIDATION_FAILED`; `invalid JSON payload: x` → same; `failed to send pinglet notification: provider returned status 401` → `PROVIDER_TEST_AUTH_REJECTED`; `failed to send pinglet notification: outbound request failed: dns lookup failed` → `PROVIDER_TEST_DNS_FAILED`; `marshal pinglet payload: x` → `PROVIDER_TEST_FAILED`; the response never contains the raw enum value. |
| `handlers/notification_coverage_test.go` | `:337` and `:512` expectations updated to the generic `TOKEN_WRITE_ONLY` message (Commit 4). |
| `models/notification_provider_test.go` | `Pinglet` is `gorm:"-"` (not migrated or stored). JSON tag is `pinglet`. |

**Live smoke test (merge gate, not CI):** `backend/internal/services/pinglet_live_test.go` with the build tag `//go:build pinglet_live` (a build tag, not `t.Skip`). Living in `package services`, it can call the unexported `buildNotifySender` / `providerConfigMap` with a real `NewNotifyTransportWrapper()`. It reads `PINGLET_API_KEY`, `PINGLET_NAMESPACE` and `PINGLET_TOPIC` and sends minimal, detailed and custom-with-priority messages. Run: `cd backend && go test -tags pinglet_live ./internal/services/ -run TestPingletLive -v`. Never part of CI; the tag keeps it out of the default build and lint. (`golangci-lint` does not enable the tag, so the file must compile under `go vet -tags pinglet_live ./internal/services/`, which is Commit 6's gate.)

### 6.2 Frontend vitest (`npx vitest run <files>`)

| File | Cases |
| --- | --- |
| `src/api/__tests__/notifications.test.ts` | `PROVIDER_TYPE_META` keys match the old allowlist; `providerUserEntersToken` false for `webpush`/`discord`/`email`/`webhook`; label/placeholder helpers return today's keys and fallbacks. `sanitizeProviderForWriteAction` keeps `token` and `pinglet` and removes `url` for Pinglet; removes `pinglet` for Discord. |
| `src/components/notifications/__tests__/PingletProviderFields.test.tsx` (new) | Required fields render. Advanced closed by default. Namespace and topic pattern errors. Soft key hint. Selects set values. Key becomes required when the base URL host changes on edit. |
| `src/pages/__tests__/Notifications.test.tsx` | Choosing Pinglet hides the URL field, shows the Pinglet fields and template section. Submit payload shape. Editing pre-fills `pinglet` and shows the stored-key hint. Switching to Discord clears the token. Preview request carries the form's `pinglet`. |
| `src/pages/__tests__/Notifications.roles.test.tsx` | Non-admin sees the hidden-for-role marker for a Pinglet row. |
| `src/__tests__/pingletLocales.test.ts` (new) | All 28 locales have every new key. |

### 6.3 Playwright (targeted, `--project=firefox` only)

`tests/settings/pinglet-notification-provider.spec.ts` (new), modelled on `ntfy-notification-provider.spec.ts`, with `page.route` mocks where that spec uses them:

- **Form rendering:** Pinglet option exists. Namespace, topic and API key visible. URL field hidden. Template section visible. Advanced closed; opening it shows priority, level and base URL. Switching to and from Discord toggles the fields.
- **CRUD:** create (POST body: `type=pinglet`, `pinglet{namespace,topic,priority,level}`, `token`, no `url`, no `gotify_token`); edit keeping the key when blank (PUT body has no `token`); edit changing the base URL requires the key; test (POST `/test` with id); delete.
- **Security:** the GET response and the whole DOM never contain the key. Key field is `type=password`.
- **Validation:** invalid topic (`Bad Topic`) blocks submit with an inline error. Invalid namespace (`a/b`) likewise. A server 400 with `field` shows a toast.
- `tests/settings/notifications-payload.spec.ts`: add a Pinglet scenario (a separate `test.fixme` in Commit 1).

Run: `npx playwright test tests/settings/pinglet-notification-provider.spec.ts tests/settings/notifications-payload.spec.ts --project=firefox`. Full suite and cross-browser runs are CI-only.

### 6.4 Live smoke-test checklist (merge blocker, run with a real key)

Recorded in `docs/issues/pinglet-notification-provider-manual-testing.md`; results go in the QA report:

1. Minimal payload accepted. Record the **success status code** (any status below 400 is success to the wrapper).
2. Detailed payload with `data` on a free account: record what Pinglet does (accepted, ignored, or 4xx). Per Q5 (recommended: warn only), the UI help says "Detailed's extra data needs Pinglet Pro".
3. **Unknown-field handling:** custom template with an extra `"time"` key. If rejected, `validatePingletPayload` adds a known-key allowlist (`message`, `body`, `title`, `priority`, `level`, `data`) and the docs say so.
4. `priority` and `level` appear correctly on the device for all values.
5. Invalid key → 401/403 → UI shows "Provider rejected authentication".
6. Wrong namespace for the key → record the status (expected 403 or 404) and the UI message.
7. Rate limiting: burst of about 20 test sends. Record whether 429 carries `Retry-After` (feeds R3 and F6).
8. A security event (for example a WAF block in the dev stack) reaches the device end to end.
9. `docker logs` contain neither `pinglet_` nor `Bearer`.
10. Backup with a Pinglet provider, restore, a send still works (key opens).
11. Kill switch: `POST /api/v1/settings {"key":"feature.notifications.service.pinglet.enabled","value":"false"}` as admin stops sends; `"true"` resumes them.

---

## 7. Documentation Updates (Commit 9)

| File | Change |
| --- | --- |
| `docs/features/notifications.md` | Add Pinglet to "Supported Services" and the provider lists. New `### Pinglet` section after Ntfy: setup steps (namespace, topic, API key from pinglet.dev), priority and level, a template example with `toJSON` and lower-case `priority`, the note that Detailed's `data` is Pro, the base URL being advanced only and needing the key again when changed, and that the key is write-only. Troubleshooting entries for auth rejected and invalid topic. A short "Going back to an older version" note with the §3.4.5 wording. A "Turning Pinglet sending off" note: there is no switch in the UI yet; an admin can call the settings API (example request) to set `feature.notifications.service.pinglet.enabled` to `false`. |
| `docs/features.md` (line ~423) | Add Pinglet to the provider sentence. |
| `ARCHITECTURE.md` (lines 134, 388, 2373) | Hermes `v0.5.0`. Pinglet in the provider lists. Blank-import list gains `providers/pinglet`. One sentence on the provider-type metadata table and Pinglet's `service_config` usage. |
| `docs/issues/pinglet-notification-provider-manual-testing.md` (new) | The §6.4 checklist plus UI checks, modelled on the Ntfy manual-testing doc. |
| `docs-site/zensical.toml` | No nav change (existing manifested page). Verify with `bash docs-site/scripts/sync-docs.sh && cd docs-site && zensical build --strict`. |
| `README.md` | Only if it lists providers (check during docs-writer). |
| Release notes (PR description) | The downgrade wording from §3.4.5 and the kill-switch note. |

---

## 8. Implementation Plan (phases)

1. **Phase 1, Playwright specs** (Commit 1, as `test.fixme`).
2. **Phase 2, Backend** (Commits 2 to 6): Hermes bump, metadata refactor, token-guard fix, persistence and API, dispatch and preview.
3. **Phase 3, Frontend** (Commits 3 [meta part] and 7).
4. **Phase 4, Integration and testing** (Commit 8): enable E2E, live smoke test, QA DoD (GORM scan, patch coverage, CodeQL, Trivy, `make lint-backend`, coverage at least 85%).
5. **Phase 5, Docs** (Commit 9).

Complexity: metadata refactor **M**, Pinglet persistence and API **M**, dispatch, data and preview **M**, frontend form **M**, i18n (28 files) **S** (mechanical), E2E **M**, docs **S**. Overall **M/L**, 9 commits.

---

## 9. Commit Slicing Strategy

**Decision: one PR (`feat/pinglet` → `development`) with ordered logical commits.** Each commit builds and passes its own gate. The PR merges only when the whole feature is done and the live smoke test has passed. Commits 3 and 4 stay in this PR (Supervisor scope ruling); Commit 3 must leave every existing test unmodified except the two `isProviderValidationError` tests it deletes along with the matcher.

| # | Commit message | Scope / files | Depends on | Validation gate |
| --- | --- | --- | --- | --- |
| 1 | `test(e2e): add Pinglet notification provider specs as fixme` | `tests/settings/pinglet-notification-provider.spec.ts` (new, every test `test.fixme`); a Pinglet scenario in `tests/settings/notifications-payload.spec.ts` as `test.fixme` | none | `npx playwright test <both files> --project=firefox --list` lists the new tests; a run reports them skipped (fixme) with the rest passing. |
| 2 | `deps: bump github.com/styxworks/hermes to v0.5.0` | `backend/go.mod`, `backend/go.sum`, `go.work.sum` if `go work sync` changes it. **No import of `providers/pinglet` yet.** | none | `cd backend && go build ./... && go test ./internal/services/... ./internal/api/handlers/...` green. `go mod verify`. |
| 3 | `refactor(notifications): centralise provider type metadata` | Backend: `services/notification_provider_types.go` (+test), thin wrappers in `notification_service.go` (with the `generic` alias), derived consistency test, `ProviderValidationError` + legacy wraps + `respondProviderValidationError` + `errors.As`, `presentProvider`. Frontend: `PROVIDER_TYPE_META` (`userEntersToken`, `jsonTemplates`, `tokenLabelKey`, `tokenPlaceholderKey`, `urlPlaceholder`) + helpers; the 9 chains replaced. **No behaviour change; the only existing tests touched are the two `isProviderValidationError` unit tests, deleted with the matcher and replaced by `errors.As` and byte-identical response tests.** | 2 | Scoped `go test` for services and handlers (existing tests unchanged and green; new byte-identical legacy response tests). `npx vitest run src/api src/pages/__tests__/Notifications*.test.tsx`. `npm run type-check`. `git diff --stat HEAD~1 -- '*_test.go' '*.test.ts*'` shows only new files plus those two deletions. |
| 4 | `fix(notifications): reject credentials on test and preview for every provider` | Handler `Test` and `Preview`: one type-agnostic guard (any non-empty body `token` → `TOKEN_WRITE_ONLY`, generic message), replacing the four `req.Type` branches (adds the missing Ntfy case) and the "Gotify token" preview text. Handler tests; `notification_coverage_test.go:337,512` updated. | 2 | Scoped handler tests |
| 5 | `feat(notifications): store and validate Pinglet provider settings` | `models/notification_provider.go` (`PingletSettings`, computed field), `services/notify_pinglet.go` (+test, `validatePingletBaseURLFunc` hook), metadata entry + `FlagPingletServiceEnabled` + blank import, `CreateProvider`/`UpdateProvider` Pinglet branch (service-layer `service_config` rule, host-change key rule), handler request field + redaction + `presentProvider` view, reconcile test (B1), `ProvisionWebPush` regression (B2), service and handler tests | 3, 4 | Scoped `go test` (services, handlers, models). `./scripts/scan-gorm-security.sh --check`. |
| 6 | `feat(notifications): dispatch Pinglet notifications through Hermes` | `providerConfigMap` (error return + Pinglet case), `resolveTemplateFields` passthrough, `pingletMessageData` + `notifyMessageDataFor`, Pinglet test-failure classification, Pinglet preview + drift guard, redirect, log-redaction and security-event tests, `internal/services/pinglet_live_test.go` (`pinglet_live` tag) | 5 | Scoped `go test ./internal/services/... ./internal/api/handlers/...`. `go vet -tags pinglet_live ./internal/services/`. |
| 7 | `feat(notifications): add Pinglet provider form` | `api/notifications.ts` types + sanitizer + meta entry, `components/notifications/PingletProviderFields.tsx` (+test), `Notifications.tsx` integration, presets and preview payload, 28 `locales/*/translation.json`, `__tests__/pingletLocales.test.ts`, page and roles tests | 5 (API contract) | `npx vitest run <touched test files>`. `npm run type-check`. `npm run build`. |
| 8 | `test(e2e): enable Pinglet notification provider specs` | Remove `test.fixme` from Commit 1's specs, adjust selectors to the final DOM | 6, 7 | `npx playwright test tests/settings/pinglet-notification-provider.spec.ts tests/settings/notifications-payload.spec.ts --project=firefox` all pass, zero skipped |
| 9 | `docs: document the Pinglet notification provider` | §7 files | 8 | `bash docs-site/scripts/sync-docs.sh && cd docs-site && zensical build --strict` |

**Before merge (no commit):** the §6.4 live smoke test with a real key, results recorded in `docs/reports/qa_report.md` by `qa-security`. If it calls for code changes (unknown fields, Pro `data`, retry), they land as additional `fix(notifications): …` commits in the same PR, with tests, before QA signs off.

**Rollback and contingency (whole PR):**

- No schema change and no migration, so reverting the merge commit is clean and no data is lost. On a reverted build, Pinglet rows that were already reconciled (`migrated`, the usual case) stay `enabled=true` but are **never dispatched** and show as not supported in the UI; re-applying the feature makes them **resume sending at once**. Rows that were never reconciled are marked `deprecated` and disabled, and stay disabled after re-applying until an admin turns them on (§3.4.5).
- **Kill switch without a redeploy:** set `feature.notifications.service.pinglet.enabled` to `false`. There is **no UI** for this, and the `/api/v1/feature-flags` endpoint ignores the key (F7). It works through the admin-only generic settings API (`POST /api/v1/settings` with `{"key":"feature.notifications.service.pinglet.enabled","value":"false"}`) or a direct edit of the `settings` table. Dispatch reads the flag on every send, so no restart is needed.
- If the smoke test shows Pinglet incompatibilities that need a Hermes change, the PR **waits** for a Hermes patch release (`v0.5.x`) and Commit 2 is amended to that version. Do not work around Hermes bugs in Charon.
- Commits 2 to 4 are useful without Pinglet. If the feature is abandoned they could be cherry-picked into a separate `refactor`/`fix` PR, but only on the user's explicit call. The default stays one PR.

Commit messages and the PR description must not contain session IDs or `claude.ai/code/session_…` links.

---

## 10. Priorities & Ordering

This work is a user request (not a submitted issue). No critical or high findings were found, so nothing preempts it. Under the `CLAUDE.md` rule, bug fixes that touch the same code go before the `feat` commits inside the PR.

| ID | Finding | Severity | Disposition |
| --- | --- | --- | --- |
| F1 | Provider-type policy copied in 18 places across backend and frontend (§2.4), already drifting (F2) | Low (maintainability) | **In this PR, Commit 3** (refactor before feat). |
| F2 | `Test` handler's `TOKEN_WRITE_ONLY` guard keys on the client-supplied `type` and covers Gotify, Slack, Telegram and Pushover but **not Ntfy** (`notification_provider_handler.go:319-338`). The `Preview` guard always says "Gotify token". Low impact: the test endpoint ignores the body token and loads the saved row. | Low | **In this PR, Commit 4** (`fix:` before the `feat` commits), made type-agnostic. |
| F3 | Existing template preset buttons (`Notifications.tsx:312,315`) build `"{{.Message}}"` without `toJSON`, so a message containing `"` gives invalid JSON for anyone saving the preset as a custom template | Low | **File a GitHub issue.** Pinglet presets use `toJSON` from the start. |
| F4 | `POST /notifications/providers/preview` renders Charon's legacy generic shape for every type, not the provider's real Hermes payload | Low | **File a GitHub issue.** Pinglet gets a correct preview here (§3.4.6). |
| F5 | Hermes `providers/pinglet` exports no validator or preview helper, so Charon mirrors its rules and templates | Low | **File a Hermes issue** (`styxworks/hermes`) asking for `pinglet.Validate` / a preview helper. Drift tests until then. |
| F6 | Hermes transport retries 429 without honouring `Retry-After`, and retries POSTs with no idempotency key (possible duplicate pushes) | Low (all providers) | **File a Hermes issue** after smoke-test step 7 gives evidence. |
| F7 | `feature_flags_handler.go:35-57` `defaultFlags`/`defaultFlagValues` list only the Discord, Email, Gotify, Webhook and Telegram service flags (all reported as default `false`, while the service defaults Gotify, Webhook and Telegram to `true`). Slack, Pushover, Ntfy, Web Push (and now Pinglet) are missing, and `upsertFlags` ignores unknown keys (`:182-187`). The per-type kill switches are therefore not reachable through `/feature-flags` or any UI; only the generic settings API or a DB edit works. | Low | **File a GitHub issue** (align the flag list and defaults with the provider metadata table, ideally derived from it). Not widened into this PR; §9 and Q8 state the limitation plainly. |
| F8 | A security-relevant finding about other providers, outside this PR. | To be assessed privately | **Report through a private security advisory per `SECURITY.md`**, not a public issue. Public wording stays generic (for example `fix(security): harden notification provider settings handling`). If the advisory rates it high or critical it ships first as its own PR; otherwise it does not preempt this PR. Pinglet applies its own stricter rule from the start (§3.4.2 rule 6). |
| F9 | `CreateProvider` returns `slack webhook URL is required` (`notification_service.go:705`), which `isProviderValidationError` does not match, so a Slack create with no webhook URL answers **500 `PROVIDER_CREATE_FAILED`** instead of a 400 | Low | **File a GitHub issue.** Deliberately not fixed in Commit 3 (no-behaviour-change). |

Order: file F3 to F7 and F9 as issues and F8 as a private advisory when implementation starts → Commits 1 to 4 (tests, foundation, refactor, F2 fix) → Commits 5 to 9 (feature) → live smoke test → QA → merge. None of F3 to F9 blocks this PR.

**Coordination:** `docs/plans/current_spec.md` holds the pending StyxWorks organisation-move plan. Both touch `ARCHITECTURE.md` (and possibly `backend/go.mod` import paths). Whichever PR merges second rebases. No functional dependency.

---

## 11. Risks

| ID | Risk | Likelihood | Mitigation |
| --- | --- | --- | --- |
| R1 | Pinglet rejects payload keys it does not know (custom templates with `time`/`event`) | Medium | Smoke-test step 3. If confirmed, add a key allowlist in `validatePingletPayload` and document it. Built-ins are already safe. |
| R2 | `data` (Detailed) rejected on free accounts, or nulls and arrays rejected | Medium | `pingletMessageData` sends flat scalars only and omits `data` when empty. Smoke-test step 2. UI help text (Q5). |
| R3 | 429 storms or duplicate sends from transport retries | Low/Medium | Smoke-test step 7. F6 upstream. Existing per-send timeout limits the damage. |
| R4 | Charon's mirrored validation or preview drifts from Hermes on a future bump | Medium | Drift tests (preview equals the real sender body as parsed JSON; end-to-end payload tests). F5 removes the mirrors. |
| R5 | Derived `url` mistaken for a source of truth by future code | Low | Doc comment on the model field. Test proves dispatch ignores it. Server always overwrites it. |
| R6 | `service_config` written or cleared for a non-Pinglet row by the new create/update paths | Low (high impact) | Service-layer rule (§3.4.2 rule 1): touched only for `type=="pinglet"`. Regression tests for `UpdateProvider` on Web Push, `CreateProvider` with a preset value, and `ProvisionWebPush` end to end. |
| R7 | Pinglet changes its API key format or limits (namespace length) | Low | No strict key format enforced (Q3). Namespace cap is Charon's own, generous (Q2). |
| R8 | Downgrade or revert: Pinglet rows stop sending; on re-upgrade reconciled rows **resume sending automatically**, never-reconciled rows stay disabled | Expected | Documented (§3.4.5, release notes). Existing reconcile behaviour, pinned by the B1 test. No data loss. Admins who want them to stay off after re-upgrading disable them or use the kill switch first. |
| R9 | Operators expect to find the Pinglet kill switch in the feature-flags UI/API and cannot | Low | Docs give the settings-API request (§7). F7 filed. |
| R10 | Save-time DNS lookup for a custom base URL is slow or flaky | Low | Only when a base URL is set (Advanced, rare). The validator has a timeout. Tests stub it. |

---

## 12. Open Questions for the User

Each question shows the **Supervisor's recommendation, pending user confirmation**. None of these are user decisions yet.

1. **Q1, data model.** Recommended: **Option C** (typed settings in `service_config`, key in the sealed `token`, server-derived display `url`), with the B2 rule enforced in the service layer (`service_config` touched only for Pinglet). Alternative: dedicated columns (B). The API contract is the same either way.
2. **Q2, namespace length.** Recommended: a **128-character cap, documented as Charon's own limit** (Pinglet publishes none). Do you know the real limit?
3. **Q3, API key format.** Recommended: **soft UI hint** for `pinglet_` prefix, plus server checks only for non-empty, ≤ 256 characters, no whitespace or control characters. **No** `pinglet_`+64 hex enforcement.
4. **Q4, per-event priority and level.** Recommended: **static per-provider defaults** now (users can vary them through a custom template using `.EventType`); file automatic per-event mapping as a follow-up issue.
5. **Q5, Detailed template on free accounts.** Recommended: **warn only** (help text), whatever the smoke test shows, unless Pinglet rejects the whole message.
6. **Q6, custom base URL in the UI.** Recommended: keep it in a **closed "Advanced" section** (checked twice for SSRF; key re-entry on host change).
7. **Q7, live smoke test.** **Left to you:** who supplies the Pinglet test account and key (namespace, topic)? Minimum is a free account; testing on Pro as well would confirm `data` handling.
8. **Q8, feature flag default.** Recommended: **default on**, mirroring Ntfy, with the smoke test as a merge blocker. Honest kill-switch note: there is no UI toggle and `/feature-flags` ignores the key (F7); turning it off needs the admin settings API or a DB edit.

---

## 13. Implementation Notes (Commits 1 to 4)

Deviations and corrections found while implementing. Where these differ from the sections above, this section wins.

- **Frontend metadata location (§4.1, §9 row 3).** `PROVIDER_TYPE_META` and its helpers live in `frontend/src/api/notificationProviderMeta.ts`, not in `api/notifications.ts`: several page tests mock `../api/notifications` with factories that lack new exports, and Vitest throws on a missing mock export. `api/notifications.ts` re-exports `SUPPORTED_NOTIFICATION_PROVIDER_TYPES` and its type, so public names are unchanged. Its tests are in `frontend/src/api/__tests__/notificationProviderMeta.test.ts`.
- **Line references.** `Notifications.tsx:27` is the `supportsJSONTemplates` chain; `isSupportedProviderType` (`:17`) already used the array. The token label and placeholder were at `:287` and `:295`. The full URL placeholder set was email, telegram, slack, pushover, ntfy, discord, gotify and the webhook/webpush literal.
- **Registry consistency test (§3.4.1).** `notification_service_registry_consistency_test.go` was left unmodified so Commit 3 stays a no-edit refactor; the derived check lives in `notification_provider_types_test.go`. Decide in Commit 5 whether the literal list in the old test is replaced.
- **Commit 3 gate.** Besides the deleted `notification_provider_handler_validation_test.go`, `notification_coverage_test.go` shows as modified (one function removed). `webpush_handler.go` also uses `presentProvider` (two-line DRY).
- **Commit 4.** The guard is `rejectCredentialInBody`; its message constant is named `providerWriteOnlyFieldMessage` (a name containing "Credentials" trips gosec G101). `notification_coverage_test.go` is package `handlers` and uses the literal message. Non-string `token` values on preview still pass the guard, as before; the body's `token` is never read (`json:"-"`).
- **E2E (Commit 1).** The Firefox run was blocked locally by another container holding host port 8080, so Commit 1 was verified with `--list` only; run the specs for real in Commit 8. Label and selector assumptions to verify then are listed in the Commit 1 hand-off (namespace, topic, API key, Advanced summary, priority, level, custom server URL, inline error texts, toast test id, delete confirmation).
