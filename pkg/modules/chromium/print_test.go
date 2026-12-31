package chromium

import (
	"bytes"
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

// livePDF converts a page with b and returns the PDF.
func livePDF(t *testing.T, b *chromiumBrowser, page string) []byte {
	t.Helper()

	options, url := livePage(t, page)

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	path := filepath.Join(t.TempDir(), "out.pdf")
	err := b.pdf(ctx, slog.New(slog.DiscardHandler), url, path, options, newNetworkAggregate())
	if err != nil {
		t.Fatalf("pdf: %v", err)
	}

	pdf, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read PDF: %v", err)
	}

	return pdf
}

// TestChromiumBrowser_live_genericFontFamilies checks the fonts a PDF draws the
// CSS generic families with. It needs those of the Gotenberg image.
func TestChromiumBrowser_live_genericFontFamilies(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("the fonts of the generic families are those of Linux")
	}

	b := startLiveBrowser(t, browserArguments{})

	for _, tc := range []struct {
		page string
		font string
	}{
		{page: `<pre>code</pre>`, font: "DejaVuSansMono"},
		{page: `<p style="font-family: serif">text</p>`, font: "LiberationSerif"},
		{page: `<p style="font-family: sans-serif">text</p>`, font: "LiberationSans"},
		{page: `<p lang="ja" style="font-family: serif">&#26085;&#26412;</p>`, font: "NotoSerifCJK"},
		{page: `<p lang="ja" style="font-family: sans-serif">&#26085;&#26412;</p>`, font: "NotoSansCJK"},
	} {
		t.Run(tc.font, func(t *testing.T) {
			pdf := livePDF(t, b, tc.page)
			if !bytes.Contains(pdf, []byte("+"+tc.font)) {
				t.Errorf("expected %s in the PDF of %s", tc.font, tc.page)
			}
		})
	}
}
