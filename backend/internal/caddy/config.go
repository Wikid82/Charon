package caddy

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/styxworks/charon/backend/internal/crowdsec"
	"github.com/styxworks/charon/backend/internal/crowdsec/bouncerkey"
	"github.com/styxworks/charon/backend/internal/domainname"
	"github.com/styxworks/charon/backend/internal/logger"
	"github.com/styxworks/charon/backend/internal/models"
	"github.com/styxworks/charon/backend/internal/network"
	"github.com/styxworks/charon/backend/internal/security"
	"github.com/styxworks/charon/backend/pkg/dnsprovider"
)

// serverShutdownGracePeriod bounds how long Caddy's http app waits for open
// keep-alive and HTTP/3 connections on shutdown. Caddy's default is unbounded,
// which forces Docker to SIGKILL the container on stop (issue #1706). Kept
// below Docker's default 10s stop timeout so a clean exit is possible.
const serverShutdownGracePeriod = "5s"

// crowdSecNoKeyWarning is logged once per generated config when CrowdSec is on
// but no bouncer key exists yet, so CrowdSec is left out of the proxy config.
const crowdSecNoKeyWarning = "CrowdSec is on but no bouncer key exists yet; CrowdSec is left out of the proxy configuration until a key is saved"

// resetRecoveryPaths are the only paths the recovery route for the reset endpoint
// matches. They are exact paths with no wildcard, so nothing under the prefix
// (token endpoints included) takes the route.
var resetRecoveryPaths = []string{
	"/api/v1/emergency/security-reset",
	"/emergency/security-reset",
}

// ResetRecoveryPaths returns a copy of the exact paths reserved for the reset endpoint's recovery route. The services
// layer refuses a path prefix that equals or lies under one of them.
func ResetRecoveryPaths() []string {
	return slices.Clone(resetRecoveryPaths)
}

// keyedRoute is one route of the path-route bucket, with the fields that order it. key is the route's path prefix in
// comparison form; a longer key that matches a request is more specific than a shorter one. recovery marks the reset
// endpoint's route, which sorts first. wildcard marks a route whose host matcher is wildcard-only (see
// isWildcardMatcher), which sorts after an exact-host route of the same key length. seq is the route's position in its
// bucket as emitted: hosts newest first, a host's Locations in stored order, then its recovery and main routes.
type keyedRoute struct {
	route    *Route
	key      string
	recovery bool
	wildcard bool
	seq      int
}

// isWildcardMatcher reports whether every host of a route's matcher is a wildcard (*.example.com). A matcher that
// names any exact host, even alongside a wildcard, is not wildcard.
func isWildcardMatcher(hosts []string) bool {
	if len(hosts) == 0 {
		return false
	}
	for _, host := range hosts {
		if !strings.HasPrefix(host, "*.") {
			return false
		}
	}
	return true
}

// compareKeyedRoutes orders a route bucket: recovery routes first, then the longest key, then exact hosts before
// wildcards (#2226), then emission order. The exact-before-wildcard step never applies between two recovery routes,
// which keep newest-first order. It orders the path-route bucket and the host-only bucket, whose keys are all empty. A
// recovery route sorts first unconditionally, so a prefixed host on the same domain cannot send the reset request (and
// its token) to another upstream.
func compareKeyedRoutes(a, b keyedRoute) int {
	switch {
	case a.recovery != b.recovery:
		if a.recovery {
			return -1
		}
		return 1
	case len(a.key) != len(b.key):
		return len(b.key) - len(a.key)
	case a.wildcard != b.wildcard && !a.recovery:
		// Recovery routes keep their newest-first order, so the exact-before-wildcard tie-break covers only the
		// Location, prefixed main and host-only routes. Both sides share the recovery flag at this point.
		if a.wildcard {
			return 1
		}
		return -1
	default:
		return a.seq - b.seq
	}
}

// emptyLocationKey is the claim key of a Location with an empty stored path. A NUL byte cannot occur in a stored path, so
// the key never equals a real path key, and it never equals a bare domain key.
const emptyLocationKey = "\x00"

// locationClaimKey is the route key a Location claims: its stored path in comparison form. The path is not trimmed, so
// "/api/" and "/api" stay two routes, because their Caddy matchers differ.
func locationClaimKey(path string) string {
	if path == "" {
		return emptyLocationKey
	}
	return domainname.PathPrefixKey(path)
}

