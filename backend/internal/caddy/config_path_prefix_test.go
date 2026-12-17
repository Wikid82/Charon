package caddy

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/styxworks/charon/backend/internal/caddy/caddymatchtest"
	"github.com/styxworks/charon/backend/internal/models"
)

func TestPathPrefixMatch(t *testing.T) {
	assert.Equal(t, []string{"/deploy", "/deploy/*"}, pathPrefixMatch("/deploy"))
	assert.Equal(t, []string{"/a/b", "/a/b/*"}, pathPrefixMatch("/a/b"))
}

// pathPrefixGenerate generates the configuration with an ACME email, so the TLS policies are built, and returns the
// configuration with its JSON for SelectRoute.
func pathPrefixGenerate(t *testing.T, hosts []models.ProxyHost, opts ...GenerateConfigOption) (cfg *Config, raw []byte) {
	t.Helper()
	var err error
	cfg, err = GenerateConfig(hosts, "/tmp/caddy-data", "admin@example.com", "", "", false, false, false, false, true, "", nil, nil, nil, nil, nil, opts...)
	require.NoError(t, err)
	raw, err = json.Marshal(cfg)
	require.NoError(t, err)
	return cfg, raw
}

// pathPrefixRoutes returns the routes of the single server, in emission order.
func pathPrefixRoutes(cfg *Config) []*Route {
	return cfg.Apps.HTTP.Servers["charon_server"].Routes
}

// routeIndexWithPath returns the index of the first route that matches path on any of its matchers, or -1.
func routeIndexWithPath(routes []*Route, path string) int {
	for i, r := range routes {
		for _, m := range r.Match {
			for _, p := range m.Path {
				if p == path {
					return i
				}
			}
		}
	}
	return -1
}

// routeIndexWithHost returns the index of the first route whose first matcher lists exactly host, or -1.
func routeIndexWithHost(routes []*Route, host string) int {
	for i, r := range routes {
		if len(r.Match) > 0 && len(r.Match[0].Host) == 1 && r.Match[0].Host[0] == host && len(r.Match[0].Path) == 0 {
			return i
		}
	}
	return -1
}

// policySubjectCounts counts how often each subject appears across all TLS automation policies.
func policySubjectCounts(cfg *Config) map[string]int {
	counts := make(map[string]int)
	if cfg.Apps.TLS == nil || cfg.Apps.TLS.Automation == nil {
		return counts
	}
	for _, p := range cfg.Apps.TLS.Automation.Policies {
		for _, s := range p.Subjects {
			counts[s]++
		}
	}
	return counts
}

// policyWithSubject returns the subjects of the first automation policy that names subject, or nil.
func policyWithSubject(cfg *Config, subject string) []string {
	if cfg.Apps.TLS == nil || cfg.Apps.TLS.Automation == nil {
		return nil
	}
	for _, p := range cfg.Apps.TLS.Automation.Policies {
		for _, s := range p.Subjects {
			if s == subject {
				return p.Subjects
			}
		}
	}
	return nil
}

// loadedCertTags returns the tags of the custom certificates the configuration loads.
func loadedCertTags(cfg *Config) []string {
	var tags []string
	if cfg.Apps.TLS == nil || cfg.Apps.TLS.Certificates == nil {
		return tags
	}
	for _, c := range cfg.Apps.TLS.Certificates.LoadPEM {
		tags = append(tags, c.Tags...)
	}
	return tags
}

// prefixedHost returns a proxy host limited to prefix on domains, forwarding to host:port.
func prefixedHost(uuid, domains, prefix, forwardHost string, port int) models.ProxyHost {
	return models.ProxyHost{UUID: uuid, DomainNames: domains, PathPrefix: prefix, ForwardScheme: "http", ForwardHost: forwardHost, ForwardPort: port, Enabled: true}
}

