package handlers

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"gorm.io/gorm"

	"github.com/styxworks/charon/backend/internal/api/middleware"
	"github.com/styxworks/charon/backend/internal/caddy"
	"github.com/styxworks/charon/backend/internal/models"
	"github.com/styxworks/charon/backend/internal/network"
	"github.com/styxworks/charon/backend/internal/services"
	"github.com/styxworks/charon/backend/internal/util"
	"github.com/styxworks/charon/backend/internal/utils"
)

// ProxyHostWarning represents an advisory warning about proxy host configuration.
type ProxyHostWarning struct {
	Field   string `json:"field"`
	Message string `json:"message"`
}

// ProxyHostResponse wraps a proxy host with optional advisory warnings.
// Uses explicit fields to avoid exposing internal database IDs.
type ProxyHostResponse struct {
	UUID                    string                        `json:"uuid"`
	Name                    string                        `json:"name"`
	DomainNames             string                        `json:"domain_names"`
	PathPrefix              string                        `json:"path_prefix"`
	ForwardScheme           string                        `json:"forward_scheme"`
	ForwardHost             string                        `json:"forward_host"`
	ForwardPort             int                           `json:"forward_port"`
	SSLForced               bool                          `json:"ssl_forced"`
	HTTP2Support            bool                          `json:"http2_support"`
	HSTSEnabled             bool                          `json:"hsts_enabled"`
	HSTSSubdomains          bool                          `json:"hsts_subdomains"`
	BlockExploits           bool                          `json:"block_exploits"`
	BlockExploitsMonitor    bool                          `json:"block_exploits_monitor"`
	WebsocketSupport        bool                          `json:"websocket_support"`
	Application             string                        `json:"application"`
	Enabled                 bool                          `json:"enabled"`
	CertificateID           *uint                         `json:"certificate_id"`
	Certificate             *models.SSLCertificate        `json:"certificate,omitempty"`
	AccessListID            *uint                         `json:"access_list_id"`
	AccessList              *models.AccessList            `json:"access_list,omitempty"`
	BasicAuthEnabled        bool                          `json:"basic_auth_enabled"`
	BasicAuthUsername       string                        `json:"basic_auth_username"`
	BasicAuthPasswordSet    bool                          `json:"basic_auth_password_set"`
	Locations               []models.Location             `json:"locations"`
	AdvancedConfig          string                        `json:"advanced_config"`
	AdvancedConfigBackup    string                        `json:"advanced_config_backup"`
	ForwardAuthEnabled      bool                          `json:"forward_auth_enabled"`
	WAFDisabled             bool                          `json:"waf_disabled"`
	SecurityHeaderProfileID *uint                         `json:"security_header_profile_id"`
	SecurityHeaderProfile   *models.SecurityHeaderProfile `json:"security_header_profile,omitempty"`
	SecurityHeadersEnabled  bool                          `json:"security_headers_enabled"`
	SecurityHeadersCustom   string                        `json:"security_headers_custom"`
	EnableStandardHeaders   *bool                         `json:"enable_standard_headers,omitempty"`
	DNSProviderID           *uint                         `json:"dns_provider_id,omitempty"`
	DNSProvider             *models.DNSProvider           `json:"dns_provider,omitempty"`
	UseDNSChallenge         bool                          `json:"use_dns_challenge"`
	ProxyGroupID            *uint                         `json:"-"`
	ProxyGroup              *models.ProxyGroup            `json:"proxy_group,omitempty"`
	CreatedAt               time.Time                     `json:"created_at"`
	UpdatedAt               time.Time                     `json:"updated_at"`
	Warnings                []ProxyHostWarning            `json:"warnings,omitempty"`
}

// proxyHostRedactedFields are the proxy host fields that only administrators may
// read. Other callers receive has_advanced_config in their place.
var proxyHostRedactedFields = []string{"advanced_config", "advanced_config_backup"}

// proxyHostFlags derives the response flags for a proxy host model. No host is
// marked as left out of the configuration.
func proxyHostFlags(host models.ProxyHost) map[string]any {
	return proxyHostFlagsWith(nil, false)(host)
}

// proxyHostFlagsWith returns the flag derivation for lists and details. A host in
// leftOut, which the last successful apply left out of the configuration, gets
// active_config false. Other hosts get no such key, and clients read a missing
// key as active.
func proxyHostFlagsWith(leftOut map[string]struct{}, admin bool) func(models.ProxyHost) map[string]any {
	return func(host models.ProxyHost) map[string]any {
		flags := map[string]any{}
		if !admin {
			// Administrators read the stored fields as they are; the advanced config flag is for other callers.
			flags["has_advanced_config"] = host.AdvancedConfig != ""
		}
		if _, out := leftOut[host.UUID]; out {
			flags["active_config"] = false
		}
		return flags
	}
}

// proxyHostResponseFlags derives the response flags for a ProxyHostResponse.
func proxyHostResponseFlags(resp ProxyHostResponse) map[string]any {
	return map[string]any{"has_advanced_config": resp.AdvancedConfig != ""}
}

