package api

import (
	"context"
	"strings"
	"testing"

	"github.com/gotenberg/gotenberg/v9/pkg/gotenberg"
)

// TestApi_Disabled pins that a disabled LibreOffice needs nothing and does
// nothing: no binary, no process and no health check.
func TestApi_Disabled(t *testing.T) {
	t.Setenv(gotenberg.BuildVersionsDirPathEnvVar, "")

	a := &Api{disabled: true, autoStart: true}

	for name, call := range map[string]func() error{
		"validate": a.Validate,
		"start":    a.Start,
		"ready":    func() error { return a.Ready(context.Background()) },
		"stop":     func() error { return a.Stop(context.Background()) },
	} {
		err := call()
		if err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}

	checks, err := a.Checks()
	if err != nil || len(checks) != 0 {
		t.Errorf("checks = %v, %v, want none", checks, err)
	}

	if got := a.Report().Fields; len(got) != 1 || got[0].Value != "disabled" {
		t.Errorf("report = %v, want disabled", got)
	}
	if got := a.Debug(); got["version"] != "disabled" || got["lok_version"] != "disabled" {
		t.Errorf("debug = %v, want disabled versions", got)
	}

	_, err = a.LibreOffice()
	if err == nil || !strings.Contains(err.Error(), "--api-disable (API_DISABLE)") {
		t.Errorf("LibreOffice() = %v, want an error naming the flag", err)
	}
}

func TestApi_Provision_MaxMemory(t *testing.T) {
	for _, tc := range []struct {
		value string
		want  int64
	}{{"auto", 0}, {"", 0}, {"0", 0}, {"-1", 0}, {"900MB", 900_000_000}, {"1GiB", 1 << 30}} {
		a, err := provisionApi(t, "--libreoffice-max-memory="+tc.value)
		if err != nil {
			t.Fatalf("%q: provision: %v", tc.value, err)
		}
		if a.args.maxMemory.Value != tc.want {
			t.Errorf("%q: max memory = %d, want %d", tc.value, a.args.maxMemory.Value, tc.want)
		}
	}
}
