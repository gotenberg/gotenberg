package chromium

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"os"
	"os/exec"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/alexliesenfeld/health"
	flag "github.com/spf13/pflag"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
	semconv "go.opentelemetry.io/otel/semconv/v1.45.0"
	"go.opentelemetry.io/otel/trace"

	"github.com/gotenberg/gotenberg/v9/pkg/gotenberg"
	"github.com/gotenberg/gotenberg/v9/pkg/modules/api"
	"github.com/gotenberg/gotenberg/v9/pkg/modules/pdf"
)

func init() {
	gotenberg.MustRegisterModule(new(Chromium))
}

var (
	// ErrInvalidEmulatedMediaType happens if the emulated media type is not
	// "screen" nor "print". Empty value is allowed, though.
	ErrInvalidEmulatedMediaType = errors.New("invalid emulated media type")

	// ErrInvalidEvaluationExpression happens if an evaluation expression
	// returns an exception or undefined.
	ErrInvalidEvaluationExpression = errors.New("invalid evaluation expression")

	// ErrInvalidSelectorQuery happens if a selector query returns an exception
	// or undefined.
	ErrInvalidSelectorQuery = errors.New("invalid selector query")

	// ErrWaitTimeout happens if waitForWindowStatus, waitForExpression or
	// waitForSelector is still waiting when the request runs out of time. The
	// error names the form field and its value.
	ErrWaitTimeout = errors.New("still waiting when the request ran out of time")

	// ErrScreenshotSelectorNotFound happens when the CSS selector of a
	// screenshot matches no element with a rendered box.
	ErrScreenshotSelectorNotFound = errors.New("screenshot selector not found")

	// ErrRpccMessageTooLarge happens when the messages received by
	// ChromeDevTools are larger than 100 MB.
	ErrRpccMessageTooLarge = errors.New("rpcc message too large")

	// ErrInvalidHttpStatusCode happens when the status code from the main page
	// matches with one of the entries in [Options.FailOnHttpStatusCodes].
	ErrInvalidHttpStatusCode = errors.New("invalid HTTP status code")

	// ErrInvalidResourceHttpStatusCode happens when the status code from one
	// or more resources matches with one of the entries in
	// [Options.FailOnResourceHttpStatusCodes].
	ErrInvalidResourceHttpStatusCode = errors.New("invalid resource HTTP status code")

	// ErrConsoleExceptions happens when there are exceptions in the Chromium
	// console. It also happens only if the [Options.FailOnConsoleExceptions]
	// is set to true.
	ErrConsoleExceptions = errors.New("console exceptions")

	// ErrConsoleMessages happens when the page writes to the Chromium console
	// with one of the types in [Options.FailOnConsoleMessageTypes].
	ErrConsoleMessages = errors.New("console messages")

	// ErrLoadingFailed happens when the main page failed to load.
	ErrLoadingFailed = errors.New("loading failed")

	// ErrResourceLoadingFailed happens when one or more resources failed to load.
	ErrResourceLoadingFailed = errors.New("resource loading failed")

	// ErrChromiumCrashed happens when the Chromium renderer crashes during a
	// conversion.
	ErrChromiumCrashed = errors.New("chromium crashed")

	// ErrChromiumMemoryLimitExceeded happens when Chromium holds more memory
	// than --chromium-max-memory (env CHROMIUM_MAX_MEMORY) allows while it
	// converts. Gotenberg kills it, which fails every conversion in flight:
	// it cannot tell which page holds the memory.
	ErrChromiumMemoryLimitExceeded = errors.New("chromium exceeded its memory limit")

	// ErrContainerOutOfMemory happens when a conversion fails as the container
	// runs out of memory: the kernel kills a process of Chromium, or Chromium
	// fails an allocation.
	ErrContainerOutOfMemory = errors.New("container out of memory")

	// PDF specific.

	// ErrOmitBackgroundWithoutPrintBackground happens if
	// PdfOptions.OmitBackground is set to true but not PdfOptions.PrintBackground.
	ErrOmitBackgroundWithoutPrintBackground = errors.New("omit background without print background")

	// ErrPrintingFailed happens if the printing failed for an unknown reason.
	ErrPrintingFailed = errors.New("printing failed")

	// ErrScreenshotFailed happens if Chromium does not capture a screenshot,
	// most often for its size in pixels.
	ErrScreenshotFailed = errors.New("screenshot failed")

	// ErrInvalidPrinterSettings happens if the PdfOptions have one or more
	// aberrant values.
	ErrInvalidPrinterSettings = errors.New("invalid printer settings")

	// ErrPageRangesSyntaxError happens if the PdfOptions page
	// range syntax is invalid.
	ErrPageRangesSyntaxError = errors.New("page ranges syntax error")

	// ErrPageRangesExceedsPageCount happens if the PdfOptions have an invalid
	// page range.
	ErrPageRangesExceedsPageCount = errors.New("page ranges exceeds page count")
)

// defaultDenyListPattern is the default --chromium-deny-list entry. It only
// rejects file:// URLs outside /tmp.
const defaultDenyListPattern = `^file:(?!//\/tmp/).*`

// Chromium is a module that provides both an [Api] and routes for converting
// an HTML document to PDF.
type Chromium struct {
	autoStart      bool
	disabled       bool
	maxConcurrency int64
	args           browserArguments

	logger     *slog.Logger
	browser    browser
	supervisor gotenberg.ProcessSupervisor
	processor  *pdf.Processor

	version     string
	versionOnce sync.Once

	pdfOutputSizeCounter   metric.Int64Histogram
	imageOutputSizeCounter metric.Int64Histogram
	networkRequestsCounter metric.Int64Counter
	networkBytesCounter    metric.Int64Histogram
}

