package dbmaint

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/styxworks/charon/backend/internal/config"
)

// harness wires Run against a scratch database that has a real settings table.
type harness struct {
	t      *testing.T
	db     *sql.DB
	path   string
	gate   *Gate
	deps   Deps
	fileID string

	convertCalls    atomic.Int32
	checkpointCalls atomic.Int32
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	db, path := newSettingsDB(t)
	fileID, err := FileID(path)
	require.NoError(t, err)

	h := &harness{t: t, db: db, path: path, gate: NewGate(), fileID: fileID}
	h.gate.MarkPlanned()
	h.gate.MarkListenerBound()
	h.gate.ConfigDone(true)
	h.deps = Deps{
		DB:     db,
		DBPath: path,
		Gate:   h.gate,
		Convert: func(context.Context, *sql.Conn) error {
			h.convertCalls.Add(1)
			return nil
		},
		Checkpoint: func(context.Context, Querier) (bool, error) {
			h.checkpointCalls.Add(1)
			return false, nil
		},
		Probe:    func(context.Context, *sql.Conn) error { return nil },
		Now:      func() time.Time { return time.Date(2026, 10, 2, 4, 11, 0, 0, time.UTC) },
		BootTime: time.Date(2026, 10, 2, 4, 0, 0, 0, time.UTC),
		Timings: Timings{
			PlannedMaxWait:       2 * time.Second,
			QuickCheckMaxWait:    2 * time.Second,
			ConnAcquireTimeout:   time.Second,
			ProbeRetries:         2,
			ProbeRetryGap:        5 * time.Millisecond,
			MarkerWriteTimeout:   2 * time.Second,
			CheckpointRetries:    2,
			CheckpointBackoff:    time.Millisecond,
			CheckpointBackoffCap: 4 * time.Millisecond,
		},
	}
	return h
}

func (h *harness) run(ctx context.Context) Outcome {
	h.t.Helper()
	return Run(ctx, h.deps)
}

func (h *harness) state() State {
	h.t.Helper()
	// Load consumes a leftover marker, so read the raw rows instead where that matters.
	st, err := NewStore(h.db).Load(context.Background(), h.fileID)
	require.NoError(h.t, err)
	return st
}

func (h *harness) markerPresent() bool {
	h.t.Helper()
	found := settingFound(h.t, h.db, keyInProgress)
	return found
}

func (h *harness) attempts() int {
	h.t.Helper()
	return h.state().Attempts
}

func (h *harness) lastResult() *LastResult { return h.state().LastResult }

func TestRun_ConvertsAndReleasesEverything(t *testing.T) {
	h := newHarness(t)

	out := h.run(context.Background())

	assert.Equal(t, ResultConverted, out.Result)
	assert.Equal(t, int32(1), h.convertCalls.Load())
	assert.Equal(t, PhaseDone, h.gate.Snapshot().Phase)
	assert.True(t, h.gate.WaitIdle(context.Background()))
	assert.True(t, h.gate.WaitRunner(time.Millisecond), "the runner signals that it returned")
	assert.False(t, h.markerPresent(), "the in-progress marker is cleared")
	assert.Zero(t, h.attempts())
	last := h.lastResult()
	require.NotNil(t, last)
	assert.Equal(t, ResultConverted, last.Outcome)
	assert.Equal(t, h.fileID, last.FileID)
	assert.True(t, h.deps.Now().Equal(last.At))
}

func TestRun_HoldsThePoolAndWritesTheMarkerWhileConverting(t *testing.T) {
	h := newHarness(t)
	var sawPhase Phase
	var sawActive, markerOnConn bool
	h.deps.Convert = func(ctx context.Context, conn *sql.Conn) error {
		sawPhase, sawActive = h.gate.Snapshot().Phase, h.gate.Active()
		var v string
		markerOnConn = conn.QueryRowContext(ctx, `SELECT value FROM settings WHERE "key" = ?`, keyInProgress).Scan(&v) == nil
		return nil
	}

	h.run(context.Background())

	assert.Equal(t, PhaseConverting, sawPhase)
	assert.True(t, sawActive)
	assert.True(t, markerOnConn, "the marker is written before VACUUM, through the pinned connection")
}

func TestRun_CaddyNotAppliedSkips(t *testing.T) {
	h := newHarness(t)
	h.gate = NewGate()
	h.gate.MarkPlanned()
	h.gate.MarkListenerBound()
	h.gate.ConfigDone(false)
	h.deps.Gate = h.gate

	out := h.run(context.Background())

	assert.Equal(t, ResultSkipped, out.Result)
	assert.Equal(t, ReasonCaddyNotReady, out.Reason)
	assert.Zero(t, h.convertCalls.Load())
	assert.Equal(t, PhaseSkipped, h.gate.Snapshot().Phase)
	assert.True(t, h.gate.WaitIdle(context.Background()))
	last := h.lastResult()
	require.NotNil(t, last)
	assert.Equal(t, ResultSkipped, last.Outcome)
	assert.Equal(t, ReasonCaddyNotReady, last.Reason)
}

func TestRun_StartupTimeoutSkipsAndReleases(t *testing.T) {
	h := newHarness(t)
	h.gate = NewGate()
	h.gate.MarkPlanned()
	h.gate.ConfigDone(true) // the listener never binds
	h.deps.Gate = h.gate
	h.deps.Timings.PlannedMaxWait = 30 * time.Millisecond

	out := h.run(context.Background())

	assert.Equal(t, ReasonStartupTimeout, out.Reason)
	assert.Equal(t, PhaseSkipped, h.gate.Snapshot().Phase)
	assert.True(t, h.gate.WaitIdle(context.Background()))
	assert.Zero(t, h.convertCalls.Load())
}

