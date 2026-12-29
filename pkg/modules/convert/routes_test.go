package convert

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"math"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/gotenberg/litho/pkg/models"
	litho "github.com/gotenberg/litho/pkg/pdf"
	"github.com/labstack/echo/v5"
	flag "github.com/spf13/pflag"

	"github.com/gotenberg/gotenberg/v9/pkg/gotenberg"
	"github.com/gotenberg/gotenberg/v9/pkg/modules/api"
	"github.com/gotenberg/gotenberg/v9/pkg/modules/pdf"
)

// testdata holds the documents the integration tests convert.
const testdata = "../../../test/integration/testdata"

// provision returns the module provisioned with args.
func provision(t *testing.T, args ...string) *Convert {
	t.Helper()

	// Provisioning needs the global logger.
	for _, name := range []string{"OTEL_TRACES_EXPORTER", "OTEL_METRICS_EXPORTER", "OTEL_LOGS_EXPORTER"} {
		t.Setenv(name, "none")
	}
	shutdown, err := gotenberg.StartTelemetry(gotenberg.TelemetryConfig{
		ServiceName:     "tests",
		ServiceVersion:  "tests",
		LogLevel:        gotenberg.ErrorLoggingLevel,
		LogStdFormat:    gotenberg.JsonLoggingFormat,
		LogStdLevelCase: gotenberg.LowerLevelCase,
	})
	if err != nil {
		t.Fatalf("start telemetry: %v", err)
	}
	t.Cleanup(func() { _ = shutdown(context.Background()) })

	descriptors := []gotenberg.ModuleDescriptor{new(pdf.PDF).Descriptor(), new(Convert).Descriptor()}

	fs := flag.NewFlagSet("tests", flag.ContinueOnError)
	gotenberg.AddOutboundFlags(fs)
	gotenberg.AddDisableFlag(fs)
	for _, desc := range descriptors {
		fs.AddFlagSet(desc.FlagSet)
	}
	err = fs.Parse(args)
	if err != nil {
		t.Fatalf("parse flags: %v", err)
	}

	ctx := gotenberg.NewContext(gotenberg.ParsedFlags{FlagSet: fs}, descriptors)
	mod := new(Convert)
	err = mod.Provision(ctx)
	if err != nil {
		t.Fatalf("provision: %v", err)
	}

	return mod
}

// upload copies the files of testdata to the directory of a request, and
// returns their paths by filename.
func upload(t *testing.T, dir string, names ...string) map[string]string {
	t.Helper()

	files := make(map[string]string, len(names))
	for _, name := range names {
		b, err := os.ReadFile(filepath.Join(testdata, name))
		if err != nil {
			t.Fatalf("read fixture: %v", err)
		}

		path := filepath.Join(dir, filepath.Base(name))
		err = os.WriteFile(path, b, 0o600)
		if err != nil {
			t.Fatalf("write fixture: %v", err)
		}
		files[filepath.Base(name)] = path
	}

	return files
}

// request calls the route at path, and returns the context it filled.
func request(t *testing.T, mod *Convert, path string, values map[string]string, names ...string) (*api.ContextMock, error) {
	t.Helper()

	return requestFiles(t, mod, path, values, upload(t, t.TempDir(), names...))
}

// requestFiles calls the route at path with files, paths by filename, and
// returns the context it filled.
func requestFiles(t *testing.T, mod *Convert, path string, values, files map[string]string) (*api.ContextMock, error) {
	t.Helper()

	routes, err := mod.Routes()
	if err != nil {
		t.Fatalf("routes: %v", err)
	}

	requestCtx, cancel := context.WithTimeout(t.Context(), time.Minute)
	t.Cleanup(cancel)

	ctx := &api.ContextMock{Context: &api.Context{Context: requestCtx}}
	ctx.SetDirPath(t.TempDir())
	ctx.SetLogger(slog.New(slog.DiscardHandler))
	ctx.SetFiles(files)

	form := make(map[string][]string, len(values))
	for key := range maps.Keys(values) {
		form[key] = []string{values[key]}
	}
	ctx.SetValues(form)

	for _, route := range routes {
		if route.Path != path {
			continue
		}

		c := echo.New().NewContext(httptest.NewRequest(http.MethodPost, path, nil), httptest.NewRecorder())
		c.Set("context", ctx.Context)

		return ctx, route.Handler(c)
	}

	t.Fatalf("no route at %s", path)

	return nil, nil
}

// wantStatus fails the test unless err answers with status and a message
// that holds want.
func wantStatus(t *testing.T, err error, status int, want string) {
	t.Helper()

	if err == nil {
		t.Fatalf("error = nil, want status %d", status)
	}
	got, message := api.ParseError(err)
	if got != status || !strings.Contains(message, want) {
		t.Fatalf("answer = %d %q, want %d with %q (error: %v)", got, message, status, want, err)
	}
}

func TestDocumentsRoute_Formats(t *testing.T) {
	mod := provision(t)

	for _, name := range []string{
		"pages_3.docx", "picture_800x600.odt", "libreoffice-comment.fodt", "locale.xlsx", "sheet.csv",
		"slideshow.ppsx", "slideshow.ppsm", "libreoffice-hidden-slides.fodp", "notes.txt", "watermark.png",
		"page_1.rtf", "email.eml", "email.msg", "book.epub", "drawing.emf",
	} {
		t.Run(name, func(t *testing.T) {
			ctx, err := request(t, mod, "/forms/convert", nil, name)
			if err != nil {
				t.Fatalf("convert: %v", err)
			}

			paths := ctx.OutputPaths()
			if len(paths) != 1 {
				t.Fatalf("outputs = %v, want one", paths)
			}
			b, err := os.ReadFile(paths[0])
			if err != nil || !strings.HasPrefix(string(b), "%PDF-") {
				t.Fatalf("output is no PDF: %v", err)
			}
			if got := ctx.OriginalFilename(paths[0]); got != name+".pdf" {
				t.Errorf("filename = %q, want %q", got, name+".pdf")
			}
		})
	}
}

