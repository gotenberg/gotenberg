package libreoffice

import (
	"archive/zip"
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/labstack/echo/v5"

	"github.com/gotenberg/gotenberg/v9/pkg/modules/api"
	libreofficeapi "github.com/gotenberg/gotenberg/v9/pkg/modules/libreoffice/api"
	"github.com/gotenberg/gotenberg/v9/pkg/modules/pdf"
)

// compoundFile writes a document whose header marks it as a compound file. Over
// an OOXML extension, that means an encrypted payload.
func compoundFile(t *testing.T, dir, name string) string {
	t.Helper()

	content := append(
		[]byte{0xd0, 0xcf, 0x11, 0xe0, 0xa1, 0xb1, 0x1a, 0xe1},
		bytes.Repeat([]byte{0x00}, 64)...,
	)

	return writeTestFile(t, dir, name, content)
}

// zipPackage writes a minimal, unencrypted OOXML package.
func zipPackage(t *testing.T, dir, name string) string {
	t.Helper()

	buf := new(bytes.Buffer)
	w := zip.NewWriter(buf)

	f, err := w.Create("[Content_Types].xml")
	if err != nil {
		t.Fatalf("create zip entry: %v", err)
	}
	_, err = f.Write([]byte("<Types/>"))
	if err != nil {
		t.Fatalf("write zip entry: %v", err)
	}
	err = w.Close()
	if err != nil {
		t.Fatalf("close zip writer: %v", err)
	}

	return writeTestFile(t, dir, name, buf.Bytes())
}

func writeTestFile(t *testing.T, dir, name string, content []byte) string {
	t.Helper()

	path := filepath.Join(dir, name)
	err := os.WriteFile(path, content, 0o600)
	if err != nil {
		t.Fatalf("write %s: %v", path, err)
	}

	return path
}