func TestRun_CancelWhilePlannedIsNotPersisted(t *testing.T) {
	h := newHarness(t)
	h.gate = NewGate()
	h.gate.MarkPlanned() // no readiness signal ever arrives
	h.deps.Gate = h.gate
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan Outcome, 1)
	go func() { done <- h.run(ctx) }()

	time.Sleep(20 * time.Millisecond)
	cancel()

	select {
	case out := <-done:
		assert.Equal(t, ResultCancelled, out.Result)
	case <-time.After(time.Second):
		t.Fatal("Run did not return after cancel")
	}
	assert.True(t, h.gate.WaitIdle(context.Background()), "the pipeline is released")
	assert.Nil(t, h.lastResult())
}

func TestRun_GateReleasedElsewhereEndsTheRun(t *testing.T) {
	h := newHarness(t)
	h.gate.Release()
	out := h.run(context.Background())
	assert.Equal(t, ResultCancelled, out.Result)
	assert.Zero(t, h.convertCalls.Load())
}

func TestRun_QuickCheckVerdicts(t *testing.T) {
	quick := func(verdict string) QuickCheckFunc {
		done := make(chan struct{})
		close(done)
		return func() (<-chan struct{}, func() string) { return done, func() string { return verdict } }
	}

	t.Run("corruption skips", func(t *testing.T) {
		h := newHarness(t)
		h.deps.QuickCheck = quick("row 1 missing from index")
		out := h.run(context.Background())
		assert.Equal(t, ReasonIntegrityCheckFailed, out.Reason)
		assert.Zero(t, h.convertCalls.Load())
		assert.Equal(t, PhaseSkipped, h.gate.Snapshot().Phase)
	})
	t.Run("ok proceeds", func(t *testing.T) {
		h := newHarness(t)
		h.deps.QuickCheck = quick("ok")
		assert.Equal(t, ResultConverted, h.run(context.Background()).Result)
	})
	t.Run("a check that could not run proceeds", func(t *testing.T) {
		h := newHarness(t)
		h.deps.QuickCheck = quick("")
		assert.Equal(t, ResultConverted, h.run(context.Background()).Result)
	})
	t.Run("unregistered path proceeds", func(t *testing.T) {
		h := newHarness(t)
		h.deps.QuickCheck = func() (<-chan struct{}, func() string) { return nil, nil }
		assert.Equal(t, ResultConverted, h.run(context.Background()).Result)
	})
}

func TestRun_TheUIStaysNormalWhileTheQuickCheckIsPending(t *testing.T) {
	h := newHarness(t)
	release := make(chan struct{})
	h.deps.QuickCheck = func() (<-chan struct{}, func() string) {
		return release, func() string { return "ok" }
	}
	done := make(chan Outcome, 1)
	go func() { done <- h.run(context.Background()) }()

	time.Sleep(60 * time.Millisecond)
	assert.Equal(t, PhasePlanned, h.gate.Snapshot().Phase)
	assert.False(t, h.gate.Active(), "planned serves the UI normally")
	assert.True(t, h.gate.Deferring(), "but the pipeline and scheduled backups wait")

	close(release)
	select {
	case out := <-done:
		assert.Equal(t, ResultConverted, out.Result)
	case <-time.After(2 * time.Second):
		t.Fatal("Run did not finish after the quick_check completed")
	}
}

func TestRun_QuickCheckWaitIsSeparateFromThePlannedTimer(t *testing.T) {
	h := newHarness(t)
	h.deps.Timings.PlannedMaxWait = 40 * time.Millisecond
	h.deps.Timings.QuickCheckMaxWait = 250 * time.Millisecond
	h.deps.QuickCheck = func() (<-chan struct{}, func() string) {
		return make(chan struct{}), func() string { return "" } // never completes
	}
	start := time.Now()

	out := h.run(context.Background())

	assert.Equal(t, ResultConverted, out.Result, "both signals arrived, so PlannedMaxWait must not expire")
	assert.GreaterOrEqual(t, time.Since(start), 240*time.Millisecond, "the wait ran to QuickCheckMaxWait")
}

func TestRun_CancelDuringQuickCheckWait(t *testing.T) {
	h := newHarness(t)
	h.deps.QuickCheck = func() (<-chan struct{}, func() string) {
		return make(chan struct{}), func() string { return "" }
	}
	ctx, cancel := context.WithCancel(context.Background())
	go func() { time.Sleep(30 * time.Millisecond); cancel() }()
	assert.Equal(t, ResultCancelled, h.run(ctx).Result)
	assert.True(t, h.gate.WaitIdle(context.Background()))
}

func TestRun_ConnAcquireTimeoutSkipsAsDatabaseBusyAndReleases(t *testing.T) {
	h := newHarness(t)
	h.deps.Timings.ConnAcquireTimeout = 60 * time.Millisecond
	h.deps.Timings.MarkerWriteTimeout = 30 * time.Millisecond
	pinned, err := h.db.Conn(context.Background()) // a leaked connection
	require.NoError(t, err)

	out := h.run(context.Background())

	assert.Equal(t, ResultSkipped, out.Result)
	assert.Equal(t, ReasonDatabaseBusy, out.Reason)
	assert.Zero(t, h.convertCalls.Load())
	assert.Equal(t, PhaseSkipped, h.gate.Snapshot().Phase)
	assert.True(t, h.gate.WaitIdle(context.Background()), "the pipeline is released")

	require.NoError(t, pinned.Close())
	assert.Zero(t, h.attempts(), "a busy database is not a failed attempt")
	require.NoError(t, h.db.PingContext(context.Background()), "pool users proceed")
}

