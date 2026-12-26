package chromium

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"math"
	"os"
	"regexp"
	"strconv"

	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/emulation"
	"github.com/chromedp/cdproto/page"
	litho "github.com/gotenberg/litho/pkg/pdf"
)

// pixelsPerInch is how many CSS pixels an inch holds.
// See https://issues.chromium.org/issues/40267771#comment14.
const pixelsPerInch = 96

// maxPrintShrink is how much Chromium shrinks a page wider than its paper, at
// most: it lays the page out on a paper up to that many times wider.
const maxPrintShrink = 1.5

// WarningSinglePageSplit is the code, in [api.WarningsHeader], of a document
// that does not fit on the page of [PdfOptions.SinglePage] and takes several.
const WarningSinglePageSplit = "single-page-split"

// maxPageHeight is the height of the tallest page Chromium prints, in inches:
// it refuses one of more than 65,535 points.
const maxPageHeight = 65534.0 / pointsPerInch

// pageBox is a page and its margins, in inches.
type pageBox struct {
	width, height                                    float64
	marginTop, marginRight, marginBottom, marginLeft float64

	// cssSize tells that a stylesheet of the page sets the size.
	cssSize bool
	// cssRules tells that the stylesheets may hold @page rules, whose size and
	// margins Chromium takes over the ones it is asked for.
	cssRules bool
	// knowsMargins tells that the margins are the ones the document gets,
	// whatever its stylesheets say.
	knowsMargins bool
}

// contentWidth returns the width between the margins.
func (b pageBox) contentWidth() float64 {
	return b.width - b.marginLeft - b.marginRight
}

// contentHeight returns the height between the margins.
func (b pageBox) contentHeight() float64 {
	return b.height - b.marginTop - b.marginBottom
}

// contentSize is the size of the document in a viewport, and the one of that
// viewport, in CSS pixels.
type contentSize struct {
	width, height                 float64
	viewportWidth, viewportHeight int64
}

// printSinglePage prints the whole document on one page, as wide as options
// say and as tall as the document, to outputPath.
//
// It lays the document out as the print does, with the media, the width, the
// scale and the margins of the page, to learn its height, and removes the page
// breaks, which would start another page however tall the first one is. The
// print has the last word: if the document takes more than one page all the
// same, a taller one is tried, and if that does not help either, the PDF keeps
// all the pages rather than lose what is on them. So does a document taller
// than the tallest page Chromium prints.
func printSinglePage(ctx context.Context, logger *slog.Logger, outputPath string, options PdfOptions, disableJavaScript bool) error {
	err := emulatePrint(ctx, options)
	if err != nil {
		return err
	}

	err = loadLazyImagesActionFunc(logger).Do(ctx)
	if err != nil {
		return err
	}

	var hasPageRules bool
	err = evaluateApart(ctx, removePageBreaksScript, &hasPageRules)
	if err != nil {
		return fmt.Errorf("remove page breaks: %w", err)
	}

	box := requestedBox(options)
	if hasPageRules {
		box, err = styledBox(ctx, logger, outputPath, options)
		if err != nil {
			return fmt.Errorf("read the page the stylesheets set: %w", err)
		}
	}

	var removed bool
	err = evaluateApart(ctx, removePageNamesScript, &removed)
	if err != nil {
		return fmt.Errorf("remove page names: %w", err)
	}

	box, err = fitContent(ctx, logger, box, options, disableJavaScript)
	if err != nil {
		return err
	}

	return printOnePage(ctx, logger, outputPath, options, box)
}

// emulatePrint makes the page use the media it prints with.
func emulatePrint(ctx context.Context, options PdfOptions) error {
	if options.EmulatedMediaType != "" {
		return nil
	}

	err := setEmulatedMedia(ctx, "print", options.EmulatedMediaFeatures)
	if err != nil {
		return fmt.Errorf("emulate print: %w", err)
	}

	return nil
}

// requestedBox returns the page options ask for. Chromium turns the paper for
// a landscape page, not its margins.
func requestedBox(options PdfOptions) pageBox {
	box := pageBox{
		width:        options.PaperWidth,
		height:       options.PaperHeight,
		marginTop:    options.MarginTop,
		marginRight:  options.MarginRight,
		marginBottom: options.MarginBottom,
		marginLeft:   options.MarginLeft,
	}
	if options.Landscape {
		box.width, box.height = box.height, box.width
	}

	return box
}

// pageAreaURI is the address of the link [addPageAreaScript] adds.
const pageAreaURI = "https://page-area.invalid/"

