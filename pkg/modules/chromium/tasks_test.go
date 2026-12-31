package chromium

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/chromedp/cdproto"
	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/dom"
	"github.com/chromedp/cdproto/fetch"
	cdprotoio "github.com/chromedp/cdproto/io"
	"github.com/chromedp/cdproto/network"
	"github.com/chromedp/cdproto/page"
	"github.com/chromedp/cdproto/runtime"
	"github.com/chromedp/chromedp"

	"github.com/gotenberg/gotenberg/v9/pkg/gotenberg"
	"github.com/gotenberg/gotenberg/v9/pkg/modules/api"
)

func TestResolvePdfOptions(t *testing.T) {
	for _, tc := range []struct {
		scenario           string
		generateOutline    bool
		generateTaggedIn   bool
		generateTaggedWant bool
	}{
		{
			scenario:           "outline requested forces tagged PDF",
			generateOutline:    true,
			generateTaggedIn:   false,
			generateTaggedWant: true,
		},
		{
			scenario:           "outline requested keeps tagged PDF on",
			generateOutline:    true,
			generateTaggedIn:   true,
			generateTaggedWant: true,
		},
		{
			scenario:           "no outline leaves tagged PDF off",
			generateOutline:    false,
			generateTaggedIn:   false,
			generateTaggedWant: false,
		},
		{
			scenario:           "no outline keeps tagged PDF on",
			generateOutline:    false,
			generateTaggedIn:   true,
			generateTaggedWant: true,
		},
	} {
		t.Run(tc.scenario, func(t *testing.T) {
			options := DefaultPdfOptions()
			options.GenerateDocumentOutline = tc.generateOutline
			options.GenerateTaggedPdf = tc.generateTaggedIn

			got := resolvePdfOptions(options)

			if got.GenerateTaggedPdf != tc.generateTaggedWant {
				t.Errorf("expected GenerateTaggedPdf=%t, got %t", tc.generateTaggedWant, got.GenerateTaggedPdf)
			}
			if got.GenerateDocumentOutline != tc.generateOutline {
				t.Errorf("expected GenerateDocumentOutline=%t, got %t", tc.generateOutline, got.GenerateDocumentOutline)
			}
		})
	}
}

func TestWindowStatusExpression(t *testing.T) {
	for _, tc := range []struct {
		status string
		expect string
	}{
		{status: "", expect: ""},
		{status: "ready", expect: `window.status === "ready"`},
		{status: `x" || alert(1) || "`, expect: `window.status === "x\" || alert(1) || \""`},
	} {
		got := windowStatusExpression(tc.status)
		if got != tc.expect {
			t.Errorf("windowStatusExpression(%q) = %q, want %q", tc.status, got, tc.expect)
		}
	}
}