// TestConvertRoute_FailureStatus pins the branch table that decides whether a
// LibreOffice failure is the client's fault. See
// https://github.com/gotenberg/gotenberg/issues/1588.
func TestConvertRoute_FailureStatus(t *testing.T) {
	dir := t.TempDir()

	var (
		protected   = compoundFile(t, dir, "protected_page_1.docx")
		plain       = zipPackage(t, dir, "page_1.docx")
		legacy      = compoundFile(t, dir, "legacy.doc")
		corrupted   = writeTestFile(t, dir, "corrupted.docx", []byte("not a document"))
		unreachable = filepath.Join(dir, "vanished.docx")
	)

	for _, tc := range []struct {
		name       string
		inputPath  string
		values     map[string][]string
		err        error
		wantStatus int
		wantBody   string
	}{
		{
			name:       "encrypted document, no password",
			inputPath:  protected,
			err:        libreofficeapi.ErrLoadFailed,
			wantStatus: http.StatusBadRequest,
			wantBody:   "The document 'protected_page_1.docx' is password-protected. Provide its password in the 'password' form field.",
		},
		{
			name:       "encrypted document, wrong password",
			inputPath:  protected,
			values:     map[string][]string{"password": {"bar"}},
			err:        libreofficeapi.ErrInvalidPassword,
			wantStatus: http.StatusBadRequest,
			wantBody:   "The password for the document 'protected_page_1.docx' is incorrect. Check the 'password' form field.",
		},
		{
			name:       "unreadable document",
			inputPath:  corrupted,
			err:        libreofficeapi.ErrLoadFailed,
			wantStatus: http.StatusBadRequest,
			wantBody:   "LibreOffice could not read the document 'corrupted.docx'. Ensure the file is not corrupted and that its extension matches its actual format.",
		},
		{
			name:       "unreadable legacy document",
			inputPath:  legacy,
			err:        libreofficeapi.ErrLoadFailed,
			wantStatus: http.StatusBadRequest,
			wantBody:   "LibreOffice could not read the document 'legacy.doc'. Ensure the file is not corrupted and that its extension matches its actual format.",
		},
		{
			name:       "malformed page ranges",
			inputPath:  plain,
			values:     map[string][]string{"nativePages": {"foo"}},
			err:        libreofficeapi.ErrSaveFailed,
			wantStatus: http.StatusBadRequest,
			wantBody:   "LibreOffice could not apply the pages 'foo' to the document 'page_1.docx'. Check the 'nativePages' form field; valid values look like '1-4', '2' or '1,3,5-7'.",
		},
		{
			name:       "missing fonts",
			inputPath:  plain,
			values:     map[string][]string{"failOnMissingFonts": {"true"}},
			err:        fmt.Errorf("supervisor run task: %w", &libreofficeapi.MissingFontsError{Fonts: []string{"Minion Pro", "Zapfino"}}),
			wantStatus: http.StatusConflict,
			wantBody:   "The document 'page_1.docx' uses fonts that are not installed: Minion Pro, Zapfino. Install them on the server, or remove the 'failOnMissingFonts' form field to convert with replacement fonts.",
		},
		{
			name:       "pictures that cannot be downscaled",
			inputPath:  plain,
			values:     map[string][]string{"downscaleImagesTo": {"1000"}, "failOnLimitReached": {"true"}},
			err:        &libreofficeapi.PicturesNotDownscaledError{Count: 2},
			wantStatus: http.StatusBadRequest,
			wantBody:   "The document 'page_1.docx' holds 2 picture(s) that cannot be reduced to 1000 pixels: neither PNG nor JPEG, in CMYK colors, or too large for the server's memory. Send smaller pictures, or remove the 'failOnLimitReached' form field to convert with them as they are.",
		},
		{
			name:       "margins too large",
			inputPath:  plain,
			values:     map[string][]string{"marginTop": {"6in"}, "marginBottom": {"6in"}, "marginLeft": {"0"}, "nativePages": {"1-2"}},
			err:        libreofficeapi.ErrMarginsTooLarge,
			wantStatus: http.StatusBadRequest,
			wantBody:   "The margins leave no room for the content on a page of the document 'page_1.docx'. Lower the 'marginTop', 'marginBottom' and 'marginLeft' form fields.",
		},
		{
			name:       "one margin too large",
			inputPath:  plain,
			values:     map[string][]string{"marginRight": {"30cm"}},
			err:        libreofficeapi.ErrMarginsTooLarge,
			wantStatus: http.StatusBadRequest,
			wantBody:   "The margins leave no room for the content on a page of the document 'page_1.docx'. Lower the 'marginRight' form field.",
		},
		{
			name:       "unknown sheet",
			inputPath:  plain,
			err:        &libreofficeapi.UnknownSheetError{Detail: "the workbook has no sheet 7: it has 3"},
			wantStatus: http.StatusBadRequest,
			wantBody:   "Invalid form data for the document 'page_1.docx': the workbook has no sheet 7: it has 3",
		},
		{
			name:       "nothing implicated, save failed",
			inputPath:  plain,
			err:        libreofficeapi.ErrSaveFailed,
			wantStatus: http.StatusInternalServerError,
			wantBody:   fmt.Sprintf(unattributableFailureMessage, "page_1.docx"),
		},
		{
			name:       "page ranges do not excuse a crash",
			inputPath:  plain,
			values:     map[string][]string{"nativePages": {"1-2"}},
			err:        libreofficeapi.ErrCrashed,
			wantStatus: http.StatusInternalServerError,
			wantBody:   fmt.Sprintf(unattributableFailureMessage, "page_1.docx"),
		},
		{
			name:       "detection cannot read the document",
			inputPath:  unreachable,
			err:        libreofficeapi.ErrLoadFailed,
			wantStatus: http.StatusBadRequest,
			wantBody:   "LibreOffice could not read the document 'vanished.docx'. Ensure the file is not corrupted and that its extension matches its actual format.",
		},
		{
			name:       "unmapped failure",
			inputPath:  plain,
			err:        fmt.Errorf("lok unknown: boom"),
			wantStatus: http.StatusInternalServerError,
			wantBody:   http.StatusText(http.StatusInternalServerError),
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := &api.ContextMock{Context: new(api.Context)}
			ctx.SetDirPath(dir)
			ctx.SetFiles(map[string]string{filepath.Base(tc.inputPath): tc.inputPath})
			ctx.SetValues(tc.values)
			ctx.SetLogger(slog.New(slog.DiscardHandler))

			converter := &libreofficeapi.ApiMock{
				ExtensionsMock: func() []string {
					return []string{".docx", ".doc"}
				},
				PdfMock: func(_ context.Context, _ *slog.Logger, _, _ string, _ libreofficeapi.Options) error {
					// Mirror the wrapping done by [libreofficeapi.Api.Pdf].
					return fmt.Errorf("supervisor run task: %w", tc.err)
				},
			}

			c := echo.New().NewContext(
				httptest.NewRequest(http.MethodPost, "/forms/libreoffice/convert", nil),
				httptest.NewRecorder(),
			)
			c.Set("context", ctx.Context)

			err := convertRoute(converter, new(pdf.Processor), libreofficeapi.DefaultOptions()).Handler(c)
			if err == nil {
				t.Fatal("expected an error, got none")
			}

			status, message := api.ParseError(err)
			if status != tc.wantStatus {
				t.Errorf("status = %d, want %d (message: %s)", status, tc.wantStatus, message)
			}
			if message != tc.wantBody {
				t.Errorf("message =\n%s\nwant\n%s", message, tc.wantBody)
			}
		})
	}
}

