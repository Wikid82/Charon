package caddy

import (
	"net/http"
	"slices"

	"github.com/Wikid82/charon/backend/internal/security/forwardauth"
)

// forwardAuthVerifyPath is the Charon endpoint that answers the sign-in gateway check. The check is a sub-request
// to it, so the path is fixed here and not taken from the client request.
const forwardAuthVerifyPath = "/api/v1/auth/verify"

// forwardAuthIdentityHeaders are the identity headers Charon sets from its answer to the check. A client-supplied
// value is removed before the check and replaced only from a 2xx answer.
var forwardAuthIdentityHeaders = []string{"X-Forwarded-User", "X-Forwarded-Groups", "X-Forwarded-Name"}

// Regular expressions that remove Charon's cookie from the Cookie header sent upstream. The first removes the cookie
// with the separator in front of it. The second removes a separator left at the start. The last matches a header
// that holds nothing but separators and whitespace, which is then deleted.
const (
	forwardAuthCookieStripPattern   = `(?:^|;\s*)` + forwardauth.CookieName + `=[^;]*`
	forwardAuthCookieLeadingPattern = `^\s*;\s*`
	forwardAuthEmptyCookiePattern   = `^[\s;]*$`
)

// forwardAuthHandlers returns the handlers a gateway host runs before its upstream: stage mark, identity header
// removal, the check against Charon, and removal of Charon's cookie. reason is empty when the check was built. A
// non-empty reason means the host must fail closed with forwardAuthUnavailableHandler.
//
// The check dials Charon's API through the self-hop, so the hop secret proves to the API that the request came
// through Caddy. Without the self-hop the API cannot trust the forwarded host, so the check is not built.
func (o *generateConfigOptions) forwardAuthHandlers() (handlers []Handler, reason string) {
	if !o.forwardAuthReady {
		return nil, ReasonForwardAuthNotReady
	}
	if o.selfHop == nil || o.selfHop.secret == nil {
		return nil, ReasonForwardAuthNoSelfHop
	}
	handlers = append([]Handler{stageMark(stageForwardAuth), identityHeaderRemoval(), o.verifyHandler()}, cookieRemoval()...)
	return handlers, ""
}

// forwardAuthUnavailableHandler is the fail-closed answer for a gateway host whose check cannot be built. It stops the
// request with 503, so the upstream is never reached.
func forwardAuthUnavailableHandler() Handler {
	return Handler{
		"handler":     "static_response",
		"status_code": http.StatusServiceUnavailable,
		"body":        "Sign-in gateway is not available. Check the Security page.",
	}
}

// identityHeaderRemoval deletes the identity headers a client may have sent, so none reaches the check or the upstream
// unless Charon's answer sets it.
func identityHeaderRemoval() Handler {
	return Handler{
		"handler": "headers",
		"request": map[string]any{"delete": slices.Clone(forwardAuthIdentityHeaders)},
	}
}

// verifyHandler is the reverse_proxy sub-request that asks Charon whether the request may pass. The original body is
// not sent: Caddy drops the body of a request it rewrites to GET on the clone, so the upstream still gets it.
// A 2xx answer copies Charon's identity headers onto the request and lets the chain continue. Any other answer is
// returned to the client unchanged.
func (o *generateConfigOptions) verifyHandler() Handler {
	set := o.selfHop.selfHopHeaders()
	set["X-Forwarded-Method"] = []string{"{http.request.method}"}
	set["X-Forwarded-Uri"] = []string{"{http.request.uri}"}

	// Presence matchers: an empty list matches when the response holds the header at all. Caddy runs only the first
	// handle_response entry that matches, so the copy and the fallback are two entries in this order.
	present := make(map[string][]string, len(forwardAuthIdentityHeaders))
	copied := make(map[string][]string, len(forwardAuthIdentityHeaders))
	for _, name := range forwardAuthIdentityHeaders {
		present[name] = []string{}
		copied[name] = []string{"{http.reverse_proxy.header." + name + "}"}
	}

	return Handler{
		"handler":   "reverse_proxy",
		"upstreams": []map[string]any{{"dial": o.selfHop.dialAddress()}},
		"rewrite":   map[string]any{"method": http.MethodGet, "uri": forwardAuthVerifyPath},
		"headers": map[string]any{
			"request": map[string]any{
				"set":    set,
				"delete": []string{"Authorization"},
			},
		},
		// Charon answers the three identity headers together, so they are copied only when all three are present. A 2xx
		// answer without them continues with no identity header, because the client values were removed above.
		"handle_response": []map[string]any{
			{
				"match": map[string]any{"status_code": []int{2}, "headers": present},
				"routes": []map[string]any{{
					"handle": []map[string]any{{
						"handler": "headers",
						"request": map[string]any{"set": copied},
					}},
				}},
			},
			{"match": map[string]any{"status_code": []int{2}}},
		},
	}
}

// cookieRemoval strips Charon's cookie from the Cookie header and deletes the header when nothing else is left.
func cookieRemoval() []Handler {
	return []Handler{
		{
			"handler": "headers",
			"request": map[string]any{
				"replace": map[string][]map[string]any{
					"Cookie": {
						{"search_regexp": forwardAuthCookieStripPattern, "replace": ""},
						{"search_regexp": forwardAuthCookieLeadingPattern, "replace": ""},
					},
				},
			},
		},
		{
			"handler": "subroute",
			"routes": []map[string]any{{
				"match": []map[string]any{{
					"header_regexp": map[string]any{"Cookie": map[string]any{"pattern": forwardAuthEmptyCookiePattern}},
				}},
				// Not terminal: a terminal route replaces the rest of the chain with an empty handler, so the upstream
				// would never run for a request whose only cookie was the gateway cookie.
				"handle": []map[string]any{{
					"handler": "headers",
					"request": map[string]any{"delete": []string{"Cookie"}},
				}},
			}},
		},
	}
}

// cookieScopedHost reports whether a host with these domain names sits under the sign-in gateway cookie domain. The
// browser sends the gateway cookie to such a host, so the host strips it before the upstream sees the request.
func (o *generateConfigOptions) cookieScopedHost(domains []string) bool {
	if o.forwardAuthCookieDomain == "" {
		return false
	}
	return slices.ContainsFunc(domains, func(name string) bool {
		return forwardauth.HostWithinCookieDomain(name, o.forwardAuthCookieDomain)
	})
}
