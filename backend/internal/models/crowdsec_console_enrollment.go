package models

import "time"

// CrowdsecConsoleEnrollment stores enrollment status and secrets for console registration.
type CrowdsecConsoleEnrollment struct {
	ID        uint   `json:"-" gorm:"primaryKey"`
	UUID      string `json:"uuid" gorm:"uniqueIndex"`
	Status    string `json:"status" gorm:"index"`
	Tenant    string `json:"tenant"`
	AgentName string `json:"agent_name"`
	// LegacyEnrollKey is the column that held an encrypted copy of the enrollment key in earlier
	// releases. It is kept so every database has the same columns and is always empty.
	LegacyEnrollKey   string     `json:"-" gorm:"column:encrypted_enroll_key;type:text"`
	LastError         string     `json:"last_error" gorm:"type:text"`
	LastCorrelationID string     `json:"last_correlation_id" gorm:"index"`
	LastAttemptAt     *time.Time `json:"last_attempt_at"`
	EnrolledAt        *time.Time `json:"enrolled_at"`
	LastHeartbeatAt   *time.Time `json:"last_heartbeat_at"`
	CreatedAt         time.Time  `json:"created_at"`
	UpdatedAt         time.Time  `json:"updated_at"`
}
