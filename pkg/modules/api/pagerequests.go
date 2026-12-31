package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/dlclark/regexp2/v2"

	"github.com/gotenberg/gotenberg/v9/pkg/gotenberg"
)

// Bounds on the scoped extra HTTP headers. Every scoped header is matched
// against every request of a page, so the total matching work is the product
// of the two counts. These caps bound the factors the client controls;
// [scopeMatchBudget] bounds the product. See
// https://github.com/gotenberg/gotenberg/issues/1588.
const (
	maxExtraHttpHeaders           = 64
	maxExtraHttpHeaderScopeLength = 1024

	// A scope pattern matches against a URL, which takes microseconds for any
	// reasonable pattern.
	extraHttpHeaderScopeMatchTimeout = 250 * time.Millisecond
)

const (
	// maxCookies bounds the cookies of a page, which Chromium takes one by
	// one. No real page meets it: browsers keep 180 cookies per domain, and a
	// few thousand in all.
	maxCookies = 3300

	// maxInvalidCookies caps the invalid cookies a message names.
	maxInvalidCookies = 5
)

// sameSites are the values of [Cookie.SameSite].
var sameSites = []string{"Strict", "Lax", "None"}

// Cookie is a cookie the requests of a page carry. See [FormData.Cookies].
type Cookie struct {
	// Name is the cookie name.
	// Required.
	Name string `json:"name"`

	// Value is the cookie value.
	// Required.
	Value string `json:"value"`

	// Domain is the cookie domain.
	// Required.
	Domain string `json:"domain"`

	// Path is the cookie path.
	// Optional.
	Path string `json:"path,omitempty"`

	// Secure sets the cookie secure if true.
	// Optional.
	Secure bool `json:"secure,omitempty"`

	// HttpOnly sets the cookie as HTTP-only if true.
	// Optional.
	HttpOnly bool `json:"httpOnly,omitempty"`

	// SameSite is the cookie's SameSite attribute: Strict, Lax or None.
	// Optional.
	SameSite string `json:"sameSite,omitempty"`
}

// Cookies binds a form field, a JSON array of cookies, to a variable. It
// populates an error if the value is no such array, if it holds more than 3300
// cookies, or if one misses its name, value or domain. sameSite takes any
// case. An absent or empty field keeps the variable's current value.
//
//	var cookies []api.Cookie
//
//	ctx.FormData().Cookies("cookies", &cookies)
func (form *FormData) Cookies(key string, target *[]Cookie) *FormData {
	return form.Custom(key, func(value string) error {
		if value == "" {
			return nil
		}

		cookies, err := decodeArray[Cookie](value, maxCookies)
		if errors.Is(err, errTooManyEntries) {
			return fmt.Errorf("too many cookies, expected at most %d", maxCookies)
		}
		if err != nil {
			return wantJSON(`a JSON array such as [{"name":"session","value":"abc","domain":"example.com"}]`, err)
		}

		var invalid []error
		for i := range cookies {
			errCookie := cookies[i].normalize(i)
			if errCookie != nil {
				invalid = append(invalid, errCookie)
			}
		}
		if more := len(invalid) - maxInvalidCookies; more > 0 {
			invalid = append(invalid[:maxInvalidCookies], fmt.Errorf("and %d more invalid cookies", more))
		}
		if len(invalid) > 0 {
			return errors.Join(invalid...)
		}

		*target = cookies

		return nil
	})
}

// normalize gives the sameSite of the cookie at index its canonical case. It
// returns an error for a cookie without a name, a value or a domain, or with
// an unknown sameSite.
func (c *Cookie) normalize(index int) error {
	if strings.TrimSpace(c.Name) == "" || strings.TrimSpace(c.Value) == "" || strings.TrimSpace(c.Domain) == "" {
		return fmt.Errorf("cookie %d must have its name, value and domain set", index)
	}

	// See https://github.com/gotenberg/gotenberg/issues/1331.
	if c.SameSite == "" {
		return nil
	}
	known := slices.IndexFunc(sameSites, func(s string) bool { return strings.EqualFold(s, c.SameSite) })
	if known < 0 {
		return fmt.Errorf("the sameSite of cookie %d must be %s", index, OrList(sameSites))
	}
	c.SameSite = sameSites[known]

	return nil
}

