package chromium

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gotenberg/gotenberg/v9/pkg/gotenberg"
	"github.com/gotenberg/gotenberg/v9/pkg/modules/api"
)

// TestHandleChromiumError_Crashed pins the mapping of a Chromium renderer
// crash to a 503 Service Unavailable. When the renderer crashes mid-conversion,
// the request must fail fast with 503 rather than hang until the deadline and
// surface as a generic timeout.
// See https://github.com/gotenberg/gotenberg/issues/1640.
func TestHandleChromiumError_Crashed(t *testing.T) {
	// Mirror the wrapping done by [chromiumBrowser.do].
	err := handleChromiumError(fmt.Errorf("handle tasks: %w", ErrChromiumCrashed), Options{}, 30*time.Second)
	if err == nil {
		t.Fatal("expected an error, got none")
	}

	status, message := api.ParseError(err)
	if status != http.StatusServiceUnavailable {
		t.Errorf("status = %d, want %d (message: %s)", status, http.StatusServiceUnavailable, message)
	}

	want := "Chromium crashed while processing the request. Retry, or reduce the workload if the problem persists."
	if message != want {
		t.Errorf("message = %q, want %q", message, want)
	}
}

// TestHandleChromiumError_OutOfMemory pins the mapping of a failure caused by
// the container's memory to a 503: the same request may succeed once retried,
// where a page that is too large to print gets a 400.
func TestHandleChromiumError_OutOfMemory(t *testing.T) {
	status, message := api.ParseError(handleChromiumError(outOfMemoryError(ErrPrintingFailed), Options{}, 30*time.Second))
	if status != http.StatusServiceUnavailable {
		t.Errorf("status = %d, want %d", status, http.StatusServiceUnavailable)
	}
	if !strings.Contains(message, "ran out of memory") {
		t.Errorf("message = %q, want it to name the memory", message)
	}
}

// TestHandleChromiumError_CrashedTakesPrecedence guards the ordering in
// [handleChromiumError]: a crash is a server-side failure and must map to 503
// even when the error chain also carries a marker that another branch would
// map to a client-error status.
func TestHandleChromiumError_CrashedTakesPrecedence(t *testing.T) {
	err := handleChromiumError(
		fmt.Errorf("handle tasks: %w; %w", ErrChromiumCrashed, ErrInvalidHttpStatusCode),
		Options{},
		30*time.Second,
	)
	if err == nil {
		t.Fatal("expected an error, got none")
	}

	status, _ := api.ParseError(err)
	if status != http.StatusServiceUnavailable {
		t.Errorf("status = %d, want %d", status, http.StatusServiceUnavailable)
	}
}

// TestHandleChromiumError_ConsoleMessages pins the response of
// "failOnConsoleMessageTypes": a 409 that lists the recorded messages.
// See https://github.com/gotenberg/gotenberg/issues/1667.
func TestHandleChromiumError_ConsoleMessages(t *testing.T) {
	// Mirror the wrapping done by [chromiumBrowser.do].
	err := handleChromiumError(fmt.Errorf("%s: %w", "[warning] foo\n[error] bar", ErrConsoleMessages), Options{}, 30*time.Second)
	if err == nil {
		t.Fatal("expected an error, got none")
	}

	status, message := api.ParseError(err)
	if status != http.StatusConflict {
		t.Errorf("status = %d, want %d (message: %s)", status, http.StatusConflict, message)
	}

	want := "Chromium console messages:\n[warning] foo\n[error] bar"
	if message != want {
		t.Errorf("message = %q, want %q", message, want)
	}
}

// TestHandleChromiumError_Wait pins the answer of a wait that fails: a 503
// naming the field and its value when the request's time limit ends it, as the
// API answers its own timeout, and a 400 when the value throws.
func TestHandleChromiumError_Wait(t *testing.T) {
	expired, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer cancel()

	// Mirror [chromiumBrowser.do] and [runError].
	run := func(waitErr error) error {
		return fmt.Errorf("handle tasks: %w", requestError(expired, waitErr))
	}

	options := Options{WaitForExpression: "window.nope.x"}

	for _, tc := range []struct {
		name       string
		err        error
		wantStatus int
		wantBody   string
	}{
		{
			name:       "selector out of time",
			err:        run(&waitTimeoutError{field: "waitForSelector", value: "#never"}),
			wantStatus: http.StatusServiceUnavailable,
			wantBody:   "The selector '#never' (waitForSelector) did not become visible within the time limit of 30s. Increase it with --api-timeout (API_TIMEOUT), or check the selector.",
		},
		{
			name:       "expression out of time",
			err:        run(&waitTimeoutError{field: "waitForExpression", value: "window.ready === true"}),
			wantStatus: http.StatusServiceUnavailable,
			wantBody:   "The expression 'window.ready === true' (waitForExpression) did not become true within the time limit of 30s. Increase it with --api-timeout (API_TIMEOUT), or check the expression.",
		},
		{
			name:       "window status out of time",
			err:        run(&waitTimeoutError{field: "waitForWindowStatus", value: "ready"}),
			wantStatus: http.StatusServiceUnavailable,
			wantBody:   "The window status 'ready' (waitForWindowStatus) was not reached within the time limit of 30s. Increase it with --api-timeout (API_TIMEOUT), or check that the page sets it.",
		},
		{
			name:       "expression throws",
			err:        fmt.Errorf("handle tasks: %w", fmt.Errorf("evaluate: %v: %w", errors.New("TypeError"), ErrInvalidEvaluationExpression)),
			wantStatus: http.StatusBadRequest,
			wantBody:   "The expression 'window.nope.x' (waitForExpression) returned an exception or undefined",
		},
		{
			name:       "out of time outside a wait",
			err:        run(fmt.Errorf("wait delay: %w", context.Canceled)),
			wantStatus: http.StatusServiceUnavailable,
			wantBody:   "The request exceeded the time limit. Increase it with --api-timeout (API_TIMEOUT), or reduce the workload.",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			status, message := api.ParseError(handleChromiumError(tc.err, options, 30*time.Second))
			if status != tc.wantStatus || message != tc.wantBody {
				t.Errorf("got %d %q, want %d %q", status, message, tc.wantStatus, tc.wantBody)
			}
		})
	}
}