func TestDocumentsRoute_Refusals(t *testing.T) {
	mod := provision(t)

	for _, tc := range []struct {
		name   string
		values map[string]string
		files  []string
		status int
		want   string
	}{
		{name: "no file", status: 400, want: "no document to convert"},
		{name: "unknown format", files: []string{"bomb.zip"}, status: 400, want: "does not read 'bomb.zip'; it reads ."},
		{name: "html", files: []string{"page-1-html/index.html"}, status: 400, want: "/forms/convert/html"},
		{name: "corrupted", files: []string{"broken.png"}, status: 400, want: "could not read the document 'broken.png'"},
		{name: "field of another kind", values: map[string]string{"csvSeparators": ";"}, files: []string{"page_1.docx"}, status: 400, want: "form field 'csvSeparators' applies to .csv and .tsv files, and the request has none"},
		{name: "pages past the end", values: map[string]string{"pages": "40"}, files: []string{"page_1.docx"}, status: 400, want: "form field 'pages' is invalid (got '40') for the document 'page_1.docx': page 40 out of range [1, 1]"},
		{name: "single page and paper", values: map[string]string{"singlePage": "true", "paperSize": "A4"}, files: []string{"locale.xlsx"}, status: 400, want: "'singlePage' gives the page the size of its sheet"},
		{name: "huge paper", values: map[string]string{"paperWidth": "5000", "paperHeight": "11"}, files: []string{"page_1.docx"}, status: 400, want: "form field 'paperWidth' is invalid (got '5000', want from 0.05 to 200 inches)"},
		{name: "no language", values: map[string]string{"language": "___"}, files: []string{"page_1.docx"}, status: 400, want: "form field 'language' is invalid (got '___', want a BCP 47 language tag, such as en or pt-BR)"},
		{name: "text without room", values: map[string]string{"marginLeft": "5", "marginRight": "5"}, files: []string{"notes.txt"}, status: 400, want: "form fields 'marginLeft' and 'marginRight' make 10 inches, and leave no room on a page 8.268 inches wide"},
		{name: "margins past the paper", values: map[string]string{"marginLeft": "5", "marginRight": "5", "paperSize": "A5"}, files: []string{"page_1.docx"}, status: 400, want: "form fields 'marginLeft' and 'marginRight' make 10 inches, and leave no room on a page 5.827 inches wide"},
		{name: "margins past the portrait paper alone", values: map[string]string{"marginLeft": "3", "marginRight": "3", "paperSize": "A5"}, files: []string{"page_1.docx"}, status: 400, want: "leave no room for the content on a page of the document 'page_1.docx'. Lower the 'marginRight' and 'marginLeft' form fields."},
		{name: "margins past the portrait paper asked for", values: map[string]string{"marginLeft": "3", "marginRight": "3", "paperSize": "A5", "landscape": "false"}, files: []string{"page_1.docx"}, status: 400, want: "leave no room on a page 5.827 inches wide"},
		{name: "low paper", values: map[string]string{"paperWidth": "4", "paperHeight": "0.2"}, files: []string{"page_1.docx"}, status: 400, want: "leaves no room for text"},
		{name: "single page and pages", values: map[string]string{"singlePage": "true", "pages": "1"}, files: []string{"page_1.docx"}, status: 400, want: "'singlePage' makes one page of a text document or an email: remove 'pages'"},
		{name: "single page of a text file", values: map[string]string{"singlePage": "true"}, files: []string{"notes.txt"}, status: 400, want: "form field 'singlePage' applies to spreadsheets, text documents and emails, but not to .txt files"},
		{name: "single page and repeated rows", values: map[string]string{"singlePage": "true", "repeatRows": "1"}, files: []string{"sheet.csv"}, status: 400, want: "remove 'repeatRows'"},
		{name: "no repeated row", values: map[string]string{"repeatRows": "0"}, files: []string{"sheet.csv"}, status: 400, want: "form field 'repeatRows' is invalid (got '0'"},
		{name: "repeated rows of a text document", values: map[string]string{"repeatRows": "1"}, files: []string{"page_1.docx"}, status: 400, want: "form field 'repeatRows' applies to spreadsheets, and the request has none"},
		{name: "repeated rows without room", values: map[string]string{"repeatRows": "70"}, files: []string{"libreoffice-page-setup.csv"}, status: 400, want: "70 repeated rows leave no room"},
		{name: "gridlines that are no switch", values: map[string]string{"printGridlines": "maybe"}, files: []string{"sheet.csv"}, status: 400, want: "form field 'printGridlines' is invalid (got 'maybe'"},
		{name: "headings of slides", values: map[string]string{"printHeadings": "true"}, files: []string{"slideshow.ppsx"}, status: 400, want: "form field 'printHeadings' applies to spreadsheets, and the request has none"},
		{name: "both notes", values: map[string]string{"exportNotes": "true", "exportNotesInMargin": "true"}, files: []string{"page_1.docx"}, status: 400, want: "set 'exportNotes' or 'exportNotesInMargin', not both"},
		{name: "notes in the margin of a sheet", values: map[string]string{"exportNotesInMargin": "true"}, files: []string{"locale.xlsx"}, status: 400, want: "form field 'exportNotesInMargin' applies to text documents"},
		{name: "handouts of five", values: map[string]string{"slidesPerPage": "5"}, files: []string{"slideshow.ppsx"}, status: 400, want: "want 1, 2, 3, 4, 6 or 9"},
		{name: "handouts and notes", values: map[string]string{"slidesPerPage": "2", "exportNotesPages": "true"}, files: []string{"slideshow.ppsx"}, status: 400, want: "remove 'exportNotesPages' and 'exportOnlyNotesPages'"},
		{name: "recalculated CSV", values: map[string]string{"recalculate": "true"}, files: []string{"sheet.csv"}, status: 400, want: "form field 'recalculate' applies to workbooks"},
		{name: "types of a workbook", values: map[string]string{"csvDetectTypes": "false"}, files: []string{"locale.xlsx"}, status: 400, want: "form field 'csvDetectTypes' applies to .csv and .tsv files, and the request has none"},
		{name: "unknown sheet number", values: map[string]string{"sheets": "[3]"}, files: []string{"libreoffice-page-setup.fods"}, status: 400, want: "'libreoffice-page-setup.fods': the workbook has no sheet 3: it has 2"},
		{name: "sheet number zero", values: map[string]string{"sheets": "[0]"}, files: []string{"locale.xlsx"}, status: 400, want: "or of sheet numbers from 1, such as [1,3]"},
		{name: "sheet names and numbers", values: map[string]string{"sheets": `["Wide",2]`}, files: []string{"locale.xlsx"}, status: 400, want: "want a JSON array of sheet names"},
		{name: "margins past the page of a document", values: map[string]string{"marginTop": "20"}, files: []string{"page_1.docx"}, status: 400, want: "The margins leave no room for the content on a page of the document 'page_1.docx'. Lower the 'marginTop' form field."},
		{name: "margins past the page of a sheet", values: map[string]string{"marginLeft": "20", "marginRight": "0", "marginTop": "1cm"}, files: []string{"locale.xlsx"}, status: 400, want: "The margins leave no room for the content on a page of the document 'locale.xlsx'. Lower the 'marginTop', 'marginRight' and 'marginLeft' form fields."},
		{name: "negative margin", values: map[string]string{"marginTop": "-1"}, files: []string{"page_1.docx"}, status: 400, want: "want a length of 0 or more"},
		{name: "margins of a presentation", values: map[string]string{"marginTop": "1"}, files: []string{"slideshow.ppsx"}, status: 400, want: "form field 'marginTop' applies to text documents, spreadsheets, emails and books, and the request has none"},
		{name: "fitted text", values: map[string]string{"fitToPagesWide": "1"}, files: []string{"page_1.docx"}, status: 400, want: "form field 'fitToPagesWide' applies to spreadsheets, and the request has none"},
		{name: "fit to no page", values: map[string]string{"fitToPagesTall": "0"}, files: []string{"locale.xlsx"}, status: 400, want: "form field 'fitToPagesTall' is invalid (got '0'"},
		{name: "single page and fit", values: map[string]string{"singlePage": "true", "fitToPagesWide": "1"}, files: []string{"locale.xlsx"}, status: 400, want: "remove 'fitToPagesWide' and 'fitToPagesTall'"},
		{name: "half a paper", values: map[string]string{"paperWidth": "5"}, files: []string{"page_1.docx"}, status: 400, want: "both 'paperWidth' and 'paperHeight'"},
		{name: "unknown sheet", values: map[string]string{"sheets": `["Nope"]`}, files: []string{"locale.xlsx"}, status: 400, want: `Invalid form data for the document 'locale.xlsx': the workbook has no sheet named "Nope"`},
		{name: "unknown locale", values: map[string]string{"locale": "xx-YY"}, files: []string{"locale.xlsx"}, status: 400, want: "xx-YY"},
		{name: "bad separators", values: map[string]string{"csvSeparators": `"`}, files: []string{"sheet.csv"}, status: 400, want: "not a double quote"},
		{name: "single page of a book", values: map[string]string{"singlePage": "true"}, files: []string{"book.epub"}, status: 400, want: "form field 'singlePage' applies to spreadsheets, text documents and emails"},
		{name: "book without room", values: map[string]string{"marginLeft": "5", "marginRight": "5"}, files: []string{"book.epub"}, status: 400, want: "leave no room on a page 8.268 inches wide"},
		{name: "unknown email attachments", values: map[string]string{"emailAttachments": "attached"}, files: []string{"email.eml"}, status: 400, want: "form field 'emailAttachments' is invalid (got 'attached', want embedded, listed or merged)"},
		{name: "email attachments of a document", values: map[string]string{"emailAttachments": "merged"}, files: []string{"page_1.docx"}, status: 400, want: "form field 'emailAttachments' applies to .eml and .msg files, and the request has none"},
		{name: "encrypted email", files: []string{"email_encrypted.eml"}, status: 400, want: "The email 'email_encrypted.eml' is encrypted. Open it in the mail application of its recipient"},
		{name: "no password", files: []string{"protected_page_1.docx"}, status: 400, want: "is password-protected"},
		{name: "wrong password", values: map[string]string{"password": "bar"}, files: []string{"protected_page_1.docx"}, status: 400, want: "password for the document 'protected_page_1.docx' is incorrect"},
		{name: "missing font", values: map[string]string{"failOnMissingFonts": "true"}, files: []string{"missing_font.docx"}, status: 409, want: "Gotenberg Missing Font"},
		{name: "engine field", values: map[string]string{"nativePages": "1"}, files: []string{"page_1.docx"}, status: 400, want: "this route takes 'pages'"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := request(t, mod, "/forms/convert", tc.values, tc.files...)
			wantStatus(t, err, tc.status, tc.want)
		})
	}
}