func TestRun_WriterLockProbe(t *testing.T) {
	t.Run("busy after the retries skips", func(t *testing.T) {
		h := newHarness(t)
		var probes atomic.Int32
		h.deps.Probe = func(context.Context, *sql.Conn) error {
			probes.Add(1)
			return ErrWriterBusy
		}
		out := h.run(context.Background())
		assert.Equal(t, ReasonDatabaseBusy, out.Reason)
		assert.Equal(t, 1+h.deps.Timings.ProbeRetries, int(probes.Load()))
		assert.Zero(t, h.convertCalls.Load())
		assert.Zero(t, h.attempts())
		require.NoError(t, h.db.PingContext(context.Background()), "the connection was released")
	})
	t.Run("busy then free converts", func(t *testing.T) {
		h := newHarness(t)
		var probes atomic.Int32
		h.deps.Probe = func(context.Context, *sql.Conn) error {
			if probes.Add(1) == 1 {
				return ErrWriterBusy
			}
			return nil
		}
		assert.Equal(t, ResultConverted, h.run(context.Background()).Result)
	})
	t.Run("another error fails and is counted", func(t *testing.T) {
		h := newHarness(t)
		h.deps.Probe = func(context.Context, *sql.Conn) error { return errors.New("disk I/O error") }
		out := h.run(context.Background())
		assert.Equal(t, ResultFailed, out.Result)
		assert.Zero(t, h.convertCalls.Load())
		assert.Equal(t, 1, h.attempts())
		assert.Equal(t, PhaseFailed, h.gate.Snapshot().Phase)
	})
	t.Run("cancel while waiting between probes", func(t *testing.T) {
		h := newHarness(t)
		h.deps.Timings.ProbeRetryGap = time.Minute
		ctx, cancel := context.WithCancel(context.Background())
		h.deps.Probe = func(context.Context, *sql.Conn) error {
			go func() { time.Sleep(20 * time.Millisecond); cancel() }()
			return ErrWriterBusy
		}
		assert.Equal(t, ResultCancelled, h.run(ctx).Result)
		assert.True(t, h.gate.WaitIdle(context.Background()))
	})
}

func TestRun_FailedConversionIsCountedAndClearsTheMarker(t *testing.T) {
	h := newHarness(t)
	h.deps.Convert = func(context.Context, *sql.Conn) error { return errors.New("database or disk is full") }

	out := h.run(context.Background())

	assert.Equal(t, ResultFailed, out.Result)
	require.Error(t, out.Err)
	assert.Equal(t, PhaseFailed, h.gate.Snapshot().Phase)
	assert.False(t, h.markerPresent())
	assert.Equal(t, 1, h.attempts())
	assert.Equal(t, ResultFailed, h.lastResult().Outcome)

	h2 := h
	h2.gate = NewGate()
	h2.gate.MarkPlanned()
	h2.gate.MarkListenerBound()
	h2.gate.ConfigDone(true)
	h2.deps.Gate = h2.gate
	h2.run(context.Background())
	assert.Equal(t, 2, h.attempts(), "consecutive failures accumulate")
}

func TestRun_CancelInterruptsTheRebuild(t *testing.T) {
	h := newHarness(t)
	started := make(chan struct{})
	h.deps.Convert = func(ctx context.Context, _ *sql.Conn) error {
		close(started)
		<-ctx.Done()
		return errors.New("interrupted (9)")
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan Outcome, 1)
	go func() { done <- h.run(ctx) }()
	<-started
	cancel()

	var out Outcome
	select {
	case out = <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("Run did not return")
	}
	assert.Equal(t, ResultInterrupted, out.Result)
	assert.False(t, h.markerPresent(), "the marker is cleared through the detached context")
	assert.Zero(t, h.attempts(), "an interruption is not a failed attempt")
	assert.Equal(t, ResultInterrupted, h.lastResult().Outcome)
	assert.True(t, h.gate.WaitIdle(context.Background()))
	assert.Zero(t, h.checkpointCalls.Load(), "no checkpoint after an interrupted conversion")
}

// A cancel that lands in VACUUM's uninterruptible copy-back tail: the
// conversion completes and Convert returns nil although ctx is cancelled.
func TestRun_NilConvertWithACancelledContextIsConverted(t *testing.T) {
	h := newHarness(t)
	started := make(chan struct{})
	h.deps.Convert = func(ctx context.Context, _ *sql.Conn) error {
		close(started)
		<-ctx.Done()
		time.Sleep(30 * time.Millisecond) // ignores the cancel and finishes
		return nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan Outcome, 1)
	go func() { done <- h.run(ctx) }()
	<-started
	cancel()

	var out Outcome
	select {
	case out = <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("Run did not return")
	}
	assert.Equal(t, ResultConverted, out.Result, "decided by the Convert result, not by ctx.Err()")
	assert.False(t, h.markerPresent())
	assert.Zero(t, h.attempts())
	assert.Equal(t, ResultConverted, h.lastResult().Outcome)
	assert.Equal(t, int32(1), h.checkpointCalls.Load(), "a single checkpoint attempt")
	assert.Equal(t, PhaseDone, h.gate.Snapshot().Phase)
}

