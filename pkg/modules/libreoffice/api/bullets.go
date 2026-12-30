package api

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// The lists of an HTML page name the picture of their bullets (<ul src="...">).
// BlockUntrustedRefererLinks, see [profileConfigTmpl], does not apply to it:
// LibreOffice opens it, local files included. LibreOffice reads the page of a
// package from the copy [withoutLocalPictures] writes. An uploaded page keeps
// its encoding and every byte but one per attribute: [withoutLocalBullets]
// changes the last letter of its name, and LibreOffice ignores the attribute.
//
// The scan follows how LibreOffice reads a page (HTMLParser::ScanText and
// GetOptions), not the HTML standard. Where the two readings of a byte depend on
// what LibreOffice did before, it keeps both.

const (
	// maxBulletBytes bounds what [bulletScanner] keeps of the URL of a picture.
	// A longer one is an inline picture or an HTTP URL, which its start tells.
	maxBulletBytes = 4096

	// ignoredLetter replaces the last letter of an attribute's name.
	ignoredLetter = 'x'
)

// Bytes that switch the character set in the ISO-2022 encodings: LibreOffice may
// drop them, or read what follows as other characters.
const (
	escapeByte   = 0x1b
	shiftOutByte = 0x0e
	shiftInByte  = 0x0f
)

// textExtensions are those of the files LibreOffice shows the source of, even
// when they hold a page.
var textExtensions = []string{".csv", ".tsv", ".txt"}

// withoutLocalBullets returns the path of a copy of the HTML page at inputPath
// whose lists name no local picture but those beside the page, or inputPath when
// it is no such page. A copy sits in a folder of its own, with links to the
// files beside the page.
func withoutLocalBullets(ctx context.Context, logger *slog.Logger, inputPath string) (path string, err error) {
	if slices.Contains(textExtensions, strings.ToLower(filepath.Ext(inputPath))) {
		return inputPath, nil
	}

	in, err := os.Open(filepath.Clean(inputPath))
	if err != nil {
		return "", fmt.Errorf("open the page: %w", err)
	}
	defer func() {
		_ = in.Close()
	}()

	buf := make([]byte, 64<<10)
	n, err := io.ReadFull(in, buf)
	if err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) {
		return "", fmt.Errorf("read the page: %w", err)
	}
	header := buf[:min(n, chunkHeaderBytes)]
	if !isHTMLChunk(header) {
		return inputPath, nil
	}

	var (
		scanner = newBulletScanner(header)
		out     *os.File
	)
	path = inputPath
	defer func() {
		if out != nil {
			closeErr := out.Close()
			if err == nil && closeErr != nil {
				err = fmt.Errorf("close the copy: %w", closeErr)
			}
		}
		if err != nil {
			removeCopy(ctx, logger, inputPath, path)
			path = ""
		}
	}()

	for offset := int64(0); ; {
		scanner.scan(buf[:n], offset)
		offset += int64(n)
		last := n < len(buf)
		if last {
			scanner.finish()
		}

		if len(scanner.edits) > 0 && out == nil {
			path, err = copyPath(inputPath, "bullets")
			if err != nil {
				path = inputPath
				return path, err
			}
			out, err = copyPage(ctx, in, inputPath, path)
			if err != nil {
				return path, err
			}
			_, err = in.Seek(offset, io.SeekStart)
			if err != nil {
				return path, fmt.Errorf("read the page again: %w", err)
			}
		}
		if len(scanner.edits) > 0 {
			err = applyEdits(out, buf[:n], offset-int64(n), scanner.edits)
			if err != nil {
				return path, fmt.Errorf("write the copy: %w", err)
			}
			scanner.edits = scanner.edits[:0]
		}

		if last {
			break
		}

		err = ctx.Err()
		if err != nil {
			return path, err
		}
		n, err = io.ReadFull(in, buf)
		if err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) {
			return path, fmt.Errorf("read the page: %w", err)
		}
	}

	if out != nil {
		logger.WarnContext(ctx, "leave out the bullet pictures that the lists of the page name by a local path; upload them with the page, and name them by their filename alone")
	}

	return path, nil
}

