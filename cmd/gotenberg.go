package gotenbergcmd

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"
	"time"

	flag "github.com/spf13/pflag"
	"golang.org/x/sync/errgroup"

	"github.com/gotenberg/gotenberg/v9/pkg/gotenberg"
)

// telemetryShutdownTimeout bounds the final flush of spans, metrics, and logs.
const telemetryShutdownTimeout = 5 * time.Second

// Version is the... version of the Gotenberg application. We set it at the
// build stage of the Docker image.
var Version = "snapshot"

// addFlags adds the flags of Gotenberg and of its modules to fs.
func addFlags(fs *flag.FlagSet, descriptors []gotenberg.ModuleDescriptor) {
	fs.Bool("gotenberg-hide-banner", false, "Hide the ASCII art banner above the startup summary")
	gotenberg.AddGracefulShutdownFlag(fs)
	fs.Bool("gotenberg-build-debug-data", true, "Set if build data is needed")

	// Logging & telemetry flags.
	fs.String("log-level", gotenberg.InfoLoggingLevel, "Set the level of the logs, on the standard output (stdout or stderr) and in OpenTelemetry: error, warn, info or debug")
	fs.String("log-fields-prefix", "", "Prepend a specified prefix to each log field key, on the standard output (stdout or stderr) and in OpenTelemetry")
	fs.String("log-std-format", gotenberg.AutoLoggingFormat, "Set the format for the logs on the standard output (stdout or stderr): text, json, auto for text on a terminal and JSON elsewhere, or gcp for auto with the field names of Google Cloud Logging")
	fs.Bool("log-std-enable-gcp-fields", false, "Use GCP-compatible field names for the logs on the standard output (stdout or stderr)")
	fs.String("log-std-level-case", gotenberg.LowerLevelCase, "Set the case of the level field for the logs on the standard output (stdout or stderr), either lower or upper")

	gotenberg.DeprecateFlagWithoutReplacement(fs, "gotenberg-hide-banner", "the banner always shows on a terminal, and never in the logs")
	gotenberg.DeprecateFlagWithoutReplacement(fs, "gotenberg-build-debug-data", "the data is built when "+gotenberg.FlagAndEnvVar("api-enable-debug-route")+" enables the route that shows it")
	gotenberg.DeprecateFlag(fs, "log-std-enable-gcp-fields", gotenberg.FlagAndEnvVar("log-std-format")+" with the value 'gcp'")

	gotenberg.AddDisableFlag(fs)
	gotenberg.AddOutboundFlags(fs)

	for _, desc := range descriptors {
		fs.AddFlagSet(desc.FlagSet)
	}
}

