package gotenberg

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
)

// ErrProcessAlreadyRestarting happens if the [ProcessSupervisor] is trying
// to restart an already restarting [Process].
var ErrProcessAlreadyRestarting = errors.New("process already restarting")

// ErrMaximumQueueSizeExceeded happens if Run() is called but the maximum queue
// size is already used.
var ErrMaximumQueueSizeExceeded = errors.New("maximum queue size exceeded")

// Process is an interface that represents an abstract process
// and provides methods for starting, stopping, and checking the health of the
// process.
//
// Implementations of this interface should handle the actual logic for
// starting, stopping, and ensuring the process's health.
type Process interface {
	// Start initiates the process and returns an error if the process cannot
	// be started. It returns once ctx is done at the latest, so that the
	// supervisor never leaves a start running behind it.
	Start(ctx context.Context, logger *slog.Logger) error

	// Stop terminates the process and returns an error if the process cannot
	// be stopped.
	Stop(logger *slog.Logger) error

	// Healthy checks the health of the process. It returns true if the process
	// is healthy; otherwise, it returns false.
	Healthy(logger *slog.Logger) bool
}

// StaleProcess is a [Process] that can tell its configuration changed since
// it started, for instance a file it reads once. The supervisor restarts a
// stale process before it runs the next task: a planned restart, as the
// process still serves.
type StaleProcess interface {
	Process

	// Stale reports whether the process runs with a configuration that
	// changed since it started. The supervisor calls it before every task,
	// so it has to be cheap.
	Stale(logger *slog.Logger) bool
}

// ProcessSupervisor provides methods to manage a [Process], including
// starting, stopping, and ensuring its health.
//
// Additionally, it allows for the execution of tasks while managing the
// process's state and provides functionality for limiting the number of
// requests that can be handled by the process, as well as managing a request
// queue.
type ProcessSupervisor interface {
	// Launch starts the managed [Process], bounded by ctx.
	Launch(ctx context.Context) error

	// Shutdown stops the managed [Process].
	Shutdown() error

	// Healthy checks and returns the health status of the managed [Process].
	//
	// A non-started process is considered healthy (startup is deferred until
	// the first request), as is one going through a planned restart, since it
	// keeps serving traffic. Returns false during an unplanned restart or when
	// the underlying [Process] reports unhealthy.
	Healthy() bool

	// Run executes a provided task while managing the state of the [Process].
	//
	// Run manages the request queue and may restart the process if it is not
	// healthy or if the number of handled requests exceeds the maximum limit.
	// The task must return once ctx is done: Run holds its slot until it
	// does, so that the concurrency limit stays true.
	//
	// Run measures every run in the <engine>.* metrics, and annotates the
	// span in ctx with the queue depth on arrival and the number of runs since
	// the last restart.
	//
	// It returns an error if the task cannot be run or if the process state
	// cannot be managed properly.
	Run(ctx context.Context, logger *slog.Logger, task func() error) error
}

// SupervisorOptions configures a [ProcessSupervisor].
type SupervisorOptions struct {
	// RestartAfter restarts the process after this number of runs. 0 never
	// restarts it.
	RestartAfter int64

	// MaxQueueSize rejects a run with [ErrMaximumQueueSizeExceeded] once this
	// number of runs are queued. 0 means no limit.
	MaxQueueSize int64

	// MaxConcurrency is the number of runs the process handles at once. It
	// defaults to 1.
	MaxConcurrency int64

	// IdleShutdownTimeout stops the process after this duration without runs.
	// 0 keeps it running.
	IdleShutdownTimeout time.Duration

	// ErrorType maps the error of a failed run to the error.type attribute of
	// the gotenberg.<engine>.requests, gotenberg.<engine>.conversion.duration
	// and gotenberg.<engine>.queue.wait.duration metrics. It defaults to
	// [ClassifyError].
	ErrorType func(error) string
}

// healthCheckCacheTTL caches successful health probe results so kubelet-
// style probes (liveness + readiness, every few seconds each) do not
// hammer the underlying process with CDP roundtrips on every call.
// Tuned to bridge typical probe periods while still catching outages
// quickly: a real outage surfaces on the next probe after the TTL
// elapses.
const healthCheckCacheTTL = 2 * time.Second

