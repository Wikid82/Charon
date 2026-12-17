package caddy

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Caddy matches field names regardless of letter case, so a dial written with a
// capitalised key reaches the same destination and is checked the same way.
func TestAdvancedConfigRefused_FieldNameCaseIsIgnored(t *testing.T) {
	t.Parallel()
	guard := advancedFakeGuard{refusedDials: map[string]bool{"10.0.0.1:8085": true}}

	refused, err := advancedConfigRefused(guard, `{"handler":"reverse_proxy","Upstreams":[{"Dial":"10.0.0.1:8085"}]}`)
	require.NoError(t, err)
	assert.True(t, refused)

	refused, err = advancedConfigRefused(guard, `{"handler":"reverse_proxy","Upstreams":[{"Dial":"10.0.0.9:8085"}]}`)
	require.NoError(t, err)
	assert.False(t, refused)
}

func TestAdvancedConfigRefused_AmbiguousFieldNamesAreRefused(t *testing.T) {
	t.Parallel()
	guard := advancedFakeGuard{}

	refused, err := advancedConfigRefused(guard, `{"handler":"reverse_proxy","upstreams":[],"Upstreams":[{"dial":"10.0.0.9:8085"}]}`)
	require.NoError(t, err)
	assert.True(t, refused)
}

// refuseHostGuard refuses forward targets whose host is the given one.
type refuseHostGuard struct{ host string }

func (g refuseHostGuard) RefusesForwardTarget(host string, _ int) (bool, error) {
	return host == g.host, nil
}

func TestSnapshotRoutesRefusedTarget_FieldNameCaseIsIgnored(t *testing.T) {
	t.Parallel()
	guard := refuseHostGuard{host: "10.0.0.1"}
	conf := &Config{}
	require.NoError(t, json.Unmarshal([]byte(`{"apps":{"http":{"servers":{"s":{"routes":[{"handle":[{"handler":"reverse_proxy","Upstreams":[{"Dial":"10.0.0.1:8085"}]}]}]}}}}}`), conf))

	refused, err := snapshotRoutesRefusedTarget(guard, conf)
	require.NoError(t, err)
	assert.True(t, refused)
}

// A long s folds to s under the same simple folding Caddy uses, so "Upſtreams" reaches the upstreams field.
func TestAdvancedConfigRefused_LongSFoldedFieldNameIsIgnored(t *testing.T) {
	t.Parallel()
	guard := advancedFakeGuard{refusedDials: map[string]bool{"10.0.0.1:8085": true}}

	refused, err := advancedConfigRefused(guard, `{"handler":"reverse_proxy","Upſtreams":[{"Dial":"10.0.0.1:8085"}]}`)
	require.NoError(t, err)
	assert.True(t, refused)
}
