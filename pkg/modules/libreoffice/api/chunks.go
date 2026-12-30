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
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"golang.org/x/net/html"
	"golang.org/x/net/html/charset"
)

// A DOCX may embed other documents as chunks (w:altChunk), which LibreOffice
// inserts where they stand. BlockUntrustedRefererLinks, see
// [profileConfigTmpl], does not apply to the bullet pictures the lists of an
// HTML chunk link: LibreOffice opens them, local files included. Before
// LibreOffice 26.8.4 it does not apply to the images either, and an image
// element of a chunk would bring a local file into the PDF. The proxy refuses
// the network ones.

// htmlTags are the names LibreOffice takes for HTML when a chunk starts with
// one: it detects the format of a chunk by its content alone.
var htmlTags = strings.Fields(`
	a abbrev acronym address applet area au b banner base basefont big blink
	blockquote body bq br caption center cite code col colgroup comment credit
	dd del dfn dir div dl dt em embed fig fn font form frame frameset h1 h2 h3
	h4 h5 h6 head hr html i iframe img input ins kbd lang lh li link listing map
	marquee menu meta multicol nobr noembed noframe noframes noscript note
	object ol option p param person plaintext pre q s samp script sdfield select
	small spacer span strike strong style sub sup t table tbody td textarea
	tfoot th thead title tr tt u ul var xmp`)

const (
	// chunkHeaderBytes is what LibreOffice reads of a chunk to detect HTML.
	chunkHeaderBytes = 4096

	// maxChunkDepth bounds the documents [withoutLocalPictures] opens inside
	// one another. A deeper one is emptied.
	maxChunkDepth = 3

	// maxChunkBytes bounds what the parts of one document may take on disk,
	// beside twice its own size, and apart from that what is read of those that
	// look like HTML. The parts of a small file can overlap, or expand a
	// thousand times.
	maxChunkBytes = 512 << 20

	// maxHTMLTokenBytes bounds a tag or a text of an HTML chunk in memory, a
	// picture in a data URL included. A chunk with a larger one is emptied.
	maxHTMLTokenBytes = 32 << 20
)

// emptyPage is an HTML page in UTF-8 without anything on it. The byte order
// mark tells LibreOffice the encoding, over any meta tag, and the document type
// that this is HTML, whatever comes after.
const emptyPage = "\ufeff<!DOCTYPE html>"

var (
	// xmlEncodingRegexp matches the encoding an XML declaration names.
	xmlEncodingRegexp = regexp.MustCompile(`encoding\s*=\s*["']([^"']*)`)

	// asciiEncodingRegexp matches the encodings whose ASCII is written as such,
	// or with a zero byte beside it.
	asciiEncodingRegexp = regexp.MustCompile(`(?i)^(utf-?8|utf-?16(le|be)?|(us-)?ascii|iso-8859-\d+|windows-\d+)$`)

	// errChunk reports a chunk that cannot be cleaned, and is emptied.
	errChunk = errors.New("cannot clean the chunk")

	// errChunkBudget reports a document whose parts are larger than
	// [maxChunkBytes] allows.
	errChunkBudget = errors.New("the parts of the document are too large")
)

// withoutLocalPictures returns the path of a copy of inputPath whose HTML
// chunks link no local picture, or inputPath when it has no such chunk. A page
// that is a file of its own goes through [withoutLocalBullets]. It returns
// [ErrLoadFailed] for a damaged zip package: LibreOffice repairs some, whose
// chunks this function cannot see.
func withoutLocalPictures(ctx context.Context, logger *slog.Logger, inputPath string) (string, error) {
	size, isZip, err := zipSize(inputPath)
	if err != nil {
		return "", fmt.Errorf("read the document: %w", err)
	}
	if !isZip {
		return withoutLocalBullets(ctx, logger, inputPath)
	}

	dst, err := copyPath(inputPath, "chunks")
	if err != nil {
		return "", err
	}

	c := &chunkCleaner{
		logger: logger,
		disk:   byteBudget{left: maxChunkBytes + 2*size},
		scan:   byteBudget{left: maxChunkBytes},
	}

	written, err := c.clean(ctx, inputPath, dst, 0)
	switch {
	case errors.Is(err, errChunk), errors.Is(err, errChunkBudget):
		return "", fmt.Errorf("%w: %w", ErrLoadFailed, err)
	case err != nil:
		return "", fmt.Errorf("remove the local pictures of the HTML chunks: %w", err)
	case !written:
		return inputPath, nil
	default:
		return dst, nil
	}
}