// healthFailureThreshold is the number of consecutive Healthy() failures
// the supervisor tolerates before reporting unhealthy. Absorbs single-
// probe blips of transient CDP latency (for example a slow
// Browser.getVersion roundtrip when several conversion slots are
// simultaneously stuck), without delaying detection of a real outage.
// The container orchestrator's own failureThreshold stacks on top of
// this. See https://github.com/gotenberg/gotenberg/issues/1561.
const healthFailureThreshold = 2

// Restart reasons, also reported as the gotenberg.process.start.reason span
// attribute by [processSupervisor.tracedLaunch]. [restartReasonMaxRequests]
// and [restartReasonStale] are planned restarts: they fire on a healthy
// process, which reached its conversion limit or whose configuration changed
// (see [StaleProcess]), so the node keeps serving traffic throughout. The
// others signal a process that cannot serve.
const (
	restartReasonFirstStart  = "first_start"
	restartReasonUnhealthy   = "unhealthy"
	restartReasonMaxRequests = "max_requests"
	restartReasonStale       = "stale"
)

// defaultEagerRestartTimeout bounds the restart triggered after the maximum
// request limit. That restart runs on a background context, unlike the one from
// ensureHealthy which inherits the request deadline, so without a deadline of
// its own the drain loop in [processSupervisor.doRestartLocked] would wait
// forever on a task that never completes. That would pin isRestarting and,
// with it, the health reported by [processSupervisor.Healthy]. Sized well above
// --api-timeout (30s by default) plus the engine start timeouts (20s by
// default) so it never fires while tasks are merely slow. The eager restart is
// opportunistic: on expiry it aborts, and the next task retries it.
const defaultEagerRestartTimeout = 2 * time.Minute

type processSupervisor struct {
	logger         *slog.Logger
	engine         string
	process        Process
	maxReqLimit    int64
	maxQueueSize   int64
	maxConcurrency int64
	semaphore      chan struct{}
	firstStart     atomic.Bool
	// firstStartMu serializes lazy-launch attempts so concurrent callers do
	// not all spawn Launch() simultaneously. Using a mutex (instead of
	// sync.Once) lets a failed launch be retried by the next caller, since a
	// transient failure (such as a cold-start timeout) must not poison the
	// supervisor for the rest of the container's lifetime. See
	// https://github.com/gotenberg/gotenberg/issues/1538.
	firstStartMu    sync.Mutex
	reqCounter      atomic.Int64
	reqQueueSize    atomic.Int64
	restartsCounter atomic.Int64
	isRestarting    atomic.Bool
	// restartPlanned records whether the in-flight restart is a planned one
	// (see [restartReasonMaxRequests] and [restartReasonStale]). Written
	// before isRestarting and never cleared, so a reader that observed
	// isRestarting always sees the matching kind. See
	// [processSupervisor.Healthy].
	restartPlanned      atomic.Bool
	activeTasks         atomic.Int64
	restartMutex        sync.Mutex
	idleShutdownTimeout time.Duration
	lastActivity        atomic.Int64 // unix nano timestamp of last completed task
	// healthMu serializes Healthy() probes so concurrent callers do not
	// all issue a CDP roundtrip; the second caller hits the refreshed
	// cache instead.
	healthMu                  sync.Mutex
	lastHealthyAt             atomic.Int64  // unix nano of last successful probe; 0 means never
	consecutiveHealthFailures atomic.Int64  // reset to 0 on every successful probe
	idleMu                    sync.Mutex    // protects idleStopChan
	idleStopChan              chan struct{} // signal to stop the idle ticker goroutine
	// eagerRestartTimeout bounds the restart from maybeRestartAfterTask.
	// Defaults to [defaultEagerRestartTimeout]; only tests shorten it.
	eagerRestartTimeout time.Duration
	errorType           func(error) string
	metrics             runMetrics
}