// 2b: the result and the marker clear are written BEFORE the single checkpoint
// attempt, so they survive a checkpoint that never returns within the wait.
func TestRun_CancelledPathWritesResultAndClearsMarkerBeforeTheCheckpoint(t *testing.T) {
	h := newHarness(t)
	started := make(chan struct{})
	h.deps.Convert = func(ctx context.Context, _ *sql.Conn) error {
		close(started)
		<-ctx.Done()
		return nil
	}
	var sawMarkerAtCheckpoint, sawResultAtCheckpoint atomic.Bool
	entered := make(chan struct{})
	release := make(chan struct{})
	h.deps.Checkpoint = func(context.Context, Querier) (bool, error) {
		h.checkpointCalls.Add(1)
		marker := settingFound(t, h.db, keyInProgress)
		result := settingFound(t, h.db, keyLastResult)
		sawMarkerAtCheckpoint.Store(marker)
		sawResultAtCheckpoint.Store(result)
		close(entered)
		<-release // a checkpoint that does not return
		return false, nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan Outcome, 1)
	go func() { done <- h.run(ctx) }()
	<-started
	cancel()

	select {
	case <-entered:
	case <-time.After(3 * time.Second):
		t.Fatal("the checkpoint was never attempted")
	}
	// Observed from this (second) goroutine while Run is stuck in the checkpoint.
	assert.False(t, h.markerPresent(), "the marker is cleared even though the checkpoint never returned")
	assert.NotNil(t, h.lastResult(), "last_result was written before the checkpoint")
	assert.False(t, sawMarkerAtCheckpoint.Load(), "the marker was already cleared when the checkpoint began")
	assert.True(t, sawResultAtCheckpoint.Load(), "last_result was already written when the checkpoint began")

	close(release)
	out := <-done
	assert.Equal(t, ResultConverted, out.Result)
	assert.Equal(t, int32(1), h.checkpointCalls.Load(), "no retry or backoff on the cancelled path")
}

func TestRun_CancelledPathWithBusyCheckpointIsPendingAndNeverRetries(t *testing.T) {
	h := newHarness(t)
	h.deps.Convert = func(ctx context.Context, _ *sql.Conn) error { <-ctx.Done(); return nil }
	h.deps.Checkpoint = func(context.Context, Querier) (bool, error) {
		h.checkpointCalls.Add(1)
		return true, nil // a reader pins the WAL
	}
	ctx, cancel := context.WithCancel(context.Background())
	go func() { time.Sleep(30 * time.Millisecond); cancel() }()

	out := h.run(ctx)

	assert.Equal(t, ResultConvertedPendingCheckpoint, out.Result)
	assert.Equal(t, int32(1), h.checkpointCalls.Load())
	assert.Equal(t, ResultConvertedPendingCheckpoint, h.lastResult().Outcome)
	assert.False(t, h.markerPresent())
}

func TestRun_CancelledPathCheckpointErrorIsPending(t *testing.T) {
	h := newHarness(t)
	h.deps.Convert = func(ctx context.Context, _ *sql.Conn) error { <-ctx.Done(); return nil }
	h.deps.Checkpoint = func(context.Context, Querier) (bool, error) { return false, errors.New("disk I/O error") }
	ctx, cancel := context.WithCancel(context.Background())
	go func() { time.Sleep(30 * time.Millisecond); cancel() }()
	assert.Equal(t, ResultConvertedPendingCheckpoint, h.run(ctx).Result)
}

func TestRun_NormalPathRetriesABusyCheckpointThenSucceeds(t *testing.T) {
	h := newHarness(t)
	h.deps.Checkpoint = func(context.Context, Querier) (bool, error) {
		return h.checkpointCalls.Add(1) < 3, nil
	}
	out := h.run(context.Background())
	assert.Equal(t, ResultConverted, out.Result)
	assert.Equal(t, int32(3), h.checkpointCalls.Load())
}

func TestRun_NormalPathGivesUpAfterTheBoundedRetries(t *testing.T) {
	h := newHarness(t)
	h.deps.Checkpoint = func(context.Context, Querier) (bool, error) {
		h.checkpointCalls.Add(1)
		return false, errors.New("locked")
	}
	out := h.run(context.Background())
	assert.Equal(t, ResultConvertedPendingCheckpoint, out.Result)
	assert.Equal(t, 1+h.deps.Timings.CheckpointRetries, int(h.checkpointCalls.Load()))
	assert.Equal(t, PhaseDone, h.gate.Snapshot().Phase, "the database is converted; the pruner finishes the shrink")
}

func TestRun_CancelDuringCheckpointBackoffStopsRetrying(t *testing.T) {
	h := newHarness(t)
	h.deps.Timings.CheckpointBackoff = time.Minute
	h.deps.Timings.CheckpointBackoffCap = time.Minute
	ctx, cancel := context.WithCancel(context.Background())
	h.deps.Checkpoint = func(context.Context, Querier) (bool, error) {
		h.checkpointCalls.Add(1)
		go func() { time.Sleep(20 * time.Millisecond); cancel() }()
		return true, nil
	}
	out := h.run(ctx)
	assert.Equal(t, ResultConvertedPendingCheckpoint, out.Result)
	assert.Equal(t, int32(1), h.checkpointCalls.Load())
}

func TestRun_PanicInConvertIsRecoveredAndReleasesTheGate(t *testing.T) {
	h := newHarness(t)
	h.deps.Convert = func(context.Context, *sql.Conn) error { panic("boom") }

	var out Outcome
	require.NotPanics(t, func() { out = h.run(context.Background()) })

	assert.Equal(t, ResultFailed, out.Result)
	assert.Equal(t, ReasonInternalError, out.Reason)
	assert.Equal(t, PhaseFailed, h.gate.Snapshot().Phase)
	assert.True(t, h.gate.WaitIdle(context.Background()))
	assert.True(t, h.gate.WaitRunner(time.Millisecond))
}

func TestRun_MissingConvertFailsWithoutCounting(t *testing.T) {
	h := newHarness(t)
	h.deps.Convert = nil
	out := h.run(context.Background())
	assert.Equal(t, ResultFailed, out.Result)
	assert.ErrorIs(t, out.Err, ErrNoConvert)
	assert.Zero(t, h.attempts())
}

