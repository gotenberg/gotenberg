package api

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf16"

	"golang.org/x/net/html"
)

const localPicture = `<img src="file:///etc/logo.png">`

func utf16Of(text string) []byte {
	out := []byte{0xff, 0xfe}
	for _, unit := range utf16.Encode([]rune(text)) {
		out = append(out, byte(unit), byte(unit>>8))
	}

	return out
}

func TestIsHTMLChunk(t *testing.T) {
	for _, tc := range []struct {
		content string
		expect  bool
	}{
		{content: "<html><body>", expect: true},
		{content: "\n\t <P class=a>", expect: true},
		{content: "\xef\xbb\xbf<html>", expect: true},
		{content: string(utf16Of("<html>")), expect: true},
		{content: "\xfe\xff\x00<\x00b\x00>", expect: true},
		{content: "<?xml version=\"1.0\"?>\n<html>", expect: true},
		{content: "<!DOCTYPE html>", expect: true},
		{content: "<!-- a comment -->", expect: true},
		{content: "<img", expect: true},
		{content: "", expect: false},
		{content: "text <b>", expect: false},
		{content: "< html>", expect: false},
		{content: "<?xml version=\"1.0\"", expect: false},
		{content: `<?xml version="1.0"?><w:document>`, expect: false},
		{content: `<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types">`, expect: false},
		{content: `<Relationships>`, expect: false},
		{content: "PK\x03\x04", expect: false},
	} {
		if got := isHTMLChunk([]byte(tc.content)); got != tc.expect {
			t.Errorf("isHTMLChunk(%q) = %t, want %t", tc.content, got, tc.expect)
		}
	}
}

func TestCleanHTML(t *testing.T) {
	const start = "\ufeff<!DOCTYPE html>"

	for _, tc := range []struct {
		name   string
		html   string
		expect string
	}{
		{name: "nothing to remove", html: `<html><body><p class="a">1 &lt; 2 é</p></body></html>`, expect: `<html><body><p class="a">1 &lt; 2 é</p></body></html>`},
		{name: "local picture", html: `<p>a` + localPicture + `b</p>`, expect: `<p>a<img>b</p>`},
		{name: "path", html: `<img src="/etc/logo.png" width="5">`, expect: `<img width="5">`},
		{name: "case and spaces", html: `<IMG SRC=" FILE:///etc/logo.png">`, expect: `<img>`},
		{name: "references", html: `<img src="&#102;ile:///etc/logo.png">`, expect: `<img>`},
		{name: "unquoted", html: `<img title=a"b src=file:///etc/logo.png>`, expect: `<img title="a&#34;b">`},
		{name: "remote and inline pictures", html: `<img src="https://a.b/c.png"><img src="data:image/png;base64,AA==">`, expect: `<img src="https://a.b/c.png"><img src="data:image/png;base64,AA=="/>`},
		{name: "inside noscript", html: `<noscript>` + localPicture + `</noscript>`, expect: `<noscript><img></noscript>`},
		{name: "inside a frame's fallback", html: `<iframe>` + localPicture + `</iframe><xmp>` + localPicture + `</xmp>`, expect: `<iframe><img></iframe><xmp><img></xmp>`},
		{name: "inside a comment", html: `<!--[if vml]>` + localPicture + `<![endif]-->a`, expect: `a`},
		{name: "style sheet", html: `<style>p > a { color: red }</style>`, expect: `<style>p > a { color: red }</style>`},
		{name: "XHTML", html: `<?xml version="1.0"?><html><br/></html>`, expect: `<html><br/></html>`},
		{name: "UTF-16", html: string(utf16Of(`<p>é` + localPicture + `</p>`)), expect: `<p>é<img></p>`},
		{name: "declared charset", html: `<html><meta charset="windows-1252"><p>` + "\xe9" + `</p>`, expect: `<html><p>é</p>`},
		{name: "cut tag", html: `<p>a</p><img src="file:///etc/logo.png"`, expect: `<p>a</p>`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var out bytes.Buffer
			if err := cleanHTML(&out, strings.NewReader(tc.html)); err != nil {
				t.Fatal(err)
			}
			want := start + strings.ReplaceAll(tc.expect, `AA=="/>`, `AA==">`)
			if got := out.String(); got != want {
				t.Errorf("cleanHTML = %q, want %q", got, want)
			}
		})
	}
}