// GenerateConfig creates a Caddy JSON configuration from proxy hosts.
// This is the core transformation layer from our database model to Caddy config.
func GenerateConfig(hosts []models.ProxyHost, storageDir, acmeEmail, frontendDir, sslProvider string, acmeStaging, crowdsecEnabled, wafEnabled, rateLimitEnabled, aclEnabled bool, adminWhitelist string, rulesets []models.SecurityRuleSet, rulesetPaths map[string]string, decisions []models.SecurityDecision, secCfg *models.SecurityConfig, dnsProviderConfigs []DNSProviderConfig, opts ...GenerateConfigOption) (*Config, error) {
	resolvedOpts := resolveGenerateConfigOptions(opts)
	redirectHosts := resolvedOpts.redirectHosts

	// The enforcement report is filled while hosts are built and handed to the sink on every return path.
	report := EnforcementReport{WAFOn: wafEnabled, RateLimitOn: rateLimitEnabled, ACLOn: aclEnabled}
	if resolvedOpts.enforcement != nil {
		defer func() { resolvedOpts.enforcement(report) }()
	}
	// Names on the API port are answered once here, so each route below reads a settled outcome.
	if err := resolvedOpts.selfHop.prepare(selfHopTargets(hosts)); err != nil {
		return nil, err
	}

	// The module opens only <dir>/<edition>.mmdb, so a database path that does not name such a file cannot be used by
	// the proxy, whatever the caller said. Country lists are refused while it is unavailable.
	geoIPAvailable := resolvedOpts.geoIPAvailable && strings.HasSuffix(filepath.Base(resolvedOpts.geoIPPath), ".mmdb")

	// Define log file paths for Caddy access logs.
	// When CrowdSec is enabled, we use /var/log/caddy/access.log which is the standard
	// location that CrowdSec's acquis.yaml is configured to monitor.
	// Otherwise, we fall back to the storageDir-relative path for development/non-Docker use.
	logFile := getAccessLogPath(storageDir, crowdsecEnabled)

	shutdownGracePeriod := serverShutdownGracePeriod
	config := &Config{
		Admin: &AdminConfig{
			// The admin listener must match the endpoint the backend dials. The default is the unix socket.
			Listen: resolvedOpts.adminListen,
		},
		Logging: &LoggingConfig{
			Logs: map[string]*LogConfig{
				"access": {
					Level: "INFO",
					Writer: &WriterConfig{
						Output:       "file",
						Filename:     logFile,
						Roll:         true,
						RollSize:     10, // 10 MB
						RollKeep:     5,  // Keep 5 files
						RollKeepDays: 7,  // Keep for 7 days
					},
					// Filter encoder over JSON: the access log is still JSON for CrowdSec, but request URIs
					// lose their "token" query parameter before they are written.
					Encoder: &EncoderConfig{
						Format: "filter",
						Wrap:   &EncoderConfig{Format: "json"},
						Fields: map[string]FieldFilter{
							"request>uri": {
								Filter: "query",
								Actions: []QueryAction{
									{Type: "delete", Parameter: "token"},
								},
							},
						},
					},
					Include: []string{"http.log.access.access_log"},
				},
				// Caddy's default log writes to stderr, which the container captures. Access entries
				// carry the raw request URI, so they are kept out of it and reach logs only through the
				// filtered "access" log above. Admin API request errors quote the posted configuration, so the
				// admin.api logger is kept out too: Charon logs every apply outcome itself, with the values redacted.
				// Every other runtime message keeps Caddy's default behavior.
				"default": {
					Level:   "INFO",
					Exclude: []string{"http.log.access.access_log", "admin.api"},
				},
			},
		},
		Apps: Apps{
			HTTP: &HTTPApp{
				Servers:     map[string]*Server{},
				GracePeriod: &shutdownGracePeriod,
			},
		},
		Storage: Storage{
			System: "file_system",
			Root:   storageDir,
		},
	}

	// Attach CrowdSec to the proxy only when a bouncer key exists. The bouncer
	// rejects an empty key, which fails the whole config, and each route's
	// crowdsec handler loads this app. The access log path above still follows
	// crowdsecEnabled, because the engine keeps reading the log.
	crowdsecInProxy := false
	if crowdsecEnabled {
		apiKey := getCrowdSecAPIKey(resolvedOpts.bouncerKeyPath)
		if apiKey == "" {
			logger.Log().Warn(crowdSecNoKeyWarning)
		} else {
			crowdsecInProxy = true
			enableStreaming := true

			config.Apps.CrowdSec = &CrowdSecApp{
				APIUrl:          crowdsec.LocalLAPIURL,
				APIKey:          apiKey,
				TickerInterval:  "60s",
				EnableStreaming: &enableStreaming,
			}
		}
	}

	// Group hosts by DNS provider for TLS automation policies
	// We need separate policies for:
	// 1. Wildcard domains with DNS challenge (per DNS provider)
	// 2. Regular domains with HTTP challenge (default policy)
	var tlsPolicies []*AutomationPolicy

	// Build a map of DNS provider ID to DNS provider config for quick lookup
	dnsProviderMap := make(map[uint]DNSProviderConfig)
	for _, cfg := range dnsProviderConfigs {
		dnsProviderMap[cfg.ID] = cfg
	}

	// Build a map of DNS provider ID to domains that need DNS challenge
	dnsProviderDomains := make(map[uint][]string)
	var httpChallengeDomains []string

	isE2E := os.Getenv("CHARON_ENV") == "e2e"

	// Each resource's TLS ownership is decided before the policies and the custom certificates are built, so both follow
	// the same owner. Ownership applies whether or not ACME is on, because custom certificates load either way.
	tlsCands := newTLSCandidates(hosts, redirectHosts)
	claimTLSDomains(tlsCands)

	if acmeEmail != "" || isE2E {
		// Owned domains go into the policy buckets in the order the configuration has always used (input order, then
		// redirection hosts), so a configuration without path routes stays byte-identical.
		for _, c := range tlsCands {
			if len(c.owned) == 0 {
				continue
			}
			if c.dns {
				dnsProviderDomains[*c.dnsProviderID] = append(dnsProviderDomains[*c.dnsProviderID], c.owned...)
				continue
			}
			// Skip IP addresses for ACME issuers (they'll get internal issuer later)
			for _, d := range c.owned {
				if net.ParseIP(d) == nil {
					httpChallengeDomains = append(httpChallengeDomains, d)
				}
			}
		}

		// Create DNS challenge policies for each DNS provider
		for providerID, domains := range dnsProviderDomains {
			if isE2E {
				tlsPolicies = append(tlsPolicies, &AutomationPolicy{
					Subjects:   dedupeDomains(domains),
					IssuersRaw: []any{map[string]any{"module": "internal"}},
				})
				continue
			}

			// Find the DNS provider config
			dnsConfig, ok := dnsProviderMap[providerID]
			if !ok {
				logger.Log().WithField("provider_id", providerID).Warn("DNS provider not found in decrypted configs")
				continue
			}

			// **CHANGED: Multi-credential support**
			// If provider uses multi-credentials, create separate policies per domain
			if dnsConfig.UseMultiCredentials && len(dnsConfig.ZoneCredentials) > 0 {
				// Get provider plugin from registry
				provider, providerOK := dnsprovider.Global().Get(dnsConfig.ProviderType)
				if !providerOK {
					logger.Log().WithField("provider_type", dnsConfig.ProviderType).Warn("DNS provider type not found in registry")
					continue
				}

				// Create a separate TLS automation policy for each domain with its own credentials
				for baseDomain, credentials := range dnsConfig.ZoneCredentials {
					// Find all domains that match this base domain
					var matchingDomains []string
					for _, domain := range domains {
						if extractBaseDomain(domain) == baseDomain {
							matchingDomains = append(matchingDomains, domain)
						}
					}

					if len(matchingDomains) == 0 {
						continue // No domains for this credential
					}

					// Build provider config using registry plugin
					var providerConfig map[string]any
					if provider.SupportsMultiCredential() {
						providerConfig = provider.BuildCaddyConfigForZone(baseDomain, credentials)
					} else {
						providerConfig = provider.BuildCaddyConfig(credentials)
					}

					// Get propagation timeout from provider
					propagationTimeout := int64(provider.PropagationTimeout().Seconds())

					// Build issuer config with these credentials
					var issuers []any
					switch sslProvider {
					case "letsencrypt":
						issuers = append(issuers, buildACMEIssuer(acmeEmail, acmeStaging, providerConfig, propagationTimeout))
					case "zerossl":
						issuers = append(issuers, buildZeroSSLIssuer(providerConfig, propagationTimeout))
					default: // "both" or empty
						issuers = append(issuers, buildACMEIssuer(acmeEmail, acmeStaging, providerConfig, propagationTimeout))
						issuers = append(issuers, buildZeroSSLIssuer(providerConfig, propagationTimeout))
					}

					// Create TLS automation policy for this domain with zone-specific credentials
					tlsPolicies = append(tlsPolicies, &AutomationPolicy{
						Subjects:   dedupeDomains(matchingDomains),
						IssuersRaw: issuers,
					})

					logger.Log().WithFields(map[string]any{
						"provider_id":     providerID,
						"base_domain":     baseDomain,
						"domain_count":    len(matchingDomains),
						"credential_used": true,
					}).Debug("created DNS challenge policy with zone-specific credential")
				}

				// Skip the original single-credential logic below
				continue
			}

			// **ORIGINAL: Single-credential mode (backward compatible)**
			// Get provider plugin from registry
			provider, ok := dnsprovider.Global().Get(dnsConfig.ProviderType)
			if !ok {
				logger.Log().WithField("provider_type", dnsConfig.ProviderType).Warn("DNS provider type not found in registry")
				continue
			}

			// Build provider config using registry plugin
			providerConfig := provider.BuildCaddyConfig(dnsConfig.Credentials)

			// Get propagation timeout from provider
			propagationTimeout := int64(provider.PropagationTimeout().Seconds())

			// Create DNS challenge issuer
			var issuers []any
			switch sslProvider {
			case "letsencrypt":
				issuers = append(issuers, buildACMEIssuer(acmeEmail, acmeStaging, providerConfig, propagationTimeout))
			case "zerossl":
				// ZeroSSL with DNS challenge
				issuers = append(issuers, buildZeroSSLIssuer(providerConfig, propagationTimeout))
			default: // "both" or empty
				issuers = append(issuers, buildACMEIssuer(acmeEmail, acmeStaging, providerConfig, propagationTimeout))
				issuers = append(issuers, buildZeroSSLIssuer(providerConfig, propagationTimeout))
			}

			tlsPolicies = append(tlsPolicies, &AutomationPolicy{
				Subjects:   dedupeDomains(domains),
				IssuersRaw: issuers,
			})
		}

		// Create default HTTP challenge policy for non-wildcard domains
		if len(httpChallengeDomains) > 0 {
			if isE2E {
				tlsPolicies = append(tlsPolicies, &AutomationPolicy{
					Subjects:   dedupeDomains(httpChallengeDomains),
					IssuersRaw: []any{map[string]any{"module": "internal"}},
				})
			} else {
				var issuers []any
				switch sslProvider {
				case "letsencrypt":
					issuers = append(issuers, buildACMEIssuer(acmeEmail, acmeStaging, nil, 0))
				case "zerossl":
					issuers = append(issuers, buildZeroSSLIssuer(nil, 0))
				default: // "both" or empty
					issuers = append(issuers, buildACMEIssuer(acmeEmail, acmeStaging, nil, 0))
					issuers = append(issuers, buildZeroSSLIssuer(nil, 0))
				}

				tlsPolicies = append(tlsPolicies, &AutomationPolicy{
					Subjects:   dedupeDomains(httpChallengeDomains),
					IssuersRaw: issuers,
				})
			}
		}

		// Create default policy if no specific domains were configured
		if len(tlsPolicies) == 0 {
			if isE2E {
				tlsPolicies = append(tlsPolicies, &AutomationPolicy{
					IssuersRaw: []any{map[string]any{"module": "internal"}},
				})
			} else {
				var issuers []any
				switch sslProvider {
				case "letsencrypt":
					issuers = append(issuers, buildACMEIssuer(acmeEmail, acmeStaging, nil, 0))
				case "zerossl":
					issuers = append(issuers, buildZeroSSLIssuer(nil, 0))
				default: // "both" or empty
					issuers = append(issuers, buildACMEIssuer(acmeEmail, acmeStaging, nil, 0))
					issuers = append(issuers, buildZeroSSLIssuer(nil, 0))
				}

				tlsPolicies = append(tlsPolicies, &AutomationPolicy{
					IssuersRaw: issuers,
				})
			}
		}

		config.Apps.TLS = &TLSApp{
			Automation: &AutomationConfig{
				Policies: tlsPolicies,
			},
		}
	}

	// Collect CUSTOM certificates only (not Let's Encrypt - those are managed by ACME)
	// Only custom/uploaded certificates should be loaded via LoadPEM
	customCerts := make(map[uint]models.SSLCertificate)
	// A path-prefixed host's certificate loads only when the host owns at least one of its domains for TLS. Its settings
	// stay saved and take effect if the owning host is deleted.
	tlsOwnsDomain := tlsOwningHosts(tlsCands)
	for i, host := range hosts {
		if host.HasPathPrefix() && !tlsOwnsDomain[i] {
			continue
		}
		if host.CertificateID != nil && host.Certificate != nil {
			// Only include custom certificates, not ACME-managed ones
			if host.Certificate.Provider == "custom" {
				customCerts[*host.CertificateID] = *host.Certificate
			}
		}
	}
	for _, rh := range redirectHosts {
		if rh.CertificateID != nil && rh.Certificate != nil {
			if rh.Certificate.Provider == "custom" {
				customCerts[*rh.CertificateID] = *rh.Certificate
			}
		}
	}

	if len(customCerts) > 0 {
		// Resolve the secret cipher from GenerateConfigOption(s)
		certSecrets := resolvedOpts.secrets

		var loadPEM []LoadPEMConfig
		for _, cert := range customCerts {
			// Determine private key: prefer encrypted, fall back to plaintext for migration
			var keyPEM string
			switch {
			case cert.PrivateKeyEncrypted != "" && certSecrets != nil:
				decrypted, err := certSecrets.DecryptWithVersion(cert.PrivateKeyEncrypted, cert.KeyVersion)
				if err != nil {
					logger.Log().WithField("cert", cert.Name).WithError(err).Warn("Failed to decrypt private key, skipping certificate")
					continue
				}
				keyPEM = string(decrypted)
			case cert.PrivateKeyEncrypted != "":
				logger.Log().WithField("cert", cert.Name).Warn("Certificate has encrypted key but no encryption service available, skipping")
				continue
			case cert.PrivateKey != "":
				keyPEM = cert.PrivateKey
			default:
				logger.Log().WithField("cert", cert.Name).Warn("Custom certificate has no encrypted key, skipping")
				continue
			}

			if cert.Certificate == "" {
				logger.Log().WithField("cert", cert.Name).Warn("Custom certificate missing certificate PEM, skipping")
				continue
			}

			// Concatenate chain with leaf certificate
			fullCert := cert.Certificate
			if cert.CertificateChain != "" {
				fullCert = fullCert + "\n" + cert.CertificateChain
			}

			loadPEM = append(loadPEM, LoadPEMConfig{
				Certificate: fullCert,
				Key:         keyPEM,
				Tags:        []string{cert.UUID},
			})
		}

		if len(loadPEM) > 0 {
			if config.Apps.TLS == nil {
				config.Apps.TLS = &TLSApp{}
			}
			config.Apps.TLS.Certificates = &CertificatesConfig{
				LoadPEM: loadPEM,
			}
		}
	}

	if len(hosts) == 0 && len(redirectHosts) == 0 && frontendDir == "" {
		return config, nil
	}

	// Initialize routes slice
	routes := make([]*Route, 0)
	// Track IP-only hostnames to skip AutoHTTPS/ACME
	// Admin whitelist ranges are parsed once; every deny route excludes them through denyMatcherSet.
	adminRanges := network.SplitAddressList(adminWhitelist)
	ipSubjects := make([]string, 0)

	// Track processed domains to prevent duplicates (Ghost Host fix).
	// RedirectionHost routes are built (and their domains registered here)
	// before the ProxyHost loop below, so a ProxyHost cannot silently steal
	// a domain already claimed by a RedirectionHost — whichever resource's
	// routes are built first wins any residual collision that somehow made
	// it past the service-layer checkCrossTableDomainConflict check (defense in depth,
	// see docs/plans/archive/2026-09-23_redirection-hosts-1367_spec.md §4.2/§4.3).
	processedDomains := make(map[string]bool)
	wafUnprotectedHosts := 0
	// Allow-lists that cannot admit anyone get a deny handler; counted so one Warn covers the whole apply.
	failClosedACLHosts := 0
	var failClosedACLErr error
	redirectRoutes, redirectIPSubjects := BuildRedirectRoutes(redirectHosts, processedDomains)
	routes = append(routes, redirectRoutes...)
	ipSubjects = append(ipSubjects, redirectIPSubjects...)
	// Only the redirection hosts have claimed domains at this point. Path routes on these domains are skipped.
	redirectDomains := maps.Clone(processedDomains)

	// Path routes (recovery, Location and prefixed main routes) and host-only main routes are collected into two buckets
	// and emitted after the redirects: path routes first, then host routes, then the catch-all.
	var pathRoutes []keyedRoute
	var hostRoutes []keyedRoute

	// Sort hosts by UpdatedAt desc to prefer newer configs in case of duplicates
	// Note: This assumes the input slice is already sorted or we don't care about order beyond duplicates
	// The caller (ApplyConfig) fetches all hosts. We should probably sort them here or there.
	// For now, we'll just process them. If we encounter a duplicate domain, we skip it.
	// To ensure we keep the *latest* one, we should iterate in reverse or sort.
	// But ApplyConfig uses db.Find(&hosts), which usually returns by ID asc.
	// So later IDs (newer) come last.
	// We want to keep the NEWER one.
	// So we should iterate backwards? Or just overwrite?
	// Caddy config structure is a list of servers/routes.
	// If we have multiple routes matching the same host, Caddy uses the first one?
	// Actually, Caddy matches routes in order.
	// If we emit two routes for "example.com", the first one will catch it.
	// So we want the NEWEST one to be FIRST in the list?
	// Or we want to only emit ONE route for "example.com".
	// If we emit only one, it should be the newest one.
	// So we should process hosts from newest to oldest, and skip duplicates.

	// Let's iterate in reverse order (assuming input is ID ASC)
	// The loop condition (i >= 0) prevents out-of-bounds access even if hosts is empty
	for i := len(hosts) - 1; i >= 0; i-- {
		host := hosts[i] // #nosec G602 -- bounds checked by loop condition

		if !host.Enabled {
			continue
		}

		if host.DomainNames == "" {
			// Log warning?
			continue
		}

		// Claim this host's route keys (Ghost Host detection), shared with BuildRedirectRoutes through claimRoutes
		// (redirect_routes.go). A path-prefixed host claims domain|prefix and never a domain a redirection host serves.
		pathKey, domainNames := "", host.DomainNames
		if host.HasPathPrefix() {
			pathKey = domainname.PathPrefixKey(host.PathPrefix)
			domainNames = withoutRedirectDomains(host.DomainNames, redirectDomains, "proxy_host", host.UUID)
		}
		uniqueDomains, isIPOnly := claimRoutes(domainNames, pathKey, processedDomains, "proxy_host", host.UUID)

		if len(uniqueDomains) == 0 {
			continue
		}

		if isIPOnly {
			ipSubjects = append(ipSubjects, uniqueDomains...)
		}
		matchHosts := proxyLiterals(uniqueDomains)

		// Build handlers for this host
		handlers := make([]Handler, 0)

		// Security header handlers run first on every route, so refusals from the
		// security pre-handlers still carry the profile headers.
		headerHandlers := make([]Handler, 0)

		// Build security pre-handlers for this host, in pipeline order.
		securityHandlers := make([]Handler, 0)

		// Global decisions (e.g. manual block by IP) are applied first; collect IP blocks where action == "block"
		decisionIPs := make([]string, 0)
		for _, d := range decisions {
			if d.Action == "block" && d.IP != "" {
				decisionIPs = append(decisionIPs, d.IP)
			}
		}
		if len(decisionIPs) > 0 {
			// Build a subroute that answers 403 for these remote IPs, except admin whitelist addresses.
			decisionSet := denyMatcherSet(map[string]any{"client_ip": map[string]any{"ranges": decisionIPs}}, nil, adminRanges)
			decHandler := Handler{
				"handler": "subroute",
				"routes": []map[string]any{
					{
						"match": []map[string]any{decisionSet},
						"handle": []map[string]any{
							{
								"handler":     "static_response",
								"status_code": 403,
								"body":        "Access denied: Blocked by security decision",
							},
						},
						"terminal": true,
					},
				},
			}
			// Prepend at the start of securityHandlers so it's evaluated first
			securityHandlers = appendStaged(securityHandlers, stageDecision, decHandler)
		}

		// CrowdSec handler (placeholder) — first in pipeline. The handler builder
		// now consumes the runtime flag so we can rely on the computed value
		// rather than requiring a persisted SecurityConfig row to be present.
		securityHandlers = appendStaged(securityHandlers, stageCrowdSec, buildCrowdSecHandler(&host, secCfg, crowdsecInProxy))

		// WAF handler (placeholder) — add according to runtime flag. A host with the WAF switched off for itself is not
		// eligible, so it is left out of the enforcement counts.
		if wafEnabled && !host.WAFDisabled {
			wafH, reason := buildWAFHandlerWithReason(&host, rulesets, rulesetPaths, secCfg)
			securityHandlers = appendStaged(securityHandlers, stageWAF, wafH)
			// A host whose own advanced_config WAF handler has directives is protected even when the global
			// source gives no handler. Only the count changes; no second global handler is added for it.
			protected := wafH != nil || hostHasOwnWAFHandler(&host, rulesetPaths)
			report.WAF.record(protected, reason)
			if !protected {
				wafUnprotectedHosts++
			}
		}

		// Rate Limit handler (placeholder). buildRateLimitHandler returns nil only when the thresholds are unset.
		if rateLimitEnabled {
			rlH := buildRateLimitHandler(&host, secCfg)
			report.RateLimit.record(rlH != nil, ReasonThresholdsUnset)
			securityHandlers = appendStaged(securityHandlers, stageRateLimit, rlH)
		}

		// Add Access Control List (ACL) handler if configured and global ACL is enabled
		if aclEnabled && host.AccessListID != nil && host.AccessList != nil && host.AccessList.Enabled {
			if isCountryList(host.AccessList) && !geoIPAvailable {
				// Without a usable database the country list is not enforced: no country matcher and no ACL handler,
				// so the host stays reachable. The report names the list for the status and the alert.
				report.CountryListsWithoutDatabase = withSortedName(report.CountryListsWithoutDatabase, host.AccessList.Name)
			} else {
				// The mark precedes the geoip2 handlers and the ACL handler, which both decide on this list.
				securityHandlers = append(securityHandlers, stageMark(stageAccessList))
				if isCountryList(host.AccessList) {
					// The geoip2 handler sits directly before the country subroute and reads the database the app opens.
					config.Apps.GeoIP2 = geoIP2AppFor(resolvedOpts.geoIPPath, storageDir)
					securityHandlers = append(securityHandlers, geoIP2Handlers()...)
				}
				aclHandler, err := buildACLHandler(host.AccessList, adminWhitelist)
				if err != nil && errors.Is(err, errAllowListFailClosed) {
					failClosedACLHosts++
					if failClosedACLErr == nil {
						failClosedACLErr = err
					}
				} else if err != nil {
					logger.Log().WithField("host", host.UUID).WithError(err).Warn("Failed to build ACL handler for host")
				}
				if aclHandler != nil {
					securityHandlers = append(securityHandlers, aclHandler)
				}
			}
		}

		// The request filter follows the access list and precedes the password prompt, so a refused request gets 403 without
		// a 401 challenge. Block answers matching requests. Monitor only records them: it has no stage mark, so the stage of
		// the handler that answers the request stays authoritative.
		switch requestFilterMode(&host) {
		case filterModeBlock:
			securityHandlers = appendStaged(securityHandlers, stageRequestFilter, requestFilterHandler(filterModeBlock))
		case filterModeMonitor:
			securityHandlers = append(securityHandlers, requestFilterHandler(filterModeMonitor))
		}

		// Add the password prompt after the access list, so a refused client never reaches the password check. It is the last
		// security pre-handler, so rate limiting still throttles guessing and the security headers still reach a 401. A host
		// with unusable stored credentials is answered 503 here instead (R9).
		if baHandlers, built := basicAuthHandlers(&host); baHandlers != nil {
			if !built {
				logger.Log().WithField("host", host.UUID).Warn("Password protection is enabled but its stored credentials are unusable; the host answers 503")
			}
			securityHandlers = append(securityHandlers, baHandlers...)
		}

		// Add Security Headers handler
		secHeaderHandlers := buildSecurityHeaderHandlers(&host)
		headerHandlers = append(headerHandlers, secHeaderHandlers...)

		// Add HSTS header if enabled (legacy - deprecated in favor of SecurityHeaderProfile).
		// A profile that already sets HSTS wins outright: the non-deferred and
		// deferred passes apply handlers in opposite orders, so emitting both
		// would make the winner depend on the response path.
		if host.HSTSEnabled && !setsResponseHeader(secHeaderHandlers, hstsHeader) {
			headerHandlers = append(headerHandlers, HeaderHandlers(map[string][]string{
				hstsHeader: {legacyHSTSValue(host.HSTSSubdomains)},
			})...)
		}

		// The sign-in gateway check follows every security pre-handler, the request filter included, so refused requests
		// never reach Charon. It precedes the advanced handlers and the upstream. A host that enabled the gateway but cannot
		// get the check fails closed instead.
		gatewayCheckBuilt := false
		if host.ForwardAuthEnabled {
			faHandlers, reason := resolvedOpts.forwardAuthHandlers()
			if reason == "" {
				handlers = append(handlers, faHandlers...)
				gatewayCheckBuilt = true
			} else {
				handlers = appendStaged(handlers, stageForwardAuth, forwardAuthUnavailableHandler())
			}
		}
		// A host under the gateway cookie domain strips the cookie even without the check, so a sibling app never receives
		// it. A gateway host with its check built already strips it there.
		if !gatewayCheckBuilt && resolvedOpts.cookieScopedHost(uniqueDomains) {
			handlers = append(handlers, cookieRemoval()...)
		}

		// Pipeline order for every route of this host: stage log field, header pair, then security
		// pre-handlers, then the remaining host handlers and the upstream mark and reverse proxy.
		prefixHandlers := append(append([]Handler{stageLogHandler()}, headerHandlers...), securityHandlers...)

		// Custom locations are path routes. Only a database edit can store one on a path-prefixed host, so those are skipped.
		// An empty-path Location matches every path of the host and is terminal, so a Location stored after it can never
		// answer. Such Locations are dropped, which keeps the catch-all's position identical to the stored order.
		catchAllSeen := false
		for _, loc := range host.Locations {
			if host.HasPathPrefix() {
				logger.Log().WithField("host", host.UUID).WithField("path", loc.Path).Warn("Skipping a custom location on a path-prefixed host; the host serves only its path prefix")
				continue
			}
			if catchAllSeen {
				continue
			}
			catchAllSeen = loc.Path == ""
			// A location claims its route key on the domains its host claimed; the newest claim wins.
			locDomains, _ := claimRoutes(strings.Join(uniqueDomains, ","), locationClaimKey(loc.Path), processedDomains, "location", host.UUID)
			if len(locDomains) == 0 {
				continue
			}
			target := resolvedOpts.selfHop.resolve(forwardDial(loc.ForwardHost, loc.ForwardPort))
			// For each location, we want the same security pre-handlers before proxy
			locHandlers := append(append([]Handler{}, prefixHandlers...), handlers...)
			// Determine if standard headers should be enabled (default true if nil)
			enableStdHeaders := host.EnableStandardHeaders == nil || *host.EnableStandardHeaders
			resolvedOpts.warnIfSelfUpstreamHTTPS(host.UUID, target, loc.ForwardScheme)
			locHandlers = append(locHandlers, stageMark(stageUpstream), resolvedOpts.proxyHandler(target, loc.ForwardScheme, host.Application, enableStdHeaders))
			locRoute := &Route{
				Match: []Match{
					{
						Host: proxyLiterals(locDomains),
						Path: pathPrefixMatch(proxyLiteral(loc.Path)),
					},
				},
				Handle:   locHandlers,
				Terminal: true,
			}
			pathRoutes = append(pathRoutes, keyedRoute{route: locRoute, key: domainname.PathPrefixKey(loc.Path), wildcard: isWildcardMatcher(locDomains), seq: len(pathRoutes)})
		}

		// Main proxy handler
		target := resolvedOpts.selfHop.resolve(forwardDial(host.ForwardHost, host.ForwardPort))
		// Insert user advanced config (if present) as headers or handlers before the reverse proxy
		// so user-specified headers/handlers are applied prior to proxying.
		if host.AdvancedConfig != "" {
			var parsed any
			if err := json.Unmarshal([]byte(host.AdvancedConfig), &parsed); err != nil {
				logger.Log().WithField("host", host.UUID).WithError(err).Warn("Failed to parse advanced_config for host")
			} else {
				switch v := parsed.(type) {
				case map[string]any:
					// Append as a handler
					// Ensure it has a "handler" key
					if _, ok := v["handler"]; ok {
						// Capture ruleset_name if present, remove it from advanced_config,
						// and set up 'directives' with Include statement for coraza-caddy plugin.
						if inc := rulesetIncludeDirective(v, rulesetPaths); inc != "" {
							v["directives"] = inc
						}
						delete(v, "ruleset_name")
						normalizeHandlerHeaders(v)
						handlers = appendAdvancedHandler(handlers, Handler(v))
					} else {
						logger.Log().WithField("host", host.UUID).Warn("advanced_config for host is not a handler object")
					}
				case []any:
					for _, it := range v {
						if m, ok := it.(map[string]any); ok {
							if inc := rulesetIncludeDirective(m, rulesetPaths); inc != "" {
								m["directives"] = inc
							}
							delete(m, "ruleset_name")
							normalizeHandlerHeaders(m)
							if _, ok2 := m["handler"]; ok2 {
								handlers = appendAdvancedHandler(handlers, Handler(m))
							}
						}
					}
				default:
					logger.Log().WithField("host", host.UUID).Warn("advanced_config for host has unexpected JSON structure")
				}
			}
		}
		// Build main handlers: header pair, security pre-handlers, other host-level handlers, then reverse proxy
		// Determine if standard headers should be enabled (default true if nil)
		enableStdHeaders := host.EnableStandardHeaders == nil || *host.EnableStandardHeaders
		// Recovery route for the reset endpoint. It skips the security pre-handlers,
		// so it is emitted only for a host whose upstream is Charon itself, and it
		// matches the exact reset paths only. The reset endpoint performs its own
		// token and management-network checks. A path-prefixed host gets none: its route is limited to its prefix.
		if !host.HasPathPrefix() && target.Proof {
			// The recovery route skips the security pre-handlers (request filter, rate limit, access list, password prompt),
			// so no request filter applies to it in any mode. It carries the log field, the header pair, every other host
			// handler (sign-in gateway, cookie removal, advanced configuration) and the upstream mark.
			recoveryHandlers := append(append(append([]Handler{stageLogHandler()}, headerHandlers...), handlers...), stageMark(stageUpstream), resolvedOpts.proxyHandler(target, host.ForwardScheme, host.Application, enableStdHeaders))
			recoveryRoute := &Route{
				Match: []Match{
					{
						Host: matchHosts,
						Path: slices.Clone(resetRecoveryPaths),
					},
				},
				Handle:   recoveryHandlers,
				Terminal: true,
			}
			logger.Log().WithFields(map[string]any{
				"host_id":        host.ID,
				"host_uuid":      host.UUID,
				"unique_domains": uniqueDomains,
				"has_paths":      true,
				"path_count":     len(resetRecoveryPaths),
			}).Debug("[CONFIG DEBUG] Creating recovery route for the reset endpoint")
			// Recovery routes sort ahead of every other path route and carry no key, so among themselves they keep emission order.
			pathRoutes = append(pathRoutes, keyedRoute{route: recoveryRoute, recovery: true, wildcard: isWildcardMatcher(uniqueDomains), seq: len(pathRoutes)})
		}

		resolvedOpts.warnIfSelfUpstreamHTTPS(host.UUID, target, host.ForwardScheme)
		mainHandlers := append(append([]Handler{}, prefixHandlers...), handlers...)
		mainHandlers = append(mainHandlers, stageMark(stageUpstream), resolvedOpts.proxyHandler(target, host.ForwardScheme, host.Application, enableStdHeaders))

		route := &Route{
			Match: []Match{
				{Host: matchHosts},
			},
			Handle:   mainHandlers,
			Terminal: true,
		}

		if host.HasPathPrefix() {
			// A prefixed host's main route matches its prefix and the paths under it, so it is a path route.
			route.Match[0].Path = pathPrefixMatch(proxyLiteral(host.PathPrefix))
			pathRoutes = append(pathRoutes, keyedRoute{route: route, key: domainname.PathPrefixKey(host.PathPrefix), wildcard: isWildcardMatcher(uniqueDomains), seq: len(pathRoutes)})
		} else {
			hostRoutes = append(hostRoutes, keyedRoute{route: route, wildcard: isWildcardMatcher(uniqueDomains), seq: len(hostRoutes)})
		}

		logger.Log().WithFields(map[string]any{
			"host_id":        host.ID,
			"host_uuid":      host.UUID,
			"unique_domains": uniqueDomains,
			"has_paths":      host.HasPathPrefix(),
			"route_type":     "main",
		}).Debug("[CONFIG DEBUG] Creating MAIN route")
	}

	// Path routes sort ahead of host routes. Each bucket is ordered by compareKeyedRoutes: recovery first, then the longest
	// key, then exact hosts before wildcards, then the newest host. Host-only routes have no key, so the same comparator
	// orders them by exact-before-wildcard and then newest first.
	slices.SortFunc(pathRoutes, compareKeyedRoutes)
	for _, r := range pathRoutes {
		routes = append(routes, r.route)
	}
	slices.SortFunc(hostRoutes, compareKeyedRoutes)
	for _, r := range hostRoutes {
		routes = append(routes, r.route)
	}

	// WAF is enabled but some hosts got no handler: no ruleset could be resolved (or its
	// file could not be written). Say so, otherwise the UI toggle looks active while
	// nothing is protected.
	if wafUnprotectedHosts > 0 {
		logger.Log().WithField("hosts", wafUnprotectedHosts).WithField("reason", report.WAF.Reason).Warn(
			"WAF is enabled but some hosts have no WAF handler; the security status shows the reason")
	}

	// An enabled allow-list has no usable rules, so its hosts refuse every request except admin whitelist addresses.
	if failClosedACLHosts > 0 {
		logger.Log().WithError(failClosedACLErr).WithField("hosts", failClosedACLHosts).Warn(
			"Access list is enabled but has no usable IP rules; requests to those hosts are refused")
	}

	// A country list is enabled but no GeoIP database is usable, so the list is not enforced and its hosts are reachable.
	// One line per apply names the lists.
	if len(report.CountryListsWithoutDatabase) > 0 {
		logger.Log().WithField("lists", report.CountryListsWithoutDatabase).Warn(
			"Country access list is not enforced because the GeoIP database is unavailable; see the notification in the app")
	}

	// The rate limit is enabled but its request count or window is not set, so the hosts get no rate limit handler.
	// One line per apply carries the count; the stored values stay as they are.
	if rateLimitUnsetHosts := report.RateLimit.Eligible - report.RateLimit.Protected; rateLimitUnsetHosts > 0 {
		logger.Log().WithField("hosts", rateLimitUnsetHosts).WithField("reason", ReasonThresholdsUnset).Warn(
			"Rate limit is enabled but its request count or window is not set; the security status shows the reason")
	}

	// Add catch-all 404 handler
	// This matches any request that wasn't handled by previous routes
	if frontendDir != "" {
		catchAllRoute := &Route{
			Handle: []Handler{
				RewriteHandler("/unknown.html"),
				FileServerHandler(frontendDir),
			},
			Terminal: true,
		}
		routes = append(routes, catchAllRoute)
	}

	// An IP literal can be claimed by a host-only host and by a path-prefixed host; it is one subject.
	ipSubjects = dedupeDomains(ipSubjects)
	autoHTTPS := &AutoHTTPSConfig{Disable: false, DisableRedir: false}
	if len(ipSubjects) > 0 {
		// Skip AutoHTTPS/ACME for IP literals to avoid ERR_SSL_PROTOCOL_ERROR
		autoHTTPS.Skip = append(autoHTTPS.Skip, ipSubjects...)
	}

	trustedProxies := trustedProxiesFor(resolvedOpts.trustedProxies)

	config.Apps.HTTP.Servers["charon_server"] = &Server{
		Listen:               []string{":80", ":443"},
		Routes:               routes,
		AutoHTTPS:            autoHTTPS,
		TrustedProxies:       trustedProxies,
		TrustedProxiesStrict: 1,
		ClientIPHeaders:      []string{"X-Forwarded-For"},
		Logs: &ServerLogs{
			DefaultLoggerName: "access_log",
		},
	}

	// Provide internal certificates for IP subjects when present so optional TLS can succeed without ACME
	if len(ipSubjects) > 0 {
		if config.Apps.TLS == nil {
			config.Apps.TLS = &TLSApp{}
		}
		policy := &AutomationPolicy{
			Subjects:   ipSubjects,
			IssuersRaw: []any{map[string]any{"module": "internal"}},
		}
		if config.Apps.TLS.Automation == nil {
			config.Apps.TLS.Automation = &AutomationConfig{}
		}
		config.Apps.TLS.Automation.Policies = append(config.Apps.TLS.Automation.Policies, policy)
	}

	return config, nil
}

