package gotenbergcmd

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	flag "github.com/spf13/pflag"

	"github.com/gotenberg/gotenberg/v9/pkg/gotenberg"
	_ "github.com/gotenberg/gotenberg/v9/pkg/standard"
)

// runEnvVar makes the test binary run Gotenberg with its arguments in place of
// the tests.
const runEnvVar = "GOTENBERG_TESTS_RUN"

func TestMain(m *testing.M) {
	if os.Getenv(runEnvVar) != "" {
		Run()
		return
	}

	os.Exit(m.Run())
}

// output collects what a process prints, while it runs.
type output struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (o *output) Write(p []byte) (int, error) {
	o.mu.Lock()
	defer o.mu.Unlock()

	return o.buf.Write(p)
}

func (o *output) String() string {
	o.mu.Lock()
	defer o.mu.Unlock()

	return o.buf.String()
}

// command returns the command that runs Gotenberg with args and env alone.
func command(ctx context.Context, args, env []string, out *output) *exec.Cmd {
	cmd := exec.CommandContext(ctx, os.Args[0], args...)
	cmd.Env = append([]string{
		runEnvVar + "=1",
		"OTEL_TRACES_EXPORTER=none", "OTEL_METRICS_EXPORTER=none", "OTEL_LOGS_EXPORTER=none",
		"TMPDIR=" + os.TempDir(),
	}, env...)
	cmd.Stdout, cmd.Stderr = out, out

	return cmd
}

// started is a running Gotenberg.
type started struct {
	url  string
	logs *output
	stop func() error
}

// get returns the status and the body of a route.
func (s started) get(t *testing.T, path string) (int, string) {
	t.Helper()

	resp, err := http.Get(s.url + path)
	if err != nil {
		t.Fatalf("get %s: %v", path, err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}

	return resp.StatusCode, string(body)
}

// startedMessage starts the summary Gotenberg logs once it is ready.
const startedMessage = "Gotenberg started"

// start runs Gotenberg until the end of the test, and returns once it is
// ready.
func start(t *testing.T, args, env []string) started {
	t.Helper()

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("find a port: %v", err)
	}
	address := listener.Addr().String()
	_, port, _ := net.SplitHostPort(address)
	_ = listener.Close()

	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	t.Cleanup(cancel)

	s := started{url: "http://" + address, logs: new(output)}
	cmd := command(ctx, args, append(env, "API_PORT="+port, "API_BIND_IP=127.0.0.1"), s.logs)
	err = cmd.Start()
	if err != nil {
		t.Fatalf("start: %v", err)
	}

	exited := make(chan error, 1)
	go func() { exited <- cmd.Wait() }()

	s.stop = sync.OnceValue(func() error {
		_ = cmd.Process.Signal(syscall.SIGTERM)
		return <-exited
	})
	t.Cleanup(func() { _ = s.stop() })

	for {
		if strings.Contains(s.logs.String(), startedMessage) {
			// The signals and the debug data come right after the summary.
			time.Sleep(200 * time.Millisecond)
			return s
		}

		select {
		case err := <-exited:
			exited <- err
			t.Fatalf("Gotenberg stopped: %v\n%s", err, s.logs)
		case <-ctx.Done():
			t.Fatalf("Gotenberg does not start\n%s", s.logs)
		case <-time.After(50 * time.Millisecond):
		}
	}
}

// engines gives the engines binaries that exist: none of them starts before a
// first conversion.
func engines(t *testing.T) []string {
	t.Helper()

	return []string{"CHROMIUM_BIN_PATH=/bin/sh", "CHROMIUM_HYPHEN_DATA_DIR_PATH=" + t.TempDir(), "LIBREOFFICE_BIN_PATH=/bin/sh", "LOK_BIN_PATH=/bin/sh"}
}

