package libreoffice

import (
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/labstack/echo/v5"

	"github.com/gotenberg/gotenberg/v9/pkg/modules/api"
	libreofficeapi "github.com/gotenberg/gotenberg/v9/pkg/modules/libreoffice/api"
	"github.com/gotenberg/gotenberg/v9/pkg/modules/pdf"
)

// TestConvertRoute_Spreadsheets checks that the fields of the spreadsheets reach
// LibreOffice, and that the route refuses, before LibreOffice runs, a value out
// of range, a pair that contradicts itself, and a field no document takes.
func TestConvertRoute_Spreadsheets(t *testing.T) {
	for _, tc := range []struct {
		name   string
		values map[string]string
		files  []string
		// err is what LibreOffice answers.
		err     error
		want    func(*libreofficeapi.Options)
		wantErr string
	}{
		{name: "unset", files: []string{"a.csv"}, want: func(*libreofficeapi.Options) {}},
		{
			name:   "empty values on a text document",
			values: map[string]string{"csvSeparators": "", "csvDetectTypes": "", "repeatRows": "", "printGridlines": "", "printHeadings": "", "recalculate": ""},
			files:  []string{"a.docx"},
			want:   func(*libreofficeapi.Options) {},
		},
		{
			name:   "every field",
			values: map[string]string{"csvSeparators": `;\t|`, "csvDetectTypes": "false", "repeatRows": "2", "printGridlines": "true", "printHeadings": "false", "recalculate": "true"},
			files:  []string{"a.CSV"},
			want: func(o *libreofficeapi.Options) {
				o.CSVSeparators, o.CSVAsText, o.Recalculate = ";\t|", true, true
				o.RepeatRows, o.PrintGridlines, o.PrintHeadings = new(2), new(true), new(false)
			},
		},
		{
			name:   "one document takes the field",
			values: map[string]string{"csvDetectTypes": "true", "repeatRows": "1048576"},
			files:  []string{"a.docx", "b.tsv"},
			want:   func(o *libreofficeapi.Options) { o.RepeatRows = new(1048576) },
		},
		{
			name:   "gridlines off with single pages",
			values: map[string]string{"singlePage": "true", "printGridlines": "false", "printHeadings": "false"},
			files:  []string{"a.xlsx"},
			want: func(o *libreofficeapi.Options) {
				o.SinglePageSheets = true
				o.PrintGridlines, o.PrintHeadings = new(false), new(false)
			},
		},
		{
			name:   "out of range",
			values: map[string]string{"csvSeparators": "123456789", "csvDetectTypes": "no", "repeatRows": "0", "printGridlines": "x", "printHeadings": "2", "recalculate": "x"},
			files:  []string{"a.csv"},
			wantErr: "Invalid form data: form field 'csvSeparators' is invalid (got '123456789', want at most 8 characters)\n" +
				"form field 'csvDetectTypes' is invalid (got 'no', want true or false)\n" +
				"form field 'repeatRows' is invalid (got '0', want an integer from 1 to 1048576)\n" +
				"form field 'printGridlines' is invalid (got 'x', want true or false)\n" +
				"form field 'printHeadings' is invalid (got '2', want true or false)\n" +
				"form field 'recalculate' is invalid (got 'x', want true or false)",
		},
		{
			name:    "more rows than a sheet",
			values:  map[string]string{"repeatRows": "1048577"},
			files:   []string{"a.csv"},
			wantErr: "Invalid form data: form field 'repeatRows' is invalid (got '1048577', want an integer from 1 to 1048576)",
		},
		{
			name:    "no room for the other rows",
			values:  map[string]string{"repeatRows": "40"},
			files:   []string{"a.csv"},
			err:     libreofficeapi.ErrRepeatRowsTooLarge,
			wantErr: "The rows to repeat leave no room for the others on a page of the document 'a.csv'. Lower the 'repeatRows' form field.",
		},
		{
			name:    "double quote",
			values:  map[string]string{"csvSeparators": `;"`},
			files:   []string{"a.csv"},
			wantErr: `Invalid form data: form field 'csvSeparators' is invalid (got ';"', want characters such as ; or \t, not a double quote nor a line break)`,
		},
		{
			name:    "separators of a workbook",
			values:  map[string]string{"csvSeparators": ";"},
			files:   []string{"a.xlsx"},
			wantErr: "Invalid form data: form field 'csvSeparators' applies to .csv and .tsv files, and the request has none",
		},
		{
			name:    "types of a workbook",
			values:  map[string]string{"csvDetectTypes": "true"},
			files:   []string{"a.xlsx"},
			wantErr: "Invalid form data: form field 'csvDetectTypes' applies to .csv and .tsv files, and the request has none",
		},
		{
			name:    "rows of a text document",
			values:  map[string]string{"repeatRows": "1"},
			files:   []string{"a.docx"},
			wantErr: "Invalid form data: form field 'repeatRows' applies to spreadsheets, and the request has none",
		},
		{
			name:    "gridlines of a text document",
			values:  map[string]string{"printGridlines": "false"},
			files:   []string{"a.docx"},
			wantErr: "Invalid form data: form field 'printGridlines' applies to spreadsheets, and the request has none",
		},
		{
			name:    "headings of a presentation",
			values:  map[string]string{"printHeadings": "true"},
			files:   []string{"a.pptx"},
			wantErr: "Invalid form data: form field 'printHeadings' applies to spreadsheets, and the request has none",
		},
		{
			name:    "calculation of a text file",
			values:  map[string]string{"recalculate": "true"},
			files:   []string{"a.txt"},
			wantErr: "Invalid form data: form field 'recalculate' applies to spreadsheets, and the request has none",
		},
		{
			name:    "rows with single pages",
			values:  map[string]string{"singlePage": "true", "repeatRows": "1"},
			files:   []string{"a.xlsx"},
			wantErr: "Invalid form data: 'singlePage' prints each sheet on one page: remove it, or remove 'repeatRows'",
		},
		{
			name:    "gridlines with single pages",
			values:  map[string]string{"singlePage": "true", "printGridlines": "true"},
			files:   []string{"a.xlsx"},
			wantErr: "Invalid form data: 'printGridlines' does not combine with 'singlePage': set it to false, or remove one of them",
		},
		{
			name:    "headings with single pages",
			values:  map[string]string{"singlePage": "true", "printHeadings": "true"},
			files:   []string{"a.xlsx"},
			wantErr: "Invalid form data: 'printHeadings' does not combine with 'singlePage': set it to false, or remove one of them",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()

			files := make(map[string]string, len(tc.files))
			for _, name := range tc.files {
				files[name] = writeTestFile(t, dir, name, []byte("a;b"))
			}

			values := make(map[string][]string, len(tc.values))
			for field, value := range tc.values {
				values[field] = []string{value}
			}

			ctx := &api.ContextMock{Context: &api.Context{Context: context.Background()}}
			ctx.SetDirPath(dir)
			ctx.SetFiles(files)
			ctx.SetValues(values)
			ctx.SetLogger(slog.New(slog.DiscardHandler))

			var got *libreofficeapi.Options
			converter := &libreofficeapi.ApiMock{
				ExtensionsMock: func() []string { return new(libreofficeapi.Api).Extensions() },
				PdfMock: func(_ context.Context, _ *slog.Logger, _, _ string, options libreofficeapi.Options) error {
					got = &options
					return tc.err
				},
			}

			c := echo.New().NewContext(httptest.NewRequest(http.MethodPost, "/forms/libreoffice/convert", nil), httptest.NewRecorder())
			c.Set("context", ctx.Context)

			err := convertRoute(converter, new(pdf.Processor), libreofficeapi.DefaultOptions()).Handler(c)
			if tc.wantErr != "" {
				status, message := api.ParseError(err)
				if status != http.StatusBadRequest || message != tc.wantErr {
					t.Fatalf("got %d\n%s\nwant a 400\n%s", status, message, tc.wantErr)
				}
				if got != nil && tc.err == nil {
					t.Fatal("LibreOffice ran")
				}
				return
			}

			if err != nil {
				t.Fatalf("handler: %v", err)
			}

			want := libreofficeapi.DefaultOptions()
			tc.want(&want)

			// A function has no value to compare.
			got.OnWarning = nil

			if got.String() != want.String() {
				t.Errorf("LibreOffice got\n%s\nwant\n%s", got, want)
			}
		})
	}
}

func TestParseCSVSeparators(t *testing.T) {
	for value, want := range map[string]string{
		`;`: ";", `\t`: "\t", `,;\t|`: ",;\t|", "§、": "§、",
		`"`: "", "\n": "", "\r": "", "\x00": "", "\xff": "", "😀": "", strings.Repeat(";", 9): "",
	} {
		got, err := parseCSVSeparators(value)
		if (err != nil) != (want == "") || got != want {
			t.Errorf("parseCSVSeparators(%q) = %q, %v, want %q", value, got, err, want)
		}
	}
}
