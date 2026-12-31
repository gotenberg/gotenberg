package chromium

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/chromedp/cdproto"
	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/css"
	"github.com/chromedp/cdproto/dom"
	"github.com/chromedp/cdproto/emulation"
	"github.com/chromedp/cdproto/log"
	"github.com/chromedp/cdproto/network"
	"github.com/chromedp/cdproto/page"
	"github.com/chromedp/cdproto/runtime"
	"github.com/chromedp/cdproto/storage"
	"github.com/chromedp/chromedp"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"

	"github.com/gotenberg/gotenberg/v9/pkg/gotenberg"
	"github.com/gotenberg/gotenberg/v9/pkg/modules/api"
)

// resolvePdfOptions applies the cross-option constraints Chromium imposes
// before printing.
//
// Chromium derives the PDF document outline from the tagged-PDF structure
// tree, so [PdfOptions.GenerateDocumentOutline] produces no outline unless
// tagged PDF is also generated. Requesting an outline therefore implies
// tagged PDF. See https://github.com/gotenberg/gotenberg/issues/1579.
func resolvePdfOptions(options PdfOptions) PdfOptions {
	if options.GenerateDocumentOutline {
		options.GenerateTaggedPdf = true
	}

	return options
}

// pdfChunkSize is how much of a PDF Gotenberg asks Chromium for at a time. Each
// chunk costs a round trip, and crosses Gotenberg as one message.
const pdfChunkSize = 256 << 10

func printToPdfActionFunc(reqCtx context.Context, logger *slog.Logger, outputPath string, options PdfOptions, disableJavaScript bool) chromedp.ActionFunc {
	return func(ctx context.Context) error {
		if options.GenerateDocumentOutline && !options.GenerateTaggedPdf {
			logger.DebugContext(ctx, "document outline requested, enabling tagged PDF because Chromium derives the outline from the structure tree")
		}

		options = resolvePdfOptions(options)

		// ctx is the chromedp task context, derived from context.Background(),
		// so the span is started under reqCtx to keep print_to_pdf in the
		// conversion trace instead of orphaning it into a new one.
		_, span := gotenberg.Tracer().Start(reqCtx, "chromium.print_to_pdf",
			trace.WithSpanKind(trace.SpanKindClient),
			trace.WithAttributes(printToPdfAttrs(options)...),
		)
		defer span.End()

		var err error
		if options.SinglePage {
			logger.DebugContext(ctx, "single page PDF")

			err = printSinglePage(ctx, logger, outputPath, options, disableJavaScript)
		} else {
			err = printTo(ctx, logger, outputPath, printParams(options))
		}
		if err != nil {
			span.RecordError(err)
			span.SetStatus(codes.Error, err.Error())
		}

		return err
	}
}

// printParams returns the command that prints a page to PDF with options.
func printParams(options PdfOptions) *page.PrintToPDFParams {
	params := page.PrintToPDF().
		WithTransferMode(page.PrintToPDFTransferModeReturnAsStream).
		WithLandscape(options.Landscape).
		WithPrintBackground(options.PrintBackground).
		WithScale(options.Scale).
		WithPaperWidth(options.PaperWidth).
		WithPaperHeight(options.PaperHeight).
		WithMarginTop(options.MarginTop).
		WithMarginBottom(options.MarginBottom).
		WithMarginLeft(options.MarginLeft).
		WithMarginRight(options.MarginRight).
		WithPageRanges(options.PageRanges).
		WithPreferCSSPageSize(options.PreferCssPageSize).
		WithGenerateDocumentOutline(options.GenerateDocumentOutline).
		// See https://github.com/gotenberg/gotenberg/issues/1210.
		WithGenerateTaggedPDF(options.GenerateTaggedPdf).
		WithDisplayHeaderFooter(false)

	hasCustomHeaderFooter := options.HeaderTemplate != DefaultPdfOptions().HeaderTemplate ||
		options.FooterTemplate != DefaultPdfOptions().FooterTemplate
	if hasCustomHeaderFooter {
		params = params.
			WithDisplayHeaderFooter(true).
			WithHeaderTemplate(options.HeaderTemplate).
			WithFooterTemplate(options.FooterTemplate)
	}

	return params
}

// templateLoads matches what loads a style sheet, a font or a link in a header
// or footer template. Chromium draws the templates in a frame that cannot load:
// an http:// or https:// address there ends the renderer. Not every match does:
// Chromium ignores a relative address, for instance.
var templateLoads = regexp.MustCompile(`(?i)<link\b|@import\b|@font-face\b`)

// loadingTemplateError is the error of a print whose templates match
// [templateLoads]. It explains a renderer that ended on a failed check, and
// nothing else: see [conversionFailures.err].
type loadingTemplateError struct {
	files []string
	err   error
}

func (e *loadingTemplateError) Error() string { return e.err.Error() }
func (e *loadingTemplateError) Unwrap() error { return e.err }

// withLoadingTemplates names in err, the error of a print with params, the
// templates that match [templateLoads].
func withLoadingTemplates(err error, params *page.PrintToPDFParams) error {
	var files []string
	if templateLoads.MatchString(params.HeaderTemplate) {
		files = append(files, "'header.html'")
	}
	if templateLoads.MatchString(params.FooterTemplate) {
		files = append(files, "'footer.html'")
	}
	if files == nil {
		return err
	}

	return &loadingTemplateError{files: files, err: err}
}

// templateCrashError happens when what a header or footer template loads
// crashed the renderer. The same document always does.
type templateCrashError struct {
	files []string
}

func (e *templateCrashError) Error() string {
	return fmt.Sprintf("chromium crashed on what %s loads", strings.Join(e.files, " or "))
}

func (e *templateCrashError) message() string {
	return fmt.Sprintf("Chromium failed to print the PDF: it cannot load the style sheets, fonts or links of %s. Write the styles in a <style> tag, embed the fonts as data URIs, and remove the other <link> tags", strings.Join(e.files, " or "))
}

