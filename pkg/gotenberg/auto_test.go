package gotenberg

import (
	"context"
	"log/slog"
	"math"
	runtimedebug "runtime/debug"
	"slices"
	"strings"
	"testing"
	"time"

	flag "github.com/spf13/pflag"
)

func TestContainerCpuLimit(t *testing.T) {
	for _, tc := range []struct {
		name    string
		content string
		want    float64
		wantOk  bool
	}{
		{name: "two", content: "200000 100000\n", want: 2, wantOk: true},
		{name: "half", content: "50000 100000\n", want: 0.5, wantOk: true},
		{name: "no quota", content: "max 100000\n"},
		{name: "empty", content: ""},
		{name: "one field", content: "200000\n"},
		{name: "no period", content: "200000 0\n"},
		{name: "not a number", content: "a b\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fakeCgroup(t, map[string]string{"cpu.max": tc.content})

			got, ok := ContainerCpuLimit()
			if got != tc.want || ok != tc.wantOk {
				t.Errorf("got %v %t, want %v %t", got, ok, tc.want, tc.wantOk)
			}
		})
	}

	t.Run("no file", func(t *testing.T) {
		fakeCgroup(t, nil)
		if _, ok := ContainerCpuLimit(); ok {
			t.Error("a limit without a file")
		}
	})
}

// TestContainerMemoryMax pins that the swap does not count.
func TestContainerMemoryMax(t *testing.T) {
	fakeCgroup(t, map[string]string{"memory.max": "1073741824\n", "memory.swap.max": "1073741824\n"})

	got, ok := ContainerMemoryMax()
	if got != 1<<30 || !ok {
		t.Errorf("got %d %t, want %d true", got, ok, 1<<30)
	}
}

func TestAutoConcurrency(t *testing.T) {
	for _, tc := range []struct {
		name   string
		memory string
		cpus   string
		want   int64
	}{
		{name: "no limit", memory: "max", cpus: "max 100000", want: 6},
		{name: "256 MiB", memory: "268435456", cpus: "max 100000", want: 1},
		{name: "512 MiB", memory: "536870912", cpus: "max 100000", want: 1},
		{name: "1 GiB", memory: "1073741824", cpus: "max 100000", want: 2},
		{name: "just under 1.5 GiB", memory: "1610612735", cpus: "max 100000", want: 2},
		{name: "2 GiB", memory: "2147483648", cpus: "max 100000", want: 4},
		{name: "16 GiB", memory: "17179869184", cpus: "max 100000", want: 6},
		{name: "CPUs do not count", memory: "4294967296", cpus: "50000 100000", want: 6},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fakeCgroup(t, map[string]string{"memory.max": tc.memory + "\n", "cpu.max": tc.cpus + "\n"})

			if got := AutoConcurrency(); got != tc.want {
				t.Errorf("got %d, want %d", got, tc.want)
			}
		})
	}
}

func TestGoMemoryLimit(t *testing.T) {
	const mib = 1 << 20

	for _, tc := range []struct {
		name   string
		memory string
		engine bool
		want   int64
		wantOk bool
	}{
		{name: "no limit", memory: "max"},
		{name: "no limit with an engine", memory: "max", engine: true},
		{name: "2 GiB with an engine", memory: "2147483648", engine: true, want: 1024 * mib, wantOk: true},
		{name: "2 GiB alone", memory: "2147483648", want: (2048 - 256) * mib, wantOk: true},
		{name: "512 MiB alone keeps 128 MiB", memory: "536870912", want: (512 - 128) * mib, wantOk: true},
		{name: "128 MiB alone keeps half", memory: "134217728", want: 64 * mib, wantOk: true},
		{name: "64 MiB alone keeps half", memory: "67108864", want: 32 * mib, wantOk: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fakeCgroup(t, map[string]string{"memory.max": tc.memory + "\n"})

			got, ok := goMemoryLimit(tc.engine)
			if got != tc.want || ok != tc.wantOk {
				t.Errorf("got %d %t, want %d %t", got, ok, tc.want, tc.wantOk)
			}
		})
	}
}

func TestAutoSharedMemory(t *testing.T) {
	previous := runtimedebug.SetMemoryLimit(-1)
	t.Cleanup(func() { runtimedebug.SetMemoryLimit(previous) })

	runtimedebug.SetMemoryLimit(math.MaxInt64)
	if got := AutoSharedMemory(); got != 0 {
		t.Errorf("without a limit: got %d, want 0", got)
	}

	runtimedebug.SetMemoryLimit(8 << 30)
	if got := AutoSharedMemory(); got != 7<<30 {
		t.Errorf("under 8 GiB: got %d, want %d", got, int64(7<<30))
	}
}