// A failure before the conversion starts is a real failed attempt: the counter
// records it so a start that cannot even begin backs off after
// MaxConvertAttempts. A busy marker write is a retry-friendly skip instead.
func TestRun_PreConversionFailuresAreCounted(t *testing.T) {
	failMarkerWith := func(h *harness, message string) {
		mustExec(t, h.db, `CREATE TRIGGER no_marker BEFORE INSERT ON settings `+
			`WHEN NEW."key" = 'maintenance.in_progress' BEGIN SELECT RAISE(ABORT, '`+message+`'); END`)
	}
	tests := []struct {
		name       string
		arrange    func(h *harness)
		wantResult Result
		wantReason Reason
		wantCount  int
	}{
		{
			name: "inspect fails",
			arrange: func(h *harness) {
				// The file vanishes after the run identified it, so only Inspect's stat fails.
				h.deps.Probe = func(context.Context, *sql.Conn) error {
					return os.Rename(h.path, h.path+".moved")
				}
			},
			wantResult: ResultFailed, wantReason: ReasonConversionFailed, wantCount: 1,
		},
		{
			name: "probe fails for a reason other than a busy writer",
			arrange: func(h *harness) {
				h.deps.Probe = func(context.Context, *sql.Conn) error { return errors.New("disk I/O error") }
			},
			wantResult: ResultFailed, wantReason: ReasonConversionFailed, wantCount: 1,
		},
		{
			name:       "marker write fails",
			arrange:    func(h *harness) { failMarkerWith(h, "readonly") },
			wantResult: ResultFailed, wantReason: ReasonConversionFailed, wantCount: 1,
		},
		{
			name:       "marker write hits a busy database",
			arrange:    func(h *harness) { failMarkerWith(h, "database is locked") },
			wantResult: ResultSkipped, wantReason: ReasonDatabaseBusy, wantCount: 0,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			h := flagHarness(t)
			tc.arrange(h)

			out := h.run(context.Background())

			assert.Equal(t, tc.wantResult, out.Result)
			assert.Equal(t, tc.wantReason, out.Reason)
			assert.Zero(t, h.convertCalls.Load(), "no VACUUM without a marker")
			assert.False(t, h.markerPresent())
			assert.Equal(t, tc.wantCount, h.attempts())
			assert.True(t, h.flagSet(), "a pre-conversion outcome keeps the request; the back-off bounds the retries")
			assert.True(t, h.gate.WaitIdle(context.Background()))
		})
	}
}

// With nothing left to record (the table is gone) the count is unobservable by
// design: the run must still fail cleanly, once, without panicking.
func TestRun_MarkerWriteFailureFailsWithoutConverting(t *testing.T) {
	h := newHarness(t)
	_, err := h.db.Exec("DROP TABLE settings")
	require.NoError(t, err)
	logs := captureLogs(t)

	out := h.run(context.Background())

	assert.Equal(t, ResultFailed, out.Result)
	assert.Zero(t, h.convertCalls.Load(), "no VACUUM without a marker")
	assert.Equal(t, PhaseFailed, h.gate.Snapshot().Phase)
	assert.Contains(t, logs.String(), "could not record the result")
}

func TestRun_DefaultsWorkAgainstARealDatabase(t *testing.T) {
	h := newHarness(t)
	var converted atomic.Bool
	out := Run(context.Background(), Deps{
		DB:      h.db,
		DBPath:  h.path,
		Gate:    h.gate,
		Convert: func(context.Context, *sql.Conn) error { converted.Store(true); return nil },
	})
	assert.Equal(t, ResultConverted, out.Result)
	assert.True(t, converted.Load())
	assert.Equal(t, ResultConverted, h.lastResult().Outcome)
}

func TestRun_ReleasesAWaiterQueuedBehindTheGate(t *testing.T) {
	h := newHarness(t)
	var wg sync.WaitGroup
	var released atomic.Bool
	wg.Add(1)
	go func() {
		defer wg.Done()
		if h.gate.WaitIdle(context.Background()) {
			released.Store(true)
		}
	}()
	h.run(context.Background())
	wg.Wait()
	assert.True(t, released.Load())
}

// codedError mimics the driver's error type, which exposes the SQLite result
// code through Code().
type codedError struct {
	code int
	msg  string
}

func (e *codedError) Error() string { return e.msg }
func (e *codedError) Code() int     { return e.code }

func TestIsWriterBusy(t *testing.T) {
	tests := []struct {
		name string
		err  error
		want bool
	}{
		{"nil", nil, false},
		{"busy text from the driver", errors.New("database is locked (5) (SQLITE_BUSY)"), true},
		{"bare busy name", errors.New("SQLITE_BUSY"), true},
		{"locked text", errors.New("database is locked"), true},
		{"unrelated text", errors.New("disk I/O error"), false},
		{"busy code", &codedError{code: 5, msg: "opaque"}, true},
		{"busy_recovery extended code", &codedError{code: 261, msg: "opaque"}, true},
		{"busy_snapshot extended code", &codedError{code: 517, msg: "opaque"}, true},
		{"locked code is another condition", &codedError{code: 6, msg: "opaque"}, false},
		{"io error code", &codedError{code: 10, msg: "opaque"}, false},
		{"busy code wrapped with %w", fmt.Errorf("probe: %w", &codedError{code: 5, msg: "opaque"}), true},
		{"other code wrapped with %w", fmt.Errorf("probe: %w", &codedError{code: 6, msg: "opaque"}), false},
		{"other code whose text says busy", &codedError{code: 6, msg: "SQLITE_BUSY"}, true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, isWriterBusy(tc.err))
		})
	}
}