// printTo prints the page with params, and writes the PDF to outputPath.
func printTo(ctx context.Context, logger *slog.Logger, outputPath string, params *page.PrintToPDFParams) error {
	logger.DebugContext(ctx, fmt.Sprintf("print to PDF with: %+v", params))

	_, stream, err := params.Do(ctx)
	if err != nil {
		return fmt.Errorf("print to PDF: %w", withLoadingTemplates(err, params))
	}

	reader := &streamReader{
		ctx:    ctx,
		handle: stream,
		r:      nil,
		pos:    0,
		eof:    false,
	}

	defer func() {
		err := reader.Close()
		if err != nil {
			logger.ErrorContext(ctx, fmt.Sprintf("close reader: %s", err))
		}
	}()

	file, err := os.OpenFile(outputPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return fmt.Errorf("open output path: %w", err)
	}

	defer func() {
		err := file.Close()
		if err != nil {
			logger.ErrorContext(ctx, fmt.Sprintf("close output path: %s", err))
		}
	}()

	// The file has a ReadFrom of its own, which would ignore the buffer.
	_, err = io.CopyBuffer(struct{ io.Writer }{file}, reader, make([]byte, pdfChunkSize))
	if err != nil {
		return fmt.Errorf("write result to output path: %w", err)
	}

	return nil
}

// printToPdfAttrs derives bounded, low-cardinality attributes from the print
// options. Raw header/footer templates and page ranges are reduced to booleans
// to avoid leaking document content and exploding cardinality.
func printToPdfAttrs(options PdfOptions) []attribute.KeyValue {
	return []attribute.KeyValue{
		attribute.Bool("gotenberg.conversion.landscape", options.Landscape),
		attribute.Bool("gotenberg.chromium.print.print_background", options.PrintBackground),
		attribute.Float64("gotenberg.chromium.print.scale", options.Scale),
		attribute.Float64("gotenberg.chromium.print.paper_width", options.PaperWidth),
		attribute.Float64("gotenberg.chromium.print.paper_height", options.PaperHeight),
		attribute.Bool("gotenberg.chromium.print.single_page", options.SinglePage),
		attribute.Bool("gotenberg.chromium.print.prefer_css_page_size", options.PreferCssPageSize),
		attribute.Bool("gotenberg.chromium.print.generate_tagged_pdf", options.GenerateTaggedPdf),
		attribute.Bool("gotenberg.conversion.has_page_ranges", options.PageRanges != ""),
		attribute.Bool("gotenberg.chromium.print.has_header", options.HeaderTemplate != DefaultPdfOptions().HeaderTemplate),
		attribute.Bool("gotenberg.chromium.print.has_footer", options.FooterTemplate != DefaultPdfOptions().FooterTemplate),
	}
}

func (b *chromiumBrowser) captureScreenshotActionFunc(logger *slog.Logger, outputPath string, options ScreenshotOptions) chromedp.ActionFunc {
	return func(ctx context.Context) error {
		captureScreenshot := page.CaptureScreenshot().
			WithCaptureBeyondViewport(true).
			WithFromSurface(true).
			WithOptimizeForSpeed(options.OptimizeForSpeed).
			WithFormat(page.CaptureScreenshotFormat(options.Format))

		switch {
		case options.Selector != "":
			clip, err := elementClip(ctx, options.Selector)
			if err != nil {
				return err
			}

			logger.DebugContext(ctx, fmt.Sprintf("clip screenshot to selector '%s'", options.Selector))
			captureScreenshot = captureScreenshot.WithClip(clip)
		case options.Clip:
			captureScreenshot = captureScreenshot.WithClip(&page.Viewport{
				Width:  float64(options.Width),
				Height: float64(options.Height),
				Scale:  1,
			})
		}

		err := checkScreenshotSize(ctx, logger, captureScreenshot.Clip, options.DeviceScaleFactor)
		if err != nil {
			return err
		}

		switch {
		case options.Format == "jpeg":
			captureScreenshot = captureScreenshot.WithQuality(int64(cmp.Or(options.Quality, 100)))
		case options.Format == "webp" && options.Quality != 0:
			captureScreenshot = captureScreenshot.WithQuality(int64(options.Quality))
		}

		logger.DebugContext(ctx, fmt.Sprintf("capture screenshot with: %+v", captureScreenshot))

		file, err := os.OpenFile(outputPath, os.O_CREATE|os.O_WRONLY, 0o600)
		if err != nil {
			return fmt.Errorf("open output path: %w", err)
		}

		defer func() {
			err = file.Close()
			if err != nil {
				logger.ErrorContext(ctx, fmt.Sprintf("close output path: %s", err))
			}
		}()

		answer := b.pipe.expectScreenshot(chromedp.FromContext(ctx).Target.SessionID, file)

		buffer, err := captureScreenshot.Do(ctx)
		if err != nil {
			return fmt.Errorf("capture screenshot: %w", err)
		}

		written, err := answer.result()
		if err == nil && !written {
			_, err = file.Write(buffer)
		}
		if err != nil {
			return fmt.Errorf("write result to output path: %w", err)
		}

		return nil
	}
}

// maxScreenshotSize is what Chromium cannot allocate at once, on any server.
// The picture of a screenshot, before its encoding, takes one such allocation,
// at [screenshotPixelSize] a pixel.
const (
	maxScreenshotSize   = 2 << 30
	screenshotPixelSize = 4
)

// errScreenshotTooLarge is an [ErrScreenshotFailed] due to the size of the
// screenshot alone: no server can capture it.
var errScreenshotTooLarge = fmt.Errorf("too large for Chromium: %w", ErrScreenshotFailed)

// checkScreenshotSize fails with [errScreenshotTooLarge] when the picture of
// clip, or of the whole page without one, is too large for Chromium. Left to
// try, Chromium loses its GPU process, which the screenshots of the other tabs
// share, and the browser exits after a few losses.
func checkScreenshotSize(ctx context.Context, logger *slog.Logger, clip *page.Viewport, deviceScaleFactor float64) error {
	var width, height float64

	if clip != nil {
		width, height = clip.Width, clip.Height
	} else {
		_, _, _, _, _, content, err := page.GetLayoutMetrics().Do(ctx)
		if err != nil || content == nil {
			// The capture gives the answer.
			logger.DebugContext(ctx, fmt.Sprintf("get the size of the page: %v", err))
			return nil
		}
		width, height = content.Width, content.Height
	}

	scale := cmp.Or(deviceScaleFactor, 1)
	width, height = math.Ceil(width*scale), math.Ceil(height*scale)
	if width*height*screenshotPixelSize < maxScreenshotSize {
		return nil
	}

	return fmt.Errorf("capture %.0f x %.0f pixels: %w", width, height, errScreenshotTooLarge)
}

