package gotenberg

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"testing"
	"time"

	flag "github.com/spf13/pflag"
)

func TestParsedFlags_WarnDeprecated(t *testing.T) {
	for _, tc := range []struct {
		scenario string
		args     []string
		env      map[string]string
		want     []string
	}{
		{scenario: "nothing set"},
		{scenario: "flag that is not deprecated", args: []string{"--new=true"}},
		{scenario: "list by flag", args: []string{"--old-list=a"}, want: []string{"--old-list (OLD_LIST)"}},
		{scenario: "list by variable", env: map[string]string{"OLD_LIST": "a,b"}, want: []string{"--old-list (OLD_LIST)"}},
		{scenario: "empty list by variable", env: map[string]string{"OLD_LIST": ""}},
		{scenario: "empty list by flag", args: []string{"--old-list="}},
		{scenario: "list with a default emptied by variable", env: map[string]string{"OLD_FILLED": ""}, want: []string{"--old-filled (OLD_FILLED)"}},
		{scenario: "list set to its default by variable", env: map[string]string{"OLD_FILLED": "^file:(?!//\\/tmp/).*"}},
		{scenario: "boolean by flag", args: []string{"--old-bool"}, want: []string{"--old-bool (OLD_BOOL)"}},
		{scenario: "boolean by variable", env: map[string]string{"OLD_BOOL": "true"}, want: []string{"--old-bool (OLD_BOOL)"}},
		{scenario: "boolean set to its default by variable", env: map[string]string{"OLD_BOOL": "false"}},
		{scenario: "boolean set to its default by flag", args: []string{"--old-bool=false"}},
		{scenario: "duration set to its default in other words", env: map[string]string{"OLD_DURATION": "1000ms"}},
		{scenario: "several", args: []string{"--old-bool", "--old-list=a"}, want: []string{"--old-bool (OLD_BOOL)", "--old-list (OLD_LIST)"}},
	} {
		t.Run(tc.scenario, func(t *testing.T) {
			for name, value := range tc.env {
				t.Setenv(name, value)
			}

			module := flag.NewFlagSet("module", flag.ContinueOnError)
			module.StringSlice("old-list", []string{}, "")
			module.StringSlice("old-filled", []string{`^file:(?!//\/tmp/).*`}, "")
			module.Bool("old-bool", false, "Enable it")
			module.Duration("old-duration", time.Second, "")
			module.Bool("new", false, "")
			for _, name := range []string{"old-list", "old-filled", "old-bool", "old-duration"} {
				DeprecateFlag(module, name, FlagAndEnvVar("new"))
			}

			// The entry point gathers the flags of the modules in its own set.
			fs := flag.NewFlagSet("tests", flag.ContinueOnError)
			fs.AddFlagSet(module)

			err := fs.Parse(tc.args)
			if err != nil {
				t.Fatalf("parse flags: %v", err)
			}
			err = ApplyEnvOverrides(fs)
			if err != nil {
				t.Fatalf("apply environment: %v", err)
			}

			var records []slog.Record
			flags := ParsedFlags{FlagSet: fs}
			flags.WarnDeprecated(context.Background(), slog.New(recordingHandler{records: &records}))

			if len(records) != len(tc.want) {
				t.Fatalf("%d warnings, want %d: %v", len(records), len(tc.want), records)
			}
			for i, want := range tc.want {
				if records[i].Level != slog.LevelWarn || !strings.HasPrefix(records[i].Message, want+" is deprecated") || !strings.Contains(records[i].Message, "--new (NEW)") {
					t.Errorf("record %d = %v %q, want a warning naming %q and its replacement", i, records[i].Level, records[i].Message, want)
				}
			}

			if usage := fs.Lookup("old-bool").Usage; usage != "Deprecated, use --new (NEW) instead. Enable it" {
				t.Errorf("usage = %q", usage)
			}
		})
	}
}

func TestDeprecateFlagWithoutReplacement(t *testing.T) {
	fs := flag.NewFlagSet("tests", flag.ContinueOnError)
	fs.Bool("old", false, "Enable it")
	DeprecateFlagWithoutReplacement(fs, "old", "it is always on")

	if usage := fs.Lookup("old").Usage; usage != "Deprecated, it is always on. Enable it" {
		t.Errorf("usage = %q", usage)
	}

	err := fs.Parse([]string{"--old"})
	if err != nil {
		t.Fatalf("parse flags: %v", err)
	}

	var records []slog.Record
	(&ParsedFlags{FlagSet: fs}).WarnDeprecated(context.Background(), slog.New(recordingHandler{records: &records}))
	want := "--old (OLD) is deprecated and will be removed in the next major version of Gotenberg; it is always on"
	if len(records) != 1 || records[0].Message != want {
		t.Fatalf("records = %v, want %q", records, want)
	}
}

func TestParsedFlags_WarnDeprecated_GcpFields(t *testing.T) {
	for _, tc := range []struct {
		scenario   string
		args       []string
		wantWarn   bool
		wantFormat string
		wantGcp    bool
	}{
		{scenario: "old flag alone", args: []string{"--log-std-enable-gcp-fields"}, wantWarn: true, wantFormat: AutoLoggingFormat, wantGcp: true},
		{scenario: "both, as the Cloud Run images", args: []string{"--log-std-enable-gcp-fields", "--log-std-format=gcp"}, wantFormat: AutoLoggingFormat, wantGcp: true},
		{scenario: "Cloud Run with another format", args: []string{"--log-std-enable-gcp-fields", "--log-std-format=json"}, wantWarn: true, wantFormat: JsonLoggingFormat, wantGcp: true},
		{scenario: "new value alone", args: []string{"--log-std-format=gcp"}, wantFormat: AutoLoggingFormat, wantGcp: true},
	} {
		t.Run(tc.scenario, func(t *testing.T) {
			fs := flag.NewFlagSet("tests", flag.ContinueOnError)
			fs.String(stdFormatFlag, AutoLoggingFormat, "")
			fs.Bool(gcpFieldsFlag, false, "")
			DeprecateFlag(fs, gcpFieldsFlag, "another")
			err := fs.Parse(tc.args)
			if err != nil {
				t.Fatalf("parse: %v", err)
			}
			flags := ParsedFlags{FlagSet: fs}

			var logs bytes.Buffer
			flags.WarnDeprecated(context.Background(), slog.New(slog.NewTextHandler(&logs, nil)))
			if got := logs.Len() > 0; got != tc.wantWarn {
				t.Errorf("warned: %t, want %t: %s", got, tc.wantWarn, logs.String())
			}

			format, gcp := flags.StdLogFormat()
			if format != tc.wantFormat || gcp != tc.wantGcp {
				t.Errorf("StdLogFormat = %s, %t, want %s, %t", format, gcp, tc.wantFormat, tc.wantGcp)
			}
		})
	}
}
