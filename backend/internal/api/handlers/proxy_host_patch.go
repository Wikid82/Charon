package handlers

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/styxworks/charon/backend/internal/api/middleware"
	"github.com/styxworks/charon/backend/internal/caddy"
	"github.com/styxworks/charon/backend/internal/models"
	"github.com/styxworks/charon/backend/internal/services"
)

// advancedConfigSyntaxText is the refusal of an advanced configuration that is not Caddy JSON.
const advancedConfigSyntaxText = "advanced_config must be valid Caddy JSON (not Caddyfile syntax). See https://caddyserver.com/docs/json/ for the correct format."

// errAPIKeyProtectedField is the guard refusal of an API key request that changes a field only a session may change.
// The handler answers it with the session-required refusal.
var errAPIKeyProtectedField = errors.New("an API key may not change this proxy host setting")

// normalizeAdvancedConfigField validates an advanced configuration sent as JSON and returns its normalized encoding.
// Create and Update share it, so both refuse the same values with the same text.
func normalizeAdvancedConfigField(raw string) (string, error) {
	var parsed any
	if err := json.Unmarshal([]byte(raw), &parsed); err != nil {
		return "", errors.New(advancedConfigSyntaxText) //nolint:staticcheck // ST1005: a full sentence shown to the user verbatim
	}
	parsed = caddy.NormalizeAdvancedConfig(parsed)
	norm, err := json.Marshal(parsed)
	if err != nil {
		return "", fmt.Errorf("invalid advanced_config after normalization: %w", err)
	}
	return string(norm), nil
}