// TestHandleChromiumError_UnresolvableHost pins the answer of a URL whose host
// does not resolve, a 400 naming it, while a policy refusal stays a generic
// 403.
func TestHandleChromiumError_UnresolvableHost(t *testing.T) {
	unresolvable := fmt.Errorf("filter URL: validate 'https://nope.invalid/' host: %w", &gotenberg.UnresolvableHostError{Host: "nope.invalid", Err: errors.New("no such host")})

	status, message := api.ParseError(handleChromiumError(unresolvable, Options{}, 30*time.Second))
	want := "Invalid form data: form field 'url' is invalid: the host 'nope.invalid' does not resolve"
	if status != http.StatusBadRequest || message != want {
		t.Errorf("unresolvable: got %d %q, want 400 %q", status, message, want)
	}

	status, message = api.ParseError(handleChromiumError(fmt.Errorf("filter URL: %w", gotenberg.ErrFiltered), Options{}, 30*time.Second))
	if status != http.StatusForbidden || message != http.StatusText(http.StatusForbidden) {
		t.Errorf("filtered: got %d %q, want the generic 403", status, message)
	}

	// Chromium reads these hosts as IPv4 addresses: they stay refused as
	// filtered.
	for _, host := range []string{"2130706433", "0x7f000001", "127.1", "0x7f.1.", "10.0.0.010"} {
		err := fmt.Errorf("filter URL: %w", &gotenberg.UnresolvableHostError{Host: host, Err: errors.New("no such host")})

		status, message := api.ParseError(handleChromiumError(err, Options{}, 30*time.Second))
		if status != http.StatusForbidden || message != http.StatusText(http.StatusForbidden) {
			t.Errorf("%s: got %d %q, want the generic 403", host, status, message)
		}
	}
}

// TestValidateUrlScheme pins the schemes the URL routes accept. Chromium's
// own schemes must never reach the browser: devtools:// exposes privileged
// bindings to waitForExpression, and chrome:// can crash the browser.
func TestValidateUrlScheme(t *testing.T) {
	for _, tc := range []struct {
		url     string
		wantErr bool
	}{
		{"http://example.com", false},
		{"https://example.com/path?q=1", false},
		{"HTTPS://example.com", false},
		{"file:///tmp/foo/index.html", true},
		{"devtools://devtools/bundled/devtools_app.html", true},
		{"DevTools://devtools/bundled/devtools_app.html", true},
		{"chrome://crash", true},
		{"chrome-untrusted://terminal/", true},
		{"chrome-extension://abc/index.html", true},
		{"view-source:https://example.com", true},
		{"javascript:alert(1)", true},
		{"data:text/html,foo", true},
		{"about:blank", true},
		{"example.com", true},
		{"", true},
	} {
		t.Run(tc.url, func(t *testing.T) {
			err := validateUrlScheme(tc.url, "/forms/chromium/convert/html")
			if tc.wantErr != (err != nil) {
				t.Fatalf("validateUrlScheme(%q) error = %v, want error: %t", tc.url, err, tc.wantErr)
			}
			if err == nil {
				return
			}

			status, _ := api.ParseError(err)
			if status != http.StatusBadRequest {
				t.Errorf("status = %d, want %d", status, http.StatusBadRequest)
			}
		})
	}
}

