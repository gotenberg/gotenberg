package libreoffice

import (
	"errors"
	"fmt"
	"net/http"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/gotenberg/gotenberg/v9/pkg/modules/api"
	libreofficeapi "github.com/gotenberg/gotenberg/v9/pkg/modules/libreoffice/api"
)

const (
	// maxCSVSeparators is the number of separators a CSV can have.
	maxCSVSeparators = 8

	// maxRepeatRows is the number of rows of a sheet.
	maxRepeatRows = 1048576
)

var (
	csvExtensions = []string{".csv", ".tsv"}

	// workbookExtensions lists the formats that hold several named sheets, or may:
	// an .xml or a .uof file is a workbook or another document. A CSV file and the
	// like hold one sheet, which LibreOffice names after the file.
	workbookExtensions = []string{
		".123", ".fods", ".numbers", ".ods", ".ots", ".pxl", ".sdc", ".stc", ".sxc",
		".uof", ".uos", ".wb2", ".wk1", ".wks", ".xls", ".xlsb", ".xlsm", ".xlsx",
		".xlt", ".xltm", ".xltx", ".xlw", ".xml",
	}

	// spreadsheetExtensions lists the files LibreOffice opens as spreadsheets,
	// and two formats that hold a spreadsheet or another document: .cwk and
	// .vor.
	spreadsheetExtensions = slices.Concat(workbookExtensions, []string{
		".csv", ".cwk", ".dbf", ".dif", ".slk", ".tsv", ".vor",
	})
)

// spreadsheetFields lists the form fields a request must have a document for,
// with the files they apply to.
var spreadsheetFields = []struct {
	field      string
	extensions []string
	files      string
}{
	{"csvSeparators", csvExtensions, ".csv and .tsv files"},
	{"csvDetectTypes", csvExtensions, ".csv and .tsv files"},
	{"sheets", workbookExtensions, "workbooks, such as .xlsx and .ods files"},
	{"exportHiddenSheets", workbookExtensions, "workbooks, such as .xlsx and .ods files"},
	{"repeatRows", spreadsheetExtensions, "spreadsheets"},
	{"printGridlines", spreadsheetExtensions, "spreadsheets"},
	{"printHeadings", spreadsheetExtensions, "spreadsheets"},
	{"recalculate", spreadsheetExtensions, "spreadsheets"},
}

// parseCSVSeparators checks the characters that separate the cells of a CSV. \t
// stands for a tab, which a form does not send well.
func parseCSVSeparators(value string) (string, error) {
	separators := strings.ReplaceAll(value, `\t`, "\t")
	if utf8.RuneCountInString(separators) > maxCSVSeparators {
		return "", fmt.Errorf("want at most %d characters", maxCSVSeparators)
	}

	for _, r := range separators {
		// LibreOffice splits on UTF-16 units: a character past U+FFFF is two.
		if r == '"' || r == '\n' || r == '\r' || r == 0 || r == utf8.RuneError || r > 0xFFFF {
			return "", errors.New(`want characters such as ; or \t, not a double quote nor a line break`)
		}
	}

	return separators, nil
}

// parseRepeatRows parses the number of rows to repeat, up to the rows of a
// sheet.
func parseRepeatRows(value string) (int, error) {
	rows, err := strconv.Atoi(value)
	if err != nil || rows < 1 || rows > maxRepeatRows {
		return 0, fmt.Errorf("want an integer from 1 to %d", maxRepeatRows)
	}

	return rows, nil
}

// intoBoolPointer returns a [api.FormData.Custom] binding that points target to
// a new bool, and keeps target nil when the field is empty, so that false tells
// from none.
func intoBoolPointer(target **bool) func(string) error {
	return func(value string) error {
		if value == "" {
			return nil
		}

		b, err := strconv.ParseBool(value)
		if err != nil {
			return errors.New("want true or false")
		}

		*target = &b

		return nil
	}
}

// checkSpreadsheetFields rejects a field that applies to none of the documents
// at inputPaths. sent returns the value of a form field.
func checkSpreadsheetFields(sent func(field string) string, inputPaths []string) error {
	for _, f := range spreadsheetFields {
		if sent(f.field) == "" {
			continue
		}

		applies := slices.ContainsFunc(inputPaths, func(path string) bool {
			return slices.Contains(f.extensions, strings.ToLower(filepath.Ext(path)))
		})
		if !applies {
			return api.NewSentinelHttpError(
				http.StatusBadRequest,
				fmt.Sprintf("Invalid form data: form field '%s' applies to %s, and the request has none", f.field, f.files),
			)
		}
	}

	return nil
}

// checkSheetSetup rejects what LibreOffice cannot print with singlePage: rows
// to repeat on other pages, which a sheet on one page does not have, and the
// gridlines and the headings, which it draws out of place.
func checkSheetSetup(options libreofficeapi.Options) error {
	if !options.SinglePageSheets {
		return nil
	}

	if options.RepeatRows != nil {
		return api.NewSentinelHttpError(
			http.StatusBadRequest,
			"Invalid form data: 'singlePage' prints each sheet on one page: remove it, or remove 'repeatRows'",
		)
	}

	for _, f := range []struct {
		field string
		value *bool
	}{{"printGridlines", options.PrintGridlines}, {"printHeadings", options.PrintHeadings}} {
		if f.value != nil && *f.value {
			return api.NewSentinelHttpError(
				http.StatusBadRequest,
				fmt.Sprintf("Invalid form data: '%s' does not combine with 'singlePage': set it to false, or remove one of them", f.field),
			)
		}
	}

	return nil
}