// buildProxyHostPatch reads an update payload into a services.ProxyHostPatch. The payload is refused here when it is
// malformed or sends a value that needs no stored row. Every lookup (references, password hash) also runs here, so the
// patch's Apply and Guard never query the database. Apply changes the fields of the stored row inside the write lock.
// It answers a refusal itself and returns false.
func (h *ProxyHostHandler) buildProxyHostPatch(c *gin.Context, payload map[string]any) (services.ProxyHostPatch, bool) {
	// The password prompt inputs are read before any other field, so a malformed value is refused up front.
	password, _, passwordErr := extractBasicAuthPassword(payload)
	if passwordErr != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": passwordErr.Error()})
		return services.ProxyHostPatch{}, false
	}
	basicAuthUsername, usernameErr := basicAuthUsernameInput(payload)
	if usernameErr != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": usernameErr.Error()})
		return services.ProxyHostPatch{}, false
	}
	basicAuthEnabled, enabledErr := basicAuthEnabledInput(payload)
	if enabledErr != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": enabledErr.Error()})
		return services.ProxyHostPatch{}, false
	}
	// A new password always replaces the hash (fresh salt), so an API key is refused before any hashing. An empty
	// password keeps the stored hash and is not a change.
	if password != "" && middleware.RefuseAPIKeyCaller(c) {
		return services.ProxyHostPatch{}, false
	}

	pathPrefix, hasPathPrefix := "", false
	if raw, ok := payload["path_prefix"]; ok {
		prefix, isString := raw.(string)
		if !isString {
			c.JSON(http.StatusBadRequest, gin.H{"error": "path_prefix must be a string"})
			return services.ProxyHostPatch{}, false
		}
		pathPrefix, hasPathPrefix = prefix, true
	}

	forwardPort, hasForwardPort := 0, false
	if v, ok := payload["forward_port"]; ok {
		port, parseErr := parseForwardPortField(v)
		if parseErr != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": parseErr.Error()})
			return services.ProxyHostPatch{}, false
		}
		forwardPort, hasForwardPort = port, true
	}

	refs, ok := h.resolveProxyHostReferences(c, payload)
	if !ok {
		return services.ProxyHostPatch{}, false
	}

	advancedRaw, hasAdvanced := payload["advanced_config"].(string)
	var advancedNorm string
	if advancedRaw != "" {
		norm, normErr := normalizeAdvancedConfigField(advancedRaw)
		if normErr != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": normErr.Error()})
			return services.ProxyHostPatch{}, false
		}
		advancedNorm = norm
	}

	var locations *[]models.Location
	if raw, present := payload["locations"]; present && raw != nil {
		list, isList := raw.([]any)
		if !isList {
			respondCoded(c, http.StatusBadRequest, codeInvalidRequest, "locations must be a list", gin.H{"fields": []string{"locations"}})
			return services.ProxyHostPatch{}, false
		}
		// A list above the cap is refused before the names are checked, so an oversized request is not preflighted.
		if len(list) > services.MaxLocationsPerHost {
			c.JSON(http.StatusBadRequest, gin.H{"error": services.ErrTooManyLocations.Error()})
			return services.ProxyHostPatch{}, false
		}
		parsed, locErr := parseLocationsPayload(list)
		if locErr != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "invalid locations payload"})
			return services.ProxyHostPatch{}, false
		}
		locations = &parsed
	}

	// The password is hashed at most once: the pre-lock run hashes it and the locked run reuses the hash.
	pending := services.NewPendingBasicAuthPassword(password)
	apply := func(host *models.ProxyHost) error {
		if v, ok := payload["name"].(string); ok {
			host.Name = v
		}
		if v, ok := payload["domain_names"].(string); ok {
			host.DomainNames = strings.TrimSpace(v)
		}
		if hasPathPrefix {
			host.PathPrefix = pathPrefix
		}
		if v, ok := payload["forward_scheme"].(string); ok {
			host.ForwardScheme = v
		}
		if v, ok := payload["forward_host"].(string); ok {
			host.ForwardHost = strings.TrimSpace(v)
		}
		if hasForwardPort {
			host.ForwardPort = forwardPort
		}
		applyBoolFields(payload, host)
		if v, ok := payload["application"].(string); ok {
			host.Application = v
		}
		if v, ok := payload["enable_standard_headers"]; ok {
			if v == nil {
				host.EnableStandardHeaders = nil // Explicit null → use default behavior
			} else if b, ok := v.(bool); ok {
				host.EnableStandardHeaders = &b // Explicit true/false
			}
		}
		if basicAuthEnabled != nil {
			host.BasicAuthEnabled = *basicAuthEnabled
		}
		if err := services.ApplyBasicAuthPending(host, services.BasicAuthInput{Username: basicAuthUsername, Password: password}, pending); err != nil {
			return err
		}
		if refs.certificateSet {
			host.CertificateID = refs.certificateID
		}
		if refs.accessListSet {
			host.AccessListID = refs.accessListID
		}
		if refs.proxyGroupSet {
			host.ProxyGroupID = refs.proxyGroupID
		}
		if refs.dnsProviderSet {
			host.DNSProviderID = refs.dnsProviderID
		}
		if refs.securityProfileSet {
			host.SecurityHeaderProfileID = refs.securityProfileID
		}
		if v, ok := payload["use_dns_challenge"].(bool); ok {
			host.UseDNSChallenge = v
		}
		if hasAdvanced {
			applyAdvancedConfigField(host, advancedRaw, advancedNorm)
		}
		return nil
	}
	guard := func(stored, result *models.ProxyHost) error {
		if keyChangesProtectedHostFields(stored, result) && middleware.CallerCredential(c) == middleware.CredentialAPIKey {
			return errAPIKeyProtectedField
		}
		return nil
	}
	return services.ProxyHostPatch{Apply: apply, Guard: guard, Locations: locations}, true
}

// resolvedProxyHostRefs holds the reference fields of an update, resolved to ids before the write lock. A set flag is
// false when the payload did not send the field.
type resolvedProxyHostRefs struct {
	certificateID, accessListID, proxyGroupID, dnsProviderID, securityProfileID      *uint
	certificateSet, accessListSet, proxyGroupSet, dnsProviderSet, securityProfileSet bool
}

