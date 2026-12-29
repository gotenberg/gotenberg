package api

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/alexliesenfeld/health"
	"github.com/gotenberg/litho/pkg/models"
	litho "github.com/gotenberg/litho/pkg/pdf"
	flag "github.com/spf13/pflag"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
	semconv "go.opentelemetry.io/otel/semconv/v1.45.0"
	"go.opentelemetry.io/otel/trace"

	"github.com/gotenberg/gotenberg/v9/pkg/gotenberg"
	"github.com/gotenberg/gotenberg/v9/pkg/modules/api"
)

func init() {
	gotenberg.MustRegisterModule(new(Api))
}

var (
	// ErrInvalidPdfFormats happens if LibreOffice cannot handle the PDF
	// formats option.
	ErrInvalidPdfFormats = errors.New("invalid PDF formats")

	// ErrLoadFailed happens when LibreOffice cannot load the document: it is
	// corrupted, its extension does not match its format, or it is encrypted
	// and no password was given.
	ErrLoadFailed = errors.New("load failed")

	// ErrInvalidPassword happens when LibreOffice rejects the password given
	// for an encrypted document.
	ErrInvalidPassword = errors.New("invalid password")

	// ErrMarginsTooLarge happens when the margins leave no room for the content
	// on a page of the document.
	ErrMarginsTooLarge = errors.New("margins too large")

	// ErrUnknownSheet happens when [Options.Sheets] or [Options.SheetNumbers]
	// selects a sheet the workbook does not have.
	ErrUnknownSheet = errors.New("unknown sheet")

	// ErrRepeatRowsTooLarge happens when the repeated rows leave no room for
	// the others on a page of the document.
	ErrRepeatRowsTooLarge = errors.New("repeated rows too large")

	// ErrSaveFailed happens when LibreOffice loads the document but cannot
	// export it to PDF, for instance with a page range the document does not
	// have.
	ErrSaveFailed = errors.New("save failed")

	// ErrCrashed happens when LibreOffice exits during a conversion. The same
	// conversion often succeeds once LibreOffice restarts.
	// See https://github.com/gotenberg/gotenberg/issues/639.
	ErrCrashed = errors.New("LibreOffice crashed")

	// ErrMemoryLimitExceeded happens when a conversion runs out of memory:
	// LibreOffice holds more than --libreoffice-max-memory (env
	// LIBREOFFICE_MAX_MEMORY) allows or, without it, brings the container
	// close to its memory limit, or the container ran out of memory meanwhile.
	// Gotenberg kills LibreOffice, and a retry would run out again.
	ErrMemoryLimitExceeded = errors.New("LibreOffice exceeded its memory limit")
)

// The codes of the warnings about DownscaleImagesTo, in [api.WarningsHeader].
const (
	WarningPicturesDownscaled    = "pictures-downscaled"
	WarningPicturesNotDownscaled = "pictures-not-downscaled"
)

// PicturesNotDownscaledError happens when [Options.FailOnLimitReached] is set
// and pictures larger than [Options.DownscaleImagesTo] stay as they are.
type PicturesNotDownscaledError struct {
	// Count is the number of such pictures.
	Count int
}

// Error implements the error interface.
func (e *PicturesNotDownscaledError) Error() string {
	return fmt.Sprintf("%d pictures cannot be downscaled", e.Count)
}

// MissingFontsError happens when [Options.FailOnMissingFonts] is set and
// LibreOffice drew some of the document's fonts with other fonts, as they are
// not installed.
type MissingFontsError struct {
	// Fonts lists the missing font families, sorted.
	Fonts []string
}

// Error implements the error interface.
func (e *MissingFontsError) Error() string {
	return "missing fonts: " + strings.Join(e.Fonts, ", ")
}

// UnknownSheetError tells which sheet a workbook does not have. It matches
// [ErrUnknownSheet].
type UnknownSheetError struct {
	// Detail names the sheet, such as "the workbook has no sheet 7: it has 3".
	Detail string
}

// Error implements the error interface.
func (e *UnknownSheetError) Error() string {
	return fmt.Sprintf("%s: %s", ErrUnknownSheet, e.Detail)
}

// Unwrap returns [ErrUnknownSheet].
func (e *UnknownSheetError) Unwrap() error {
	return ErrUnknownSheet
}

// MemoryLimitError tells which memory limit a conversion ran into. It matches
// [ErrMemoryLimitExceeded].
type MemoryLimitError struct {
	// Detail tells how much memory was held, and how much is allowed.
	Detail string
}

// Error implements the error interface.
func (e *MemoryLimitError) Error() string {
	return fmt.Sprintf("%s: %s", ErrMemoryLimitExceeded, e.Detail)
}

// Unwrap returns [ErrMemoryLimitExceeded].
func (e *MemoryLimitError) Unwrap() error {
	return ErrMemoryLimitExceeded
}

// Api is a module that provides a [Converter] backed by LibreOffice.
type Api struct {
	disabled  bool
	autoStart bool
	args      libreOfficeArguments

	logger      *slog.Logger
	libreOffice libreOffice
	supervisor  gotenberg.ProcessSupervisor

	version     string
	versionOnce sync.Once

	lokVersion     string
	lokVersionOnce sync.Once

	pdfOutputSizeCounter metric.Int64Histogram
	crashRetriesCounter  metric.Int64Counter
}

// The PDF/A formats LibreOffice exports natively.
const (
	// PdfA1b represents the PDF/A-1b format.
	PdfA1b string = "PDF/A-1b"

	// PdfA2b represents the PDF/A-2b format.
	PdfA2b string = "PDF/A-2b"

	// PdfA3b represents the PDF/A-3b format.
	PdfA3b string = "PDF/A-3b"

	// PdfA4 represents the PDF/A-4 format.
	PdfA4 string = "PDF/A-4"
)

// PdfFormats specifies the formats LibreOffice exports natively.
type PdfFormats struct {
	// PdfA is one of [PdfA1b], [PdfA2b], [PdfA3b] or [PdfA4], or empty.
	PdfA string

	// PdfUa enables PDF/UA (Universal Accessibility) compliance.
	PdfUa bool
}

