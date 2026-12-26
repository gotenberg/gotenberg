package api

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"maps"
	"mime"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/dlclark/regexp2/v2"
	"github.com/labstack/echo/v5"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/propagation"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"

	"github.com/gotenberg/gotenberg/v9/pkg/gotenberg"
)

// Propagate HTTP request context cancellation to processing modules to save resources
// https://github.com/gotenberg/gotenberg/issues/1455
func TestNewContext_Cancellation(t *testing.T) {
	e := echo.New()

	body := new(bytes.Buffer)
	writer := multipart.NewWriter(body)
	err := writer.Close()
	if err != nil {
		t.Fatalf("failed to close multipart writer: %v", err)
	}

	// Create a request with a cancellable context.
	reqCtx, cancelReq := context.WithCancel(context.Background())
	req := httptest.NewRequest(http.MethodPost, "/", body).WithContext(reqCtx)
	req.Header.Set("Content-Type", writer.FormDataContentType())

	rec := httptest.NewRecorder()
	c := e.NewContext(req, rec)

	logger := slog.New(slog.DiscardHandler)
	fs := gotenberg.NewFileSystem(new(gotenberg.OsMkdirAll))
	timeout := time.Duration(10) * time.Second
	downloadFromCfg := downloadFromConfig{
		disable: true,
	}

	ctx, cancel, err := newContext(c, logger, fs, timeout, gotenberg.Limit{}, downloadFromCfg, archiveConfig{})
	if err != nil {
		t.Fatalf("expected no error from newContext, got: %v", err)
	}
	defer cancel()

	// Verify initial state: context SHOULD NOT be done yet.
	select {
	case <-ctx.Done():
		t.Fatal("context should not be done immediately")
	default:
	}

	// Simulate Client Disconnect
	cancelReq()

	// Verify Propagation
	select {
	case <-ctx.Done():
		// Success! The context was cancelled.
		if ctx.Err() != context.Canceled {
			t.Errorf("expected context error to be 'context.Canceled', got: %v", ctx.Err())
		}
	case <-time.After(100 * time.Millisecond):
		t.Fatal("expected context to be cancelled after request context cancellation, but it timed out")
	}
}

// The debug log must name the form fields without leaking their values, such
// as a document password.
func TestNewContext_DebugLogOmitsFormValues(t *testing.T) {
	body := new(bytes.Buffer)
	writer := multipart.NewWriter(body)
	err := writer.WriteField("password", "s3cr3t")
	if err != nil {
		t.Fatalf("write password field: %v", err)
	}
	err = writer.Close()
	if err != nil {
		t.Fatalf("close multipart writer: %v", err)
	}

	req := httptest.NewRequest(http.MethodPost, "/forms/pdf/encrypt", body)
	req.Header.Set("Content-Type", writer.FormDataContentType())

	logs := new(bytes.Buffer)
	logger := slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	fs := gotenberg.NewFileSystem(new(gotenberg.OsMkdirAll))

	_, cancel, err := newContext(echo.New().NewContext(req, httptest.NewRecorder()), logger, fs, 10*time.Second, gotenberg.Limit{}, downloadFromConfig{disable: true}, archiveConfig{})
	if err != nil {
		t.Fatalf("newContext returned error: %v", err)
	}
	cancel()

	if strings.Contains(logs.String(), "s3cr3t") {
		t.Fatalf("the debug log leaks a form value: %s", logs.String())
	}
	if !strings.Contains(logs.String(), "password") {
		t.Fatalf("the debug log should name the form fields: %s", logs.String())
	}
}

// The working directory of a request holds the client's files: when its removal
// fails, the next request to end removes it.
func TestNewContext_NextRequestRemovesALeftWorkingDirectory(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root removes a file whatever the mode of its directory")
	}

	fs := gotenberg.NewFileSystem(new(gotenberg.OsMkdirAll))
	t.Cleanup(func() { _ = os.RemoveAll(fs.WorkingDirPath()) })

	start := func() (*Context, context.CancelFunc) {
		body := new(bytes.Buffer)
		writer := multipart.NewWriter(body)
		file, err := writer.CreateFormFile("files", "a.txt")
		if err != nil {
			t.Fatalf("create form file: %v", err)
		}
		_, _ = file.Write([]byte("hello"))
		_ = writer.Close()

		req := httptest.NewRequest(http.MethodPost, "/forms/pdf/merge", body)
		req.Header.Set("Content-Type", writer.FormDataContentType())

		ctx, cancel, err := newContext(echo.New().NewContext(req, httptest.NewRecorder()), slog.New(slog.DiscardHandler), fs, 10*time.Second, gotenberg.Limit{}, downloadFromConfig{disable: true}, archiveConfig{})
		if err != nil {
			t.Fatalf("newContext returned error: %v", err)
		}

		return ctx, cancel
	}

	left, cancelLeft := start()
	// Without write access to the directory, its files stay.
	err := os.Chmod(left.dirPath, 0o500) //nolint:gosec // G302: a directory needs its execute bit.
	if err != nil {
		t.Fatal(err)
	}
	cancelLeft()

	_, err = os.Stat(left.dirPath)
	if err != nil {
		t.Fatalf("want the removal to fail, got stat = %v", err)
	}

	// It cannot be removed yet, and must not be forgotten.
	_, cancel := start()
	cancel()

	err = os.Chmod(left.dirPath, 0o700) //nolint:gosec // G302: a directory needs its execute bit.
	if err != nil {
		t.Fatal(err)
	}

	_, cancel = start()
	cancel()

	entries, err := os.ReadDir(fs.WorkingDirPath())
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Errorf("working directories left: %v", entries)
	}
}

// Concurrent downloadFrom entries must not race on the shared maps
// (ctx.files, ctx.diskToOriginal). Run under -race
// to catch the data race; without -race a sufficient number of entries
// still surfaces "fatal error: concurrent map writes".
func TestNewContext_DownloadFromConcurrentMapWrites(t *testing.T) {
	const downloads = 64

	var ready sync.WaitGroup
	ready.Add(downloads)
	release := make(chan struct{})
	var releaseOnce sync.Once

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ready.Done()
		go func() {
			ready.Wait()
			releaseOnce.Do(func() { close(release) })
		}()
		<-release

		filename := fmt.Sprintf("download-%s.txt", r.URL.Query().Get("i"))
		w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, filename))
		_, _ = w.Write([]byte("downloaded"))
	}))
	defer server.Close()

	dls := make([]downloadFrom, downloads)
	for i := range dls {
		dls[i] = downloadFrom{
			Url: fmt.Sprintf("%s/file?i=%d", server.URL, i),
		}
	}

	payload, err := json.Marshal(dls)
	if err != nil {
		t.Fatalf("marshal downloadFrom payload: %v", err)
	}

	body := new(bytes.Buffer)
	writer := multipart.NewWriter(body)
	err = writer.WriteField("downloadFrom", string(payload))
	if err != nil {
		t.Fatalf("write downloadFrom field: %v", err)
	}
	err = writer.Close()
	if err != nil {
		t.Fatalf("close multipart writer: %v", err)
	}

	req := httptest.NewRequest(http.MethodPost, "/forms/libreoffice/convert", body)
	req.Header.Set("Content-Type", writer.FormDataContentType())

	echoCtx := echo.New().NewContext(req, httptest.NewRecorder())
	logger := slog.New(slog.DiscardHandler)
	fs := gotenberg.NewFileSystem(new(gotenberg.OsMkdirAll))
	downloadFromCfg := downloadFromConfig{
		maxRetry: 0,
	}

	ctx, cancel, err := newContext(echoCtx, logger, fs, 10*time.Second, gotenberg.Limit{}, downloadFromCfg, archiveConfig{})
	if err != nil {
		t.Fatalf("newContext returned error: %v", err)
	}
	defer cancel()

	if got := len(ctx.files); got != downloads {
		t.Fatalf("downloaded files = %d, want %d", got, downloads)
	}
	if got := len(ctx.diskToOriginal); got != downloads {
		t.Fatalf("diskToOriginal entries = %d, want %d", got, downloads)
	}
}

// A download carries the request's correlation ID, the one the client sent
// included, even over a downloadFrom entry's own header of the same name.
func TestNewContext_DownloadFromForwardsCorrelationId(t *testing.T) {
	var got atomic.Value
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got.Store(r.Header.Get("Gotenberg-Trace"))
		w.Header().Set("Content-Disposition", `attachment; filename="download.txt"`)
		_, _ = w.Write([]byte("downloaded"))
	}))
	defer server.Close()

	payload, err := json.Marshal([]downloadFrom{{
		Url:              server.URL,
		ExtraHttpHeaders: map[string]string{"Gotenberg-Trace": "entry"},
	}})
	if err != nil {
		t.Fatalf("marshal downloadFrom payload: %v", err)
	}

	body := new(bytes.Buffer)
	writer := multipart.NewWriter(body)
	err = writer.WriteField("downloadFrom", string(payload))
	if err != nil {
		t.Fatalf("write downloadFrom field: %v", err)
	}
	err = writer.Close()
	if err != nil {
		t.Fatalf("close multipart writer: %v", err)
	}

	req := httptest.NewRequest(http.MethodPost, "/forms/libreoffice/convert", body)
	req.Header.Set("Content-Type", writer.FormDataContentType())

	echoCtx := echo.New().NewContext(req, httptest.NewRecorder())
	echoCtx.Set("correlationIdHeader", "Gotenberg-Trace")
	echoCtx.Set("correlationId", "client")

	logger := slog.New(slog.DiscardHandler)
	fs := gotenberg.NewFileSystem(new(gotenberg.OsMkdirAll))

	_, cancel, err := newContext(echoCtx, logger, fs, 10*time.Second, gotenberg.Limit{}, downloadFromConfig{}, archiveConfig{})
	if err != nil {
		t.Fatalf("newContext returned error: %v", err)
	}
	defer cancel()

	if got, _ := got.Load().(string); got != "client" {
		t.Fatalf("Gotenberg-Trace = %q, want %q", got, "client")
	}
}