// Run starts the Gotenberg application. Call this in the main of your program.
func Run() {
	startedAt := time.Now()
	gotenberg.Version = Version

	fs := flag.NewFlagSet("gotenberg", flag.ContinueOnError)
	descriptors := gotenberg.GetModuleDescriptors()
	addFlags(fs, descriptors)

	// Parse the flags.
	err := gotenberg.ParseCommandLine(fs, os.Args[1:])
	if errors.Is(err, flag.ErrHelp) {
		os.Exit(0)
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "[FATAL] %v\n", err)
		os.Exit(2)
	}

	// Override their values if the corresponding environment variables are
	// set.
	err = gotenberg.ApplyEnvOverrides(fs)
	if err != nil {
		fmt.Fprintf(os.Stderr, "[FATAL] %v\n", err)
		os.Exit(1)
	}

	// Create a wrapper around our flags.
	parsedFlags := gotenberg.ParsedFlags{FlagSet: fs}

	err = parsedFlags.ValidateDisabled()
	if err != nil {
		fmt.Fprintf(os.Stderr, "[FATAL] %v\n", err)
		os.Exit(1)
	}

	hideBanner := parsedFlags.MustBool("gotenberg-hide-banner")
	gracefulShutdownDuration, _ := parsedFlags.GracefulShutdownDuration()
	logStdFormat, logStdGcpFields := parsedFlags.StdLogFormat()

	// Initialize telemetry (logging + OTEL).
	serviceName := os.Getenv("OTEL_SERVICE_NAME")
	if serviceName == "" {
		serviceName = "gotenberg"
	}

	telemetryCfg := gotenberg.TelemetryConfig{
		ServiceName:           serviceName,
		ServiceVersion:        Version,
		LogLevel:              parsedFlags.MustString("log-level"),
		LogFieldsPrefix:       parsedFlags.MustString("log-fields-prefix"),
		LogStdFormat:          logStdFormat,
		LogStdEnableGcpFields: logStdGcpFields,
		LogStdLevelCase:       parsedFlags.MustString("log-std-level-case"),
	}

	err = telemetryCfg.Validate()
	if err != nil {
		fmt.Fprintf(os.Stderr, "[FATAL] invalid telemetry config: %s\n", err)
		os.Exit(1)
	}

	shutdownTelemetry, err := gotenberg.StartTelemetry(telemetryCfg)
	if err != nil {
		fmt.Fprintf(os.Stderr, "[FATAL] start telemetry: %s\n", err)
		os.Exit(1)
	}

	logger := gotenberg.ProcessLogger()
	bgCtx := context.Background()

	fatal := func(msg string, err error) {
		logger.ErrorContext(bgCtx, msg, slog.Any("error", err))
		os.Exit(1)
	}

	parsedFlags.WarnDeprecated(bgCtx, logger)
	parsedFlags.WarnIgnoredVariables(bgCtx, logger, descriptors)
	parsedFlags.SetAutoValues(bgCtx, logger, descriptors)

	ctx := gotenberg.NewContext(parsedFlags, descriptors)

	// Start application modules. The API waits for the others to be ready
	// before it listens, so they start together.
	apps, err := ctx.Modules(new(gotenberg.App))
	if err != nil {
		fatal("load modules", err)
	}

	eg := new(errgroup.Group)
	for _, a := range apps {
		eg.Go(func() error {
			err := a.(gotenberg.App).Start()
			if err != nil {
				return fmt.Errorf("start %s: %w", a.(gotenberg.Module).Descriptor().ID, err)
			}

			return nil
		})
	}

	err = eg.Wait()
	if err != nil {
		fatal("start modules", err)
	}

	startup, err := gotenberg.NewStartup(ctx, Version, time.Since(startedAt))
	if err != nil {
		fatal("gather startup summary", err)
	}

	if telemetryCfg.Interactive() {
		// See https://no-color.org.
		err = startup.Write(os.Stdout, !hideBanner, os.Getenv("NO_COLOR") == "")
		if err != nil {
			fatal("print startup summary", err)
		}
	} else {
		startup.Log(bgCtx, logger)
	}

	if parsedFlags.WantsDebugData() {
		gotenberg.BuildDebug(ctx)
	}

	quit := make(chan os.Signal, 1)

	// We'll accept graceful shutdowns when quit via SIGINT (Ctrl+C) or SIGTERM (Kubernetes).
	signal.Notify(quit, syscall.SIGINT, syscall.SIGTERM)

	// Block until we receive our signal.
	<-quit

	gracefulShutdownCtx, cancel := context.WithTimeout(context.Background(), gracefulShutdownDuration)
	defer cancel()

	forceQuit := make(chan os.Signal, 1)
	signal.Notify(forceQuit, syscall.SIGINT)

	go func() {
		// In case of force quit, cancel the context.
		<-forceQuit
		cancel()
	}()

	logger.InfoContext(bgCtx, "graceful shutdown", slog.String("duration", gracefulShutdownDuration.String()))

	stoppable := make([]gotenberg.App, len(apps))
	for i, a := range apps {
		stoppable[i] = a.(gotenberg.App)
	}

	err = gotenberg.StopApps(gracefulShutdownCtx, stoppable, func(app gotenberg.App) {
		logger.InfoContext(bgCtx, "module stopped", slog.String("module", app.(gotenberg.Module).Descriptor().ID))
	})
	if err != nil {
		cancel()
		fatal("stop modules", err)
	}

	// Shutdown telemetry (flush spans, metrics, logs). The graceful shutdown's
	// context may already be done, by its deadline or a forced quit, so the
	// flush gets its own.
	telemetryCtx, telemetryCancel := context.WithTimeout(context.Background(), telemetryShutdownTimeout)
	defer telemetryCancel()

	err = shutdownTelemetry(telemetryCtx)
	if err != nil {
		cancel()
		// The telemetry, logs included, is down: write to stderr.
		fmt.Fprintf(os.Stderr, "[FATAL] shut down telemetry: %v\n", err)
		os.Exit(1) //nolint:gocritic // defers are already called explicitly above
	}

	os.Exit(0)
}
