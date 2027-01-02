package chromium

import (
	"bufio"
	"context"
	"log/slog"
	"net"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/network"
	"github.com/chromedp/cdproto/runtime"
	"github.com/chromedp/cdproto/target"
	"github.com/chromedp/chromedp"
	"github.com/dlclark/regexp2/v2"

	"github.com/gotenberg/gotenberg/v9/pkg/gotenberg"
)

func TestNormalizeDomain(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want string
	}{
		{name: "empty", in: "", want: ""},
		{name: "spaces", in: "   ", want: ""},
		{name: "simple", in: "example.com", want: "example.com"},
		{name: "mixed case", in: "ExAmPlE.Com", want: "example.com"},
		{name: "leading wildcard", in: "*.example.com", want: "example.com"},
		{name: "leading dot", in: ".example.com", want: "example.com"},
		{name: "with scheme and path", in: "https://example.com/foo/bar", want: "example.com"},
		{name: "with port", in: "example.com:443", want: "example.com"},
		{name: "with scheme and port", in: "https://example.com:443/foo", want: "example.com"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := normalizeDomain(tt.in); got != tt.want {
				t.Fatalf("normalizeDomain(%q) = %q, want %q", tt.in, got, tt.want)
			}
		})
	}
}

func TestMatchesAnyDomain(t *testing.T) {
	host := "browser.sentry-cdn.com"

	if !matchesAnyDomain(host, []string{"sentry-cdn.com"}) {
		t.Fatalf("expected %q to match %q", host, "sentry-cdn.com")
	}

	if matchesAnyDomain("not-sentry-cdn.com", []string{"sentry-cdn.com"}) {
		t.Fatalf("expected %q to not match %q", "not-sentry-cdn.com", "sentry-cdn.com")
	}
}

func TestIsIgnoredDomain(t *testing.T) {
	ignore := normalizeDomains([]string{"sentry.io"})

	for _, tc := range []struct {
		rawURL  string
		ignored bool
	}{
		{rawURL: "https://sentry.io/api/123", ignored: true},
		{rawURL: "https://sub.sentry.io/api/123", ignored: true},
		{rawURL: "https://other.com/api/123", ignored: false},
		// No host filtering possible.
		{rawURL: "data:text/plain,hello", ignored: false},
		{rawURL: "", ignored: false},
	} {
		if got := isIgnoredDomain(tc.rawURL, ignore); got != tc.ignored {
			t.Errorf("isIgnoredDomain(%q) = %t, want %t", tc.rawURL, got, tc.ignored)
		}
	}

	if isIgnoredDomain("https://sentry.io/api/123", nil) {
		t.Error("expected no domain to be ignored without domains")
	}
}

func TestRequestURLs(t *testing.T) {
	t.Run("a settled request leaves", func(t *testing.T) {
		urls := &requestURLs{byID: make(map[network.RequestID]string)}
		urls.sent("1", "https://example.com/style.css?token=secret")

		if got := urls.settled("1"); got != "https://example.com/style.css?token=secret" {
			t.Fatalf("expected the request's URL, got %q", got)
		}
		if got := urls.settled("1"); got != "" {
			t.Fatalf("expected a settled request to be gone, got %q", got)
		}
	})

	t.Run("a redirect replaces the URL", func(t *testing.T) {
		urls := &requestURLs{byID: make(map[network.RequestID]string)}
		urls.sent("1", "https://example.com/old.css")
		urls.sent("1", "https://cdn.example.com/new.css")

		if got := urls.settled("1"); got != "https://cdn.example.com/new.css" {
			t.Fatalf("expected the redirect's URL, got %q", got)
		}
	})

	t.Run("only web URLs are kept", func(t *testing.T) {
		urls := &requestURLs{byID: make(map[network.RequestID]string)}
		urls.sent("1", "data:image/png;base64,AAAA")
		urls.sent("2", "file:///tmp/index.html")

		if len(urls.byID) != 0 {
			t.Fatalf("expected no URL kept, got %v", urls.byID)
		}
	})

	t.Run("the cap holds, a tracked request still follows its redirects", func(t *testing.T) {
		urls := &requestURLs{byID: make(map[network.RequestID]string)}
		for i := range maxTrackedRequests {
			urls.sent(network.RequestID(strconv.Itoa(i)), "https://example.com/"+strconv.Itoa(i))
		}
		urls.sent("over", "https://example.com/over")
		urls.sent("0", "https://example.com/redirected")

		if len(urls.byID) != maxTrackedRequests {
			t.Fatalf("expected %d URLs, got %d", maxTrackedRequests, len(urls.byID))
		}
		if got := urls.settled("over"); got != "" {
			t.Fatalf("expected the request past the cap to be dropped, got %q", got)
		}
		if got := urls.settled("0"); got != "https://example.com/redirected" {
			t.Fatalf("expected the tracked request's redirect, got %q", got)
		}
	})
}

