package api

import (
	"bytes"
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// scanBullets returns the page with the edits of a [bulletScanner] that reads
// it in parts of size bytes.
func scanBullets(page []byte, size int) []byte {
	s := newBulletScanner(page[:min(len(page), chunkHeaderBytes)])
	for offset := 0; offset < len(page); offset += size {
		s.scan(page[offset:min(offset+size, len(page))], int64(offset))
	}
	s.finish()

	out := bytes.Clone(page)
	for _, at := range s.edits {
		out[at] = ignoredLetter
	}

	return out
}

func TestBulletScanner(t *testing.T) {
	const (
		file    = `"file:///etc/a.png"`
		iso2022 = `<meta charset="iso-2022-jp">`
	)

	for _, tc := range []struct {
		name, page, expect string
	}{
		{name: "lists", page: `<ul src=` + file + `><ol start=3 src=` + file + `><dir src=` + file + `><menu src=` + file + `>`, expect: `<ul srx=` + file + `><ol start=3 srx=` + file + `><dir srx=` + file + `><menu srx=` + file + `>`},
		{name: "upper case", page: `<UL SRC=` + file + `>`, expect: `<UL SRx=` + file + `>`},
		{name: "path", page: `<ul src=/etc/a.png>`, expect: `<ul srx=/etc/a.png>`},
		{name: "folder above", page: `<ul src="../a.png">`, expect: `<ul srx="../a.png">`},
		{name: "folder below, then above", page: `<ul src="a/../../a.png">`, expect: `<ul srx="a/../../a.png">`},
		{name: "escaped dots", page: `<ul src="%2E%2e/a.png">`, expect: `<ul srx="%2E%2e/a.png">`},
		{name: "backslashes", page: `<ul src="\etc\a.png">`, expect: `<ul srx="\etc\a.png">`},
		{name: "other scheme", page: `<ul src="vnd.sun.star.zip://a">`, expect: `<ul srx="vnd.sun.star.zip://a">`},
		{name: "references in the value", page: `<ul src="&#102;ile&#x3a;///etc/a.png">`, expect: `<ul srx="&#102;ile&#x3a;///etc/a.png">`},
		{name: "line break in the value", page: "<ul src=\"\n/etc/a.png\">", expect: "<ul srx=\"\n/etc/a.png\">"},
		{name: "white space before the scheme", page: `<ul src=" http://a/../../a.png">`, expect: `<ul srx=" http://a/../../a.png">`},
		{name: "cut reference before the scheme", page: `<ul src="&#http://a/../../a.png"><ul src="&#1;http://a">`, expect: `<ul srx="&#http://a/../../a.png"><ul srx="&#1;http://a">`},
		{name: "line break as a reference", page: `<ul src=&#10;/etc/a.png>`, expect: `<ul srx=&#10;/etc/a.png>`},
		{name: "control character in the value", page: "<ul src=\"\x01/etc/a.png\">", expect: "<ul srx=\"\x01/etc/a.png\">"},
		{name: "references in the name", page: `<ul s&#114;c=/a><ul &#115;&#114;&#99;=/a><ul s&#4294967410;c=/a>`, expect: `<ul s&#114;x=/a><ul &#115;&#114;&#99x=/a><ul s&#4294967410;x=/a>`},
		{name: "equals sign as a reference", page: `<ul src&#61;"/a" b>`, expect: `<ul srx&#61;"/a" b>`},
		{name: "control character in the name", page: "<ul s\x01rc=/a><ul src\x01=/a>", expect: "<ul s\x01rx=/a><ul srcx=/a>"},
		{name: "white space around the equals sign", page: "<ul src \n\t = \r /a>", expect: "<ul srx \n\t = \r /a>"},
		{name: "characters before the name", page: `<ul 1src=/a><ul "src=/a><ul =src=/a><ul/src=/a>`, expect: `<ul 1srx=/a><ul "srx=/a><ul =srx=/a><ul/srx=/a>`},
		{name: "two attributes", page: `<ul src="a.png" src="/a">`, expect: `<ul src="a.png" srx="/a">`},
		{name: "end of a tag in quotes", page: `<ul title = ">" src=/a>`, expect: `<ul title = ">" srx=/a>`},
		{name: "end of a tag in stray quotes", page: `<ul title=x">" src=/a>`, expect: `<ul title=x">" src=/a>`},
		{name: "quote in a comment", page: `<!-- <ul title=" --><ul title=">" src=/a>`, expect: `<!-- <ul title=" --><ul title=">" srx=/a>`},
		{name: "attribute in a value", page: `<ul title="src='" src=/a>`, expect: `<ul title="srx='" srx=/a>`},
		{name: "end of a tag in a cut character", page: "<ul \xe3> src=/a>", expect: "<ul \xe3> srx=/a>"},
		{name: "quote in a cut character", page: "<ul title=\"\xe3\" > \" src=/a>", expect: "<ul title=\"\xe3\" > \" srx=/a>"},
		{name: "escape sequence in the name", page: iso2022 + "<ul s\x1b(Brc=/a>", expect: iso2022 + "<ul s\x1b(Brxx/a>"},
		{name: "escape sequence in the tag", page: iso2022 + "<u\x1b(Bl src=/a>", expect: iso2022 + "<u\x1b(Bl srx=/a>"},
		{name: "end of a tag in shifted text", page: iso2022 + "<ul \x1b$B>>\x1b(B src=/a>", expect: iso2022 + "<ul \x1b$B>>\x1b(B srx=/a>"},
		{name: "plus sign in UTF-7", page: `<meta http-equiv=content-type content="text/html; charset&#61;UT&#70;_7"><ul s+rc=/a><u+l src=/a><ul src="+/a">`, expect: `<meta http-equiv=content-type content="text/html; charset&#61;UT&#70;_7"><ul s+rxx/a><u+l srx=/a><ul srx="+/a">`},
		{name: "local base", page: `<base href="file:///etc/"><ul src="a.png">`, expect: `<base href="file:///etc/"><ul srx="a.png">`},
		{name: "local base in references", page: `<base h&#114;ef="fil&#101;:///etc/"><ul src="a.png">`, expect: `<base h&#114;ef="fil&#101;:///etc/"><ul srx="a.png">`},
		{name: "UTF-16", page: string(utf16Of(`<ul title="㸾" src="/é">é`)), expect: string(utf16Of(`<ul title="㸾" srx="/é">é`))},
		{name: "cut tag", page: `<ul src="/a`, expect: `<ul srx="/a`},

		{name: "picture beside the page", page: `<ul src="a b.png"><ol src=./b/a.png>`},
		{name: "remote and inline pictures", page: `<ul src="https://a.b/c.png?src=/d&a+b=/c"><ul src="HTTP://a.b/c.png"><ul src="data:image/png;base64,AA+x=/A+x==" class="a:b"><ul src=data:,a+b=/>`},
		{name: "remote base", page: `<base href="https://a.b/"><ul src="a.png">`},
		{name: "other elements", page: `<img src="/a.png"><p title="a > b" src=/a>src=/a</p><video src="/a"></video><b>a<b src=/a></ul src=/a>`},
		{name: "text after a list", page: `<ul class="a+b"><li>src=/a a+b=/c</ul>`},
		{name: "plus sign", page: `<script>if(i<b+1)a+=":"</script><ul s+rc=/a title="C++"><li>a+b=c:/</ul>`},
		{name: "control characters", page: "<ul title=\x00\x1b\x0e>src=/a</ul>"},
		{name: "other attributes", page: `<ul srcset="/a" class="C++" id="a:b" style="background:url(/a)"><menu type=toolbar>`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			expect := tc.expect
			if expect == "" {
				expect = tc.page
			}
			for _, size := range []int{len(tc.page), 1, 7} {
				if got := string(scanBullets([]byte(tc.page), size)); got != expect {
					t.Errorf("in parts of %d bytes = %q, want %q", size, got, expect)
				}
			}
		})
	}
}