// normalizeHandlerHeaders ensures header values in handlers are arrays of strings
// Caddy's JSON schema expects header values to be an array of strings (e.g. ["websocket"]) rather than a single string.
func normalizeHandlerHeaders(h map[string]any) {
	// normalize top-level headers key
	if headersRaw, ok := h["headers"].(map[string]any); ok {
		normalizeHeaderOps(headersRaw)
	}
	// also normalize in nested request/response if present explicitly
	for _, side := range []string{"request", "response"} {
		if sideRaw, ok := h[side].(map[string]any); ok {
			normalizeHeaderOps(sideRaw)
		}
	}
}

func normalizeHeaderOps(headerOps map[string]any) {
	if setRaw, ok := headerOps["set"].(map[string]any); ok {
		for k, v := range setRaw {
			switch vv := v.(type) {
			case string:
				setRaw[k] = []string{vv}
			case []any:
				// convert to []string
				arr := make([]string, 0, len(vv))
				for _, it := range vv {
					arr = append(arr, fmt.Sprintf("%v", it))
				}
				setRaw[k] = arr
			case []string:
				// nothing to do
			default:
				// coerce anything else to string slice
				setRaw[k] = []string{fmt.Sprintf("%v", vv)}
			}
		}
		headerOps["set"] = setRaw
	}
}

