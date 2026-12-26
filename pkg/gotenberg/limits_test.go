package gotenberg

import (
	"context"
	"log/slog"
	"strings"
	"testing"

	flag "github.com/spf13/pflag"
)

// The limits of the modules, by what they accept.
var (
	sizeOrNone  = LimitFlag{Unit: SizeLimit, Default: "none", AllowNone: true}
	memoryNone  = LimitFlag{Unit: SizeLimit, Default: "none", AllowNone: true, AllowNegative: true}
	memoryAuto  = LimitFlag{Unit: SizeLimit, Default: "auto", AllowAuto: true, AllowNegative: true}
	sizeAlways  = LimitFlag{Unit: SizeLimit, Default: "256MiB", Max: 4 << 30}
	sizeAtLeast = LimitFlag{Unit: SizeLimit, Default: "1GiB", Min: 1 << 20}
	pixels      = LimitFlag{Unit: PixelLimit, Default: "100MP", Max: 1 << 30}
	count       = LimitFlag{Unit: CountLimit, Default: "10", AllowNone: true}
	queue       = LimitFlag{Unit: CountLimit, Default: "none", AllowNone: true, AllowNegative: true}
	countRange  = LimitFlag{Unit: CountLimit, Default: "auto", AllowAuto: true, Min: 1, Max: 6}
)

