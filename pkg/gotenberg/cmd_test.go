package gotenberg

import (
	"context"
	"log/slog"
	"path/filepath"
	"testing"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
)

// debugDiscardHandler enables debug logs without formatting timestamps in
// time.Local, which would freeze time.Local before TestBuildDebug sets TZ=UTC.
type debugDiscardHandler struct{}

func (debugDiscardHandler) Enabled(context.Context, slog.Level) bool  { return true }
func (debugDiscardHandler) Handle(context.Context, slog.Record) error { return nil }
func (h debugDiscardHandler) WithAttrs([]slog.Attr) slog.Handler      { return h }
func (h debugDiscardHandler) WithGroup(string) slog.Handler           { return h }

func TestCmd_KillUnstarted(t *testing.T) {
	missingBin := filepath.Join(t.TempDir(), "missing-binary")
	discardLogger := slog.New(slog.DiscardHandler)
	debugLogger := slog.New(debugDiscardHandler{})

	for _, tc := range []struct {
		name  string
		setup func(t *testing.T) *Cmd
	}{
		{
			name: "zero value",
			setup: func(*testing.T) *Cmd {
				return &Cmd{}
			},
		},
		{
			name: "before start",
			setup: func(*testing.T) *Cmd {
				return Command(discardLogger, missingBin)
			},
		},
		{
			name: "after failed Start",
			setup: func(t *testing.T) *Cmd {
				cmd := Command(discardLogger, missingBin)
				if err := cmd.Start(); err == nil {
					t.Fatal("expected Start to fail for missing binary")
				}
				return cmd
			},
		},
		{
			name: "after failed StartWithPipes",
			setup: func(t *testing.T) *Cmd {
				cmd := Command(debugLogger, missingBin)
				if _, _, err := cmd.StartWithPipes(); err == nil {
					t.Fatal("expected StartWithPipes to fail for missing binary")
				}
				return cmd
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cmd := tc.setup(t)
			if err := cmd.Kill(); err != nil {
				t.Fatalf("Kill() = %v, want nil", err)
			}
		})
	}
}

func newTestSpanRecorder(t *testing.T) *tracetest.SpanRecorder {
	t.Helper()
	recorder := tracetest.NewSpanRecorder()
	provider := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder))
	previous := otel.GetTracerProvider()
	otel.SetTracerProvider(provider)
	t.Cleanup(func() { otel.SetTracerProvider(previous) })
	return recorder
}

func findSpan(recorder *tracetest.SpanRecorder, name string) sdktrace.ReadOnlySpan {
	for _, s := range recorder.Ended() {
		if s.Name() == name {
			return s
		}
	}
	return nil
}

func spanAttr(span sdktrace.ReadOnlySpan, key string) (attribute.Value, bool) {
	for _, kv := range span.Attributes() {
		if string(kv.Key) == key {
			return kv.Value, true
		}
	}
	return attribute.Value{}, false
}