// Options gathers available options when converting a document to PDF.
// See: https://help.libreoffice.org/latest/en-US/text/shared/guide/pdf_params.html.
type Options struct {
	// Password specifies the password for opening the source file.
	Password string // #nosec

	// Locale is a BCP 47 language tag, such as en-AU, that formats the
	// document's locale-dependent content: built-in date, number and currency
	// formats, date fields, and the fallback paper size of a document that
	// sets none. Empty follows the system locale.
	Locale string

	// Landscape allows changing the orientation of the resulting PDF.
	Landscape bool

	// PaperWidth and PaperHeight set the page size of every page, in inches.
	// Zero keeps the document's own page size. A slide or a drawing shrinks to
	// fit the page, centered, and never grows.
	PaperWidth  float64
	PaperHeight float64

	// KeepPageOrientation turns the paper to the orientation of each page of
	// the document. Without it, every page takes the paper as it is. Landscape
	// wins over it.
	KeepPageOrientation bool

	// MarginTop, MarginRight, MarginBottom and MarginLeft set the distance from
	// the edges of the page to its content, in inches, on every page of a
	// spreadsheet or a text document. nil keeps the document's own margin,
	// while 0 is a margin. A header or a footer stays at its own distance from
	// the edge while it fits, moves toward the edge otherwise, and then pushes
	// the content. The conversion fails with [ErrMarginsTooLarge] when a page
	// has no room left.
	MarginTop    *float64
	MarginRight  *float64
	MarginBottom *float64
	MarginLeft   *float64

	// FitToPagesWide and FitToPagesTall shrink each sheet of a spreadsheet to
	// at most that many pages across and down, 1 to 32767, in place of the
	// document's own scale. The smaller scale wins, and a sheet is never
	// enlarged. nil means as many pages as the sheet needs, or the document's
	// own scale when both are nil. LibreOffice does not shrink under 10%.
	// SinglePageSheets excludes them.
	FitToPagesWide *int
	FitToPagesTall *int

	// CSVSeparators lists the characters that separate the cells of a .csv or a
	// .tsv document. Empty means the comma, the semicolon and the tab for a
	// .csv, and the tab for a .tsv.
	CSVSeparators string

	// CSVAsText prints the cells of a .csv or a .tsv document as it has them,
	// instead of reading numbers, dates and formulas.
	CSVAsText bool

	// RepeatRows prints that many rows from the top of each sheet on every page
	// of it, 1 to 1048576, in place of the rows the workbook repeats. nil keeps
	// these. SinglePageSheets excludes it.
	RepeatRows *int

	// PrintGridlines prints the lines between the cells, and PrintHeadings the
	// column letters and the row numbers. nil keeps the workbook's own setting.
	// SinglePageSheets excludes true.
	PrintGridlines *bool
	PrintHeadings  *bool

	// Recalculate computes the formulas of a workbook again, instead of
	// printing the results it stores. A formula LibreOffice cannot compute
	// keeps its stored result.
	Recalculate bool

	// PageRanges allows selecting the pages to convert.
	PageRanges string

	// UpdateIndexes specifies whether to update the indexes before conversion,
	// keeping in mind that doing so might result in missing links in the final
	// PDF.
	UpdateIndexes bool

	// ExportFormFields specifies whether form fields are exported as widgets
	// or only their fixed print representation is exported.
	ExportFormFields bool

	// AllowDuplicateFieldNames specifies whether multiple form fields exported
	// are allowed to have the same field name.
	AllowDuplicateFieldNames bool

	// ExportBookmarks specifies if bookmarks are exported to PDF.
	ExportBookmarks bool

	// ExportBookmarksToPdfDestination specifies that the bookmarks contained
	// in the source LibreOffice file should be exported to the PDF file as
	// Named Destination.
	ExportBookmarksToPdfDestination bool

	// ExportPlaceholders exports the placeholder fields visual markings only.
	// The exported placeholder is ineffective.
	ExportPlaceholders bool

	// ExportNotes specifies if notes are exported to PDF.
	ExportNotes bool

	// ExportNotesPages specifies if notes pages are exported to PDF.
	// Notes pages are available in Impress documents only.
	ExportNotesPages bool

	// ExportOnlyNotesPages exports the notes pages without the slides, whatever
	// ExportNotesPages says.
	ExportOnlyNotesPages bool

	// ExportNotesInMargin specifies if notes in the margin are exported to
	// PDF.
	ExportNotesInMargin bool

	// ShowTrackedChanges exports tracked changes (insertions and deletions)
	// as marked up. When false, the document is exported as if every change
	// were accepted.
	ShowTrackedChanges bool

	// FailOnMissingFonts fails the conversion with a [MissingFontsError] when
	// LibreOffice draws some of the document's fonts with other fonts, as
	// they are not installed. When false, the conversion goes on and logs a
	// warning. A metric-compatible replacement, such as Carlito for Calibri,
	// keeps the layout and does not count.
	FailOnMissingFonts bool

	// FailOnLimitReached fails the conversion with a
	// [PicturesNotDownscaledError] when DownscaleImagesTo is set and a larger
	// picture stays as it is. When false, the conversion goes on and warns.
	FailOnLimitReached bool

	// PdfLimits are the budgets Gotenberg reads the exported PDFs under, to
	// merge the parts of a document and to finish the PDF. A zero field takes
	// litho's default.
	PdfLimits models.Limits

	// OnWarning, when set, receives the code of what the conversion did other
	// than asked: [api.WarningMissingFonts], [WarningPicturesDownscaled] or
	// [WarningPicturesNotDownscaled]. It is called before [Converter.Pdf]
	// returns, and maybe more than once for a code.
	OnWarning func(code string)

	// ConvertOooTargetToPdfTarget specifies that the target documents with
	// .od[tpgs] extension will have that extension changed to .pdf when the
	// link is exported to PDF. The source document remains untouched.
	ConvertOooTargetToPdfTarget bool

	// ExportLinksRelativeFsys specifies that the file system related
	// hyperlinks (file:// protocol) present in the document will be exported
	// as relative to the source document location.
	ExportLinksRelativeFsys bool

	// ExportHiddenSlides exports, for LibreOffice Impress, slides that are not
	// included in slide shows.
	ExportHiddenSlides bool

	// SkipEmptyPages specifies that automatically inserted empty pages are
	// suppressed. This option is active only if storing Writer documents.
	SkipEmptyPages bool

	// AddOriginalDocumentAsStream specifies that a stream is inserted to the
	// PDF file which contains the original document for archiving purposes.
	AddOriginalDocumentAsStream bool

	// SinglePageSheets puts each sheet on one page of its size, whatever its
	// paper size and print ranges. An empty sheet has no page. PageRanges
	// numbers the sheets that print.
	SinglePageSheets bool

	// Sheets prints only the sheets of a workbook with these names, in the
	// order of the workbook, hidden ones included. The conversion fails with an
	// [UnknownSheetError] when the workbook lacks one.
	Sheets []string

	// SheetNumbers selects sheets as Sheets does, by their position in the
	// workbook, from 1, hidden sheets counted.
	SheetNumbers []int

	// ExportHiddenSheets prints the hidden sheets of a workbook too. It has no
	// effect with Sheets or SheetNumbers.
	ExportHiddenSheets bool

	// InitialView specifies how the PDF document should be displayed when
	// opened. 0 = neither outlines nor thumbnails, 1 = outline pane open,
	// 2 = thumbnail pane open.
	InitialView int

	// InitialPage specifies the page on which the PDF document should be
	// opened in the viewer.
	InitialPage int

	// Magnification specifies the action to be performed when the PDF document
	// is opened. 0 = default, 1 = fit entire page, 2 = fit page width,
	// 3 = fit visible, 4 = use zoom value from Zoom property.
	Magnification int

	// Zoom specifies the zoom level the PDF document is opened with. Only
	// used if Magnification is set to 4.
	Zoom int

	// PageLayout specifies the page layout when the document is opened.
	// 0 = default, 1 = single page, 2 = one column, 3 = two columns with the
	// first page on the right. LibreOffice writes no two columns layout with
	// the first page on the left.
	PageLayout int

	// ResizeWindowToInitialPage specifies that the PDF viewer window is
	// resized to show the whole initial page.
	ResizeWindowToInitialPage bool

	// CenterWindow specifies that the PDF viewer window is centered on the
	// screen.
	CenterWindow bool

	// OpenInFullScreenMode specifies that the PDF viewer window is opened
	// full screen.
	OpenInFullScreenMode bool

	// DisplayPDFDocumentTitle specifies that the document title is displayed
	// in the PDF viewer title bar.
	DisplayPDFDocumentTitle bool

	// HideViewerMenubar specifies whether to hide the PDF viewer menubar.
	HideViewerMenubar bool

	// HideViewerToolbar specifies whether to hide the PDF viewer toolbar.
	HideViewerToolbar bool

	// HideViewerWindowControls specifies whether to hide the PDF viewer
	// window controls.
	HideViewerWindowControls bool

	// UseTransitionEffects specifies that slide transitions are exported to
	// PDF. Only active for Impress documents.
	UseTransitionEffects bool

	// OpenBookmarkLevels specifies how many bookmark levels should be opened
	// in the reader. -1 = all levels, 1-10 = specific level.
	OpenBookmarkLevels int

	// LosslessImageCompression specifies if images are exported to PDF using
	// a lossless compression format like PNG or compressed using the JPEG
	// format.
	LosslessImageCompression bool

	// Quality specifies the quality of the JPG export. A higher value produces
	// a higher-quality image and a larger file. Between 1 and 100.
	Quality int

	// ReduceImageResolution specifies if the resolution of each image is
	// reduced to the resolution specified by the property MaxImageResolution.
	ReduceImageResolution bool

	// MaxImageResolution, if the property ReduceImageResolution is set to
	// true, tells if all images will be reduced to the given value in DPI.
	// Possible values are: 75, 150, 300, 600 and 1200.
	MaxImageResolution int

	// DownscaleImagesTo, when positive, shrinks the JPEG and PNG pictures of an
	// OOXML or ODF document to that many pixels on their longest side before
	// LibreOffice reads them, which bounds the memory a conversion needs. 0
	// keeps them as they are.
	DownscaleImagesTo int

	// PagesPerExport, when positive, exports a document of more pages in
	// parts of that many pages, each from a fresh load, then merges them.
	// LibreOffice keeps every picture it decodes until an export ends, so a
	// part bounds its memory to the pictures of its pages. Each part lays out
	// the whole document again, so a document whose pictures fit the memory
	// limit converts in one export, as do a spreadsheet and a text document
	// with SkipEmptyPages. For an OOXML or ODF document, an export of the
	// whole document with placeholder pictures counts the pages and gives
	// back the links from one part to another; in any other format, they are
	// lost. 0 converts in one export.
	PagesPerExport int

	// NativeWatermarkText specifies the text for a watermark to be drawn on
	// every page of the exported PDF file.
	// See https://help.libreoffice.org/latest/en-US/text/shared/guide/pdf_params.html.
	NativeWatermarkText string

	// NativeWatermarkColor specifies the color for the watermark text as a
	// decimal long value. Default is 8388223 (light green).
	NativeWatermarkColor int

	// NativeWatermarkFontHeight specifies the font size for the watermark text.
	NativeWatermarkFontHeight int

	// NativeWatermarkRotateAngle specifies the rotation angle for the watermark
	// text in tenths of a degree, counter-clockwise (e.g., 450 = 45°). nil
	// leaves the angle to LibreOffice, while 0 draws the text horizontally.
	NativeWatermarkRotateAngle *int

	// NativeWatermarkFontName specifies the font name for the watermark text.
	// Default is "Helvetica".
	NativeWatermarkFontName string

	// NativeTiledWatermarkText specifies the tiled watermark text.
	NativeTiledWatermarkText string

	// GenerateTaggedPdf specifies whether to generate a tagged (accessible)
	// PDF without declaring PDF/UA conformance. PdfFormats.PdfUa implies it.
	GenerateTaggedPdf bool

	// PdfFormats allows to convert the resulting PDF to PDF/A-1b, PDF/A-2b,
	// PDF/A-3b, PDF/A-4 and PDF/UA.
	PdfFormats PdfFormats
}