// NewProxyHostResponse creates a ProxyHostResponse from a ProxyHost model.
func NewProxyHostResponse(host *models.ProxyHost, warnings []ProxyHostWarning) ProxyHostResponse {
	return ProxyHostResponse{
		UUID:                    host.UUID,
		Name:                    host.Name,
		DomainNames:             host.DomainNames,
		PathPrefix:              host.PathPrefix,
		ForwardScheme:           host.ForwardScheme,
		ForwardHost:             host.ForwardHost,
		ForwardPort:             host.ForwardPort,
		SSLForced:               host.SSLForced,
		HTTP2Support:            host.HTTP2Support,
		HSTSEnabled:             host.HSTSEnabled,
		HSTSSubdomains:          host.HSTSSubdomains,
		BlockExploits:           host.BlockExploits,
		BlockExploitsMonitor:    host.BlockExploitsMonitor,
		WebsocketSupport:        host.WebsocketSupport,
		Application:             host.Application,
		Enabled:                 host.Enabled,
		CertificateID:           host.CertificateID,
		Certificate:             host.Certificate,
		AccessListID:            host.AccessListID,
		AccessList:              host.AccessList,
		Locations:               host.Locations,
		AdvancedConfig:          host.AdvancedConfig,
		AdvancedConfigBackup:    host.AdvancedConfigBackup,
		ForwardAuthEnabled:      host.ForwardAuthEnabled,
		BasicAuthEnabled:        host.BasicAuthEnabled,
		BasicAuthUsername:       host.BasicAuthUsername,
		BasicAuthPasswordSet:    host.BasicAuthPasswordSet,
		WAFDisabled:             host.WAFDisabled,
		SecurityHeaderProfileID: host.SecurityHeaderProfileID,
		SecurityHeaderProfile:   host.SecurityHeaderProfile,
		SecurityHeadersEnabled:  host.SecurityHeadersEnabled,
		SecurityHeadersCustom:   host.SecurityHeadersCustom,
		EnableStandardHeaders:   host.EnableStandardHeaders,
		DNSProviderID:           host.DNSProviderID,
		DNSProvider:             host.DNSProvider,
		UseDNSChallenge:         host.UseDNSChallenge,
		ProxyGroupID:            host.ProxyGroupID,
		ProxyGroup:              host.ProxyGroup,
		CreatedAt:               host.CreatedAt,
		UpdatedAt:               host.UpdatedAt,
		Warnings:                warnings,
	}
}

// generateForwardHostWarnings checks the forward_host value and returns advisory warnings.
func generateForwardHostWarnings(forwardHost string) []ProxyHostWarning {
	var warnings []ProxyHostWarning

	if utils.IsDockerBridgeIP(forwardHost) {
		warnings = append(warnings, ProxyHostWarning{
			Field:   "forward_host",
			Message: "This looks like a Docker container IP address. Docker IPs can change when containers restart. Consider using the container name for more reliable connections.",
		})
	} else if ip := net.ParseIP(forwardHost); ip != nil && (network.IsPrivateIP(ip) || network.IsCGNAT(ip)) {
		warnings = append(warnings, ProxyHostWarning{
			Field:   "forward_host",
			Message: "Using a private IP address. Make sure Charon can reach it (for example over your LAN or VPN). If this is a Docker container, its IP may change on restart; container names are more reliable.",
		})
	}

	return warnings
}

// hostMonitorSync is the uptime monitor work the proxy host handlers trigger. *services.UptimeService satisfies it;
// tests substitute a recorder.
type hostMonitorSync interface {
	SyncMonitorForHost(hostID uint) error
	GoSyncAndCheckForHost(hostID uint)
	RemoveForHost(proxyHostID uint, deleteParent func() error) error
}

// ProxyHostHandler handles CRUD operations for proxy hosts.
type ProxyHostHandler struct {
	service             *services.ProxyHostService
	db                  *gorm.DB
	caddyManager        hostConfigApplier
	notificationService *services.NotificationService
	uptime              hostMonitorSync
	hostIcons           *services.HostIconService
	connectionTestGate
}

// safeIntToUint safely converts int to uint, returning false if negative (gosec G115)
func safeIntToUint(i int) (uint, bool) {
	if i < 0 {
		return 0, false
	}
	return uint(i), true
}

// safeFloat64ToUint safely converts float64 to uint, returning false if invalid (gosec G115)
func safeFloat64ToUint(f float64) (uint, bool) {
	if f < 0 || f != float64(uint(f)) {
		return 0, false
	}
	return uint(f), true
}

func parseNullableUintField(value any, fieldName string) (*uint, error) {
	if value == nil {
		return nil, nil
	}

	switch v := value.(type) {
	case float64:
		if id, ok := safeFloat64ToUint(v); ok {
			return &id, nil
		}
		return nil, fmt.Errorf("invalid %s: unable to convert value %v of type %T to uint", fieldName, value, value)
	case int:
		if id, ok := safeIntToUint(v); ok {
			return &id, nil
		}
		return nil, fmt.Errorf("invalid %s: unable to convert value %v of type %T to uint", fieldName, value, value)
	case string:
		trimmed := strings.TrimSpace(v)
		if trimmed == "" {
			return nil, nil
		}
		n, err := strconv.ParseUint(trimmed, 10, 32)
		if err != nil {
			return nil, fmt.Errorf("invalid %s: unable to convert value %v of type %T to uint", fieldName, value, value)
		}
		id := uint(n)
		return &id, nil
	default:
		return nil, fmt.Errorf("invalid %s: unable to convert value %v of type %T to uint", fieldName, value, value)
	}
}

