package caddy

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/styxworks/charon/backend/internal/models"
)

func TestDropRefusedForwardTargets_NamelessLocationDropsWholeHost(t *testing.T) {
	guard := &recordingGuard{refused: map[string]bool{"": true}}
	hosts := []models.ProxyHost{
		{
			UUID:        "nameless-location",
			Enabled:     true,
			ForwardHost: "10.0.0.5",
			ForwardPort: 8080,
			Locations:   []models.Location{{Path: "/ok", ForwardHost: "10.0.0.6", ForwardPort: 9001}, {Path: "/bad", ForwardHost: "", ForwardPort: 9002}},
		},
		{
			UUID:        "valid-locations",
			Enabled:     true,
			ForwardHost: "10.0.0.7",
			ForwardPort: 8080,
			Locations:   []models.Location{{Path: "/ok", ForwardHost: "10.0.0.8", ForwardPort: 9003}},
		},
	}

	got, err := dropRefusedForwardTargets(guard, hosts)
	require.NoError(t, err)
	require.Len(t, got, 1)
	assert.Equal(t, "valid-locations", got[0].UUID)
}