// TestConvertRoute_Stages checks that the PDF formats apply natively to every
// document, and that the stages then run on the converted PDFs.
func TestConvertRoute_Stages(t *testing.T) {
	dir := t.TempDir()

	pdfFixture, err := os.ReadFile("../../../test/integration/testdata/page_1.pdf")
	if err != nil {
		t.Fatal(err)
	}

	files := map[string]string{
		"page_1.docx": zipPackage(t, dir, "page_1.docx"),
		"page_2.docx": zipPackage(t, dir, "page_2.docx"),
	}

	ctx := &api.ContextMock{Context: &api.Context{Context: context.Background()}}
	ctx.SetDirPath(dir)
	ctx.SetFiles(files)
	ctx.SetValues(map[string][]string{
		"nativePdfa": {libreofficeapi.PdfA1b},
		"stages":     {`[{"op":"merge"}]`},
	})
	ctx.SetLogger(slog.New(slog.DiscardHandler))

	var native []libreofficeapi.PdfFormats
	converter := &libreofficeapi.ApiMock{
		ExtensionsMock: func() []string {
			return []string{".docx"}
		},
		PdfMock: func(_ context.Context, _ *slog.Logger, _, outputPath string, options libreofficeapi.Options) error {
			native = append(native, options.PdfFormats)
			return os.WriteFile(outputPath, pdfFixture, 0o600)
		},
	}

	c := echo.New().NewContext(
		httptest.NewRequest(http.MethodPost, "/forms/libreoffice/convert", nil),
		httptest.NewRecorder(),
	)
	c.Set("context", ctx.Context)

	err = convertRoute(converter, new(pdf.Processor), libreofficeapi.DefaultOptions()).Handler(c)
	if err != nil {
		t.Fatalf("expected no error, got %v", err)
	}

	if len(native) != 2 {
		t.Fatalf("%d conversions, want 2", len(native))
	}

	for _, formats := range native {
		if formats.PdfA != libreofficeapi.PdfA1b {
			t.Errorf("native formats = %+v, want PDF/A %q", formats, libreofficeapi.PdfA1b)
		}
	}

	outputs := ctx.OutputPaths()
	if len(outputs) != 1 {
		t.Fatalf("%d outputs, want 1 merged PDF", len(outputs))
	}

	if name := ctx.OriginalFilename(outputs[0]); name != "page_1.docx.pdf" {
		t.Errorf("output name = %q, want page_1.docx.pdf", name)
	}
}

// TestConvertRoute_PaperNeedsBothSides checks that a custom paper size needs
// both sides unless a named size supplies the other one.
func TestConvertRoute_PaperNeedsBothSides(t *testing.T) {
	dir := t.TempDir()

	for _, tc := range []struct {
		name    string
		values  map[string][]string
		wantErr bool
	}{
		{name: "width alone", values: map[string][]string{"paperWidth": {"8in"}}, wantErr: true},
		{name: "width over a named size", values: map[string][]string{"paperSize": {"A4"}, "paperWidth": {"8in"}}},
		{name: "both sides", values: map[string][]string{"paperWidth": {"8in"}, "paperHeight": {"10in"}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := &api.ContextMock{Context: &api.Context{Context: context.Background()}}
			ctx.SetDirPath(dir)
			ctx.SetFiles(map[string]string{"page_1.docx": zipPackage(t, dir, "page_1.docx")})
			ctx.SetValues(tc.values)
			ctx.SetLogger(slog.New(slog.DiscardHandler))

			var got libreofficeapi.Options
			converter := &libreofficeapi.ApiMock{
				ExtensionsMock: func() []string { return []string{".docx"} },
				PdfMock: func(_ context.Context, _ *slog.Logger, _, _ string, options libreofficeapi.Options) error {
					got = options
					return nil
				},
			}

			c := echo.New().NewContext(httptest.NewRequest(http.MethodPost, "/forms/libreoffice/convert", nil), httptest.NewRecorder())
			c.Set("context", ctx.Context)

			err := convertRoute(converter, new(pdf.Processor), libreofficeapi.DefaultOptions()).Handler(c)
			if tc.wantErr {
				status, message := api.ParseError(err)
				if status != http.StatusBadRequest || !strings.Contains(message, "'paperWidth' and 'paperHeight'") {
					t.Fatalf("got %d %q, want a 400 naming both fields", status, message)
				}
				return
			}

			if err != nil {
				t.Fatalf("handler: %v", err)
			}

			if got.PaperWidth != 8 || got.PaperHeight == 0 {
				t.Errorf("paper = %gx%g, want 8 inches wide with a height", got.PaperWidth, got.PaperHeight)
			}
		})
	}
}

