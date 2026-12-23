package api

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/labstack/echo/v5"
	flag "github.com/spf13/pflag"

	"github.com/gotenberg/gotenberg/v9/pkg/gotenberg"
)

func TestStartTimeout(t *testing.T) {
	for _, tc := range []struct {
		name string
		args []string
		want time.Duration
	}{
		{name: "default", want: 30 * time.Second},
		{name: "slower Chromium", args: []string{"--chromium-start-timeout=1m"}, want: time.Minute},
		{name: "slower LibreOffice", args: []string{"--libreoffice-start-timeout=2m"}, want: 2 * time.Minute},
		{name: "faster engines", args: []string{"--chromium-start-timeout=1s", "--libreoffice-start-timeout=1s"}, want: 30 * time.Second},
		{name: "explicit", args: []string{"--api-start-timeout=30s", "--chromium-start-timeout=1m"}, want: 30 * time.Second},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fs := flag.NewFlagSet("tests", flag.ContinueOnError)
			fs.AddFlagSet(new(Api).Descriptor().FlagSet)
			fs.Duration("chromium-start-timeout", 20*time.Second, "")
			fs.Duration("libreoffice-start-timeout", 20*time.Second, "")

			err := fs.Parse(tc.args)
			if err != nil {
				t.Fatalf("parse flags: %v", err)
			}

			if got := startTimeout(&gotenberg.ParsedFlags{FlagSet: fs}); got != tc.want {
				t.Errorf("got %s, want %s", got, tc.want)
			}
		})
	}

	t.Run("without an engine", func(t *testing.T) {
		if got := startTimeout(&gotenberg.ParsedFlags{FlagSet: new(Api).Descriptor().FlagSet}); got != 30*time.Second {
			t.Errorf("got %s, want 30s", got)
		}
	})
}

// TestApi_Provision_SystemRoutesTelemetry pins that the system routes have no
// telemetry by default, and that the new flag and the old ones each turn it
// on.
func TestApi_Provision_SystemRoutesTelemetry(t *testing.T) {
	for _, tc := range []struct {
		name                         string
		args                         []string
		health, root, debug, version bool // telemetry off
	}{
		{name: "default", health: true, root: true, debug: true, version: true},
		{name: "new flag", args: []string{"--api-enable-system-routes-telemetry"}},
		{name: "old flag for one route", args: []string{"--api-disable-health-check-route-telemetry=false"}, root: true, debug: true, version: true},
		{name: "old flags for the others", args: []string{"--api-disable-root-route-telemetry=false", "--api-disable-debug-route-telemetry=false", "--api-disable-version-route-telemetry=false"}, health: true},
		{name: "old flag at its default under the new one", args: []string{"--api-enable-system-routes-telemetry", "--api-disable-health-check-route-telemetry=true"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, err := provisionApi(t, tc.args...)
			if err != nil {
				t.Fatalf("provision: %v", err)
			}

			got := [4]bool{a.disableHealthCheckRouteTelemetry, a.disableRootRouteTelemetry, a.disableDebugRouteTelemetry, a.disableVersionRouteTelemetry}
			if want := [4]bool{tc.health, tc.root, tc.debug, tc.version}; got != want {
				t.Errorf("telemetry off = %v, want %v", got, want)
			}
		})
	}
}

// TestApi_Provision_Credentials pins that credentials alone never turn an
// authentication on.
func TestApi_Provision_Credentials(t *testing.T) {
	for _, tc := range []struct {
		name      string
		args      []string
		env       map[string]string
		wantBasic bool
		wantOidc  bool
	}{
		{name: "nothing"},
		{name: "basic credentials without the flag", env: map[string]string{basicAuthUsernameEnvVar: "foo", basicAuthPasswordEnvVar: "bar"}},
		{name: "basic credentials with the flag", args: []string{"--api-enable-basic-auth"}, env: map[string]string{basicAuthUsernameEnvVar: "foo", basicAuthPasswordEnvVar: "bar"}, wantBasic: true},
		{name: "issuer without the flag", args: []string{"--api-oidc-issuer=https://issuer.example.com/"}},
		{name: "issuer with the flag", args: []string{"--api-enable-oidc-auth", "--api-oidc-issuer=https://issuer.example.com/", "--api-oidc-audience=foo"}, wantOidc: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for name, value := range tc.env {
				t.Setenv(name, value)
			}

			a, err := provisionApi(t, tc.args...)
			if err != nil {
				t.Fatalf("provision: %v", err)
			}
			if got := a.basicAuthUsername != ""; got != tc.wantBasic {
				t.Errorf("basic authentication = %t, want %t", got, tc.wantBasic)
			}
			if a.oidcEnabled != tc.wantOidc {
				t.Errorf("OIDC authentication = %t, want %t", a.oidcEnabled, tc.wantOidc)
			}
		})
	}
}