// ExtraHttpHeader is an HTTP header the requests of a page carry. See
// [FormData.ExtraHttpHeaders].
type ExtraHttpHeader struct {
	// Name is the header name.
	// Required.
	Name string

	// Value is the header value.
	// Required.
	Value string

	// Scope matches the URLs of the requests that carry the header. A nil
	// Scope matches every one.
	// Optional.
	Scope *regexp2.Regexp
}

// String renders the header with its value masked: values often carry
// credentials, such as an Authorization header, that must never reach the logs.
func (h ExtraHttpHeader) String() string {
	scope := "<nil>"
	if h.Scope != nil {
		scope = h.Scope.String()
	}
	return fmt.Sprintf("{Name:%s Value:*** Scope:%s}", h.Name, scope)
}

// ExtraHttpHeaderNames returns the names of headers, for the logs, which leave
// the values out.
func ExtraHttpHeaderNames(headers []ExtraHttpHeader) string {
	names := make([]string, len(headers))
	for i, header := range headers {
		names[i] = header.Name
	}

	return strings.Join(names, ", ")
}

// ExtraHttpHeaders binds a form field, a JSON object of headers, to a
// variable, sorted by name. A value may end with ;scope=<regular expression>,
// which limits its header to the URLs the expression matches. It populates an
// error if the value is no such object, or past 64 headers. An absent or empty
// field keeps the variable's current value.
//
//	var headers []api.ExtraHttpHeader
//
//	ctx.FormData().ExtraHttpHeaders("extraHttpHeaders", &headers)
func (form *FormData) ExtraHttpHeaders(key string, target *[]ExtraHttpHeader) *FormData {
	return form.Custom(key, func(value string) error {
		if value == "" {
			return nil
		}

		var values map[string]string
		err := json.Unmarshal([]byte(value), &values)
		if err != nil {
			return wantJSON(`a JSON object of strings such as {"X-Header":"value"}`, err)
		}

		if len(values) > maxExtraHttpHeaders {
			return fmt.Errorf("too many headers, got %d, expected at most %d", len(values), maxExtraHttpHeaders)
		}

		headers := make([]ExtraHttpHeader, 0, len(values))
		for name, value := range values {
			header, errHeader := parseExtraHttpHeader(name, value)
			if errHeader != nil {
				err = errors.Join(err, errHeader)
				continue
			}
			headers = append(headers, header)
		}
		if err != nil {
			return err
		}

		// JSON objects are unordered, and so is a map: sort for a stable order
		// across requests.
		slices.SortFunc(headers, func(a, b ExtraHttpHeader) int {
			return strings.Compare(a.Name, b.Name)
		})
		*target = headers

		return nil
	})
}

// parseExtraHttpHeader reads the value of the header name, whose scope is one
// of its tokens.
func parseExtraHttpHeader(name, value string) (ExtraHttpHeader, error) {
	var scope string
	var valueTokens []string

	for token := range strings.SplitSeq(value, ";") {
		// Only the exact key "scope" is special: a value such as "scoped" is a
		// plain token.
		key, _, _ := strings.Cut(token, "=")
		if !strings.EqualFold(strings.TrimSpace(key), "scope") {
			if token != "" {
				valueTokens = append(valueTokens, token)
			}
			continue
		}

		_, pattern, _ := strings.Cut(strings.Join(strings.Fields(token), ""), "=")
		if pattern == "" {
			return ExtraHttpHeader{}, fmt.Errorf("invalid scope '%s' for header '%s': provide a regex pattern after 'scope='", strings.TrimSpace(token), name)
		}
		scope = pattern
	}

	header := ExtraHttpHeader{Name: name, Value: strings.Join(valueTokens, "; ")}
	if scope == "" {
		return header, nil
	}

	if len(scope) > maxExtraHttpHeaderScopeLength {
		return ExtraHttpHeader{}, fmt.Errorf("scope regex pattern for header '%s' is too long, got %d characters, expected at most %d", name, len(scope), maxExtraHttpHeaderScopeLength)
	}

	pattern, err := regexp2.Compile(scope, regexp2.None)
	if err != nil {
		return ExtraHttpHeader{}, fmt.Errorf("invalid scope regex pattern for header '%s': %w", name, err)
	}
	pattern.MatchTimeout = extraHttpHeaderScopeMatchTimeout
	header.Scope = pattern

	return header, nil
}

// ExtraHttpHeaderSelector tells which extra HTTP headers a request of a page
// carries. Make one per conversion with [NewExtraHttpHeaderSelector]: its
// requests share the time their scopes may take. It is safe for concurrent
// use.
type ExtraHttpHeaderSelector struct {
	logger  *slog.Logger
	headers []ExtraHttpHeader
	budget  *scopeMatchBudget
}

