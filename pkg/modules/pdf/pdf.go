package pdf

import (
	"context"
	"fmt"
	"log/slog"
	"math"
	"net/http"
	"runtime/debug"
	"time"

	"github.com/gotenberg/litho/pkg/models"
	litho "github.com/gotenberg/litho/pkg/pdf"
	flag "github.com/spf13/pflag"

	"github.com/gotenberg/gotenberg/v9/pkg/gotenberg"
	"github.com/gotenberg/gotenberg/v9/pkg/modules/api"
)

func init() {
	gotenberg.MustRegisterModule(new(PDF))
}

// PDF processes PDF documents with litho. It runs [Stages] for the Chromium
// and LibreOffice routes through [Provider], and exposes the /forms/pdf
// routes.
type PDF struct {
	logger         *slog.Logger
	processor      *Processor
	maxConcurrency int
	disableRoutes  bool
	outbound       gotenberg.OutboundPolicy
}

// Provider gives access to the [Processor] of the PDF module.
//
//	provider, _ := ctx.Module(new(pdf.Provider))
//	processor := provider.(pdf.Provider).Processor()
type Provider interface {
	Processor() *Processor
}

// The largest limits litho accepts, see [models.Limits].
const (
	maxBytes  = min(4<<30, math.MaxInt)
	maxPixels = min(1<<30, math.MaxInt/16)
)

// addLimit adds to fs a limit litho cannot do without. 0 stands for the
// default.
func addLimit(fs *flag.FlagSet, name string, unit gotenberg.LimitUnit, value string, largest int64, usage string) {
	gotenberg.AddLimitFlag(fs, name, gotenberg.LimitFlag{Unit: unit, Default: value, Max: largest}, usage)
}

// Descriptor returns the PDF module's descriptor.
func (mod *PDF) Descriptor() gotenberg.ModuleDescriptor {
	return gotenberg.ModuleDescriptor{
		ID: "pdf",
		FlagSet: func() *flag.FlagSet {
			fs := flag.NewFlagSet("pdf", flag.ExitOnError)
			gotenberg.AddLimitFlag(fs, "shared-max-memory", gotenberg.LimitFlag{Unit: gotenberg.SizeLimit, Default: "auto", AllowAuto: true, AllowNone: true, Min: 1 << 20, Max: math.MaxInt64 / 4}, "Memory the conversions and the PDF work done inside Gotenberg share, all requests together: past it, work waits for its turn. Chromium and LibreOffice are not part of it. auto takes seven eighths of the Go memory limit, GOMEMLIMIT, which follows the container; none lets everything run at once. Give a size such as 768MiB or 2GiB")
			gotenberg.AddLimitFlag(fs, "pdf-max-concurrency", gotenberg.LimitFlag{Unit: gotenberg.CountLimit, Default: "auto", AllowAuto: true, Min: 1}, "Most PDF documents one request of several works on at once; the extra ones are counted across all requests. auto takes one per CPU, or 1 when "+gotenberg.FlagAndEnvVar("shared-max-memory")+" is none")
			addLimit(fs, "pdf-max-stream-bytes", gotenberg.SizeLimit, "256MiB", maxBytes, "Largest size a stream of a PDF, such as a page's content or a lossless image, may decode to. The content of a page may take a quarter of it. The attachments a request extracts may take as much together, or 100 times the size of its PDFs when that is more. Give a size such as 256MiB or 1GB")
			addLimit(fs, "pdf-max-embedded-file-bytes", gotenberg.SizeLimit, "50MiB", maxBytes, "Largest size a PDF embedded in a PDF may decode to for the PDF/A validation to check that it conforms too. Past it, the validation passes over the embedded PDF. It limits no other attachment. Give a size such as 50MiB or 1GB")
			addLimit(fs, "pdf-max-image-pixels", gotenberg.PixelLimit, "100MP", maxPixels, "Largest image Gotenberg decodes from a PDF. An A4 scan is 9MP at 300 dpi, 35MP at 600 dpi. Give a number of pixels such as 100MP (100 million)")
			addLimit(fs, "pdf-max-render-pixels", gotenberg.PixelLimit, "50MP", maxPixels, "Largest page image the render stage draws, at 16 bytes of memory a pixel. 50MP is an A4 page at 700 dpi, or A3 at 500 dpi. Past it: 400; flatten-transparency composites at a lower resolution to fit. Give a number of pixels such as 50MP (50 million)")
			fs.StringSlice("pdf-allow-list", []string{}, `Set the allowed timestamp authority URLs for the sign and timestamp stages using regular expressions - supports multiple values. A match bypasses --pdf-deny-private-ips (PDF_DENY_PRIVATE_IPS) and --pdf-deny-public-ips (PDF_DENY_PUBLIC_IPS), so terminate the host or the pattern also matches suffix hosts, for example ^https?://tsa\.example\.com(:|/|$)`)
			fs.StringSlice("pdf-deny-list", []string{}, "Set the denied timestamp authority URLs for the sign and timestamp stages using regular expressions - supports multiple values")
			fs.Bool("pdf-deny-private-ips", false, "Reject timestamp authority URLs whose host resolves to a non-public IP address (loopback, RFC1918, link-local, unique-local). Enable on deployments that accept untrusted requests to mitigate SSRF against internal services")
			fs.Bool("pdf-deny-public-ips", false, "Reject timestamp authority URLs whose host resolves to a public IP address. Enable on air-gapped or data-governed deployments")
			fs.Bool("pdf-enable-environment-proxy", false, "Route timestamp authority requests through the proxy defined by the standard HTTP_PROXY, HTTPS_PROXY, and NO_PROXY variables, including credentials")
			fs.Bool("pdf-disable-routes", false, "Disable the routes")
			fs.Bool("pdf-disable-stages", false, "Refuse the stages field of the conversion routes, so that they only convert")

			gotenberg.DeprecateDisableFlag(fs, gotenberg.FeaturePdf)
			gotenberg.DeprecateDisableFlag(fs, gotenberg.FeatureStages)
			gotenberg.DeprecateModuleOutboundFlags(fs, "pdf")

			return fs
		}(),
		New: func() gotenberg.Module { return new(PDF) },
	}
}

