package services

import (
	"context"
	"fmt"
	"net"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/Wikid82/charon/backend/internal/logger"
	"github.com/Wikid82/charon/backend/internal/models"
	"github.com/Wikid82/charon/backend/internal/ratelimit"
	"github.com/Wikid82/charon/backend/internal/util"
)

const (
	// securityNoticeCharonInterval is the grouping interval for notices about Charon's own interface.
	securityNoticeCharonInterval = time.Minute
	// securityNoticeProxiedInterval is the grouping interval for notices about proxied hosts.
	securityNoticeProxiedInterval = 5 * time.Minute
	// securitySubscriptionTTL is how long a read of the subscription set is reused.
	securitySubscriptionTTL = 5 * time.Second
	// securityNoticeBurst is the number of notices a grouping bucket allows per interval.
	securityNoticeBurst = 1

	// securityHostMaxLen and securityListNameMaxLen cap the free-form fields shown in notification text.
	securityHostMaxLen     = 253
	securityListNameMaxLen = 64
)

// securityEventSender delivers a notification to every provider that receives its event type.
// *NotificationService satisfies it.
type securityEventSender interface {
	SendExternal(ctx context.Context, eventType, title, message string, data map[string]any)
}

// SecurityNoticeOrigin says where a refused request was aimed.
type SecurityNoticeOrigin int

const (
	// SecurityNoticeCharon is Charon's own management interface.
	SecurityNoticeCharon SecurityNoticeOrigin = iota + 1
	// SecurityNoticeProxiedHost is a proxy host.
	SecurityNoticeProxiedHost
)

// SecurityNotice describes one request that Charon refused. Only the fields below reach the notification text.
type SecurityNotice struct {
	// Kind is one of the NotificationEventSecurity* constants.
	Kind string
	// Origin is required; the zero value is dropped.
	Origin SecurityNoticeOrigin
	// ClientIP is the address the refused request came from.
	ClientIP string
	// Host is the proxied host as logged. Used only for SecurityNoticeProxiedHost.
	Host string
	// ListName is the access list name. Used only for Charon-origin access list notices.
	ListName string
	// Address is true for an address block (decision list) rather than a named access list.
	Address bool
}

// SecurityEventNotifierOption configures a SecurityEventNotifier.
type SecurityEventNotifierOption func(*SecurityEventNotifier)

// WithSecurityEventClock sets the clock used for grouping and the subscription cache.
func WithSecurityEventClock(now func() time.Time) SecurityEventNotifierOption {
	return func(n *SecurityEventNotifier) { n.now = now }
}

// WithSecurityEventIntervals sets the grouping interval for Charon-origin and proxied-host notices.
func WithSecurityEventIntervals(charon, proxied time.Duration) SecurityEventNotifierOption {
	return func(n *SecurityEventNotifier) {
		n.charonInterval = charon
		n.proxiedInterval = proxied
	}
}

// WithSecurityEventSubscriptionTTL sets how long a subscription read is reused.
func WithSecurityEventSubscriptionTTL(ttl time.Duration) SecurityEventNotifierOption {
	return func(n *SecurityEventNotifier) { n.subscriptionTTL = ttl }
}

// securityBucketKey identifies one grouping bucket: one event kind from one origin.
type securityBucketKey struct {
	kind   string
	origin SecurityNoticeOrigin
}

// SecurityEventNotifier sends security notices through SendExternal, at most one per event kind and origin per
// interval. Notices of a kind that no provider receives never reach a grouping bucket.
type SecurityEventNotifier struct {
	sender        securityEventSender
	subscriptions func() (SecurityEventSubscriptions, error)

	now             func() time.Time
	charonInterval  time.Duration
	proxiedInterval time.Duration
	subscriptionTTL time.Duration

	// subsMu guards the cached subscription set. It is never held while subscriptions() runs.
	subsMu sync.Mutex
	subs   SecurityEventSubscriptions
	subsAt time.Time

	// mu guards the grouping buckets.
	mu      sync.Mutex
	buckets map[securityBucketKey]*ratelimit.WarnBudget
}

// NewSecurityEventNotifier returns a notifier that sends through sender and reads the provider subscriptions
// through subscriptions.
func NewSecurityEventNotifier(
	sender securityEventSender,
	subscriptions func() (SecurityEventSubscriptions, error),
	opts ...SecurityEventNotifierOption,
) *SecurityEventNotifier {
	n := &SecurityEventNotifier{
		sender:          sender,
		subscriptions:   subscriptions,
		now:             time.Now,
		charonInterval:  securityNoticeCharonInterval,
		proxiedInterval: securityNoticeProxiedInterval,
		subscriptionTTL: securitySubscriptionTTL,
		buckets:         make(map[securityBucketKey]*ratelimit.WarnBudget),
	}
	for _, opt := range opts {
		opt(n)
	}
	return n
}

