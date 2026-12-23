package api

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"path"
	"regexp"
	"slices"
	"strings"

	"golang.org/x/net/html/charset"
)

// altChunkName is the element of a Word document that inserts a chunk.
const altChunkName = "altChunk"

var (
	// xmlEncodingRegexp matches the encoding an XML declaration names.
	xmlEncodingRegexp = regexp.MustCompile(`encoding\s*=\s*["']([^"']*)`)

	// asciiEncodingRegexp matches the encodings whose ASCII is written as such,
	// or with a zero byte beside it. In the others, such as UTF-7, the name of
	// an element does not show.
	asciiEncodingRegexp = regexp.MustCompile(`(?i)^(utf-?8|utf-?16(le|be)?|(us-)?ascii|iso-8859-\d+|windows-\d+)$`)

	// plainNameRegexp matches the names of a part that need no decoding.
	plainNameRegexp = regexp.MustCompile(`^[A-Za-z0-9._-]+$`)
)

// errUnclearChunks reports a package in which this code cannot tell the chunks
// from the other parts.
var errUnclearChunks = errors.New("cannot tell the chunks of the document")

// chunks returns whether LibreOffice may insert a part of the package made of
// files as a chunk. It inserts the ones the altChunk elements of a Word
// document name by the identifier of a relationship, whose type it does not
// check. Every part may be one when this code cannot tell.
func (c *chunkCleaner) chunks(ctx context.Context, files []*zip.File) (func(*zip.File) bool, error) {
	names, err := c.chunkNames(ctx, files)
	switch {
	case err == nil:
		return func(f *zip.File) bool {
			return names[strings.ToLower(path.Base(f.Name))]
		}, nil
	case ctx.Err() != nil:
		return nil, ctx.Err()
	default:
		c.logger.DebugContext(ctx, fmt.Sprintf("clean every part that looks like HTML: %s", err))

		return func(*zip.File) bool { return true }, nil
	}
}

