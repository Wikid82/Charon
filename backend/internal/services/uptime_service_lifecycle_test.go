package services

import (
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A zero-value UptimeService is enough here: the Go/Close lifecycle uses only closeMu, closed and checksInFlight.
func TestUptimeService_GoAfterCloseIsNoOp(t *testing.T) {
	svc := &UptimeService{}
	svc.Close()

	var ran atomic.Bool
	require.NotPanics(t, func() {
		svc.Go(func() { ran.Store(true) })
	})

	svc.Close() // Must return promptly: nothing was registered.
	time.Sleep(20 * time.Millisecond)
	assert.False(t, ran.Load(), "fn passed to Go after Close must not run")
}

func TestUptimeService_CloseWaitsForInFlightWork(t *testing.T) {
	svc := &UptimeService{}
	started := make(chan struct{})
	release := make(chan struct{})
	var finished atomic.Bool

	svc.Go(func() {
		close(started)
		<-release
		finished.Store(true)
	})
	<-started

	closeDone := make(chan struct{})
	go func() {
		svc.Close()
		close(closeDone)
	}()

	select {
	case <-closeDone:
		t.Fatal("Close returned while a Go task was still running")
	case <-time.After(30 * time.Millisecond):
	}

	close(release)
	select {
	case <-closeDone:
	case <-time.After(2 * time.Second):
		t.Fatal("Close did not return after the Go task finished")
	}
	assert.True(t, finished.Load())
}

func TestUptimeService_CloseIsIdempotent(t *testing.T) {
	tests := []struct {
		name   string
		closes int
	}{
		{name: "second close", closes: 2},
		{name: "third close", closes: 3},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			svc := &UptimeService{}
			svc.Go(func() {})
			require.NotPanics(t, func() {
				for range tt.closes {
					svc.Close()
				}
			})
		})
	}
}