// Notify sends the notice unless it is grouped with an earlier notice of the same kind and origin. It never
// blocks on delivery: SendExternal sends in the background.
func (n *SecurityEventNotifier) Notify(ctx context.Context, notice SecurityNotice) {
	if n == nil || n.sender == nil || n.subscriptions == nil {
		logger.Log().Debug("Security event notice not sent: notifier is not configured")
		return
	}
	interval, known := n.intervalFor(notice.Origin)
	if !known || !slices.Contains(securityEventKinds, notice.Kind) {
		logger.Log().Debug("Security event notice not sent: unknown kind or origin")
		return
	}
	// Charon's own interface only has access list refusals; other kinds come from proxied hosts.
	if notice.Origin == SecurityNoticeCharon && notice.Kind != NotificationEventSecurityACL {
		logger.Log().Debug("Security event notice not sent: kind does not apply to Charon's interface")
		return
	}

	// Checked before the grouping bucket, so a kind that nobody receives never consumes or creates one.
	if !n.currentSubscriptions().Has(notice.Kind) {
		return
	}

	allowed, suppressed := n.takeBucket(securityBucketKey{kind: notice.Kind, origin: notice.Origin}, interval)
	if !allowed {
		return
	}

	title, message := securityNoticeText(notice)
	if suppressed > 0 {
		message += fmt.Sprintf(" %d more of this kind since the last notification.", suppressed)
	}
	n.sender.SendExternal(ctx, notice.Kind, title, message, nil)
}

// NotifyLogEntry sends the notice for a request that a blocking stage of a proxy host route refused. Entries that
// were not blocked, and stages other than the blocking ones, send nothing. The notice carries only the client
// address and the host; the path, query and other free-text fields of the entry are not used.
func (n *SecurityEventNotifier) NotifyLogEntry(entry models.SecurityLogEntry) {
	notice, ok := securityNoticeForLogEntry(entry)
	if !ok {
		return
	}
	n.Notify(context.Background(), notice)
}

// securityNoticeForLogEntry maps a blocked entry's stage to a proxied-host notice.
func securityNoticeForLogEntry(entry models.SecurityLogEntry) (SecurityNotice, bool) {
	if !entry.Blocked {
		return SecurityNotice{}, false
	}
	notice := SecurityNotice{
		Origin:   SecurityNoticeProxiedHost,
		ClientIP: entry.ClientIP,
		Host:     entry.Host,
	}
	switch entry.Stage {
	case "waf":
		notice.Kind = NotificationEventSecurityWAF
	case "crowdsec":
		notice.Kind = NotificationEventSecurityCrowdSec
	case "rate_limit":
		notice.Kind = NotificationEventSecurityRateLimit
	case "access_list":
		notice.Kind = NotificationEventSecurityACL
	case "address_block":
		notice.Kind = NotificationEventSecurityACL
		notice.Address = true
	default:
		return SecurityNotice{}, false
	}
	return notice, true
}

func (n *SecurityEventNotifier) intervalFor(origin SecurityNoticeOrigin) (time.Duration, bool) {
	switch origin {
	case SecurityNoticeCharon:
		return n.charonInterval, true
	case SecurityNoticeProxiedHost:
		return n.proxiedInterval, true
	default:
		return 0, false
	}
}

// currentSubscriptions returns the cached subscription set, reading it again once the cache is older than the
// TTL. A failed read keeps the previous set. A refresh also drops the buckets of kinds without a
// subscriber, so a count from before a box was unticked cannot reach a later notification.
func (n *SecurityEventNotifier) currentSubscriptions() SecurityEventSubscriptions {
	n.subsMu.Lock()
	if !n.subsAt.IsZero() && n.now().Sub(n.subsAt) < n.subscriptionTTL {
		subs := n.subs
		n.subsMu.Unlock()
		return subs
	}
	n.subsMu.Unlock()

	fresh, err := n.subscriptions()

	n.subsMu.Lock()
	n.subsAt = n.now()
	if err != nil {
		logger.Log().WithError(err).Debug("Failed to read security event subscriptions; keeping the previous set")
	} else {
		n.subs = fresh
	}
	current := n.subs
	n.subsMu.Unlock()

	if err == nil {
		n.dropUnsubscribedBuckets(current)
	}
	return current
}

