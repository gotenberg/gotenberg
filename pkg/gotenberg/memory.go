package gotenberg

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"time"
)

// procDir is the proc filesystem the memory of a process tree is read from.
// Tests point it at a fixture.
var procDir = "/proc"

// MemoryWatchInterval is how often [WatchMemory] reads the memory of the
// process tree it watches. A process that allocates 100 MB per second, as a
// runaway conversion does, goes about 10 MB over the limit before the read
// that catches it.
const MemoryWatchInterval = 100 * time.Millisecond

// ProcessTreeMemory returns the anonymous resident memory, in bytes, of the
// process pid and of every process it descends from: the RssAnon lines of
// their /proc/<pid>/status. Anonymous memory is what a process allocates, so a
// runaway allocation shows there, and it leaves out the shared libraries each
// process of a tree maps, which resident memory would count once per process.
// It fails when pid is gone, or when the proc filesystem is missing, as off
// Linux.
func ProcessTreeMemory(pid int) (uint64, error) {
	root, err := anonymousMemory(pid)
	if err != nil {
		return 0, err
	}

	pids, err := descendants(pid)
	if err != nil {
		return 0, err
	}

	total := root
	for _, descendant := range pids {
		used, err := anonymousMemory(descendant)
		if err == nil {
			total += used
		}
	}

	return total, nil
}

// descendants returns the processes that descend from the process pid and
// still run: zombies are left out.
func descendants(pid int) ([]int, error) {
	entries, err := os.ReadDir(procDir)
	if err != nil {
		return nil, fmt.Errorf("list processes: %w", err)
	}

	children := make(map[int][]int)
	zombies := make(map[int]bool)
	for _, entry := range entries {
		child, err := strconv.Atoi(entry.Name())
		if err != nil {
			continue
		}

		state, parent, err := processStat(child)
		if err != nil {
			// The process exited while the list was read.
			continue
		}

		children[parent] = append(children[parent], child)
		zombies[child] = state == "Z"
	}

	var pids []int
	queue := children[pid]
	for len(queue) > 0 {
		next := queue[0]
		queue = append(queue[1:], children[next]...)

		if !zombies[next] {
			pids = append(pids, next)
		}
	}

	return pids, nil
}

// anonymousMemory returns the RssAnon of the process pid, in bytes.
func anonymousMemory(pid int) (uint64, error) {
	status, err := os.ReadFile(filepath.Join(procDir, strconv.Itoa(pid), "status"))
	if err != nil {
		return 0, fmt.Errorf("read the status of process %d: %w", pid, err)
	}

	scanner := bufio.NewScanner(bytes.NewReader(status))
	for scanner.Scan() {
		value, found := bytes.CutPrefix(scanner.Bytes(), []byte("RssAnon:"))
		if !found {
			continue
		}

		// The value reads "  123456 kB".
		fields := bytes.Fields(value)
		if len(fields) != 2 || string(fields[1]) != "kB" {
			return 0, fmt.Errorf("read the status of process %d: unexpected RssAnon %q", pid, value)
		}

		kb, err := strconv.ParseUint(string(fields[0]), 10, 64)
		if err != nil {
			return 0, fmt.Errorf("read the status of process %d: %w", pid, err)
		}

		return kb * 1024, nil
	}

	// A zombie has no memory, and no RssAnon line.
	return 0, nil
}

// processStat returns the state and the parent of the process pid, from its
// /proc/<pid>/stat.
func processStat(pid int) (state string, parent int, err error) {
	stat, err := os.ReadFile(filepath.Join(procDir, strconv.Itoa(pid), "stat"))
	if err != nil {
		return "", 0, err
	}

	// The command name, in parentheses, may hold spaces and parentheses: the
	// fields that follow start after its last closing parenthesis. They are
	// the state, then the parent.
	end := bytes.LastIndexByte(stat, ')')
	if end < 0 {
		return "", 0, errors.New("malformed stat")
	}

	fields := bytes.Fields(stat[end+1:])
	if len(fields) < 2 {
		return "", 0, errors.New("malformed stat")
	}

	parent, err = strconv.Atoi(string(fields[1]))
	if err != nil {
		return "", 0, fmt.Errorf("malformed stat: %w", err)
	}

	return string(fields[0]), parent, nil
}