// zipSize returns the size of the file at path and whether it starts as a zip
// package does. LibreOffice reads no package that starts otherwise.
func zipSize(path string) (size int64, isZip bool, err error) {
	f, err := os.Open(filepath.Clean(path))
	if err != nil {
		return 0, false, err
	}
	defer func() {
		_ = f.Close()
	}()

	info, err := f.Stat()
	if err != nil {
		return 0, false, err
	}

	magic := make([]byte, len(zipMagic))
	n, _ := io.ReadFull(f, magic)

	return info.Size(), bytes.Equal(magic[:n], zipMagic), nil
}

// byteBudget is what is left of a number of bytes.
type byteBudget struct {
	left int64
}

// reader returns r bounded by the budget and by ctx. Reading past the budget
// fails with [errChunkBudget].
func (b *byteBudget) reader(ctx context.Context, r io.Reader) io.Reader {
	return readerFunc(func(p []byte) (int, error) {
		err := ctx.Err()
		if err != nil {
			return 0, err
		}
		if b.left <= 0 {
			return 0, errChunkBudget
		}

		n, err := r.Read(p[:min(int64(len(p)), b.left)])
		b.left -= int64(n)

		return n, err
	})
}

// writer returns w bounded by the budget and by ctx, as [byteBudget.reader].
func (b *byteBudget) writer(ctx context.Context, w io.Writer) io.Writer {
	return writerFunc(func(p []byte) (int, error) {
		err := ctx.Err()
		if err != nil {
			return 0, err
		}
		if int64(len(p)) > b.left {
			return 0, errChunkBudget
		}
		b.left -= int64(len(p))

		return w.Write(p)
	})
}

type readerFunc func(p []byte) (int, error)

func (f readerFunc) Read(p []byte) (int, error) { return f(p) }

type writerFunc func(p []byte) (int, error)

func (f writerFunc) Write(p []byte) (int, error) { return f(p) }

// chunkCleaner removes the local pictures of the HTML chunks of one document,
// and of the documents it holds.
type chunkCleaner struct {
	logger *slog.Logger

	// disk bounds the copies written, and scan what is read of the parts that
	// look like HTML.
	disk, scan byteBudget
}

// clean writes to dst a copy of the zip package at src whose HTML chunks link
// no local picture, those of the packages it holds included, and reports
// whether it wrote one. It writes none when nothing has to change. It returns
// [errChunk] when src is damaged.
func (c *chunkCleaner) clean(ctx context.Context, src, dst string, depth int) (written bool, err error) {
	r, err := zip.OpenReader(src)
	if err != nil {
		return false, fmt.Errorf("%w: %w", errChunk, err)
	}
	defer func() {
		_ = r.Close()
	}()

	type change struct {
		nested string
		empty  bool
	}
	changes := make(map[*zip.File]change)
	defer func() {
		for _, change := range changes {
			if change.nested != "" {
				_ = os.Remove(change.nested)
			}
		}
	}()

	var pages []*zip.File
	for i, f := range r.File {
		err = ctx.Err()
		if err != nil {
			return false, err
		}

		header := entryHeader(f)
		switch {
		case isHTMLChunk(header):
			pages = append(pages, f)
		case bytes.HasPrefix(header, zipMagic):
			nested := fmt.Sprintf("%s.%d", dst, i)
			nestedWritten, err := c.cleanNested(ctx, f, nested, depth+1)
			switch {
			case errors.Is(err, errChunk), errors.Is(err, errChunkBudget):
				c.logger.WarnContext(ctx, fmt.Sprintf("leave the document '%s' out: %s", f.Name, err))
				changes[f] = change{empty: true}
			case err != nil:
				return false, err
			case nestedWritten:
				changes[f] = change{nested: nested}
			}
		}
	}

	for _, f := range pages {
		names, err := c.namesPicture(ctx, f)
		if err != nil {
			return false, err
		}
		if names {
			changes[f] = change{}
		}
	}
	if len(changes) == 0 {
		return false, nil
	}

	out, err := os.Create(dst)
	if err != nil {
		return false, fmt.Errorf("create the copy: %w", err)
	}
	defer func() {
		closeErr := out.Close()
		if err == nil && closeErr != nil {
			written, err = false, fmt.Errorf("close the copy: %w", closeErr)
		}
		if err != nil {
			_ = os.Remove(dst)
		}
	}()

	w := zip.NewWriter(c.disk.writer(ctx, out))
	for _, f := range r.File {
		change, ok := changes[f]
		if !ok {
			err = w.Copy(f)
			if err != nil {
				return false, fmt.Errorf("copy '%s': %w", f.Name, err)
			}
			continue
		}

		entry, err := w.CreateHeader(&zip.FileHeader{Name: f.Name, Method: zip.Deflate, Modified: f.Modified})
		if err != nil {
			return false, fmt.Errorf("create '%s': %w", f.Name, err)
		}

		switch {
		case change.empty:
			// Not nothing at all, which LibreOffice draws as a stray character.
			_, err = io.WriteString(entry, emptyPage)
			if err != nil {
				return false, fmt.Errorf("write '%s': %w", f.Name, err)
			}
		case change.nested != "":
			err = copyFile(entry, change.nested)
			if err != nil {
				return false, fmt.Errorf("write '%s': %w", f.Name, err)
			}
		default:
			err = c.cleanPage(ctx, entry, f)
			if err != nil && ctx.Err() != nil {
				return false, ctx.Err()
			}
			if err != nil {
				// LibreOffice reads what was written before the failure, which
				// is clean.
				c.logger.WarnContext(ctx, fmt.Sprintf("cut the HTML of '%s': %s", f.Name, err))
			}
		}
	}

	err = w.Close()
	if err != nil {
		return false, fmt.Errorf("close the zip package: %w", err)
	}

	return true, nil
}

