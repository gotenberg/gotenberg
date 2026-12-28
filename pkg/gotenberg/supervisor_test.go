package gotenberg

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestProcessSupervisor_Launch(t *testing.T) {
	for _, tc := range []struct {
		scenario      string
		startError    error
		expectError   bool
		firstStartSet bool
	}{
		{
			scenario:      "successful launch",
			startError:    nil,
			expectError:   false,
			firstStartSet: true,
		},
		{
			scenario:      "failed launch",
			startError:    errors.New("start error"),
			expectError:   true,
			firstStartSet: false,
		},
		{
			scenario:      "process already started",
			startError:    nil,
			expectError:   false,
			firstStartSet: true,
		},
	} {
		t.Run(tc.scenario, func(t *testing.T) {
			logger := slog.New(slog.DiscardHandler)

			process := &ProcessMock{
				StartMock: func(_ context.Context, logger *slog.Logger) error {
					return tc.startError
				},
			}

			ps := newTestSupervisor(t, logger, process, 5, 0, 1, 0)
			if tc.firstStartSet {
				ps.firstStart.Store(true)
			}

			err := ps.Launch(context.Background())

			if !tc.expectError && err != nil {
				t.Fatalf("expected no error but got: %v", err)
			}

			if tc.expectError && err == nil {
				t.Fatal("expected error but got none")
			}

			if tc.firstStartSet && !ps.firstStart.Load() {
				t.Error("expected firstStart to be set but it was not")
			}
		})
	}
}

func TestProcessSupervisor_Shutdown(t *testing.T) {
	for _, tc := range []struct {
		scenario    string
		stopError   error
		expectError bool
	}{
		{
			scenario:    "successful shutdown",
			stopError:   nil,
			expectError: false,
		},
		{
			scenario:    "failed shutdown",
			stopError:   errors.New("stop error"),
			expectError: true,
		},
	} {
		t.Run(tc.scenario, func(t *testing.T) {
			logger := slog.New(slog.DiscardHandler)

			process := &ProcessMock{
				StopMock: func(logger *slog.Logger) error {
					return tc.stopError
				},
			}

			ps := newTestSupervisor(t, logger, process, 5, 0, 1, 0)
			err := ps.Shutdown()

			if !tc.expectError && err != nil {
				t.Fatalf("expected no error but got: %v", err)
			}

			if tc.expectError && err == nil {
				t.Fatal("expected error but got none")
			}
		})
	}
}

func TestProcessSupervisor_restart(t *testing.T) {
	for _, tc := range []struct {
		scenario    string
		startError  error
		stopError   error
		expectError bool
	}{
		{
			scenario:    "successful restart",
			startError:  nil,
			stopError:   nil,
			expectError: false,
		},
		{
			scenario:    "failed to stop during restart",
			startError:  nil,
			stopError:   errors.New("stop error"),
			expectError: false,
		},
		{
			scenario:    "failed to start during restart",
			startError:  errors.New("start error"),
			stopError:   nil,
			expectError: true,
		},
	} {
		t.Run(tc.scenario, func(t *testing.T) {
			logger := slog.New(slog.DiscardHandler)

			process := &ProcessMock{
				StartMock: func(_ context.Context, logger *slog.Logger) error {
					return tc.startError
				},
				StopMock: func(logger *slog.Logger) error {
					return tc.stopError
				},
			}

			ps := newTestSupervisor(t, logger, process, 5, 0, 1, 0)

			err := ps.restart(context.Background())

			if !tc.expectError && err != nil {
				t.Fatalf("expected no error but got: %v", err)
			}

			if tc.expectError && err == nil {
				t.Fatal("expected error but got none")
			}
		})
	}
}

// TestProcessSupervisor_restart_ResetsCounterOnFailedLaunch verifies that a
// restart whose launch fails still clears the request counter. Leaving it at
// the limit makes maybeRestartAfterTask re-fire on every subsequent task.
func TestProcessSupervisor_restart_ResetsCounterOnFailedLaunch(t *testing.T) {
	logger := slog.New(slog.DiscardHandler)

	const maxReqLimit = 5

	process := &ProcessMock{
		StartMock:   func(_ context.Context, _ *slog.Logger) error { return errors.New("start error") },
		StopMock:    func(_ *slog.Logger) error { return nil },
		HealthyMock: func(_ *slog.Logger) bool { return true },
	}

	ps := newTestSupervisor(t, logger, process, maxReqLimit, 0, 1, 0)
	ps.reqCounter.Store(maxReqLimit)

	err := ps.restart(context.Background())
	if err == nil {
		t.Fatal("expected error but got none")
	}

	if got := ps.reqCounter.Load(); got != 0 {
		t.Fatalf("expected the request counter to be reset but got %d", got)
	}

	if got := ps.restartsCounter.Load(); got != 0 {
		t.Fatalf("expected the restarts counter to stay at 0 but got %d", got)
	}

	if ps.maybeRestartAfterTask(logger) {
		t.Fatal("expected no further eager restart to be triggered")
	}
}

func TestProcessSupervisor_Healthy(t *testing.T) {
	for _, tc := range []struct {
		scenario                string
		initiallyStarted        bool
		initiallyRestarting     bool
		initiallyRestartPlanned bool
		processHealthy          bool
		expectHealthy           bool
	}{
		{
			scenario:         "non-started process is healthy",
			initiallyStarted: false,
			expectHealthy:    true,
		},
		{
			scenario:            "restarting process is not healthy",
			initiallyStarted:    true,
			initiallyRestarting: true,
			expectHealthy:       false,
		},
		{
			scenario:                "process going through a planned restart is healthy",
			initiallyStarted:        true,
			initiallyRestarting:     true,
			initiallyRestartPlanned: true,
			expectHealthy:           true,
		},
		{
			scenario:         "process reports as healthy",
			initiallyStarted: true,
			processHealthy:   true,
			expectHealthy:    true,
		},
		{
			scenario:         "single probe failure is tolerated",
			initiallyStarted: true,
			processHealthy:   false,
			expectHealthy:    true,
		},
	} {
		t.Run(tc.scenario, func(t *testing.T) {
			logger := slog.New(slog.DiscardHandler)

			process := &ProcessMock{
				HealthyMock: func(logger *slog.Logger) bool {
					return tc.processHealthy
				},
			}

			ps := newTestSupervisor(t, logger, process, 5, 0, 1, 0)
			if tc.initiallyStarted {
				ps.firstStart.Store(true)
			}
			if tc.initiallyRestarting {
				ps.isRestarting.Store(true)
			}
			if tc.initiallyRestartPlanned {
				ps.restartPlanned.Store(true)
			}

			healthy := ps.Healthy()

			if healthy != tc.expectHealthy {
				t.Fatalf("expected healthy to be %v but got %v", tc.expectHealthy, healthy)
			}
		})
	}
}

// TestProcessSupervisor_Healthy_ConsecutiveFailures verifies that only
// the second consecutive process-level failure flips the supervisor to
// unhealthy, and that a single success in between resets the counter.
func TestProcessSupervisor_Healthy_ConsecutiveFailures(t *testing.T) {
	logger := slog.New(slog.DiscardHandler)

	var processHealthy atomic.Bool
	process := &ProcessMock{
		HealthyMock: func(_ *slog.Logger) bool { return processHealthy.Load() },
	}

	ps := newTestSupervisor(t, logger, process, 5, 0, 1, 0)
	ps.firstStart.Store(true)

	processHealthy.Store(false)
	if !ps.Healthy() {
		t.Fatal("first failure should be tolerated and report healthy")
	}
	if ps.Healthy() {
		t.Fatal("second consecutive failure should report unhealthy")
	}

	processHealthy.Store(true)
	if !ps.Healthy() {
		t.Fatal("recovery should report healthy immediately")
	}

	processHealthy.Store(false)
	// Cache hit from the previous success absorbs the first new failure;
	// invalidate it so we exercise the counter again.
	ps.lastHealthyAt.Store(0)
	if !ps.Healthy() {
		t.Fatal("post-recovery first failure should be tolerated again")
	}
	if ps.Healthy() {
		t.Fatal("post-recovery second consecutive failure should report unhealthy")
	}
}