func TestDocumentOptions_Margins(t *testing.T) {
	inches := func(v float64) *float64 { return &v }

	for _, tc := range []struct {
		name string
		sent sentMargins
		want int
	}{
		{"none", sentMargins{}, 0},
		{"zero is a margin", sentMargins{left: inches(0)}, 1},
		{"all", sentMargins{inches(1), inches(1), inches(1), inches(1)}, 4},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := len(tc.sent.options()); got != tc.want {
				t.Errorf("%d margins sent to litho, want %d", got, tc.want)
			}
		})
	}
}

// firstText returns the pages of a PDF, and how far from the left edge, in
// inches, the first text of its first page starts.
func firstText(t *testing.T, path string) (int, float64) {
	t.Helper()

	r, err := litho.OpenFile(t.Context(), path)
	if err != nil {
		t.Fatalf("open output: %v", err)
	}
	defer func() { _ = r.Close() }()

	pages, err := r.PageCount(t.Context())
	if err != nil {
		t.Fatalf("count pages: %v", err)
	}
	elements, err := r.ExtractTextElements(t.Context(), 1)
	if err != nil {
		t.Fatalf("extract text: %v", err)
	}

	left := math.Inf(1)
	for _, e := range elements {
		if strings.TrimSpace(e.Text) != "" {
			left = min(left, e.X)
		}
	}

	return pages, left / pointsPerInch
}

