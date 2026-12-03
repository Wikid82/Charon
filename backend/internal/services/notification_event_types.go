package services

// Security notification event kinds. Each value is the event type string a
// notification carries (NotificationService.SendExternal) and the key the
// email template mapping uses.
const (
	NotificationEventSecurityWAF       = "security_waf"
	NotificationEventSecurityACL       = "security_acl"
	NotificationEventSecurityRateLimit = "security_rate_limit"
	NotificationEventSecurityCrowdSec  = "security_crowdsec"
)