// cleanNested runs [chunkCleaner.clean] on the zip package f holds. It returns
// [errChunk] when f is too deep or unreadable, and [errChunkBudget] when it is
// too large.
func (c *chunkCleaner) cleanNested(ctx context.Context, f *zip.File, dst string, depth int) (bool, error) {
	if depth > maxChunkDepth {
		return false, fmt.Errorf("%w: more than %d documents inside one another", errChunk, maxChunkDepth)
	}

	src := dst + ".src"
	out, err := os.Create(src)
	if err != nil {
		return false, fmt.Errorf("create the nested document: %w", err)
	}
	defer func() {
		_ = os.Remove(src)
	}()

	err = c.copyEntry(ctx, out, f)
	closeErr := out.Close()
	if err != nil {
		return false, err
	}
	if closeErr != nil {
		return false, fmt.Errorf("close the nested document: %w", closeErr)
	}

	return c.clean(ctx, src, dst, depth)
}

// copyEntry writes the content of f to w. It fails with [errChunk] when f is
// unreadable.
func (c *chunkCleaner) copyEntry(ctx context.Context, w io.Writer, f *zip.File) error {
	rc, err := f.Open()
	if err != nil {
		return fmt.Errorf("%w: %w", errChunk, err)
	}
	defer func() {
		_ = rc.Close()
	}()

	_, err = io.Copy(w, c.disk.reader(ctx, rc))
	switch {
	case err == nil:
		return nil
	case ctx.Err() != nil:
		return ctx.Err()
	case errors.Is(err, errChunkBudget), errors.As(err, new(*os.PathError)):
		return fmt.Errorf("copy the nested document: %w", err)
	default:
		return fmt.Errorf("%w: %w", errChunk, err)
	}
}

// copyFile writes the content of the file at path to w.
func copyFile(w io.Writer, path string) error {
	f, err := os.Open(filepath.Clean(path))
	if err != nil {
		return err
	}
	defer func() {
		_ = f.Close()
	}()

	_, err = io.Copy(w, f)

	return err
}

// entryHeader returns the first [chunkHeaderBytes] of f, or what can be read
// of them.
func entryHeader(f *zip.File) []byte {
	rc, err := f.Open()
	if err != nil {
		return nil
	}
	defer func() {
		_ = rc.Close()
	}()

	header := make([]byte, chunkHeaderBytes)
	n, _ := io.ReadFull(rc, header)

	return header[:n]
}

// isHTMLChunk reports whether LibreOffice reads the content that starts with
// header as HTML: its first tag, past any XML declaration, is an HTML one, a
// comment or a document type.
func isHTMLChunk(header []byte) bool {
	text := decodeHeader(header)
	for {
		text = strings.TrimLeft(text, " \n\t\r\f")
		if !strings.HasPrefix(text, "<?") {
			break
		}

		_, after, ok := strings.Cut(text, ">")
		if !ok {
			return false
		}
		text = after
	}

	text, ok := strings.CutPrefix(text, "<")
	if !ok {
		return false
	}
	if strings.HasPrefix(text, "!") {
		return true
	}

	end := strings.IndexAny(text, " \n\t\r\f>")
	if end < 0 {
		end = len(text)
	}

	// LibreOffice stops at a space or at the end of the tag: "br/" is no name.
	return slices.Contains(htmlTags, strings.ToLower(text[:end]))
}