// TestDocumentsRoute_Margins checks that a margin reaches every kind of
// document that takes one, zero included, and that a side left out keeps the
// margin of the document.
func TestDocumentsRoute_Margins(t *testing.T) {
	mod := provision(t)

	for _, name := range []string{"pages_3.docx", "libreoffice-comment.fodt", "table.xlsx", "sheet.csv", "notes.txt"} {
		t.Run(name, func(t *testing.T) {
			left := func(values map[string]string) float64 {
				ctx, err := request(t, mod, "/forms/convert", values, name)
				if err != nil {
					t.Fatalf("convert: %v", err)
				}
				_, x := firstText(t, ctx.OutputPaths()[0])

				return x
			}

			own := left(nil)
			if got := left(map[string]string{"marginRight": "1"}); math.Abs(got-own) > 0.001 {
				t.Errorf("another side moved the text from %.3f to %.3f inches", own, got)
			}
			// A cell sets its text a little inside its border.
			for value, want := range map[string]float64{"0": 0, "5.08cm": 2} {
				if got := left(map[string]string{"marginLeft": value}); got < want-0.01 || got > want+0.06 {
					t.Errorf("the text starts %.3f inches from the edge with a left margin of %s, want %g", got, value, want)
				}
			}
		})
	}
}

// TestDocumentsRoute_Fields checks what each field makes of the pages: their
// count, their sizes in points, texts they hold or leave out, and whether an encoding is guessed.
func TestDocumentsRoute_Fields(t *testing.T) {
	mod := provision(t)

	const portrait, landscape = "612x792", "792x612"
	for _, tc := range []struct {
		name    string
		file    string
		values  map[string]string
		sizes   []string
		pages   int
		holds   string
		lacks   string
		guessed bool
	}{
		{name: "paper of mixed pages", file: "libreoffice-page-setup.fodt", values: map[string]string{"paperSize": "Letter"}, sizes: []string{portrait, portrait, landscape}},
		{name: "portrait paper", file: "libreoffice-page-setup.fodt", values: map[string]string{"paperSize": "Letter", "landscape": "false"}, sizes: []string{portrait, portrait, portrait}},
		{name: "exact paper", file: "libreoffice-page-setup.fodt", values: map[string]string{"paperWidth": "8.5", "paperHeight": "11"}, sizes: []string{portrait, portrait, portrait}},
		{name: "portrait without a paper", file: "libreoffice-page-setup.fodt", values: map[string]string{"landscape": "false"}, sizes: []string{"595x842", "595x842", "842x595"}},
		{name: "paper of slides", file: "libreoffice-hidden-slides.fodp", values: map[string]string{"paperSize": "Letter"}, sizes: []string{landscape, landscape}},
		{name: "paper of a CSV", file: "sheet.csv", values: map[string]string{"paperSize": "Letter"}, sizes: []string{portrait}},
		{name: "one page of a text document", file: "pages_3.docx", values: map[string]string{"singlePage": "true"}, pages: 1, holds: "Page 3"},
		{name: "one page of a text document on a paper", file: "pages_3.docx", values: map[string]string{"singlePage": "true", "paperSize": "A5"}, pages: 1, holds: "Page 3"},
		{name: "two slides a page", file: "libreoffice-hidden-slides.fodp", values: map[string]string{"slidesPerPage": "2"}, pages: 1, holds: "Slide 3"},
		{name: "two slides a page, hidden ones too", file: "libreoffice-hidden-slides.fodp", values: map[string]string{"slidesPerPage": "2", "exportHiddenSlides": "true"}, pages: 2, holds: "Slide 4"},
		{name: "sheet number", file: "libreoffice-page-setup.fods", values: map[string]string{"sheets": "[2]"}, pages: 1, holds: "Small", lacks: "Wide"},
		{name: "stored result", file: "stale_formula.xlsx", pages: 1, holds: "5", lacks: "20"},
		{name: "computed result", file: "stale_formula.xlsx", values: map[string]string{"recalculate": "true"}, pages: 1, holds: "20", lacks: "5"},
		{name: "headings", file: "sheet.csv", values: map[string]string{"printHeadings": "true"}, pages: 1, holds: "B"},
		{name: "values found", file: "windows_1252.csv", pages: 1, holds: "Hélène", lacks: ";", guessed: true},
		{name: "values as written", file: "sheet.csv", values: map[string]string{"csvDetectTypes": "false"}, pages: 1, holds: "100"},
		{name: "encoding of the locale", file: "windows_1252.csv", values: map[string]string{"locale": "pl-PL"}, pages: 1, holds: "Hélčne"},
		{name: "tabs", file: "sheet.tsv", pages: 1, holds: "Alice"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, err := request(t, mod, "/forms/convert", tc.values, tc.file)
			if err != nil {
				t.Fatalf("convert: %v", err)
			}

			r, err := litho.OpenFile(t.Context(), ctx.OutputPaths()[0])
			if err != nil {
				t.Fatalf("open output: %v", err)
			}
			defer func() { _ = r.Close() }()

			pages, err := r.PageCount(t.Context())
			if err != nil {
				t.Fatalf("count pages: %v", err)
			}
			var sizes []string
			var content strings.Builder
			for n := 1; n <= pages; n++ {
				page, err := r.Page(t.Context(), n)
				if err != nil {
					t.Fatalf("read page: %v", err)
				}
				sizes = append(sizes, fmt.Sprintf("%.0fx%.0f", page.Width, page.Height))
				elements, err := r.ExtractTextElements(t.Context(), n)
				if err != nil {
					t.Fatalf("extract text: %v", err)
				}
				for _, e := range elements {
					content.WriteString(e.Text)
				}
				content.WriteByte('\n')
			}

			if tc.sizes != nil && !slices.Equal(sizes, tc.sizes) {
				t.Errorf("pages of %v points, want %v", sizes, tc.sizes)
			}
			if tc.pages > 0 && pages != tc.pages {
				t.Errorf("%d pages, want %d", pages, tc.pages)
			}
			if got := content.String(); !strings.Contains(got, tc.holds) || tc.lacks != "" && strings.Contains(got, tc.lacks) {
				t.Errorf("text = %q, want %q and not %q", got, tc.holds, tc.lacks)
			}
			if got := ctx.OutputHeaders()[api.WarningsHeader]; strings.Contains(got, "encoding-guessed") != tc.guessed {
				t.Errorf("warnings = %q, want the encoding guessed %v", got, tc.guessed)
			}
		})
	}
}