func TestApi_warnUnusedCredentials(t *testing.T) {
	for _, tc := range []struct {
		name     string
		api      *Api
		username string
		password string
		issuer   string
		want     []string
	}{
		{name: "nothing", api: &Api{}},
		{name: "a username alone", api: &Api{}, username: "foo"},
		{name: "basic credentials", api: &Api{}, username: "foo", password: "secret", want: []string{"--api-enable-basic-auth (API_ENABLE_BASIC_AUTH)", "basic authentication is off"}},
		{name: "basic authentication on", api: &Api{basicAuthUsername: "foo"}, username: "foo", password: "secret"},
		{name: "issuer", api: &Api{}, issuer: "https://issuer.example.com/", want: []string{"--api-enable-oidc-auth (API_ENABLE_OIDC_AUTH)", "OIDC authentication is off"}},
		{name: "OIDC authentication on", api: &Api{oidcEnabled: true}, issuer: "https://issuer.example.com/"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(basicAuthUsernameEnvVar, tc.username)
			t.Setenv(basicAuthPasswordEnvVar, tc.password)

			buf := new(bytes.Buffer)
			tc.api.logger = slog.New(slog.NewJSONHandler(buf, nil))
			tc.api.warnUnusedCredentials(tc.issuer)

			logged := buf.String()
			if len(tc.want) == 0 && logged != "" {
				t.Fatalf("unexpected warning: %s", logged)
			}
			for _, want := range tc.want {
				if !strings.Contains(logged, want) {
					t.Errorf("logged %q, want it to contain %q", logged, want)
				}
			}
			if strings.Contains(logged, "secret") {
				t.Errorf("the warning gives the password: %s", logged)
			}
		})
	}
}

func TestApi_Provision_DownloadFromDisabled(t *testing.T) {
	a, err := provisionApi(t)
	if err != nil || a.downloadFromCfg.disable || a.downloadFromCfg.maxConcurrency != 10 || a.downloadFromCfg.maxEntries != 0 {
		t.Fatalf("defaults: %+v, %v", a.downloadFromCfg, err)
	}

	a, err = provisionApi(t, "--api-disable-download-from", "--api-download-from-max-concurrency=none", "--api-download-from-max-entries=3")
	if err != nil || !a.downloadFromCfg.disable || a.downloadFromCfg.maxConcurrency != 0 || a.downloadFromCfg.maxEntries != 3 {
		t.Fatalf("set: %+v, %v", a.downloadFromCfg, err)
	}
}