// selfHostConfig returns a self-upstream host (Charon's own API port) on domains, with its recovery route.
func selfHostConfig(uuid, domains string) models.ProxyHost {
	return models.ProxyHost{UUID: uuid, DomainNames: domains, ForwardScheme: "http", ForwardHost: "127.0.0.1", ForwardPort: 8080, Enabled: true}
}

// TestPathPrefixMainRouteMatchesPrefixAndBelow checks the matcher of a prefixed host's main route: the prefix and the
// paths under it at a segment boundary, on the host's own domain.
func TestPathPrefixMainRouteMatchesPrefixAndBelow(t *testing.T) {
	cfg, raw := pathPrefixGenerate(t, []models.ProxyHost{prefixedHost("deploy", "app.example.com", "/deploy", "10.0.0.5", 8080)})

	routes := pathPrefixRoutes(cfg)
	require.Len(t, routes, 1)
	assert.Equal(t, []string{"app.example.com"}, routes[0].Match[0].Host)
	assert.Equal(t, pathPrefixMatch("/deploy"), routes[0].Match[0].Path)

	assert.Equal(t, "10.0.0.5:8080", caddymatchtest.SelectRoute(t, raw, "app.example.com", "/deploy/hook"))
	assert.Equal(t, "10.0.0.5:8080", caddymatchtest.SelectRoute(t, raw, "app.example.com", "/deploy"))
	assert.Empty(t, caddymatchtest.SelectRoute(t, raw, "app.example.com", "/deployment"), "a longer segment is not the prefix")
	assert.Empty(t, caddymatchtest.SelectRoute(t, raw, "app.example.com", "/"))
}

// TestPathPrefixRouteSortsAheadOfHostRoute is the issue scenario: the host-only route of the domain is the newer one,
// and the prefixed route still comes first.
func TestPathPrefixRouteSortsAheadOfHostRoute(t *testing.T) {
	cfg, raw := pathPrefixGenerate(t, []models.ProxyHost{
		prefixedHost("deploy", "app.example.com", "/deploy", "10.0.0.5", 8080),
		{UUID: "main", DomainNames: "app.example.com", ForwardScheme: "http", ForwardHost: "10.0.0.6", ForwardPort: 3000, Enabled: true},
	})

	routes := pathPrefixRoutes(cfg)
	prefixed := routeIndexWithPath(routes, "/deploy")
	host := routeIndexWithHost(routes, "app.example.com")
	require.NotEqual(t, -1, prefixed)
	require.NotEqual(t, -1, host)
	assert.Less(t, prefixed, host, "a path route comes before the domain's host route")

	assert.Equal(t, "10.0.0.5:8080", caddymatchtest.SelectRoute(t, raw, "app.example.com", "/deploy/hook"))
	assert.Equal(t, "10.0.0.6:3000", caddymatchtest.SelectRoute(t, raw, "app.example.com", "/"))
}

// TestPathPrefixDoesNotBlockHostRouteOfSameDomain checks that a prefixed host claims only its own route key, so an
// older host-only host on the same domain is still served.
func TestPathPrefixDoesNotBlockHostRouteOfSameDomain(t *testing.T) {
	_, raw := pathPrefixGenerate(t, []models.ProxyHost{
		{UUID: "main", DomainNames: "app.example.com", ForwardScheme: "http", ForwardHost: "10.0.0.6", ForwardPort: 3000, Enabled: true},
		prefixedHost("deploy", "app.example.com", "/deploy", "10.0.0.5", 8080),
	})
	assert.Equal(t, "10.0.0.6:3000", caddymatchtest.SelectRoute(t, raw, "app.example.com", "/unknown"))
	assert.Equal(t, "10.0.0.5:8080", caddymatchtest.SelectRoute(t, raw, "app.example.com", "/deploy"))
}