func (h *ProxyHostHandler) resolveAccessListReference(value any) (*uint, error) {
	if value == nil {
		return nil, nil
	}

	parsedID, parseErr := parseNullableUintField(value, "access_list_id")
	if parseErr == nil {
		return parsedID, nil
	}

	uuidValue, isString := value.(string)
	if !isString {
		return nil, parseErr
	}

	trimmed := strings.TrimSpace(uuidValue)
	if trimmed == "" {
		return nil, nil
	}

	var acl models.AccessList
	if err := h.db.Select("id").Where("uuid = ?", trimmed).First(&acl).Error; err != nil {
		if err == gorm.ErrRecordNotFound {
			return nil, fmt.Errorf("access list not found")
		}
		return nil, fmt.Errorf("failed to resolve access list")
	}

	id := acl.ID
	return &id, nil
}

func (h *ProxyHostHandler) resolveSecurityHeaderProfileReference(value any) (*uint, error) {
	if value == nil {
		return nil, nil
	}

	parsedID, parseErr := parseNullableUintField(value, "security_header_profile_id")
	if parseErr == nil {
		return parsedID, nil
	}

	uuidValue, isString := value.(string)
	if !isString {
		return nil, parseErr
	}

	trimmed := strings.TrimSpace(uuidValue)
	if trimmed == "" {
		return nil, nil
	}

	var profile models.SecurityHeaderProfile
	if err := h.db.Select("id").Where("uuid = ?", trimmed).First(&profile).Error; err != nil {
		if err == gorm.ErrRecordNotFound {
			return nil, fmt.Errorf("security header profile not found")
		}
		return nil, fmt.Errorf("failed to resolve security header profile")
	}

	id := profile.ID
	return &id, nil
}

func (h *ProxyHostHandler) resolveProxyGroupReference(value any) (*uint, error) {
	if value == nil {
		return nil, nil
	}

	// Only UUID strings are accepted as external identifiers; numeric IDs would
	// expose internal auto-increment PKs and violate the API contract.
	uuidValue, isString := value.(string)
	if !isString {
		return nil, fmt.Errorf("invalid proxy_group_id: must be a UUID string")
	}

	trimmed := strings.TrimSpace(uuidValue)
	if trimmed == "" {
		return nil, nil
	}

	var pg models.ProxyGroup
	if err := h.db.Select("id").Where("uuid = ?", trimmed).First(&pg).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, fmt.Errorf("proxy group not found")
		}
		return nil, fmt.Errorf("failed to resolve proxy group")
	}

	id := pg.ID
	return &id, nil
}

func (h *ProxyHostHandler) resolveCertificateReference(value any) (*uint, error) {
	if value == nil {
		return nil, nil
	}

	parsedID, parseErr := parseNullableUintField(value, "certificate_id")
	if parseErr == nil {
		return parsedID, nil
	}

	uuidValue, isString := value.(string)
	if !isString {
		return nil, parseErr
	}

	trimmed := strings.TrimSpace(uuidValue)
	if trimmed == "" {
		return nil, nil
	}

	var cert models.SSLCertificate
	if err := h.db.Select("id").Where("uuid = ?", trimmed).First(&cert).Error; err != nil {
		if err == gorm.ErrRecordNotFound {
			return nil, fmt.Errorf("certificate not found")
		}
		return nil, fmt.Errorf("failed to resolve certificate")
	}

	id := cert.ID
	return &id, nil
}

// resolveDNSProviderReference resolves a dns_provider_id reference, accepting
// either a legacy numeric ID (back-compat) or a UUID string. DNSProviderResponse
// never exposes the internal numeric ID to clients (see models.DNSProvider.ID,
// json:"-"), so any client-supplied dns_provider_id is expected to be a UUID;
// the numeric path only serves already-persisted numeric values encountered
// during back-compat flows (e.g. import).
func (h *ProxyHostHandler) resolveDNSProviderReference(value any) (*uint, error) {
	if value == nil {
		return nil, nil
	}

	parsedID, parseErr := parseNullableUintField(value, "dns_provider_id")
	if parseErr == nil {
		return parsedID, nil
	}

	uuidValue, isString := value.(string)
	if !isString {
		return nil, parseErr
	}

	trimmed := strings.TrimSpace(uuidValue)
	if trimmed == "" {
		return nil, nil
	}

	var provider models.DNSProvider
	if err := h.db.Select("id").Where("uuid = ?", trimmed).First(&provider).Error; err != nil {
		if err == gorm.ErrRecordNotFound {
			return nil, fmt.Errorf("dns provider not found")
		}
		return nil, fmt.Errorf("failed to resolve dns provider")
	}

	id := provider.ID
	return &id, nil
}