// TestWaitTimeout pins the error of a wait that the request's time limit
// ends: a [ErrWaitTimeout] naming the form field and the value, rather than a
// context error, while a client that went away keeps the cancellation.
func TestWaitTimeout(t *testing.T) {
	logger := slog.New(slog.DiscardHandler)

	ended := func(cause error) context.Context {
		ctx, cancel := context.WithCancelCause(context.Background())
		cancel(cause)
		return ctx
	}

	for _, tc := range []struct {
		name        string
		wait        func(ctx context.Context) error
		ctx         context.Context
		wantTimeout string
		wantErr     error
	}{
		{
			name:        "expression out of time",
			wait:        waitForExpressionBeforePrintActionFunc(logger, false, "window.ready === true"),
			ctx:         ended(context.DeadlineExceeded),
			wantTimeout: "The expression 'window.ready === true' (waitForExpression) did not become true within the time limit of 30s. Increase it with --api-timeout (API_TIMEOUT), or check the expression.",
		},
		{
			name:        "window status out of time",
			wait:        waitForWindowStatusBeforePrintActionFunc(logger, false, "ready"),
			ctx:         ended(context.DeadlineExceeded),
			wantTimeout: "The window status 'ready' (waitForWindowStatus) was not reached within the time limit of 30s. Increase it with --api-timeout (API_TIMEOUT), or check that the page sets it.",
		},
		{
			name:        "selector out of time",
			wait:        waitForSelectorVisibleBeforePrintActionFunc(logger, "#never"),
			ctx:         ended(context.DeadlineExceeded),
			wantTimeout: "The selector '#never' (waitForSelector) did not become visible within the time limit of 30s. Increase it with --api-timeout (API_TIMEOUT), or check the selector.",
		},
		{
			name:    "expression, client gone",
			wait:    waitForExpressionBeforePrintActionFunc(logger, false, "window.ready === true"),
			ctx:     ended(context.Canceled),
			wantErr: context.Canceled,
		},
		{
			name:    "selector, client gone",
			wait:    waitForSelectorVisibleBeforePrintActionFunc(logger, "#never"),
			ctx:     ended(context.Canceled),
			wantErr: context.Canceled,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.wait(tc.ctx)

			if errors.Is(err, context.DeadlineExceeded) {
				t.Fatalf("err = %v, carries the deadline", err)
			}

			if tc.wantErr != nil {
				if !errors.Is(err, tc.wantErr) || errors.Is(err, ErrWaitTimeout) {
					t.Fatalf("err = %v, want %v and no wait timeout", err, tc.wantErr)
				}
				return
			}

			var timeout *waitTimeoutError
			if !errors.As(err, &timeout) || !errors.Is(err, ErrWaitTimeout) {
				t.Fatalf("err = %v, want a wait timeout", err)
			}

			if got := timeout.message(30 * time.Second); got != tc.wantTimeout {
				t.Errorf("message = %q, want %q", got, tc.wantTimeout)
			}
		})
	}
}

// evaluateExecutor answers each Runtime.evaluate with the next of its answers.
type evaluateExecutor struct {
	answers []func(res *runtime.EvaluateReturns) error
}

func (e *evaluateExecutor) Execute(_ context.Context, method string, _, res any) error {
	if method != runtime.CommandEvaluate || len(e.answers) == 0 {
		return fmt.Errorf("unexpected %s", method)
	}

	answer := e.answers[0]
	e.answers = e.answers[1:]

	return answer(res.(*runtime.EvaluateReturns))
}

// TestWaitForSelector checks what ends the wait: an element with a box, or a
// selector Chromium cannot read. A page that navigates away does not.
func TestWaitForSelector(t *testing.T) {
	visible := func(value string) func(*runtime.EvaluateReturns) error {
		return func(res *runtime.EvaluateReturns) error {
			res.Result = &runtime.RemoteObject{Type: runtime.TypeBoolean, Value: []byte(value)}
			return nil
		}
	}

	for _, tc := range []struct {
		scenario string
		answers  []func(*runtime.EvaluateReturns) error
		wantErr  error
	}{
		{scenario: "visible", answers: []func(*runtime.EvaluateReturns) error{visible("true")}},
		{scenario: "visible later", answers: []func(*runtime.EvaluateReturns) error{visible("false"), visible("true")}},
		{
			scenario: "visible once the page navigated",
			answers: []func(*runtime.EvaluateReturns) error{
				func(*runtime.EvaluateReturns) error {
					return &cdproto.Error{Code: -32000, Message: "Inspected target navigated or closed"}
				},
				visible("true"),
			},
		},
		{
			scenario: "invalid selector",
			answers: []func(*runtime.EvaluateReturns) error{
				func(res *runtime.EvaluateReturns) error {
					res.Result = &runtime.RemoteObject{Type: runtime.TypeObject}
					res.ExceptionDetails = &runtime.ExceptionDetails{Text: "Uncaught"}
					return nil
				},
			},
			wantErr: ErrInvalidSelectorQuery,
		},
	} {
		t.Run(tc.scenario, func(t *testing.T) {
			executor := &evaluateExecutor{answers: tc.answers}
			wait := waitForSelectorVisibleBeforePrintActionFunc(slog.New(slog.DiscardHandler), "#x")

			err := wait(cdp.WithExecutor(context.Background(), executor))
			if !errors.Is(err, tc.wantErr) {
				t.Errorf("err = %v, want %v", err, tc.wantErr)
			}
			if len(executor.answers) != 0 {
				t.Errorf("the wait ended with %d answers left", len(executor.answers))
			}
		})
	}
}

