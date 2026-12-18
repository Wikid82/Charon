package services

import (
	"encoding/json"
	"fmt"
	"net/url"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	notify "github.com/styxworks/hermes"
	"github.com/styxworks/hermes/providers/webhook"

	"github.com/styxworks/charon/backend/internal/models"
)

// pingletProviderType is the provider type name Pinglet is registered under in Hermes.
const pingletProviderType = "pinglet"

// pingletDefaultBaseURL is the Pinglet server used when a provider sets no base URL.
const pingletDefaultBaseURL = "https://pinglet.dev"

// pingletNamespaceMaxLength is Charon's own cap on namespaces. Pinglet publishes no limit.
const pingletNamespaceMaxLength = 128

// pingletAPIKeyMaxLength caps the length of a stored Pinglet API key.
const pingletAPIKeyMaxLength = 256

// pingletNamespacePattern mirrors the namespace rule of Hermes providers/pinglet v0.5.0 (validateNamespace).
// "." and ".." are rejected separately.
var pingletNamespacePattern = regexp.MustCompile(`^[A-Za-z0-9._~-]+$`)

// pingletTopicPattern mirrors topicPattern in Hermes providers/pinglet v0.5.0. It also caps the topic at 32 characters.
var pingletTopicPattern = regexp.MustCompile(`^[a-z0-9]([a-z0-9_-]{0,30}[a-z0-9])?$`)

// pingletPriorities and pingletLevels mirror the Hermes v0.5.0 enums. Configured values are matched
// case-insensitively after lower-casing; template-supplied values are matched exactly.
var (
	pingletPriorities = map[string]bool{"silent": true, "normal": true, "urgent": true}
	pingletLevels     = map[string]bool{"info": true, "success": true, "warning": true, "error": true}
)

// validatePingletBaseURLFunc is a test hook for the network part of base URL validation (DNS resolution
// and private or loopback blocking). Production uses notifyURLValidator, the same check the transport
// wrapper applies at dispatch. Unit tests replace it so that they never touch DNS.
var validatePingletBaseURLFunc = func(rawURL string, allowHTTP bool) error {
	_, err := notifyURLValidator(rawURL, allowHTTP)
	return err
}

// pingletServiceConfig is the JSON stored in NotificationProvider.ServiceConfig for a Pinglet provider.
// It is always built on the server from validated settings; client JSON is never stored as-is.
type pingletServiceConfig struct {
	Namespace string `json:"namespace"`
	Topic     string `json:"topic"`
	BaseURL   string `json:"base_url,omitempty"`
	Priority  string `json:"priority,omitempty"` // "", silent, normal or urgent (stored lower-case)
	Level     string `json:"level,omitempty"`    // "", info, success, warning or error (stored lower-case)
}

// normalizePingletSettings validates the typed settings from a request and returns the form to store.
// Each returned error is a *ProviderValidationError naming the offending pinglet field.
func normalizePingletSettings(settings *models.PingletSettings, allowHTTP bool) (pingletServiceConfig, error) {
	if settings == nil {
		return pingletServiceConfig{}, &ProviderValidationError{Field: "pinglet", Message: "Pinglet settings are required"}
	}

	namespace := strings.TrimSpace(settings.Namespace)
	if !validPingletNamespace(namespace) {
		return pingletServiceConfig{}, &ProviderValidationError{
			Field:   "pinglet.namespace",
			Message: "Namespace must be 1-128 characters of letters, digits, '.', '_', '~' or '-', and not '.' or '..'",
		}
	}

	topic := strings.TrimSpace(settings.Topic)
	if !pingletTopicPattern.MatchString(topic) {
		return pingletServiceConfig{}, &ProviderValidationError{
			Field:   "pinglet.topic",
			Message: "Topic must be 1-32 characters of a-z, 0-9, '-' or '_', starting and ending with a letter or digit",
		}
	}

	priority, ok := normalizePingletEnum(settings.Priority, pingletPriorities)
	if !ok {
		return pingletServiceConfig{}, &ProviderValidationError{Field: "pinglet.priority", Message: "Priority must be silent, normal or urgent"}
	}

	level, ok := normalizePingletEnum(settings.Level, pingletLevels)
	if !ok {
		return pingletServiceConfig{}, &ProviderValidationError{Field: "pinglet.level", Message: "Level must be info, success, warning or error"}
	}

	baseURL, err := normalizePingletBaseURL(settings.BaseURL, allowHTTP)
	if err != nil {
		return pingletServiceConfig{}, err
	}

	return pingletServiceConfig{
		Namespace: namespace,
		Topic:     topic,
		BaseURL:   baseURL,
		Priority:  priority,
		Level:     level,
	}, nil
}