// NewExtraHttpHeaderSelector returns the selector of headers.
func NewExtraHttpHeaderSelector(logger *slog.Logger, headers []ExtraHttpHeader) *ExtraHttpHeaderSelector {
	return &ExtraHttpHeaderSelector{
		logger:  logger,
		headers: headers,
		budget:  newScopeMatchBudget(scopeMatchBudgetPerConversion),
	}
}

// Select returns the headers the request to rawURL carries. It stops early,
// with none, once ctx is done.
func (s *ExtraHttpHeaderSelector) Select(ctx context.Context, rawURL string) []ExtraHttpHeader {
	var selected []ExtraHttpHeader
	var exhausted bool

	requestURL := gotenberg.RedactURL(rawURL)
	for _, header := range s.headers {
		// Nothing cancels an in-flight match, so stop as soon as the
		// conversion is over.
		if ctx.Err() != nil {
			return nil
		}

		if header.Scope == nil {
			s.logger.DebugContext(ctx, fmt.Sprintf("extra HTTP header '%s' will be set for request URL '%s'", header.Name, requestURL))
			selected = append(selected, header)
			continue
		}

		if !s.budget.tryAcquire() {
			// Treat the remaining scoped headers as non-matching rather than
			// spending more CPU on a request the client may already have
			// given up on.
			if !exhausted {
				exhausted = true
				s.logger.WarnContext(ctx, fmt.Sprintf("scope matching budget of %s exhausted, extra HTTP header '%s' and any subsequent scoped header will not be set; simplify the 'scope' patterns or reduce the number of scoped headers", scopeMatchBudgetPerConversion, header.Name))
			}
			continue
		}

		start := time.Now()
		ok, err := gotenberg.MatchPattern(header.Scope, rawURL)
		s.budget.consume(time.Since(start))

		switch {
		case err != nil:
			s.logger.ErrorContext(ctx, fmt.Sprintf("fail to match extra HTTP header '%s' scope with URL '%s': %s", header.Name, requestURL, err))
		case ok:
			s.logger.DebugContext(ctx, fmt.Sprintf("extra HTTP header '%s' (scoped) will be set for request URL '%s'", header.Name, requestURL))
			selected = append(selected, header)
		default:
			s.logger.DebugContext(ctx, fmt.Sprintf("extra HTTP header '%s' (scoped) will not be set for request URL '%s'", header.Name, requestURL))
		}
	}

	return selected
}

// scopeMatchBudgetPerConversion caps the total time a single conversion may
// spend matching scoped extra HTTP header patterns.
//
// The per-pattern MatchTimeout bounds one match, not their number: each
// request of a page is matched against every scoped header. Without a shared
// budget the total is the product of the two, both of which the client
// controls. See https://github.com/gotenberg/gotenberg/issues/1588.
const scopeMatchBudgetPerConversion = 5 * time.Second

// scopeMatchBudget is a time allowance shared by every scope match of a
// conversion. It is safe for concurrent use: the requests of a page run at
// once.
type scopeMatchBudget struct {
	remaining atomic.Int64
}

// newScopeMatchBudget returns a [scopeMatchBudget] allowing d of matching.
func newScopeMatchBudget(d time.Duration) *scopeMatchBudget {
	b := new(scopeMatchBudget)
	b.remaining.Store(int64(d))
	return b
}

// tryAcquire reports whether the budget still allows a match.
func (b *scopeMatchBudget) tryAcquire() bool {
	return b.remaining.Load() > 0
}

// consume subtracts the time a match took. It saturates at zero so that a long
// match cannot wrap the counter back into credit.
func (b *scopeMatchBudget) consume(d time.Duration) {
	for {
		current := b.remaining.Load()
		if current <= 0 {
			return
		}

		next := max(current-int64(d), 0)

		if b.remaining.CompareAndSwap(current, next) {
			return
		}
	}
}

// wantJSON returns the error of a value that does not decode: want, and where
// the decoder stopped when the value is not JSON at all. An error of a type
// names Go types, which mean nothing to a client.
func wantJSON(want string, err error) error {
	var syntaxErr *json.SyntaxError
	if errors.As(err, &syntaxErr) || errors.Is(err, io.ErrUnexpectedEOF) {
		return fmt.Errorf("want %s: %w", want, err)
	}

	return fmt.Errorf("want %s", want)
}