// TestRequestError pins the error a run reports once the request ended: the
// request's own error first, but for a wait that already says it ran out of
// time.
func TestRequestError(t *testing.T) {
	expired, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer cancel()

	timeout := &waitTimeoutError{field: "waitForSelector", value: "#never"}
	if err := requestError(expired, timeout); err != timeout {
		t.Errorf("wait timeout = %v, want it unchanged", err)
	}

	canceled := errors.New("context canceled")
	if err := requestError(expired, canceled); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("run error = %v, want the deadline first", err)
	}

	if err := requestError(context.Background(), canceled); err != canceled {
		t.Errorf("run error of a live request = %v, want it unchanged", err)
	}
}

// cookieExecutor answers every DevTools command with err.
type cookieExecutor struct{ err error }

func (e cookieExecutor) Execute(context.Context, string, any, any) error { return e.err }

// TestSetCookiesActionFuncKeepsValuesOutOfLogsAndErrors pins that a cookie's
// value, often a session, appears neither in the debug log of a cookie set nor
// in the error of one Chromium refuses, which the access log writes at the
// error level. See GHSA-g85v-3gpx-4gw5.
func TestSetCookiesActionFuncKeepsValuesOutOfLogsAndErrors(t *testing.T) {
	const secret = "COOKIE_SECRET_SENTINEL"
	cookies := []api.Cookie{{Name: "session", Value: secret, Domain: "example.invalid"}}

	for _, tc := range []struct {
		scenario    string
		err         error
		wantRefused bool
	}{
		{scenario: "cookie set", err: nil},
		{scenario: "cookie refused", err: &cdproto.Error{Code: cdpInvalidParams, Message: "Sanitizing cookie failed"}, wantRefused: true},
		{scenario: "target gone", err: errors.New("target closed")},
	} {
		t.Run(tc.scenario, func(t *testing.T) {
			handler := &recordingHandler{}
			logger := slog.New(handler)
			ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
			defer cancel()
			ctx = cdp.WithExecutor(ctx, cookieExecutor{err: tc.err})

			err := setCookiesActionFunc(logger, cookies)(ctx)
			if tc.err != nil && err == nil {
				t.Fatal("expected an error, got none")
			}
			if tc.err == nil && err != nil {
				t.Fatalf("expected no error, got: %v", err)
			}
			if err != nil && strings.Contains(err.Error(), secret) {
				t.Errorf("the error holds the cookie value: %v", err)
			}
			var refused *cookieRefusedError
			if errors.As(err, &refused) != tc.wantRefused {
				t.Errorf("refused = %t, want %t: %v", !tc.wantRefused, tc.wantRefused, err)
			}
			records := handler.snapshot()
			for _, r := range records {
				if strings.Contains(r.Message, secret) {
					t.Errorf("a log message holds the cookie value: %s", r.Message)
				}
			}
			if tc.err == nil && !slices.ContainsFunc(records, func(r slog.Record) bool { return strings.Contains(r.Message, "Name: 'session'") }) {
				t.Errorf("no log message names the cookie set")
			}
		})
	}
}