// NewProcessSupervisor initializes a new [ProcessSupervisor]. engine names the
// managed process (for example "chromium" or "libreoffice") and prefixes its
// metrics and telemetry sub-spans; an empty engine falls back to "process".
func NewProcessSupervisor(logger *slog.Logger, engine string, process Process, opts SupervisorOptions) (ProcessSupervisor, error) {
	if opts.MaxConcurrency < 1 {
		opts.MaxConcurrency = 1
	}

	if opts.ErrorType == nil {
		opts.ErrorType = ClassifyError
	}

	if engine == "" {
		engine = "process"
	}

	s := &processSupervisor{
		logger:              logger,
		engine:              engine,
		process:             process,
		semaphore:           make(chan struct{}, opts.MaxConcurrency),
		maxReqLimit:         opts.RestartAfter,
		maxQueueSize:        opts.MaxQueueSize,
		maxConcurrency:      opts.MaxConcurrency,
		idleShutdownTimeout: opts.IdleShutdownTimeout,
		eagerRestartTimeout: defaultEagerRestartTimeout,
		errorType:           opts.ErrorType,
	}

	metrics, err := newRunMetrics(s)
	if err != nil {
		return nil, fmt.Errorf("create %s metrics: %w", engine, err)
	}
	s.metrics = metrics

	return s, nil
}

func (s *processSupervisor) Launch(ctx context.Context) error {
	s.logger.DebugContext(ctx, "start process")
	err := s.process.Start(ctx, s.logger)
	if err != nil {
		return fmt.Errorf("start process: %w", err)
	}

	s.firstStart.Store(true)

	if s.idleShutdownTimeout > 0 {
		s.lastActivity.Store(time.Now().UnixNano())
		s.startIdleTicker()
	}

	s.logger.DebugContext(context.Background(), "process successfully started")

	return nil
}

func (s *processSupervisor) Shutdown() error {
	s.logger.DebugContext(context.Background(), "shutdown process")

	s.stopIdleTicker()

	err := s.process.Stop(s.logger)
	if err != nil {
		return fmt.Errorf("shutdown process: %w", err)
	}

	s.logger.DebugContext(context.Background(), "process successfully shutdown")

	return nil
}

func (s *processSupervisor) restart(ctx context.Context) error {
	s.logger.DebugContext(context.Background(), "restart process")

	err := s.Shutdown()
	if err != nil {
		// Not necessarily critical — chances are the process is already stopped,
		// but worth flagging in case it indicates a real issue.
		s.logger.WarnContext(context.Background(), fmt.Sprintf("stop process before restart: %s", err))
	}

	// Reset the counter on the attempt, not on its outcome. Leaving it at the
	// limit after a failed launch re-triggers maybeRestartAfterTask on every
	// subsequent task, producing back-to-back restarts. Recovering a process
	// that will not start is ensureHealthy's job: it restarts synchronously
	// before running a task, and reports the failure to the caller.
	s.reqCounter.Store(0)

	err = s.Launch(ctx)
	if err != nil {
		return fmt.Errorf("restart process: %w", err)
	}

	s.restartsCounter.Add(1)
	s.logger.DebugContext(context.Background(), "process successfully restarted")

	return nil
}

