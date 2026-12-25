package api

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/labstack/echo/v5"

	"github.com/gotenberg/gotenberg/v9/pkg/gotenberg"
)

// startUploadTestApi starts an API with a multipart route at /upload and the
// given time limit. Its access records arrive on the returned channel.
func startUploadTestApi(t *testing.T, timeout time.Duration) (*Api, <-chan map[string]any) {
	t.Helper()

	records := make(chan map[string]any, 10)

	a := newTLSTestApi(t, "", "")
	a.timeout = timeout
	a.fs = gotenberg.NewFileSystem(new(gotenberg.OsMkdirAll))
	a.logger = slog.New(slog.NewJSONHandler(writerFunc(func(p []byte) (int, error) {
		var record map[string]any
		err := json.Unmarshal(p, &record)
		if err == nil && record["log_type"] == "access" {
			records <- record
		}
		return len(p), nil
	}), nil))
	a.routes = []Route{{
		Method:      http.MethodPost,
		Path:        "upload",
		IsMultipart: true,
		Handler:     func(*echo.Context) error { return nil },
	}}

	err := a.Start()
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	t.Cleanup(func() { _ = a.Stop(context.Background()) })

	return a, records
}

type writerFunc func(p []byte) (int, error)

func (f writerFunc) Write(p []byte) (int, error) { return f(p) }

// uploadStart is the beginning of a multipart body whose file never ends.
const uploadStart = "--b\r\nContent-Disposition: form-data; name=\"files\"; filename=\"a.txt\"\r\n\r\nstart"

// slowUpload yields uploadStart, then one byte every 50 ms, without end.
type slowUpload struct {
	start io.Reader
}

func (s slowUpload) Read(p []byte) (int, error) {
	n, err := s.start.Read(p)
	if err == nil {
		return n, nil
	}

	time.Sleep(50 * time.Millisecond)
	p[0] = 'x'

	return 1, nil
}

func newH2CClient() *http.Client {
	protocols := new(http.Protocols)
	protocols.SetUnencryptedHTTP2(true)

	return &http.Client{Transport: &http.Transport{Protocols: protocols}}
}

func newUploadRequest(ctx context.Context, t *testing.T, a *Api, contentLength int64) *http.Request {
	t.Helper()

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://"+a.listenAddr+"/upload", io.NopCloser(slowUpload{start: strings.NewReader(uploadStart)}))
	if err != nil {
		t.Fatal(err)
	}
	req.ContentLength = contentLength
	req.Header.Set("Content-Type", "multipart/form-data; boundary=b")

	return req
}

// interruptedH2Upload uploads over HTTP/2 until ctx or the connection dial
// returns ends.
func interruptedH2Upload(ctx context.Context, t *testing.T, a *Api, dial func(ctx context.Context, network, addr string) (net.Conn, error)) {
	t.Helper()

	client := newH2CClient()
	client.Transport.(*http.Transport).DialContext = dial

	resp, err := client.Do(newUploadRequest(ctx, t, a, -1))
	if err == nil {
		_ = resp.Body.Close()
		t.Fatalf("got %d, want no answer", resp.StatusCode)
	}
}

func TestUpload_SlowerThanTheTimeLimit(t *testing.T) {
	a, _ := startUploadTestApi(t, time.Second)

	for _, tc := range []struct {
		scenario      string
		client        *http.Client
		contentLength int64
	}{
		{scenario: "HTTP/1.1 with a length", client: &http.Client{Transport: &http.Transport{}}, contentLength: 1 << 20},
		{scenario: "HTTP/1.1 chunked", client: &http.Client{Transport: &http.Transport{}}, contentLength: -1},
		{scenario: "HTTP/2", client: newH2CClient(), contentLength: -1},
	} {
		t.Run(tc.scenario, func(t *testing.T) {
			resp, err := tc.client.Do(newUploadRequest(t.Context(), t, a, tc.contentLength))
			if err != nil {
				t.Fatalf("no answer: %v", err)
			}
			defer resp.Body.Close()

			body, err := io.ReadAll(resp.Body)
			if err != nil {
				t.Fatalf("read answer: %v", err)
			}

			want := "The request exceeded the time limit of 1s. Increase it with --api-timeout (API_TIMEOUT), or reduce the workload."
			if resp.StatusCode != http.StatusServiceUnavailable || string(body) != want {
				t.Errorf("got %d %q, want 503 %q", resp.StatusCode, body, want)
			}
		})
	}
}

