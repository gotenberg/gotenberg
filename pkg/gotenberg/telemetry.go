package gotenberg

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"slices"
	"strings"
	"sync"

	"github.com/hashicorp/go-retryablehttp"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/trace"
	"golang.org/x/term"

	"github.com/gotenberg/gotenberg/v9/pkg/gotenberg/internal/log"
	internalotel "github.com/gotenberg/gotenberg/v9/pkg/gotenberg/internal/otel"
)

// The formats of the standard logger, see [TelemetryConfig].
const (
	AutoLoggingFormat = "auto"
	JsonLoggingFormat = "json"
	TextLoggingFormat = "text"

	// GcpLoggingFormat is [AutoLoggingFormat] with the field names of Google
	// Cloud Logging.
	GcpLoggingFormat = "gcp"
)

// The logging levels, see [TelemetryConfig].
const (
	ErrorLoggingLevel = "error"
	WarnLoggingLevel  = "warn"
	InfoLoggingLevel  = "info"
	DebugLoggingLevel = "debug"
)

// The cases of the level the standard logger writes, see [TelemetryConfig].
const (
	LowerLevelCase = "lower"
	UpperLevelCase = "upper"
)

// TelemetryConfig gathers the configuration data for Gotenberg's telemetry.
type TelemetryConfig struct {
	ServiceName    string
	ServiceVersion string

	LogLevel              string
	LogFieldsPrefix       string
	LogStdFormat          string
	LogStdEnableGcpFields bool
	LogStdLevelCase       string
}

// The flags [ParsedFlags.StdLogFormat] reads.
const (
	stdFormatFlag = "log-std-format"
	gcpFieldsFlag = "log-std-enable-gcp-fields"
)

// StdLogFormat returns the format of the logs on the standard output, and
// whether they take the field names of Google Cloud Logging: the values of
// [TelemetryConfig] for --log-std-format (LOG_STD_FORMAT) and the deprecated
// --log-std-enable-gcp-fields (LOG_STD_ENABLE_GCP_FIELDS). The deprecated flag,
// set to false, still turns the names off.
func (f *ParsedFlags) StdLogFormat() (format string, gcpFields bool) {
	format, gcpFields = f.MustString(stdFormatFlag), f.MustBool(gcpFieldsFlag)
	if format != GcpLoggingFormat {
		return format, gcpFields
	}

	return AutoLoggingFormat, gcpFields || !f.Changed(gcpFieldsFlag)
}

func (cfg TelemetryConfig) slogLevel() slog.Level {
	var level slog.Level
	err := level.UnmarshalText([]byte(cfg.LogLevel))
	if err != nil {
		return slog.LevelInfo
	}
	return level
}

// Interactive reports whether a person reads the standard output: it is a
// terminal, and the log format is not JSON. The startup summary then prints
// as text (see [Startup.Write]) rather than as a log record.
func (cfg TelemetryConfig) Interactive() bool {
	// #nosec: G115
	return cfg.LogStdFormat != JsonLoggingFormat && term.IsTerminal(int(os.Stdout.Fd()))
}

// Validate validates the telemetry configuration.
func (cfg TelemetryConfig) Validate() error {
	var err error

	if cfg.ServiceName == "" {
		err = errors.Join(err,
			errors.New("service name must not be empty"),
		)
	}

	if cfg.ServiceVersion == "" {
		err = errors.Join(err,
			errors.New("service version must not be empty"),
		)
	}

	switch cfg.LogLevel {
	case ErrorLoggingLevel, WarnLoggingLevel, InfoLoggingLevel, DebugLoggingLevel:
		break
	default:
		err = errors.Join(
			err,
			fmt.Errorf("invalid value '%s' for %s: give %s, %s, %s or %s", cfg.LogLevel, FlagAndEnvVar("log-level"), ErrorLoggingLevel, WarnLoggingLevel, InfoLoggingLevel, DebugLoggingLevel),
		)
	}

	switch cfg.LogStdFormat {
	case AutoLoggingFormat, JsonLoggingFormat, TextLoggingFormat:
		break
	default:
		err = errors.Join(
			err,
			fmt.Errorf("invalid value '%s' for %s: give %s, %s, %s or %s", cfg.LogStdFormat, FlagAndEnvVar("log-std-format"), AutoLoggingFormat, JsonLoggingFormat, TextLoggingFormat, GcpLoggingFormat),
		)
	}

	switch cfg.LogStdLevelCase {
	case LowerLevelCase, UpperLevelCase:
		break
	default:
		err = errors.Join(
			err,
			fmt.Errorf("invalid value '%s' for %s: give %s or %s", cfg.LogStdLevelCase, FlagAndEnvVar("log-std-level-case"), LowerLevelCase, UpperLevelCase),
		)
	}

	return err
}

