package api

import (
	"slices"
	"strings"
	"testing"

	"github.com/gotenberg/litho/pkg/models"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
)

// The warnings of an output reach its header and the span of its request, each
// once.
func TestContext_AddWarnings(t *testing.T) {
	recorder := tracetest.NewSpanRecorder()
	spanCtx, span := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder)).Tracer("test").Start(t.Context(), "request")

	ctx := &Context{Context: spanCtx}
	ctx.AddWarnings()
	ctx.AddWarnings("missing-fonts", "limit-reached")
	ctx.AddWarnings("missing-fonts")
	span.End()

	if got, want := ctx.OutputHeaders()[WarningsHeader], "limit-reached: "+warningMessages["limit-reached"]+", missing-fonts: "+warningMessages["missing-fonts"]; got != want {
		t.Errorf("%s = %q, want %q", WarningsHeader, got, want)
	}

	var got []string
	for _, attr := range recorder.Ended()[0].Attributes() {
		if attr.Key == "gotenberg.warnings" {
			got = attr.Value.AsStringSlice()
		}
	}
	if want := []string{"limit-reached", "missing-fonts"}; !slices.Equal(got, want) {
		t.Errorf("gotenberg.warnings = %q, want %q", got, want)
	}

	// A context built as a literal carries no span.
	new(Context).AddWarnings("missing-fonts")
}

// Every code litho gives has a message, and each message fits in a header whose
// entries a comma separates.
func TestWarningMessages(t *testing.T) {
	for _, code := range []models.ConvertWarningCode{
		models.WarningMissingGlyph, models.WarningFontNotLoaded, models.WarningTextNotLaidOut, models.WarningCSSUnsupported,
		models.WarningCSSInvalid, models.WarningResourceRefused, models.WarningResourceNoNetwork, models.WarningResourceHTTPStatus, models.WarningResourceFailed,
		models.WarningPictureFormatUnsupported, models.WarningPictureMissing, models.WarningPictureUnreadable, models.WarningChartNoCache,
		models.WarningPartMalformed, models.WarningFormWidgetOmitted, models.WarningFormFieldOmitted, models.WarningLinkUnresolved,
		models.WarningValueFormatUnsupported, models.WarningPageSetupUnsupported, models.WarningContentUnsupported, models.WarningLimitReached,
		models.WarningScriptNotRun,
	} {
		if warningMessages[string(code)] == "" {
			t.Errorf("no message for %q", code)
		}
	}

	for code, message := range warningMessages {
		if strings.ContainsFunc(message, func(r rune) bool { return r == ',' || r < ' ' || r > '~' }) {
			t.Errorf("the message of %q holds a comma or a character other than printable ASCII: %q", code, message)
		}
	}

	// A code without a message still shows.
	ctx := new(Context)
	ctx.AddWarnings("no-message")
	if got := ctx.OutputHeaders()[WarningsHeader]; got != "no-message" {
		t.Errorf("got %q", got)
	}
}