// decodeHeader returns header as text: UTF-16 with a byte order mark, or bytes
// whose ASCII is all that matters.
func decodeHeader(header []byte) string {
	switch {
	case bytes.HasPrefix(header, []byte{0xff, 0xfe}):
		return asciiOf(header[2:], 0)
	case bytes.HasPrefix(header, []byte{0xfe, 0xff}):
		return asciiOf(header[2:], 1)
	default:
		return string(bytes.TrimPrefix(header, []byte("\xef\xbb\xbf")))
	}
}

// asciiOf returns the ASCII of the UTF-16 text, whose low bytes are the ones
// at low in each pair, with a question mark for any other character.
func asciiOf(text []byte, low int) string {
	out := make([]byte, 0, len(text)/2)
	for i := 0; i+1 < len(text); i += 2 {
		if text[i+1-low] != 0 || text[i+low] > 0x7f {
			out = append(out, '?')
			continue
		}
		out = append(out, text[i+low])
	}

	return string(out)
}

// namesPicture reports whether f, a part that looks like HTML, may name a
// picture once LibreOffice reads it as a page. The parts of a package that look
// like HTML are not all pages: the tables of a workbook and a picture that starts
// with a comment do too. LibreOffice reads these as what they are, and they must
// not change, but they name no picture as a page does.
//
// It does not look for the parts the document inserts as pages. That would take
// reading the XML of the document as LibreOffice does, down to its document type
// and the white space of its attributes, and each difference would leave a page
// as it is.
func (c *chunkCleaner) namesPicture(ctx context.Context, f *zip.File) (bool, error) {
	if declaresOtherEncoding(entryHeader(f)) {
		return true, nil
	}

	rc, err := f.Open()
	if err != nil {
		return true, nil //nolint:nilerr // [chunkCleaner.cleanPage] cuts a page it cannot read.
	}
	defer func() {
		_ = rc.Close()
	}()

	r := c.scan.reader(ctx, rc)
	buf := make([]byte, 64<<10)
	var finder pictureFinder
	bullets := newBulletScanner(entryHeader(f))
	for offset := int64(0); ; {
		n, err := r.Read(buf)
		if slices.ContainsFunc(buf[:n], finder.found) {
			return true, nil
		}
		// A list may hide the name of its attribute in character references.
		bullets.scan(buf[:n], offset)
		if bullets.named {
			return true, nil
		}
		bullets.edits = bullets.edits[:0]
		offset += int64(n)

		switch {
		case errors.Is(err, io.EOF):
			return false, nil
		case ctx.Err() != nil:
			return false, ctx.Err()
		case errors.Is(err, errChunkBudget):
			return false, err
		case err != nil:
			return true, nil
		}
	}
}

// pictureFinder finds, byte after byte, a src attribute, or a meta element, which
// may declare an encoding that hides one. LibreOffice reads "src" and "=" with
// anything but a name between them. Base64 text, which holds "src" by chance, has
// none of that.
type pictureFinder struct {
	// src and meta count the bytes of "src" and "<meta" the last ones match.
	src, meta int
}

// found takes the next byte and reports whether it ends one of the two.
func (p *pictureFinder) found(b byte) bool {
	const src, meta = "src", "<meta"

	// UTF-16 has a zero byte beside each ASCII character.
	if b == 0 {
		return false
	}
	if 'A' <= b && b <= 'Z' {
		b += 'a' - 'A'
	}
	letter := 'a' <= b && b <= 'z'

	switch {
	case p.src < len(src) && b == src[p.src]:
		p.src++
	case p.src == len(src) && b == '=':
		return true
	case p.src == len(src) && !letter && (b < '0' || b > '9') && b != '+' && b != '/':
	case b == src[0]:
		p.src = 1
	default:
		p.src = 0
	}

	switch {
	case p.meta < len(meta) && b == meta[p.meta]:
		p.meta++
	case p.meta == len(meta) && !letter:
		return true
	case b == meta[0]:
		p.meta = 1
	default:
		p.meta = 0
	}

	return false
}

