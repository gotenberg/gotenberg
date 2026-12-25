package libreoffice

import (
	"errors"
	"fmt"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/gotenberg/gotenberg/v9/pkg/modules/api"
	libreofficeapi "github.com/gotenberg/gotenberg/v9/pkg/modules/libreoffice/api"
	"github.com/gotenberg/gotenberg/v9/pkg/modules/pdf"
)

// The form fields take the values the /forms/pdf stages take for the same
// feature, such as a #rrggbb color or an angle in degrees, and the names the
// PDF specification gives the viewer preferences. LibreOffice wants its own
// encodings: these functions convert to them. Their errors state what the
// field wants, as [api.FormData.Custom] reports them.

// errWantColor happens when a color form field is not a #rrggbb color.
var errWantColor = errors.New("want a #rrggbb color")

// parseColor converts a #rrggbb color to the decimal RGB value LibreOffice
// reads, such as 8388223 for #7ffe7f.
func parseColor(value string) (int, error) {
	hex, ok := strings.CutPrefix(value, "#")
	if !ok || len(hex) != 6 {
		return 0, errWantColor
	}

	rgb, err := strconv.ParseUint(hex, 16, 32)
	if err != nil {
		return 0, errWantColor
	}

	return int(rgb), nil
}

// parseRotation converts an angle in degrees, counter-clockwise, to the
// tenths of a degree LibreOffice reads.
func parseRotation(value string) (int, error) {
	degrees, err := strconv.ParseFloat(value, 64)
	if err != nil || math.IsNaN(degrees) || math.IsInf(degrees, 0) {
		return 0, errors.New("want an angle in degrees")
	}

	return int(math.Round(math.Mod(degrees, 360) * 10)), nil
}

// localePattern matches the BCP 47 language tags lok accepts: a language, an
// optional script and an optional region, such as fr, en-AU, es-419 or
// zh-Hans-CN. lok passes the tag to LibreOffice among comma-separated load
// options, so nothing else may get through.
var localePattern = regexp.MustCompile(`^[A-Za-z]{2,3}(-[A-Za-z]{4})?(-(?:[A-Za-z]{2}|[0-9]{3}))?$`)

// parseLocale checks a BCP 47 language tag.
func parseLocale(value string) (string, error) {
	if !localePattern.MatchString(value) {
		return "", errors.New("want a BCP 47 language tag, such as en-AU or de-DE")
	}

	return value, nil
}

// outputFormats lists the values of the 'outputFormat' form field.
var outputFormats = []string{"pdf", "xlsx", "docx", "pptx"}

// parseOutputFormat checks an output format.
func parseOutputFormat(value string) (string, error) {
	if !slices.Contains(outputFormats, value) {
		return "", fmt.Errorf("want %s", api.OrList(outputFormats))
	}

	return value, nil
}

// pdfOnlyFields lists the form fields that configure the PDF export, or what
// comes after it. An Office document would silently ignore them.
var pdfOnlyFields = []string{
	"nativePages",
	"exportFormFields",
	"allowDuplicateFieldNames",
	"nativeBookmarks",
	"exportBookmarksToPdfDestination",
	"exportPlaceholders",
	"exportNotes",
	"exportNotesPages",
	"exportOnlyNotesPages",
	"exportNotesInMargin",
	"showTrackedChanges",
	"failOnMissingFonts",
	"convertOooTargetToPdfTarget",
	"exportLinksRelativeFsys",
	"exportHiddenSlides",
	"skipEmptyPages",
	"addOriginalDocumentAsStream",
	"singlePage",
	"nativeTaggedPdf",
	"initialView",
	"initialPage",
	"magnification",
	"zoom",
	"pageLayout",
	"resizeWindowToInitialPage",
	"centerWindow",
	"openInFullScreenMode",
	"displayPDFDocumentTitle",
	"hideViewerMenubar",
	"hideViewerToolbar",
	"hideViewerWindowControls",
	"useTransitionEffects",
	"openBookmarkLevels",
	"nativeLosslessImageCompression",
	"nativeQuality",
	"nativeReduceImageResolution",
	"nativeMaxImageResolution",
	"downscaleImagesTo",
	"pagesPerExport",
	"nativeWatermarkText",
	"nativeWatermarkColor",
	"nativeWatermarkFontSize",
	"nativeWatermarkRotation",
	"nativeWatermarkFont",
	"nativeTiledWatermarkText",
	"nativePdfa",
	"nativePdfua",
	pdf.StagesFormField,
}

// sentPdfOnlyFields returns the quoted names of the [pdfOnlyFields] the client
// sent a value for.
func sentPdfOnlyFields(form *api.FormData) []string {
	var sent []string
	for _, field := range pdfOnlyFields {
		if form.Sent(field) != "" {
			sent = append(sent, "'"+field+"'")
		}
	}

	return sent
}

// enum maps the names of a form field's values to the numbers LibreOffice
// reads, in the order of those numbers.
type enum []string

func (e enum) parse(value string) (int, error) {
	i := slices.Index(e, value)
	if i < 0 {
		return 0, fmt.Errorf("want %s", api.OrList(e))
	}

	return i, nil
}

// The viewer preferences, named after the PDF specification's /PageMode and
// /PageLayout values (ISO 32000-1, Table 28). The order gives LibreOffice's
// numbers.
var (
	initialViews   = enum{"default", "outline", "thumbnails"}
	magnifications = enum{"default", "fitWindow", "fitWidth", "fitVisible", "zoom"}
	// LibreOffice's PageLayout is 0 for the viewer's default, 1 for
	// /SinglePage, 2 for /OneColumn and 3 for /TwoColumnRight. It writes no
	// /TwoColumnLeft, and discards its FirstPageOnLeft setting, so the two
	// column layouts always open with the first page on the right (see
	// filter/source/pdf/pdfexport.cxx).
	pageLayouts = enum{"default", "singlePage", "oneColumn", "twoColumnRight"}
)