// Options are the common options for all conversions.
type Options struct {
	// SkipNetworkIdleEvent set if the conversion should wait for the
	// "networkIdle" event, drastically improving the conversion speed. It may
	// not be suitable for all HTML documents, as some may not be fully
	// rendered until this event is fired.
	SkipNetworkIdleEvent bool

	// SkipNetworkAlmostIdleEvent set if the conversion should wait for the
	// "networkAlmostIdle" event.
	SkipNetworkAlmostIdleEvent bool

	// FailOnHttpStatusCodes sets if the conversion should fail if the status
	// code from the main page matches with one of its entries.
	FailOnHttpStatusCodes []int64

	// FailOnResourceHttpStatusCodes sets if the conversion should fail if the
	// status code from at least one resource matches with one if its entries.
	FailOnResourceHttpStatusCodes []int64

	// IgnoreResourceHttpStatusDomains excludes resources whose hostname matches
	// one of these domains from the application of
	// [Options.FailOnResourceHttpStatusCodes].
	//
	// A match happens if the hostname equals the domain or is a subdomain of it
	// (e.g., "browser.sentry-cdn.com" matches "sentry-cdn.com").
	//
	// Values are normalized (trimmed, lowercased) and may be provided as:
	// - "example.com"
	// - "*.example.com" or ".example.com"
	// - "example.com:443" (port is ignored)
	// - "https://example.com/path" (scheme/path are ignored)
	IgnoreResourceHttpStatusDomains []string

	// FailOnResourceLoadingFailed sets if the conversion should fail like the
	// main page if Chromium fails to load at least one resource.
	FailOnResourceLoadingFailed bool

	// IgnoreResourceLoadingFailedDomains excludes resources whose hostname
	// matches one of these domains from the application of
	// [Options.FailOnResourceLoadingFailed]. Domains match and are given as
	// for [Options.IgnoreResourceHttpStatusDomains]. A failure of the main
	// page is never excluded.
	IgnoreResourceLoadingFailedDomains []string

	// FailOnConsoleExceptions sets if the conversion should fail if there are
	// exceptions in the Chromium console.
	FailOnConsoleExceptions bool

	// FailOnConsoleMessageTypes sets the console message types that make the
	// conversion fail when the page writes them, for instance "error" for
	// console.error. Valid types are "log", "debug", "info", "warning",
	// "error" and "assert".
	FailOnConsoleMessageTypes []string

	// FailOnMissingFonts sets if the conversion should fail if the page draws
	// text in fonts that are neither installed nor loaded by the page, which
	// other fonts would replace. A font of the same widths, such as Liberation
	// Sans for Arial, is no loss.
	FailOnMissingFonts bool

	// OnWarning, when set, receives the code of what the conversion did other
	// than asked: [api.WarningMissingFonts] or [WarningSinglePageSplit]. It is
	// called before the conversion returns, and maybe more than once for a
	// code. Without it, the conversion does not look for missing fonts unless
	// FailOnMissingFonts is set.
	OnWarning func(code string)

	// WaitDelay is the duration to wait when loading an HTML document before
	// converting it.
	WaitDelay time.Duration

	// WaitForWindowStatus is the window.status value to wait for before
	// converting an HTML document.
	WaitForWindowStatus string

	// WaitForExpression is the custom JavaScript expression to wait before
	// converting an HTML document until it returns true
	WaitForExpression string

	// WaitForSelector is the element query to wait until visible before
	// converting an HTML document.
	WaitForSelector string

	// Cookies are the cookies to put in the Chromium cookies' jar.
	Cookies []api.Cookie

	// UserAgent overrides the default 'User-Agent' HTTP header.
	UserAgent string

	// ExtraHttpHeaders are extra HTTP headers to send by Chromium while
	// loading the HTML document.
	ExtraHttpHeaders []api.ExtraHttpHeader

	// EmulatedMediaType is the media type to emulate, either "screen" or
	// "print".
	EmulatedMediaType string

	// EmulatedMediaFeatures are the media features to emulate, e.g.,
	// [{"name": "prefers-color-scheme", "value": "dark"}].
	EmulatedMediaFeatures []EmulatedMediaFeature

	// Timezone is the IANA time zone of the page, such as "Europe/Paris".
	// Empty keeps the one of the server.
	Timezone string

	// Locale is the BCP 47 language tag of the page, such as "de-DE": the
	// language it asks servers for, and the one its scripts write numbers and
	// dates in. Empty keeps Chromium's own, en-US.
	Locale string

	// OmitBackground hides the default white background and allows generating
	// PDFs with transparency.
	OmitBackground bool

	// AllowedFilePrefixes restricts file:// sub-resource access to only
	// these directory prefixes. Applied in listenForEventRequestPaused in
	// addition to the global allow/deny lists. An empty slice
	// default-denies every file:// sub-resource, so routes that legitimately
	// render local files (HTML, Markdown) must populate this with the
	// request working directory while routes that navigate remote URLs
	// leave it empty. Set internally by route handlers, not via form data.
	AllowedFilePrefixes []string

	// LocalPage is the file:// URL of the page the HTML and Markdown routes
	// navigate to, in the request's working directory. Gotenberg wrote it, so
	// the --chromium-allow-list (CHROMIUM_ALLOW_LIST) and --chromium-deny-list
	// (CHROMIUM_DENY_LIST) expressions do not apply to that exact URL: they
	// still govern what the page loads, with AllowedFilePrefixes. Set
	// internally by route handlers, not via form data.
	LocalPage string
}

// isLocalPage reports whether rawURL is local, the page a route wrote into
// the request's working directory. It compares the file paths, as Chromium may
// re-encode the URL it requests.
func isLocalPage(rawURL, local string) bool {
	if local == "" {
		return false
	}

	u, err := url.Parse(rawURL)
	if err != nil || u.Scheme != "file" || u.Host != "" {
		return false
	}

	l, err := url.Parse(local)
	if err != nil {
		return false
	}

	return u.Path == l.Path && u.RawQuery == "" && u.Fragment == ""
}

// EmulatedMediaFeature gathers the available entries for emulating a media
// feature.
type EmulatedMediaFeature struct {
	// Name is the media feature name (e.g., "prefers-color-scheme",
	// "prefers-reduced-motion").
	// Required.
	Name string `json:"name"`

	// Value is the media feature value (e.g., "dark", "reduce").
	// Required.
	Value string `json:"value"`
}

