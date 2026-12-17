package caddy

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestContainsValue(t *testing.T) {
	assert.False(t, containsValue(nil, "x"), "a missing value holds nothing")
	assert.False(t, containsValue("x", "x"), "a value that is not a list holds nothing")
	assert.False(t, containsValue([]any{"a", 1}, "x"), "a list without the value does not match")
	assert.True(t, containsValue([]any{"a", "x"}, "x"))
}
