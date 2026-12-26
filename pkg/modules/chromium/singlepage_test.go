package chromium

import (
	"context"
	"fmt"
	"log/slog"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	litho "github.com/gotenberg/litho/pkg/pdf"
)

func TestMediaBox(t *testing.T) {
	for _, tc := range []struct {
		scenario      string
		content       string
		width, height float64
		ok            bool
	}{
		{scenario: "Letter", content: "/MediaBox [0 0 612 792]", width: 8.5, height: 11, ok: true},
		{scenario: "fractions", content: "<<\n/MediaBox [0 0 639.12 818.88]\n>>", width: 8.8767, height: 11.3733, ok: true},
		{scenario: "none", content: "%PDF-1.4"},
		{scenario: "not a number", content: "/MediaBox [0 0 1.2.3 792]"},
	} {
		t.Run(tc.scenario, func(t *testing.T) {
			width, height, ok := mediaBox([]byte(tc.content))
			if ok != tc.ok {
				t.Fatalf("ok = %t, want %t", ok, tc.ok)
			}
			if ok && (math.Abs(width-tc.width) > 0.001 || math.Abs(height-tc.height) > 0.001) {
				t.Errorf("size = %gx%g, want %gx%g", width, height, tc.width, tc.height)
			}
		})
	}
}

// words returns n words the PDF is searched for: w0, w1 and so on.
func words(n int, before, after string) string {
	var b strings.Builder
	for i := range n {
		fmt.Fprintf(&b, "%sw%d%s ", before, i, after)
	}

	return b.String()
}

