package api

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/labstack/echo/v5"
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
	remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Disposition", `attachment; filename="document.txt"`)
	}))
	defer remote.Close()

	for _, tc := range []struct {
		scenario string
		args     []string
		refused  bool
	}{
		{scenario: "defaults"},
		{scenario: "shared deny", args: []string{"--outbound-deny=private"}, refused: true},
		{scenario: "own deny", args: []string{"--api-download-from-outbound-deny=127.0.0.0/8"}, refused: true},
		{scenario: "own exception", args: []string{"--outbound-deny=all", "--api-download-from-outbound-deny-except=127.0.0.1"}},
		{scenario: "deprecated flag", args: []string{"--api-download-from-deny-private-ips"}, refused: true},
		{scenario: "deprecated allow-list with a deny", args: []string{"--api-download-from-allow-list=.+", "--outbound-deny=private"}, refused: true},
	} {
		t.Run(tc.scenario, func(t *testing.T) {
			a, err := provisionApi(t, tc.args...)
			if err != nil {
				t.Fatalf("provision: %v", err)
			}

			body := new(bytes.Buffer)
			writer := multipart.NewWriter(body)
			err = writer.WriteField("downloadFrom", fmt.Sprintf(`[{"url":%q}]`, remote.URL))
			if err != nil {
				t.Fatalf("write downloadFrom field: %v", err)
			}
			err = writer.Close()
			if err != nil {
				t.Fatalf("close multipart writer: %v", err)
			}

			req := httptest.NewRequest(http.MethodPost, "/forms/pdf/merge", body)
			req.Header.Set("Content-Type", writer.FormDataContentType())

			_, cancel, err := newContext(
				echo.New().NewContext(req, httptest.NewRecorder()), slog.New(slog.DiscardHandler),
				gotenberg.NewFileSystem(new(gotenberg.OsMkdirAll)), 10*time.Second, gotenberg.Limit{}, a.downloadFromCfg, a.archiveCfg,
			)
			if cancel != nil {
				defer cancel()
			}

			if !tc.refused {
				if err != nil {
					t.Fatalf("newContext: %v", err)
				}
				return
			}
			if status, message := ParseError(err); status != http.StatusForbidden {
				t.Fatalf("status = %d (%s), want %d", status, message, http.StatusForbidden)
			}
		})
	}
}