// copyPage copies in, the page at inputPath, to path, in a folder of its own, and
// links there the files beside the page, so that their names still lead to them.
func copyPage(ctx context.Context, in *os.File, inputPath, path string) (out *os.File, err error) {
	out, err = os.Create(path)
	if err != nil {
		return nil, fmt.Errorf("create the copy: %w", err)
	}

	_, err = in.Seek(0, io.SeekStart)
	if err != nil {
		return out, fmt.Errorf("read the page again: %w", err)
	}
	_, err = io.Copy(out, readerFunc(func(p []byte) (int, error) {
		err := ctx.Err()
		if err != nil {
			return 0, err
		}

		return in.Read(p)
	}))
	if err != nil {
		return out, fmt.Errorf("copy the page: %w", err)
	}

	entries, err := os.ReadDir(filepath.Dir(inputPath))
	if err != nil {
		return out, fmt.Errorf("list the files beside the page: %w", err)
	}
	for _, entry := range entries {
		if entry.IsDir() || entry.Name() == filepath.Base(path) {
			continue
		}
		err = os.Symlink(filepath.Join("..", entry.Name()), filepath.Join(filepath.Dir(path), entry.Name()))
		if err != nil {
			return out, fmt.Errorf("link '%s' beside the copy: %w", entry.Name(), err)
		}
	}

	return out, nil
}

// applyEdits replaces the bytes of w at edits with [ignoredLetter]. Most are in
// part, what w holds at offset, which it writes in one go.
func applyEdits(w io.WriterAt, part []byte, offset int64, edits []int64) error {
	for _, at := range edits {
		if at >= offset {
			part[at-offset] = ignoredLetter
			continue
		}

		_, err := w.WriteAt([]byte{ignoredLetter}, at)
		if err != nil {
			return err
		}
	}

	_, err := w.WriteAt(part, offset)

	return err
}

// tagKind is a set of the elements [bulletScanner] reads the attributes of.
type tagKind uint8

const (
	listTag tagKind = 1 << iota
	baseTag
	metaTag
)

// quoting is a set of the places LibreOffice may be at inside a tag.
type quoting uint8

const (
	// unquoted is outside quotes, where ">" ends the tag.
	unquoted quoting = 1 << iota
	// afterEquals is unquoted, where a quote opens a value.
	afterEquals
	singleQuoted
	doubleQuoted
)

// entityState is how far [bulletScanner] is in a character reference.
type entityState uint8

const (
	noEntity entityState = iota
	entityStart
	entityNumber
	entityDecimal
	entityHex
)

// bulletScanner finds, byte after byte, the src attributes of the lists of a
// page that name a local file. It takes every "<ul" for a tag, in a comment or
// a value too: a letter changed there does not show. Its memory does not
// depend on the page.
type bulletScanner struct {
	// edits are the offsets of the bytes to replace with [ignoredLetter].
	edits []int64

	// named reports a src attribute on a list, whatever it names.
	named bool

	// wide reports a page in UTF-16, whose ASCII sits at low in each pair, and
	// first is the first byte of the current pair.
	wide  bool
	low   int64
	first byte

	// localBase reports a base element that relative names may resolve
	// against and that is no HTTP URL.
	localBase bool

	// utf7 and iso2022 report a page that may be in one of these encodings, where
	// LibreOffice drops some bytes: see [bulletScanner.isDropped]. charset holds
	// the last letters and digits of the meta elements.
	utf7, iso2022 bool
	charset       [4]byte

	// inName and name follow the name of a tag.
	inName bool
	name   []byte

	// kinds and quotes say which tags may be open, and where in them.
	kinds  tagKind
	quotes quoting
	// shifted reports a tag whose bytes may not be the characters they look
	// like. uncertain counts the next bytes LibreOffice may take for the
	// rest of a multibyte character.
	shifted   bool
	uncertain int

	// entity and code follow a numeric character reference, from entityAt to
	// entityEnd.
	entity              entityState
	code                uint32
	entityAt, entityEnd int64

	// word holds the last letters of an attribute's name, lastAt the offset of
	// its last byte. odd reports a name LibreOffice may read otherwise.
	word      [4]byte
	lastAt    int64
	wordEnded bool
	odd       bool

	// value holds the URL of the attribute at valueAt, which valueKind names.
	value        []byte
	valueAt      []int64
	valueKind    tagKind
	valueStarted bool
	// valueSolid reports a value without a quote, white space or another tag so
	// far. No attribute can start in it.
	valueSolid   bool
	valueQuote   byte
	valueShifted bool
}

// newBulletScanner returns a [bulletScanner] for the page that starts with
// header.
func newBulletScanner(header []byte) *bulletScanner {
	s := &bulletScanner{}
	switch {
	case bytes.HasPrefix(header, []byte{0xff, 0xfe}):
		s.wide = true
	case bytes.HasPrefix(header, []byte{0xfe, 0xff}):
		s.wide, s.low = true, 1
	}

	return s
}