// A failed download cancels the ones still in flight instead of letting them
// run to --api-timeout (env API_TIMEOUT).
func TestNewContext_DownloadFromFailureCancelsSiblings(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/fail" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		<-r.Context().Done()
	}))
	defer server.Close()

	payload, err := json.Marshal([]downloadFrom{
		{Url: server.URL + "/hang"},
		{Url: server.URL + "/fail"},
	})
	if err != nil {
		t.Fatalf("marshal downloadFrom payload: %v", err)
	}

	body := new(bytes.Buffer)
	writer := multipart.NewWriter(body)
	err = writer.WriteField("downloadFrom", string(payload))
	if err != nil {
		t.Fatalf("write downloadFrom field: %v", err)
	}
	err = writer.Close()
	if err != nil {
		t.Fatalf("close multipart writer: %v", err)
	}

	req := httptest.NewRequest(http.MethodPost, "/forms/libreoffice/convert", body)
	req.Header.Set("Content-Type", writer.FormDataContentType())

	echoCtx := echo.New().NewContext(req, httptest.NewRecorder())
	logger := slog.New(slog.DiscardHandler)
	fs := gotenberg.NewFileSystem(new(gotenberg.OsMkdirAll))

	start := time.Now()
	_, cancel, err := newContext(echoCtx, logger, fs, 30*time.Second, gotenberg.Limit{}, downloadFromConfig{}, archiveConfig{})
	defer cancel()

	if err == nil {
		t.Fatal("expected an error from newContext, got nil")
	}
	if elapsed := time.Since(start); elapsed > 10*time.Second {
		t.Fatalf("newContext returned after %s, want the hanging download canceled", elapsed)
	}
}

// An oversized downloadFrom array must be rejected at the trust boundary with
// a 400, before any download goroutine is spawned.
// https://github.com/gotenberg/gotenberg/security/advisories/GHSA-6vqw-2jgm-4x88
func TestNewContext_DownloadFromMaxEntries(t *testing.T) {
	var hits atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.Header().Set("Content-Disposition", `attachment; filename="download.txt"`)
		_, _ = w.Write([]byte("downloaded"))
	}))
	defer server.Close()

	dls := make([]downloadFrom, 3)
	for i := range dls {
		dls[i] = downloadFrom{Url: fmt.Sprintf("%s/file?i=%d", server.URL, i)}
	}

	payload, err := json.Marshal(dls)
	if err != nil {
		t.Fatalf("marshal downloadFrom payload: %v", err)
	}

	body := new(bytes.Buffer)
	writer := multipart.NewWriter(body)
	err = writer.WriteField("downloadFrom", string(payload))
	if err != nil {
		t.Fatalf("write downloadFrom field: %v", err)
	}
	err = writer.Close()
	if err != nil {
		t.Fatalf("close multipart writer: %v", err)
	}

	req := httptest.NewRequest(http.MethodPost, "/forms/libreoffice/convert", body)
	req.Header.Set("Content-Type", writer.FormDataContentType())

	echoCtx := echo.New().NewContext(req, httptest.NewRecorder())
	logger := slog.New(slog.DiscardHandler)
	fs := gotenberg.NewFileSystem(new(gotenberg.OsMkdirAll))
	downloadFromCfg := downloadFromConfig{maxEntries: 2}

	_, cancel, err := newContext(echoCtx, logger, fs, 10*time.Second, gotenberg.Limit{}, downloadFromCfg, archiveConfig{})
	if cancel != nil {
		defer cancel()
	}
	if err == nil {
		t.Fatal("newContext returned no error, want a 400 for too many entries")
	}

	var httpErr HttpError
	if !errors.As(err, &httpErr) {
		t.Fatalf("error %v is not an HttpError", err)
	}
	if status, _ := httpErr.HttpError(); status != http.StatusBadRequest {
		t.Fatalf("HTTP status = %d, want %d", status, http.StatusBadRequest)
	}
	if got := hits.Load(); got != 0 {
		t.Fatalf("server hits = %d, want 0 (rejected before any download)", got)
	}
}

// The number of in-flight downloadFrom fetches must never exceed the
// configured concurrency limit, regardless of array length.
// https://github.com/gotenberg/gotenberg/security/advisories/GHSA-6vqw-2jgm-4x88
func TestNewContext_DownloadFromMaxConcurrency(t *testing.T) {
	const (
		downloads      = 8
		maxConcurrency = 2
	)

	var current, peak atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		inFlight := current.Add(1)
		for {
			observed := peak.Load()
			if inFlight <= observed || peak.CompareAndSwap(observed, inFlight) {
				break
			}
		}
		time.Sleep(20 * time.Millisecond)
		current.Add(-1)

		filename := fmt.Sprintf("download-%s.txt", r.URL.Query().Get("i"))
		w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, filename))
		_, _ = w.Write([]byte("downloaded"))
	}))
	defer server.Close()

	dls := make([]downloadFrom, downloads)
	for i := range dls {
		dls[i] = downloadFrom{Url: fmt.Sprintf("%s/file?i=%d", server.URL, i)}
	}

	payload, err := json.Marshal(dls)
	if err != nil {
		t.Fatalf("marshal downloadFrom payload: %v", err)
	}

	body := new(bytes.Buffer)
	writer := multipart.NewWriter(body)
	err = writer.WriteField("downloadFrom", string(payload))
	if err != nil {
		t.Fatalf("write downloadFrom field: %v", err)
	}
	err = writer.Close()
	if err != nil {
		t.Fatalf("close multipart writer: %v", err)
	}

	req := httptest.NewRequest(http.MethodPost, "/forms/libreoffice/convert", body)
	req.Header.Set("Content-Type", writer.FormDataContentType())

	echoCtx := echo.New().NewContext(req, httptest.NewRecorder())
	logger := slog.New(slog.DiscardHandler)
	fs := gotenberg.NewFileSystem(new(gotenberg.OsMkdirAll))
	downloadFromCfg := downloadFromConfig{maxConcurrency: maxConcurrency}

	ctx, cancel, err := newContext(echoCtx, logger, fs, 10*time.Second, gotenberg.Limit{}, downloadFromCfg, archiveConfig{})
	if err != nil {
		t.Fatalf("newContext returned error: %v", err)
	}
	defer cancel()

	if got := len(ctx.files); got != downloads {
		t.Fatalf("downloaded files = %d, want %d", got, downloads)
	}
	if got := peak.Load(); got > maxConcurrency {
		t.Fatalf("peak concurrency = %d, want <= %d", got, maxConcurrency)
	}
}

