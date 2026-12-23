package gotenberg

import (
	"context"
	"errors"
	"sync"
	"testing"
	"testing/synctest"
	"time"
)

func TestQueue_Run_Concurrency(t *testing.T) {
	for _, tc := range []struct {
		scenario       string
		maxConcurrency int64
		expectAtOnce   int64
		expectDuration time.Duration
	}{
		{scenario: "default to one at once", expectAtOnce: 1, expectDuration: 6 * time.Second},
		{scenario: "three at once", maxConcurrency: 3, expectAtOnce: 3, expectDuration: 2 * time.Second},
	} {
		t.Run(tc.scenario, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				q, err := NewQueue("convert", QueueOptions{MaxConcurrency: tc.maxConcurrency})
				if err != nil {
					t.Fatalf("expected no error but got: %v", err)
				}

				var (
					mu     sync.Mutex
					atOnce int64
					wg     sync.WaitGroup
				)
				start := time.Now()
				for range 6 {
					wg.Go(func() {
						err := q.Run(t.Context(), func() error {
							mu.Lock()
							atOnce = max(atOnce, q.ActiveTasksCount())
							mu.Unlock()
							time.Sleep(time.Second)
							return nil
						})
						if err != nil {
							t.Errorf("expected no error but got: %v", err)
						}
					})
				}
				synctest.Wait()

				if size := q.ReqQueueSize(); size != 6 {
					t.Errorf("expected the queue to hold 6 runs, running ones included, but got %d", size)
				}

				wg.Wait()

				if atOnce != tc.expectAtOnce || time.Since(start) != tc.expectDuration {
					t.Errorf("expected %d runs at once for %s, but got %d for %s", tc.expectAtOnce, tc.expectDuration, atOnce, time.Since(start))
				}
				if q.ReqQueueSize() != 0 || q.ActiveTasksCount() != 0 {
					t.Errorf("expected an empty queue, but it holds %d runs, %d of them running", q.ReqQueueSize(), q.ActiveTasksCount())
				}
			})
		})
	}
}

func TestQueue_Run_Error(t *testing.T) {
	errTask := errors.New("task failed")

	synctest.Test(t, func(t *testing.T) {
		q, err := NewQueue("convert", QueueOptions{MaxSize: 2, MaxConcurrency: 1})
		if err != nil {
			t.Fatalf("expected no error but got: %v", err)
		}

		release := make(chan struct{})
		first := make(chan error, 1)
		go func() {
			first <- q.Run(t.Context(), func() error {
				<-release
				return errTask
			})
		}()
		synctest.Wait()

		notRun := func() error {
			t.Error("expected the task not to run")
			return nil
		}

		waiting := make(chan error, 1)
		go func() {
			ctx, cancel := context.WithTimeout(t.Context(), time.Second)
			defer cancel()
			waiting <- q.Run(ctx, notRun)
		}()
		synctest.Wait()

		err = q.Run(t.Context(), notRun)
		var full *QueueFullError
		if !errors.As(err, &full) || !errors.Is(err, ErrMaximumQueueSizeExceeded) {
			t.Fatalf("expected a full queue but got: %v", err)
		}
		if *full != (QueueFullError{Engine: "convert", Held: 2, Limit: 2}) {
			t.Errorf("expected convert to hold 2 runs of 2 but got: %+v", *full)
		}

		err = <-waiting
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("expected the wait to end with its context but got: %v", err)
		}

		close(release)
		err = <-first
		if err != errTask { //nolint:errorlint // The queue returns the error as it is.
			t.Errorf("expected the error of the task but got: %v", err)
		}

		// The slots and the room are given back.
		for range 3 {
			err = q.Run(t.Context(), func() error { return nil })
			if err != nil {
				t.Errorf("expected no error but got: %v", err)
			}
		}
	})
}

// A task that panics gives its slot back: the router recovers the panic, and
// the engine must still serve the next request.
func TestQueue_Run_Panic(t *testing.T) {
	q, err := NewQueue("convert", QueueOptions{MaxSize: 1})
	if err != nil {
		t.Fatalf("expected no error but got: %v", err)
	}

	func() {
		defer func() {
			if recover() == nil {
				t.Error("expected the panic to go through")
			}
		}()
		_ = q.Run(t.Context(), func() error { panic("task") })
	}()

	if q.ReqQueueSize() != 0 || q.ActiveTasksCount() != 0 || len(q.semaphore) != 0 {
		t.Errorf("expected an empty queue, but it holds %d runs, %d of them running", q.ReqQueueSize(), q.ActiveTasksCount())
	}
}