// scan reads the part p of the page, at offset.
func (s *bulletScanner) scan(p []byte, offset int64) {
	if s.wide {
		for i, b := range p {
			at := offset + int64(i)
			if at%2 == 0 {
				s.first = b
				continue
			}

			c, other := s.first, b
			if s.low == 1 {
				c, other = b, s.first
			}
			if other != 0 {
				// Any character past ASCII will do.
				c = 0xff
			}
			s.next(c, at-1+s.low)
		}

		return
	}

	for i := 0; i < len(p); i++ {
		if !s.inName && s.quotes == 0 {
			next := bytes.IndexByte(p[i:], '<')
			if next < 0 {
				return
			}
			i += next
		}
		s.next(p[i], offset+int64(i))
	}
}

// finish ends the page.
func (s *bulletScanner) finish() {
	s.endValue(true)
}

// next reads the byte c, at the offset at.
func (s *bulletScanner) next(c byte, at int64) {
	if s.quotes != 0 {
		s.attribute(c, at)
	}

	switch {
	case c == '<':
		s.inName, s.name = true, s.name[:0]
	case !s.inName:
	case s.isDropped(c):
		// The rest of the name may hide any tag.
		s.inName = false
		s.open(listTag | baseTag | metaTag)
		s.unsettle(c)
	case isHTMLSpace(c), c == '/', c == '>':
		s.inName = false
	case isASCIILetter(c):
		s.name = append(s.name, c|0x20)
		switch string(s.name) {
		case "ul", "ol", "dir", "menu":
			s.inName = false
			s.open(listTag)
		case "base":
			s.inName = false
			s.open(baseTag)
		case "meta":
			s.inName = false
			s.open(metaTag)
		default:
			s.inName = len(s.name) < len("base")
		}
	}
}

// open starts a tag, beside those that may be open.
func (s *bulletScanner) open(kind tagKind) {
	s.kinds |= kind
	s.quotes |= unquoted
	s.valueSolid = false
}

// isDropped reports whether c is a byte that LibreOffice may read as nothing.
func (s *bulletScanner) isDropped(c byte) bool {
	return (s.utf7 && c == '+') || (s.iso2022 && (c == escapeByte || c == shiftOutByte || c == shiftInByte))
}

// unsettle notes that c may change how LibreOffice reads the bytes that follow.
func (s *bulletScanner) unsettle(c byte) {
	switch {
	case c != '+' && s.isDropped(c):
		s.shifted = true
	case c > 0x7f && !s.wide:
		s.uncertain = 3
	}
}

// attribute reads a byte of a tag.
func (s *bulletScanner) attribute(c byte, at int64) {
	uncertain := s.shifted || s.uncertain > 0
	s.uncertain = max(s.uncertain-1, 0)
	s.unsettle(c)

	quotes := s.quotes
	s.quotes = quotes.next(c)

	s.decode(c, at, uncertain)

	// LibreOffice may have read this byte otherwise.
	if uncertain || s.shifted {
		s.quotes |= quotes
	}
	if s.quotes == 0 {
		s.endValue(uncertain)
		s.endTag()
	}
}

// endTag forgets the tag, once LibreOffice is past its end.
func (s *bulletScanner) endTag() {
	s.kinds, s.shifted, s.uncertain, s.entity = 0, false, 0, noEntity
	s.resetWord()
}

// next returns the places c leads to.
func (q quoting) next(c byte) quoting {
	next := q & (singleQuoted | doubleQuoted)
	open := q&(unquoted|afterEquals) != 0

	switch c {
	case '>':
		return next
	case '=':
		if open {
			next |= afterEquals
		}

		return next
	case ' ', '\t', '\n', '\r', '\v', '\f', '\\':
		return q
	case '"', '\'':
		quote := doubleQuoted
		if c == '\'' {
			quote = singleQuoted
		}
		if q&quote != 0 {
			next = next&^quote | unquoted
		}
		if q&afterEquals != 0 {
			next |= quote
		}
		if q&unquoted != 0 {
			next |= unquoted
		}

		return next
	default:
		if open {
			next |= unquoted
		}

		return next
	}
}

