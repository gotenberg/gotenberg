package pdf

import (
	"context"
	"image"
	"net/http"
	"testing"
	"time"

	litho "github.com/gotenberg/litho/pkg/pdf"

	"github.com/gotenberg/gotenberg/v9/pkg/modules/api"
)

// TestRoutes_WaitForSharedMemory pins that a request that opens a PDF waits
// for the memory all requests share, and that one whose time runs out while it
// waits answers as any other past its time limit.
func TestRoutes_WaitForSharedMemory(t *testing.T) {
	mod, err := provisionPDF(t, "--shared-max-memory=16MiB")
	if err != nil {
		t.Fatalf("provision: %v", err)
	}
	processor := mod.processor

	send := func(route api.Route, values map[string][]string, timeout time.Duration) error {
		ctx, _ := testContext(t, "page_1.pdf")
		(&api.ContextMock{Context: ctx}).SetValues(values)
		timed, cancel := context.WithTimeout(ctx.Context, timeout)
		defer cancel()
		ctx.Context = timed

		_, err := handle(t, route, ctx)

		return err
	}
	routes := []struct {
		route  api.Route
		values map[string][]string
	}{
		{route: metadataRoute(processor)},
		{route: infoRoute(processor)},
		{route: validateRoute(processor), values: map[string][]string{"profile": {"PDF/A-2b"}}},
		{route: stageRoute(processor, "rotate"), values: map[string][]string{"angle": {"90"}}},
		{route: stageRoute(processor, "extract-text")},
	}

	// Drawing a page as large as the memory fills it until the drawing is used.
	_, paths := testContext(t, "page_1.pdf")
	r, err := litho.OpenFile(t.Context(), paths["page_1.pdf"])
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = r.Close() }()

	err = r.RenderPage(processor.ShareMemory(t.Context()), 1, func(image.Image) error {
		for _, tc := range routes {
			status, _ := api.ParseError(send(tc.route, tc.values, 50*time.Millisecond))
			if status != http.StatusServiceUnavailable {
				t.Errorf("%s: status %d, want %d", tc.route.Path, status, http.StatusServiceUnavailable)
			}
		}

		return nil
	}, litho.WithRenderDPI(300))
	if err != nil {
		t.Fatal(err)
	}

	for _, tc := range routes {
		err := send(tc.route, tc.values, 10*time.Second)
		if err != nil {
			t.Errorf("%s once there is memory: %v", tc.route.Path, err)
		}
	}
}
