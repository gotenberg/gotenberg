package gotenberg

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"regexp"
	"slices"
	"strings"

	flag "github.com/spf13/pflag"
)

// removedVariables maps the variables Gotenberg 9 removed to what to do
// instead.
var removedVariables = map[string]string{
	"API_DISABLE_HEALTH_CHECK_LOGGING":   "health checks leave no access log unless you set API_ENABLE_SYSTEM_ROUTES_TELEMETRY=true",
	"API_TRACE_HEADER":                   "use API_CORRELATION_ID_HEADER",
	"CHROMIUM_INCOGNITO":                 "every conversion already has its own browser context",
	"LOG_ENABLE_GCP_FIELDS":              "use LOG_STD_FORMAT=gcp for the field names of Google Cloud",
	"LOG_FORMAT":                         "use LOG_STD_FORMAT",
	"PDFENGINES_DISABLE_ROUTES":          "use API_DISABLE=pdf",
	"PDFENGINES_MAX_CONCURRENCY":         "use PDF_MAX_CONCURRENCY",
	"PROMETHEUS_COLLECT_INTERVAL":        "use the OpenTelemetry metrics, with OTEL_METRICS_EXPORTER",
	"PROMETHEUS_DISABLE_COLLECT":         "use the OpenTelemetry metrics, with OTEL_METRICS_EXPORTER",
	"PROMETHEUS_DISABLE_ROUTE_LOGGING":   "use the OpenTelemetry metrics, with OTEL_METRICS_EXPORTER",
	"PROMETHEUS_DISABLE_ROUTE_TELEMETRY": "use the OpenTelemetry metrics, with OTEL_METRICS_EXPORTER",
	"PROMETHEUS_METRICS_PATH":            "use the OpenTelemetry metrics, with OTEL_METRICS_EXPORTER",
	"PROMETHEUS_NAMESPACE":               "use the OpenTelemetry metrics, with OTEL_METRICS_EXPORTER",
	"WEBHOOK_ERROR_ALLOW_LIST":           "there is no error URL anymore",
	"WEBHOOK_ERROR_DENY_LIST":            "there is no error URL anymore",
}

// serviceVariable matches the variables Kubernetes and Docker links add for a
// service, such as CHROMIUM_SERVICE_HOST or CHROMIUM_PORT_9222_TCP.
var serviceVariable = regexp.MustCompile(`_(SERVICE_(HOST|PORT.*)|PORT(_\d+_(TCP|UDP).*)?)$`)

// filterVariable matches the variables that filter the requests of an engine.
var filterVariable = regexp.MustCompile(`_(OUTBOUND_DENY|ALLOW_LIST|DENY_LIST|DENY_PRIVATE_IPS|DENY_PUBLIC_IPS)$`)

// shortVariable is the length under which a variable is only taken for a typo
// of another at one edit: API_HOST is not API_PORT.
const shortVariable = 10

// WarnIgnoredVariables logs one warning per environment variable that looks
// like one of Gotenberg's and has no effect: a typo, a variable Gotenberg 9
// removed, or one of an engine the binary does not hold, as descriptors tell.
// Another variable is left alone: the environment also holds those of the
// platform.
func (f *ParsedFlags) WarnIgnoredVariables(ctx context.Context, logger *slog.Logger, descriptors []ModuleDescriptor) {
	for _, message := range f.ignoredVariables(os.Environ(), descriptors) {
		logger.WarnContext(ctx, message)
	}
}

// ignoredVariables returns the messages of [ParsedFlags.WarnIgnoredVariables]
// for environ, a list of name=value, sorted.
func (f *ParsedFlags) ignoredVariables(environ []string, descriptors []ModuleDescriptor) []string {
	var known []string
	f.VisitAll(func(fl *flag.Flag) {
		known = append(known, EnvVarName(fl.Name))
	})
	slices.Sort(known)

	missing := map[string]string{"CHROMIUM_": "Chromium", "LIBREOFFICE_": "LibreOffice"}
	for _, desc := range descriptors {
		switch desc.ID {
		case "chromium":
			delete(missing, "CHROMIUM_")
		case "libreoffice-api":
			delete(missing, "LIBREOFFICE_")
		}
	}

	var messages []string
	for _, variable := range environ {
		name, value, _ := strings.Cut(variable, "=")
		if value == "" || slices.Contains(known, name) || serviceVariable.MatchString(name) {
			continue
		}

		message := f.ignoredVariable(name, known, missing)
		if message != "" {
			messages = append(messages, message)
		}
	}
	slices.Sort(messages)

	return messages
}

// ignoredVariable tells why name, which no flag reads, has no effect, or
// returns "" when it does not look like a variable of Gotenberg.
func (f *ParsedFlags) ignoredVariable(name string, known []string, missing map[string]string) string {
	if advice, removed := removedVariables[name]; removed {
		return fmt.Sprintf("%s has no effect since Gotenberg 9: %s", name, advice)
	}
	if strings.HasPrefix(name, "PDFENGINES_") {
		return fmt.Sprintf("%s has no effect since Gotenberg 9: there are no PDF engines to choose from", name)
	}

	for prefix, engine := range missing {
		if !strings.HasPrefix(name, prefix) {
			continue
		}

		message := fmt.Sprintf("%s has no effect: this image does not include %s", name, engine)
		if filterVariable.MatchString(name) && slices.Contains(known, "OUTBOUND_DENY") {
			message += "; set " + FlagAndEnvVar("outbound-deny") + " to filter what the other routes load"
		}

		return message
	}

	if meant := Closest(name, known, shortVariable); meant != "" {
		return fmt.Sprintf("%s is not a variable of Gotenberg and has no effect; did you mean %s?", name, meant)
	}

	return ""
}