// Provision sets the module properties.
func (mod *PDF) Provision(ctx *gotenberg.Context) error {
	flags := ctx.ParsedFlags()
	mod.logger = gotenberg.Logger(mod)

	sharedMemory := flags.MustLimit("shared-max-memory")
	pool := newMemoryPool(sharedMemory)
	if pool != nil {
		err := observeSharedMemory(pool.Stats, sharedMemorySize(sharedMemory))
		if err != nil {
			return fmt.Errorf("create shared memory metrics: %w", err)
		}
	}

	concurrency := flags.MustLimit("pdf-max-concurrency")
	mod.maxConcurrency = int(concurrency.Value)
	if concurrency.Auto {
		mod.maxConcurrency = autoMaxConcurrency(pool != nil)
	}

	mod.disableRoutes = flags.Disabled(gotenberg.FeaturePdf)

	outbound, err := gotenberg.NewOutboundPolicy(&flags, "pdf")
	if err != nil {
		return fmt.Errorf("create outbound policy: %w", err)
	}
	mod.outbound = outbound

	configured := configuredLimits{
		stream:       flags.MustLimit("pdf-max-stream-bytes"),
		imagePixels:  flags.MustLimit("pdf-max-image-pixels"),
		renderPixels: flags.MustLimit("pdf-max-render-pixels"),
	}

	mod.processor = &Processor{
		limits: models.Limits{
			MaxStreamBytes:       configured.stream.Value,
			MaxEmbeddedFileBytes: flags.MustLimit("pdf-max-embedded-file-bytes").Value,
			MaxImagePixels:       configured.imagePixels.Value,
			MaxRenderPixels:      configured.renderPixels.Value,
		},
		configured: configured,
		// Remediation embeds the fonts a document shows without embedding them,
		// render and redact draw them, and stamp-text and flatten-form draw the
		// text the standard fonts cannot with them. Each built once, so the
		// font directories are indexed once per process.
		fonts:         litho.WithSystemFonts(),
		renderFonts:   litho.WithRenderSystemFonts(),
		textFonts:     litho.NewSystemFontSource(),
		httpClient:    mod.httpClient,
		pool:          pool,
		sharedMemory:  sharedMemorySize(sharedMemory),
		files:         newFileConcurrency(mod.maxConcurrency),
		disableStages: flags.Disabled(gotenberg.FeatureStages),
	}

	return nil
}

// newMemoryPool returns the memory all requests share, nil when limit is none.
// It leaves how many conversions run at once to their queue.
func newMemoryPool(limit gotenberg.Limit) *litho.MemoryPool {
	if !limit.Auto && limit.Value == 0 {
		return nil
	}

	return litho.NewMemoryPool(sharedMemorySize(limit), litho.WithMaxConversions(math.MaxInt))
}

