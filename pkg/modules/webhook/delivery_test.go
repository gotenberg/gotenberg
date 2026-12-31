package webhook

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/dlclark/regexp2/v2"
	"github.com/hashicorp/go-retryablehttp"
	"github.com/labstack/echo/v5"
	"go.opentelemetry.io/otel/trace"

	"github.com/gotenberg/gotenberg/v9/pkg/gotenberg"
	"github.com/gotenberg/gotenberg/v9/pkg/modules/api"
)

// newWebhookContext returns an echo context carrying the values the webhook
// middleware reads, for a request with the given headers.
func newWebhookContext(t *testing.T, headers map[string]string) (*echo.Context, *api.ContextMock, context.CancelFunc) {
	t.Helper()

	reqCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)

	ctx := &api.ContextMock{Context: &api.Context{Context: reqCtx}}
	ctx.SetLogger(slog.New(slog.DiscardHandler))
	ctx.SetDirPath(t.TempDir())

	req := httptest.NewRequest(http.MethodPost, "/", nil)
	for key, value := range headers {
		req.Header.Set(key, value)
	}

	c := echo.New().NewContext(req, httptest.NewRecorder())
	c.Set("logger", slog.New(slog.DiscardHandler))
	c.Set("context", ctx.Context)
	c.Set("cancel", cancel)
	c.Set("startTime", time.Now())
	c.Set("correlationIdHeader", "Gotenberg-Trace")
	c.Set("correlationId", "abc-123")

	return c, ctx, cancel
}