func TestSanitizeFilename(t *testing.T) {
	for _, tc := range []struct {
		scenario string
		input    string
		expect   string
	}{
		{
			scenario: "plain filename is unchanged",
			input:    "report.pdf",
			expect:   "report.pdf",
		},
		{
			scenario: "POSIX traversal is stripped",
			input:    "../../etc/passwd",
			expect:   "passwd",
		},
		{
			scenario: "Windows traversal with backslashes is stripped",
			input:    `..\..\..\..\Windows\System32\evil.pdf`,
			expect:   "evil.pdf",
		},
		{
			scenario: "mixed separators take the last segment",
			input:    `foo/bar\baz.pdf`,
			expect:   "baz.pdf",
		},
		{
			scenario: "control characters are dropped",
			input:    "evil\x00\x07\x1f\x7f.pdf",
			expect:   "evil.pdf",
		},
		{
			scenario: "NFC normalization collapses decomposed sequences",
			// "e" + combining acute accent -> precomposed "é".
			input:  "café.pdf",
			expect: "café.pdf",
		},
		{
			scenario: "trailing backslash yields empty name",
			input:    `foo\`,
			expect:   "",
		},
		{
			scenario: "empty input yields empty name",
			input:    "",
			expect:   "",
		},
	} {
		t.Run(tc.scenario, func(t *testing.T) {
			got := SanitizeFilename(tc.input)
			if got != tc.expect {
				t.Errorf("SanitizeFilename(%q) = %q, want %q", tc.input, got, tc.expect)
			}
		})
	}
}

func TestContext_FileCount(t *testing.T) {
	ctx := &Context{}
	if got := ctx.FileCount(); got != 0 {
		t.Errorf("expected 0 files, got %d", got)
	}

	ctx.files = map[string]string{
		"index.html":  "/work/index.html",
		"header.html": "/work/header.html",
		"styles.css":  "/work/styles.css",
	}
	if got := ctx.FileCount(); got != 3 {
		t.Errorf("expected 3 files, got %d", got)
	}
}

// A hostile origin must not choose how long Gotenberg waits.
// [retryablehttp.DefaultBackoff] returns a Retry-After header verbatim for 429
// and 503, and the wait between attempts is a select on the request context.
// Building the request without a context therefore pinned the goroutine, its
// connection, and its working directory for the attacker's chosen duration,
// well past --api-timeout (env API_TIMEOUT).
func TestNewContext_DownloadFromHostileRetryAfterIsBounded(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Retry-After", "3600")
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	defer server.Close()

	payload, err := json.Marshal([]downloadFrom{{Url: server.URL + "/file"}})
	if err != nil {
		t.Fatalf("marshal downloadFrom payload: %v", err)
	}

	body := new(bytes.Buffer)
	writer := multipart.NewWriter(body)
	err = writer.WriteField("downloadFrom", string(payload))
	if err != nil {
		t.Fatalf("write downloadFrom field: %v", err)
	}
	err = writer.Close()
	if err != nil {
		t.Fatalf("close multipart writer: %v", err)
	}

	req := httptest.NewRequest(http.MethodPost, "/forms/libreoffice/convert", body)
	req.Header.Set("Content-Type", writer.FormDataContentType())

	echoCtx := echo.New().NewContext(req, httptest.NewRecorder())
	logger := slog.New(slog.DiscardHandler)
	fs := gotenberg.NewFileSystem(new(gotenberg.OsMkdirAll))

	const timeout = 500 * time.Millisecond

	start := time.Now()
	_, cancel, err := newContext(echoCtx, logger, fs, timeout, gotenberg.Limit{}, downloadFromConfig{maxRetry: 2}, archiveConfig{})
	elapsed := time.Since(start)
	if cancel != nil {
		defer cancel()
	}

	if err == nil {
		t.Fatal("expected newContext to fail against an origin that only answers 429")
	}
	// Generous: the deadline is 500ms and Retry-After asks for an hour. Any
	// value in seconds means the remote is still in control.
	if elapsed > 10*time.Second {
		t.Fatalf("newContext took %s with Retry-After 3600; --api-timeout must bound it", elapsed)
	}
}

// An entry that starts after the deadline has passed must fail closed. It used
// to derive a negative client timeout, which [http.Client] reads as no
// deadline at all, leaving the download unbounded.
func TestNewContext_DownloadFromExpiredBudgetFailsClosed(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		<-r.Context().Done()
	}))
	defer server.Close()

	// Two entries, serialized by the concurrency limit, so the second one
	// starts once the first has burned the whole budget.
	payload, err := json.Marshal([]downloadFrom{
		{Url: server.URL + "/first"},
		{Url: server.URL + "/second"},
	})
	if err != nil {
		t.Fatalf("marshal downloadFrom payload: %v", err)
	}

	body := new(bytes.Buffer)
	writer := multipart.NewWriter(body)
	err = writer.WriteField("downloadFrom", string(payload))
	if err != nil {
		t.Fatalf("write downloadFrom field: %v", err)
	}
	err = writer.Close()
	if err != nil {
		t.Fatalf("close multipart writer: %v", err)
	}

	req := httptest.NewRequest(http.MethodPost, "/forms/libreoffice/convert", body)
	req.Header.Set("Content-Type", writer.FormDataContentType())

	echoCtx := echo.New().NewContext(req, httptest.NewRecorder())
	logger := slog.New(slog.DiscardHandler)
	fs := gotenberg.NewFileSystem(new(gotenberg.OsMkdirAll))

	done := make(chan error, 1)
	go func() {
		_, cancel, err := newContext(echoCtx, logger, fs, 400*time.Millisecond, gotenberg.Limit{}, downloadFromConfig{
			maxRetry:       0,
			maxConcurrency: 1,
		}, archiveConfig{})
		if cancel != nil {
			cancel()
		}
		done <- err
	}()

	select {
	case err := <-done:
		if err == nil {
			t.Fatal("expected newContext to fail against a stalling origin")
		}
	case <-time.After(15 * time.Second):
		t.Fatal("newContext never returned: an entry starting past the deadline built an unbounded client")
	}
}

func TestDecodeArray(t *testing.T) {
	for _, tc := range []struct {
		scenario   string
		raw        string
		maxEntries int
		expectErr  error
		expectLen  int
	}{
		{"empty array", `[]`, 10, nil, 0},
		{"under the limit", `[{"url":"http://a"},{"url":"http://b"}]`, 10, nil, 2},
		{"exactly the limit", `[{"url":"http://a"},{"url":"http://b"}]`, 2, nil, 2},
		{"over the limit", `[{"url":"http://a"},{"url":"http://b"}]`, 1, errTooManyEntries, 0},
		{"no limit", `[{"url":"http://a"},{"url":"http://b"}]`, 0, nil, 2},
		{"not an array", `{"url":"http://a"}`, 10, nil, 0},
		{"malformed", `[{"url":`, 10, nil, 0},
		{"not json", `nope`, 10, nil, 0},
		{"null", `null`, 10, nil, 0},
		{"cut short", `[{"url":"http://a"}`, 10, nil, 0},
		{"followed by something", `[{"url":"http://a"}]]`, 10, nil, 0},
	} {
		t.Run(tc.scenario, func(t *testing.T) {
			dls, err := decodeArray[downloadFrom](tc.raw, tc.maxEntries)

			if tc.expectErr != nil {
				if !errors.Is(err, tc.expectErr) {
					t.Fatalf("error = %v, want %v", err, tc.expectErr)
				}
				return
			}
			if slices.Contains([]string{"not an array", "malformed", "not json", "cut short", "followed by something"}, tc.scenario) {
				if err == nil {
					t.Fatalf("expected an error for %q", tc.raw)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if len(dls) != tc.expectLen {
				t.Fatalf("decoded %d entries, want %d", len(dls), tc.expectLen)
			}
		})
	}
}

// A compact array costs three bytes per entry on the wire and expands by
// roughly seventy times once unmarshalled. Decoding must stop at the limit
// rather than materialize the whole array and count afterwards.
func TestDecodeArray_StopsBeforeMaterializingTheArray(t *testing.T) {
	const entries = 2_000_000

	raw := "[" + strings.Repeat("{},", entries) + "{}]"

	var before, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)

	_, err := decodeArray[downloadFrom](raw, 1000)

	runtime.ReadMemStats(&after)

	if !errors.Is(err, errTooManyEntries) {
		t.Fatalf("error = %v, want errTooManyEntries", err)
	}

	// json.Unmarshal on the same input allocates hundreds of MiB. Bounded
	// decoding should stay in the low single-digit MiB, so this threshold is
	// deliberately loose and still fails loudly on a regression.
	allocated := after.TotalAlloc - before.TotalAlloc
	if allocated > 32<<20 {
		t.Fatalf("decoding allocated %d MiB for a %d-entry array, want the limit to bound it", allocated>>20, entries)
	}
	t.Logf("allocated %d KiB decoding a %d-entry array with a limit of 1000", allocated>>10, entries)
}

// An asynchronous conversion outlives the [echo.Context]. Echo returns that
// context to a sync.Pool as soon as the handler returns, and
// outputFilenameMiddleware runs in srv.Pre on every request, including
// /health, so a later request overwrites the store. Reading the output
// filename from it after the fact returned another caller's value.
func TestContext_OutputFilename_SurvivesEchoContextRecycling(t *testing.T) {
	body := new(bytes.Buffer)
	writer := multipart.NewWriter(body)
	err := writer.Close()
	if err != nil {
		t.Fatalf("close multipart writer: %v", err)
	}

	req := httptest.NewRequest(http.MethodPost, "/forms/libreoffice/convert", body)
	req.Header.Set("Content-Type", writer.FormDataContentType())

	echoCtx := echo.New().NewContext(req, httptest.NewRecorder())
	// What outputFilenameMiddleware does for this request.
	echoCtx.Set("outputFilename", "victim")

	logger := slog.New(slog.DiscardHandler)
	fs := gotenberg.NewFileSystem(new(gotenberg.OsMkdirAll))

	ctx, cancel, err := newContext(echoCtx, logger, fs, 10*time.Second, gotenberg.Limit{}, downloadFromConfig{disable: true}, archiveConfig{})
	if err != nil {
		t.Fatalf("newContext returned error: %v", err)
	}
	defer cancel()

	// Echo recycles the context and another request claims the store.
	echoCtx.Set("outputFilename", "attacker-controlled")

	if got := ctx.OutputFilename("/tmp/out.pdf"); got != "victim.pdf" {
		t.Fatalf("OutputFilename = %q, want %q", got, "victim.pdf")
	}
}

// A recycled context has a nil store, so the previous unguarded type assertion
// could panic. The snapshot must tolerate an absent value.
func TestContext_OutputFilename_NoHeader(t *testing.T) {
	body := new(bytes.Buffer)
	writer := multipart.NewWriter(body)
	err := writer.Close()
	if err != nil {
		t.Fatalf("close multipart writer: %v", err)
	}

	req := httptest.NewRequest(http.MethodPost, "/forms/libreoffice/convert", body)
	req.Header.Set("Content-Type", writer.FormDataContentType())

	// No Set call at all: the store holds nothing for "outputFilename".
	echoCtx := echo.New().NewContext(req, httptest.NewRecorder())

	logger := slog.New(slog.DiscardHandler)
	fs := gotenberg.NewFileSystem(new(gotenberg.OsMkdirAll))

	ctx, cancel, err := newContext(echoCtx, logger, fs, 10*time.Second, gotenberg.Limit{}, downloadFromConfig{disable: true}, archiveConfig{})
	if err != nil {
		t.Fatalf("newContext returned error: %v", err)
	}
	defer cancel()

	if got := ctx.OutputFilename("/tmp/out.pdf"); got != "out.pdf" {
		t.Fatalf("OutputFilename = %q, want the original filename %q", got, "out.pdf")
	}
}

func TestSafeExt(t *testing.T) {
	for _, tc := range []struct {
		scenario string
		filename string
		want     string
	}{
		{"ordinary extension", "report.pdf", ".pdf"},
		{"no extension", "report", ""},
		{"at the limit", "a." + strings.Repeat("x", maxDiskExtLength-1), "." + strings.Repeat("x", maxDiskExtLength-1)},
		{"over the limit is dropped", "a." + strings.Repeat("x", 300), ""},
	} {
		t.Run(tc.scenario, func(t *testing.T) {
			got := safeExt(tc.filename)
			if got != tc.want {
				t.Fatalf("safeExt(%q) = %q, want %q", tc.filename, got, tc.want)
			}
			// A UUID stem is 36 characters. The whole disk name must stay
			// under NAME_MAX.
			if len(got)+36 > 255 {
				t.Fatalf("disk name would be %d characters, over NAME_MAX", len(got)+36)
			}
		})
	}
}

// An upload whose extension exceeds NAME_MAX used to fail os.Create and return
// a bare 500. The extension is bounded, and the original name survives in
// diskToOriginal.
func TestNewContext_LongExtensionIsAccepted(t *testing.T) {
	filename := "invoice." + strings.Repeat("x", 300)

	body := new(bytes.Buffer)
	writer := multipart.NewWriter(body)
	part, err := writer.CreateFormFile("files", filename)
	if err != nil {
		t.Fatalf("create multipart file: %v", err)
	}
	_, err = part.Write([]byte("%PDF-1.4"))
	if err != nil {
		t.Fatalf("write multipart file: %v", err)
	}
	err = writer.Close()
	if err != nil {
		t.Fatalf("close multipart writer: %v", err)
	}

	req := httptest.NewRequest(http.MethodPost, "/forms/libreoffice/convert", body)
	req.Header.Set("Content-Type", writer.FormDataContentType())

	echoCtx := echo.New().NewContext(req, httptest.NewRecorder())
	logger := slog.New(slog.DiscardHandler)
	fs := gotenberg.NewFileSystem(new(gotenberg.OsMkdirAll))

	ctx, cancel, err := newContext(echoCtx, logger, fs, 10*time.Second, gotenberg.Limit{}, downloadFromConfig{disable: true}, archiveConfig{})
	if cancel != nil {
		defer cancel()
	}
	if err != nil {
		t.Fatalf("newContext returned error for a long extension: %v", err)
	}
	if got := len(ctx.files); got != 1 {
		t.Fatalf("files = %d, want 1", got)
	}
}

// A filename that cannot become a symlink (too long, "..", "/") must not fail
// the request. The symlink loop is best-effort, but its error escaped through
// the shared err variable, and ctx.files iterates randomly, so byte-identical
// requests gave different HTTP outcomes.
func TestNewContext_UnsymlinkableFilenameStillSucceeds(t *testing.T) {
	for _, filename := range []string{
		strings.Repeat("a", 300) + ".txt",
		"..",
		"/",
	} {
		t.Run(filename[:min(len(filename), 12)], func(t *testing.T) {
			body := new(bytes.Buffer)
			writer := multipart.NewWriter(body)
			part, err := writer.CreateFormFile("files", filename)
			if err != nil {
				t.Fatalf("create multipart file: %v", err)
			}
			_, err = part.Write([]byte("%PDF-1.4"))
			if err != nil {
				t.Fatalf("write multipart file: %v", err)
			}
			err = writer.Close()
			if err != nil {
				t.Fatalf("close multipart writer: %v", err)
			}

			req := httptest.NewRequest(http.MethodPost, "/forms/libreoffice/convert", body)
			req.Header.Set("Content-Type", writer.FormDataContentType())

			echoCtx := echo.New().NewContext(req, httptest.NewRecorder())
			logger := slog.New(slog.DiscardHandler)
			fs := gotenberg.NewFileSystem(new(gotenberg.OsMkdirAll))

			_, cancel, err := newContext(echoCtx, logger, fs, 10*time.Second, gotenberg.Limit{}, downloadFromConfig{disable: true}, archiveConfig{})
			if cancel != nil {
				defer cancel()
			}
			if err != nil {
				t.Fatalf("newContext failed on a best-effort symlink for %q: %v", filename, err)
			}
		})
	}
}

// Two uploads sharing a filename must both reach the conversion. The second
// used to overwrite the first in ctx.files, so one file was silently dropped
// while both stayed on disk and counted against the body limit.
func TestNewContext_DuplicateFilenamesAreBothKept(t *testing.T) {
	body := new(bytes.Buffer)
	writer := multipart.NewWriter(body)
	for _, content := range []string{"FIRST", "SECOND"} {
		part, err := writer.CreateFormFile("files", "doc.pdf")
		if err != nil {
			t.Fatalf("create multipart file: %v", err)
		}
		_, err = part.Write([]byte(content))
		if err != nil {
			t.Fatalf("write multipart file: %v", err)
		}
	}
	err := writer.Close()
	if err != nil {
		t.Fatalf("close multipart writer: %v", err)
	}

	req := httptest.NewRequest(http.MethodPost, "/forms/pdf/merge", body)
	req.Header.Set("Content-Type", writer.FormDataContentType())

	echoCtx := echo.New().NewContext(req, httptest.NewRecorder())
	logger := slog.New(slog.DiscardHandler)
	fs := gotenberg.NewFileSystem(new(gotenberg.OsMkdirAll))

	ctx, cancel, err := newContext(echoCtx, logger, fs, 10*time.Second, gotenberg.Limit{}, downloadFromConfig{disable: true}, archiveConfig{})
	if err != nil {
		t.Fatalf("newContext returned error: %v", err)
	}
	defer cancel()

	if got := len(ctx.files); got != 2 {
		t.Fatalf("ctx.files = %d entries, want 2: a duplicate filename dropped a file", got)
	}

	// The two maps must agree, and both files must be distinct on disk.
	seen := make(map[string]struct{})
	for _, path := range ctx.files {
		if _, ok := ctx.diskToOriginal[path]; !ok {
			t.Fatalf("path %q has no diskToOriginal entry", path)
		}
		seen[path] = struct{}{}
	}
	if len(seen) != 2 {
		t.Fatalf("distinct disk paths = %d, want 2", len(seen))
	}
}

// Files of the same name under several form fields merge in the order of the
// fields, whatever order the parser gives them in: the downloads first, the
// archives last.
func TestNewContext_FilesOfSeveralFieldsKeepOneOrder(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("downloaded"))
	}))
	defer server.Close()

	// Numbered fields come first, as numbered filenames do.
	want := []string{"downloaded", "files2", "files10", "files #1", "files #2", "archived"}

	for range 20 {
		body := new(bytes.Buffer)
		writer := multipart.NewWriter(body)
		for _, file := range []struct{ field, filename, content string }{
			{"files10", "doc.pdf", "files10"},
			{ArchivesFormField, "docs.zip", string(buildZip(t, zipEntry{name: "doc.pdf", content: []byte("archived")}))},
			{"files", "doc.pdf", "files #1"},
			{"files2", "doc.pdf", "files2"},
			{"files", "doc.pdf", "files #2"},
		} {
			part, err := writer.CreateFormFile(file.field, file.filename)
			if err != nil {
				t.Fatalf("create multipart file: %v", err)
			}
			_, err = io.WriteString(part, file.content)
			if err != nil {
				t.Fatalf("write multipart file: %v", err)
			}
		}
		err := writer.WriteField(DownloadFromFormField, fmt.Sprintf(`[{"url":"%s/doc.pdf"}]`, server.URL))
		if err != nil {
			t.Fatalf("write downloadFrom field: %v", err)
		}
		err = writer.Close()
		if err != nil {
			t.Fatalf("close multipart writer: %v", err)
		}

		req := httptest.NewRequest(http.MethodPost, "/forms/pdf/merge", body)
		req.Header.Set("Content-Type", writer.FormDataContentType())
		echoCtx := echo.New().NewContext(req, httptest.NewRecorder())
		fs := gotenberg.NewFileSystem(new(gotenberg.OsMkdirAll))

		ctx, cancel, err := newContext(echoCtx, slog.New(slog.DiscardHandler), fs, 10*time.Second, gotenberg.Limit{}, downloadFromConfig{}, archiveConfig{maxEntries: 10, maxRatio: 100})
		if err != nil {
			t.Fatalf("newContext returned error: %v", err)
		}
		defer cancel()

		var paths []string
		err = ctx.FormData().MandatoryPaths([]string{".pdf"}, &paths).Validate()
		if err != nil {
			t.Fatalf("bind paths: %v", err)
		}

		var got []string
		for _, path := range paths {
			content, err := os.ReadFile(path)
			if err != nil {
				t.Fatalf("read file: %v", err)
			}
			got = append(got, string(content))
		}
		if !slices.Equal(got, want) {
			t.Fatalf("files = %q, want %q", got, want)
		}
	}
}

func TestContext_UniqueFilename(t *testing.T) {
	add := func(ctx *Context, name string) string {
		unique := ctx.uniqueFilename(name)
		ctx.files[unique] = "/disk/" + unique

		return unique
	}

	t.Run("numbers each repeat in turn", func(t *testing.T) {
		ctx := &Context{files: map[string]string{}}

		var got []string
		for range 4 {
			got = append(got, add(ctx, "doc.pdf"))
		}
		got = append(got, add(ctx, "noext"), add(ctx, "noext"))

		want := []string{"doc.pdf", "doc (2).pdf", "doc (3).pdf", "doc (4).pdf", "noext", "noext (2)"}
		if !slices.Equal(got, want) {
			t.Fatalf("names = %v, want %v", got, want)
		}
	})

	t.Run("skips a number a file already carries", func(t *testing.T) {
		ctx := &Context{files: map[string]string{"doc.pdf": "/disk/1", "doc (2).pdf": "/disk/2", "doc (4).pdf": "/disk/4"}}

		got := []string{add(ctx, "doc.pdf"), add(ctx, "doc.pdf")}
		ctx.files["doc (6).pdf"] = "/disk/6"
		got = append(got, add(ctx, "doc.pdf"))

		want := []string{"doc (3).pdf", "doc (5).pdf", "doc (7).pdf"}
		if !slices.Equal(got, want) {
			t.Fatalf("names = %v, want %v", got, want)
		}
	})

	t.Run("many repeats stay linear", func(t *testing.T) {
		const n = 50_000

		ctx := &Context{files: map[string]string{}}

		start := time.Now()
		for range n {
			add(ctx, "doc.pdf")
		}

		if len(ctx.files) != n {
			t.Fatalf("files = %d, want %d distinct names", len(ctx.files), n)
		}

		// Probing from 2 on every repeat takes 1.25 billion lookups.
		if elapsed := time.Since(start); elapsed > 10*time.Second {
			t.Fatalf("%d repeats took %s, want well under a second", n, elapsed)
		}
	})
}

// A redirect target is filtered inside the HTTP client, so the policy verdict
// surfaces from client.Do rather than from the pre-flight check. It used to be
// interpolated into the response body, so a redirect described the allow-list,
// the deny-list or the IP policy where the first hop returns a generic 403.
func TestNewContext_DownloadFromRedirectVerdictStaysGeneric(t *testing.T) {
	private := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Disposition", `attachment; filename="secret.txt"`)
		_, _ = w.Write([]byte("internal"))
	}))
	defer private.Close()

	redirector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, private.URL+"/secret", http.StatusFound)
	}))
	defer redirector.Close()

	payload, err := json.Marshal([]downloadFrom{{Url: redirector.URL + "/start"}})
	if err != nil {
		t.Fatalf("marshal downloadFrom payload: %v", err)
	}

	body := new(bytes.Buffer)
	writer := multipart.NewWriter(body)
	err = writer.WriteField("downloadFrom", string(payload))
	if err != nil {
		t.Fatalf("write downloadFrom field: %v", err)
	}
	err = writer.Close()
	if err != nil {
		t.Fatalf("close multipart writer: %v", err)
	}

	req := httptest.NewRequest(http.MethodPost, "/forms/libreoffice/convert", body)
	req.Header.Set("Content-Type", writer.FormDataContentType())

	echoCtx := echo.New().NewContext(req, httptest.NewRecorder())
	logger := slog.New(slog.DiscardHandler)
	fs := gotenberg.NewFileSystem(new(gotenberg.OsMkdirAll))

	// The first hop is allowed, the redirect target is denied by the deny-list.
	denyList := []*regexp2.Regexp{regexp2.MustCompile("^"+regexp.QuoteMeta(private.URL), regexp2.None)}

	_, cancel, err := newContext(echoCtx, logger, fs, 10*time.Second, gotenberg.Limit{}, downloadFromConfig{
		outbound: gotenberg.OutboundPolicy{DenyList: denyList},
		maxRetry: 0,
	}, archiveConfig{})
	if cancel != nil {
		defer cancel()
	}
	if err == nil {
		t.Fatal("expected the redirect to a denied host to fail")
	}

	status, message := ParseError(err)
	if status != http.StatusForbidden {
		t.Fatalf("status = %d, want %d: a filtered redirect must answer like a filtered first hop", status, http.StatusForbidden)
	}
	if message != http.StatusText(http.StatusForbidden) {
		t.Fatalf("message = %q, want the generic %q", message, http.StatusText(http.StatusForbidden))
	}
	// The response must not name the policy, the pattern, or the blocked host.
	for _, leak := range []string{"denied list", "allowed list", "non-public", "expression", private.URL} {
		if strings.Contains(message, leak) {
			t.Fatalf("response message %q leaks %q", message, leak)
		}
	}
}

type countingReadCloser struct {
	r io.Reader
	n int64
}

func (c *countingReadCloser) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.n += int64(n)
	return n, err
}

func (*countingReadCloser) Close() error { return nil }

// The body limit must stop the multipart parser itself. It used to apply
// only after the parser had read the whole request and spooled file parts
// to disk.
func TestNewContext_BodyLimitBoundsIngress(t *testing.T) {
	body := new(bytes.Buffer)
	writer := multipart.NewWriter(body)
	err := writer.WriteField("foo", "bar")
	if err != nil {
		t.Fatalf("write multipart field: %v", err)
	}
	part, err := writer.CreateFormFile("files", "large.bin")
	if err != nil {
		t.Fatalf("create multipart file: %v", err)
	}
	_, err = part.Write(bytes.Repeat([]byte("A"), 2<<20))
	if err != nil {
		t.Fatalf("write multipart file: %v", err)
	}
	err = writer.Close()
	if err != nil {
		t.Fatalf("close multipart writer: %v", err)
	}
	size := int64(body.Len())

	for _, tc := range []struct {
		scenario         string
		bodyLimit        int64
		knownLength      bool
		expectErr        bool
		maxBytesConsumed int64
	}{
		{scenario: "known length over the limit is rejected before reading", bodyLimit: 1024, knownLength: true, expectErr: true, maxBytesConsumed: 0},
		{scenario: "unknown length over the limit stops at the limit", bodyLimit: 1024, knownLength: false, expectErr: true, maxBytesConsumed: 1024 + 1},
		{scenario: "unknown length one byte over the limit", bodyLimit: size - 1, knownLength: false, expectErr: true, maxBytesConsumed: size},
		{scenario: "body exactly at the limit", bodyLimit: size, knownLength: true, expectErr: false},
		{scenario: "body exactly at the limit with unknown length", bodyLimit: size, knownLength: false, expectErr: false},
		{scenario: "no limit", bodyLimit: 0, knownLength: false, expectErr: false},
	} {
		t.Run(tc.scenario, func(t *testing.T) {
			counted := &countingReadCloser{r: bytes.NewReader(body.Bytes())}
			req := httptest.NewRequest(http.MethodPost, "/forms/pdf/merge", nil)
			req.Body = counted
			req.ContentLength = -1
			if tc.knownLength {
				req.ContentLength = size
			}
			req.Header.Set("Content-Type", writer.FormDataContentType())

			echoCtx := echo.New().NewContext(req, httptest.NewRecorder())
			logger := slog.New(slog.DiscardHandler)
			fs := gotenberg.NewFileSystem(new(gotenberg.OsMkdirAll))

			_, cancel, err := newContext(echoCtx, logger, fs, 10*time.Second, gotenberg.NewLimit(gotenberg.SizeLimit, tc.bodyLimit), downloadFromConfig{disable: true}, archiveConfig{})
			if cancel != nil {
				defer cancel()
			}

			if !tc.expectErr {
				if err != nil {
					t.Fatalf("newContext returned error: %v", err)
				}
				if counted.n != size {
					t.Fatalf("consumed %d bytes, want %d", counted.n, size)
				}
				return
			}

			if err == nil {
				t.Fatal("expected the body limit to reject the request")
			}
			var httpErr HttpError
			if !errors.As(err, &httpErr) {
				t.Fatalf("expected an HttpError, got: %v", err)
			}
			if status, _ := httpErr.HttpError(); status != http.StatusRequestEntityTooLarge {
				t.Fatalf("status = %d, want %d", status, http.StatusRequestEntityTooLarge)
			}
			if counted.n > tc.maxBytesConsumed {
				t.Fatalf("consumed %d/%d bytes before rejection, want at most %d", counted.n, size, tc.maxBytesConsumed)
			}
		})
	}
}

// A downloadFrom host that does not resolve answers 400 naming the entry and
// the host: unlike a policy refusal, it says nothing of the filters.
func TestNewContext_DownloadFromUnresolvableHost(t *testing.T) {
	payload, err := json.Marshal([]downloadFrom{{Url: "http://nope.invalid/file.txt"}})
	if err != nil {
		t.Fatalf("marshal downloadFrom payload: %v", err)
	}

	body := new(bytes.Buffer)
	writer := multipart.NewWriter(body)
	err = writer.WriteField("downloadFrom", string(payload))
	if err != nil {
		t.Fatalf("write downloadFrom field: %v", err)
	}
	err = writer.Close()
	if err != nil {
		t.Fatalf("close multipart writer: %v", err)
	}

	req := httptest.NewRequest(http.MethodPost, "/forms/libreoffice/convert", body)
	req.Header.Set("Content-Type", writer.FormDataContentType())

	echoCtx := echo.New().NewContext(req, httptest.NewRecorder())
	logger := slog.New(slog.DiscardHandler)
	fs := gotenberg.NewFileSystem(new(gotenberg.OsMkdirAll))

	_, cancel, err := newContext(echoCtx, logger, fs, 10*time.Second, gotenberg.Limit{}, downloadFromConfig{maxRetry: 0}, archiveConfig{})
	if cancel != nil {
		defer cancel()
	}

	status, message := ParseError(err)
	want := "Invalid form data: form field 'downloadFrom' entry 0 is invalid (the host 'nope.invalid' does not resolve)"
	if status != http.StatusBadRequest || message != want {
		t.Fatalf("got %d %q, want 400 %q", status, message, want)
	}
}

// A downloadFrom URL that is no absolute http or https URL with a host answers
// 400 naming the entry, before any request.
func TestNewContext_DownloadFromNonWebURL(t *testing.T) {
	for _, rawURL := range []string{"ftp://example.com/a.pdf", "not a url", "file:///etc/passwd", "http:///a.pdf"} {
		t.Run(rawURL, func(t *testing.T) {
			payload, err := json.Marshal([]downloadFrom{{Url: rawURL}})
			if err != nil {
				t.Fatalf("marshal downloadFrom payload: %v", err)
			}

			body := new(bytes.Buffer)
			writer := multipart.NewWriter(body)
			err = writer.WriteField("downloadFrom", string(payload))
			if err != nil {
				t.Fatalf("write downloadFrom field: %v", err)
			}
			err = writer.Close()
			if err != nil {
				t.Fatalf("close multipart writer: %v", err)
			}

			req := httptest.NewRequest(http.MethodPost, "/forms/libreoffice/convert", body)
			req.Header.Set("Content-Type", writer.FormDataContentType())

			echoCtx := echo.New().NewContext(req, httptest.NewRecorder())
			fs := gotenberg.NewFileSystem(new(gotenberg.OsMkdirAll))

			_, cancel, err := newContext(echoCtx, slog.New(slog.DiscardHandler), fs, 10*time.Second, gotenberg.Limit{}, downloadFromConfig{maxRetry: 0}, archiveConfig{})
			if cancel != nil {
				defer cancel()
			}

			status, message := ParseError(err)
			want := "Invalid form data: form field 'downloadFrom' entry 0 is invalid (want an absolute URL with an http or https scheme and a host, such as https://example.com/file.pdf)"
			if status != http.StatusBadRequest || message != want {
				t.Fatalf("got %d %q, want 400 %q", status, message, want)
			}
		})
	}
}

// TestNewContext_DownloadFromSpans pins the spans of a download: an internal
// api.download span over the whole download, with a redacted url.full, and an
// HTTP client span per attempt under it, which the origin sees as its parent.
func TestNewContext_DownloadFromSpans(t *testing.T) {
	recorder := tracetest.NewSpanRecorder()
	previous := otel.GetTracerProvider()
	otel.SetTracerProvider(sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder)))
	t.Cleanup(func() { otel.SetTracerProvider(previous) })

	previousPropagator := otel.GetTextMapPropagator()
	otel.SetTextMapPropagator(propagation.TraceContext{})
	t.Cleanup(func() { otel.SetTextMapPropagator(previousPropagator) })

	for _, tc := range []struct {
		name          string
		path          string
		wantCode      codes.Code
		wantErrorType string
	}{
		{name: "success", path: "/file", wantCode: codes.Unset},
		{name: "error status", path: "/missing", wantCode: codes.Error, wantErrorType: "404"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			recorder.Reset()

			var traceparent string
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				traceparent = r.Header.Get("traceparent")
				if r.URL.Path != "/file" {
					w.WriteHeader(http.StatusNotFound)
					return
				}
				w.Header().Set("Content-Disposition", `attachment; filename="file.txt"`)
				_, _ = w.Write([]byte("downloaded"))
			}))
			defer server.Close()

			payload, err := json.Marshal([]downloadFrom{{Url: server.URL + tc.path + "?token=secret"}})
			if err != nil {
				t.Fatalf("marshal downloadFrom payload: %v", err)
			}

			body := new(bytes.Buffer)
			writer := multipart.NewWriter(body)
			err = writer.WriteField("downloadFrom", string(payload))
			if err != nil {
				t.Fatalf("write downloadFrom field: %v", err)
			}
			err = writer.Close()
			if err != nil {
				t.Fatalf("close multipart writer: %v", err)
			}

			req := httptest.NewRequest(http.MethodPost, "/forms/libreoffice/convert", body)
			req.Header.Set("Content-Type", writer.FormDataContentType())

			echoCtx := echo.New().NewContext(req, httptest.NewRecorder())
			fs := gotenberg.NewFileSystem(new(gotenberg.OsMkdirAll))

			_, cancel, err := newContext(echoCtx, slog.New(slog.DiscardHandler), fs, 10*time.Second, gotenberg.Limit{}, downloadFromConfig{}, archiveConfig{})
			defer cancel()
			if (err != nil) != (tc.wantCode == codes.Error) {
				t.Fatalf("newContext error = %v", err)
			}

			spans := make(map[string]sdktrace.ReadOnlySpan)
			for _, span := range recorder.Ended() {
				spans[span.Name()] = span
			}

			download, attempt := spans["api.download"], spans[http.MethodGet]
			if download == nil || attempt == nil {
				t.Fatalf("spans = %v, want api.download and GET", slices.Collect(maps.Keys(spans)))
			}
			if download.SpanKind() != trace.SpanKindInternal || attempt.SpanKind() != trace.SpanKindClient {
				t.Errorf("span kinds = %v and %v, want internal and client", download.SpanKind(), attempt.SpanKind())
			}
			if attempt.Parent().SpanID() != download.SpanContext().SpanID() {
				t.Errorf("GET parent = %s, want api.download", attempt.Parent().SpanID())
			}
			if want := fmt.Sprintf("00-%s-%s-01", attempt.SpanContext().TraceID(), attempt.SpanContext().SpanID()); traceparent != want {
				t.Errorf("traceparent = %q, want %q", traceparent, want)
			}

			wantURL := attribute.String("url.full", server.URL+tc.path)
			for _, span := range []sdktrace.ReadOnlySpan{download, attempt} {
				if !slices.Contains(span.Attributes(), wantURL) {
					t.Errorf("%s attributes = %v, want %v", span.Name(), span.Attributes(), wantURL)
				}
			}
			for _, kv := range download.Attributes() {
				if kv.Key == "server.address" || kv.Key == "http.response.status_code" {
					t.Errorf("api.download carries the HTTP attribute %q", kv.Key)
				}
			}

			if download.Status().Code != tc.wantCode || attempt.Status().Code != tc.wantCode {
				t.Errorf("statuses = %v and %v, want %v", download.Status().Code, attempt.Status().Code, tc.wantCode)
			}
			if tc.wantErrorType == "" {
				return
			}
			if want := attribute.String("error.type", tc.wantErrorType); !slices.Contains(attempt.Attributes(), want) {
				t.Errorf("GET attributes = %v, want %v", attempt.Attributes(), want)
			}
			if want := attribute.String("error.type", gotenberg.ErrorTypeOther); !slices.Contains(download.Attributes(), want) {
				t.Errorf("api.download attributes = %v, want %v", download.Attributes(), want)
			}
		})
	}
}

func TestGiveUpDownload(t *testing.T) {
	for _, tc := range []struct {
		name string
		resp *http.Response
		err  error
		want string
	}{
		{
			name: "transport error",
			err:  &url.Error{Op: "Get", URL: "https://example.com/file.pdf?X-Amz-Signature=secret", Err: errors.New("connection refused")},
			want: `giving up after 3 attempt(s): Get "https://example.com/file.pdf": connection refused`,
		},
		{
			name: "error status",
			resp: &http.Response{Status: "503 Service Unavailable", Body: io.NopCloser(strings.NewReader(""))},
			want: "got status '503 Service Unavailable' after 3 attempt(s)",
		},
		{
			name: "no reason",
			want: "giving up after 3 attempt(s)",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			resp, err := giveUpDownload(tc.resp, tc.err, 3)
			if resp != nil {
				t.Errorf("expected no response, got %v", resp)
			}
			if err == nil || err.Error() != tc.want {
				t.Errorf("giveUpDownload() error = %v, want %q", err, tc.want)
			}
		})
	}
}

func TestContentDisposition(t *testing.T) {
	for _, tc := range []struct {
		name     string
		filename string
		want     string
		// parsed is the name a client reads back, the filename through
		// PortableFilename.
		parsed string
	}{
		{name: "ASCII", filename: "foo.pdf", want: `attachment; filename="foo.pdf"`, parsed: "foo.pdf"},
		{name: "space", filename: "my report.pdf", want: `attachment; filename="my report.pdf"`, parsed: "my report.pdf"},
		{name: "quote", filename: `quo"te.pdf`, want: `attachment; filename="quo_te.pdf"`, parsed: "quo_te.pdf"},
		{name: "backslash", filename: `a\b.pdf`, want: `attachment; filename="b.pdf"`, parsed: "b.pdf"},
		{name: "drive", filename: `C:evil.pdf`, want: `attachment; filename="C_evil.pdf"`, parsed: "C_evil.pdf"},
		{name: "extension kept", filename: "report.pdf.pdf", want: `attachment; filename="report.pdf.pdf"`, parsed: "report.pdf.pdf"},
		{name: "non-ASCII", filename: "é日本.pdf", want: `attachment; filename="___.pdf"; filename*=UTF-8''%C3%A9%E6%97%A5%E6%9C%AC.pdf`, parsed: "é日本.pdf"},
		{name: "non-ASCII with a quote and a semicolon", filename: `é";a=b.pdf`, want: `attachment; filename="__;a=b.pdf"; filename*=UTF-8''%C3%A9_%3Ba%3Db.pdf`, parsed: "é_;a=b.pdf"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := ContentDisposition(tc.filename)
			if got != tc.want {
				t.Fatalf("got %s, want %s", got, tc.want)
			}

			// A client must read the name back.
			_, params, err := mime.ParseMediaType(got)
			if err != nil {
				t.Fatalf("parse media type: %v", err)
			}
			if params["filename"] != tc.parsed {
				t.Errorf("parsed filename = %q, want %q", params["filename"], tc.parsed)
			}
		})
	}
}

func TestPortableFilename(t *testing.T) {
	for _, tc := range []struct {
		name string
		want string
	}{
		{name: "report.pdf", want: "report.pdf"},
		{name: "résumé (final).pdf", want: "résumé (final).pdf"},
		{name: "cafe\u0301.pdf", want: "café.pdf"},
		{name: "日本語.pdf", want: "日本語.pdf"},
		{name: "Привет.pdf", want: "Привет.pdf"},
		{name: "हिन्दी.pdf", want: "हिन्दी.pdf"},
		{name: "عربي.pdf", want: "عربي.pdf"},
		{name: ".hidden", want: ".hidden"},
		{name: "../../evil.png", want: "evil.png"},
		{name: `..\..\evil.png`, want: "evil.png"},
		{name: `\\server\share\x.pdf`, want: "x.pdf"},
		{name: `\\?\C:`, want: "C_"},
		{name: "C:evil.pdf", want: "C_evil.pdf"},
		{name: "x.pdf:stream", want: "x.pdf_stream"},
		{name: "x::$DATA", want: "x__$DATA"},
		{name: `a*b?c"d<e>f|g.pdf`, want: "a_b_c_d_e_f_g.pdf"},
		{name: "a\x00b\x1fc.pdf", want: "abc.pdf"},
		{name: "invoice\u202efdp.exe", want: "invoice_fdp.exe"},
		{name: "zero\u200bwidth.pdf", want: "zero_width.pdf"},
		{name: "a／b＼c：d.pdf", want: "a_b_c_d.pdf"},
		{name: "a¥b₩c∕d.pdf", want: "a_b_c_d.pdf"},
		{name: "invalid\xff.pdf", want: "invalid_.pdf"},
		{name: "€ “quoted” 🙂.pdf", want: "_ _quoted_ _.pdf"},
		{name: "evil.pdf.", want: "evil.pdf"},
		{name: "evil.pdf ", want: "evil.pdf"},
		{name: " evil.pdf", want: "evil.pdf"},
		{name: "CON", want: "_CON"},
		{name: "con.pdf", want: "_con.pdf"},
		{name: "CON .pdf", want: "_CON .pdf"},
		{name: "nul.tar.gz", want: "_nul.tar.gz"},
		{name: "COM1", want: "_COM1"},
		{name: "LPT9.txt", want: "_LPT9.txt"},
		{name: "CONIN$", want: "_CONIN$"},
		{name: "COM¹.pdf", want: "COM_.pdf"},
		{name: "CONSOLE.pdf", want: "CONSOLE.pdf"},
		{name: "COM10.pdf", want: "COM10.pdf"},
		{name: "", want: "file"},
		{name: ".", want: "file"},
		{name: "..", want: "file"},
		{name: "...", want: "file"},
		{name: "dir/", want: "file"},
	} {
		if got := PortableFilename(tc.name); got != tc.want {
			t.Errorf("PortableFilename(%q) = %q, want %q", tc.name, got, tc.want)
		}
	}
}

// FuzzPortableFilename checks what every name PortableFilename returns holds,
// whatever it gets.
func FuzzPortableFilename(f *testing.F) {
	for _, seed := range []string{"report.pdf", "C:evil.pdf", "../..", "CON.pdf", "a\u202eb", "／＼：", ""} {
		f.Add(seed)
	}

	f.Fuzz(func(t *testing.T, name string) {
		got := PortableFilename(name)

		if got == "" {
			t.Fatalf("PortableFilename(%q) is empty", name)
		}
		if !utf8.ValidString(got) {
			t.Fatalf("PortableFilename(%q) = %q, not valid UTF-8", name, got)
		}
		if strings.ContainsAny(got, `<>:"/\|?*`) {
			t.Fatalf("PortableFilename(%q) = %q, holds a character Windows refuses", name, got)
		}
		for _, r := range got {
			if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
				t.Fatalf("PortableFilename(%q) = %q, holds %U", name, got, r)
			}
		}
		if strings.HasSuffix(got, ".") || strings.HasSuffix(got, " ") || strings.HasPrefix(got, " ") {
			t.Fatalf("PortableFilename(%q) = %q, starts with a space or ends with a dot or a space", name, got)
		}
		if isWindowsDeviceName(got) {
			t.Fatalf("PortableFilename(%q) = %q, a Windows device name", name, got)
		}
		if again := PortableFilename(got); again != got {
			t.Fatalf("PortableFilename(%q) = %q, but PortableFilename(%q) = %q", name, got, got, again)
		}
	})
}

// A download that fails answers 400 with a message the client can act on: it
// uses the prefix of the other form field errors, tells what a response must
// carry, and names no address the container resolved.
func TestNewContext_DownloadFromErrorWording(t *testing.T) {
	plain := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("no disposition"))
	}))
	defer plain.Close()

	closed := httptest.NewServer(http.NotFoundHandler())
	closedURL := closed.URL
	closed.Close()

	for _, tc := range []struct {
		name string
		raw  string
		want string
	}{
		{
			name: "not JSON",
			raw:  `[{"url":`,
			want: `Invalid form data: form field 'downloadFrom' is invalid (want a JSON array such as [{"url":"https://example.com/file.pdf"}]: unexpected EOF)`,
		},
		{
			name: "empty URL",
			raw:  `[{"url":" "}]`,
			want: "Invalid form data: form field 'downloadFrom' entry 0 is invalid (URL must be set)",
		},
		{
			name: "nothing names the file",
			raw:  fmt.Sprintf(`[{"url":%q}]`, plain.URL),
			want: fmt.Sprintf(`Unable to download file from '%s': nothing names the file. Set 'filename' on the entry, such as [{"url":"https://example.com/file","filename":"file.pdf"}], or make the server send a 'Content-Disposition' header with a filename`, plain.URL),
		},
		{
			name: "blank filename",
			raw:  fmt.Sprintf(`[{"url":%q,"filename":"/\u0001 "}]`, plain.URL),
			want: "Invalid form data: form field 'downloadFrom' entry 0 is invalid (filename must hold a name, such as 'file.pdf', or be omitted)",
		},
		{
			name: "unreachable host",
			raw:  fmt.Sprintf(`[{"url":%q}]`, closedURL),
			want: fmt.Sprintf("Unable to download file from '%s': the host could not be reached", closedURL),
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := new(bytes.Buffer)
			writer := multipart.NewWriter(body)
			err := writer.WriteField("downloadFrom", tc.raw)
			if err != nil {
				t.Fatalf("write downloadFrom field: %v", err)
			}
			err = writer.Close()
			if err != nil {
				t.Fatalf("close multipart writer: %v", err)
			}

			req := httptest.NewRequest(http.MethodPost, "/forms/libreoffice/convert", body)
			req.Header.Set("Content-Type", writer.FormDataContentType())

			echoCtx := echo.New().NewContext(req, httptest.NewRecorder())
			fs := gotenberg.NewFileSystem(new(gotenberg.OsMkdirAll))

			_, cancel, err := newContext(echoCtx, slog.New(slog.DiscardHandler), fs, 10*time.Second, gotenberg.Limit{}, downloadFromConfig{maxRetry: 0}, archiveConfig{})
			if cancel != nil {
				defer cancel()
			}

			status, message := ParseError(err)
			if status != http.StatusBadRequest || message != tc.want {
				t.Fatalf("got %d %q, want 400 %q", status, message, tc.want)
			}
		})
	}
}

