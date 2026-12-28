package gotenberg

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"log/slog"
	"os/exec"
	"strings"
	"syscall"
	"time"
)

// Cmd wraps an [exec.Cmd].
type Cmd struct {
	logger  *slog.Logger
	process *exec.Cmd
}

// Command creates a [Cmd] without a context. It configures the internal
// [exec.Cmd] of [Cmd] so that we may kill its unix process and all its
// children without creating orphans.
//
// See https://medium.com/@felixge/killing-a-child-process-and-all-of-its-children-in-go-54079af94773.
func Command(logger *slog.Logger, binPath string, args ...string) *Cmd {
	cmd := exec.Command(binPath, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}

	return &Cmd{
		logger:  logger.With(slog.String("logger", strings.ReplaceAll(binPath, "/", ""))),
		process: cmd,
	}
}

// SetEnv replaces the environment variables passed to the underlying
// process. When SetEnv is not called, the process inherits the parent's
// environment.
func (cmd *Cmd) SetEnv(env []string) {
	cmd.process.Env = env
}

// Start starts the command but does not wait for its completion.
func (cmd *Cmd) Start() error {
	err := cmd.pipeOutput()
	if err != nil {
		cmd.closePipes(err)

		return fmt.Errorf("pipe unix process output: %w", err)
	}

	cmd.logger.DebugContext(context.Background(), fmt.Sprintf("start unix process: %s", strings.Join(cmd.process.Args, " ")))

	err = cmd.process.Start()
	if err != nil {
		return fmt.Errorf("start unix process: %w", err)
	}

	return nil
}

// StartWithPipes starts the unix process and returns its standard input and
// output, for a process that speaks a protocol over them. Its standard error
// is logged at debug level. Call Wait so that the process does not leak a
// zombie.
func (cmd *Cmd) StartWithPipes() (io.WriteCloser, io.ReadCloser, error) {
	stdin, err := cmd.process.StdinPipe()
	if err != nil {
		cmd.closePipes(err)

		return nil, nil, fmt.Errorf("pipe unix process stdin: %w", err)
	}

	stdout, err := cmd.process.StdoutPipe()
	if err != nil {
		cmd.closePipes(err)

		return nil, nil, fmt.Errorf("pipe unix process stdout: %w", err)
	}

	if cmd.logger.Enabled(context.Background(), slog.LevelDebug) {
		stderr, err := cmd.process.StderrPipe()
		if err != nil {
			cmd.closePipes(err)

			return nil, nil, fmt.Errorf("pipe unix process stderr: %w", err)
		}

		go logCommandOutput(cmd.logger.With(slog.String("logger", "stderr")), stderr)
	}

	cmd.logger.DebugContext(context.Background(), fmt.Sprintf("start unix process: %s", strings.Join(cmd.process.Args, " ")))

	err = cmd.process.Start()
	if err != nil {
		return nil, nil, fmt.Errorf("start unix process: %w", err)
	}

	return stdin, stdout, nil
}

// closePipes closes the pipes made for a process that err keeps from starting.
// The machine is likely out of file descriptors then, and these would stay
// open until the garbage collection.
//
// [exec.Cmd] closes its pipes, the ends of the process included, when its
// Start fails. With an error set, Start fails and runs nothing.
func (cmd *Cmd) closePipes(err error) {
	cmd.process.Err = err
	_ = cmd.process.Start()
}

// Wait waits for the command to complete. It should be called when using the
// Start method so that the command does not leak zombies.
func (cmd *Cmd) Wait() error {
	err := cmd.process.Wait()
	if err != nil {
		return fmt.Errorf("wait for unix process: %w", err)
	}

	return nil
}