// chunkNames returns the names of the chunks of the package made of files, in
// lower case and without their folder.
func (c *chunkCleaner) chunkNames(ctx context.Context, files []*zip.File) (map[string]bool, error) {
	word, err := c.isWord(ctx, files)
	if err != nil || !word {
		return nil, err
	}

	ids := make(map[string]bool)
	for _, f := range files {
		found, err := c.mentionsAltChunk(ctx, f)
		if err != nil {
			return nil, err
		}
		if !found {
			continue
		}

		err = c.elements(ctx, f, func(element xml.StartElement) error {
			if element.Name.Local == altChunkName {
				for _, attr := range element.Attr {
					ids[attr.Value] = true
				}
			}

			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	if len(ids) == 0 {
		return nil, nil
	}

	names := make(map[string]bool)
	for _, f := range files {
		if !strings.HasSuffix(strings.ToLower(f.Name), ".rels") {
			continue
		}

		err = c.elements(ctx, f, func(element xml.StartElement) error {
			if !slices.ContainsFunc(attributeValues(element, "Id"), func(id string) bool { return ids[id] }) {
				return nil
			}

			for _, target := range attributeValues(element, "Target") {
				name := path.Base(target)
				if !plainNameRegexp.MatchString(name) {
					return fmt.Errorf("%w: a relationship targets '%s'", errUnclearChunks, name)
				}
				names[strings.ToLower(name)] = true
			}

			return nil
		})
		if err != nil {
			return nil, err
		}
	}

	return names, nil
}

// isWord reports whether the content types of the package made of files name a
// Word document. LibreOffice reads no Word document without.
func (c *chunkCleaner) isWord(ctx context.Context, files []*zip.File) (bool, error) {
	word := false
	for _, f := range files {
		if !strings.EqualFold(f.Name, "[Content_Types].xml") {
			continue
		}

		err := c.elements(ctx, f, func(element xml.StartElement) error {
			for _, contentType := range attributeValues(element, "ContentType") {
				word = word || strings.Contains(strings.ToLower(contentType), "word")
			}

			return nil
		})
		if err != nil {
			return false, err
		}
	}

	return word, nil
}

// mentionsAltChunk reports whether f is an XML part with the name of the
// altChunk element in it. It reads the whole part, but parses nothing: the
// text of a document may be large. It returns [errUnclearChunks] for an
// encoding that would hide the name.
func (c *chunkCleaner) mentionsAltChunk(ctx context.Context, f *zip.File) (bool, error) {
	rc, err := f.Open()
	if err != nil {
		return false, fmt.Errorf("%w: open '%s': %w", errUnclearChunks, f.Name, err)
	}
	defer func() {
		_ = rc.Close()
	}()

	header := bytes.ReplaceAll(entryHeader(f), []byte{0}, nil)
	for _, mark := range []string{"\xef\xbb\xbf", "\xff\xfe", "\xfe\xff"} {
		header = bytes.TrimPrefix(header, []byte(mark))
	}

	// "<?xm" in EBCDIC, which declares nothing readable.
	if bytes.HasPrefix(header, []byte{0x4c, 0x6f, 0xa7, 0x94}) {
		return false, fmt.Errorf("%w: '%s' is in EBCDIC", errUnclearChunks, f.Name)
	}
	if !bytes.HasPrefix(bytes.TrimLeft(header, " \t\r\n"), []byte("<")) {
		return false, nil
	}
	if bytes.HasPrefix(header, []byte("<?xml")) {
		declaration, _, ok := bytes.Cut(header, []byte("?>"))
		if !ok {
			return false, fmt.Errorf("%w: the XML declaration of '%s' is too long", errUnclearChunks, f.Name)
		}
		for _, match := range xmlEncodingRegexp.FindAllSubmatch(declaration, -1) {
			if !asciiEncodingRegexp.Match(match[1]) {
				return false, fmt.Errorf("%w: '%s' is in %q", errUnclearChunks, f.Name, match[1])
			}
		}
	}

	r := c.scan.reader(ctx, rc)
	buf := make([]byte, 0, 64<<10)
	for {
		n, err := r.Read(buf[len(buf):cap(buf)])
		// UTF-16 has a zero byte beside each ASCII character.
		read := bytes.ReplaceAll(buf[len(buf):len(buf)+n], []byte{0}, nil)
		buf = append(buf, read...)
		if bytes.Contains(buf, []byte(altChunkName)) {
			return true, nil
		}

		switch {
		case errors.Is(err, io.EOF):
			return false, nil
		case err != nil:
			return false, fmt.Errorf("%w: read '%s': %w", errUnclearChunks, f.Name, err)
		}

		// The name may continue in what comes next.
		buf = append(buf[:0], buf[max(0, len(buf)-len(altChunkName)):]...)
	}
}

// elements calls fn with each element of the XML part f.
func (c *chunkCleaner) elements(ctx context.Context, f *zip.File, fn func(xml.StartElement) error) error {
	rc, err := f.Open()
	if err != nil {
		return fmt.Errorf("%w: open '%s': %w", errUnclearChunks, f.Name, err)
	}
	defer func() {
		_ = rc.Close()
	}()

	d := xml.NewDecoder(c.scan.reader(ctx, rc))
	d.CharsetReader = charset.NewReaderLabel
	for {
		token, err := d.Token()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("%w: parse '%s': %w", errUnclearChunks, f.Name, err)
		}

		element, ok := token.(xml.StartElement)
		if !ok {
			continue
		}

		err = fn(element)
		if err != nil {
			return err
		}
	}
}

// attributeValues returns the values of the attributes of element called name,
// whatever their namespace.
func attributeValues(element xml.StartElement, name string) []string {
	var values []string
	for _, attr := range element.Attr {
		if attr.Name.Local == name {
			values = append(values, attr.Value)
		}
	}

	return values
}