func applyOptionalServerKeepalive(conf *Config, keepaliveIdle string, keepaliveCount int) {
	if conf == nil || conf.Apps.HTTP == nil || conf.Apps.HTTP.Servers == nil {
		return
	}

	server, ok := conf.Apps.HTTP.Servers["charon_server"]
	if !ok || server == nil {
		return
	}

	idle := strings.TrimSpace(keepaliveIdle)
	if idle != "" {
		server.KeepaliveIdle = &idle
	}

	if keepaliveCount > 0 {
		count := keepaliveCount
		server.KeepaliveCount = &count
	}
}

// NormalizeAdvancedConfig traverses a parsed JSON advanced config (map or array)
// and normalizes any headers blocks so that header values are arrays of strings.
// It returns the modified config object which can be JSON marshaled again.
func NormalizeAdvancedConfig(parsed any) any {
	switch v := parsed.(type) {
	case map[string]any:
		// This might be a handler object
		normalizeHandlerHeaders(v)
		// Also inspect nested 'handle' or 'routes' arrays for nested handlers
		if handles, ok := v["handle"].([]any); ok {
			for _, it := range handles {
				if m, ok := it.(map[string]any); ok {
					NormalizeAdvancedConfig(m)
				}
			}
		}
		if routes, ok := v["routes"].([]any); ok {
			for _, rit := range routes {
				if rm, ok := rit.(map[string]any); ok {
					if handles, ok := rm["handle"].([]any); ok {
						for _, it := range handles {
							if m, ok := it.(map[string]any); ok {
								NormalizeAdvancedConfig(m)
							}
						}
					}
				}
			}
		}
		return v
	case []any:
		for _, it := range v {
			if m, ok := it.(map[string]any); ok {
				NormalizeAdvancedConfig(m)
			}
		}
		return v
	default:
		return parsed
	}
}