func TestWebhookMiddleware_AsyncDeliversTheOutput(t *testing.T) {
	type delivery struct {
		method  string
		headers http.Header
		body    string
	}
	deliveries := make(chan delivery, 1)
	events := make(chan string, 1)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if r.URL.Path == "/events" {
			events <- string(body)
		} else {
			deliveries <- delivery{method: r.Method, headers: r.Header.Clone(), body: string(body)}
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	c, ctx, cancel := newWebhookContext(t, map[string]string{
		"Gotenberg-Webhook-Url":                srv.URL + "/webhook",
		"Gotenberg-Webhook-Events-Url":         srv.URL + "/events",
		"Gotenberg-Webhook-Method":             "put",
		"Gotenberg-Webhook-Extra-Http-Headers": `{"X-Foo":"bar"}`,
	})
	defer cancel()

	const pdf = "%PDF-1.7\nfake document"
	next := func(_ *echo.Context) error {
		outputPath := filepath.Join(ctx.DirPath(), "out.pdf")
		err := os.WriteFile(outputPath, []byte(pdf), 0o600)
		if err != nil {
			return err
		}
		ctx.SetOutputHeader("Gotenberg-Remediation-Residual", "2")
		return ctx.AddOutputPaths(outputPath)
	}

	w := &Webhook{clientTimeout: 5 * time.Second}
	err := webhookMiddleware(w).Handler(next)(c)
	if !errors.Is(err, api.ErrAsyncProcess) {
		t.Fatalf("expected api.ErrAsyncProcess, got: %v", err)
	}

	select {
	case d := <-deliveries:
		if d.method != http.MethodPut {
			t.Errorf("method = %s, want PUT", d.method)
		}
		if d.body != pdf {
			t.Errorf("body = %q, want the output file", d.body)
		}
		for key, want := range map[string]string{
			"Content-Type":    "application/pdf",
			"X-Foo":           "bar",
			"Gotenberg-Trace": "abc-123",
			// Set by the route, such as a remediation outcome.
			"Gotenberg-Remediation-Residual": "2",
		} {
			if got := d.headers.Get(key); got != want {
				t.Errorf("header %s = %q, want %q", key, got, want)
			}
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the output never reached the webhook URL")
	}

	select {
	case event := <-events:
		if !strings.Contains(event, `"webhook.success"`) {
			t.Errorf("event = %s, want a webhook.success", event)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no event reached the events URL")
	}
}

func TestWebhookMiddleware_RejectsInvalidRequests(t *testing.T) {
	for _, tc := range []struct {
		scenario      string
		headers       map[string]string
		denyList      string
		expectStatus  int
		expectMessage string
		exactMessage  bool
	}{
		{
			scenario:      "missing events URL",
			headers:       map[string]string{"Gotenberg-Webhook-Url": "http://127.0.0.1/webhook"},
			expectStatus:  http.StatusBadRequest,
			expectMessage: "'Gotenberg-Webhook-Events-Url'",
		},
		{
			scenario: "unsupported method",
			headers: map[string]string{
				"Gotenberg-Webhook-Url":        "http://127.0.0.1/webhook",
				"Gotenberg-Webhook-Events-Url": "http://127.0.0.1/events",
				"Gotenberg-Webhook-Method":     "get",
			},
			expectStatus:  http.StatusBadRequest,
			expectMessage: "'Gotenberg-Webhook-Method'",
		},
		{
			scenario: "malformed extra HTTP headers",
			headers: map[string]string{
				"Gotenberg-Webhook-Url":                "http://127.0.0.1/webhook",
				"Gotenberg-Webhook-Events-Url":         "http://127.0.0.1/events",
				"Gotenberg-Webhook-Extra-Http-Headers": `{"X-Foo":`,
			},
			expectStatus:  http.StatusBadRequest,
			expectMessage: `Invalid 'Gotenberg-Webhook-Extra-Http-Headers' header value: want a JSON object of strings such as {"X-Header":"value"}: unexpected end of JSON input`,
		},
		{
			scenario: "extra HTTP headers of another type",
			headers: map[string]string{
				"Gotenberg-Webhook-Url":                "http://127.0.0.1/webhook",
				"Gotenberg-Webhook-Events-Url":         "http://127.0.0.1/events",
				"Gotenberg-Webhook-Extra-Http-Headers": `{"a":1}`,
			},
			expectStatus:  http.StatusBadRequest,
			expectMessage: `Invalid 'Gotenberg-Webhook-Extra-Http-Headers' header value: want a JSON object of strings such as {"X-Header":"value"}`,
			exactMessage:  true,
		},
		{
			// The delivery and the event would both fail, with nobody to tell.
			scenario: "extra HTTP header with a space in its name",
			headers: map[string]string{
				"Gotenberg-Webhook-Url":                "http://127.0.0.1/webhook",
				"Gotenberg-Webhook-Events-Url":         "http://127.0.0.1/events",
				"Gotenberg-Webhook-Extra-Http-Headers": `{"X Foo":"bar"}`,
			},
			expectStatus:  http.StatusBadRequest,
			expectMessage: "the header 'X Foo' has a name or a value no request can carry",
		},
		{
			// A host that does not resolve is the client's mistake, and says
			// nothing of the filters.
			scenario: "unresolvable webhook URL",
			headers: map[string]string{
				"Gotenberg-Webhook-Url":        "http://storage.example.invalid/upload",
				"Gotenberg-Webhook-Events-Url": "http://127.0.0.1/events",
			},
			expectStatus:  http.StatusBadRequest,
			expectMessage: "Invalid 'Gotenberg-Webhook-Url' header: the host 'storage.example.invalid' does not resolve",
		},
		{
			scenario: "unresolvable webhook events URL",
			headers: map[string]string{
				"Gotenberg-Webhook-Url":        "http://127.0.0.1/webhook",
				"Gotenberg-Webhook-Events-Url": "http://events.example.invalid/events",
			},
			expectStatus:  http.StatusBadRequest,
			expectMessage: "Invalid 'Gotenberg-Webhook-Events-Url' header: the host 'events.example.invalid' does not resolve",
		},
		{
			// A filtered URL stays generic for the client.
			scenario: "denied webhook URL",
			headers: map[string]string{
				"Gotenberg-Webhook-Url":        "http://127.0.0.1/webhook",
				"Gotenberg-Webhook-Events-Url": "http://127.0.0.1/events",
			},
			denyList:     `^http://127\.0\.0\.1/webhook`,
			expectStatus: http.StatusForbidden,
		},
	} {
		t.Run(tc.scenario, func(t *testing.T) {
			c, _, cancel := newWebhookContext(t, tc.headers)
			defer cancel()

			w := &Webhook{clientTimeout: time.Second}
			if tc.denyList != "" {
				w.outbound.DenyList = []*regexp2.Regexp{regexp2.MustCompile(tc.denyList, regexp2.None)}
			}

			next := func(*echo.Context) error {
				t.Fatal("the route ran for an invalid webhook request")
				return nil
			}

			status, message := api.ParseError(webhookMiddleware(w).Handler(next)(c))
			if status != tc.expectStatus {
				t.Fatalf("status = %d, want %d (%s)", status, tc.expectStatus, message)
			}
			if !strings.Contains(message, tc.expectMessage) {
				t.Errorf("message = %q, want it to name %s", message, tc.expectMessage)
			}
			if tc.exactMessage && message != tc.expectMessage {
				t.Errorf("message = %q, want %q", message, tc.expectMessage)
			}
		})
	}
}

// A route that answers JSON directly has no output file to deliver: the
// request is refused up front rather than answered 204.
func TestWebhookMiddleware_RejectsRoutesAnsweringDirectly(t *testing.T) {
	c, _, cancel := newWebhookContext(t, map[string]string{
		"Gotenberg-Webhook-Url":        "http://127.0.0.1/webhook",
		"Gotenberg-Webhook-Events-Url": "http://127.0.0.1/events",
	})
	defer cancel()
	c.Set(api.AnswersDirectlyKey, true)

	next := func(*echo.Context) error {
		t.Fatal("the route ran for a webhook it cannot serve")
		return nil
	}

	status, message := api.ParseError(webhookMiddleware(&Webhook{clientTimeout: time.Second}).Handler(next)(c))
	want := "The 'Gotenberg-Webhook-Url' and 'Gotenberg-Webhook-Events-Url' headers do not apply to this route: it answers JSON directly, which a webhook cannot deliver. Send the request without them"
	if status != http.StatusBadRequest || message != want {
		t.Fatalf("got %d %q, want 400 %q", status, message, want)
	}
}

// deliver runs the webhook middleware in sync mode for a route that outputs
// content as out.txt, and returns the request the webhook URL got, its body,
// and the event. The request is nil when the output was not delivered.
func deliver(t *testing.T, content string, headers map[string]string) (req *http.Request, body, event string) {
	t.Helper()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		if r.URL.Path == "/events" {
			event = string(b)
		} else {
			req, body = r, string(b)
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	all := map[string]string{
		"Gotenberg-Webhook-Url":        srv.URL + "/webhook",
		"Gotenberg-Webhook-Events-Url": srv.URL + "/events",
	}
	maps.Copy(all, headers)

	c, ctx, cancel := newWebhookContext(t, all)
	defer cancel()

	next := func(_ *echo.Context) error {
		outputPath := filepath.Join(ctx.DirPath(), "out.txt")
		err := os.WriteFile(outputPath, []byte(content), 0o600)
		if err != nil {
			return err
		}

		return ctx.AddOutputPaths(outputPath)
	}

	w := &Webhook{enableSyncMode: true, clientTimeout: 5 * time.Second}
	err := webhookMiddleware(w).Handler(next)(c)
	if !errors.Is(err, api.ErrNoOutputFile) {
		t.Fatalf("expected api.ErrNoOutputFile, got: %v", err)
	}

	return req, body, event
}

// The text of a PDF that has none is an empty file, not a failure.
func TestWebhookMiddleware_DeliversSmallOutputs(t *testing.T) {
	for _, content := range []string{"", "a few words"} {
		t.Run(fmt.Sprintf("%d bytes", len(content)), func(t *testing.T) {
			req, body, event := deliver(t, content, map[string]string{"Gotenberg-Webhook-Method": "PUT"})
			if req == nil {
				t.Fatalf("nothing delivered, event: %s", event)
			}

			if body != content {
				t.Errorf("body = %q, want %q", body, content)
			}
			if got := req.Header.Get("Content-Type"); got != "text/plain; charset=utf-8" {
				t.Errorf("Content-Type = %q, want text/plain; charset=utf-8", got)
			}
			if req.ContentLength != int64(len(content)) || len(req.TransferEncoding) != 0 {
				t.Errorf("Content-Length = %d, Transfer-Encoding = %v, want %d and none", req.ContentLength, req.TransferEncoding, len(content))
			}
			if !strings.Contains(event, `"webhook.success"`) {
				t.Errorf("event = %s, want a webhook.success", event)
			}
		})
	}
}

// While a delivery lasts, retries included, the working directory holds the
// output alone, and nothing while the event is sent.
func TestWebhookMiddleware_KeepsTheOutputAlone(t *testing.T) {
	for _, tc := range []struct {
		scenario string
		sync     bool
		// failures is how many attempts the webhook URL refuses.
		failures int
		routeErr error
		// want is what the directory holds at each request, by extension.
		want      []string
		wantEvent string
	}{
		{scenario: "sync, first attempt", sync: true, want: []string{"/webhook .zip", "/events "}, wantEvent: "webhook.success"},
		{scenario: "sync, second attempt", sync: true, failures: 1, want: []string{"/webhook .zip", "/webhook .zip", "/events "}, wantEvent: "webhook.success"},
		{scenario: "async, second attempt", failures: 1, want: []string{"/webhook .zip", "/webhook .zip", "/events "}, wantEvent: "webhook.success"},
		{scenario: "async, every attempt fails", failures: 2, want: []string{"/webhook .zip", "/webhook .zip", "/events "}, wantEvent: "webhook.error"},
		{scenario: "async, the route fails", routeErr: errors.New("boom"), want: []string{"/events "}, wantEvent: "webhook.error"},
	} {
		t.Run(tc.scenario, func(t *testing.T) {
			var (
				dirPath string
				got     []string
				bodies  []string
			)
			done := make(chan string, 1)

			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				entries, err := os.ReadDir(dirPath)
				if err != nil {
					t.Error(err)
				}
				held := make([]string, len(entries))
				for i, entry := range entries {
					held[i] = filepath.Ext(entry.Name())
				}
				got = append(got, r.URL.Path+" "+strings.Join(held, " "))

				body, _ := io.ReadAll(r.Body)
				if r.URL.Path == "/events" {
					done <- string(body)
					return
				}

				bodies = append(bodies, string(body))
				if len(bodies) <= tc.failures {
					w.WriteHeader(http.StatusInternalServerError)
				}
			}))
			defer srv.Close()

			c, ctx, cancel := newWebhookContext(t, map[string]string{
				"Gotenberg-Webhook-Url":        srv.URL + "/webhook",
				"Gotenberg-Webhook-Events-Url": srv.URL + "/events",
			})
			defer cancel()
			dirPath = ctx.DirPath()

			next := func(*echo.Context) error {
				for _, name := range []string{"upload.docx", "a.pdf", "b.pdf"} {
					err := os.WriteFile(filepath.Join(dirPath, name), []byte(name), 0o600)
					if err != nil {
						return err
					}
				}
				if tc.routeErr != nil {
					return tc.routeErr
				}

				return ctx.AddOutputPaths(filepath.Join(dirPath, "a.pdf"), filepath.Join(dirPath, "b.pdf"))
			}

			w := &Webhook{enableSyncMode: tc.sync, clientTimeout: 5 * time.Second, maxRetry: 1, retryMinWait: time.Millisecond, retryMaxWait: time.Millisecond}
			_ = webhookMiddleware(w).Handler(next)(c)

			select {
			case event := <-done:
				if !strings.Contains(event, tc.wantEvent) {
					t.Errorf("event = %s, want a %s", event, tc.wantEvent)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("no event")
			}

			if !slices.Equal(got, tc.want) {
				t.Errorf("working directory at each request = %q, want %q", got, tc.want)
			}
			for _, body := range bodies {
				if body == "" || body != bodies[0] {
					t.Error("the attempts sent different bodies")
				}
			}
		})
	}
}

// A header name has no case, and the client's Content-Disposition wins over
// the one of the output file.
func TestWebhookMiddleware_ExtraHttpHeadersHaveNoCase(t *testing.T) {
	for _, name := range []string{"Content-Disposition", "content-disposition", "CONTENT-DISPOSITION"} {
		t.Run(name, func(t *testing.T) {
			req, _, event := deliver(t, "foo", map[string]string{
				"Gotenberg-Webhook-Extra-Http-Headers": fmt.Sprintf(`{"%s":"inline"}`, name),
			})
			if req == nil {
				t.Fatalf("nothing delivered, event: %s", event)
			}
			if got := req.Header.Values("Content-Disposition"); !slices.Equal(got, []string{"inline"}) {
				t.Errorf("Content-Disposition = %q, want inline", got)
			}
		})
	}
}

// The access record of a webhook request holds a 204 alone: the failure is
// logged apart, as the access record of a direct request would be.
func TestWebhookMiddleware_LogsFailures(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	defer srv.Close()

	for _, tc := range []struct {
		scenario   string
		err        error
		wantLevel  string
		wantStatus float64
		// wantRecord holds what the record says beyond the error: its
		// message, and attributes by name.
		wantRecord map[string]string
	}{
		{"client mistake", api.WrapError(errors.New("no file"), api.NewSentinelHttpError(http.StatusBadRequest, "Invalid form data")), "WARN", http.StatusBadRequest, nil},
		{"server failure", errors.New("boom"), "ERROR", http.StatusInternalServerError, nil},
		{"limit reached", &gotenberg.QueueFullError{Engine: "chromium", Held: 1, Limit: 1}, "WARN", http.StatusTooManyRequests, map[string]string{"response": "--chromium-max-queue-size (CHROMIUM_MAX_QUEUE_SIZE)"}},
		{"refused URL", gotenberg.RefuseOutbound("private-ip", "'http://10.0.0.5/' targets a non-public address"), "WARN", http.StatusForbidden, map[string]string{"rule": "private-ip"}},
		{"full disk", fmt.Errorf("write file: %w", syscall.ENOSPC), "ERROR", http.StatusInternalServerError, map[string]string{"msg": "is full: free space"}},
	} {
		t.Run(tc.scenario, func(t *testing.T) {
			c, ctx, cancel := newWebhookContext(t, map[string]string{
				"Gotenberg-Webhook-Url":        srv.URL + "/webhook",
				"Gotenberg-Webhook-Events-Url": srv.URL + "/events",
			})
			defer cancel()

			var logs bytes.Buffer
			handler := &spanHandler{Handler: slog.NewJSONHandler(&logs, &slog.HandlerOptions{Level: slog.LevelWarn})}
			ctx.SetLogger(slog.New(handler))

			spanCtx := trace.NewSpanContext(trace.SpanContextConfig{TraceID: trace.TraceID{1}, SpanID: trace.SpanID{1}})
			ctx.Context.Context = trace.ContextWithSpanContext(ctx.Context.Context, spanCtx)

			w := &Webhook{enableSyncMode: true, clientTimeout: 5 * time.Second}
			_ = webhookMiddleware(w).Handler(func(*echo.Context) error { return tc.err })(c)

			var record map[string]any
			err := json.Unmarshal(logs.Bytes(), &record)
			if err != nil {
				t.Fatalf("want one record, got %q", logs.String())
			}
			if record["level"] != tc.wantLevel || record["status"] != tc.wantStatus {
				t.Errorf("level = %v, status = %v, want %s and %v", record["level"], record["status"], tc.wantLevel, tc.wantStatus)
			}
			if !strings.Contains(record["msg"].(string), tc.err.Error()) {
				t.Errorf("msg = %v, want %q", record["msg"], tc.err)
			}
			for name, want := range tc.wantRecord {
				if got, _ := record[name].(string); !strings.Contains(got, want) {
					t.Errorf("%s = %q, want %q", name, got, want)
				}
			}
			if !handler.traced {
				t.Error("the record carries no trace")
			}
		})
	}
}

// In sync mode, the work stops with a client that leaves. Its events URL still
// gets the outcome, which is no failure of the server.
func TestWebhookMiddleware_SyncModeClientLeaves(t *testing.T) {
	var event string
	srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		event = r.URL.Path + " " + string(b)
	}))
	defer srv.Close()

	var logs bytes.Buffer

	c, ctx, leave := newWebhookContext(t, map[string]string{
		"Gotenberg-Webhook-Url":        srv.URL + "/webhook",
		"Gotenberg-Webhook-Events-Url": srv.URL + "/events",
	})
	defer leave()
	ctx.SetLogger(slog.New(slog.NewJSONHandler(&logs, nil)))

	next := func(*echo.Context) error {
		leave()
		return fmt.Errorf("convert to PDF: %w", ctx.Err())
	}

	w := &Webhook{enableSyncMode: true, clientTimeout: 5 * time.Second}
	_ = webhookMiddleware(w).Handler(next)(c)

	if !strings.HasPrefix(event, "/events ") || !strings.Contains(event, `"error":{"message":"The client closed the request before its end","status":499}`) {
		t.Errorf("got %q, want an event with the status 499", event)
	}
	if !strings.Contains(logs.String(), `"level":"INFO","msg":"convert to PDF: context canceled","status":499`) {
		t.Errorf("logs = %s, want the failure as information", logs.String())
	}
}

