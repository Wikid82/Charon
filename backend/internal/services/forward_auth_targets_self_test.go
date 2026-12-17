package services

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/styxworks/charon/backend/internal/models"
)

// targetsSelf covers the main upstream and every custom location, so every gate that refuses Charon as an upstream
// checks the same set of targets.
func TestTargetsSelfChecksMainAndLocationUpstreams(t *testing.T) {
	t.Parallel()
	svc := NewForwardAuthService(nil)
	svc.SetDeployment(true, "8080")

	tests := []struct {
		name string
		host models.ProxyHost
		want bool
	}{
		{"main upstream is Charon", models.ProxyHost{ForwardHost: "localhost", ForwardPort: 8080}, true},
		{"location upstream is Charon", models.ProxyHost{
			ForwardHost: "app", ForwardPort: 80,
			Locations: []models.Location{{ForwardHost: "127.0.0.1", ForwardPort: 8080}},
		}, true},
		{"neither upstream is Charon", models.ProxyHost{
			ForwardHost: "app", ForwardPort: 80,
			Locations: []models.Location{{ForwardHost: "other", ForwardPort: 9000}},
		}, false},
		{"no locations and another upstream", models.ProxyHost{ForwardHost: "app", ForwardPort: 80}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			host := tt.host
			assert.Equal(t, tt.want, svc.targetsSelf(&host))
		})
	}
}
