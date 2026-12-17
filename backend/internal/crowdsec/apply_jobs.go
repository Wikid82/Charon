package crowdsec

import (
	"context"
	"errors"
	"fmt"
	"os"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/styxworks/charon/backend/internal/logger"
	"github.com/styxworks/charon/backend/internal/models"
	"github.com/styxworks/charon/backend/internal/util"
)

// Defaults of the background hub preset install (#1615).
const (
	// ApplyJobMaxDuration is the time limit of one background install, rollback excluded.
	ApplyJobMaxDuration = 30 * time.Minute
	// ApplyJobProgressInterval is how often the installed-item count is scanned and written.
	ApplyJobProgressInterval = 2 * time.Second

	applyJobDBTimeout = 10 * time.Second
)

// ErrApplyJobBusy is returned by Start when another job holds the busy flag or a request holds the manager (Hold).
var ErrApplyJobBusy = errors.New("crowdsec is busy with another long operation")

// ErrApplyJobNotConfigured is returned by Start when Configure has not supplied the repository and apply function.
var ErrApplyJobNotConfigured = errors.New("crowdsec apply job manager is not configured")

// ErrApplyJobNotActive is returned by Cancel when the job row is active but this process runs no such job (a
// leftover of a crashed process that startup recovery has not failed yet).
var ErrApplyJobNotActive = errors.New("crowdsec apply job is not running")

// ErrApplyJobShutdown is returned by Start once the manager has been shut down.
var ErrApplyJobShutdown = errors.New("crowdsec apply job manager is shut down")

// ApplyFunc runs one preset apply. HubService.ApplyWith is the production implementation; tests substitute it.
type ApplyFunc func(ctx context.Context, req ApplyRequest) (ApplyResult, error)

// ApplyJobConfig wires the manager to its storage and to the apply it runs.
type ApplyJobConfig struct {
	Repo  *ApplyJobRepository
	Apply ApplyFunc
	// CountItems returns the number of hub items installed right now; the job reports the growth since the
	// install phase began. Nil disables progress counting.
	CountItems func() int
	// PruneSnapshots, when set, prunes the data directory snapshots after startup recovery; protect lists the
	// snapshots of jobs whose recovery did not complete, which must survive for manual recovery.
	PruneSnapshots func(protect []string)
	// CountDownloaded returns the number of hub item files present in the hub tree. cscli downloads every item
	// of a collection before it enables (links) any of them, so this is the only count that advances during a
	// long install; the live progress is the larger growth of the two counts. Nil disables it.
	CountDownloaded func() int
	// ProgressInterval and MaxDuration default to ApplyJobProgressInterval and ApplyJobMaxDuration.
	ProgressInterval time.Duration
	MaxDuration      time.Duration
	// Now overrides the clock of the repository (tests).
	Now func() time.Time
	// OnFinish, when set, is called with the stored final job after its last write and before the busy flag is
	// released. A panic in it is logged and never affects the job.
	OnFinish func(job models.CrowdsecApplyJob)
}

// HubApplyConfig returns the production configuration: svc.ApplyWith and a scan of the installed hub items.
func HubApplyConfig(svc *HubService, repo *ApplyJobRepository) ApplyJobConfig {
	return ApplyJobConfig{
		Repo:  repo,
		Apply: svc.ApplyWith,
		CountItems: func() int {
			items, err := InstalledHubItems(svc.DataDir)
			if err != nil {
				return 0
			}
			return len(items)
		},
		CountDownloaded: func() int { return CountDownloadedHubFiles(svc.DataDir) },
	}
}

// ApplyJobRequest names the preset a job installs.
type ApplyJobRequest struct {
	Slug     string
	Type     string
	CacheKey string
	// ItemSHA256 is the optional digest the caller saw at pull time.
	ItemSHA256 string
}

// activeApplyJob is the in-memory side of the job that holds the busy flag.
type activeApplyJob struct {
	id     string
	cancel context.CancelFunc

	mu          sync.Mutex
	phase       string
	baseline    int
	baselineDL  int
	lastWritten int
}

func (a *activeApplyJob) setPhase(phase string) {
	a.mu.Lock()
	a.phase = phase
	a.mu.Unlock()
}

