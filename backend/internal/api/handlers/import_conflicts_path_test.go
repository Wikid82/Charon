package handlers

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/styxworks/charon/backend/internal/caddy"
	"github.com/styxworks/charon/backend/internal/models"
)

// A prefixed host is never an overwrite target: overwriting it would reset its prefix to "" and collide with the
// domain's main host. Imported hosts never carry a prefix, so only host-only hosts can match.
func TestFindOverlappingHost_SkipsPathPrefixedHosts(t *testing.T) {
	existing := []models.ProxyHost{
		{UUID: "prefixed", DomainNames: "app.example.com", PathPrefix: "/deploy", ForwardHost: "10.0.0.5"},
	}

	_, found := findOverlappingHost(existing, "app.example.com")

	assert.False(t, found)
}

func TestFindOverlappingHost_PicksMainHostOverNewerPrefixedHost(t *testing.T) {
	existing := []models.ProxyHost{
		{UUID: "prefixed", DomainNames: "app.example.com", PathPrefix: "/deploy", ForwardHost: "10.0.0.5"},
		{UUID: "main", DomainNames: "app.example.com", ForwardHost: "10.0.0.6"},
	}

	got, found := findOverlappingHost(existing, "app.example.com")

	assert.True(t, found)
	assert.Equal(t, "main", got.UUID)
}

func TestDetectImportConflicts_DomainServedOnlyByPrefixedHostsIsNotAConflict(t *testing.T) {
	existing := []models.ProxyHost{
		{UUID: "prefixed", DomainNames: "app.example.com", PathPrefix: "/deploy", ForwardHost: "10.0.0.5"},
	}
	imported := []caddy.ParsedHost{{DomainNames: "app.example.com", ForwardScheme: "http", ForwardHost: "10.0.0.9", ForwardPort: 80}}

	conflicts, details := detectImportConflicts(existing, imported)

	assert.Empty(t, conflicts)
	assert.Empty(t, details)
}