// geoAccessDeniedBody is the response body for a request refused by a country list.
const geoAccessDeniedBody = "Access denied: Geographic restriction"

// clientIPPlaceholder expands to the visitor address Caddy decided on (the client_ip request variable). Every proxy check
// and forwarded client-address header uses it, so one address decides everywhere. The selfhop package carries the same
// placeholder for the self-proxy hop.
const clientIPPlaceholder = "{http.vars.client_ip}"

// geoIP2LockFileName is the lock file the caddy-geoip2 module uses, kept in Charon's Caddy data directory.
const geoIP2LockFileName = "geoip2.lock"

// isCountryList reports whether the access list matches on the visitor's country, which needs the GeoIP database.
func isCountryList(acl *models.AccessList) bool {
	return strings.HasPrefix(acl.Type, "geo_")
}

// geoIP2AppFor returns the caddy-geoip2 app settings for the database at path. The module opens
// <databaseDirectory>/<editionID>.mmdb, so only a path whose file name ends in .mmdb can be expressed.
func geoIP2AppFor(path, storageDir string) *GeoIP2App {
	return &GeoIP2App{
		DatabaseDirectory: filepath.Dir(path),
		EditionIDs:        []string{strings.TrimSuffix(filepath.Base(path), ".mmdb")},
		LockFile:          filepath.Join(storageDir, geoIP2LockFileName),
	}
}

// geoIP2Handlers returns the country-lookup handlers for the visitor address. The request's X-Forwarded-For is first set
// to the client address, so the caddy-geoip2 module (trusted_proxies mode) reads the visitor either from the connection
// (untrusted peer) or as the first entry (trusted peer), and both equal client_ip. Its own handling of forwarded
// headers is therefore never used on a raw header.
func geoIP2Handlers() []Handler {
	return []Handler{
		{
			"handler": "headers",
			"request": map[string]any{
				"set": map[string][]string{"X-Forwarded-For": {clientIPPlaceholder}},
			},
		},
		{"handler": "geoip2", "enable": "trusted_proxies"},
	}
}

// denyRoute returns a subroute with one terminal route that answers 403 with body when the matcher set matches.
// A nil set matches every request.
func denyRoute(set map[string]any, body string) Handler {
	route := map[string]any{
		"handle": []map[string]any{
			{
				"handler":     "static_response",
				"status_code": 403,
				"body":        body,
			},
		},
		"terminal": true,
	}
	if set != nil {
		route["match"] = []map[string]any{set}
	}
	return Handler{"handler": "subroute", "routes": []map[string]any{route}}
}

// buildACLHandler creates access control handlers based on the AccessList configuration
func buildACLHandler(acl *models.AccessList, adminWhitelist string) (Handler, error) {
	// For geo-blocking, we use CEL (Common Expression Language) matcher with caddy-geoip2 placeholders
	// For IP-based ACLs, we use Caddy's native client_ip matcher, which judges the visitor address
	// Admin whitelist addresses are excluded from every deny route through denyMatcherSet.
	adminRanges := network.SplitAddressList(adminWhitelist)

	if isCountryList(acl) {
		// Geo-blocking using caddy-geoip2
		// Legacy rows may hold codes in any case; the matcher compares against upper-case ISO codes.
		var trimmedCodes []string
		for _, code := range strings.Split(models.NormalizeCountryCodes(acl.CountryCodes), ",") {
			if code == "" {
				continue
			}
			trimmedCodes = append(trimmedCodes, `"`+code+`"`)
		}

		expression := fmt.Sprintf("{geoip2.country_code} in [%s]", strings.Join(trimmedCodes, ", "))
		if acl.Type == "geo_whitelist" {
			// Allow only these countries. Local network addresses have no country; they are admitted unless the list
			// excludes them. Admin addresses are always admitted.
			negated := []map[string]any{{"expression": expression}}
			if !acl.ExcludeLocalNetwork {
				negated = append(negated, map[string]any{"client_ip": map[string]any{"ranges": network.LocalNetworkCIDRs()}})
			}
			return denyRoute(denyMatcherSet(nil, negated, adminRanges), geoAccessDeniedBody), nil
		}
		// geo_blacklist: refuse these countries, except admin addresses.
		return denyRoute(denyMatcherSet(map[string]any{"expression": expression}, nil, adminRanges), geoAccessDeniedBody), nil
	}

	// IP/CIDR-based ACLs using Caddy's native client_ip matcher
	if acl.LocalNetworkOnly {
		// Allow only RFC1918 private networks, and admin whitelist addresses
		localSet := denyMatcherSet(nil, []map[string]any{
			{"client_ip": map[string]any{"ranges": network.LocalNetworkCIDRs()}},
		}, adminRanges)
		return denyRoute(localSet, "Access denied: Not a local network IP"), nil
	}

	// Parse IP rules. A block-list with nothing to block adds no handler. An allow-list with no usable rules
	// is never left out: it gets a deny handler, and the error tells the caller to log it.
	var rules []models.AccessListRule
	if acl.IPRules != "" {
		if err := json.Unmarshal([]byte(acl.IPRules), &rules); err != nil {
			parseErr := fmt.Errorf("invalid IP rules JSON: %w", err)
			if acl.Type == "whitelist" {
				return allowListFailClosed(adminWhitelist, parseErr)
			}
			return nil, parseErr
		}
	}

	if len(rules) == 0 {
		if acl.Type == "whitelist" {
			return allowListFailClosed(adminWhitelist, errors.New("no IP rules"))
		}
		return nil, nil
	}

	// Extract CIDR ranges
	var cidrs []string
	for _, rule := range rules {
		cidrs = append(cidrs, rule.CIDR)
	}

	if acl.Type == "whitelist" {
		// Allow only these IPs (block everything else). Admin whitelist addresses are always allowed.
		cidrs = append(cidrs, adminRanges...)
		return whitelistDenyHandler(cidrs), nil
	}

	if acl.Type == "blacklist" {
		// Block these IPs (allow everything else). Admin whitelist addresses are never refused.
		return denyRoute(denyMatcherSet(map[string]any{"client_ip": map[string]any{"ranges": cidrs}}, nil, adminRanges), "Access denied: IP blacklisted"), nil
	}

	return nil, nil
}

// errAllowListFailClosed marks an allow-list that was replaced by a deny handler because it has no usable rules.
var errAllowListFailClosed = errors.New("allow-list has no usable IP rules; requests are refused")

// allowListFailClosed returns the deny handler for an allow-list without usable rules, with the reason as an error.
func allowListFailClosed(adminWhitelist string, cause error) (Handler, error) {
	return whitelistDenyHandler(network.SplitAddressList(adminWhitelist)), fmt.Errorf("%w: %w", errAllowListFailClosed, cause)
}

// whitelistDenyHandler refuses every request whose address is not in allowed. With no allowed address it refuses all.
func whitelistDenyHandler(allowed []string) Handler {
	deny := map[string]any{
		"handler":     "static_response",
		"status_code": 403,
		"body":        "Access denied: IP not in whitelist",
	}
	route := map[string]any{
		"handle":   []map[string]any{deny},
		"terminal": true,
	}
	if len(allowed) > 0 {
		route["match"] = []map[string]any{
			{"not": []map[string]any{{"client_ip": map[string]any{"ranges": allowed}}}},
		}
	}
	return Handler{"handler": "subroute", "routes": []map[string]any{route}}
}

// denyMatcherSet returns the single matcher set of a deny route, or nil when the set would be empty (the route then
// matches every request). Caddy ORs the sets in a route's "match" list and ANDs the matchers inside one set, and "not"
// is true when none of its sets matches. The admin ranges become the first negated set, so the route refuses a request
// only when its own condition holds and the connection address is not an admin address. Callers must emit the result
// as the only element of "match"; never append a second set, because two sets are OR'd and refuse every other visitor.
func denyMatcherSet(positive map[string]any, negated []map[string]any, adminRanges []string) map[string]any {
	set := make(map[string]any, len(positive)+1)
	var not []map[string]any
	if len(adminRanges) > 0 {
		not = append(not, map[string]any{"client_ip": map[string]any{"ranges": adminRanges}})
	}
	for key, value := range positive {
		if key == "not" {
			if existing, ok := value.([]map[string]any); ok {
				not = append(not, existing...)
			}
			continue
		}
		set[key] = value
	}
	not = append(not, negated...)
	if len(not) > 0 {
		set["not"] = not
	}
	if len(set) == 0 {
		return nil
	}
	return set
}

