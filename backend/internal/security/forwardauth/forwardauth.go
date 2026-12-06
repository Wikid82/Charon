// Package forwardauth holds the identifiers shared by the forward-auth sign-in gateway:
// the gateway cookie name, the audience its tokens carry, and the HKDF label that
// separates its signing key from the session key.
package forwardauth

import (
	"strings"

	"golang.org/x/net/idna"
)

// CookieName is the cookie that carries a forward-auth session. It is distinct from the
// management session cookie, so the two can never be confused.
const CookieName = "charon_fwd_auth"

// Audience is the token audience claim. Only forward-auth tokens carry it, and session
// tokens are rejected when they do.
const Audience = "charon-forward-auth"

// HKDFInfo is the HKDF info label used to derive the forward-auth signing key from the
// JWT secret. Changing it invalidates every outstanding gateway session.
const HKDFInfo = "charon forward-auth v1"

// HostWithinCookieDomain reports whether name is domain or a subdomain of it, which is where a browser sends a cookie
// scoped to domain. Both are compared in punycode. A leading "*." wildcard is ignored. An empty domain matches nothing,
// and a name that does not parse matches nothing.
func HostWithinCookieDomain(name, domain string) bool {
	if domain == "" {
		return false
	}
	bare := strings.TrimSuffix(strings.TrimPrefix(strings.TrimSpace(name), "*."), ".")
	ascii, err := idna.Lookup.ToASCII(strings.ToLower(bare))
	if err != nil || ascii == "" {
		return false
	}
	return ascii == domain || strings.HasSuffix(ascii, "."+domain)
}