func TestParsedFlags_GracefulShutdownDuration(t *testing.T) {
	for _, tc := range []struct {
		name     string
		args     []string
		env      map[string]string
		want     time.Duration
		wantAuto bool
	}{
		{name: "default", want: 30 * time.Second, wantAuto: true},
		{name: "longer requests", env: map[string]string{"API_TIMEOUT": "2m"}, want: 2 * time.Minute, wantAuto: true},
		{name: "shorter requests", args: []string{"--api-timeout=5s"}, want: 30 * time.Second, wantAuto: true},
		{name: "explicit", args: []string{"--api-timeout=2m", "--gotenberg-graceful-shutdown-duration=10s"}, want: 10 * time.Second},
		{name: "explicit by variable", env: map[string]string{"API_TIMEOUT": "2m", "GOTENBERG_GRACEFUL_SHUTDOWN_DURATION": "30s"}, want: 30 * time.Second},
		{name: "auto by variable", env: map[string]string{"API_TIMEOUT": "2m", "GOTENBERG_GRACEFUL_SHUTDOWN_DURATION": "auto"}, want: 2 * time.Minute, wantAuto: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for name, value := range tc.env {
				t.Setenv(name, value)
			}

			fs := flag.NewFlagSet("tests", flag.ContinueOnError)
			AddGracefulShutdownFlag(fs)
			fs.Duration("api-timeout", 30*time.Second, "")

			err := ParseCommandLine(fs, tc.args)
			if err != nil {
				t.Fatalf("parse flags: %v", err)
			}
			err = ApplyEnvOverrides(fs)
			if err != nil {
				t.Fatalf("apply environment: %v", err)
			}

			got, auto := (&ParsedFlags{FlagSet: fs}).GracefulShutdownDuration()
			if got != tc.want || auto != tc.wantAuto {
				t.Errorf("got %s %t, want %s %t", got, auto, tc.want, tc.wantAuto)
			}
		})
	}
}

// TestParsedFlags_SetAutoValues pins the one line that tells what was worked
// out, and that a value the operator set is left alone.
func TestParsedFlags_SetAutoValues(t *testing.T) {
	chromium, libreOffice := ModuleDescriptor{ID: "chromium"}, ModuleDescriptor{ID: "libreoffice-api"}

	for _, tc := range []struct {
		name        string
		descriptors []ModuleDescriptor
		args        []string
		env         map[string]string
		memory      string
		want        string
		wantLimit   int64 // the Go memory limit, left alone unless set
	}{
		{
			name:        "every value",
			descriptors: []ModuleDescriptor{chromium, libreOffice},
			memory:      "1073741824",
			want:        "values worked out for a container with 1024 MiB of memory and 1 CPU: --chromium-max-concurrency (CHROMIUM_MAX_CONCURRENCY) is 2, GOMEMLIMIT is 512 MiB, --gotenberg-graceful-shutdown-duration (GOTENBERG_GRACEFUL_SHUTDOWN_DURATION) is 30s",
			wantLimit:   512 << 20,
		},
		{
			name:        "every value set",
			descriptors: []ModuleDescriptor{chromium, libreOffice},
			args:        []string{"--chromium-max-concurrency=6", "--gotenberg-graceful-shutdown-duration=30s"},
			env:         map[string]string{"GOMEMLIMIT": "100MiB"},
			memory:      "1073741824",
		},
		{
			name:        "both engines disabled",
			descriptors: []ModuleDescriptor{chromium, libreOffice},
			args:        []string{"--api-disable=chromium,libreoffice"},
			memory:      "2147483648",
			want:        "GOMEMLIMIT is 1792 MiB, --gotenberg",
			wantLimit:   1792 << 20,
		},
		{
			name:        "one engine left",
			descriptors: []ModuleDescriptor{chromium, libreOffice},
			args:        []string{"--api-disable=chromium"},
			memory:      "2147483648",
			want:        "GOMEMLIMIT is 1024 MiB, --gotenberg",
			wantLimit:   1024 << 20,
		},
		{
			name:        "the only engine of the binary disabled",
			descriptors: []ModuleDescriptor{libreOffice},
			args:        []string{"--api-disable=libreoffice"},
			memory:      "2147483648",
			want:        "GOMEMLIMIT is 1792 MiB",
			wantLimit:   1792 << 20,
		},
		{
			name:        "no memory limit",
			descriptors: []ModuleDescriptor{libreOffice},
			memory:      "max",
			want:        "no memory limit and 1 CPU: --gotenberg-graceful",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("GOMEMLIMIT", "")
			for name, value := range tc.env {
				t.Setenv(name, value)
			}
			fakeCgroup(t, map[string]string{"memory.max": tc.memory + "\n", "cpu.max": "100000 100000\n"})

			previous := runtimedebug.SetMemoryLimit(math.MaxInt64)
			t.Cleanup(func() { runtimedebug.SetMemoryLimit(previous) })

			fs := flag.NewFlagSet("tests", flag.ContinueOnError)
			AddDisableFlag(fs)
			AddGracefulShutdownFlag(fs)
			AddLimitFlag(fs, "chromium-max-concurrency", countRange, "")
			err := ParseCommandLine(fs, tc.args)
			if err != nil {
				t.Fatalf("parse flags: %v", err)
			}

			var records []slog.Record
			(&ParsedFlags{FlagSet: fs}).SetAutoValues(context.Background(), slog.New(recordingHandler{records: &records}), tc.descriptors)

			wantLimit := tc.wantLimit
			if wantLimit == 0 {
				wantLimit = math.MaxInt64
			}
			if got := runtimedebug.SetMemoryLimit(-1); got != wantLimit {
				t.Errorf("Go memory limit = %d, want %d", got, wantLimit)
			}

			if tc.want == "" {
				if len(records) != 0 {
					t.Fatalf("unexpected records: %v", records)
				}
				return
			}
			if len(records) != 1 || records[0].Level != slog.LevelInfo || !strings.Contains(records[0].Message, tc.want) {
				t.Fatalf("records = %v, want one line containing %q", records, tc.want)
			}
		})
	}
}