// String renders the options with the password masked, so that logging them
// never leaks it, and the options that can be unset by their value rather than
// their address.
func (o Options) String() string {
	// A distinct type drops the String method, avoiding infinite recursion.
	type plain Options
	if o.Password != "" {
		o.Password = "***"
	}

	set := o
	o.MarginTop, o.MarginRight, o.MarginBottom, o.MarginLeft = nil, nil, nil, nil
	o.FitToPagesWide, o.FitToPagesTall = nil, nil
	o.RepeatRows, o.PrintGridlines, o.PrintHeadings = nil, nil, nil
	o.NativeWatermarkRotateAngle = nil
	s := fmt.Sprintf("%+v", plain(o))

	s = withValue(s, "MarginTop", set.MarginTop)
	s = withValue(s, "MarginRight", set.MarginRight)
	s = withValue(s, "MarginBottom", set.MarginBottom)
	s = withValue(s, "MarginLeft", set.MarginLeft)
	s = withValue(s, "FitToPagesWide", set.FitToPagesWide)
	s = withValue(s, "FitToPagesTall", set.FitToPagesTall)
	s = withValue(s, "RepeatRows", set.RepeatRows)
	s = withValue(s, "PrintGridlines", set.PrintGridlines)
	s = withValue(s, "PrintHeadings", set.PrintHeadings)

	return withValue(s, "NativeWatermarkRotateAngle", set.NativeWatermarkRotateAngle)
}

// withValue replaces the nil that s shows for an option by its value, if any.
func withValue[T any](s, option string, value *T) string {
	if value == nil {
		return s
	}

	return strings.Replace(s, option+":<nil>", fmt.Sprintf("%s:%v", option, *value), 1)
}

// DefaultOptions returns the default values for Options.
func DefaultOptions() Options {
	return Options{
		Password:                        "",
		Landscape:                       false,
		PageRanges:                      "",
		UpdateIndexes:                   true,
		ExportFormFields:                true,
		AllowDuplicateFieldNames:        false,
		ExportBookmarks:                 true,
		ExportBookmarksToPdfDestination: false,
		ExportPlaceholders:              false,
		ExportNotes:                     false,
		ExportNotesPages:                false,
		ExportOnlyNotesPages:            false,
		ExportNotesInMargin:             false,
		ShowTrackedChanges:              false,
		FailOnMissingFonts:              false,
		ConvertOooTargetToPdfTarget:     false,
		ExportLinksRelativeFsys:         false,
		ExportHiddenSlides:              false,
		SkipEmptyPages:                  false,
		AddOriginalDocumentAsStream:     false,
		SinglePageSheets:                false,
		InitialView:                     0,
		InitialPage:                     1,
		Magnification:                   0,
		Zoom:                            100,
		PageLayout:                      0,
		ResizeWindowToInitialPage:       false,
		CenterWindow:                    false,
		OpenInFullScreenMode:            false,
		DisplayPDFDocumentTitle:         true,
		HideViewerMenubar:               false,
		HideViewerToolbar:               false,
		HideViewerWindowControls:        false,
		UseTransitionEffects:            true,
		OpenBookmarkLevels:              -1,
		LosslessImageCompression:        false,
		Quality:                         90,
		ReduceImageResolution:           false,
		MaxImageResolution:              300,
		NativeWatermarkText:             "",
		NativeWatermarkColor:            8388223,
		NativeWatermarkFontHeight:       0,
		NativeWatermarkRotateAngle:      nil,
		NativeWatermarkFontName:         "Helvetica",
		NativeTiledWatermarkText:        "",
		GenerateTaggedPdf:               false,
		PdfFormats: PdfFormats{
			PdfA:  "",
			PdfUa: false,
		},
	}
}

// Converter converts documents to PDF with LibreOffice.
type Converter interface {
	Pdf(ctx context.Context, logger *slog.Logger, inputPath, outputPath string, options Options) error
	Extensions() []string
}

// Provider is a module interface that exposes a method for creating a
// [Converter] for other modules.
//
//	func (m *YourModule) Provision(ctx *gotenberg.Context) error {
//		provider, _ := ctx.Module(new(libreofficeapi.Provider))
//		libreOffice, _      := provider.(api.Provider).LibreOffice()
//	}
type Provider interface {
	LibreOffice() (Converter, error)
}

// outboundScope tells what the LibreOffice outbound filter flags cover. The
// profile keeps LibreOffice from loading linked content: see
// [libreOfficeProxy].
const outboundScope = "LibreOffice requests only the bullet pictures the lists of an HTML document link, and the URLs a document's macros open once --libreoffice-enable-macros (LIBREOFFICE_ENABLE_MACROS) runs them; the images, the style sheets and other content an uploaded document links to never load"