// TestDocumentsRoute_FitToPages checks that a sheet too wide and too long for
// a page prints on the pages asked for.
func TestDocumentsRoute_FitToPages(t *testing.T) {
	mod := provision(t)

	row := strings.Repeat("a long enough value;", 20) + "end\n"
	csv := filepath.Join(t.TempDir(), "wide.csv")
	err := os.WriteFile(csv, []byte(strings.Repeat(row, 120)), 0o600)
	if err != nil {
		t.Fatalf("write fixture: %v", err)
	}

	pages := func(values map[string]string) int {
		ctx, err := requestFiles(t, mod, "/forms/convert", values, map[string]string{"wide.csv": csv})
		if err != nil {
			t.Fatalf("convert: %v", err)
		}
		n, _ := firstText(t, ctx.OutputPaths()[0])

		return n
	}

	own, wide := pages(nil), pages(map[string]string{"fitToPagesWide": "1"})
	if own < 4 || wide < 1 || wide >= own {
		t.Errorf("%d pages, %d fitted across, want fewer", own, wide)
	}
	if n := pages(map[string]string{"fitToPagesWide": "1", "fitToPagesTall": "1"}); n != 1 {
		t.Errorf("%d pages fitted both ways, want 1", n)
	}
	// 120 rows take 3 pages down at full size, and as many as they need across.
	if n := pages(map[string]string{"fitToPagesTall": "1"}); n < 2 || n >= own {
		t.Errorf("%d pages fitted down, want the pages across alone, of %d", n, own)
	}
}

// TestDocumentsRoute_FileName checks that the fields and formulas that show the
// name of their document show the one the client gave it, each its own, and not
// the name on disk.
func TestDocumentsRoute_FileName(t *testing.T) {
	mod := provision(t)

	dir := t.TempDir()
	files := make(map[string]string)
	for i, name := range []string{"Q3 #1.fods", "Q4.fods"} {
		uploaded := upload(t, dir, "file-name.fods")["file-name.fods"]
		disk := filepath.Join(dir, fmt.Sprintf("0b0e7bd%d.fods", i))
		err := os.Rename(uploaded, disk)
		if err != nil {
			t.Fatalf("rename fixture: %v", err)
		}
		files[name] = disk
	}

	ctx, err := requestFiles(t, mod, "/forms/convert", nil, files)
	if err != nil {
		t.Fatalf("convert: %v", err)
	}
	if n := len(ctx.OutputPaths()); n != len(files) {
		t.Fatalf("%d outputs, want %d", n, len(files))
	}
	for _, path := range ctx.OutputPaths() {
		name := strings.TrimSuffix(ctx.OriginalFilename(path), ".pdf")
		r, err := litho.OpenFile(t.Context(), path)
		if err != nil {
			t.Fatalf("open output: %v", err)
		}
		text, err := r.ExtractText(t.Context(), 1)
		_ = r.Close()
		if err != nil {
			t.Fatalf("extract text: %v", err)
		}
		if !strings.Contains(text, "'"+name+"'#$Budget") {
			t.Errorf("%s prints %q, want its name", name, text)
		}
	}
}

func TestLocalePaper(t *testing.T) {
	for locale, want := range map[string]models.Paper{
		"":           models.PaperA4,
		"en":         models.PaperA4,
		"en-US":      models.PaperLetter,
		"en-us":      models.PaperLetter,
		"fr-CA":      models.PaperLetter,
		"en-GB":      models.PaperA4,
		"es-419":     models.PaperA4,
		"zh-Hans-CN": models.PaperA4,
		"es-Latn-MX": models.PaperLetter,
		// A language, not a region.
		"ca": models.PaperA4,
	} {
		if got := localePaper(locale); got != want {
			t.Errorf("localePaper(%q) = %v, want %v", locale, got, want)
		}
	}
}