// An inline picture larger than what the scanner keeps of a URL stays.
func TestBulletScanner_LongValue(t *testing.T) {
	long := strings.Repeat("A+x=", maxBulletBytes)
	for _, tc := range []struct{ page, expect string }{
		{page: `<ul src="data:image/png;base64,` + long + `" class="a:b">`, expect: `<ul src="data:image/png;base64,` + long + `" class="a:b">`},
		{page: `<ul src="` + strings.Repeat("a", maxBulletBytes) + `/../../a">`, expect: `<ul srx="` + strings.Repeat("a", maxBulletBytes) + `/../../a">`},
	} {
		if got := string(scanBullets([]byte(tc.page), 64<<10)); got != tc.expect {
			t.Errorf("%.40q becomes %.40q, want %.40q", tc.page, got, tc.expect)
		}
	}
}

func TestWithoutLocalPictures_Page(t *testing.T) {
	filler := strings.Repeat("<p>é</p>\n", 20_000)

	for _, tc := range []struct {
		name, filename, content, expect string
	}{
		{name: "local bullet", filename: "page.html", content: "<html>" + filler + `<ul src="/etc/a.png"><!-- a -->` + filler, expect: "<html>" + filler + `<ul srx="/etc/a.png"><!-- a -->` + filler},
		{name: "attribute across two parts", filename: "page.html", content: "<html>" + strings.Repeat("a", 64<<10-len(`<html><ul src`)) + `<ul src="/a">`, expect: "<html>" + strings.Repeat("a", 64<<10-len(`<html><ul src`)) + `<ul srx="/a">`},
		{name: "page under another name", filename: "page.docx", content: `<!DOCTYPE html><ul src="/a">`, expect: `<!DOCTYPE html><ul srx="/a">`},
		{name: "ordinary page", filename: "page.html", content: "<html>" + filler + `<ul><li>a</ul>`},
		{name: "source shown as text", filename: "page.TXT", content: `<html><ul src="/a">`},
		{name: "no page", filename: "page.html", content: `a <ul src="/a">`},
		{name: "empty", filename: "page.html"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			src := filepath.Join(dir, tc.filename)
			for path, content := range map[string]string{src: tc.content, filepath.Join(dir, "bullet.png"): "a picture"} {
				if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
					t.Fatal(err)
				}
			}

			logger := slog.New(slog.DiscardHandler)
			dst, err := withoutLocalPictures(context.Background(), logger, src)
			if err != nil {
				t.Fatal(err)
			}
			if got := string(readPackage(t, src)); got != tc.content {
				t.Error("the upload changed")
			}
			if tc.expect == "" {
				if dst != src {
					t.Errorf("withoutLocalPictures = %q, want the page", dst)
				}
				return
			}

			if filepath.Base(dst) != tc.filename || dst == src {
				t.Fatalf("withoutLocalPictures = %q, want a copy with the name of the page", dst)
			}
			if got := string(readPackage(t, dst)); got != tc.expect {
				t.Error("the copy differs from the page by more than the attribute")
			}
			if got := string(readPackage(t, filepath.Join(filepath.Dir(dst), "bullet.png"))); got != "a picture" {
				t.Errorf("the picture beside the copy is %q", got)
			}

			removeCopy(context.Background(), logger, src, dst)
			left, err := os.ReadDir(dir)
			if err != nil || len(left) != 2 {
				t.Errorf("the folder holds %v, %v, want the page and its picture", left, err)
			}
		})
	}
}