// TestConvertRoute_PageSetup checks that a margin or a page count left out
// tells from a zero one, and that the route refuses what no document can take
// before LibreOffice runs.
func TestConvertRoute_PageSetup(t *testing.T) {
	dir := t.TempDir()

	type setup struct {
		top, right, bottom, left *float64
		wide, tall               *int
	}

	for _, tc := range []struct {
		name    string
		values  map[string][]string
		want    setup
		wantErr string
	}{
		{name: "unset", values: map[string][]string{"marginTop": {""}, "fitToPagesWide": {""}}},
		{
			name:   "lengths",
			values: map[string][]string{"marginTop": {"0"}, "marginRight": {"1"}, "marginBottom": {"36pt"}, "marginLeft": {"5.08cm"}},
			want:   setup{top: new(0.0), right: new(1.0), bottom: new(0.5), left: new(2.0)},
		},
		{name: "one margin", values: map[string][]string{"marginLeft": {"0mm"}}, want: setup{left: new(0.0)}},
		{name: "one page across", values: map[string][]string{"fitToPagesWide": {"1"}}, want: setup{wide: new(1)}},
		{name: "two pages down", values: map[string][]string{"fitToPagesTall": {"2"}}, want: setup{tall: new(2)}},
		{name: "margins with single pages", values: map[string][]string{"singlePage": {"true"}, "marginTop": {"1"}}, want: setup{top: new(1.0)}},
		{
			name:    "out of range",
			values:  map[string][]string{"marginTop": {"-1cm"}, "marginRight": {"-1"}, "marginBottom": {"-1"}, "marginLeft": {"-1"}, "fitToPagesWide": {"0"}, "fitToPagesTall": {"0"}},
			wantErr: "Invalid form data: form field 'marginTop' is invalid (got '-1cm', want a length of 0 or more)\nform field 'marginRight' is invalid (got '-1', want a length of 0 or more)\nform field 'marginBottom' is invalid (got '-1', want a length of 0 or more)\nform field 'marginLeft' is invalid (got '-1', want a length of 0 or more)\nform field 'fitToPagesWide' is invalid (got '0', want an integer from 1 to 32767)\nform field 'fitToPagesTall' is invalid (got '0', want an integer from 1 to 32767)",
		},
		{
			name:    "fit with single pages",
			values:  map[string][]string{"singlePage": {"true"}, "fitToPagesWide": {"1"}},
			wantErr: "Invalid form data: 'singlePage' prints each sheet on one page: remove it, or remove 'fitToPagesWide' and 'fitToPagesTall'",
		},
		{
			name:    "taller than the paper",
			values:  map[string][]string{"paperWidth": {"4"}, "paperHeight": {"6"}, "marginTop": {"3"}, "marginBottom": {"3"}},
			wantErr: "Invalid form data: 'marginTop' and 'marginBottom' leave no room for the content: want less than the height of the page, 6.00in",
		},
		{
			name:    "wider than the paper",
			values:  map[string][]string{"paperWidth": {"4"}, "paperHeight": {"6"}, "marginRight": {"5"}},
			wantErr: "Invalid form data: 'marginRight' leaves no room for the content: want less than the width of the page, 4.00in",
		},
		{
			name:   "landscape swaps the sides",
			values: map[string][]string{"paperWidth": {"4"}, "paperHeight": {"6"}, "landscape": {"true"}, "marginRight": {"5"}},
			want:   setup{right: new(5.0)},
		},
		{
			name:   "a named size may turn",
			values: map[string][]string{"paperSize": {"A5"}, "marginRight": {"6"}},
			want:   setup{right: new(6.0)},
		},
		{
			name:    "a named size that does not turn",
			values:  map[string][]string{"paperSize": {"A5"}, "landscape": {"false"}, "marginRight": {"6"}},
			wantErr: "Invalid form data: 'marginRight' leaves no room for the content: want less than the width of the page, 5.83in",
		},
		{
			name:    "too wide for a named size either way",
			values:  map[string][]string{"paperSize": {"A5"}, "marginRight": {"9"}},
			wantErr: "Invalid form data: 'marginRight' leaves no room for the content: want less than the width of the page, 5.83in",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := &api.ContextMock{Context: &api.Context{Context: context.Background()}}
			ctx.SetDirPath(dir)
			ctx.SetFiles(map[string]string{"page_1.docx": zipPackage(t, dir, "page_1.docx")})
			ctx.SetValues(tc.values)
			ctx.SetLogger(slog.New(slog.DiscardHandler))

			var got *libreofficeapi.Options
			converter := &libreofficeapi.ApiMock{
				ExtensionsMock: func() []string { return []string{".docx"} },
				PdfMock: func(_ context.Context, _ *slog.Logger, _, _ string, options libreofficeapi.Options) error {
					got = &options
					return nil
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
				if got != nil {
					t.Fatal("LibreOffice ran")
				}
				return
			}

			if err != nil {
				t.Fatalf("handler: %v", err)
			}

			assertSame(t, "marginTop", got.MarginTop, tc.want.top)
			assertSame(t, "marginRight", got.MarginRight, tc.want.right)
			assertSame(t, "marginBottom", got.MarginBottom, tc.want.bottom)
			assertSame(t, "marginLeft", got.MarginLeft, tc.want.left)
			assertSame(t, "fitToPagesWide", got.FitToPagesWide, tc.want.wide)
			assertSame(t, "fitToPagesTall", got.FitToPagesTall, tc.want.tall)
		})
	}
}

// TestConvertRoute_PageOrientation checks that only a named paper size alone
// keeps the orientation of the pages of the document.
func TestConvertRoute_PageOrientation(t *testing.T) {
	for _, tc := range []struct {
		name   string
		values map[string][]string
		want   bool
	}{
		{name: "no paper"},
		{name: "named size", values: map[string][]string{"paperSize": {"A4"}}, want: true},
		{name: "empty fields", values: map[string][]string{"paperSize": {"A4"}, "landscape": {""}, "paperWidth": {""}}, want: true},
		{name: "portrait", values: map[string][]string{"paperSize": {"A4"}, "landscape": {"false"}}},
		{name: "landscape", values: map[string][]string{"paperSize": {"A4"}, "landscape": {"true"}}},
		{name: "exact sides", values: map[string][]string{"paperWidth": {"4"}, "paperHeight": {"6"}}},
		{name: "exact side over a named size", values: map[string][]string{"paperSize": {"A4"}, "paperHeight": {"6"}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := convertedOptions(t, tc.values, "page_1.docx")
			if err != nil {
				t.Fatalf("handler: %v", err)
			}
			if got[0].KeepPageOrientation != tc.want {
				t.Errorf("KeepPageOrientation = %t, want %t", got[0].KeepPageOrientation, tc.want)
			}
		})
	}
}

