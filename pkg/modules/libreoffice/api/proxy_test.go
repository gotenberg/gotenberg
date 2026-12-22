package api

import (
	"archive/zip"
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dlclark/regexp2/v2"

	"github.com/gotenberg/gotenberg/v9/pkg/gotenberg"
)

func compileRegexes(t *testing.T, patterns ...string) []*regexp2.Regexp {
	t.Helper()
	out := make([]*regexp2.Regexp, 0, len(patterns))
	for _, p := range patterns {
		r, err := regexp2.Compile(p, regexp2.None)
		if err != nil {
			t.Fatalf("compile %q: %v", p, err)
		}
		out = append(out, r)
	}
	return out
}

func startProxy(t *testing.T, opts gotenberg.OutboundProxyOptions) *libreOfficeProxy {
	t.Helper()
	p := newLibreOfficeProxy(slog.New(slog.DiscardHandler), opts)
	err := p.Start()
	if err != nil {
		t.Fatalf("start proxy: %v", err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = p.Stop(ctx)
	})

	// A conversion that may send requests, so that the filters decide.
	detach := p.attach(context.Background(), slog.New(slog.DiscardHandler), true)
	t.Cleanup(detach)

	return p
}

func TestLibreOfficeProxy_HttpForwardAllowed(t *testing.T) {
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusTeapot)
		_, _ = w.Write([]byte("hello"))
	}))
	defer origin.Close()

	p := startProxy(t, gotenberg.OutboundProxyOptions{})

	proxyURL, _ := url.Parse("http://" + p.Addr())
	client := &http.Client{
		Transport: &http.Transport{Proxy: http.ProxyURL(proxyURL)},
		Timeout:   5 * time.Second,
	}

	resp, err := client.Get(origin.URL + "/foo")
	if err != nil {
		t.Fatalf("client.Get: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusTeapot {
		t.Fatalf("status: got %d, want %d", resp.StatusCode, http.StatusTeapot)
	}
	body, _ := io.ReadAll(resp.Body)
	if string(body) != "hello" {
		t.Fatalf("body: got %q, want %q", body, "hello")
	}
}

func TestLibreOfficeProxy_HttpForwardDenyListRejects(t *testing.T) {
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		t.Fatal("origin must not be reached")
	}))
	defer origin.Close()

	p := startProxy(t, gotenberg.OutboundProxyOptions{
		DenyList: compileRegexes(t, `.*`),
	})

	proxyURL, _ := url.Parse("http://" + p.Addr())
	client := &http.Client{
		Transport: &http.Transport{Proxy: http.ProxyURL(proxyURL)},
		Timeout:   5 * time.Second,
	}

	resp, err := client.Get(origin.URL + "/foo")
	if err != nil {
		t.Fatalf("client.Get: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("status: got %d, want %d", resp.StatusCode, http.StatusForbidden)
	}
}

func TestLibreOfficeProxy_HttpForwardDenyPrivateIPsRejects(t *testing.T) {
	// httptest binds on 127.0.0.1 (a private IP), so denyPrivateIPs
	// must reject the forward.
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		t.Fatal("origin must not be reached")
	}))
	defer origin.Close()

	p := startProxy(t, gotenberg.OutboundProxyOptions{DenyPrivateIPs: true})

	proxyURL, _ := url.Parse("http://" + p.Addr())
	client := &http.Client{
		Transport: &http.Transport{Proxy: http.ProxyURL(proxyURL)},
		Timeout:   5 * time.Second,
	}

	resp, err := client.Get(origin.URL + "/foo")
	if err != nil {
		t.Fatalf("client.Get: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("status: got %d, want %d", resp.StatusCode, http.StatusForbidden)
	}
}

