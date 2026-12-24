package chromium

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/chromedp/cdproto/fetch"
	"github.com/chromedp/cdproto/network"
	"github.com/chromedp/cdproto/target"
	"github.com/chromedp/chromedp"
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

// TestChromiumBrowser_live_stuckPage converts pages that never finish, and
// checks that each gives its slot back when the request times out, not once
// block has waited tabBlockTimeout for it.
func TestChromiumBrowser_live_stuckPage(t *testing.T) {
	b := startLiveBrowser(t, browserArguments{})
	logger := slog.New(slog.DiscardHandler)

	server := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		<-r.Context().Done()
	}))
	t.Cleanup(server.Close)
	t.Cleanup(server.CloseClientConnections)

	for _, tc := range []struct {
		scenario string
		page     string
	}{
		{scenario: "loop", page: `<script>while(true){}</script>`},
		{scenario: "a loop after each loop", page: `<script>setInterval(()=>{while(true){}},0)</script>`},
		{scenario: "a loop as the page closes", page: `<script>addEventListener("pagehide",()=>{while(true){}});while(true){}</script>`},
		{scenario: "a server that never answers", page: ""},
		{scenario: "a redirect to a server that never answers", page: `<script>location.href="{server}"</script>`},
		{scenario: "a loop after such a redirect", page: `<script>location.href="{server}";setTimeout(()=>{while(true){}},200)</script>`},
		{scenario: "an iframe that never loads", page: `<iframe src="{server}"></iframe>`},
		{scenario: "a loop next to such an iframe", page: `<iframe src="{server}"></iframe><script>setTimeout(()=>{while(true){}},200)</script>`},
		{scenario: "an image that never loads", page: `<img src="{server}">`},
	} {
		t.Run(tc.scenario, func(t *testing.T) {
			root, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatalf("resolve temporary directory: %v", err)
			}
			path := filepath.Join(root, "index.html")
			err = os.WriteFile(path, []byte(strings.ReplaceAll(tc.page, "{server}", server.URL)), 0o600)
			if err != nil {
				t.Fatalf("write page: %v", err)
			}
			url := "file://" + path
			if tc.page == "" {
				url = server.URL
			}

			options := DefaultOptions()
			options.AllowedFilePrefixes = []string{root}

			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			deadline, _ := ctx.Deadline()

			err = b.do(ctx, logger, url, options, newNetworkAggregate(), chromedp.Tasks{
				network.Enable(),
				fetch.Enable(),
				chromedp.Navigate(url),
				chromedp.WaitVisible("#never"),
			})
			late := time.Since(deadline)

			if !errors.Is(err, context.DeadlineExceeded) {
				t.Errorf("expected the deadline to end the conversion, got: %v", err)
			}
			if late >= tabBlockTimeout {
				t.Errorf("expected the tab to close within %s of the deadline, took %s", tabBlockTimeout, late)
			}
		})
	}
}

// TestChromiumBrowser_live_deadlineWhileOpening checks that a request that
// times out while its tab opens reports the timeout, whatever step it reached.
func TestChromiumBrowser_live_deadlineWhileOpening(t *testing.T) {
	b := startLiveBrowser(t, browserArguments{})
	logger := slog.New(slog.DiscardHandler)

	for timeout := time.Duration(0); timeout < 30*time.Millisecond; timeout += 100 * time.Microsecond {
		ctx, cancel := context.WithTimeout(context.Background(), timeout)
		err := b.do(ctx, logger, "about:blank", DefaultOptions(), newNetworkAggregate(), chromedp.Tasks{
			chromedp.WaitVisible("#never"),
		})
		cancel()

		if !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("expected the deadline of %s to end the conversion, got: %v", timeout, err)
		}
	}
}

func TestTabSessions_kill(t *testing.T) {
	logger := slog.New(slog.DiscardHandler)
	ended, cancel := context.WithCancel(context.Background())
	cancel()

	// Without a browser, any command would panic.
	t.Run("leaves a shared browser context alone", func(t *testing.T) {
		sessions := &tabSessions{page: context.Background(), sharedContext: true}
		if sessions.kill(context.Background(), context.Background(), logger) {
			t.Error("expected no kill")
		}
	})

	t.Run("gives up with its patience", func(t *testing.T) {
		sessions := &tabSessions{page: context.Background()}
		if sessions.kill(context.Background(), ended, logger) {
			t.Error("expected no kill")
		}
	})
}

func TestChromiumBrowser_removeCrashDumps(t *testing.T) {
	b := &chromiumBrowser{userProfileDirPath: t.TempDir()}
	pending := filepath.Join(crashDumpsDirPath(b.userProfileDirPath), "pending")
	err := os.MkdirAll(pending, 0o700)
	if err != nil {
		t.Fatalf("create crash dumps directory: %v", err)
	}
	for _, name := range []string{"a.dmp", "b.dmp", "settings.dat"} {
		err = os.WriteFile(filepath.Join(pending, name), nil, 0o600)
		if err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
	}

	b.removeCrashDumps(slog.New(slog.DiscardHandler))

	entries, err := os.ReadDir(pending)
	if err != nil {
		t.Fatalf("read crash dumps directory: %v", err)
	}
	if len(entries) != 1 || entries[0].Name() != "settings.dat" {
		t.Errorf("expected only the dumps to go, got %v", entries)
	}
}