// ApplyJobManager holds the busy flag of the background hub preset install (#1615) and runs the jobs. While
// a job holds the flag, every handler that changes DataDir or the engine process answers 409 crowdsec_busy
// instead of waiting. Requests that change DataDir take a hold (Hold) while they run, and a job cannot start
// while any hold is out. The job itself runs without any lock; the flag and the holds only decide who may
// start and who must wait. m.mu is a leaf lock: nothing else is acquired while it is held.
type ApplyJobManager struct {
	// rootCtx is the manager-lifetime context every job derives from; Shutdown cancels it. It is never an
	// HTTP request context.
	rootCtx    context.Context
	rootCancel context.CancelFunc
	wg         sync.WaitGroup

	mu        sync.Mutex
	jobID     string
	busy      bool
	published bool // jobID is named only once its row is recorded (publishedJobID); until then it is withheld
	holds     int  // requests and restores holding the manager (Hold); a job waits while any is out
	closed    bool // set by Shutdown; Start refuses afterwards
	cfg       ApplyJobConfig
	active    *activeApplyJob
}

// NewApplyJobManager returns a manager with no active job and no holds. Configure must be called before Start.
func NewApplyJobManager() *ApplyJobManager {
	ctx, cancel := context.WithCancel(context.Background())
	return &ApplyJobManager{rootCtx: ctx, rootCancel: cancel}
}

// Configure supplies the repository and apply function; defaults fill the unset limits.
func (m *ApplyJobManager) Configure(cfg ApplyJobConfig) {
	if cfg.ProgressInterval <= 0 {
		cfg.ProgressInterval = ApplyJobProgressInterval
	}
	if cfg.MaxDuration <= 0 {
		cfg.MaxDuration = ApplyJobMaxDuration
	}
	if cfg.Now != nil && cfg.Repo != nil {
		cfg.Repo.now = cfg.Now
	}
	m.mu.Lock()
	m.cfg = cfg
	m.mu.Unlock()
}

// Hold reserves the manager for one request or one hub item restore. While a job holds the busy flag it
// fails, naming the job once the job's row is recorded; otherwise it never waits and never refuses another
// hold, so concurrent requests do not exclude each other. The flag is never set on a refusal, so Busy never
// reports a job that does not start. release is idempotent and safe to defer right after a successful hold;
// on a refusal it is a no-op.
func (m *ApplyJobManager) Hold() (release func(), jobID string, ok bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.busy {
		return func() {}, m.publishedJobID(), false
	}
	m.holds++
	return sync.OnceFunc(m.releaseHold), "", true
}

// releaseHold gives back one hold taken by Hold. sync.OnceFunc makes each returned release run it once.
func (m *ApplyJobManager) releaseHold() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.holds--
}

// TryAcquire takes the busy flag for jobID and names jobID at once. It fails when a job already holds it or
// while any hold is out. Both checks and the flag are one critical section, so a refused call changes nothing.
// Start does not use it: a job whose row is not yet recorded is taken with tryAcquire(jobID, false).
func (m *ApplyJobManager) TryAcquire(jobID string) bool {
	return m.tryAcquire(jobID, true)
}

// tryAcquire is TryAcquire with the publication made explicit: an unpublished job holds the flag but has no id
// visible to callers until publish is set after its row is recorded (publishedJobID).
func (m *ApplyJobManager) tryAcquire(jobID string, published bool) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.busy || m.holds > 0 {
		return false
	}
	m.busy, m.jobID, m.published = true, jobID, published
	return true
}

// Release clears the busy flag, but only while jobID still holds it: a release that arrives late (after the
// flag moved on to a newer job) must never clear that job's flag. It is safe to call when no job holds it.
func (m *ApplyJobManager) Release(jobID string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.busy && m.jobID == jobID {
		m.busy, m.jobID, m.active, m.published = false, "", nil, false
	}
}

// Busy reports whether a job holds the flag and its id. The id is empty while the job's row is not yet recorded.
func (m *ApplyJobManager) Busy() (jobID string, busy bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.publishedJobID(), m.busy
}