// TestProcessSupervisor_Healthy_PlannedRestart reproduces
// https://github.com/gotenberg/gotenberg/issues/1648. It drives the real
// Run() path until the maximum request limit triggers the eager restart, then
// asserts the supervisor reports healthy while that restart is in flight.
// Tasks arriving during it are requeued by acquireSlot, not rejected, so the
// node still serves traffic.
func TestProcessSupervisor_Healthy_PlannedRestart(t *testing.T) {
	logger := slog.New(slog.DiscardHandler)

	const maxReqLimit = 10

	restarting := make(chan struct{})
	release := make(chan struct{})

	var (
		starts    atomic.Int64
		signalOne sync.Once
	)
	process := &ProcessMock{
		StartMock: func(_ context.Context, _ *slog.Logger) error {
			// Hold the restart open so the assertions below run inside the
			// window that used to report unhealthy.
			if starts.Add(1) > 1 {
				signalOne.Do(func() { close(restarting) })
				<-release
			}

			return nil
		},
		StopMock:    func(_ *slog.Logger) error { return nil },
		HealthyMock: func(_ *slog.Logger) bool { return true },
	}

	ps := newTestSupervisor(t, logger, process, maxReqLimit, 0, 1, 0)

	for i := range maxReqLimit {
		err := ps.Run(context.Background(), logger, func() error { return nil })
		if err != nil {
			t.Fatalf("task %d: expected no error but got: %v", i+1, err)
		}
	}

	select {
	case <-restarting:
	case <-time.After(10 * time.Second):
		t.Fatalf("expected an eager restart after %d tasks", maxReqLimit)
	}

	if !ps.isRestarting.Load() {
		t.Fatal("expected the supervisor to be restarting")
	}

	if !ps.restartPlanned.Load() {
		t.Fatal("expected the restart to be flagged as planned")
	}

	if !ps.Healthy() {
		t.Fatal("expected a planned restart to report healthy")
	}

	close(release)
}

// TestProcessSupervisor_Healthy_UnplannedRestart verifies the counterpart of
// [TestProcessSupervisor_Healthy_PlannedRestart]: a restart triggered by an
// unhealthy process keeps reporting unhealthy, so load balancers get honest
// information.
func TestProcessSupervisor_Healthy_UnplannedRestart(t *testing.T) {
	logger := slog.New(slog.DiscardHandler)

	restarting := make(chan struct{})
	release := make(chan struct{})

	var signalOne sync.Once
	process := &ProcessMock{
		StartMock: func(_ context.Context, _ *slog.Logger) error {
			signalOne.Do(func() { close(restarting) })
			<-release

			return nil
		},
		StopMock:    func(_ *slog.Logger) error { return nil },
		HealthyMock: func(_ *slog.Logger) bool { return false },
	}

	ps := newTestSupervisor(t, logger, process, 0, 0, 1, 0)
	ps.firstStart.Store(true)

	go func() {
		_ = ps.ensureHealthy(context.Background())
	}()

	select {
	case <-restarting:
	case <-time.After(10 * time.Second):
		t.Fatal("expected an unhealthy restart to be triggered")
	}

	if !ps.isRestarting.Load() {
		t.Fatal("expected the supervisor to be restarting")
	}

	if ps.restartPlanned.Load() {
		t.Fatal("expected the restart not to be flagged as planned")
	}

	if ps.Healthy() {
		t.Fatal("expected an unplanned restart to report unhealthy")
	}

	close(release)
}

// TestProcessSupervisor_doRestartLocked_DrainDeadline verifies that a drain
// unable to acquire every slot gives up on the context deadline and clears
// isRestarting. Without a deadline on the eager restart, a task that never
// completes would pin the flag and, since a planned restart reports healthy,
// leave the supervisor claiming health forever.
func TestProcessSupervisor_doRestartLocked_DrainDeadline(t *testing.T) {
	logger := slog.New(slog.DiscardHandler)

	var starts atomic.Int64
	process := &ProcessMock{
		StartMock: func(_ context.Context, _ *slog.Logger) error {
			starts.Add(1)

			return nil
		},
		StopMock:    func(_ *slog.Logger) error { return nil },
		HealthyMock: func(_ *slog.Logger) bool { return true },
	}

	// A concurrency of 2 makes the drain acquire one slot on top of the one the
	// triggering task hands over. Fill the semaphore so it never can, mimicking
	// a concurrent task that never completes.
	ps := newTestSupervisor(t, logger, process, 1, 0, 2, 0)
	ps.semaphore <- struct{}{}
	ps.semaphore <- struct{}{}

	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()

	err := ps.doRestartLocked(ctx, restartReasonMaxRequests)
	if err == nil {
		t.Fatal("expected the drain to fail on the context deadline")
	}

	if ps.isRestarting.Load() {
		t.Fatal("expected isRestarting to be cleared after a failed drain")
	}

	if starts.Load() != 0 {
		t.Fatalf("expected no restart attempt after a failed drain but got %d", starts.Load())
	}
}

// TestProcessSupervisor_maybeRestartAfterTask_Bounded verifies that the eager
// restart runs under a deadline. A concurrent task that never completes blocks
// the drain, and without a bound the restart goroutine would wait forever with
// isRestarting pinned, leaving Healthy() reporting a planned restart for good.
func TestProcessSupervisor_maybeRestartAfterTask_Bounded(t *testing.T) {
	logger := slog.New(slog.DiscardHandler)

	process := &ProcessMock{
		StartMock:   func(_ context.Context, _ *slog.Logger) error { return nil },
		StopMock:    func(_ *slog.Logger) error { return nil },
		HealthyMock: func(_ *slog.Logger) bool { return true },
	}

	ps := newTestSupervisor(t, logger, process, 1, 0, 2, 0)
	ps.eagerRestartTimeout = 100 * time.Millisecond
	ps.firstStart.Store(true)

	// Wedge one slot so the drain, which needs one on top of the slot the
	// triggering task hands over, can never complete.
	ps.semaphore <- struct{}{}

	err := ps.Run(context.Background(), logger, func() error { return nil })
	if err != nil {
		t.Fatalf("expected no error but got: %v", err)
	}

	waitFor := func(what string, want bool) {
		t.Helper()

		deadline := time.Now().Add(5 * time.Second)
		for ps.isRestarting.Load() != want {
			if time.Now().After(deadline) {
				t.Fatalf("timed out waiting for the eager restart to %s", what)
			}
			time.Sleep(5 * time.Millisecond)
		}
	}

	waitFor("start", true)
	waitFor("give up on its deadline", false)
}

// TestProcessSupervisor_Healthy_CachesPositiveResult verifies that a
// successful probe is cached for [healthCheckCacheTTL] so subsequent
// supervisor.Healthy() calls do not re-issue the underlying process
// check.
func TestProcessSupervisor_Healthy_CachesPositiveResult(t *testing.T) {
	logger := slog.New(slog.DiscardHandler)

	var calls atomic.Int64
	process := &ProcessMock{
		HealthyMock: func(_ *slog.Logger) bool {
			calls.Add(1)
			return true
		},
	}

	ps := newTestSupervisor(t, logger, process, 5, 0, 1, 0)
	ps.firstStart.Store(true)

	for range 5 {
		if !ps.Healthy() {
			t.Fatal("expected healthy")
		}
	}

	if got := calls.Load(); got != 1 {
		t.Fatalf("process.Healthy called %d times, want exactly 1 (cache should absorb the other 4)", got)
	}
}

