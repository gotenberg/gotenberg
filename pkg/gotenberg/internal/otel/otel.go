package otel

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"runtime"
	"strings"
	"sync/atomic"

	"go.opentelemetry.io/contrib/bridges/otelslog"
	"go.opentelemetry.io/contrib/exporters/autoexport"
	"go.opentelemetry.io/contrib/propagators/autoprop"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/sdk/log"
	"go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/exemplar"
	"go.opentelemetry.io/otel/sdk/resource"
	"go.opentelemetry.io/otel/sdk/trace"
	semconv "go.opentelemetry.io/otel/semconv/v1.45.0"
)

// buildResource assembles the OpenTelemetry resource shared by the tracer,
// meter, and logger providers. Detection is best-effort: a detector or merge
// failure is logged and the build proceeds with whatever was gathered, so a
// flaky environment never prevents telemetry from starting.
//
// The semconv version imported here must match the one the SDK resource
// detectors use (go.opentelemetry.io/otel/sdk/resource). Drift makes
// [resource.Merge] fail with [resource.ErrSchemaURLConflict] and strips the
// schema URL off every exported signal.
func buildResource(ctx context.Context, logger *slog.Logger, serviceName, serviceVersion string) *resource.Resource {
	base := resource.NewWithAttributes(
		semconv.SchemaURL,
		semconv.ServiceName(serviceName),
		semconv.ServiceVersion(serviceVersion),
	)

	// Granular detectors only. The WithProcess() bundle is deliberately omitted
	// because it adds process.command_args/process.command_line, which can carry
	// proxy credentials and host-resolver rules passed on the command line.
	options := []resource.Option{
		resource.WithFromEnv(),
		resource.WithTelemetrySDK(),
		resource.WithHost(),
		resource.WithOS(),
		resource.WithContainer(),
		resource.WithProcessPID(),
		resource.WithProcessExecutableName(),
		resource.WithProcessExecutablePath(),
		resource.WithProcessRuntimeName(),
		resource.WithProcessRuntimeVersion(),
		resource.WithProcessRuntimeDescription(),
	}
	if hasHostID() {
		options = append(options, resource.WithHostID())
	}

	detected, err := resource.New(ctx, options...)
	if err != nil {
		logger.WarnContext(ctx, fmt.Sprintf("partially detect OpenTelemetry resource: %s", err))
	}
	if detected == nil {
		return base
	}

	// A schema URL conflict still yields a resource holding every attribute, only
	// without a schema URL. Keep it: falling back to base would drop the host,
	// OS, container, process, and OTEL_RESOURCE_ATTRIBUTES data.
	merged, err := resource.Merge(detected, base)
	if err != nil {
		logger.WarnContext(ctx, fmt.Sprintf("merge OpenTelemetry resource: %s", err))
	}
	if merged == nil {
		return base
	}

	return merged
}

// OTEL_*_EXPORTER select the exporter for each signal. autoexport treats an
// unset or empty value as a request for the OTLP exporter, which then fails
// against the default localhost:4318 endpoint when nothing listens there and,
// for metrics, keeps retrying on the periodic reader's timer. Gotenberg keeps
// telemetry opt-in: a signal with no exporter configured is built without one
// and stays inert. See https://github.com/gotenberg/gotenberg/issues/1643.
const (
	tracesExporterEnvKey  = "OTEL_TRACES_EXPORTER"
	metricsExporterEnvKey = "OTEL_METRICS_EXPORTER"
	logsExporterEnvKey    = "OTEL_LOGS_EXPORTER"
)

// exporterConfigured reports whether the operator selected an exporter for the
// signal owning envKey. An unset or blank value keeps that signal off.
func exporterConfigured(envKey string) bool {
	return strings.TrimSpace(os.Getenv(envKey)) != ""
}

// Exporters returns the exporters the operator selected for traces, metrics,
// and logs. An empty value means the signal stays off.
func Exporters() (traces, metrics, logs string) {
	exporter := func(envKey string) string {
		return strings.TrimSpace(os.Getenv(envKey))
	}

	return exporter(tracesExporterEnvKey), exporter(metricsExporterEnvKey), exporter(logsExporterEnvKey)
}

// exporterError names the variable of an exporter that cannot start, its value
// and the values it takes: the error of autoexport names none.
func exporterError(envKey, values string, err error) error {
	return fmt.Errorf("start the exporter of %s=%q (it takes %s): %w", envKey, os.Getenv(envKey), values, err)
}

// InitTracerProvider initializes the OpenTelemetry tracer provider.
func InitTracerProvider(logger *slog.Logger, serviceName, serviceVersion string) (shutdown func(context.Context) error, err error) {
	initOtelLogger(logger)

	ctx := context.Background()

	res := buildResource(ctx, logger, serviceName, serviceVersion)

	traceOpts := []trace.TracerProviderOption{
		trace.WithResource(res),
	}

	if exporterConfigured(tracesExporterEnvKey) {
		traceExporter, err := autoexport.NewSpanExporter(ctx)
		if err != nil {
			return nil, exporterError(tracesExporterEnvKey, "otlp, console or none", err)
		}
		if !autoexport.IsNoneSpanExporter(traceExporter) {
			traceOpts = append(traceOpts, trace.WithBatcher(traceExporter))
		}
	}

	traceProvider := trace.NewTracerProvider(traceOpts...)
	otel.SetTracerProvider(traceProvider)

	propagator, err := textMapPropagator()
	if err != nil {
		return nil, err
	}
	otel.SetTextMapPropagator(propagator)

	return traceProvider.Shutdown, nil
}