// spanHandler tells whether the records it handles carry a span, which the
// logger of Gotenberg reads the trace ID from.
type spanHandler struct {
	slog.Handler
	traced bool
}

func (h *spanHandler) Handle(ctx context.Context, record slog.Record) error {
	h.traced = trace.SpanContextFromContext(ctx).IsValid()
	return h.Handler.Handle(ctx, record)
}

// TestWebhookMiddleware_Redirects pins that a delivery never succeeds without
// its file: the http package follows a 301 or a 302 with a GET that has no
// body, whose 200 used to pass for a delivery.
func TestWebhookMiddleware_Redirects(t *testing.T) {
	const (
		pdf     = "%PDF-1.7\nfake document"
		refused = "The webhook URL answered %s, a redirect that drops the file: use the final URL, or make this one answer 2xx, 307 or 308"
	)

	for _, tc := range []struct {
		name   string
		method string
		// statuses are the redirects from the webhook URL, one after the other.
		statuses []int
		// noLocation leaves the Location header out.
		noLocation   bool
		wantRequests []string
		wantError    string
	}{
		{
			name:         "301",
			method:       http.MethodPost,
			statuses:     []int{http.StatusMovedPermanently},
			wantRequests: []string{"POST /0 " + pdf},
			wantError:    fmt.Sprintf(refused, "301 Moved Permanently"),
		},
		{
			name:         "302",
			method:       http.MethodPost,
			statuses:     []int{http.StatusFound},
			wantRequests: []string{"POST /0 " + pdf},
			wantError:    fmt.Sprintf(refused, "302 Found"),
		},
		{
			name:         "302 of a PUT",
			method:       http.MethodPut,
			statuses:     []int{http.StatusFound},
			wantRequests: []string{"PUT /0 " + pdf},
			wantError:    fmt.Sprintf(refused, "302 Found"),
		},
		{
			name:         "302 without a location",
			method:       http.MethodPost,
			statuses:     []int{http.StatusFound},
			noLocation:   true,
			wantRequests: []string{"POST /0 " + pdf},
		},
		{
			name:         "307 then 308",
			method:       http.MethodPost,
			statuses:     []int{http.StatusTemporaryRedirect, http.StatusPermanentRedirect},
			wantRequests: []string{"POST /0 " + pdf, "POST /1 " + pdf, "POST /2 " + pdf},
		},
		{
			name:         "307 then 301",
			method:       http.MethodPost,
			statuses:     []int{http.StatusTemporaryRedirect, http.StatusMovedPermanently},
			wantRequests: []string{"POST /0 " + pdf, "POST /1 " + pdf},
			wantError:    fmt.Sprintf(refused, "301 Moved Permanently"),
		},
		{
			name:         "303 then 302",
			method:       http.MethodPost,
			statuses:     []int{http.StatusSeeOther, http.StatusFound},
			wantRequests: []string{"POST /0 " + pdf, "GET /1 ", "GET /2 "},
		},
		{
			name:         "endless 307",
			method:       http.MethodPost,
			statuses:     slices.Repeat([]int{http.StatusTemporaryRedirect}, 20),
			wantRequests: []string{"POST /0 " + pdf, "POST /1 " + pdf, "POST /2 " + pdf, "POST /3 " + pdf, "POST /4 " + pdf, "POST /5 " + pdf, "POST /6 " + pdf, "POST /7 " + pdf, "POST /8 " + pdf, "POST /9 " + pdf},
			wantError:    "The webhook URL answered 307 Temporary Redirect after 1 attempt",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var (
				requests []string
				event    struct {
					Event string `json:"event"`
					Error struct {
						Message string `json:"message"`
					} `json:"error"`
				}
			)
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				body, _ := io.ReadAll(r.Body)
				if r.URL.Path == "/events" {
					_ = json.Unmarshal(body, &event)
					return
				}

				requests = append(requests, fmt.Sprintf("%s %s %s", r.Method, r.URL.Path, body))
				hop, _ := strconv.Atoi(strings.TrimPrefix(r.URL.Path, "/"))
				if hop >= len(tc.statuses) {
					return
				}
				if !tc.noLocation {
					w.Header().Set("Location", fmt.Sprintf("/%d", hop+1))
				}
				w.WriteHeader(tc.statuses[hop])
			}))
			defer srv.Close()

			c, ctx, cancel := newWebhookContext(t, map[string]string{
				"Gotenberg-Webhook-Url":        srv.URL + "/0",
				"Gotenberg-Webhook-Events-Url": srv.URL + "/events",
				"Gotenberg-Webhook-Method":     tc.method,
			})
			defer cancel()

			next := func(_ *echo.Context) error {
				outputPath := filepath.Join(ctx.DirPath(), "out.pdf")
				err := os.WriteFile(outputPath, []byte(pdf), 0o600)
				if err != nil {
					return err
				}
				return ctx.AddOutputPaths(outputPath)
			}

			w := &Webhook{clientTimeout: 5 * time.Second, maxRetry: 2, retryMinWait: time.Millisecond, retryMaxWait: time.Millisecond, enableSyncMode: true}
			err := webhookMiddleware(w).Handler(next)(c)
			if !errors.Is(err, api.ErrNoOutputFile) {
				t.Fatalf("expected api.ErrNoOutputFile, got: %v", err)
			}

			if !slices.Equal(requests, tc.wantRequests) {
				t.Errorf("requests = %q, want %q", requests, tc.wantRequests)
			}
			wantEvent := "webhook.success"
			if tc.wantError != "" {
				wantEvent = "webhook.error"
			}
			if event.Event != wantEvent || event.Error.Message != tc.wantError {
				t.Errorf("event = %+v, want %s with the message %q", event, wantEvent, tc.wantError)
			}
		})
	}
}

