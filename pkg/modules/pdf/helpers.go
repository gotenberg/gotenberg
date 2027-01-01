package pdf

import (
	"errors"
	"fmt"
	"math"
	"net/url"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/gotenberg/litho/pkg/models"
	litho "github.com/gotenberg/litho/pkg/pdf"
)

// stampFonts maps the 14 standard PDF font names to litho's stamp fonts.
var stampFonts = map[string]litho.StampFont{
	"Helvetica":             litho.FontHelvetica,
	"Helvetica-Bold":        litho.FontHelveticaBold,
	"Helvetica-Oblique":     litho.FontHelveticaOblique,
	"Helvetica-BoldOblique": litho.FontHelveticaBoldOblique,
	"Times-Roman":           litho.FontTimesRoman,
	"Times-Bold":            litho.FontTimesBold,
	"Times-Italic":          litho.FontTimesItalic,
	"Times-BoldItalic":      litho.FontTimesBoldItalic,
	"Courier":               litho.FontCourier,
	"Courier-Bold":          litho.FontCourierBold,
	"Courier-Oblique":       litho.FontCourierOblique,
	"Courier-BoldOblique":   litho.FontCourierBoldOblique,
	"Symbol":                litho.FontSymbol,
	"ZapfDingbats":          litho.FontZapfDingbats,
}

// encryptAlgorithms maps the encrypt algorithms to litho's. AES-256 is the
// default.
var encryptAlgorithms = map[string]models.EncryptAlgorithm{
	"":        models.EncryptAES256,
	"aes256":  models.EncryptAES256,
	"aes128":  models.EncryptAES128,
	"rc4-128": models.EncryptRC4_128,
	"rc4-40":  models.EncryptRC4_40,
}

// requirePages checks a mandatory page range specification is present. Its
// syntax is checked against the document's page count when the stage runs.
func requirePages(pages string) error {
	if strings.TrimSpace(pages) == "" {
		return errors.New(`"pages" must not be empty, for example "1-3,5", "odd" or "last"`)
	}

	return nil
}

// validateOpacity checks an opacity is within 0 (opaque, the default) and 1.
func validateOpacity(opacity float64) error {
	if opacity < 0 || opacity > 1 {
		return fmt.Errorf(`"opacity" must be between 0 and 1, got %g`, opacity)
	}

	return nil
}

// parsePosition returns the stamp position a "position" option names: the
// page's center, the middle of an edge, or a corner. Empty places the stamp
// by "x" and "y" alone.
func parsePosition(position string) (models.StampPosition, error) {
	p, err := litho.ParseStampPosition(position)
	if err != nil {
		return models.PositionNone, fmt.Errorf(`"position" must be center, top-left, top, top-right, left, right, bottom-left, bottom or bottom-right, got %q`, position)
	}

	return p, nil
}

// parseColor parses a "#rrggbb" color into RGB components between 0 and 1.
func parseColor(color string) ([3]float64, error) {
	hex := strings.TrimPrefix(color, "#")
	if len(hex) != 6 || !strings.HasPrefix(color, "#") {
		return [3]float64{}, fmt.Errorf(`"color" must be a #rrggbb hexadecimal color, got %q`, color)
	}

	var rgb [3]float64
	for i := range rgb {
		component, err := strconv.ParseUint(hex[i*2:i*2+2], 16, 8)
		if err != nil {
			return [3]float64{}, fmt.Errorf(`"color" must be a #rrggbb hexadecimal color, got %q`, color)
		}

		rgb[i] = float64(component) / 255
	}

	return rgb, nil
}

// imageMimeType returns the MIME type of a stamp image from its extension.
func imageMimeType(filename string) (string, error) {
	switch strings.ToLower(filepath.Ext(filename)) {
	case ".png":
		return "image/png", nil
	case ".jpg", ".jpeg":
		return "image/jpeg", nil
	default:
		return "", fmt.Errorf(`"image" must be a .png, .jpg or .jpeg file, got %q`, filename)
	}
}

// validateHttpUrl checks an option holds an absolute http or https URL.
func validateHttpUrl(option, raw string) error {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return fmt.Errorf("%q must be an http:// or https:// URL", option)
	}

	return nil
}

// sortedKeys returns the keys of m in lexical order, for error messages.
func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}

	slices.Sort(keys)

	return keys
}

// boolOr returns *b, or fallback when b is nil.
func boolOr(b *bool, fallback bool) bool {
	if b == nil {
		return fallback
	}

	return *b
}

// derefOr returns *v, or fallback when v is nil.
func derefOr[T any](v *T, fallback T) T {
	if v == nil {
		return fallback
	}

	return *v
}

// selectedPages resolves the pages a stage reads: spec, or every page when it
// is empty.
func selectedPages(spec string, pageCount int) ([]int, error) {
	if strings.TrimSpace(spec) != "" {
		return optionPages("pages", spec, pageCount)
	}

	pages := make([]int, pageCount)
	for i := range pages {
		pages[i] = i + 1
	}

	return pages, nil
}