// TestRun_Refuses pins that a value that makes no sense stops the start with
// one line that names the flag, its variable, the value and what to write,
// without the list of the flags or a stack.
func TestRun_Refuses(t *testing.T) {
	for _, tc := range []struct {
		name     string
		args     []string
		env      []string
		wantCode int
		want     []string
	}{
		{name: "pixels by variable", env: []string{"PDF_MAX_IMAGE_PIXELS=100MB"}, wantCode: 1, want: []string{"[FATAL] invalid overriding value '100MB' from PDF_MAX_IMAGE_PIXELS", "--pdf-max-image-pixels", "this limit counts pixels, not bytes; give a number of pixels such as 100MP (100 million)"}},
		{name: "pixels by flag", args: []string{"--pdf-max-image-pixels=none"}, wantCode: 2, want: []string{"[FATAL] invalid value 'none' for --pdf-max-image-pixels (PDF_MAX_IMAGE_PIXELS): this limit cannot be turned off", "at most 1073MP"}},
		{name: "size by variable", env: []string{"API_BODY_LIMIT=50 megabytes"}, wantCode: 1, want: []string{"API_BODY_LIMIT", "--api-body-limit", "'50 megabytes'", "give a size such as 50MB or 1GiB, or none for no limit"}},
		{name: "size by flag", args: []string{"--chromium-max-memory=lots"}, wantCode: 2, want: []string{"'lots' for --chromium-max-memory (CHROMIUM_MAX_MEMORY)"}},
		{name: "negative body limit", env: []string{"API_BODY_LIMIT=-5MB"}, wantCode: 1, want: []string{"API_BODY_LIMIT", "a limit cannot be negative"}},
		{name: "count by variable", env: []string{"CHROMIUM_MAX_QUEUE_SIZE=10MB"}, wantCode: 1, want: []string{"CHROMIUM_MAX_QUEUE_SIZE", "give a whole number such as 10, or none for no limit"}},
		{name: "concurrency", env: []string{"CHROMIUM_MAX_CONCURRENCY=7"}, wantCode: 1, want: []string{"CHROMIUM_MAX_CONCURRENCY", "7 is over the largest value, 6"}},
		{name: "integer by flag", args: []string{"--api-port=foo"}, wantCode: 2, want: []string{"[FATAL] invalid value 'foo' for --api-port (API_PORT): must be an integer"}},
		{name: "integer by variable", env: []string{"WEBHOOK_MAX_RETRY=foo"}, wantCode: 1, want: []string{"WEBHOOK_MAX_RETRY", "--webhook-max-retry", "must be an integer"}},
		{name: "boolean by variable", env: []string{"CHROMIUM_AUTO_START=yes"}, wantCode: 1, want: []string{"CHROMIUM_AUTO_START", "must be true or false"}},
		{name: "duration by flag", args: []string{"--api-timeout=30"}, wantCode: 2, want: []string{"--api-timeout (API_TIMEOUT)", `must be a duration like "30s" or "5m"`}},
		{name: "graceful shutdown", env: []string{"GOTENBERG_GRACEFUL_SHUTDOWN_DURATION=30"}, wantCode: 1, want: []string{"GOTENBERG_GRACEFUL_SHUTDOWN_DURATION", "or auto"}},
		{name: "regular expression", args: []string{"--webhook-deny-list=("}, wantCode: 1, want: []string{"--webhook-deny-list (WEBHOOK_DENY_LIST) entry 1 '(' is not a regular expression"}},
		{name: "feature", env: []string{"API_DISABLE=chrome"}, wantCode: 1, want: []string{"[FATAL] invalid value 'chrome' for --api-disable (API_DISABLE): give one or more of chromium, libreoffice, convert, pdf, stages, webhook, download-from"}},
		{name: "log level", env: []string{"LOG_LEVEL=loud"}, wantCode: 1, want: []string{"invalid value 'loud' for --log-level (LOG_LEVEL): give error, warn, info or debug"}},
		{name: "log format", env: []string{"LOG_STD_FORMAT=xml"}, wantCode: 1, want: []string{"invalid value 'xml' for --log-std-format (LOG_STD_FORMAT): give auto, json, text or gcp"}},
		{name: "root path", env: []string{"API_ROOT_PATH=foo"}, wantCode: 1, want: []string{"invalid value 'foo' for --api-root-path (API_ROOT_PATH): it must start with /"}},
		{name: "unknown flag", args: []string{"--nope"}, wantCode: 2, want: []string{"[FATAL] unknown flag: --nope"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
			defer cancel()

			out := new(output)
			err := command(ctx, tc.args, append(engines(t), tc.env...), out).Run()

			var exit *exec.ExitError
			if !errors.As(err, &exit) || exit.ExitCode() != tc.wantCode {
				t.Fatalf("ended with %v, want the exit code %d\n%s", err, tc.wantCode, out)
			}
			for _, want := range tc.want {
				if !strings.Contains(out.String(), want) {
					t.Errorf("printed %q, want it to contain %q", out, want)
				}
			}
			for _, unwanted := range []string{"Usage of", "panic", "goroutine "} {
				if strings.Contains(out.String(), unwanted) {
					t.Errorf("printed %q, which contains %q", out, unwanted)
				}
			}
		})
	}
}