// A tag too large for memory cuts the page, and what comes before it stays.
func TestCleanHTML_TooLarge(t *testing.T) {
	page := `<p>a</p><img src="data:` + strings.Repeat("A", maxHTMLTokenBytes) + `">` + localPicture

	var out bytes.Buffer
	if err := cleanHTML(&out, strings.NewReader(page)); !errors.Is(err, html.ErrBufferExceeded) {
		t.Errorf("cleanHTML = %v, want %v", err, html.ErrBufferExceeded)
	}
	if !strings.HasSuffix(out.String(), "<p>a</p>") {
		t.Errorf("cleanHTML wrote %d bytes, want the page up to the tag", out.Len())
	}
}

func readPackage(t *testing.T, path string) []byte {
	t.Helper()

	content, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}

	return content
}

func TestWithoutLocalPictures(t *testing.T) {
	logger := slog.New(slog.DiscardHandler)
	page := []byte("<html>" + localPicture + "</html>")
	document := []byte(`<?xml version="1.0"?><w:document>` + localPicture + `</w:document>`)
	nest := func(content []byte) []byte {
		return readPackage(t, testPackage(t, []testEntry{{name: "word/chunk.bin", content: content}}))
	}

	src := testPackage(t, []testEntry{
		{name: "word/document.xml", method: zip.Deflate, content: document},
		{name: "word/chunk.bin", method: zip.Deflate, content: page},
		{name: "word/nested.docx", content: nest(nest(page))},
		{name: "word/deep.docx", content: nest(nest(nest(nest(page))))},
		{name: "word/broken.docx", content: []byte("PK not a package")},
	})

	dst, err := withoutLocalPictures(context.Background(), logger, src)
	if err != nil || dst == src {
		t.Fatalf("withoutLocalPictures = %q, %v, want a copy", dst, err)
	}
	if filepath.Base(dst) != filepath.Base(src) {
		t.Errorf("the copy is named %q, want the name of the document", filepath.Base(dst))
	}

	// find returns the content of the innermost part of content.
	var find func(content []byte) string
	find = func(content []byte) string {
		r, err := zip.NewReader(bytes.NewReader(content), int64(len(content)))
		if err != nil {
			return string(content)
		}

		return find(readEntry(t, r.File[0]))
	}

	r, err := zip.OpenReader(dst)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()

	for i, want := range []string{string(document), "\ufeff<!DOCTYPE html><html><img></html>", "\ufeff<!DOCTYPE html><html><img></html>", "", "PK not a package"} {
		if got := find(readEntry(t, r.File[i])); got != want {
			t.Errorf("%s = %q, want %q", r.File[i].Name, got, want)
		}
	}

	left, err := os.ReadDir(filepath.Dir(dst))
	if err != nil || len(left) != 1 {
		t.Errorf("the folder of the copy holds %v, %v, want the copy alone", left, err)
	}
}

// A document without an HTML chunk is converted as it is.
func TestWithoutLocalPictures_None(t *testing.T) {
	text := filepath.Join(t.TempDir(), "page.html")
	if err := os.WriteFile(text, []byte(localPicture), 0o600); err != nil {
		t.Fatal(err)
	}

	for _, src := range []string{text, testPackage(t, []testEntry{
		{name: "word/document.xml", content: []byte("<w:document/>")},
		{name: "word/embeddings/book.xlsx", content: readPackage(t, testPackage(t, []testEntry{{name: "xl/workbook.xml", content: []byte("<workbook/>")}}))},
	})} {
		dst, err := withoutLocalPictures(context.Background(), slog.New(slog.DiscardHandler), src)
		if err != nil || dst != src {
			t.Errorf("withoutLocalPictures(%s) = %q, %v, want the document", src, dst, err)
		}
	}
}

func FuzzCleanHTML(f *testing.F) {
	for _, seed := range []string{localPicture, "<html><p>a</p>", string(utf16Of(localPicture)), `<img/src=file:/a>`, `<a b='"><img src=file:/a>'>`} {
		f.Add([]byte(seed))
	}
	f.Fuzz(func(t *testing.T, page []byte) {
		var out bytes.Buffer
		if err := cleanHTML(&out, bytes.NewReader(page)); err != nil {
			return
		}

		// What a second reading finds is clean.
		z := html.NewTokenizer(&out)
		for z.Next() != html.ErrorToken {
			token := z.Token()
			for _, attr := range token.Attr {
				if token.Type != html.TextToken && attr.Key == "src" && !isRemoteOrInline(attr.Val) {
					t.Fatal(fmt.Sprintf("%q keeps %q", page, attr.Val))
				}
			}
			z.NextIsNotRawText()
		}
	})
}
