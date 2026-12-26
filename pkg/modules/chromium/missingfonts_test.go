package chromium

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gotenberg/gotenberg/v9/pkg/modules/api"
)

// TestChromiumBrowser_live_missingFonts checks which fonts fail a conversion
// that asks for none to be missing.
func TestChromiumBrowser_live_missingFonts(t *testing.T) {
	b := startLiveBrowser(t, browserArguments{})

	font, err := os.ReadFile("../../../build/fonts/comic-relief/ComicRelief-Regular.ttf")
	if err != nil {
		t.Fatalf("read font: %v", err)
	}

	for _, tc := range []struct {
		scenario string
		page     string
		want     string
	}{
		{scenario: "generic", page: `<p style="font-family: sans-serif">x</p>`},
		{scenario: "missing", page: `<p style="font-family: Missing One">x</p>`, want: "Missing One"},
		{scenario: "several", page: `<p style="font-family: 'B, C'">x</p><p style="font-family: A, D">x</p>`, want: "A, B, C"},
		{scenario: "replaced by a generic one", page: `<p style="font-family: Missing One, serif">x</p>`, want: "Missing One"},
		{scenario: "replaced by a named one", page: `<style>@font-face { font-family: Web; src: url(web.ttf) }</style><p style="font-family: Missing One, Web, serif">x</p>`},
		{scenario: "after a generic one", page: `<p style="font-family: system-ui, Missing One">x</p>`},
		{scenario: "after the one of another system", page: `<p style="font-family: -apple-system, Missing One, sans-serif">x</p>`, want: "Missing One"},
		{scenario: "not drawn", page: `<p style="font-family: Missing One; display: none">x</p>`},
		{scenario: "used by no text", page: `<div style="font-family: Missing One"><p style="font-family: serif">x</p></div>`},
		{scenario: "in print alone", page: `<style>@media print { p { font-family: Missing One } }</style><p>x</p>`, want: "Missing One"},
		{scenario: "in a shadow tree", page: `<div id="host"></div><script>host.attachShadow({ mode: "open" }).innerHTML = "<p style='font-family: Missing One'>x</p>"</script>`, want: "Missing One"},
		{scenario: "loaded in vain", page: `<style>@font-face { font-family: Web; src: url(missing.woff2) }</style><p style="font-family: Web">x</p>`, want: "Web"},
		{scenario: "loaded for print alone", page: `<style>@font-face { font-family: Web; src: url(web.ttf) } @media print { p { font-family: Web } }</style><p>x</p>`},
	} {
		t.Run(tc.scenario, func(t *testing.T) {
			options, url := livePage(t, "<!doctype html>"+tc.page)
			err := os.WriteFile(filepath.Join(options.AllowedFilePrefixes[0], "web.ttf"), font, 0o600)
			if err != nil {
				t.Fatalf("write font: %v", err)
			}
			options.FailOnMissingFonts = true

			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()

			err = b.pdf(ctx, slog.New(slog.DiscardHandler), url, filepath.Join(t.TempDir(), "out.pdf"), options, newNetworkAggregate())

			var missing *missingFontsError
			got := ""
			if errors.As(err, &missing) {
				got = strings.Join(missing.fonts, ", ")
			} else if err != nil {
				t.Fatalf("pdf: %v", err)
			}
			if got != tc.want {
				t.Errorf("missing fonts = %q, want %q", got, tc.want)
			}
		})
	}
}

// TestChromiumBrowser_live_missingFontsWarning checks that the search for
// missing fonts nobody asked for warns, stops at its bounds, and fails nothing.
func TestChromiumBrowser_live_missingFontsWarning(t *testing.T) {
	b := startLiveBrowser(t, browserArguments{})

	const missing = `<p style="font-family: Missing One">x</p>`

	for _, tc := range []struct {
		scenario string
		page     string
		want     string
	}{
		{scenario: "none", page: `<p>x</p>`},
		{scenario: "missing", page: missing, want: api.WarningMissingFonts},
		{scenario: "in print alone", page: `<style>@media print { p { font-family: Missing One } }</style><p>x</p>`, want: api.WarningMissingFonts},
		{scenario: "at the start of a page past the bounds", page: missing + strings.Repeat("<i>x</i>", missingFontsMaxNodes), want: api.WarningMissingFonts},
		{scenario: "past the bounds", page: strings.Repeat("<i>x</i>", missingFontsMaxNodes) + missing},
		{scenario: "page that stops answering", page: missing + `<script>addEventListener("afterprint", () => { const end = Date.now() + 3000; while (Date.now() < end) {} })</script>`},
		{scenario: "page that breaks the functions of the browser", page: missing + `<script>window.getComputedStyle = Map.prototype.get = CanvasRenderingContext2D.prototype.measureText = () => { throw new Error("broken") }</script>`, want: api.WarningMissingFonts},
	} {
		t.Run(tc.scenario, func(t *testing.T) {
			options, url := livePage(t, "<!doctype html>"+tc.page)
			var got []string
			options.OnWarning = func(code string) { got = append(got, code) }

			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()

			err := b.pdf(ctx, slog.New(slog.DiscardHandler), url, filepath.Join(t.TempDir(), "out.pdf"), options, newNetworkAggregate())
			if err != nil {
				t.Fatalf("pdf: %v", err)
			}
			if strings.Join(got, ", ") != tc.want {
				t.Errorf("warnings = %q, want %q", got, tc.want)
			}
		})
	}
}
