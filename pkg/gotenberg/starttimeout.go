package gotenberg

import (
	"fmt"
	"time"
)

// StartTimeoutError is the error of an engine that did not start within its
// time limit. The caller of a start bounded by a request must not return it
// when the request ended first.
type StartTimeoutError struct {
	// Engine is the engine, as its flags start: chromium or libreoffice.
	Engine string

	// Limit is how long the engine had to start.
	Limit time.Duration

	// Err is what the start was waiting for.
	Err error
}

// Error implements the error interface.
func (e *StartTimeoutError) Error() string {
	return fmt.Sprintf("%s; %s: %v", e.Reason(), e.Remedy(), e.Err)
}

// Unwrap returns what the start was waiting for.
func (e *StartTimeoutError) Unwrap() error {
	return e.Err
}

// Reason tells which engine did not start, and within how long.
func (e *StartTimeoutError) Reason() string {
	return fmt.Sprintf("%s did not start within %s", engineName(e.Engine), e.Limit)
}

// Remedy tells what the operator may do about it.
func (e *StartTimeoutError) Remedy() string {
	return fmt.Sprintf("raise %s, or give the container more CPU", FlagAndEnvVar(e.Engine+"-start-timeout"))
}

// engineName returns how a message names an engine, given as its flags start.
func engineName(engine string) string {
	switch engine {
	case "chromium":
		return "Chromium"
	case "libreoffice":
		return "LibreOffice"
	default:
		return engine
	}
}