// TestConvertRoute_Sheets checks that the sheets go to the workbooks of the
// request only, and what the route refuses before LibreOffice runs.
func TestConvertRoute_Sheets(t *testing.T) {
	const (
		want       = `want a JSON array of sheet names, such as ["Budget","2026"], or of sheet numbers from 1, such as [1,3])`
		noWorkbook = "applies to workbooks, such as .xlsx and .ods files, and the request has none"
	)

	for _, tc := range []struct {
		name        string
		values      map[string][]string
		files       []string
		wantNames   []string
		wantNumbers []int
		wantHidden  bool
		wantErr     string
	}{
		{name: "unset", files: []string{"a.xlsx"}},
		{name: "names", values: map[string][]string{"sheets": {`["Budget","2026"]`}}, files: []string{"a.xlsx"}, wantNames: []string{"Budget", "2026"}},
		{name: "numbers", values: map[string][]string{"sheets": {`[3, 1]`}}, files: []string{"a.ods"}, wantNumbers: []int{3, 1}},
		{name: "hidden sheets", values: map[string][]string{"exportHiddenSheets": {"true"}}, files: []string{"a.xls"}, wantHidden: true},
		{name: "every sheet", values: map[string][]string{"sheets": {`[]`}}, files: []string{"a.xlsx"}},
		{name: "names and numbers", values: map[string][]string{"sheets": {`["Budget",1]`}}, files: []string{"a.xlsx"}, wantErr: want},
		{name: "number from 0", values: map[string][]string{"sheets": {`[0]`}}, files: []string{"a.xlsx"}, wantErr: want},
		{name: "part of a number", values: map[string][]string{"sheets": {`[1.5]`}}, files: []string{"a.xlsx"}, wantErr: want},
		{name: "empty name", values: map[string][]string{"sheets": {`[""]`}}, files: []string{"a.xlsx"}, wantErr: want},
		{name: "null", values: map[string][]string{"sheets": {`[null]`}}, files: []string{"a.xlsx"}, wantErr: want},
		{name: "no array", values: map[string][]string{"sheets": {`Budget`}}, files: []string{"a.xlsx"}, wantErr: want},
		{name: "no workbook", values: map[string][]string{"sheets": {`[1]`}}, files: []string{"a.docx", "b.csv"}, wantErr: "Invalid form data: form field 'sheets' " + noWorkbook},
		{name: "hidden sheets of no workbook", values: map[string][]string{"exportHiddenSheets": {"false"}}, files: []string{"a.docx"}, wantErr: "Invalid form data: form field 'exportHiddenSheets' " + noWorkbook},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := convertedOptions(t, tc.values, tc.files...)
			if tc.wantErr != "" {
				status, message := api.ParseError(err)
				if status != http.StatusBadRequest || !strings.HasSuffix(message, tc.wantErr) {
					t.Fatalf("got %d\n%s\nwant a 400\n%s", status, message, tc.wantErr)
				}
				if len(got) > 0 {
					t.Fatal("LibreOffice ran")
				}

				return
			}

			if err != nil {
				t.Fatalf("handler: %v", err)
			}

			if !slices.Equal(got[0].Sheets, tc.wantNames) || !slices.Equal(got[0].SheetNumbers, tc.wantNumbers) || got[0].ExportHiddenSheets != tc.wantHidden {
				t.Errorf("sheets = %q, %v, hidden %t, want %q, %v, %t", got[0].Sheets, got[0].SheetNumbers, got[0].ExportHiddenSheets, tc.wantNames, tc.wantNumbers, tc.wantHidden)
			}
		})
	}

	got, err := convertedOptions(t, map[string][]string{"sheets": {`["Budget"]`}}, "a.csv", "b.docx", "c.XLSX")
	if err != nil {
		t.Fatalf("handler: %v", err)
	}
	if len(got) != 3 || got[0].Sheets != nil || got[1].Sheets != nil || len(got[2].Sheets) != 1 {
		t.Errorf("options = %v, want the sheets for the workbook alone", got)
	}
}

// convertedOptions returns the options the route converts each of files with.
func convertedOptions(t *testing.T, values map[string][]string, files ...string) ([]libreofficeapi.Options, error) {
	t.Helper()

	dir := t.TempDir()
	paths := make(map[string]string, len(files))
	for _, name := range files {
		paths[name] = zipPackage(t, dir, name)
	}

	ctx := &api.ContextMock{Context: &api.Context{Context: context.Background()}}
	ctx.SetDirPath(dir)
	ctx.SetFiles(paths)
	ctx.SetValues(values)
	ctx.SetLogger(slog.New(slog.DiscardHandler))

	got := make(map[string]libreofficeapi.Options)
	converter := &libreofficeapi.ApiMock{
		ExtensionsMock: func() []string { return []string{".docx", ".csv", ".xlsx", ".XLSX", ".xls", ".ods"} },
		PdfMock: func(_ context.Context, _ *slog.Logger, inputPath, _ string, options libreofficeapi.Options) error {
			got[filepath.Base(inputPath)] = options
			return nil
		},
	}

	c := echo.New().NewContext(httptest.NewRequest(http.MethodPost, "/forms/libreoffice/convert", nil), httptest.NewRecorder())
	c.Set("context", ctx.Context)

	err := convertRoute(converter, new(pdf.Processor), libreofficeapi.DefaultOptions()).Handler(c)

	var options []libreofficeapi.Options
	for _, name := range files {
		if o, ok := got[name]; ok {
			options = append(options, o)
		}
	}

	return options, err
}