func TestProbeWriterLock(t *testing.T) {
	db, path := newSettingsDB(t)
	conn, err := db.Conn(context.Background())
	require.NoError(t, err)
	defer func() { _ = conn.Close() }()

	t.Run("free database passes and restores the busy timeout", func(t *testing.T) {
		require.NoError(t, ProbeWriterLock(context.Background(), conn))
		var timeout int
		require.NoError(t, conn.QueryRowContext(context.Background(), "PRAGMA busy_timeout").Scan(&timeout))
		assert.Equal(t, busyTimeoutMillis, timeout)
	})

	other := openScratch(t, path, 0)
	t.Run("a concurrent writer fails the probe", func(t *testing.T) {
		otherConn, err := other.Conn(context.Background())
		require.NoError(t, err)
		_, err = otherConn.ExecContext(context.Background(), "BEGIN IMMEDIATE")
		require.NoError(t, err)
		defer func() {
			_, _ = otherConn.ExecContext(context.Background(), "ROLLBACK")
			_ = otherConn.Close()
		}()

		assert.ErrorIs(t, ProbeWriterLock(context.Background(), conn), ErrWriterBusy)
	})

	t.Run("a concurrent reader does not", func(t *testing.T) {
		otherConn, err := other.Conn(context.Background())
		require.NoError(t, err)
		_, err = otherConn.ExecContext(context.Background(), "BEGIN")
		require.NoError(t, err)
		var n int
		require.NoError(t, otherConn.QueryRowContext(context.Background(), "SELECT count(*) FROM settings").Scan(&n))
		defer func() {
			_, _ = otherConn.ExecContext(context.Background(), "ROLLBACK")
			_ = otherConn.Close()
		}()

		assert.NoError(t, ProbeWriterLock(context.Background(), conn))
	})

	t.Run("a probe inside a transaction is an error, not a busy signal", func(t *testing.T) {
		_, err := conn.ExecContext(context.Background(), "BEGIN")
		require.NoError(t, err)
		defer func() { _, _ = conn.ExecContext(context.Background(), "ROLLBACK") }()

		err = ProbeWriterLock(context.Background(), conn)
		require.Error(t, err)
		assert.NotErrorIs(t, err, ErrWriterBusy)
	})

	t.Run("a closed connection is an error", func(t *testing.T) {
		require.NoError(t, conn.Close())
		require.Error(t, ProbeWriterLock(context.Background(), conn))
	})
}

// flagHarness returns a harness whose database has the user's request set.
func flagHarness(t *testing.T) *harness {
	t.Helper()
	h := newHarness(t)
	require.NoError(t, NewStore(h.db).SetFlag(context.Background()))
	return h
}

func (h *harness) flagSet() bool {
	h.t.Helper()
	on, err := NewStore(h.db).FlagRequested(context.Background())
	require.NoError(h.t, err)
	return on
}

// L2: the flag is consumed by a conversion that reached a terminal outcome and
// survives every run that merely skipped or was interrupted.
func TestRun_FlagIsConsumedByAConversionAndByACountedFailure(t *testing.T) {
	t.Run("converted", func(t *testing.T) {
		h := flagHarness(t)
		assert.Equal(t, ResultConverted, h.run(context.Background()).Result)
		assert.False(t, h.flagSet())
	})
	t.Run("converted but the checkpoint stays busy", func(t *testing.T) {
		h := flagHarness(t)
		h.deps.Checkpoint = func(context.Context, Querier) (bool, error) { return true, nil }
		assert.Equal(t, ResultConvertedPendingCheckpoint, h.run(context.Background()).Result)
		assert.False(t, h.flagSet())
	})
	t.Run("failed and counted", func(t *testing.T) {
		h := flagHarness(t)
		h.deps.Convert = func(context.Context, *sql.Conn) error { return errors.New("disk full") }
		assert.Equal(t, ResultFailed, h.run(context.Background()).Result)
		assert.False(t, h.flagSet(), "a counted failure consumed the request; the counter now governs retries")
		assert.Equal(t, 1, h.attempts())
	})
	t.Run("failed before the conversion started", func(t *testing.T) {
		h := flagHarness(t)
		h.deps.Probe = func(context.Context, *sql.Conn) error { return errors.New("disk I/O error") }
		assert.Equal(t, ResultFailed, h.run(context.Background()).Result)
		assert.True(t, h.flagSet(), "a pre-conversion failure is counted but keeps the request")
		assert.Equal(t, 1, h.attempts())
	})
}

func TestRun_FlagSurvivesEverySkipAndInterruption(t *testing.T) {
	t.Run("database busy", func(t *testing.T) {
		h := flagHarness(t)
		h.deps.Probe = func(context.Context, *sql.Conn) error { return ErrWriterBusy }
		out := h.run(context.Background())
		assert.Equal(t, ReasonDatabaseBusy, out.Reason)
		assert.True(t, h.flagSet())
	})
	t.Run("caddy not ready", func(t *testing.T) {
		h := flagHarness(t)
		h.gate.ConfigDone(false)
		assert.Equal(t, ReasonCaddyNotReady, h.run(context.Background()).Reason)
		assert.True(t, h.flagSet())
	})
	t.Run("integrity check failed", func(t *testing.T) {
		h := flagHarness(t)
		h.deps.QuickCheck = func() (<-chan struct{}, func() string) {
			done := make(chan struct{})
			close(done)
			return done, func() string { return "row 1 missing from index" }
		}
		assert.Equal(t, ReasonIntegrityCheckFailed, h.run(context.Background()).Reason)
		assert.True(t, h.flagSet())
	})
	t.Run("interrupted by shutdown", func(t *testing.T) {
		h := flagHarness(t)
		started := make(chan struct{})
		h.deps.Convert = func(ctx context.Context, _ *sql.Conn) error {
			close(started)
			<-ctx.Done()
			return errors.New("interrupted (9)")
		}
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan Outcome, 1)
		go func() { done <- h.run(ctx) }()
		<-started
		cancel()
		assert.Equal(t, ResultInterrupted, (<-done).Result)
		assert.True(t, h.flagSet(), "an interrupted run did not consume the request")
	})
}

