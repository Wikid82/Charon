package services

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Caddy reads field names regardless of letter case, so the advanced configuration
// dials are collected and checked under their folded names.
func TestAdvancedDialHosts_FieldNameCaseIsIgnored(t *testing.T) {
	t.Parallel()
	hosts := advancedDialHosts(`{"handler":"reverse_proxy","Upstreams":[{"Dial":"charon:8080"}]}`)
	assert.Equal(t, []string{"charon"}, hosts)
}

func TestAdvancedDialHosts_AmbiguousFieldNamesCollectNothing(t *testing.T) {
	t.Parallel()
	assert.Nil(t, advancedDialHosts(`{"handler":"reverse_proxy","upstreams":[{"dial":"a:1"}],"Upstreams":[{"dial":"b:2"}]}`))
}

func TestRefuseAdvancedConfigTargets_AmbiguousFieldNamesAreRefused(t *testing.T) {
	t.Parallel()
	err := refuseAdvancedConfigTargets(nil, `{"handler":"reverse_proxy","upstreams":[],"Upstreams":[{"dial":"10.0.0.9:8085"}]}`, forwardVerdicts{})
	require.ErrorIs(t, err, ErrForwardTargetAddress)
}

func TestAdvancedDialHosts_LongSFoldedFieldNameIsCollected(t *testing.T) {
	t.Parallel()
	assert.Equal(t, []string{"charon"}, advancedDialHosts(`{"handler":"reverse_proxy","Upſtreams":[{"Dial":"charon:8080"}]}`))
}

func TestRefuseAdvancedConfigTargets_LongSAmbiguityIsRefused(t *testing.T) {
	t.Parallel()
	err := refuseAdvancedConfigTargets(nil, `{"handler":"reverse_proxy","upſtreams":[],"Upstreams":[{"dial":"10.0.0.9:8085"}]}`, forwardVerdicts{})
	require.ErrorIs(t, err, ErrForwardTargetAddress)
}