// declaresOtherEncoding reports whether the XML declaration of the part that
// starts with header names an encoding, such as UTF-7, that could hide what
// [pictureFinder] looks for, or does not end in header.
func declaresOtherEncoding(header []byte) bool {
	text := strings.TrimLeft(decodeHeader(header), " \n\t\r\f")
	if !strings.HasPrefix(text, "<?") {
		return false
	}

	declaration, _, ok := strings.Cut(text, ">")
	if !ok {
		return true
	}

	return slices.ContainsFunc(xmlEncodingRegexp.FindAllStringSubmatch(declaration, -1), func(match []string) bool {
		return !asciiEncodingRegexp.MatchString(match[1])
	})
}

// cleanPage writes the HTML of f to w without its local pictures.
func (c *chunkCleaner) cleanPage(ctx context.Context, w io.Writer, f *zip.File) error {
	rc, err := f.Open()
	if err != nil {
		return err
	}
	defer func() {
		_ = rc.Close()
	}()

	return cleanHTML(w, c.scan.reader(ctx, rc))
}

// cleanHTML writes the HTML of r to w without the src attributes that are
// neither HTTP nor data URLs. It writes each tag anew and in UTF-8, so that
// LibreOffice reads the tags this function read, whatever their encoding and
// however malformed they are: every "<" written starts one of them. Comments
// and scripts go, as LibreOffice renders none.
func cleanHTML(w io.Writer, r io.Reader) error {
	in := bufio.NewReader(r)
	header, err := in.Peek(1024)
	if err != nil && !errors.Is(err, io.EOF) {
		return err
	}
	encoding, _, _ := charset.DetermineEncoding(header, "")

	out := bufio.NewWriter(w)
	_, _ = out.WriteString(emptyPage)

	z := html.NewTokenizer(encoding.NewDecoder().Reader(in))
	z.SetMaxBuf(maxHTMLTokenBytes)
	var rawText string
	for {
		switch kind := z.Next(); kind {
		case html.ErrorToken:
			err = z.Err()
			if errors.Is(err, io.EOF) {
				err = nil
			}

			return errors.Join(err, out.Flush())
		case html.CommentToken, html.DoctypeToken:
		case html.TextToken:
			text := bytes.TrimPrefix(z.Raw(), []byte("\ufeff"))
			switch rawText {
			case "script":
				continue
			case "style":
				// Nothing is escaped in a style sheet. LibreOffice ends one at
				// </head> and <body> too.
				text = bytes.ReplaceAll(text, []byte("<!--"), nil)
				text = bytes.ReplaceAll(text, []byte("<"), nil)
			default:
				text = bytes.ReplaceAll(text, []byte("<"), []byte("&lt;"))
			}
			_, _ = out.Write(text)
		case html.StartTagToken, html.EndTagToken, html.SelfClosingTagToken:
			token := z.Token()
			rawText = ""
			if kind != html.EndTagToken && (token.Data == "style" || token.Data == "script") {
				rawText = token.Data
			} else {
				// LibreOffice reads the tags inside most elements HTML takes
				// for text, such as noscript: they are tags here too, but for
				// the two whose text only looks like tags.
				z.NextIsNotRawText()
			}

			if !isHTMLName(token.Data) || (token.Data == "meta" && declaresCharset(token.Attr)) {
				continue
			}
			token.Attr = slices.DeleteFunc(token.Attr, func(attr html.Attribute) bool {
				return !isHTMLName(attr.Key) || (attr.Key == "src" && !isRemoteOrInline(attr.Val))
			})
			_, _ = out.WriteString(token.String())
		}
	}
}

// isHTMLName reports whether name, of a tag or an attribute, is one that
// LibreOffice reads as it is. It skips what comes before the first letter of
// an attribute: "1src" is a src attribute for it.
func isHTMLName(name string) bool {
	for i, c := range []byte(name) {
		switch {
		case 'a' <= c && c <= 'z', 'A' <= c && c <= 'Z':
		case i > 0 && ('0' <= c && c <= '9' || c == '-' || c == '_' || c == ':' || c == '.'):
		default:
			return false
		}
	}

	return name != ""
}

// declaresCharset reports whether the attributes of a meta element declare the
// encoding of the page.
func declaresCharset(attrs []html.Attribute) bool {
	return slices.ContainsFunc(attrs, func(attr html.Attribute) bool {
		return attr.Key == "charset" || (attr.Key == "http-equiv" && strings.EqualFold(strings.TrimSpace(attr.Val), "content-type"))
	})
}

// isRemoteOrInline reports whether src is an HTTP or a data URL.
func isRemoteOrInline(src string) bool {
	src = strings.ToLower(src)

	return strings.HasPrefix(src, "http://") || strings.HasPrefix(src, "https://") || strings.HasPrefix(src, "data:")
}