func (s *processSupervisor) Healthy() bool {
	if !s.firstStart.Load() {
		// A non-started process is considered healthy: Gotenberg defers
		// process startup until the first request to keep resource usage low.
		// Reporting unhealthy here would cause container orchestrators to
		// restart the pod before any request arrives.
		return true
	}

	if s.isRestarting.Load() {
		// A planned restart is routine maintenance: the process reached the
		// limit set by --chromium-restart-after (env CHROMIUM_RESTART_AFTER) or
		// --libreoffice-restart-after (env LIBREOFFICE_RESTART_AFTER) while
		// healthy. Tasks arriving during it are requeued by acquireSlot, not
		// rejected, so the node still serves traffic and must report healthy. A
		// probe sent between two conversions used to fail here.
		// See https://github.com/gotenberg/gotenberg/issues/1648.
		//
		// An unplanned restart keeps reporting unhealthy, which gives load
		// balancers honest information so they can avoid routing traffic here.
		return s.restartPlanned.Load()
	}

	// Cache hit: a recent probe succeeded. Skip the CDP roundtrip so probe
	// spam does not pile commands onto a busy websocket.
	if s.recentlyHealthy() {
		return true
	}

	// Serialize probes so concurrent callers do not all roundtrip. The
	// second caller will see the refreshed cache (or counter) and return
	// without re-probing.
	s.healthMu.Lock()
	defer s.healthMu.Unlock()

	if s.recentlyHealthy() {
		return true
	}

	if s.process.Healthy(s.logger) {
		s.lastHealthyAt.Store(time.Now().UnixNano())
		s.consecutiveHealthFailures.Store(0)
		return true
	}

	if s.consecutiveHealthFailures.Add(1) < healthFailureThreshold {
		// First failure: tolerate it. Under load, a single blown CDP
		// timeout is more likely transient pressure than a dead process.
		// A genuinely dead process will fail the next probe as well and
		// flip us unhealthy then.
		return true
	}
	return false
}

// recentlyHealthy reports whether a successful probe landed within
// [healthCheckCacheTTL]. Negative results are never cached so recovery
// from a real outage is observable on the very next probe.
func (s *processSupervisor) recentlyHealthy() bool {
	last := s.lastHealthyAt.Load()
	if last == 0 {
		return false
	}
	return time.Since(time.Unix(0, last)) < healthCheckCacheTTL
}

func (s *processSupervisor) Run(ctx context.Context, logger *slog.Logger, task func() error) (err error) {
	measure := s.measureRun(ctx)
	defer func() {
		measure.end(ctx, err)
	}()

	// Time spent before the task body runs: queueing, slot acquisition, lazy
	// launch, and health checks. Ended once, when the task is about to execute.
	_, queueSpan := Tracer().Start(ctx, s.engine+".queue.wait",
		trace.WithSpanKind(trace.SpanKindInternal),
	)
	queueWaitDone := false
	endQueueWait := func() {
		if !queueWaitDone {
			queueWaitDone = true
			queueSpan.End()
		}
	}
	defer endQueueWait()

	// Atomically check and increment the queue size to avoid the TOCTOU race
	// originally reported in https://github.com/gotenberg/gotenberg/issues/951.
	for {
		current := s.reqQueueSize.Load()
		if s.maxQueueSize > 0 && current >= s.maxQueueSize {
			return ErrMaximumQueueSizeExceeded
		}
		if s.reqQueueSize.CompareAndSwap(current, current+1) {
			break
		}
	}

	// Decrement when Run() returns, regardless of which path is taken
	// (context timeout, task completion, error, etc.). This ensures the
	// request is counted as "in the queue" for the entire duration of Run(),
	// preventing new requests from entering while one is being processed.
	// See https://github.com/gotenberg/gotenberg/issues/1502.
	defer s.reqQueueSize.Add(-1)

	for {
		err := func() error {
			if err := s.acquireSlot(ctx, logger); err != nil {
				return err
			}

			s.reqCounter.Add(1)
			s.activeTasks.Add(1)
			semaphoreOwned := true

			defer func() {
				s.activeTasks.Add(-1)
				if s.idleShutdownTimeout > 0 {
					s.lastActivity.Store(time.Now().UnixNano())
				}
				if semaphoreOwned {
					logger.DebugContext(ctx, "process lock released")
					<-s.semaphore
				}
			}()

			if err := s.ensureStarted(ctx); err != nil {
				return err
			}

			if err := s.ensureFresh(ctx); err != nil {
				return err
			}

			if err := s.ensureHealthy(ctx); err != nil {
				return err
			}

			endQueueWait()
			measure.taskStarted()
			err := task()

			switch {
			case s.maybeRestartAfterTask(logger):
				semaphoreOwned = false
			case err != nil && s.maybeRestartAfterFailure(logger):
				semaphoreOwned = false
			}

			// Note: no error wrapping because it leaks on Chromium console exceptions output.
			return err
		}()

		if errors.Is(err, ErrProcessAlreadyRestarting) {
			logger.DebugContext(ctx, "process is already restarting, trying to acquire process lock again...")
			time.Sleep(10 * time.Millisecond)
			continue
		}

		// Note: no error wrapping because it leaks on Chromium console exceptions output.
		return err
	}
}

