package caddy

import "strings"

// Config represents Caddy's top-level JSON configuration structure.
// Reference: https://caddyserver.com/docs/json/
type Config struct {
	Admin   *AdminConfig   `json:"admin,omitempty"`
	Apps    Apps           `json:"apps"`
	Logging *LoggingConfig `json:"logging,omitempty"`
	Storage Storage        `json:"storage,omitempty"`
}

// AdminConfig configures Caddy's admin API endpoint.
type AdminConfig struct {
	Listen string `json:"listen,omitempty"` // e.g., "unix//run/charon/admin.sock|0600" (Charon) or "127.0.0.1:2019" (legacy TCP)
}

// LoggingConfig configures Caddy's logging facility.
type LoggingConfig struct {
	Logs  map[string]*LogConfig `json:"logs,omitempty"`
	Sinks *SinkConfig           `json:"sinks,omitempty"`
}

// LogConfig configures a specific logger.
type LogConfig struct {
	Writer  *WriterConfig  `json:"writer,omitempty"`
	Encoder *EncoderConfig `json:"encoder,omitempty"`
	Level   string         `json:"level,omitempty"`
	Include []string       `json:"include,omitempty"`
	Exclude []string       `json:"exclude,omitempty"`
}

// WriterConfig configures the log writer (output).
type WriterConfig struct {
	Output       string `json:"output"`
	Filename     string `json:"filename,omitempty"`
	Roll         bool   `json:"roll,omitempty"`
	RollSize     int    `json:"roll_size_mb,omitempty"`
	RollKeep     int    `json:"roll_keep,omitempty"`
	RollKeepDays int    `json:"roll_keep_days,omitempty"`
}

// EncoderConfig configures the log format.
// Format "filter" wraps another encoder (Wrap) and applies per-field filters (Fields).
// Reference: https://caddyserver.com/docs/json/logging/encoder/filter/
type EncoderConfig struct {
	Format string                 `json:"format"` // "json", "console", "filter", etc.
	Wrap   *EncoderConfig         `json:"wrap,omitempty"`
	Fields map[string]FieldFilter `json:"fields,omitempty"` // nested fields use ">" (e.g. "request>uri")
}

// FieldFilter applies a named filter module (e.g. "query") to one log field.
type FieldFilter struct {
	Filter  string        `json:"filter"`
	Actions []QueryAction `json:"actions,omitempty"`
}

// QueryAction is one action of the "query" filter: "delete", "replace" or "hash" a query parameter.
type QueryAction struct {
	Type      string `json:"type"`
	Parameter string `json:"parameter"`
	Value     string `json:"value,omitempty"`
}

// SinkConfig configures log sinks (e.g. stderr).
type SinkConfig struct {
	Writer *WriterConfig `json:"writer,omitempty"`
}

// Storage configures the storage module.
type Storage struct {
	System string `json:"module"`
	Root   string `json:"root,omitempty"`
}

// CrowdSecApp configures the CrowdSec app module.
// Reference: https://github.com/hslatman/caddy-crowdsec-bouncer
type CrowdSecApp struct {
	APIUrl          string `json:"api_url"`
	APIKey          string `json:"api_key"`
	TickerInterval  string `json:"ticker_interval,omitempty"`
	EnableStreaming *bool  `json:"enable_streaming,omitempty"`
}

// GeoIP2App configures the caddy-geoip2 app module. Charon sets no account or licence key, so the module only reads
// the local database and never downloads one. The module opens <DatabaseDirectory>/<EditionID>.mmdb.
// Reference: https://github.com/zhangjiayin/caddy-geoip2
type GeoIP2App struct {
	DatabaseDirectory string   `json:"databaseDirectory"`
	EditionIDs        []string `json:"editionID"`
	LockFile          string   `json:"lockFile"`
}