// StartTelemetry starts the telemetry utilities.
func StartTelemetry(cfg TelemetryConfig) (shutdown func(context.Context) error, err error) {
	var handlers []slog.Handler

	stdHandler, err := log.NewStdHandler(cfg.slogLevel(), cfg.LogStdFormat, cfg.LogFieldsPrefix, cfg.LogStdEnableGcpFields, cfg.LogStdLevelCase)
	if err != nil {
		return nil, fmt.Errorf("get standard logger handler: %w", err)
	}
	handlers = append(handlers, stdHandler)

	// We need a logger for the other providers.
	// We'll use the stdHandler for now.
	bootstrapLogger := slog.New(stdHandler)

	// OpenTelemetry.
	var shutdowns []func(context.Context) error

	shutdownFn, err := internalotel.InitTracerProvider(bootstrapLogger, cfg.ServiceName, cfg.ServiceVersion)
	if err != nil {
		return nil, fmt.Errorf("initialize OpenTelemetry tracer provider: %w", err)
	}
	shutdowns = append(shutdowns, shutdownFn)

	shutdownFn, err = internalotel.InitMeterProvider(bootstrapLogger, cfg.ServiceName, cfg.ServiceVersion)
	if err != nil {
		return nil, fmt.Errorf("initialize OpenTelemetry meter provider: %w", err)
	}
	shutdowns = append(shutdowns, shutdownFn)

	shutdownFn, otelHandler, err := internalotel.InitLoggerProvider(bootstrapLogger, cfg.ServiceName, cfg.ServiceVersion)
	if err != nil {
		return nil, fmt.Errorf("initialize OpenTelemetry logger provider: %w", err)
	}
	handlers = append(handlers, log.LevelFilter(otelHandler, cfg.slogLevel()))
	shutdowns = append(shutdowns, shutdownFn)

	// Global logger.
	log.InitLogger(log.NewGotenbergHandler(log.FanOut(handlers...), cfg.LogFieldsPrefix))

	return func(ctx context.Context) error {
		filterErr := func(err error) error {
			if errors.Is(err, context.Canceled) {
				return nil
			}
			return err
		}

		var wg sync.WaitGroup
		var errs error
		var mu sync.Mutex

		for _, fn := range shutdowns {
			wg.Add(1)

			go func(shutdownFn func(context.Context) error) {
				defer wg.Done()

				shutdownErr := shutdownFn(ctx)
				if filterErr(shutdownErr) != nil {
					mu.Lock()
					errs = errors.Join(errs, shutdownErr)
					mu.Unlock()
				}
			}(fn)
		}

		wg.Wait()
		return errs
	}, nil
}

// Logger returns the global logger.
func Logger(mod Module) *slog.Logger {
	return log.Logger().With(slog.String("logger", mod.Descriptor().ID))
}

const (
	// instrumentationName is the name of the OpenTelemetry instrumentation
	// library.
	instrumentationName = "github.com/gotenberg/gotenberg"
)

// Tracer returns a [trace.Tracer] with the instrumentation name and version
// already set.
func Tracer() trace.Tracer {
	return otel.GetTracerProvider().Tracer(
		instrumentationName,
		trace.WithInstrumentationVersion(Version),
	)
}

// Meter returns a [metric.Meter] with the instrumentation name and version
// already set.
func Meter() metric.Meter {
	return otel.GetMeterProvider().Meter(
		instrumentationName,
		metric.WithInstrumentationVersion(Version),
	)
}

// LeveledLogger is a wrapper around a [slog.Logger] so that it may be used by a
// [retryablehttp.Client].
type LeveledLogger struct {
	logger *slog.Logger
	ctx    context.Context
}

// NewLeveledLogger instantiates a [LeveledLogger].
func NewLeveledLogger(logger *slog.Logger) *LeveledLogger {
	return &LeveledLogger{
		logger: logger,
		ctx:    context.Background(),
	}
}

// WithContext returns a new [LeveledLogger] with the given context.
func (leveled LeveledLogger) WithContext(ctx context.Context) *LeveledLogger {
	return &LeveledLogger{
		logger: leveled.logger,
		ctx:    ctx,
	}
}

// Error logs a message at the warning level using the wrapped slog.Logger: the
// client logs an attempt that failed, and may try again. Its caller reports
// the failure of the last one.
func (leveled LeveledLogger) Error(msg string, keysAndValues ...any) {
	leveled.logger.WarnContext(leveled.ctx, fmt.Sprintf("%s: %+v", msg, redactRetryLog(keysAndValues)))
}

// Warn logs a message at the warning level using the wrapped slog.Logger.
func (leveled LeveledLogger) Warn(msg string, keysAndValues ...any) {
	leveled.logger.WarnContext(leveled.ctx, fmt.Sprintf("%s: %+v", msg, redactRetryLog(keysAndValues)))
}

// Info logs a message at the info level using the wrapped slog.Logger.
func (leveled LeveledLogger) Info(msg string, keysAndValues ...any) {
	leveled.logger.InfoContext(leveled.ctx, fmt.Sprintf("%s: %+v", msg, redactRetryLog(keysAndValues)))
}

// Debug logs a message at the debug level using the wrapped slog.Logger.
func (leveled LeveledLogger) Debug(msg string, keysAndValues ...any) {
	leveled.logger.DebugContext(leveled.ctx, fmt.Sprintf("%s: %+v", msg, redactRetryLog(keysAndValues)))
}

// redactRetryLog redacts, as [RedactURL] does, the URLs among the key-value
// pairs a [retryablehttp.Client] logs: the "url" value, the "request" one,
// which is the method followed by the URL, and the URL of an "error".
func redactRetryLog(keysAndValues []any) []any {
	redacted := slices.Clone(keysAndValues)

	for i := 0; i+1 < len(redacted); i += 2 {
		switch value := redacted[i+1].(type) {
		case string:
			switch redacted[i] {
			case "url":
				redacted[i+1] = RedactURL(value)
			case "request":
				method, rawURL, ok := strings.Cut(value, " ")
				if ok {
					redacted[i+1] = method + " " + RedactURL(rawURL)
				}
			}
		case error:
			redacted[i+1] = RedactURLError(value)
		}
	}

	return redacted
}

// Interface guards.
var (
	_ retryablehttp.LeveledLogger = (*LeveledLogger)(nil)
)

// LevelFilter returns a [slog.Handler] that drops the records of next below
// level.
func LevelFilter(next slog.Handler, level slog.Level) slog.Handler {
	return log.LevelFilter(next, level)
}
