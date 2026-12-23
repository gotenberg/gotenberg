package gotenberg

import (
	"context"
	"log/slog"
	"strings"
	"testing"

	flag "github.com/spf13/pflag"
)

// newDisableFlags returns the flags that turn features off, read from the
// command line then from the environment.
func newDisableFlags(t *testing.T, args []string, env map[string]string) ParsedFlags {
	t.Helper()

	for name, value := range env {
		t.Setenv(name, value)
	}

	fs := flag.NewFlagSet("tests", flag.ContinueOnError)
	AddDisableFlag(fs)
	for _, f := range features {
		if f.flag != "" {
			fs.Bool(f.flag, false, "")
			DeprecateDisableFlag(fs, f.name)
		}
	}

	err := ParseCommandLine(fs, args)
	if err != nil {
		t.Fatalf("parse flags: %v", err)
	}
	err = ApplyEnvOverrides(fs)
	if err != nil {
		t.Fatalf("apply environment: %v", err)
	}

	return ParsedFlags{FlagSet: fs}
}

func TestParsedFlags_Disabled(t *testing.T) {
	for _, tc := range []struct {
		name string
		args []string
		env  map[string]string
		want []Feature
	}{
		{name: "nothing"},
		{name: "empty variable", env: map[string]string{"API_DISABLE": ""}},
		{name: "one by flag", args: []string{"--api-disable=chromium"}, want: []Feature{FeatureChromium}},
		{name: "several by flag", args: []string{"--api-disable=chromium,pdf", "--api-disable=webhook"}, want: []Feature{FeatureChromium, FeaturePdf, FeatureWebhook}},
		{name: "all by variable, with spaces", env: map[string]string{"API_DISABLE": "chromium, libreoffice, convert, pdf, stages, webhook, download-from"}, want: []Feature{FeatureChromium, FeatureLibreOffice, FeatureConvert, FeaturePdf, FeatureStages, FeatureWebhook, FeatureDownloadFrom}},
		{name: "old and new add up", args: []string{"--api-disable=pdf"}, env: map[string]string{"CHROMIUM_DISABLE_ROUTES": "true"}, want: []Feature{FeatureChromium, FeaturePdf}},
		{name: "old flag set to false does not turn on", args: []string{"--api-disable=webhook"}, env: map[string]string{"WEBHOOK_DISABLE": "false"}, want: []Feature{FeatureWebhook}},
		{name: "old chromium by flag", args: []string{"--chromium-disable-routes"}, want: []Feature{FeatureChromium}},
		{name: "old libreoffice by flag", args: []string{"--libreoffice-disable-routes"}, want: []Feature{FeatureLibreOffice}},
		{name: "old pdf by flag", args: []string{"--pdf-disable-routes"}, want: []Feature{FeaturePdf}},
		{name: "old stages by flag", args: []string{"--pdf-disable-stages"}, want: []Feature{FeatureStages}},
		{name: "old webhook by flag", args: []string{"--webhook-disable"}, want: []Feature{FeatureWebhook}},
		{name: "old download from by flag", args: []string{"--api-disable-download-from"}, want: []Feature{FeatureDownloadFrom}},
		{name: "old chromium by variable", env: map[string]string{"CHROMIUM_DISABLE_ROUTES": "true"}, want: []Feature{FeatureChromium}},
		{name: "old libreoffice by variable", env: map[string]string{"LIBREOFFICE_DISABLE_ROUTES": "true"}, want: []Feature{FeatureLibreOffice}},
		{name: "old pdf by variable", env: map[string]string{"PDF_DISABLE_ROUTES": "true"}, want: []Feature{FeaturePdf}},
		{name: "old stages by variable", env: map[string]string{"PDF_DISABLE_STAGES": "true"}, want: []Feature{FeatureStages}},
		{name: "old webhook by variable", env: map[string]string{"WEBHOOK_DISABLE": "true"}, want: []Feature{FeatureWebhook}},
		{name: "old download from by variable", env: map[string]string{"API_DISABLE_DOWNLOAD_FROM": "true"}, want: []Feature{FeatureDownloadFrom}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			flags := newDisableFlags(t, tc.args, tc.env)

			err := flags.ValidateDisabled()
			if err != nil {
				t.Fatalf("validate: %v", err)
			}

			want := make(map[Feature]bool)
			for _, feature := range tc.want {
				want[feature] = true
			}
			for _, f := range features {
				if got := flags.Disabled(f.name); got != want[f.name] {
					t.Errorf("Disabled(%s) = %t, want %t", f.name, got, want[f.name])
				}
			}
		})
	}

	t.Run("without the flags", func(t *testing.T) {
		flags := ParsedFlags{FlagSet: flag.NewFlagSet("tests", flag.ContinueOnError)}
		if flags.Disabled(FeatureChromium) {
			t.Error("a set without the flags disables chromium")
		}
	})
}

func TestParsedFlags_ValidateDisabled(t *testing.T) {
	flags := newDisableFlags(t, nil, map[string]string{"API_DISABLE": "chromium,webhooks"})

	err := flags.ValidateDisabled()
	want := "invalid value 'webhooks' for --api-disable (API_DISABLE): give one or more of chromium, libreoffice, convert, pdf, stages, webhook, download-from"
	if err == nil || err.Error() != want {
		t.Fatalf("got %v, want %q", err, want)
	}
}

func TestParsedFlags_LogDisabled(t *testing.T) {
	for _, tc := range []struct {
		value string
		want  int
	}{{"chromium", 0}, {"convert", 1}} {
		flags := newDisableFlags(t, []string{"--api-disable=" + tc.value}, nil)

		var records []slog.Record
		flags.LogDisabled(context.Background(), slog.New(recordingHandler{records: &records}))
		if len(records) != tc.want {
			t.Fatalf("%s: %d records, want %d", tc.value, len(records), tc.want)
		}
		if tc.want > 0 && !strings.Contains(records[0].Message, "no 'convert' to turn off") {
			t.Errorf("message = %q", records[0].Message)
		}
	}
}