// TestPathRoutesLongestKeyFirst checks that, among path routes, the longest key sorts first whatever the host age.
func TestPathRoutesLongestKeyFirst(t *testing.T) {
	cfg, raw := pathPrefixGenerate(t, []models.ProxyHost{
		prefixedHost("long", "app.example.com", "/a/b", "10.0.0.2", 2222),
		prefixedHost("short", "app.example.com", "/a", "10.0.0.1", 1111),
	})

	routes := pathPrefixRoutes(cfg)
	assert.Less(t, routeIndexWithPath(routes, "/a/b"), routeIndexWithPath(routes, "/a"))
	assert.Equal(t, "10.0.0.2:2222", caddymatchtest.SelectRoute(t, raw, "app.example.com", "/a/b/x"))
	assert.Equal(t, "10.0.0.1:1111", caddymatchtest.SelectRoute(t, raw, "app.example.com", "/a/x"))
}

// TestNestedLocationsLongestPrefixWins checks that Locations stored as /a then /a/b route /a/b/x to /a/b.
func TestNestedLocationsLongestPrefixWins(t *testing.T) {
	_, raw := pathPrefixGenerate(t, []models.ProxyHost{{
		UUID: "nest", DomainNames: "nest.example.com", ForwardScheme: "http", ForwardHost: "10.0.0.3", ForwardPort: 3333, Enabled: true,
		Locations: []models.Location{
			{UUID: "nest-a", Path: "/a", ForwardScheme: "http", ForwardHost: "10.0.0.1", ForwardPort: 1111},
			{UUID: "nest-ab", Path: "/a/b", ForwardScheme: "http", ForwardHost: "10.0.0.2", ForwardPort: 2222},
		},
	}})
	assert.Equal(t, "10.0.0.2:2222", caddymatchtest.SelectRoute(t, raw, "nest.example.com", "/a/b/x"))
	assert.Equal(t, "10.0.0.1:1111", caddymatchtest.SelectRoute(t, raw, "nest.example.com", "/a/x"))
	assert.Equal(t, "10.0.0.3:3333", caddymatchtest.SelectRoute(t, raw, "nest.example.com", "/unknown"))
}

// TestPathRecoveryRouteSortsFirstOnKeyTie checks that a prefixed host whose key has the same length as the recovery
// path's key still sorts after the recovery route on the same domain.
func TestPathRecoveryRouteSortsFirstOnKeyTie(t *testing.T) {
	recoveryKey := resetRecoveryPaths[0]
	tiedPrefix := "/" + strings.Repeat("p", len(recoveryKey)-1)
	require.Len(t, tiedPrefix, len(recoveryKey))

	cfg, raw := pathPrefixGenerate(t, []models.ProxyHost{
		selfHostConfig("self", "app.example.com"),
		prefixedHost("tied", "app.example.com", tiedPrefix, "10.0.0.5", 8080),
	}, WithSelfHop(context.Background(), SelfHopSettings{Secret: testHopSecret(t), Port: "8080"}))

	routes := pathPrefixRoutes(cfg)
	recovery := routeIndexWithPath(routes, recoveryKey)
	prefixed := routeIndexWithPath(routes, tiedPrefix)
	require.NotEqual(t, -1, recovery)
	require.NotEqual(t, -1, prefixed)
	assert.Less(t, recovery, prefixed, "the recovery route sorts first unconditionally")
	assert.Equal(t, "127.0.0.1:8080", caddymatchtest.SelectRoute(t, raw, "app.example.com", "/api/v1/emergency/security-reset"))
}