// elementClip resolves the first element matching selector to a page-space clip
// rectangle for Page.captureScreenshot.
//
// getBoundingClientRect reports viewport-relative CSS pixels; adding the scroll
// offset puts the rectangle in the document coordinate space that
// WithCaptureBeyondViewport expects. It fails with
// [ErrScreenshotSelectorNotFound] when nothing matches or the match has no
// rendered box (display:none or a zero area), so the caller can answer 400.
func elementClip(ctx context.Context, selector string) (*page.Viewport, error) {
	var rect struct {
		Found  bool    `json:"found"`
		X      float64 `json:"x"`
		Y      float64 `json:"y"`
		Width  float64 `json:"width"`
		Height float64 `json:"height"`
	}

	expr := fmt.Sprintf(`(() => {
	const el = document.querySelector(%s);
	if (!el) {
		return { found: false };
	}
	const r = el.getBoundingClientRect();
	return { found: true, x: r.left + window.scrollX, y: r.top + window.scrollY, width: r.width, height: r.height };
})()`, strconv.Quote(selector))

	err := chromedp.Evaluate(expr, &rect).Do(ctx)
	if err != nil {
		return nil, fmt.Errorf("evaluate selector box: %v: %w", err, ErrScreenshotSelectorNotFound)
	}
	if !rect.Found || rect.Width <= 0 || rect.Height <= 0 {
		return nil, fmt.Errorf("selector %q matched no element with a visible box: %w", selector, ErrScreenshotSelectorNotFound)
	}

	return &page.Viewport{
		X:      rect.X,
		Y:      rect.Y,
		Width:  rect.Width,
		Height: rect.Height,
		Scale:  1,
	}, nil
}

// enableNetwork turns the Network domain on, as chromedp does in every target,
// but keeps no body. By default Chromium holds up to 200 MB of what a page
// fetches, for commands such as Network.getResponseBody that Gotenberg never
// sends. The limits govern these copies alone, not what the page gets. They are
// the lowest cdproto sends: it leaves a zero out.
func enableNetwork() chromedp.Action {
	return network.Enable().WithMaxTotalBufferSize(1).WithMaxResourceBufferSize(1)
}

// disableUnusedDomains turns off the DevTools domains chromedp turns on in
// every page and iframe, and Gotenberg does not read. It must run before the
// page loads. readsConsole keeps the console messages and the exceptions of the
// page coming.
//
// With the DOM domain on, chromedp asks Chromium for the document each time the
// page has a new one, from the loop that handles the events of the page. If the
// page logs thousands of console messages meanwhile, they fill the queue the
// answer comes through: neither moves again, and chromedp reads nothing more
// from Chromium, for any page.
//
// Gotenberg reads each event from the one pipe Chromium has for all pages, so
// the others wait while a page sends events by the thousand.
//
// The CSS domain depends on the DOM one, so it goes first.
func disableUnusedDomains(readsConsole bool) chromedp.Action {
	actions := chromedp.Tasks{css.Disable(), disableDOMActionFunc(), log.Disable()}
	if !readsConsole {
		actions = append(actions, runtime.Disable())
	}

	return actions
}

// disableDOMActionFunc turns off the DOM domain. Chromium refuses when it is
// already off, as on an iframe chromedp could not finish attaching to, see
// [attachToPausedFrame].
func disableDOMActionFunc() chromedp.ActionFunc {
	return func(ctx context.Context) error {
		err := dom.Disable().Do(ctx)

		var refusal *cdproto.Error
		if err == nil || errors.As(err, &refusal) {
			return nil
		}

		return fmt.Errorf("disable DOM domain: %w", err)
	}
}

func setDeviceMetricsOverride(logger *slog.Logger, width, height int, deviceScaleFactor float64) chromedp.ActionFunc {
	return func(ctx context.Context) error {
		logger.DebugContext(ctx, "set device metrics override")

		err := emulation.SetDeviceMetricsOverride(int64(width), int64(height), deviceScaleFactor, false).Do(ctx)
		if err == nil {
			return nil
		}

		return fmt.Errorf("set device metrics override: %w", err)
	}
}

// setDeviceScaleFactorActionFunc sets the device scale factor of a page that
// keeps the size of the window.
func setDeviceScaleFactorActionFunc(logger *slog.Logger, deviceScaleFactor float64) chromedp.ActionFunc {
	return func(ctx context.Context) error {
		if deviceScaleFactor == 0 {
			logger.DebugContext(ctx, "no device scale factor")
			return nil
		}

		return setDeviceMetricsOverride(logger, 0, 0, deviceScaleFactor).Do(ctx)
	}
}

func clearCacheActionFunc(logger *slog.Logger, clear bool) chromedp.ActionFunc {
	return func(ctx context.Context) error {
		// See https://github.com/gotenberg/gotenberg/issues/753.
		if !clear {
			logger.DebugContext(ctx, "cache not cleared")
			return nil
		}

		logger.DebugContext(ctx, "clear cache")

		err := network.ClearBrowserCache().Do(ctx)
		if err == nil {
			return nil
		}

		return fmt.Errorf("clear cache: %w", err)
	}
}

func clearCookiesActionFunc(logger *slog.Logger, clear bool) chromedp.ActionFunc {
	return func(ctx context.Context) error {
		// See https://github.com/gotenberg/gotenberg/issues/753.
		if !clear {
			logger.DebugContext(ctx, "cookies not cleared")
			return nil
		}

		logger.DebugContext(ctx, "clear cookies")

		err := network.ClearBrowserCookies().Do(ctx)
		if err == nil {
			return nil
		}

		return fmt.Errorf("clear cookies: %w", err)
	}
}