// DefaultOptions returns the default values for Options.
func DefaultOptions() Options {
	return Options{
		SkipNetworkIdleEvent:               true,
		SkipNetworkAlmostIdleEvent:         true,
		FailOnHttpStatusCodes:              []int64{499, 599},
		FailOnResourceHttpStatusCodes:      nil,
		IgnoreResourceHttpStatusDomains:    nil,
		FailOnResourceLoadingFailed:        false,
		IgnoreResourceLoadingFailedDomains: nil,
		FailOnConsoleExceptions:            false,
		FailOnConsoleMessageTypes:          nil,
		FailOnMissingFonts:                 false,
		OnWarning:                          nil,
		WaitDelay:                          0,
		WaitForWindowStatus:                "",
		WaitForExpression:                  "",
		WaitForSelector:                    "",
		Cookies:                            nil,
		UserAgent:                          "",
		ExtraHttpHeaders:                   nil,
		EmulatedMediaType:                  "",
		EmulatedMediaFeatures:              nil,
		Timezone:                           "",
		Locale:                             "",
		OmitBackground:                     false,
	}
}

// PdfOptions are the available options for converting an HTML document to PDF.
type PdfOptions struct {
	Options

	// Landscape sets the paper orientation.
	Landscape bool

	// PrintBackground prints the background graphics.
	PrintBackground bool

	// Scale is the scale of the page rendering.
	Scale float64

	// SinglePage defines whether to print the entire content in one single
	// page, as wide as the paper and as tall as the content. It leaves
	// PageRanges and the page breaks of the content out.
	SinglePage bool

	// PaperWidth is the paper width, in inches.
	PaperWidth float64

	// PaperHeight is the paper height, in inches.
	PaperHeight float64

	// MarginTop is the top margin, in inches.
	MarginTop float64

	// MarginBottom is the bottom margin, in inches.
	MarginBottom float64

	// MarginLeft is the left margin, in inches.
	MarginLeft float64

	// MarginRight is the right margin, in inches.
	MarginRight float64

	// Page ranges to print, e.g., '1-5, 8, 11-13'. Empty means all pages.
	PageRanges string

	// HeaderTemplate is the HTML template of the header. It should be a valid
	// HTML markup with the following classes used to inject printing values
	// into them:
	// - date: formatted print date
	// - title: document title
	// - url: document location
	// - pageNumber: current page number
	// - totalPages: total pages in the document
	// For example, <span class=title></span> would generate span containing
	// the title.
	HeaderTemplate string

	// FooterTemplate is the HTML template of the footer. It should use the
	// same format as the HeaderTemplate.
	FooterTemplate string

	// PreferCssPageSize defines whether to prefer page size as defined by CSS.
	// If false, the content will be scaled to fit the paper size.
	PreferCssPageSize bool

	// GenerateDocumentOutline defines whether the document outline should be
	// embedded into the PDF. Chromium derives the outline from the tagged-PDF
	// structure tree, so enabling this implies GenerateTaggedPdf.
	GenerateDocumentOutline bool

	// GenerateTaggedPdf defines whether to generate tagged (accessible)
	// PDF.
	GenerateTaggedPdf bool

	// DeviceScaleFactor is the ratio of physical pixels to CSS pixels the page
	// sees: a canvas or an image that follows it has more detail. 0 keeps
	// Chromium's own, 1.
	DeviceScaleFactor float64
}

// DefaultPdfOptions returns the default values for PdfOptions.
func DefaultPdfOptions() PdfOptions {
	return PdfOptions{
		Options:                 DefaultOptions(),
		Landscape:               false,
		PrintBackground:         false,
		Scale:                   1.0,
		SinglePage:              false,
		PaperWidth:              8.5,
		PaperHeight:             11,
		MarginTop:               0.39,
		MarginBottom:            0.39,
		MarginLeft:              0.39,
		MarginRight:             0.39,
		PageRanges:              "",
		HeaderTemplate:          "<html><head></head><body></body></html>",
		FooterTemplate:          "<html><head></head><body></body></html>",
		PreferCssPageSize:       false,
		GenerateDocumentOutline: false,
		GenerateTaggedPdf:       false,
		DeviceScaleFactor:       0,
	}
}

// ScreenshotOptions are the available options for capturing a screenshot from
// an HTML document.
type ScreenshotOptions struct {
	Options

	// Width is the device screen width in pixels.
	Width int

	// Height is the device screen height in pixels.
	Height int

	// Clip defines whether to clip the screenshot according to the device
	// dimensions.
	Clip bool

	// Selector clips the screenshot to the bounding box of the first element
	// matching this CSS selector. Empty captures the whole page. Takes
	// precedence over Clip.
	Selector string

	// Format is the image compression format, either "png" or "jpeg" or
	// "webp".
	Format string

	// Quality is the compression quality from range [1..100], for jpeg and
	// webp. 0 gives 100 for jpeg, and Chromium's own for webp.
	Quality int

	// OptimizeForSpeed defines whether to optimize image encoding for speed,
	// not for resulting size.
	OptimizeForSpeed bool

	// DeviceScaleFactor is the ratio of the resolution in physical pixels to
	// the resolution in CSS pixels for the current display device.
	DeviceScaleFactor float64
}

// DefaultScreenshotOptions returns the default values for ScreenshotOptions.
func DefaultScreenshotOptions() ScreenshotOptions {
	return ScreenshotOptions{
		Options:           DefaultOptions(),
		Width:             800,
		Height:            600,
		Clip:              false,
		Selector:          "",
		Format:            "png",
		Quality:           0,
		OptimizeForSpeed:  false,
		DeviceScaleFactor: 1.0,
	}
}

// memoryLimitError tells how much memory Chromium held past its limit. It
// matches [ErrChromiumMemoryLimitExceeded].
type memoryLimitError struct {
	held  uint64
	limit gotenberg.Limit
}

// Error implements the error interface.
func (e *memoryLimitError) Error() string {
	return fmt.Sprintf("%s: %s held, %s allowed", ErrChromiumMemoryLimitExceeded, e.limit.Format(int64(e.held)), e.limit) //nolint:gosec // a memory fits an int64.
}

// Unwrap returns [ErrChromiumMemoryLimitExceeded].
func (e *memoryLimitError) Unwrap() error {
	return ErrChromiumMemoryLimitExceeded
}

