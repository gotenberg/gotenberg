package chromium

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/chromedp/cdproto"
	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/runtime"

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
	cookies := []Cookie{{Name: "session", Value: secret, Domain: "example.invalid"}}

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
	headers := []ExtraHttpHeader{{Name: "X-Ok", Value: "v"}, {Name: "Host", Value: "v"}, {Name: "a b", Value: "v"}}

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