// TestBlockedResponses pins the status found for a response Chromium blocks,
// whichever of its status and its failure comes first.
// See https://github.com/gotenberg/gotenberg/issues/1801.
func TestBlockedResponses(t *testing.T) {
	const image = "https://example.com/image.png"

	for _, tc := range []struct {
		name     string
		events   func(b *blockedResponses) (string, int64)
		wantURL  string
		wantCode int64
		wantLeft int
	}{
		{
			name: "the status comes first",
			events: func(b *blockedResponses) (string, int64) {
				b.sent("1", image)
				b.answered("1", 404)
				return b.failed("1")
			},
			wantURL: image, wantCode: 404,
		},
		{
			name: "the failure comes first",
			events: func(b *blockedResponses) (string, int64) {
				b.sent("1", image)
				b.failed("1")
				return b.answered("1", 404)
			},
			wantURL: image, wantCode: 404,
		},
		{
			name: "no status before the failure",
			events: func(b *blockedResponses) (string, int64) {
				b.sent("1", image)
				return b.answered("1", 404)
			},
			wantLeft: 1,
		},
		{
			name: "no server answered",
			events: func(b *blockedResponses) (string, int64) {
				b.sent("1", image)
				return b.failed("1")
			},
			wantLeft: 1,
		},
		{
			name: "the response reached the page, then failed",
			events: func(b *blockedResponses) (string, int64) {
				b.sent("1", image)
				b.answered("1", 404)
				b.forget("1")
				return b.failed("1")
			},
		},
		{
			name: "a redirect to a blocked response",
			events: func(b *blockedResponses) (string, int64) {
				b.sent("1", "https://example.com/old.png")
				b.answered("1", 302)
				b.sent("1", image)
				b.answered("1", 404)
				return b.failed("1")
			},
			wantURL: image, wantCode: 404,
		},
		{
			name: "a redirect's status after the next request",
			events: func(b *blockedResponses) (string, int64) {
				b.sent("1", "https://example.com/old.png")
				b.sent("1", image)
				b.answered("1", 302)
				return b.failed("1")
			},
			wantLeft: 1,
		},
		{
			name: "not a web URL",
			events: func(b *blockedResponses) (string, int64) {
				b.sent("1", "file:///tmp/image.png")
				b.answered("1", 404)
				return b.failed("1")
			},
		},
		{
			name: "past the cap",
			events: func(b *blockedResponses) (string, int64) {
				for i := range maxTrackedRequests {
					b.sent(network.RequestID("r"+strconv.Itoa(i)), image)
				}
				b.sent("1", image)
				b.answered("1", 404)
				return b.failed("1")
			},
			wantLeft: maxTrackedRequests,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := &blockedResponses{byID: make(map[network.RequestID]*blockedResponse)}

			gotURL, gotCode := tc.events(b)
			if gotURL != tc.wantURL || gotCode != tc.wantCode {
				t.Errorf("got %q, %d, want %q, %d", gotURL, gotCode, tc.wantURL, tc.wantCode)
			}
			if len(b.byID) != tc.wantLeft {
				t.Errorf("expected %d requests left, got %d", tc.wantLeft, len(b.byID))
			}
		})
	}
}