// Descriptor returns a [Api]'s module descriptor.
func (a *Api) Descriptor() gotenberg.ModuleDescriptor {
	return gotenberg.ModuleDescriptor{
		ID: "libreoffice-api",
		FlagSet: func() *flag.FlagSet {
			fs := flag.NewFlagSet("api", flag.ExitOnError)
			fs.Int64("libreoffice-restart-after", 10, "Number of conversions after which LibreOffice will automatically restart. 0 never restarts it")
			gotenberg.AddLimitFlag(fs, "libreoffice-max-queue-size", gotenberg.LimitFlag{Unit: gotenberg.CountLimit, Default: "none", AllowNone: true, AllowNegative: true}, "Most requests LibreOffice holds, the running one included. Past it: 429. Give a number, or none")
			gotenberg.AddLimitFlag(fs, "libreoffice-max-memory", gotenberg.LimitFlag{Unit: gotenberg.SizeLimit, Default: "auto", AllowAuto: true, AllowNegative: true}, "Anonymous resident memory LibreOffice may hold during a conversion. Past it, Gotenberg kills LibreOffice, answers 422 and restarts it. Give a size such as 900MB or 1GiB. auto stops it just before the container's own limit, on cgroup v2: when the container comes within a 24th (128 MiB to 512 MiB) of the memory and swap it may use, so that a runaway conversion fails alone rather than getting the container OOM-killed")
			fs.Duration("libreoffice-idle-shutdown-timeout", 0, "Shutdown LibreOffice after being idle for the given duration. 0 keeps it running")
			fs.Bool("libreoffice-auto-start", false, "Automatically launch LibreOffice upon initialization if set to true; otherwise, LibreOffice will start at the time of the first conversion")
			fs.Duration("libreoffice-start-timeout", time.Duration(20)*time.Second, "Maximum duration to wait for LibreOffice to start or restart")
			fs.StringSlice("libreoffice-allow-list", []string{}, `Set the allowed URLs for the requests LibreOffice sends, using regular expressions - supports multiple values. `+outboundScope+`. A match bypasses --libreoffice-deny-private-ips (LIBREOFFICE_DENY_PRIVATE_IPS) and --libreoffice-deny-public-ips (LIBREOFFICE_DENY_PUBLIC_IPS), so terminate the host or the pattern also matches suffix hosts, for example ^https?://internal\.svc(:|/|$)`)
			fs.StringSlice("libreoffice-deny-list", []string{}, "Set the denied URLs for the requests LibreOffice sends, using regular expressions - supports multiple values. "+outboundScope+". An HTTPS request shows its host only: the list sees https://host/, so a rule that names a path cannot refuse it")
			fs.Bool("libreoffice-deny-private-ips", false, "Reject the requests LibreOffice sends whose host resolves to a non-public IP address (loopback, RFC1918, link-local, unique-local). "+outboundScope+". Enable on deployments that accept untrusted documents to mitigate SSRF against internal services")
			fs.Bool("libreoffice-deny-public-ips", false, "Reject the requests LibreOffice sends whose host resolves to a public IP address. "+outboundScope+". Enable on air-gapped or data-governed deployments to prevent outbound traffic from leaving a private network")
			fs.Bool("libreoffice-enable-macros", false, "Run the macros of the converted documents, including the ones bound to document events such as load. Macros run code inside the container: enable it only for trusted documents")
			fs.Bool("libreoffice-enable-environment-proxy", false, "Route LibreOffice outbound fetches through the proxy defined by the standard HTTP_PROXY, HTTPS_PROXY, and NO_PROXY variables, including credentials")
			gotenberg.AddModuleOutboundFlags(fs, "libreoffice", "the LibreOffice requests")

			return fs
		}(),
		New: func() gotenberg.Module { return new(Api) },
	}
}

// Provision sets the module properties.
func (a *Api) Provision(ctx *gotenberg.Context) error {
	flags := ctx.ParsedFlags()

	// Nothing of a disabled LibreOffice runs, so it needs none of what follows.
	a.disabled = flags.Disabled(gotenberg.FeatureLibreOffice)
	if a.disabled {
		return nil
	}

	a.autoStart = flags.MustBool("libreoffice-auto-start")

	libreOfficeBinPath, ok := os.LookupEnv("LIBREOFFICE_BIN_PATH")
	if !ok {
		return errors.New("LIBREOFFICE_BIN_PATH environment variable is not set")
	}

	lokBinPath, ok := os.LookupEnv("LOK_BIN_PATH")
	if !ok {
		return errors.New("LOK_BIN_PATH environment variable is not set")
	}

	outbound, err := gotenberg.NewOutboundPolicy(&flags, "libreoffice")
	if err != nil {
		return fmt.Errorf("create outbound policy: %w", err)
	}

	a.args = libreOfficeArguments{
		binPath:      libreOfficeBinPath,
		lokBinPath:   lokBinPath,
		startTimeout: flags.MustDuration("libreoffice-start-timeout"),
		maxMemory:    flags.MustLimit("libreoffice-max-memory"),
		enableMacros: flags.MustBool("libreoffice-enable-macros"),
		outbound:     outbound,
	}

	// Logger.
	a.logger = gotenberg.Logger(a).With(slog.String("logger", "libreoffice"))

	if a.args.enableMacros {
		a.logger.WarnContext(context.Background(), "--libreoffice-enable-macros (LIBREOFFICE_ENABLE_MACROS) runs the macros of every converted document, including on load. Enable it only when every document comes from a trusted source")
	}

	// Process.
	a.libreOffice = newLibreOfficeProcess(a.args)
	supervisor, err := gotenberg.NewProcessSupervisor(a.logger, "libreoffice", a.libreOffice, gotenberg.SupervisorOptions{
		RestartAfter:        flags.MustInt64("libreoffice-restart-after"),
		MaxQueueSize:        flags.MustLimit("libreoffice-max-queue-size").Value,
		IdleShutdownTimeout: flags.MustDuration("libreoffice-idle-shutdown-timeout"),
		ErrorType:           libreofficeErrorType,
	})
	if err != nil {
		return fmt.Errorf("create LibreOffice supervisor: %w", err)
	}
	a.supervisor = supervisor

	// Metrics.
	meter := gotenberg.Meter()

	a.pdfOutputSizeCounter, err = meter.Int64Histogram(
		"gotenberg.libreoffice.pdf.output.size",
		metric.WithDescription("Size of PDF output from LibreOffice conversions"),
		metric.WithUnit("By"),
	)
	if err != nil {
		return fmt.Errorf("create gotenberg.libreoffice.pdf.output.size histogram: %w", err)
	}

	a.crashRetriesCounter, err = meter.Int64Counter(
		"gotenberg.libreoffice.conversion.retries",
		metric.WithDescription("Total number of LibreOffice conversion retries after a LibreOffice crash"),
		metric.WithUnit("{retry}"),
	)
	if err != nil {
		return fmt.Errorf("create gotenberg.libreoffice.conversion.retries counter: %w", err)
	}

	return nil
}

// Validate validates the module properties.
func (a *Api) Validate() error {
	if a.disabled {
		return nil
	}

	var err error

	_, statErr := os.Stat(a.args.binPath)
	if os.IsNotExist(statErr) {
		err = errors.Join(err, fmt.Errorf("LibreOffice binary does not exist at %q; check the LIBREOFFICE_BIN_PATH environment variable: %w", a.args.binPath, statErr))
	}

	_, statErr = os.Stat(a.args.lokBinPath)
	if os.IsNotExist(statErr) {
		err = errors.Join(err, fmt.Errorf("lok binary does not exist at %q; check the LOK_BIN_PATH environment variable: %w", a.args.lokBinPath, statErr))
	}

	return err
}