// TestPrefixedSelfUpstreamHasNoRecoveryRoute checks that only host-only hosts get a recovery route, even when the
// prefixed host forwards to Charon itself.
func TestPrefixedSelfUpstreamHasNoRecoveryRoute(t *testing.T) {
	cfg, raw := pathPrefixGenerate(t, []models.ProxyHost{selfHostConfig("self", "app.example.com")}, WithSelfHop(context.Background(), SelfHopSettings{Secret: testHopSecret(t), Port: "8080"}))
	cfgPrefixed, rawPrefixed := pathPrefixGenerate(t, []models.ProxyHost{
		{UUID: "self-prefixed", DomainNames: "app.example.com", PathPrefix: "/deploy", ForwardScheme: "http", ForwardHost: "127.0.0.1", ForwardPort: 8080, Enabled: true},
	}, WithSelfHop(context.Background(), SelfHopSettings{Secret: testHopSecret(t), Port: "8080"}))

	require.NotEqual(t, -1, routeIndexWithPath(pathPrefixRoutes(cfg), resetRecoveryPaths[1]), "the host-only self upstream keeps its recovery route")
	for _, path := range resetRecoveryPaths {
		assert.Equal(t, -1, routeIndexWithPath(pathPrefixRoutes(cfgPrefixed), path), "no recovery route for a prefixed host")
	}
	assert.Empty(t, caddymatchtest.SelectRoute(t, rawPrefixed, "app.example.com", "/emergency/security-reset"))
	assert.Equal(t, "127.0.0.1:8080", caddymatchtest.SelectRoute(t, raw, "app.example.com", "/emergency/security-reset"))
}

// TestPrefixedHostLocationsAreSkipped checks that Locations stored on a prefixed host (possible only through a database
// edit) produce no route, and that the prefixed host's own route still serves.
func TestPrefixedHostLocationsAreSkipped(t *testing.T) {
	host := prefixedHost("deploy", "app.example.com", "/deploy", "10.0.0.5", 8080)
	host.Locations = []models.Location{{UUID: "loc", Path: "/api", ForwardScheme: "http", ForwardHost: "10.0.0.6", ForwardPort: 9000}}

	cfg, raw := pathPrefixGenerate(t, []models.ProxyHost{host})
	require.Len(t, pathPrefixRoutes(cfg), 1)
	assert.Empty(t, caddymatchtest.SelectRoute(t, raw, "app.example.com", "/api/x"))
	assert.Equal(t, "10.0.0.5:8080", caddymatchtest.SelectRoute(t, raw, "app.example.com", "/deploy/x"))
}

// TestPathRouteCollisionNewestWins checks that a route key claimed twice emits only the newest claim, and that the
// configuration still passes the apply's validator.
func TestPathRouteCollisionNewestWins(t *testing.T) {
	t.Run("prefix differing only in case", func(t *testing.T) {
		cfg, raw := pathPrefixGenerate(t, []models.ProxyHost{
			prefixedHost("older", "app.example.com", "/Deploy", "10.0.0.1", 1111),
			prefixedHost("newer", "app.example.com", "/deploy", "10.0.0.2", 2222),
		})
		require.Len(t, pathPrefixRoutes(cfg), 1)
		assert.Equal(t, "10.0.0.2:2222", caddymatchtest.SelectRoute(t, raw, "app.example.com", "/deploy/x"))
		require.NoError(t, Validate(cfg))
	})

	t.Run("location against a newer prefix", func(t *testing.T) {
		older := models.ProxyHost{
			UUID: "older", DomainNames: "app.example.com", ForwardScheme: "http", ForwardHost: "10.0.0.5", ForwardPort: 8080, Enabled: true,
			Locations: []models.Location{{UUID: "loc", Path: "/deploy", ForwardScheme: "http", ForwardHost: "10.0.0.1", ForwardPort: 1111}},
		}
		cfg, raw := pathPrefixGenerate(t, []models.ProxyHost{older, prefixedHost("newer", "app.example.com", "/deploy", "10.0.0.2", 2222)})
		assert.Equal(t, "10.0.0.2:2222", caddymatchtest.SelectRoute(t, raw, "app.example.com", "/deploy/x"))
		assert.Equal(t, "10.0.0.5:8080", caddymatchtest.SelectRoute(t, raw, "app.example.com", "/x"), "the older host's main route still serves")
		require.NoError(t, Validate(cfg))
	})

	t.Run("two locations with one path on one host", func(t *testing.T) {
		host := models.ProxyHost{
			UUID: "dup", DomainNames: "app.example.com", ForwardScheme: "http", ForwardHost: "10.0.0.5", ForwardPort: 8080, Enabled: true,
			Locations: []models.Location{
				{UUID: "first", Path: "/api", ForwardScheme: "http", ForwardHost: "10.0.0.1", ForwardPort: 1111},
				{UUID: "second", Path: "/API/", ForwardScheme: "http", ForwardHost: "10.0.0.2", ForwardPort: 2222},
			},
		}
		cfg, raw := pathPrefixGenerate(t, []models.ProxyHost{host})
		assert.Equal(t, "10.0.0.1:1111", caddymatchtest.SelectRoute(t, raw, "app.example.com", "/api/x"), "the first stored Location keeps the key")
		require.NoError(t, Validate(cfg), "a skipped duplicate must not reach the validator")
	})
}

