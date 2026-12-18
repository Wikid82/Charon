package main

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	"github.com/styxworks/charon/backend/internal/dbmaint"
)

// stubRunner records when it was waited on and whether it ever returns.
type stubRunner struct {
	log      *[]string
	returned bool
}

func (s stubRunner) WaitRunner(time.Duration) bool {
	*s.log = append(*s.log, "runner")
	return s.returned
}

func TestShutdownDrain_WaitsForTheRunnerBeforeAnyOtherStep(t *testing.T) {
	var order []string
	shutdownDrain(stubRunner{log: &order, returned: true}, time.Second,
		func() { order = append(order, "uptime") },
		func() { order = append(order, "emergency") },
	)
	assert.Equal(t, []string{"runner", "uptime", "emergency"}, order)
}

func TestShutdownDrain_ContinuesWhenTheRunnerNeverReturns(t *testing.T) {
	var order []string
	shutdownDrain(stubRunner{log: &order, returned: false}, time.Second, func() { order = append(order, "uptime") })
	assert.Equal(t, []string{"runner", "uptime"}, order, "the remaining steps still run")
}

// waitRecorder records the wait it is given and reports the runner as still running.
type waitRecorder struct {
	waited *time.Duration
}

func (w waitRecorder) WaitRunner(wait time.Duration) bool {
	*w.waited = wait
	return false
}

func TestShutdownDrain_TheRunnerWaitIsBounded(t *testing.T) {
	var waited time.Duration
	ran := false
	shutdownDrain(waitRecorder{waited: &waited}, 50*time.Millisecond, func() { ran = true })

	assert.Equal(t, 50*time.Millisecond, waited, "the drain waits for the runner only up to its bound")
	assert.True(t, ran)
}

func TestShutdownDrain_PlannedRunnerThatNeverExitsStillRunsSteps(t *testing.T) {
	gate := dbmaint.NewGate()
	gate.MarkPlanned() // a runner is expected and never exits; the bounded wait gives up on it

	ran := false
	shutdownDrain(gate, 50*time.Millisecond, func() { ran = true })
	assert.True(t, ran)
}

func TestShutdownDrain_NoRunnerIsReportedFinished(t *testing.T) {
	assert.True(t, dbmaint.NewGate().WaitRunner(dbmaint.ShutdownRunnerWait), "with no runner planned the wait returns at once")
}

func TestShutdownRunnerWaitFitsTheDockerStopGrace(t *testing.T) {
	// 10 s default grace: ~1 s entrypoint trap latency + the runner wait + the
	// emergency server stop must stay inside it.
	assert.LessOrEqual(t, dbmaint.ShutdownRunnerWait, 4*time.Second)
}