// Start does nothing if LibreOffice is disabled, or auto-start is not enabled.
// Otherwise, it starts a LibreOffice instance.
func (a *Api) Start() error {
	if a.disabled || !a.autoStart {
		return nil
	}

	// No request bounds an auto-start: --libreoffice-start-timeout does.
	err := a.supervisor.Launch(context.Background())
	if err != nil {
		return fmt.Errorf("launch supervisor: %w", err)
	}

	return nil
}

// Report describes the LibreOffice version, and when it starts.
func (a *Api) Report() gotenberg.Report {
	if a.disabled {
		return gotenberg.Report{Name: "LibreOffice", Fields: []gotenberg.ReportField{{Key: "start", Value: "disabled"}}}
	}

	version := a.detectVersion()

	start := gotenberg.ReportField{Key: "start", Value: "on_demand", Text: "starts on demand"}
	if a.autoStart {
		start = gotenberg.ReportField{Key: "start", Value: "auto", Text: "started"}
	}

	fields := []gotenberg.ReportField{
		{Key: "version", Value: version, Text: gotenberg.VersionNumber(version)},
		start,
	}
	if memory := a.reportedMemory(); memory != "" {
		fields = append(fields, gotenberg.ReportField{Key: "max_memory", Value: memory, Text: "up to " + memory})
	}

	return gotenberg.Report{Name: "LibreOffice", Fields: fields}
}

// reportedMemory returns the memory LibreOffice is stopped at: its own limit,
// or what the whole container may hold, or "" when nothing bounds it.
func (a *Api) reportedMemory() string {
	if a.args.maxMemory.Value > 0 {
		return a.args.maxMemory.String()
	}

	limit, ok := gotenberg.ContainerMemoryLimit()
	headroom := gotenberg.ContainerHeadroom(limit)
	if !ok || limit <= headroom {
		return ""
	}

	return gotenberg.FormatMemory(limit-headroom) + ", all processes of the container together"
}

// Stop stops the current LibreOffice instance. [gotenberg.StopApps] calls it
// once the API no longer hands it work.
func (a *Api) Stop(_ context.Context) error {
	if a.disabled {
		return nil
	}

	err := a.supervisor.Shutdown()
	if err == nil {
		return nil
	}

	return fmt.Errorf("stop LibreOffice: %w", err)
}

// Debug returns additional debug data.
func (a *Api) Debug() map[string]any {
	return map[string]any{
		"version":     a.detectVersion(),
		"lok_version": a.detectLokVersion(),
	}
}

// detectLokVersion resolves the lok version once, preferring the value
// captured at image build time. It falls back to running lok --version for
// local or non-Docker builds.
func (a *Api) detectLokVersion() string {
	a.lokVersionOnce.Do(func() {
		if v, ok := gotenberg.BuildVersion("lok"); ok {
			a.lokVersion = v
			return
		}

		if a.disabled {
			a.lokVersion = "disabled"
			return
		}

		cmd := exec.Command(a.args.lokBinPath, "--version") //nolint:gosec
		cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}

		output, err := cmd.Output()
		if err != nil {
			a.lokVersion = err.Error()
			return
		}

		a.lokVersion = strings.TrimSpace(string(output))
	})

	return a.lokVersion
}

// detectVersion resolves the LibreOffice version once, preferring the value
// captured at image build time so it never spawns LibreOffice at runtime. It
// falls back to running soffice --version for local or non-Docker builds.
func (a *Api) detectVersion() string {
	a.versionOnce.Do(func() {
		if v, ok := gotenberg.BuildVersion("libreoffice-api"); ok {
			a.version = v
			return
		}

		if a.disabled {
			a.version = "disabled"
			return
		}

		cmd := exec.Command(a.args.binPath, "--version") //nolint:gosec
		cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}

		output, err := cmd.Output()
		if err != nil {
			a.version = err.Error()
			return
		}

		a.version = strings.TrimSpace(string(output))
	})

	return a.version
}

// spanAttrs returns the client-span attributes for a LibreOffice invocation:
// the server address and the LibreOffice version, plus any extra attributes.
// The version rides on every conversion span so a trace records which
// LibreOffice rendered the document.
func (a *Api) spanAttrs(extra ...attribute.KeyValue) []attribute.KeyValue {
	attrs := make([]attribute.KeyValue, 0, 2+len(extra))
	attrs = append(attrs, semconv.ServerAddress(a.args.binPath))
	if v := a.detectVersion(); v != "" {
		attrs = append(attrs, attribute.String("gotenberg.libreoffice.version", v))
	}

	return append(attrs, extra...)
}

// Checks adds a health check that verifies if LibreOffice is healthy, unless
// it is disabled.
func (a *Api) Checks() ([]health.CheckerOption, error) {
	if a.disabled {
		return nil, nil
	}

	return []health.CheckerOption{
		health.WithCheck(health.Check{
			Name: "libreoffice",
			Check: func(_ context.Context) error {
				if a.supervisor.Healthy() {
					return nil
				}

				return errors.New("LibreOffice is unhealthy")
			},
		}),
	}, nil
}

// Ready blocks until LibreOffice is ready, or until ctx is done.
func (a *Api) Ready(ctx context.Context) error {
	if a.disabled || !a.autoStart {
		return nil
	}

	ctx, cancel := context.WithTimeout(ctx, a.args.startTimeout)
	defer cancel()

	ticker := time.NewTicker(time.Duration(100) * time.Millisecond)

	for {
		select {
		case <-ctx.Done():
			ticker.Stop()
			if errors.Is(ctx.Err(), context.DeadlineExceeded) {
				return &gotenberg.StartTimeoutError{Engine: "libreoffice", Limit: a.args.startTimeout, Err: ctx.Err()}
			}
			return fmt.Errorf("wait for LibreOffice to be ready: %w", ctx.Err())
		case <-ticker.C:
			ok := a.libreOffice.Healthy(a.logger)
			if ok {
				ticker.Stop()
				return nil
			}

			continue
		}
	}
}

// LibreOffice returns a [Converter] backed by LibreOffice. It returns an error
// when LibreOffice is disabled.
func (a *Api) LibreOffice() (Converter, error) {
	if a.disabled {
		return nil, fmt.Errorf("LibreOffice is disabled by %s or %s", gotenberg.FlagAndEnvVar("api-disable"), gotenberg.FlagAndEnvVar("libreoffice-disable-routes"))
	}

	return a, nil
}

// Pdf converts a document to PDF.
func (a *Api) Pdf(ctx context.Context, logger *slog.Logger, inputPath, outputPath string, options Options) error {
	ctx, span := gotenberg.Tracer().Start(ctx, "libreoffice.pdf",
		trace.WithSpanKind(trace.SpanKindClient),
		trace.WithAttributes(a.spanAttrs()...),
	)
	defer span.End()

	span.SetAttributes(conversionRequestAttributes(inputPath, options)...)

	// Once, before the retries: a crash changes neither the chunks nor the
	// pictures. The copies go with the conversion: each is as large as the
	// document, and a request may convert many.
	original := inputPath
	inputPath, err := withoutLocalPictures(ctx, logger, original)
	if err != nil {
		return gotenberg.SetSpanStatus(span, err, libreofficeErrorType(err))
	}
	defer removeCopy(ctx, logger, original, inputPath)

	if options.DownscaleImagesTo > 0 {
		downscaled, err := downscaledInput(ctx, logger, inputPath, options)
		if err != nil {
			return gotenberg.SetSpanStatus(span, err, libreofficeErrorType(err))
		}
		inputPath = downscaled
		defer removeCopy(ctx, logger, original, inputPath)
	}

	err = a.convert(ctx, logger, span, inputPath, outputPath, options)
	if err != nil {
		return gotenberg.SetSpanStatus(span, err, libreofficeErrorType(err))
	}

	err = separatePageResources(ctx, outputPath, options.PdfLimits)
	if ctx.Err() != nil {
		err = fmt.Errorf("separate the page resources: %w", ctx.Err())
		return gotenberg.SetSpanStatus(span, err, libreofficeErrorType(err))
	}
	if err != nil {
		logger.WarnContext(ctx, fmt.Sprintf("separate the page resources: %s; a viewer may load every picture of the PDF to show one page", err))
	}

	stat, statErr := os.Stat(outputPath)
	if statErr == nil {
		a.pdfOutputSizeCounter.Record(ctx, stat.Size())
		span.SetAttributes(attribute.Int64("gotenberg.conversion.output.size", stat.Size()))
	}

	return gotenberg.SetSpanStatus(span, nil, "")
}