// buildCrowdSecHandler returns a minimal CrowdSec handler for the caddy-crowdsec-bouncer plugin.
// The app-level configuration (apps.crowdsec) is populated in GenerateConfig(),
// so the handler only needs to reference the module name.
// Reference: https://github.com/hslatman/caddy-crowdsec-bouncer
func buildCrowdSecHandler(_ *models.ProxyHost, _ *models.SecurityConfig, crowdsecEnabled bool) Handler {
	// Only add a handler when the computed runtime flag indicates CrowdSec is enabled.
	if !crowdsecEnabled {
		return nil
	}

	// Return minimal handler - all config is at app-level
	return Handler{"handler": "crowdsec"}
}

// getCrowdSecAPIKey retrieves the CrowdSec bouncer API key the proxy uses.
// The saved key file wins over the environment variables (see bouncerkey.Resolve),
// so a key that Charon validated or registered is used even if an invalid
// variable is still set in docker-compose.yml. keyPath is the saved key file (see WithBouncerKeyPath).
func getCrowdSecAPIKey(keyPath string) string {
	key, src := bouncerkey.Resolve(keyPath)
	switch src {
	case bouncerkey.SourceFile:
		logger.Log().WithField("source", "file").WithField("file", keyPath).Debug("CrowdSec API key loaded from file")
	case bouncerkey.SourceEnv:
		logger.Log().WithField("source", "env_var").Debug("CrowdSec API key loaded from environment variable")
	case bouncerkey.SourceMemory:
		logger.Log().WithField("source", "memory").Debug("CrowdSec API key held in memory after a failed save")
	default:
		logger.Log().Debug("No CrowdSec API key found in file or environment variables")
	}
	return key
}

// getAccessLogPath determines the appropriate path for Caddy access logs.
// When CrowdSec is enabled or running in Docker (detected via /.dockerenv),
// we use /var/log/caddy/access.log which is the standard location that
// CrowdSec's acquis.yaml is configured to monitor.
// Otherwise, we fall back to the storageDir-relative path for development use.
//
// The access logs written to this path include:
//   - Standard HTTP fields (method, uri, status, duration, size)
//   - Client IP for CrowdSec and security analysis
//   - User-Agent for attack detection
//   - The charon_stage field: which part of a proxy host route answered the request
func getAccessLogPath(storageDir string, crowdsecEnabled bool) string {
	// Standard CrowdSec-compatible path used in production Docker containers
	const crowdsecLogPath = "/var/log/caddy/access.log"

	// Use standard path when CrowdSec is enabled (explicit request)
	if crowdsecEnabled {
		return crowdsecLogPath
	}

	// Detect Docker environment via /.dockerenv file
	if _, err := os.Stat("/.dockerenv"); err == nil {
		return crowdsecLogPath
	}

	// Check for CHARON_ENV=production or container-like environment
	if env := os.Getenv("CHARON_ENV"); env == "production" {
		return crowdsecLogPath
	}

	// Development fallback: use storageDir-relative path
	// storageDir is .../data/caddy/data
	// Dir -> .../data/caddy
	// Dir -> .../data
	logDir := filepath.Join(filepath.Dir(filepath.Dir(storageDir)), "logs")
	return filepath.Join(logDir, "access.log")
}

// buildWAFHandler returns a WAF handler (Coraza) configuration, or nil when the WAF is off or no handler applies.
// The coraza-caddy plugin registers as http.handlers.waf and expects:
// - handler: "waf"
// - directives: ModSecurity directive string including Include statements
//
// This function builds a complete Coraza configuration with:
// - SecRuleEngine (On/DetectionOnly based on mode)
// - Paranoia level via SecAction
// - Rule exclusions via SecRuleRemoveById
// - Include statements for ruleset files
func buildWAFHandler(host *models.ProxyHost, rulesets []models.SecurityRuleSet, rulesetPaths map[string]string, secCfg *models.SecurityConfig, wafEnabled bool) Handler {
	// Early exit if WAF is disabled globally
	if !wafEnabled {
		return nil
	}
	h, _ := buildWAFHandlerWithReason(host, rulesets, rulesetPaths, secCfg)
	return h
}

// buildWAFHandlerWithReason is buildWAFHandler for a host the WAF applies to. When no handler is returned, the reason
// says why (one of the Reason constants). A host with the WAF switched off for itself returns no handler and no reason.
func buildWAFHandlerWithReason(host *models.ProxyHost, rulesets []models.SecurityRuleSet, rulesetPaths map[string]string, secCfg *models.SecurityConfig) (handler Handler, reason string) {
	// Check per-host WAF toggle - if host has WAF disabled, skip
	if host != nil && host.WAFDisabled {
		return nil, ""
	}

	// If the host provided an advanced_config containing a 'ruleset_name', prefer that value
	var hostRulesetName string
	if host != nil && host.AdvancedConfig != "" {
		var ac map[string]any
		if err := json.Unmarshal([]byte(host.AdvancedConfig), &ac); err == nil {
			if rn, ok := ac["ruleset_name"]; ok {
				if rnStr, ok2 := rn.(string); ok2 && rnStr != "" {
					hostRulesetName = rnStr
				}
			}
		}
	}

	// Find a ruleset to associate with WAF
	// Priority order:
	// 1. Exact match to secCfg.WAFRulesSource (user's global choice)
	// 2. Exact match to hostRulesetName (per-host advanced_config)
	// 3. Match to host.Application (app-specific defaults)
	// 4. Fallback to the OWASP CRS ruleset (name matched loosely, see isOWASPCRSName)
	// 5. Fallback to the only ruleset, if exactly one exists
	var selected *models.SecurityRuleSet
	var hostRulesetMatch, appMatch, owaspFallback, lone *models.SecurityRuleSet
	usableCount := 0

	// First pass: find all potential matches
	for i, r := range rulesets {
		// Priority 1: Global WAF rules source - highest priority, select immediately. Stays strict: an empty
		// set chosen here is not replaced by another set.
		if secCfg != nil && secCfg.WAFRulesSource != "" && r.Name == secCfg.WAFRulesSource {
			selected = &rulesets[i]
			break
		}
		// Priorities 2 to 5 only consider sets that have rules, so a legacy empty row never hides a valid set.
		if !models.HasRuleLines(r.Content) {
			continue
		}
		usableCount++
		lone = &rulesets[i]
		// Priority 2: Per-host ruleset name from advanced_config
		if hostRulesetName != "" && r.Name == hostRulesetName && hostRulesetMatch == nil {
			hostRulesetMatch = &rulesets[i]
		}
		// Priority 3: Match by host application
		if host != nil && r.Name == host.Application && appMatch == nil {
			appMatch = &rulesets[i]
		}
		// Priority 4: Track the OWASP CRS ruleset as fallback. Matched on a normalized
		// name so the UI-created "OWASP Core Rule Set" resolves, not just "owasp-crs".
		if isOWASPCRSName(r.Name) && owaspFallback == nil {
			owaspFallback = &rulesets[i]
		}
	}

	// Second pass: select by priority if not already selected
	if selected == nil {
		switch {
		case hostRulesetMatch != nil:
			selected = hostRulesetMatch
		case appMatch != nil:
			selected = appMatch
		case owaspFallback != nil:
			selected = owaspFallback
		case usableCount == 1:
			// Priority 5: a lone usable ruleset is unambiguous. Without this a WAF that the UI
			// shows as enabled silently protects nothing.
			selected = lone
		}
	}

	// Build the directives string for Coraza
	directives := buildWAFDirectives(secCfg, selected, rulesetPaths)

	// Bug fix: Don't return a WAF handler without directives - it creates a no-op WAF
	if directives == "" {
		return nil, unresolvedRulesetReason(rulesets, selected)
	}

	h := Handler{
		"handler":    "waf",
		"directives": directives,
	}

	return h, ""
}

// rulesetIncludeDirective returns the Include directive for the ruleset_name of an advanced_config handler, or "" when
// the name is missing or has no file on disk. It is the single place that turns a per-host ruleset name into a file.
func rulesetIncludeDirective(handler map[string]any, rulesetPaths map[string]string) string {
	name, _ := handler["ruleset_name"].(string)
	if name == "" {
		return ""
	}
	p := rulesetPaths[name]
	if p == "" {
		return ""
	}
	return fmt.Sprintf("Include %s", p)
}

// hostHasOwnWAFHandler reports whether the host's advanced_config carries a WAF handler with directives: an explicit
// non-blank directives string, or a ruleset_name that resolves in rulesetPaths. It only reads the host. The handler
// itself is built by the advanced_config processing in GenerateConfig.
func hostHasOwnWAFHandler(host *models.ProxyHost, rulesetPaths map[string]string) bool {
	if host == nil || host.AdvancedConfig == "" {
		return false
	}
	var parsed any
	if err := json.Unmarshal([]byte(host.AdvancedConfig), &parsed); err != nil {
		return false
	}
	switch v := parsed.(type) {
	case map[string]any:
		return isWAFHandlerWithDirectives(v, rulesetPaths)
	case []any:
		for _, it := range v {
			if m, ok := it.(map[string]any); ok && isWAFHandlerWithDirectives(m, rulesetPaths) {
				return true
			}
		}
	}
	return false
}

// isWAFHandlerWithDirectives reports whether one advanced_config handler is a WAF handler that has directives.
func isWAFHandlerWithDirectives(handler map[string]any, rulesetPaths map[string]string) bool {
	if handler["handler"] != "waf" {
		return false
	}
	if d, ok := handler["directives"].(string); ok && strings.TrimSpace(d) != "" {
		return true
	}
	return rulesetIncludeDirective(handler, rulesetPaths) != ""
}

// unresolvedRulesetReason names why no WAF directives were built: there is no ruleset at all, none is chosen for the
// host, every ruleset is empty, the chosen ruleset has no rules, or the chosen ruleset has rules but no file on disk.
// The rules are read from the content, not the file, because an empty set is never written to disk.
func unresolvedRulesetReason(rulesets []models.SecurityRuleSet, selected *models.SecurityRuleSet) string {
	switch {
	case selected != nil && !models.HasRuleLines(selected.Content):
		return ReasonRulesetEmpty
	case selected != nil:
		return ReasonRulesetUnavailable
	case len(rulesets) == 0:
		return ReasonNoRuleset
	case allRulesetsEmpty(rulesets):
		return ReasonRulesetEmpty
	default:
		return ReasonRulesetNotSelected
	}
}