// Api helps to interact with Chromium for converting HTML documents to PDF.
type Api interface {
	Pdf(ctx context.Context, logger *slog.Logger, url, outputPath string, options PdfOptions) error
	Screenshot(ctx context.Context, logger *slog.Logger, url, outputPath string, options ScreenshotOptions) error
}

// Provider is a module interface that exposes a method for creating an [Api]
// for other modules.
//
//	func (m *YourModule) Provision(ctx *gotenberg.Context) error {
//		provider, _ := ctx.Module(new(chromium.Provider))
//		api, _ := provider.(chromium.Provider).Chromium()
//	}
type Provider interface {
	Chromium() (Api, error)
}

// Descriptor returns a [Chromium]'s module descriptor.
func (mod *Chromium) Descriptor() gotenberg.ModuleDescriptor {
	return gotenberg.ModuleDescriptor{
		ID: "chromium",
		FlagSet: func() *flag.FlagSet {
			fs := flag.NewFlagSet("chromium", flag.ExitOnError)
			fs.Int64("chromium-restart-after", 100, "Number of conversions after which Chromium will automatically restart. 0 never restarts it")
			gotenberg.AddLimitFlag(fs, "chromium-max-queue-size", gotenberg.LimitFlag{Unit: gotenberg.CountLimit, Default: "none", AllowNone: true, AllowNegative: true}, "Most requests Chromium holds, running ones included. Past it: 429. Give a number, or none")
			fs.Duration("chromium-idle-shutdown-timeout", 0, "Shutdown Chromium after being idle for the given duration. 0 keeps it running")
			gotenberg.AddLimitFlag(fs, "chromium-max-concurrency", gotenberg.LimitFlag{Unit: gotenberg.CountLimit, Default: "auto", AllowAuto: true, Min: 1, Max: gotenberg.MaxAutoConcurrency}, "Most conversions Chromium runs at once, from 1 to 6; the others wait. auto counts one per 512 MiB of the container's memory, and 6 without a memory limit")
			gotenberg.AddLimitFlag(fs, "chromium-max-memory", gotenberg.LimitFlag{Unit: gotenberg.SizeLimit, Default: "none", AllowNone: true, AllowNegative: true}, "Anonymous resident memory Chromium, all its processes and conversions together, may hold while it converts. Past it, Gotenberg kills Chromium, which fails every conversion in flight with a 503, and restarts it. Keep it under the container's memory limit, so that a runaway page does not get the container OOM-killed. Give a size such as 1500MB or 2GiB, or none")
			fs.Bool("chromium-auto-start", false, "Automatically launch Chromium upon initialization if set to true; otherwise, Chromium will start at the time of the first conversion")
			fs.Duration("chromium-start-timeout", time.Duration(20)*time.Second, "Maximum duration to wait for Chromium to start or restart")
			fs.Bool("chromium-allow-insecure-localhost", false, "Ignore TLS/SSL errors on localhost")
			fs.Bool("chromium-ignore-certificate-errors", false, "Ignore the certificate errors")
			fs.Bool("chromium-disable-web-security", false, "Don't enforce the same-origin policy")
			fs.Bool("chromium-allow-file-access-from-files", false, "Allow file:// URIs to read other file:// URIs")
			fs.String("chromium-host-resolver-rules", "", "Set custom mappings to the host resolver, such as MAP intranet.local 10.0.0.5. The internal DNS-rebinding pinning proxy applies them and checks the address a rule maps a host to, so --outbound-deny (OUTBOUND_DENY) and --chromium-outbound-deny (CHROMIUM_OUTBOUND_DENY) still hold")
			fs.String("chromium-proxy-server", "", "Set the outbound proxy server; this switch only affects HTTP and HTTPS requests. Setting it turns off the internal DNS-rebinding pinning proxy: your proxy resolves each host after Gotenberg checks it, so a DNS rebinding can slip past the private, public and address values of --outbound-deny (OUTBOUND_DENY) and --chromium-outbound-deny (CHROMIUM_OUTBOUND_DENY)")
			fs.Bool("chromium-enable-environment-proxy", false, "Route Chromium's outbound requests through the proxy defined by the standard HTTP_PROXY, HTTPS_PROXY, and NO_PROXY variables, including credentials. Use this instead of --chromium-proxy-server for authenticated proxies, and leave --chromium-proxy-server and --chromium-host-resolver-rules unset")
			fs.StringSlice("chromium-allow-list", []string{}, `Set the allowed URLs for Chromium using regular expressions - supports multiple values. A match bypasses --chromium-deny-private-ips (CHROMIUM_DENY_PRIVATE_IPS) and --chromium-deny-public-ips (CHROMIUM_DENY_PUBLIC_IPS), so terminate the host or the pattern also matches suffix hosts, for example ^https?://internal\.svc(:|/|$)`)
			fs.StringSlice("chromium-deny-list", []string{defaultDenyListPattern}, "Set the denied URLs for Chromium using regular expressions - supports multiple values. A Web Worker's HTTPS request shows its host only: the list sees https://host/, so a rule that names a path cannot refuse it")
			fs.Bool("chromium-deny-private-ips", false, "Reject URLs whose host resolves to a non-public IP address (loopback, RFC1918, link-local, unique-local). Enable on deployments that accept untrusted form input to mitigate SSRF against internal services")
			fs.Bool("chromium-deny-public-ips", false, "Reject URLs whose host resolves to a public IP address. Enable on air-gapped or data-governed deployments to prevent outbound traffic from leaving a private network")
			fs.Bool("chromium-shared-browser-context", false, "Run every conversion in one shared browser context, so cookies, cache, and storage carry over between conversions. Only enable it when all callers trust each other: a conversion can then reuse cookies another one set")
			fs.Bool("chromium-clear-cache", false, "Clear Chromium cache between each conversion - only applies with --chromium-shared-browser-context")
			fs.Bool("chromium-clear-cookies", false, "Clear Chromium cookies between each conversion - only applies with --chromium-shared-browser-context")
			fs.Bool("chromium-clear-storage", false, "Clear Chromium local storage between each conversion - only applies with --chromium-shared-browser-context")
			fs.Bool("chromium-disable-javascript", false, "Disable JavaScript")
			fs.Bool("chromium-disable-routes", false, "Disable the routes")
			fs.Bool("chromium-debug-protocol", false, "Log every DevTools Protocol message between Gotenberg and Chromium at the debug level of --log-level (LOG_LEVEL). The messages carry URLs, cookies and header values whole, credentials included: enable it only to troubleshoot")
			gotenberg.DeprecateDisableFlag(fs, gotenberg.FeatureChromium)
			gotenberg.AddModuleOutboundFlags(fs, "chromium", "the Chromium requests")

			return fs
		}(),
		New: func() gotenberg.Module { return new(Chromium) },
	}
}