func validPingletNamespace(namespace string) bool {
	return len(namespace) <= pingletNamespaceMaxLength &&
		namespace != "." && namespace != ".." &&
		pingletNamespacePattern.MatchString(namespace)
}

// normalizePingletEnum lower-cases and trims a configured value. An empty value means "not set" and is valid.
func normalizePingletEnum(value string, allowed map[string]bool) (string, bool) {
	normalized := strings.ToLower(strings.TrimSpace(value))
	if normalized == "" || allowed[normalized] {
		return normalized, true
	}
	return "", false
}

// normalizePingletBaseURL runs the structural checks first and the network check second. It returns
// the base URL without a trailing slash, or "" when the default server applies.
func normalizePingletBaseURL(raw string, allowHTTP bool) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", nil
	}

	parsed, err := url.Parse(trimmed)
	scheme := ""
	if err == nil {
		scheme = strings.ToLower(parsed.Scheme)
	}
	structurallyValid := err == nil &&
		parsed.Host != "" &&
		parsed.User == nil &&
		parsed.RawQuery == "" && !parsed.ForceQuery &&
		parsed.Fragment == "" && !strings.Contains(trimmed, "#") &&
		(scheme == "https" || (scheme == "http" && allowHTTP))
	if !structurallyValid {
		return "", &ProviderValidationError{
			Field:   "pinglet.base_url",
			Message: "Server URL must be an HTTPS address with a host and no username, query or fragment",
		}
	}

	normalized := strings.TrimRight(trimmed, "/")
	if err := validatePingletBaseURLFunc(normalized, allowHTTP); err != nil {
		return "", &ProviderValidationError{
			Field:   "pinglet.base_url",
			Message: "Server URL could not be resolved or is not allowed",
			Err:     err,
		}
	}
	return normalized, nil
}

// pingletBaseURL returns the server a stored config sends to.
func pingletBaseURL(cfg pingletServiceConfig) string {
	if cfg.BaseURL == "" {
		return pingletDefaultBaseURL
	}
	return cfg.BaseURL
}

// pingletDisplayURL derives the read-only url column value. Dispatch never reads it.
func pingletDisplayURL(cfg pingletServiceConfig) string {
	return pingletBaseURL(cfg) + "/" + url.PathEscape(cfg.Namespace) + "/" + url.PathEscape(cfg.Topic)
}

// pingletEffectiveHost returns the lower-cased host (with port) that a config sends to. Changing it
// requires the API key to be entered again.
func pingletEffectiveHost(cfg pingletServiceConfig) string {
	parsed, err := url.Parse(pingletBaseURL(cfg))
	if err != nil {
		return ""
	}
	return strings.ToLower(parsed.Host)
}

// parsePingletServiceConfig decodes a stored config. It fails closed on empty or invalid JSON.
func parsePingletServiceConfig(raw string) (pingletServiceConfig, error) {
	if strings.TrimSpace(raw) == "" {
		return pingletServiceConfig{}, fmt.Errorf("pinglet service config is empty")
	}
	var cfg pingletServiceConfig
	if err := json.Unmarshal([]byte(raw), &cfg); err != nil {
		return pingletServiceConfig{}, fmt.Errorf("parse pinglet service config: %w", err)
	}
	return cfg, nil
}

// PingletSettingsView returns the client view of a stored Pinglet service config, or nil when it cannot be read.
func PingletSettingsView(serviceConfig string) *models.PingletSettings {
	cfg, err := parsePingletServiceConfig(serviceConfig)
	if err != nil {
		return nil
	}
	return &models.PingletSettings{
		Namespace: cfg.Namespace,
		Topic:     cfg.Topic,
		BaseURL:   cfg.BaseURL,
		Priority:  cfg.Priority,
		Level:     cfg.Level,
	}
}