// allRulesetsEmpty reports whether no ruleset has a rule line.
func allRulesetsEmpty(rulesets []models.SecurityRuleSet) bool {
	for _, r := range rulesets {
		if models.HasRuleLines(r.Content) {
			return false
		}
	}
	return true
}

// isOWASPCRSName reports whether a ruleset name refers to the OWASP Core Rule Set,
// ignoring case and separators ("owasp-crs", "OWASP CRS", "OWASP Core Rule Set").
func isOWASPCRSName(name string) bool {
	var b strings.Builder
	for _, r := range strings.ToLower(name) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
		}
	}
	n := b.String()
	return n == "owaspcrs" || n == "owaspcoreruleset"
}

// buildWAFDirectives constructs the ModSecurity directive string for Coraza.
// It includes:
// - SecRuleEngine directive (On or DetectionOnly)
// - SecRequestBodyAccess and SecResponseBodyAccess
// - Paranoia level via SecAction
// - Rule exclusions via SecRuleRemoveById
// - Include statements for ruleset files
//
// Returns empty string if no ruleset Include can be generated, since a WAF
// without loaded rules is essentially a no-op.
func buildWAFDirectives(secCfg *models.SecurityConfig, ruleset *models.SecurityRuleSet, rulesetPaths map[string]string) string {
	var directives strings.Builder

	// Track if we found a ruleset to include
	hasRuleset := false
	var rulesetPath string

	// Include ruleset file if available
	if ruleset != nil && rulesetPaths != nil {
		if p, ok := rulesetPaths[ruleset.Name]; ok && p != "" {
			hasRuleset = true
			rulesetPath = p
		}
	} else if secCfg != nil && secCfg.WAFRulesSource != "" && rulesetPaths != nil {
		// Fallback: include path if known from WAFRulesSource
		if p, ok := rulesetPaths[secCfg.WAFRulesSource]; ok && p != "" {
			hasRuleset = true
			rulesetPath = p
		}
	}

	// If no ruleset to include, return empty - WAF without rules is a no-op
	if !hasRuleset {
		return ""
	}

	// Determine SecRuleEngine mode
	engine := "On"
	if secCfg != nil && secCfg.WAFMode == "monitor" {
		engine = "DetectionOnly"
	}
	fmt.Fprintf(&directives, "SecRuleEngine %s\n", engine)

	// Enable request body inspection, disable response body for performance
	directives.WriteString("SecRequestBodyAccess On\n")
	directives.WriteString("SecResponseBodyAccess Off\n")

	// Set paranoia level (default to 1 if not configured)
	paranoiaLevel := 1
	if secCfg != nil && secCfg.WAFParanoiaLevel >= 1 && secCfg.WAFParanoiaLevel <= 4 {
		paranoiaLevel = secCfg.WAFParanoiaLevel
	}
	fmt.Fprintf(&directives, "SecAction \"id:900000,phase:1,nolog,pass,t:none,setvar:tx.paranoia_level=%d\"\n", paranoiaLevel)

	// Include the ruleset file
	fmt.Fprintf(&directives, "Include %s\n", rulesetPath)

	// Process exclusions from SecurityConfig
	if secCfg != nil && secCfg.WAFExclusions != "" {
		exclusions := parseWAFExclusions(secCfg.WAFExclusions)
		for _, excl := range exclusions {
			if excl.Target != "" {
				// Use SecRuleUpdateTargetById to exclude specific targets
				fmt.Fprintf(&directives, "SecRuleUpdateTargetById %d \"!%s\"\n", excl.RuleID, excl.Target)
			} else {
				// Remove the rule entirely
				fmt.Fprintf(&directives, "SecRuleRemoveById %d\n", excl.RuleID)
			}
		}
	}

	return directives.String()
}

// WAFExclusion represents a rule exclusion for false positive handling
type WAFExclusion struct {
	RuleID      int    `json:"rule_id"`
	Target      string `json:"target,omitempty"`      // e.g., "ARGS:password"
	Description string `json:"description,omitempty"` // Human-readable reason
}

// parseWAFExclusions parses the JSON array of WAF exclusions from SecurityConfig
func parseWAFExclusions(exclusionsJSON string) []WAFExclusion {
	if exclusionsJSON == "" {
		return nil
	}

	var exclusions []WAFExclusion
	if err := json.Unmarshal([]byte(exclusionsJSON), &exclusions); err != nil {
		logger.Log().WithError(err).Warn("Failed to parse WAF exclusions JSON")
		return nil
	}

	return exclusions
}

// buildRateLimitHandler returns a rate-limit handler using the caddy-ratelimit module.
// The module is registered as http.handlers.rate_limit and expects:
// - handler: "rate_limit"
// - rate_limits: map of named rate limit zones with key, window, and max_events
// See: https://github.com/mholt/caddy-ratelimit
//
// Note: The rateLimitEnabled flag is already checked by the caller (GenerateConfig).
// This function only validates that the config has positive request/window values.
//
// If RateLimitBypassList is configured, the rate limiter is wrapped in a subroute
// that skips rate limiting for IPs matching the bypass CIDRs.
func buildRateLimitHandler(_ *models.ProxyHost, secCfg *models.SecurityConfig) Handler {
	if secCfg == nil {
		return nil
	}
	if secCfg.RateLimitRequests <= 0 || secCfg.RateLimitWindowSec <= 0 {
		return nil
	}

	// Build the base rate_limit handler using caddy-ratelimit format
	// Note: The caddy-ratelimit module uses a sliding window algorithm
	// and does not have a separate burst parameter
	rateLimitHandler := Handler{"handler": "rate_limit"}
	rateLimitHandler["rate_limits"] = map[string]any{
		"static": map[string]any{
			"key":        "{http.vars.client_ip}",
			"window":     fmt.Sprintf("%ds", secCfg.RateLimitWindowSec),
			"max_events": secCfg.RateLimitRequests,
		},
	}

	// Parse bypass list CIDRs if configured
	bypassCIDRs := parseBypassCIDRs(secCfg.RateLimitBypassList)

	// If no bypass list, return the plain rate_limit handler
	if len(bypassCIDRs) == 0 {
		return rateLimitHandler
	}

	// Wrap in a subroute that skips rate limiting for bypass IPs
	// Structure:
	// 1. Match bypass IPs -> do nothing (skip rate limiting)
	// 2. Everything else -> apply rate limiting
	return Handler{
		"handler": "subroute",
		"routes": []map[string]any{
			{
				// Route 1: Match bypass IPs - terminal with no handlers (skip rate limiting)
				"match": []map[string]any{
					{
						"client_ip": map[string]any{
							"ranges": bypassCIDRs,
						},
					},
				},
				// No handlers - just pass through without rate limiting
				"handle": []map[string]any{},
			},
			{
				// Route 2: Default - apply rate limiting to everyone else
				"handle": []map[string]any{
					rateLimitHandler,
				},
			},
		},
	}
}

// parseBypassCIDRs parses a comma-separated list of CIDRs and returns valid ones.
// Invalid entries are silently ignored.
func parseBypassCIDRs(bypassList string) []string {
	if bypassList == "" {
		return nil
	}

	var validCIDRs []string
	parts := strings.Split(bypassList, ",")
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}

		// Validate CIDR format
		_, _, err := net.ParseCIDR(p)
		if err != nil {
			// Try as plain IP - convert to CIDR
			ip := net.ParseIP(p)
			if ip != nil {
				if ip.To4() != nil {
					p += "/32"
				} else {
					p += "/128"
				}
				validCIDRs = append(validCIDRs, p)
			}
			// Skip invalid entries
			continue
		}
		validCIDRs = append(validCIDRs, p)
	}
	return validCIDRs
}

// hstsHeader is the HSTS response header name.
const hstsHeader = "Strict-Transport-Security"

// legacyHSTSValue is the HSTS value for the legacy per-host/redirect toggles.
func legacyHSTSValue(includeSubdomains bool) string {
	if includeSubdomains {
		return "max-age=31536000; includeSubDomains"
	}
	return "max-age=31536000"
}

// setsResponseHeader reports whether any handler in hs sets the named response header.
func setsResponseHeader(hs []Handler, name string) bool {
	for _, h := range hs {
		response, ok := h["response"].(map[string]any)
		if !ok {
			continue
		}
		if set, ok := response["set"].(map[string][]string); ok {
			if _, found := set[name]; found {
				return true
			}
		}
	}
	return false
}

// buildSecurityHeaderHandlers creates the headers handlers for security headers
// based on the profile configuration or host-level settings. It returns nil
// when no headers apply, otherwise the pair produced by HeaderHandlers.
func buildSecurityHeaderHandlers(host *models.ProxyHost) []Handler {
	if host == nil {
		return nil
	}

	// Use profile if configured
	var cfg *models.SecurityHeaderProfile
	switch {
	case host.SecurityHeaderProfile != nil:
		cfg = host.SecurityHeaderProfile
	case !host.SecurityHeadersEnabled:
		// No profile and headers disabled - skip
		return nil
	default:
		// Use default secure headers
		cfg = getDefaultSecurityHeaderProfile()
	}

	responseHeaders := make(map[string][]string)

	// HSTS
	if cfg.HSTSEnabled {
		hstsValue := fmt.Sprintf("max-age=%d", cfg.HSTSMaxAge)
		if cfg.HSTSIncludeSubdomains {
			hstsValue += "; includeSubDomains"
		}
		if cfg.HSTSPreload {
			hstsValue += "; preload"
		}
		responseHeaders["Strict-Transport-Security"] = []string{hstsValue}
	}

	// CSP
	if cfg.CSPEnabled && cfg.CSPDirectives != "" {
		cspHeader := "Content-Security-Policy"
		if cfg.CSPReportOnly {
			cspHeader = "Content-Security-Policy-Report-Only"
		}
		cspString, err := buildCSPString(cfg.CSPDirectives)
		if err == nil && cspString != "" {
			responseHeaders[cspHeader] = []string{cspString}
		}
	}

	// X-Frame-Options
	if cfg.XFrameOptions != "" {
		responseHeaders["X-Frame-Options"] = []string{cfg.XFrameOptions}
	}

	// X-Content-Type-Options
	if cfg.XContentTypeOptions {
		responseHeaders["X-Content-Type-Options"] = []string{"nosniff"}
	}

	// Referrer-Policy
	if cfg.ReferrerPolicy != "" {
		responseHeaders["Referrer-Policy"] = []string{cfg.ReferrerPolicy}
	}

	// Permissions-Policy
	if cfg.PermissionsPolicy != "" {
		ppString, err := buildPermissionsPolicyString(cfg.PermissionsPolicy)
		if err == nil && ppString != "" {
			responseHeaders["Permissions-Policy"] = []string{ppString}
		}
	}

	// Cross-Origin headers
	if cfg.CrossOriginOpenerPolicy != "" {
		responseHeaders["Cross-Origin-Opener-Policy"] = []string{cfg.CrossOriginOpenerPolicy}
	}
	if cfg.CrossOriginResourcePolicy != "" {
		responseHeaders["Cross-Origin-Resource-Policy"] = []string{cfg.CrossOriginResourcePolicy}
	}
	if cfg.CrossOriginEmbedderPolicy != "" {
		responseHeaders["Cross-Origin-Embedder-Policy"] = []string{cfg.CrossOriginEmbedderPolicy}
	}

	// X-XSS-Protection
	if cfg.XSSProtection {
		// 0 disables the legacy browser XSS filter, which current guidance recommends.
		responseHeaders["X-XSS-Protection"] = []string{"0"}
	}

	// Cache-Control
	if cfg.CacheControlNoStore {
		responseHeaders["Cache-Control"] = []string{"no-store"}
	}

	if len(responseHeaders) == 0 {
		return nil
	}

	for name, values := range responseHeaders {
		responseHeaders[name] = proxyLiterals(values)
	}

	return HeaderHandlers(responseHeaders)
}

