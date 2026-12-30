package api

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"slices"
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

func TestPictureFinder(t *testing.T) {
	for _, tc := range []struct {
		content string
		expect  bool
	}{
		{content: `<img src="a">`, expect: true},
		{content: "<IMG SRC\n\t = a>", expect: true},
		{content: `<img 1src"=a>`, expect: true},
		{content: "ssrc=", expect: true},
		{content: "srsrc=", expect: true},
		{content: "srcsrc=", expect: true},
		{content: "s\x00r\x00c\x00=\x00", expect: true},
		{content: "<meta charset=utf-7>", expect: true},
		{content: "<m<META\n>", expect: true},
		{content: "srcA==", expect: false},
		{content: "src/+==", expect: false},
		{content: "src9=", expect: false},
		{content: "src: url(a)", expect: false},
		{content: `<metadata id="metadata5">`, expect: false},
		{content: "src <p>=", expect: false},
		{content: "src", expect: false},
	} {
		var finder pictureFinder
		if got := slices.ContainsFunc([]byte(tc.content), finder.found); got != tc.expect {
			t.Errorf("found in %q = %t, want %t", tc.content, got, tc.expect)
		}
	}
}

func TestCleanHTML(t *testing.T) {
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
		{name: "split by a comment", html: `<<!-- x -->img src="file:///etc/logo.png">`, expect: `&lt;img src="file:///etc/logo.png">`},
		{name: "split by a document type", html: `<<!DOCTYPE html>img src="file:///etc/logo.png">`, expect: `&lt;img src="file:///etc/logo.png">`},
		{name: "split by a charset", html: `<<meta charset="utf-8">img src="file:///etc/logo.png">`, expect: `&lt;img src="file:///etc/logo.png">`},
		{name: "digit before the attribute", html: `<img 1src="file:///etc/logo.png">`, expect: `<img>`},
		{name: "quote before the attribute", html: `<img "src="file:///etc/logo.png">`, expect: `<img>`},
		{name: "equals sign before the attribute", html: `<img =src="file:///etc/logo.png">`, expect: `<img>`},
		{name: "inside a style sheet", html: `<style>a{}</head>` + localPicture + `</style>`, expect: `<style>a{}/head>img src="file:///etc/logo.png"></style>`},
		{name: "commented style sheet", html: `<style><!-- p { color: red } --></style>`, expect: `<style> p { color: red } --></style>`},
		{name: "script", html: `<script>if (1 < 2) {}</script>`, expect: `<script></script>`},
		{name: "namespace", html: `<o:p class="a">b</o:p>`, expect: `<o:p class="a">b</o:p>`},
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
			want := emptyPage + strings.ReplaceAll(tc.expect, `AA=="/>`, `AA==">`)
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

const (
	wordTypes     = `<Types><Override PartName="/word/document.xml" ContentType="application/vnd.openxmlformats-officedocument.wordprocessingml.document.main+xml"/></Types>`
	workbookTypes = `<Types><Override PartName="/xl/workbook.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.sheet.main+xml"/></Types>`
	chunkRef      = `<w:document><w:altChunk r:id="c1"/></w:document>`
	cleanPicture  = emptyPage + "<html><img></html>"
)

func chunkRels(target string) []byte {
	return []byte(`<Relationships><Relationship Id="c1" Type="any" Target="` + target + `"/><Relationship Id="i1" Type="image" Target="media/image.svg"/></Relationships>`)
}

// wordPackage returns the entries of a Word document whose document.xml is
// document, with parts after them.
func wordPackage(document, target string, parts ...testEntry) []testEntry {
	return append([]testEntry{
		{name: "[Content_Types].xml", method: zip.Deflate, content: []byte(wordTypes)},
		{name: "word/document.xml", method: zip.Deflate, content: []byte(document)},
		{name: "word/_rels/document.xml.rels", method: zip.Deflate, content: chunkRels(target)},
	}, parts...)
}

func TestWithoutLocalPictures(t *testing.T) {
	page := []byte("<html>" + localPicture + "</html>")
	drawing := []byte("<!-- a drawing --><svg viewBox=\"0 0 1 1\"/>")
	nest := func(content []byte) []byte {
		return readPackage(t, testPackage(t, wordPackage(chunkRef, "chunk.bin", testEntry{name: "word/chunk.bin", content: content})))
	}

	src := testPackage(t, wordPackage(chunkRef, "/word/Chunk.bin",
		testEntry{name: "word/chunk.bin", method: zip.Deflate, content: page},
		testEntry{name: "word/media/image.svg", content: drawing},
		testEntry{name: "word/nested.docx", content: nest(nest(page))},
		testEntry{name: "word/deep.docx", content: nest(nest(nest(nest(page))))},
		testEntry{name: "word/broken.docx", content: []byte("PK\x03\x04 not a package")},
	))

	dst, err := withoutLocalPictures(context.Background(), slog.New(slog.DiscardHandler), src)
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

		return find(readEntry(t, r.File[len(r.File)-1]))
	}

	r, err := zip.OpenReader(dst)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()

	for i, want := range []string{chunkRef, string(chunkRels("/word/Chunk.bin")), cleanPicture, string(drawing), cleanPicture, emptyPage, emptyPage} {
		if got := find(readEntry(t, r.File[i+1])); got != want {
			t.Errorf("%s = %q, want %q", r.File[i+1].Name, got, want)
		}
	}

	left, err := os.ReadDir(filepath.Dir(dst))
	if err != nil || len(left) != 1 {
		t.Errorf("the folder of the copy holds %v, %v, want the copy alone", left, err)
	}
}