func (n *SecurityEventNotifier) dropUnsubscribedBuckets(subs SecurityEventSubscriptions) {
	n.mu.Lock()
	defer n.mu.Unlock()
	for key := range n.buckets {
		if !subs.Has(key.kind) {
			delete(n.buckets, key)
		}
	}
}

// takeBucket reports whether a notice of key may be sent at this time, and how many notices of key were grouped since the
// last one that was sent.
func (n *SecurityEventNotifier) takeBucket(key securityBucketKey, interval time.Duration) (allowed bool, suppressed int) {
	n.mu.Lock()
	bucket, ok := n.buckets[key]
	if !ok {
		bucket = ratelimit.NewWarnBudget(securityNoticeBurst, interval, n.now)
		n.buckets[key] = bucket
	}
	n.mu.Unlock()

	allowed, dropped := bucket.Take()
	return allowed, int(dropped)
}

// securityNoticeText returns the title and message for a notice. The message uses fixed wording and the checked
// fields only: the kind, the client address, the host or access list name. Free text from the request is never
// included.
func securityNoticeText(notice SecurityNotice) (title, message string) {
	ip := securityNoticeClientIP(notice.ClientIP)
	switch notice.Kind {
	case NotificationEventSecurityACL:
		if notice.Origin == SecurityNoticeCharon {
			title = "Access list refused a request"
			if list := securityNoticeListName(notice.ListName); list != "" {
				return title, fmt.Sprintf(`Access list "%s" refused a request from %s to Charon.`, list, ip)
			}
			return title, fmt.Sprintf("Access list refused a request from %s to Charon.", ip)
		}
		host := securityNoticeHost(notice.Host)
		if notice.Address {
			return "Address block refused a request", fmt.Sprintf("An address block refused a request from %s to %s.", ip, host)
		}
		return "Access list refused a request", fmt.Sprintf("An access list refused a request from %s to %s.", ip, host)
	case NotificationEventSecurityWAF:
		return "Web application firewall blocked a request",
			fmt.Sprintf("The web application firewall blocked a request from %s to %s.", ip, securityNoticeHost(notice.Host))
	case NotificationEventSecurityRateLimit:
		return "Rate limit reached",
			fmt.Sprintf("The rate limit refused a request from %s to %s.", ip, securityNoticeHost(notice.Host))
	default: // NotificationEventSecurityCrowdSec, checked by Notify
		return "CrowdSec blocked a request",
			fmt.Sprintf("CrowdSec blocked a request from %s to %s.", ip, securityNoticeHost(notice.Host))
	}
}

// securityNoticeClientIP returns the canonical form of a client address, or a fixed phrase when it is not an IP.
func securityNoticeClientIP(raw string) string {
	ip := net.ParseIP(util.CanonicalizeIPForSecurity(raw))
	if ip == nil {
		return "an unknown address"
	}
	return ip.String()
}

// securityNoticeHost returns the host for notification text: the port is dropped, an IPv4 address is shown as is,
// an IPv6 address is shown in brackets, and any other host keeps only ASCII letters, digits, '.' and '-' in lower
// case, capped in length.
func securityNoticeHost(raw string) string {
	host := strings.TrimSpace(raw)
	if withoutPort, _, err := net.SplitHostPort(host); err == nil {
		host = withoutPort
	}
	if ip := net.ParseIP(strings.Trim(host, "[]")); ip != nil {
		if ip.To4() != nil {
			return ip.String()
		}
		return "[" + ip.String() + "]"
	}

	var b strings.Builder
	for _, r := range strings.ToLower(host) {
		if r == '.' || r == '-' || (r < 0x80 && (unicode.IsLetter(r) || unicode.IsDigit(r))) {
			b.WriteRune(r)
		}
	}
	name := b.String()
	if len(name) > securityHostMaxLen {
		name = name[:securityHostMaxLen]
	}
	if name == "" {
		return "a proxied host"
	}
	return name
}

// securityNoticeListName keeps letters, digits, spaces, '.', '-', '(' and ')' of an access list name, capped in
// length. It returns "" when nothing is left.
func securityNoticeListName(raw string) string {
	var b strings.Builder
	kept := 0
	for _, r := range strings.TrimSpace(raw) {
		if kept >= securityListNameMaxLen {
			break
		}
		if unicode.IsLetter(r) || unicode.IsDigit(r) || r == ' ' || r == '.' || r == '-' || r == '(' || r == ')' {
			b.WriteRune(r)
			kept++
		}
	}
	return strings.TrimSpace(b.String())
}
