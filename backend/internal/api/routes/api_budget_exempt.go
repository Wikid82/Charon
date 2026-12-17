package routes

import (
	"net/http"

	"github.com/styxworks/charon/backend/internal/cerberus"
)

// apiBudgetExemptRoutes (GitHub #2069) are the /api/v1 calls the management API budget does not count. They are the minimum an
// administrator needs to sign in again when the budget is spent. Each one either keeps its own throttle or is a
// trivial read, and none of them accepts a credential without one:
//
//   - POST /api/v1/auth/login: sign-in. Its own login throttle (middleware.AuthRateLimitLogin) counts every attempt.
//   - GET /api/v1/auth/me: session check that follows sign-in. Trivial read; it adds no budget of its own (AuthRateLimitExempt).
//   - GET /api/v1/setup: setup status, read on every page load. Trivial read that takes no credential.
//   - GET /api/v1/auth/host-icons/:uuid: host icon image. A page that shows many hosts (the app launcher grid and the
//     proxy host icon column) loads one per host at once, which can spend the burst on its own. It is a read-only
//     image fetch that the handler checks per host (callerMayOpen).
//
// Exemptions are by exact method and route template, never by prefix. An API key is never exempt (see
// cerberus.isExemptRoute). Admin control-plane calls, including /api/v1/security/api-rate-limit, are exempt for
// signed-in admins through the control-plane rule in cerberus, not through this list.
var apiBudgetExemptRoutes = []cerberus.RouteKey{
	{Method: http.MethodPost, Path: "/api/v1/auth/login"},
	{Method: http.MethodGet, Path: "/api/v1/auth/me"},
	{Method: http.MethodGet, Path: "/api/v1/auth/host-icons/:uuid"},
	{Method: http.MethodGet, Path: "/api/v1/setup"},
}