// startIdleTicker starts a background goroutine that periodically checks
// whether the process has been idle long enough to shut down.
func (s *processSupervisor) startIdleTicker() {
	stopChan := make(chan struct{})

	s.idleMu.Lock()
	s.idleStopChan = stopChan
	s.idleMu.Unlock()

	go func() {
		ticker := time.NewTicker(s.idleShutdownTimeout)
		defer ticker.Stop()
		for {
			select {
			case <-ticker.C:
				s.maybeIdleShutdown()
			case <-stopChan:
				return
			}
		}
	}()
}

// stopIdleTicker signals the idle ticker goroutine to exit, if one is running.
func (s *processSupervisor) stopIdleTicker() {
	s.idleMu.Lock()
	defer s.idleMu.Unlock()

	if s.idleStopChan != nil {
		close(s.idleStopChan)
		s.idleStopChan = nil
	}
}

// maybeIdleShutdown stops the process if it has been idle for longer than
// the configured timeout. It is safe to call concurrently with Run and
// restart.
func (s *processSupervisor) maybeIdleShutdown() {
	if !s.firstStart.Load() || s.isRestarting.Load() {
		return
	}

	if s.activeTasks.Load() > 0 || s.reqQueueSize.Load() > 0 {
		return
	}

	lastNano := s.lastActivity.Load()
	if lastNano == 0 || time.Since(time.Unix(0, lastNano)) < s.idleShutdownTimeout {
		return
	}

	if !s.restartMutex.TryLock() {
		return
	}
	defer s.restartMutex.Unlock()

	// Hold every slot while stopping: a task holds its slot from before
	// ensureStarted until it returns, so none can find the process started
	// and then lose it. A busy slot means a task is running; try again on the
	// next tick.
	var held int64
	defer func() {
		for range held {
			<-s.semaphore
		}
	}()

	for range s.maxConcurrency {
		select {
		case s.semaphore <- struct{}{}:
			held++
		default:
			return
		}
	}

	if s.reqQueueSize.Load() > 0 {
		return
	}

	s.logger.DebugContext(context.Background(), "idle shutdown timeout reached, stopping process")

	// Stop the ticker — it will be restarted on the next Launch().
	s.stopIdleTicker()

	err := s.process.Stop(s.logger)
	if err != nil {
		s.logger.WarnContext(context.Background(), fmt.Sprintf("idle shutdown: %s", err))
		return
	}

	// Reset state so ensureStarted() re-launches on next request.
	s.firstStart.Store(false)
	s.reqCounter.Store(0)

	s.logger.DebugContext(context.Background(), "process stopped due to idle timeout")
}

// acquireSlot attempts to acquire a semaphore slot, yielding it back if a
// restart drain is in progress.
func (s *processSupervisor) acquireSlot(ctx context.Context, logger *slog.Logger) error {
	select {
	case s.semaphore <- struct{}{}:
		// If a restart drain is in progress, release the slot
		// immediately so the drain can acquire it instead.
		if s.isRestarting.Load() {
			<-s.semaphore
			return ErrProcessAlreadyRestarting
		}

		logger.DebugContext(ctx, "process lock acquired")

		return nil
	case <-ctx.Done():
		logger.DebugContext(ctx, "failed to acquire process lock before deadline")

		return fmt.Errorf("acquire process lock: %w", ctx.Err())
	}
}

// ensureStarted performs a lazy launch of the process on its first use.
// Concurrent callers serialize on firstStartMu; once the launch succeeds,
// subsequent calls short-circuit on the firstStart flag. A failed launch
// leaves firstStart unset, so the next caller retries the launch.
func (s *processSupervisor) ensureStarted(ctx context.Context) error {
	if s.firstStart.Load() {
		return nil
	}

	s.firstStartMu.Lock()
	defer s.firstStartMu.Unlock()

	if s.firstStart.Load() {
		return nil
	}

	err := s.tracedLaunch(ctx, restartReasonFirstStart, func() error {
		return s.Launch(ctx)
	})
	if err != nil {
		return fmt.Errorf("process first start: %w", err)
	}

	return nil
}

