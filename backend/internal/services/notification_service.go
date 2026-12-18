package services

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	neturl "net/url"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"text/template"
	"time"

	notify "github.com/styxworks/hermes"
	"github.com/styxworks/hermes/providers/email"
	"github.com/styxworks/hermes/providers/webhook"
	"github.com/styxworks/hermes/transport"

	"github.com/styxworks/charon/backend/internal/crypto"
	"github.com/styxworks/charon/backend/internal/logger"

	"github.com/styxworks/charon/backend/internal/models"
	"github.com/styxworks/charon/backend/internal/util"
	"gorm.io/gorm"
)

// notificationSendTimeout bounds one send: one provider, or one Web Push subscription.
// It is held in an atomic so tests can shorten it while sends from earlier tests may still be reading it.
var notificationSendTimeout = newAtomicDuration(60 * time.Second)

// webPushFanOutTimeout bounds one Web Push provider's sends to all of its subscriptions.
// It is held in an atomic so tests can shorten it while sends from earlier tests may still be reading it.
var webPushFanOutTimeout = newAtomicDuration(3 * time.Minute)

// atomicDuration is a time.Duration readable and writable from concurrent goroutines.
type atomicDuration struct {
	v atomic.Int64
}

func newAtomicDuration(d time.Duration) *atomicDuration {
	ad := &atomicDuration{}
	ad.Store(d)
	return ad
}

// Load returns the current duration.
func (ad *atomicDuration) Load() time.Duration {
	return time.Duration(ad.v.Load())
}

// Store replaces the current duration.
func (ad *atomicDuration) Store(d time.Duration) {
	ad.v.Store(int64(d))
}

type NotificationService struct {
	DB                 *gorm.DB
	notifyWrapper      *transport.Wrapper
	mailService        MailServiceInterface
	telegramAPIBaseURL string
	pushoverAPIBaseURL string
	validateSlackURL   func(string) error
	// secrets seals and opens stored credentials. Nil when no encryption key is configured.
	secrets crypto.VersionedCipher
	// lifetime is the application context. When it ends, every send in flight stops. Nil means
	// sends stop only at their own time limit.
	lifetime context.Context
}

// NotificationServiceOption configures a NotificationService at construction time.
type NotificationServiceOption func(*NotificationService)

// WithLifetime sets the context whose end stops every send in flight (Charon shutting down).
// Sends started by SendExternal do not stop when the request that started them ends.
func WithLifetime(ctx context.Context) NotificationServiceOption {
	return func(s *NotificationService) {
		s.lifetime = ctx
	}
}

// WithSecretCipher sets the cipher used for stored notification credentials. Without it
// credentials are kept as entered.
func WithSecretCipher(c crypto.VersionedCipher) NotificationServiceOption {
	return func(s *NotificationService) {
		s.secrets = c
	}
}

// WithSlackURLValidator overrides the Slack webhook URL validator. Intended for use
// in tests that need to bypass real URL validation without mutating shared state.
func WithSlackURLValidator(fn func(string) error) NotificationServiceOption {
	return func(s *NotificationService) {
		s.validateSlackURL = fn
	}
}

// WithNotifyTransportWrapper overrides the *transport.Wrapper used to
// dispatch notifications through the extracted notify module's provider
// packages (buildNotifySender, notify_provider_adapter.go). Intended for
// tests that need to intercept outbound requests (e.g. a fake
// http.RoundTripper) without hitting a real network destination —
// production code always uses the wrapper built by NewNotifyTransportWrapper.
func WithNotifyTransportWrapper(w *transport.Wrapper) NotificationServiceOption {
	return func(s *NotificationService) {
		s.notifyWrapper = w
	}
}

func NewNotificationService(db *gorm.DB, mailService MailServiceInterface, opts ...NotificationServiceOption) *NotificationService {
	s := &NotificationService{
		DB:                 db,
		notifyWrapper:      NewNotifyTransportWrapper(),
		mailService:        mailService,
		telegramAPIBaseURL: "https://api.telegram.org",
		pushoverAPIBaseURL: "https://api.pushover.net",
		validateSlackURL:   validateSlackWebhookURL,
	}
	for _, opt := range opts {
		opt(s)
	}
	return s
}

var allowedDiscordWebhookHosts = map[string]struct{}{
	"discord.com":        {},
	"canary.discord.com": {},
}

var slackWebhookRegex = regexp.MustCompile(`^https://hooks\.slack\.com/services/T[A-Za-z0-9_-]+/B[A-Za-z0-9_-]+/[A-Za-z0-9_-]+$`)