func TestFormDataChromiumPdfOptions_PaperSize(t *testing.T) {
	for _, tc := range []struct {
		name                  string
		values                map[string][]string
		wantWidth, wantHeight float64
	}{
		{name: "default", values: nil, wantWidth: 8.5, wantHeight: 11},
		{name: "named size", values: map[string][]string{"paperSize": {"A4"}}, wantWidth: 210 / 25.4, wantHeight: 297 / 25.4},
		{name: "width overrides the size", values: map[string][]string{"paperSize": {"A4"}, "paperWidth": {"100mm"}}, wantWidth: 100 / 25.4, wantHeight: 297 / 25.4},
		{name: "explicit sizes", values: map[string][]string{"paperWidth": {"4"}, "paperHeight": {"6"}}, wantWidth: 4, wantHeight: 6},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := &api.ContextMock{Context: new(api.Context)}
			ctx.SetValues(tc.values)

			form, options := FormDataChromiumPdfOptions(ctx.Context)
			if err := form.Validate(); err != nil {
				t.Fatalf("validate: %v", err)
			}

			if math.Abs(options.PaperWidth-tc.wantWidth) > 1e-9 || math.Abs(options.PaperHeight-tc.wantHeight) > 1e-9 {
				t.Errorf("paper = %gx%g, want %gx%g", options.PaperWidth, options.PaperHeight, tc.wantWidth, tc.wantHeight)
			}
		})
	}
}

func TestFormDataChromiumPdfOptions_Ranges(t *testing.T) {
	for _, tc := range []struct {
		name    string
		values  map[string][]string
		wantErr string
	}{
		{name: "scale in range", values: map[string][]string{"scale": {"0.1"}}},
		{name: "scale upper bound", values: map[string][]string{"scale": {"2"}}},
		{name: "zero margin", values: map[string][]string{"marginTop": {"0"}}},
		{name: "scale too high", values: map[string][]string{"scale": {"3"}}, wantErr: "form field 'scale' is invalid (got '3', want a number from 0.1 to 2)"},
		{name: "scale too low", values: map[string][]string{"scale": {"0.05"}}, wantErr: "form field 'scale' is invalid (got '0.05', want a number from 0.1 to 2)"},
		{name: "scale not a number reported once", values: map[string][]string{"scale": {"foo"}}, wantErr: "form field 'scale' is invalid (got 'foo', want a number)"},
		{name: "negative margin", values: map[string][]string{"marginTop": {"-1cm"}}, wantErr: "form field 'marginTop' is invalid (got '-1cm', want a length of 0 or more)"},
		{name: "negative paper width", values: map[string][]string{"paperWidth": {"-1"}}, wantErr: "form field 'paperWidth' is invalid (got '-1', want a length of 0 or more)"},
		{name: "negative paper height", values: map[string][]string{"paperHeight": {"-1in"}}, wantErr: "form field 'paperHeight' is invalid (got '-1in', want a length of 0 or more)"},
		{name: "margin not a length reported once", values: map[string][]string{"marginLeft": {"foo"}}, wantErr: "form field 'marginLeft' is invalid (got 'foo', want a number, optionally followed by pt, px, in, mm, cm or pc)"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := &api.ContextMock{Context: new(api.Context)}
			ctx.SetValues(tc.values)

			form, _ := FormDataChromiumPdfOptions(ctx.Context)
			err := form.Validate()
			if tc.wantErr == "" {
				if err != nil {
					t.Fatalf("validate: %v", err)
				}
				return
			}

			if err == nil || !strings.Contains(clientMessage(err), tc.wantErr) {
				t.Fatalf("validate = %v, want %q", err, tc.wantErr)
			}
			if strings.Count(clientMessage(err), "form field") != 1 {
				t.Fatalf("validate = %v, want a single field error", err)
			}
		})
	}
}

func TestFormDataChromiumPdfOptions_NativeFields(t *testing.T) {
	ctx := &api.ContextMock{Context: new(api.Context)}
	ctx.SetValues(map[string][]string{"nativeBookmarks": {"true"}, "nativeTaggedPdf": {"true"}})

	_, options := FormDataChromiumPdfOptions(ctx.Context)
	if !options.GenerateDocumentOutline || !options.GenerateTaggedPdf {
		t.Fatalf("options = %+v, want the outline and tagging from nativeBookmarks and nativeTaggedPdf", options)
	}
}

func TestFormDataChromiumOptions_Entries(t *testing.T) {
	features := func(n int) string {
		values := make(map[string]string, n)
		for i := range n {
			values[fmt.Sprintf("feature-%d", i)] = "x"
		}
		b, err := json.Marshal(values)
		if err != nil {
			t.Fatalf("marshal media features: %v", err)
		}

		return string(b)
	}

	for _, tc := range []struct {
		name    string
		field   string
		value   string
		wantErr string
	}{
		{name: "most media features", field: "emulatedMediaFeatures", value: features(64)},
		{name: "too many media features", field: "emulatedMediaFeatures", value: features(65), wantErr: "too many media features, got 65, expected at most 64)"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := &api.ContextMock{Context: new(api.Context)}
			ctx.SetValues(map[string][]string{tc.field: {tc.value}})

			form, _ := FormDataChromiumOptions(ctx.Context)
			err := form.Validate()
			if tc.wantErr == "" {
				if err != nil {
					t.Fatalf("validate: %v", err)
				}
				return
			}

			if err == nil || !strings.HasSuffix(clientMessage(err), tc.wantErr) {
				t.Fatalf("validate = %v, want %q at the end", err, tc.wantErr)
			}
		})
	}
}

