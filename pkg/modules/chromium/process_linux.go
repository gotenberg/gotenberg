//go:build linux

package chromium

import (
	"fmt"
	"os"
	"os/exec"
	"syscall"

	"golang.org/x/sys/unix"
)

// setParentDeathSignal makes the kernel kill Chromium when Gotenberg dies, as
// chromedp's exec allocator does. AWS Lambda does not support it.
func setParentDeathSignal(cmd *exec.Cmd) {
	if _, ok := os.LookupEnv("LAMBDA_TASK_ROOT"); ok {
		return
	}

	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = new(syscall.SysProcAttr)
	}
	cmd.SysProcAttr.Pdeathsig = syscall.SIGKILL
}

// disableCoreDumps keeps the process pid, and those it starts from now on, from
// dumping their memory: [tabSessions.kill] ends renderers with a crash, and a
// process ends only once its dump is written.
func disableCoreDumps(pid int) error {
	var current unix.Rlimit
	err := unix.Prlimit(pid, unix.RLIMIT_CORE, nil, &current)
	if err != nil {
		return fmt.Errorf("read the core dump limit of Chromium: %w", err)
	}

	// Linux ignores the limit when the host pipes its core dumps to a program,
	// as Ubuntu does, except for a limit of 1, which stops them. No file is
	// written under that limit either, see core(5) and fs/coredump.c.
	limit := min(1, current.Max)
	err = unix.Prlimit(pid, unix.RLIMIT_CORE, &unix.Rlimit{Cur: limit, Max: limit}, nil)
	if err != nil {
		return fmt.Errorf("disable the core dumps of Chromium: %w", err)
	}

	return nil
}
