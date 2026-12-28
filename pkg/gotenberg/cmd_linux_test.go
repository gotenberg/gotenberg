package gotenberg

import (
	"log/slog"
	"os"
	"os/exec"
	"strconv"
	"testing"
	"time"
)

// startWithDescendants starts a process with a child in its process group and
// another in a session of its own, and returns it once both run.
func startWithDescendants(t *testing.T) *Cmd {
	t.Helper()

	_, err := exec.LookPath("setsid")
	if err != nil {
		t.Skip("setsid is missing")
	}

	cmd := Command(slog.New(slog.DiscardHandler), "sh", "-c", "sleep 60 & setsid sleep 60 & wait; exec sleep 60")
	err = cmd.Start()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = cmd.Kill()
		_ = cmd.Wait()
	})

	deadline := time.Now().Add(5 * time.Second)
	for {
		pids, err := descendants(cmd.Pid())
		if err != nil {
			t.Fatal(err)
		}

		sleeping := 0
		for _, pid := range pids {
			name, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/comm")
			if err == nil && string(name) == "sleep\n" {
				sleeping++
			}
		}
		if sleeping == 2 {
			return cmd
		}

		if time.Now().After(deadline) {
			t.Fatalf("%d descendants after 5 s, want 2", len(pids))
		}
		time.Sleep(time.Millisecond)
	}
}

func TestCmd_KillDescendants(t *testing.T) {
	cmd := startWithDescendants(t)

	if got := cmd.KillDescendants(); got != 2 {
		t.Errorf("KillDescendants() = %d, want 2", got)
	}

	if _, _, err := processStat(cmd.Pid()); err != nil {
		t.Errorf("the process itself is gone: %v", err)
	}
}

func TestCmd_KillReachesOtherSessions(t *testing.T) {
	cmd := startWithDescendants(t)

	pids, err := descendants(cmd.Pid())
	if err != nil {
		t.Fatal(err)
	}

	if err := cmd.Kill(); err != nil {
		t.Fatal(err)
	}

	deadline := time.Now().Add(5 * time.Second)
	for _, pid := range pids {
		for {
			state, _, err := processStat(pid)
			if err != nil || state == "Z" {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("process %d survived the kill", pid)
			}
			time.Sleep(time.Millisecond)
		}
	}
}
