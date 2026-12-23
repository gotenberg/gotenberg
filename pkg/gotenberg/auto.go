package gotenberg

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"os"
	runtimedebug "runtime/debug"
	"strconv"
	"strings"
	"time"

	flag "github.com/spf13/pflag"
)

const (
	// gracefulShutdownFlag holds how long Gotenberg waits for its requests
	// when it stops.
	gracefulShutdownFlag = "gotenberg-graceful-shutdown-duration"

	// minGracefulShutdown is the least [ParsedFlags.GracefulShutdownDuration]
	// works out.
	minGracefulShutdown = 30 * time.Second

	// MaxAutoConcurrency is the most [AutoConcurrency] returns, and what it
	// returns without a container limit.
	MaxAutoConcurrency = 6

	// memoryPerConversion is the memory [AutoConcurrency] counts for one
	// conversion.
	memoryPerConversion = 512 << 20
)

// autoDuration is the [flag.Value] of a duration Gotenberg works out unless
// the operator sets it.
type autoDuration struct {
	value time.Duration
	auto  bool
}

// String returns the duration, or auto.
func (d *autoDuration) String() string {
	if d.auto {
		return autoValue
	}

	return d.value.String()
}

// Type returns the type --help shows beside the flag.
func (d *autoDuration) Type() string { return "duration" }

// Set reads a duration, or auto.
func (d *autoDuration) Set(text string) error {
	if strings.EqualFold(text, autoValue) {
		*d = autoDuration{auto: true}
		return nil
	}

	value, err := time.ParseDuration(text)
	if err != nil {
		return errors.New(`must be a duration like "30s" or "5m", or auto to let Gotenberg work it out`)
	}
	*d = autoDuration{value: value}

	return nil
}

// AddGracefulShutdownFlag adds the flag that bounds the graceful shutdown to
// fs. Read it with [ParsedFlags.GracefulShutdownDuration].
func AddGracefulShutdownFlag(fs *flag.FlagSet) {
	fs.Var(&autoDuration{auto: true}, gracefulShutdownFlag, "Set how long Gotenberg waits for the running requests when it stops. auto waits as long as "+FlagAndEnvVar("api-timeout")+", and at least 30s")
}

// GracefulShutdownDuration returns how long to wait for the running requests:
// what the operator set or, by default, the time limit of a request, never
// under 30 seconds. auto tells which.
// It panics if the flag was not added with [AddGracefulShutdownFlag].
func (f *ParsedFlags) GracefulShutdownDuration() (duration time.Duration, auto bool) {
	value := f.Lookup(gracefulShutdownFlag).Value.(*autoDuration)
	if !value.auto {
		return value.value, false
	}

	if f.Lookup("api-timeout") == nil {
		return minGracefulShutdown, true
	}

	return max(minGracefulShutdown, f.MustDuration("api-timeout")), true
}

// AutoConcurrency returns how many conversions an engine may run at once in
// this container: one per 512 MiB of memory and two per CPU, whichever is
// less, from 1 to [MaxAutoConcurrency]. A limit the container does not have
// does not count.
func AutoConcurrency() int64 {
	concurrency := int64(MaxAutoConcurrency)

	memory, ok := ContainerMemoryMax()
	if ok {
		concurrency = min(concurrency, int64(min(memory/memoryPerConversion, MaxAutoConcurrency)))
	}

	cpus, ok := ContainerCpuLimit()
	if ok {
		concurrency = min(concurrency, int64(min(math.Floor(2*cpus), MaxAutoConcurrency)))
	}

	return max(concurrency, 1)
}

// goMemoryLimit returns the soft memory limit to give the Go runtime in this
// container: half of its memory when an engine shares it, and otherwise all of
// it but an eighth, at least 128 MiB, never under half. It reports false when
// the container has no memory limit.
func goMemoryLimit(engine bool) (int64, bool) {
	memory, ok := ContainerMemoryMax()
	if !ok || memory > math.MaxInt64 {
		return 0, false
	}

	limit := memory / 2
	if !engine {
		limit = max(limit, memory-min(memory, max(memory/8, 128<<20)))
	}

	return int64(limit), true
}

// SetAutoValues works out what depends on the container and on other flags,
// and logs what it chose in one line, with what the operator can set instead.
// It gives the Go runtime a soft memory limit, unless GOMEMLIMIT is set:
// descriptors tell whether the binary holds an engine that shares the memory.
func (f *ParsedFlags) SetAutoValues(ctx context.Context, logger *slog.Logger, descriptors []ModuleDescriptor) {
	var chromium, engine bool
	for _, desc := range descriptors {
		switch desc.ID {
		case "chromium":
			chromium = !f.Disabled(FeatureChromium)
			engine = engine || chromium
		case "libreoffice-api":
			engine = engine || !f.Disabled(FeatureLibreOffice)
		}
	}

	var values []string

	if chromium && f.MustLimit("chromium-max-concurrency").Auto {
		values = append(values, fmt.Sprintf("%s is %d", FlagAndEnvVar("chromium-max-concurrency"), AutoConcurrency()))
	}

	if os.Getenv("GOMEMLIMIT") == "" {
		limit, ok := goMemoryLimit(engine)
		if ok {
			runtimedebug.SetMemoryLimit(limit)
			values = append(values, "GOMEMLIMIT is "+FormatMemory(uint64(limit))) //nolint:gosec // a memory fits an int64.
		}
	}

	shutdown, auto := f.GracefulShutdownDuration()
	if auto {
		values = append(values, fmt.Sprintf("%s is %s", FlagAndEnvVar(gracefulShutdownFlag), shutdown))
	}

	if len(values) == 0 {
		return
	}

	memory, cpus := "no memory limit", "no CPU limit"
	if limit, ok := ContainerMemoryMax(); ok {
		memory = FormatMemory(limit) + " of memory"
	}
	if limit, ok := ContainerCpuLimit(); ok {
		cpus = strconv.FormatFloat(limit, 'g', 3, 64) + " CPU"
	}

	logger.InfoContext(ctx, fmt.Sprintf("values worked out for a container with %s and %s: %s", memory, cpus, strings.Join(values, ", ")))
}