// Provision sets the module properties.
func (mod *Chromium) Provision(ctx *gotenberg.Context) error {
	flags := ctx.ParsedFlags()

	// Nothing of a disabled Chromium runs, so it needs none of what follows.
	mod.disabled = flags.Disabled(gotenberg.FeatureChromium)
	if mod.disabled {
		return nil
	}

	mod.autoStart = flags.MustBool("chromium-auto-start")

	concurrency := flags.MustLimit("chromium-max-concurrency")
	mod.maxConcurrency = concurrency.Value
	if concurrency.Auto {
		mod.maxConcurrency = gotenberg.AutoConcurrency()
	}

	binPath, ok := os.LookupEnv("CHROMIUM_BIN_PATH")
	if !ok {
		return errors.New("CHROMIUM_BIN_PATH environment variable is not set; set it to the absolute path of the Chromium or Chrome binary")
	}

	hyphenDataDirPath, ok := os.LookupEnv("CHROMIUM_HYPHEN_DATA_DIR_PATH")
	if !ok {
		return errors.New("CHROMIUM_HYPHEN_DATA_DIR_PATH environment variable is not set; set it to the absolute path of the Chromium hyphenation data directory (it ships in the Gotenberg image)")
	}

	// Optional. Chromium's headless shell reads no policy file, so Gotenberg
	// applies the policies that list certificates: see [readManagedPolicies].
	var policies *policySource
	policiesDirPath := os.Getenv("CHROMIUM_MANAGED_POLICIES_DIR_PATH")
	certutilBinPath := os.Getenv("CERTUTIL_BIN_PATH")
	if policiesDirPath != "" {
		if certutilBinPath == "" {
			return errors.New("CERTUTIL_BIN_PATH environment variable is not set; set it to the absolute path of the certutil binary, which hands Chromium the certificates of the managed policies at CHROMIUM_MANAGED_POLICIES_DIR_PATH (it ships in the Gotenberg image)")
		}

		var err error
		policies, err = newPolicySource(policiesDirPath)
		if err != nil {
			return fmt.Errorf("Chromium managed policies directory at %q is not readable; check the CHROMIUM_MANAGED_POLICIES_DIR_PATH environment variable (the Gotenberg image ships that directory): %w", policiesDirPath, err)
		}
	}

	sharedBrowserContext := flags.MustBool("chromium-shared-browser-context")

	outbound, err := gotenberg.NewOutboundPolicy(&flags, "chromium")
	if err != nil {
		return fmt.Errorf("create outbound policy: %w", err)
	}

	mod.args = browserArguments{
		binPath:                  binPath,
		allowInsecureLocalhost:   flags.MustBool("chromium-allow-insecure-localhost"),
		ignoreCertificateErrors:  flags.MustBool("chromium-ignore-certificate-errors"),
		disableWebSecurity:       flags.MustBool("chromium-disable-web-security"),
		allowFileAccessFromFiles: flags.MustBool("chromium-allow-file-access-from-files"),
		hostResolverRules:        flags.MustString("chromium-host-resolver-rules"),
		proxyServer:              flags.MustString("chromium-proxy-server"),
		wsUrlReadTimeout:         flags.MustDuration("chromium-start-timeout"),
		maxMemory:                flags.MustLimit("chromium-max-memory"),
		hyphenDataDirPath:        hyphenDataDirPath,
		policies:                 policies,
		certutilBinPath:          certutilBinPath,
		debugProtocol:            flags.MustBool("chromium-debug-protocol"),

		outbound:             outbound,
		sharedBrowserContext: sharedBrowserContext,
		// An isolated conversion starts from an empty browser context that
		// is disposed afterward, so there is nothing to clear.
		clearCache:        sharedBrowserContext && flags.MustBool("chromium-clear-cache"),
		clearCookies:      sharedBrowserContext && flags.MustBool("chromium-clear-cookies"),
		clearStorage:      sharedBrowserContext && flags.MustBool("chromium-clear-storage"),
		disableJavaScript: flags.MustBool("chromium-disable-javascript"),
	}

	hostRules, err := parseHostResolverRules(mod.args.hostResolverRules)
	if err != nil {
		return fmt.Errorf("parse --chromium-host-resolver-rules (env CHROMIUM_HOST_RESOLVER_RULES): %w", err)
	}
	mod.args.hostRules = hostRules

	// Logger.
	mod.logger = gotenberg.Logger(mod).With(slog.String("logger", "browser"))

	if mod.args.debugProtocol {
		mod.logger.WarnContext(context.Background(), "--chromium-debug-protocol (CHROMIUM_DEBUG_PROTOCOL) logs every DevTools Protocol message whole at the debug level, credentials included; disable it once done troubleshooting")
	}

	if !mod.args.usesPinningProxy() && mod.args.restrictsNetwork() {
		mod.logger.WarnContext(context.Background(), "--chromium-proxy-server (env CHROMIUM_PROXY_SERVER) replaces Gotenberg's pinning proxy: a page's WebSocket the outbound policy refuses fails the conversion, but a Web Worker's WebSocket reaches that proxy unchecked; enforce the policy on that proxy")
	}

	maxQueueSize := flags.MustLimit("chromium-max-queue-size").Value
	if maxQueueSize > 0 && maxQueueSize < mod.maxConcurrency {
		mod.logger.WarnContext(context.Background(), fmt.Sprintf("%s is %d, under the %d conversions of %s: the queue counts the running requests, so Chromium never runs more than %d at once and refuses the next one with a 429. Raise the queue size to the concurrency at least", gotenberg.FlagAndEnvVar("chromium-max-queue-size"), maxQueueSize, mod.maxConcurrency, gotenberg.FlagAndEnvVar("chromium-max-concurrency"), maxQueueSize))
	}

	if policies != nil {
		for _, warning := range policies.current().warnings() {
			mod.logger.WarnContext(context.Background(), warning)
		}

		homeDirPath := homeNSSDatabaseDirPath()
		if homeDirPath != "" {
			mod.logger.WarnContext(context.Background(), fmt.Sprintf("Chromium reads the NSS database at %q, as that directory exists, in place of the one Gotenberg fills from the managed policies: the certificates they distrust stay trusted; list your certificates in a policy file at CHROMIUM_MANAGED_POLICIES_DIR_PATH instead", homeDirPath))
		}
	}

	// Process.
	mod.browser = newChromiumBrowser(mod.args)
	supervisor, err := gotenberg.NewProcessSupervisor(mod.logger, "chromium", mod.browser, gotenberg.SupervisorOptions{
		RestartAfter:        flags.MustInt64("chromium-restart-after"),
		MaxQueueSize:        maxQueueSize,
		MaxConcurrency:      mod.maxConcurrency,
		IdleShutdownTimeout: flags.MustDuration("chromium-idle-shutdown-timeout"),
		ErrorType:           chromiumErrorType,
	})
	if err != nil {
		return fmt.Errorf("create Chromium supervisor: %w", err)
	}
	mod.supervisor = supervisor

	// PDF processing.
	provider, err := ctx.Module(new(pdf.Provider))
	if err != nil {
		return fmt.Errorf("get PDF provider: %w", err)
	}
	mod.processor = provider.(pdf.Provider).Processor()

	// Metrics.
	meter := gotenberg.Meter()

	mod.pdfOutputSizeCounter, err = meter.Int64Histogram(
		"gotenberg.chromium.pdf.output.size",
		metric.WithDescription("Size of PDF output from Chromium conversions"),
		metric.WithUnit("By"),
	)
	if err != nil {
		return fmt.Errorf("create gotenberg.chromium.pdf.output.size histogram: %w", err)
	}

	mod.imageOutputSizeCounter, err = meter.Int64Histogram(
		"gotenberg.chromium.image.output.size",
		metric.WithDescription("Size of image output from Chromium screenshots"),
		metric.WithUnit("By"),
	)
	if err != nil {
		return fmt.Errorf("create gotenberg.chromium.image.output.size histogram: %w", err)
	}

	mod.networkRequestsCounter, err = meter.Int64Counter(
		"gotenberg.chromium.network.requests",
		metric.WithDescription("Total number of network requests made during Chromium conversions"),
		metric.WithUnit("{request}"),
	)
	if err != nil {
		return fmt.Errorf("create gotenberg.chromium.network.requests counter: %w", err)
	}

	mod.networkBytesCounter, err = meter.Int64Histogram(
		"gotenberg.chromium.network.response.size",
		metric.WithDescription("Total size of the network responses Chromium received during one conversion"),
		metric.WithUnit("By"),
	)
	if err != nil {
		return fmt.Errorf("create gotenberg.chromium.network.response.size histogram: %w", err)
	}

	return nil
}