// convert exports the document in one go, or in parts of
// options.PagesPerExport pages merged into outputPath. LibreOffice keeps every
// picture it decodes until an export ends, and loading the document again for
// each part bounds its memory to one part's pictures. A part loses its links
// to the pages of another part: convert adds them back from the layout export
// [Api.parts] returns, when it has one.
func (a *Api) convert(ctx context.Context, logger *slog.Logger, span trace.Span, inputPath, outputPath string, options Options) error {
	parts, layoutPath, err := a.parts(ctx, logger, span, inputPath, outputPath, options)
	if layoutPath != "" {
		defer func() {
			_ = os.Remove(layoutPath)
		}()
	}
	if err != nil {
		return err
	}

	if len(parts) == 0 {
		return a.supervised(ctx, logger, span, func() error {
			_, err := a.libreOffice.pdf(ctx, logger, inputPath, outputPath, options)
			return err
		})
	}

	span.SetAttributes(attribute.Int("gotenberg.libreoffice.export.parts", len(parts)))
	logger.DebugContext(ctx, fmt.Sprintf("export the document in %d parts: %s", len(parts), strings.Join(parts, " ")))

	paths := make([]string, len(parts))
	defer func() {
		for _, path := range paths {
			if path != "" {
				_ = os.Remove(path)
			}
		}
	}()

	for i, pages := range parts {
		partOptions := options
		partOptions.PageRanges = pages
		// The merged PDF keeps the first part's embedded files only.
		partOptions.AddOriginalDocumentAsStream = options.AddOriginalDocumentAsStream && i == 0

		paths[i] = fmt.Sprintf("%s.part%d.pdf", outputPath, i)
		err = a.supervised(ctx, logger, span, func() error {
			_, err := a.libreOffice.pdf(ctx, logger, inputPath, paths[i], partOptions)
			return err
		})
		if err != nil {
			return err
		}
	}

	if layoutPath == "" {
		err = mergeParts(ctx, paths, outputPath, options.PdfLimits)
		if err != nil {
			return fmt.Errorf("merge the %d parts: %w", len(parts), err)
		}

		return nil
	}

	mergedPath := outputPath + ".merged.pdf"
	defer func() {
		_ = os.Remove(mergedPath)
	}()

	err = mergeParts(ctx, paths, mergedPath, options.PdfLimits)
	if err != nil {
		return fmt.Errorf("merge the %d parts: %w", len(parts), err)
	}

	report, err := addMissingLinks(ctx, mergedPath, layoutPath, outputPath, options.PdfLimits)
	if err == nil {
		logger.DebugContext(ctx, fmt.Sprintf("added %d links between parts, skipped %d without a structure element", report.Added, report.Skipped))
		return nil
	}
	if ctx.Err() != nil {
		return fmt.Errorf("add the links across parts: %w", err)
	}

	logger.WarnContext(ctx, fmt.Sprintf("add the links across parts: %s; the PDF lacks the links from one part to another", err))

	err = os.Rename(mergedPath, outputPath)
	if err != nil {
		return fmt.Errorf("move the merged PDF: %w", err)
	}

	return nil
}

// parts returns the PageRanges value of each export when options.PagesPerExport
// splits the document, or nil when one export converts it: its pictures fit
// [Api.memoryBudget], it has no more pages than a part, LibreOffice does not
// tell its page count, as for a spreadsheet, or [selectedPages] does not list
// the pages of options.PageRanges. Each part holds the pages options.PageRanges
// selects, in its order, but the hidden slides the export leaves out: a part
// of hidden slides only fails.
//
// It also returns the path of the layout export [Api.layout] wrote while
// counting the pages, if any, for the caller to remove.
func (a *Api) parts(ctx context.Context, logger *slog.Logger, span trace.Span, inputPath, outputPath string, options Options) ([]string, string, error) {
	size := options.PagesPerExport
	if size <= 0 {
		return nil, "", nil
	}

	// LibreOffice exports the slides, then their notes pages: parts would
	// interleave them.
	if options.ExportNotesPages && !options.ExportOnlyNotesPages {
		return nil, "", nil
	}

	// Each part lays out the whole document again: a document whose pictures
	// fit the memory converts in one export.
	if pixels, ok := picturePixels(inputPath); ok {
		budget, limited := a.memoryBudget()
		if limited && fitsOneExport(pixels, budget) {
			logger.DebugContext(ctx, fmt.Sprintf("convert in one export: LibreOffice needs about %s for %d megapixels of pictures, within %s", gotenberg.FormatMemory(exportMemory(pixels)), pixels/1_000_000, gotenberg.FormatMemory(budget)))

			return nil, "", nil
		}
	}

	pages, layoutPath, ok := a.layout(ctx, logger, span, inputPath, outputPath, options)
	if !ok {
		err := a.supervised(ctx, logger, span, func() error {
			var err error
			pages, err = a.libreOffice.pages(ctx, logger, inputPath, options)

			return err
		})
		if err != nil {
			return nil, layoutPath, err
		}
	}

	if pages.count == 0 {
		return nil, layoutPath, nil
	}

	selection, ok := selectedPages(options.PageRanges, pages.count)
	if !ok {
		return nil, layoutPath, nil
	}

	if !options.ExportHiddenSlides {
		selection = slices.DeleteFunc(selection, func(page int) bool {
			return slices.Contains(pages.hidden, page)
		})
	}

	// An empty selection goes to LibreOffice as asked, which refuses it.
	if len(selection) <= size {
		return nil, layoutPath, nil
	}

	var parts []string
	for chunk := range slices.Chunk(selection, size) {
		parts = append(parts, pageRange(chunk))
	}

	return parts, layoutPath, nil
}

// maxLayoutPixels bounds the pixels of the pictures a layout export may still
// decode once [placeholderPictures] replaced the ones it can, about 64 MiB:
// past it, the layout export would cost the memory the parts save.
const maxLayoutPixels = 16_000_000