// parsePages resolves a page range specification against a document of
// pageCount pages: litho's, plus "all" on its own, every page.
func parsePages(spec string, pageCount int) ([]int, error) {
	if !strings.EqualFold(strings.TrimSpace(spec), "all") {
		return litho.ParsePageRanges(spec, pageCount)
	}

	pages := make([]int, pageCount)
	for i := range pages {
		pages[i] = i + 1
	}

	return pages, nil
}

// optionPages resolves the page range specification spec of the option named
// option with [parsePages]. Its error names the option and its value.
func optionPages(option, spec string, pageCount int) ([]int, error) {
	pages, err := parsePages(spec, pageCount)
	if err == nil {
		return pages, nil
	}

	return nil, pageOptionError(option, spec, err)
}

// existingPages resolves the page range specification spec of the option named
// option, leaving out the pages past pageCount. It returns no page, and no
// error, when spec selects none of the document's. A specification that does
// not read is an error.
func existingPages(option, spec string, pageCount int) ([]int, error) {
	err := validatePages(spec, math.MaxInt32)
	if err != nil {
		return nil, pageOptionError(option, spec, err)
	}

	spec, ok := clipPages(spec, pageCount)
	if !ok {
		return nil, nil
	}

	// Each part reads and lies in the document: an error is an empty selection.
	pages, err := parsePages(spec, pageCount)
	if err != nil {
		return nil, nil //nolint:nilerr // no page is the answer.
	}

	return pages, nil
}

// clipPages rewrites spec, a page range specification litho reads, to name no
// page past pageCount. ok is false when spec selects only such pages.
func clipPages(spec string, pageCount int) (clipped string, ok bool) {
	var parts []string
	included, kept := false, false

	for part := range strings.SplitSeq(spec, ",") {
		text, exclude := strings.CutPrefix(strings.TrimSpace(part), "!")
		included = included || !exclude

		first, last, isRange := strings.Cut(text, "-")
		start := pageNumber(first, 1)
		if start > pageCount {
			continue
		}
		if isRange && pageNumber(last, pageCount) > pageCount {
			text = fmt.Sprintf("%d-", start)
		}
		if exclude {
			text = "!" + text
		}

		kept = kept || !exclude
		parts = append(parts, text)
	}

	if included && !kept {
		return "", false
	}
	if len(parts) == 0 {
		return "all", true
	}

	return strings.Join(parts, ","), true
}

// pageOptionError names the option whose page range specification spec made
// err.
func pageOptionError(option, spec string, err error) error {
	reason := strings.TrimPrefix(err.Error(), litho.ErrInvalidPageRange.Error()+": ")

	return &stageInputError{message: fmt.Sprintf("%q is invalid (got %q): %s", option, spec, reason), err: err}
}

// validatePages reports whether spec is a page range specification
// [parsePages] accepts for a document of pageCount pages, without expanding
// it. A specification whose parts are valid but select no page passes; only
// [parsePages] tells it.
func validatePages(spec string, pageCount int) error {
	if strings.EqualFold(strings.TrimSpace(spec), "all") {
		return nil
	}

	return litho.ValidatePageRanges(spec, pageCount)
}

// pdfDatePattern matches a PDF date, D:YYYYMMDDHHmmSSOHH'mm (ISO 32000-1,
// 7.9.4): the year is mandatory and each field after it is optional, the time
// zone included. Some producers write UTC as Z00'00'.
var pdfDatePattern = regexp.MustCompile(`^D:(\d{4})(\d{2})?(\d{2})?(\d{2})?(\d{2})?(\d{2})?(Z(?:00'00'?)?|[+-]\d{2})?(?:'?(\d{2})'?)?$`)

// validatePDFDate checks that value, the option named field, is a PDF date.
// An empty value leaves the field out, and passes.
func validatePDFDate(field, value string) error {
	if value == "" {
		return nil
	}

	invalid := fmt.Errorf(`"%s" must be a PDF date, such as "D:20261001090000Z" (D: then the year, month, day, hours, minutes and seconds, and Z for UTC), got %q`, field, value)

	m := pdfDatePattern.FindStringSubmatch(value)
	if m == nil {
		return invalid
	}

	// Month, day, hours, minutes, seconds: the largest value each takes.
	limits := [...]struct{ min, max int }{{1, 12}, {1, 31}, {0, 23}, {0, 59}, {0, 59}}
	for i, limit := range limits {
		if m[i+2] == "" {
			continue
		}

		n, err := strconv.Atoi(m[i+2])
		if err != nil || n < limit.min || n > limit.max {
			return invalid
		}
	}

	// The offset is a sign and 00 to 23 hours, then 00 to 59 minutes. Z takes
	// neither.
	signed := m[7] != "" && m[7][0] != 'Z'
	if signed {
		hours, err := strconv.Atoi(m[7][1:])
		if err != nil || hours > 23 {
			return invalid
		}
	}

	if m[8] != "" {
		n, err := strconv.Atoi(m[8])
		if !signed || err != nil || n > 59 {
			return invalid
		}
	}

	return nil
}