func TestDownloadFilename(t *testing.T) {
	for _, tc := range []struct {
		name        string
		dl          downloadFrom
		disposition string
		want        string
	}{
		{
			name:        "entry filename wins over the header",
			dl:          downloadFrom{Url: "https://example.com/a.docx", Filename: "report.docx"},
			disposition: `attachment; filename="other.pdf"`,
			want:        "report.docx",
		},
		{
			name: "entry filename is sanitized",
			dl:   downloadFrom{Url: "https://example.com/a", Filename: `..\..\report.docx`},
			want: "report.docx",
		},
		{
			name:        "header filename wins over the URL",
			dl:          downloadFrom{Url: "https://example.com/a.docx"},
			disposition: `attachment; filename="report.pdf"`,
			want:        "report.pdf",
		},
		{
			name:        "header filename is sanitized",
			dl:          downloadFrom{Url: "https://example.com/a"},
			disposition: `attachment; filename="../report.pdf"`,
			want:        "report.pdf",
		},
		{
			name: "URL path without the header",
			dl:   downloadFrom{Url: "https://bucket.s3.amazonaws.com/docs/2-page.docx?X-Amz-Signature=abc#frag"},
			want: "2-page.docx",
		},
		{
			name: "URL path is unescaped",
			dl:   downloadFrom{Url: "https://example.com/my%20report.docx"},
			want: "my report.docx",
		},
		{
			name:        "header without a filename falls back to the URL",
			dl:          downloadFrom{Url: "https://example.com/report.docx"},
			disposition: "attachment",
			want:        "report.docx",
		},
		{
			name:        "unparsable header falls back to the URL",
			dl:          downloadFrom{Url: "https://example.com/report.docx"},
			disposition: `; filename="x.pdf"`,
			want:        "report.docx",
		},
		{
			name: "URL path without an extension",
			dl:   downloadFrom{Url: "https://example.com/download?id=42"},
		},
		{
			name: "URL path ending with a dot",
			dl:   downloadFrom{Url: "https://example.com/report."},
		},
		{
			name: "URL path that is only an extension",
			dl:   downloadFrom{Url: "https://example.com/.docx"},
		},
		{
			name: "URL without a path",
			dl:   downloadFrom{Url: "https://example.com"},
		},
		{
			name: "URL path ending with a slash",
			dl:   downloadFrom{Url: "https://example.com/docs/"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			header := http.Header{}
			if tc.disposition != "" {
				header.Set("Content-Disposition", tc.disposition)
			}
			if got := downloadFilename(tc.dl, header); got != tc.want {
				t.Errorf("downloadFilename() = %q, want %q", got, tc.want)
			}
		})
	}
}

