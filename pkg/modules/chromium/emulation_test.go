package chromium

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	litho "github.com/gotenberg/litho/pkg/pdf"
)

// TestChromiumBrowser_live_emulation checks that conversions running together
// each get their own time zone, locale and device scale factor, iframes
// included, whether they share a browser context or not.
func TestChromiumBrowser_live_emulation(t *testing.T) {
	const script = `<p id="p"></p><script>
		const options = Intl.DateTimeFormat().resolvedOptions();
		p.textContent = [options.timeZone, options.locale, navigator.language].join(" ");
		const ratio = devicePixelRatio, dark = matchMedia("(prefers-color-scheme: dark)").matches;
	</script>`

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte(script + `<script>p.textContent = "frame " + p.textContent</script>`))
	}))
	t.Cleanup(server.Close)
	page := script + `<script>p.textContent += " " + ratio + " " + dark</script><iframe src="` + server.URL + `" width="700"></iframe>`

	for _, shared := range []bool{false, true} {
		b := startLiveBrowser(t, browserArguments{sharedBrowserContext: shared})

		t.Run(fmt.Sprintf("shared browser context %t", shared), func(t *testing.T) {
			for i := range 24 {
				timezone := []string{"Asia/Tokyo", "Europe/Paris", "", "America/New_York"}[i%4]
				locale := []string{"de-DE", "", "", "ja-JP"}[i%4]
				scale := []float64{2, 3, 0, 1.5}[i%4]

				t.Run(fmt.Sprint(i), func(t *testing.T) {
					t.Parallel()

					options, url := livePage(t, page)
					options.Timezone, options.Locale, options.DeviceScaleFactor = timezone, locale, scale
					if scale != 0 {
						options.EmulatedMediaFeatures = []EmulatedMediaFeature{{Name: "prefers-color-scheme", Value: "dark"}}
					}

					ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
					defer cancel()

					outputPath := filepath.Join(t.TempDir(), "out.pdf")
					err := b.pdf(ctx, slog.New(slog.DiscardHandler), url, outputPath, options, newNetworkAggregate())
					if err != nil {
						t.Fatalf("pdf: %v", err)
					}

					r, err := litho.OpenFile(ctx, outputPath)
					if err != nil {
						t.Fatalf("open: %v", err)
					}
					defer func() { _ = r.Close() }()
					text, err := r.ExtractText(ctx, 1)
					if err != nil {
						t.Fatalf("extract text: %v", err)
					}

					if timezone == "" {
						timezone = time.Local.String()
					}
					if locale == "" {
						locale = "en-US"
					}
					text = strings.Join(strings.Fields(text), " ")
					if timezone != "Local" && !strings.Contains(text, timezone) {
						t.Errorf("text = %q, want the time zone %q", text, timezone)
					}
					languages := locale + " " + locale
					if !strings.Contains(text, fmt.Sprintf("%s %g %t", languages, max(scale, 1), scale != 0)) {
						t.Errorf("text = %q, want the locale %q, the scale %g and dark = %t", text, locale, max(scale, 1), scale != 0)
					}
					if strings.Count(text, languages) != 2 {
						t.Errorf("text = %q, want the locale %q in the iframe too", text, locale)
					}
				})
			}
		})
	}
}