// A client that goes away during its upload is no failure of the server, nor
// a time limit reached.
func TestUpload_ClientDisconnects(t *testing.T) {
	a, records := startUploadTestApi(t, 5*time.Second)

	dial := func(t *testing.T, framing, body string) *net.TCPConn {
		t.Helper()

		conn, err := net.Dial("tcp", a.listenAddr)
		if err != nil {
			t.Fatal(err)
		}
		_, err = fmt.Fprintf(conn, "POST /upload HTTP/1.1\r\nHost: x\r\nContent-Type: multipart/form-data; boundary=b\r\n%s\r\n\r\n%s", framing, body)
		if err != nil {
			t.Fatal(err)
		}
		time.Sleep(200 * time.Millisecond)

		return conn.(*net.TCPConn)
	}
	chunk := fmt.Sprintf("%x\r\n%s\r\n", len(uploadStart), uploadStart)

	for _, tc := range []struct {
		scenario   string
		disconnect func(t *testing.T)
	}{
		{"closed, with a length", func(t *testing.T) {
			_ = dial(t, "Content-Length: 1000000", uploadStart).Close()
		}},
		{"closed, chunked", func(t *testing.T) {
			_ = dial(t, "Transfer-Encoding: chunked", chunk).Close()
		}},
		{"reset, with a length", func(t *testing.T) {
			conn := dial(t, "Content-Length: 1000000", uploadStart)
			_ = conn.SetLinger(0)
			_ = conn.Close()
		}},
		{"reset, chunked", func(t *testing.T) {
			conn := dial(t, "Transfer-Encoding: chunked", chunk)
			_ = conn.SetLinger(0)
			_ = conn.Close()
		}},
		{"canceled, HTTP/2", func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
			defer cancel()
			interruptedH2Upload(ctx, t, a, new(net.Dialer).DialContext)
		}},
		{"closed, HTTP/2", func(t *testing.T) {
			interruptedH2Upload(t.Context(), t, a, func(ctx context.Context, network, addr string) (net.Conn, error) {
				conn, err := new(net.Dialer).DialContext(ctx, network, addr)
				if err == nil {
					time.AfterFunc(300*time.Millisecond, func() { _ = conn.Close() })
				}
				return conn, err
			})
		}},
	} {
		t.Run(tc.scenario, func(t *testing.T) {
			tc.disconnect(t)

			select {
			case record := <-records:
				if status := record["status"].(float64); status != statusClientClosedRequest {
					t.Errorf("status = %v (%v), want %d", status, record["msg"], statusClientClosedRequest)
				}
				if record["level"] != "INFO" {
					t.Errorf("level = %v, want INFO", record["level"])
				}
			case <-time.After(3 * time.Second):
				t.Fatal("the request never ended")
			}
		})
	}
}

// A body whose framing is broken is the client's mistake.
func TestUpload_MalformedFraming(t *testing.T) {
	a, _ := startUploadTestApi(t, 5*time.Second)

	conn, err := net.Dial("tcp", a.listenAddr)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()

	_, err = io.WriteString(conn, "POST /upload HTTP/1.1\r\nHost: x\r\nContent-Type: multipart/form-data; boundary=b\r\nTransfer-Encoding: chunked\r\n\r\nnot a length\r\n")
	if err != nil {
		t.Fatal(err)
	}

	resp, err := http.ReadResponse(bufio.NewReader(conn), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()

	body, _ := io.ReadAll(resp.Body)
	if want := "Malformed body: it does not follow the framing its headers announce"; resp.StatusCode != http.StatusBadRequest || string(body) != want {
		t.Errorf("got %d %q, want 400 %q", resp.StatusCode, body, want)
	}
}
