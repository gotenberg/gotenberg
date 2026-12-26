package pdf

import (
	"context"
	"fmt"

	"github.com/gotenberg/litho/pkg/models"
	"go.opentelemetry.io/otel/metric"

	"github.com/gotenberg/gotenberg/v9/pkg/gotenberg"
)

// observeSharedMemory creates the gotenberg.shared_memory.* instruments, which
// read stats at each collection. limit is the size of the memory all requests
// share, 0 without a bound.
func observeSharedMemory(stats func() models.MemoryPoolStats, limit int64) error {
	meter := gotenberg.Meter()

	usage, err := meter.Int64ObservableUpDownCounter(
		"gotenberg.shared_memory.usage",
		metric.WithDescription("Memory the conversions and the PDF work hold now"),
		metric.WithUnit("By"),
	)
	if err != nil {
		return fmt.Errorf("create shared memory usage counter: %w", err)
	}

	waits, err := meter.Int64ObservableCounter(
		"gotenberg.shared_memory.waits",
		metric.WithDescription("Total number of times work waited for shared memory"),
		metric.WithUnit("{wait}"),
	)
	if err != nil {
		return fmt.Errorf("create shared memory waits counter: %w", err)
	}

	waitTime, err := meter.Float64ObservableCounter(
		"gotenberg.shared_memory.wait.time",
		metric.WithDescription("Total time work waited for shared memory"),
		metric.WithUnit("s"),
	)
	if err != nil {
		return fmt.Errorf("create shared memory wait time counter: %w", err)
	}

	restarts, err := meter.Int64ObservableCounter(
		"gotenberg.shared_memory.restarts",
		metric.WithDescription("Total number of conversions stopped to make room, which start again"),
		metric.WithUnit("{restart}"),
	)
	if err != nil {
		return fmt.Errorf("create shared memory restarts counter: %w", err)
	}

	refusals, err := meter.Int64ObservableCounter(
		"gotenberg.shared_memory.refusals",
		metric.WithDescription("Total number of times a conversion larger than the shared memory was refused"),
		metric.WithUnit("{refusal}"),
	)
	if err != nil {
		return fmt.Errorf("create shared memory refusals counter: %w", err)
	}

	// One callback for all, so that one collection reports one state.
	_, err = meter.RegisterCallback(func(_ context.Context, o metric.Observer) error {
		s := stats()
		o.ObserveInt64(usage, s.Held)
		o.ObserveInt64(waits, s.Waits)
		o.ObserveFloat64(waitTime, s.Waited.Seconds())
		o.ObserveInt64(restarts, s.Restarts)
		o.ObserveInt64(refusals, s.Refusals)

		return nil
	}, usage, waits, waitTime, restarts, refusals)
	if err != nil {
		return fmt.Errorf("observe the shared memory: %w", err)
	}

	if limit <= 0 {
		return nil
	}

	_, err = meter.Int64ObservableUpDownCounter(
		"gotenberg.shared_memory.limit",
		metric.WithDescription("Memory the conversions and the PDF work may hold together"),
		metric.WithUnit("By"),
		metric.WithInt64Callback(func(_ context.Context, o metric.Int64Observer) error {
			o.Observe(limit)
			return nil
		}),
	)
	if err != nil {
		return fmt.Errorf("create shared memory limit counter: %w", err)
	}

	return nil
}