// TestFormDataChromiumPdfOptions_Emulation checks the fields that set what the
// page sees of the client.
func TestFormDataChromiumPdfOptions_Emulation(t *testing.T) {
	const (
		wantTimezone = "want an IANA time zone name, such as Europe/Paris or UTC)"
		wantLocale   = "want a BCP 47 language tag, such as en-AU or de-DE)"
		wantFactor   = "want a number from 0 to 10)"
	)

	for _, tc := range []struct {
		field, value, wantErr string
	}{
		{field: "timezone", value: ""},
		{field: "timezone", value: "UTC"},
		{field: "timezone", value: "Asia/Tokyo"},
		{field: "timezone", value: "US/Eastern"},
		{field: "timezone", value: "America/Argentina/Buenos_Aires"},
		{field: "timezone", value: "Local", wantErr: wantTimezone},
		{field: "timezone", value: "Mars/Olympus", wantErr: wantTimezone},
		{field: "timezone", value: "../../etc/passwd", wantErr: wantTimezone},
		{field: "timezone", value: "+02:00", wantErr: wantTimezone},
		{field: "locale", value: ""},
		{field: "locale", value: "fr"},
		{field: "locale", value: "de-DE"},
		{field: "locale", value: "zh-Hans-CN"},
		{field: "locale", value: "de_DE", wantErr: wantLocale},
		{field: "locale", value: "de-DE,en;q=0.5", wantErr: wantLocale},
		{field: "deviceScaleFactor", value: "0"},
		{field: "deviceScaleFactor", value: "2.5"},
		{field: "deviceScaleFactor", value: "10"},
		{field: "deviceScaleFactor", value: "-1", wantErr: wantFactor},
		{field: "deviceScaleFactor", value: "10.1", wantErr: wantFactor},
	} {
		t.Run(tc.field+"="+tc.value, func(t *testing.T) {
			ctx := &api.ContextMock{Context: new(api.Context)}
			ctx.SetValues(map[string][]string{tc.field: {tc.value}})

			form, options := FormDataChromiumPdfOptions(ctx.Context)
			err := form.Validate()
			if tc.wantErr != "" {
				if err == nil || !strings.HasSuffix(clientMessage(err), tc.wantErr) {
					t.Fatalf("validate = %v, want %q at the end", err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("validate: %v", err)
			}

			got := map[string]string{
				"timezone":          options.Timezone,
				"locale":            options.Locale,
				"deviceScaleFactor": strconv.FormatFloat(options.DeviceScaleFactor, 'g', -1, 64),
			}[tc.field]
			if got != tc.value {
				t.Errorf("%s = %q, want %q", tc.field, got, tc.value)
			}
		})
	}
}

// JSON objects are unordered: the form must bind them in a stable order.
func TestFormDataChromiumOptions_SortsObjectFields(t *testing.T) {
	ctx := &api.ContextMock{Context: new(api.Context)}
	ctx.SetValues(map[string][]string{
		"extraHttpHeaders":      {`{"X-C":"c","X-A":"a","X-B":"b"}`},
		"emulatedMediaFeatures": {`{"prefers-reduced-motion":"reduce","color-gamut":"p3","prefers-color-scheme":"dark"}`},
	})

	for range 20 {
		form, options := FormDataChromiumOptions(ctx.Context)
		err := form.Validate()
		if err != nil {
			t.Fatalf("expected no error, got: %v", err)
		}

		var headers, features []string
		for _, h := range options.ExtraHttpHeaders {
			headers = append(headers, h.Name)
		}
		for _, f := range options.EmulatedMediaFeatures {
			features = append(features, f.Name)
		}

		if fmt.Sprint(headers) != "[X-A X-B X-C]" {
			t.Fatalf("extra HTTP headers = %v, want them sorted by name", headers)
		}
		if fmt.Sprint(features) != "[color-gamut prefers-color-scheme prefers-reduced-motion]" {
			t.Fatalf("emulated media features = %v, want them sorted by name", features)
		}
	}
}

// TestFormFieldHints pins the fixes the Chromium routes give a Gotenberg 8
// field: the PDF routes know the stages, the screenshot routes run none.
func TestFormFieldHints(t *testing.T) {
	screenshot := func(*api.FormData) func(field, value string, file bool) string { return screenshotFormFieldHint }

	for _, tc := range []struct {
		name   string
		hint   func(form *api.FormData) func(field, value string, file bool) string
		values map[string][]string
		field  string
		value  string
		file   bool
		want   string
	}{
		{name: "renamed on a PDF route", hint: convertFormFieldHint, field: "nativePageRanges", want: "Gotenberg 9 renamed it 'nativePages'"},
		{name: "renamed on every route", hint: screenshot, field: "waitWindowStatus", want: "Gotenberg 9 renamed it 'waitForWindowStatus'"},
		{name: "PDF field on a screenshot route", hint: screenshot, field: "nativePageRanges", want: ""},
		{name: "stage on a PDF route", hint: convertFormFieldHint, field: "pdfa", value: "PDF/A-1a", want: `Gotenberg 9 moved it to a stage: add {"op":"remediate","profile":"PDF/A-1a"} to 'stages'`},
		{name: "stage on a PDF route, unknown profile", hint: convertFormFieldHint, field: "pdfa", value: "PDF/A-9", want: `Gotenberg 9 moved it to a stage: add {"op":"remediate","profile":"PDF/A-2b"} to 'stages'`},
		{name: "pdfa and pdfua together, pdfa", hint: convertFormFieldHint, values: map[string][]string{"pdfa": {"PDF/A-3b"}, "pdfua": {"true"}}, field: "pdfa", value: "PDF/A-3b", want: `Gotenberg 9 moved it to a stage: add {"op":"remediate","profile":["PDF/A-3b","PDF/UA-1"]} to 'stages'`},
		{name: "pdfa and pdfua together, pdfua", hint: convertFormFieldHint, values: map[string][]string{"pdfa": {"PDF/A-3b"}, "pdfua": {"true"}}, field: "pdfua", value: "true", want: `Gotenberg 9 moved it to a stage: add {"op":"remediate","profile":["PDF/A-3b","PDF/UA-1"]} to 'stages'`},
		{name: "pdfua alone", hint: convertFormFieldHint, values: map[string][]string{"pdfua": {"true"}}, field: "pdfua", value: "true", want: `Gotenberg 9 moved it to a stage: add {"op":"remediate","profile":"PDF/UA-1"} to 'stages'`},
		{name: "pdfua false beside pdfa", hint: convertFormFieldHint, values: map[string][]string{"pdfa": {"PDF/A-1b"}, "pdfua": {"false"}}, field: "pdfa", value: "PDF/A-1b", want: `Gotenberg 9 moved it to a stage: add {"op":"remediate","profile":"PDF/A-1b"} to 'stages'`},
		{name: "image quality on a PDF route", hint: convertFormFieldHint, field: "imageQuality", value: "50", want: `Gotenberg 9 moved it to a stage: add {"op":"optimize","imageQuality":75} to 'stages'`},
		{name: "stages on a screenshot route", hint: screenshot, field: "stages", want: "screenshots take no 'stages'"},
		{name: "Gotenberg 8 file field on a PDF route", hint: convertFormFieldHint, field: "facturxXml", file: true, want: `Gotenberg 9 reads every file from 'files': upload it there, and add {"op":"remediate","profile":"Factur-X","xml":"invoice.xml"} to 'stages'`},
		{name: "file fields are free-form on a screenshot route", hint: screenshot, field: "watermark", file: true, want: ""},
		{name: "free-form file field", hint: convertFormFieldHint, field: "assets", file: true, want: ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := &api.ContextMock{Context: new(api.Context)}
			ctx.SetValues(tc.values)

			if got := tc.hint(ctx.FormData())(tc.field, tc.value, tc.file); got != tc.want {
				t.Errorf("hint(%q, %q, %t) = %q, want %q", tc.field, tc.value, tc.file, got, tc.want)
			}
		})
	}
}

// TestIsLocalPage pins the one URL the user lists do not govern: the exact
// page a route wrote, not another file of its directory.
func TestIsLocalPage(t *testing.T) {
	const local = "file:///tmp/work/request/page.html"

	for _, tc := range []struct {
		name  string
		url   string
		local string
		want  bool
	}{
		{name: "the page", url: local, local: local, want: true},
		{name: "the page, re-encoded", url: "file:///tmp/work/request/%70age.html", local: local, want: true},
		{name: "another file of the directory", url: "file:///tmp/work/request/image.png", local: local, want: false},
		{name: "another directory", url: "file:///tmp/other/page.html", local: local, want: false},
		{name: "the page with a query", url: local + "?x=1", local: local, want: false},
		{name: "a host", url: "file://host/tmp/work/request/page.html", local: local, want: false},
		{name: "http", url: "http://tmp/work/request/page.html", local: local, want: false},
		{name: "no local page", url: local, local: "", want: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := isLocalPage(tc.url, tc.local); got != tc.want {
				t.Errorf("isLocalPage(%q, %q) = %t, want %t", tc.url, tc.local, got, tc.want)
			}
		})
	}
}

