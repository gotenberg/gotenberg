package api

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"testing"

	litho "github.com/gotenberg/litho/pkg/pdf"

	"github.com/gotenberg/gotenberg/v9/pkg/gotenberg"
)

// A document whose pictures fit --libreoffice-max-memory converts in one
// export: each part would lay it out again. Otherwise, an export of the
// layout counts the pages before the parts.
func TestApi_Pdf_PartsWithinMemory(t *testing.T) {
	onePage, err := os.ReadFile("../../../../test/integration/testdata/page_1.pdf")
	if err != nil {
		t.Fatal(err)
	}

	// 1000x1000 pixels need about 512 MiB + 4 MB.
	src := testPackage(t, []testEntry{{name: "word/media/image1.png", content: testPng(t, 1000, 1000)}})

	for _, tt := range []struct {
		name      string
		maxMemory int64
		want      int
	}{
		{name: "within", maxMemory: 600 << 20, want: 1},
		{name: "over", maxMemory: 513 << 20, want: 4},
	} {
		t.Run(tt.name, func(t *testing.T) {
			exports := 0
			a := &Api{
				args: libreOfficeArguments{maxMemory: gotenberg.NewLimit(gotenberg.SizeLimit, tt.maxMemory)},
				supervisor: &gotenberg.ProcessSupervisorMock{
					RunMock: func(_ context.Context, _ *slog.Logger, task func() error) error { return task() },
				},
				libreOffice: &libreOfficeMock{
					pdfMock: func(_ context.Context, _ *slog.Logger, _, outputPath string, _ Options) (documentPages, error) {
						exports++
						return documentPages{count: 12}, os.WriteFile(outputPath, onePage, 0o600)
					},
					pagesMock: func(context.Context, *slog.Logger, string, Options) (documentPages, error) {
						return documentPages{count: 12}, nil
					},
				},
			}
			meter := gotenberg.Meter()
			a.pdfOutputSizeCounter, _ = meter.Int64Histogram("gotenberg.libreoffice.pdf.output.size")
			a.crashRetriesCounter, _ = meter.Int64Counter("gotenberg.libreoffice.conversion.retries")

			options := DefaultOptions()
			options.PagesPerExport = 5
			err := a.Pdf(context.Background(), slog.New(slog.DiscardHandler), src, filepath.Join(t.TempDir(), "out.pdf"), options)
			if err != nil {
				t.Fatal(err)
			}

			if exports != tt.want {
				t.Errorf("%d exports, want %d", exports, tt.want)
			}
		})
	}
}