func TestLibreOfficeProxy_ConnectTunnelHappyPath(t *testing.T) {
	// Bring up a tiny TCP echo server.
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen echo: %v", err)
	}
	defer listener.Close()

	go func() {
		conn, acceptErr := listener.Accept()
		if acceptErr != nil {
			return
		}
		defer conn.Close()
		_, _ = io.Copy(conn, conn)
	}()

	p := startProxy(t, gotenberg.OutboundProxyOptions{})

	conn, err := net.DialTimeout("tcp", p.Addr(), 2*time.Second)
	if err != nil {
		t.Fatalf("dial proxy: %v", err)
	}
	defer conn.Close()

	target := listener.Addr().String()
	_, err = fmt.Fprintf(conn, "CONNECT %s HTTP/1.1\r\nHost: %s\r\n\r\n", target, target)
	if err != nil {
		t.Fatalf("write CONNECT: %v", err)
	}

	reader := bufio.NewReader(conn)
	statusLine, err := reader.ReadString('\n')
	if err != nil {
		t.Fatalf("read CONNECT response: %v", err)
	}
	if !strings.Contains(statusLine, "200") {
		t.Fatalf("CONNECT status: got %q, want 200", statusLine)
	}
	// Drain remaining headers.
	for {
		line, readErr := reader.ReadString('\n')
		if readErr != nil {
			t.Fatalf("read CONNECT headers: %v", readErr)
		}
		if line == "\r\n" || line == "\n" {
			break
		}
	}

	// Tunnel established. Round-trip a payload through the echo server.
	want := "ping"
	_, err = conn.Write([]byte(want))
	if err != nil {
		t.Fatalf("write payload: %v", err)
	}

	got := make([]byte, len(want))
	_, err = io.ReadFull(reader, got)
	if err != nil {
		t.Fatalf("read echo: %v", err)
	}
	if string(got) != want {
		t.Fatalf("echo: got %q, want %q", got, want)
	}
}

func TestLibreOfficeProxy_ConnectDenyListRejects(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer listener.Close()

	p := startProxy(t, gotenberg.OutboundProxyOptions{DenyList: compileRegexes(t, `.*`)})

	conn, err := net.DialTimeout("tcp", p.Addr(), 2*time.Second)
	if err != nil {
		t.Fatalf("dial proxy: %v", err)
	}
	defer conn.Close()

	target := listener.Addr().String()
	_, err = fmt.Fprintf(conn, "CONNECT %s HTTP/1.1\r\nHost: %s\r\n\r\n", target, target)
	if err != nil {
		t.Fatalf("write CONNECT: %v", err)
	}

	reader := bufio.NewReader(conn)
	statusLine, err := reader.ReadString('\n')
	if err != nil {
		t.Fatalf("read response: %v", err)
	}
	if !strings.Contains(statusLine, "403") {
		t.Fatalf("CONNECT status: got %q, want 403", statusLine)
	}
}

func TestLibreOfficeProxy_ConnectDenyPrivateIPsRejects(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer listener.Close()

	p := startProxy(t, gotenberg.OutboundProxyOptions{DenyPrivateIPs: true})

	conn, err := net.DialTimeout("tcp", p.Addr(), 2*time.Second)
	if err != nil {
		t.Fatalf("dial proxy: %v", err)
	}
	defer conn.Close()

	// 127.0.0.1 is a private IP under denyPrivateIPs.
	target := listener.Addr().String()
	_, err = fmt.Fprintf(conn, "CONNECT %s HTTP/1.1\r\nHost: %s\r\n\r\n", target, target)
	if err != nil {
		t.Fatalf("write CONNECT: %v", err)
	}

	reader := bufio.NewReader(conn)
	statusLine, err := reader.ReadString('\n')
	if err != nil {
		t.Fatalf("read response: %v", err)
	}
	if !strings.Contains(statusLine, "403") {
		t.Fatalf("CONNECT status: got %q, want 403", statusLine)
	}
}

