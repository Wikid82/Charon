package testutil

import (
	"os"
	"time"
)

// PerfThreshold returns the latency limit named by env. The value is a Go duration such as "60us" and is used
// verbatim. An unset or invalid value yields def.
func PerfThreshold(env string, def time.Duration) time.Duration {
	if raw := os.Getenv(env); raw != "" {
		if parsed, err := time.ParseDuration(raw); err == nil {
			return parsed
		}
	}
	return def
}
