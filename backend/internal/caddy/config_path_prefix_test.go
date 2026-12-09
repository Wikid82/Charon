package caddy

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestPathPrefixMatch(t *testing.T) {
	assert.Equal(t, []string{"/deploy", "/deploy/*"}, pathPrefixMatch("/deploy"))
	assert.Equal(t, []string{"/a/b", "/a/b/*"}, pathPrefixMatch("/a/b"))
}