// A tunnel only exposes its host and port, so the deny list sees its root URL:
// a rule anchored on "host/" refuses it as it refuses the plain request, and
// the refusal is logged with the conversion.
func TestLibreOfficeProxy_ConnectDenyListMatchesTheRootURL(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer listener.Close()

	target := listener.Addr().String()
	p := startProxy(t, gotenberg.OutboundProxyOptions{
		DenyList: compileRegexes(t, `^https://`+regexp2.Escape(target)+`/`),
	})

	var records []map[string]string
	logger := slog.New(recordingHandler{records: &records}).With(slog.String("correlation_id", "foo"))

	detach := p.attach(context.Background(), logger, true)
	defer detach()

	conn, err := net.DialTimeout("tcp", p.Addr(), 2*time.Second)
	if err != nil {
		t.Fatalf("dial proxy: %v", err)
	}
	defer conn.Close()

	_, err = fmt.Fprintf(conn, "CONNECT %s HTTP/1.1\r\nHost: %s\r\n\r\n", target, target)
	if err != nil {
		t.Fatalf("write CONNECT: %v", err)
	}

	statusLine, err := bufio.NewReader(conn).ReadString('\n')
	if err != nil {
		t.Fatalf("read response: %v", err)
	}
	if !strings.Contains(statusLine, "403") {
		t.Fatalf("CONNECT status: got %q, want 403", statusLine)
	}

	if len(records) != 1 || records[0]["correlation_id"] != "foo" || records[0]["rule"] != "deny-list" {
		t.Fatalf("records = %v, want one deny-list refusal with the conversion's correlation ID", records)
	}
}