func parseForwardPortField(value any) (int, error) {
	switch v := value.(type) {
	case float64:
		if v != math.Trunc(v) {
			return 0, fmt.Errorf("invalid forward_port: must be an integer")
		}
		port := int(v)
		if port < 1 || port > 65535 {
			return 0, services.ErrForwardPortRange
		}
		return port, nil
	case int:
		if v < 1 || v > 65535 {
			return 0, services.ErrForwardPortRange
		}
		return v, nil
	case string:
		trimmed := strings.TrimSpace(v)
		if trimmed == "" {
			return 0, services.ErrForwardPortRange
		}
		port, err := strconv.Atoi(trimmed)
		if err != nil {
			return 0, fmt.Errorf("invalid forward_port: must be an integer")
		}
		if port < 1 || port > 65535 {
			return 0, services.ErrForwardPortRange
		}
		return port, nil
	default:
		return 0, fmt.Errorf("invalid forward_port: unsupported type %T", value)
	}
}

// NewProxyHostHandler creates a new proxy host handler.
func NewProxyHostHandler(db *gorm.DB, caddyManager *caddy.Manager, ns *services.NotificationService, uptimeService *services.UptimeService) *ProxyHostHandler {
	return &ProxyHostHandler{
		service:             services.NewProxyHostService(db),
		db:                  db,
		caddyManager:        nilIfTypedNil[hostConfigApplier](caddyManager),
		notificationService: ns,
		uptime:              nilIfTypedNil[hostMonitorSync](uptimeService),
		hostIcons:           services.NewHostIconService(db),
	}
}

// SetCertificateService wires an optional certificate cache invalidator into
// the underlying proxy host service, so that creating, updating, or deleting
// a proxy host immediately refreshes the certificates list's "in_use" status
// instead of waiting out CertificateService's scan TTL. Safe to leave unset
// in tests/import flows that don't need this.
func (h *ProxyHostHandler) SetCertificateService(certService services.CertificateCacheInvalidator) {
	h.service.SetCertificateService(certService)
}

// SetForwardAuth wires the sign-in gateway service that checks forward-auth eligibility on proxy host writes.
func (h *ProxyHostHandler) SetForwardAuth(fa *services.ForwardAuthService) {
	h.service.SetForwardAuth(fa)
}

// RegisterRoutes registers proxy host routes.
func (h *ProxyHostHandler) RegisterRoutes(router *gin.RouterGroup) {
	body := limitRequestBody(maxHostRequestBodyBytes)
	router.GET("/proxy-hosts", h.List)
	router.POST("/proxy-hosts", body, h.Create)
	router.GET("/proxy-hosts/:uuid", h.Get)
	router.PUT("/proxy-hosts/:uuid", body, h.Update)
	router.DELETE("/proxy-hosts/:uuid", h.Delete)
	router.POST("/proxy-hosts/test", body, h.TestConnection)
	router.PUT("/proxy-hosts/bulk-update-acl", body, h.BulkUpdateACL)
	router.PUT("/proxy-hosts/bulk-update-group", body, h.BulkUpdateGroup)
	router.PUT("/proxy-hosts/bulk-update-security-headers", body, h.BulkUpdateSecurityHeaders)
	router.POST("/proxy-hosts/:uuid/duplicate", body, h.Duplicate)
}

// leftOutHosts returns the host UUIDs the last apply left out, or nil when no manager is wired.
func (h *ProxyHostHandler) leftOutHosts() map[string]struct{} {
	if h.caddyManager == nil {
		return nil
	}
	return h.caddyManager.LeftOutHostUUIDs()
}

// List retrieves all proxy hosts.
func (h *ProxyHostHandler) List(c *gin.Context) {
	hosts, err := h.service.List()
	if err != nil {
		respondInternalError(c, "Could not load the proxy hosts.", err)
		return
	}

	ids := make([]uint, 0, len(hosts))
	for i := range hosts {
		ids = append(ids, hosts[i].ID)
	}
	icons, err := h.hostIcons.Views(c.Request.Context(), ids)
	if err != nil {
		respondInternalError(c, "Could not load the proxy hosts.", err)
		return
	}

	flags := proxyHostListFlagsWith(proxyHostFlagsWith(h.leftOutHosts(), isAdmin(c)), icons)
	jsonListForRoleWithFlags(c, http.StatusOK, hosts, proxyHostRedactedFields, flags)
}

// proxyHostListFlagsWith extends base with the host's icon under "icon". Hosts without an icon get
// null, so the key is always present in the list response.
func proxyHostListFlagsWith(base func(models.ProxyHost) map[string]any, icons map[uint]services.IconView) func(models.ProxyHost) map[string]any {
	return func(host models.ProxyHost) map[string]any {
		flags := base(host)
		var icon *services.IconView
		if view, ok := icons[host.ID]; ok {
			icon = &view
		}
		flags["icon"] = icon
		return flags
	}
}

// proxyHostCreatedEventData is the template data of the "proxy_host" created notification. The keys are template
// variables. "Path" is always present, empty when the host has no path prefix, and templates that do not use it ignore
// it.
func proxyHostCreatedEventData(host *models.ProxyHost) map[string]any {
	return map[string]any{
		"Name":    util.SanitizeForLog(host.Name),
		"Domains": util.SanitizeForLog(host.DomainNames),
		"Path":    util.SanitizeForLog(host.PathPrefix),
		"Action":  "created",
	}
}