// validatePingletAPIKey checks the publish key. The key is required, at most 256 characters, and has
// no whitespace or control characters. Its format is not checked, because Pinglet does not publish one.
func validatePingletAPIKey(key string) error {
	if strings.TrimSpace(key) == "" {
		return &ProviderValidationError{Field: "token", Message: "API key is required"}
	}
	if utf8.RuneCountInString(key) > pingletAPIKeyMaxLength {
		return &ProviderValidationError{Field: "token", Message: "API key must be 256 characters or fewer"}
	}
	for _, r := range key {
		if unicode.IsSpace(r) || unicode.IsControl(r) {
			return &ProviderValidationError{Field: "token", Message: "API key must not contain spaces or control characters"}
		}
	}
	return nil
}

// validatePingletPayload checks a rendered custom template the way Hermes Send does: it must be a JSON
// object with a non-empty string message (or body), and any priority or level must be an exact allowed
// value. Rejecting it on save keeps a bad template from failing every dispatch.
func validatePingletPayload(rendered string) error {
	_, err := parsePingletPayload(rendered)
	return err
}

// parsePingletPayload decodes a rendered template and applies the checks in validatePingletPayload.
func parsePingletPayload(rendered string) (map[string]any, error) {
	var payload map[string]any
	if err := json.Unmarshal([]byte(rendered), &payload); err != nil || payload == nil {
		return nil, &ProviderValidationError{Field: "config", Message: "Custom template must render a JSON object"}
	}
	if !hasNonEmptyStringField(payload, "message") && !hasNonEmptyStringField(payload, "body") {
		return nil, &ProviderValidationError{Field: "config", Message: "Custom template must render a non-empty message field"}
	}
	if !pingletPayloadEnumValid(payload, "priority", pingletPriorities) {
		return nil, &ProviderValidationError{Field: "config", Message: "Custom template priority must be silent, normal or urgent"}
	}
	if !pingletPayloadEnumValid(payload, "level", pingletLevels) {
		return nil, &ProviderValidationError{Field: "config", Message: "Custom template level must be info, success, warning or error"}
	}
	return payload, nil
}

