package forwardauth

import "testing"

// These values are part of the persisted contract: changing the cookie name, audience
// or HKDF label breaks every outstanding gateway session.
func TestContractConstants(t *testing.T) {
	if CookieName != "charon_fwd_auth" {
		t.Fatalf("CookieName = %q", CookieName)
	}
	if Audience != "charon-forward-auth" {
		t.Fatalf("Audience = %q", Audience)
	}
	if HKDFInfo != "charon forward-auth v1" {
		t.Fatalf("HKDFInfo = %q", HKDFInfo)
	}
}
