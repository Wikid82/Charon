package caddy

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/styxworks/charon/backend/internal/models"
)

// Executor defines an interface for executing shell commands.
type Executor interface {
	Execute(name string, args ...string) ([]byte, error)
}

// DefaultExecutor implements Executor using os/exec.
type DefaultExecutor struct{}

func (e *DefaultExecutor) Execute(name string, args ...string) ([]byte, error) {
	// Set a reasonable timeout for Caddy commands (5 seconds should be plenty for fmt/adapt)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	cmd := exec.CommandContext(ctx, name, args...) //nolint:gosec // G204: executor interface; callers pass the operator-configured caddy binary path
	output, err := cmd.CombinedOutput()

	// If context timed out, return a clear error message
	if ctx.Err() == context.DeadlineExceeded {
		return output, fmt.Errorf("command timed out after 5 seconds (caddy binary may be unavailable or misconfigured): %s %v", name, args)
	}

	return output, err
}

// CaddyConfig represents the root structure of Caddy's JSON config.
type CaddyConfig struct {
	Apps *CaddyApps `json:"apps,omitempty"`
}

// CaddyApps contains application-specific configurations.
type CaddyApps struct {
	HTTP *CaddyHTTP `json:"http,omitempty"`
}

// CaddyHTTP represents the HTTP app configuration.
type CaddyHTTP struct {
	Servers map[string]*CaddyServer `json:"servers,omitempty"`
}

// CaddyServer represents a single server configuration.
type CaddyServer struct {
	Listen                []string      `json:"listen,omitempty"`
	Routes                []*CaddyRoute `json:"routes,omitempty"`
	TLSConnectionPolicies any           `json:"tls_connection_policies,omitempty"`
}

// CaddyRoute represents a single route with matchers and handlers.
type CaddyRoute struct {
	Match  []*CaddyMatcher `json:"match,omitempty"`
	Handle []*CaddyHandler `json:"handle,omitempty"`
}

// CaddyMatcher represents route matching criteria.
type CaddyMatcher struct {
	Host []string `json:"host,omitempty"`
}

// CaddyHandler represents a handler in the route.
type CaddyHandler struct {
	Handler   string `json:"handler"`
	Upstreams any    `json:"upstreams,omitempty"`
	Headers   any    `json:"headers,omitempty"`
	Routes    any    `json:"routes,omitempty"` // For subroute handlers
	// HandleResponse is a reverse_proxy's response routes. forward_auth adapts to a reverse_proxy that has them.
	HandleResponse any `json:"handle_response,omitempty"`
	// Transport is the reverse_proxy transport; its tls object marks an HTTPS upstream.
	Transport map[string]any `json:"transport,omitempty"`
	// Providers is the authentication handler's provider map (for example http_basic).
	Providers map[string]any `json:"providers,omitempty"`
}

// upstreamScheme derives the forward scheme from a reverse_proxy transport. An
// upstream is HTTPS when the transport carries a tls object, which is what
// `reverse_proxy https://...` adapts to. unsupportedTLS reports tls options
// Charon does not model (for example insecure_skip_verify or a custom CA).
func upstreamScheme(transport map[string]any) (scheme string, unsupportedTLS bool) {
	tlsOptions, ok := transport["tls"].(map[string]any)
	if !ok {
		return "http", false
	}
	return "https", len(tlsOptions) > 0
}

// ParsedHost represents a single host detected during Caddyfile import.
type ParsedHost struct {
	DomainNames      string `json:"domain_names"`
	ForwardScheme    string `json:"forward_scheme"`
	ForwardHost      string `json:"forward_host"`
	ForwardPort      int    `json:"forward_port"`
	SSLForced        bool   `json:"ssl_forced"`
	WebsocketSupport bool   `json:"websocket_support"`
	// Toggles are the per-host switches the file carries (see HostToggles). Caddyfile and Caddy JSON leave them unset.
	Toggles  HostToggles `json:"toggles"`
	RawJSON  string      `json:"raw_json"` // Original Caddy JSON for this route
	Warnings []string    `json:"warnings"` // Unsupported features

	// Password prompt carried from a site's basic_auth block. The hash is the stored session data (it is blanked in
	// every preview by ImportResult.ForPreview).
	BasicAuthEnabled      bool   `json:"basic_auth_enabled,omitempty"`
	BasicAuthUsername     string `json:"basic_auth_username,omitempty"`
	BasicAuthPasswordHash string `json:"basic_auth_password_hash,omitempty"`
	// PromptNotImported is set when the site has a password prompt and none could be mapped. The host is then imported
	// switched off (D5).
	PromptNotImported bool `json:"prompt_not_imported,omitempty"`
}

// ImportResult contains parsed hosts and detected conflicts.
type ImportResult struct {
	Hosts     []ParsedHost `json:"hosts"`
	Conflicts []string     `json:"conflicts"`
	Errors    []string     `json:"errors"`
}

// Importer handles Caddyfile parsing and conversion to Charon models.
type Importer struct {
	caddyBinaryPath string
	executor        Executor
}

