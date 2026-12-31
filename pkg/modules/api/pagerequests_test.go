package api

import (
	"fmt"
	"log/slog"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dlclark/regexp2/v2"
)

func TestExtraHttpHeader_String_MasksValue(t *testing.T) {
	headers := []ExtraHttpHeader{
		{Name: "Authorization", Value: "Bearer s3cr3t"},
		{Name: "X-Scoped", Value: "s3cr3t", Scope: regexp2.MustCompile(`^https://example\.com`, regexp2.None)},
	}

	got := fmt.Sprintf("%+v", headers)
	if strings.Contains(got, "s3cr3t") {
		t.Fatalf("formatting leaks a header value: %s", got)
	}
	if !strings.Contains(got, "Authorization") || !strings.Contains(got, `^https://example\.com`) {
		t.Fatalf("formatting should keep names and scopes, got: %s", got)
	}
}

func TestExtraHttpHeaderNames(t *testing.T) {
	got := ExtraHttpHeaderNames([]ExtraHttpHeader{
		{Name: "Authorization", Value: "Bearer secret"},
		{Name: "X-Tenant", Value: "acme"},
	})
	if got != "Authorization, X-Tenant" {
		t.Errorf("ExtraHttpHeaderNames() = %q, want %q", got, "Authorization, X-Tenant")
	}
}

func TestFormData_Cookies(t *testing.T) {
	for _, tc := range []struct {
		name    string
		value   string
		want    []Cookie
		wantErr string
	}{
		{name: "absent"},
		{name: "sameSite in any case", value: `[{"name":"a","value":"1","domain":"x.test","sameSite":"lax"}]`, want: []Cookie{{Name: "a", Value: "1", Domain: "x.test", SameSite: "Lax"}}},
		{name: "unknown sameSite", value: `[{"name":"a","value":"1","domain":"x.test","sameSite":"some"}]`, wantErr: "the sameSite of cookie 0 must be Strict, Lax or None"},
		{name: "no domain", value: `[{"name":"a","value":"1"}]`, wantErr: "cookie 0 must have its name, value and domain set"},
		{name: "not an array", value: `{`, wantErr: "form field 'cookies' is invalid"},
		{name: "null", value: `null`},
		{name: "cut short", value: `[{"name":"a","value":"1","domain":"x.test"}`, wantErr: "want a JSON array such as"},
		{name: "a few invalid", value: `[{},{"name":"a","value":"1","domain":"x.test"},{}]`, wantErr: "(cookie 0 must have its name, value and domain set\ncookie 2 must have its name, value and domain set)"},
		{name: "many invalid", value: "[" + strings.Repeat("{},", 99) + "{}]", wantErr: "cookie 4 must have its name, value and domain set\nand 95 more invalid cookies)"},
		{name: "too many", value: "[" + strings.Repeat("{},", 3300) + "{}]", wantErr: "(too many cookies, expected at most 3300)"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			form := &FormData{values: map[string][]string{"cookies": {tc.value}}}

			var got []Cookie
			err := form.Cookies("cookies", &got).Validate()
			if tc.wantErr == "" && err != nil {
				t.Fatalf("Cookies() error = %v", err)
			}
			if tc.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tc.wantErr)) {
				t.Fatalf("Cookies() error = %v, want %q", err, tc.wantErr)
			}
			if !slices.Equal(got, tc.want) {
				t.Errorf("Cookies() = %+v, want %+v", got, tc.want)
			}
		})
	}
}

// The work, and the message, stop growing with the cookies past the limits.
func TestFormData_Cookies_BoundsTheWork(t *testing.T) {
	value := "[" + strings.Repeat("{},", 1_000_000) + "{}]"
	form := &FormData{values: map[string][]string{"cookies": {value}}}

	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)

	var got []Cookie
	form.Cookies("cookies", &got)

	runtime.ReadMemStats(&after)

	if form.errors == nil {
		t.Fatal("want an error")
	}
	if allocated := after.TotalAlloc - before.TotalAlloc; allocated > 32<<20 {
		t.Errorf("%d MiB allocated for an array past the limit", allocated>>20)
	}
}

func TestExtraHttpHeaderSelector_Select(t *testing.T) {
	selector := NewExtraHttpHeaderSelector(slog.New(slog.DiscardHandler), []ExtraHttpHeader{
		{Name: "X-Any", Value: "1"},
		{Name: "X-Scoped", Value: "2", Scope: regexp2.MustCompile(`^https://a\.test/`, regexp2.None)},
	})

	if got := ExtraHttpHeaderNames(selector.Select(t.Context(), "https://a.test/x.css")); got != "X-Any, X-Scoped" {
		t.Errorf("in scope: headers = %q", got)
	}
	if got := ExtraHttpHeaderNames(selector.Select(t.Context(), "https://b.test/x.css")); got != "X-Any" {
		t.Errorf("out of scope: headers = %q", got)
	}

	selector.budget.consume(time.Hour)
	if got := ExtraHttpHeaderNames(selector.Select(t.Context(), "https://a.test/x.css")); got != "X-Any" {
		t.Errorf("without time left: headers = %q", got)
	}
}

func TestParseExtraHttpHeader_EmptyScope(t *testing.T) {
	for _, tc := range []struct {
		name  string
		value string
	}{
		{name: "single empty scope", value: "Bearer tok; scope="},
		{name: "empty scope after valid scope", value: "Bearer tok; scope=^https://a.test/; scope="},
		{name: "bare scope key after valid scope", value: "Bearer tok; scope=^https://a.test/; scope"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := parseExtraHttpHeader("Authorization", tc.value)
			if err == nil {
				t.Fatal("expected an error, got none")
			}
			if strings.Contains(err.Error(), "^https://a.test/") {
				t.Fatalf("error blames the earlier valid scope: %v", err)
			}
		})
	}
}