// assertSame fails unless got and want are both nil or point to equal values.
func assertSame[T comparable](t *testing.T, name string, got, want *T) {
	t.Helper()

	switch {
	case got == nil && want == nil:
	case got == nil:
		t.Errorf("%s is unset, want %v", name, *want)
	case want == nil:
		t.Errorf("%s = %v, want it unset", name, *got)
	case *got != *want:
		t.Errorf("%s = %v, want %v", name, *got, *want)
	}
}

// An invalid PDF/A value is a client error caught before LibreOffice runs.
func TestConvertRoute_InvalidNativePdfa(t *testing.T) {
	dir := t.TempDir()

	ctx := &api.ContextMock{Context: &api.Context{Context: context.Background()}}
	ctx.SetDirPath(dir)
	ctx.SetFiles(map[string]string{"page_1.docx": zipPackage(t, dir, "page_1.docx")})
	ctx.SetValues(map[string][]string{"nativePdfa": {"foo"}})
	ctx.SetLogger(slog.New(slog.DiscardHandler))

	converter := &libreofficeapi.ApiMock{
		ExtensionsMock: func() []string { return []string{".docx"} },
		PdfMock: func(_ context.Context, _ *slog.Logger, _, _ string, _ libreofficeapi.Options) error {
			t.Fatal("LibreOffice ran with an invalid PDF/A value")
			return nil
		},
	}

	c := echo.New().NewContext(httptest.NewRequest(http.MethodPost, "/forms/libreoffice/convert", nil), httptest.NewRecorder())
	c.Set("context", ctx.Context)

	err := convertRoute(converter, new(pdf.Processor), libreofficeapi.DefaultOptions()).Handler(c)
	status, message := api.ParseError(err)
	if status != http.StatusBadRequest || !strings.Contains(message, "'nativePdfa'") {
		t.Fatalf("got %d %q, want a 400 naming 'nativePdfa'", status, message)
	}
}

// TestConvertRoute_NativePdfa4AndPdfua checks that PDF/A-4 with PDF/UA is
// refused before LibreOffice runs: it exports the pair as a PDF/UA-2 file that
// fails PDF/UA-2, and a remediate stage writes one that conforms to both. The
// other PDF/A profiles still pair with PDF/UA natively.
func TestConvertRoute_NativePdfa4AndPdfua(t *testing.T) {
	dir := t.TempDir()

	for _, tc := range []struct {
		name    string
		pdfa    string
		wantErr string
	}{
		{name: "PDF/A-4", pdfa: "PDF/A-4", wantErr: `Invalid form data: form field 'nativePdfa' PDF/A-4 cannot be combined with 'nativePdfua': LibreOffice then claims PDF/UA-2 without meeting it; remove both and add {"op":"remediate","profile":["PDF/A-4","PDF/UA-2"]} to 'stages'`},
		{name: "PDF/A-2b", pdfa: "PDF/A-2b"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := &api.ContextMock{Context: &api.Context{Context: context.Background()}}
			ctx.SetDirPath(dir)
			ctx.SetFiles(map[string]string{"page_1.docx": zipPackage(t, dir, "page_1.docx")})
			ctx.SetValues(map[string][]string{"nativePdfa": {tc.pdfa}, "nativePdfua": {"PDF/UA-1"}})
			ctx.SetLogger(slog.New(slog.DiscardHandler))

			ran := false
			converter := &libreofficeapi.ApiMock{
				ExtensionsMock: func() []string { return []string{".docx"} },
				PdfMock: func(_ context.Context, _ *slog.Logger, _, _ string, _ libreofficeapi.Options) error {
					ran = true
					return nil
				},
			}

			c := echo.New().NewContext(httptest.NewRequest(http.MethodPost, "/forms/libreoffice/convert", nil), httptest.NewRecorder())
			c.Set("context", ctx.Context)

			err := convertRoute(converter, new(pdf.Processor), libreofficeapi.DefaultOptions()).Handler(c)
			if tc.wantErr == "" {
				if !ran {
					t.Fatalf("LibreOffice did not run: %v", err)
				}
				return
			}

			status, message := api.ParseError(err)
			if status != http.StatusBadRequest || message != tc.wantErr {
				t.Fatalf("got %d %q, want 400 %q", status, message, tc.wantErr)
			}
			if ran {
				t.Error("LibreOffice ran with PDF/A-4 and PDF/UA")
			}
		})
	}
}