func TestDocumentsRoute_Limits(t *testing.T) {
	t.Run("memory", func(t *testing.T) {
		_, err := request(t, provision(t, "--convert-max-memory=1MiB"), "/forms/convert", nil, "pages_12.docx")
		wantStatus(t, err, 422, "--convert-max-memory (env CONVERT_MAX_MEMORY), now 1MiB")
	})

	t.Run("shared memory", func(t *testing.T) {
		_, err := request(t, provision(t, "--shared-max-memory=1MiB"), "/forms/convert", nil, "pages_12.docx")
		wantStatus(t, err, 422, "--shared-max-memory (env SHARED_MAX_MEMORY)")
	})

	t.Run("pixels", func(t *testing.T) {
		mod := provision(t, "--pdf-max-image-pixels=100000")

		ctx, err := request(t, mod, "/forms/convert", nil, "picture_800x600.docx")
		if err != nil {
			t.Fatalf("convert: %v", err)
		}
		if got := ctx.OutputHeaders()[api.WarningsHeader]; !strings.Contains(got, "limit-reached") {
			t.Errorf("warnings = %q, want limit-reached", got)
		}

		_, err = request(t, mod, "/forms/convert", map[string]string{"failOnLimitReached": "true"}, "picture_800x600.docx")
		wantStatus(t, err, 422, "--pdf-max-image-pixels (env PDF_MAX_IMAGE_PIXELS), now 100000 pixels")
	})

	for _, tc := range []struct {
		name   string
		route  string
		values map[string]string
		files  []string
		limits func(limits *models.Limits)
		status int
		want   string
	}{
		{name: "pages", route: "/forms/convert", files: []string{"pages_3.docx"}, limits: func(l *models.Limits) { l.MaxConvertPages = 2 }, status: 422, want: "'pages_3.docx' makes a PDF of too many pages: more than 2"},
		{name: "output size", route: "/forms/convert", files: []string{"pages_3.docx"}, limits: func(l *models.Limits) { l.MaxConvertOutputBytes = 1024 }, status: 422, want: "'pages_3.docx' makes too large a PDF"},
		{name: "input size", route: "/forms/convert", files: []string{"sheet.csv"}, limits: func(l *models.Limits) { l.MaxConvertInputBytes = 1 }, status: 422, want: "'sheet.csv' is too large to convert"},
		{name: "input size, strict", route: "/forms/convert", values: map[string]string{"failOnLimitReached": "true"}, files: []string{"sheet.csv"}, limits: func(l *models.Limits) { l.MaxConvertInputBytes = 1 }, status: 422, want: "'sheet.csv' passes a limit"},
		{name: "damaged file", route: "/forms/convert", files: []string{"broken.png"}, limits: func(l *models.Limits) { l.MaxConvertPages = 1 }, status: 400, want: "could not read the document 'broken.png'"},
		{name: "HTML pages", route: "/forms/convert/html", files: []string{"pages-12-html/index.html"}, limits: func(l *models.Limits) { l.MaxConvertPages = 2 }, status: 422, want: "'index.html' makes a PDF of too many pages: more than 2"},
		{name: "Markdown input size", route: "/forms/convert/markdown", files: []string{"pages-3-markdown/page_1.md"}, limits: func(l *models.Limits) { l.MaxConvertInputBytes = 1 }, status: 422, want: "'page_1.md' is too large to convert"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mod := provision(t)
			tc.limits(&mod.converter.limits)

			_, err := request(t, mod, tc.route, tc.values, tc.files...)
			wantStatus(t, err, tc.status, tc.want)
		})
	}
}

func TestHTMLRoute(t *testing.T) {
	mod := provision(t)
	const route = "/forms/convert/html"

	for _, tc := range []struct {
		name     string
		values   map[string]string
		files    []string
		status   int
		want     string
		warnings string
	}{
		{name: "asset", values: map[string]string{"failOnResourceLoadingFailed": "true"}, files: []string{"html-with-asset/index.html", "html-with-asset/image.png"}},
		{name: "asset missing", files: []string{"html-with-asset/index.html"}, warnings: "resource-failed"},
		{name: "asset required", values: map[string]string{"failOnResourceLoadingFailed": "true"}, files: []string{"html-with-asset/index.html"}, status: 409, want: "image.png"},
		{name: "header and footer", files: []string{"pages-12-html/index.html", "header-footer-html/header.html", "header-footer-html/footer.html"}},
		{name: "no page", files: []string{"page_1.docx"}, status: 400, want: "form file 'index.html' is required"},
		{name: "script field", values: map[string]string{"waitDelay": "1s"}, files: []string{"page-1-html/index.html"}, status: 400, want: "runs no JavaScript"},
		{name: "single page and pages", values: map[string]string{"singlePage": "true", "pages": "1"}, files: []string{"page-1-html/index.html"}, status: 400, want: "set 'singlePage' or 'pages', not both"},
		{name: "scale", values: map[string]string{"scale": "3"}, files: []string{"page-1-html/index.html"}, status: 400, want: "want a number from 0.1 to 2"},
		{name: "no room", values: map[string]string{"marginTop": "8.2", "landscape": "true"}, files: []string{"page-1-html/index.html"}, status: 400, want: "make 8.59 inches, and leave no room on a page 8.5 inches high"},
		{name: "margin", values: map[string]string{"marginTop": "-1"}, files: []string{"page-1-html/index.html"}, status: 400, want: "want a length of 0 or more"},
		{name: "cookie", values: map[string]string{"cookies": `[{"name":"a b","value":"SECRET","domain":"example.com"}]`}, files: []string{"page-1-html/index.html"}, status: 400, want: "cookie 0 ('a b')"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, err := request(t, mod, route, tc.values, tc.files...)
			if tc.status != 0 {
				wantStatus(t, err, tc.status, tc.want)
				return
			}
			if err != nil {
				t.Fatalf("convert: %v", err)
			}
			// The machine may lack the font of the headers and footers.
			if got := ctx.OutputHeaders()[api.WarningsHeader]; !strings.Contains(got, tc.warnings) {
				t.Errorf("warnings = %q, want %q", got, tc.warnings)
			}
		})
	}
}

func TestMarkdownRoute(t *testing.T) {
	mod := provision(t)
	const route = "/forms/convert/markdown"

	for _, tc := range []struct {
		name   string
		files  []string
		status int
		want   string
	}{
		{name: "one file", files: []string{"pages-3-markdown/page_1.md"}},
		{name: "template", files: []string{"pages-3-markdown/index.html", "pages-3-markdown/page_1.md", "pages-3-markdown/page_2.md", "pages-3-markdown/page_3.md"}},
		{name: "no Markdown", files: []string{"pages-3-markdown/index.html"}, status: 400, want: "no file with the extension .md; the request has 'index.html'"},
		{name: "no template", files: []string{"pages-3-markdown/page_1.md", "pages-3-markdown/page_2.md"}, status: 400, want: `2 Markdown files need an 'index.html' that says where each goes, with {{ toHTML "page_1.md" }}`},
		{name: "file missing", files: []string{"pages-3-markdown/index.html", "pages-3-markdown/page_1.md"}, status: 400, want: "it names 'page_2.md', which the request does not have"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := request(t, mod, route, nil, tc.files...)
			if tc.status != 0 {
				wantStatus(t, err, tc.status, tc.want)
				return
			}
			if err != nil {
				t.Fatalf("convert: %v", err)
			}
		})
	}
}