func validateSlackWebhookURL(rawURL string) error {
	if !slackWebhookRegex.MatchString(rawURL) {
		return fmt.Errorf("invalid Slack webhook URL: must match https://hooks.slack.com/services/T.../B.../xxx")
	}
	return nil
}

func validateDiscordWebhookURL(rawURL string) error {
	parsedURL, err := neturl.Parse(rawURL)
	if err != nil {
		return fmt.Errorf("invalid Discord webhook URL: failed to parse URL; use the HTTPS webhook URL provided by Discord")
	}

	if strings.EqualFold(parsedURL.Scheme, "discord") {
		return nil
	}

	if !strings.EqualFold(parsedURL.Scheme, "https") {
		return fmt.Errorf("invalid Discord webhook URL: URL must use HTTPS and the hostname URL provided by Discord")
	}

	hostname := strings.ToLower(parsedURL.Hostname())
	if hostname == "" {
		return fmt.Errorf("invalid Discord webhook URL: missing hostname; use the HTTPS webhook URL provided by Discord")
	}

	if net.ParseIP(hostname) != nil {
		return fmt.Errorf("invalid Discord webhook URL: IP address hosts are not allowed; use the hostname URL provided by Discord (discord.com or canary.discord.com)")
	}

	if _, ok := allowedDiscordWebhookHosts[hostname]; !ok {
		return fmt.Errorf("invalid Discord webhook URL: host must be discord.com or canary.discord.com; use the hostname URL provided by Discord")
	}

	return nil
}

func validateDiscordProviderURL(providerType, rawURL string) error {
	if !strings.EqualFold(providerType, "discord") {
		return nil
	}

	return validateDiscordWebhookURL(rawURL)
}

// supportsJSONTemplates returns true if the provider type can use JSON templates.
// The legacy "generic" alias is accepted here only (see legacyJSONTemplateAliases).
func supportsJSONTemplates(providerType string) bool {
	spec, _ := lookupProviderType(providerType)
	return spec.JSONTemplates || legacyJSONTemplateAliases[normalizeProviderType(providerType)]
}

func isSupportedNotificationProviderType(providerType string) bool {
	_, ok := lookupProviderType(providerType)
	return ok
}

// IsSupportedNotificationProviderType reports whether Charon can send to the
// provider type. It is the single allowlist shared by the provider endpoints.
func IsSupportedNotificationProviderType(providerType string) bool {
	return isSupportedNotificationProviderType(providerType)
}

func (s *NotificationService) isDispatchEnabled(providerType string) bool {
	spec, ok := lookupProviderType(providerType)
	if !ok {
		return false
	}
	if spec.FlagKey == "" {
		return true
	}
	return s.getFeatureFlagValue(spec.FlagKey, spec.FlagDefault)
}

// providerBoxTicked reports whether the provider's notification box for eventType is ticked. Unknown event
// types are never ticked.
func providerBoxTicked(p models.NotificationProvider, eventType string) bool {
	switch eventType {
	case "proxy_host":
		return p.NotifyProxyHosts
	case "remote_server":
		return p.NotifyRemoteServers
	case "domain":
		return p.NotifyDomains
	case "cert", "cert_expiry":
		return p.NotifyCerts
	case "uptime":
		return p.NotifyUptime
	case NotificationEventSecurityWAF:
		return p.NotifySecurityWAFBlocks
	case NotificationEventSecurityACL:
		return p.NotifySecurityACLDenies
	case NotificationEventSecurityRateLimit:
		return p.NotifySecurityRateLimitHits
	case NotificationEventSecurityCrowdSec:
		return p.NotifySecurityCrowdSecDecisions
	case "test":
		return true
	default:
		return false
	}
}

// providerReceives reports whether a provider is sent a notification of eventType: its type is supported and
// sending to that type is switched on, and its box for eventType is ticked. Callers select enabled providers.
// SendExternal and SecurityEventSubscriptions both decide with this helper, so they cannot disagree.
func (s *NotificationService) providerReceives(p models.NotificationProvider, eventType string) bool {
	if !isSupportedNotificationProviderType(p.Type) || !providerBoxTicked(p, eventType) {
		return false
	}
	return s.isDispatchEnabled(p.Type)
}

func (s *NotificationService) getFeatureFlagValue(key string, fallback bool) bool {
	var setting models.Setting
	err := s.DB.Where("key = ?", key).First(&setting).Error
	if err != nil {
		return fallback
	}

	v := strings.ToLower(strings.TrimSpace(setting.Value))
	return v == "1" || v == "true" || v == "yes"
}