// pingletMessageData turns the legacy host extras into the flat data Pinglet's "data" accepts. Only
// scalar values are kept, and Services is joined into one ", "-separated string. It returns nil when
// nothing is left, so Hermes omits "data".
func pingletMessageData(data map[string]any) map[string]any {
	out := make(map[string]any)
	for key, value := range data {
		if key == "Services" {
			if joined := joinPingletServices(value); joined != "" {
				out[key] = joined
			}
			continue
		}
		if isPingletScalar(value) {
			out[key] = value
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// joinPingletServices joins the scalar entries of a service list. Any other value yields "".
func joinPingletServices(value any) string {
	var entries []any
	switch list := value.(type) {
	case []string:
		for _, s := range list {
			entries = append(entries, s)
		}
	case []any:
		entries = list
	}

	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		if isPingletScalar(entry) {
			if name := fmt.Sprint(entry); name != "" {
				names = append(names, name)
			}
		}
	}
	return strings.Join(names, ", ")
}

// isPingletScalar reports whether a value is one of the JSON scalar kinds Pinglet's data accepts.
func isPingletScalar(value any) bool {
	switch value.(type) {
	case string, bool, int, int32, int64, float32, float64:
		return true
	}
	return false
}

// Local copies of the built-in templates of Hermes providers/pinglet v0.5.0. They exist only for
// preview, and go away once Hermes exports a preview helper (finding F5).
const (
	pingletPreviewMinimalTemplate  = `{"message": {{toJSON .Message}}{{if .Title}}, "title": {{toJSON .Title}}{{end}}}`
	pingletPreviewDetailedTemplate = `{"message": {{toJSON .Message}}{{if .Title}}, "title": {{toJSON .Title}}{{end}}{{if .Data}}, "data": {{toJSON .Data}}{{end}}}`
)

// pingletPreviewTemplate selects the template the way Hermes SelectTemplate does: the built-in named by
// Template, otherwise the custom template when one is set, otherwise minimal.
func pingletPreviewTemplate(p models.NotificationProvider) string {
	switch strings.ToLower(strings.TrimSpace(p.Template)) {
	case "minimal":
		return pingletPreviewMinimalTemplate
	case "detailed":
		return pingletPreviewDetailedTemplate
	}
	if p.Config != "" {
		return p.Config
	}
	return pingletPreviewMinimalTemplate
}

// renderPingletPreview renders the payload the Hermes sender would POST for an unsaved form. The defaults
// come from the request's pinglet settings (p.Pinglet), never from the stored ServiceConfig.
func renderPingletPreview(p models.NotificationProvider, data map[string]any) (resp string, parsed any, err error) {
	msg := notify.Message{
		Title:     previewStringField(data, "Title"),
		Body:      previewStringField(data, "Message"),
		EventType: previewStringField(data, "EventType"),
		Data:      notifyMessageDataFor(pingletProviderType, data),
	}
	rendered, _, err := webhook.RenderPreview(pingletPreviewTemplate(p), msg)
	if err != nil {
		return "", nil, fmt.Errorf("render pinglet preview: %w", err)
	}

	payload, err := parsePingletPayload(rendered)
	if err != nil {
		return "", nil, err
	}
	if defaultsErr := applyPingletDefaults(payload, p.Pinglet); defaultsErr != nil {
		return "", nil, defaultsErr
	}

	body, err := json.Marshal(payload)
	if err != nil {
		return "", nil, fmt.Errorf("marshal pinglet preview: %w", err)
	}
	return string(body), payload, nil
}

// applyPingletDefaults adds the configured priority and level when the payload does not set them, as Hermes
// does. Configured values are lower-cased first, and an unsupported value is an error.
func applyPingletDefaults(payload map[string]any, settings *models.PingletSettings) error {
	if settings == nil {
		return nil
	}
	priority, ok := normalizePingletEnum(settings.Priority, pingletPriorities)
	if !ok {
		return &ProviderValidationError{Field: "pinglet.priority", Message: "Priority must be silent, normal or urgent"}
	}
	level, ok := normalizePingletEnum(settings.Level, pingletLevels)
	if !ok {
		return &ProviderValidationError{Field: "pinglet.level", Message: "Level must be info, success, warning or error"}
	}

	if _, set := payload["priority"]; !set && priority != "" {
		payload["priority"] = priority
	}
	if _, set := payload["level"]; !set && level != "" {
		payload["level"] = level
	}
	return nil
}

// previewStringField reads a string value from a preview payload, or "" when it is absent.
func previewStringField(data map[string]any, key string) string {
	s, _ := data[key].(string)
	return s
}

func hasNonEmptyStringField(payload map[string]any, key string) bool {
	s, ok := payload[key].(string)
	return ok && s != ""
}

// pingletPayloadEnumValid reports whether key is absent, or is a string exactly equal to an allowed value.
func pingletPayloadEnumValid(payload map[string]any, key string, allowed map[string]bool) bool {
	raw, present := payload[key]
	if !present {
		return true
	}
	s, isString := raw.(string)
	return isString && allowed[s]
}

// storePingletSettings writes the server-built config and the derived display URL onto provider.
func storePingletSettings(provider *models.NotificationProvider, cfg pingletServiceConfig) error {
	raw, err := json.Marshal(cfg)
	if err != nil {
		return fmt.Errorf("encode pinglet service config: %w", err)
	}
	provider.ServiceConfig = string(raw)
	provider.URL = pingletDisplayURL(cfg)
	return nil
}

// preparePingletUpdate validates Pinglet settings on update and stores the server-built config. A stored
// key is never sent to a different server: changing the effective host, or having no readable stored
// config to compare against, requires a replacement key.
func preparePingletUpdate(provider *models.NotificationProvider, existing models.NotificationProvider, replaceCredential bool, credential string) error {
	cfg, err := normalizePingletSettings(provider.Pinglet, resolveNotifyAllowHTTP())
	if err != nil {
		return err
	}

	if replaceCredential {
		if err := validatePingletAPIKey(credential); err != nil {
			return err
		}
	} else {
		storedCfg, parseErr := parsePingletServiceConfig(existing.ServiceConfig)
		if parseErr != nil || pingletEffectiveHost(storedCfg) != pingletEffectiveHost(cfg) {
			return &ProviderValidationError{Field: "token", Message: "Enter the API key again when changing the server URL"}
		}
	}

	return storePingletSettings(provider, cfg)
}