// Validate validates the module properties.
func (mod *Chromium) Validate() error {
	if mod.disabled {
		return nil
	}

	_, err := os.Stat(mod.args.binPath)
	if os.IsNotExist(err) {
		return fmt.Errorf("Chromium binary does not exist at %q; check the CHROMIUM_BIN_PATH environment variable: %w", mod.args.binPath, err)
	}

	_, err = os.Stat(mod.args.hyphenDataDirPath)
	if os.IsNotExist(err) {
		return fmt.Errorf("Chromium hyphenation data directory does not exist at %q; check the CHROMIUM_HYPHEN_DATA_DIR_PATH environment variable (it ships in the Gotenberg image): %w", mod.args.hyphenDataDirPath, err)
	}

	if mod.args.policies != nil {
		_, err = os.Stat(mod.args.certutilBinPath)
		if os.IsNotExist(err) {
			return fmt.Errorf("certutil binary does not exist at %q; check the CERTUTIL_BIN_PATH environment variable (it ships in the Gotenberg image): %w", mod.args.certutilBinPath, err)
		}
	}

	return nil
}

// Start does nothing if Chromium is disabled, or auto-start is not enabled.
// Otherwise, it starts a browser instance.
func (mod *Chromium) Start() error {
	if mod.disabled || !mod.autoStart {
		return nil
	}

	// No request bounds an auto-start: --chromium-start-timeout does.
	err := mod.supervisor.Launch(context.Background())
	if err != nil {
		return fmt.Errorf("launch supervisor: %w", err)
	}

	return nil
}

// Report describes the Chromium version, when it starts, and the module's
// concurrency.
func (mod *Chromium) Report() gotenberg.Report {
	if mod.disabled {
		return gotenberg.Report{Name: "Chromium", Fields: []gotenberg.ReportField{{Key: "start", Value: "disabled"}}}
	}

	version := mod.detectVersion()

	start := gotenberg.ReportField{Key: "start", Value: "on_demand", Text: "starts on demand"}
	if mod.autoStart {
		start = gotenberg.ReportField{Key: "start", Value: "auto", Text: "started"}
	}

	return gotenberg.Report{
		Name: "Chromium",
		Fields: []gotenberg.ReportField{
			{Key: "version", Value: version, Text: gotenberg.VersionNumber(version)},
			start,
			{Key: "max_concurrency", Value: mod.maxConcurrency, Text: fmt.Sprintf("max concurrency %d", mod.maxConcurrency)},
		},
	}
}

// Stop stops the current browser instance. [gotenberg.StopApps] calls it once
// the API no longer hands it work.
func (mod *Chromium) Stop(_ context.Context) error {
	if mod.disabled {
		return nil
	}

	err := mod.supervisor.Shutdown()
	if err == nil {
		return nil
	}

	return fmt.Errorf("stop Chromium: %w", err)
}

