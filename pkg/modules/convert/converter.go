package convert

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"slices"

	"github.com/gotenberg/litho/pkg/models"
	litho "github.com/gotenberg/litho/pkg/pdf"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"

	"github.com/gotenberg/gotenberg/v9/pkg/gotenberg"
	"github.com/gotenberg/gotenberg/v9/pkg/modules/api"
	"github.com/gotenberg/gotenberg/v9/pkg/modules/pdf"
)

// converter converts one document at a time for each caller, as many callers
// at once as its queue lets through.
type converter struct {
	queue       *gotenberg.Queue
	processor   *pdf.Processor
	outbound    gotenberg.OutboundPolicy
	limits      models.Limits
	memory      gotenberg.Limit
	imagePixels gotenberg.Limit

	// libreOffice tells whether this instance has the LibreOffice route, which
	// reads more formats.
	libreOffice bool
}

// source is a document to convert.
type source struct {
	// filename names the document in the messages and in the logs.
	filename string

	// format names its format in the traces.
	format string

	// path is the file of the document. Empty stands for an empty document.
	path string

	// from makes the conversion of the document src reads.
	from func(src io.Reader) *litho.Conversion
}

// base returns the options every conversion of a request takes.
func (c *converter) base(ctx *api.Context) []litho.ConvertOption {
	return []litho.ConvertOption{
		litho.WithConvertLimits(c.limits),
		litho.WithConvertLogger(ctx.Log()),
		litho.WithConvertTempDir(ctx.DirPath()),
	}
}

// convert writes the PDF of src to outputPath. It waits for its turn, then for
// its memory. What the PDF lacks goes to the logs and to the warnings of the
// output.
func (c *converter) convert(ctx *api.Context, src source, outputPath string, o *commonOptions) error {
	var report *models.ConvertReport

	err := c.queue.Run(ctx, func() (err error) {
		spanCtx, span := gotenberg.Tracer().Start(ctx, "convert.document",
			trace.WithSpanKind(trace.SpanKindInternal),
			trace.WithAttributes(attribute.String("gotenberg.convert.format", src.format)),
		)
		defer func() {
			if report != nil {
				span.SetAttributes(attribute.Int("gotenberg.convert.page.count", report.Pages))
			}
			if err != nil {
				_ = gotenberg.SetSpanStatus(span, loggedError{err}, errorType(err))
			}
			span.End()
		}()

		report, err = c.write(spanCtx, src, outputPath)
		if err != nil {
			return err
		}

		fonts := missingFonts(report)
		if len(fonts) > 0 && o.failOnMissingFonts {
			return &missingFontsError{fonts: fonts}
		}

		return nil
	})
	if err != nil {
		return err
	}

	c.warn(ctx, src.filename, report)

	return nil
}

// write converts src with the memory all requests share.
func (c *converter) write(ctx context.Context, src source, outputPath string) (_ *models.ConvertReport, err error) {
	// litho starts a conversion again when an older one needs its memory: it
	// reads the source again from its start.
	in := io.Reader(io.NewSectionReader(emptyReader{}, 0, 0))
	if src.path != "" {
		f, err := os.Open(src.path)
		if err != nil {
			return nil, fmt.Errorf("open document: %w", err)
		}
		defer func() { _ = f.Close() }()
		in = f
	}

	out, err := os.Create(outputPath)
	if err != nil {
		return nil, fmt.Errorf("create output file: %w", err)
	}
	defer func() {
		errClose := out.Close()
		if errClose != nil {
			err = errors.Join(err, fmt.Errorf("close output file: %w", errClose))
		}
	}()

	return src.from(in).WriteTo(c.processor.ShareMemory(ctx), out)
}

// emptyReader is the source of an empty document.
type emptyReader struct{}

func (emptyReader) ReadAt([]byte, int64) (int, error) { return 0, io.EOF }

// missingFonts returns the fonts of a document that other fonts, of other
// widths, replace.
func missingFonts(report *models.ConvertReport) []string {
	var fonts []string
	for _, font := range report.MissingFonts {
		if !font.Compatible {
			fonts = append(fonts, font.Family)
		}
	}

	return fonts
}

// warn logs what the PDF lacks, one record for each kind of loss, and lists the
// kinds in the warnings of the output.
func (c *converter) warn(ctx *api.Context, filename string, report *models.ConvertReport) {
	logger := ctx.Log().With(slog.String("filename", filename))

	var codes []string
	first := make(map[string]string)
	count := make(map[string]int)
	for _, warning := range report.Warnings {
		code := string(warning.Code)
		if !slices.Contains(codes, code) {
			codes = append(codes, code)
			first[code] = warning.Message
		}
		count[code]++
	}

	for _, code := range codes {
		logger.WarnContext(ctx, fmt.Sprintf("the PDF differs from the document: %s", redacted(first[code])),
			slog.String("code", code),
			slog.Int("count", count[code]),
		)
	}

	fonts := missingFonts(report)
	if len(fonts) > 0 {
		codes = append(codes, api.WarningMissingFonts)
		logger.WarnContext(ctx, "the document uses fonts that are not installed, drawn with replacement fonts",
			slog.String("code", api.WarningMissingFonts),
			slog.Any("fonts", fonts),
		)
	}

	ctx.AddWarnings(codes...)
	logger.DebugContext(ctx, fmt.Sprintf("converted to a PDF of %d page(s)", report.Pages))
}