// Internal Notifications (DB)

func (s *NotificationService) Create(nType models.NotificationType, title, message string) (*models.Notification, error) {
	notification := &models.Notification{
		Type:    nType,
		Title:   title,
		Message: message,
		Read:    false,
	}
	result := s.DB.Create(notification)
	return notification, result.Error
}

func (s *NotificationService) List(unreadOnly bool) ([]models.Notification, error) {
	var notifList []models.Notification
	query := s.DB.Order("created_at desc")
	if unreadOnly {
		query = query.Where("read = ?", false)
	}
	result := query.Find(&notifList)
	return notifList, result.Error
}

func (s *NotificationService) MarkAsRead(id string) error {
	return s.DB.Model(&models.Notification{}).Where("id = ?", id).Update("read", true).Error
}

func (s *NotificationService) MarkAllAsRead() error {
	return s.DB.Model(&models.Notification{}).Where("read = ?", false).Update("read", true).Error
}

// External Notifications (Custom Webhooks)

// detachedSendBase returns the base context for the sends one SendExternal call starts. It keeps the
// values of ctx but not its cancellation, and it ends when the service lifetime ends. release must be
// called once those sends have finished; it drops the lifetime registration and cancels the base.
func (s *NotificationService) detachedSendBase(ctx context.Context) (base context.Context, release func()) {
	base, cancel := context.WithCancel(context.WithoutCancel(ctx))
	var stop func() bool
	if s.lifetime != nil {
		stop = context.AfterFunc(s.lifetime, cancel)
	}
	return base, func() {
		if stop != nil {
			stop()
		}
		cancel()
	}
}

// sendContext returns the context for one send. It keeps the values and cancellation of base and ends
// after notificationSendTimeout.
func sendContext(base context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(base, notificationSendTimeout.Load())
}

// SendExternal sends a notification to every enabled provider that subscribes to eventType. Sends run in
// the background. Each one finishes, reaches its time limit, or stops when Charon shuts down; ending ctx
// does not stop them.
func (s *NotificationService) SendExternal(ctx context.Context, eventType, title, message string, data map[string]any) {
	var providers []models.NotificationProvider
	if err := s.DB.Where("enabled = ?", true).Find(&providers).Error; err != nil {
		logger.Log().WithError(err).Error("Failed to fetch notification providers")
		return
	}

	// Prepare data for templates
	if data == nil {
		data = make(map[string]any)
	}
	data["Title"] = title
	data["Message"] = message
	data["Time"] = time.Now().Format(time.RFC3339)
	data["EventType"] = eventType

	base, release := s.detachedSendBase(ctx)
	var sends sync.WaitGroup
	// Release the base once every send started below has finished. Runs even when no send was started.
	defer func() {
		go func() {
			sends.Wait()
			release()
		}()
	}()
	goSend := func(send func()) {
		sends.Add(1)
		go func() {
			defer sends.Done()
			send()
		}()
	}

	for _, provider := range providers {
		if !s.providerReceives(provider, eventType) {
			continue
		}
		if strings.ToLower(strings.TrimSpace(provider.Type)) == "email" {
			goSend(func() { s.dispatchEmailViaNotify(base, provider, eventType, title, message) })
			continue
		}
		if strings.ToLower(strings.TrimSpace(provider.Type)) == "webpush" {
			goSend(func() { s.dispatchWebPushViaNotify(base, provider, eventType, title, message, data) })
			continue
		}
		goSend(func() {
			if !supportsJSONTemplates(provider.Type) {
				logger.Log().WithField("provider", util.SanitizeForLog(provider.Name)).WithField("type", provider.Type).Warn("Provider type is not supported by notify-only runtime")
				return
			}
			s.dispatchViaNotify(base, provider, eventType, title, message, data)
		})
	}
}

// notifyMessageDataFromLegacyFlatMap extracts the host/service extras that
// legacyDetailedTemplate (notify_provider_adapter.go) reads via
// {{index .Data "HostName"}}/{{index .Data "HostIP"}}/
// {{index .Data "ServiceCount"}}/{{index .Data "Services"}} from the flat
// data map SendExternal callers (e.g. uptime_service.go's
// sendHostDownNotification) pass in, so a provider configured with the old
// "detailed" template keeps rendering the same host/IP/service-count/
// services values after cutover to the extracted notify module. Reading a
// missing key from a nil or incomplete map yields nil (renders as JSON
// null), matching the old flat-map template's behavior for callers that
// don't supply these optional fields (e.g. proxy_host/domain/cert/
// remote_server events).
func notifyMessageDataFromLegacyFlatMap(data map[string]any) map[string]any {
	return map[string]any{
		"HostName":     data["HostName"],
		"HostIP":       data["HostIP"],
		"ServiceCount": data["ServiceCount"],
		"Services":     data["Services"],
	}
}