// clearStorageActionFunc clears the converted origin's local storage before the
// page loads, so state written by a previous conversion of the same origin does
// not leak into this one. See https://github.com/gotenberg/gotenberg/issues/919.
//
// Session storage is not touched: each conversion runs in its own browsing
// context (a fresh tab), so it is already isolated and cannot leak. Local
// storage is per-origin and shared across tabs of the long-lived browser, so it
// is the only web storage that carries over.
func clearStorageActionFunc(logger *slog.Logger, clear bool, rawURL string) chromedp.ActionFunc {
	return func(ctx context.Context) error {
		if !clear {
			logger.DebugContext(ctx, "local storage not cleared")
			return nil
		}

		origin, ok := httpOrigin(rawURL)
		if !ok {
			// A file:// upload gets an opaque, per-request origin that is not
			// shared between conversions, so there is nothing to clear.
			logger.DebugContext(ctx, "local storage not cleared: non-http(s) origin is already isolated")
			return nil
		}

		logger.DebugContext(ctx, fmt.Sprintf("clear local storage for %s", origin))

		err := storage.ClearDataForOrigin(origin, string(storage.TypeLocalStorage)).Do(ctx)
		if err == nil {
			return nil
		}

		return fmt.Errorf("clear local storage: %w", err)
	}
}

// httpOrigin returns the http(s) security origin (scheme://host[:port]) of
// rawURL, and false when rawURL is not http(s). A non-http(s) URL such as a
// file:// upload has an opaque origin that no other conversion shares.
func httpOrigin(rawURL string) (string, bool) {
	parsed, err := url.Parse(rawURL)
	if err != nil {
		return "", false
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return "", false
	}
	return fmt.Sprintf("%s://%s", parsed.Scheme, parsed.Host), true
}

func disableJavaScriptActionFunc(logger *slog.Logger, disable bool) chromedp.ActionFunc {
	return func(ctx context.Context) error {
		// See https://github.com/gotenberg/gotenberg/issues/175.
		if !disable {
			logger.DebugContext(ctx, "JavaScript not disabled")
			return nil
		}

		logger.DebugContext(ctx, "disable JavaScript")

		err := emulation.SetScriptExecutionDisabled(true).Do(ctx)
		if err == nil {
			return nil
		}

		return fmt.Errorf("disable JavaScript: %w", err)
	}
}

func setCookiesActionFunc(logger *slog.Logger, cookies []api.Cookie) chromedp.ActionFunc {
	return func(ctx context.Context) error {
		if len(cookies) == 0 {
			logger.DebugContext(ctx, "no cookies to set")
			return nil
		}

		deadline, ok := ctx.Deadline()
		if !ok {
			return errors.New("context has no deadline, cannot set cookies")
		}
		epochTime := cdp.TimeSinceEpoch(deadline)

		// The value stays out: a cookie often carries a session, and the
		// error reaches the access log at the error level, whatever
		// --log-level (LOG_LEVEL) is.
		cookiePretty := func(c *network.SetCookieParams) string {
			return fmt.Sprintf(
				"Name: '%s', Domain: '%s', Path: '%s', Secure: %t, HTTPOnly: %t, SameSite: '%s', Expires: %s",
				c.Name,
				c.Domain,
				c.Path,
				c.Secure,
				c.HTTPOnly,
				c.SameSite.String(),
				c.Expires.Time().String(),
			)
		}

		for i, cookie := range cookies {
			cookieParams := network.
				SetCookie(cookie.Name, cookie.Value).
				WithDomain(cookie.Domain).
				WithPath(cookie.Path).
				WithSecure(cookie.Secure).
				WithHTTPOnly(cookie.HttpOnly).
				WithSameSite(network.CookieSameSite(cookie.SameSite)).
				WithExpires(&epochTime)

			err := cookieParams.Do(ctx)
			if err != nil {
				// Chromium answers invalid params to a cookie its rules
				// refuse: the caller's mistake, unlike a crash or a
				// cancellation.
				var cdpErr *cdproto.Error
				if errors.As(err, &cdpErr) && cdpErr.Code == cdpInvalidParams {
					return &cookieRefusedError{index: i, name: cookie.Name, err: err}
				}

				return fmt.Errorf("set cookie %s: %w", cookiePretty(cookieParams), err)
			}

			logger.DebugContext(ctx, fmt.Sprintf("set cookie %s", cookiePretty(cookieParams)))
		}

		return nil
	}
}

// userAgentOverride sets the User-Agent header to userAgent, and the languages
// the page asks for to the one of locale. Chromium takes both in one command,
// and keeps its own value for the one that is empty.
func userAgentOverride(logger *slog.Logger, userAgent, locale string) chromedp.ActionFunc {
	return func(ctx context.Context) error {
		if userAgent == "" && locale == "" {
			logger.DebugContext(ctx, "no user agent override")
			return nil
		}

		logger.DebugContext(ctx, fmt.Sprintf("user agent override: '%s', languages of '%s'", userAgent, locale))
		err := emulation.SetUserAgentOverride(userAgent).WithAcceptLanguage(acceptLanguage(locale)).Do(ctx)
		if err == nil {
			return nil
		}

		return fmt.Errorf("set user agent override: %w", err)
	}
}

// acceptLanguage returns the languages a browser set in locale asks for: de-DE,
// then de.
func acceptLanguage(locale string) string {
	language, _, found := strings.Cut(locale, "-")
	if !found {
		return locale
	}

	return locale + "," + language
}

