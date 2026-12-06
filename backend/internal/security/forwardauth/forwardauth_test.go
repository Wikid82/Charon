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

func TestHostWithinCookieDomain(t *testing.T) {
	cases := []struct {
		name   string
		host   string
		domain string
		want   bool
	}{
		{"apex", "example.com", "example.com", true},
		{"subdomain", "app.example.com", "example.com", true},
		{"deep subdomain", "a.b.example.com", "example.com", true},
		{"wildcard host", "*.example.com", "example.com", true},
		{"trailing dot and case", "App.Example.COM.", "example.com", true},
		{"sibling suffix is not within", "notexample.com", "example.com", false},
		{"parent is not within", "com", "example.com", false},
		{"other domain", "other.org", "example.com", false},
		{"unicode name matches punycode domain", "bücher.example", "xn--bcher-kva.example", true},
		{"empty domain matches nothing", "example.com", "", false},
		{"empty host matches nothing", "", "example.com", false},
		{"invalid name matches nothing", "bad name.example.com", "example.com", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := HostWithinCookieDomain(tc.host, tc.domain); got != tc.want {
				t.Fatalf("HostWithinCookieDomain(%q, %q) = %v, want %v", tc.host, tc.domain, got, tc.want)
			}
		})
	}
}