// listPictures returns the src values of the tag that starts page, past its
// name, as HTMLParser::ScanText and GetOptions of LibreOffice read them in a
// single-byte encoding.
func listPictures(page string) []string {
	var tag []byte
	var quote byte
	equals, closed := false, false
	for i := 0; i < len(page) && !closed; i++ {
		c := page[i]
		switch {
		case c == '&' && strings.HasPrefix(page[i:], "&#"):
			equals = false
			i += len("&#")
			hex, base, code := false, uint32(10), uint32(0)
			if strings.HasPrefix(page[i:], "x") {
				hex, base = true, 16
				i++
			}
			start := i
			for ; i < len(page); i++ {
				digit, ok := digitOf(page[i], hex)
				if !ok {
					break
				}
				code = code*base + digit
			}
			// LibreOffice drops the character that is no digit.
			if i < len(page) && page[i] != ';' && (hex || i > start) {
				i--
			}
			switch {
			case code >= 0x7f, code < ' ' && code != '\t' && code != '\n' && code != '\r':
				code = '?'
			case code == '\\', code == '\'', code == '"', code == ' ':
				tag = append(tag, '\\')
			}
			tag = append(tag, byte(code))
		case c == '=':
			equals = equals || quote == 0
			tag = append(tag, c)
		case c == '\\':
			tag = append(tag, c, c)
		case c == '"', c == '\'':
			if equals {
				quote = c
			} else if quote == c {
				quote = 0
			}
			equals = false
			tag = append(tag, c)
		case c == '\f', c == '\v':
			tag = append(tag, ' ')
		case c == ' ', c == '\t', c == '\n', c == '\r':
			tag = append(tag, c)
		default:
			equals = false
			closed = c == '>' && quote == 0
			if !closed && c >= ' ' && c != 0x7f {
				tag = append(tag, c)
			}
		}
	}
	if !closed {
		return nil
	}

	space := func(c byte) bool { return c == ' ' || '\t' <= c && c <= '\r' }
	var values []string
	for i := 0; i < len(tag); {
		if !isASCIILetter(tag[i]) {
			i++
			continue
		}
		start := i
		for i < len(tag) && tag[i] != '=' && !space(tag[i]) {
			i++
		}
		name := strings.ToLower(string(tag[start:i]))
		for i < len(tag) && space(tag[i]) {
			i++
		}
		if i == len(tag) || tag[i] != '=' {
			continue
		}
		for i++; i < len(tag) && space(tag[i]); i++ {
		}
		if i == len(tag) {
			break
		}

		var end byte
		if tag[i] == '"' || tag[i] == '\'' {
			end = tag[i]
			i++
		}
		var value []byte
		for ; i < len(tag); i++ {
			c := tag[i]
			if c == '\\' && i+1 < len(tag) {
				i++
				value = append(value, tag[i])
				continue
			}
			if end != 0 && c == end || end == 0 && space(c) {
				break
			}
			if c != '\r' && c != '\n' {
				value = append(value, c)
			}
		}
		i++
		if name == "src" {
			values = append(values, string(value))
		}
	}

	return values
}