// TestConvertRoute_Watermark checks that the rotation stays unset unless the
// client sets one, 0 included, and that the plain and tiled watermarks exclude
// each other, as LibreOffice draws the tiled one only without the plain one.
func TestConvertRoute_Watermark(t *testing.T) {
	dir := t.TempDir()

	for _, tc := range []struct {
		name      string
		values    map[string][]string
		wantAngle *int
		wantErr   string
	}{
		{name: "rotation unset", values: map[string][]string{"nativeWatermarkText": {"DRAFT"}}},
		{name: "rotation 0", values: map[string][]string{"nativeWatermarkRotation": {"0"}}, wantAngle: new(0)},
		{name: "rotation 360", values: map[string][]string{"nativeWatermarkRotation": {"360"}}, wantAngle: new(0)},
		{name: "rotation 45", values: map[string][]string{"nativeWatermarkRotation": {"45"}}, wantAngle: new(450)},
		{
			name:    "plain and tiled watermarks",
			values:  map[string][]string{"nativeWatermarkText": {"DRAFT"}, "nativeTiledWatermarkText": {"DRAFT"}},
			wantErr: "Invalid form data: set 'nativeWatermarkText' or 'nativeTiledWatermarkText', not both",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := &api.ContextMock{Context: &api.Context{Context: context.Background()}}
			ctx.SetDirPath(dir)
			ctx.SetFiles(map[string]string{"page_1.docx": zipPackage(t, dir, "page_1.docx")})
			ctx.SetValues(tc.values)
			ctx.SetLogger(slog.New(slog.DiscardHandler))

			var got libreofficeapi.Options
			converter := &libreofficeapi.ApiMock{
				ExtensionsMock: func() []string { return []string{".docx"} },
				PdfMock: func(_ context.Context, _ *slog.Logger, _, _ string, options libreofficeapi.Options) error {
					got = options
					return nil
				},
			}

			c := echo.New().NewContext(httptest.NewRequest(http.MethodPost, "/forms/libreoffice/convert", nil), httptest.NewRecorder())
			c.Set("context", ctx.Context)

			err := convertRoute(converter, new(pdf.Processor), libreofficeapi.DefaultOptions()).Handler(c)
			if tc.wantErr != "" {
				status, message := api.ParseError(err)
				if status != http.StatusBadRequest || message != tc.wantErr {
					t.Fatalf("got %d %q, want 400 %q", status, message, tc.wantErr)
				}
				return
			}

			if err != nil {
				t.Fatalf("handler: %v", err)
			}

			switch {
			case tc.wantAngle == nil && got.NativeWatermarkRotateAngle != nil:
				t.Errorf("rotation = %d, want unset", *got.NativeWatermarkRotateAngle)
			case tc.wantAngle != nil && got.NativeWatermarkRotateAngle == nil:
				t.Errorf("rotation unset, want %d", *tc.wantAngle)
			case tc.wantAngle != nil && *got.NativeWatermarkRotateAngle != *tc.wantAngle:
				t.Errorf("rotation = %d, want %d", *got.NativeWatermarkRotateAngle, *tc.wantAngle)
			}
		})
	}
}

