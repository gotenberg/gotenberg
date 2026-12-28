package gotenberg

import (
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"testing"
	"time"
)

// fakeProc writes a proc filesystem: each process has a parent and, unless
// it is a zombie, an RssAnon in kB.
func fakeProc(t *testing.T, processes map[int]fakeProcess) {
	t.Helper()

	dir := t.TempDir()
	for pid, p := range processes {
		pidDir := filepath.Join(dir, strconv.Itoa(pid))
		if err := os.MkdirAll(pidDir, 0o755); err != nil {
			t.Fatal(err)
		}

		state := "S"
		if p.zombie {
			state = "Z"
		}

		// A command name with spaces and parentheses, as Chromium's are.
		stat := strconv.Itoa(pid) + " (chrome (renderer) x) " + state + " " + strconv.Itoa(p.parent) + " 1 1 0 -1"
		if err := os.WriteFile(filepath.Join(pidDir, "stat"), []byte(stat), 0o644); err != nil {
			t.Fatal(err)
		}

		status := "Name:\tchrome\nState:\tS (sleeping)\n"
		if !p.zombie {
			status += "VmRSS:\t   999999 kB\nRssAnon:\t   " + strconv.Itoa(p.kb) + " kB\nRssFile:\t   777 kB\n"
		}
		if err := os.WriteFile(filepath.Join(pidDir, "status"), []byte(status), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	// Not a process.
	if err := os.MkdirAll(filepath.Join(dir, "sys"), 0o755); err != nil {
		t.Fatal(err)
	}

	previous := procDir
	procDir = dir
	t.Cleanup(func() { procDir = previous })
}

type fakeProcess = struct {
	parent int
	kb     int
	zombie bool
}

func TestProcessTreeMemory(t *testing.T) {
	fakeProc(t, map[int]fakeProcess{
		1:  {parent: 0, kb: 5},
		10: {parent: 1, kb: 100},
		11: {parent: 10, kb: 200},
		12: {parent: 11, kb: 300},
		13: {parent: 10, zombie: true},
		20: {parent: 1, kb: 4000},
	})

	used, err := ProcessTreeMemory(10)
	if err != nil {
		t.Fatal(err)
	}

	if want := uint64(600 * 1024); used != want {
		t.Errorf("ProcessTreeMemory(10) = %d, want %d: the process and its descendants, not its siblings", used, want)
	}

	_, err = ProcessTreeMemory(99)
	if err == nil {
		t.Error("ProcessTreeMemory of a process that is gone succeeded")
	}
}

func TestDescendants(t *testing.T) {
	fakeProc(t, map[int]fakeProcess{
		1:  {parent: 0},
		10: {parent: 1},
		11: {parent: 10},
		12: {parent: 11},
		13: {parent: 10, zombie: true},
		20: {parent: 1},
	})

	for pid, want := range map[int][]int{10: {11, 12}, 12: nil, 20: nil, 99: nil} {
		got, err := descendants(pid)
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(got, want) {
			t.Errorf("descendants(%d) = %v, want %v", pid, got, want)
		}
	}
}

func TestWatchMemory(t *testing.T) {
	logger := slog.New(slog.DiscardHandler)

	t.Run("over the limit", func(t *testing.T) {
		fakeProc(t, map[int]fakeProcess{10: {parent: 1, kb: 2048}})

		got := make(chan uint64, 2)
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()

		WatchMemory(ctx, logger, 10, 1<<20, func(used uint64) { got <- used })

		select {
		case used := <-got:
			if used != 2048*1024 {
				t.Errorf("exceeded(%d), want %d", used, 2048*1024)
			}
		default:
			t.Fatal("exceeded was not called")
		}
	})

	t.Run("under the limit until the process exits", func(t *testing.T) {
		fakeProc(t, map[int]fakeProcess{10: {parent: 1, kb: 10}})

		gone := filepath.Join(procDir, "10")
		removed := make(chan struct{})
		go func() {
			defer close(removed)
			time.Sleep(3 * MemoryWatchInterval)
			_ = os.RemoveAll(gone)
		}()
		defer func() { <-removed }()

		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()

		WatchMemory(ctx, logger, 10, 1<<20, func(uint64) { t.Error("exceeded was called under the limit") })

		if ctx.Err() != nil {
			t.Fatal("WatchMemory outlived the process")
		}
	})

	t.Run("no limit", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()

		WatchMemory(ctx, logger, 10, 0, func(uint64) { t.Error("exceeded was called without a limit") })

		if ctx.Err() != nil {
			t.Fatal("WatchMemory waited without a limit")
		}
	})
}

func TestFormatMemory(t *testing.T) {
	if got := FormatMemory(900 << 20); got != "900 MiB" {
		t.Errorf("FormatMemory = %q, want 900 MiB", got)
	}
}

// fakeCgroup writes a cgroup v2 directory with the given files.
func fakeCgroup(t *testing.T, files map[string]string) {
	t.Helper()

	dir := t.TempDir()
	for name, content := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	previous := cgroupDir
	cgroupDir = dir
	t.Cleanup(func() { cgroupDir = previous })
}

func TestContainerMemoryLimit(t *testing.T) {
	const gib = 1 << 30

	for _, tc := range []struct {
		name    string
		files   map[string]string
		swapKiB int
		want    uint64
		wantOk  bool
	}{
		{name: "limit", files: map[string]string{"memory.max": "2147483648\n"}, want: 2 * gib, wantOk: true},
		{name: "limit without swap", files: map[string]string{"memory.max": "2147483648\n", "memory.swap.max": "0\n"}, swapKiB: 8 << 20, want: 2 * gib, wantOk: true},
		{name: "limit and swap", files: map[string]string{"memory.max": "2147483648\n", "memory.swap.max": "2147483648\n"}, swapKiB: 8 << 20, want: 4 * gib, wantOk: true},
		{name: "limit and the host's swap", files: map[string]string{"memory.max": "2147483648\n", "memory.swap.max": "max\n"}, swapKiB: 1 << 20, want: 3 * gib, wantOk: true},
		{name: "limit and swap the host lacks", files: map[string]string{"memory.max": "2147483648\n", "memory.swap.max": "2147483648\n"}, want: 2 * gib, wantOk: true},
		{name: "no limit", files: map[string]string{"memory.max": "max\n"}},
		{name: "zero", files: map[string]string{"memory.max": "0\n"}},
		{name: "no cgroup v2", files: map[string]string{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fakeProc(t, map[int]fakeProcess{})
			meminfo := "MemTotal:       16000000 kB\nSwapTotal:      " + strconv.Itoa(tc.swapKiB) + " kB\nSwapFree:       0 kB\n"
			if err := os.WriteFile(filepath.Join(procDir, "meminfo"), []byte(meminfo), 0o644); err != nil {
				t.Fatal(err)
			}
			fakeCgroup(t, tc.files)

			got, ok := ContainerMemoryLimit()
			if got != tc.want || ok != tc.wantOk {
				t.Errorf("ContainerMemoryLimit() = %d, %t, want %d, %t", got, ok, tc.want, tc.wantOk)
			}
		})
	}
}

func TestContainerHeadroom(t *testing.T) {
	const mib, gib = 1 << 20, 1 << 30

	for _, tc := range []struct {
		limit, want uint64
	}{
		{limit: 512 * mib, want: 128 * mib},
		{limit: 2 * gib, want: 128 * mib},
		{limit: 4 * gib, want: 4 * gib / 24},
		{limit: 8 * gib, want: 8 * gib / 24},
		{limit: 12 * gib, want: 512 * mib},
		{limit: 64 * gib, want: 512 * mib},
	} {
		if got := ContainerHeadroom(tc.limit); got != tc.want {
			t.Errorf("ContainerHeadroom(%s) = %s, want %s", FormatMemory(tc.limit), FormatMemory(got), FormatMemory(tc.want))
		}
	}
}

func TestContainerMemoryUsed(t *testing.T) {
	fakeCgroup(t, map[string]string{"memory.stat": "anon 1000\nfile 99999\nkernel 5\nshmem 300\nanon_thp 0\n"})

	anon, used, err := ContainerMemoryUsed()
	if err != nil {
		t.Fatal(err)
	}

	if anon != 1000 || used != 1300 {
		t.Errorf("ContainerMemoryUsed() = %d, %d, want 1000, 1300: anonymous and shared memory, not the page cache", anon, used)
	}

	fakeCgroup(t, map[string]string{"memory.stat": "anon 1000\nshmem 300\n", "memory.swap.current": "50\n"})

	_, used, err = ContainerMemoryUsed()
	if err != nil {
		t.Fatal(err)
	}

	if used != 1350 {
		t.Errorf("ContainerMemoryUsed() used = %d, want 1350: what the container swapped out counts", used)
	}

	fakeCgroup(t, map[string]string{"memory.stat": "anon 1000\n"})

	_, _, err = ContainerMemoryUsed()
	if err == nil {
		t.Error("ContainerMemoryUsed without shmem succeeded")
	}
}

func TestContainerOOMEvents(t *testing.T) {
	fakeCgroup(t, map[string]string{"memory.events": "low 0\nhigh 0\nmax 1043\noom 2\noom_kill 1\noom_group_kill 0\n"})

	got, ok := ContainerOOMEvents()
	if got != 2 || !ok {
		t.Errorf("ContainerOOMEvents() = %d, %t, want 2, true: the oom counter, not max or oom_kill", got, ok)
	}

	fakeCgroup(t, map[string]string{})

	_, ok = ContainerOOMEvents()
	if ok {
		t.Error("ContainerOOMEvents without memory.events reports a counter")
	}
}

func TestWatchContainerMemory(t *testing.T) {
	logger := slog.New(slog.DiscardHandler)
	const mib = 1 << 20

	// A 1 GiB container acts over 896 MiB.
	limit := "1073741824\n"

	t.Run("close to the limit, the tree holding most of it", func(t *testing.T) {
		fakeProc(t, map[int]fakeProcess{10: {parent: 1, kb: 800 * 1024}})
		fakeCgroup(t, map[string]string{
			"memory.max":  limit,
			"memory.stat": "anon " + strconv.Itoa(850*mib) + "\nshmem " + strconv.Itoa(100*mib) + "\n",
		})

		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()

		var got []ContainerPressure
		WatchContainerMemory(ctx, logger, 10, func(p ContainerPressure) { got = append(got, p) })

		want := ContainerPressure{Held: 800 * mib, Used: 950 * mib, Limit: 1 << 30}
		if len(got) != 1 || got[0] != want {
			t.Fatalf("exceeded calls = %+v, want one with %+v", got, want)
		}
	})

	for _, tc := range []struct {
		name string
		kb   int
		stat string
	}{
		{name: "under the limit", kb: 800 * 1024, stat: "anon " + strconv.Itoa(850*mib) + "\nshmem 0\n"},
		{name: "close to the limit, the tree holding little of it", kb: 100 * 1024, stat: "anon " + strconv.Itoa(950*mib) + "\nshmem 0\n"},
	} {
		t.Run(tc.name+" until the process exits", func(t *testing.T) {
			fakeProc(t, map[int]fakeProcess{10: {parent: 1, kb: tc.kb}})
			fakeCgroup(t, map[string]string{"memory.max": limit, "memory.stat": tc.stat})

			gone := filepath.Join(procDir, "10")
			removed := make(chan struct{})
			go func() {
				defer close(removed)
				time.Sleep(3 * MemoryWatchInterval)
				_ = os.RemoveAll(gone)
			}()
			defer func() { <-removed }()

			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()

			WatchContainerMemory(ctx, logger, 10, func(ContainerPressure) { t.Error("exceeded was called") })

			if ctx.Err() != nil {
				t.Fatal("WatchContainerMemory outlived the process")
			}
		})
	}

	t.Run("no limit", func(t *testing.T) {
		fakeCgroup(t, map[string]string{"memory.max": "max\n"})

		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()

		WatchContainerMemory(ctx, logger, 10, func(ContainerPressure) { t.Error("exceeded was called without a limit") })

		if ctx.Err() != nil {
			t.Fatal("WatchContainerMemory waited without a limit")
		}
	})
}
