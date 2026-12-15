package models

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestIsKnownApplication(t *testing.T) {
	for _, app := range []string{"none", "plex", "jellyfin", "emby", "homeassistant", "nextcloud", "vaultwarden"} {
		assert.True(t, IsKnownApplication(app), app)
	}
	for _, app := range []string{"", "Plex", "unknown", "docker"} {
		assert.False(t, IsKnownApplication(app), app)
	}
}