// tracedLaunch wraps a process (re)start in an <engine>.process.start span,
// tagged with the reason that triggered it. The eager restart after the maximum
// request limit runs on a background context, so its span is a detached root.
func (s *processSupervisor) tracedLaunch(ctx context.Context, reason string, launch func() error) error {
	_, span := Tracer().Start(ctx, s.engine+".process.start",
		trace.WithSpanKind(trace.SpanKindInternal),
		trace.WithAttributes(attribute.String("gotenberg.process.start.reason", reason)),
	)
	defer span.End()

	err := launch()
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		return err
	}

	return nil
}

// ensureHealthy checks the underlying process health and triggers a
// synchronous restart if the process is unhealthy. Skips the check if a
// restart is already in progress.
// ensureFresh restarts a [StaleProcess] that reports a changed configuration,
// so that no task runs with the old one.
func (s *processSupervisor) ensureFresh(ctx context.Context) error {
	process, ok := s.process.(StaleProcess)
	if !ok {
		return nil
	}

	// Read before the check: a restart that lands after it replaced the
	// process this check found stale.
	generation := s.restartsCounter.Load()

	if s.isRestarting.Load() || !process.Stale(s.logger) {
		return nil
	}

	// Several tasks may find the process stale at once, each holding a slot
	// that the restart has to drain. One restarts the process. The others
	// hand their slot back and queue again, as [processSupervisor.Run] does
	// on this error.
	if !s.restartMutex.TryLock() {
		return ErrProcessAlreadyRestarting
	}
	defer s.restartMutex.Unlock()

	if s.restartsCounter.Load() != generation {
		return nil
	}

	s.logger.DebugContext(context.Background(), "process is stale, restarting before task...")

	if err := s.doRestartLocked(ctx, restartReasonStale); err != nil {
		return fmt.Errorf("process restart before task: %w", err)
	}

	return nil
}

func (s *processSupervisor) ensureHealthy(ctx context.Context) error {
	// Read before the probe: a restart that lands after it replaced the
	// process this probe found unhealthy (see [processSupervisor.doRestart]).
	generation := s.restartsCounter.Load()

	if s.isRestarting.Load() || s.process.Healthy(s.logger) {
		return nil
	}

	s.logger.DebugContext(context.Background(), "process is unhealthy, cannot handle task, restarting...")

	if err := s.doRestart(ctx, restartReasonUnhealthy, generation); err != nil {
		return fmt.Errorf("process restart before task: %w", err)
	}

	return nil
}

// maybeRestartAfterTask checks if the maximum request limit has been reached
// and, if so, triggers an asynchronous restart bounded by
// [defaultEagerRestartTimeout]. If a restart is initiated, it takes ownership
// of the caller's semaphore slot (the caller must not release it). Returns true
// if ownership was taken.
func (s *processSupervisor) maybeRestartAfterTask(logger *slog.Logger) bool {
	if s.maxReqLimit <= 0 || s.reqCounter.Load() < s.maxReqLimit {
		return false
	}

	if !s.restartMutex.TryLock() {
		return false
	}

	s.logger.DebugContext(context.Background(), "max request limit reached, restarting eagerly...")

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), s.eagerRestartTimeout)
		defer cancel()

		restartErr := s.doRestartLocked(ctx, restartReasonMaxRequests)
		s.restartMutex.Unlock()
		if restartErr != nil {
			s.logger.ErrorContext(context.Background(), fmt.Sprintf("process restart after task: %v", restartErr))
		}
		logger.DebugContext(context.Background(), "process lock released")
		<-s.semaphore
	}()

	return true
}