func TestLibreOfficeProxy_StopIsIdempotent(t *testing.T) {
	p := newLibreOfficeProxy(slog.New(slog.DiscardHandler), gotenberg.OutboundProxyOptions{})
	err := p.Start()
	if err != nil {
		t.Fatalf("start proxy: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	if err := p.Stop(ctx); err != nil {
		t.Fatalf("first Stop: %v", err)
	}
	if err := p.Stop(ctx); err != nil {
		t.Fatalf("second Stop: %v", err)
	}
}

func TestWriteProfileConfig(t *testing.T) {
	dir := t.TempDir()

	if err := writeProfileConfig(dir, "127.0.0.1:9876"); err != nil {
		t.Fatalf("writeProfileConfig: %v", err)
	}

	body, err := os.ReadFile(filepath.Join(dir, "user", "registrymodifications.xcu"))
	if err != nil {
		t.Fatalf("read xcu: %v", err)
	}

	for _, want := range []string{
		`ooInetProxyType`, `<value>1</value>`,
		`ooInetHTTPProxyName`, `<value>127.0.0.1</value>`,
		`ooInetHTTPProxyPort`, `<value>9876</value>`,
		`ooInetHTTPSProxyName`, `ooInetHTTPSProxyPort`,
		// Blocks linked content from untrusted locations, closing the
		// file:// local-read and direct-fetch vectors the proxy cannot see.
		`BlockUntrustedRefererLinks`, `<value>true</value>`,
		// Never updates links on load: Writer numbers "never" 2, Calc 1.
		`<item oor:path="/org.openoffice.Office.Writer/Content/Update"><prop oor:name="Link" oor:op="fuse"><value>2</value></prop></item>`,
		`<item oor:path="/org.openoffice.Office.Calc/Content/Update"><prop oor:name="Link" oor:op="fuse"><value>1</value></prop></item>`,
		// No document lock: a crashed lok's lock refuses the retry.
		`<item oor:path="/org.openoffice.Office.Common/Misc"><prop oor:name="UseDocumentOOoLockFile" oor:op="fuse"><value>false</value></prop></item>`,
	} {
		if !strings.Contains(string(body), want) {
			t.Errorf("xcu missing %q\nfull body:\n%s", want, body)
		}
	}
}

func TestWriteProfileConfig_InvalidAddr(t *testing.T) {
	err := writeProfileConfig(t.TempDir(), "not-a-host-port")
	if err == nil {
		t.Fatal("expected error for malformed proxy address")
	}
	if !errors.Is(err, errors.Unwrap(err)) {
		// Only checking that an error was returned; underlying error type is
		// implementation detail.
		_ = err
	}
}

func TestProxyEnv_OverridesExisting(t *testing.T) {
	in := []string{
		"PATH=/usr/bin",
		"http_proxy=http://attacker:1",
		"HTTPS_PROXY=http://attacker:1",
		"NO_PROXY=internal",
		"USER=gotenberg",
	}
	out := proxyEnv(in, "127.0.0.1:9876")

	want := map[string]string{
		"http_proxy":  "http://127.0.0.1:9876",
		"https_proxy": "http://127.0.0.1:9876",
		"HTTP_PROXY":  "http://127.0.0.1:9876",
		"HTTPS_PROXY": "http://127.0.0.1:9876",
		"no_proxy":    "",
		"NO_PROXY":    "",
	}

	got := map[string]string{}
	for _, kv := range out {
		parts := strings.SplitN(kv, "=", 2)
		got[parts[0]] = parts[1]
	}

	for key, value := range want {
		if got[key] != value {
			t.Errorf("env[%s]: got %q, want %q", key, got[key], value)
		}
	}

	// Pre-existing unrelated keys must survive.
	if got["PATH"] != "/usr/bin" {
		t.Errorf("env[PATH]: got %q, want /usr/bin", got["PATH"])
	}
	if got["USER"] != "gotenberg" {
		t.Errorf("env[USER]: got %q, want gotenberg", got["USER"])
	}

	// Old proxy values must be gone, not duplicated. Count exact-case keys.
	counts := map[string]int{}
	for _, kv := range out {
		key, _, _ := strings.Cut(kv, "=")
		counts[key]++
	}
	for _, key := range []string{"http_proxy", "HTTP_PROXY", "https_proxy", "HTTPS_PROXY", "no_proxy", "NO_PROXY"} {
		if counts[key] != 1 {
			t.Errorf("env[%s] count: got %d, want 1", key, counts[key])
		}
	}
}

// recordingHandler keeps the records a logger writes, with the attributes
// the logger carries.
type recordingHandler struct {
	attrs   []slog.Attr
	records *[]map[string]string
}

func (h recordingHandler) Enabled(context.Context, slog.Level) bool { return true }

func (h recordingHandler) Handle(_ context.Context, r slog.Record) error {
	record := map[string]string{"level": r.Level.String(), "msg": r.Message}
	for _, a := range h.attrs {
		record[a.Key] = a.Value.String()
	}
	r.Attrs(func(a slog.Attr) bool {
		record[a.Key] = a.Value.String()
		return true
	})
	*h.records = append(*h.records, record)

	return nil
}

func (h recordingHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	return recordingHandler{attrs: append(append([]slog.Attr{}, h.attrs...), attrs...), records: h.records}
}

func (h recordingHandler) WithGroup(string) slog.Handler { return h }

// A request the filters refuse during a conversion is logged with the
// conversion's logger, which carries the client request's correlation ID.
func TestLibreOfficeProxy_LogsRefusalsWithTheConversion(t *testing.T) {
	p := startProxy(t, gotenberg.OutboundProxyOptions{
		DenyList: compileRegexes(t, `^http://styles\.example\.com/`),
	})

	var records []map[string]string
	logger := slog.New(recordingHandler{records: &records}).With(slog.String("correlation_id", "foo"))

	detach := p.attach(context.Background(), logger, true)
	defer detach()

	proxyURL, _ := url.Parse("http://" + p.Addr())
	client := &http.Client{
		Transport: &http.Transport{Proxy: http.ProxyURL(proxyURL)},
		Timeout:   5 * time.Second,
	}

	resp, err := client.Get("http://styles.example.com/style.css?token=secret")
	if err != nil {
		t.Fatalf("client.Get: %v", err)
	}
	_ = resp.Body.Close()

	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("status: got %d, want %d", resp.StatusCode, http.StatusForbidden)
	}

	want := map[string]string{
		"level":          "WARN",
		"msg":            "outbound request blocked by the LibreOffice filters",
		"correlation_id": "foo",
		"url":            "http://styles.example.com/style.css",
		"rule":           "deny-list",
	}
	if len(records) != 1 || fmt.Sprint(records[0]) != fmt.Sprint(want) {
		t.Fatalf("records = %v, want %v", records, want)
	}
}

