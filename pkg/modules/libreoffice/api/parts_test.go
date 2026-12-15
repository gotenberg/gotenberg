package api

import (
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"testing"

	litho "github.com/gotenberg/litho/pkg/pdf"

	"github.com/gotenberg/gotenberg/v9/pkg/gotenberg"
)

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
					pdfMock: func(_ context.Context, _ *slog.Logger, _, outputPath string, options Options) error {
						got = append(got, options.PageRanges)
						embeds = append(embeds, options.AddOriginalDocumentAsStream)
						return os.WriteFile(outputPath, onePage, 0o600)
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
			outputPath := filepath.Join(dir, "out.pdf")
			err := a.Pdf(context.Background(), slog.New(slog.DiscardHandler), "in.docx", outputPath, options)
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