// Debug returns additional debug data.
func (mod *Chromium) Debug() map[string]any {
	return map[string]any{"version": mod.detectVersion()}
}

// detectVersion resolves the Chromium version once, preferring the value
// captured at image build time so it never spawns Chromium at runtime. It falls
// back to running chromium --version for local or non-Docker builds.
func (mod *Chromium) detectVersion() string {
	mod.versionOnce.Do(func() {
		if v, ok := gotenberg.BuildVersion("chromium"); ok {
			mod.version = v
			return
		}

		if mod.disabled {
			mod.version = "disabled"
			return
		}

		cmd := exec.Command(mod.args.binPath, "--version") //nolint:gosec
		cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}

		output, err := cmd.Output()
		if err != nil {
			mod.version = err.Error()
			return
		}

		mod.version = strings.TrimSpace(string(output))
	})

	return mod.version
}

// spanAttrs returns the client-span attributes for a Chromium invocation: the
// server address and the Chromium version, plus any extra attributes. The
// version rides on every conversion span so a trace records which Chromium
// rendered the document.
func (mod *Chromium) spanAttrs(extra ...attribute.KeyValue) []attribute.KeyValue {
	attrs := make([]attribute.KeyValue, 0, 2+len(extra))
	attrs = append(attrs, semconv.ServerAddress(mod.args.binPath))
	if v := mod.detectVersion(); v != "" {
		attrs = append(attrs, attribute.String("gotenberg.chromium.version", v))
	}

	return append(attrs, extra...)
}

// Checks adds a health check that verifies if Chromium is healthy, unless it
// is disabled.
func (mod *Chromium) Checks() ([]health.CheckerOption, error) {
	if mod.disabled {
		return nil, nil
	}

	return []health.CheckerOption{
		health.WithCheck(health.Check{
			Name: "chromium",
			Check: func(_ context.Context) error {
				if mod.supervisor.Healthy() {
					return nil
				}

				return errors.New("Chromium is unhealthy")
			},
		}),
	}, nil
}

// Ready blocks until Chromium is ready, or until ctx is done.
func (mod *Chromium) Ready(ctx context.Context) error {
	if mod.disabled || !mod.autoStart {
		return nil
	}

	ctx, cancel := context.WithTimeout(ctx, mod.args.wsUrlReadTimeout)
	defer cancel()

	ticker := time.NewTicker(time.Duration(100) * time.Millisecond)

	for {
		select {
		case <-ctx.Done():
			ticker.Stop()
			if errors.Is(ctx.Err(), context.DeadlineExceeded) {
				return &gotenberg.StartTimeoutError{Engine: "chromium", Limit: mod.args.wsUrlReadTimeout, Err: ctx.Err()}
			}
			return fmt.Errorf("wait for Chromium to be ready: %w", ctx.Err())
		case <-ticker.C:
			ok := mod.browser.Healthy(mod.logger)
			if ok {
				ticker.Stop()
				return nil
			}

			continue
		}
	}
}

// Chromium returns an [Api] for interacting with Chromium for converting HTML
// documents to PDF. It returns an error when Chromium is disabled.
func (mod *Chromium) Chromium() (Api, error) {
	if mod.disabled {
		return nil, fmt.Errorf("Chromium is disabled by %s or %s", gotenberg.FlagAndEnvVar("api-disable"), gotenberg.FlagAndEnvVar("chromium-disable-routes"))
	}

	return mod, nil
}

// Routes returns the HTTP routes.
func (mod *Chromium) Routes() ([]api.Route, error) {
	if mod.disabled {
		return nil, nil
	}

	return []api.Route{
		convertUrlRoute(mod, mod.processor),
		screenshotUrlRoute(mod),
		convertHtmlRoute(mod, mod.processor),
		screenshotHtmlRoute(mod),
		convertMarkdownRoute(mod, mod.processor),
		screenshotMarkdownRoute(mod),
	}, nil
}

// Pdf converts a URL to PDF.
func (mod *Chromium) Pdf(ctx context.Context, logger *slog.Logger, url, outputPath string, options PdfOptions) error {
	return mod.convert(ctx, logger, "chromium.pdf", url, outputPath, mod.pdfOutputSizeCounter, func(ctx context.Context, aggregate *networkAggregate) error {
		return mod.browser.pdf(ctx, logger, url, outputPath, options, aggregate)
	})
}

// Screenshot captures a screenshot from a URL.
func (mod *Chromium) Screenshot(ctx context.Context, logger *slog.Logger, url, outputPath string, options ScreenshotOptions) error {
	return mod.convert(ctx, logger, "chromium.screenshot", url, outputPath, mod.imageOutputSizeCounter, func(ctx context.Context, aggregate *networkAggregate) error {
		return mod.browser.screenshot(ctx, logger, url, outputPath, options, aggregate)
	})
}

// convert runs a browser task under the supervisor, within a client span named
// spanName. The supervisor records the run metrics; convert adds what only
// Chromium knows: the network aggregate and the output size.
func (mod *Chromium) convert(ctx context.Context, logger *slog.Logger, spanName, url, outputPath string, outputSize metric.Int64Histogram, task func(context.Context, *networkAggregate) error) error {
	// Read input attributes before Start rebinds ctx to the span context, which
	// would shadow the underlying [api.Context].
	inputAttrs := conversionInputAttrs(ctx, url)

	ctx, span := gotenberg.Tracer().Start(ctx, spanName,
		trace.WithSpanKind(trace.SpanKindClient),
		trace.WithAttributes(mod.spanAttrs()...),
	)
	defer span.End()

	span.SetAttributes(inputAttrs...)

	aggregate := newNetworkAggregate()
	err := mod.supervisor.Run(ctx, logger, func() error {
		return task(ctx, aggregate)
	})

	mod.recordNetwork(ctx, span, aggregate)

	if err == nil {
		recordOutputSize(ctx, span, outputSize, outputPath)
	}

	return gotenberg.SetSpanStatus(span, err, chromiumErrorType(err))
}