// resolveProxyHostReferences resolves the uuid references of an update payload. It writes the 400 and returns false on
// the first reference that cannot be resolved.
func (h *ProxyHostHandler) resolveProxyHostReferences(c *gin.Context, payload map[string]any) (resolvedProxyHostRefs, bool) {
	var refs resolvedProxyHostRefs
	var err error
	if v, ok := payload["certificate_id"]; ok {
		refs.certificateSet = true
		if refs.certificateID, err = h.resolveCertificateReference(v); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return refs, false
		}
	}
	if v, ok := payload["access_list_id"]; ok {
		refs.accessListSet = true
		if refs.accessListID, err = h.resolveAccessListReference(v); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return refs, false
		}
	}
	if v, ok := payload["proxy_group_id"]; ok {
		refs.proxyGroupSet = true
		if refs.proxyGroupID, err = h.resolveProxyGroupReference(v); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return refs, false
		}
	}
	if v, ok := payload["dns_provider_id"]; ok {
		refs.dnsProviderSet = true
		if refs.dnsProviderID, err = h.resolveDNSProviderReference(v); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return refs, false
		}
	}
	if v, ok := payload["security_header_profile_id"]; ok {
		refs.securityProfileSet = true
		if refs.securityProfileID, err = h.resolveSecurityHeaderProfileReference(v); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return refs, false
		}
	}
	return refs, true
}

// applyBoolFields copies the plain boolean settings a payload sends onto host.
func applyBoolFields(payload map[string]any, host *models.ProxyHost) {
	fields := []struct {
		key string
		dst *bool
	}{
		{"ssl_forced", &host.SSLForced},
		{"http2_support", &host.HTTP2Support},
		{"hsts_enabled", &host.HSTSEnabled},
		{"hsts_subdomains", &host.HSTSSubdomains},
		{"security_headers_enabled", &host.SecurityHeadersEnabled},
		{"block_exploits", &host.BlockExploits},
		{"block_exploits_monitor", &host.BlockExploitsMonitor},
		{"websocket_support", &host.WebsocketSupport},
		{"enabled", &host.Enabled},
		{"forward_auth_enabled", &host.ForwardAuthEnabled},
		{"waf_disabled", &host.WAFDisabled},
	}
	for _, f := range fields {
		if v, ok := payload[f.key].(bool); ok {
			*f.dst = v
		}
	}
}

// applyAdvancedConfigField applies a sent advanced_config. A changed value moves the stored one to the backup; an empty
// value clears the configuration into the backup. advancedNorm is the normalized form of a non-empty raw value.
func applyAdvancedConfigField(host *models.ProxyHost, raw, advancedNorm string) {
	if raw != "" && raw != host.AdvancedConfig {
		host.AdvancedConfigBackup = host.AdvancedConfig
		host.AdvancedConfig = advancedNorm
	} else if raw == "" {
		host.AdvancedConfigBackup = host.AdvancedConfig
		host.AdvancedConfig = ""
	}
}

// parseLocationsPayload reads a sent locations list. The service matches each uuid against the host's stored
// locations and assigns the uuids of new rows.
func parseLocationsPayload(entries []any) ([]models.Location, error) {
	b, err := json.Marshal(entries)
	if err != nil {
		return nil, fmt.Errorf("encode locations: %w", err)
	}
	var locs []models.Location
	if err := json.Unmarshal(b, &locs); err != nil {
		return nil, fmt.Errorf("decode locations: %w", err)
	}
	return locs, nil
}

// accessListPatch returns the patch of a bulk access list edit: it sets the list (nil removes it) and nothing else.
func accessListPatch(id *uint) services.ProxyHostPatch {
	return services.ProxyHostPatch{Apply: func(host *models.ProxyHost) error {
		host.AccessListID = id
		return nil
	}}
}

// proxyGroupPatch returns the patch of a bulk group edit: it sets the group (nil removes it) and nothing else.
func proxyGroupPatch(id *uint) services.ProxyHostPatch {
	return services.ProxyHostPatch{Apply: func(host *models.ProxyHost) error {
		host.ProxyGroupID = id
		return nil
	}}
}