// CanStart reports whether a new job could start now: no job holds the flag and no hold is out. It lets a request
// refuse at once, before waiting for the handler's data lock behind a hub restore. It is advisory: TryAcquire stays
// the authoritative check, and jobID is named under the same rule as Busy.
func (m *ApplyJobManager) CanStart() (jobID string, ok bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.publishedJobID(), !m.busy && m.holds == 0
}

// publishedJobID returns the id of the job holding the flag once its row is recorded, and "" before that: a
// caller must never name a job that GET presets/jobs/:id does not yet answer. The caller holds m.mu.
func (m *ApplyJobManager) publishedJobID() string {
	if !m.published {
		return ""
	}
	return m.jobID
}

func (m *ApplyJobManager) config() ApplyJobConfig {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.cfg
}

func dbContext() (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), applyJobDBTimeout)
}

// Start takes the busy flag, records a queued job and runs the install in the background. It returns the
// queued job, or ErrApplyJobBusy when the flag is taken. The job runs on the manager's own context with its
// own time limit, so it outlives the HTTP request that started it.
func (m *ApplyJobManager) Start(req ApplyJobRequest) (*models.CrowdsecApplyJob, error) {
	cfg := m.config()
	if cfg.Repo == nil || cfg.Apply == nil {
		return nil, ErrApplyJobNotConfigured
	}
	id := uuid.New().String()
	if !m.tryAcquire(id, false) {
		return nil, ErrApplyJobBusy
	}
	jobCtx, cancel := context.WithTimeout(m.rootCtx, cfg.MaxDuration)
	a := &activeApplyJob{id: id, cancel: cancel}
	// The closed check, the active job and the wait group registration share one critical section, so a
	// Shutdown that has begun waiting never misses a job that is about to start.
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		cancel()
		m.Release(id)
		return nil, ErrApplyJobShutdown
	}
	m.active = a
	m.wg.Add(1)
	m.mu.Unlock()

	ctx, dbCancel := dbContext()
	defer dbCancel()
	m.prune(ctx, cfg)
	job := &models.CrowdsecApplyJob{ID: id, Slug: req.Slug, ItemType: req.Type, CacheKey: req.CacheKey, State: models.CrowdsecApplyJobQueued}
	if err := cfg.Repo.Create(ctx, job); err != nil {
		cancel()
		m.Release(id)
		m.wg.Done()
		return nil, err
	}
	m.mu.Lock()
	m.published = true
	m.mu.Unlock()

	go m.run(jobCtx, cfg, a, req)
	return job, nil
}

func (m *ApplyJobManager) prune(ctx context.Context, cfg ApplyJobConfig) {
	if _, err := cfg.Repo.Prune(ctx, ApplyJobKeepFinished, ApplyJobMaxAge); err != nil {
		logger.Log().WithField("error", util.SanitizeForLog(err.Error())).Warn("pruning crowdsec apply jobs failed")
	}
}

// Prune applies the job retention (newest 20 finished jobs plus anything younger than 7 days).
func (m *ApplyJobManager) Prune(ctx context.Context) error {
	cfg := m.config()
	if cfg.Repo == nil {
		return ErrApplyJobNotConfigured
	}
	_, err := cfg.Repo.Prune(ctx, ApplyJobKeepFinished, ApplyJobMaxAge)
	return err
}

// update writes a partial job update and logs a failure: a lost progress write must never stop an install.
func (m *ApplyJobManager) update(cfg ApplyJobConfig, id string, upd ApplyJobUpdate) {
	ctx, cancel := dbContext()
	defer cancel()
	if err := cfg.Repo.Update(ctx, id, upd); err != nil {
		logger.Log().WithField("job_id", id).WithField("error", util.SanitizeForLog(err.Error())).Warn("updating crowdsec apply job failed")
	}
}

