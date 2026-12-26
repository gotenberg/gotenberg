package pdf

import (
	"bufio"
	"fmt"
	"image"
	"image/jpeg"
	"image/png"
	"os"
	"path/filepath"
	"strings"

	litho "github.com/gotenberg/litho/pkg/pdf"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"

	"github.com/gotenberg/gotenberg/v9/pkg/gotenberg"
	"github.com/gotenberg/gotenberg/v9/pkg/modules/api"
)

// render draws the pages s selects of each document as images, and returns
// their paths, document after document, page after page. A document named
// invoice.pdf gives invoice_1.png, invoice_2.png, and so on, numbered by page.
func (p *Processor) render(ctx *api.Context, s *renderStage, docs []document, password string, outcome *runOutcome) ([]string, error) {
	images := make([][]string, len(docs))

	err := p.forEachInputPathIndexed(ctx, documentPaths(docs), func(i int, _ string) error {
		var err error
		images[i], err = p.renderOne(ctx, s, docs[i], password, outcome)
		if err != nil {
			return &stageError{op: s.op(), filename: docs[i].filename, err: err}
		}

		return nil
	})
	if err != nil {
		return nil, err
	}

	var out []string
	for _, paths := range images {
		out = append(out, paths...)
	}

	return out, nil
}

func (p *Processor) renderOne(ctx *api.Context, s *renderStage, d document, password string, outcome *runOutcome) (_ []string, err error) {
	spanCtx, span := gotenberg.Tracer().Start(ctx, "pdf.render",
		trace.WithAttributes(attribute.String("gotenberg.pdf.render.format", s.format())),
	)
	defer func() {
		_ = gotenberg.SetSpanStatus(span, err, errorType(err))
		span.End()
	}()

	r, err := p.open(spanCtx, ctx.Log(), d.path, password)
	if err != nil {
		return nil, err
	}
	defer func() { _ = r.Close() }()

	pageCount, err := r.PageCount(spanCtx)
	if err != nil {
		return nil, fmt.Errorf("count pages: %w", err)
	}

	pages, err := selectedPages(s.Pages, pageCount)
	if err != nil {
		return nil, err
	}

	span.SetAttributes(attribute.Int("gotenberg.pdf.render.page.count", len(pages)))

	opts := []litho.RenderOption{litho.WithRenderDPI(float64(s.dpi()))}
	if p.renderFonts != nil {
		opts = append(opts, p.renderFonts)
	}
	base := strings.TrimSuffix(d.filename, filepath.Ext(d.filename))
	paths := make([]string, 0, len(pages))

	var reduced, missing int

	// One page at a time: a page's raster is the memory a render holds.
	for _, page := range pages {
		path := ctx.GeneratePath("." + s.format())

		var writeErr error
		report, err := r.RenderPageReport(spanCtx, page, func(img image.Image) error {
			writeErr = writeImage(path, img, s)
			return writeErr
		}, opts...)
		if writeErr != nil {
			return nil, fmt.Errorf("write page %d: %w", page, writeErr)
		}
		if err != nil {
			return nil, inputError(fmt.Sprintf("render page %d", page), err)
		}
		if report.ImagesOverBudget > 0 {
			return nil, &stageInputError{message: fmt.Sprintf("page %d has %d image(s) too large to draw; send smaller images, or raise %s, or %s", page, report.ImagesOverBudget, raise("pdf-max-image-pixels", p.configured.imagePixels), raise("pdf-max-stream-bytes", p.configured.stream))}
		}

		reduced += report.ReducedImages
		missing += report.PlaceholderGlyphs

		ctx.RegisterDiskPath(path, fmt.Sprintf("%s_%d.%s", base, page, s.format()))
		paths = append(paths, path)
	}

	limit := raise("pdf-max-image-pixels", p.configured.imagePixels)
	err = outcome.refusePictures(reduced, limit)
	if err != nil {
		return nil, err
	}

	outcome.warn(spanCtx, ctx.Log(), s.op(), d.filename, warningImageReduced, reduced, "images past "+limit+" drawn at the resolution of their page")
	outcome.warn(spanCtx, ctx.Log(), s.op(), d.filename, warningMissingGlyph, missing, "glyphs drawn as boxes, as the PDF does not embed their font and none installed replaces it")

	return paths, nil
}

// writeImage encodes img into a new file at path, in the format s selects.
func writeImage(path string, img image.Image, s *renderStage) error {
	f, err := os.Create(path)
	if err != nil {
		return fmt.Errorf("create image file: %w", err)
	}

	w := bufio.NewWriter(f)

	if s.format() == "jpeg" {
		err = jpeg.Encode(w, img, &jpeg.Options{Quality: s.quality()})
	} else {
		err = png.Encode(w, img)
	}

	if err == nil {
		err = w.Flush()
	}

	closeErr := f.Close()
	if err != nil {
		return fmt.Errorf("encode image: %w", err)
	}

	if closeErr != nil {
		return fmt.Errorf("close image file: %w", closeErr)
	}

	return nil
}

// dpi returns the resolution, litho's default when unset.
func (s *renderStage) dpi() int {
	if s.Dpi == nil {
		return litho.DefaultRenderDPI
	}

	return *s.Dpi
}

// format returns the image format, png when unset.
func (s *renderStage) format() string {
	if s.Format == "" {
		return "png"
	}

	return s.Format
}

// quality returns the jpeg quality, 100 when unset.
func (s *renderStage) quality() int {
	if s.Quality == nil {
		return 100
	}

	return *s.Quality
}