// TestHandleChromiumErrorAnswersARefusedCookieWith400 pins that a cookie
// Chromium refuses answers 400, naming the cookie by its index and name, and
// not its value.
func TestHandleChromiumErrorAnswersARefusedCookieWith400(t *testing.T) {
	err := handleChromiumError(fmt.Errorf("handle tasks: %w", &cookieRefusedError{
		index: 1,
		name:  "session",
		err:   &cdproto.Error{Code: cdpInvalidParams, Message: "Sanitizing cookie failed"},
	}), Options{}, 30*time.Second)

	var httpErr api.HttpError
	if !errors.As(err, &httpErr) {
		t.Fatalf("expected an HTTP error, got: %v", err)
	}
	status, message := httpErr.HttpError()
	if status != http.StatusBadRequest {
		t.Errorf("expected status 400, got %d", status)
	}
	if !strings.Contains(message, "Chromium refused cookie 1 ('session')") {
		t.Errorf("expected the message to name the cookie, got %q", message)
	}
	if got := chromiumErrorType(err); got != gotenberg.ErrorTypeInvalidInput {
		t.Errorf("expected error type %q, got %q", gotenberg.ErrorTypeInvalidInput, got)
	}
}

// TestRefusedHeader pins the answers of Chromium that blame an extra HTTP
// header, and that the client's message names it.
func TestRefusedHeader(t *testing.T) {
	headers := []api.ExtraHttpHeader{{Name: "X-Ok", Value: "v"}, {Name: "Host", Value: "v"}, {Name: "a b", Value: "v"}}

	for _, tc := range []struct {
		scenario string
		err      error
		want     string
	}{
		{scenario: "no error"},
		{scenario: "a name Chromium sets itself", err: &cdproto.Error{Code: cdpInvalidParams, Message: "Unsafe header: Host"}, want: "Host"},
		{scenario: "a malformed name", err: fmt.Errorf("wrapped: %w", &cdproto.Error{Code: cdpInvalidParams, Message: "Invalid header: a b"}), want: "a b"},
		{scenario: "a header of the page's own", err: &cdproto.Error{Code: cdpInvalidParams, Message: "Unsafe header: Upgrade"}},
		{scenario: "a request already gone", err: &cdproto.Error{Code: cdpInvalidParams, Message: "Invalid InterceptionId."}},
		{scenario: "another failure", err: context.Canceled},
	} {
		t.Run(tc.scenario, func(t *testing.T) {
			refused := refusedHeader(tc.err, headers)
			if tc.want == "" {
				if refused != nil {
					t.Fatalf("got %v, want no refusal", refused)
				}
				return
			}

			if refused == nil || refused.name != tc.want {
				t.Fatalf("got %v, want a refusal of %q", refused, tc.want)
			}

			status, message := api.ParseError(handleChromiumError(fmt.Errorf("handle tasks: %w", refused), Options{}, 30*time.Second))
			if status != http.StatusBadRequest || !strings.Contains(message, "'"+tc.want+"'") {
				t.Errorf("got %d %q, want a 400 that names %q", status, message, tc.want)
			}
		})
	}
}

// printExecutor answers Page.printToPDF with a stream of pdf, as Chromium
// does: base64 chunks, then an empty one that ends the stream.
type printExecutor struct {
	pdf     []byte
	readErr error

	reads  int
	closed int
}

func (e *printExecutor) Execute(_ context.Context, method string, params, res any) error {
	switch method {
	case page.CommandPrintToPDF:
		res.(*page.PrintToPDFReturns).Stream = "1"
	case cdprotoio.CommandRead:
		e.reads++
		if e.readErr != nil {
			return e.readErr
		}
		read := params.(*cdprotoio.ReadParams)
		rest := e.pdf[min(read.Offset, int64(len(e.pdf))):]
		reply := res.(*cdprotoio.ReadReturns)
		reply.Base64encoded = true
		reply.Data = base64.StdEncoding.EncodeToString(rest[:min(read.Size, int64(len(rest)))])
		reply.EOF = len(rest) == 0
	case cdprotoio.CommandClose:
		e.closed++
	default:
		return fmt.Errorf("unexpected %s", method)
	}

	return nil
}

