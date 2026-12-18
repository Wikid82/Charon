package services

// This file exists solely for its side effects: each blank import below
// runs that provider package's init(), which self-registers a
// notify.Factory into the Hermes registry (notify.Register),
// making the provider constructible via notify.New(provider.Type, config)
// from buildNotifySender (notify_provider_adapter.go).
//
// Deliberately NOT importing providers/all here. Charon hand-picks exactly
// the provider types it currently supports (mirrored by
// isSupportedNotificationProviderType in notification_service.go) rather
// than linking every provider the module ships, per the registry design
// spec (docs/plans/notify_provider_registry_spec.md §3.6.3): Charon's own
// allowlist — not what happens to be linked into the binary — remains the
// gate on what's exposed through its API/UI. Importing providers/all would
// add binary size and transitive dependency surface for providers Charon's
// allowlist would reject anyway.
//
// Keep this list in sync with isSupportedNotificationProviderType's
// allowlist by hand; notification_service_allowlist_registry_test.go
// (or equivalent) asserts that allowlist is a subset of
// notify.RegisteredTypes(), catching drift between the two.
import (
	_ "github.com/styxworks/hermes/providers/discord"
	_ "github.com/styxworks/hermes/providers/email"
	_ "github.com/styxworks/hermes/providers/gotify"
	_ "github.com/styxworks/hermes/providers/ntfy"
	_ "github.com/styxworks/hermes/providers/pinglet"
	_ "github.com/styxworks/hermes/providers/pushover"
	_ "github.com/styxworks/hermes/providers/slack"
	_ "github.com/styxworks/hermes/providers/telegram"
	_ "github.com/styxworks/hermes/providers/webhook"
	_ "github.com/styxworks/hermes/providers/webpush"
)
