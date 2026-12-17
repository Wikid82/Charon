package routes

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/styxworks/charon/backend/internal/services"
)

func TestRegistered_WaitBackgroundTimesOutWhileWorkIsRunning(t *testing.T) {
	var wg sync.WaitGroup
	wg.Add(1)
	// Release the blocked wait goroutine once the test ends so it does not leak.
	t.Cleanup(wg.Done)

	waitCtx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()

	err := Registered{background: &wg}.WaitBackground(waitCtx)

	require.Error(t, err)
	assert.ErrorIs(t, err, context.DeadlineExceeded)
	assert.ErrorContains(t, err, "background work did not stop")
}

func TestRegistered_WaitBackgroundReturnsNilWhenNothingIsRunning(t *testing.T) {
	tests := []struct {
		name string
		reg  Registered
	}{
		{name: "zero value", reg: Registered{}},
		{name: "idle background group", reg: Registered{background: &sync.WaitGroup{}}},
		{name: "uptime service only", reg: Registered{uptime: &services.UptimeService{}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			require.NotPanics(t, func() {
				assert.NoError(t, tt.reg.WaitBackground(context.Background()))
			})
		})
	}
}