// TestChromiumBrowser_live_singlePage checks that singlePage prints everything
// on one page.
func TestChromiumBrowser_live_singlePage(t *testing.T) {
	const style = `<!doctype html><title>t</title><style>body { font: 16px/24px sans-serif }</style>`

	b := startLiveBrowser(t, browserArguments{})
	withoutJavaScript := startLiveBrowser(t, browserArguments{disableJavaScript: true})
	logger := slog.New(slog.DiscardHandler)

	for _, tc := range []struct {
		scenario string
		page     string
		words    int
		options  func(options *PdfOptions)
		// width and height are the size of the page, in points, when it is set.
		width, height float64
		// pages is how many pages the document takes, 1 if not set.
		pages             int
		disableJavaScript bool
	}{
		{scenario: "short", page: words(3, "", ""), words: 3, width: 612},
		{scenario: "text", page: words(3000, "", ""), words: 3000, width: 612},
		{scenario: "text without JavaScript", page: words(3000, "", ""), words: 3000, width: 612, disableJavaScript: true},
		{
			scenario: "narrow paper", page: words(1000, "", ""), words: 1000, width: 144,
			options: func(o *PdfOptions) { o.PaperWidth = 2 },
		},
		{
			scenario: "wide margins", page: words(1000, "", ""), words: 1000, width: 612,
			options: func(o *PdfOptions) { o.MarginLeft, o.MarginRight = 3, 3 },
		},
		{
			scenario: "scaled down", page: words(3000, "", ""), words: 3000, width: 612,
			options: func(o *PdfOptions) { o.Scale = 0.3 },
		},
		{
			scenario: "scaled up", page: words(3000, "", ""), words: 3000, width: 612,
			options: func(o *PdfOptions) { o.Scale = 2 },
		},
		{
			scenario: "print stylesheet", words: 401, width: 612,
			page: `<style>.p { display: none } @media print { body { font-size: 30px; line-height: 50px } .p { display: block } }</style>` + words(400, "", "") + `<p class="p">w400</p>`,
		},
		{
			scenario: "page breaks", words: 13, width: 612,
			page: `<style>p { page-break-after: always !important } #b::before { content: "w10"; display: block; break-after: page }</style>` +
				words(10, "<p>", "</p>") + `<div id="b">w11</div><div style="break-before: page !important">w12</div>`,
		},
		{
			scenario: "page breaks in a shadow tree", words: 5, width: 612,
			page: `<div id="host"></div><script>host.attachShadow({ mode: "open" }).innerHTML = "<style>p { break-after: page }</style>` + words(5, "<p>", "</p>") + `"</script>`,
		},
		{
			scenario: "named pages", words: 2, width: 612,
			page: `<style>.a { page: a } @page a { margin: 2in }</style><div class="a">w0</div><div>w1</div>`,
		},
		{
			scenario: "margins of the stylesheet", page: `<style>@page { margin: 3in }</style>` + words(500, "", ""), words: 500, width: 612,
		},
		{
			scenario: "margins of the stylesheet that grow with the page", words: 1000, width: 612,
			page: `<style>@page { margin: 10% 2cm }</style>` + words(1000, "", ""),
		},
		{
			scenario: "ignored size of the stylesheet", page: `<style>@page { size: A5 }</style>` + words(1000, "", ""), words: 1000, width: 612,
		},
		{
			scenario: "size of the stylesheet, long", page: `<style>@page { size: A5 !important }</style>` + words(1000, "", ""), words: 1000, width: 420,
			options: func(o *PdfOptions) { o.PreferCssPageSize = true },
		},
		{
			scenario: "size of the stylesheet, short", page: `<style>@page { size: A5 }</style>` + words(3, "", ""), words: 3, width: 420, height: 595,
			options: func(o *PdfOptions) { o.PreferCssPageSize = true },
		},
		{
			scenario: "size of the stylesheet that is the one of the paper", page: `<style>@page { size: Letter }</style>` + words(3, "", ""), words: 3, width: 612, height: 792,
			options: func(o *PdfOptions) { o.PreferCssPageSize = true },
		},
		{
			scenario: "orientation of the stylesheet", page: `<style>@page { size: landscape }</style>` + words(3000, "", ""), words: 3000, width: 792,
		},
		{
			scenario: "landscape, wide", page: `<div style="width: 1500px">` + words(1000, "", "") + `</div>`, words: 1000,
			options: func(o *PdfOptions) { o.Landscape = true },
		},
		{
			scenario: "landscape, scaled up", page: `<div style="width: 1500px">` + words(1000, "", "") + `</div>`, words: 1000,
			options: func(o *PdfOptions) { o.Landscape, o.Scale = true, 2 },
		},
		{scenario: "wider than the paper", page: `<div style="width: 1000px">` + words(1000, "", "") + `</div>`, words: 1000, width: 612},
		{
			scenario: "cover as tall as the viewport", words: 51, width: 612,
			page: `<style>.c { height: 100vh; padding: 10vh 0 }</style>` + words(50, "<p>", "</p>") + `<div class="c">cover</div><div class="c">w50</div>`,
		},
		{
			scenario: "text under the viewport", words: 2, width: 612,
			page: `<p>w0</p><div style="height: 800px"></div><div style="position: absolute; top: 100vh">w1</div>`,
		},
		{
			scenario: "text added as it prints", words: 60, width: 612,
			page: `<div id="d"></div><script>addEventListener("beforeprint", () => { d.innerHTML = "` + words(60, "<p>", "</p>") + `" })</script>`,
		},
		{
			scenario: "taller than the tallest page", words: 2, width: 612, height: 65534, pages: 2,
			page: `<p>w0</p><div style="height: 100000px"></div><p>w1</p>`,
		},
		{
			scenario: "page that breaks the functions of the browser", words: 1000, width: 612,
			page: `<style>@page { margin: 2in }</style>` + words(1000, "", "") + `<script>
				const fail = () => { throw new Error("broken") };
				Document.prototype.createTreeWalker = Element.prototype.querySelectorAll = Document.prototype.querySelectorAll = fail;
				Array.from = window.getComputedStyle = window.requestAnimationFrame = fail;
			</script>`,
		},
		{
			scenario: "security policy", words: 1000, width: 612,
			page: `<meta http-equiv="Content-Security-Policy" content="style-src 'none'">` + words(1000, "", ""),
		},
	} {
		t.Run(tc.scenario, func(t *testing.T) {
			options, url := livePage(t, style+tc.page)
			options.SinglePage = true
			if tc.options != nil {
				tc.options(&options)
			}

			browser := b
			if tc.disableJavaScript {
				browser = withoutJavaScript
			}

			split := false
			options.OnWarning = func(code string) { split = split || code == WarningSinglePageSplit }

			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()

			dirPath := t.TempDir()
			outputPath := filepath.Join(dirPath, "out.pdf")
			err := browser.pdf(ctx, logger, url, outputPath, options, newNetworkAggregate())
			if err != nil {
				t.Fatalf("pdf: %v", err)
			}

			entries, err := os.ReadDir(dirPath)
			if err != nil || len(entries) != 1 {
				t.Errorf("expected the PDF alone, got %v, %v", entries, err)
			}

			r, err := litho.OpenFile(ctx, outputPath)
			if err != nil {
				t.Fatalf("open: %v", err)
			}
			defer func() { _ = r.Close() }()

			pages, err := r.PageCount(ctx)
			if err != nil || pages != max(tc.pages, 1) {
				t.Fatalf("got %d pages, %v, want %d", pages, err, max(tc.pages, 1))
			}
			if split != (pages > 1) {
				t.Errorf("warned that the page is split = %t for %d page(s)", split, pages)
			}
			found := make(map[string]bool)
			for i := range pages {
				text, err := r.ExtractText(ctx, i+1)
				if err != nil {
					t.Fatalf("extract text: %v", err)
				}
				for word := range strings.FieldsSeq(text) {
					found[word] = true
				}
			}
			for i := range tc.words {
				if !found[fmt.Sprintf("w%d", i)] {
					t.Fatalf("w%d is not in the PDF", i)
				}
			}

			content, err := os.ReadFile(outputPath)
			if err != nil {
				t.Fatalf("read: %v", err)
			}
			if strings.Contains(string(content), pageAreaURI) {
				t.Error("the PDF holds the link that measures the page")
			}
			width, height, _ := mediaBox(content)
			if tc.width != 0 && math.Abs(width*pointsPerInch-tc.width) > 1 {
				t.Errorf("width = %g points, want %g", width*pointsPerInch, tc.width)
			}
			if tc.height != 0 && math.Abs(height*pointsPerInch-tc.height) > 1 {
				t.Errorf("height = %g points, want %g", height*pointsPerInch, tc.height)
			}
		})
	}
}
