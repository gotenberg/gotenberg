package gotenberg

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"go.opentelemetry.io/otel/trace"
)

// ErrMaximumQueueSizeExceeded happens if Run() is called but the maximum queue
// size is already used.
var ErrMaximumQueueSizeExceeded = errors.New("maximum queue size exceeded")

// QueueFullError tells which engine refused a run, and how many it held. It
// matches [ErrMaximumQueueSizeExceeded].
type QueueFullError struct {
	// Engine is the engine, as its flags start: chromium, convert or
	// libreoffice.
	Engine string

	// Held is how many runs the engine held, the running ones included.
	Held int64

	// Limit is how many it may hold.
	Limit int64
}

// Error implements the error interface.
func (e *QueueFullError) Error() string {
	return fmt.Sprintf("%s: %s holds %d requests, %d allowed", ErrMaximumQueueSizeExceeded, e.Engine, e.Held, e.Limit)
}

// Unwrap returns [ErrMaximumQueueSizeExceeded].
func (e *QueueFullError) Unwrap() error {
	return ErrMaximumQueueSizeExceeded
}

// QueueOptions configures a [Queue].
type QueueOptions struct {
	// MaxSize rejects a run with [ErrMaximumQueueSizeExceeded] once the queue
	// holds this number of runs, the running ones included. 0 means no limit.
	MaxSize int64

	// MaxConcurrency is the number of runs going on at once. It defaults to
	// 1.
	MaxConcurrency int64

	// ErrorType maps the error of a failed run to the error.type attribute of
	// the gotenberg.<engine>.requests, gotenberg.<engine>.conversion.duration
	// and gotenberg.<engine>.queue.wait.duration metrics. It defaults to
	// [ClassifyError].
	ErrorType func(error) string
}

// Queue bounds the runs of an engine: how many go on at once, and how many it
// holds. It measures them in the gotenberg.<engine>.* metrics.
//
// It serves an engine that works inside Gotenberg. An engine with a process of
// its own goes through a [ProcessSupervisor], which has a Queue and keeps the
// process alive.
type Queue struct {
	engine         string
	maxQueueSize   int64
	maxConcurrency int64
	semaphore      chan struct{}
	reqQueueSize   atomic.Int64
	activeTasks    atomic.Int64
	errorType      func(error) string
	metrics        runMetrics
}

// NewQueue initializes a new [Queue]. engine names the engine in the metrics,
// the telemetry spans and the [QueueFullError].
func NewQueue(engine string, opts QueueOptions) (*Queue, error) {
	if opts.MaxConcurrency < 1 {
		opts.MaxConcurrency = 1
	}

	if opts.ErrorType == nil {
		opts.ErrorType = ClassifyError
	}

	q := &Queue{
		engine:         engine,
		maxQueueSize:   opts.MaxSize,
		maxConcurrency: opts.MaxConcurrency,
		semaphore:      make(chan struct{}, opts.MaxConcurrency),
		errorType:      opts.ErrorType,
	}

	metrics, err := newRunMetrics(q)
	if err != nil {
		return nil, fmt.Errorf("create %s metrics: %w", engine, err)
	}
	q.metrics = metrics

	return q, nil
}

// Run waits for its turn and executes the task, whose error it returns as it
// is. The task must return once ctx is done: Run holds its slot until it does,
// so that the concurrency limit stays true.
//
// It fails with a [QueueFullError] when the queue has no room, and with the
// error of ctx when ctx is done before the turn comes.
func (q *Queue) Run(ctx context.Context, task func() error) (err error) {
	measure := q.measureRun(ctx)
	defer func() {
		measure.end(ctx, err)
	}()

	endWait := q.startWait(ctx)
	defer endWait()

	leave, err := q.enter()
	if err != nil {
		return err
	}
	defer leave()

	queued := time.Now()
	select {
	case q.semaphore <- struct{}{}:
	case <-ctx.Done():
		return q.waitError(ctx, queued)
	}

	q.activeTasks.Add(1)
	defer func() {
		q.activeTasks.Add(-1)
		<-q.semaphore
	}()

	endWait()
	measure.taskStarted()

	return task()
}

// waitError returns the error of a run whose ctx ended before its turn, with
// how long it waited since queued and the limit it waited for.
func (q *Queue) waitError(ctx context.Context, queued time.Time) error {
	limit := fmt.Sprintf("%d at once", q.maxConcurrency)
	// LibreOffice handles one document at a time, which no flag changes.
	if q.engine != "libreoffice" {
		limit += ", see " + FlagAndEnvVar(q.engine+"-max-concurrency")
	}

	return fmt.Errorf("waited %s for a free %s slot (%s): %w", time.Since(queued).Round(time.Millisecond), q.engine, limit, ctx.Err())
}

// enter counts one more run in the queue until leave is called, or fails when
// the queue is full. The check and the count are one step, which avoids the
// race of https://github.com/gotenberg/gotenberg/issues/951.
//
// A run leaves once it returns, whichever way it does, so that a running one
// counts too. See https://github.com/gotenberg/gotenberg/issues/1502.
func (q *Queue) enter() (leave func(), err error) {
	for {
		current := q.reqQueueSize.Load()
		if q.maxQueueSize > 0 && current >= q.maxQueueSize {
			return nil, &QueueFullError{Engine: q.engine, Held: current, Limit: q.maxQueueSize}
		}
		if q.reqQueueSize.CompareAndSwap(current, current+1) {
			return func() { q.reqQueueSize.Add(-1) }, nil
		}
	}
}

// startWait opens the span of the time a run spends before its task starts.
// The function returned ends it; only its first call counts.
func (q *Queue) startWait(ctx context.Context) (end func()) {
	_, span := Tracer().Start(ctx, q.engine+".queue.wait",
		trace.WithSpanKind(trace.SpanKindInternal),
	)

	return sync.OnceFunc(func() { span.End() })
}

// ReqQueueSize returns the number of runs the queue holds, the running ones
// included.
func (q *Queue) ReqQueueSize() int64 {
	return q.reqQueueSize.Load()
}

// ActiveTasksCount returns the number of running tasks.
func (q *Queue) ActiveTasksCount() int64 {
	return q.activeTasks.Load()
}