// notifyMessageDataFor returns the notify.Message Data for a provider type. Pinglet's data takes flat
// scalars only, so it gets pingletMessageData. Every other type keeps the legacy four-key shape.
func notifyMessageDataFor(providerType string, data map[string]any) map[string]any {
	legacy := notifyMessageDataFromLegacyFlatMap(data)
	if normalizeProviderType(providerType) == pingletProviderType {
		return pingletMessageData(legacy)
	}
	return legacy
}

// dispatchViaNotify sends a notification through the extracted notify
// module (buildNotifySender, notify_provider_adapter.go). It builds
// a notify.Message from the caller-supplied source data
// (title/message/eventType plus the HostName/HostIP/ServiceCount/Services
// extras a caller may have supplied), then dispatches it through the
// provider-specific Sender, which routes through the shared
// *transport.Wrapper (s.notifyWrapper) — gaining that wrapper's
// retry/backoff behavior for every dispatch that goes through this path.
func (s *NotificationService) dispatchViaNotify(ctx context.Context, p models.NotificationProvider, eventType, title, message string, data map[string]any) {
	p, err := s.providerWithCredential(p)
	if err != nil {
		logger.Log().WithError(err).WithField("provider_id", p.ID).Warn("Stored notification credential could not be opened")
		return
	}
	sender, err := buildNotifySender(p, s.notifyWrapper)
	if err != nil {
		logger.Log().WithError(err).WithField("provider", util.SanitizeForLog(p.Name)).Error("Failed to build notify sender")
		return
	}

	msg := notify.Message{
		Title:     title,
		Body:      message,
		EventType: eventType,
		Data:      notifyMessageDataFor(p.Type, data),
	}

	sendCtx, cancel := sendContext(ctx)
	defer cancel()
	if err := sender.Send(sendCtx, msg); err != nil {
		logger.Log().WithError(err).WithField("provider", util.SanitizeForLog(p.Name)).Error("Failed to send notification via notify module")
	}
}

// dispatchEmailViaNotify sends an email notification through the extracted
// notify module's email package (NewNotifyEmailConfig, notify_email_adapter.go).
// It runs in a goroutine; all errors are logged rather than returned.
//
// Behavior note: a template-rendering failure still
// results in the notification being sent, using a manually built plain
// HTML body — see mailServiceTemplateRendererAdapter.Render's doc comment
// (notify_email_adapter.go) for where that fallback now lives. Only a real
// Mailer/SMTP transport failure (mailServiceMailerAdapter.Send) causes this
// function's error branch to fire.
func (s *NotificationService) dispatchEmailViaNotify(ctx context.Context, p models.NotificationProvider, eventType, title, message string) {
	if s.mailService == nil || !s.mailService.IsConfigured() {
		logger.Log().WithField("provider", util.SanitizeForLog(p.Name)).Warn("Email provider is not configured, skipping dispatch")
		return
	}

	recipients := parseEmailRecipients(p.URL)
	if len(recipients) == 0 {
		logger.Log().WithField("provider", util.SanitizeForLog(p.Name)).Warn("Email provider has no recipients configured")
		return
	}

	client := email.New(NewNotifyEmailConfig(s.mailService, recipients))

	msg := notify.Message{
		Title:     title,
		Body:      message,
		EventType: eventType,
	}

	sendCtx, cancel := sendContext(ctx)
	defer cancel()

	if err := client.Send(sendCtx, msg); err != nil {
		logger.Log().WithError(err).WithField("provider", util.SanitizeForLog(p.Name)).Error("Failed to send email notification")
	}
}

// parseEmailRecipients splits a NotificationProvider's comma-separated URL
// field into a trimmed, non-empty recipient list. Shared by
// dispatchEmailViaNotify and TestEmailProvider's notify-path counterpart.
func parseEmailRecipients(rawURL string) []string {
	rawRecipients := strings.Split(rawURL, ",")
	recipients := make([]string, 0, len(rawRecipients))
	for _, r := range rawRecipients {
		if trimmed := strings.TrimSpace(r); trimmed != "" {
			recipients = append(recipients, trimmed)
		}
	}
	return recipients
}

