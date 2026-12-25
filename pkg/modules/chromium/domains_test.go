package chromium

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/chromedp/cdproto/fetch"
	"github.com/chromedp/cdproto/network"
	"github.com/chromedp/chromedp"
)

// livePage writes page as the index.html of a request, and returns the options
// of its conversion, and its URL.
func livePage(t *testing.T, page string) (PdfOptions, string) {
	t.Helper()

	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatalf("resolve temporary directory: %v", err)
	}

	path := filepath.Join(root, "index.html")
	err = os.WriteFile(path, []byte(page), 0o600)
	if err != nil {
		t.Fatalf("write page: %v", err)
	}

	options := DefaultPdfOptions()
	options.AllowedFilePrefixes = []string{root}
	options.LocalPage = "file://" + path

	return options, options.LocalPage
}

// TestChromiumBrowser_live_chattyPage converts pages that send more events
// while they load than chromedp queues, 4096. Each converts, and leaves Chromium
// to the next one.
func TestChromiumBrowser_live_chattyPage(t *testing.T) {
	b := startLiveBrowser(t, browserArguments{})
	logger := slog.New(slog.DiscardHandler)

	const chatter = `<script>for (let i = 0; i < 10000; i++) console.log("message " + i)</script>`

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte(chatter))
	}))
	t.Cleanup(server.Close)

	for _, tc := range []struct {
		scenario string
		page     string
		options  func(options *PdfOptions)
		wantErr  error
	}{
		{scenario: "console messages", page: chatter},
		{
			scenario: "console messages and waitForSelector",
			page:     `<p id="late" hidden>x</p>` + chatter + `<script>setTimeout(() => { document.getElementById("late").hidden = false }, 200)</script>`,
			options:  func(options *PdfOptions) { options.WaitForSelector = "#late" },
		},
		{
			scenario: "console messages and failOnConsoleExceptions",
			page:     chatter,
			options:  func(options *PdfOptions) { options.FailOnConsoleExceptions = true },
		},
		{
			scenario: "console messages and failOnConsoleMessageTypes",
			page:     chatter,
			options:  func(options *PdfOptions) { options.FailOnConsoleMessageTypes = []string{"log"} },
			wantErr:  ErrConsoleMessages,
		},
		{
			scenario: "exceptions",
			page:     `<script>for (let i = 0; i < 10000; i++) setTimeout(() => { throw new Error("boom " + i) }, 0)</script>`,
		},
		{
			scenario: "console messages of an iframe",
			page:     `<iframe srcdoc='` + chatter + `'></iframe>`,
		},
		{
			scenario: "console messages of an iframe with a process of its own",
			page:     `<iframe src="` + server.URL + `"></iframe>`,
		},
		{
			scenario: "console messages of a worker",
			page:     `<script>new Worker(URL.createObjectURL(new Blob(["for (let i = 0; i < 10000; i++) console.log(i)"])))</script>`,
		},
	} {
		t.Run(tc.scenario, func(t *testing.T) {
			options, url := livePage(t, tc.page)
			if tc.options != nil {
				tc.options(&options)
			}

			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()

			err := b.pdf(ctx, logger, url, filepath.Join(t.TempDir(), "out.pdf"), options, newNetworkAggregate())
			if !errors.Is(err, tc.wantErr) {
				t.Errorf("pdf: got %v, want %v", err, tc.wantErr)
			}
			if !b.Healthy(logger) {
				t.Fatal("expected a healthy browser after the page")
			}
		})
	}
}

// TestChromiumBrowser_live_waitForSelector checks which elements waitForSelector
// waits for: the first one matching must have a box.
func TestChromiumBrowser_live_waitForSelector(t *testing.T) {
	for _, disableJavaScript := range []bool{false, true} {
		t.Run(fmt.Sprintf("JavaScript disabled %t", disableJavaScript), func(t *testing.T) {
			b := startLiveBrowser(t, browserArguments{disableJavaScript: disableJavaScript})
			logger := slog.New(slog.DiscardHandler)

			for _, tc := range []struct {
				scenario string
				page     string
				selector string
				wantErr  error
			}{
				{scenario: "block", page: `<div id="x">x</div>`},
				{scenario: "inline", page: `<span id="x">x</span>`},
				{scenario: "vector shape", page: `<svg><rect id="x" width="10" height="10"/></svg>`},
				{scenario: "transparent", page: `<div id="x" style="opacity:0;visibility:hidden">x</div>`},
				{scenario: "method of the document hidden by an element", page: `<img name="querySelector"><div id="x">x</div>`},
				{scenario: "not displayed", page: `<div id="x" style="display:none">x</div>`, wantErr: ErrWaitTimeout},
				{scenario: "first match not displayed", page: `<div id="x" hidden>x</div><div id="x">x</div>`, wantErr: ErrWaitTimeout},
				{scenario: "no box of its own", page: `<div id="x" style="display:contents">x</div>`, wantErr: ErrWaitTimeout},
				{scenario: "no match", page: `<div>x</div>`, wantErr: ErrWaitTimeout},
				{scenario: "invalid selector", page: `<div id="x">x</div>`, selector: "#a:b", wantErr: ErrInvalidSelectorQuery},
			} {
				t.Run(tc.scenario, func(t *testing.T) {
					options, url := livePage(t, tc.page)
					options.WaitForSelector = "#x"
					if tc.selector != "" {
						options.WaitForSelector = tc.selector
					}

					ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
					defer cancel()

					err := b.pdf(ctx, logger, url, filepath.Join(t.TempDir(), "out.pdf"), options, newNetworkAggregate())
					if !errors.Is(err, tc.wantErr) {
						t.Errorf("got %v, want %v", err, tc.wantErr)
					}
				})
			}
		})
	}
}