// recordOutputSize records the size of the file at outputPath.
func recordOutputSize(ctx context.Context, span trace.Span, outputSize metric.Int64Histogram, outputPath string) {
	info, err := os.Stat(outputPath)
	if err != nil {
		return
	}

	outputSize.Record(ctx, info.Size())
	span.SetAttributes(attribute.Int64("gotenberg.conversion.output.size", info.Size()))
}

// networkRequestOutcomeKey splits the gotenberg.chromium.network.requests
// counter between the requests that completed and those that failed.
const networkRequestOutcomeKey = attribute.Key("gotenberg.chromium.network.request.outcome")

// recordNetwork lifts per-conversion network aggregates onto the span and the
// network metrics. Counts are dimensioned by outcome and the response size
// feeds a histogram; both are recorded with the conversion context so the SDK
// attaches trace exemplars. The span attributes live in the namespace of the
// metrics, and the response size carries the name of the histogram it feeds.
// The heaviest resource URL is redacted before it lands on the span event.
func (mod *Chromium) recordNetwork(ctx context.Context, span trace.Span, aggregate *networkAggregate) {
	if aggregate == nil {
		return
	}

	stats := aggregate.snapshot()

	span.SetAttributes(
		attribute.Int64("gotenberg.chromium.network.request.count", stats.requestCount),
		attribute.Int64("gotenberg.chromium.network.request.failed.count", stats.failedCount),
		attribute.Int64("gotenberg.chromium.network.response.size", stats.bytesTotal),
		attribute.Int64("gotenberg.chromium.network.origin.count", stats.uniqueOrigins),
	)

	if stats.heaviestURL != "" {
		span.AddEvent("gotenberg.chromium.heaviest_resource", trace.WithAttributes(
			semconv.URLFull(gotenberg.RedactURL(stats.heaviestURL)),
			attribute.Int64("gotenberg.chromium.heaviest_resource.size", stats.heaviestBytes),
		))
	}

	if ok := stats.requestCount - stats.failedCount; ok > 0 {
		mod.networkRequestsCounter.Add(ctx, ok, metric.WithAttributes(networkRequestOutcomeKey.String("ok")))
	}
	if stats.failedCount > 0 {
		mod.networkRequestsCounter.Add(ctx, stats.failedCount, metric.WithAttributes(networkRequestOutcomeKey.String("failed")))
	}

	mod.networkBytesCounter.Record(ctx, stats.bytesTotal)
}

// conversionInputAttrs derives low-cardinality input attributes for a
// conversion span: the number of received files (when ctx is an [api.Context])
// and the size of the local HTML input (when url is a file:// URL). Remote URL
// conversions yield no html.size.
func conversionInputAttrs(ctx context.Context, url string) []attribute.KeyValue {
	var attrs []attribute.KeyValue

	if apiCtx, ok := ctx.(*api.Context); ok {
		attrs = append(attrs, attribute.Int("gotenberg.conversion.input.file.count", apiCtx.FileCount()))
	}

	if after, ok := strings.CutPrefix(url, "file://"); ok {
		if info, err := os.Stat(after); err == nil {
			attrs = append(attrs, attribute.Int64("gotenberg.conversion.input.html.size", info.Size()))
		}
	}

	return attrs
}

// chromiumErrorType maps a conversion error to its bounded error.type value,
// shared by the conversion span and the gotenberg.chromium.* run metrics.
// Generic failures, a deadline or a cancellation among them, fall back to
// [gotenberg.ClassifyError].
func chromiumErrorType(err error) string {
	var cookieRefused *cookieRefusedError
	var headerRefused *headerRefusedError
	var fieldRefused *fieldRefusedError
	var missingFonts *missingFontsError
	var templateCrash *templateCrashError

	switch {
	case errors.As(err, &cookieRefused),
		errors.As(err, &headerRefused),
		errors.As(err, &fieldRefused),
		errors.As(err, &missingFonts),
		errors.As(err, &templateCrash):
		return gotenberg.ErrorTypeInvalidInput
	case errors.Is(err, ErrWaitTimeout):
		return gotenberg.ErrorTypeTimeout
	case errors.Is(err, ErrInvalidHttpStatusCode),
		errors.Is(err, ErrInvalidResourceHttpStatusCode),
		errors.Is(err, ErrLoadingFailed),
		errors.Is(err, ErrResourceLoadingFailed),
		errors.Is(err, ErrConsoleExceptions),
		errors.Is(err, ErrConsoleMessages),
		errors.Is(err, ErrInvalidEvaluationExpression),
		errors.Is(err, ErrInvalidSelectorQuery),
		errors.Is(err, ErrScreenshotSelectorNotFound),
		errors.Is(err, ErrOmitBackgroundWithoutPrintBackground),
		errors.Is(err, errMainPageDownload),
		errors.Is(err, ErrPrintingFailed),
		errors.Is(err, ErrScreenshotFailed),
		errors.Is(err, ErrInvalidPrinterSettings),
		errors.Is(err, ErrPageRangesSyntaxError),
		errors.Is(err, ErrPageRangesExceedsPageCount):
		return gotenberg.ErrorTypeInvalidInput
	case errors.Is(err, ErrChromiumMemoryLimitExceeded),
		errors.Is(err, ErrContainerOutOfMemory):
		return "chromium_memory_limit"
	case errors.Is(err, ErrChromiumCrashed),
		errors.Is(err, gotenberg.ErrMaximumQueueSizeExceeded),
		errors.Is(err, gotenberg.ErrProcessAlreadyRestarting):
		return "chromium_unavailable"
	default:
		return gotenberg.ClassifyError(err)
	}
}

// Interface guards.
var (
	_ gotenberg.Module      = (*Chromium)(nil)
	_ gotenberg.Provisioner = (*Chromium)(nil)
	_ gotenberg.Validator   = (*Chromium)(nil)
	_ gotenberg.App         = (*Chromium)(nil)
	_ gotenberg.Debuggable  = (*Chromium)(nil)
	_ gotenberg.Reporter    = (*Chromium)(nil)
	_ api.HealthChecker     = (*Chromium)(nil)
	_ api.Router            = (*Chromium)(nil)
	_ Api                   = (*Chromium)(nil)
	_ Provider              = (*Chromium)(nil)
)
