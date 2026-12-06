// Package forwardauth holds the identifiers shared by the forward-auth sign-in gateway:
// the gateway cookie name, the audience its tokens carry, and the HKDF label that
// separates its signing key from the session key.
package forwardauth

// CookieName is the cookie that carries a forward-auth session. It is distinct from the
// management session cookie, so the two can never be confused.
const CookieName = "charon_fwd_auth"

// Audience is the token audience claim. Only forward-auth tokens carry it, and session
// tokens are rejected when they do.
const Audience = "charon-forward-auth"

// HKDFInfo is the HKDF info label used to derive the forward-auth signing key from the
// JWT secret. Changing it invalidates every outstanding gateway session.
const HKDFInfo = "charon forward-auth v1"