// Create creates a new proxy host.
func (h *ProxyHostHandler) Create(c *gin.Context) {
	var payload map[string]any
	if !bindJSON(c, &payload) {
		return
	}

	if rawAccessListRef, ok := payload["access_list_id"]; ok {
		resolvedAccessListID, resolveErr := h.resolveAccessListReference(rawAccessListRef)
		if resolveErr != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": resolveErr.Error()})
			return
		}
		payload["access_list_id"] = resolvedAccessListID
	}

	if rawSecurityHeaderRef, ok := payload["security_header_profile_id"]; ok {
		resolvedSecurityHeaderID, resolveErr := h.resolveSecurityHeaderProfileReference(rawSecurityHeaderRef)
		if resolveErr != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": resolveErr.Error()})
			return
		}
		payload["security_header_profile_id"] = resolvedSecurityHeaderID
	}

	var resolvedGroupID *uint
	if rawGroupRef, ok := payload["proxy_group_id"]; ok {
		var resolveErr error
		resolvedGroupID, resolveErr = h.resolveProxyGroupReference(rawGroupRef)
		if resolveErr != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": resolveErr.Error()})
			return
		}
		// models.ProxyHost.ProxyGroupID is tagged json:"-" (the numeric PK is
		// never exposed to API clients), so it cannot survive the
		// json.Marshal/Unmarshal round-trip below used to build the host
		// struct from the payload map. Keep the resolved value here and
		// assign it directly onto the struct after that round-trip.
		payload["proxy_group_id"] = resolvedGroupID
	}

	if rawCertRef, ok := payload["certificate_id"]; ok {
		resolvedCertID, resolveErr := h.resolveCertificateReference(rawCertRef)
		if resolveErr != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": resolveErr.Error()})
			return
		}
		payload["certificate_id"] = resolvedCertID
	}

	if rawDNSProviderRef, ok := payload["dns_provider_id"]; ok {
		resolvedDNSProviderID, resolveErr := h.resolveDNSProviderReference(rawDNSProviderRef)
		if resolveErr != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": resolveErr.Error()})
			return
		}
		payload["dns_provider_id"] = resolvedDNSProviderID
	}

	// forward_port takes the same forms as an update and is read before the round-trip, which only accepts a number.
	if rawPort, ok := payload["forward_port"]; ok {
		port, portErr := parseForwardPortField(rawPort)
		if portErr != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": portErr.Error()})
			return
		}
		payload["forward_port"] = port
	}

	// The password is taken out of the payload before it is marshaled, so the plaintext never reaches the round-trip.
	password, _, passwordErr := extractBasicAuthPassword(payload)
	if passwordErr != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": passwordErr.Error()})
		return
	}

	payloadBytes, marshalErr := json.Marshal(payload)
	if marshalErr != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid request payload"})
		return
	}

	var host models.ProxyHost
	if err := json.Unmarshal(payloadBytes, &host); err != nil {
		respondInvalidRequest(c, err, &host)
		return
	}

	// ProxyGroupID is json:"-" and was dropped by the marshal/unmarshal above;
	// restore the resolved value directly on the struct (mirrors Update).
	host.ProxyGroupID = resolvedGroupID

	// Raw Caddy configuration is session-only: an API key may not create a host that carries it.
	if host.AdvancedConfig != "" && middleware.RefuseAPIKeyCaller(c) {
		return
	}

	// A password prompt is session-only too, and is refused before anything is hashed.
	if createCarriesBasicAuth(&host, password) && middleware.RefuseAPIKeyCaller(c) {
		return
	}
	// The password prompt is checked here and hashed only just before the write, after the other refusals.
	username := host.BasicAuthUsername
	basicAuthInput := services.BasicAuthInput{Username: &username, Password: password}
	if err := services.CheckBasicAuthInput(&host, basicAuthInput); err != nil {
		respondHostWriteError(c, err)
		return
	}

	// Validate and normalize advanced config if present
	if host.AdvancedConfig != "" {
		norm, normErr := normalizeAdvancedConfigField(host.AdvancedConfig)
		if normErr != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": normErr.Error()})
			return
		}
		host.AdvancedConfig = norm
	}

	host.UUID = uuid.NewString()

	if err := services.ApplyBasicAuthInput(&host, basicAuthInput); err != nil {
		respondHostWriteError(c, err)
		return
	}

	created, err := h.service.CreateAsSnapshot(&host, isAdmin(c), requestKeys(payload)...)
	if err != nil {
		respondHostWriteError(c, err)
		return
	}

	if applyErr := applyOrRestore(c.Request.Context(), h.caddyManager, func() error {
		return h.service.RemoveCreated(created)
	}); applyErr != nil {
		respondProxyApplyFailed(c, applyErr, nil)
		return
	}

	// Send Notification
	if h.notificationService != nil {
		h.notificationService.SendExternal(c.Request.Context(),
			"proxy_host",
			"Proxy Host Created",
			"A new proxy host was successfully created.",
			proxyHostCreatedEventData(&host),
		)
	}

	// Trigger immediate uptime monitor creation + health check (non-blocking)
	if h.uptime != nil {
		h.uptime.GoSyncAndCheckForHost(host.ID)
	}

	// Generate advisory warnings for private/Docker IPs
	warnings := generateForwardHostWarnings(host.ForwardHost)

	// Return response with warnings if any
	if len(warnings) > 0 {
		jsonForRole(c, http.StatusCreated, NewProxyHostResponse(&host, warnings), proxyHostRedactedFields, proxyHostResponseFlags)
		return
	}

	jsonForRole(c, http.StatusCreated, host, proxyHostRedactedFields, proxyHostFlags)
}