// pdfuaProfile is the only PDF/UA profile LibreOffice writes.
const pdfuaProfile = "PDF/UA-1"

// into returns a [api.FormData.Custom] binding that parses a value into
// target, and keeps target's default when the field is empty.
func into[T any](target *T, parse func(string) (T, error)) func(string) error {
	return func(value string) error {
		if value == "" {
			return nil
		}

		n, err := parse(value)
		if err != nil {
			return err
		}

		*target = n

		return nil
	}
}

// intoPointer returns a [api.FormData.Custom] binding that parses a value into
// a new int target points to, and keeps target nil when the field is empty, so
// that a value the client sets, 0 included, tells from none.
func intoPointer(target **int, parse func(string) (int, error)) func(string) error {
	return func(value string) error {
		if value == "" {
			return nil
		}

		n, err := parse(value)
		if err != nil {
			return err
		}

		*target = &n

		return nil
	}
}

// renamedHint is the fix of a Gotenberg 8 field that Gotenberg 9 renamed.
func renamedHint(field string) string {
	return fmt.Sprintf("Gotenberg 9 renamed it '%s'", field)
}

// gotenberg8Fields maps the Gotenberg 8 LibreOffice fields that Gotenberg 9
// renamed or removed to their fix. See the upgrade guide.
var gotenberg8Fields = map[string]string{
	"nativePageRanges":           renamedHint("nativePages"),
	"exportBookmarks":            renamedHint("nativeBookmarks"),
	"generateTaggedPdf":          renamedHint("nativeTaggedPdf"),
	"singlePageSheets":           renamedHint("singlePage"),
	"quality":                    renamedHint("nativeQuality"),
	"losslessImageCompression":   renamedHint("nativeLosslessImageCompression"),
	"reduceImageResolution":      renamedHint("nativeReduceImageResolution"),
	"maxImageResolution":         renamedHint("nativeMaxImageResolution"),
	"nativeWatermarkFontHeight":  renamedHint("nativeWatermarkFontSize"),
	"nativeWatermarkFontName":    renamedHint("nativeWatermarkFont"),
	"nativeWatermarkRotateAngle": renamedHint("nativeWatermarkRotation") + ", in degrees",
	"pdfua":                      renamedHint("nativePdfua") + ", which takes the string " + pdfuaProfile,
	"firstPageOnLeft":            "Gotenberg 9 removed it: LibreOffice ignores it",
	"nativePdfFormats":           "Gotenberg 9 removed it: 'nativePdfa' and 'nativePdfua' always apply natively",
	"optimizeImages":             imageQualityHint,
	"imageQuality":               imageQualityHint,
}

// imageQualityHint is the fix of the Gotenberg 8 fields that lowered image
// quality: LibreOffice does at export, while the optimize stage is lossless.
const imageQualityHint = `Gotenberg 9 lowers image quality at export: use 'nativeQuality' or 'nativeReduceImageResolution'; {"op":"optimize"} is lossless`

// pdfaHint is the fix of the Gotenberg 8 'pdfa' field, given the profile it
// sent: 'nativePdfa' writes four PDF/A profiles, a remediate stage the others.
func pdfaHint(profile string) string {
	stage := pdf.PdfaRemediateStage(profile)
	native := libreofficeapi.PdfFormats{PdfA: profile}

	if profile != "" && native.Validate() == nil {
		return fmt.Sprintf("%s, or add %s to 'stages'", renamedHint("nativePdfa"), stage)
	}

	return fmt.Sprintf("%s, which takes PDF/A-1b, PDF/A-2b, PDF/A-3b or PDF/A-4, or add %s to 'stages'", renamedHint("nativePdfa"), stage)
}

// pdfaPdfuaHint is the fix of the Gotenberg 8 'pdfa' and 'pdfua' fields sent
// together in form: 'nativePdfa' and 'nativePdfua' for a profile LibreOffice
// writes with PDF/UA, a remediate stage that pairs them for the others; ok is
// false when form does not hold both. LibreOffice claims PDF/UA-2 for PDF/A-4
// without meeting it, so the route refuses that pair.
func pdfaPdfuaHint(form *api.FormData) (hint string, ok bool) {
	stage, ok := pdf.PdfaPdfuaRemediateStage(form)
	if !ok {
		return "", false
	}

	pdfa := form.Sent("pdfa")
	native := libreofficeapi.PdfFormats{PdfA: pdfa}
	if pdfa != libreofficeapi.PdfA4 && native.Validate() == nil {
		return fmt.Sprintf("Gotenberg 9 renamed 'pdfa' and 'pdfua' 'nativePdfa' and 'nativePdfua', which takes the string %s, or add %s to 'stages'", pdfuaProfile, stage), true
	}

	return fmt.Sprintf("Gotenberg 9 makes %s with PDF/UA with a remediate stage: add %s to 'stages'", pdfa, stage), true
}

// formFieldHint returns the [api.FormData.RejectUnknown] hint of the
// LibreOffice route reading form: a renamed or removed field, or the stage
// that replaced a post-processing field.
func formFieldHint(form *api.FormData) func(field, value string, file bool) string {
	return func(field, value string, file bool) string {
		if !file {
			if field == "pdfa" || field == "pdfua" {
				if hint, ok := pdfaPdfuaHint(form); ok {
					return hint
				}
			}

			if field == "pdfa" {
				return pdfaHint(value)
			}

			if hint, ok := gotenberg8Fields[field]; ok {
				return hint
			}
		}

		return pdf.FormFieldHint(field, value, file)
	}
}