// Every page that names a picture is cleaned, however the document inserts it:
// LibreOffice does not read XML as Go does.
func TestWithoutLocalPictures_AnyPage(t *testing.T) {
	page := "<html>" + localPicture + "</html>"
	utf7 := `<?xml version="1.0" encoding="UTF-7"?><html><img +AHM-rc="file:///etc/logo.png"></html>`

	for name, tc := range map[string]struct {
		document, content, expect string
		rels                      []byte
	}{
		"line break in the identifier": {
			document: `<w:document><w:altChunk r:id="c 1"/></w:document>`,
			rels:     []byte("<Relationships><Relationship Id=\"c\n1\" Type=\"any\" Target=\"chunk.bin\"/></Relationships>"),
			content:  page, expect: cleanPicture,
		},
		"identifier in the document type": {
			document: `<!DOCTYPE w:document [<!ATTLIST w:altChunk r:id CDATA "c1">]><w:document><w:altChunk/></w:document>`,
			content:  page, expect: cleanPicture,
		},
		"element in an entity": {
			document: `<!DOCTYPE w:document [<!ENTITY e "<w:alt&#67;hunk r:id='c1'/>">]><w:document>&e;</w:document>`,
			content:  page, expect: cleanPicture,
		},
		"UTF-7 document":                {document: `<?xml version="1.0" encoding="UTF-7"?><w:alt+AEM-hunk r:id="c1"/>`, content: page, expect: cleanPicture},
		"malformed document":            {document: `<w:document><w:altChunk r:id="c1"`, content: page, expect: cleanPicture},
		"unused page":                   {document: "<w:document/>", content: page, expect: cleanPicture},
		"UTF-16 page":                   {document: chunkRef, content: string(utf16Of(page)), expect: cleanPicture},
		"UTF-7 page":                    {document: chunkRef, content: utf7, expect: emptyPage + `<html><img></html>`},
		"UTF-7 in a meta":               {document: chunkRef, content: `<html><meta http-equiv="content-type" content="text/html; charset&#61;utf-7"></html>`, expect: emptyPage + `<html></html>`},
		"after a comment":               {document: chunkRef, content: "<!-- c --><svg></svg>" + localPicture, expect: emptyPage + "<svg></svg><img>"},
		"after zero bytes":              {document: chunkRef, content: "<html>" + strings.Repeat("\x00", 1<<20) + localPicture + "</html>", expect: emptyPage + "<html>" + strings.Repeat("\x00", 1<<20) + "<img></html>"},
		"references in the name":        {document: chunkRef, content: `<html><ul s&#114;c="/a"></html>`, expect: emptyPage + `<html><ul></html>`},
		"control character in the name": {document: chunkRef, content: "<html><ul s\x01rc=\"/a\"></html>", expect: emptyPage + `<html><ul></html>`},
		"spaced attribute":              {document: chunkRef, content: "<html><img src\n\t = \"file:///etc/logo.png\"></html>", expect: cleanPicture},
	} {
		t.Run(name, func(t *testing.T) {
			entries := wordPackage(tc.document, "chunk.bin", testEntry{name: "word/chunk.bin", content: []byte(tc.content)})
			if tc.rels != nil {
				entries[2].content = tc.rels
			}

			src := testPackage(t, entries)
			dst, err := withoutLocalPictures(context.Background(), slog.New(slog.DiscardHandler), src)
			if err != nil || dst == src {
				t.Fatalf("withoutLocalPictures = %q, %v, want a copy", dst, err)
			}

			r, err := zip.OpenReader(dst)
			if err != nil {
				t.Fatal(err)
			}
			defer r.Close()
			if got := string(readEntry(t, r.File[3])); got != tc.expect {
				t.Errorf("the page is %q, want %q", got, tc.expect)
			}
		})
	}
}