func TestRun_Help(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()

	out := new(output)
	err := command(ctx, []string{"--help"}, nil, out).Run()
	if err != nil {
		t.Fatalf("--help failed: %v\n%s", err, out)
	}

	for _, want := range []string{
		"--api-body-limit size", "(default none)",
		"--pdf-max-image-pixels pixels", "(default 100MP)", "(default 50MP)", "(default 256MiB)", "(default 50MiB)",
		"--chromium-max-queue-size count", "--libreoffice-max-memory size", "(default auto)",
	} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("--help does not contain %q", want)
		}
	}
}

// TestRun_Disabled pins that a disabled engine leaves no trace: Gotenberg
// starts without its binaries, reports itself healthy without it, and does not
// serve its routes.
func TestRun_Disabled(t *testing.T) {
	for _, tc := range []struct {
		name string
		args []string
		env  []string
	}{
		{name: "new variable", env: []string{"API_DISABLE=chromium,libreoffice"}},
		{name: "new flag", args: []string{"--api-disable=chromium", "--api-disable=libreoffice"}},
		{name: "old variables", env: []string{"CHROMIUM_DISABLE_ROUTES=true", "LIBREOFFICE_DISABLE_ROUTES=true"}},
		{name: "old flags", args: []string{"--chromium-disable-routes", "--libreoffice-disable-routes"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := start(t, tc.args, append(tc.env, "CHROMIUM_AUTO_START=true", "LIBREOFFICE_AUTO_START=true", "API_ENABLE_DEBUG_ROUTE=true"))

			status, body := s.get(t, "/health")
			if status != http.StatusOK || !strings.Contains(body, `"status":"up"`) || strings.Contains(body, "chromium") || strings.Contains(body, "libreoffice") {
				t.Errorf("health = %d %s, want it up, without the engines", status, body)
			}

			for _, path := range []string{"/forms/chromium/convert/html", "/forms/libreoffice/convert"} {
				if status, _ := s.get(t, path); status != http.StatusNotFound {
					t.Errorf("%s = %d, want 404", path, status)
				}
			}
			// The route exists, for another method.
			if status, _ := s.get(t, "/forms/pdf/merge"); status != http.StatusMethodNotAllowed {
				t.Errorf("/forms/pdf/merge = %d, want 405", status)
			}

			if status, body := s.get(t, "/debug"); status != http.StatusOK || !strings.Contains(body, `"version": "disabled"`) {
				t.Errorf("debug = %d %s, want the engines disabled", status, body)
			}

			err := s.stop()
			if err != nil {
				t.Errorf("stop: %v\n%s", err, s.logs)
			}
		})
	}
}