func TestRequestOptions_Client(t *testing.T) {
	seen := make(chan *http.Request, 1)
	server := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { seen <- r }))
	defer server.Close()

	host := strings.TrimPrefix(server.URL, "http://")
	host, _, _ = strings.Cut(host, ":")
	options := requestOptions{
		cookies: []api.Cookie{{Name: "session", Value: "1", Domain: host}, {Name: "other", Value: "2", Domain: "example.com"}},
		headers: []api.ExtraHttpHeader{{Name: "X-Foo", Value: "bar"}},
	}

	client, err := options.client(t.Context(), slog.New(slog.DiscardHandler), new(gotenberg.OutboundPolicy))
	if err != nil {
		t.Fatalf("client: %v", err)
	}
	resp, err := client.Get(server.URL)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	_ = resp.Body.Close()

	got := <-seen
	if got.Header.Get("X-Foo") != "bar" || got.Header.Get("Cookie") != "session=1" || got.UserAgent() != defaultUserAgent {
		t.Errorf("headers = %v", got.Header)
	}

	refusing, err := options.client(t.Context(), slog.New(slog.DiscardHandler), &gotenberg.OutboundPolicy{DenyPrivateIPs: true})
	if err != nil {
		t.Fatalf("client: %v", err)
	}
	resp, err = refusing.Get(server.URL)
	if err == nil {
		_ = resp.Body.Close()
	}
	if !errors.Is(err, errUnreachable) || gotenberg.FilterRule(err) != "" {
		t.Errorf("a refused request: error = %v, want one that tells nothing of the rules", err)
	}
}

func TestConvert_Disabled(t *testing.T) {
	routes, err := provision(t, "--api-disable=convert").Routes()
	if err != nil || len(routes) != 0 {
		t.Errorf("routes = %v, %v, want none", routes, err)
	}
}

// An email never reaches the network, whatever the outbound rules allow: its
// pictures tell the sender that it was opened.
func TestDocumentsRoute_Email(t *testing.T) {
	ctx, err := request(t, provision(t), "/forms/convert", nil, "email.eml")
	if err != nil {
		t.Fatalf("convert: %v", err)
	}
	if got := ctx.OutputHeaders()[api.WarningsHeader]; !strings.Contains(got, "resource-no-network: ") {
		t.Errorf("warnings = %q, want the picture on the network", got)
	}
}

// wantPDF fails the test unless the one output has the pages and the attached
// files wanted.
func wantPDF(t *testing.T, ctx *api.ContextMock, pages, attached int) {
	t.Helper()

	r, err := litho.OpenFile(t.Context(), ctx.OutputPaths()[0])
	if err != nil {
		t.Fatalf("open PDF: %v", err)
	}
	defer func() { _ = r.Close() }()

	got, err := r.PageCount(t.Context())
	if err != nil || got != pages {
		t.Errorf("pages = %d, %v, want %d", got, err, pages)
	}
	files, err := r.EmbeddedFiles(t.Context())
	if err != nil || len(files) != attached {
		t.Errorf("attached files = %v, %v, want %d", files, err, attached)
	}
}

func TestDocumentsRoute_EmailAttachments(t *testing.T) {
	mod := provision(t)
	for _, tc := range []struct {
		value           string
		pages, attached int
	}{
		{value: "", pages: 1, attached: 1},
		{value: "embedded", pages: 1, attached: 1},
		{value: "listed", pages: 1},
		{value: "merged", pages: 2},
	} {
		t.Run(tc.value, func(t *testing.T) {
			ctx, err := request(t, mod, "/forms/convert", map[string]string{"emailAttachments": tc.value}, "email.eml")
			if err != nil {
				t.Fatalf("convert: %v", err)
			}
			wantPDF(t, ctx, tc.pages, tc.attached)
		})
	}
}

// emailOf returns an email that carries count text files of pages pages.
func emailOf(t *testing.T, name string, count, pages int) map[string]string {
	t.Helper()

	var b strings.Builder
	b.WriteString("From: a@example.com\nSubject: Files\nMIME-Version: 1.0\nContent-Type: multipart/mixed; boundary=\"b\"\n\n")
	b.WriteString("--b\nContent-Type: text/plain\n\nHello\n")
	for i := range count {
		fmt.Fprintf(&b, "--b\nContent-Type: text/plain\nContent-Disposition: attachment; filename=\"%d%s\"\n\n%s\n", i, name, strings.Repeat("a\f", pages-1)+"a")
	}
	b.WriteString("--b--\n")

	path := filepath.Join(t.TempDir(), "files.eml")
	err := os.WriteFile(path, []byte(b.String()), 0o600)
	if err != nil {
		t.Fatalf("write email: %v", err)
	}

	return map[string]string{"files.eml": path}
}

// A client can't split an email: past a limit, the answer tells it to leave
// the files out of the pages.
func TestDocumentsRoute_EmailAttachments_Limits(t *testing.T) {
	mod := provision(t)
	merged := map[string]string{"emailAttachments": "merged"}

	many := emailOf(t, ".txt", 150, 1)
	_, err := requestFiles(t, mod, "/forms/convert", merged, many)
	if err != nil {
		t.Errorf("150 files: %v", err)
	}

	long := emailOf(t, ".txt", 1, 10_000)
	_, err = requestFiles(t, mod, "/forms/convert", merged, long)
	wantStatus(t, err, http.StatusUnprocessableEntity, "merged: more than 10000 pages. Set the 'emailAttachments' form field to embedded or listed and convert the files on their own, or raise --convert-max-memory (env CONVERT_MAX_MEMORY), now 1GiB")

	_, err = requestFiles(t, mod, "/forms/convert", merged, emailOf(t, ".txt", 1, 9<<20))
	wantStatus(t, err, http.StatusUnprocessableEntity, "merged: in '0.txt', source exceeds 16777216 bytes. Set")

	small := provision(t, "--convert-max-memory=8MiB", "--shared-max-memory=none")
	_, err = requestFiles(t, small, "/forms/convert", merged, emailOf(t, ".html", 1, 500_000))
	wantStatus(t, err, http.StatusUnprocessableEntity, "The email 'files.eml' is past a limit with its attached files merged: in '0.html', too much memory to convert. Set the 'emailAttachments' form field to embedded or listed and convert the files on their own, or give the server more memory: --convert-max-memory (env CONVERT_MAX_MEMORY), now 8MiB")

	_, err = requestFiles(t, small, "/forms/convert", merged, many)
	wantStatus(t, err, http.StatusUnprocessableEntity, "merged: too much memory to convert. Set")

	_, err = requestFiles(t, mod, "/forms/convert", nil, long)
	if err != nil {
		t.Errorf("embedded: %v", err)
	}
}