// A document without an HTML chunk is converted as it is.
func TestWithoutLocalPictures_None(t *testing.T) {
	table := testEntry{name: "xl/tables/table1.xml", content: []byte(`<table id="1" displayName="Sales" ref="A1:B2"><!-- c --></table>`)}
	workbook := []testEntry{{name: "[Content_Types].xml", content: []byte(workbookTypes)}, table}

	for name, entries := range map[string][]testEntry{
		"workbook with a table":                    workbook,
		"Word document that starts with a comment": wordPackage("<!-- c --><w:document/>", "chunk.bin"),
		"picture that starts with a comment":       wordPackage("<w:document/>", "chunk.bin", testEntry{name: "word/media/image.svg", content: []byte("<!-- c --><svg/>")}),
		"page without a picture":                   wordPackage(chunkRef, "chunk.bin", testEntry{name: "word/chunk.bin", content: []byte("<html><p>a</p></html>")}),
		"picture with metadata and inline data":    wordPackage("<w:document/>", "chunk.bin", testEntry{name: "word/media/image.svg", content: []byte("<!-- c --><svg><metadata>a</metadata><image href=\"data:image/png;base64,AAsrcAASRC+/A==\"/><style>@font-face{src:url(data:font/ttf;base64,AA==)}</style></svg>")}),
		"embedded workbook":                        wordPackage("<w:document/>", "chunk.bin", testEntry{name: "word/embeddings/book.xlsx", content: readPackage(t, testPackage(t, workbook))}),
		"OpenDocument":                             {{name: "content.xml", content: []byte("<!-- c --><office:document-content/>")}},
	} {
		t.Run(name, func(t *testing.T) {
			src := testPackage(t, entries)
			dst, err := withoutLocalPictures(context.Background(), slog.New(slog.DiscardHandler), src)
			if err != nil || dst != src {
				t.Errorf("withoutLocalPictures = %q, %v, want the document", dst, err)
			}
		})
	}
}

func TestWithoutLocalPictures_NotAPackage(t *testing.T) {
	for _, tc := range []struct {
		name, content string
		expect        error
	}{
		{name: "page.html", content: localPicture},
		{name: "keys.csv", content: "PK,name\n1,a"},
		{name: "empty.txt"},
		{name: "damaged.docx", content: "PK\x03\x04 cut", expect: ErrLoadFailed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			src := filepath.Join(t.TempDir(), tc.name)
			if err := os.WriteFile(src, []byte(tc.content), 0o600); err != nil {
				t.Fatal(err)
			}

			dst, err := withoutLocalPictures(context.Background(), slog.New(slog.DiscardHandler), src)
			if !errors.Is(err, tc.expect) || (tc.expect == nil && dst != src) {
				t.Errorf("withoutLocalPictures = %q, %v, want the document or %v", dst, err, tc.expect)
			}
		})
	}
}

// The parts of a document share one budget, so that many large ones cannot
// fill the disk.
func TestChunkCleaner_DiskBudget(t *testing.T) {
	nested := readPackage(t, testPackage(t, wordPackage(chunkRef, "chunk.bin", testEntry{name: "word/chunk.bin", content: []byte(localPicture)})))
	src := testPackage(t, wordPackage("<w:document/>", "", testEntry{name: "word/a.docx", content: nested}, testEntry{name: "word/b.docx", content: nested}))
	dst := filepath.Join(t.TempDir(), "copy")

	c := &chunkCleaner{logger: slog.New(slog.DiscardHandler), disk: byteBudget{left: int64(len(nested)) + 10}, scan: byteBudget{left: maxChunkBytes}}
	_, err := c.clean(context.Background(), src, dst, 0)
	if !errors.Is(err, errChunkBudget) {
		t.Errorf("clean = %v, want %v", err, errChunkBudget)
	}
	if left, err := os.ReadDir(filepath.Dir(dst)); err != nil || len(left) != 0 {
		t.Errorf("the folder holds %v, %v, want nothing", left, err)
	}
}

var (
	// tagRegexp matches what follows the "<" of a tag [cleanHTML] writes.
	tagRegexp = regexp.MustCompile(`^/?[a-z][a-z0-9:._-]*( [a-z][a-z0-9:._-]*(="[^"<>]*")?)*/?>`)
	// srcRegexp matches a src attribute of such a tag.
	srcRegexp = regexp.MustCompile(`^/?[^>]*? src="([^"]*)"`)
)

func FuzzCleanHTML(f *testing.F) {
	for _, seed := range []string{localPicture, "<html><p>a</p>", string(utf16Of(localPicture)), `<img/src=file:/a>`, `<a b='"><img src=file:/a>'>`, `<<!---->img src=file:/a>`, `<img 1src=file:/a>`, `<style></head><img src=file:/a>`} {
		f.Add([]byte(seed))
	}
	f.Fuzz(func(t *testing.T, page []byte) {
		var out bytes.Buffer
		if err := cleanHTML(&out, bytes.NewReader(page)); err != nil {
			return
		}

		// Each "<" starts a tag, and no tag has a local picture for a reader
		// that starts the name of an attribute at any letter.
		content := strings.TrimPrefix(out.String(), emptyPage)
		for i, tag := range strings.Split(content, "<") {
			if i == 0 {
				continue
			}
			if !tagRegexp.MatchString(tag) {
				t.Fatalf("%q leaves the tag %q", page, tag)
			}
			for _, src := range srcRegexp.FindAllStringSubmatch(tag, -1) {
				if !isRemoteOrInline(html.UnescapeString(src[1])) {
					t.Fatalf("%q keeps %q", page, src[1])
				}
			}
		}
	})
}