// TestParseError_Limits pins that a refusal that comes from a limit gives what
// was found, the limit, the flag and its environment variable.
func TestParseError_Limits(t *testing.T) {
	budget := &bodyBudget{limit: gotenberg.NewLimit(gotenberg.SizeLimit, 1000)}

	for _, tc := range []struct {
		name        string
		err         error
		wantStatus  int
		wantMessage string
	}{
		{
			name:        "Chromium queue",
			err:         fmt.Errorf("convert: %w", &gotenberg.QueueFullError{Engine: "chromium", Held: 5, Limit: 5}),
			wantStatus:  http.StatusTooManyRequests,
			wantMessage: "The request queue is full: it holds 5 requests, running ones included, and the limit is 5. Retry shortly, or raise the limit with --chromium-max-queue-size (CHROMIUM_MAX_QUEUE_SIZE).",
		},
		{
			name:        "LibreOffice queue",
			err:         &gotenberg.QueueFullError{Engine: "libreoffice", Held: 2, Limit: 2},
			wantStatus:  http.StatusTooManyRequests,
			wantMessage: "The request queue is full: it holds 2 requests, running ones included, and the limit is 2. Retry shortly, or raise the limit with --libreoffice-max-queue-size (LIBREOFFICE_MAX_QUEUE_SIZE).",
		},
		{
			name:        "queue of an unknown engine",
			err:         gotenberg.ErrMaximumQueueSizeExceeded,
			wantStatus:  http.StatusTooManyRequests,
			wantMessage: "The request queue is full. Retry shortly, or raise the limit with --chromium-max-queue-size (CHROMIUM_MAX_QUEUE_SIZE) or --libreoffice-max-queue-size (LIBREOFFICE_MAX_QUEUE_SIZE).",
		},
		{
			name:        "time limit",
			err:         fmt.Errorf("convert: %w", &timeoutError{limit: 2 * time.Second, err: context.DeadlineExceeded}),
			wantStatus:  http.StatusServiceUnavailable,
			wantMessage: "The request exceeded the time limit of 2s. Increase it with --api-timeout (API_TIMEOUT), or reduce the workload.",
		},
		{
			name:        "another deadline",
			err:         context.DeadlineExceeded,
			wantStatus:  http.StatusServiceUnavailable,
			wantMessage: "The request exceeded the time limit. Increase it with --api-timeout (API_TIMEOUT), or reduce the workload.",
		},
		{
			name:        "body of a known size",
			err:         budget.exceeded(1500),
			wantStatus:  http.StatusRequestEntityTooLarge,
			wantMessage: "The request is 1.5KB, over the size limit of 1000 bytes, which counts its files, what its archives unpack to and what downloadFrom fetches. Raise it with --api-body-limit (API_BODY_LIMIT), or send a smaller request.",
		},
		{
			name:        "body of an unknown size",
			err:         budget.exceeded(0),
			wantStatus:  http.StatusRequestEntityTooLarge,
			wantMessage: "The request is over the size limit of 1000 bytes, which counts its files, what its archives unpack to and what downloadFrom fetches. Raise it with --api-body-limit (API_BODY_LIMIT), or send a smaller request.",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			status, message := ParseError(tc.err)
			if status != tc.wantStatus || message != tc.wantMessage {
				t.Errorf("got %d %q, want %d %q", status, message, tc.wantStatus, tc.wantMessage)
			}
		})
	}
}

// TestWithTimeLimit pins that the message gives the time limit of the request
// only when that limit ended it.
func TestWithTimeLimit(t *testing.T) {
	expired, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer cancel()

	for _, tc := range []struct {
		name string
		ctx  context.Context
		err  error
		want bool
	}{
		{name: "request out of time", ctx: expired, err: fmt.Errorf("convert: %w", context.DeadlineExceeded), want: true},
		{name: "another deadline", ctx: context.Background(), err: context.DeadlineExceeded},
		{name: "another error", ctx: expired, err: errors.New("boom")},
		{name: "no error", ctx: expired},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var timeoutErr *timeoutError
			if got := errors.As(withTimeLimit(tc.ctx, time.Second, tc.err), &timeoutErr); got != tc.want {
				t.Errorf("carries the time limit = %t, want %t", got, tc.want)
			}
		})
	}
}

// TestHardTimeoutMiddleware_TimeLimit pins that the message of a handler that
// does not stop in time gives the time limit of the request, not the longer
// one of the middleware.
func TestHardTimeoutMiddleware_TimeLimit(t *testing.T) {
	c := echo.New().NewContext(httptest.NewRequest(http.MethodPost, "/", nil), httptest.NewRecorder())
	c.Set("logger", slog.New(slog.DiscardHandler))

	release := make(chan struct{})
	defer close(release)

	err := hardTimeoutMiddleware(10*time.Millisecond, 20*time.Millisecond)(func(*echo.Context) error {
		<-release
		return nil
	})(c)

	status, message := ParseError(err)
	if status != http.StatusServiceUnavailable || !strings.Contains(message, "the time limit of 10ms.") {
		t.Errorf("got %d %q, want a 503 with the time limit of 10ms", status, message)
	}
}