// TestPrintToPdfActionFunc checks that the PDF reaches the output path whole,
// in few round trips, and that the stream ends closed whatever happens.
func TestPrintToPdfActionFunc(t *testing.T) {
	random := rand.New(rand.NewPCG(1, 2))
	pdfOf := func(size int) []byte {
		pdf := make([]byte, size)
		for i := range pdf {
			pdf[i] = byte(random.Uint32())
		}
		return pdf
	}
	refused := errors.New("read failed")

	for _, tc := range []struct {
		scenario   string
		pdf        []byte
		readErr    error
		noOutput   bool
		wantReads  int
		wantFailed bool
	}{
		// The last read of each finds the end of the stream.
		{scenario: "empty", pdf: nil, wantReads: 1},
		{scenario: "small", pdf: pdfOf(10_000), wantReads: 2},
		{scenario: "around a chunk", pdf: pdfOf(pdfChunkSize), wantReads: 3},
		{scenario: "large", pdf: pdfOf(5<<20 + 1), wantReads: 22},
		{scenario: "stream that fails", readErr: refused, wantReads: 1, wantFailed: true},
		{scenario: "no output path", pdf: pdfOf(10), noOutput: true, wantReads: 0, wantFailed: true},
	} {
		t.Run(tc.scenario, func(t *testing.T) {
			executor := &printExecutor{pdf: tc.pdf, readErr: tc.readErr}
			outputPath := filepath.Join(t.TempDir(), "out.pdf")
			if tc.noOutput {
				outputPath = filepath.Join(outputPath, "missing", "out.pdf")
			}

			action := printToPdfActionFunc(context.Background(), slog.New(slog.DiscardHandler), outputPath, DefaultPdfOptions(), false)
			err := action(cdp.WithExecutor(context.Background(), executor))

			if (err != nil) != tc.wantFailed {
				t.Fatalf("err = %v, want failed = %t", err, tc.wantFailed)
			}
			if tc.readErr != nil && !errors.Is(err, tc.readErr) {
				t.Errorf("err = %v, want %v", err, tc.readErr)
			}
			if executor.reads != tc.wantReads {
				t.Errorf("read the stream %d times, want %d", executor.reads, tc.wantReads)
			}
			if executor.closed != 1 {
				t.Errorf("closed the stream %d times, want 1", executor.closed)
			}
			if tc.wantFailed {
				return
			}
			got, err := os.ReadFile(outputPath)
			if err != nil {
				t.Fatalf("read the output: %v", err)
			}
			if !bytes.Equal(got, tc.pdf) {
				t.Errorf("wrote %d bytes that differ from the %d of the PDF", len(got), len(tc.pdf))
			}
		})
	}
}

// paramsExecutor records the parameters of each DevTools command as sent.
type paramsExecutor struct{ sent []string }

func (e *paramsExecutor) Execute(_ context.Context, method string, params, _ any) error {
	encoded, err := json.Marshal(params)
	e.sent = append(e.sent, method+" "+string(encoded))
	return err
}

// TestEnableNetwork checks that both limits reach Chromium: cdproto leaves out
// the ones it finds empty, and Chromium then applies its own.
func TestEnableNetwork(t *testing.T) {
	executor := new(paramsExecutor)
	err := enableNetwork().Do(cdp.WithExecutor(context.Background(), executor))
	if err != nil {
		t.Fatalf("enableNetwork: %v", err)
	}

	want := []string{`Network.enable {"maxTotalBufferSize":1,"maxResourceBufferSize":1,"reportDirectSocketTraffic":false}`}
	if !slices.Equal(executor.sent, want) {
		t.Errorf("sent %q, want %q", executor.sent, want)
	}
}

// layoutExecutor answers Page.getLayoutMetrics with a page of content, or err.
type layoutExecutor struct {
	content *dom.Rect
	err     error
}

func (e layoutExecutor) Execute(_ context.Context, method string, _, res any) error {
	if method != page.CommandGetLayoutMetrics {
		return fmt.Errorf("unexpected %s", method)
	}
	if e.err == nil {
		res.(*page.GetLayoutMetricsReturns).CSSContentSize = e.content
	}

	return e.err
}

