package pdf

import (
	"testing"

	litho "github.com/gotenberg/litho/pkg/pdf"
)

// TestPDF_Provision_Limits pins that the defaults --help shows are litho's, and
// what 0 means.
func TestPDF_Provision_Limits(t *testing.T) {
	defaults := litho.DefaultLimits()

	for _, tc := range []struct {
		name string
		args []string
		want [4]int64
	}{
		{name: "defaults", want: [4]int64{defaults.MaxStreamBytes, defaults.MaxEmbeddedFileBytes, defaults.MaxImagePixels, defaults.MaxRenderPixels}},
		{
			name: "0 keeps the defaults",
			args: []string{"--pdf-max-stream-bytes=0", "--pdf-max-embedded-file-bytes=0", "--pdf-max-image-pixels=0", "--pdf-max-render-pixels=0"},
			want: [4]int64{defaults.MaxStreamBytes, defaults.MaxEmbeddedFileBytes, defaults.MaxImagePixels, defaults.MaxRenderPixels},
		},
		{
			name: "set",
			args: []string{"--pdf-max-stream-bytes=1GB", "--pdf-max-embedded-file-bytes=1MiB", "--pdf-max-image-pixels=200MP", "--pdf-max-render-pixels=10000000"},
			want: [4]int64{1_000_000_000, 1 << 20, 200_000_000, 10_000_000},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mod, err := provisionPDF(t, tc.args...)
			if err != nil {
				t.Fatalf("provision: %v", err)
			}
			err = mod.Validate()
			if err != nil {
				t.Fatalf("validate: %v", err)
			}

			limits := mod.processor.limits
			if got := [4]int64{limits.MaxStreamBytes, limits.MaxEmbeddedFileBytes, limits.MaxImagePixels, limits.MaxRenderPixels}; got != tc.want {
				t.Errorf("limits = %v, want %v", got, tc.want)
			}
		})
	}
}

// TestLargestLimits pins that the flags accept what litho accepts, and no
// more.
func TestLargestLimits(t *testing.T) {
	largest := litho.Limits{MaxStreamBytes: maxBytes, MaxEmbeddedFileBytes: maxBytes, MaxImagePixels: maxPixels, MaxRenderPixels: maxPixels}

	err := largest.Validate()
	if err != nil {
		t.Fatalf("the largest limits: %v", err)
	}

	for name, limits := range map[string]litho.Limits{
		"stream":   {MaxStreamBytes: maxBytes + 1},
		"embedded": {MaxEmbeddedFileBytes: maxBytes + 1},
		"image":    {MaxImagePixels: maxPixels + 1},
		"render":   {MaxRenderPixels: maxPixels + 1},
	} {
		if limits.Validate() == nil {
			t.Errorf("%s: litho accepts more than the flag", name)
		}
	}
}

func TestPDF_Provision_Disabled(t *testing.T) {
	mod, err := provisionPDF(t, "--pdf-disable-routes", "--pdf-disable-stages")
	if err != nil {
		t.Fatalf("provision: %v", err)
	}

	routes, err := mod.Routes()
	if err != nil || len(routes) != 0 {
		t.Errorf("routes = %d, %v, want none", len(routes), err)
	}
	if !mod.processor.disableStages {
		t.Error("the stages are on")
	}
}