// Apps contains all Caddy app modules.
type Apps struct {
	HTTP     *HTTPApp     `json:"http,omitempty"`
	TLS      *TLSApp      `json:"tls,omitempty"`
	CrowdSec *CrowdSecApp `json:"crowdsec,omitempty"`
	GeoIP2   *GeoIP2App   `json:"geoip2,omitempty"`
}

// HTTPApp configures the HTTP app.
type HTTPApp struct {
	Servers map[string]*Server `json:"servers"`
	// GracePeriod bounds how long Caddy waits for open connections during
	// shutdown. Caddy only accepts it on the http app, not per server. Unset,
	// Caddy waits forever and the container is SIGKILLed on stop.
	GracePeriod *string `json:"grace_period,omitempty"`
}

// Server represents an HTTP server instance.
type Server struct {
	Listen         []string         `json:"listen"`
	Routes         []*Route         `json:"routes"`
	AutoHTTPS      *AutoHTTPSConfig `json:"automatic_https,omitempty"`
	Logs           *ServerLogs      `json:"logs,omitempty"`
	TrustedProxies *TrustedProxies  `json:"trusted_proxies,omitempty"`
	// TrustedProxiesStrict makes the client address the rightmost untrusted forwarded entry (Caddy strict walk).
	TrustedProxiesStrict int `json:"trusted_proxies_strict,omitempty"`
	// ClientIPHeaders names the request headers that carry the client address when the peer is trusted.
	ClientIPHeaders []string `json:"client_ip_headers,omitempty"`
	KeepaliveIdle   *string  `json:"keepalive_idle,omitempty"`
	KeepaliveCount  *int     `json:"keepalive_count,omitempty"`
}

// TrustedProxies defines the module for configuring trusted proxy IP ranges.
// This is used at the server level to enable Caddy to trust X-Forwarded-For headers.
type TrustedProxies struct {
	Source string   `json:"source"`
	Ranges []string `json:"ranges"`
}

// AutoHTTPSConfig controls automatic HTTPS behavior.
type AutoHTTPSConfig struct {
	Disable      bool     `json:"disable,omitempty"`
	DisableRedir bool     `json:"disable_redirects,omitempty"`
	Skip         []string `json:"skip,omitempty"`
}

// ServerLogs configures access logging.
type ServerLogs struct {
	DefaultLoggerName string `json:"default_logger_name,omitempty"`
}

// Route represents an HTTP route (matcher + handlers).
type Route struct {
	Match    []Match   `json:"match,omitempty"`
	Handle   []Handler `json:"handle"`
	Terminal bool      `json:"terminal,omitempty"`
}

// Match represents a request matcher.
type Match struct {
	Host []string `json:"host,omitempty"`
	Path []string `json:"path,omitempty"`
}

// Handler is the interface for all handler types.
// Actual types will implement handler-specific fields.
type Handler map[string]any

// isHTTPSScheme reports whether a stored forward scheme selects TLS to the upstream.
func isHTTPSScheme(scheme string) bool {
	return strings.EqualFold(strings.TrimSpace(scheme), "https")
}

// upstreamTLSTransport is the reverse_proxy transport for an HTTPS upstream. The
// empty tls object turns TLS on with Caddy's defaults: the certificate is
// verified against the forward host.
func upstreamTLSTransport() map[string]any {
	return map[string]any{"protocol": "http", "tls": map[string]any{}}
}