// decode passes c on, or the character that a numeric reference stands for.
func (s *bulletScanner) decode(c byte, at int64, uncertain bool) {
	switch s.entity {
	case entityStart:
		if c == '#' {
			s.entity, s.code = entityNumber, 0
			// LibreOffice drops the next character when it is no digit, a quote
			// or the end of the tag included.
			s.uncertain = max(s.uncertain, 1)
			s.entityEnd = at
			return
		}
		s.entity = noEntity
		s.character('&', s.entityAt, s.entityAt, uncertain, false)
	case entityNumber:
		_, ok := digitOf(c, false)
		switch {
		case c == 'x':
			s.entity, s.entityEnd = entityHex, at
			return
		case ok:
			s.entity = entityDecimal
		default:
			s.entity = noEntity
			s.character('?', at, s.entityAt, uncertain, true)
			return
		}
	case noEntity, entityDecimal, entityHex:
	}

	if s.entity == entityDecimal || s.entity == entityHex {
		digit, ok := digitOf(c, s.entity == entityHex)
		if ok {
			base := uint32(10)
			if s.entity == entityHex {
				base = 16
			}
			// It overflows as LibreOffice's does.
			s.code = s.code*base + digit
			s.entityEnd = at
			return
		}

		s.entity = noEntity
		last := s.entityEnd
		if c == ';' {
			last = at
		}
		s.reference(s.code, last)
		if c == ';' {
			return
		}
	}

	if c == '&' {
		s.entity, s.entityAt = entityStart, at
		return
	}
	s.character(c, at, at, uncertain, false)
}

// reference reads the character that a reference whose last byte is at stands
// for. A space is no delimiter then: it is a character like any other.
func (s *bulletScanner) reference(code uint32, at int64) {
	c := byte(0xff)
	switch {
	case code == '\t', code == '\n', code == '\r', code > ' ' && code < 0x7f:
		c = byte(code)
	case code < ' ':
		c = '?'
	}
	s.character(c, at, s.entityAt, false, true)
}

// character reads a character of a tag whose last byte is at, and whose first
// one is start. referenced tells one a reference stands for: it is no delimiter,
// but for the equals sign and the white space.
func (s *bulletScanner) character(c byte, at, start int64, uncertain, referenced bool) {
	s.readValue(c, uncertain, referenced)
	if s.kinds&metaTag != 0 {
		s.readCharset(c)
	}

	switch {
	case isHTMLSpace(c):
		s.wordEnded = true
	case !referenced && (c == '"' || c == '\''):
		// It ends a value, or is part of a name that is none to look for.
		s.resetWord()
	case c == '=':
		s.endName(start)
		s.resetWord()
	case s.isDropped(c):
		if s.wordEnded {
			s.resetWord()
		}
		s.odd = true
		s.lastAt = at
	case c < ' ', c >= 0x7f:
		// LibreOffice drops the control characters.
		if !s.wordEnded {
			s.lastAt = at
		}
	default:
		if s.wordEnded {
			s.resetWord()
		}
		if 'A' <= c && c <= 'Z' {
			c |= 0x20
		}
		copy(s.word[:], s.word[1:])
		s.word[len(s.word)-1] = c
		s.lastAt = at
	}
}

// readCharset reads a character of a meta element, for the names of UTF-7 and
// of the ISO-2022 encodings. LibreOffice reads the letters and digits of a name
// alone.
func (s *bulletScanner) readCharset(c byte) {
	if !isASCIILetter(c) && (c < '0' || '9' < c) {
		return
	}

	copy(s.charset[:], s.charset[1:])
	// Digits have this bit already.
	s.charset[len(s.charset)-1] = c | 0x20
	switch string(s.charset[:]) {
	case "utf7":
		s.utf7 = true
	case "2022":
		s.iso2022 = true
	}
}

func (s *bulletScanner) resetWord() {
	s.word, s.wordEnded, s.odd = [4]byte{}, false, false
}

// endName starts the value of the attribute whose name ends at the equals sign
// at, when it may be one that [bulletScanner] looks for.
func (s *bulletScanner) endName(at int64) {
	var kind tagKind
	if s.odd || string(s.word[1:]) == "src" {
		kind |= s.kinds & listTag
	}
	if s.odd || string(s.word[:]) == "href" {
		kind |= s.kinds & baseTag
	}
	if kind == 0 || (s.valueSolid && !s.shifted && s.remoteValue()) {
		return
	}
	s.named = s.named || kind&listTag != 0

	// A value that holds another attribute is not one to rely on.
	s.endValue(true)

	s.valueKind, s.valueAt = kind, append(s.valueAt[:0], s.lastAt)
	if s.odd {
		// Without its equals sign, the attribute has no value whatever its name
		// is. LibreOffice then reads the quotes of the tag otherwise.
		s.valueAt = append(s.valueAt, at)
		s.shifted = true
	}
}