// TestPathRouteSkippedOnRedirectDomain checks that a prefixed host gets no route on a domain a redirection host serves,
// while its other domains are still served.
func TestPathRouteSkippedOnRedirectDomain(t *testing.T) {
	redirects := []models.RedirectionHost{
		{UUID: "moved", DomainNames: "app.example.com", TargetURL: "https://new.example.com", StatusCode: 301, Enabled: true},
	}
	cfg, raw := pathPrefixGenerate(t, []models.ProxyHost{
		prefixedHost("deploy", "app.example.com,other.example.com", "/deploy", "10.0.0.5", 8080),
	}, WithRedirectionHosts(redirects))

	routes := pathPrefixRoutes(cfg)
	require.Len(t, routes, 2, "the redirect and the prefixed route on the other domain")
	assert.Equal(t, []string{"other.example.com"}, routes[1].Match[0].Host)
	assert.Equal(t, "static 301", caddymatchtest.SelectRoute(t, raw, "app.example.com", "/deploy/x"))
	assert.Equal(t, "10.0.0.5:8080", caddymatchtest.SelectRoute(t, raw, "other.example.com", "/deploy/x"))
}

// TestTLSOnePolicyPerDomainNormalized checks that a trailing-dot, mixed-case spelling and a plain spelling of one domain
// are classified once, even when they belong to different hosts.
func TestTLSOnePolicyPerDomainNormalized(t *testing.T) {
	cfg, _ := pathPrefixGenerate(t, []models.ProxyHost{
		{UUID: "main", DomainNames: "App.Example.com.", ForwardScheme: "http", ForwardHost: "10.0.0.6", ForwardPort: 3000, Enabled: true},
		prefixedHost("deploy", "app.example.com", "/deploy", "10.0.0.5", 8080),
	})
	assert.Equal(t, 1, policySubjectCounts(cfg)["app.example.com"], "one policy names the domain once")
	assert.Equal(t, 0, policySubjectCounts(cfg)["App.Example.com."])
}

// TestTLSRedirectOwnsCertificate checks the owner order: a redirection host owns its domain, so its custom certificate
// is the only one loaded for that domain, and the prefixed host's certificate is not.
func TestTLSRedirectOwnsCertificate(t *testing.T) {
	redirectCert := &models.SSLCertificate{UUID: "cert-redirect", Name: "redirect", Provider: "custom", Certificate: "redirect-pem", PrivateKey: "redirect-key"}
	prefixedCert := &models.SSLCertificate{UUID: "cert-prefixed", Name: "prefixed", Provider: "custom", Certificate: "prefixed-pem", PrivateKey: "prefixed-key"}
	redirectID, prefixedID := uint(1), uint(2)

	host := prefixedHost("deploy", "app.example.com", "/deploy", "10.0.0.5", 8080)
	host.CertificateID, host.Certificate = &prefixedID, prefixedCert
	redirects := []models.RedirectionHost{
		{UUID: "moved", DomainNames: "app.example.com", TargetURL: "https://new.example.com", StatusCode: 301, Enabled: true, CertificateID: &redirectID, Certificate: redirectCert},
	}
	cfg, _ := pathPrefixGenerate(t, []models.ProxyHost{host}, WithRedirectionHosts(redirects))
	assert.Equal(t, []string{"cert-redirect"}, loadedCertTags(cfg))
}