func TestPastMergeLimit(t *testing.T) {
	for err, want := range map[error]bool{
		litho.ErrConvertTooManyPages:   true,
		litho.ErrConvertOutputTooLarge: true,
		litho.ErrConvertInputTooLarge:  true,
		litho.ErrConvertMemoryBudget:   true,
		litho.ErrStreamTooLarge:        true,
		litho.ErrImageTooLarge:         false,
		litho.ErrConvertMalformed:      false,
	} {
		if got := pastMergeLimit(fmt.Errorf("converting: %w", err)); got != want {
			t.Errorf("pastMergeLimit(%v) = %t, want %t", err, got, want)
		}
	}
	if pastMergeLimit(nil) {
		t.Error("pastMergeLimit(nil) = true")
	}
}

// A file that does not print is never lost: it stays attached, and the answer
// says so.
func TestDocumentsRoute_EmailAttachments_NotMerged(t *testing.T) {
	ctx, err := requestFiles(t, provision(t), "/forms/convert", map[string]string{"emailAttachments": "merged"}, emailOf(t, ".docx", 1, 1))
	if err != nil {
		t.Fatalf("convert: %v", err)
	}
	wantPDF(t, ctx, 1, 1)
	if got := ctx.OutputHeaders()[api.WarningsHeader]; !strings.Contains(got, "content-unsupported: ") {
		t.Errorf("warnings = %q, want the file that is not merged", got)
	}
}

func TestNewConverter_Limits(t *testing.T) {
	for _, tc := range []struct {
		memory        string
		pages, depth  int
		input, output int64
	}{
		{memory: "512MiB", pages: 10_000, depth: 1024, input: 16 << 20, output: 1 << 30},
		{memory: "1GiB", pages: 10_000, depth: 1024, input: 16 << 20, output: 1 << 30},
		{memory: "3GiB", pages: 30_000, depth: 3072, input: 48 << 20, output: 3 << 30},
		{memory: "64GiB", pages: 100_000, depth: 4096, input: 1 << 30, output: 10_000_000_000},
	} {
		got := provision(t, "--shared-max-memory=none", "--convert-max-memory="+tc.memory).converter.limits
		if got.MaxConvertPages != tc.pages || got.MaxConvertDepth != tc.depth || got.MaxConvertInputBytes != tc.input || got.MaxConvertOutputBytes != tc.output {
			t.Errorf("%s: limits = %+v, want %+v", tc.memory, got, tc)
		}
	}
}

// Every limit names the flag that raises it.
func TestDocumentsRoute_RaiseLimit(t *testing.T) {
	path := filepath.Join(t.TempDir(), "long.txt")
	err := os.WriteFile(path, []byte(strings.Repeat("a\f", 10_001)), 0o600)
	if err != nil {
		t.Fatalf("write document: %v", err)
	}
	files := map[string]string{"long.txt": path}

	_, err = requestFiles(t, provision(t), "/forms/convert", nil, files)
	wantStatus(t, err, http.StatusUnprocessableEntity, "Split it into smaller documents, or raise --convert-max-memory (env CONVERT_MAX_MEMORY), now 1GiB")
	_, message := api.ParseError(err)
	if strings.Contains(message, "Limits.") {
		t.Errorf("message = %q, names a field of litho", message)
	}

	_, err = requestFiles(t, provision(t, "--convert-max-memory=512MiB"), "/forms/convert", nil, files)
	wantStatus(t, err, http.StatusUnprocessableEntity, "now 512MiB, above 1GiB")

	_, err = requestFiles(t, provision(t, "--convert-max-memory=2GiB"), "/forms/convert", nil, files)
	if err != nil {
		t.Errorf("with twice the memory: %v", err)
	}
}

func TestRedacted(t *testing.T) {
	got := redacted("stylesheet https://user:pass@a.test/x.css?token=1: no answer")
	if got != "stylesheet https://a.test/x.css: no answer" {
		t.Errorf("redacted() = %q", got)
	}
}

func TestCheckDocuments_LibreOffice(t *testing.T) {
	err := checkDocuments(map[string]string{"page_1.pages": "/tmp/a.pages"}, nil, true)
	if err == nil || !strings.Contains(err.Error(), "send it to /forms/libreoffice/convert") {
		t.Errorf("error = %v, want one that names the LibreOffice route", err)
	}
}

// Reading a cookie back sorts all those of its domain, so the jar must not do
// it once per cookie.
func TestRequestOptions_jar_ManyCookies(t *testing.T) {
	const cookies = 3300

	o := &requestOptions{}
	for i := range cookies {
		o.cookies = append(o.cookies, api.Cookie{Name: fmt.Sprintf("c%d", i), Value: "1", Domain: "example.com"})
	}

	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)

	jar, err := o.jar()
	if err != nil {
		t.Fatalf("jar() error = %v", err)
	}

	runtime.ReadMemStats(&after)

	if got := len(jar.Cookies(&url.URL{Scheme: "https", Host: "example.com", Path: "/"})); got != cookies {
		t.Errorf("the jar holds %d cookies, want %d", got, cookies)
	}
	if allocated := after.TotalAlloc - before.TotalAlloc; allocated > 32<<20 {
		t.Errorf("%d MiB allocated for %d cookies", allocated>>20, cookies)
	}
}