// run executes one job to its end and releases the busy flag exactly once, after the last thing it does, so a
// new job can never start while this one is still pruning and its release can never clear a newer job's flag.
func (m *ApplyJobManager) run(ctx context.Context, cfg ApplyJobConfig, a *activeApplyJob, req ApplyJobRequest) {
	defer m.wg.Done()
	defer m.Release(a.id)
	defer a.cancel()

	started := cfg.Repo.now()
	running, phase := models.CrowdsecApplyJobRunning, ""
	m.update(cfg, a.id, ApplyJobUpdate{State: &running, Phase: &phase, StartedAt: &started})

	stop, polled := make(chan struct{}), make(chan struct{})
	go m.pollProgress(cfg, a, stop, polled)

	res, panicked, err := m.execute(ctx, cfg, a, req)
	close(stop)
	<-polled

	upd := m.finalUpdate(cfg, a, res, err, panicked)
	m.update(cfg, a.id, upd)
	m.finish(cfg, a.id)

	pruneCtx, cancel := dbContext()
	defer cancel()
	m.prune(pruneCtx, cfg)
}

// finish reads the final job row and hands it to OnFinish; a failure or panic is only logged.
func (m *ApplyJobManager) finish(cfg ApplyJobConfig, id string) {
	if cfg.OnFinish == nil {
		return
	}
	defer func() {
		if rec := recover(); rec != nil {
			logger.Log().WithField("job_id", id).WithField("panic", util.SanitizeForLog(fmt.Sprint(rec))).Error("crowdsec apply job finish hook panicked")
		}
	}()
	ctx, cancel := dbContext()
	defer cancel()
	job, err := cfg.Repo.Get(ctx, id)
	if err != nil {
		logger.Log().WithField("job_id", id).WithField("error", util.SanitizeForLog(err.Error())).Warn("reading the finished crowdsec apply job failed")
		return
	}
	cfg.OnFinish(*job)
}

// execute runs the apply and turns a panic into an error so the caller always reaches the final write.
func (m *ApplyJobManager) execute(ctx context.Context, cfg ApplyJobConfig, a *activeApplyJob, req ApplyJobRequest) (res ApplyResult, panicked bool, err error) {
	var backupPath string
	defer func() {
		if rec := recover(); rec != nil {
			logger.Log().WithField("job_id", a.id).WithField("panic", util.SanitizeForLog(fmt.Sprint(rec))).Error("crowdsec preset install panicked")
			res, panicked, err = ApplyResult{Status: "failed", BackupPath: backupPath}, true, errors.New("internal error during the preset install")
		}
	}()
	res, err = cfg.Apply(ctx, ApplyRequest{
		Slug: req.Slug, Type: req.Type, CacheKey: req.CacheKey, ItemSHA256: req.ItemSHA256, Timeout: cfg.MaxDuration,
		OnPhase: func(p Phase) { m.onPhase(cfg, a, p) },
		OnSnapshot: func(path string) {
			backupPath = path
			m.update(cfg, a.id, ApplyJobUpdate{BackupPath: &path})
		},
	})
	return res, false, err
}

// onPhase records the phase boundary: the phase code, the verifying state, and the install baseline.
func (m *ApplyJobManager) onPhase(cfg ApplyJobConfig, a *activeApplyJob, p Phase) {
	phase := string(p)
	state := models.CrowdsecApplyJobRunning
	if p == PhaseVerify || p == PhaseReload {
		state = models.CrowdsecApplyJobVerifying
	}
	if p == PhaseInstall && cfg.CountItems != nil {
		base := cfg.CountItems()
		a.mu.Lock()
		a.baseline = base
		if cfg.CountDownloaded != nil {
			a.baselineDL = cfg.CountDownloaded()
		}
		a.mu.Unlock()
	}
	a.setPhase(phase)
	m.update(cfg, a.id, ApplyJobUpdate{State: &state, Phase: &phase})
}

// pollProgress writes the number of items installed since the install phase began, once per interval and
// only when it changed, until stop is closed.
func (m *ApplyJobManager) pollProgress(cfg ApplyJobConfig, a *activeApplyJob, stop <-chan struct{}, done chan<- struct{}) {
	defer close(done)
	if cfg.CountItems == nil {
		<-stop
		return
	}
	t := time.NewTicker(cfg.ProgressInterval)
	defer t.Stop()
	for {
		select {
		case <-stop:
			return
		case <-t.C:
			a.mu.Lock()
			inInstall := a.phase == string(PhaseInstall)
			a.mu.Unlock()
			if inInstall {
				m.writeProgress(cfg, a)
			}
		}
	}
}