// TestCheckScreenshotSize checks that a screenshot is refused from the size no
// allocation of Chromium holds, and not before: 23170 x 23170 pixels fit.
func TestCheckScreenshotSize(t *testing.T) {
	for _, tc := range []struct {
		scenario    string
		page        *dom.Rect
		pageErr     error
		clip        *page.Viewport
		scale       float64
		wantRefused bool
	}{
		{scenario: "small page", page: &dom.Rect{Width: 800, Height: 600}},
		{scenario: "largest page", page: &dom.Rect{Width: 23170, Height: 23170}},
		{scenario: "page past the limit", page: &dom.Rect{Width: 23171, Height: 23171}, wantRefused: true},
		{scenario: "scale up to the limit", page: &dom.Rect{Width: 2317, Height: 2317}, scale: 10},
		{scenario: "scale past the limit", page: &dom.Rect{Width: 800, Height: 600}, scale: 100, wantRefused: true},
		{scenario: "scale that brings it under", page: &dom.Rect{Width: 30000, Height: 30000}, scale: 0.5},
		{scenario: "part of a page too large", page: &dom.Rect{Width: 1000, Height: 1e7}, clip: &page.Viewport{Width: 800, Height: 600}},
		{scenario: "part too large", page: &dom.Rect{Width: 800, Height: 600}, clip: &page.Viewport{Width: 1e7, Height: 1e7}, wantRefused: true},
		{scenario: "size unknown", pageErr: errors.New("no size")},
	} {
		t.Run(tc.scenario, func(t *testing.T) {
			ctx := cdp.WithExecutor(context.Background(), layoutExecutor{content: tc.page, err: tc.pageErr})

			err := checkScreenshotSize(ctx, slog.New(slog.DiscardHandler), tc.clip, tc.scale)
			if refused := errors.Is(err, errScreenshotTooLarge) && errors.Is(err, ErrScreenshotFailed); refused != tc.wantRefused || (err != nil) != tc.wantRefused {
				t.Errorf("err = %v, want refused = %t", err, tc.wantRefused)
			}
		})
	}
}

func TestWithLoadingTemplates(t *testing.T) {
	printErr := errors.New("Printing failed (-32000)")

	for _, tc := range []struct {
		scenario string
		header   string
		footer   string
		expect   []string
	}{
		{scenario: "no template"},
		{scenario: "plain", header: "<style>p { color: red }</style><p>linked</p>", footer: `<img src="https://cdn/a.png">`},
		{scenario: "style sheet", header: `<LINK rel="stylesheet" href="https://cdn/a.css">`, expect: []string{"'header.html'"}},
		{scenario: "import", footer: `<style>@import url("https://cdn/a.css");</style>`, expect: []string{"'footer.html'"}},
		{scenario: "font in both", header: `<style>@font-face{}</style>`, footer: `<style>@font-face {}</style>`, expect: []string{"'header.html'", "'footer.html'"}},
	} {
		t.Run(tc.scenario, func(t *testing.T) {
			err := withLoadingTemplates(printErr, &page.PrintToPDFParams{HeaderTemplate: tc.header, FooterTemplate: tc.footer})
			if !errors.Is(err, printErr) {
				t.Errorf("expected the error of the print, got %v", err)
			}

			var files []string
			var loading *loadingTemplateError
			if errors.As(err, &loading) {
				files = loading.files
			}
			if !slices.Equal(files, tc.expect) {
				t.Errorf("got %v, want %v", files, tc.expect)
			}
		})
	}
}

