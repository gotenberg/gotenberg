package chromium

import (
	"context"
	"errors"
	"testing"
	"time"

	flag "github.com/spf13/pflag"

	"github.com/gotenberg/gotenberg/v9/pkg/gotenberg"
	"github.com/gotenberg/gotenberg/v9/pkg/modules/pdf"
)

// provisionChromium provisions the module from args, on top of its defaults, as
// the entry point does.
func provisionChromium(t *testing.T, args ...string) (*Chromium, error) {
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

	t.Setenv("CHROMIUM_BIN_PATH", "/dev/null")
	t.Setenv("CHROMIUM_HYPHEN_DATA_DIR_PATH", t.TempDir())

	mod := new(Chromium)

	fs := flag.NewFlagSet("tests", flag.ContinueOnError)
	gotenberg.AddOutboundFlags(fs)
	fs.AddFlagSet(mod.Descriptor().FlagSet)
	fs.AddFlagSet(new(pdf.PDF).Descriptor().FlagSet)

	err = fs.Parse(args)
	if err != nil {
		t.Fatalf("parse flags: %v", err)
	}

	return mod, mod.Provision(gotenberg.NewContext(gotenberg.ParsedFlags{FlagSet: fs}, []gotenberg.ModuleDescriptor{new(pdf.PDF).Descriptor()}))
}

func TestChromium_Provision_OutboundPolicy(t *testing.T) {
	const loopback = "http://127.0.0.1:8080/"

	for _, tc := range []struct {
		scenario string
		args     []string
		url      string
		refused  bool
		// tunnel tells whether the pinning proxy refuses a tunnel to
		// 127.0.0.1:443, the only trace of a worker's request.
		tunnel bool
	}{
		{scenario: "defaults", url: loopback},
		{scenario: "shared deny", args: []string{"--outbound-deny=private"}, url: loopback, refused: true, tunnel: true},
		{scenario: "own deny", args: []string{"--chromium-outbound-deny=127.0.0.0/8"}, url: loopback, refused: true, tunnel: true},
		{scenario: "own exception", args: []string{"--outbound-deny=all", "--chromium-outbound-deny-except=127.0.0.1"}, url: loopback},
		{scenario: "deprecated flag", args: []string{"--chromium-deny-private-ips"}, url: loopback, refused: true, tunnel: true},
		{scenario: "deprecated allow-list with a deny", args: []string{"--chromium-allow-list=.+", "--outbound-deny=private"}, url: loopback, refused: true, tunnel: true},
		{scenario: "host resolver rule to a denied address", args: []string{"--chromium-host-resolver-rules=MAP cdn.invalid 127.0.0.1", "--outbound-deny=private"}, url: "https://cdn.invalid/", refused: true, tunnel: true},

		{scenario: "uploaded file", args: []string{"--outbound-deny=all"}, url: "file:///tmp/work/logo.png", tunnel: true},
		{scenario: "file system", url: "file:///etc/passwd", refused: true},
		// Replacing the deprecated deny-list gives its default up.
		{scenario: "file system with another deny-list", args: []string{"--chromium-deny-list=^https://example"}, url: "file:///etc/passwd"},
		{scenario: "file system with an allow-list", args: []string{"--chromium-allow-list=.+"}, url: "file:///etc/passwd", refused: true},
		{scenario: "file system with everything excepted", args: []string{"--outbound-deny=all", "--outbound-deny-except=all"}, url: "file:///etc/passwd", refused: true},
	} {
		t.Run(tc.scenario, func(t *testing.T) {
			mod, err := provisionChromium(t, tc.args...)
			if err != nil {
				t.Fatalf("provision: %v", err)
			}
			b := mod.browser.(*chromiumBrowser)
			deadline := time.Now().Add(5 * time.Second)

			err = b.arguments.outbound.Filter(context.Background(), tc.url, deadline)
			if refused := errors.Is(err, gotenberg.ErrFiltered); refused != tc.refused || (!refused && err != nil) {
				t.Errorf("Filter(%q) = %v, want refused: %t", tc.url, err, tc.refused)
			}
			if gotenberg.FilterRule(err) == gotenberg.FilterRuleUnresolvableHost {
				t.Errorf("Filter(%q) = %v, want the host resolver rule applied", tc.url, err)
			}

			_, err = b.pinningProxy.DecideTunnel(context.Background(), "127.0.0.1:443", deadline)
			if refused := errors.Is(err, gotenberg.ErrFiltered); refused != tc.tunnel || (!refused && err != nil) {
				t.Errorf("DecideTunnel = %v, want refused: %t", err, tc.tunnel)
			}
		})
	}
}
