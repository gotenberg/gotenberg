package convert

import (
	"math"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	litho "github.com/gotenberg/litho/pkg/pdf"

	"github.com/gotenberg/gotenberg/v9/pkg/modules/api"
)

// bandLines returns, for each page of a PDF, what its footer says, "" for
// none, and how far from the bottom of the page its first word is.
func bandLines(t *testing.T, path string) (footers []string, first []float64) {
	t.Helper()

	r, err := litho.OpenFile(t.Context(), path)
	if err != nil {
		t.Fatalf("open output: %v", err)
	}
	defer func() { _ = r.Close() }()

	pages, err := r.PageCount(t.Context())
	if err != nil {
		t.Fatalf("count pages: %v", err)
	}
	for page := 1; page <= pages; page++ {
		elements, err := r.ExtractTextElements(t.Context(), page)
		if err != nil {
			t.Fatalf("extract text: %v", err)
		}

		var footer strings.Builder
		top := 0.0
		for _, e := range elements {
			if e.Y < 72 {
				footer.WriteString(e.Text)
			} else {
				top = max(top, e.Y)
			}
		}
		footers = append(footers, strings.ReplaceAll(footer.String(), " ", ""))
		first = append(first, top)
	}

	return footers, first
}

// TestHTMLRoute_FooterPages checks which pages show a footer, what it says
// once the first page has another number, and that a page without it keeps its
// text where it was.
func TestHTMLRoute_FooterPages(t *testing.T) {
	mod := provision(t)
	files := map[string]string{
		"index.html":  filepath.Join(t.TempDir(), "index.html"),
		"footer.html": filepath.Join(t.TempDir(), "footer.html"),
	}
	for name, content := range map[string]string{
		"index.html":  `<!doctype html><title>x</title><style>p + p { break-before: page }</style><p>one</p><p>two</p><p>three</p>`,
		"footer.html": `<p>p<span class="pageNumber"></span>/<span class="totalPages"></span></p>`,
	} {
		err := os.WriteFile(files[name], []byte(content), 0o600)
		if err != nil {
			t.Fatalf("write fixture: %v", err)
		}
	}

	convert := func(values map[string]string) ([]string, []float64) {
		values["marginBottom"] = "1"
		ctx, err := requestFiles(t, mod, "/forms/convert/html", values, files)
		if err != nil {
			t.Fatalf("convert: %v", err)
		}

		return bandLines(t, ctx.OutputPaths()[0])
	}

	_, own := convert(map[string]string{})
	for _, tc := range []struct {
		name   string
		values map[string]string
		want   string
	}{
		{"every page", map[string]string{}, "p1/3 p2/3 p3/3"},
		{"all", map[string]string{"pages": "all", "footerPages": "All"}, "p1/3 p2/3 p3/3"},
		{"all but the first", map[string]string{"footerPages": "!1"}, "- p2/3 p3/3"},
		{"last", map[string]string{"footerPages": "last"}, "- - p3/3"},
		{"past the last one", map[string]string{"footerPages": "7-"}, "- - -"},
		{"from 11", map[string]string{"firstPageNumber": "11"}, "p11/13 p12/13 p13/13"},
		{"from 0", map[string]string{"firstPageNumber": "0", "footerPages": "2-"}, "- p1/2 p2/2"},
		{"from 1", map[string]string{"firstPageNumber": "1"}, "p1/3 p2/3 p3/3"},
		{"the pages sent, counted before", map[string]string{"pages": "2-3", "footerPages": "2"}, "p2/3 -"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			footers, first := convert(tc.values)
			for i, f := range footers {
				if f == "" {
					footers[i] = "-"
				}
			}
			if got := strings.Join(footers, " "); got != tc.want {
				t.Errorf("footers = %q, want %q", got, tc.want)
			}
			for i := range first {
				if len(first) == len(own) && math.Abs(first[i]-own[i]) > 0.001 {
					t.Errorf("the text of page %d moved from %.2f to %.2f", i+1, own[i], first[i])
				}
			}
		})
	}
}

