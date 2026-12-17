package services

import (
	"fmt"

	"github.com/styxworks/charon/backend/internal/models"
)

// securityEventKinds lists the security event kinds in the order they are reported.
var securityEventKinds = []string{
	NotificationEventSecurityWAF,
	NotificationEventSecurityACL,
	NotificationEventSecurityRateLimit,
	NotificationEventSecurityCrowdSec,
}

// SecurityEventSubscriptions says, per security event kind, whether at least one provider receives it: the
// provider is enabled, its type is supported and sending to that type is switched on, and its box for the kind
// is ticked.
type SecurityEventSubscriptions struct {
	WAF, ACL, RateLimit, CrowdSec bool
}

// Has reports whether at least one provider receives the security event kind. Unknown kinds are never received.
func (v SecurityEventSubscriptions) Has(kind string) bool {
	switch kind {
	case NotificationEventSecurityWAF:
		return v.WAF
	case NotificationEventSecurityACL:
		return v.ACL
	case NotificationEventSecurityRateLimit:
		return v.RateLimit
	case NotificationEventSecurityCrowdSec:
		return v.CrowdSec
	default:
		return false
	}
}

func (v *SecurityEventSubscriptions) set(kind string) {
	switch kind {
	case NotificationEventSecurityWAF:
		v.WAF = true
	case NotificationEventSecurityACL:
		v.ACL = true
	case NotificationEventSecurityRateLimit:
		v.RateLimit = true
	case NotificationEventSecurityCrowdSec:
		v.CrowdSec = true
	}
}

// SecurityEventSubscriptions reads the enabled providers once and reports, per security event kind, whether any
// of them receives that kind. The security event notifier and the notification settings summary both use it.
func (s *NotificationService) SecurityEventSubscriptions() (SecurityEventSubscriptions, error) {
	var providers []models.NotificationProvider
	if err := s.DB.Where("enabled = ?", true).Find(&providers).Error; err != nil {
		return SecurityEventSubscriptions{}, fmt.Errorf("query notification providers: %w", err)
	}

	var subs SecurityEventSubscriptions
	for _, p := range providers {
		for _, kind := range securityEventKinds {
			if !subs.Has(kind) && s.providerReceives(p, kind) {
				subs.set(kind)
			}
		}
	}
	return subs, nil
}

// SecurityNotificationSummary reports which security event kinds are sent. It carries no provider details, so every
// caller that may read notification settings receives the same body.
type SecurityNotificationSummary struct {
	Enabled                  bool `json:"enabled"`
	SecurityWAFEnabled       bool `json:"security_waf_enabled"`
	SecurityACLEnabled       bool `json:"security_acl_enabled"`
	SecurityRateLimitEnabled bool `json:"security_rate_limit_enabled"`
	SecurityCrowdSecEnabled  bool `json:"security_crowdsec_enabled"`
}

// SecurityNotificationSummary builds the summary from SecurityEventSubscriptions, so it reports what the notifier acts
// on. Enabled is true when at least one kind is sent.
func (s *NotificationService) SecurityNotificationSummary() (*SecurityNotificationSummary, error) {
	subs, err := s.SecurityEventSubscriptions()
	if err != nil {
		return nil, fmt.Errorf("security notification summary: %w", err)
	}
	return &SecurityNotificationSummary{
		Enabled:                  subs.WAF || subs.ACL || subs.RateLimit || subs.CrowdSec,
		SecurityWAFEnabled:       subs.WAF,
		SecurityACLEnabled:       subs.ACL,
		SecurityRateLimitEnabled: subs.RateLimit,
		SecurityCrowdSecEnabled:  subs.CrowdSec,
	}, nil
}
