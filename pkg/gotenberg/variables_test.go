package gotenberg

import (
	"slices"
	"testing"

	flag "github.com/spf13/pflag"
)

func TestParsedFlags_ignoredVariables(t *testing.T) {
	engines := []ModuleDescriptor{{ID: "chromium"}, {ID: "libreoffice-api"}}

	for _, tc := range []struct {
		name        string
		environ     []string
		descriptors []ModuleDescriptor
		want        []string
	}{
		{name: "a known variable", environ: []string{"API_TIMEOUT=60s"}, descriptors: engines},
		{name: "the platform's variables", environ: []string{"PATH=/bin", "HOME=/", "PORT=8080", "API_HOST=example.com", "CHROMIUM_SERVICE_HOST=10.0.0.1", "CHROMIUM_PORT_9222_TCP=tcp://10.0.0.1:9222", "GOTENBERG_PORT=tcp://10.0.0.1:3000"}},
		{name: "an engine's path", environ: []string{"CHROMIUM_BIN_PATH=/usr/bin/chromium"}, descriptors: engines},
		{name: "an empty variable", environ: []string{"API_TIMOUT="}, descriptors: engines},
		{
			name:        "typos",
			environ:     []string{"CHROMIUM_MAX_CONCURENCY=2", "API_TIMOUT=60s"},
			descriptors: engines,
			want: []string{
				"API_TIMOUT is not a variable of Gotenberg and has no effect; did you mean API_TIMEOUT?",
				"CHROMIUM_MAX_CONCURENCY is not a variable of Gotenberg and has no effect; did you mean CHROMIUM_MAX_CONCURRENCY?",
			},
		},
		{
			name:        "variables Gotenberg 9 removed",
			environ:     []string{"PDFENGINES_DISABLE_ROUTES=true", "PDFENGINES_MERGE_ENGINES=qpdf", "LOG_FORMAT=json", "LOG_ENABLE_GCP_FIELDS=true"},
			descriptors: engines,
			want: []string{
				"LOG_ENABLE_GCP_FIELDS has no effect since Gotenberg 9: use LOG_STD_FORMAT=gcp for the field names of Google Cloud",
				"LOG_FORMAT has no effect since Gotenberg 9: use LOG_STD_FORMAT",
				"PDFENGINES_DISABLE_ROUTES has no effect since Gotenberg 9: use API_DISABLE=pdf",
				"PDFENGINES_MERGE_ENGINES has no effect since Gotenberg 9: there are no PDF engines to choose from",
			},
		},
		{
			name:    "an image without the engines",
			environ: []string{"LIBREOFFICE_MAX_MEMORY=1GiB", "CHROMIUM_DENY_PRIVATE_IPS=true"},
			want: []string{
				"CHROMIUM_DENY_PRIVATE_IPS has no effect: this image does not include Chromium; set --outbound-deny (OUTBOUND_DENY) to filter what the other routes load",
				"LIBREOFFICE_MAX_MEMORY has no effect: this image does not include LibreOffice",
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fs := flag.NewFlagSet("tests", flag.ContinueOnError)
			for _, name := range []string{"api-timeout", "api-port", "outbound-deny"} {
				fs.String(name, "", "")
			}
			if len(tc.descriptors) > 0 {
				fs.String("chromium-max-concurrency", "", "")
			}

			got := (&ParsedFlags{FlagSet: fs}).ignoredVariables(tc.environ, tc.descriptors)
			if !slices.Equal(got, tc.want) {
				t.Errorf("got %q, want %q", got, tc.want)
			}
		})
	}
}

func TestClosest(t *testing.T) {
	names := []string{"landscape", "pages", "scale"}
	for value, want := range map[string]string{
		"landscpae": "landscape", // two letters swapped
		"LANDSCAPE": "landscape",
		"lanscap":   "landscape",
		"page":      "pages",
		"pge":       "", // two edits on a short name
		"scales":    "scale",
		"watermark": "",
		"":          "",
	} {
		if got := Closest(value, names, 6); got != want {
			t.Errorf("Closest(%q) = %q, want %q", value, got, want)
		}
	}
}