// layout exports the document with options, its pictures replaced by
// placeholders, to a PDF beside outputPath. The export lays the pages out as
// the parts do, but LibreOffice decodes a few pixels per picture, and it
// tells the page count as [libreOffice.pages] does. It returns the pages, the
// PDF's path, and true on success. It reports false, with no path, for a
// document that is no zip package, whose pictures it cannot measure or still
// hold more than [maxLayoutPixels] pixels, or whose export fails: the caller
// then counts the pages without exporting, and the merged parts keep no link
// from one part to another.
func (a *Api) layout(ctx context.Context, logger *slog.Logger, span trace.Span, inputPath, outputPath string, options Options) (documentPages, string, bool) {
	pixels, ok := picturePixels(inputPath)
	if !ok {
		return documentPages{}, "", false
	}

	input := inputPath
	if pixels > 0 {
		dst, err := copyPath(inputPath, "placeholder")
		if err != nil {
			logger.DebugContext(ctx, fmt.Sprintf("replace the pictures with placeholders: %s", err))
			return documentPages{}, "", false
		}
		defer func() {
			_ = os.RemoveAll(filepath.Dir(dst))
		}()

		written, err := placeholderPictures(ctx, logger, inputPath, dst)
		if err != nil {
			logger.DebugContext(ctx, fmt.Sprintf("replace the pictures with placeholders: %s", err))
			return documentPages{}, "", false
		}
		if written {
			input = dst
			pixels, ok = picturePixels(dst)
		}
	}
	if !ok || pixels > maxLayoutPixels {
		return documentPages{}, "", false
	}

	layoutOptions := options
	layoutOptions.AddOriginalDocumentAsStream = false

	// As in the parts, a link whose target has no page then leads nowhere,
	// instead of to the path of the document.
	if layoutOptions.PageRanges == "" {
		layoutOptions.PageRanges = "1-"
	}

	layoutPath := outputPath + ".layout.pdf"
	var pages documentPages
	err := a.supervised(ctx, logger, span, func() error {
		var err error
		pages, err = a.libreOffice.pdf(ctx, logger, input, layoutPath, layoutOptions)

		return err
	})
	if err != nil {
		_ = os.Remove(layoutPath)
		logger.DebugContext(ctx, fmt.Sprintf("export the layout of the document: %s; count its pages instead", err))

		return documentPages{}, "", false
	}

	return pages, layoutPath, true
}

// addMissingLinks writes to outputPath the PDF at mergedPath with the links
// to other pages of the PDF at layoutPath that it lacks, and reports them.
func addMissingLinks(ctx context.Context, mergedPath, layoutPath, outputPath string, limits models.Limits) (models.MissingLinksReport, error) {
	merged, err := litho.OpenFile(ctx, mergedPath, litho.WithLimits(limits))
	if err != nil {
		return models.MissingLinksReport{}, fmt.Errorf("open '%s': %w", mergedPath, err)
	}
	defer func() {
		_ = merged.Close()
	}()

	layout, err := litho.OpenFile(ctx, layoutPath, litho.WithLimits(limits))
	if err != nil {
		return models.MissingLinksReport{}, fmt.Errorf("open '%s': %w", layoutPath, err)
	}
	defer func() {
		_ = layout.Close()
	}()

	w := litho.NewWriter(merged)
	defer func() {
		_ = w.Close()
	}()

	report, err := w.AddMissingLinks(layout)
	if err != nil {
		return models.MissingLinksReport{}, fmt.Errorf("add the missing links: %w", err)
	}

	err = writePdf(ctx, w, outputPath)
	if err != nil {
		return models.MissingLinksReport{}, err
	}

	return *report, nil
}

// separatePageResources gives each page of the PDF at path the resources it
// uses. LibreOffice lists those of the whole document on every page, and a
// viewer such as PDF.js then loads every picture to show the first page. The
// PDF stays as it is on an error.
func separatePageResources(ctx context.Context, path string, limits models.Limits) error {
	r, err := litho.OpenFile(ctx, path, litho.WithLimits(limits))
	if err != nil {
		return fmt.Errorf("open '%s': %w", path, err)
	}
	defer func() {
		_ = r.Close()
	}()

	count, err := r.PageCount(ctx)
	if err != nil {
		return fmt.Errorf("count the pages: %w", err)
	}
	if count < 2 {
		return nil
	}

	w := litho.NewWriter(r)
	defer func() {
		_ = w.Close()
	}()
	w.SeparatePageResources()

	separatedPath := path + ".separated.pdf"
	defer func() {
		_ = os.Remove(separatedPath)
	}()

	err = writePdf(ctx, w, separatedPath)
	if err != nil {
		return err
	}

	err = os.Rename(separatedPath, path)
	if err != nil {
		return fmt.Errorf("move the PDF: %w", err)
	}

	return nil
}

// writePdf writes what w holds to outputPath.
func writePdf(ctx context.Context, w *litho.Writer, outputPath string) (err error) {
	out, err := os.Create(outputPath)
	if err != nil {
		return fmt.Errorf("create '%s': %w", outputPath, err)
	}
	defer func() {
		closeErr := out.Close()
		if err == nil && closeErr != nil {
			err = fmt.Errorf("close '%s': %w", outputPath, closeErr)
		}
	}()

	err = w.WriteTo(ctx, out)
	if err != nil {
		return fmt.Errorf("write the PDF: %w", err)
	}

	return nil
}

// exportMemory estimates the memory LibreOffice holds to export a document
// with pixels of raster pictures: about 512 MiB of its own, and 4 bytes per
// pixel, as it keeps every picture it decodes until the export ends.
func exportMemory(pixels int64) uint64 {
	return 512<<20 + 4*uint64(max(pixels, 0))
}

// fitsOneExport reports whether a document with pixels of raster pictures
// converts in one export within budget.
func fitsOneExport(pixels int64, budget uint64) bool {
	return exportMemory(pixels) <= budget
}

// memoryBudget returns the memory a conversion may hold: the
// --libreoffice-max-memory limit or, without it, [containerShare]. It reports
// false when no limit is known.
func (a *Api) memoryBudget() (uint64, bool) {
	if a.args.maxMemory.Value > 0 {
		return uint64(a.args.maxMemory.Value), true
	}

	return containerShare(gotenberg.ContainerMemoryLimit())
}

// containerShare returns half of limit, the memory limit of the container:
// what LibreOffice may hold before the memory guard of the container kills it.
// What is free does not count: the same document takes the same path on a busy
// container and on an idle one. It reports false when limited is.
func containerShare(limit uint64, limited bool) (uint64, bool) {
	return limit / 2, limited
}

// containerRoom returns the memory the container has left before its memory
// guard kills LibreOffice. It reports false when the container has no known
// limit.
func containerRoom() (uint64, bool) {
	limit, ok := gotenberg.ContainerMemoryLimit()
	if !ok {
		return 0, false
	}

	_, used, err := gotenberg.ContainerMemoryUsed()
	if err != nil {
		return 0, false
	}

	room := limit - min(gotenberg.ContainerHeadroom(limit), limit)
	if used >= room {
		return 0, true
	}

	return room - used, true
}

// supervised runs task under the supervisor. LibreOffice crashes randomly
// (https://github.com/gotenberg/gotenberg/issues/639): it retries the task,
// but caps the retries so a permanently failing document cannot loop forever.
// The supervisor measures each attempt.
func (a *Api) supervised(ctx context.Context, logger *slog.Logger, span trace.Span, task func() error) error {
	const maxCrashRetries = 10

	var err error
	for attempt := 0; ; attempt++ {
		err = a.supervisor.Run(ctx, logger, task)
		if !errors.Is(err, ErrCrashed) || attempt >= maxCrashRetries {
			break
		}

		logger.DebugContext(ctx, fmt.Sprintf("got a '%s' error, retry conversion (attempt %d)", err, attempt+1))
		span.AddEvent("gotenberg.conversion.retry", trace.WithAttributes(
			attribute.Int("gotenberg.conversion.retry.attempt", attempt+1),
		))
		a.crashRetriesCounter.Add(ctx, 1)
	}

	if err != nil {
		return fmt.Errorf("supervisor run task: %w", err)
	}

	return nil
}