// pageAreaPattern reads from a PDF of Chromium the rectangle of the link to
// pageAreaURI, in points.
var pageAreaPattern = regexp.MustCompile(`/Rect \[([-\d.]+) ([-\d.]+) ([-\d.]+) ([-\d.]+)\]\s*/A <<[^<>]*/URI \(` + regexp.QuoteMeta(pageAreaURI) + `\)`)

// styledBox returns the page with the size and the margins the @page rules of
// the document give it. A script cannot read these rules in a stylesheet from
// another origin, such as any file next to an uploaded page, and Chromium
// tells the result only by printing: it prints one page with a link as large
// as the area between the margins.
func styledBox(ctx context.Context, logger *slog.Logger, outputPath string, options PdfOptions) (pageBox, error) {
	box := requestedBox(options)
	box.cssRules = true

	// No stylesheet asks for that paper by chance: a page of another size has
	// the one of a stylesheet.
	const odd = 0.37
	paperWidth, paperHeight := options.PaperWidth+odd, options.PaperHeight+odd

	var added bool
	err := evaluateApart(ctx, addPageAreaScript, &added)
	if err != nil {
		return box, fmt.Errorf("add link: %w", err)
	}

	probePath := outputPath + ".area"
	defer removeFile(ctx, logger, probePath)

	probe := printParams(options).
		WithPaperWidth(paperWidth).
		WithPaperHeight(paperHeight).
		WithPreferCSSPageSize(true).
		WithScale(1).
		WithPageRanges("1").
		WithPrintBackground(false).
		WithGenerateTaggedPDF(false).
		WithGenerateDocumentOutline(false)
	err = printTo(ctx, logger, probePath, probe)
	if err != nil {
		return box, err
	}

	err = evaluateApart(ctx, removePageAreaScript, &added)
	if err != nil {
		return box, fmt.Errorf("remove link: %w", err)
	}

	content, err := os.ReadFile(probePath)
	if err != nil {
		return box, fmt.Errorf("read print: %w", err)
	}

	width, height, ok := mediaBox(content)
	if !ok {
		return box, errors.New("the print has no page size")
	}

	const tolerance = 0.01
	same := func(a, b float64) bool { return math.Abs(a-b) < tolerance }

	if options.Landscape {
		paperWidth, paperHeight = paperHeight, paperWidth
	}
	switch {
	case same(width, paperWidth) && same(height, paperHeight):
		// The stylesheets set no size.
	case same(width, paperHeight) && same(height, paperWidth):
		// They set the orientation alone.
		box.width, box.height = box.height, box.width
	case options.PreferCssPageSize:
		box.width, box.height, box.cssSize = width, height, true
	}

	match := pageAreaPattern.FindSubmatch(content)
	if match == nil {
		logger.DebugContext(ctx, "the print does not tell the margins of the stylesheets")
		return box, nil
	}

	var area [4]float64
	for i := range area {
		area[i], err = strconv.ParseFloat(string(match[i+1]), 64)
		if err != nil {
			return box, fmt.Errorf("read margins: %w", err)
		}
		area[i] /= pointsPerInch
	}
	box.knowsMargins = true
	for _, margin := range []struct {
		target *float64
		read   float64
	}{
		{&box.marginLeft, area[0]},
		{&box.marginBottom, area[1]},
		{&box.marginRight, width - area[2]},
		{&box.marginTop, height - area[3]},
	} {
		// Chromium rounds the link to the pixel.
		if math.Abs(*margin.target-margin.read) > 1.0/pixelsPerInch {
			*margin.target = max(margin.read, 0)
		}
	}

	return box, nil
}

// pointsPerInch is how many PDF points an inch holds.
const pointsPerInch = 72

// mediaBoxPattern reads the size of a page from a PDF of Chromium, in points.
var mediaBoxPattern = regexp.MustCompile(`/MediaBox \[0 0 ([\d.]+) ([\d.]+)\]`)

// mediaBox returns the size of the first page of a PDF of Chromium, in inches.
func mediaBox(content []byte) (width, height float64, ok bool) {
	match := mediaBoxPattern.FindSubmatch(content)
	if match == nil {
		return 0, 0, false
	}

	width, errWidth := strconv.ParseFloat(string(match[1]), 64)
	height, errHeight := strconv.ParseFloat(string(match[2]), 64)

	return width / pointsPerInch, height / pointsPerInch, errWidth == nil && errHeight == nil
}

