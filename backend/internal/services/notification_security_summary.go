package services

import (
	"fmt"

	"github.com/Wikid82/charon/backend/internal/models"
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
