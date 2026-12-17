package handlers

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/styxworks/charon/backend/internal/models"
)

// The lifecycle owns the Cerberus cache drop: every Start that persists, every revert and every Stop invalidates it,
// whichever entry point asked for the change.

func TestCrowdsecLifecycleStartInvalidatesCacheOnce(t *testing.T) {
	inv := &recordingCacheInvalidator{}
	h := newResetLifecycleHandler(t, &recordingEngine{}, &lifecycleLAPIFake{readyAt: 1}, &recordingApplier{})
	h.WithCerberusCache(inv)

	_, err := h.StartCrowdSec(context.Background())

	require.NoError(t, err)
	assert.Equal(t, 1, inv.calls, "one drop after the start is persisted")
}

func TestCrowdsecLifecycleRevertInvalidatesCacheAfterRestore(t *testing.T) {
	inv := &recordingCacheInvalidator{}
	eng := &exitScriptEngine{running: []bool{false}}
	h := newResetLifecycleHandler(t, eng, &lifecycleLAPIFake{readyAt: 0}, &recordingApplier{})
	h.WithCerberusCache(inv)

	_, err := h.StartCrowdSec(context.Background())

	require.ErrorIs(t, err, errCrowdsecEngineExited)
	assert.Equal(t, 2, inv.calls, "one drop after the persist and one after the revert puts the state back")
}

func TestCrowdsecLifecycleStopInvalidatesCacheOnce(t *testing.T) {
	inv := &recordingCacheInvalidator{}
	h := newResetLifecycleHandler(t, &recordingEngine{}, &lifecycleLAPIFake{readyAt: 1}, &recordingApplier{})
	h.WithCerberusCache(inv)

	_, err := h.StopCrowdSec(context.Background())

	require.NoError(t, err)
	assert.Equal(t, 1, inv.calls, "one drop after the stop is written")
}

func TestWithCerberusCacheKeepsTypedNilAsNil(t *testing.T) {
	var none *recordingCacheInvalidator
	h := &CrowdsecHandler{}

	h.WithCerberusCache(none)

	assert.Nil(t, h.cerberus, "a typed nil cache is not stored, so nothing is dropped through it")
	assert.NotPanics(t, func() { h.invalidateSecurityCache() })
}

func TestCrowdsecLifecycleStartWithoutCacheDoesNotPanic(t *testing.T) {
	h := newResetLifecycleHandler(t, &recordingEngine{}, &lifecycleLAPIFake{readyAt: 1}, &recordingApplier{})
	require.Nil(t, h.cerberus)

	_, err := h.StartCrowdSec(context.Background())

	require.NoError(t, err)
	require.NoError(t, h.DB.Where("name = ?", models.DefaultSecurityConfigName).First(&models.SecurityConfig{}).Error)
}