// TestClient_SendEventRedirect checks that an event a redirect dropped is
// logged as a failure, as nothing else can report it.
func TestClient_SendEventRedirect(t *testing.T) {
	srv := httptest.NewServer(http.RedirectHandler("/moved", http.StatusMovedPermanently))
	defer srv.Close()

	var logs bytes.Buffer
	c := client{
		eventsUrl:       srv.URL + "/events?token=secret",
		deliveryTimeout: 5 * time.Second,
		client: &retryablehttp.Client{
			HTTPClient:   &http.Client{CheckRedirect: checkRedirect},
			CheckRetry:   retryablehttp.DefaultRetryPolicy,
			Backoff:      gotenberg.ClampedBackoff,
			ErrorHandler: giveUp,
		},
		logger: slog.New(slog.NewTextHandler(&logs, nil)),
	}
	c.sendEvent(context.Background(), "Gotenberg-Trace", "id", map[string]any{"event": "test"})

	want := fmt.Sprintf("send webhook event to '%s/events': got status '301 Moved Permanently', a redirect that drops the body of the request; use the final URL, or make this one answer 2xx, 307 or 308", srv.URL)
	if got := logs.String(); !strings.Contains(got, want) || !strings.Contains(got, "level=ERROR") || strings.Contains(got, "secret") {
		t.Errorf("logs = %s, want an error %q", got, want)
	}
}