// fitContent returns box with the height the document needs, laid out in its
// width. The size a stylesheet gives the page is the least it gets.
func fitContent(ctx context.Context, logger *slog.Logger, box pageBox, options PdfOptions, disableJavaScript bool) (pageBox, error) {
	window, err := measureContent(ctx)
	if err != nil {
		return box, err
	}

	// The document takes the width it takes in the window, and the paper
	// follows: a table wider than any paper stays whole.
	// See https://github.com/gotenberg/gotenberg/issues/1390.
	fitsWidth := options.Landscape && !box.cssSize && box.width > box.height
	if fitsWidth {
		box.width = window.width/pixelsPerInch + box.marginLeft + box.marginRight
	}

	pixels := pixelsPerInch / options.Scale
	width := math.Floor(box.contentWidth() * pixels)
	if width < 1 || width > maxDeviceSide {
		// Chromium refuses such a page, and says why.
		return box, nil
	}

	// What takes the height of the viewport, such as a cover of 100vh, gets
	// the one of the window, or of the page a stylesheet sets.
	height := window.viewportHeight
	if box.cssSize {
		height = int64(max(math.Floor(box.contentHeight()*pixels), 1))
	}

	l := layout{logger: logger, deviceScaleFactor: options.DeviceScaleFactor, settles: !disableJavaScript}

	size, err := l.in(ctx, int64(width), height)
	if err != nil {
		return box, err
	}

	shrink := 1.0
	if size.width > width {
		wider := math.Ceil(size.width)
		if fitsWidth {
			box.width = wider/pixels + box.marginLeft + box.marginRight
		} else {
			wider = min(wider, math.Floor(maxPrintShrink*width))
			shrink = width / wider
		}

		size, err = l.in(ctx, int64(min(wider, maxDeviceSide)), height)
		if err != nil {
			return box, err
		}
	}

	size, err = l.withoutViewportHeights(ctx, size)
	if err != nil {
		return box, err
	}

	if box.cssSize && size.height <= float64(size.viewportHeight) {
		return box, nil
	}
	box.height = min(size.height*shrink/pixels+box.marginTop+box.marginBottom, max(box.height, maxPageHeight))

	return box, nil
}

// measureContent returns the size of the document.
func measureContent(ctx context.Context) (contentSize, error) {
	var metrics page.GetLayoutMetricsReturns
	err := cdp.Execute(ctx, page.CommandGetLayoutMetrics, nil, &metrics)
	if err != nil {
		return contentSize{}, fmt.Errorf("get layout metrics: %w", err)
	}

	return contentSize{
		width:          metrics.CSSContentSize.Width,
		height:         metrics.CSSContentSize.Height,
		viewportWidth:  metrics.CSSLayoutViewport.ClientWidth,
		viewportHeight: metrics.CSSLayoutViewport.ClientHeight,
	}, nil
}

// layout lays the document out in viewports of other sizes.
type layout struct {
	logger            *slog.Logger
	deviceScaleFactor float64
	// settles tells that scripts run: those that draw for the size of the
	// viewport, such as charts, get the time to draw again.
	settles bool
}

// in returns the size of the document in a viewport.
func (l layout) in(ctx context.Context, width, height int64) (contentSize, error) {
	err := l.resize(ctx, width, height)
	if err != nil {
		return contentSize{}, err
	}

	if l.settles {
		var settled bool
		err = evaluateApart(ctx, settleScript, &settled)
		if err != nil {
			return contentSize{}, fmt.Errorf("wait for the page to draw: %w", err)
		}
	}

	return measureContent(ctx)
}

func (l layout) resize(ctx context.Context, width, height int64) error {
	err := emulation.SetDeviceMetricsOverride(width, height, l.deviceScaleFactor, false).Do(ctx)
	if err != nil {
		return fmt.Errorf("set device metrics override: %w", err)
	}

	return nil
}

// withoutViewportHeights returns the size of the document once nothing in it
// depends on the height of the viewport. In print, that height is the one of
// the page: a cover of 100vh would fill the page, however tall, and leave no
// room for the rest. The elements keep the height they have now.
func (l layout) withoutViewportHeights(ctx context.Context, size contentSize) (contentSize, error) {
	tall := int64(math.Ceil(size.height))
	if tall <= size.viewportHeight || tall > maxDeviceSide {
		return size, nil
	}

	err := l.resize(ctx, size.viewportWidth, tall)
	if err != nil {
		return size, err
	}
	taller, err := measureContent(ctx)
	if err != nil {
		return size, err
	}

	err = l.resize(ctx, size.viewportWidth, size.viewportHeight)
	if err != nil {
		return size, err
	}
	if taller.height <= float64(tall) {
		return size, nil
	}

	l.logger.DebugContext(ctx, "the document depends on the height of the viewport, keep its present heights")

	// The script reads the styles in one viewport, then in the other, and sets
	// what differs.
	for _, step := range []struct {
		script string
		height int64
	}{
		{script: noteHeightsScript, height: tall},
		{script: noteTallHeightsScript, height: size.viewportHeight},
		{script: keepHeightsScript, height: size.viewportHeight},
	} {
		var done bool
		err = evaluateApart(ctx, step.script, &done)
		if err != nil {
			return size, fmt.Errorf("keep the heights: %w", err)
		}
		err = l.resize(ctx, size.viewportWidth, step.height)
		if err != nil {
			return size, err
		}
	}

	return l.in(ctx, size.viewportWidth, size.viewportHeight)
}