// buildCSPString converts JSON CSP directives to a CSP string
func buildCSPString(directivesJSON string) (string, error) {
	if directivesJSON == "" {
		return "", nil
	}

	var directivesMap map[string][]string
	if err := json.Unmarshal([]byte(directivesJSON), &directivesMap); err != nil {
		return "", fmt.Errorf("invalid CSP JSON: %w", err)
	}

	var parts []string
	for directive, values := range directivesMap {
		if len(values) > 0 {
			part := fmt.Sprintf("%s %s", directive, strings.Join(values, " "))
			parts = append(parts, part)
		}
	}

	return strings.Join(parts, "; "), nil
}

// buildPermissionsPolicyString converts JSON permissions to policy string
func buildPermissionsPolicyString(permissionsJSON string) (string, error) {
	if permissionsJSON == "" {
		return "", nil
	}

	var permissions []models.PermissionsPolicyItem
	if err := json.Unmarshal([]byte(permissionsJSON), &permissions); err != nil {
		return "", fmt.Errorf("invalid permissions JSON: %w", err)
	}

	var parts []string
	for _, perm := range permissions {
		var allowlist string
		if len(perm.Allowlist) == 0 {
			allowlist = "()"
		} else {
			// Convert allowlist items to policy format
			items := make([]string, len(perm.Allowlist))
			for i, item := range perm.Allowlist {
				switch item {
				case "self":
					items[i] = "self"
				case "*":
					items[i] = "*"
				default:
					items[i] = fmt.Sprintf("\"%s\"", item)
				}
			}
			allowlist = fmt.Sprintf("(%s)", strings.Join(items, " "))
		}
		parts = append(parts, fmt.Sprintf("%s=%s", perm.Feature, allowlist))
	}

	return strings.Join(parts, ", "), nil
}

// getDefaultSecurityHeaderProfile returns secure defaults
func getDefaultSecurityHeaderProfile() *models.SecurityHeaderProfile {
	return &models.SecurityHeaderProfile{
		HSTSEnabled:               true,
		HSTSMaxAge:                31536000,
		HSTSIncludeSubdomains:     false,
		HSTSPreload:               false,
		CSPEnabled:                false, // Off by default to avoid breaking sites
		XFrameOptions:             "SAMEORIGIN",
		XContentTypeOptions:       true,
		ReferrerPolicy:            "strict-origin-when-cross-origin",
		XSSProtection:             true,
		CrossOriginOpenerPolicy:   "same-origin",
		CrossOriginResourcePolicy: "same-origin",
	}
}

// buildACMEIssuer builds a tls.issuance.acme issuer config. When providerConfig is
// non-nil, a DNS-01 challenge is configured under challenges.dns (the shape the ACME
// issuer's Challenges.DNS field expects). Pass a nil providerConfig for the plain
// HTTP-01 issuer used for non-wildcard/default policies.
func buildACMEIssuer(acmeEmail string, acmeStaging bool, providerConfig map[string]any, propagationTimeoutSeconds int64) map[string]any {
	acmeIssuer := map[string]any{
		"module": "acme",
		"email":  acmeEmail,
	}
	if providerConfig != nil {
		acmeIssuer["challenges"] = map[string]any{
			"dns": map[string]any{
				"provider":            providerConfig,
				"propagation_timeout": propagationTimeoutSeconds * 1_000_000_000, // seconds to nanoseconds
			},
		}
	}
	if acmeStaging {
		acmeIssuer["ca"] = "https://acme-staging-v02.api.letsencrypt.org/directory"
	}
	return acmeIssuer
}

// buildZeroSSLIssuer builds a tls.issuance.zerossl issuer config. Unlike the ACME
// issuer, Caddy's ZeroSSLIssuer has no "challenges" field at all -- DNS-01 validation
// is configured via its cname_validation (*DNSChallengeConfig) field, so provider and
// propagation_timeout are nested directly under cname_validation, not under a "dns"
// sub-key. Pass a nil providerConfig for the plain issuer used for non-wildcard/default
// policies.
func buildZeroSSLIssuer(providerConfig map[string]any, propagationTimeoutSeconds int64) map[string]any {
	zeroSSLIssuer := map[string]any{
		"module": "zerossl",
	}
	if providerConfig != nil {
		zeroSSLIssuer["cname_validation"] = map[string]any{
			"provider":            providerConfig,
			"propagation_timeout": propagationTimeoutSeconds * 1_000_000_000, // seconds to nanoseconds
		}
	}
	return zeroSSLIssuer
}

// hasWildcard checks if any domain in the list is a wildcard domain
func hasWildcard(domains []string) bool {
	for _, domain := range domains {
		if strings.HasPrefix(domain, "*.") {
			return true
		}
	}
	return false
}

// TLS ownership groups. A domain belongs to the first resource that classifies it: a redirection host, then a host-only
// proxy host, then a path-prefixed proxy host. The redirect-first order matches routing, where a redirect already
// serves its domain, so the resource that serves a domain also owns its certificate.
const (
	tlsRankRedirect = iota
	tlsRankHostOnly
	tlsRankPrefixed
)

// tlsCandidate is one enabled redirection or proxy host whose domains may be classified for TLS.
type tlsCandidate struct {
	domainNames   string
	dnsProviderID *uint
	dnsProvider   *models.DNSProvider
	rank          int
	// index is the candidate's position in input order (hosts, then redirection hosts). Newer hosts have larger indexes.
	index int
	// hostIndex is the position in the hosts slice, or -1 for a redirection host.
	hostIndex int
	// owned lists the domains this resource owns, in their normalized form.
	owned []string
	// dns is true when the resource's wildcard decision selects the DNS-01 policy for its domains.
	dns bool
}

// newTLSCandidates lists the enabled resources in input order: proxy hosts, then redirection hosts.
func newTLSCandidates(hosts []models.ProxyHost, redirectHosts []models.RedirectionHost) []*tlsCandidate {
	var cands []*tlsCandidate
	for i, h := range hosts {
		if !h.Enabled || h.DomainNames == "" {
			continue
		}
		rank := tlsRankHostOnly
		if h.HasPathPrefix() {
			rank = tlsRankPrefixed
		}
		cands = append(cands, &tlsCandidate{
			domainNames: h.DomainNames, dnsProviderID: h.DNSProviderID, dnsProvider: h.DNSProvider,
			rank: rank, index: len(cands), hostIndex: i,
		})
	}
	for _, rh := range redirectHosts {
		if !rh.Enabled || rh.DomainNames == "" {
			continue
		}
		cands = append(cands, &tlsCandidate{
			domainNames: rh.DomainNames, dnsProviderID: rh.DNSProviderID, dnsProvider: rh.DNSProvider,
			rank: tlsRankRedirect, index: len(cands), hostIndex: -1,
		})
	}
	return cands
}

// claimTLSDomains decides each candidate's owned domains in owner order: redirects, then host-only hosts, then
// prefixed hosts, newest first within each group. A candidate's wildcard decision uses its full list of valid domains,
// and only then are the domains another resource already classified dropped.
func claimTLSDomains(cands []*tlsCandidate) {
	owners := slices.Clone(cands)
	slices.SortStableFunc(owners, func(a, b *tlsCandidate) int {
		if a.rank != b.rank {
			return a.rank - b.rank
		}
		return b.index - a.index
	})

	classified := make(map[string]bool)
	for _, c := range owners {
		domains := tlsDomains(c.domainNames)
		c.dns = hasWildcard(domains) && c.dnsProviderID != nil && c.dnsProvider != nil
		for _, d := range domains {
			if classified[d] {
				continue
			}
			classified[d] = true
			c.owned = append(c.owned, d)
		}
	}
}

// tlsDomains returns the normalized, valid entries of a domain list, in order. Normalization comes first, so a legacy
// "example.com." entry is classified under its plain name.
func tlsDomains(domainNames string) []string {
	var domains []string
	for _, raw := range strings.Split(domainNames, ",") {
		d := domainname.NormalizeDomain(raw)
		if d == "" || domainname.Validate(d) != nil {
			continue
		}
		domains = append(domains, d)
	}
	return domains
}

// tlsOwningHosts reports, by hosts index, which proxy hosts own at least one domain for TLS.
func tlsOwningHosts(cands []*tlsCandidate) map[int]bool {
	owning := make(map[int]bool)
	for _, c := range cands {
		if c.hostIndex >= 0 && len(c.owned) > 0 {
			owning[c.hostIndex] = true
		}
	}
	return owning
}

// dedupeDomains removes duplicate domains from a list while preserving order
func dedupeDomains(domains []string) []string {
	seen := make(map[string]bool)
	result := make([]string, 0, len(domains))
	for _, domain := range domains {
		if !seen[domain] {
			seen[domain] = true
			result = append(result, domain)
		}
	}
	return result
}

// trustedProxiesFor returns the server's trusted-proxy block. configured is the trust list in force, loopback included
// (see security.EffectiveTrustedProxies). Nil means no list was supplied, so only loopback is trusted. Caddy reads a
// forwarded client address only from these peers.
// Reference: https://caddyserver.com/docs/json/apps/http/servers/#trusted_proxies
func trustedProxiesFor(configured []string) *TrustedProxies {
	if configured == nil {
		configured = security.AlwaysTrustedProxies()
	}
	return &TrustedProxies{Source: "static", Ranges: configured}
}

// pathPrefixMatch returns the Caddy path matcher for a normalized path prefix: the prefix itself and everything below
// it at a segment boundary. "/deploy" yields ["/deploy", "/deploy/*"], so "/deployment" is not matched.
func pathPrefixMatch(prefix string) []string {
	return []string{prefix, prefix + "/*"}
}