// WatchMemory calls exceeded once, with the memory used, when the process tree
// of pid holds more than limit bytes of anonymous resident memory (see
// [ProcessTreeMemory]). It reads it at once, then every [MemoryWatchInterval],
// until ctx is done, exceeded runs, or the tree can no longer be read, once pid
// exits. It returns at once when limit is 0.
func WatchMemory(ctx context.Context, logger *slog.Logger, pid int, limit uint64, exceeded func(used uint64)) {
	if limit == 0 {
		return
	}

	watch(ctx, logger, pid, func() (func(), error) {
		used, err := ProcessTreeMemory(pid)
		if err != nil || used <= limit {
			return nil, err
		}

		return func() { exceeded(used) }, nil
	})
}

// ContainerPressure is what [WatchContainerMemory] read when it found the
// container short of memory.
type ContainerPressure struct {
	// Held is the anonymous resident memory of the watched process tree.
	Held uint64

	// Used is the memory the container cannot reclaim: see
	// [ContainerMemoryUsed].
	Used uint64

	// Limit is the memory the container may use: see [ContainerMemoryLimit].
	Limit uint64
}

// WatchContainerMemory calls exceeded once when the container comes within
// [ContainerHeadroom] of its memory limit while the process tree of pid holds
// at least half of the container's anonymous memory: killing the tree then
// fails its work alone, where the kernel would kill any process of the
// container, its first process included, and the container with it. It reads
// at once, then every [MemoryWatchInterval], until ctx is done, exceeded runs,
// or the tree or the container's memory can no longer be read. It returns at
// once when the container has no memory limit, as off Linux or under cgroup
// v1.
func WatchContainerMemory(ctx context.Context, logger *slog.Logger, pid int, exceeded func(ContainerPressure)) {
	limit, ok := ContainerMemoryLimit()
	if !ok {
		return
	}

	headroom := ContainerHeadroom(limit)
	if limit <= headroom {
		return
	}
	threshold := limit - headroom

	watch(ctx, logger, pid, func() (func(), error) {
		// The tree comes first: reading it fails once pid exits, which ends
		// the watch.
		held, err := ProcessTreeMemory(pid)
		if err != nil {
			return nil, err
		}

		anon, used, err := ContainerMemoryUsed()
		if err != nil || used <= threshold || held*2 < anon {
			return nil, err
		}

		return func() { exceeded(ContainerPressure{Held: held, Used: used, Limit: limit}) }, nil
	})
}