// TestProcessSupervisor_Healthy_DoesNotCacheNegativeResult verifies that
// a probe failure is not cached: the next Healthy() call must re-issue
// the underlying process check so a recovered process surfaces on the
// very next probe.
func TestProcessSupervisor_Healthy_DoesNotCacheNegativeResult(t *testing.T) {
	logger := slog.New(slog.DiscardHandler)

	var calls atomic.Int64
	var processHealthy atomic.Bool
	process := &ProcessMock{
		HealthyMock: func(_ *slog.Logger) bool {
			calls.Add(1)
			return processHealthy.Load()
		},
	}

	ps := newTestSupervisor(t, logger, process, 5, 0, 1, 0)
	ps.firstStart.Store(true)

	processHealthy.Store(false)
	_ = ps.Healthy()
	_ = ps.Healthy()
	if got := calls.Load(); got != 2 {
		t.Fatalf("after two failing probes, process.Healthy called %d times, want 2 (negative results must not be cached)", got)
	}

	processHealthy.Store(true)
	if !ps.Healthy() {
		t.Fatal("expected healthy on recovery")
	}
	if got := calls.Load(); got != 3 {
		t.Fatalf("after recovery, process.Healthy called %d times, want 3", got)
	}
}

func TestProcessSupervisor_Run(t *testing.T) {
	for _, tc := range []struct {
		scenario             string
		initiallyStarted     bool
		isRestarting         bool
		startError           error
		processHealthy       bool
		maxReqLimit          int64
		tasksToRun           int
		taskError            error
		expectError          bool
		skipCallsCheck       bool
		expectedStartCalls   int64
		expectedHealthyCalls int64
		expectedStopCalls    int64
		currentQueueSize     int64
		maxQueueSize         int64
	}{
		{
			scenario:             "successfully run task on non-started process",
			initiallyStarted:     false,
			isRestarting:         false,
			processHealthy:       true,
			maxReqLimit:          2,
			tasksToRun:           1,
			expectError:          false,
			expectedStartCalls:   1,
			expectedHealthyCalls: 1,
			expectedStopCalls:    0,
		},
		{
			scenario:             "cannot launch non-started process",
			initiallyStarted:     false,
			isRestarting:         false,
			startError:           errors.New("launch error"),
			processHealthy:       true,
			maxReqLimit:          2,
			tasksToRun:           1,
			expectError:          true,
			expectedStartCalls:   1,
			expectedHealthyCalls: 0,
			expectedStopCalls:    0,
		},
		{
			scenario:             "run task with unhealthy process causing restart",
			initiallyStarted:     true,
			isRestarting:         false,
			processHealthy:       false,
			maxReqLimit:          2,
			tasksToRun:           1,
			expectError:          false,
			expectedStartCalls:   1,
			expectedHealthyCalls: 1, // ensureHealthy alone: doRestart reads the restart count.
			expectedStopCalls:    1,
		},
		{
			scenario:             "cannot restart unhealthy process",
			startError:           errors.New("start error"),
			initiallyStarted:     true,
			isRestarting:         false,
			processHealthy:       false,
			maxReqLimit:          2,
			tasksToRun:           1,
			expectError:          true,
			expectedStartCalls:   1,
			expectedHealthyCalls: 1, // ensureHealthy alone: doRestart reads the restart count.
			expectedStopCalls:    1,
		},
		{
			scenario:         "ErrProcessAlreadyRestarting",
			initiallyStarted: true,
			isRestarting:     true,
			processHealthy:   false,
			maxReqLimit:      1,
			tasksToRun:       1,
			expectError:      true,
			skipCallsCheck:   true,
		},
		{
			scenario:             "run tasks reaching max request limit causing restart",
			initiallyStarted:     true,
			isRestarting:         false,
			processHealthy:       true,
			maxReqLimit:          2,
			tasksToRun:           3,
			expectError:          false,
			expectedStartCalls:   1,
			expectedHealthyCalls: 3,
			expectedStopCalls:    1,
		},
		{
			scenario:             "auto-restart after reaching max request limit",
			startError:           errors.New("start error"),
			initiallyStarted:     true,
			isRestarting:         false,
			processHealthy:       true,
			maxReqLimit:          2,
			tasksToRun:           2,
			expectError:          true,
			expectedStartCalls:   1,
			expectedHealthyCalls: 2,
			expectedStopCalls:    1,
		},
		{
			scenario:             "task error",
			initiallyStarted:     true,
			isRestarting:         false,
			processHealthy:       true,
			maxReqLimit:          0,
			tasksToRun:           1,
			taskError:            errors.New("task error"),
			expectError:          true,
			expectedStartCalls:   0,
			expectedHealthyCalls: 2, // ensureHealthy, then the check after the failed task.
			expectedStopCalls:    0,
		},
		{
			scenario:             "queue size exceeded",
			initiallyStarted:     false,
			isRestarting:         false,
			processHealthy:       true,
			maxReqLimit:          2,
			tasksToRun:           1,
			expectError:          true,
			expectedStartCalls:   0,
			expectedHealthyCalls: 0,
			expectedStopCalls:    0,
			currentQueueSize:     1,
			maxQueueSize:         1,
		},
		{
			scenario:             "queue size not exceeded",
			initiallyStarted:     false,
			isRestarting:         false,
			processHealthy:       true,
			maxReqLimit:          2,
			tasksToRun:           1,
			expectError:          true,
			expectedStartCalls:   1,
			expectedHealthyCalls: 1,
			expectedStopCalls:    0,
			currentQueueSize:     1,
			maxQueueSize:         2,
		},
	} {
		t.Run(tc.scenario, func(t *testing.T) {
			logger := slog.New(slog.DiscardHandler)

			var startCalls, healthyCalls, stopCalls atomic.Int64
			startCalls.Store(0)
			healthyCalls.Store(0)
			stopCalls.Store(0)

			process := &ProcessMock{
				StartMock: func(_ context.Context, logger *slog.Logger) error {
					startCalls.Add(1)
					return tc.startError
				},
				StopMock: func(logger *slog.Logger) error {
					stopCalls.Add(1)
					return nil
				},
				HealthyMock: func(logger *slog.Logger) bool {
					healthyCalls.Add(1)
					return tc.processHealthy
				},
			}

			ps := newTestSupervisor(t, logger, process, tc.maxReqLimit, tc.maxQueueSize, 1, 0)
			if tc.initiallyStarted {
				ps.firstStart.Store(true)
			}
			if tc.isRestarting {
				ps.isRestarting.Store(true)
			}
			if tc.currentQueueSize > 0 {
				ps.reqQueueSize.Store(tc.currentQueueSize)
			}

			task := func() error {
				return tc.taskError
			}

			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()

			var wg sync.WaitGroup
			errorChan := make(chan error, tc.tasksToRun)

			for i := 0; i < tc.tasksToRun; i++ {
				wg.Go(func() {
					err := ps.Run(ctx, logger, task)
					if err != nil {
						errorChan <- err
					}
				})
			}

			wg.Wait()
			close(errorChan)

			for err := range errorChan {
				if tc.expectError && err == nil {
					t.Fatal("expected an error but got none")
				}

				if !tc.expectError && err != nil {
					t.Fatalf("expected no error but got: %v", err)
				}
			}

			if tc.skipCallsCheck {
				return
			}

			// Making sure restarts are finished.
			ps.semaphore <- struct{}{}
			<-ps.semaphore

			if startCalls.Load() != tc.expectedStartCalls {
				t.Errorf("expected %d process.Start calls, got %d", tc.expectedStartCalls, startCalls.Load())
			}

			if healthyCalls.Load() != tc.expectedHealthyCalls {
				t.Errorf("expected %d process.Healthy calls, got %d", tc.expectedHealthyCalls, healthyCalls.Load())
			}

			if stopCalls.Load() != tc.expectedStopCalls {
				t.Errorf("expected %d process.Stop calls, got %d", tc.expectedStopCalls, stopCalls.Load())
			}
		})
	}
}