// NewImporter creates a new Caddyfile importer.
func NewImporter(binaryPath string) *Importer {
	if binaryPath == "" {
		binaryPath = "caddy" // Default to PATH
	}
	return &Importer{
		caddyBinaryPath: binaryPath,
		executor:        &DefaultExecutor{},
	}
}

// forceSplitFallback used in tests to exercise the fallback branch
var forceSplitFallback bool

// NormalizeCaddyfile formats single-line Caddyfiles using Caddy's native formatter.
// This ensures compatibility with Caddy's parser by delegating to `caddy fmt`.
//
// Why caddy fmt instead of regex:
// - Handles nested blocks, comments, imports correctly
// - Future-proof: automatically supports new Caddy syntax
// - Battle-tested by Caddy project itself
func (i *Importer) NormalizeCaddyfile(content string) (string, error) {
	// Write content to temp file (caddy fmt reads from file)
	tmpFile, err := os.CreateTemp("", "caddyfile-*.tmp")
	if err != nil {
		return "", fmt.Errorf("failed to create temp file: %w", err)
	}
	defer func() { _ = os.Remove(tmpFile.Name()) }()

	// Note: These OS-level temp file error paths (WriteString/Close failures)
	// require disk fault injection to test and are impractical to cover in unit tests.
	// They are defensive error handling for rare I/O failures.
	if _, writeErr := tmpFile.WriteString(content); writeErr != nil {
		return "", fmt.Errorf("failed to write temp file: %w", writeErr)
	}
	if closeErr := tmpFile.Close(); closeErr != nil {
		return "", fmt.Errorf("failed to close temp file: %w", closeErr)
	}

	// Run: caddy fmt --overwrite <tempfile>
	// Note: --overwrite modifies the file in-place
	output, err := i.executor.Execute(i.caddyBinaryPath, "fmt", "--overwrite", tmpFile.Name())
	if err != nil {
		return "", fmt.Errorf("caddy fmt failed: %w (output: %s)", err, string(output))
	}

	// Read formatted output
	formatted, err := os.ReadFile(tmpFile.Name())
	if err != nil {
		return "", fmt.Errorf("failed to read formatted file: %w", err)
	}

	return string(formatted), nil
}

// ParseCaddyfile reads a Caddyfile and converts it to Caddy JSON.
func (i *Importer) ParseCaddyfile(caddyfilePath string) ([]byte, error) {
	// Sanitize the incoming path to detect forbidden traversal sequences.
	clean := filepath.Clean(caddyfilePath)
	if clean == "" || clean == "." {
		return nil, fmt.Errorf("invalid caddyfile path")
	}
	if strings.Contains(clean, ".."+string(os.PathSeparator)) || strings.HasPrefix(clean, "..") {
		return nil, fmt.Errorf("invalid caddyfile path")
	}
	if _, err := os.Stat(clean); os.IsNotExist(err) {
		return nil, fmt.Errorf("caddyfile not found: %s", clean)
	}

	output, err := i.executor.Execute(i.caddyBinaryPath, "adapt", "--config", clean, "--adapter", "caddyfile")
	if err != nil {
		return nil, fmt.Errorf("caddy adapt failed: %w (output: %s)", err, string(output))
	}

	return output, nil
}

// parseDial splits an upstream dial address into its host and port. A port that is missing or not a number defaults to
// defaultForwardPort.
func parseDial(dial string) (host string, port int) {
	hostStr, portStr, err := net.SplitHostPort(dial)
	if err == nil && !forceSplitFallback {
		return hostStr, portOrDefault(portStr)
	}
	// Fallback for dials that net.SplitHostPort rejects: one colon splits host and port, anything else is a host.
	parts := strings.Split(dial, ":")
	if len(parts) == 2 {
		return parts[0], portOrDefault(parts[1])
	}
	return dial, defaultForwardPort
}

// portOrDefault parses a port number, or returns defaultForwardPort when s is not one.
func portOrDefault(s string) int {
	var port int
	if _, err := fmt.Sscanf(s, "%d", &port); err != nil {
		return defaultForwardPort
	}
	return port
}

// isWebsocketUpgrade reports whether a reverse_proxy's request headers ask for a websocket upgrade.
func isWebsocketUpgrade(headers any) bool {
	headerMap, ok := headers.(map[string]any)
	if !ok {
		return false
	}
	upgrade, _ := headerMap["Upgrade"].([]any)
	for _, v := range upgrade {
		if v == "websocket" {
			return true
		}
	}
	return false
}

// applyUpstream copies the address, scheme and websocket setting of the site's app proxy onto host.
func applyUpstream(host *ParsedHost, upstream *CaddyHandler) {
	if dial := upstreamDial(upstream); dial != "" {
		host.ForwardHost, host.ForwardPort = parseDial(dial)
	}
	host.WebsocketSupport = isWebsocketUpgrade(upstream.Headers)

	// The scheme follows the upstream address, not the site's TLS state.
	var unsupportedTLS bool
	host.ForwardScheme, unsupportedTLS = upstreamScheme(upstream.Transport)
	if unsupportedTLS {
		host.Warnings = append(host.Warnings, warnUpstreamTLS)
	}
}