// A conversion with no reason to send requests, such as a DOCX whose embedded
// HTML links an image, gets every request refused, whatever the filters
// would decide, and so does LibreOffice outside a conversion.
func TestLibreOfficeProxy_RefusesTheRequestsOfADocumentThatSendsNone(t *testing.T) {
	var hits atomic.Int64
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer origin.Close()

	p := startProxy(t, gotenberg.OutboundProxyOptions{})

	proxyURL, _ := url.Parse("http://" + p.Addr())
	client := &http.Client{
		Transport: &http.Transport{Proxy: http.ProxyURL(proxyURL)},
		Timeout:   5 * time.Second,
	}

	get := func() int {
		t.Helper()
		resp, err := client.Get(origin.URL + "/img.png")
		if err != nil {
			t.Fatalf("client.Get: %v", err)
		}
		_ = resp.Body.Close()
		return resp.StatusCode
	}

	var records []map[string]string
	logger := slog.New(recordingHandler{records: &records}).With(slog.String("correlation_id", "foo"))
	detach := p.attach(context.Background(), logger, false)

	if got := get(); got != http.StatusForbidden {
		t.Fatalf("status during the conversion: got %d, want %d", got, http.StatusForbidden)
	}
	if len(records) != 1 || records[0]["correlation_id"] != "foo" || records[0]["rule"] != ruleDocumentType {
		t.Fatalf("records = %v, want one %s refusal with the conversion's correlation ID", records, ruleDocumentType)
	}

	detach()

	if got := get(); got != http.StatusForbidden {
		t.Fatalf("status outside a conversion: got %d, want %d", got, http.StatusForbidden)
	}

	if got := hits.Load(); got != 0 {
		t.Fatalf("origin received %d request(s), want none", got)
	}
}

func TestLibreOfficeProxy_RefusesTheTunnelsOfADocumentThatSendsNone(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer listener.Close()

	p := startProxy(t, gotenberg.OutboundProxyOptions{})
	detach := p.attach(context.Background(), slog.New(slog.DiscardHandler), false)
	defer detach()

	conn, err := net.DialTimeout("tcp", p.Addr(), 2*time.Second)
	if err != nil {
		t.Fatalf("dial proxy: %v", err)
	}
	defer conn.Close()

	target := listener.Addr().String()
	_, err = fmt.Fprintf(conn, "CONNECT %s HTTP/1.1\r\nHost: %s\r\n\r\n", target, target)
	if err != nil {
		t.Fatalf("write CONNECT: %v", err)
	}

	statusLine, err := bufio.NewReader(conn).ReadString('\n')
	if err != nil {
		t.Fatalf("read response: %v", err)
	}
	if !strings.Contains(statusLine, "403") {
		t.Fatalf("CONNECT status: got %q, want 403", statusLine)
	}
}

func TestMayRequest(t *testing.T) {
	const page = "<html><body>PK</body></html>"

	var b bytes.Buffer
	w := zip.NewWriter(&b)
	if _, err := w.Create("word/document.xml"); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	pkg := b.String()

	for _, tc := range []struct {
		name         string
		content      string
		enableMacros bool
		expect       bool
	}{
		{name: "page.html", content: page, expect: true},
		{name: "page.HTM", content: page, expect: true},
		{name: "page.xhtml", content: page, expect: true},
		{name: "empty.html", expect: true},
		{name: "document.docx", content: pkg, expect: false},
		{name: "document.odt", content: pkg, expect: false},
		{name: "renamed.html", content: pkg, expect: false},
		{name: "renamed.XHTML", content: pkg, expect: false},
		{name: "damaged.html", content: pkg[:20], expect: false},
		{name: "prefixed.html", content: page + pkg, expect: false},
		{name: "document.docx", content: pkg, enableMacros: true, expect: true},
	} {
		path := filepath.Join(t.TempDir(), tc.name)
		if err := os.WriteFile(path, []byte(tc.content), 0o600); err != nil {
			t.Fatal(err)
		}
		if got := mayRequest(path, tc.enableMacros); got != tc.expect {
			t.Errorf("mayRequest(%q, %t) = %t, want %t", tc.name, tc.enableMacros, got, tc.expect)
		}
	}
	if mayRequest(filepath.Join(t.TempDir(), "missing.html"), false) {
		t.Error("mayRequest of a missing file = true, want false")
	}
}