// A successful conversion ends the streak of failures.
func TestRun_SuccessResetsTheAttemptCounter(t *testing.T) {
	h := newHarness(t)
	mustRecordFailure(t, NewStore(h.db), h.fileID)
	mustRecordFailure(t, NewStore(h.db), h.fileID)

	assert.Equal(t, ResultConverted, h.run(context.Background()).Result)
	assert.Zero(t, h.attempts())
}

// File-size verification: a conversion whose file did not shrink is durable
// but is not reported as converted.
func TestRun_FileThatDidNotShrinkIsConvertedPendingCheckpoint(t *testing.T) {
	h := newHarness(t)
	fillScratch(t, h.db, 600, 100000, 3)                                   // two thirds of a 60 MB file are free
	h.deps.Convert = func(context.Context, *sql.Conn) error { return nil } // "converts" without shrinking

	out := h.run(context.Background())

	assert.Equal(t, ResultConvertedPendingCheckpoint, out.Result)
	assert.Equal(t, PhaseDone, h.gate.Snapshot().Phase)
	assert.Equal(t, ResultConvertedPendingCheckpoint, h.lastResult().Outcome)
	assert.False(t, h.markerPresent())
}

func TestRun_RealConvertShrinksTheFileAndIsVerifiedBySize(t *testing.T) {
	h := newHarness(t)
	fillScratch(t, h.db, 600, 100000, 3)
	h.deps.Convert = Convert
	h.deps.Checkpoint = nil // the real wal_checkpoint(TRUNCATE)
	before := fileSize(t, h.path)

	out := h.run(context.Background())

	require.Equal(t, ResultConverted, out.Result, "err: %v", out.Err)
	assert.Less(t, fileSize(t, h.path), before/2)
	assert.Greater(t, out.BytesBefore, out.BytesAfter)
	assert.EqualValues(t, AutoVacuumIncremental, pragmaInt(t, h.db, "auto_vacuum"))
	integrityOK(t, h.db)
	assert.Zero(t, h.attempts())
	assert.False(t, h.markerPresent())
}

// A shutdown that lands just as the conversion starts (before the marker is
// written) is a stop, not a failure: nothing was converted and nothing counts.
func TestRun_CancelJustBeforeTheConversionStartsIsNotAFailure(t *testing.T) {
	h := flagHarness(t)
	ctx, cancel := context.WithCancel(context.Background())
	h.deps.DBPath = h.path + ".missing" // the statistics read fails, as a cancelled statement would
	h.deps.Probe = func(context.Context, *sql.Conn) error {
		cancel()
		return nil
	}

	out := h.run(ctx)

	assert.Equal(t, ResultCancelled, out.Result)
	assert.Equal(t, ReasonShuttingDown, out.Reason)
	assert.Zero(t, h.convertCalls.Load())
	assert.Zero(t, h.attempts())
	assert.False(t, h.markerPresent())
	assert.True(t, h.flagSet())
	assert.True(t, h.gate.WaitIdle(context.Background()))
}

// A file that cannot be measured after the conversion cannot be verified, so
// the result is reported as pending, never as converted.
func TestRun_UnverifiableFileSizeIsConvertedPendingCheckpoint(t *testing.T) {
	h := newHarness(t)
	h.deps.Convert = func(context.Context, *sql.Conn) error {
		return os.Remove(h.path) // the open connection keeps the data; the path is gone
	}

	out := h.run(context.Background())

	assert.Equal(t, ResultConvertedPendingCheckpoint, out.Result)
	assert.Equal(t, PhaseDone, h.gate.Snapshot().Phase)
}

// GH #1438: the run that exhausts the failure budget drops the user's request
// in the same persist, so no window exists in which the request is still set
// while the next boot will discard it.
func TestRun_KeptFlagFailureThatExhaustsTheBudgetDropsTheRequest(t *testing.T) {
	failProbe := func(h *harness) {
		h.deps.Probe = func(context.Context, *sql.Conn) error { return errors.New("disk I/O error") }
	}
	t.Run("the last allowed failure clears the request", func(t *testing.T) {
		h := flagHarness(t)
		for range MaxConvertAttempts - 1 {
			mustRecordFailure(t, NewStore(h.db), h.fileID)
		}
		failProbe(h)

		assert.Equal(t, ResultFailed, h.run(context.Background()).Result)

		assert.Equal(t, MaxConvertAttempts, h.attempts())
		assert.False(t, h.flagSet(), "the next boot would discard the request, so it is dropped now")
	})
	t.Run("a failure with tries left keeps the request", func(t *testing.T) {
		h := flagHarness(t)
		for range MaxConvertAttempts - 2 {
			mustRecordFailure(t, NewStore(h.db), h.fileID)
		}
		failProbe(h)

		assert.Equal(t, ResultFailed, h.run(context.Background()).Result)

		assert.Equal(t, MaxConvertAttempts-1, h.attempts())
		assert.True(t, h.flagSet())
	})
	t.Run("a clear that cannot be written is logged and the run still settles", func(t *testing.T) {
		h := flagHarness(t)
		for range MaxConvertAttempts - 1 {
			mustRecordFailure(t, NewStore(h.db), h.fileID)
		}
		failProbe(h)
		mustExec(t, h.db, `CREATE TRIGGER keep_flag BEFORE DELETE ON settings
			WHEN OLD."key" = 'maintenance.compact_requested' BEGIN SELECT RAISE(ABORT, 'readonly'); END`)
		logs := captureLogs(t)

		assert.Equal(t, ResultFailed, h.run(context.Background()).Result)

		assert.Equal(t, MaxConvertAttempts, h.attempts())
		assert.True(t, h.flagSet())
		assert.NotNil(t, h.lastResult())
		assert.Contains(t, logs.String(), "could not record the result")
	})
}