func TestIsAllowedFileSubResource(t *testing.T) {
	for _, tc := range []struct {
		name     string
		rawURL   string
		prefixes []string
		want     bool
	}{
		{
			name:     "empty prefix list default denies",
			rawURL:   "file:///tmp/work-uuid/request-uuid/index.html",
			prefixes: nil,
			want:     false,
		},
		{
			name:     "match within the sole prefix",
			rawURL:   "file:///tmp/work-uuid/request-uuid/index.html",
			prefixes: []string{"/tmp/work-uuid/request-uuid"},
			want:     true,
		},
		{
			name:     "sibling request directory rejected",
			rawURL:   "file:///tmp/work-uuid/other-request-uuid/secret.html",
			prefixes: []string{"/tmp/work-uuid/request-uuid"},
			want:     false,
		},
		{
			name:     "parent tmp directory rejected",
			rawURL:   "file:///tmp/",
			prefixes: []string{"/tmp/work-uuid/request-uuid"},
			want:     false,
		},
		{
			name:     "match among several prefixes",
			rawURL:   "file:///tmp/work-uuid/request-b/asset.css",
			prefixes: []string{"/tmp/work-uuid/request-a", "/tmp/work-uuid/request-b"},
			want:     true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := isAllowedFileSubResource(tc.rawURL, tc.prefixes); got != tc.want {
				t.Fatalf("isAllowedFileSubResource(%q, %v) = %v, want %v", tc.rawURL, tc.prefixes, got, tc.want)
			}
		})
	}
}

// TestFormatConsoleMessage pins how console call arguments render in the
// error response of "failOnConsoleMessageTypes".
// See https://github.com/gotenberg/gotenberg/issues/1667.
func TestFormatConsoleMessage(t *testing.T) {
	tests := []struct {
		name string
		args []*runtime.RemoteObject
		want string
	}{
		{name: "no arguments", args: nil, want: ""},
		{name: "string is unquoted", args: []*runtime.RemoteObject{{Type: runtime.TypeString, Value: []byte(`"an error message"`)}}, want: "an error message"},
		{name: "escaped string", args: []*runtime.RemoteObject{{Type: runtime.TypeString, Value: []byte(`"line 1\nline 2"`)}}, want: "line 1\nline 2"},
		{name: "number", args: []*runtime.RemoteObject{{Type: runtime.TypeNumber, Value: []byte(`42`)}}, want: "42"},
		{name: "unserializable", args: []*runtime.RemoteObject{{Type: runtime.TypeNumber, UnserializableValue: "NaN"}}, want: "NaN"},
		{name: "object", args: []*runtime.RemoteObject{{Type: runtime.TypeObject, Description: "Error: boom"}}, want: "Error: boom"},
		{name: "undefined", args: []*runtime.RemoteObject{{Type: runtime.TypeUndefined}}, want: "undefined"},
		{name: "nil argument", args: []*runtime.RemoteObject{nil, {Type: runtime.TypeString, Value: []byte(`"foo"`)}}, want: "foo"},
		{
			name: "several arguments",
			args: []*runtime.RemoteObject{
				{Type: runtime.TypeString, Value: []byte(`"total:"`)},
				{Type: runtime.TypeNumber, Value: []byte(`3`)},
				{Type: runtime.TypeBoolean, Value: []byte(`true`)},
			},
			want: "total: 3 true",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := formatConsoleMessage(tt.args); got != tt.want {
				t.Fatalf("formatConsoleMessage() = %q, want %q", got, tt.want)
			}
		})
	}
}

// TestFormatConsoleMessage_Truncates guards the size cap: a long message is cut
// to [maxConsoleMessageLength] bytes on a rune boundary.
func TestFormatConsoleMessage_Truncates(t *testing.T) {
	// "é" is two bytes, so the cut lands in the middle of a rune.
	long := "a" + strings.Repeat("é", maxConsoleMessageLength)
	got := formatConsoleMessage([]*runtime.RemoteObject{{Type: runtime.TypeString, Value: []byte(`"` + long + `"`)}})

	if !strings.HasSuffix(got, "...") {
		t.Fatalf("formatConsoleMessage() = %q, want a truncated message", got)
	}
	if len(got) > maxConsoleMessageLength+len("...") {
		t.Errorf("len = %d, want at most %d", len(got), maxConsoleMessageLength+len("..."))
	}
	if !utf8.ValidString(got) {
		t.Error("truncated message is not valid UTF-8")
	}
}

func TestWebSocketHostPort(t *testing.T) {
	for _, tc := range []struct {
		url  string
		want string
		ok   bool
	}{
		{"wss://Denied.Example/ws", "denied.example:443", true},
		{"ws://denied.example/ws", "denied.example:80", true},
		{"wss://denied.example:8443/ws", "denied.example:8443", true},
		{"ws://[::1]:9000/", "[::1]:9000", true},
		{"https://denied.example/", "", false},
		{"wss:///ws", "", false},
	} {
		t.Run(tc.url, func(t *testing.T) {
			got, ok := webSocketHostPort(tc.url)
			if got != tc.want || ok != tc.ok {
				t.Fatalf("webSocketHostPort(%q) = %q, %t; want %q, %t", tc.url, got, ok, tc.want, tc.ok)
			}
		})
	}
}