// The fonts of the CSS generic families, for every script and for those with
// their own: the defaults of Chromium on Linux. The headless shell has others:
// it draws "monospace" with Courier New, and every script with the same fonts.
//
// A name after a comma is an alternative: the page takes the first installed.
var (
	fontFamilies = &page.FontFamilies{
		Standard:  "Times New Roman",
		Fixed:     "Monospace",
		Serif:     "Times New Roman",
		SansSerif: "Arial",
		Cursive:   "Comic Sans MS",
		Fantasy:   "Impact",
		Math:      "Latin Modern Math",
	}

	scriptFontFamilies = []*page.ScriptFontFamilies{
		{Script: "Jpan", FontFamilies: &page.FontFamilies{
			Standard:  ",Noto Sans JP,Noto Sans CJK JP,Times New Roman",
			Fixed:     "Noto Sans Mono CJK JP",
			Serif:     ",Noto Serif JP,Noto Serif CJK JP,Times New Roman",
			SansSerif: ",Noto Sans JP,Noto Sans CJK JP,Arial",
		}},
		{Script: "Hang", FontFamilies: &page.FontFamilies{
			Standard:  ",Noto Sans KR,Noto Sans CJK KR,Times New Roman",
			Serif:     ",Noto Serif KR,Noto Serif CJK KR,Times New Roman",
			SansSerif: ",Noto Sans KR,Noto Sans CJK KR,Arial",
		}},
		{Script: "Hans", FontFamilies: &page.FontFamilies{
			Standard:  ",Noto Sans SC,Noto Sans CJK SC,Times New Roman",
			Serif:     ",Noto Serif SC,Noto Serif CJK SC,Times New Roman",
			SansSerif: ",Noto Sans SC,Noto Sans CJK SC,Arial",
		}},
		{Script: "Hant", FontFamilies: &page.FontFamilies{
			Standard:  ",Noto Sans TC,Noto Sans CJK TC,Times New Roman",
			Serif:     ",Noto Serif TC,Noto Serif CJK TC,Times New Roman",
			SansSerif: ",Noto Sans TC,Noto Sans CJK TC,Arial",
		}},
		{Script: "Deva", FontFamilies: &page.FontFamilies{
			Standard:  "Noto Sans Devanagari",
			Fixed:     "Noto Sans Mono",
			Serif:     "Noto Serif Devanagari",
			SansSerif: "Noto Sans Devanagari",
		}},
	}
)

// setFontFamiliesActionFunc sets the fonts of the CSS generic families for a
// PDF. A screenshot would not keep them: Chromium puts its own back when it
// captures beyond the viewport, and takes them once per page.
func setFontFamiliesActionFunc(logger *slog.Logger) chromedp.ActionFunc {
	return func(ctx context.Context) error {
		logger.DebugContext(ctx, "set the fonts of the generic families")

		err := page.SetFontFamilies(fontFamilies).WithForScripts(scriptFontFamilies).Do(ctx)
		if err != nil {
			return fmt.Errorf("set font families: %w", err)
		}

		return nil
	}
}

// emulateTimezoneActionFunc sets the time zone of the page.
func emulateTimezoneActionFunc(logger *slog.Logger, timezone string) chromedp.ActionFunc {
	return func(ctx context.Context) error {
		if timezone == "" {
			logger.DebugContext(ctx, "no emulated timezone")
			return nil
		}

		logger.DebugContext(ctx, fmt.Sprintf("emulate timezone '%s'", timezone))

		err := emulation.SetTimezoneOverride(timezone).Do(ctx)
		if err != nil {
			return fmt.Errorf("emulate timezone: %w", refusedOverride("timezone", timezone, err))
		}

		return nil
	}
}

// emulateLocaleActionFunc sets the locale scripts write numbers and dates in.
func emulateLocaleActionFunc(logger *slog.Logger, locale string) chromedp.ActionFunc {
	return func(ctx context.Context) error {
		if locale == "" {
			logger.DebugContext(ctx, "no emulated locale")
			return nil
		}

		logger.DebugContext(ctx, fmt.Sprintf("emulate locale '%s'", locale))

		err := emulation.SetLocaleOverride().WithLocale(locale).Do(ctx)
		if err != nil {
			return fmt.Errorf("emulate locale: %w", refusedOverride("locale", locale, err))
		}

		return nil
	}
}

// This code has been replaced with the listenForEventRequestPaused function.
// Indeed, the user may want to scope the headers per domain, but using
// network.SetExtraHTTPHeaders set the headers for ALL requests from the page.
// See https://github.com/gotenberg/gotenberg/issues/1011.
//
//  func extraHttpHeadersActionFunc(logger *slog.Logger, extraHttpHeaders map[string]string) chromedp.ActionFunc {
// 	return func(ctx context.Context) error {
// 		if len(extraHttpHeaders) == 0 {
// 			logger.DebugContext(ctx,"no extra HTTP headers")
// 			return nil
// 		}
//
// 		logger.DebugContext(ctx,fmt.Sprintf("extra HTTP headers: %+v", extraHttpHeaders))
//
// 		headers := make(network.Headers, len(extraHttpHeaders))
// 		for key, value := range extraHttpHeaders {
// 			headers[key] = value
// 		}
//
// 		err := network.SetExtraHTTPHeaders(headers).Do(ctx)
// 		if err == nil {
// 			return nil
// 		}
//
// 		return fmt.Errorf("set extra HTTP headers: %w", err)
// 	}
// }

// errMainPageDownload happens when the main page is a file Chromium downloads
// rather than shows, such as an archive or a PDF.
var errMainPageDownload = errors.New("the main page is a download")

func navigateActionFunc(logger *slog.Logger, url string, skipNetworkIdleEvent, skipNetworkAlmostIdleEvent bool) chromedp.ActionFunc {
	return func(ctx context.Context) error {
		logger.DebugContext(ctx, fmt.Sprintf("navigate to '%s'", gotenberg.RedactURL(url)))

		// Register lifecycle listeners before issuing Page.navigate. For
		// fast loads (typically file:// pages with no external
		// sub-resources), DomContentEventFired / LoadEventFired /
		// LoadingFinished can fire between Navigate.Do returning and
		// runBatch spawning the waiter goroutines. Registering ahead of
		// the navigate command closes that race.
		// See https://github.com/gotenberg/gotenberg/issues/1561.
		waitFunc := []func() error{
			waitForEventDomContentEventFired(ctx, logger),
			waitForEventLoadEventFired(ctx, logger),
			waitForEventLoadingFinished(ctx, logger),
		}

		if !skipNetworkIdleEvent {
			waitFunc = append(waitFunc, waitForEventNetworkIdle(ctx, logger))
		} else {
			logger.DebugContext(ctx, "skipping network idle event")
		}

		if !skipNetworkAlmostIdleEvent {
			waitFunc = append(waitFunc, waitForEventNetworkAlmostIdle(ctx, logger))
		} else {
			logger.DebugContext(ctx, "skipping network almost idle event")
		}

		_, _, _, isDownload, err := page.Navigate(url).Do(ctx)
		if err != nil {
			return fmt.Errorf("navigate to '%s': %w", gotenberg.RedactURL(url), err)
		}

		// The tab stays blank, and none of the events below ever fires.
		if isDownload {
			return fmt.Errorf("navigate to '%s': %w", gotenberg.RedactURL(url), errMainPageDownload)
		}

		err = runBatch(
			ctx,
			waitFunc...,
		)

		if err == nil {
			return nil
		}

		return fmt.Errorf("wait for events: %w", err)
	}
}