func TestLimitFlag(t *testing.T) {
	for _, tc := range []struct {
		name string
		spec LimitFlag
		text string

		want       int64
		wantAuto   bool
		wantShown  string // the text itself unless set
		wantNotice string // part of the warning, none unless set
		wantErr    string // part of the error, none unless set
	}{
		{name: "size in MB", spec: sizeOrNone, text: "50MB", want: 50_000_000},
		{name: "size in M", spec: sizeOrNone, text: "50M", want: 50_000_000},
		{name: "size in lower case", spec: sizeOrNone, text: "50mb", want: 50_000_000},
		{name: "size with a space", spec: sizeOrNone, text: "50 MB", want: 50_000_000},
		{name: "size in GB with a decimal", spec: sizeOrNone, text: "1.5GB", want: 1_500_000_000},
		{name: "size in MiB", spec: sizeOrNone, text: "256MiB", want: 256 << 20},
		{name: "size in Mi", spec: sizeOrNone, text: "256Mi", want: 256 << 20},
		{name: "size in B", spec: sizeOrNone, text: "10B", want: 10},
		{name: "bare size", spec: sizeOrNone, text: "5000000", want: 5_000_000},
		{name: "small bare size", spec: sizeOrNone, text: "50", want: 50, wantNotice: "50 is read as 50 bytes; write 50MB for megabytes"},
		{name: "no size", spec: sizeOrNone, text: "none", want: 0},
		{name: "no size in capitals", spec: sizeOrNone, text: "NONE", want: 0},
		{name: "size of 0", spec: sizeOrNone, text: "0", want: 0},
		{name: "empty size", spec: sizeOrNone, text: "", want: 0, wantShown: "none"},
		{name: "negative size", spec: sizeOrNone, text: "-5MB", wantErr: "cannot be negative"},
		{name: "size in words", spec: sizeOrNone, text: "50 megabytes", wantErr: "give a size such as 50MB or 1GiB, or none for no limit"},
		{name: "size in pixels", spec: sizeOrNone, text: "100MP", wantErr: "this limit is a size, not a number of pixels; give a size"},
		{name: "auto size", spec: sizeOrNone, text: "auto", wantErr: "give a size"},

		{name: "negative memory", spec: memoryNone, text: "-1", want: 0, wantNotice: "-1 means no limit; write none"},
		{name: "memory worked out", spec: memoryAuto, text: "auto", wantAuto: true},
		{name: "empty memory", spec: memoryAuto, text: "", wantAuto: true, wantShown: "auto"},
		{name: "memory of 0", spec: memoryAuto, text: "0", wantAuto: true},
		{name: "negative memory worked out", spec: memoryAuto, text: "-1", wantAuto: true, wantNotice: "-1 means auto"},
		{name: "no memory limit", spec: memoryAuto, text: "none", wantErr: "this limit cannot be turned off; give a size such as 50MB or 1GiB, or auto"},

		{name: "stream size", spec: sizeAlways, text: "1GB", want: 1_000_000_000},
		{name: "largest stream size", spec: sizeAlways, text: "4GiB", want: 4 << 30},
		{name: "stream size past the largest", spec: sizeAlways, text: "5GiB", wantErr: "5GiB is over the largest value, 4GiB"},
		{name: "empty stream size", spec: sizeAlways, text: "", want: 256 << 20, wantShown: "256MiB"},
		{name: "stream size of 0", spec: sizeAlways, text: "0", want: 256 << 20, wantShown: "256MiB", wantNotice: "0 means the default, 256MiB: remove it, or write 256MiB"},
		{name: "negative stream size", spec: sizeAlways, text: "-1", wantErr: "cannot be negative"},

		{name: "size under the smallest", spec: sizeAtLeast, text: "5kb", wantErr: "5kb is under the smallest value, 1 MiB; give a size such as 50MB or 1GiB"},
		{name: "size of 0 under the smallest", spec: sizeAtLeast, text: "0", wantErr: "0 is under the smallest value, 1 MiB"},
		{name: "empty size with a smallest", spec: sizeAtLeast, text: "", want: 1 << 30, wantShown: "1GiB"},
		{name: "megapixels", spec: pixels, text: "200MP", want: 200_000_000},
		{name: "megapixels in lower case", spec: pixels, text: "200mp", want: 200_000_000},
		{name: "megapixels with a decimal", spec: pixels, text: "12.5MP", want: 12_500_000},
		{name: "bare pixels", spec: pixels, text: "200000000", want: 200_000_000},
		{name: "bare pixels with separators", spec: pixels, text: "200_000_000", want: 200_000_000},
		{name: "bare pixels up to the largest", spec: pixels, text: "1073741824", want: 1 << 30},
		{name: "0 pixels", spec: pixels, text: "0", want: 100_000_000, wantShown: "100MP", wantNotice: "0 means the default, 100MP: remove it, or write 100MP"},
		{name: "pixels in MB", spec: pixels, text: "100MB", wantErr: "this limit counts pixels, not bytes; give a number of pixels such as 100MP (100 million)"},
		{name: "pixels in M", spec: pixels, text: "100M", wantErr: "this limit counts pixels, not bytes"},
		{name: "pixels of a paper size", spec: pixels, text: "600dpi A4", wantErr: "give a number of pixels"},
		{name: "no pixel limit", spec: pixels, text: "none", wantErr: "this limit cannot be turned off; give a number of pixels such as 100MP (100 million), at most 1073MP"},
		{name: "pixels past the largest", spec: pixels, text: "2000MP", wantErr: "2000MP is over the largest value, 1073MP"},
		{name: "far too many pixels", spec: pixels, text: "99999999999999999999MP", wantErr: "is over the largest value"},
		{name: "empty pixels", spec: pixels, text: "", wantErr: "give a number of pixels"},
		{name: "negative pixels", spec: pixels, text: "-1", wantErr: "cannot be negative"},

		{name: "count", spec: count, text: "3", want: 3},
		{name: "no count", spec: count, text: "none", want: 0},
		{name: "count of 0", spec: count, text: "0", want: 0},
		{name: "negative count", spec: count, text: "-1", wantErr: "cannot be negative"},
		{name: "count in MB", spec: count, text: "10MB", wantErr: "give a whole number such as 10, or none for no limit"},
		{name: "count with a decimal", spec: count, text: "1.5", wantErr: "give a whole number"},
		{name: "empty count", spec: count, text: "", wantErr: "give a whole number"},
		{name: "negative queue", spec: queue, text: "-1", want: 0, wantNotice: "-1 means no limit; write none"},

		{name: "count in range", spec: countRange, text: "6", want: 6},
		{name: "count worked out", spec: countRange, text: "auto", wantAuto: true},
		{name: "count over the range", spec: countRange, text: "7", wantErr: "7 is over the largest value, 6"},
		{name: "count under the range", spec: countRange, text: "0", wantErr: "0 is under the smallest value, 1; give a whole number from 1 to 6, or auto"},
		{name: "no count in a range", spec: countRange, text: "none", wantErr: "this limit cannot be turned off; give a whole number from 1 to 6, or auto"},
	} {
		// The environment and the command line read a value the same way.
		for _, source := range []string{"command line", "environment"} {
			t.Run(tc.name+" by "+source, func(t *testing.T) {
				fs := flag.NewFlagSet("tests", flag.ContinueOnError)
				AddLimitFlag(fs, "some-limit", tc.spec, "")

				var err error
				if source == "environment" {
					t.Setenv("SOME_LIMIT", tc.text)
					err = ApplyEnvOverrides(fs)
				} else {
					err = ParseCommandLine(fs, []string{"--some-limit=" + tc.text})
				}

				if tc.wantErr != "" {
					if err == nil {
						t.Fatal("expected an error, got none")
					}
					for _, want := range []string{tc.wantErr, "--some-limit", "SOME_LIMIT", "'" + tc.text + "'"} {
						if !strings.Contains(err.Error(), want) {
							t.Errorf("error = %q, want it to contain %q", err, want)
						}
					}
					return
				}
				if err != nil {
					t.Fatalf("expected no error, got: %v", err)
				}

				flags := ParsedFlags{FlagSet: fs}
				got := flags.MustLimit("some-limit")
				if got.Value != tc.want || got.Auto != tc.wantAuto {
					t.Errorf("limit = %d, auto %t, want %d, auto %t", got.Value, got.Auto, tc.want, tc.wantAuto)
				}

				shown := tc.wantShown
				if shown == "" {
					shown = tc.text
				}
				if value := fs.Lookup("some-limit").Value.String(); value != shown {
					t.Errorf("shown as %q, want %q", value, shown)
				}

				var records []slog.Record
				flags.WarnDeprecated(context.Background(), slog.New(recordingHandler{records: &records}))
				if tc.wantNotice == "" {
					if len(records) != 0 {
						t.Fatalf("unexpected warnings: %v", records)
					}
					return
				}
				if len(records) != 1 || records[0].Level != slog.LevelWarn || !strings.Contains(records[0].Message, tc.wantNotice) || !strings.Contains(records[0].Message, "--some-limit (SOME_LIMIT)") {
					t.Fatalf("warnings = %v, want one containing %q", records, tc.wantNotice)
				}
			})
		}
	}
}