// printOnePage prints the document on the page box describes. It prints again
// on a taller page if the document takes more than one, and keeps all the
// pages if that is not enough.
func printOnePage(ctx context.Context, logger *slog.Logger, outputPath string, options PdfOptions, box pageBox) error {
	pages, err := printBox(ctx, logger, outputPath, options, box)
	if err != nil {
		return err
	}

	retryPath := outputPath + ".retry"
	defer removeFile(ctx, logger, retryPath)

	tried := box.height
	content := box.contentHeight()
	for _, taller := range []float64{
		// The document lacks a few lines most often.
		content*1.05 + 0.5,
		// As tall as all the pages together.
		content*float64(pages) + 0.5,
	} {
		if pages == 1 {
			return nil
		}

		retry := box
		retry.height = min(box.height+taller-content, maxPageHeight)
		if retry.height <= tried {
			break
		}
		tried = retry.height
		logger.DebugContext(ctx, fmt.Sprintf("the document takes %d pages %.2f inches tall, print it on one %.2f inches tall", pages, box.height, retry.height))

		retryPages, err := printBox(ctx, logger, retryPath, options, retry)
		if ctx.Err() == nil && err != nil {
			// The first print is good, even on several pages.
			logger.WarnContext(ctx, fmt.Sprintf("print on a taller page: %s", err))
			break
		}
		if err != nil {
			return err
		}
		if retryPages > 1 {
			continue
		}

		err = os.Rename(retryPath, outputPath)
		if err != nil {
			return fmt.Errorf("keep the taller page: %w", err)
		}

		return nil
	}

	if pages > 1 {
		logger.WarnContext(ctx, fmt.Sprintf("the document does not fit on a single page: the PDF keeps its %d pages", pages))
		if options.OnWarning != nil {
			options.OnWarning(WarningSinglePageSplit)
		}
	}

	return nil
}

// printBox prints the document on pages like box, and returns how many it
// takes.
func printBox(ctx context.Context, logger *slog.Logger, outputPath string, options PdfOptions, box pageBox) (int, error) {
	if box.cssRules {
		// The stylesheets have the last word on the size.
		declarations := fmt.Sprintf("size: %gin %gin !important;", box.width, box.height)
		if box.knowsMargins {
			declarations += fmt.Sprintf(" margin: %gin %gin %gin %gin !important;", box.marginTop, box.marginRight, box.marginBottom, box.marginLeft)
		}

		var set bool
		err := evaluateApart(ctx, fmt.Sprintf(setPageScript, declarations), &set)
		if err != nil {
			return 0, fmt.Errorf("set the size of the page: %w", err)
		}
	}

	paperWidth, paperHeight := box.width, box.height
	if options.Landscape && !box.cssRules {
		paperWidth, paperHeight = paperHeight, paperWidth
	}

	params := printParams(options).
		WithLandscape(options.Landscape && !box.cssRules).
		WithPaperWidth(paperWidth).
		WithPaperHeight(paperHeight).
		WithPageRanges("").
		WithPreferCSSPageSize(box.cssRules)

	err := printTo(ctx, logger, outputPath, params)
	if err != nil {
		return 0, err
	}

	return countPages(ctx, outputPath)
}

// countPages returns the number of pages of the PDF at path.
func countPages(ctx context.Context, path string) (int, error) {
	r, err := litho.OpenFile(ctx, path)
	if err != nil {
		return 0, fmt.Errorf("open print: %w", err)
	}
	defer func() { _ = r.Close() }()

	pages, err := r.PageCount(ctx)
	if err != nil {
		return 0, fmt.Errorf("count pages: %w", err)
	}

	return pages, nil
}

// removeFile removes the file at path, if any.
func removeFile(ctx context.Context, logger *slog.Logger, path string) {
	err := os.Remove(path)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		logger.ErrorContext(ctx, fmt.Sprintf("remove temporary print: %s", err))
	}
}