// TestListenForEventWebSocketCreated_live_cutsHandshake checks that the
// handshake of a refused WebSocket does not leave, even while the tab stays
// open. The refused one comes first: the first connection of a browser takes
// about 100 ms, far more than the cut, which cannot recall a handshake whose
// tunnel is opening.
func TestListenForEventWebSocketCreated_live_cutsHandshake(t *testing.T) {
	const host = "192.0.2.1:80"

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	t.Cleanup(func() { _ = listener.Close() })

	// The proxy opens no tunnel: a request for one to host is enough.
	tunnels := make(chan struct{}, 1)
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			go func() {
				defer func() { _ = conn.Close() }()

				request, err := http.ReadRequest(bufio.NewReader(conn))
				if err != nil {
					return
				}
				if request.Method == http.MethodConnect && request.Host == host {
					tunnels <- struct{}{}
				}
				_, _ = conn.Write([]byte("HTTP/1.1 502 Bad Gateway\r\nContent-Length: 0\r\nConnection: close\r\n\r\n"))
			}()
		}
	}()

	b := startLiveBrowser(t, browserArguments{proxyServer: "http://" + listener.Addr().String()})
	logger := slog.New(slog.DiscardHandler)

	for _, tc := range []struct {
		scenario string
		denyList []*regexp2.Regexp
		expect   bool
	}{
		{scenario: "refused", denyList: []*regexp2.Regexp{regexp2.MustCompile(`^ws://192\.0\.2\.1/`, regexp2.None)}},
		{scenario: "allowed", expect: true},
	} {
		t.Run(tc.scenario, func(t *testing.T) {
			timeoutCtx, timeoutCancel := context.WithTimeout(b.ctx, 10*time.Second)
			defer timeoutCancel()
			ctx, cancel := chromedp.NewContext(timeoutCtx)
			defer cancel()

			failed := make(chan string, 1)
			chromedp.ListenTarget(ctx, func(ev any) {
				if e, ok := ev.(*network.EventWebSocketFrameError); ok {
					failed <- e.ErrorMessage
				}
			})
			listenForEventWebSocketCreated(ctx, logger, eventWebSocketCreatedOptions{
				outbound: &gotenberg.OutboundPolicy{DenyList: tc.denyList},
				failures: new(conversionFailures),
				cancel:   func() {},
			})
			err := chromedp.Run(ctx, network.Enable(), chromedp.Evaluate(`new WebSocket("ws://192.0.2.1/"); 1`, nil))
			if err != nil {
				t.Fatalf("open the WebSocket: %v", err)
			}

			select {
			case message := <-failed:
				select {
				case <-tunnels:
					if !tc.expect {
						t.Errorf("expected no tunnel for the handshake, it failed with: %s", message)
					}
				default:
					if tc.expect {
						t.Errorf("expected a tunnel for the handshake, it failed with: %s", message)
					}
				}
			case <-ctx.Done():
				t.Error("expected the WebSocket to fail before the deadline")
			}
		})
	}
}

// TestIsMainPageResponse pins how a response is told to be the main page's: by
// the frame that loads it, the main frame's ID being the target's, and never
// by its URL, which Chromium normalizes and redirects change.
func TestIsMainPageResponse(t *testing.T) {
	const tab target.ID = "TAB"

	response := func(resourceType network.ResourceType, frameID cdp.FrameID, url string) *network.EventResponseReceived {
		return &network.EventResponseReceived{
			Type:     resourceType,
			FrameID:  frameID,
			Response: &network.Response{URL: url, Status: 404},
		}
	}

	for _, tc := range []struct {
		name     string
		ev       *network.EventResponseReceived
		targetID target.ID
		want     bool
	}{
		{name: "main frame document", ev: response(network.ResourceTypeDocument, "TAB", "https://example.com/"), targetID: tab, want: true},
		{name: "main frame document after a redirect", ev: response(network.ResourceTypeDocument, "TAB", "https://www.example.com/target"), targetID: tab, want: true},
		{name: "iframe document", ev: response(network.ResourceTypeDocument, "IFRAME", "https://example.com/missing"), targetID: tab, want: false},
		{name: "main frame script", ev: response(network.ResourceTypeScript, "TAB", "https://example.com/app.js"), targetID: tab, want: false},
		{name: "main frame image", ev: response(network.ResourceTypeImage, "TAB", "https://example.com/logo.png"), targetID: tab, want: false},
		{name: "unknown target", ev: response(network.ResourceTypeDocument, "", "https://example.com/"), targetID: "", want: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := isMainPageResponse(tc.ev, tc.targetID); got != tc.want {
				t.Errorf("isMainPageResponse() = %t, want %t", got, tc.want)
			}
		})
	}
}

