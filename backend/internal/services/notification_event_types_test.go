package services

import "testing"

func TestSecurityEventKindConstantsHaveWireValues(t *testing.T) {
	tests := []struct {
		name string
		got  string
		want string
	}{
		{"WAF", NotificationEventSecurityWAF, "security_waf"},
		{"ACL", NotificationEventSecurityACL, "security_acl"},
		{"RateLimit", NotificationEventSecurityRateLimit, "security_rate_limit"},
		{"CrowdSec", NotificationEventSecurityCrowdSec, "security_crowdsec"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if tt.got != tt.want {
				t.Fatalf("event kind = %q, want %q", tt.got, tt.want)
			}
		})
	}
}

func TestSecurityEventKindsUseSecurityAlertTemplate(t *testing.T) {
	kinds := []string{
		NotificationEventSecurityWAF,
		NotificationEventSecurityACL,
		NotificationEventSecurityRateLimit,
		NotificationEventSecurityCrowdSec,
	}
	for _, kind := range kinds {
		if got := emailTemplateForEventType(kind); got != "email_security_alert.html" {
			t.Errorf("emailTemplateForEventType(%q) = %q, want email_security_alert.html", kind, got)
		}
	}
}