// Get retrieves a proxy host by UUID.
func (h *ProxyHostHandler) Get(c *gin.Context) {
	uuidStr := c.Param("uuid")

	host, err := h.service.GetByUUID(uuidStr)
	if err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "proxy host not found"})
		return
	}

	jsonForRoleWithFlags(c, http.StatusOK, *host, proxyHostRedactedFields, proxyHostFlagsWith(h.leftOutHosts(), isAdmin(c)))
}

// Update updates an existing proxy host. The payload becomes a patch, and the stored row is read, changed and written
// inside one write-locked transaction (see services.ProxyHostService.UpdateByUUIDAsSnapshot).
func (h *ProxyHostHandler) Update(c *gin.Context) {
	uuidStr := c.Param("uuid")

	// Perform a partial update: only the fields present in the payload change.
	var payload map[string]any
	if !bindJSON(c, &payload) {
		return
	}
	patch, ok := h.buildProxyHostPatch(c, payload)
	if !ok {
		return
	}

	before, written, err := h.service.UpdateByUUIDAsSnapshot(uuidStr, isAdmin(c), patch)
	if errors.Is(err, errAPIKeyProtectedField) {
		middleware.RefuseAPIKeyCaller(c)
		return
	}
	if err != nil {
		respondHostWriteError(c, err)
		return
	}

	if applyErr := applyOrRestore(c.Request.Context(), h.caddyManager, func() error {
		return h.service.RestoreUpdated(before, written)
	}); applyErr != nil {
		respondProxyApplyFailed(c, applyErr, nil)
		return
	}

	// The response is read again, so its reference objects and associations reflect the saved state.
	host := written.Host
	if reloaded, getErr := h.service.GetByUUID(uuidStr); getErr == nil {
		host = *reloaded
	}

	// Sync associated uptime monitor with updated proxy host values
	if h.uptime != nil {
		if err := h.uptime.SyncMonitorForHost(host.ID); err != nil {
			middleware.GetRequestLogger(c).WithError(err).WithField("host_id", host.ID).Warn("Failed to sync uptime monitor for host")
			// Don't fail the request if sync fails - the host update succeeded
		}
	}

	// Generate advisory warnings for private/Docker IPs
	warnings := generateForwardHostWarnings(host.ForwardHost)

	// Return response with warnings if any
	if len(warnings) > 0 {
		jsonForRole(c, http.StatusOK, NewProxyHostResponse(&host, warnings), proxyHostRedactedFields, proxyHostResponseFlags)
		return
	}

	jsonForRole(c, http.StatusOK, host, proxyHostRedactedFields, proxyHostFlags)
}

// Delete removes a proxy host.
func (h *ProxyHostHandler) Delete(c *gin.Context) {
	uuidStr := c.Param("uuid")

	host, err := h.service.GetByUUID(uuidStr)
	if err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "proxy host not found"})
		return
	}

	// Purge linked uptime monitors, THEN delete the ProxyHost row, both under the
	// per-host "proxy-<id>" lock RemoveForHost holds internally. Two things this
	// buys us:
	//   1. FK safety — uptime_monitors.proxy_host_id has a real foreign key to
	//      proxy_hosts.id (ON DELETE NO ACTION), so the monitor rows MUST be
	//      gone before the parent row is deleted or SQLite raises FOREIGN KEY
	//      constraint failed.
	//   2. Race safety — Create fires `GoSyncAndCheckForHost(id)`; the lock
	//      waits out any in-flight sync (the purge then removes the monitor it
	//      created), and a sync that takes the lock after the row is gone hits
	//      its "proxy host not found" guard and creates nothing.
	// The legacy delete_uptime=true query param is ignored — cleanup is
	// unconditional.
	// The stored state is read inside the delete's write lock, so the restore puts back exactly what was removed.
	var before services.ProxyHostSnapshot
	deleteHost := func() error {
		snap, err := h.service.DeleteSnapshot(host.ID)
		before = snap
		return err
	}
	var delErr error
	if h.uptime != nil {
		delErr = h.uptime.RemoveForHost(host.ID, deleteHost)
	} else {
		delErr = deleteHost()
	}
	if delErr != nil {
		respondInternalError(c, "Could not delete the proxy host.", delErr)
		return
	}

	if applyErr := applyOrRestore(c.Request.Context(), h.caddyManager, func() error {
		if err := h.service.ReinsertDeleted(before); err != nil {
			return err
		}
		// The purge removed the host's monitor; a fresh one is created for the restored host. Its check history is lost.
		if h.uptime != nil {
			h.uptime.GoSyncAndCheckForHost(host.ID)
		}
		return nil
	}); applyErr != nil {
		respondProxyApplyFailed(c, applyErr, nil)
		return
	}

	// Send Notification
	if h.notificationService != nil {
		h.notificationService.SendExternal(c.Request.Context(),
			"proxy_host",
			"Proxy Host Deleted",
			"A proxy host was successfully deleted.",
			map[string]any{
				"Name":   host.Name,
				"Action": "deleted",
			},
		)
	}

	c.JSON(http.StatusOK, gin.H{"message": "proxy host deleted"})
}

