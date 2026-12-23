package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	flag "github.com/spf13/pflag"

	"github.com/gotenberg/gotenberg/v9/pkg/gotenberg"
)

// provisionApi provisions the module from args, on top of its defaults, as
// the entry point does.
func provisionApi(t *testing.T, args ...string) (*Api, error) {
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

	t.Setenv("LIBREOFFICE_BIN_PATH", "/dev/null")
	t.Setenv("LOK_BIN_PATH", "/dev/null")

	mod := new(Api)

	fs := flag.NewFlagSet("tests", flag.ContinueOnError)
	gotenberg.AddOutboundFlags(fs)
	fs.AddFlagSet(mod.Descriptor().FlagSet)

	err = fs.Parse(args)
	if err != nil {
		t.Fatalf("parse flags: %v", err)
	}

	return mod, mod.Provision(gotenberg.NewContext(gotenberg.ParsedFlags{FlagSet: fs}, nil))
}

func TestApi_Provision_OutboundPolicy(t *testing.T) {
	origin := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	defer origin.Close()

	for _, tc := range []struct {
		scenario string
		args     []string
		refused  bool
	}{
		{scenario: "defaults"},
		{scenario: "shared deny", args: []string{"--outbound-deny=private"}, refused: true},
		{scenario: "own deny", args: []string{"--libreoffice-outbound-deny=127.0.0.0/8"}, refused: true},
		{scenario: "own exception", args: []string{"--outbound-deny=all", "--libreoffice-outbound-deny-except=127.0.0.1"}},
		{scenario: "deprecated flag", args: []string{"--libreoffice-deny-private-ips"}, refused: true},
		{scenario: "deprecated allow-list with a deny", args: []string{"--libreoffice-allow-list=.+", "--outbound-deny=private"}, refused: true},
	} {
		t.Run(tc.scenario, func(t *testing.T) {
			a, err := provisionApi(t, tc.args...)
			if err != nil {
				t.Fatalf("provision: %v", err)
			}

			p := startProxy(t, a.libreOffice.(*libreOfficeProcess).arguments.outbound)

			client := &http.Client{
				Transport: &http.Transport{Proxy: http.ProxyURL(&url.URL{Scheme: "http", Host: p.Addr()})},
				Timeout:   5 * time.Second,
			}
			resp, err := client.Get(origin.URL)
			if err != nil {
				t.Fatalf("GET: %v", err)
			}
			_ = resp.Body.Close()

			want := http.StatusOK
			if tc.refused {
				want = http.StatusForbidden
			}
			if resp.StatusCode != want {
				t.Fatalf("status = %d, want %d", resp.StatusCode, want)
			}
		})
	}
}