// TestLimitFlag_Help pins that --help shows the real default and what to
// write.
func TestLimitFlag_Help(t *testing.T) {
	fs := flag.NewFlagSet("tests", flag.ContinueOnError)
	AddLimitFlag(fs, "queue", queue, "Usage")
	AddLimitFlag(fs, "image", pixels, "Usage")

	usages := fs.FlagUsages()
	for _, want := range []string{"--queue count", "(default none)", "--image pixels", "(default 100MP)"} {
		if !strings.Contains(usages, want) {
			t.Errorf("help = %q, want it to contain %q", usages, want)
		}
	}
}

// TestLimit_Format pins that the size a refusal gives lets the request through
// once an operator sets the limit to it.
func TestLimit_Format(t *testing.T) {
	for _, tc := range []struct {
		name  string
		spec  LimitFlag
		limit string
		found int64
		want  string
	}{
		{name: "megapixels round up", spec: pixels, limit: "100MP", found: 9934 * 14044, want: "140MP"},
		{name: "just over", spec: pixels, limit: "100MP", found: 100_000_001, want: "101MP"},
		{name: "few megapixels", spec: pixels, limit: "2MP", found: 2_010_000, want: "2.1MP"},
		{name: "under a megapixel", spec: pixels, limit: "5000", found: 6000, want: "6000"},
		{name: "decimal size", spec: sizeOrNone, limit: "50MB", found: 52_400_001, want: "53MB"},
		{name: "small decimal size", spec: sizeOrNone, limit: "1MB", found: 1_010_000, want: "1.1MB"},
		{name: "binary size", spec: sizeOrNone, limit: "50MiB", found: 51 << 20, want: "51MiB"},
		{name: "small binary size", spec: sizeOrNone, limit: "1MiB", found: 1<<20 + 1, want: "1.1MiB"},
		{name: "next unit", spec: sizeOrNone, limit: "900MB", found: 1_000_000_001, want: "1.1GB"},
		{name: "bytes", spec: sizeOrNone, limit: "10B", found: 11, want: "11B"},
		{name: "count", spec: count, limit: "10", found: 11, want: "11"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			value := &limitValue{spec: tc.spec}
			err := value.Set(tc.limit)
			if err != nil {
				t.Fatalf("set the limit: %v", err)
			}

			got := value.limit.Format(tc.found)
			if got != tc.want {
				t.Errorf("Format(%d) = %q, want %q", tc.found, got, tc.want)
			}

			err = value.Set(got)
			if err != nil {
				t.Fatalf("set the limit to %q: %v", got, err)
			}
			if value.limit.Value < tc.found {
				t.Errorf("a limit of %q is %d, which refuses %d again", got, value.limit.Value, tc.found)
			}
		})
	}
}

func TestLimit_String(t *testing.T) {
	for _, tc := range []struct {
		limit Limit
		want  string
	}{
		{Limit{}, "none"},
		{NewLimit(SizeLimit, 0), "none"},
		{NewLimit(SizeLimit, 1024), "1024 bytes"},
		{NewLimit(PixelLimit, 1024), "1024 pixels"},
		{NewLimit(CountLimit, 3), "3"},
		{Limit{Value: 50_000_000, unit: SizeLimit, text: "50 MB"}, "50 MB"},
	} {
		if got := tc.limit.String(); got != tc.want {
			t.Errorf("String() = %q, want %q", got, tc.want)
		}
	}
}