// TestHTMLRoute_TallHeader checks the text starts under a header taller than
// its margin, on the pages that show it alone, and stays where it is under one
// that fits, whatever it reads of the height of its margin.
func TestHTMLRoute_TallHeader(t *testing.T) {
	mod := provision(t)
	files := map[string]string{
		"index.html":  filepath.Join(t.TempDir(), "index.html"),
		"header.html": filepath.Join(t.TempDir(), "header.html"),
	}
	write := func(name, content string) {
		err := os.WriteFile(files[name], []byte(content), 0o600)
		if err != nil {
			t.Fatalf("write fixture: %v", err)
		}
	}
	write("index.html", `<!doctype html><title>x</title><style>p + p { break-before: page }</style><p>one</p><p>two</p>`)

	convert := func(header string, values map[string]string) ([]float64, error) {
		write("header.html", header)
		values["marginTop"] = "1"
		ctx, err := requestFiles(t, mod, "/forms/convert/html", values, files)
		if err != nil {
			return nil, err
		}
		_, first := bandLines(t, ctx.OutputPaths()[0])

		return first, nil
	}

	// The header holds no text: the first text of a page is the document's.
	own, err := convert(`<div></div>`, map[string]string{})
	if err != nil {
		t.Fatalf("convert: %v", err)
	}
	for _, tc := range []struct {
		name, header string
		values       map[string]string
		// down is how far the text of each page moves down, in points.
		down []float64
	}{
		{"fits", `<div style="height: 57pt"></div>`, map[string]string{}, []float64{0, 0}},
		{"as tall as its margin", `<div style="height: 100%"></div>`, map[string]string{}, []float64{0, 0}},
		{"a mark over the page", `<div style="position: absolute; top: 0; height: 9in"></div>`, map[string]string{}, []float64{0, 0}},
		{"taller", `<div style="height: 100pt"></div>`, map[string]string{}, []float64{43, 43}},
		{"taller, on one page", `<div style="height: 100pt"></div>`, map[string]string{"headerPages": "2"}, []float64{0, 43}},
		{"taller, one page sent", `<div style="height: 100pt"></div>`, map[string]string{"pages": "2"}, []float64{43}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			first, err := convert(tc.header, tc.values)
			if err != nil {
				t.Fatalf("convert: %v", err)
			}
			if len(first) != len(tc.down) {
				t.Fatalf("%d pages, want %d", len(first), len(tc.down))
			}
			for i, down := range tc.down {
				if got := own[i] - first[i]; math.Abs(got-down) > 0.02 {
					t.Errorf("the text of page %d moved %.2f points down, want %g", i+1, got, down)
				}
			}
		})
	}

	_, err = convert(`<div style="height: 12in"></div>`, map[string]string{})
	status, message := api.ParseError(err)
	if want := "the header and the footer leave no room for the document"; status != http.StatusBadRequest || !strings.Contains(message, want) {
		t.Errorf("a header taller than the page: %d %q, want 400 and %q", status, message, want)
	}
}

func TestHTMLRoute_BadBandPages(t *testing.T) {
	mod := provision(t)

	for _, tc := range []struct {
		name, field, value, file, want string
	}{
		{"not pages", "headerPages", "first", "header.html", `form field 'headerPages' is invalid (got 'first', want pages, such as "1", "2-", "1-3,5", "odd", "last" or "!1")`},
		{"page 0", "footerPages", "0", "footer.html", `form field 'footerPages' is invalid (got '0', want pages`},
		{"no header", "headerPages", "1", "", `form field 'headerPages' has no effect without a 'header.html' file`},
		{"all without a header", "headerPages", "all", "", `form field 'headerPages' has no effect without a 'header.html' file`},
		{"no footer", "footerPages", "1", "header.html", `form field 'footerPages' has no effect without a 'footer.html' file`},
		{"negative number", "firstPageNumber", "-1", "", `form field 'firstPageNumber' is invalid (got '-1', want 0 or more)`},
		{"huge number", "firstPageNumber", "1073741825", "", `form field 'firstPageNumber' is invalid (got '1073741825', want 1073741824 or less)`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			names := []string{"page-1-html/index.html"}
			if tc.file != "" {
				names = append(names, "header-footer-html/"+tc.file)
			}
			_, err := request(t, mod, "/forms/convert/html", map[string]string{tc.field: tc.value}, names...)
			wantStatus(t, err, http.StatusBadRequest, tc.want)
		})
	}
}