// writeProgress writes the installed-item growth when it differs from the last written value.
func (m *ApplyJobManager) writeProgress(cfg ApplyJobConfig, a *activeApplyJob) {
	a.mu.Lock()
	base := a.baseline
	a.mu.Unlock()
	n := max(0, cfg.CountItems()-base)
	if cfg.CountDownloaded != nil {
		a.mu.Lock()
		baseDL := a.baselineDL
		a.mu.Unlock()
		n = max(n, cfg.CountDownloaded()-baseDL)
	}
	a.mu.Lock()
	changed := n != a.lastWritten
	a.lastWritten = n
	a.mu.Unlock()
	if changed {
		m.update(cfg, a.id, ApplyJobUpdate{ItemsInstalled: &n})
	}
}

// finalUpdate maps the apply outcome to the job's terminal state, code, message, warnings and snapshot path.
func (m *ApplyJobManager) finalUpdate(cfg ApplyJobConfig, a *activeApplyJob, res ApplyResult, err error, panicked bool) ApplyJobUpdate {
	finished := cfg.Repo.now()
	state := models.CrowdsecApplyJobSucceeded
	var code, message string
	switch {
	case err == nil:
	case !panicked && errors.Is(err, ErrRollbackFailed):
		// The rollback itself failed and the snapshot is retained: whatever caused it, this is a failure.
		state, code = models.CrowdsecApplyJobFailed, ApplyErrorCode(err)
		message = RedactPaths(err.Error())
	case !panicked && (errors.Is(err, ErrPresetApplyTimeout) || errors.Is(err, context.DeadlineExceeded)):
		state, code = models.CrowdsecApplyJobTimedOut, models.CrowdsecApplyErrTimeout
		message = RedactPaths(err.Error())
	case !panicked && (errors.Is(err, context.Canceled)):
		state = models.CrowdsecApplyJobCancelled
		message = RedactPaths(err.Error())
	default:
		state, code = models.CrowdsecApplyJobFailed, ApplyErrorCode(err)
		message = RedactPaths(err.Error())
	}
	upd := ApplyJobUpdate{State: &state, FinishedAt: &finished}
	if code != "" {
		upd.ErrorCode = &code
	}
	if message != "" {
		upd.Error = &message
	}
	if res.BackupPath != "" {
		upd.BackupPath = &res.BackupPath
	}
	if warnings, encErr := EncodeApplyWarnings(res.Warnings); encErr == nil && warnings != "" {
		upd.Warnings = &warnings
	}
	if state == models.CrowdsecApplyJobSucceeded && cfg.CountItems != nil {
		a.mu.Lock()
		n := max(0, cfg.CountItems()-a.baseline)
		a.mu.Unlock()
		upd.ItemsInstalled = &n
	}
	if state != models.CrowdsecApplyJobSucceeded {
		// Nothing stays installed after a failure, a cancel or a timeout: the rollback removed it.
		zero := 0
		upd.ItemsInstalled = &zero
	}
	return upd
}

// Cancel asks the active job to stop; it rolls back and ends cancelled. It is idempotent and a no-op for a
// finished job. It returns ErrApplyJobNotFound for an unknown id and ErrApplyJobNotActive for a job row that
// is active but not run by this process.
func (m *ApplyJobManager) Cancel(jobID string) error {
	cfg := m.config()
	if cfg.Repo == nil {
		return ErrApplyJobNotConfigured
	}
	m.mu.Lock()
	a := m.active
	m.mu.Unlock()
	if a != nil && a.id == jobID {
		requested := true
		m.update(cfg, jobID, ApplyJobUpdate{CancelRequested: &requested})
		a.cancel()
		return nil
	}
	ctx, cancel := dbContext()
	defer cancel()
	job, err := cfg.Repo.Get(ctx, jobID)
	if err != nil {
		return err
	}
	if job.IsActive() {
		return ErrApplyJobNotActive
	}
	return nil
}

// Get returns the job with id, or ErrApplyJobNotFound.
func (m *ApplyJobManager) Get(ctx context.Context, id string) (*models.CrowdsecApplyJob, error) {
	cfg := m.config()
	if cfg.Repo == nil {
		return nil, ErrApplyJobNotConfigured
	}
	return cfg.Repo.Get(ctx, id)
}

