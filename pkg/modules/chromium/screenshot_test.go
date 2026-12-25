package chromium

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"testing/iotest"
	"time"

	"github.com/chromedp/cdproto/page"
	"github.com/chromedp/cdproto/target"
	"github.com/chromedp/chromedp"
	"github.com/gobwas/ws/wsutil"
)

// pipeReading returns a pipe that receives stream, and sends nowhere.
func pipeReading(stream io.Reader) *devToolsPipe {
	return &devToolsPipe{reader: bufio.NewReaderSize(stream, messagesBufferSize)}
}

// expectAnswer expects the screenshot of command id on session, sent already.
func expectAnswer(pipe *devToolsPipe, id int, session target.SessionID, file io.Writer) *screenshotAnswer {
	answer := pipe.expectScreenshot(session, file)
	pipe.noteScreenshot(screenshotCommand(id, session))

	return answer
}

func screenshotCommand(id int, session target.SessionID) []byte {
	return fmt.Appendf(nil, `{"id":%d,"sessionId":%q,"method":"Page.captureScreenshot","params":{"format":"png"}}`, id, session)
}

// receiveAll returns the messages of pipe up to its end.
func receiveAll(t testing.TB, pipe *devToolsPipe) []string {
	t.Helper()

	var messages []string
	for {
		message, err := pipe.receive()
		if errors.Is(err, io.EOF) {
			return messages
		}
		if err != nil {
			t.Fatalf("receive: %v", err)
		}
		messages = append(messages, string(message))
	}
}

func randomPicture(size int) []byte {
	random := rand.New(rand.NewPCG(uint64(size), 1))
	picture := make([]byte, size)
	for i := range picture {
		picture[i] = byte(random.Uint32())
	}

	return picture
}

// limitedFile takes limit bytes, and then refuses the rest with err.
type limitedFile struct {
	limit int
	err   error
}

func (f *limitedFile) Write(p []byte) (int, error) {
	if len(p) > f.limit {
		return f.limit, f.err
	}
	f.limit -= len(p)

	return len(p), nil
}

