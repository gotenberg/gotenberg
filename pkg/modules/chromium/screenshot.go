package chromium

import (
	"bufio"
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sync"

	"github.com/chromedp/cdproto/page"
	"github.com/chromedp/cdproto/target"
)

// screenshotChunkSize is how much base64 text of a screenshot the pipe decodes
// at once: a multiple of 4, so that each chunk decodes on its own.
const screenshotChunkSize = 256 << 10

// screenshotAnswer is Chromium's answer to one Page.captureScreenshot, which
// carries the picture as base64 in a single message. Relayed whole, the picture
// would be in memory several times over: in the pipe, on the bridge, and in each
// step of chromedp's decoding. The pipe writes it to a file while the message
// arrives instead, and chromedp gets the answer without it.
type screenshotAnswer struct {
	file io.Writer
	// start is what the answer starts with, up to the picture. It holds the ID
	// of the command, so it is nil until the command goes out. Guarded by the
	// screenshotsMu of the pipe.
	start []byte

	mu      sync.Mutex
	written bool
	err     error
}

// result reports whether the pipe wrote the picture to the file, or tried to
// and failed. It is known once chromedp has the answer. Without either, the
// picture is in chromedp's answer: Chromium wrote it in a way
// [screenshotAnswer.start] does not match.
func (a *screenshotAnswer) result() (written bool, err error) {
	a.mu.Lock()
	defer a.mu.Unlock()

	return a.written, a.err
}

// write reads the picture from r, which stands right after the start of the
// answer, up to its closing quote, and writes it to the file. It reads it to
// the end even if the file takes no more, so that the messages of the other
// tabs go on.
func (a *screenshotAnswer) write(r *bufio.Reader) {
	text := &base64String{r: r}

	err := decodeBase64(a.file, text)
	_, drainErr := io.Copy(io.Discard, text)
	if err == nil {
		err = drainErr
	}
	if err != nil {
		err = fmt.Errorf("write the screenshot: %w", err)
	}

	a.mu.Lock()
	defer a.mu.Unlock()
	a.written, a.err = err == nil, err
}

// decodeBase64 writes to w what the base64 text of r encodes. Unlike
// [base64.NewDecoder], it refuses text that goes on past its padding, wherever
// the reads of r cut it.
func decodeBase64(w io.Writer, r io.Reader) error {
	text := make([]byte, screenshotChunkSize)
	data := make([]byte, base64.StdEncoding.DecodedLen(len(text)))

	for padded := false; ; {
		n, err := io.ReadFull(r, text)
		if n == 0 && errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil && !errors.Is(err, io.ErrUnexpectedEOF) {
			return err
		}
		if padded {
			return errors.New("base64 text goes on past its padding")
		}
		padded = text[n-1] == '='

		size, err := base64.StdEncoding.Decode(data, text[:n])
		if err != nil {
			return fmt.Errorf("decode base64 text: %w", err)
		}

		_, err = w.Write(data[:size])
		if err != nil {
			return err
		}
	}
}

// base64String reads the base64 text of a JSON string, up to its closing quote,
// which it leaves to the next read of r. It never reads past the end of the
// message.
type base64String struct {
	r *bufio.Reader
}

// Read implements [io.Reader].
func (s *base64String) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}

	_, err := s.r.Peek(1)
	if err != nil {
		return 0, cutMessage(err)
	}
	// What r already holds: Peek does not fail.
	text, _ := s.r.Peek(min(s.r.Buffered(), len(p)))

	switch text[0] {
	case '"':
		return 0, io.EOF
	case 0:
		return 0, cutMessage(io.EOF)
	case '\\':
		escape, err := s.r.Peek(2)
		if err != nil {
			return 0, cutMessage(err)
		}
		// The one character of base64 that JSON has a short escape for.
		if escape[1] != '/' {
			return 0, fmt.Errorf("unexpected escape %q in base64 text", escape)
		}
		p[0] = '/'
		_, err = s.r.Discard(2)
		return 1, err
	}

	for _, end := range []byte{'"', '\\', 0} {
		if i := bytes.IndexByte(text, end); i >= 0 {
			text = text[:i]
		}
	}

	return s.r.Discard(copy(p, text))
}

// cutMessage returns the error of a read that err stopped inside a message. The
// end of the messages must not look like the end of the text.
func cutMessage(err error) error {
	if errors.Is(err, io.EOF) {
		return errors.New("the message ends inside its base64 text")
	}

	return fmt.Errorf("read base64 text: %w", err)
}

// expectScreenshot makes the pipe write to file the picture of the next
// Page.captureScreenshot chromedp sends on session. The caller may close file at
// any time: the pipe then drops what is left of the picture. It calls
// [devToolsPipe.forgetScreenshot] once Chromium no longer answers on session.
func (p *devToolsPipe) expectScreenshot(session target.SessionID, file io.Writer) *screenshotAnswer {
	p.screenshotsMu.Lock()
	defer p.screenshotsMu.Unlock()

	if p.screenshots == nil {
		p.screenshots = make(map[target.SessionID]*screenshotAnswer)
	}
	answer := &screenshotAnswer{file: file}
	p.screenshots[session] = answer

	return answer
}

// forgetScreenshot ends what [devToolsPipe.expectScreenshot] started, if
// anything.
func (p *devToolsPipe) forgetScreenshot(session target.SessionID) {
	p.screenshotsMu.Lock()
	defer p.screenshotsMu.Unlock()

	delete(p.screenshots, session)
}

// noteScreenshot notes which answer to expect if message, about to go out, is
// the command of an expected screenshot.
func (p *devToolsPipe) noteScreenshot(message []byte) {
	p.screenshotsMu.Lock()
	defer p.screenshotsMu.Unlock()

	expected := false
	for _, answer := range p.screenshots {
		expected = expected || answer.start == nil
	}
	if !expected {
		return
	}

	var command struct {
		ID        int64            `json:"id"`
		SessionID target.SessionID `json:"sessionId"`
		Method    string           `json:"method"`
	}
	err := json.Unmarshal(message, &command)
	if err != nil || command.Method != page.CommandCaptureScreenshot {
		return
	}

	answer := p.screenshots[command.SessionID]
	if answer != nil && answer.start == nil {
		answer.start = fmt.Appendf(nil, `{"id":%d,"result":{"data":"`, command.ID)
	}
}

// nextScreenshot returns the expected answer that the next message is, or nil,
// and what it read of that message.
func (p *devToolsPipe) nextScreenshot() (answer *screenshotAnswer, start []byte) {
	// A command goes out before its answer comes: look at what is expected only
	// once the message is there.
	_, err := p.reader.Peek(1)
	if err != nil {
		return nil, nil
	}

	p.screenshotsMu.Lock()
	var sent []*screenshotAnswer
	for _, answer := range p.screenshots {
		if answer.start != nil {
			sent = append(sent, answer)
		}
	}
	p.screenshotsMu.Unlock()

	for _, answer := range sent {
		if startsWith(p.reader, answer.start) {
			_, _ = p.reader.Discard(len(answer.start))
			return answer, answer.start
		}
	}

	return nil, nil
}

// startsWith reports whether what r reads next is start, and reads none of it.
// It waits for no more bytes than it takes to tell, as the message may be
// shorter than start, and the last one for a while.
func startsWith(r *bufio.Reader, start []byte) bool {
	for i := range start {
		head, err := r.Peek(i + 1)
		if err != nil || head[i] != start[i] {
			return false
		}
	}

	return true
}