// TestConnection checks if the proxy host is reachable.
func (h *ProxyHostHandler) TestConnection(c *gin.Context) {
	if !h.allowConnectionTest(c) {
		return
	}

	var req struct {
		ForwardHost string `json:"forward_host" binding:"required"`
		ForwardPort int    `json:"forward_port" binding:"required"`
	}

	if !bindJSON(c, &req) {
		return
	}

	if err := h.service.TestConnection(req.ForwardHost, req.ForwardPort); err != nil {
		if respondForwardTargetRefused(c, err) {
			logConnectionTest(c, "refused")
			return
		}
		if errors.Is(err, services.ErrConnectionTestFailed) {
			logConnectionTest(c, "failed")
			c.JSON(http.StatusBadGateway, gin.H{"error": connectionTestFailedText, "error_code": connectionTestFailedCode})
			return
		}
		c.JSON(http.StatusBadGateway, gin.H{"error": err.Error()})
		return
	}

	logConnectionTest(c, "ok")
	c.JSON(http.StatusOK, gin.H{"message": "Connection successful"})
}

// uniqueHostUUIDs returns the uuids with repeats removed, keeping the first occurrence. A bulk write changes each host
// once: a repeated uuid would record two changes for one row, and restoring the first would make the second look
// superseded.
func uniqueHostUUIDs(uuids []string) []string {
	seen := make(map[string]struct{}, len(uuids))
	unique := make([]string, 0, len(uuids))
	for _, id := range uuids {
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}
		unique = append(unique, id)
	}
	return unique
}

// BulkUpdateACL applies or removes an access list to multiple proxy hosts.
func (h *ProxyHostHandler) BulkUpdateACL(c *gin.Context) {
	var req struct {
		HostUUIDs    []string `json:"host_uuids" binding:"required"`
		AccessListID *uint    `json:"access_list_id"` // nil means remove ACL
	}

	if !bindJSON(c, &req) {
		return
	}

	if len(req.HostUUIDs) == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "host_uuids cannot be empty"})
		return
	}

	// The write itself does not check that the list exists, so a missing list is refused up front.
	if req.AccessListID != nil {
		var list models.AccessList
		if err := h.service.DB().First(&list, *req.AccessListID).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				c.JSON(http.StatusBadRequest, gin.H{"error": "access list not found"})
				return
			}
			respondInternalError(c, "Could not check the access list.", err)
			return
		}
	}

	updated := 0
	failures := []map[string]string{}
	var changes []services.ColumnChange

	for _, hostUUID := range uniqueHostUUIDs(req.HostUUIDs) {
		before, written, err := h.service.UpdateByUUIDAsSnapshot(hostUUID, isAdmin(c), accessListPatch(req.AccessListID))
		if err != nil {
			failures = append(failures, map[string]string{
				"uuid":  hostUUID,
				"error": hostWriteFailure(c, err),
			})
			continue
		}

		changes = append(changes, services.ColumnChange{ID: before.Host.ID, Old: before.Host.AccessListID, WrittenAt: written.Host.UpdatedAt})
		updated++
	}

	// Apply Caddy config once for all updates
	if updated > 0 {
		if applyErr := applyOrRestore(c.Request.Context(), h.caddyManager, func() error {
			return h.service.RestoreColumn("access_list_id", changes)
		}); applyErr != nil {
			respondProxyApplyFailed(c, applyErr, gin.H{"updated": 0, "errors": failures})
			return
		}
	}

	c.JSON(http.StatusOK, gin.H{
		"updated": updated,
		"errors":  failures,
	})
}

// BulkUpdateGroup assigns or removes a proxy group from multiple proxy hosts.
// PUT /proxy-hosts/bulk-update-group
func (h *ProxyHostHandler) BulkUpdateGroup(c *gin.Context) {
	var req struct {
		HostUUIDs    []string `json:"host_uuids"    binding:"required"`
		ProxyGroupID *string  `json:"proxy_group_id"` // nil means remove group assignment
	}
	if !bindJSON(c, &req) {
		return
	}
	if len(req.HostUUIDs) == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "host_uuids cannot be empty"})
		return
	}

	var resolvedGroupID *uint
	if req.ProxyGroupID != nil {
		id, err := h.resolveProxyGroupReference(*req.ProxyGroupID)
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
		resolvedGroupID = id
	}

	updated := 0
	failures := []map[string]string{}
	var changes []services.ColumnChange

	for _, hostUUID := range uniqueHostUUIDs(req.HostUUIDs) {
		before, written, err := h.service.UpdateByUUIDAsSnapshot(hostUUID, isAdmin(c), proxyGroupPatch(resolvedGroupID))
		if err != nil {
			failures = append(failures, map[string]string{
				"uuid":  hostUUID,
				"error": hostWriteFailure(c, err),
			})
			continue
		}
		changes = append(changes, services.ColumnChange{ID: before.Host.ID, Old: before.Host.ProxyGroupID, WrittenAt: written.Host.UpdatedAt})
		updated++
	}

	if updated > 0 {
		if applyErr := applyOrRestore(c.Request.Context(), h.caddyManager, func() error {
			return h.service.RestoreColumn("proxy_group_id", changes)
		}); applyErr != nil {
			respondProxyApplyFailed(c, applyErr, gin.H{"updated": 0, "errors": failures})
			return
		}
	}

	c.JSON(http.StatusOK, gin.H{
		"updated": updated,
		"errors":  failures,
	})
}

