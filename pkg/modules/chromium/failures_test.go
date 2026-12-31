package chromium

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/chromedp/cdproto"
	"github.com/chromedp/cdproto/page"

	"github.com/gotenberg/gotenberg/v9/pkg/gotenberg"
	"github.com/gotenberg/gotenberg/v9/pkg/modules/api"
)

func TestConversionFailures_err(t *testing.T) {
	// Records every failure, so that each scenario only removes the ones
	// that take priority over the expected one.
	all := func() *conversionFailures {
		f := new(conversionFailures)
		f.crash(false)
		f.denyWebSocket(errWebSocketDenied)
		f.denyMainPage(errMainPageDenied)
		f.failMainPageStatus(errors.New("500: Internal Server Error"))
		f.failResourceStatus(errors.New("https://cdn/a.css - 404: Not Found"))
		f.failMainPageLoading(errors.New("net::ERR_CONNECTION_REFUSED"))
		f.addConsoleException(errors.New("boom"))
		f.addConsoleMessage("[error] boom")
		f.failResourceLoading(errors.New("resource Stylesheet: net::ERR_NAME_NOT_RESOLVED"))
		return f
	}

	runErr := errors.New("Printing failed (-32000)")

	for _, tc := range []struct {
		scenario    string
		failures    func() *conversionFailures
		runErr      error
		browserGone bool
		failOnRes   bool
		expect      error
	}{
		{scenario: "a crash comes first", failures: all, runErr: runErr, browserGone: true, failOnRes: true, expect: ErrChromiumCrashed},
		{
			scenario: "then a refused WebSocket",
			failures: func() *conversionFailures { f := all(); f.crashed = nil; return f },
			runErr:   runErr, browserGone: true, failOnRes: true,
			expect: errWebSocketDenied,
		},
		{
			scenario: "then a refused main page",
			failures: func() *conversionFailures { f := all(); f.crashed, f.webSocketDenied = nil, nil; return f },
			runErr:   runErr, browserGone: true, failOnRes: true,
			expect: errMainPageDenied,
		},
		{
			scenario: "then the browser going away during a failed run",
			failures: func() *conversionFailures {
				f := all()
				f.crashed, f.webSocketDenied, f.mainPageDenied = nil, nil, nil
				return f
			},
			runErr: runErr, browserGone: true, failOnRes: true,
			expect: ErrChromiumCrashed,
		},
		{
			scenario: "then the main page status",
			failures: func() *conversionFailures {
				f := all()
				f.crashed, f.webSocketDenied, f.mainPageDenied = nil, nil, nil
				return f
			},
			runErr: runErr, failOnRes: true,
			expect: ErrInvalidHttpStatusCode,
		},
		{
			scenario: "then a resource status",
			failures: func() *conversionFailures {
				f := all()
				f.crashed, f.webSocketDenied, f.mainPageDenied, f.invalidHttpStatusCode = nil, nil, nil, nil
				return f
			},
			runErr: runErr, failOnRes: true,
			expect: ErrInvalidResourceHttpStatusCode,
		},
		{
			scenario: "then the main page loading",
			failures: func() *conversionFailures {
				f := all()
				f.crashed, f.webSocketDenied, f.mainPageDenied, f.invalidHttpStatusCode, f.invalidResourceHttpStatusCode = nil, nil, nil, nil, reports{}
				return f
			},
			runErr: runErr, failOnRes: true,
			expect: ErrLoadingFailed,
		},
		{
			scenario: "then the run error",
			failures: func() *conversionFailures {
				f := all()
				f.crashed, f.webSocketDenied, f.mainPageDenied, f.invalidHttpStatusCode, f.invalidResourceHttpStatusCode, f.loadingFailed = nil, nil, nil, nil, reports{}, nil
				return f
			},
			runErr: runErr, failOnRes: true,
			expect: ErrPrintingFailed,
		},
		{
			scenario: "then console exceptions",
			failures: func() *conversionFailures {
				f := all()
				f.crashed, f.webSocketDenied, f.mainPageDenied, f.invalidHttpStatusCode, f.invalidResourceHttpStatusCode, f.loadingFailed = nil, nil, nil, nil, reports{}, nil
				return f
			},
			failOnRes: true,
			expect:    ErrConsoleExceptions,
		},
		{
			scenario: "then console messages",
			failures: func() *conversionFailures {
				f := all()
				f.crashed, f.webSocketDenied, f.mainPageDenied, f.invalidHttpStatusCode, f.invalidResourceHttpStatusCode, f.loadingFailed = nil, nil, nil, nil, reports{}, nil
				f.consoleExceptions = reports{}
				return f
			},
			failOnRes: true,
			expect:    ErrConsoleMessages,
		},
		{
			scenario: "then resource loading, when it fails the conversion",
			failures: func() *conversionFailures {
				f := all()
				f.crashed, f.webSocketDenied, f.mainPageDenied, f.invalidHttpStatusCode, f.invalidResourceHttpStatusCode, f.loadingFailed = nil, nil, nil, nil, reports{}, nil
				f.consoleExceptions, f.consoleMessages = reports{}, reports{}
				return f
			},
			failOnRes: true,
			expect:    ErrResourceLoadingFailed,
		},
		{
			scenario: "resource loading is ignored otherwise",
			failures: func() *conversionFailures {
				f := new(conversionFailures)
				f.failResourceLoading(errors.New("resource Stylesheet: net::ERR_NAME_NOT_RESOLVED"))
				return f
			},
		},
		{
			scenario:    "a browser death after a successful run is ignored",
			failures:    func() *conversionFailures { return new(conversionFailures) },
			browserGone: true,
		},
	} {
		t.Run(tc.scenario, func(t *testing.T) {
			err := tc.failures().err(tc.runErr, tc.browserGone, tc.failOnRes)
			if tc.expect == nil {
				if err != nil {
					t.Fatalf("expected no error, got %v", err)
				}
				return
			}
			if !errors.Is(err, tc.expect) {
				t.Fatalf("expected %v, got %v", tc.expect, err)
			}
		})
	}
}

