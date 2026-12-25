package chromium

import (
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/chromedp/cdproto"

	"github.com/gotenberg/gotenberg/v9/pkg/gotenberg"
	"github.com/gotenberg/gotenberg/v9/pkg/modules/api"
)

func TestConversionFailures_err(t *testing.T) {
	// Records every failure, so that each scenario only removes the ones
	// that take priority over the expected one.
	all := func() *conversionFailures {
		f := new(conversionFailures)
		f.crash()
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

// TestOutOfMemoryError checks who a failed screenshot or PDF blames: the server once
// the container ran out of memory, unless no server could capture it.
func TestOutOfMemoryError(t *testing.T) {
	failed := fmt.Errorf("%w: Unable to capture screenshot (-32000)", ErrScreenshotFailed)

	for _, tc := range []struct {
		scenario      string
		err           error
		before, after uint64
		uncounted     bool
		wantStatus    int
		wantType      string
	}{
		{scenario: "ran out of memory", err: failed, before: 2, after: 3, wantStatus: http.StatusServiceUnavailable, wantType: "chromium_unavailable"},
		{scenario: "PDF, ran out of memory", err: ErrPrintingFailed, before: 2, after: 3, wantStatus: http.StatusServiceUnavailable, wantType: "chromium_unavailable"},
		{scenario: "ran out of memory before the conversion", err: failed, before: 2, after: 2, wantStatus: http.StatusBadRequest, wantType: gotenberg.ErrorTypeInvalidInput},
		{scenario: "not counted", err: failed, after: 1, uncounted: true, wantStatus: http.StatusBadRequest, wantType: gotenberg.ErrorTypeInvalidInput},
		{scenario: "too large for any server", err: fmt.Errorf("handle tasks: %w", errScreenshotTooLarge), after: 1, wantStatus: http.StatusBadRequest, wantType: gotenberg.ErrorTypeInvalidInput},
		{scenario: "another failure", err: ErrInvalidHttpStatusCode, after: 1, wantStatus: http.StatusConflict, wantType: gotenberg.ErrorTypeInvalidInput},
	} {
		t.Run(tc.scenario, func(t *testing.T) {
			events := tc.before
			previous := containerOOMEvents
			containerOOMEvents = func() (uint64, bool) { return events, !tc.uncounted }
			t.Cleanup(func() { containerOOMEvents = previous })

			ranOut := watchOutOfMemory()
			events = tc.after
			err := outOfMemoryError(tc.err, ranOut)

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

	if err := outOfMemoryError(nil, func() bool { return true }); err != nil {
		t.Errorf("a conversion that succeeds: got %v, want no error", err)
	}
}