// ReverseProxyHandler creates a reverse_proxy handler.
// application: "none", "plex", "jellyfin", "emby", "homeassistant", "nextcloud", "vaultwarden"
// enableStandardHeaders: when true, adds 4 standard proxy headers (X-Real-IP, X-Forwarded-Proto, X-Forwarded-Host, X-Forwarded-Port)
func ReverseProxyHandler(dial, application string, enableStandardHeaders bool) Handler {
	h := Handler{
		"handler":        "reverse_proxy",
		"flush_interval": -1, // Disable buffering for better streaming performance (Plex, etc.)
		"upstreams": []map[string]any{
			{"dial": proxyLiteral(dial)},
		},
	}

	// Build headers configuration
	headers := make(map[string]any)
	requestHeaders := make(map[string]any)
	setHeaders := make(map[string][]string)

	// STEP 1: Standard proxy headers (if feature enabled)
	// These 4 headers are the de-facto standard for HTTP reverse proxies (RFC 7239)
	// X-Forwarded-For is NOT explicitly set - Caddy handles it natively via reverse_proxy directive
	// to prevent duplication (Caddy appends to existing header automatically)
	if enableStandardHeaders {
		// X-Real-IP: Single IP of the visitor Caddy decided on (trusted proxies honoured) (most apps check this first)
		setHeaders["X-Real-IP"] = []string{"{http.vars.client_ip}"}
		// X-Forwarded-Proto: Original protocol (http/https) - critical for HTTPS enforcement
		setHeaders["X-Forwarded-Proto"] = []string{"{http.request.scheme}"}
		// X-Forwarded-Host: Original Host header - needed for virtual host routing
		setHeaders["X-Forwarded-Host"] = []string{"{http.request.host}"}
		// X-Forwarded-Port: Port the request arrived on. Not {http.request.port}, which is parsed from
		// the Host header and empty on default ports (80/443); an empty value makes Jetty upstreams
		// (e.g. Stirling PDF) reject the request with "400 Bad header value for X-Forwarded-Port".
		setHeaders["X-Forwarded-Port"] = []string{"{http.request.local.port}"}
	}

	// STEP 2: WebSocket upgrades need no headers here. Caddy's reverse_proxy
	// forwards Upgrade/Connection natively when the client sends them; setting
	// them from placeholders emitted empty headers on ordinary requests, which
	// Jetty-based upstreams (e.g. Stirling PDF) rejected as invalid h2c upgrades.

	// STEP 3: Application-specific headers
	// These do NOT duplicate standard headers (they were added above if enabled)
	switch application {
	case "plex":
		// Pass-through Plex-specific headers for improved compatibility
		setHeaders["X-Plex-Client-Identifier"] = []string{"{http.request.header.X-Plex-Client-Identifier}"}
		setHeaders["X-Plex-Device"] = []string{"{http.request.header.X-Plex-Device}"}
		setHeaders["X-Plex-Device-Name"] = []string{"{http.request.header.X-Plex-Device-Name}"}
		setHeaders["X-Plex-Platform"] = []string{"{http.request.header.X-Plex-Platform}"}
		setHeaders["X-Plex-Platform-Version"] = []string{"{http.request.header.X-Plex-Platform-Version}"}
		setHeaders["X-Plex-Product"] = []string{"{http.request.header.X-Plex-Product}"}
		setHeaders["X-Plex-Token"] = []string{"{http.request.header.X-Plex-Token}"}
		setHeaders["X-Plex-Version"] = []string{"{http.request.header.X-Plex-Version}"}
		// Note: X-Real-IP and X-Forwarded-Host already set above if enableStandardHeaders=true
		// If enableStandardHeaders=false, maintain backward compatibility by setting them here
		if !enableStandardHeaders {
			setHeaders["X-Real-IP"] = []string{"{http.vars.client_ip}"}
			setHeaders["X-Forwarded-Host"] = []string{"{http.request.host}"}
		}
	case "jellyfin", "emby", "homeassistant", "nextcloud", "vaultwarden":
		// Note: X-Real-IP and X-Forwarded-Host already set above if enableStandardHeaders=true
		// If enableStandardHeaders=false, maintain backward compatibility by setting them here
		if !enableStandardHeaders {
			setHeaders["X-Real-IP"] = []string{"{http.vars.client_ip}"}
			setHeaders["X-Forwarded-Host"] = []string{"{http.request.host}"}
		}
	}

	// Only add headers config if we have headers to set
	if len(setHeaders) > 0 {
		requestHeaders["set"] = setHeaders
		headers["request"] = requestHeaders
		h["headers"] = headers
	}

	return h
}