func TestApi_Pdf_Parts(t *testing.T) {
	onePage, err := os.ReadFile("../../../../test/integration/testdata/page_1.pdf")
	if err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		name    string
		options func(*Options)
		pages   documentPages
		// want lists the PageRanges value of each export, the asked one for
		// a single export.
		want []string
		// wantCount tells whether the page count is asked.
		wantCount bool
	}{
		{name: "off", want: []string{""}},
		{name: "no more pages than a part", options: func(o *Options) { o.PagesPerExport = 5 }, pages: documentPages{count: 5}, want: []string{""}, wantCount: true},
		{name: "parts", options: func(o *Options) { o.PagesPerExport = 5 }, pages: documentPages{count: 12}, want: []string{"1-5", "6-10", "11-12"}, wantCount: true},
		{name: "parts follow nativePages", options: func(o *Options) { o.PagesPerExport = 2; o.PageRanges = "10-12,3-1" }, pages: documentPages{count: 12}, want: []string{"10-11", "12,3", "2-1"}, wantCount: true},
		{name: "nativePages LibreOffice reads in part", options: func(o *Options) { o.PagesPerExport = 2; o.PageRanges = "1-4,x" }, pages: documentPages{count: 12}, want: []string{"1-4,x"}, wantCount: true},
		{name: "nativePages selecting nothing", options: func(o *Options) { o.PagesPerExport = 2; o.PageRanges = "20" }, pages: documentPages{count: 12}, want: []string{"20"}, wantCount: true},
		{name: "hidden slides left out", options: func(o *Options) { o.PagesPerExport = 1 }, pages: documentPages{count: 4, hidden: []int{2, 4}}, want: []string{"1", "3"}, wantCount: true},
		{name: "hidden slides exported", options: func(o *Options) { o.PagesPerExport = 1; o.ExportHiddenSlides = true }, pages: documentPages{count: 4, hidden: []int{2, 4}}, want: []string{"1", "2", "3", "4"}, wantCount: true},
		{name: "page count unknown", options: func(o *Options) { o.PagesPerExport = 1 }, pages: documentPages{count: 0}, want: []string{""}, wantCount: true},
		{name: "notes pages", options: func(o *Options) { o.PagesPerExport = 1; o.ExportNotesPages = true }, pages: documentPages{count: 4}, want: []string{""}},
		{name: "notes pages only", options: func(o *Options) { o.PagesPerExport = 2; o.ExportNotesPages = true; o.ExportOnlyNotesPages = true }, pages: documentPages{count: 4}, want: []string{"1-2", "3-4"}, wantCount: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			options := DefaultOptions()
			options.AddOriginalDocumentAsStream = true
			if tt.options != nil {
				tt.options(&options)
			}

			var got []string
			var embeds []bool
			counted := false
			a := &Api{
				supervisor: &gotenberg.ProcessSupervisorMock{
					RunMock: func(_ context.Context, _ *slog.Logger, task func() error) error { return task() },
				},
				libreOffice: &libreOfficeMock{
					pdfMock: func(_ context.Context, _ *slog.Logger, _, outputPath string, options Options) (documentPages, error) {
						got = append(got, options.PageRanges)
						embeds = append(embeds, options.AddOriginalDocumentAsStream)
						return documentPages{}, os.WriteFile(outputPath, onePage, 0o600)
					},
					pagesMock: func(context.Context, *slog.Logger, string, Options) (documentPages, error) {
						counted = true
						return tt.pages, nil
					},
				},
			}
			meter := gotenberg.Meter()
			a.pdfOutputSizeCounter, _ = meter.Int64Histogram("gotenberg.libreoffice.pdf.output.size")
			a.crashRetriesCounter, _ = meter.Int64Counter("gotenberg.libreoffice.conversion.retries")

			dir := t.TempDir()
			inputPath, outputPath := filepath.Join(t.TempDir(), "in.docx"), filepath.Join(dir, "out.pdf")
			err := os.WriteFile(inputPath, []byte("a document"), 0o600)
			if err != nil {
				t.Fatal(err)
			}
			err = a.Pdf(context.Background(), slog.New(slog.DiscardHandler), inputPath, outputPath, options)
			if err != nil {
				t.Fatal(err)
			}

			if counted != tt.wantCount {
				t.Errorf("page count asked: %t, want %t", counted, tt.wantCount)
			}

			if !slices.Equal(got, tt.want) {
				t.Fatalf("exports = %q, want %q", got, tt.want)
			}

			// Only the first export embeds the original document.
			for i, embed := range embeds {
				if embed != (i == 0) {
					t.Errorf("export %d embeds the original: %t", i, embed)
				}
			}

			r, err := litho.OpenFile(context.Background(), outputPath)
			if err != nil {
				t.Fatal(err)
			}
			defer r.Close()

			pages, err := r.PageCount(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			if pages != len(tt.want) {
				t.Errorf("the PDF has %d pages, want %d", pages, len(tt.want))
			}

			entries, err := os.ReadDir(dir)
			if err != nil {
				t.Fatal(err)
			}
			if len(entries) != 1 {
				t.Errorf("the parts were not removed: %v", entries)
			}
		})
	}
}