func (h *harness) interruptions() int {
	h.t.Helper()
	return h.state().Interruptions
}

// interruptedRun runs the harness with a conversion that is stopped mid-way by
// the context, the way an orderly SIGTERM stops it.
func interruptedRun(h *harness) Outcome {
	h.t.Helper()
	started := make(chan struct{})
	h.deps.Convert = func(ctx context.Context, _ *sql.Conn) error {
		close(started)
		<-ctx.Done()
		return errors.New("interrupted (9)")
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan Outcome, 1)
	go func() { done <- h.run(ctx) }()
	<-started
	cancel()
	return <-done
}

// GH #1436: an orderly stop mid-conversion is not a failed attempt, but it is
// counted separately so a restart loop cannot retry forever.
func TestRun_InterruptedConversionRecordsOneInterruptionAndNoFailure(t *testing.T) {
	h := flagHarness(t)

	out := interruptedRun(h)

	assert.Equal(t, ResultInterrupted, out.Result)
	assert.Equal(t, 1, h.interruptions())
	assert.Zero(t, h.attempts())
	assert.False(t, h.markerPresent())
	assert.True(t, h.flagSet(), "below the limit the request stays for the next start")
	require.NotNil(t, h.lastResult())
	assert.Equal(t, ResultInterrupted, h.lastResult().Outcome)
}

func TestRun_TheInterruptionThatExhaustsTheBudgetBacksOffAndDropsTheRequest(t *testing.T) {
	h := flagHarness(t)
	for range MaxInterruptedRuns - 1 {
		mustRecordInterruption(t, NewStore(h.db), h.fileID)
	}

	assert.Equal(t, ResultInterrupted, interruptedRun(h).Result)

	st := h.state()
	assert.Equal(t, MaxInterruptedRuns, st.Interruptions)
	assert.False(t, h.flagSet(), "the next boot would discard the request, so it is dropped now")
	d := Decide(Inputs{EnvMode: config.DBCompactAuto, Attempts: st.Attempts, Interruptions: st.Interruptions, Stats: statsWith(128000, 64000)})
	assert.Equal(t, ReasonTooManyFailures, d.Reason)
}

func TestRun_FourInterruptionsStillRetry(t *testing.T) {
	h := flagHarness(t)
	for range MaxInterruptedRuns - 2 {
		mustRecordInterruption(t, NewStore(h.db), h.fileID)
	}

	assert.Equal(t, ResultInterrupted, interruptedRun(h).Result)

	st := h.state()
	assert.Equal(t, MaxInterruptedRuns-1, st.Interruptions)
	assert.True(t, h.flagSet())
	d := Decide(Inputs{EnvMode: config.DBCompactAuto, FlagRequested: true, Attempts: st.Attempts, Interruptions: st.Interruptions, Stats: statsWith(128000, 64000)})
	assert.True(t, d.Run)
}

func TestRun_InterruptionsAndFailuresKeepSeparateCounters(t *testing.T) {
	t.Run("an interruption keeps the failed attempts", func(t *testing.T) {
		h := newHarness(t)
		mustRecordFailure(t, NewStore(h.db), h.fileID)
		mustRecordInterruption(t, NewStore(h.db), h.fileID)

		assert.Equal(t, ResultInterrupted, interruptedRun(h).Result)

		st := h.state()
		assert.Equal(t, 1, st.Attempts)
		assert.Equal(t, 2, st.Interruptions)
	})
	t.Run("a failed attempt keeps the interruptions", func(t *testing.T) {
		h := newHarness(t)
		mustRecordFailure(t, NewStore(h.db), h.fileID)
		mustRecordInterruption(t, NewStore(h.db), h.fileID)
		h.deps.Convert = func(context.Context, *sql.Conn) error { return errors.New("disk full") }

		assert.Equal(t, ResultFailed, h.run(context.Background()).Result)

		st := h.state()
		assert.Equal(t, 2, st.Attempts)
		assert.Equal(t, 1, st.Interruptions)
	})
}

func TestRun_SuccessResetsTheInterruptionCounter(t *testing.T) {
	h := newHarness(t)
	mustRecordInterruption(t, NewStore(h.db), h.fileID)
	mustRecordInterruption(t, NewStore(h.db), h.fileID)

	assert.Equal(t, ResultConverted, h.run(context.Background()).Result)
	assert.Zero(t, h.interruptions())
}

func TestRun_CancelledBeforeAnyWorkCountsNoInterruption(t *testing.T) {
	h := newHarness(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	assert.Equal(t, ResultCancelled, h.run(ctx).Result)
	assert.Zero(t, h.interruptions())
	assert.Zero(t, h.attempts())
}

func TestRun_AnInterruptionThatCannotBeRecordedStillSettlesTheRun(t *testing.T) {
	h := flagHarness(t)
	mustExec(t, h.db, `CREATE TRIGGER deny_attempts BEFORE INSERT ON settings
		WHEN NEW."key" = 'maintenance.attempts' BEGIN SELECT RAISE(ABORT, 'denied'); END`)
	logs := captureLogs(t)

	assert.Equal(t, ResultInterrupted, interruptedRun(h).Result)

	assert.False(t, h.markerPresent())
	assert.Equal(t, ResultInterrupted, h.lastResult().Outcome)
	assert.Contains(t, logs.String(), "could not record the result")
}