func emailTemplateForEventType(eventType string) string {
	switch strings.ToLower(strings.TrimSpace(eventType)) {
	case NotificationEventSecurityWAF, NotificationEventSecurityACL, NotificationEventSecurityRateLimit, NotificationEventSecurityCrowdSec:
		return "email_security_alert.html"
	case "cert", "cert_expiry":
		return "email_ssl_event.html"
	case "uptime":
		return "email_uptime_event.html"
	default:
		return "email_system_event.html"
	}
}

// validateDiscordProviderURLFunc is a test hook for Discord webhook URL validation.
// In tests, you can override this to bypass strict hostname checks for localhost testing.
var validateDiscordProviderURLFunc = validateDiscordProviderURL

func (s *NotificationService) TestProvider(provider models.NotificationProvider) error {
	providerType := strings.ToLower(strings.TrimSpace(provider.Type))
	if !isSupportedNotificationProviderType(providerType) {
		return fmt.Errorf("unsupported provider type: %s", providerType)
	}

	if err := validateDiscordProviderURLFunc(providerType, provider.URL); err != nil {
		return err
	}

	if !supportsJSONTemplates(providerType) {
		return fmt.Errorf("provider type %q does not support JSON templates", providerType)
	}

	return s.testProviderViaNotify(provider)
}

// testProviderViaNotify sends a test notification through the extracted
// notify module (buildNotifySender, notify_provider_adapter.go).
func (s *NotificationService) testProviderViaNotify(provider models.NotificationProvider) error {
	provider, err := s.providerWithCredential(provider)
	if err != nil {
		return err
	}
	sender, err := buildNotifySender(provider, s.notifyWrapper)
	if err != nil {
		return fmt.Errorf("build notify sender: %w", err)
	}

	msg := notify.Message{
		Title:     "Test Notification",
		Body:      "This is a test notification from Charon",
		EventType: "test",
	}
	return sender.Send(context.Background(), msg)
}

