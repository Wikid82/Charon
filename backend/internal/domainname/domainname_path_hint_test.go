package domainname

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestValidate_EntryWithPathPointsToPathField(t *testing.T) {
	err := Validate("site.example.com/deploy")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "To send only part of a site to this host, put the domain here and the path (such as /deploy) in the Path field.")
}

func TestValidate_EntryWithoutSlashHasNoPathHint(t *testing.T) {
	err := Validate("example.com:8080")
	require.Error(t, err)
	assert.NotContains(t, err.Error(), "Path field")
}

func TestPathWarnHint(t *testing.T) {
	assert.Equal(t, " Move the path into the host's Path field.", PathWarnHint("site.example.com/deploy"))
	assert.Empty(t, PathWarnHint("site.example.com"))
}