// An archive names each entry through PortableFilename, and tells apart the
// names Windows and macOS would take for one. The entries follow the order of
// the outputs.
func TestContext_BuildOutputFile_EntryNames(t *testing.T) {
	dir := t.TempDir()
	ctx := &Context{Context: context.Background(), dirPath: dir, logger: slog.New(slog.DiscardHandler)}

	originals := []string{"C:evil.rtf.pdf", "Doc.pdf", "doc.pdf", "a:b.pdf", "a_b.pdf", "CON.pdf"}
	for _, original := range originals {
		path := ctx.GeneratePathFromFilename(original)
		err := os.WriteFile(path, []byte(original), 0o600)
		if err != nil {
			t.Fatalf("write %q: %v", original, err)
		}
		err = ctx.AddOutputPaths(path)
		if err != nil {
			t.Fatalf("add output path: %v", err)
		}
	}

	want := []string{"C_evil.rtf.pdf", "Doc.pdf", "doc (2).pdf", "a_b.pdf", "a_b (2).pdf", "_CON.pdf"}

	archivePath, err := ctx.BuildOutputFile()
	if err != nil {
		t.Fatalf("BuildOutputFile: %v", err)
	}

	r, err := zip.OpenReader(archivePath)
	if err != nil {
		t.Fatalf("open archive: %v", err)
	}
	defer func() { _ = r.Close() }()

	got := make([]string, len(r.File))
	for i, f := range r.File {
		got[i] = f.Name

		content, err := fs.ReadFile(r, f.Name)
		if err != nil {
			t.Fatalf("read entry %q: %v", f.Name, err)
		}
		if string(content) != originals[i] {
			t.Errorf("entry %q = %q, want %q", f.Name, content, originals[i])
		}
	}

	if !slices.Equal(got, want) {
		t.Fatalf("entries = %q, want %q", got, want)
	}
}

