package libreoffice

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"path/filepath"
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

// parsePageCount parses the pages to fit a sheet to, up to the largest count
// LibreOffice stores.
func parsePageCount(value string) (int, error) {
	pages, err := strconv.Atoi(value)
	if err != nil || pages < 1 || pages > math.MaxInt16 {
		return 0, fmt.Errorf("want an integer from 1 to %d", math.MaxInt16)
	}

	return pages, nil
}

// intoMargin returns a [api.FormData.Custom] binding that points target to
// inches, the value [api.FormData.Inches] parsed from the same field, and keeps
// target nil when the field is empty, so that a zero margin tells from none.
func intoMargin(target **float64, inches *float64) func(string) error {
	return func(value string) error {
		if value == "" {
			return nil
		}

		if *inches < 0 {
			return errors.New("want a length of 0 or more")
		}

		*target = inches

		return nil
	}
}

// checkPageSetup rejects the margins and the fit that no document can take: a
// fit of sheets that singlePage prints on one page, and margins as large as the
// paper of the request. LibreOffice checks them against a document's own paper.
func checkPageSetup(options libreofficeapi.Options) error {
	if options.SinglePageSheets && (options.FitToPagesWide != nil || options.FitToPagesTall != nil) {
		return api.NewSentinelHttpError(
			http.StatusBadRequest,
			"Invalid form data: 'singlePage' prints each sheet on one page: remove it, or remove 'fitToPagesWide' and 'fitToPagesTall'",
		)
	}

	if options.PaperWidth == 0 || options.PaperHeight == 0 {
		return nil
	}

	width, height := options.PaperWidth, options.PaperHeight
	if options.Landscape {
		width, height = max(width, height), min(width, height)
	}

	err := checkMargins(options, width, height)
	if err != nil && options.KeepPageOrientation && checkMargins(options, height, width) == nil {
		// LibreOffice tells which way the pages of the document are.
		return nil
	}

	return err
}

// checkMargins rejects the margins that leave no room on a page of width by
// height inches.
func checkMargins(options libreofficeapi.Options, width, height float64) error {
	for _, axis := range []struct {
		name  string
		paper float64
		sides []margin
	}{
		{"height", height, []margin{{"marginTop", options.MarginTop}, {"marginBottom", options.MarginBottom}}},
		{"width", width, []margin{{"marginLeft", options.MarginLeft}, {"marginRight", options.MarginRight}}},
	} {
		total := 0.0
		for _, side := range axis.sides {
			if side.inches != nil {
				total += *side.inches
			}
		}

		if total < axis.paper {
			continue
		}

		names := setMargins(axis.sides)
		verb := "leave"
		if len(names) == 1 {
			verb = "leaves"
		}

		return api.NewSentinelHttpError(
			http.StatusBadRequest,
			fmt.Sprintf("Invalid form data: %s %s no room for the content: want less than the %s of the page, %.2fin", strings.Join(names, " and "), verb, axis.name, axis.paper),
		)
	}

	return nil
}

// errWantSheets happens when the sheets form field is not a JSON array of names
// or of numbers.
var errWantSheets = errors.New(`want a JSON array of sheet names, such as ["Budget","2026"], or of sheet numbers from 1, such as [1,3]`)

// parseSheets reads the sheets form field: the names of the sheets to print, or
// their numbers, not both.
func parseSheets(value string) (names []string, numbers []int, err error) {
	if value == "" {
		return nil, nil, nil
	}

	if json.Unmarshal([]byte(value), &names) == nil {
		if slices.Contains(names, "") {
			return nil, nil, errWantSheets
		}

		return names, nil, nil
	}

	if json.Unmarshal([]byte(value), &numbers) != nil || slices.ContainsFunc(numbers, func(n int) bool { return n < 1 }) {
		return nil, nil, errWantSheets
	}

	return nil, numbers, nil
}

// workbookExtensions lists the formats that hold several named sheets, or may:
// an .xml or a .uof file is a workbook or another document. A CSV file and the
// like hold one sheet, which LibreOffice names after the file.
var workbookExtensions = []string{
	".123", ".fods", ".numbers", ".ods", ".ots", ".pxl", ".sdc", ".stc", ".sxc",
	".uof", ".uos", ".wb2", ".wk1", ".wks", ".xls", ".xlsb", ".xlsm", ".xlsx",
	".xlt", ".xltm", ".xltx", ".xlw", ".xml",
}

// isWorkbook reports whether the document at path has sheets to select.
func isWorkbook(path string) bool {
	return slices.Contains(workbookExtensions, strings.ToLower(filepath.Ext(path)))
}

// checkSheetFields rejects the form fields about the sheets of a workbook when
// no document of the request is one.
func checkSheetFields(form *api.FormData, inputPaths []string) error {
	if slices.ContainsFunc(inputPaths, isWorkbook) {
		return nil
	}

	for _, field := range []string{"sheets", "exportHiddenSheets"} {
		if form.Sent(field) != "" {
			return api.NewSentinelHttpError(
				http.StatusBadRequest,
				fmt.Sprintf("Invalid form data: form field '%s' applies to workbooks, such as .xlsx and .ods files, and the request has none", field),
			)
		}
	}

	return nil
}

// margin is a margin form field and its value, nil when the client sets none.
type margin struct {
	field  string
	inches *float64
}

// setMargins returns the quoted names of the margins the client sets.
func setMargins(margins []margin) []string {
	var names []string
	for _, m := range margins {
		if m.inches != nil {
			names = append(names, "'"+m.field+"'")
		}
	}

	return names
}

// marginsTooLargeMessage tells which form fields to lower when the margins
// leave no room on a page of the document.
func marginsTooLargeMessage(filename string, options libreofficeapi.Options) string {
	names := setMargins([]margin{
		{"marginTop", options.MarginTop},
		{"marginRight", options.MarginRight},
		{"marginBottom", options.MarginBottom},
		{"marginLeft", options.MarginLeft},
	})

	list, noun := names[0], "field"
	if last := len(names) - 1; last > 0 {
		list, noun = strings.Join(names[:last], ", ")+" and "+names[last], "fields"
	}

	return fmt.Sprintf("The margins leave no room for the content on a page of the document '%s'. Lower the %s form %s.", filename, list, noun)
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
