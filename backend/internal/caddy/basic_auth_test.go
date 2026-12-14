package caddy

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRequestHeaderRemovalBuildsHeadersDeleteHandler(t *testing.T) {
	raw, err := json.Marshal(requestHeaderRemoval("Authorization", "X-Extra"))
	require.NoError(t, err)
	assert.JSONEq(t, `{"handler":"headers","request":{"delete":["Authorization","X-Extra"]}}`, string(raw))
}

func TestRequestHeaderRemovalCopiesItsNames(t *testing.T) {
	names := []string{"X-One"}
	handler := requestHeaderRemoval(names...)
	names[0] = "X-Changed"

	raw, err := json.Marshal(handler)
	require.NoError(t, err)
	assert.JSONEq(t, `{"handler":"headers","request":{"delete":["X-One"]}}`, string(raw))
}

func TestIdentityHeaderRemovalUsesSharedHelper(t *testing.T) {
	want, err := json.Marshal(requestHeaderRemoval(forwardAuthIdentityHeaders...))
	require.NoError(t, err)
	got, err := json.Marshal(identityHeaderRemoval())
	require.NoError(t, err)
	assert.JSONEq(t, string(want), string(got))
}
