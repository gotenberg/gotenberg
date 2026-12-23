package chromium

import (
	"context"
	"log/slog"
	"testing"
	"time"

	"github.com/chromedp/cdproto/target"
)

func TestIsFrame(t *testing.T) {
	for _, tc := range []struct {
		scenario string
		event    *target.EventAttachedToTarget
		expect   bool
	}{
		{
			scenario: "iframe",
			event:    &target.EventAttachedToTarget{TargetInfo: &target.Info{Type: "iframe"}},
			expect:   true,
		},
		{
			scenario: "worker",
			event:    &target.EventAttachedToTarget{TargetInfo: &target.Info{Type: "worker"}},
		},
		{
			scenario: "no target info",
			event:    &target.EventAttachedToTarget{},
		},
	} {
		t.Run(tc.scenario, func(t *testing.T) {
			if actual := isFrame(tc.event); actual != tc.expect {
				t.Errorf("expected %t but got %t", tc.expect, actual)
			}
		})
	}
}

func TestTabSessions_block(t *testing.T) {
	ended, cancel := context.WithCancel(context.Background())
	cancel()
	logger := slog.New(slog.DiscardHandler)

	t.Run("no iframe runs once blocked", func(t *testing.T) {
		sessions := &tabSessions{page: ended}
		if !sessions.add(ended) {
			t.Fatal("expected an iframe to run before the tab closes")
		}

		sessions.block(context.Background(), logger)

		if sessions.add(ended) {
			t.Error("expected no iframe to run once the tab closes")
		}
	})

	t.Run("waits for the paused requests", func(t *testing.T) {
		sessions := &tabSessions{page: ended}
		sessions.paused.Add(1)
		answered := make(chan struct{})
		time.AfterFunc(20*time.Millisecond, func() {
			close(answered)
			sessions.paused.Add(-1)
		})

		sessions.block(context.Background(), logger)

		select {
		case <-answered:
		default:
			t.Error("expected block to wait for the paused request")
		}
	})

	t.Run("gives up with its context", func(t *testing.T) {
		sessions := &tabSessions{page: ended}
		sessions.paused.Add(1)

		sessions.block(ended, logger)
	})
}