// TestProcessSupervisor_Run_HoldsSlotUntilTaskReturns checks that a task
// whose request gave up keeps its slot until it actually returns. Releasing it
// earlier would let another task run alongside it, past the concurrency limit.
func TestProcessSupervisor_Run_HoldsSlotUntilTaskReturns(t *testing.T) {
	logger := slog.New(slog.DiscardHandler)
	process := &ProcessMock{
		StartMock:   func(_ context.Context, logger *slog.Logger) error { return nil },
		StopMock:    func(logger *slog.Logger) error { return nil },
		HealthyMock: func(logger *slog.Logger) bool { return true },
	}
	ps := newTestSupervisor(t, logger, process, 0, 0, 1, 0)

	ctx, cancel := context.WithCancel(context.Background())
	running := make(chan struct{})
	release := make(chan struct{})
	firstDone := make(chan error, 1)

	go func() {
		firstDone <- ps.Run(ctx, logger, func() error {
			close(running)
			// A task that takes a while to unwind once its request is done.
			<-ctx.Done()
			<-release
			return ctx.Err()
		})
	}()

	<-running
	cancel()

	waitCtx, waitCancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer waitCancel()

	err := ps.Run(waitCtx, logger, func() error { return nil })
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected the second task to wait for the slot, got %v", err)
	}

	close(release)

	err = <-firstDone
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected the first task to return context.Canceled, got %v", err)
	}

	err = ps.Run(context.Background(), logger, func() error { return nil })
	if err != nil {
		t.Fatalf("expected a task to run once the slot is free, got %v", err)
	}
}

// TestProcessSupervisor_IdleShutdown_SkippedWhileSlotHeld checks that idle
// shutdown never stops the process under a task that holds a slot but has not
// counted itself active yet.
func TestProcessSupervisor_IdleShutdown_SkippedWhileSlotHeld(t *testing.T) {
	logger := slog.New(slog.DiscardHandler)

	var stopCalls atomic.Int64
	process := &ProcessMock{
		StartMock: func(_ context.Context, logger *slog.Logger) error { return nil },
		StopMock: func(logger *slog.Logger) error {
			stopCalls.Add(1)
			return nil
		},
		HealthyMock: func(logger *slog.Logger) bool { return true },
	}
	ps := newTestSupervisor(t, logger, process, 0, 0, 2, time.Hour)
	ps.firstStart.Store(true)
	ps.lastActivity.Store(time.Now().Add(-2 * time.Hour).UnixNano())

	ps.semaphore <- struct{}{}

	ps.maybeIdleShutdown()

	if stopCalls.Load() != 0 {
		t.Fatal("expected idle shutdown to skip while a slot is held")
	}
	if len(ps.semaphore) != 1 {
		t.Fatalf("expected idle shutdown to give back the slots it took, %d held", len(ps.semaphore))
	}

	<-ps.semaphore

	ps.maybeIdleShutdown()

	if stopCalls.Load() != 1 {
		t.Fatal("expected idle shutdown to stop the process once every slot is free")
	}
	if len(ps.semaphore) != 0 {
		t.Fatalf("expected idle shutdown to give back every slot, %d held", len(ps.semaphore))
	}
}

// TestProcessSupervisor_doRestart_SkipsRestartedProcess checks that tasks
// which all found the process unhealthy restart it once, not once each: the
// later ones find the restart count moved on since their probe.
func TestProcessSupervisor_doRestart_SkipsRestartedProcess(t *testing.T) {
	logger := slog.New(slog.DiscardHandler)

	var stopCalls atomic.Int64
	process := &ProcessMock{
		StartMock: func(_ context.Context, logger *slog.Logger) error { return nil },
		StopMock: func(logger *slog.Logger) error {
			stopCalls.Add(1)
			return nil
		},
		HealthyMock: func(logger *slog.Logger) bool { return true },
	}
	ps := newTestSupervisor(t, logger, process, 0, 0, 1, 0)
	ps.firstStart.Store(true)

	generation := ps.restartsCounter.Load()
	ps.restartsCounter.Add(1)

	err := ps.doRestart(context.Background(), restartReasonUnhealthy, generation)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if stopCalls.Load() != 0 {
		t.Fatal("expected no restart of a process another task already restarted")
	}
}

// TestProcessSupervisor_ensureHealthy_DuringRestart checks that a task which
// meets the restart of another gives up its slot, which that restart drains,
// and runs on no process that is about to stop.
func TestProcessSupervisor_ensureHealthy_DuringRestart(t *testing.T) {
	for _, tc := range []struct {
		scenario string
		restart  func(ps *processSupervisor)
	}{
		{scenario: "holding the lock", restart: func(ps *processSupervisor) { ps.restartMutex.Lock() }},
		{scenario: "draining the slots", restart: func(ps *processSupervisor) {
			ps.restartMutex.Lock()
			ps.isRestarting.Store(true)
		}},
	} {
		t.Run(tc.scenario, func(t *testing.T) {
			logger := slog.New(slog.DiscardHandler)
			process := &ProcessMock{
				StartMock:   func(_ context.Context, logger *slog.Logger) error { return nil },
				StopMock:    func(logger *slog.Logger) error { return nil },
				HealthyMock: func(logger *slog.Logger) bool { return false },
			}
			ps := newTestSupervisor(t, logger, process, 0, 0, 2, 0)
			ps.firstStart.Store(true)
			tc.restart(ps)

			done := make(chan error, 1)
			go func() { done <- ps.ensureHealthy(context.Background()) }()

			select {
			case err := <-done:
				if !errors.Is(err, ErrProcessAlreadyRestarting) {
					t.Fatalf("got %v, want %v", err, ErrProcessAlreadyRestarting)
				}
			case <-time.After(10 * time.Second):
				t.Fatal("the task still waits for the restart, with its slot")
			}
		})
	}
}

// TestProcessSupervisor_Run_TasksFindProcessDeadTogether checks that tasks
// which hold every slot when they find the process dead restart it once, and
// all run.
func TestProcessSupervisor_Run_TasksFindProcessDeadTogether(t *testing.T) {
	for _, tasks := range []int64{2, 4, 8} {
		t.Run(fmt.Sprintf("%d tasks", tasks), func(t *testing.T) {
			logger := slog.New(slog.DiscardHandler)

			var (
				startCalls, probes atomic.Int64
				allProbed          = make(chan struct{})
			)
			process := &ProcessMock{
				StartMock: func(_ context.Context, logger *slog.Logger) error {
					startCalls.Add(1)
					return nil
				},
				StopMock: func(logger *slog.Logger) error { return nil },
				HealthyMock: func(logger *slog.Logger) bool {
					// The process is dead for the first probe of every task.
					switch probe := probes.Add(1); {
					case probe > tasks:
						return true
					case probe == tasks:
						close(allProbed)
					}
					<-allProbed

					return false
				},
			}
			ps := newTestSupervisor(t, logger, process, 0, 0, tasks, 0)
			ps.firstStart.Store(true)

			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()

			var (
				wg  sync.WaitGroup
				ran atomic.Int64
			)
			for range tasks {
				wg.Go(func() {
					err := ps.Run(ctx, logger, func() error {
						ran.Add(1)
						return nil
					})
					if err != nil {
						t.Errorf("run: %v", err)
					}
				})
			}
			wg.Wait()

			if ran.Load() != tasks {
				t.Errorf("%d tasks ran, want %d", ran.Load(), tasks)
			}
			if startCalls.Load() != 1 {
				t.Errorf("%d restarts, want 1", startCalls.Load())
			}
			if held := len(ps.semaphore); held != 0 {
				t.Errorf("%d slots still held", held)
			}
			if queued, active := ps.reqQueueSize.Load(), ps.activeTasks.Load(); queued != 0 || active != 0 {
				t.Errorf("%d tasks queued and %d active, want none", queued, active)
			}
		})
	}
}

