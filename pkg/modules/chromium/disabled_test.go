package chromium

import (
	"context"
	"errors"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/gotenberg/gotenberg/v9/pkg/gotenberg"
	"github.com/gotenberg/gotenberg/v9/pkg/modules/api"
)

// TestChromium_Disabled pins that a disabled Chromium needs nothing and does
// nothing: no binary, no process, no health check and no route.
func TestChromium_Disabled(t *testing.T) {
	mod, err := provisionChromium(t, "--chromium-disable-routes", "--chromium-auto-start")
	if err != nil {
		t.Fatalf("provision: %v", err)
	}
	if mod.supervisor != nil || mod.browser != nil {
		t.Error("a disabled Chromium has a supervisor or a browser")
	}

	t.Setenv(gotenberg.BuildVersionsDirPathEnvVar, "")

	for name, call := range map[string]func() error{
		"validate": mod.Validate,
		"start":    mod.Start,
		"ready":    func() error { return mod.Ready(context.Background()) },
		"stop":     func() error { return mod.Stop(context.Background()) },
	} {
		err := call()
		if err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}

	checks, err := mod.Checks()
	if err != nil || len(checks) != 0 {
		t.Errorf("checks = %v, %v, want none", checks, err)
	}

	routes, err := mod.Routes()
	if err != nil || len(routes) != 0 {
		t.Errorf("routes = %v, %v, want none", routes, err)
	}

	if got := mod.Report().Fields; len(got) != 1 || got[0].Value != "disabled" {
		t.Errorf("report = %v, want disabled", got)
	}
	if got := mod.Debug()["version"]; got != "disabled" {
		t.Errorf("debug version = %v, want disabled", got)
	}

	_, err = mod.Chromium()
	if err == nil || !strings.Contains(err.Error(), "--api-disable (API_DISABLE)") {
		t.Errorf("Chromium() = %v, want an error naming the flag", err)
	}
}

// TestChromium_Provision_MaxConcurrency pins that a value the operator sets
// wins over the one Gotenberg works out.
func TestChromium_Provision_MaxConcurrency(t *testing.T) {
	mod, err := provisionChromium(t)
	if err != nil {
		t.Fatalf("provision: %v", err)
	}
	if want := gotenberg.AutoConcurrency(); mod.maxConcurrency != want {
		t.Errorf("max concurrency = %d, want %d", mod.maxConcurrency, want)
	}

	for _, value := range []string{"1", "3", "6"} {
		mod, err = provisionChromium(t, "--chromium-max-concurrency="+value)
		if err != nil {
			t.Fatalf("provision: %v", err)
		}
		if mod.maxConcurrency != int64(value[0]-'0') {
			t.Errorf("max concurrency = %d, want %s", mod.maxConcurrency, value)
		}
	}
}

// TestChromium_MemoryLimitMessage pins that the 503 gives what Chromium held
// and the limit as the operator wrote it.
func TestChromium_MemoryLimitMessage(t *testing.T) {
	mod, err := provisionChromium(t, "--chromium-max-memory=900MB")
	if err != nil {
		t.Fatalf("provision: %v", err)
	}

	status, message := api.ParseError(handleChromiumError(&memoryLimitError{held: 904_100_000, limit: mod.args.maxMemory}, Options{}, 30*time.Second))
	want := "Chromium exceeded its memory limit while processing the request (it held 905MB, over the 900MB allowed), and Gotenberg restarted it. Retry; if the request alone exceeds it, reduce the page, or raise --chromium-max-memory (env CHROMIUM_MAX_MEMORY) on the server."
	if status != http.StatusServiceUnavailable || message != want {
		t.Errorf("got %d %q, want 503 %q", status, message, want)
	}
}

// TestChromium_Provision_NeedsBinary pins that only a disabled Chromium does
// without its binary.
func TestChromium_Provision_NeedsBinary(t *testing.T) {
	mod, err := provisionChromium(t)
	if err != nil {
		t.Fatalf("provision: %v", err)
	}
	mod.args.binPath = t.TempDir() + "/none"

	if err := mod.Validate(); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("validate = %v, want a missing binary", err)
	}
}