// TestDevToolsPipe_expectScreenshot checks that a picture goes to the file of
// its command, whatever the size of the reads, and that every other message
// comes through unchanged, in order.
func TestDevToolsPipe_expectScreenshot(t *testing.T) {
	small := randomPicture(1000)
	encoded := base64.StdEncoding.EncodeToString(small)
	large := randomPicture(700_001)
	const event = `{"method":"Runtime.consoleAPICalled","params":{"args":["{\"id\":7,\"result\":{\"data\":\"AAAA\"}}"]},"sessionId":"A"}`

	for _, tc := range []struct {
		scenario string
		messages []string
		// want holds the messages chromedp gets, or nothing if all of them come
		// through unchanged.
		want        []string
		wantPicture []byte
		wantErr     bool
	}{
		{
			scenario:    "picture among other messages",
			messages:    []string{event, `{"id":7,"result":{"data":"` + encoded + `"},"sessionId":"A"}`, event, `{"id":8,"result":{}}`},
			want:        []string{event, `{"id":7,"result":{"data":""},"sessionId":"A"}`, event, `{"id":8,"result":{}}`},
			wantPicture: small,
		},
		{
			scenario:    "large picture",
			messages:    []string{`{"id":7,"result":{"data":"` + base64.StdEncoding.EncodeToString(large) + `"},"sessionId":"A"}`, event},
			want:        []string{`{"id":7,"result":{"data":""},"sessionId":"A"}`, event},
			wantPicture: large,
		},
		{
			scenario:    "more members after the picture",
			messages:    []string{`{"id":7,"result":{"data":"` + encoded + `","more":[1]},"sessionId":"A"}`},
			want:        []string{`{"id":7,"result":{"data":"","more":[1]},"sessionId":"A"}`},
			wantPicture: small,
		},
		{
			scenario:    "escaped slashes",
			messages:    []string{`{"id":7,"result":{"data":"` + strings.ReplaceAll(encoded, "/", `\/`) + `"}}`, event},
			want:        []string{`{"id":7,"result":{"data":""}}`, event},
			wantPicture: small,
		},
		{
			scenario:    "empty picture",
			messages:    []string{`{"id":7,"result":{"data":""}}`},
			wantPicture: []byte{},
		},
		{
			scenario: "error",
			messages: []string{`{"id":7,"error":{"code":-32000,"message":"Unable to capture screenshot"},"sessionId":"A"}`, event},
		},
		{
			scenario: "answers of other commands",
			messages: []string{
				`{"id":70,"result":{"data":"` + encoded + `"},"sessionId":"A"}`,
				`{"id":17,"result":{"data":"` + encoded + `"},"sessionId":"A"}`,
				`{"id":7}`,
				`{}`,
				``,
				event,
			},
		},
		{
			scenario: "answers written another way",
			messages: []string{
				`{"id":7,"result":{"more":1,"data":"` + encoded + `"},"sessionId":"A"}`,
				`{"result":{"data":"` + encoded + `"},"id":7}`,
				`{ "id": 7, "result": {"data": "` + encoded + `"}}`,
			},
		},
		{
			scenario: "not base64",
			messages: []string{`{"id":7,"result":{"data":"!` + encoded + `"}}`, event},
			want:     []string{`{"id":7,"result":{"data":""}}`, event},
			wantErr:  true,
		},
		{
			scenario: "text past the end of the base64",
			messages: []string{`{"id":7,"result":{"data":"QQ==` + encoded + `"}}`, event},
			want:     []string{`{"id":7,"result":{"data":""}}`, event},
			wantErr:  true,
		},
		{
			scenario: "message cut in the picture",
			messages: []string{`{"id":7,"result":{"data":"` + encoded[:400], event},
			want:     []string{`{"id":7,"result":{"data":"`, event},
			wantErr:  true,
		},
		{
			scenario: "message cut in an escape",
			messages: []string{`{"id":7,"result":{"data":"AAAA\`, event},
			want:     []string{`{"id":7,"result":{"data":"\`, event},
			wantErr:  true,
		},
	} {
		stream := []byte(strings.Join(tc.messages, "\x00") + "\x00")
		want := tc.want
		if want == nil {
			want = tc.messages
		}

		for name, reader := range map[string]func(io.Reader) io.Reader{
			"whole":        func(r io.Reader) io.Reader { return r },
			"byte by byte": iotest.OneByteReader,
			"halves":       iotest.HalfReader,
			"end with EOF": iotest.DataErrReader,
		} {
			t.Run(tc.scenario+"/"+name, func(t *testing.T) {
				pipe := pipeReading(reader(bytes.NewReader(stream)))
				var file bytes.Buffer
				answer := expectAnswer(pipe, 7, "A", &file)

				got := receiveAll(t, pipe)
				if !slices.Equal(got, want) {
					t.Errorf("received %.300q, want %.300q", got, want)
				}

				written, err := answer.result()
				if (err != nil) != tc.wantErr {
					t.Errorf("err = %v, want one = %t", err, tc.wantErr)
				}
				if written != (tc.wantPicture != nil) {
					t.Errorf("written = %t, want %t", written, tc.wantPicture != nil)
				}
				if written && !bytes.Equal(file.Bytes(), tc.wantPicture) {
					t.Errorf("the file holds %d bytes that differ from the %d of the picture", file.Len(), len(tc.wantPicture))
				}
			})
		}
	}
}

// TestDevToolsPipe_expectScreenshotOfTwoTabs checks that each picture goes to
// the file of its tab, whatever the order of the answers, and that commands
// other than the expected ones change nothing.
func TestDevToolsPipe_expectScreenshotOfTwoTabs(t *testing.T) {
	pictures := map[target.SessionID][]byte{"A": randomPicture(100_000), "B": randomPicture(90_000), "C": randomPicture(50)}
	answerOf := func(id int, session target.SessionID) string {
		return fmt.Sprintf(`{"id":%d,"result":{"data":"%s"},"sessionId":"%s"}`, id, base64.StdEncoding.EncodeToString(pictures[session]), session)
	}
	stream := strings.Join([]string{answerOf(12, "B"), answerOf(13, "C"), answerOf(11, "A"), ""}, "\x00")

	pipe := pipeReading(strings.NewReader(stream))
	files := map[target.SessionID]*bytes.Buffer{"A": new(bytes.Buffer), "B": new(bytes.Buffer)}
	answers := make(map[target.SessionID]*screenshotAnswer)
	for session, file := range files {
		answers[session] = pipe.expectScreenshot(session, file)
	}
	for _, command := range [][]byte{
		[]byte(`{"id":9,"sessionId":"A","method":"Runtime.evaluate","params":{"expression":"Page.captureScreenshot"}}`),
		[]byte("not JSON"),
		screenshotCommand(11, "A"),
		screenshotCommand(12, "B"),
		screenshotCommand(13, "C"),
	} {
		pipe.noteScreenshot(command)
	}

	want := []string{`{"id":12,"result":{"data":""},"sessionId":"B"}`, answerOf(13, "C"), `{"id":11,"result":{"data":""},"sessionId":"A"}`}
	if got := receiveAll(t, pipe); !slices.Equal(got, want) {
		t.Errorf("received %.300q, want %.300q", got, want)
	}
	for session, answer := range answers {
		written, err := answer.result()
		if !written || err != nil {
			t.Errorf("session %s: written = %t, err = %v", session, written, err)
		}
		if !bytes.Equal(files[session].Bytes(), pictures[session]) {
			t.Errorf("session %s got another picture", session)
		}
	}
}

// TestDevToolsPipe_expectScreenshotGivenUp checks that the messages after a
// screenshot come through when nobody waits for it anymore, or its file takes
// no more.
func TestDevToolsPipe_expectScreenshotGivenUp(t *testing.T) {
	picture := randomPicture(3 << 20)
	answerText := `{"id":7,"result":{"data":"` + base64.StdEncoding.EncodeToString(picture) + `"},"sessionId":"A"}`
	const next = `{"id":8,"result":{},"sessionId":"B"}`

	t.Run("file that takes no more", func(t *testing.T) {
		pipe := pipeReading(strings.NewReader(answerText + "\x00" + next + "\x00"))
		answer := expectAnswer(pipe, 7, "A", &limitedFile{limit: 1 << 20, err: syscall.ENOSPC})

		want := []string{`{"id":7,"result":{"data":""},"sessionId":"A"}`, next}
		if got := receiveAll(t, pipe); !slices.Equal(got, want) {
			t.Errorf("received %.300q, want %.300q", got, want)
		}
		written, err := answer.result()
		if written || !errors.Is(err, syscall.ENOSPC) {
			t.Errorf("written = %t, err = %v, want %v", written, err, syscall.ENOSPC)
		}
	})

	t.Run("request gone in the middle", func(t *testing.T) {
		pipe, chromium := newFakeChromium(t)
		bridge := newTestBridge(t, pipe)
		conn, err := dialBridge(t, bridge.url(), nil)
		if err != nil {
			t.Fatalf("dial: %v", err)
		}

		path := filepath.Join(t.TempDir(), "out.png")
		file, err := os.Create(path)
		if err != nil {
			t.Fatalf("create the output: %v", err)
		}
		pipe.expectScreenshot("A", file)
		err = wsutil.WriteClientText(conn, screenshotCommand(7, "A"))
		if err != nil {
			t.Fatalf("write client text: %v", err)
		}
		chromium.readCommand(t)

		half := len(answerText) / 2
		_, err = chromium.messages.WriteString(answerText[:half])
		if err != nil {
			t.Fatalf("write half a message: %v", err)
		}
		_ = file.Close()
		go func() {
			_, _ = chromium.messages.WriteString(answerText[half:] + "\x00" + next + "\x00")
		}()

		for _, want := range []string{`{"id":7,"result":{"data":""},"sessionId":"A"}`, next} {
			got, err := readServerText(conn)
			if err != nil {
				t.Fatalf("read server text: %v", err)
			}
			if string(got) != want {
				t.Errorf("chromedp read %.100q, want %q", got, want)
			}
		}
	})

	t.Run("tab closed before the answer", func(t *testing.T) {
		pipe := pipeReading(strings.NewReader(answerText + "\x00" + next + "\x00"))
		var file bytes.Buffer
		expectAnswer(pipe, 7, "A", &file)
		pipe.forgetScreenshot("A")

		if got := receiveAll(t, pipe); !slices.Equal(got, []string{answerText, next}) {
			t.Errorf("received %.300q", got)
		}
		if file.Len() != 0 {
			t.Errorf("the file holds %d bytes, want none", file.Len())
		}
	})

	t.Run("Chromium gone in the middle", func(t *testing.T) {
		pipe := pipeReading(strings.NewReader(answerText[:len(answerText)/2]))
		answer := expectAnswer(pipe, 7, "A", io.Discard)

		_, err := pipe.receive()
		if !errors.Is(err, io.EOF) {
			t.Errorf("receive: %v, want the end of the messages", err)
		}
		if written, err := answer.result(); written || err == nil {
			t.Errorf("written = %t, err = %v, want an error", written, err)
		}
	})
}

// FuzzDevToolsPipe_receive checks that a stream gives the same messages whether
// a screenshot is expected or not, but for its picture, which the file gets.
func FuzzDevToolsPipe_receive(f *testing.F) {
	const start = `{"id":7,"result":{"data":"`
	f.Add([]byte(`{"method":"Page.loadEventFired"}`+"\x00"+start+`QUJD"},"sessionId":"A"}`+"\x00"+`{"id":8}`+"\x00"), uint16(3))
	f.Add([]byte(start+`QU\/D/+==","more":"\""}}`+"\x00"), uint16(1))
	f.Add([]byte(start+`QU`+"\x00"+start+"\x00"+start), uint16(0))
	f.Add([]byte(start+`\u0041\"QUJD"}}`+"\x00\x00"), uint16(40))

	f.Fuzz(func(t *testing.T, stream []byte, size uint16) {
		pipe := pipeReading(&chunkReader{r: bytes.NewReader(stream), size: int(size) + 1})
		var file bytes.Buffer
		answer := expectAnswer(pipe, 7, "A", &file)

		plain := bytes.Split(stream, []byte{0})
		// The last part has no NUL byte: it is no message.
		plain = plain[:len(plain)-1]
		for i, want := range plain {
			file.Reset()
			got, err := pipe.receive()
			if err != nil {
				t.Fatalf("message %d: %v", i, err)
			}
			if !bytes.HasPrefix(want, []byte(start)) {
				if !bytes.Equal(got, want) {
					t.Fatalf("message %d: got %q, want %q", i, got, want)
				}
				continue
			}

			var message struct {
				Result struct {
					Data string `json:"data"`
				} `json:"result"`
			}
			err = json.Unmarshal(want, &message)
			if err != nil {
				// chromedp would refuse it, and so must the pipe or chromedp.
				if json.Valid(got) {
					if _, err := answer.result(); err == nil {
						t.Fatalf("message %d: %q hides that %q is not JSON", i, got, want)
					}
				}
				continue
			}

			written, writeErr := answer.result()
			picture, err := base64.StdEncoding.DecodeString(message.Result.Data)
			if err != nil {
				if writeErr == nil {
					t.Fatalf("message %d: no error for the picture of %q", i, want)
				}
				continue
			}
			if writeErr != nil && bytes.Contains(bytes.ReplaceAll(want, []byte(`\/`), nil), []byte(`\`)) {
				// An escape base64 has no use for, refused.
				continue
			}
			if !written || !bytes.Equal(file.Bytes(), picture) {
				t.Fatalf("message %d: written = %t (%v), got %q, want %q", i, written, writeErr, file.Bytes(), picture)
			}
		}

		_, err := pipe.receive()
		if !errors.Is(err, io.EOF) {
			t.Fatalf("expected the end of the messages, got %v", err)
		}
	})
}

// chunkReader reads r at most size bytes at a time.
type chunkReader struct {
	r    io.Reader
	size int
}

func (c *chunkReader) Read(p []byte) (int, error) {
	return c.r.Read(p[:min(len(p), c.size)])
}

// BenchmarkDevToolsPipe_receive measures what a message costs, by size, and
// what a screenshot costs, expected or not.
func BenchmarkDevToolsPipe_receive(b *testing.B) {
	message := func(size int) []byte {
		return append(fmt.Appendf(nil, `{"id":7,"result":{"data":"%s"},"sessionId":"A"}`, base64.StdEncoding.EncodeToString(randomPicture(size))), 0)
	}

	for _, bc := range []struct {
		name     string
		message  []byte
		expected bool
	}{
		{name: "300 B", message: message(200)},
		{name: "300 B while a screenshot is expected", message: []byte(strings.Replace(string(message(200)), `{"id":7`, `{"id":6`, 1)), expected: true},
		{name: "350 KB", message: message(256 << 10)},
		{name: "14 MB", message: message(10 << 20)},
		{name: "14 MB screenshot", message: message(10 << 20), expected: true},
	} {
		b.Run(bc.name, func(b *testing.B) {
			b.SetBytes(int64(len(bc.message)))
			b.ReportAllocs()

			pipe := pipeReading(&repeatReader{message: bc.message})
			if bc.expected {
				expectAnswer(pipe, 7, "A", io.Discard)
			}
			for b.Loop() {
				_, err := pipe.receive()
				if err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

// repeatReader reads message over and over.
type repeatReader struct {
	message []byte
	pos     int
}

func (r *repeatReader) Read(p []byte) (int, error) {
	n := copy(p, r.message[r.pos:])
	r.pos = (r.pos + n) % len(r.message)

	return n, nil
}

// TestChromiumBrowser_live_screenshot checks that each screenshot reaches its
// file through the pipe, not through chromedp, and is the one chromedp would
// have got.
func TestChromiumBrowser_live_screenshot(t *testing.T) {
	b := startLiveBrowser(t, browserArguments{})
	logger := slog.New(slog.DiscardHandler)

	pdfOptions, url := livePage(t, `<body style="background:linear-gradient(45deg,red,blue);height:3000px"><h1>Screenshot</h1></body>`)

	capture := func(t *testing.T, options ScreenshotOptions, tasks ...chromedp.Action) {
		t.Helper()

		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		err := b.do(ctx, logger, url, options.Options, newNetworkAggregate(), append(chromedp.Tasks{chromedp.Navigate(url)}, tasks...))
		if err != nil {
			t.Fatalf("do: %v", err)
		}
	}

	// The group ends with its last parallel test.
	t.Run("formats", func(t *testing.T) {
		for _, tc := range []struct {
			format string
			// quality is the one of the client, and sent the one Chromium gets.
			quality, sent int
		}{
			{format: "png"},
			{format: "png", quality: 10},
			{format: "jpeg", sent: 100},
			{format: "jpeg", quality: 10, sent: 10},
			{format: "webp"},
			{format: "webp", quality: 10, sent: 10},
		} {
			t.Run(fmt.Sprintf("%s of quality %d", tc.format, tc.quality), func(t *testing.T) {
				t.Parallel()

				options := DefaultScreenshotOptions()
				options.Options = pdfOptions.Options
				options.Format = tc.format
				options.Quality = tc.quality
				outputPath := filepath.Join(t.TempDir(), "out")

				var want []byte
				capture(t, options,
					b.captureScreenshotActionFunc(logger, outputPath, options),
					chromedp.ActionFunc(func(ctx context.Context) error {
						screenshot := page.CaptureScreenshot().WithCaptureBeyondViewport(true).WithFromSurface(true).WithFormat(page.CaptureScreenshotFormat(tc.format))
						if tc.sent != 0 {
							screenshot = screenshot.WithQuality(int64(tc.sent))
						}
						var err error
						want, err = screenshot.Do(ctx)
						return err
					}),
				)

				got, err := os.ReadFile(outputPath)
				if err != nil {
					t.Fatalf("read the output: %v", err)
				}
				if len(got) == 0 || !bytes.Equal(got, want) {
					t.Errorf("the file holds %d bytes that differ from the %d chromedp gets", len(got), len(want))
				}
			})
		}
	})
	if len(b.pipe.screenshots) != 0 {
		t.Errorf("expected no screenshot once the tabs are closed, got %d", len(b.pipe.screenshots))
	}

	t.Run("empty answer to chromedp", func(t *testing.T) {
		file, err := os.Create(filepath.Join(t.TempDir(), "out"))
		if err != nil {
			t.Fatalf("create the output: %v", err)
		}
		defer func() { _ = file.Close() }()

		options := DefaultScreenshotOptions()
		options.Options = pdfOptions.Options
		capture(t, options, chromedp.ActionFunc(func(ctx context.Context) error {
			answer := b.pipe.expectScreenshot(chromedp.FromContext(ctx).Target.SessionID, file)
			relayed, err := page.CaptureScreenshot().Do(ctx)
			if err != nil {
				return err
			}
			if written, err := answer.result(); !written || err != nil {
				t.Errorf("written = %t, err = %v", written, err)
			}
			if len(relayed) != 0 {
				t.Errorf("chromedp got %d bytes of the picture, want none", len(relayed))
			}
			return nil
		}))
	})
}