// watch calls read at once, then every [MemoryWatchInterval], until ctx is
// done or read fails. When read returns an action, watch runs it, unless ctx
// ended meanwhile, and stops.
func watch(ctx context.Context, logger *slog.Logger, pid int, read func() (func(), error)) {
	ticker := time.NewTicker(MemoryWatchInterval)
	defer ticker.Stop()

	for {
		if ctx.Err() != nil {
			return
		}

		act, err := read()
		if err != nil {
			logger.DebugContext(ctx, fmt.Sprintf("stop watching the memory of process %d: %s", pid, err))
			return
		}

		// ctx may have ended during the read: the work it watched is over,
		// and so is the reason to act.
		if act != nil {
			if ctx.Err() == nil {
				act()
			}
			return
		}

		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// cgroupDir is the cgroup v2 hierarchy of the container: with its own cgroup
// namespace, as Docker and Kubernetes give it, the container's cgroup is at
// its root. Tests point it at a fixture.
var cgroupDir = "/sys/fs/cgroup"

// ContainerMemoryLimit returns the memory the container may use before the
// kernel runs out: the memory.max of its cgroup, plus the swap it may use, its
// memory.swap.max bounded by the swap the host has. It reports false when
// memory.max sets no limit, as under cgroup v1, with a cgroup namespace shared
// with the host, or off Linux.
func ContainerMemoryLimit() (uint64, bool) {
	limit, ok := ContainerMemoryMax()
	if !ok {
		return 0, false
	}

	swap, ok := cgroupValue("memory.swap.max")
	if !ok {
		// No swap accounting, or "max": the host's swap bounds it.
		swap = math.MaxUint64
	}

	return limit + min(swap, hostSwap()), true
}

// ContainerMemoryMax returns the memory the container may use without its swap:
// the memory.max of its cgroup. Size a cache or a pool with it, as swap is no
// place to work in. It reports false in the cases [ContainerMemoryLimit] does.
func ContainerMemoryMax() (uint64, bool) {
	limit, ok := cgroupValue("memory.max")

	return limit, ok && limit > 0
}

// ContainerCpuLimit returns how many CPUs the container may use, such as 0.5:
// the quota of the cpu.max of its cgroup over its period. It reports false
// when cpu.max sets no quota, as under cgroup v1 or off Linux.
func ContainerCpuLimit() (float64, bool) {
	content, err := os.ReadFile(filepath.Join(cgroupDir, "cpu.max"))
	if err != nil {
		return 0, false
	}

	// The value reads "200000 100000", or "max 100000" without a quota.
	fields := bytes.Fields(content)
	if len(fields) != 2 {
		return 0, false
	}

	quota, err := strconv.ParseUint(string(fields[0]), 10, 64)
	if err != nil || quota == 0 {
		return 0, false
	}

	period, err := strconv.ParseUint(string(fields[1]), 10, 64)
	if err != nil || period == 0 {
		return 0, false
	}

	return float64(quota) / float64(period), true
}

// cgroupValue reads a cgroup file that holds a single number of bytes. It
// reports false when the file is missing or holds "max".
func cgroupValue(name string) (uint64, bool) {
	content, err := os.ReadFile(filepath.Join(cgroupDir, name))
	if err != nil {
		return 0, false
	}

	value, err := strconv.ParseUint(string(bytes.TrimSpace(content)), 10, 64)
	if err != nil {
		return 0, false
	}

	return value, true
}

// hostSwap returns the swap of the host, in bytes: the SwapTotal of
// /proc/meminfo, which a container reads as the host's. It returns 0 when it
// cannot be read.
func hostSwap() uint64 {
	meminfo, err := os.ReadFile(filepath.Join(procDir, "meminfo"))
	if err != nil {
		return 0
	}

	for line := range bytes.Lines(meminfo) {
		value, found := bytes.CutPrefix(line, []byte("SwapTotal:"))
		if !found {
			continue
		}

		// The value reads "  123456 kB".
		fields := bytes.Fields(value)
		if len(fields) != 2 || string(fields[1]) != "kB" {
			return 0
		}

		kb, err := strconv.ParseUint(string(fields[0]), 10, 64)
		if err != nil {
			return 0
		}

		return kb * 1024
	}

	return 0
}

// ContainerHeadroom returns how close to limit the container's memory may come
// before [WatchContainerMemory] acts: a 24th of it, at least 128 MiB, what a
// conversion may allocate between two reads, and at most 512 MiB.
func ContainerHeadroom(limit uint64) uint64 {
	return min(max(limit/24, 128<<20), 512<<20)
}

// ContainerMemoryUsed returns the anonymous memory of the container and the
// memory it cannot reclaim: its anonymous and shared memory, from the
// memory.stat of its cgroup, plus what it swapped out, its memory.swap.current.
// Shared memory holds the files of a tmpfs, such as a /tmp in memory. The page
// cache, which the kernel reclaims before it runs out, is left out.
func ContainerMemoryUsed() (anon, used uint64, err error) {
	stat, err := os.ReadFile(filepath.Join(cgroupDir, "memory.stat"))
	if err != nil {
		return 0, 0, fmt.Errorf("read the container's memory.stat: %w", err)
	}

	var shmem uint64
	var found int
	for line := range bytes.Lines(stat) {
		key, value, ok := bytes.Cut(bytes.TrimSpace(line), []byte(" "))
		if !ok {
			continue
		}

		var dst *uint64
		switch string(key) {
		case "anon":
			dst = &anon
		case "shmem":
			dst = &shmem
		default:
			continue
		}

		*dst, err = strconv.ParseUint(string(value), 10, 64)
		if err != nil {
			return 0, 0, fmt.Errorf("read the container's memory.stat: %s: %w", key, err)
		}
		found++
	}

	if found != 2 {
		return 0, 0, errors.New("read the container's memory.stat: no anon or shmem")
	}

	// No swap accounting means no swap.
	swapped, _ := cgroupValue("memory.swap.current")

	return anon, anon + shmem + swapped, nil
}

// ContainerOOMEvents returns how many times the container ran out of memory:
// the oom counter of the memory.events of its cgroup, which counts its
// processes and its children cgroups. It goes up when an allocation fails as
// well as when the kernel kills a process. It reports false when the counter
// cannot be read, as under cgroup v1 or off Linux.
func ContainerOOMEvents() (uint64, bool) {
	events, err := os.ReadFile(filepath.Join(cgroupDir, "memory.events"))
	if err != nil {
		return 0, false
	}

	for line := range bytes.Lines(events) {
		value, found := bytes.CutPrefix(bytes.TrimSpace(line), []byte("oom "))
		if !found {
			continue
		}

		n, err := strconv.ParseUint(string(value), 10, 64)
		if err != nil {
			return 0, false
		}

		return n, true
	}

	return 0, false
}

// FormatMemory writes n bytes in mebibytes, as an operator reads a memory
// limit, such as "900 MiB".
func FormatMemory(n uint64) string {
	return fmt.Sprintf("%.0f MiB", float64(n)/(1<<20))
}