// TestRun_Starts pins what an existing configuration still does, and what it
// logs.
func TestRun_Starts(t *testing.T) {
	for _, tc := range []struct {
		name     string
		args     []string
		env      []string
		want     []string
		unwanted []string
		check    func(t *testing.T, s started)
	}{
		{
			name:     "nothing set",
			unwanted: []string{"deprecated", "WARN", `"level":"warn"`},
			want:     []string{"values worked out", "--gotenberg-graceful-shutdown-duration (GOTENBERG_GRACEFUL_SHUTDOWN_DURATION) is 30s"},
			check: func(t *testing.T, s started) {
				status, body := s.get(t, "/health")
				if status != http.StatusOK || !strings.Contains(body, "chromium") || !strings.Contains(body, "libreoffice") {
					t.Errorf("health = %d %s, want both engines", status, body)
				}
				if status, _ := s.get(t, "/debug"); status != http.StatusNotFound {
					t.Errorf("debug = %d, want 404", status)
				}
				if strings.Contains(s.logs.String(), `"path":"/health"`) {
					t.Errorf("the health check route has an access log: %s", s.logs)
				}
			},
		},
		{
			name: "values that are phased out",
			env:  []string{"PDF_MAX_IMAGE_PIXELS=0", "CHROMIUM_MAX_QUEUE_SIZE=-1", "LIBREOFFICE_MAX_MEMORY=-1", "API_BODY_LIMIT=", "LIBREOFFICE_MAX_QUEUE_SIZE=0"},
			want: []string{"--pdf-max-image-pixels (PDF_MAX_IMAGE_PIXELS): 0 means the default, 100MP", "--chromium-max-queue-size (CHROMIUM_MAX_QUEUE_SIZE): -1 means no limit", "--libreoffice-max-memory (LIBREOFFICE_MAX_MEMORY): -1 means auto"},
			unwanted: []string{
				"--api-body-limit (API_BODY_LIMIT):", "--libreoffice-max-queue-size (LIBREOFFICE_MAX_QUEUE_SIZE):",
			},
		},
		{
			name: "queue under the concurrency",
			env:  []string{"CHROMIUM_MAX_QUEUE_SIZE=2", "CHROMIUM_MAX_CONCURRENCY=4"},
			want: []string{"--chromium-max-queue-size (CHROMIUM_MAX_QUEUE_SIZE) is 2, under the 4 conversions of --chromium-max-concurrency (CHROMIUM_MAX_CONCURRENCY)"},
		},
		{
			name:     "queue at the concurrency",
			env:      []string{"CHROMIUM_MAX_QUEUE_SIZE=4", "CHROMIUM_MAX_CONCURRENCY=4"},
			unwanted: []string{"under the 4 conversions"},
		},
		{
			name: "credentials without the flag",
			env:  []string{"GOTENBERG_API_BASIC_AUTH_USERNAME=foo", "GOTENBERG_API_BASIC_AUTH_PASSWORD=bar"},
			want: []string{"basic authentication is off", "--api-enable-basic-auth (API_ENABLE_BASIC_AUTH)"},
			check: func(t *testing.T, s started) {
				if status, _ := s.get(t, "/version"); status != http.StatusOK {
					t.Errorf("version = %d, want 200 without credentials", status)
				}
			},
		},
		{
			name: "credentials with the flag",
			args: []string{"--api-enable-basic-auth"},
			env:  []string{"GOTENBERG_API_BASIC_AUTH_USERNAME=foo", "GOTENBERG_API_BASIC_AUTH_PASSWORD=bar"},
			want: []string{"--api-enable-basic-auth (API_ENABLE_BASIC_AUTH) is deprecated", "but keep it in this one"},
			check: func(t *testing.T, s started) {
				if status, _ := s.get(t, "/version"); status != http.StatusUnauthorized {
					t.Errorf("version = %d, want 401 without credentials", status)
				}
			},
		},
		{
			name: "debug route with its data",
			env:  []string{"API_ENABLE_DEBUG_ROUTE=true"},
			check: func(t *testing.T, s started) {
				status, body := s.get(t, "/debug")
				if status != http.StatusOK || !strings.Contains(body, `"pdf-max-image-pixels": "100MP"`) || !strings.Contains(body, `"libreoffice-max-memory": "auto"`) {
					t.Errorf("debug = %d %s, want the flags with their real defaults", status, body)
				}
			},
		},
		{
			name: "debug route without its data",
			env:  []string{"API_ENABLE_DEBUG_ROUTE=true", "GOTENBERG_BUILD_DEBUG_DATA=false"},
			want: []string{"--gotenberg-build-debug-data (GOTENBERG_BUILD_DEBUG_DATA) is deprecated"},
			check: func(t *testing.T, s started) {
				status, body := s.get(t, "/debug")
				if status != http.StatusOK || strings.Contains(body, "pdf-max-image-pixels") {
					t.Errorf("debug = %d %s, want no data", status, body)
				}
			},
		},
		{
			name: "telemetry of the system routes",
			env:  []string{"API_ENABLE_SYSTEM_ROUTES_TELEMETRY=true"},
			want: []string{`"path":"/health"`},
			check: func(t *testing.T, s started) {
				if status, _ := s.get(t, "/health"); status != http.StatusOK {
					t.Errorf("health = %d, want 200", status)
				}
			},
		},
		{
			name:     "gcp format",
			env:      []string{"LOG_STD_FORMAT=gcp"},
			want:     []string{`"severity":"`, `"message":"`},
			unwanted: []string{`"level":"`, "deprecated"},
		},
		{
			name: "old gcp variable",
			env:  []string{"LOG_STD_ENABLE_GCP_FIELDS=true"},
			want: []string{`"severity":"`, "--log-std-enable-gcp-fields (LOG_STD_ENABLE_GCP_FIELDS) is deprecated"},
		},
		{
			name: "conversion disabled",
			env:  []string{"API_DISABLE=convert"},
			want: []string{"has no 'convert' to turn off"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := start(t, tc.args, append(engines(t), tc.env...))
			if tc.check != nil {
				tc.check(t, s)
			}

			err := s.stop()
			if err != nil {
				t.Errorf("stop: %v\n%s", err, s.logs)
			}

			logs := s.logs.String()
			for _, want := range tc.want {
				if !strings.Contains(logs, want) {
					t.Errorf("logged %q, want it to contain %q", logs, want)
				}
			}
			for _, unwanted := range tc.unwanted {
				if strings.Contains(logs, unwanted) {
					t.Errorf("logged %q, which contains %q", logs, unwanted)
				}
			}
		})
	}
}