func TestParsedFlags_StdLogFormat(t *testing.T) {
	for _, tc := range []struct {
		name       string
		args       []string
		env        map[string]string
		wantFormat string
		wantGcp    bool
	}{
		{name: "default", wantFormat: "auto"},
		{name: "gcp", env: map[string]string{"LOG_STD_FORMAT": "gcp"}, wantFormat: "auto", wantGcp: true},
		{name: "old flag", args: []string{"--log-std-enable-gcp-fields"}, wantFormat: "auto", wantGcp: true},
		{name: "old variable", env: map[string]string{"LOG_STD_ENABLE_GCP_FIELDS": "true"}, wantFormat: "auto", wantGcp: true},
		{name: "old variable with a format", env: map[string]string{"LOG_STD_ENABLE_GCP_FIELDS": "true", "LOG_STD_FORMAT": "text"}, wantFormat: "text", wantGcp: true},
		{name: "gcp turned off by the old variable", env: map[string]string{"LOG_STD_FORMAT": "gcp", "LOG_STD_ENABLE_GCP_FIELDS": "false"}, wantFormat: "auto"},
		{name: "json", args: []string{"--log-std-format=json"}, wantFormat: "json"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for name, value := range tc.env {
				t.Setenv(name, value)
			}

			fs := flag.NewFlagSet("tests", flag.ContinueOnError)
			fs.String("log-std-format", AutoLoggingFormat, "")
			fs.Bool("log-std-enable-gcp-fields", false, "")
			err := ParseCommandLine(fs, tc.args)
			if err != nil {
				t.Fatalf("parse flags: %v", err)
			}
			err = ApplyEnvOverrides(fs)
			if err != nil {
				t.Fatalf("apply environment: %v", err)
			}

			format, gcp := (&ParsedFlags{FlagSet: fs}).StdLogFormat()
			if format != tc.wantFormat || gcp != tc.wantGcp {
				t.Errorf("got %q %t, want %q %t", format, gcp, tc.wantFormat, tc.wantGcp)
			}
		})
	}
}

func TestParsedFlags_unreachableLimits(t *testing.T) {
	fs := flag.NewFlagSet("tests", flag.ContinueOnError)
	for _, name := range []string{"chromium-max-memory", "libreoffice-max-memory", "shared-max-memory"} {
		AddLimitFlag(fs, name, LimitFlag{Unit: SizeLimit, Default: "none", AllowNone: true}, "")
	}
	if err := fs.Parse([]string{"--libreoffice-max-memory=8GiB", "--shared-max-memory=512MiB"}); err != nil {
		t.Fatal(err)
	}

	got := (&ParsedFlags{FlagSet: fs}).unreachableLimits(1 << 30)
	want := []string{"--libreoffice-max-memory (LIBREOFFICE_MAX_MEMORY) is 8GiB, more than the 1024 MiB of memory of the container: the container runs out first, so lower it"}
	if !slices.Equal(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
}
