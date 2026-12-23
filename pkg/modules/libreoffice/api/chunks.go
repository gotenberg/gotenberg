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
	"slices"
	"strings"

	"golang.org/x/net/html"
	"golang.org/x/net/html/charset"
)

// A DOCX may embed other documents as chunks (w:altChunk), which LibreOffice
// inserts where they stand. It loads the pictures of an HTML chunk without the
// document as referer, so BlockUntrustedRefererLinks, see
// [profileConfigTmpl], does not apply to them: an image element of a chunk
// would bring a local file into the PDF. The proxy refuses the network ones.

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

	// maxChunkDepth bounds the documents [localPictures] opens inside one
	// another. A deeper one is emptied.
	maxChunkDepth = 3

	// maxNestedDocumentBytes bounds the copy of a nested document on disk. A
	// larger one is emptied.
	maxNestedDocumentBytes = 512 << 20

	// maxHTMLTokenBytes bounds a tag or a text of an HTML chunk in memory, a
	// picture in a data URL included. A chunk with a larger one is emptied.
	maxHTMLTokenBytes = 32 << 20
)

// errChunk reports a chunk that cannot be cleaned, and is emptied.
var errChunk = errors.New("cannot clean the chunk")

// withoutLocalPictures returns the path of a copy of inputPath whose HTML
// chunks link no local picture, or inputPath when it has no such chunk.
func withoutLocalPictures(ctx context.Context, logger *slog.Logger, inputPath string) (string, error) {
	r, err := zip.OpenReader(inputPath)
	if err != nil {
		// Not a zip package: it has no chunk.
		return inputPath, nil
	}
	_ = r.Close()

	dst, err := copyPath(inputPath, "chunks")
	if err != nil {
		return "", err
	}

	written, err := cleanChunks(ctx, logger, inputPath, dst, 0)
	if err != nil {
		return "", fmt.Errorf("remove the local pictures of the HTML chunks: %w", err)
	}
	if !written {
		return inputPath, nil
	}

	return dst, nil
}

// cleanChunks writes to dst a copy of the zip package at src whose HTML parts
// link no local picture, those of the packages it holds included, and reports
// whether it wrote one. It writes none when src has no HTML part.
func cleanChunks(ctx context.Context, logger *slog.Logger, src, dst string, depth int) (written bool, err error) {
	r, err := zip.OpenReader(src)
	if err != nil {
		// A part that starts as a zip package does, and is none.
		return false, nil
	}
	defer func() {
		_ = r.Close()
	}()

	type chunk struct {
		nested string
		empty  bool
	}
	chunks := make(map[*zip.File]chunk)
	defer func() {
		for _, c := range chunks {
			if c.nested != "" {
				_ = os.Remove(c.nested)
			}
		}
	}()

	for i, f := range r.File {
		err = ctx.Err()
		if err != nil {
			return false, err
		}

		header := entryHeader(f)
		switch {
		case isHTMLChunk(header):
			chunks[f] = chunk{}
		case bytes.HasPrefix(header, []byte("PK")):
			nested := fmt.Sprintf("%s.%d", dst, i)
			nestedWritten, err := cleanNested(ctx, logger, f, nested, depth+1)
			switch {
			case errors.Is(err, errChunk):
				logger.WarnContext(ctx, fmt.Sprintf("leave the document '%s' out: %s", f.Name, err))
				chunks[f] = chunk{empty: true}
			case err != nil:
				return false, err
			case nestedWritten:
				chunks[f] = chunk{nested: nested}
			}
		}
	}
	if len(chunks) == 0 {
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

	w := zip.NewWriter(out)
	for _, f := range r.File {
		err = ctx.Err()
		if err != nil {
			return false, err
		}

		c, ok := chunks[f]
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
		case c.empty:
		case c.nested != "":
			err = copyFile(entry, c.nested)
			if err != nil {
				return false, fmt.Errorf("write '%s': %w", f.Name, err)
			}
		default:
			err = cleanHTMLEntry(entry, f)
			if err != nil {
				// LibreOffice reads what was written before the failure, which
				// is clean.
				logger.WarnContext(ctx, fmt.Sprintf("cut the HTML of '%s': %s", f.Name, err))
			}
		}
	}

	err = w.Close()
	if err != nil {
		return false, fmt.Errorf("close the zip package: %w", err)
	}

	return true, nil
}

// cleanNested runs [cleanChunks] on the zip package f holds. It returns
// [errChunk] when f is too deep, too large or unreadable.
func cleanNested(ctx context.Context, logger *slog.Logger, f *zip.File, dst string, depth int) (bool, error) {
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

	err = copyEntry(out, f, maxNestedDocumentBytes)
	closeErr := out.Close()
	if err != nil {
		return false, err
	}
	if closeErr != nil {
		return false, fmt.Errorf("close the nested document: %w", closeErr)
	}

	return cleanChunks(ctx, logger, src, dst, depth)
}

// copyEntry writes the content of f to w, or fails with [errChunk] when it is
// unreadable or larger than limit.
func copyEntry(w io.Writer, f *zip.File, limit int64) error {
	rc, err := f.Open()
	if err != nil {
		return fmt.Errorf("%w: %w", errChunk, err)
	}
	defer func() {
		_ = rc.Close()
	}()

	n, err := io.Copy(w, io.LimitReader(rc, limit+1))
	switch {
	case err != nil:
		return fmt.Errorf("%w: %w", errChunk, err)
	case n > limit:
		return fmt.Errorf("%w: larger than %d bytes", errChunk, limit)
	default:
		return nil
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

// cleanHTMLEntry writes the HTML of f to w without its local pictures.
func cleanHTMLEntry(w io.Writer, f *zip.File) error {
	rc, err := f.Open()
	if err != nil {
		return err
	}
	defer func() {
		_ = rc.Close()
	}()

	return cleanHTML(w, rc)
}

// cleanHTML writes the HTML of r to w without the src attributes that are
// neither HTTP nor data URLs. It writes each tag anew and in UTF-8, so that
// LibreOffice reads the tags this function read, whatever their encoding and
// however malformed they are. Comments go, as LibreOffice renders none.
func cleanHTML(w io.Writer, r io.Reader) error {
	in := bufio.NewReader(r)
	header, err := in.Peek(1024)
	if err != nil && !errors.Is(err, io.EOF) {
		return err
	}
	encoding, _, _ := charset.DetermineEncoding(header, "")

	out := bufio.NewWriter(w)
	// The byte order mark tells LibreOffice the encoding, over any meta tag,
	// and the document type that this is HTML, whatever comes first.
	_, _ = out.WriteString("\ufeff<!DOCTYPE html>")

	z := html.NewTokenizer(encoding.NewDecoder().Reader(in))
	z.SetMaxBuf(maxHTMLTokenBytes)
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
			// As written: the text of a style sheet or a script is not
			// escaped.
			_, _ = out.Write(bytes.TrimPrefix(z.Raw(), []byte("\ufeff")))
		case html.StartTagToken, html.EndTagToken, html.SelfClosingTagToken:
			token := z.Token()
			if token.Data == "meta" && declaresCharset(token.Attr) {
				continue
			}
			token.Attr = slices.DeleteFunc(token.Attr, func(attr html.Attribute) bool {
				return strings.EqualFold(attr.Key, "src") && !isRemoteOrInline(attr.Val)
			})
			_, _ = out.WriteString(token.String())

			// LibreOffice reads the tags inside most elements HTML takes for
			// text, such as noscript: they are tags here too, but for the two
			// whose text only looks like tags.
			if token.Data != "style" && token.Data != "script" {
				z.NextIsNotRawText()
			}
		}
	}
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
