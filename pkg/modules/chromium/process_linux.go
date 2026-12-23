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
// leaving a core file behind: [tabSessions.kill] ends renderers with a crash.
func disableCoreDumps(pid int) error {
	err := unix.Prlimit(pid, unix.RLIMIT_CORE, &unix.Rlimit{}, nil)
	if err != nil {
		return fmt.Errorf("disable the core dumps of Chromium: %w", err)
	}

	return nil
}