// mergeParts writes the PDFs at paths, in order, into outputPath. litho
// shifts each part's bookmarks to its pages and joins the structure trees of
// tagged parts.
func mergeParts(ctx context.Context, paths []string, outputPath string, limits models.Limits) (err error) {
	readers := make([]*litho.Reader, 0, len(paths))
	defer func() {
		for _, r := range readers {
			_ = r.Close()
		}
	}()

	for _, path := range paths {
		r, err := litho.OpenFile(ctx, path, litho.WithLimits(limits))
		if err != nil {
			return fmt.Errorf("open '%s': %w", path, err)
		}

		readers = append(readers, r)
	}

	out, err := os.Create(outputPath)
	if err != nil {
		return fmt.Errorf("create '%s': %w", outputPath, err)
	}

	defer func() {
		closeErr := out.Close()
		if err == nil && closeErr != nil {
			err = fmt.Errorf("close '%s': %w", outputPath, closeErr)
		}
	}()

	return litho.Merge(ctx, readers, out)
}

// downscaledInput returns the path of a copy of inputPath whose pictures are
// at most options.DownscaleImagesTo pixels on their longest side, or inputPath
// when it has no larger picture or the copy fails: LibreOffice then reads the
// document as it is. It warns of what it changed and of what it could not
// change, or fails on the latter with options.FailOnLimitReached.
func downscaledInput(ctx context.Context, logger *slog.Logger, inputPath string, options Options) (string, error) {
	warn := func(code string) {
		if options.OnWarning != nil {
			options.OnWarning(code)
		}
	}

	dst, err := copyPath(inputPath, "downscaled")
	var pictures downscaledPictures
	if err == nil {
		pictures, err = downscalePictures(ctx, logger, inputPath, dst, options.DownscaleImagesTo, containerRoom)
	}
	if err != nil {
		logger.WarnContext(ctx, fmt.Sprintf("downscale the pictures: %s; convert the document as it is", err))
	}

	if pictures.kept > 0 {
		if options.FailOnLimitReached {
			return "", &PicturesNotDownscaledError{Count: pictures.kept}
		}

		warn(WarningPicturesNotDownscaled)
		logger.WarnContext(ctx, fmt.Sprintf("%d pictures larger than %d pixels stay as they are", pictures.kept, options.DownscaleImagesTo))
	}

	if pictures.written == 0 {
		return inputPath, nil
	}

	warn(WarningPicturesDownscaled)

	return dst, nil
}

// removeCopy removes copied, a copy of the document at inputPath in a folder of
// its own (see [copyPath]), unless it is that document.
func removeCopy(ctx context.Context, logger *slog.Logger, inputPath, copied string) {
	if copied == inputPath {
		return
	}

	err := os.RemoveAll(filepath.Dir(copied))
	if err != nil {
		logger.WarnContext(ctx, fmt.Sprintf("remove the copy of the document: %s", err))
	}
}

// conversionRequestAttributes derives low-cardinality attributes describing the
// requested conversion: the input document size and the requested PDF format
// options.
func conversionRequestAttributes(inputPath string, options Options) []attribute.KeyValue {
	attrs := []attribute.KeyValue{
		attribute.Bool("gotenberg.libreoffice.pdf_ua", options.PdfFormats.PdfUa),
		attribute.Bool("gotenberg.conversion.landscape", options.Landscape),
		attribute.Bool("gotenberg.conversion.has_page_ranges", options.PageRanges != ""),
	}

	if options.PdfFormats.PdfA != "" {
		attrs = append(attrs, attribute.String("gotenberg.libreoffice.pdf_a", options.PdfFormats.PdfA))
	}

	if info, err := os.Stat(inputPath); err == nil {
		attrs = append(attrs, attribute.Int64("gotenberg.conversion.input.size", info.Size()))
	}

	return attrs
}

// libreofficeErrorType maps a conversion error to its bounded error.type value,
// shared by the conversion span and the gotenberg.libreoffice.* run metrics.
// Generic failures, a deadline or a cancellation among them, fall back to
// [gotenberg.ClassifyError].
func libreofficeErrorType(err error) string {
	switch {
	case errors.Is(err, ErrInvalidPdfFormats),
		errors.Is(err, ErrLoadFailed),
		errors.Is(err, ErrInvalidPassword),
		errors.Is(err, ErrMarginsTooLarge),
		errors.Is(err, ErrUnknownSheet),
		errors.Is(err, ErrRepeatRowsTooLarge),
		errors.As(err, new(*MissingFontsError)):
		return gotenberg.ErrorTypeInvalidInput
	case errors.Is(err, ErrMemoryLimitExceeded):
		return "libreoffice_memory_limit"
	case errors.Is(err, ErrSaveFailed), errors.Is(err, ErrCrashed):
		return "libreoffice_exception"
	case errors.Is(err, gotenberg.ErrMaximumQueueSizeExceeded), errors.Is(err, gotenberg.ErrProcessAlreadyRestarting):
		return "libreoffice_unavailable"
	default:
		return gotenberg.ClassifyError(err)
	}
}

// Extensions returns the file extensions available for conversions.
// FIXME: don't care, take all on the route level?
func (a *Api) Extensions() []string {
	return []string{
		".123",
		".602",
		".abw",
		".bib",
		".bmp",
		".cdr",
		".cgm",
		".cmx",
		".csv",
		".cwk",
		".dbf",
		".dif",
		".doc",
		".docm",
		".docx",
		".dot",
		".dotm",
		".dotx",
		".dxf",
		".emf",
		".eps",
		".fodg",
		".fodp",
		".fods",
		".fodt",
		".fopd",
		".gif",
		".htm",
		".html",
		".hwp",
		".jpeg",
		".jpg",
		".key",
		".ltx",
		".lwp",
		".mcw",
		".met",
		".mml",
		".mw",
		".numbers",
		".odd",
		".odg",
		".odm",
		".odp",
		".ods",
		".odt",
		".otg",
		".oth",
		".otp",
		".ots",
		".ott",
		".pages",
		".pbm",
		".pcd",
		".pct",
		".pcx",
		".pdb",
		".pdf",
		".pgm",
		".png",
		".pot",
		".potm",
		".potx",
		".ppm",
		".pps",
		".ppsm",
		".ppsx",
		".ppt",
		".pptm",
		".pptx",
		".psd",
		".psw",
		".pub",
		".pwp",
		".pxl",
		".ras",
		".rtf",
		".sda",
		".sdc",
		".sdd",
		".sdp",
		".sdw",
		".sgl",
		".slk",
		".smf",
		".stc",
		".std",
		".sti",
		".stw",
		".svg",
		".svm",
		".swf",
		".sxc",
		".sxd",
		".sxg",
		".sxi",
		".sxm",
		".sxw",
		".tga",
		".tif",
		".tiff",
		".tsv",
		".txt",
		".uof",
		".uop",
		".uos",
		".uot",
		".vdx",
		".vor",
		".vsd",
		".vsdm",
		".vsdx",
		".wb2",
		".wk1",
		".wks",
		".wmf",
		".wpd",
		".wpg",
		".wps",
		".xbm",
		".xhtml",
		".xls",
		".xlsb",
		".xlsm",
		".xlsx",
		".xlt",
		".xltm",
		".xltx",
		".xlw",
		".xml",
		".xpm",
		".zabw",
	}
}

// Interface guards.
var (
	_ gotenberg.Module      = (*Api)(nil)
	_ gotenberg.Provisioner = (*Api)(nil)
	_ gotenberg.Validator   = (*Api)(nil)
	_ gotenberg.App         = (*Api)(nil)
	_ gotenberg.Debuggable  = (*Api)(nil)
	_ gotenberg.Reporter    = (*Api)(nil)
	_ api.HealthChecker     = (*Api)(nil)
	_ Converter             = (*Api)(nil)
	_ Provider              = (*Api)(nil)
)