// BulkUpdateSecurityHeadersRequest represents the request body for bulk security header updates.
type BulkUpdateSecurityHeadersRequest struct {
	HostUUIDs []string `json:"host_uuids" binding:"required"`
	// SecurityHeaderProfileID is the profile uuid (the numeric id is accepted too); null removes the profile.
	SecurityHeaderProfileID any `json:"security_header_profile_id"`
}

// BulkUpdateSecurityHeaders applies or removes a security header profile to multiple proxy hosts.
func (h *ProxyHostHandler) BulkUpdateSecurityHeaders(c *gin.Context) {
	var req BulkUpdateSecurityHeadersRequest

	if !bindJSON(c, &req) {
		return
	}

	if len(req.HostUUIDs) == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "host_uuids cannot be empty"})
		return
	}

	profileID, err := h.resolveSecurityHeaderProfileReference(req.SecurityHeaderProfileID)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	// Validate profile exists if provided
	if profileID != nil {
		var profile models.SecurityHeaderProfile
		if err := h.service.DB().First(&profile, *profileID).Error; err != nil {
			if err == gorm.ErrRecordNotFound {
				c.JSON(http.StatusBadRequest, gin.H{"error": "security header profile not found"})
				return
			}
			respondInternalError(c, "Could not check the security header profile.", err)
			return
		}
	}

	// Start transaction for atomic updates
	tx := h.service.DB().Begin()
	defer func() {
		if r := recover(); r != nil {
			tx.Rollback()
		}
	}()

	updated := 0
	failures := []map[string]string{}
	var changes []services.ColumnChange

	for _, hostUUID := range uniqueHostUUIDs(req.HostUUIDs) {
		var host models.ProxyHost
		if err := tx.Where("uuid = ?", hostUUID).First(&host).Error; err != nil {
			failures = append(failures, map[string]string{
				"uuid":  hostUUID,
				"error": "proxy host not found",
			})
			continue
		}

		// Update security header profile ID
		oldValue := host.SecurityHeaderProfileID
		host.SecurityHeaderProfileID = profileID
		if err := tx.Model(&host).Where("id = ?", host.ID).Select("SecurityHeaderProfileID", "UpdatedAt").Updates(&host).Error; err != nil {
			failures = append(failures, map[string]string{
				"uuid":  hostUUID,
				"error": hostWriteFailure(c, err),
			})
			continue
		}

		var stamp models.ProxyHost
		if err := tx.Select("updated_at").Where("id = ?", host.ID).First(&stamp).Error; err != nil {
			failures = append(failures, map[string]string{
				"uuid":  hostUUID,
				"error": err.Error(),
			})
			continue
		}
		changes = append(changes, services.ColumnChange{ID: host.ID, Old: oldValue, WrittenAt: stamp.UpdatedAt})
		updated++
	}

	// Commit transaction only if all updates succeeded
	if len(failures) > 0 && updated == 0 {
		tx.Rollback()
		c.JSON(http.StatusBadRequest, gin.H{
			"error":   "All updates failed",
			"updated": updated,
			"errors":  failures,
		})
		return
	}

	if err := tx.Commit().Error; err != nil {
		respondInternalError(c, "Could not save the security header changes.", err)
		return
	}

	// Apply Caddy config once for all updates
	if updated > 0 {
		if applyErr := applyOrRestore(c.Request.Context(), h.caddyManager, func() error {
			return h.service.RestoreColumn("security_header_profile_id", changes)
		}); applyErr != nil {
			respondProxyApplyFailed(c, applyErr, gin.H{"updated": 0, "errors": failures})
			return
		}
	}

	c.JSON(http.StatusOK, gin.H{
		"updated": updated,
		"errors":  failures,
	})
}

// keyChangesProtectedHostFields reports whether an update changes raw Caddy configuration or any sign-in or
// access-control setting of a host: the access list, the security header profile, Charon sign-in (forward auth) and the
// password prompt. Those fields are session-only for API keys. A value that is sent unchanged is not a change, so a key
// can still update the rest of a host that already carries its configuration.
func keyChangesProtectedHostFields(before, after *models.ProxyHost) bool {
	return before.AdvancedConfig != after.AdvancedConfig ||
		!sameUintRef(before.AccessListID, after.AccessListID) ||
		!sameUintRef(before.SecurityHeaderProfileID, after.SecurityHeaderProfileID) ||
		before.ForwardAuthEnabled != after.ForwardAuthEnabled ||
		before.BasicAuthEnabled != after.BasicAuthEnabled ||
		before.BasicAuthUsername != after.BasicAuthUsername ||
		before.BasicAuthPasswordHash != after.BasicAuthPasswordHash
}

// sameUintRef reports whether two optional IDs hold the same value, or are both unset.
func sameUintRef(a, b *uint) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}