// TestConvertRoute_UnknownFields checks that the route answers 400 for a field
// it does not read, and points a Gotenberg 8 one to its replacement, before
// LibreOffice runs.
func TestConvertRoute_UnknownFields(t *testing.T) {
	dir := t.TempDir()

	for _, tc := range []struct {
		name       string
		values     map[string][]string
		fileFields []string
		wantBody   string
	}{
		{
			name:     "misspelled field",
			values:   map[string][]string{"landscpae": {"true"}},
			wantBody: "Invalid form data: form field 'landscpae' is unknown to this route; did you mean 'landscape'?",
		},
		{
			name:     "renamed field",
			values:   map[string][]string{"pdfa": {"PDF/A-2b"}},
			wantBody: `Invalid form data: form field 'pdfa' is unknown to this route; Gotenberg 9 renamed it 'nativePdfa', or add {"op":"remediate","profile":"PDF/A-2b"} to 'stages'`,
		},
		{
			name:     "PDF/A profile LibreOffice does not write",
			values:   map[string][]string{"pdfa": {"PDF/A-1a"}},
			wantBody: `Invalid form data: form field 'pdfa' is unknown to this route; Gotenberg 9 renamed it 'nativePdfa', which takes PDF/A-1b, PDF/A-2b, PDF/A-3b or PDF/A-4, or add {"op":"remediate","profile":"PDF/A-1a"} to 'stages'`,
		},
		{
			name:   "pdfa and pdfua together",
			values: map[string][]string{"pdfa": {"PDF/A-2b"}, "pdfua": {"true"}},
			wantBody: `Invalid form data: form field 'pdfa' is unknown to this route; Gotenberg 9 renamed 'pdfa' and 'pdfua' 'nativePdfa' and 'nativePdfua', which takes the string PDF/UA-1, or add {"op":"remediate","profile":["PDF/A-2b","PDF/UA-1"]} to 'stages'` + "\n" +
				`form field 'pdfua' is unknown to this route; Gotenberg 9 renamed 'pdfa' and 'pdfua' 'nativePdfa' and 'nativePdfua', which takes the string PDF/UA-1, or add {"op":"remediate","profile":["PDF/A-2b","PDF/UA-1"]} to 'stages'`,
		},
		{
			name:   "PDF/A-4 and pdfua together",
			values: map[string][]string{"pdfa": {"PDF/A-4"}, "pdfua": {"true"}},
			wantBody: `Invalid form data: form field 'pdfa' is unknown to this route; Gotenberg 9 makes PDF/A-4 with PDF/UA with a remediate stage: add {"op":"remediate","profile":["PDF/A-4","PDF/UA-2"]} to 'stages'` + "\n" +
				`form field 'pdfua' is unknown to this route; Gotenberg 9 makes PDF/A-4 with PDF/UA with a remediate stage: add {"op":"remediate","profile":["PDF/A-4","PDF/UA-2"]} to 'stages'`,
		},
		{
			name:     "image quality",
			values:   map[string][]string{"imageQuality": {"50"}},
			wantBody: `Invalid form data: form field 'imageQuality' is unknown to this route; Gotenberg 9 lowers image quality at export: use 'nativeQuality' or 'nativeReduceImageResolution', or add {"op":"optimize","imageQuality":75} to 'stages'`,
		},
		{
			name:     "removed field",
			values:   map[string][]string{"firstPageOnLeft": {"true"}},
			wantBody: "Invalid form data: form field 'firstPageOnLeft' is unknown to this route; Gotenberg 9 removed it: LibreOffice ignores it",
		},
		{
			name:     "post-processing field",
			values:   map[string][]string{"merge": {"true"}},
			wantBody: `Invalid form data: form field 'merge' is unknown to this route; Gotenberg 9 moved it to a stage: add {"op":"merge"} to 'stages'`,
		},
		{
			name:       "Gotenberg 8 file field",
			fileFields: []string{"files", "embeds"},
			wantBody:   `Invalid form data: form file field 'embeds' is unknown to this route; Gotenberg 9 reads every file from 'files': upload it there, and add {"op":"attach","file":"data.xml"} to 'stages'`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := &api.ContextMock{Context: &api.Context{Context: context.Background()}}
			ctx.SetDirPath(dir)
			ctx.SetFiles(map[string]string{"page_1.docx": zipPackage(t, dir, "page_1.docx")})
			ctx.SetValues(tc.values)
			ctx.SetFileFields(tc.fileFields...)
			ctx.SetLogger(slog.New(slog.DiscardHandler))

			converter := &libreofficeapi.ApiMock{
				ExtensionsMock: func() []string { return []string{".docx"} },
				PdfMock: func(_ context.Context, _ *slog.Logger, _, _ string, _ libreofficeapi.Options) error {
					t.Fatal("LibreOffice ran with an unknown form field")
					return nil
				},
			}

			c := echo.New().NewContext(httptest.NewRequest(http.MethodPost, "/forms/libreoffice/convert", nil), httptest.NewRecorder())
			c.Set("context", ctx.Context)

			status, message := api.ParseError(convertRoute(converter, new(pdf.Processor), libreofficeapi.DefaultOptions()).Handler(c))
			if status != http.StatusBadRequest || message != tc.wantBody {
				t.Fatalf("got %d %q, want 400 %q", status, message, tc.wantBody)
			}
		})
	}
}

// TestConvertRoute_Locale checks that a language tag reaches LibreOffice, and
// that anything else, such as a value that would add a load option, answers
// 400 before LibreOffice runs.
func TestConvertRoute_Locale(t *testing.T) {
	for _, tc := range []struct {
		value string
		want  string
	}{
		{"", ""},
		{"en-AU", "en-AU"},
		{"zh-Hans-CN", "zh-Hans-CN"},
		{"en_AU", "400"},
		{"en-AU,Batch=false", "400"},
	} {
		t.Run(tc.value, func(t *testing.T) {
			dir := t.TempDir()

			ctx := &api.ContextMock{Context: &api.Context{Context: context.Background()}}
			ctx.SetDirPath(dir)
			ctx.SetFiles(map[string]string{"page_1.docx": zipPackage(t, dir, "page_1.docx")})
			ctx.SetValues(map[string][]string{"locale": {tc.value}})
			ctx.SetLogger(slog.New(slog.DiscardHandler))

			got := "400"
			converter := &libreofficeapi.ApiMock{
				ExtensionsMock: func() []string { return []string{".docx"} },
				PdfMock: func(_ context.Context, _ *slog.Logger, _, _ string, options libreofficeapi.Options) error {
					got = options.Locale
					return nil
				},
			}

			c := echo.New().NewContext(httptest.NewRequest(http.MethodPost, "/forms/libreoffice/convert", nil), httptest.NewRecorder())
			c.Set("context", ctx.Context)

			err := convertRoute(converter, new(pdf.Processor), libreofficeapi.DefaultOptions()).Handler(c)
			if tc.want == "400" {
				status, message := api.ParseError(err)
				if status != http.StatusBadRequest || !strings.Contains(message, "'locale'") {
					t.Fatalf("got %d %q, want a 400 naming 'locale'", status, message)
				}

				return
			}

			if got != tc.want {
				t.Fatalf("LibreOffice got locale %q, want %q (err %v)", got, tc.want, err)
			}
		})
	}
}
