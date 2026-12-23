package pdf

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	flag "github.com/spf13/pflag"

	"github.com/gotenberg/gotenberg/v9/pkg/gotenberg"
)

// provisionPDF provisions the module from args, on top of its defaults, as
// the entry point does.
func provisionPDF(t *testing.T, args ...string) (*PDF, error) {
	t.Helper()

	// Provisioning needs the global logger.
	for _, name := range []string{"OTEL_TRACES_EXPORTER", "OTEL_METRICS_EXPORTER", "OTEL_LOGS_EXPORTER"} {
		t.Setenv(name, "none")
	}
	shutdown, err := gotenberg.StartTelemetry(gotenberg.TelemetryConfig{
		ServiceName:     "tests",
		ServiceVersion:  "tests",
		LogLevel:        gotenberg.ErrorLoggingLevel,
		LogStdFormat:    gotenberg.JsonLoggingFormat,
		LogStdLevelCase: gotenberg.LowerLevelCase,
	})
	if err != nil {
		t.Fatalf("start telemetry: %v", err)
	}
	t.Cleanup(func() { _ = shutdown(context.Background()) })

	mod := new(PDF)

	fs := flag.NewFlagSet("tests", flag.ContinueOnError)
	gotenberg.AddOutboundFlags(fs)
	fs.AddFlagSet(mod.Descriptor().FlagSet)

	err = fs.Parse(args)
	if err != nil {
		t.Fatalf("parse flags: %v", err)
	}

	return mod, mod.Provision(gotenberg.NewContext(gotenberg.ParsedFlags{FlagSet: fs}, nil))
}

// Timestamp authorities answer to the shared flags, there is no pair of their
// own.
func TestPDF_Provision_OutboundPolicy(t *testing.T) {
	tsa := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	defer tsa.Close()

	for _, tc := range []struct {
		scenario string
		args     []string
		refused  bool
	}{
		{scenario: "defaults"},
		{scenario: "shared deny", args: []string{"--outbound-deny=private"}, refused: true},
		{scenario: "shared exception", args: []string{"--outbound-deny=all", "--outbound-deny-except=127.0.0.1"}},
		{scenario: "deprecated flag", args: []string{"--pdf-deny-private-ips"}, refused: true},
		{scenario: "deprecated allow-list with a deny", args: []string{"--pdf-allow-list=.+", "--outbound-deny=private"}, refused: true},
	} {
		t.Run(tc.scenario, func(t *testing.T) {
			mod, err := provisionPDF(t, tc.args...)
			if err != nil {
				t.Fatalf("provision: %v", err)
			}

			resp, err := mod.httpClient(context.Background()).Get(tsa.URL)
			if err == nil {
				_ = resp.Body.Close()
			}
			if refused := errors.Is(err, gotenberg.ErrFiltered); refused != tc.refused || (!refused && err != nil) {
				t.Fatalf("error = %v, want refused: %t", err, tc.refused)
			}
		})
	}
}