func hideDefaultWhiteBackgroundActionFunc(logger *slog.Logger, omitBackground, printBackground bool) chromedp.ActionFunc {
	return func(ctx context.Context) error {
		// See https://github.com/gotenberg/gotenberg/issues/226.
		if !omitBackground {
			logger.DebugContext(ctx, "default white background not hidden")
			return nil
		}

		if !printBackground {
			// See https://github.com/chromedp/chromedp/issues/1179#issuecomment-1284794416.
			return fmt.Errorf("validate omit background: %w", ErrOmitBackgroundWithoutPrintBackground)
		}

		logger.DebugContext(ctx, "hide default white background")

		err := emulation.SetDefaultBackgroundColorOverride().WithColor(
			&cdp.RGBA{
				R: 0,
				G: 0,
				B: 0,
				A: 0,
			}).Do(ctx)

		if err == nil {
			return nil
		}

		return fmt.Errorf("hide default white background: %w", err)
	}
}

func forceExactColorsActionFunc(logger *slog.Logger, printBackground bool) chromedp.ActionFunc {
	return func(ctx context.Context) error {
		css := "html { -webkit-print-color-adjust: exact !important; }"
		if !printBackground {
			// The -webkit-print-color-adjust: exact CSS property forces the
			// print of the background, whatever the printToPDF args.
			// See https://github.com/gotenberg/gotenberg/issues/1154.
			additionalCss := "html, body { background: none !important; }"
			logger.DebugContext(ctx, fmt.Sprintf("inject %s as printBackground is %t", additionalCss, printBackground))
			css += additionalCss
		}

		script := fmt.Sprintf(`
(() => {
	const css = '%s';
	const style = document.createElement('style');
	style.type = 'text/css';
	style.appendChild(document.createTextNode(css));
	document.head.appendChild(style);
})();
`, css)

		evaluate := chromedp.Evaluate(script, nil)
		err := evaluate.Do(ctx)
		if err == nil {
			return nil
		}

		return fmt.Errorf("add CSS for exact colors: %w", err)
	}
}

// emulateMediaFeaturesActionFunc emulates mediaFeatures, such as
// prefers-color-scheme. It must run before the page loads, as a script may
// read them only then.
func emulateMediaFeaturesActionFunc(logger *slog.Logger, mediaFeatures []EmulatedMediaFeature) chromedp.ActionFunc {
	return func(ctx context.Context) error {
		if len(mediaFeatures) == 0 {
			logger.DebugContext(ctx, "no emulated media features")
			return nil
		}

		logger.DebugContext(ctx, fmt.Sprintf("emulate media features %+v", mediaFeatures))

		return setEmulatedMedia(ctx, "", mediaFeatures)
	}
}

// emulateMediaTypeActionFunc emulates mediaType, screen or print, and keeps
// mediaFeatures: each command replaces the whole emulation.
func emulateMediaTypeActionFunc(logger *slog.Logger, mediaType string, mediaFeatures []EmulatedMediaFeature) chromedp.ActionFunc {
	return func(ctx context.Context) error {
		if mediaType == "" {
			logger.DebugContext(ctx, "no emulated media type")
			return nil
		}

		if mediaType != "screen" && mediaType != "print" {
			return fmt.Errorf("validate emulated media type '%s': %w", mediaType, ErrInvalidEmulatedMediaType)
		}

		logger.DebugContext(ctx, fmt.Sprintf("emulate media type '%s'", mediaType))

		return setEmulatedMedia(ctx, mediaType, mediaFeatures)
	}
}

// setEmulatedMedia emulates mediaType, unless it is empty, and mediaFeatures.
func setEmulatedMedia(ctx context.Context, mediaType string, mediaFeatures []EmulatedMediaFeature) error {
	features := make([]*emulation.MediaFeature, len(mediaFeatures))
	for i, f := range mediaFeatures {
		features[i] = &emulation.MediaFeature{Name: f.Name, Value: f.Value}
	}

	err := emulation.SetEmulatedMedia().WithMedia(mediaType).WithFeatures(features).Do(ctx)
	if err != nil {
		return fmt.Errorf("emulate media: %w", err)
	}

	return nil
}

// evaluateApart runs a script of ours in the page and reads what it returns, or
// what its promise resolves to, in res. The script shares the document with the
// page, not its JavaScript: a page that redefines what the script calls, such
// as querySelectorAll, changes nothing for it. Scripts find what an earlier one
// kept in window, which the page does not see.
func evaluateApart(ctx context.Context, script string, res any) error {
	frameID := cdp.FrameID(chromedp.FromContext(ctx).Target.TargetID)
	contextID, err := page.CreateIsolatedWorld(frameID).WithWorldName("gotenberg").Do(ctx)
	if err != nil {
		return fmt.Errorf("create isolated world: %w", err)
	}

	return chromedp.Evaluate(script, res, func(p *runtime.EvaluateParams) *runtime.EvaluateParams {
		return p.WithContextID(contextID).WithAwaitPromise(true)
	}).Do(ctx)
}

// lazyImagesTimeout bounds how long [loadLazyImagesActionFunc] waits.
const lazyImagesTimeout = 5 * time.Second

// pendingLazyImagesScript loads the images of the document that wait to be
// scrolled to, and returns how many still load.
const pendingLazyImagesScript = `(() => {
	const key = Symbol.for("gotenberg-lazy-images");
	const images = window[key] ??= [...document.images].filter((image) => image.loading === "lazy" && !image.complete);
	for (const image of images) {
		image.loading = "eager";
	}
	return images.filter((image) => !image.complete).length;
})()`