// A zip package exports its layout with placeholder pictures and without the
// original document: it counts the pages, and the parts follow from it.
func TestApi_Pdf_PartsLayout(t *testing.T) {
	onePage, err := os.ReadFile("../../../../test/integration/testdata/page_1.pdf")
	if err != nil {
		t.Fatal(err)
	}

	src := testPackage(t, []testEntry{{name: "word/media/image1.png", content: testPng(t, 1000, 500)}})

	type export struct {
		input  string
		pages  string
		embeds bool
	}
	var got []export
	a := &Api{
		supervisor: &gotenberg.ProcessSupervisorMock{
			RunMock: func(_ context.Context, _ *slog.Logger, task func() error) error { return task() },
		},
		libreOffice: &libreOfficeMock{
			pdfMock: func(_ context.Context, _ *slog.Logger, inputPath, outputPath string, options Options) (documentPages, error) {
				got = append(got, export{input: inputPath, pages: options.PageRanges, embeds: options.AddOriginalDocumentAsStream})
				if inputPath != src {
					pixels, ok := picturePixels(inputPath)
					if !ok || pixels != 32*16 {
						t.Errorf("the layout export reads %d pixels of pictures, want %d", pixels, 32*16)
					}
				}
				return documentPages{count: 3}, os.WriteFile(outputPath, onePage, 0o600)
			},
			pagesMock: func(context.Context, *slog.Logger, string, Options) (documentPages, error) {
				t.Error("the page count asked without exporting")
				return documentPages{}, nil
			},
		},
	}
	meter := gotenberg.Meter()
	a.pdfOutputSizeCounter, _ = meter.Int64Histogram("gotenberg.libreoffice.pdf.output.size")
	a.crashRetriesCounter, _ = meter.Int64Counter("gotenberg.libreoffice.conversion.retries")

	options := DefaultOptions()
	options.AddOriginalDocumentAsStream = true
	options.PagesPerExport = 2
	dir := t.TempDir()
	err = a.Pdf(context.Background(), slog.New(slog.DiscardHandler), src, filepath.Join(dir, "out.pdf"), options)
	if err != nil {
		t.Fatal(err)
	}

	if len(got) != 3 {
		t.Fatalf("exports = %+v, want the layout and 2 parts", got)
	}
	if got[0].input == src || got[0].embeds || got[0].pages != "" {
		t.Errorf("layout export = %+v, want the placeholder copy, without the original", got[0])
	}
	if got[1] != (export{input: src, pages: "1-2", embeds: true}) || got[2] != (export{input: src, pages: "3"}) {
		t.Errorf("part exports = %+v", got[1:])
	}

	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 {
		t.Errorf("the layout or the parts were not removed: %v", entries)
	}
	if _, err := os.Stat(filepath.Dir(got[0].input)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the placeholder copy was not removed: %s", got[0].input)
	}
}

// An Office document ignores the instance-wide defaults of the PDF export: it
// saves in one go, retries after a crash included, with its own pictures.
func TestApi_Pdf_OutputFormat(t *testing.T) {
	src := testPackage(t, []testEntry{{name: "word/media/image1.png", content: testPng(t, 1000, 500)}})

	var inputs []string
	a := &Api{
		supervisor: &gotenberg.ProcessSupervisorMock{
			RunMock: func(_ context.Context, _ *slog.Logger, task func() error) error { return task() },
		},
		libreOffice: &libreOfficeMock{
			pdfMock: func(_ context.Context, _ *slog.Logger, inputPath, _ string, options Options) (documentPages, error) {
				inputs = append(inputs, inputPath)
				if options.OutputFormat != "docx" {
					t.Errorf("output format = %q, want docx", options.OutputFormat)
				}
				if len(inputs) == 1 {
					return documentPages{}, ErrCrashed
				}
				return documentPages{}, nil
			},
			pagesMock: func(context.Context, *slog.Logger, string, Options) (documentPages, error) {
				t.Error("the page count asked for an Office document")
				return documentPages{}, nil
			},
		},
	}
	meter := gotenberg.Meter()
	a.pdfOutputSizeCounter, _ = meter.Int64Histogram("gotenberg.libreoffice.pdf.output.size")
	a.crashRetriesCounter, _ = meter.Int64Counter("gotenberg.libreoffice.conversion.retries")

	options := DefaultOptions()
	options.OutputFormat = "docx"
	options.PagesPerExport = 1
	options.DownscaleImagesTo = 100
	err := a.Pdf(context.Background(), slog.New(slog.DiscardHandler), src, filepath.Join(t.TempDir(), "out.docx"), options)
	if err != nil {
		t.Fatal(err)
	}

	if !slices.Equal(inputs, []string{src, src}) {
		t.Errorf("saves read %q, want the document itself, once and after the crash", inputs)
	}
}

// Without --libreoffice-max-memory, half the limit of the container bounds an
// export, whatever is free.
func TestContainerShare(t *testing.T) {
	for _, tc := range []struct {
		name    string
		limit   uint64
		limited bool
		pixels  int64
		fits    bool
	}{
		{name: "fits half of 2 GiB", limit: 2 << 30, limited: true, pixels: 128 << 20, fits: true},
		{name: "past half of 2 GiB", limit: 2 << 30, limited: true, pixels: 128<<20 + 1},
		{name: "no limit"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			budget, limited := containerShare(tc.limit, tc.limited)
			if limited != tc.limited || limited && fitsOneExport(tc.pixels, budget) != tc.fits {
				t.Errorf("containerShare = %d, %t: one export = %t, want %t", budget, limited, fitsOneExport(tc.pixels, budget), tc.fits)
			}
		})
	}
}