// TestEmailProvider sends a test email to the recipients configured in
// provider.URL, dispatched through the extracted notify module's email
// package (providers/email) the same way TestEmailProvider's real-dispatch
// counterpart (dispatchEmailViaNotify) is. It bypasses the JSON-template
// path used by TestProvider.
//
// This uses its own inline email.Config, rather than NewNotifyEmailConfig
// (notify_email_adapter.go), because the test-send subject prefix
// ("[Charon Test] ") and forced "email_system_event.html" template differ
// from NewNotifyEmailConfig's production values ("[Charon Alert] " and
// emailTemplateForEventType's event-type-based mapping) — matching the old
// TestEmailProvider's hardcoded subject/template exactly.
//
// Behavior note: see dispatchEmailViaNotify's comment — like that path,
// this still falls back to a manually built plain HTML body (via
// mailServiceTemplateRendererAdapter.Render) when template rendering fails,
// and still sends/succeeds. Only a real Mailer/SMTP transport failure
// causes this function to return an error.
func (s *NotificationService) TestEmailProvider(provider models.NotificationProvider) error {
	if s.mailService == nil || !s.mailService.IsConfigured() {
		return fmt.Errorf("email service is not configured; configure SMTP settings before testing email providers")
	}

	recipients := parseEmailRecipients(provider.URL)
	if len(recipients) == 0 {
		return fmt.Errorf("no recipients configured; add at least one recipient email address")
	}

	cfg := email.Config{
		Recipients:    recipients,
		SubjectPrefix: "[Charon Test] ",
		TemplateName: func(notify.Message) string {
			return "email_system_event.html"
		},
		Renderer: &mailServiceTemplateRendererAdapter{mailService: s.mailService},
		Mailer:   &mailServiceMailerAdapter{mailService: s.mailService},
	}
	client := email.New(cfg)

	msg := notify.Message{
		Title:     "Test Notification",
		Body:      "This is a test notification from Charon. If you received this email, your email notification provider is configured correctly.",
		EventType: "test",
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	return client.Send(ctx, msg)
}

// ListTemplates returns all external notification templates stored in the database.
func (s *NotificationService) ListTemplates() ([]models.NotificationTemplate, error) {
	var list []models.NotificationTemplate
	if err := s.DB.Order("created_at desc").Find(&list).Error; err != nil {
		return nil, err
	}
	return list, nil
}

// GetTemplate returns a single notification template by its ID.
func (s *NotificationService) GetTemplate(id string) (*models.NotificationTemplate, error) {
	var t models.NotificationTemplate
	if err := s.DB.Where("id = ?", id).First(&t).Error; err != nil {
		return nil, err
	}
	return &t, nil
}

// CreateTemplate stores a new notification template in the database.
func (s *NotificationService) CreateTemplate(t *models.NotificationTemplate) error {
	return s.DB.Create(t).Error
}

// UpdateTemplate saves updates to an existing notification template.
func (s *NotificationService) UpdateTemplate(t *models.NotificationTemplate) error {
	return s.DB.Save(t).Error
}

// DeleteTemplate removes a notification template by its ID.
func (s *NotificationService) DeleteTemplate(id string) error {
	return s.DB.Delete(&models.NotificationTemplate{}, "id = ?", id).Error
}

// RenderTemplate renders a provider template with provided data and returns
// the rendered JSON string and the parsed object for previewing/validation.
func (s *NotificationService) RenderTemplate(p models.NotificationProvider, data map[string]any) (resp string, parsed any, err error) {
	if normalizeProviderType(p.Type) == pingletProviderType {
		return renderPingletPreview(p, data)
	}

	// Built-in templates
	const minimalTemplate = `{"message": {{toJSON .Message}}, "title": {{toJSON .Title}}, "time": {{toJSON .Time}}, "event": {{toJSON .EventType}}}`
	const detailedTemplate = `{"title": {{toJSON .Title}}, "message": {{toJSON .Message}}, "time": {{toJSON .Time}}, "event": {{toJSON .EventType}}, "host": {{toJSON .HostName}}, "host_ip": {{toJSON .HostIP}}, "service_count": {{toJSON .ServiceCount}}, "services": {{toJSON .Services}}, "data": {{toJSON .}}}`

	tmplStr := p.Config
	switch strings.ToLower(strings.TrimSpace(p.Template)) {
	case "detailed":
		tmplStr = detailedTemplate
	case "minimal":
		tmplStr = minimalTemplate
	case "custom":
		if tmplStr == "" {
			tmplStr = minimalTemplate
		}
	default:
		if tmplStr == "" {
			tmplStr = minimalTemplate
		}
	}

	// Parse and execute template with helper funcs
	tmpl, err := template.New("webhook").Funcs(template.FuncMap{
		"toJSON": func(v any) string {
			b, _ := json.Marshal(v)
			return string(b)
		},
	}).Parse(tmplStr)
	if err != nil {
		return "", nil, fmt.Errorf("failed to parse webhook template: %w", err)
	}

	var body bytes.Buffer
	if err := tmpl.Execute(&body, data); err != nil {
		return "", nil, fmt.Errorf("failed to execute webhook template: %w", err)
	}

	// Validate produced JSON
	if err := json.Unmarshal(body.Bytes(), &parsed); err != nil {
		return body.String(), nil, fmt.Errorf("failed to parse rendered template: %w", err)
	}
	return body.String(), parsed, nil
}

// Provider Management

func (s *NotificationService) ListProviders() ([]models.NotificationProvider, error) {
	var providers []models.NotificationProvider
	result := s.DB.Find(&providers)
	return providers, result.Error
}

func (s *NotificationService) CreateProvider(provider *models.NotificationProvider) error {
	provider.Type = strings.ToLower(strings.TrimSpace(provider.Type))
	if !isSupportedNotificationProviderType(provider.Type) {
		return fmt.Errorf("unsupported provider type")
	}

	if err := validateDiscordProviderURLFunc(provider.Type, provider.URL); err != nil {
		return legacyProviderValidationError(err)
	}

	if provider.Type == "slack" {
		token := strings.TrimSpace(provider.Token)
		if token == "" {
			return fmt.Errorf("slack webhook URL is required")
		}
		if err := s.validateSlackURL(token); err != nil {
			return legacyProviderValidationError(err)
		}
	}

	if !ProviderTypeHasToken(provider.Type) {
		provider.Token = ""
	}

	if provider.Type == pingletProviderType {
		cfg, err := normalizePingletSettings(provider.Pinglet, resolveNotifyAllowHTTP())
		if err != nil {
			return err
		}
		if err := validatePingletAPIKey(provider.Token); err != nil {
			return err
		}
		if err := storePingletSettings(provider, cfg); err != nil {
			return err
		}
	}

	if err := validateCustomProviderTemplate(provider); err != nil {
		return err
	}
	if err := s.sealProviderToken(provider); err != nil {
		return err
	}
	return s.DB.Create(provider).Error
}

func (s *NotificationService) UpdateProvider(provider *models.NotificationProvider) error {
	// Fetch existing provider to check type
	var existing models.NotificationProvider
	if err := s.DB.Where("id = ?", provider.ID).First(&existing).Error; err != nil {
		return err
	}

	// Block type mutation for existing providers to avoid cross-provider token/schema confusion
	if strings.TrimSpace(provider.Type) != "" && provider.Type != existing.Type {
		return fmt.Errorf("cannot change provider type for existing providers")
	}
	provider.Type = existing.Type

	if !isSupportedNotificationProviderType(provider.Type) {
		return fmt.Errorf("unsupported provider type")
	}

	if err := validateDiscordProviderURLFunc(provider.Type, provider.URL); err != nil {
		return legacyProviderValidationError(err)
	}

	// The stored credential is kept when the request sends none; a type without a credential
	// clears it. Only a new credential is sealed and written.
	credential := provider.Token
	replaceCredential := true
	switch {
	case !ProviderTypeHasToken(provider.Type):
		credential = ""
	case strings.TrimSpace(credential) == "":
		replaceCredential = false
	}

	if provider.Type == "slack" && replaceCredential {
		// An unreadable stored credential never equals the new one, so the new one is validated.
		existingToken, openErr := s.openProviderToken(existing)
		if openErr != nil {
			existingToken = ""
		}
		if strings.TrimSpace(credential) != existingToken {
			if err := s.validateSlackURL(strings.TrimSpace(credential)); err != nil {
				return legacyProviderValidationError(err)
			}
		}
	}

	if provider.Type == pingletProviderType {
		if err := preparePingletUpdate(provider, existing, replaceCredential, credential); err != nil {
			return err
		}
	}

	if err := validateCustomProviderTemplate(provider); err != nil {
		return err
	}

	// The answer reflects the stored credential, whether or not this request replaced it.
	provider.TokenEnc, provider.TokenKeyVersion, provider.LegacyToken = existing.TokenEnc, existing.TokenKeyVersion, existing.LegacyToken
	updates := map[string]any{
		"name":                               provider.Name,
		"type":                               provider.Type,
		"url":                                provider.URL,
		"config":                             provider.Config,
		"template":                           provider.Template,
		"enabled":                            provider.Enabled,
		"notify_proxy_hosts":                 provider.NotifyProxyHosts,
		"notify_remote_servers":              provider.NotifyRemoteServers,
		"notify_domains":                     provider.NotifyDomains,
		"notify_certs":                       provider.NotifyCerts,
		"notify_uptime":                      provider.NotifyUptime,
		"notify_security_waf_blocks":         provider.NotifySecurityWAFBlocks,
		"notify_security_acl_denies":         provider.NotifySecurityACLDenies,
		"notify_security_rate_limit_hits":    provider.NotifySecurityRateLimitHits,
		"notify_security_crowdsec_decisions": provider.NotifySecurityCrowdSecDecisions,
	}
	if provider.Type == pingletProviderType {
		// Only Pinglet owns service_config; every other type's stored value is left as it is.
		updates["service_config"] = provider.ServiceConfig
	}
	if replaceCredential {
		provider.Token = credential
		if err := s.sealProviderToken(provider); err != nil {
			return err
		}
		updates["token"] = provider.LegacyToken
		updates["token_enc"] = provider.TokenEnc
		updates["token_key_version"] = provider.TokenKeyVersion
	}

	return s.DB.Model(&models.NotificationProvider{}).
		Where("id = ?", provider.ID).
		Updates(updates).Error
}

// validateCustomProviderTemplate renders a custom template with providers/webhook.RenderPreview, the
// same TemplateData shape dispatch uses, so a broken template is rejected on save. A Pinglet template
// must also render a payload Pinglet accepts, and must not be empty.
func validateCustomProviderTemplate(provider *models.NotificationProvider) error {
	if strings.ToLower(strings.TrimSpace(provider.Template)) != "custom" {
		return nil
	}
	if strings.TrimSpace(provider.Config) == "" {
		if provider.Type == pingletProviderType {
			return &ProviderValidationError{Field: "config", Message: "Custom template is required when the template is custom"}
		}
		return nil
	}

	previewMsg := notify.Message{Title: "Preview", Body: "Preview", EventType: "preview"}
	rendered, _, err := webhook.RenderPreview(provider.Config, previewMsg)
	if err != nil {
		return legacyProviderValidationError(fmt.Errorf("invalid custom template: %w", err))
	}
	if provider.Type == pingletProviderType {
		return validatePingletPayload(rendered)
	}
	return nil
}

func (s *NotificationService) DeleteProvider(id string) error {
	return s.DB.Delete(&models.NotificationProvider{}, "id = ?", id).Error
}

// EnsureNotifyOnlyProviderMigration runs the provider state reconciliation at start-up.
// See ReconcileNotificationProviderStates.
func (s *NotificationService) EnsureNotifyOnlyProviderMigration(ctx context.Context) error {
	return ReconcileNotificationProviderStates(ctx, s.DB)
}

// ErrProviderCredentialUnreadable is returned when a stored provider credential cannot be
// opened with the configured encryption keys. The handler answers it with a named code.
var ErrProviderCredentialUnreadable = errors.New("stored provider credential could not be opened")

// ProviderTypeHasToken reports whether a provider type carries a credential (token, bot
// token, API token, VAPID private key or webhook URL that is stored as a credential).
func ProviderTypeHasToken(providerType string) bool {
	spec, _ := lookupProviderType(providerType)
	return spec.HasToken
}

// legacyProviderValidationMessage is the response text every provider validation failure returned
// before ProviderValidationError existed. Clients rely on it, so it must not change.
const legacyProviderValidationMessage = "Notification provider validation failed"

// ProviderValidationError is a user-correctable provider configuration error. Message is a fixed,
// value-free string returned to the client verbatim. Field names the API field, or is empty for legacy
// errors. Err carries the underlying detail for logs and is never sent to the client.
type ProviderValidationError struct {
	Field   string
	Message string
	Err     error
}

func (e *ProviderValidationError) Error() string {
	if e.Err == nil {
		return e.Message
	}
	return e.Message + ": " + e.Err.Error()
}

func (e *ProviderValidationError) Unwrap() error {
	return e.Err
}

// legacyProviderValidationError wraps a validation failure that the API has always reported as
// PROVIDER_VALIDATION_FAILED with the fixed legacy message and no field.
func legacyProviderValidationError(err error) error {
	return &ProviderValidationError{Message: legacyProviderValidationMessage, Err: err}
}

// sealProviderToken moves p.Token into the stored columns: the ciphertext when a key is
// configured, the value as entered otherwise.
func (s *NotificationService) sealProviderToken(p *models.NotificationProvider) error {
	v, err := sealValue(s.secrets, p.Token)
	if err != nil {
		return fmt.Errorf("seal notification token: %w", err)
	}
	p.TokenEnc, p.TokenKeyVersion, p.LegacyToken = v.Cipher, v.Version, v.Legacy
	return nil
}

// openProviderToken returns the stored credential of p.
func (s *NotificationService) openProviderToken(p models.NotificationProvider) (string, error) {
	token, err := openValue(s.secrets, sealedValue{Cipher: p.TokenEnc, Version: p.TokenKeyVersion, Legacy: p.LegacyToken})
	if err != nil {
		return "", fmt.Errorf("open notification token: %w", err)
	}
	return token, nil
}

// providerWithCredential returns a copy of p with its stored credential opened into Token,
// the in-memory field the notify adapters read. A credential that cannot be opened is
// reported as ErrProviderCredentialUnreadable.
func (s *NotificationService) providerWithCredential(p models.NotificationProvider) (models.NotificationProvider, error) {
	token, err := s.openProviderToken(p)
	if err != nil {
		return p, fmt.Errorf("%w: %w", ErrProviderCredentialUnreadable, err)
	}
	p.Token = token
	return p, nil
}

// sealSubscriptionAuth moves the subscriber auth secret into the stored columns of sub.
func (s *NotificationService) sealSubscriptionAuth(sub *models.WebPushSubscription, auth string) error {
	v, err := sealValue(s.secrets, auth)
	if err != nil {
		return fmt.Errorf("seal web push auth: %w", err)
	}
	sub.Auth = auth
	sub.AuthEnc, sub.SubscriptionKeyVersion, sub.LegacyAuth = v.Cipher, v.Version, v.Legacy
	return nil
}

// openSubscriptionAuth returns the stored subscriber auth secret of sub.
func (s *NotificationService) openSubscriptionAuth(sub models.WebPushSubscription) (string, error) {
	auth, err := openValue(s.secrets, sealedValue{Cipher: sub.AuthEnc, Version: sub.SubscriptionKeyVersion, Legacy: sub.LegacyAuth})
	if err != nil {
		return "", fmt.Errorf("open web push auth: %w", err)
	}
	return auth, nil
}