// readValue reads a character of the value, if any.
func (s *bulletScanner) readValue(c byte, uncertain, referenced bool) {
	if s.valueKind == 0 {
		return
	}
	if !referenced && c != '+' && s.isDropped(c) {
		s.valueShifted = true
	}

	quote := !referenced && (c == '"' || c == '\'')
	if !s.valueStarted {
		switch {
		case isHTMLSpace(c), c < ' ':
			return
		case quote:
			s.valueStarted, s.valueSolid, s.valueQuote = true, true, c
			return
		}
		s.valueStarted, s.valueSolid = true, true
	}

	switch {
	case s.valueQuote != 0 && quote && c == s.valueQuote,
		s.valueQuote == 0 && isHTMLSpace(c):
		s.endValue(uncertain)
	case c == '>' && !referenced && !s.remoteValue() && s.endsWithDot():
		// The tag may end here, whatever the quotes, and the value at the folder
		// above. Anything else that makes it a local file is still there at its
		// end.
		s.endValue(true)
	case c < ' ' && (c == '\n' || c == '\r' || !isHTMLSpace(c)):
		// LibreOffice drops the line breaks and the control characters, but
		// not the other white space: behind it, "http:" is a folder.
		s.valueSolid = false
	case len(s.value) < maxBulletBytes:
		s.value = append(s.value, c)
		s.valueSolid = s.valueSolid && !quote && !isHTMLSpace(c)
		if len(s.value) == maxBulletBytes && !s.remoteValue() {
			s.endValue(true)
		}
	default:
		s.valueSolid = s.valueSolid && !quote && !isHTMLSpace(c)
	}
}

// remoteValue reports whether the value is an HTTP or a data URL.
func (s *bulletScanner) remoteValue() bool {
	return isRemoteOrInline(string(s.value[:min(len(s.value), len("https://"))]))
}

// endsWithDot reports whether the value may end with a dot, for [isBeside].
func (s *bulletScanner) endsWithDot() bool {
	last := s.value[max(len(s.value)-len("%2e"), 0):]

	return bytes.HasSuffix(last, []byte(".")) || bytes.HasSuffix(last, []byte("+")) || bytes.EqualFold(last, []byte("%2e"))
}

// endValue decides on the value, if any. LibreOffice may read more of an
// uncertain one.
func (s *bulletScanner) endValue(uncertain bool) {
	if s.valueKind == 0 {
		return
	}

	value := strings.ToLower(string(s.value))
	if s.valueKind&baseTag != 0 && !strings.HasPrefix(value, "http://") && !strings.HasPrefix(value, "https://") {
		s.localBase = true
	}
	if s.valueKind&listTag != 0 && !s.remoteValue() &&
		(uncertain || s.valueShifted || s.localBase || !isBeside(value)) {
		s.edits = append(s.edits, s.valueAt...)
	} else if s.valueSolid && !uncertain {
		// The rest of the value is no start of a name.
		s.resetWord()
	}

	s.value, s.valueKind = s.value[:0], 0
	s.valueStarted, s.valueSolid, s.valueQuote, s.valueShifted = false, false, 0, false
}

// urlEscapes decodes the characters [isBeside] looks for, and drops the plus
// sign, as LibreOffice does in UTF-7.
var urlEscapes = strings.NewReplacer("%2e", ".", "%2f", "/", "%5c", `\`, "%3a", ":", "+", "")

// isBeside reports whether the relative URL, in lower case, leads to a file in
// the folder of the page or below.
func isBeside(url string) bool {
	url = urlEscapes.Replace(strings.TrimSpace(url))

	return !strings.ContainsAny(url, `:\`) && !strings.HasPrefix(url, "/") &&
		!slices.Contains(strings.Split(url, "/"), "..")
}

// isHTMLSpace reports whether c is white space between the attributes of a tag.
func isHTMLSpace(c byte) bool {
	return c == ' ' || ('\t' <= c && c <= '\r')
}

func isASCIILetter(c byte) bool {
	return 'a' <= c|0x20 && c|0x20 <= 'z'
}

// digitOf returns the value of the digit c.
func digitOf(c byte, hex bool) (uint32, bool) {
	switch {
	case '0' <= c && c <= '9':
		return uint32(c - '0'), true
	case hex && 'a' <= c|0x20 && c|0x20 <= 'f':
		return uint32(c|0x20-'a') + 10, true
	default:
		return 0, false
	}
}