// loadLazyImagesActionFunc loads the images Chromium keeps for when the reader
// scrolls to them (loading="lazy"), which nobody does here. It waits for them
// up to lazyImagesTimeout: those that take longer do not fail the conversion.
func loadLazyImagesActionFunc(logger *slog.Logger) chromedp.ActionFunc {
	return func(ctx context.Context) error {
		ticker := time.NewTicker(20 * time.Millisecond)
		defer ticker.Stop()
		deadline := time.After(lazyImagesTimeout)

		for {
			var pending int
			err := evaluateApart(ctx, pendingLazyImagesScript, &pending)
			if err != nil {
				return fmt.Errorf("load lazy images: %w", err)
			}
			if pending == 0 {
				return nil
			}

			select {
			case <-ctx.Done():
				return fmt.Errorf("load lazy images: %w", ctx.Err())
			case <-deadline:
				logger.WarnContext(ctx, fmt.Sprintf("%d lazy image(s) still load after %s, go on without them", pending, lazyImagesTimeout))
				return nil
			case <-ticker.C:
			}
		}
	}
}

func waitDelayBeforePrintActionFunc(logger *slog.Logger, disableJavaScript bool, delay time.Duration) chromedp.ActionFunc {
	return func(ctx context.Context) error {
		if disableJavaScript {
			logger.DebugContext(ctx, "JavaScript disabled, skipping wait delay")
			return nil
		}

		if delay <= 0 {
			logger.DebugContext(ctx, "no wait delay")
			return nil
		}

		// We wait for a given amount of time so that JavaScript
		// scripts have a chance to finish before printing the page.
		logger.DebugContext(ctx, fmt.Sprintf("wait '%s' before print", delay))

		select {
		case <-ctx.Done():
			return fmt.Errorf("wait delay: %w", ctx.Err())
		case <-time.After(delay):
			return nil
		}
	}
}

// waitForExpressionBeforePrintActionFunc waits until expression, the
// waitForExpression form field, evaluates to true.
func waitForExpressionBeforePrintActionFunc(logger *slog.Logger, disableJavaScript bool, expression string) chromedp.ActionFunc {
	return func(ctx context.Context) error {
		if disableJavaScript {
			logger.DebugContext(ctx, "JavaScript disabled, skipping wait expression")
			return nil
		}

		if expression == "" {
			logger.DebugContext(ctx, "no wait expression")
			return nil
		}

		return waitForExpression(ctx, logger, "waitForExpression", expression, expression)
	}
}

// waitForWindowStatusBeforePrintActionFunc waits until window.status equals
// status, the waitForWindowStatus form field.
func waitForWindowStatusBeforePrintActionFunc(logger *slog.Logger, disableJavaScript bool, status string) chromedp.ActionFunc {
	return func(ctx context.Context) error {
		if disableJavaScript {
			logger.DebugContext(ctx, "JavaScript disabled, skipping wait window status")
			return nil
		}

		expression := windowStatusExpression(status)
		if expression == "" {
			logger.DebugContext(ctx, "no wait window status")
			return nil
		}

		return waitForExpression(ctx, logger, "waitForWindowStatus", status, expression)
	}
}

// waitForExpression evaluates expression until it is true, or until ctx is
// done. A wait the request's time limit ends returns a [ErrWaitTimeout] naming
// field and value, the form field and the value the client sent.
func waitForExpression(ctx context.Context, logger *slog.Logger, field, value, expression string) error {
	logger.DebugContext(ctx, fmt.Sprintf("wait until '%s' is true before print", expression))
	ticker := time.NewTicker(time.Duration(100) * time.Millisecond)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			if timedOut(ctx) {
				return &waitTimeoutError{field: field, value: value}
			}

			return fmt.Errorf("context done while evaluating '%s': %w", expression, ctx.Err())
		case <-ticker.C:
			var ok bool
			// Await the result so a thenable expression (an async function
			// returning a Promise) resolves before its value is read. A
			// non-promise result is unaffected.
			// See https://github.com/gotenberg/gotenberg/pull/1617.
			evaluate := chromedp.Evaluate(expression, &ok, func(p *runtime.EvaluateParams) *runtime.EvaluateParams {
				return p.WithAwaitPromise(true)
			})

			err := evaluate.Do(ctx)
			if err != nil {
				// A pending evaluation, such as a promise that never
				// settles, fails once the request runs out of time.
				if timedOut(ctx) {
					return &waitTimeoutError{field: field, value: value}
				}

				return fmt.Errorf("evaluate: %v: %w", err, ErrInvalidEvaluationExpression)
			}

			if ok {
				return nil
			}
		}
	}
}

// windowStatusExpression returns the expression that holds once window.status
// equals status, or "" when there is nothing to wait for. status is encoded as
// a string literal, so it cannot alter the expression.
func windowStatusExpression(status string) string {
	if status == "" {
		return ""
	}

	literal, err := json.Marshal(status)
	if err != nil {
		// Unreachable: encoding a string cannot fail.
		return ""
	}

	return fmt.Sprintf("window.status === %s", literal)
}

func waitForSelectorVisibleBeforePrintActionFunc(logger *slog.Logger, selector string) chromedp.ActionFunc {
	return func(ctx context.Context) error {
		if selector == "" {
			logger.DebugContext(ctx, "no wait selector")
			return nil
		}

		logger.DebugContext(ctx, fmt.Sprintf("wait until '%s' is visible before print", selector))

		return waitForSelectorVisible(ctx, selector)
	}
}

// visibleSelectorScript tells whether the first element matching a selector
// has a box, by the test of [chromedp.WaitVisible]. It calls querySelector
// from the prototype, as an element named "querySelector" hides the method of
// the document.
const visibleSelectorScript = `(() => {
	const element = Document.prototype.querySelector.call(document, %s);
	return element !== null && Boolean(element.offsetWidth || element.offsetHeight || element.getClientRects().length);
})()`

