package gotenberg

import (
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"
)

// startSOCKSProxyStub starts a SOCKS5 proxy that connects every client to
// upstream and sends the target the client asked for on the returned channel.
// With a password, it refuses a client that does not send alice and it.
func startSOCKSProxyStub(t *testing.T, upstream, password string) (string, <-chan string) {
	t.Helper()

	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	t.Cleanup(func() { _ = l.Close() })

	targets := make(chan string, 1)
	go func() {
		for {
			conn, err := l.Accept()
			if err != nil {
				return
			}
			go serveSOCKS(conn, upstream, password, targets)
		}
	}()

	return l.Addr().String(), targets
}

// serveSOCKS answers one client, per RFC 1928 and RFC 1929.
func serveSOCKS(conn net.Conn, upstream, password string, targets chan<- string) {
	defer func() { _ = conn.Close() }()

	read := func(n int) []byte {
		b := make([]byte, n)
		_, err := io.ReadFull(conn, b)
		if err != nil {
			return make([]byte, n)
		}
		return b
	}

	read(int(read(2)[1]))
	if password == "" {
		_, _ = conn.Write([]byte{5, 0})
	} else {
		_, _ = conn.Write([]byte{5, 2})
		user := string(read(int(read(2)[1])))
		if user != "alice" || string(read(int(read(1)[0]))) != password {
			_, _ = conn.Write([]byte{1, 1})
			return
		}
		_, _ = conn.Write([]byte{1, 0})
	}

	// A name, address type 3, shows that the proxy resolves the target.
	header := read(4)
	if header[3] != 3 {
		_, _ = conn.Write([]byte{5, 8, 0, 1, 0, 0, 0, 0, 0, 0})
		return
	}
	host := string(read(int(read(1)[0])))
	targets <- net.JoinHostPort(host, strconv.Itoa(int(binary.BigEndian.Uint16(read(2)))))

	up, err := net.Dial("tcp", upstream)
	if err != nil {
		_, _ = conn.Write([]byte{5, 5, 0, 1, 0, 0, 0, 0, 0, 0})
		return
	}
	defer func() { _ = up.Close() }()
	_, _ = conn.Write([]byte{5, 0, 0, 1, 0, 0, 0, 0, 0, 0})

	go func() {
		_, _ = io.Copy(up, conn)
		_ = up.(*net.TCPConn).CloseWrite()
	}()
	_, _ = io.Copy(conn, up)
}

func plainDial(ctx context.Context, network, addr string) (net.Conn, error) {
	var d net.Dialer
	return d.DialContext(ctx, network, addr)
}

// The tunnel must carry a half-close: the server answers once it has read
// everything the client had to say.
func TestDialThroughProxy_SOCKS(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	t.Cleanup(func() { _ = l.Close() })
	go func() {
		for {
			conn, err := l.Accept()
			if err != nil {
				return
			}
			body, _ := io.ReadAll(conn)
			_, _ = conn.Write([]byte(strings.ToUpper(string(body))))
			_ = conn.Close()
		}
	}()

	for _, tc := range []struct {
		scenario, scheme, password string
		user                       *url.Userinfo
		wantErr                    bool
	}{
		{scenario: "socks5", scheme: "socks5"},
		{scenario: "socks5h", scheme: "socks5h"},
		{scenario: "credentials", scheme: "socks5", password: "s3cr3t", user: url.UserPassword("alice", "s3cr3t")},
		{scenario: "wrong credentials", scheme: "socks5", password: "s3cr3t", user: url.UserPassword("alice", "nope"), wantErr: true},
		{scenario: "missing credentials", scheme: "socks5", password: "s3cr3t", wantErr: true},
	} {
		t.Run(tc.scenario, func(t *testing.T) {
			addr, targets := startSOCKSProxyStub(t, l.Addr().String(), tc.password)

			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()

			conn, err := DialThroughProxy(ctx, &url.URL{Scheme: tc.scheme, Host: addr, User: tc.user}, "example.com:443", plainDial)
			if tc.wantErr {
				if err == nil {
					_ = conn.Close()
					t.Fatal("DialThroughProxy succeeded, want an error")
				}
				return
			}
			if err != nil {
				t.Fatalf("DialThroughProxy: %v", err)
			}
			defer func() { _ = conn.Close() }()

			if got := <-targets; got != "example.com:443" {
				t.Errorf("proxy saw target %q, want example.com:443", got)
			}

			_, err = conn.Write([]byte("ping"))
			if err != nil {
				t.Fatalf("write to tunnel: %v", err)
			}
			halfCloser, ok := conn.(interface{ CloseWrite() error })
			if !ok {
				t.Fatalf("%T does not support half-close", conn)
			}
			err = halfCloser.CloseWrite()
			if err != nil {
				t.Fatalf("half-close: %v", err)
			}

			answer, err := io.ReadAll(conn)
			if err != nil || string(answer) != "PING" {
				t.Fatalf("answer = %q, %v, want PING", answer, err)
			}
		})
	}
}

func TestDialThroughProxy_SOCKSHonorsTheContext(t *testing.T) {
	// It accepts and never answers.
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	t.Cleanup(func() { _ = l.Close() })

	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()

	_, err = DialThroughProxy(ctx, &url.URL{Scheme: "socks5", Host: l.Addr().String()}, "example.com:443", plainDial)
	if !errors.Is(err, os.ErrDeadlineExceeded) && !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("error = %v, want the deadline of the context", err)
	}
}

// The way Chromium and LibreOffice send HTTPS: a tunnel opened through the
// converters' proxy, which the environment sends to a SOCKS proxy.
func TestOutboundProxy_Connect_ThroughSOCKSProxy(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, "secret garden")
	}))
	t.Cleanup(server.Close)

	addr, targets := startSOCKSProxyStub(t, server.Listener.Addr().String(), "")
	t.Setenv("HTTPS_PROXY", "socks5://"+addr)
	t.Setenv("NO_PROXY", "")

	policy := OutboundPolicy{Deny: mustRules(t, "all"), DenyExcept: mustRules(t, "example.com"), EnvironmentProxy: true}
	proxyURL := mustParseURL(t, newProxyForTest(t, NewOutboundProxy(OutboundProxyOptions{Policy: policy})))

	client := server.Client()
	transport := client.Transport.(*http.Transport).Clone()
	transport.Proxy = http.ProxyURL(proxyURL)
	transport.DialContext = nil
	client.Transport = transport
	client.Timeout = 5 * time.Second

	resp, err := client.Get("https://example.com/")
	if err != nil {
		t.Fatalf("GET: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()

	body, err := io.ReadAll(resp.Body)
	if err != nil || string(body) != "secret garden" {
		t.Fatalf("body = %q, %v, want the server's", body, err)
	}
	if got := <-targets; got != "example.com:443" {
		t.Errorf("proxy saw target %q, want example.com:443", got)
	}
}

func TestProxyHostPort(t *testing.T) {
	for raw, want := range map[string]string{
		"http://proxy.example":         "proxy.example:80",
		"https://proxy.example":        "proxy.example:443",
		"socks5://proxy.example":       "proxy.example:1080",
		"socks5h://[fd00::1]":          "[fd00::1]:1080",
		"socks5://proxy.example:9050/": "proxy.example:9050",
	} {
		if got := proxyHostPort(mustParseURL(t, raw)); got != want {
			t.Errorf("proxyHostPort(%q) = %q, want %q", raw, got, want)
		}
	}
}