// importSite fills host from the scanned site: its upstream, unsupported features and password prompt.
func importSite(host *ParsedHost, scan siteScan) {
	upstream, upstreamWarnings := pickUpstream(scan)
	if upstream != nil {
		applyUpstream(host, upstream)
	}
	host.Warnings = append(host.Warnings, upstreamWarnings...)
	host.Warnings = append(host.Warnings, unsupportedFeatureWarnings(scan.handlers)...)

	auth, authWarnings := findBasicAuth(scan)
	host.Warnings = append(host.Warnings, authWarnings...)
	if auth != nil {
		host.BasicAuthEnabled = true
		host.BasicAuthUsername = auth.Username
		host.BasicAuthPasswordHash = auth.PasswordHash
	}
	host.PromptNotImported = auth == nil && len(scan.basicAuthPrompts()) > 0
	if host.PromptNotImported {
		host.Warnings = append(host.Warnings, hostWarnPromptNotImported)
	}
}

// ExtractHosts parses Caddy JSON and extracts proxy host information.
func (i *Importer) ExtractHosts(caddyJSON []byte) (*ImportResult, error) {
	var config CaddyConfig
	if err := json.Unmarshal(caddyJSON, &config); err != nil {
		return nil, fmt.Errorf("parsing caddy json: %w", err)
	}

	result := &ImportResult{
		Hosts:     []ParsedHost{},
		Conflicts: []string{},
		Errors:    []string{},
	}

	if config.Apps == nil || config.Apps.HTTP == nil || config.Apps.HTTP.Servers == nil {
		return result, nil // Empty config
	}

	seenDomains := make(map[string]bool)

	for serverName, server := range config.Apps.HTTP.Servers {
		// Detect if this server uses SSL based on listen address or TLS policies
		serverUsesSSL := server.TLSConnectionPolicies != nil
		for _, listenAddr := range server.Listen {
			// Check if listening on :443 or any HTTPS port indicator
			if strings.Contains(listenAddr, ":443") || strings.HasSuffix(listenAddr, "443") {
				serverUsesSSL = true
				break
			}
		}

		for routeIdx, route := range server.Routes {
			// Every host of a route shares the route's handlers, so the route is scanned once.
			scan := scanSite(route.Handle)
			for _, match := range route.Match {
				for _, hostMatcher := range match.Host {
					domain := hostMatcher

					// Check for duplicate domains (report domain names only)
					if seenDomains[domain] {
						result.Conflicts = append(result.Conflicts, domain)
						continue
					}
					seenDomains[domain] = true

					host := ParsedHost{
						DomainNames: domain,
						SSLForced:   strings.HasPrefix(domain, "https") || serverUsesSSL,
					}
					importSite(&host, scan)

					// Store raw JSON for this route
					routeJSON, _ := json.Marshal(map[string]any{
						"server": serverName,
						"route":  routeIdx,
						"data":   route,
					})
					host.RawJSON = string(routeJSON)

					result.Hosts = append(result.Hosts, host)
				}
			}
		}
	}

	return result, nil
}

// ImportFile performs complete import: parse Caddyfile and extract hosts.
func (i *Importer) ImportFile(caddyfilePath string) (*ImportResult, error) {
	caddyJSON, err := i.ParseCaddyfile(caddyfilePath)
	if err != nil {
		return nil, err
	}

	return i.ExtractHosts(caddyJSON)
}

// ConvertToProxyHosts converts parsed hosts to hosts ready to create. An absent block_exploits key lands in Block mode.
func ConvertToProxyHosts(parsedHosts []ParsedHost) []ImportedHost {
	hosts := make([]ImportedHost, 0, len(parsedHosts))

	for _, parsed := range parsedHosts {
		if parsed.ForwardHost == "" || parsed.ForwardPort == 0 {
			continue // Skip invalid entries
		}

		host := models.ProxyHost{
			Name:                  parsed.DomainNames, // Can be customized by user during review
			DomainNames:           parsed.DomainNames,
			ForwardScheme:         parsed.ForwardScheme,
			ForwardHost:           parsed.ForwardHost,
			ForwardPort:           parsed.ForwardPort,
			SSLForced:             parsed.SSLForced,
			WebsocketSupport:      parsed.WebsocketSupport,
			BlockExploits:         true,
			BasicAuthEnabled:      parsed.BasicAuthEnabled,
			BasicAuthUsername:     parsed.BasicAuthUsername,
			BasicAuthPasswordHash: parsed.BasicAuthPasswordHash,
		}
		sentKeys := parsed.Toggles.applyTo(&host)
		hosts = append(hosts, ImportedHost{Host: host, SentKeys: sentKeys})
	}

	return hosts
}

// ValidateCaddyBinary checks if the Caddy binary is available.
func (i *Importer) ValidateCaddyBinary() error {
	_, err := i.executor.Execute(i.caddyBinaryPath, "version")
	if err != nil {
		return errors.New("caddy binary not found or not executable")
	}
	return nil
}