// TestTLSMainHostOwnsCertificate checks that a main host owns its domain even when a newer prefixed host lists the same
// domain, so only the main host's custom certificate loads.
func TestTLSMainHostOwnsCertificate(t *testing.T) {
	mainID, prefixedID := uint(1), uint(2)
	main := models.ProxyHost{
		UUID: "main", DomainNames: "app.example.com", ForwardScheme: "http", ForwardHost: "10.0.0.6", ForwardPort: 3000, Enabled: true,
		CertificateID: &mainID, Certificate: &models.SSLCertificate{UUID: "cert-main", Name: "main", Provider: "custom", Certificate: "main-pem", PrivateKey: "main-key"},
	}
	prefixed := prefixedHost("deploy", "app.example.com", "/deploy", "10.0.0.5", 8080)
	prefixed.CertificateID = &prefixedID
	prefixed.Certificate = &models.SSLCertificate{UUID: "cert-prefixed", Name: "prefixed", Provider: "custom", Certificate: "prefixed-pem", PrivateKey: "prefixed-key"}

	cfg, _ := pathPrefixGenerate(t, []models.ProxyHost{main, prefixed})
	assert.Equal(t, []string{"cert-main"}, loadedCertTags(cfg))
}

// TestTLSPrefixedHostWithoutOwnedDomainLoadsNoCertificate checks that a prefixed host whose domains are all owned by a
// main host contributes no custom certificate.
func TestTLSPrefixedHostWithoutOwnedDomainLoadsNoCertificate(t *testing.T) {
	prefixedID := uint(2)
	prefixed := prefixedHost("deploy", "app.example.com", "/deploy", "10.0.0.5", 8080)
	prefixed.CertificateID = &prefixedID
	prefixed.Certificate = &models.SSLCertificate{UUID: "cert-prefixed", Name: "prefixed", Provider: "custom", Certificate: "prefixed-pem", PrivateKey: "prefixed-key"}
	main := models.ProxyHost{UUID: "main", DomainNames: "app.example.com", ForwardScheme: "http", ForwardHost: "10.0.0.6", ForwardPort: 3000, Enabled: true}

	cfg, _ := pathPrefixGenerate(t, []models.ProxyHost{main, prefixed})
	assert.Empty(t, loadedCertTags(cfg))
}

// TestTLSWildcardDecisionUsesFullList checks that a prefixed host with a wildcard decides DNS-01 on its full domain
// list, so its wildcard goes to the DNS policy while a domain the main host owns stays on HTTP-01.
func TestTLSWildcardDecisionUsesFullList(t *testing.T) {
	t.Setenv("CHARON_ENV", "e2e")
	providerID := uint(1)
	main := models.ProxyHost{UUID: "main", DomainNames: "app.example.com", ForwardScheme: "http", ForwardHost: "10.0.0.6", ForwardPort: 3000, Enabled: true}
	prefixed := prefixedHost("deploy", "*.example.com,app.example.com", "/deploy", "10.0.0.5", 8080)
	prefixed.DNSProviderID = &providerID
	prefixed.DNSProvider = &models.DNSProvider{}
	prefixed.UseDNSChallenge = true

	cfg, _ := pathPrefixGenerate(t, []models.ProxyHost{main, prefixed})
	assert.Equal(t, []string{"*.example.com"}, policyWithSubject(cfg, "*.example.com"))
	assert.Equal(t, []string{"app.example.com"}, policyWithSubject(cfg, "app.example.com"))
	assert.Equal(t, 1, policySubjectCounts(cfg)["app.example.com"])
}