// TestProcessSupervisor_ensureHealthy_ProbesOnce checks that a task finding
// the process unhealthy restarts it after one probe. A second probe cost a
// hung Chromium another 5 seconds, which spent the request's time limit
// before the restart began. See https://github.com/gotenberg/gotenberg/issues/1726.
func TestProcessSupervisor_ensureHealthy_ProbesOnce(t *testing.T) {
	logger := slog.New(slog.DiscardHandler)

	var healthyCalls, stopCalls atomic.Int64
	process := &ProcessMock{
		StartMock: func(_ context.Context, logger *slog.Logger) error { return nil },
		StopMock: func(logger *slog.Logger) error {
			stopCalls.Add(1)
			return nil
		},
		HealthyMock: func(logger *slog.Logger) bool {
			healthyCalls.Add(1)
			return false
		},
	}
	ps := newTestSupervisor(t, logger, process, 0, 0, 1, 0)
	ps.firstStart.Store(true)

	err := ps.ensureHealthy(context.Background())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if healthyCalls.Load() != 1 {
		t.Errorf("expected one probe, got %d", healthyCalls.Load())
	}
	if stopCalls.Load() != 1 {
		t.Errorf("expected one restart, got %d", stopCalls.Load())
	}
}

// warningHandler tells whether it handled a warning, whatever goroutine logs.
type warningHandler struct{ warned *atomic.Bool }

func (h warningHandler) Enabled(_ context.Context, level slog.Level) bool {
	return level == slog.LevelWarn
}

func (h warningHandler) Handle(context.Context, slog.Record) error {
	h.warned.Store(true)
	return nil
}

func (h warningHandler) WithAttrs([]slog.Attr) slog.Handler { return h }
func (h warningHandler) WithGroup(string) slog.Handler      { return h }

// TestProcessSupervisor_Run_RestartsAfterFailure checks that a process found
// unhealthy after a failed task restarts in the background, before any other
// task, and that a healthy one is left alone. Either way, the slot comes back.
// See https://github.com/gotenberg/gotenberg/issues/1726.
func TestProcessSupervisor_Run_RestartsAfterFailure(t *testing.T) {
	for _, tc := range []struct {
		scenario    string
		taskErr     error
		healthy     bool
		wantRestart bool
		wantWarning bool
	}{
		{scenario: "process died during the task", taskErr: errors.New("task failed"), healthy: false, wantRestart: true, wantWarning: true},
		{scenario: "process stopped with its request", taskErr: context.DeadlineExceeded, healthy: false, wantRestart: true},
		{scenario: "process survived the task", taskErr: errors.New("task failed"), healthy: true, wantRestart: false},
	} {
		t.Run(tc.scenario, func(t *testing.T) {
			var warned atomic.Bool
			logger := slog.New(warningHandler{warned: &warned})

			var dead atomic.Bool
			var stopCalls atomic.Int64
			process := &ProcessMock{
				StartMock: func(_ context.Context, logger *slog.Logger) error {
					dead.Store(false)
					return nil
				},
				StopMock: func(logger *slog.Logger) error {
					stopCalls.Add(1)
					return nil
				},
				HealthyMock: func(logger *slog.Logger) bool { return !dead.Load() },
			}
			ps := newTestSupervisor(t, logger, process, 0, 0, 1, 0)

			err := ps.Run(context.Background(), logger, func() error {
				dead.Store(!tc.healthy)
				return tc.taskErr
			})
			if !errors.Is(err, tc.taskErr) {
				t.Fatalf("expected the task's error, got: %v", err)
			}

			deadline := time.Now().Add(2 * time.Second)
			for len(ps.semaphore) != 0 && time.Now().Before(deadline) {
				time.Sleep(5 * time.Millisecond)
			}
			if len(ps.semaphore) != 0 {
				t.Fatal("expected the slot back after the check")
			}

			if restarted := stopCalls.Load() == 1; restarted != tc.wantRestart {
				t.Errorf("restarted = %t, want %t", restarted, tc.wantRestart)
			}
			if warned.Load() != tc.wantWarning {
				t.Errorf("warned = %t, want %t", warned.Load(), tc.wantWarning)
			}
			if !ps.Healthy() {
				t.Error("expected the supervisor to report healthy after the check")
			}
		})
	}
}

// TestProcessSupervisor_Run_ShutdownDuringTask checks that a task the shutdown
// interrupts does not bring the process back.
func TestProcessSupervisor_Run_ShutdownDuringTask(t *testing.T) {
	logger := slog.New(slog.DiscardHandler)

	var running atomic.Bool
	var startCalls atomic.Int64
	process := &ProcessMock{
		StartMock: func(_ context.Context, logger *slog.Logger) error {
			startCalls.Add(1)
			running.Store(true)
			return nil
		},
		StopMock: func(logger *slog.Logger) error {
			running.Store(false)
			return nil
		},
		HealthyMock: func(logger *slog.Logger) bool { return running.Load() },
	}
	ps := newTestSupervisor(t, logger, process, 0, 0, 1, 0)

	err := ps.Run(context.Background(), logger, func() error {
		err := ps.Shutdown()
		if err != nil {
			t.Errorf("shutdown: %v", err)
		}
		return errors.New("interrupted")
	})
	if err == nil {
		t.Fatal("expected the task's error")
	}

	deadline := time.Now().Add(2 * time.Second)
	for len(ps.semaphore) != 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}

	if len(ps.semaphore) != 0 || startCalls.Load() != 1 {
		t.Errorf("got %d slots held and %d starts, want 0 and 1", len(ps.semaphore), startCalls.Load())
	}
}