// waitForSelectorVisible waits until the first element matching selector is
// visible, or until ctx is done. [chromedp.WaitVisible] would need the DOM
// domain, see [disableUnusedDomains].
func waitForSelectorVisible(ctx context.Context, selector string) error {
	literal, err := json.Marshal(selector)
	if err != nil {
		return fmt.Errorf("encode selector: %w", err)
	}
	expression := fmt.Sprintf(visibleSelectorScript, literal)

	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()

	for ctx.Err() == nil {
		var visible bool
		err := chromedp.Evaluate(expression, &visible).Do(ctx)

		var exception *runtime.ExceptionDetails
		if errors.As(err, &exception) {
			return fmt.Errorf("wait visible: %v: %w", err, ErrInvalidSelectorQuery)
		}
		// Any other error, such as the one of a page that navigates away
		// meanwhile, does not end the wait.
		if err == nil && visible {
			return nil
		}

		select {
		case <-ctx.Done():
		case <-ticker.C:
		}
	}

	if timedOut(ctx) {
		return &waitTimeoutError{field: "waitForSelector", value: selector}
	}

	return fmt.Errorf("context done while waiting for '%s': %w", selector, ctx.Err())
}

// timedOut reports whether ctx ended because the request ran out of time.
// The tab's context is canceled when the request ends, so its error is
// [context.Canceled] either way: its cause, the request's own error, tells a
// deadline from a client that went away. See [chromiumBrowser.do].
func timedOut(ctx context.Context) bool {
	return ctx.Err() != nil && errors.Is(context.Cause(ctx), context.DeadlineExceeded)
}

// waitTimeoutError is a wait form field, such as waitForSelector, still
// waiting when the request ran out of time. It matches [ErrWaitTimeout].
// cdpInvalidParams is the JSON-RPC code of a DevTools command whose params
// Chromium refuses.
const cdpInvalidParams = -32602

// cookieRefusedError is a cookie Chromium refuses to set, such as one whose
// path does not start with a slash, or a __Host- cookie, which may not name
// a domain. It names the cookie by its index and name, never its value.
type cookieRefusedError struct {
	index int
	name  string
	err   error
}

func (e *cookieRefusedError) Error() string {
	return fmt.Sprintf("set cookie %d '%s': %s", e.index, e.name, e.err)
}

func (e *cookieRefusedError) Unwrap() error {
	return e.err
}

// message returns the client message of the refusal.
func (e *cookieRefusedError) message() string {
	return fmt.Sprintf("Invalid form data: form field 'cookies' is invalid: Chromium refused cookie %d ('%s'); check the characters of its name and value, that its path starts with '/', and the rules of a __Secure- or __Host- name", e.index, e.name)
}

// refusedOverride returns the error of a command that sets a form field
// to value: one that names both when Chromium refuses the value.
func refusedOverride(field, value string, err error) error {
	var cdpErr *cdproto.Error
	if errors.As(err, &cdpErr) && strings.HasPrefix(cdpErr.Message, "Invalid ") {
		return &fieldRefusedError{field: field, value: value, err: err}
	}

	return err
}

// fieldRefusedError is a form field whose value Chromium refuses.
type fieldRefusedError struct {
	field string
	value string
	err   error
}

func (e *fieldRefusedError) Error() string {
	return fmt.Sprintf("set %s '%s': %s", e.field, e.value, e.err)
}

func (e *fieldRefusedError) Unwrap() error {
	return e.err
}

// message returns the client message of the refusal.
func (e *fieldRefusedError) message() string {
	return fmt.Sprintf("Invalid form data: form field '%s' is invalid (got '%s', which Chromium does not know)", e.field, e.value)
}

// headerRefusedError is an extra HTTP header Chromium refuses to send, either
// malformed, such as a name with a space, or one it sets itself, such as Host.
type headerRefusedError struct {
	name string
	err  error
}

func (e *headerRefusedError) Error() string {
	return fmt.Sprintf("set extra HTTP header '%s': %s", e.name, e.err)
}

func (e *headerRefusedError) Unwrap() error {
	return e.err
}

// message returns the client message of the refusal.
func (e *headerRefusedError) message() string {
	return fmt.Sprintf("Invalid form data: form field 'extraHttpHeaders' is invalid: Chromium refused the header '%s'; check the characters of its name and value, or remove it if Chromium sets it itself, such as Host or Content-Length", e.name)
}

// refusedHeader returns the header of headers that err, the answer to
// Fetch.continueRequest, refuses, or nil. The code alone does not tell: it is
// also the one of a request that is already gone.
func refusedHeader(err error, headers []api.ExtraHttpHeader) *headerRefusedError {
	var cdpErr *cdproto.Error
	if !errors.As(err, &cdpErr) || cdpErr.Code != cdpInvalidParams {
		return nil
	}

	for _, header := range headers {
		if cdpErr.Message == "Invalid header: "+header.Name || cdpErr.Message == "Unsafe header: "+header.Name {
			return &headerRefusedError{name: header.Name, err: err}
		}
	}

	return nil
}

type waitTimeoutError struct {
	field string
	value string
}

func (e *waitTimeoutError) Error() string {
	return fmt.Sprintf("%s '%s': %s", e.field, e.value, ErrWaitTimeout)
}

func (e *waitTimeoutError) Is(target error) bool {
	return target == ErrWaitTimeout
}

// message returns the client message of the wait, naming the form field, the
// value waited for and limit, the time limit of the request.
func (e *waitTimeoutError) message(limit time.Duration) string {
	remedy := fmt.Sprintf("time limit of %s. Increase it with %s", limit, gotenberg.FlagAndEnvVar("api-timeout"))

	switch e.field {
	case "waitForWindowStatus":
		return fmt.Sprintf("The window status '%s' (waitForWindowStatus) was not reached within the %s, or check that the page sets it.", e.value, remedy)
	case "waitForExpression":
		return fmt.Sprintf("The expression '%s' (waitForExpression) did not become true within the %s, or check the expression.", e.value, remedy)
	default:
		return fmt.Sprintf("The selector '%s' (waitForSelector) did not become visible within the %s, or check the selector.", e.value, remedy)
	}
}