// propagatorsEnvKey selects the propagators, such as "b3multi" or "jaeger",
// see [autoprop.TextMapPropagator].
const propagatorsEnvKey = "OTEL_PROPAGATORS"

// textMapPropagator returns the propagators OTEL_PROPAGATORS names, W3C Trace
// Context and Baggage when it is unset. Unlike [autoprop.NewTextMapPropagator],
// which logs an unknown name and drops it, it fails, so that a typo stops the
// startup rather than silently breaking the traces across services.
func textMapPropagator() (propagation.TextMapPropagator, error) {
	raw := strings.TrimSpace(os.Getenv(propagatorsEnvKey))
	if raw == "" {
		return propagation.NewCompositeTextMapPropagator(propagation.TraceContext{}, propagation.Baggage{}), nil
	}

	names := strings.Split(raw, ",")
	for i, name := range names {
		names[i] = strings.TrimSpace(name)
	}

	propagator, err := autoprop.TextMapPropagator(names...)
	if err != nil {
		return nil, fmt.Errorf("%s=%q: %w (supported: tracecontext, baggage, b3, b3multi, jaeger, xray, ottrace, none)", propagatorsEnvKey, raw, err)
	}

	return propagator, nil
}

// InitMeterProvider initializes the OpenTelemetry meter provider.
func InitMeterProvider(logger *slog.Logger, serviceName, serviceVersion string) (shutdown func(context.Context) error, err error) {
	initOtelLogger(logger)

	ctx := context.Background()

	res := buildResource(ctx, logger, serviceName, serviceVersion)

	metricOpts := []metric.Option{
		metric.WithResource(res),
	}
	metricOpts = append(metricOpts, exemplarFilterOptions()...)

	if exporterConfigured(metricsExporterEnvKey) {
		metricReader, err := autoexport.NewMetricReader(ctx)
		if err != nil {
			return nil, exporterError(metricsExporterEnvKey, "otlp, prometheus, console or none", err)
		}
		if !autoexport.IsNoneMetricReader(metricReader) {
			metricOpts = append(metricOpts, metric.WithReader(metricReader))
		}
	}

	meterProvider := metric.NewMeterProvider(metricOpts...)
	otel.SetMeterProvider(meterProvider)

	return meterProvider.Shutdown, nil
}

// exemplarFilterOptions returns the meter provider options that pin trace-based
// exemplars, so the histograms expose the trace id of a representative
// measurement. It yields no option when the operator selects a filter via
// OTEL_METRICS_EXEMPLAR_FILTER, letting the SDK's own env handling win.
func exemplarFilterOptions() []metric.Option {
	if _, ok := os.LookupEnv("OTEL_METRICS_EXEMPLAR_FILTER"); ok {
		return nil
	}
	return []metric.Option{metric.WithExemplarFilter(exemplar.TraceBasedFilter)}
}

// InitLoggerProvider initializes the OpenTelemetry logger provider.
func InitLoggerProvider(logger *slog.Logger, serviceName, serviceVersion string) (shutdown func(context.Context) error, handler slog.Handler, err error) {
	initOtelLogger(logger)

	ctx := context.Background()

	res := buildResource(ctx, logger, serviceName, serviceVersion)

	logOpts := []log.LoggerProviderOption{
		log.WithResource(res),
	}

	if exporterConfigured(logsExporterEnvKey) {
		logExporter, err := autoexport.NewLogExporter(ctx)
		if err != nil {
			return nil, nil, exporterError(logsExporterEnvKey, "otlp, console or none", err)
		}
		if !autoexport.IsNoneLogExporter(logExporter) {
			logOpts = append(logOpts, log.WithProcessor(log.NewBatchProcessor(logExporter)))
		}
	}

	loggerProvider := log.NewLoggerProvider(logOpts...)
	otelHandler := otelslog.NewHandler(serviceName, otelslog.WithLoggerProvider(loggerProvider))
	otel.SetLoggerProvider(loggerProvider)

	return loggerProvider.Shutdown, otelHandler, nil
}

func initOtelLogger(logger *slog.Logger) {
	if otlpLoggerInitialized.Load() {
		return
	}

	otel.SetErrorHandler(otel.ErrorHandlerFunc(func(err error) {
		logger.Error(err.Error())
	}))

	otlpLoggerInitialized.Store(true)
}

var otlpLoggerInitialized atomic.Bool

// hasHostID reports whether the host has an identifier. A minimal image has
// none, which is no reason for a warning at each start.
func hasHostID() bool {
	if runtime.GOOS != "linux" {
		return true
	}

	for _, path := range []string{"/etc/machine-id", "/var/lib/dbus/machine-id"} {
		_, err := os.Stat(path)
		if err == nil {
			return true
		}
	}

	return false
}
