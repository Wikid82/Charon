// Package models defines the data types used throughout the application.
package models

// SecurityLogEntry represents a security-relevant log entry for live streaming.
// This struct is used by the LogWatcher service to broadcast parsed Caddy access logs
// with security event annotations to WebSocket clients.
type SecurityLogEntry struct {
	Timestamp   string         `json:"timestamp"`
	Level       string         `json:"level"`
	Logger      string         `json:"logger"`
	ClientIP    string         `json:"client_ip"`
	RemoteIP    string         `json:"remote_ip,omitempty"` // connection address; ClientIP is the visitor the proxy decided on
	Method      string         `json:"method"`
	URI         string         `json:"uri"`
	Status      int            `json:"status"`
	Duration    float64        `json:"duration"`
	Size        int64          `json:"size"`
	UserAgent   string         `json:"user_agent"`
	Host        string         `json:"host"`
	Source      string         `json:"source"`                 // "waf", "crowdsec", "ratelimit", "acl", "filter", "auth", "normal"
	Blocked     bool           `json:"blocked"`                // True if request was blocked
	BlockReason string         `json:"block_reason,omitempty"` // Reason for blocking
	Stage       string         `json:"stage,omitempty"`        // charon_stage mark: which part of the route answered
	WouldBlock  bool           `json:"would_block,omitempty"`  // Monitor mode: the request filter matched and let the request through
	Details     map[string]any `json:"details,omitempty"`      // Additional metadata
}