func TestFormDataChromiumOptions_ExtraHttpHeaderScope(t *testing.T) {
	for _, tc := range []struct {
		name      string
		value     string
		wantValue string
		wantScope bool
		wantErr   bool
	}{
		{name: "value starting with scope", value: `scoped;scope=https://x`, wantValue: "scoped", wantScope: true},
		{name: "scoped alone", value: `scoped`, wantValue: "scoped"},
		{name: "scope alone", value: `scope=https://x`, wantValue: "", wantScope: true},
		{name: "spaced key", value: `foo; Scope = https://x`, wantValue: "foo", wantScope: true},
		{name: "bare scope key", value: `foo;scope`, wantErr: true},
		{name: "quoted token with semicolon", value: `a="x;y"`, wantValue: `a="x; y"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := &api.ContextMock{Context: new(api.Context)}
			headers, err := json.Marshal(map[string]string{"X-Test": tc.value})
			if err != nil {
				t.Fatalf("marshal headers: %v", err)
			}
			ctx.SetValues(map[string][]string{"extraHttpHeaders": {string(headers)}})

			form, options := FormDataChromiumOptions(ctx.Context)
			err = form.Validate()
			if tc.wantErr {
				if err == nil {
					t.Fatal("expected an error, got none")
				}
				return
			}
			if err != nil {
				t.Fatalf("expected no error, got: %v", err)
			}
			if len(options.ExtraHttpHeaders) != 1 {
				t.Fatalf("got %d headers, want 1", len(options.ExtraHttpHeaders))
			}
			h := options.ExtraHttpHeaders[0]
			if h.Value != tc.wantValue {
				t.Errorf("value = %q, want %q", h.Value, tc.wantValue)
			}
			if (h.Scope != nil) != tc.wantScope {
				t.Errorf("scope set = %v, want %v", h.Scope != nil, tc.wantScope)
			}
		})
	}
}

func TestFormDataChromiumOptions_WaitDelay(t *testing.T) {
	for _, tc := range []struct {
		name      string
		value     string
		timeout   time.Duration
		want      time.Duration
		wantError string
	}{
		{name: "within the timeout", value: "2s", timeout: 30 * time.Second, want: 2 * time.Second},
		{name: "unknown timeout", value: "2m", want: 2 * time.Minute},
		{name: "absent", timeout: 30 * time.Second},
		{name: "beyond the timeout", value: "40s", timeout: 30 * time.Second, wantError: "form field 'waitDelay' is invalid (got '40s', must be shorter than the API timeout of 30s: raise --api-timeout (API_TIMEOUT) or lower the delay)"},
		{name: "equal to the timeout", value: "30s", timeout: 30 * time.Second, wantError: "must be shorter than the API timeout of 30s"},
		{name: "not a duration", value: "40", timeout: 30 * time.Second, wantError: "form field 'waitDelay' is invalid (got '40', want a duration such as 500ms or 2s)"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := &api.ContextMock{Context: new(api.Context)}
			ctx.SetTimeout(tc.timeout)
			values := map[string][]string{}
			if tc.value != "" {
				values["waitDelay"] = []string{tc.value}
			}
			ctx.SetValues(values)

			form, options := FormDataChromiumOptions(ctx.Context)
			err := form.Validate()
			if tc.wantError != "" {
				if err == nil || !strings.Contains(clientMessage(err), tc.wantError) {
					t.Fatalf("expected an error containing %q, got: %v", tc.wantError, err)
				}
				return
			}
			if err != nil {
				t.Fatalf("expected no error, got: %v", err)
			}
			if options.WaitDelay != tc.want {
				t.Errorf("WaitDelay = %s, want %s", options.WaitDelay, tc.want)
			}
		})
	}
}

// clientMessage returns the message of the 400 err answers.
func clientMessage(err error) string {
	var httpErr api.HttpError
	if !errors.As(err, &httpErr) {
		return err.Error()
	}
	_, message := httpErr.HttpError()
	return message
}

// newMarkdownPage writes page as the index.html of a Markdown request, beside
// a.md and b.md, and returns the request context and the paths to pass to
// [markdownToHtml].
func newMarkdownPage(t *testing.T, reqCtx context.Context, page string) (*api.Context, string, []string) {
	t.Helper()

	dir := t.TempDir()
	ctx := &api.Context{Context: reqCtx}
	(&api.ContextMock{Context: ctx}).SetDirPath(dir)

	write := func(filename, content string) string {
		t.Helper()

		path := ctx.GeneratePathFromFilename(filename)
		err := os.WriteFile(path, []byte(content), 0o600)
		if err != nil {
			t.Fatalf("write %s: %v", filename, err)
		}

		return path
	}

	inputPath := write("index.html", page)
	markdownPaths := []string{
		write("a.md", "# A\n"),
		write("b.md", "*b*\n"),
	}

	return ctx, inputPath, markdownPaths
}

// TestMarkdownToHtml pins what the index.html of the Markdown routes renders
// to: its text as is, each {{ toHTML "<file>" }} action replaced by the
// sanitized HTML of that Markdown file.
func TestMarkdownToHtml(t *testing.T) {
	for _, tc := range []struct {
		scenario string
		page     string
		want     string
	}{
		{scenario: "empty page", page: "", want: ""},
		{scenario: "plain text", page: "<html><body><p>Hi</p></body></html>", want: "<html><body><p>Hi</p></body></html>"},
		{scenario: "single toHTML", page: `<body>{{ toHTML "a.md" }}</body>`, want: "<body><h1>A</h1>\n</body>"},
		{scenario: "several toHTML", page: `{{ toHTML "a.md" }}<hr>{{toHTML "b.md"}}`, want: "<h1>A</h1>\n<hr><p><em>b</em></p>\n"},
		{scenario: "backtick string literal", page: "{{ toHTML `a.md` }}", want: "<h1>A</h1>\n"},
		{scenario: "trim markers", page: "<div>\n  {{- toHTML \"a.md\" -}}\n</div>", want: "<div><h1>A</h1>\n</div>"},
		{scenario: "template comment", page: "x{{/* note */}}y{{- /* trimmed */ -}} z", want: "xyz"},
		{scenario: "HTML comment", page: `<!-- note -->{{ toHTML "b.md" }}`, want: "<!-- note --><p><em>b</em></p>\n"},
	} {
		t.Run(tc.scenario, func(t *testing.T) {
			ctx, inputPath, markdownPaths := newMarkdownPage(t, context.Background(), tc.page)

			url, err := markdownToHtml(ctx, inputPath, markdownPaths)
			if err != nil {
				t.Fatalf("markdownToHtml() error = %v", err)
			}

			path, ok := strings.CutPrefix(url, "file://")
			if !ok || filepath.Dir(path) != ctx.DirPath() {
				t.Fatalf("url = %q, want a file:// URL in %s", url, ctx.DirPath())
			}

			got, err := os.ReadFile(path)
			if err != nil {
				t.Fatalf("read result: %v", err)
			}

			if string(got) != tc.want {
				t.Errorf("result = %q, want %q", got, tc.want)
			}
		})
	}
}

// TestMarkdownToHtml_ListsAndDollars pins that an ordered list keeps its first
// number through the sanitizer, that prices print as written, and that a formula
// keeps the delimiters a script such as MathJax reads.
func TestMarkdownToHtml_ListsAndDollars(t *testing.T) {
	for _, tc := range []struct {
		scenario string
		markdown string
		want     string
	}{
		{scenario: "list from 5", markdown: "5. five\n6. six\n", want: "<ol start=\"5\">\n<li>five</li>\n<li>six</li>\n</ol>\n"},
		{scenario: "list from 1", markdown: "1. one\n2. two\n", want: "<ol>\n<li>one</li>\n<li>two</li>\n</ol>\n"},
		{scenario: "start of an HTML list that is no number", markdown: "<ol start=\"x\"><li>a</li></ol>\n", want: "<ol><li>a</li></ol>\n"},
		{scenario: "two prices", markdown: "$5 and $6\n", want: "<p>$5 and $6</p>\n"},
		{scenario: "a range of prices", markdown: "$5-$6\n", want: "<p>$5-$6</p>\n"},
		{scenario: "prices around formatted text", markdown: "$5 and *more* than $6\n", want: "<p>$5 and <em>more</em> than $6</p>\n"},
		{scenario: "one price", markdown: "only $5\n", want: "<p>only $5</p>\n"},
		{scenario: "a sign at the end", markdown: "in $\n", want: "<p>in $</p>\n"},
		{scenario: "two signs together", markdown: "a $$ b\n", want: "<p>a $$ b</p>\n"},
		{scenario: "formula", markdown: "so $E = mc^2$ holds\n", want: "<p>so <span>\\(E = mc^2\\)</span> holds</p>\n"},
		{scenario: "formula of one letter", markdown: "$x$\n", want: "<p><span>\\(x\\)</span></p>\n"},
	} {
		t.Run(tc.scenario, func(t *testing.T) {
			ctx, inputPath, markdownPaths := newMarkdownPage(t, context.Background(), `{{ toHTML "a.md" }}`)

			err := os.WriteFile(markdownPaths[0], []byte(tc.markdown), 0o600)
			if err != nil {
				t.Fatalf("write a.md: %v", err)
			}

			url, err := markdownToHtml(ctx, inputPath, markdownPaths)
			if err != nil {
				t.Fatalf("markdownToHtml() error = %v", err)
			}

			got, err := os.ReadFile(strings.TrimPrefix(url, "file://"))
			if err != nil {
				t.Fatalf("read result: %v", err)
			}

			if string(got) != tc.want {
				t.Errorf("result = %q, want %q", got, tc.want)
			}
		})
	}
}

// TestMarkdownToHtml_Rejects pins that an index.html holding anything but
// text, comments and {{ toHTML "<file>" }} actions, or naming a Markdown file
// twice or one the request lacks, answers 400 without writing a page. The page
// is never executed, so no action can loop, recurse or read data.
func TestMarkdownToHtml_Rejects(t *testing.T) {
	for _, tc := range []struct {
		scenario string
		page     string
		want     string
	}{
		{scenario: "range over an integer", page: `{{ range 1000000000000000 }}{{ end }}`},
		{scenario: "range with toHTML", page: `{{ range 3 }}{{ toHTML "a.md" }}{{ end }}`},
		{scenario: "if", page: `{{ if true }}x{{ end }}`},
		{scenario: "with", page: `{{ with "a.md" }}{{ toHTML . }}{{ end }}`},
		{scenario: "dot", page: `{{ . }}`},
		{scenario: "field", page: `{{ .Secret }}`},
		{scenario: "variable declaration", page: `{{ $x := toHTML "a.md" }}`},
		{scenario: "variable argument", page: `{{ $x := "a.md" }}{{ toHTML $x }}`},
		{scenario: "variable assignment", page: `{{ $x := "a.md" }}{{ $x = "b.md" }}`},
		{scenario: "pipeline", page: `{{ toHTML "a.md" | toHTML }}`},
		{scenario: "parenthesized pipeline", page: `{{ (toHTML "a.md") }}`},
		{scenario: "parenthesized argument", page: `{{ toHTML ("a.md") }}`},
		{scenario: "no argument", page: `{{ toHTML }}`},
		{scenario: "two arguments", page: `{{ toHTML "a.md" "b.md" }}`},
		{scenario: "number argument", page: `{{ toHTML 1 }}`},
		{scenario: "bare string", page: `{{ "a.md" }}`},
		{scenario: "define", page: `{{ define "t" }}x{{ end }}{{ template "t" }}`},
		{scenario: "nested define", page: `{{ define "a" }}{{ template "b" }}{{ template "b" }}{{ end }}{{ define "b" }}xx{{ end }}`},
		{scenario: "block", page: `{{ block "t" . }}x{{ end }}`},
		{scenario: "redefined page", page: `{{ define "index.html" }}{{ template "index.html" }}{{ end }}`},
		{scenario: "redefined page holding text", page: `{{ define "index.html" }}x{{ end }}`},
		{scenario: "template", page: `{{ template "index.html" }}`},
		{scenario: "printf", page: `{{ printf "%s" "a.md" }}`},
		{scenario: "len", page: `{{ len "a.md" }}`},
		{scenario: "unclosed action", page: `{{ toHTML "a.md"`},
		{
			scenario: "message",
			page:     "<p>\n{{ range 3 }}{{ toHTML \"a.md\" }}{{ end }}",
			want:     `Invalid form data: file 'index.html' is invalid (index.html:2:9: got '{{range 3}}', want text and {{ toHTML "<file>" }} actions)`,
		},
		{
			scenario: "Markdown file named twice",
			page:     `{{ toHTML "a.md" }}{{ toHTML "b.md" }}{{ toHTML "a.md" }}`,
			want:     `Invalid form data: file 'index.html' is invalid (index.html:1:41: got toHTML on 'a.md' a second time, want one toHTML action per Markdown file)`,
		},
		{
			scenario: "Markdown files not found",
			page:     `{{ toHTML "a.md" }}{{ toHTML "c.md" }}{{ toHTML "d.md" }}`,
			want:     "Markdown file(s) not found: 'c.md'\n'd.md'",
		},
	} {
		t.Run(tc.scenario, func(t *testing.T) {
			ctx, inputPath, markdownPaths := newMarkdownPage(t, context.Background(), tc.page)

			_, err := markdownToHtml(ctx, inputPath, markdownPaths)
			if err == nil {
				t.Fatal("markdownToHtml() error = nil, want a 400")
			}

			status, message := api.ParseError(err)
			if status != http.StatusBadRequest {
				t.Errorf("status = %d, want %d (error: %v)", status, http.StatusBadRequest, err)
			}

			if tc.want != "" && message != tc.want {
				t.Errorf("message = %q, want %q", message, tc.want)
			}

			entries, err := os.ReadDir(ctx.DirPath())
			if err != nil {
				t.Fatalf("read directory: %v", err)
			}

			if len(entries) != 1+len(markdownPaths) {
				t.Errorf("directory holds %d files, want only the %d uploads", len(entries), 1+len(markdownPaths))
			}
		})
	}
}

// TestMarkdownToHtml_ManyFilesNotFound pins that the message names the first
// missing files, and how many more there are.
func TestMarkdownToHtml_ManyFilesNotFound(t *testing.T) {
	var page strings.Builder
	for i := range 1000 {
		fmt.Fprintf(&page, "{{ toHTML \"missing-%d.md\" }}", i)
	}

	ctx, inputPath, markdownPaths := newMarkdownPage(t, context.Background(), page.String())

	_, err := markdownToHtml(ctx, inputPath, markdownPaths)
	status, message := api.ParseError(err)
	if status != http.StatusBadRequest {
		t.Errorf("status = %d, want %d (error: %v)", status, http.StatusBadRequest, err)
	}
	if !strings.HasSuffix(message, "'missing-49.md'\n(950 more file(s) omitted)") {
		t.Errorf("message = %q, want 50 files and the count of the others", message)
	}
}

// TestMarkdownToHtml_Cancelled pins that writing the page stops once the
// request is done.
func TestMarkdownToHtml_Cancelled(t *testing.T) {
	reqCtx, cancel := context.WithCancel(context.Background())
	cancel()

	ctx, inputPath, markdownPaths := newMarkdownPage(t, reqCtx, `{{ toHTML "a.md" }}`)

	_, err := markdownToHtml(ctx, inputPath, markdownPaths)
	if !errors.Is(err, context.Canceled) {
		t.Errorf("markdownToHtml() error = %v, want %v", err, context.Canceled)
	}
}