// pipeOutput creates logs entries according to the process stdout and stderr.
// It does nothing if the logging level is not debug.
func (cmd *Cmd) pipeOutput() error {
	if !cmd.logger.Enabled(context.Background(), slog.LevelDebug) {
		return nil
	}

	stdout, err := cmd.process.StdoutPipe()
	if err != nil {
		return fmt.Errorf("pipe unix process stdout: %w", err)
	}

	stderr, err := cmd.process.StderrPipe()
	if err != nil {
		return fmt.Errorf("unix process sdterr: %w", err)
	}

	go logCommandOutput(cmd.logger.With(slog.String("logger", "stdout")), stdout)
	go logCommandOutput(cmd.logger.With(slog.String("logger", "stderr")), stderr)

	return nil
}

// killDescendantsTimeout is how long [Cmd.KillDescendants] goes on with
// processes that do not die or that start others.
const killDescendantsTimeout = time.Second

// KillDescendants kills what the process started and still runs, but not the
// process itself, and returns how many processes it found. It finds those that
// left the process group too, but one whose parent ended only when the process
// adopts its orphans (PR_SET_CHILD_SUBREAPER), as lok does. It finds none off
// Linux.
func (cmd *Cmd) KillDescendants() int {
	pid := cmd.Pid()
	if pid <= 0 {
		return 0
	}

	killed := make(map[int]bool)
	deadline := time.Now().Add(killDescendantsTimeout)
	for {
		pids, err := descendants(pid)
		if err != nil || len(pids) == 0 {
			return len(killed)
		}

		for _, descendant := range pids {
			killed[descendant] = true
			// A failure shows in the next list.
			_ = syscall.Kill(descendant, syscall.SIGKILL)
		}

		if time.Now().After(deadline) {
			cmd.logger.ErrorContext(context.Background(), fmt.Sprintf("%d process(es) still running after being killed", len(pids)))
			return len(killed)
		}

		time.Sleep(time.Millisecond)
	}
}

// Kill kills the unix process and all its children without creating orphans,
// those that left its process group included ([Cmd.KillDescendants]). It does
// nothing if the process has not started.
//
// See https://medium.com/@felixge/killing-a-child-process-and-all-of-its-children-in-go-54079af94773.
func (cmd *Cmd) Kill() error {
	if cmd.process == nil || cmd.process.Process == nil || cmd.process.Process.Pid <= 0 {
		return nil
	}

	// Stopped, the process starts no other while its descendants are killed.
	err := syscall.Kill(-cmd.process.Process.Pid, syscall.SIGSTOP)
	if err == nil {
		cmd.KillDescendants()
	}

	err = syscall.Kill(-cmd.process.Process.Pid, syscall.SIGKILL)
	if err == nil {
		cmd.logger.DebugContext(context.Background(), "unix process killed")
		return nil
	}

	// If the process does not exist anymore, the error is irrelevant.
	if strings.Contains(err.Error(), "no such process") {
		cmd.logger.DebugContext(context.Background(), "unix process already killed")
		return nil
	}

	return fmt.Errorf("kill unix process: %w", err)
}

// Pid returns the process ID of the started process, 0 before it starts.
func (cmd *Cmd) Pid() int {
	if cmd.process == nil || cmd.process.Process == nil {
		return 0
	}

	return cmd.process.Process.Pid
}

// logCommandOutput creates log entries from the lines of a process output.
func logCommandOutput(logger *slog.Logger, reader io.ReadCloser) {
	r := bufio.NewReader(reader)
	defer func(reader io.ReadCloser) {
		err := reader.Close()
		if err != nil && !strings.Contains(err.Error(), "file already closed") {
			logger.ErrorContext(context.Background(), fmt.Sprintf("close reader: %s", err))
		}
	}(reader)

	for {
		line, _, err := r.ReadLine()
		if err != nil {
			if err != io.EOF && !strings.Contains(err.Error(), "file already closed") {
				logger.ErrorContext(context.Background(), fmt.Sprintf("pipe unix process output error: %s", err))
			}

			break
		}

		if len(line) != 0 {
			logger.DebugContext(context.Background(), string(line))
		}
	}
}