// The files a request received, and those its engines left, go before the
// archive is written, and each output as soon as the archive has it.
func TestContext_BuildOutputFile_LeavesTheAnswerAlone(t *testing.T) {
	for _, tc := range []struct {
		scenario string
		outputs  []string
		wantExt  string
		wantErr  bool
	}{
		{scenario: "one output", outputs: []string{"a.pdf"}, wantExt: ".pdf"},
		{scenario: "several outputs", outputs: []string{"a.pdf", "b.pdf", "a.pdf"}, wantExt: ".zip"},
		{scenario: "an output is missing", outputs: []string{"a.pdf", "missing.pdf"}, wantErr: true},
	} {
		t.Run(tc.scenario, func(t *testing.T) {
			ctx := newFilledContext(t)

			for _, name := range tc.outputs {
				path := ctx.GeneratePathFromFilename(name)
				if name != "missing.pdf" {
					writeTestFile(t, path, name)
				}

				err := ctx.AddOutputPaths(path)
				if err != nil {
					t.Fatal(err)
				}
			}

			outputPath, err := ctx.BuildOutputFile()
			if tc.wantErr {
				if err == nil {
					t.Fatal("got no error")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}

			if got := dirNames(t, ctx.dirPath); !slices.Equal(got, []string{filepath.Base(outputPath)}) || filepath.Ext(outputPath) != tc.wantExt {
				t.Errorf("working directory = %q, want one %s file", got, tc.wantExt)
			}
		})
	}
}

// The directory of an archive comes last: a full disk that has no room for it
// alone must fail the request, not answer an archive nothing opens.
func TestContext_ArchiveOutputs_FullDisk(t *testing.T) {
	const full = "/dev/full"
	_, err := os.Stat(full)
	if err != nil {
		t.Skipf("no %s on this system", full)
	}

	ctx := newFilledContext(t)
	for _, name := range []string{"a.pdf", "b.pdf"} {
		path := ctx.GeneratePathFromFilename(name)
		writeTestFile(t, path, name)
		err = ctx.AddOutputPaths(path)
		if err != nil {
			t.Fatal(err)
		}
	}

	err = ctx.archiveOutputs(full)
	if !errors.Is(err, syscall.ENOSPC) {
		t.Errorf("err = %v, want %v", err, syscall.ENOSPC)
	}
}

func TestContext_KeepOnly(t *testing.T) {
	ctx := newFilledContext(t)
	sub := filepath.Join(ctx.dirPath, "sub")
	err := os.Mkdir(sub, 0o700)
	if err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(t.TempDir(), "outside.pdf")

	for _, path := range []string{filepath.Join(sub, "kept.pdf"), filepath.Join(sub, "other.pdf"), outside} {
		writeTestFile(t, path, "content")
	}
	err = os.Symlink(outside, filepath.Join(ctx.dirPath, "link.pdf"))
	if err != nil {
		t.Fatal(err)
	}

	ctx.KeepOnly(filepath.Join(ctx.dirPath, "upload.pdf"), filepath.Join(sub, "kept.pdf"))

	if got, want := dirNames(t, ctx.dirPath), []string{"sub", "upload.pdf"}; !slices.Equal(got, want) {
		t.Errorf("working directory = %q, want %q", got, want)
	}
	_, err = os.Stat(filepath.Join(sub, "kept.pdf"))
	if err != nil {
		t.Errorf("the file of the sub-directory: %v", err)
	}
	_, err = os.Stat(outside)
	if err != nil {
		t.Errorf("the target of the link: %v", err)
	}

	ctx.KeepOnly()

	if got := dirNames(t, ctx.dirPath); len(got) != 0 {
		t.Errorf("working directory = %q, want nothing", got)
	}

	// The end of the request removes the directory, maybe before a late
	// handler is done with it.
	err = os.Remove(ctx.dirPath)
	if err != nil {
		t.Fatal(err)
	}
	ctx.KeepOnly()
	new(Context).KeepOnly()
}

// newFilledContext returns a context whose working directory holds an upload,
// the link to its name, and what an engine left in a folder.
func newFilledContext(t *testing.T) *Context {
	t.Helper()

	dir := t.TempDir()
	ctx := &Context{Context: context.Background(), dirPath: dir, logger: slog.New(slog.DiscardHandler)}

	writeTestFile(t, filepath.Join(dir, "upload.pdf"), "upload")
	err := os.Symlink("upload.pdf", filepath.Join(dir, "my document.pdf"))
	if err != nil {
		t.Fatal(err)
	}

	chunks, err := os.MkdirTemp(dir, "chunks-")
	if err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, filepath.Join(chunks, "upload.pdf"), "copy")

	return ctx
}

func writeTestFile(t *testing.T, path, content string) {
	t.Helper()

	err := os.WriteFile(path, []byte(content), 0o600)
	if err != nil {
		t.Fatal(err)
	}
}

// dirNames returns the names of what dir holds, sorted.
func dirNames(t *testing.T, dir string) []string {
	t.Helper()

	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}

	names := make([]string, len(entries))
	for i, entry := range entries {
		names[i] = entry.Name()
	}

	return names
}

func TestContext_GeneratePath(t *testing.T) {
	ctx := &Context{dirPath: "/tmp/req"}

	for _, tc := range []struct {
		extension string
		want      string
	}{
		{extension: ".pdf", want: ".pdf"},
		{extension: "", want: ""},
		{extension: "." + strings.Repeat("x", maxDiskExtLength-1), want: "." + strings.Repeat("x", maxDiskExtLength-1)},
		{extension: "." + strings.Repeat("x", maxDiskExtLength), want: ""},
	} {
		path := ctx.GeneratePath(tc.extension)
		// A UUID stem is 36 characters.
		if got := strings.TrimPrefix(path, "/tmp/req/")[36:]; got != tc.want {
			t.Errorf("GeneratePath(%q) ends with %q, want %q", tc.extension, got, tc.want)
		}
	}
}
