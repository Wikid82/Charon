package caddy

import (
	"net/http"
	"slices"

	"github.com/styxworks/charon/backend/internal/models"
)

// basicAuthRealm is the realm of the password prompt. It is a constant, never derived from user input.
const basicAuthRealm = "Restricted"

// basicAuthUnavailableBody is the answer of a password-prompt host whose stored credentials cannot be used. It names
// no credential and no internal state.
const basicAuthUnavailableBody = "This site is temporarily unavailable."

// requestHeaderRemoval returns a handler that deletes the named request headers before the next handler runs. The
// names are copied, so the caller's slice can change afterwards without affecting the handler.
func requestHeaderRemoval(names ...string) Handler {
	return Handler{
		"handler": "headers",
		"request": map[string]any{"delete": slices.Clone(names)},
	}
}

// unavailableHandler is a terminal answer that stops the request with 503 and the given body, so the upstream is never
// reached.
func unavailableHandler(body string) Handler {
	return Handler{
		"handler":     "static_response",
		"status_code": http.StatusServiceUnavailable,
		"body":        body,
	}
}

// basicAuthHandlers returns the password gate of a host and whether the gate was built. A built gate is the stage
// mark, Caddy's http_basic check against the stored username and bcrypt hash, and removal of the Authorization header
// so nothing downstream, the upstream included, receives the client's credentials.
//
// A host whose gate is on but whose stored credentials are not usable gets the stage mark and the fail-closed 503
// instead, and built is false. A host whose gate is off gets nil and false.
func basicAuthHandlers(host *models.ProxyHost) (handlers []Handler, built bool) {
	if !host.BasicAuthEnabled {
		return nil, false
	}
	if !host.BasicAuthCredentialsUsable() {
		return []Handler{stageMark(stageBasicAuth), basicAuthUnavailableHandler()}, false
	}
	check := Handler{
		"handler": "authentication",
		"providers": map[string]any{
			"http_basic": map[string]any{
				"accounts":   []map[string]any{{"username": host.BasicAuthUsername, "password": host.BasicAuthPasswordHash}},
				"hash":       map[string]any{"algorithm": "bcrypt"},
				"realm":      basicAuthRealm,
				"hash_cache": map[string]any{},
			},
		},
	}
	return []Handler{stageMark(stageBasicAuth), check, requestHeaderRemoval("Authorization")}, true
}

// basicAuthUnavailableHandler is the fail-closed answer for a password-prompt host without usable credentials.
func basicAuthUnavailableHandler() Handler {
	return unavailableHandler(basicAuthUnavailableBody)
}