// TestMainPageRequests pins which failed document loads are the main page's:
// the requests that load a document into the main frame, whose ID is the
// target's, file:// ones included. An iframe's document is a resource.
// See https://github.com/gotenberg/gotenberg/issues/1771.
func TestMainPageRequests(t *testing.T) {
	const tab target.ID = "TAB"

	request := func(id network.RequestID, resourceType network.ResourceType, frameID cdp.FrameID, url string) *network.EventRequestWillBeSent {
		return &network.EventRequestWillBeSent{
			RequestID: id,
			Type:      resourceType,
			FrameID:   frameID,
			Request:   &network.Request{URL: url},
		}
	}

	pages := &mainPageRequests{ids: make(map[network.RequestID]struct{})}
	pages.sent(request("page", network.ResourceTypeDocument, "TAB", "file:///tmp/abc/index.html"), tab)
	pages.sent(request("iframe", network.ResourceTypeDocument, "IFRAME", "https://www.google.com/"), tab)
	pages.sent(request("script", network.ResourceTypeScript, "TAB", "https://example.com/app.js"), tab)
	pages.sent(request("unknown", network.ResourceTypeDocument, "", "https://example.com/"), "")

	for _, tc := range []struct {
		id   network.RequestID
		want bool
	}{
		{"page", true},
		{"iframe", false},
		{"script", false},
		{"unknown", false},
	} {
		if got := pages.settled(tc.id); got != tc.want {
			t.Errorf("settled(%q) = %t, want %t", tc.id, got, tc.want)
		}
	}

	if pages.settled("page") {
		t.Error("expected a settled request to be gone")
	}
	if len(pages.ids) != 0 {
		t.Errorf("expected no request left, got %v", pages.ids)
	}
}

// TestStatusLine pins the status of a failing response: never a trailing
// ": ", which an empty reason phrase over HTTP/2 used to leave.
func TestStatusLine(t *testing.T) {
	for _, tc := range []struct {
		name     string
		code     int64
		reported string
		want     string
	}{
		{name: "standard code over HTTP/1.1", code: 404, reported: "Not Found", want: "404: Not Found"},
		{name: "standard code over HTTP/2", code: 404, reported: "", want: "404: Not Found"},
		{name: "standard code with a custom phrase", code: 503, reported: "Down For Maintenance", want: "503: Service Unavailable"},
		{name: "non-standard code with a phrase", code: 599, reported: "Network Connect Timeout", want: "599: Network Connect Timeout"},
		{name: "non-standard code without a phrase", code: 599, reported: "", want: "599"},
		{name: "non-standard code with a blank phrase", code: 499, reported: "  ", want: "499"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := statusLine(tc.code, tc.reported); got != tc.want {
				t.Errorf("statusLine(%d, %q) = %q, want %q", tc.code, tc.reported, got, tc.want)
			}
		})
	}
}

func TestIsTrap(t *testing.T) {
	for _, tc := range []struct {
		scenario string
		code     int64
		expect   bool
	}{
		{scenario: "SIGTRAP", code: 5, expect: true},
		{scenario: "SIGTRAP with a core dump", code: 5 | 0x80, expect: true},
		{scenario: "SIGILL", code: 4, expect: true},
		{scenario: "SIGABRT", code: 6, expect: true},
		{scenario: "SIGKILL", code: 9},
		{scenario: "SIGBUS", code: 7},
		{scenario: "SIGSEGV", code: 11},
		{scenario: "an exit", code: 5 << 8},
		{scenario: "none", code: 0},
	} {
		t.Run(tc.scenario, func(t *testing.T) {
			if got := isTrap(tc.code); got != tc.expect {
				t.Errorf("isTrap(%d) = %t, want %t", tc.code, got, tc.expect)
			}
		})
	}
}