// sharedMemorySize returns the size of the memory all requests share, 0
// without a bound.
func sharedMemorySize(limit gotenberg.Limit) int64 {
	if limit.Auto {
		return gotenberg.AutoSharedMemory()
	}

	return limit.Value
}

// Validate validates the module properties.
func (mod *PDF) Validate() error {
	err := litho.ValidateLimits(mod.processor.limits)
	if err != nil {
		return fmt.Errorf("invalid PDF limits; check --pdf-max-stream-bytes (env PDF_MAX_STREAM_BYTES), --pdf-max-embedded-file-bytes (env PDF_MAX_EMBEDDED_FILE_BYTES), --pdf-max-image-pixels (env PDF_MAX_IMAGE_PIXELS) and --pdf-max-render-pixels (env PDF_MAX_RENDER_PIXELS): %w", err)
	}

	return nil
}

// Report describes the litho version and the module's concurrency.
func (mod *PDF) Report() gotenberg.Report {
	return gotenberg.Report{
		Name: "PDF",
		Fields: []gotenberg.ReportField{
			{Key: "litho_version", Value: lithoVersion(), Text: "litho " + lithoVersion()},
			{Key: "max_concurrency", Value: mod.maxConcurrency, Text: fmt.Sprintf("max concurrency %d", mod.maxConcurrency)},
		},
	}
}

// Debug returns additional debug data: the version of litho, which does the
// PDF work.
func (mod *PDF) Debug() map[string]any {
	return map[string]any{"litho_version": lithoVersion()}
}

// lithoVersion returns the version of the litho module the binary embeds, or
// "unknown" when the binary carries no build information.
func lithoVersion() string {
	info, ok := debug.ReadBuildInfo()
	if !ok {
		return "unknown"
	}

	for _, dep := range info.Deps {
		if dep.Path != "github.com/gotenberg/litho" {
			continue
		}
		if dep.Replace != nil {
			dep = dep.Replace
		}
		if dep.Version == "" {
			return "(devel)"
		}

		return dep.Version
	}

	return "unknown"
}

// Processor returns the [Processor] that runs [Stages].
func (mod *PDF) Processor() *Processor {
	return mod.processor
}

// httpClient returns the client litho reaches timestamp authorities with,
// bounded by the request's deadline and filtered by the outbound policy.
func (mod *PDF) httpClient(ctx context.Context) *http.Client {
	timeout := time.Minute
	deadline, ok := ctx.Deadline()
	if ok {
		timeout = time.Until(deadline)
	}

	client := mod.outbound.NewHttpClient(timeout)

	// The client only learns that the timestamp authority could not be
	// reached: the request's logger records which rule refused it.
	logger := mod.logger
	if apiCtx, ok := ctx.(*api.Context); ok {
		logger = apiCtx.Log()
	}
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}

	client.Transport = refusalLogging{base: client.Transport, logger: logger}

	return client
}

// refusalLogging logs the requests to a timestamp authority the outbound
// filters refuse, with the request's context, so that the record carries its
// trace.
type refusalLogging struct {
	base   http.RoundTripper
	logger *slog.Logger
}

// RoundTrip sends req through the base transport, and logs a refusal.
func (t refusalLogging) RoundTrip(req *http.Request) (*http.Response, error) {
	resp, err := t.base.RoundTrip(req)
	if err != nil && gotenberg.FilterRule(err) != "" {
		gotenberg.LogOutboundRefusal(req.Context(), t.logger, "outbound request blocked by the PDF filters", req.URL.String(), err)
	}

	return resp, err
}

// Routes returns the HTTP routes.
func (mod *PDF) Routes() ([]api.Route, error) {
	if mod.disableRoutes {
		return nil, nil
	}

	routes := []api.Route{
		gotenberg8Route(),
		pipeRoute(mod.processor),
		metadataRoute(mod.processor),
		bookmarksRoute(mod.processor),
		infoRoute(mod.processor),
		validateRoute(mod.processor),
		attachmentsRoute(mod.processor),
		formRoute(mod.processor),
	}

	for _, op := range sortedKeys(stageFactories) {
		routes = append(routes, stageRoute(mod.processor, op))
	}

	return routes, nil
}

// Interface guards.
var (
	_ gotenberg.Module      = (*PDF)(nil)
	_ gotenberg.Provisioner = (*PDF)(nil)
	_ gotenberg.Validator   = (*PDF)(nil)
	_ gotenberg.Reporter    = (*PDF)(nil)
	_ gotenberg.Debuggable  = (*PDF)(nil)
	_ Provider              = (*PDF)(nil)
	_ api.Router            = (*PDF)(nil)
)
