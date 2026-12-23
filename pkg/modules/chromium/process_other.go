//go:build !linux

package chromium

import "os/exec"

// setParentDeathSignal does nothing: only Linux has a parent death signal.
func setParentDeathSignal(_ *exec.Cmd) {}

// disableCoreDumps does nothing: only Linux sets the limits of another process.
func disableCoreDumps(_ int) error { return nil }