// TestRun_DeprecatedFlags pins that every deprecated flag still works, by the
// command line and by its environment variable, and that a warning names it.
func TestRun_DeprecatedFlags(t *testing.T) {
	values := map[string]string{
		"api-disable-debug-route-telemetry":        "false",
		"api-disable-download-from":                "true",
		"api-disable-health-check-route-telemetry": "false",
		"api-disable-root-route-telemetry":         "false",
		"api-disable-version-route-telemetry":      "false",
		"api-enable-basic-auth":                    "true",
		"api-enable-oidc-auth":                     "true",
		"api-start-timeout":                        "1m",
		"chromium-disable-routes":                  "true",
		"gotenberg-build-debug-data":               "false",
		"gotenberg-hide-banner":                    "true",
		"libreoffice-disable-routes":               "true",
		"log-std-enable-gcp-fields":                "true",
		"pdf-disable-routes":                       "true",
		"pdf-disable-stages":                       "true",
		"webhook-disable":                          "true",
		"webhook-retry-max-wait":                   "10s",
		"webhook-retry-min-wait":                   "2s",
	}
	for _, module := range []string{"api-download-from", "chromium", "libreoffice", "pdf", "webhook"} {
		values[module+"-allow-list"] = "^https://example\\.com(:|/|$)"
		values[module+"-deny-list"] = "^https://example\\.org(:|/|$)"
		values[module+"-deny-private-ips"] = "true"
		values[module+"-deny-public-ips"] = "true"
		values[module+"-enable-environment-proxy"] = "true"
	}

	// Two authentications never run together.
	base := append(engines(t), "GOTENBERG_API_BASIC_AUTH_USERNAME=foo", "GOTENBERG_API_BASIC_AUTH_PASSWORD=bar", "HTTPS_PROXY=http://127.0.0.1:1")

	for _, source := range []string{"command line", "environment"} {
		t.Run(source, func(t *testing.T) {
			var args []string
			env := append([]string{}, base...)
			for name, value := range values {
				if name == "api-enable-oidc-auth" {
					continue
				}
				if source == "environment" {
					env = append(env, gotenberg.EnvVarName(name)+"="+value)
				} else {
					args = append(args, "--"+name+"="+value)
				}
			}

			s := start(t, args, env)
			for _, path := range []string{"/forms/chromium/convert/html", "/forms/libreoffice/convert", "/forms/pdf/merge"} {
				if status, _ := s.get(t, path); status != http.StatusNotFound {
					t.Errorf("%s = %d, want 404", path, status)
				}
			}

			logs := s.logs.String()
			for name := range values {
				if name == "api-enable-oidc-auth" {
					continue
				}
				if want := gotenberg.FlagAndEnvVar(name) + " is deprecated"; !strings.Contains(logs, want) {
					t.Errorf("no warning for --%s", name)
				}
			}
		})
	}

	var deprecated []string
	fs := flag.NewFlagSet("tests", flag.ContinueOnError)
	addFlags(fs, gotenberg.GetModuleDescriptors())
	fs.VisitAll(func(f *flag.Flag) {
		if strings.HasPrefix(f.Usage, "Deprecated, ") {
			deprecated = append(deprecated, f.Name)
			if _, ok := values[f.Name]; !ok {
				t.Errorf("--%s is deprecated, and not tested here", f.Name)
			}
		}
	})
	if len(deprecated) != len(values) {
		t.Errorf("%d flags are deprecated, want %d: %s", len(deprecated), len(values), fmt.Sprint(deprecated))
	}
}
