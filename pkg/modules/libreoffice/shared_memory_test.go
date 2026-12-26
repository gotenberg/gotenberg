package libreoffice

import (
	"context"
	"errors"
	"image"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	litho "github.com/gotenberg/litho/pkg/pdf"
	"github.com/labstack/echo/v5"
	flag "github.com/spf13/pflag"

	"github.com/gotenberg/gotenberg/v9/pkg/gotenberg"
	"github.com/gotenberg/gotenberg/v9/pkg/modules/api"
	libreofficeapi "github.com/gotenberg/gotenberg/v9/pkg/modules/libreoffice/api"
	"github.com/gotenberg/gotenberg/v9/pkg/modules/pdf"
)

// TestConvertRoute_SharesMemory pins that what is done to the PDF LibreOffice
// exports waits for the memory all requests share.
func TestConvertRoute_SharesMemory(t *testing.T) {
	const exported = "../../../test/integration/testdata/page_1.pdf"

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

	mod := new(pdf.PDF)
	fs := flag.NewFlagSet("tests", flag.ContinueOnError)
	gotenberg.AddOutboundFlags(fs)
	fs.AddFlagSet(mod.Descriptor().FlagSet)
	err = fs.Parse([]string{"--shared-max-memory=16MiB"})
	if err != nil {
		t.Fatalf("parse flags: %v", err)
	}
	err = mod.Provision(gotenberg.NewContext(gotenberg.ParsedFlags{FlagSet: fs}, nil))
	if err != nil {
		t.Fatalf("provision: %v", err)
	}
	processor := mod.Processor()

	var opened error
	converter := &libreofficeapi.ApiMock{
		ExtensionsMock: func() []string { return []string{".docx"} },
		PdfMock: func(ctx context.Context, _ *slog.Logger, _, _ string, _ libreofficeapi.Options) error {
			ctx, cancel := context.WithTimeout(ctx, 50*time.Millisecond)
			defer cancel()

			var r *litho.Reader
			r, opened = litho.OpenFile(ctx, exported)
			if opened != nil {
				return opened
			}

			return r.Close()
		},
	}

	dir := t.TempDir()
	ctx := &api.ContextMock{Context: &api.Context{Context: t.Context()}}
	ctx.SetDirPath(dir)
	ctx.SetFiles(map[string]string{"document.docx": zipPackage(t, dir, "document.docx")})
	ctx.SetValues(map[string][]string{})
	ctx.SetLogger(slog.New(slog.DiscardHandler))
	c := echo.New().NewContext(httptest.NewRequest(http.MethodPost, "/forms/libreoffice/convert", nil), httptest.NewRecorder())
	c.Set("context", ctx.Context)

	// Drawing a page as large as the memory fills it until the drawing is used.
	r, err := litho.OpenFile(t.Context(), exported)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = r.Close() }()

	err = r.RenderPage(processor.ShareMemory(t.Context()), 1, func(image.Image) error {
		_ = convertRoute(converter, processor, libreofficeapi.DefaultOptions()).Handler(c)
		if !errors.Is(opened, context.DeadlineExceeded) {
			t.Errorf("opening the exported PDF: %v, want it to wait until its time runs out", opened)
		}

		return nil
	}, litho.WithRenderDPI(300))
	if err != nil {
		t.Fatal(err)
	}
}