// TestChromiumBrowser_live_crashWhileOpening checks that a conversion which
// finds Chromium gone as it opens its tab reports the crash, as one that
// already had its tab does.
func TestChromiumBrowser_live_crashWhileOpening(t *testing.T) {
	for _, sharedBrowserContext := range []bool{false, true} {
		b := startLiveBrowser(t, browserArguments{sharedBrowserContext: sharedBrowserContext})
		logger := slog.New(slog.DiscardHandler)

		err := syscall.Kill(b.pid, syscall.SIGKILL)
		if err != nil {
			t.Fatalf("kill Chromium: %v", err)
		}

		options, url := livePage(t, "<p>x</p>")
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()

		err = b.pdf(ctx, logger, url, filepath.Join(t.TempDir(), "out.pdf"), options, newNetworkAggregate())
		if !errors.Is(err, ErrChromiumCrashed) {
			t.Errorf("shared browser context %t: got %v, want %v", sharedBrowserContext, err, ErrChromiumCrashed)
		}
	}
}

// TestChromiumBrowser_live_enableNetwork checks that the page and its worker
// get what they fetch whole, while Chromium keeps no copy of it.
func TestChromiumBrowser_live_enableNetwork(t *testing.T) {
	b := startLiveBrowser(t, browserArguments{})
	logger := slog.New(slog.DiscardHandler)

	const size = 3 << 20
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/":
			_, _ = w.Write([]byte(`<script>
const load = "fetch('BODY',{method:'POST',body:'x'.repeat(5000)}).then(r=>r.text()).then(t=>t.length)";
const worker = new Worker(URL.createObjectURL(new Blob([load.replace('BODY', location.href + 'worker') + '.then(n=>postMessage(n))'])));
const fromWorker = new Promise(resolve => worker.onmessage = e => resolve(e.data));
Promise.all([eval(load.replace('BODY', 'body')), fromWorker]).then(sizes => document.title = sizes.join());
</script>`))
		default:
			sent, _ := io.ReadAll(r.Body)
			_, _ = w.Write(bytes.Repeat([]byte("a"), size+len(sent)))
		}
	}))
	defer server.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	var (
		title string
		mu    sync.Mutex
		body  network.RequestID
	)
	err := b.do(ctx, logger, server.URL, DefaultOptions(), newNetworkAggregate(), chromedp.Tasks{
		chromedp.ActionFunc(func(ctx context.Context) error {
			chromedp.ListenTarget(ctx, func(ev any) {
				if e, ok := ev.(*network.EventResponseReceived); ok && strings.HasSuffix(e.Response.URL, "/body") {
					mu.Lock()
					defer mu.Unlock()
					body = e.RequestID
				}
			})
			return nil
		}),
		enableNetwork(),
		fetch.Enable(),
		pauseChildrenActionFunc(logger),
		chromedp.Navigate(server.URL),
		chromedp.Poll("document.title.length > 0", nil),
		chromedp.Title(&title),
		chromedp.ActionFunc(func(ctx context.Context) error {
			mu.Lock()
			defer mu.Unlock()
			kept, err := network.GetResponseBody(body).Do(ctx)
			if err == nil {
				t.Errorf("expected Chromium to keep no body, got %d bytes", len(kept))
			}
			return nil
		}),
	})
	if err != nil {
		t.Fatalf("do: %v", err)
	}
	if want := fmt.Sprintf("%d,%[1]d", size+5000); title != want {
		t.Errorf("the page and its worker read %q bytes, want %q", title, want)
	}
}