// TestConversionFailures_err_templateCrash checks that a print blames its
// header or footer only for a renderer that ended on a failed check: killed, or
// failing for another reason, the same request may succeed once retried.
func TestConversionFailures_err_templateCrash(t *testing.T) {
	canceled := fmt.Errorf("print to PDF: %w", context.Canceled)
	template := fmt.Errorf("print to PDF: %w", withLoadingTemplates(context.Canceled, &page.PrintToPDFParams{HeaderTemplate: `<link rel="stylesheet" href="https://cdn/a.css">`}))
	late := fmt.Errorf("%w: %w", context.DeadlineExceeded, template)

	for _, tc := range []struct {
		scenario       string
		crashed        bool
		trapped        bool
		runErr         error
		expectTemplate bool
		expect         error
	}{
		{scenario: "a failed check with such a template", crashed: true, trapped: true, runErr: template, expectTemplate: true},
		{scenario: "a failed check without one", crashed: true, trapped: true, runErr: canceled, expect: ErrChromiumCrashed},
		{scenario: "a killed renderer with one", crashed: true, runErr: template, expect: ErrChromiumCrashed},
		{scenario: "a deadline with one", runErr: late, expect: context.DeadlineExceeded},
	} {
		t.Run(tc.scenario, func(t *testing.T) {
			f := new(conversionFailures)
			if tc.crashed {
				f.crash(tc.trapped)
			}

			err := f.err(tc.runErr, false, false)

			if tc.expect != nil && !errors.Is(err, tc.expect) {
				t.Errorf("expected %v, got %v", tc.expect, err)
			}

			var crash *templateCrashError
			if got := errors.As(err, &crash); got != tc.expectTemplate {
				t.Fatalf("template crash = %t, want %t: %v", got, tc.expectTemplate, err)
			}
			if !tc.expectTemplate {
				return
			}

			if got := chromiumErrorType(err); got != gotenberg.ErrorTypeInvalidInput {
				t.Errorf("error type = %q, want %q", got, gotenberg.ErrorTypeInvalidInput)
			}

			var httpErr api.HttpError
			if !errors.As(handleChromiumError(err, Options{}, 30*time.Second), &httpErr) {
				t.Fatalf("no HTTP error for %v", err)
			}
			status, message := httpErr.HttpError()
			if status != http.StatusBadRequest || !strings.Contains(message, "'header.html'") || strings.Contains(message, "'footer.html'") {
				t.Errorf("got %d %q, want a 400 that names header.html alone", status, message)
			}
		})
	}
}

// errWebSocketDenied stands for the refusal a WebSocket listener records.
var (
	errWebSocketDenied = errors.New("ws://internal is denied")
	errMainPageDenied  = errors.New("http://internal is denied")
)