// TestChromiumBrowser_live_templateCrash prints templates that crash the
// renderer, and checks that each always gets the same answer. A renderer that
// crashes on its own stays a crash.
func TestChromiumBrowser_live_templateCrash(t *testing.T) {
	b := startLiveBrowser(t, browserArguments{})
	logger := slog.New(slog.DiscardHandler)

	run := func(t *testing.T, options PdfOptions, tasks chromedp.Tasks) error {
		t.Helper()

		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()

		return b.do(ctx, logger, "about:blank", options.Options, newNetworkAggregate(), append(chromedp.Tasks{network.Enable(), fetch.Enable()}, tasks...))
	}

	for _, template := range []string{
		`<link rel="stylesheet" href="http://localhost:9/a.css"><p>Header</p>`,
		`<style>@import url("http://localhost:9/a.css");</style><p>Header</p>`,
		`<style>@font-face { font-family: X; src: url("http://localhost:9/a.woff2") } p { font-family: X }</style><p>Header</p>`,
	} {
		t.Run(template, func(t *testing.T) {
			for range 5 {
				options := DefaultPdfOptions()
				options.HeaderTemplate = template

				err := run(t, options, chromedp.Tasks{printToPdfActionFunc(context.Background(), logger, filepath.Join(t.TempDir(), "out.pdf"), options, false)})

				var crash *templateCrashError
				if !errors.As(err, &crash) {
					t.Errorf("expected the template to be at fault, got: %v", err)
				}
			}
		})
	}

	t.Run("a crash of the page", func(t *testing.T) {
		for range 5 {
			err := run(t, DefaultPdfOptions(), chromedp.Tasks{page.Crash()})
			if !errors.Is(err, ErrChromiumCrashed) {
				t.Errorf("expected a crash, got: %v", err)
			}
		}
	})
}

// TestChromiumBrowser_live_download converts addresses that lead to a file
// Chromium downloads. The tab stays blank: the conversion must not wait for a
// page, unlike the one of a page that loads, then starts a download.
func TestChromiumBrowser_live_download(t *testing.T) {
	b := startLiveBrowser(t, browserArguments{})
	logger := slog.New(slog.DiscardHandler)

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/archive":
			w.Header().Set("Content-Type", "application/zip")
			_, _ = w.Write([]byte("PK"))
		case "/attachment":
			w.Header().Set("Content-Type", "text/html")
			w.Header().Set("Content-Disposition", "attachment")
			_, _ = w.Write([]byte("<p>Attached</p>"))
		case "/redirect":
			http.Redirect(w, r, "/archive", http.StatusFound)
		case "/refresh":
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write([]byte(`<meta http-equiv="refresh" content="0;url=/archive"><p>Page</p>`))
		case "/iframe":
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write([]byte(`<p>Page</p><iframe src="/archive"></iframe>`))
		}
	}))
	defer server.Close()

	for _, tc := range []struct {
		path   string
		expect error
	}{
		{path: "/archive", expect: errMainPageDownload},
		{path: "/attachment", expect: errMainPageDownload},
		{path: "/redirect", expect: errMainPageDownload},
		{path: "/refresh"},
		{path: "/iframe"},
	} {
		t.Run(tc.path, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()

			err := b.pdf(ctx, logger, server.URL+tc.path, filepath.Join(t.TempDir(), "out.pdf"), DefaultPdfOptions(), newNetworkAggregate())
			if !errors.Is(err, tc.expect) {
				t.Errorf("got %v, want %v", err, tc.expect)
			}
		})
	}
}

func TestHandleChromiumErrorAnswersADownloadWith400(t *testing.T) {
	err := fmt.Errorf("navigate to 'https://cdn/a.zip': %w", errMainPageDownload)

	if got := chromiumErrorType(err); got != gotenberg.ErrorTypeInvalidInput {
		t.Errorf("error type = %q, want %q", got, gotenberg.ErrorTypeInvalidInput)
	}

	var httpErr api.HttpError
	if !errors.As(handleChromiumError(err, Options{}, 30*time.Second), &httpErr) {
		t.Fatalf("no HTTP error for %v", err)
	}
	if status, message := httpErr.HttpError(); status != http.StatusBadRequest || !strings.Contains(message, "'url'") {
		t.Errorf("got %d %q, want a 400 that names the form field", status, message)
	}
}