func FuzzBulletScanner(f *testing.F) {
	for _, seed := range []string{
		`<ul src=/a>`, `<ul title=">" src="/a">`, `<ul s&#114;c&#61;'/a'>`, `<!-- <ul title=" --> <ul title=">" src=/a>`,
		`<ul title="src='data:" src="/a">`, `<ul src="data:,a+b=" src=/a>`, "<ul \"src\x01 = \n&#47;a>", `<ul src=a src="b" title='src=/c'>`,
	} {
		f.Add([]byte(seed))
	}
	f.Fuzz(func(t *testing.T, page []byte) {
		// [listPictures] knows no other encoding: see [TestBulletScanner].
		if bytes.HasPrefix(page, []byte{0xff, 0xfe}) || bytes.HasPrefix(page, []byte{0xfe, 0xff}) {
			return
		}

		got := scanBullets(page, 5)
		text := string(got)
		for _, name := range []string{"ul", "ol", "dir", "menu"} {
			for i := range text {
				if len(text) < i+1+len(name) || text[i] != '<' || !strings.EqualFold(text[i+1:i+1+len(name)], name) {
					continue
				}
				for _, value := range listPictures(text[i+1+len(name):]) {
					value = strings.ToLower(value)
					if !isRemoteOrInline(value) && !isBeside(value) {
						t.Fatalf("%q becomes %q, which names %q", page, got, value)
					}
				}
			}
		}
	})
}

// The reading of the tags in [FuzzBulletScanner] finds what it must refuse.
func TestListPictures(t *testing.T) {
	for page, expect := range map[string][]string{
		` src=/a>`:                       {"/a"},
		` title=">" s&#114;c&#61;"/a" >`: {"/a"},
		` title=x">" src=/a>`:            nil,
		` "src = '/a b' SRC=c`:           nil,
		` "src = '/a b' SRC=c>`:          {"/a b", "c"},
	} {
		if got := listPictures(page); !slices.Equal(got, expect) {
			t.Errorf("listPictures(%q) = %q, want %q", page, got, expect)
		}
	}
}