// Current returns the newest active job, or ErrApplyJobNotFound when none is active.
func (m *ApplyJobManager) Current(ctx context.Context) (*models.CrowdsecApplyJob, error) {
	cfg := m.config()
	if cfg.Repo == nil {
		return nil, ErrApplyJobNotConfigured
	}
	return cfg.Repo.Current(ctx)
}

// Recent returns up to limit jobs, newest first.
func (m *ApplyJobManager) Recent(ctx context.Context, limit int) ([]models.CrowdsecApplyJob, error) {
	cfg := m.config()
	if cfg.Repo == nil {
		return nil, ErrApplyJobNotConfigured
	}
	return cfg.Repo.ListRecent(ctx, limit)
}

// RecoverInterrupted restores the snapshot of every job a previous process left active, because the install
// died half way, and only then fails the job with the interrupted code. The order matters: a crash between
// the two steps leaves the job active, so the next start retries the (idempotent) restore. A snapshot that
// is missing, empty or not shaped like one never reaches restore (Restore empties the data directory first);
// that and a failed restore are recorded as a warning on the job, written together with the failed state,
// and the snapshot path stays on the row for manual recovery. A job that cannot be marked is logged, left
// active for the next start, and reported in the returned error after the other jobs were handled.
func (m *ApplyJobManager) RecoverInterrupted(ctx context.Context, restore func(backupPath string) error) error {
	cfg := m.config()
	if cfg.Repo == nil {
		return ErrApplyJobNotConfigured
	}
	jobs, err := cfg.Repo.ActiveJobs(ctx)
	if err != nil {
		return err
	}
	var errs []error
	var protect []string
	for i := range jobs {
		job := &jobs[i]
		warning := recoverSnapshot(job, restore)
		if warning != "" && job.BackupPath != "" {
			protect = append(protect, job.BackupPath)
			RetainForRecovery(job.BackupPath)
		}
		var warnings string
		if warning != "" {
			var encErr error
			if warnings, encErr = EncodeApplyWarnings([]string{warning}); encErr != nil {
				logger.Log().WithField("job_id", job.ID).WithField("error", util.SanitizeForLog(encErr.Error())).Warn("recording the recovery warning failed")
			}
		}
		if markErr := cfg.Repo.MarkInterrupted(ctx, job.ID, warnings); markErr != nil {
			logger.Log().WithField("job_id", job.ID).WithField("error", util.SanitizeForLog(markErr.Error())).Error("failing an interrupted crowdsec install failed; it is retried at the next start")
			errs = append(errs, markErr)
			if job.BackupPath != "" && warning == "" {
				protect = append(protect, job.BackupPath)
			}
		}
	}
	if cfg.PruneSnapshots != nil && len(jobs) > 0 {
		cfg.PruneSnapshots(protect)
	}
	return errors.Join(errs...)
}

// recoverSnapshot restores the snapshot of one interrupted job and returns the warning to store on it, or "".
func recoverSnapshot(job *models.CrowdsecApplyJob, restore func(backupPath string) error) string {
	if job.BackupPath == "" || restore == nil {
		return ""
	}
	if _, statErr := os.Stat(job.BackupPath); statErr != nil {
		return "the snapshot of the interrupted install no longer exists, so nothing was restored"
	}
	if !ValidSnapshot(job.BackupPath) {
		return "the snapshot of the interrupted install is incomplete, so nothing was restored"
	}
	restoreErr := restore(job.BackupPath)
	if restoreErr == nil {
		logger.Log().WithField("job_id", job.ID).Info("restored the configuration snapshot of an interrupted crowdsec install")
		return ""
	}
	msg := "the snapshot could not be restored: " + RedactPaths(restoreErr.Error())
	logger.Log().WithField("job_id", job.ID).WithField("error", util.SanitizeForLog(msg)).Error("restoring an interrupted crowdsec install failed")
	return msg
}

// Shutdown cancels every running job (each rolls back) and waits for them to end. Start refuses afterwards.
func (m *ApplyJobManager) Shutdown() {
	m.mu.Lock()
	m.closed = true
	m.mu.Unlock()
	m.rootCancel()
	m.wg.Wait()
}