// HeaderHandlers creates the handlers that set HTTP response headers: a
// non-deferred "set" immediately followed by a deferred "set" with the same
// values. Both are required:
//   - Deferred ops run at WriteHeader time, after reverse_proxy has copied the
//     upstream response headers, so "set" replaces (rather than sits beside)
//     an upstream copy, giving exactly one value on proxied responses. A
//     non-deferred set alone runs first and reverse_proxy then appends the
//     upstream value, yielding duplicates.
//   - Caddy-generated error responses (e.g. 502 when the upstream is down) are
//     written via the original ResponseWriter, so deferred ops never run for
//     them. The non-deferred set covers that path.
//
// Headers absent from the map are untouched and pass through.
func HeaderHandlers(headers map[string][]string) []Handler {
	return []Handler{
		{
			"handler":  "headers",
			"response": map[string]any{"set": headers},
		},
		{
			"handler": "headers",
			"response": map[string]any{
				"set":      headers,
				"deferred": true,
			},
		},
	}
}

// RedirectHandler creates a static_response handler that issues an HTTP
// redirect to targetURL with the given status code. targetURL may contain
// the {http.request.uri} placeholder when the caller wants to preserve the
// incoming path/query string. Note: unlike HeaderHandlers' response.set
// shape, static_response's "headers" field is a flat map applied directly
// on the handler — see https://caddyserver.com/docs/json/apps/http/handlers/static_response/.
func RedirectHandler(targetURL string, statusCode int) Handler {
	return Handler{
		"handler":     "static_response",
		"status_code": statusCode,
		"headers": map[string]any{
			"Location": []string{targetURL},
		},
	}
}

// BlockExploitsHandler creates a handler that blocks common exploits.
// This uses Caddy's request matchers to block malicious patterns.
func BlockExploitsHandler() Handler {
	return Handler{
		"handler": "vars",
		// Placeholder for future exploit blocking logic
		// Can be extended with specific matchers for SQL injection, XSS, etc.
	}
}

// RewriteHandler creates a rewrite handler.
func RewriteHandler(uri string) Handler {
	return Handler{
		"handler": "rewrite",
		"uri":     uri,
	}
}

// FileServerHandler creates a file_server handler.
func FileServerHandler(root string) Handler {
	return Handler{
		"handler": "file_server",
		"root":    root,
	}
}

// TLSApp configures the TLS app for certificate management.
type TLSApp struct {
	Automation   *AutomationConfig   `json:"automation,omitempty"`
	Certificates *CertificatesConfig `json:"certificates,omitempty"`
}

// CertificatesConfig configures manual certificate loading.
type CertificatesConfig struct {
	LoadPEM []LoadPEMConfig `json:"load_pem,omitempty"`
}

// LoadPEMConfig defines a PEM-loaded certificate.
type LoadPEMConfig struct {
	Certificate string   `json:"certificate"`
	Key         string   `json:"key"`
	Tags        []string `json:"tags,omitempty"`
}

// AutomationConfig controls certificate automation.
type AutomationConfig struct {
	Policies []*AutomationPolicy `json:"policies,omitempty"`
}

// AutomationPolicy defines certificate management for specific domains.
type AutomationPolicy struct {
	Subjects   []string `json:"subjects,omitempty"`
	IssuersRaw []any    `json:"issuers,omitempty"`
}

// DNSChallengeConfig configures DNS-01 challenge settings
type DNSChallengeConfig struct {
	Provider           map[string]any `json:"provider"`
	PropagationTimeout int64          `json:"propagation_timeout,omitempty"` // nanoseconds
	Resolvers          []string       `json:"resolvers,omitempty"`
}

// ChallengesConfig configures ACME challenge types
type ChallengesConfig struct {
	DNS *DNSChallengeConfig `json:"dns,omitempty"`
}