func TestProcessSupervisor_ReqQueueSize(t *testing.T) {
	logger := slog.New(slog.DiscardHandler)
	process := &ProcessMock{
		StartMock: func(_ context.Context, logger *slog.Logger) error {
			return nil
		},
		HealthyMock: func(logger *slog.Logger) bool {
			return true
		},
	}
	ps := newTestSupervisor(t, logger, process, 0, 0, 1, 0)

	// Simulating a lock.
	ps.semaphore <- struct{}{}

	if ps.ReqQueueSize() != 0 {
		t.Fatalf("expected queue size to be 0 but got %d", ps.ReqQueueSize())
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	var wg sync.WaitGroup
	errorChan := make(chan error, 10)

	for range 10 {
		wg.Go(func() {
			err := ps.Run(ctx, logger, func() error {
				return nil
			})
			if err != nil {
				errorChan <- err
			}
		})
	}

	// We have to wait a little bit so that the request queue size may change.
	time.Sleep(10 * time.Millisecond)

	if ps.ReqQueueSize() != 10 {
		t.Fatalf("expected queue size to be 10 but got %d", ps.ReqQueueSize())
	}

	wg.Wait()
	close(errorChan)

	for err := range errorChan {
		if err == nil {
			t.Error("expected a lock error but got none")
		}
	}

	if ps.ReqQueueSize() != 0 {
		t.Errorf("expected queue size to be 0 but got %d", ps.ReqQueueSize())
	}
}

func TestProcessSupervisor_QueueSizeCAS(t *testing.T) {
	logger := slog.New(slog.DiscardHandler)

	process := &ProcessMock{
		StartMock: func(_ context.Context, logger *slog.Logger) error {
			return nil
		},
		HealthyMock: func(logger *slog.Logger) bool {
			return true
		},
	}

	maxQueueSize := int64(50)
	// maxConcurrency=1 so all goroutines block on the semaphore, exercising queue logic.
	ps := newTestSupervisor(t, logger, process, 0, maxQueueSize, 1, 0)

	// Simulating a lock so that all goroutines queue up.
	ps.semaphore <- struct{}{}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	goroutines := 100
	var wg sync.WaitGroup
	var exceeded atomic.Int64

	for range goroutines {
		wg.Go(func() {
			err := ps.Run(ctx, logger, func() error {
				return nil
			})
			if err != nil {
				if errors.Is(err, ErrMaximumQueueSizeExceeded) {
					exceeded.Add(1)
				}
			}
		})
	}

	// Wait a bit for goroutines to queue up.
	time.Sleep(50 * time.Millisecond)

	currentQueue := ps.ReqQueueSize()
	if currentQueue > maxQueueSize {
		t.Fatalf("queue size %d exceeded max %d", currentQueue, maxQueueSize)
	}

	cancel()
	wg.Wait()

	if exceeded.Load() < int64(goroutines)-maxQueueSize {
		t.Errorf("expected at least %d rejections, got %d", goroutines-int(maxQueueSize), exceeded.Load())
	}
}

func TestProcessSupervisor_QueueSizeIncludesActiveTasks(t *testing.T) {
	logger := slog.New(slog.DiscardHandler)

	process := &ProcessMock{
		StartMock: func(_ context.Context, logger *slog.Logger) error {
			return nil
		},
		HealthyMock: func(logger *slog.Logger) bool {
			return true
		},
	}

	// maxQueueSize=1, maxConcurrency=1: only one request at a time.
	ps := newTestSupervisor(t, logger, process, 0, 1, 1, 0)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	taskStarted := make(chan struct{})
	taskDone := make(chan struct{})

	// Start a long-running task that holds the slot.
	var wg sync.WaitGroup
	wg.Go(func() {
		err := ps.Run(ctx, logger, func() error {
			close(taskStarted)
			<-taskDone
			return nil
		})
		if err != nil {
			t.Errorf("first task: unexpected error: %v", err)
		}
	})

	// Wait for the first task to be running.
	<-taskStarted

	// A second request should be rejected immediately because the queue
	// slot is still held by the active task.
	err := ps.Run(ctx, logger, func() error {
		return nil
	})
	if !errors.Is(err, ErrMaximumQueueSizeExceeded) {
		t.Fatalf("expected ErrMaximumQueueSizeExceeded but got: %v", err)
	}

	close(taskDone)
	wg.Wait()
}

func TestProcessSupervisor_RestartsCount(t *testing.T) {
	for _, tc := range []struct {
		scenario              string
		initialRestartsCount  int64
		restartAttempts       int
		startError            error
		stopError             error
		expectedRestartsCount int64
	}{
		{
			scenario:              "no restarts, counter remains 0",
			initialRestartsCount:  0,
			restartAttempts:       0,
			expectedRestartsCount: 0,
		},
		{
			scenario:              "successful restart increases counter",
			initialRestartsCount:  0,
			restartAttempts:       1,
			startError:            nil,
			stopError:             nil,
			expectedRestartsCount: 1,
		},
		{
			scenario:              "failed to stop during restart, no impact",
			initialRestartsCount:  0,
			restartAttempts:       1,
			startError:            nil,
			stopError:             errors.New("stop error"),
			expectedRestartsCount: 1,
		},
		{
			scenario:              "multiple successful restarts",
			initialRestartsCount:  0,
			restartAttempts:       3,
			startError:            nil,
			stopError:             nil,
			expectedRestartsCount: 3,
		},
	} {
		t.Run(tc.scenario, func(t *testing.T) {
			logger := slog.New(slog.DiscardHandler)

			process := &ProcessMock{
				StartMock: func(_ context.Context, logger *slog.Logger) error {
					return tc.startError
				},
				StopMock: func(logger *slog.Logger) error {
					return tc.stopError
				},
			}

			ps := newTestSupervisor(t, logger, process, 0, 0, 1, 0)
			ps.restartsCounter.Store(tc.initialRestartsCount)

			for i := 0; i < tc.restartAttempts; i++ {
				_ = ps.restart(context.Background())
			}

			actualRestartsCount := ps.RestartsCount()
			if actualRestartsCount != tc.expectedRestartsCount {
				t.Fatalf("expected restarts count to be %d, but got  %d", tc.expectedRestartsCount, actualRestartsCount)
			}
		})
	}
}

func TestProcessSupervisor_ConcurrentRun(t *testing.T) {
	logger := slog.New(slog.DiscardHandler)

	var startCalls atomic.Int64
	process := &ProcessMock{
		StartMock: func(_ context.Context, logger *slog.Logger) error {
			startCalls.Add(1)
			return nil
		},
		StopMock: func(logger *slog.Logger) error {
			return nil
		},
		HealthyMock: func(logger *slog.Logger) bool {
			return true
		},
	}

	maxConcurrency := int64(3)
	ps := newTestSupervisor(t, logger, process, 0, 0, maxConcurrency, 0)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	var running atomic.Int64
	var maxRunning atomic.Int64

	var wg sync.WaitGroup
	tasks := 6

	for range tasks {
		wg.Go(func() {
			err := ps.Run(ctx, logger, func() error {
				cur := running.Add(1)
				for {
					old := maxRunning.Load()
					if cur <= old || maxRunning.CompareAndSwap(old, cur) {
						break
					}
				}
				time.Sleep(50 * time.Millisecond)
				running.Add(-1)
				return nil
			})
			if err != nil {
				t.Errorf("unexpected error: %v", err)
			}
		})
	}

	wg.Wait()

	observed := maxRunning.Load()
	if observed > maxConcurrency {
		t.Fatalf("expected at most %d concurrent tasks, but observed %d", maxConcurrency, observed)
	}
	if observed < 2 {
		t.Fatalf("expected concurrent execution (at least 2 tasks running simultaneously), but observed max %d", observed)
	}

	if startCalls.Load() != 1 {
		t.Errorf("expected 1 start call, got %d", startCalls.Load())
	}
}

func TestProcessSupervisor_RestartDrainsAllSlots(t *testing.T) {
	logger := slog.New(slog.DiscardHandler)

	process := &ProcessMock{
		StartMock: func(_ context.Context, logger *slog.Logger) error {
			return nil
		},
		StopMock: func(logger *slog.Logger) error {
			return nil
		},
		HealthyMock: func(logger *slog.Logger) bool {
			return true
		},
	}

	maxConcurrency := int64(3)
	ps := newTestSupervisor(t, logger, process, 3, 0, maxConcurrency, 0)
	ps.firstStart.Store(true)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	var wg sync.WaitGroup
	tasks := 3

	for range tasks {
		wg.Go(func() {
			err := ps.Run(ctx, logger, func() error {
				time.Sleep(50 * time.Millisecond)
				return nil
			})
			if err != nil {
				t.Errorf("unexpected error: %v", err)
			}
		})
	}

	wg.Wait()

	// Wait for the async restart goroutine to complete.
	deadline := time.After(5 * time.Second)
	for ps.RestartsCount() < 1 {
		select {
		case <-deadline:
			t.Fatal("timed out waiting for restart to complete")
		default:
			time.Sleep(10 * time.Millisecond)
		}
	}

	if ps.RestartsCount() != 1 {
		t.Fatalf("expected 1 restart, got %d", ps.RestartsCount())
	}
}

func TestProcessSupervisor_IdleShutdown(t *testing.T) {
	logger := slog.New(slog.DiscardHandler)

	var stopCalls atomic.Int64
	process := &ProcessMock{
		StartMock: func(_ context.Context, logger *slog.Logger) error {
			return nil
		},
		StopMock: func(logger *slog.Logger) error {
			stopCalls.Add(1)
			return nil
		},
		HealthyMock: func(logger *slog.Logger) bool {
			return true
		},
	}

	idleTimeout := 50 * time.Millisecond
	ps := newTestSupervisor(t, logger, process, 0, 0, 1, idleTimeout)

	ctx := context.Background()
	err := ps.Run(ctx, logger, func() error {
		return nil
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	// Wait for idle shutdown to fire.
	deadline := time.After(2 * time.Second)
	for ps.firstStart.Load() {
		select {
		case <-deadline:
			t.Fatal("timed out waiting for idle shutdown")
		default:
			time.Sleep(10 * time.Millisecond)
		}
	}

	if stopCalls.Load() < 1 {
		t.Fatal("expected process to be stopped via idle shutdown")
	}

	// Verify re-launch on next request.
	err = ps.Run(ctx, logger, func() error {
		return nil
	})
	if err != nil {
		t.Fatalf("unexpected error on re-launch: %v", err)
	}

	if !ps.firstStart.Load() {
		t.Fatal("expected process to be re-launched after idle shutdown")
	}
}

func TestProcessSupervisor_RetryAfterFailedFirstStart(t *testing.T) {
	// Regression test for https://github.com/gotenberg/gotenberg/issues/1538:
	// a failed first launch must not poison the supervisor; the next request
	// must retry Launch() instead of returning the cached error forever.
	logger := slog.New(slog.DiscardHandler)

	var startCalls atomic.Int64
	process := &ProcessMock{
		StartMock: func(_ context.Context, logger *slog.Logger) error {
			if startCalls.Add(1) == 1 {
				return errors.New("first start failed")
			}
			return nil
		},
		StopMock: func(logger *slog.Logger) error {
			return nil
		},
		HealthyMock: func(logger *slog.Logger) bool {
			return true
		},
	}

	ps := newTestSupervisor(t, logger, process, 0, 0, 1, 0)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	err := ps.Run(ctx, logger, func() error { return nil })
	if err == nil {
		t.Fatal("expected first Run to fail because Launch failed")
	}
	if ps.firstStart.Load() {
		t.Fatal("firstStart must remain false after a failed Launch")
	}

	err = ps.Run(ctx, logger, func() error { return nil })
	if err != nil {
		t.Fatalf("expected second Run to succeed after the supervisor retries Launch, got: %v", err)
	}
	if !ps.firstStart.Load() {
		t.Fatal("expected firstStart to be set after the second Launch succeeds")
	}
	if got := startCalls.Load(); got != 2 {
		t.Fatalf("expected exactly 2 Start calls, got %d", got)
	}
}

func TestProcessSupervisor_IdleShutdownSkippedWhenActive(t *testing.T) {
	logger := slog.New(slog.DiscardHandler)

	var stopCalls atomic.Int64
	taskRunning := make(chan struct{})
	taskDone := make(chan struct{})

	process := &ProcessMock{
		StartMock: func(_ context.Context, logger *slog.Logger) error {
			return nil
		},
		StopMock: func(logger *slog.Logger) error {
			stopCalls.Add(1)
			return nil
		},
		HealthyMock: func(logger *slog.Logger) bool {
			return true
		},
	}

	idleTimeout := 50 * time.Millisecond
	ps := newTestSupervisor(t, logger, process, 0, 0, 1, idleTimeout)

	ctx := context.Background()
	go func() {
		_ = ps.Run(ctx, logger, func() error {
			close(taskRunning)
			<-taskDone
			return nil
		})
	}()

	<-taskRunning

	// Wait longer than the idle timeout while a task is active.
	time.Sleep(idleTimeout * 3)

	if stopCalls.Load() > 0 {
		t.Fatal("idle shutdown should not fire while a task is active")
	}

	close(taskDone)
}

func TestProcessSupervisor_ConversionsSinceRestart(t *testing.T) {
	process := &ProcessMock{
		StartMock:   func(context.Context, *slog.Logger) error { return nil },
		StopMock:    func(*slog.Logger) error { return nil },
		HealthyMock: func(*slog.Logger) bool { return true },
	}
	s := newTestSupervisor(t, slog.New(slog.DiscardHandler), process, 0, 0, 1, 0)

	if got := s.ConversionsSinceRestart(); got != 0 {
		t.Errorf("expected 0 conversions initially, got %d", got)
	}

	s.reqCounter.Store(7)
	if got := s.ConversionsSinceRestart(); got != 7 {
		t.Errorf("expected 7 conversions, got %d", got)
	}

	if err := s.restart(context.Background()); err != nil {
		t.Fatalf("restart: %v", err)
	}
	if got := s.ConversionsSinceRestart(); got != 0 {
		t.Errorf("expected 0 conversions after restart, got %d", got)
	}
}

func TestProcessSupervisor_RunEmitsSubSpans(t *testing.T) {
	recorder := newTestSpanRecorder(t)

	process := &ProcessMock{
		StartMock:   func(context.Context, *slog.Logger) error { return nil },
		StopMock:    func(*slog.Logger) error { return nil },
		HealthyMock: func(*slog.Logger) bool { return true },
	}
	s, err := NewProcessSupervisor(slog.New(slog.DiscardHandler), "chromium", process, SupervisorOptions{})
	if err != nil {
		t.Fatalf("create supervisor: %v", err)
	}

	err = s.Run(context.Background(), slog.New(slog.DiscardHandler), func() error { return nil })
	if err != nil {
		t.Fatalf("run: %v", err)
	}

	var queueWaits, processStarts int
	var startReason string
	for _, span := range recorder.Ended() {
		switch span.Name() {
		case "chromium.queue.wait":
			queueWaits++
		case "chromium.process.start":
			processStarts++
			for _, kv := range span.Attributes() {
				if string(kv.Key) == "gotenberg.process.start.reason" {
					startReason = kv.Value.AsString()
				}
			}
		}
	}

	if queueWaits != 1 {
		t.Errorf("expected 1 chromium.queue.wait span, got %d", queueWaits)
	}
	if processStarts != 1 {
		t.Errorf("expected 1 chromium.process.start span (first start), got %d", processStarts)
	}
	if startReason != "first_start" {
		t.Errorf("expected process start reason first_start, got %q", startReason)
	}
}

func newTestSupervisor(t *testing.T, logger *slog.Logger, process Process, restartAfter, maxQueueSize, maxConcurrency int64, idleShutdownTimeout time.Duration) *processSupervisor {
	t.Helper()

	ps, err := NewProcessSupervisor(logger, "test", process, SupervisorOptions{
		RestartAfter:        restartAfter,
		MaxQueueSize:        maxQueueSize,
		MaxConcurrency:      maxConcurrency,
		IdleShutdownTimeout: idleShutdownTimeout,
	})
	if err != nil {
		t.Fatalf("create supervisor: %v", err)
	}

	return ps.(*processSupervisor)
}

// staleProcessMock is a [ProcessMock] that is a [StaleProcess] too.
type staleProcessMock struct {
	*ProcessMock

	StaleMock func(logger *slog.Logger) bool
}

// Stale calls StaleMock.
func (p *staleProcessMock) Stale(logger *slog.Logger) bool {
	return p.StaleMock(logger)
}

// TestProcessSupervisor_Run_RestartsStaleProcess verifies that a
// [StaleProcess] reporting a changed configuration restarts before the next
// task runs, and once.
func TestProcessSupervisor_Run_RestartsStaleProcess(t *testing.T) {
	logger := slog.New(slog.DiscardHandler)

	var (
		starts atomic.Int64
		stale  atomic.Bool
	)
	process := &staleProcessMock{
		ProcessMock: &ProcessMock{
			StartMock: func(_ context.Context, _ *slog.Logger) error {
				starts.Add(1)
				stale.Store(false)

				return nil
			},
			StopMock:    func(_ *slog.Logger) error { return nil },
			HealthyMock: func(_ *slog.Logger) bool { return true },
		},
		StaleMock: func(_ *slog.Logger) bool { return stale.Load() },
	}

	ps := newTestSupervisor(t, logger, process, 0, 0, 1, 0)

	// startsAtTask runs a task and returns the number of starts it saw.
	startsAtTask := func() int64 {
		t.Helper()

		var seen int64
		err := ps.Run(context.Background(), logger, func() error {
			seen = starts.Load()
			return nil
		})
		if err != nil {
			t.Fatalf("expected no error but got: %v", err)
		}

		return seen
	}

	if got := startsAtTask(); got != 1 {
		t.Fatalf("expected the first task to run on start 1, got %d", got)
	}

	stale.Store(true)

	if got := startsAtTask(); got != 2 {
		t.Fatalf("expected the stale process to restart before the task, which then runs on start 2, got %d", got)
	}

	if got := startsAtTask(); got != 2 {
		t.Fatalf("expected no restart of a process that is no longer stale, got start %d", got)
	}

	if got := ps.RestartsCount(); got != 1 {
		t.Fatalf("expected 1 restart, got %d", got)
	}
}

// TestProcessSupervisor_Healthy_StaleRestart verifies that the restart of a
// stale process is a planned one: the process served until then, so the
// supervisor keeps reporting healthy.
func TestProcessSupervisor_Healthy_StaleRestart(t *testing.T) {
	logger := slog.New(slog.DiscardHandler)

	restarting := make(chan struct{})
	release := make(chan struct{})

	var (
		starts    atomic.Int64
		stale     atomic.Bool
		signalOne sync.Once
	)
	process := &staleProcessMock{
		ProcessMock: &ProcessMock{
			StartMock: func(_ context.Context, _ *slog.Logger) error {
				stale.Store(false)

				// Hold the restart open so the assertions below run inside it.
				if starts.Add(1) > 1 {
					signalOne.Do(func() { close(restarting) })
					<-release
				}

				return nil
			},
			StopMock:    func(_ *slog.Logger) error { return nil },
			HealthyMock: func(_ *slog.Logger) bool { return true },
		},
		StaleMock: func(_ *slog.Logger) bool { return stale.Load() },
	}

	ps := newTestSupervisor(t, logger, process, 0, 0, 1, 0)

	err := ps.Run(context.Background(), logger, func() error { return nil })
	if err != nil {
		t.Fatalf("expected no error but got: %v", err)
	}

	stale.Store(true)

	done := make(chan error, 1)
	go func() {
		done <- ps.Run(context.Background(), logger, func() error { return nil })
	}()

	select {
	case <-restarting:
	case <-time.After(10 * time.Second):
		t.Fatal("expected a restart of the stale process")
	}

	if !ps.isRestarting.Load() {
		t.Fatal("expected the supervisor to be restarting")
	}

	if !ps.restartPlanned.Load() {
		t.Fatal("expected the restart to be flagged as planned")
	}

	if !ps.Healthy() {
		t.Fatal("expected a planned restart to report healthy")
	}

	close(release)

	select {
	case err = <-done:
		if err != nil {
			t.Fatalf("expected no error but got: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("expected the task to run after the restart")
	}
}

// TestProcessSupervisor_ensureFresh_DuringRestart verifies that a task which
// meets the restart of another gives up its slot, which that restart drains,
// and does not run on the stale process that is about to stop.
func TestProcessSupervisor_ensureFresh_DuringRestart(t *testing.T) {
	for _, tc := range []struct {
		scenario string
		restart  func(ps *processSupervisor)
	}{
		{scenario: "holding the lock", restart: func(ps *processSupervisor) { ps.restartMutex.Lock() }},
		{scenario: "draining the slots", restart: func(ps *processSupervisor) {
			ps.restartMutex.Lock()
			ps.isRestarting.Store(true)
		}},
	} {
		t.Run(tc.scenario, func(t *testing.T) {
			logger := slog.New(slog.DiscardHandler)

			var starts atomic.Int64
			process := &staleProcessMock{
				ProcessMock: &ProcessMock{
					StartMock: func(_ context.Context, _ *slog.Logger) error {
						starts.Add(1)
						return nil
					},
					StopMock:    func(_ *slog.Logger) error { return nil },
					HealthyMock: func(_ *slog.Logger) bool { return true },
				},
				StaleMock: func(_ *slog.Logger) bool { return true },
			}
			ps := newTestSupervisor(t, logger, process, 0, 0, 2, 0)
			ps.firstStart.Store(true)
			tc.restart(ps)

			done := make(chan error, 1)
			go func() { done <- ps.ensureFresh(context.Background()) }()

			select {
			case err := <-done:
				if !errors.Is(err, ErrProcessAlreadyRestarting) {
					t.Fatalf("got %v, want %v", err, ErrProcessAlreadyRestarting)
				}
			case <-time.After(10 * time.Second):
				t.Fatal("the task still waits for the restart, with its slot")
			}

			if got := starts.Load(); got != 0 {
				t.Fatalf("expected the task to leave the restart to the other one, got %d starts", got)
			}
		})
	}
}

// TestProcessSupervisor_Run_RestartsStaleProcessOnce verifies that tasks
// finding the process stale at the same time restart it once, that none runs
// on the stale process, and that none waits on a slot another one holds.
func TestProcessSupervisor_Run_RestartsStaleProcessOnce(t *testing.T) {
	logger := slog.New(slog.DiscardHandler)

	const (
		maxConcurrency = 6
		tasks          = 48
	)

	var (
		starts     atomic.Int64
		stale      atomic.Bool
		ranOnStale atomic.Int64
	)
	process := &staleProcessMock{
		ProcessMock: &ProcessMock{
			StartMock: func(_ context.Context, _ *slog.Logger) error {
				starts.Add(1)
				// Widen the window in which the other tasks queue again.
				time.Sleep(20 * time.Millisecond)
				stale.Store(false)

				return nil
			},
			StopMock:    func(_ *slog.Logger) error { return nil },
			HealthyMock: func(_ *slog.Logger) bool { return true },
		},
		StaleMock: func(_ *slog.Logger) bool { return stale.Load() },
	}

	ps := newTestSupervisor(t, logger, process, 0, 0, maxConcurrency, 0)

	err := ps.Run(context.Background(), logger, func() error { return nil })
	if err != nil {
		t.Fatalf("expected no error but got: %v", err)
	}

	stale.Store(true)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	errs := make(chan error, tasks)
	for range tasks {
		go func() {
			errs <- ps.Run(ctx, logger, func() error {
				if starts.Load() != 2 {
					ranOnStale.Add(1)
				}
				time.Sleep(time.Millisecond)

				return nil
			})
		}()
	}

	for range tasks {
		err = <-errs
		if err != nil {
			t.Fatalf("expected no error but got: %v", err)
		}
	}

	if got := starts.Load(); got != 2 {
		t.Fatalf("expected 2 starts, the first one and 1 restart, got %d", got)
	}

	if got := ranOnStale.Load(); got != 0 {
		t.Fatalf("expected every task to run after the restart, %d ran on the stale process", got)
	}
}
