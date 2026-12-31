package chromium

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/chromedp/cdproto/fetch"
	"github.com/chromedp/cdproto/network"
	"github.com/chromedp/cdproto/target"
	"github.com/chromedp/chromedp"
	"github.com/dlclark/regexp2/v2"

	"github.com/gotenberg/gotenberg/v9/pkg/gotenberg"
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

	t.Run("no worker runs once blocked", func(t *testing.T) {
		sessions := &tabSessions{page: ended}
		if !sessions.addWorker(ended) {
			t.Fatal("expected a worker to run before the tab closes")
		}

		sessions.block(context.Background(), logger)

		if sessions.addWorker(ended) {
			t.Error("expected no worker to run once the tab closes")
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
				// As in a conversion: with the DOM domain on, chromedp asks a
				// page that loops for its document, and holds the conversion
				// until the tab's own deadline.
				disableUnusedDomains(false),
				chromedp.Navigate(url),
				chromedp.ActionFunc(func(ctx context.Context) error {
					<-ctx.Done()
					return ctx.Err()
				}),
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

// TestChromiumBrowser_live_filteredUntilTheEnd converts pages whose iframes and
// workers send requests the policy refuses, and go away or run until the tab
// closes. None may reach the server: with a proxy of the operator, no pinning
// proxy sees them.
func TestChromiumBrowser_live_filteredUntilTheEnd(t *testing.T) {
	const send = `for (let i = 0; i < 5; i++) fetch("{server}/refused", {mode: "no-cors", keepalive: i % 2 == 0}).catch(() => {});`

	var refused atomic.Int64
	mux := http.NewServeMux()
	mux.HandleFunc("/refused", func(http.ResponseWriter, *http.Request) { refused.Add(1) })
	mux.HandleFunc("/frame", func(w http.ResponseWriter, r *http.Request) {
		if header := r.URL.Query().Get("header"); header != "" {
			w.Header().Set(header, r.URL.Query().Get("value"))
		}
		_, _ = fmt.Fprintf(w, `<script>%s;parent.postMessage(name, "*")</script>`, strings.ReplaceAll(send, "{server}", "http://"+r.Host))
	})
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)

	// Ten iframes the page removes as soon as their requests are on their way.
	removed := func(source string) string {
		return `<body><script>
const send = '<script>` + strings.ReplaceAll(send, `"`, `\"`) + `;parent.postMessage(name, "*")</' + 'script>';
let left = 10;
addEventListener("message", (e) => {
  document.getElementsByName(e.data)[0].remove();
  if (--left == 0) document.title = "done";
});
for (let i = 0; i < 10; i++) {
  const frame = document.createElement("iframe");
  frame.name = "frame" + i;
  frame.src = ` + source + `;
  document.body.append(frame);
}
</script></body>`
	}

	for _, tc := range []struct {
		scenario string
		page     string
	}{
		{scenario: "web page", page: removed(`"{server}/frame"`)},
		{scenario: "web page with Origin-Agent-Cluster", page: removed(`"{server}/frame?header=Origin-Agent-Cluster&value=?1"`)},
		{scenario: "web page with Document-Isolation-Policy", page: removed(`"{server}/frame?header=Document-Isolation-Policy&value=isolate-and-credentialless"`)},
		{scenario: "blob page", page: removed(`URL.createObjectURL(new Blob([send], {type: "text/html"}))`)},
		{scenario: "timer", page: `<script>
setInterval(() => fetch("{server}/refused", {mode: "no-cors"}).catch(() => {}), 2);
document.title = "done";
</script>`},
		{scenario: "worker", page: `<script>
const worker = new Worker(URL.createObjectURL(new Blob(['setInterval(() => fetch("{server}/refused", {mode: "no-cors"}).catch(() => {}), 2);postMessage(1)'])));
worker.onmessage = () => { document.title = "done" };
</script>`},
	} {
		t.Run(tc.scenario, func(t *testing.T) {
			b := startLiveBrowser(t, browserArguments{
				proxyServer: server.URL,
				outbound:    gotenberg.OutboundPolicy{DenyList: []*regexp2.Regexp{regexp2.MustCompile("/refused$")}},
			})
			logger := slog.New(slog.DiscardHandler)
			refused.Store(0)

			root, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatalf("resolve temporary directory: %v", err)
			}
			path := filepath.Join(root, "index.html")
			err = os.WriteFile(path, []byte(strings.ReplaceAll(tc.page, "{server}", server.URL)), 0o600)
			if err != nil {
				t.Fatalf("write page: %v", err)
			}

			options := DefaultOptions()
			options.AllowedFilePrefixes = []string{root}

			// One conversion may pass by chance.
			for range 20 {
				ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
				err = b.do(ctx, logger, "file://"+path, options, newNetworkAggregate(), chromedp.Tasks{
					enableNetwork(),
					fetch.Enable(),
					pauseChildrenActionFunc(logger),
					chromedp.Navigate("file://" + path),
					chromedp.Poll(`document.title == "done"`, nil),
				})
				cancel()
				if err != nil {
					t.Fatalf("do: %v", err)
				}
			}

			// What Chromium sent is on its way.
			time.Sleep(200 * time.Millisecond)
			if got := refused.Load(); got != 0 {
				t.Errorf("expected no refused request to reach the server, got %d", got)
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