// doRestart coordinates a process restart, draining all active concurrent
// tasks before stopping and restarting the process.
//
// generation is the restart count read before the probe that found the
// process unhealthy. Concurrent tasks may all have found it unhealthy: the
// first one through the lock restarts it, and the others find the count moved
// on. Probing again here instead cost a hung process a second probe timeout,
// 5 seconds for Chromium, which with the first spent a 10-second request
// before the restart began. See https://github.com/gotenberg/gotenberg/issues/1726.
func (s *processSupervisor) doRestart(ctx context.Context, reason string, generation int64) error {
	s.restartMutex.Lock()
	defer s.restartMutex.Unlock()

	if s.restartsCounter.Load() != generation {
		return nil
	}

	return s.doRestartLocked(ctx, reason)
}

// maybeRestartAfterFailure checks the process after a task that failed, and
// restarts it when it is unhealthy, in the background: a process that died
// during the task, such as LibreOffice killed after a cancellation, comes back
// before the next request, and /health stops reporting it down meanwhile. It
// takes ownership of the caller's semaphore slot, so no task runs during the
// check, and returns true; the caller must not release the slot. A healthy
// process is left alone. See https://github.com/gotenberg/gotenberg/issues/1726.
func (s *processSupervisor) maybeRestartAfterFailure(logger *slog.Logger) bool {
	if s.isRestarting.Load() {
		return false
	}

	generation := s.restartsCounter.Load()

	go func() {
		defer func() {
			logger.DebugContext(context.Background(), "process lock released")
			<-s.semaphore
		}()

		if s.process.Healthy(s.logger) {
			return
		}

		if !s.restartMutex.TryLock() {
			// A restart is under way.
			return
		}
		defer s.restartMutex.Unlock()

		if s.restartsCounter.Load() != generation {
			return
		}

		s.logger.DebugContext(context.Background(), "process is unhealthy after a failed task, restarting...")

		ctx, cancel := context.WithTimeout(context.Background(), s.eagerRestartTimeout)
		defer cancel()

		err := s.doRestartLocked(ctx, restartReasonUnhealthy)
		if err != nil {
			s.logger.ErrorContext(context.Background(), fmt.Sprintf("process restart after a failed task: %v", err))
		}
	}()

	return true
}

// doRestartLocked performs the restart drain logic. The caller must hold restartMutex.
func (s *processSupervisor) doRestartLocked(ctx context.Context, reason string) error {
	// Publish the kind before raising the flag. [processSupervisor.Healthy]
	// reads restartPlanned only after it observes isRestarting, so this
	// ordering keeps it from pairing a new restart with a stale kind.
	s.restartPlanned.Store(reason == restartReasonMaxRequests || reason == restartReasonStale)
	s.isRestarting.Store(true)
	defer s.isRestarting.Store(false)

	// Drain all other active semaphore slots so no other tasks are running during the restart.
	slotsToAcquire := s.maxConcurrency - 1
	acquired := make([]struct{}, 0, slotsToAcquire)

	for range slotsToAcquire {
		select {
		case s.semaphore <- struct{}{}:
			acquired = append(acquired, struct{}{})
		case <-ctx.Done():
			for range acquired {
				<-s.semaphore
			}
			return fmt.Errorf("drain active tasks before restart: %w", ctx.Err())
		}
	}

	err := s.tracedLaunch(ctx, reason, func() error {
		return s.restart(ctx)
	})

	for range acquired {
		<-s.semaphore
	}

	return err
}

func (s *processSupervisor) ReqQueueSize() int64 {
	return s.reqQueueSize.Load()
}

func (s *processSupervisor) RestartsCount() int64 {
	return s.restartsCounter.Load()
}

func (s *processSupervisor) ActiveTasksCount() int64 {
	return s.activeTasks.Load()
}

// ConversionsSinceRestart returns the number of tasks handled since the last
// process (re)start. reqCounter is reset to zero on every restart and idle
// shutdown.
func (s *processSupervisor) ConversionsSinceRestart() int64 {
	return s.reqCounter.Load()
}

// Interface guards.
var (
	_ ProcessSupervisor = (*processSupervisor)(nil)
)