// TestTLSIPSubjectsDeduped checks that an IP literal shared by a host-only host and a prefixed host is one subject.
func TestTLSIPSubjectsDeduped(t *testing.T) {
	cfg, _ := pathPrefixGenerate(t, []models.ProxyHost{
		{UUID: "ip", DomainNames: "10.0.0.5", ForwardScheme: "http", ForwardHost: "10.0.0.6", ForwardPort: 3000, Enabled: true},
		prefixedHost("ip-deploy", "10.0.0.5", "/deploy", "10.0.0.7", 8080),
	})
	require.NotNil(t, cfg.Apps.HTTP.Servers["charon_server"].AutoHTTPS)
	assert.Equal(t, []string{"10.0.0.5"}, cfg.Apps.HTTP.Servers["charon_server"].AutoHTTPS.Skip)
	assert.Equal(t, []string{"10.0.0.5"}, policyWithSubject(cfg, "10.0.0.5"))
}

// TestPathRouteEmitsValidConfig checks that a mix of prefixed and host-only hosts passes the apply's validator and
// serializes to JSON.
func TestPathRouteEmitsValidConfig(t *testing.T) {
	cfg, _ := pathPrefixGenerate(t, []models.ProxyHost{
		prefixedHost("deploy", "app.example.com", "/deploy", "10.0.0.5", 8080),
		{UUID: "main", DomainNames: "app.example.com", ForwardScheme: "http", ForwardHost: "10.0.0.6", ForwardPort: 3000, Enabled: true},
	})
	require.NoError(t, Validate(cfg))
	_, err := json.Marshal(cfg)
	require.NoError(t, err)
}

// TestTLSSharedNameAcrossDNSAndHTTPOwners checks cross-resource ownership: a newer host-only host on HTTP-01 owns a name
// and the name that an older prefixed host on DNS-01 also lists. The name appears in exactly one policy, the host-only owner's,
// and the prefixed host keeps only its wildcard. An IP-only host owns its IP for the internal policy, and the prefixed host
// that lists the same IP does not add it to DNS-01.
func TestTLSSharedNameAcrossDNSAndHTTPOwners(t *testing.T) {
	t.Setenv("CHARON_ENV", "e2e")
	providerID := uint(1)
	prefixed := prefixedHost("deploy", "*.example.com,shared.example.com", "/deploy", "10.0.0.5", 8080)
	prefixed.DNSProviderID = &providerID
	prefixed.DNSProvider = &models.DNSProvider{}
	prefixed.UseDNSChallenge = true
	hostOnly := models.ProxyHost{UUID: "main", DomainNames: "shared.example.com", ForwardScheme: "http", ForwardHost: "10.0.0.6", ForwardPort: 3000, Enabled: true}
	ipOnly := models.ProxyHost{UUID: "ip", DomainNames: "10.0.0.9", ForwardScheme: "http", ForwardHost: "10.0.0.7", ForwardPort: 3001, Enabled: true}

	cfg, _ := pathPrefixGenerate(t, []models.ProxyHost{prefixed, hostOnly, ipOnly})
	assert.Equal(t, 1, policySubjectCounts(cfg)["shared.example.com"], "the name is in one policy")
	assert.Equal(t, 1, policySubjectCounts(cfg)["10.0.0.9"], "the IP is in one policy")
	assert.Equal(t, []string{"10.0.0.9"}, cfg.Apps.HTTP.Servers["charon_server"].AutoHTTPS.Skip)
	assert.Equal(t, []string{"*.example.com"}, policyWithSubject(cfg, "*.example.com"), "the prefixed host keeps only its wildcard")
	assert.Equal(t, []string{"shared.example.com"}, policyWithSubject(cfg, "shared.example.com"), "the host-only owner's HTTP-01 policy")
}