// TestConversionFailures_Cap checks that a page failing thousands of times gets
// an answer of a bounded size, which tells how many failures it leaves out.
func TestConversionFailures_Cap(t *testing.T) {
	for _, tc := range []struct {
		scenario string
		add      func(f *conversionFailures, i int)
		expect   error
		omitted  string
	}{
		{
			scenario: "console messages",
			add:      func(f *conversionFailures, i int) { f.addConsoleMessage(fmt.Sprintf("[log] %d", i)) },
			expect:   ErrConsoleMessages,
			omitted:  "(3 more console message(s) omitted)",
		},
		{
			scenario: "console exceptions",
			add:      func(f *conversionFailures, i int) { f.addConsoleException(fmt.Errorf("boom %d", i)) },
			expect:   ErrConsoleExceptions,
			omitted:  "(3 more exception(s) omitted)",
		},
		{
			scenario: "resource status codes",
			add: func(f *conversionFailures, i int) {
				f.failResourceStatus(fmt.Errorf("https://cdn/%d.css - 404: Not Found", i))
			},
			expect:  ErrInvalidResourceHttpStatusCode,
			omitted: "(3 more resource(s) omitted)",
		},
		{
			scenario: "resource loading",
			add: func(f *conversionFailures, i int) {
				f.failResourceLoading(fmt.Errorf("resource Image %d: net::ERR_FILE_NOT_FOUND", i))
			},
			expect:  ErrResourceLoadingFailed,
			omitted: "(3 more resource(s) omitted)",
		},
	} {
		t.Run(tc.scenario, func(t *testing.T) {
			f := new(conversionFailures)

			var wg sync.WaitGroup
			for i := range maxReports + 3 {
				wg.Go(func() { tc.add(f, i) })
			}
			wg.Wait()

			err := f.err(nil, false, true)
			if !errors.Is(err, tc.expect) {
				t.Fatalf("expected %v, got %v", tc.expect, err)
			}
			if lines := strings.Split(err.Error(), "\n"); len(lines) != maxReports+1 || !strings.HasPrefix(lines[maxReports], tc.omitted) {
				t.Errorf("expected %d failures and %q, got %v", maxReports, tc.omitted, err)
			}
		})
	}
}

// TestRunErrorScreenshotFailed pins the two answers of Chromium to a
// screenshot it does not capture: one blames its size, the other says nothing.
func TestRunErrorScreenshotFailed(t *testing.T) {
	for _, tc := range []struct {
		message  string
		tooLarge bool
	}{
		{message: "Page is too large.", tooLarge: true},
		{message: "Unable to capture screenshot"},
	} {
		err := runError(fmt.Errorf("capture screenshot: %w", &cdproto.Error{Code: -32000, Message: tc.message}))
		if !errors.Is(err, ErrScreenshotFailed) || !strings.Contains(err.Error(), tc.message) {
			t.Errorf("%q: got %v, want %v and the answer of Chromium", tc.message, err, ErrScreenshotFailed)
		}
		if got := errors.Is(err, errScreenshotTooLarge); got != tc.tooLarge {
			t.Errorf("%q: too large = %t, want %t", tc.message, got, tc.tooLarge)
		}
	}
}

// TestOutOfMemoryError checks who a failure blames once the container ran out
// of memory: the server, unless no server could capture the screenshot or
// memory has nothing to do with it.
func TestOutOfMemoryError(t *testing.T) {
	for _, tc := range []struct {
		scenario   string
		err        error
		wantStatus int
		wantType   string
	}{
		{scenario: "screenshot", err: fmt.Errorf("%w: Unable to capture screenshot (-32000)", ErrScreenshotFailed), wantStatus: http.StatusServiceUnavailable, wantType: "chromium_memory_limit"},
		{scenario: "PDF", err: ErrPrintingFailed, wantStatus: http.StatusServiceUnavailable, wantType: "chromium_memory_limit"},
		{scenario: "crash", err: ErrChromiumCrashed, wantStatus: http.StatusServiceUnavailable, wantType: "chromium_memory_limit"},
		{scenario: "too large for any server", err: fmt.Errorf("handle tasks: %w", errScreenshotTooLarge), wantStatus: http.StatusBadRequest, wantType: gotenberg.ErrorTypeInvalidInput},
		{scenario: "another failure", err: ErrInvalidHttpStatusCode, wantStatus: http.StatusConflict, wantType: gotenberg.ErrorTypeInvalidInput},
	} {
		t.Run(tc.scenario, func(t *testing.T) {
			err := outOfMemoryError(tc.err)

			if got := chromiumErrorType(err); got != tc.wantType {
				t.Errorf("error type = %q, want %q", got, tc.wantType)
			}

			var httpErr api.HttpError
			if !errors.As(handleChromiumError(err, Options{}, 30*time.Second), &httpErr) {
				t.Fatalf("no HTTP error for %v", err)
			}
			if status, message := httpErr.HttpError(); status != tc.wantStatus {
				t.Errorf("status = %d (%s), want %d", status, message, tc.wantStatus)
			}
		})
	}

	if err := outOfMemoryError(nil); err != nil {
		t.Errorf("a conversion that succeeds: got %v, want no error", err)
	}
}
