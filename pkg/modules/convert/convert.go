package convert

import (
	"fmt"
	"math"
	"runtime"

	"github.com/gotenberg/litho/pkg/models"
	litho "github.com/gotenberg/litho/pkg/pdf"
	flag "github.com/spf13/pflag"

	"github.com/gotenberg/gotenberg/v9/pkg/gotenberg"
	"github.com/gotenberg/gotenberg/v9/pkg/modules/api"
	"github.com/gotenberg/gotenberg/v9/pkg/modules/pdf"
)

func init() {
	gotenberg.MustRegisterModule(new(Convert))
}

const (
	maxConcurrencyFlag = "convert-max-concurrency"
	maxQueueSizeFlag   = "convert-max-queue-size"
	maxMemoryFlag      = "convert-max-memory"

	// largestMemory is the most memory litho lets one conversion hold.
	largestMemory = min(64<<30, math.MaxInt)

	// leastMemory is the least memory a conversion may have: under it, none
	// ends.
	leastMemory = 1 << 20

	// minInputBytes is the least source a conversion reads, whatever its
	// memory: litho's own default.
	minInputBytes = 16 << 20

	// scalingMemory is the memory past which every other limit of a conversion
	// grows with the memory it may take, up to the most litho allows.
	scalingMemory = 1 << 30
	mostPages     = 100_000
	mostOutput    = 10_000_000_000
	mostDepth     = 4096

	// memoryPerConversion is the memory the automatic concurrency counts for
	// one conversion when the conversions share none.
	memoryPerConversion = 512 << 20
)

// outboundModules are the modules whose outbound filters hold for the
// /forms/convert routes too.
var outboundModules = []string{"chromium", "libreoffice"}

// Convert converts documents, HTML and Markdown to PDF with litho. It exposes
// the /forms/convert routes.
type Convert struct {
	converter      *converter
	processor      *pdf.Processor
	maxConcurrency int64
	disabled       bool
}

// Descriptor returns the module's descriptor.
func (mod *Convert) Descriptor() gotenberg.ModuleDescriptor {
	return gotenberg.ModuleDescriptor{
		ID: "convert",
		FlagSet: func() *flag.FlagSet {
			fs := flag.NewFlagSet("convert", flag.ExitOnError)
			gotenberg.AddLimitFlag(fs, maxConcurrencyFlag, gotenberg.LimitFlag{Unit: gotenberg.CountLimit, Default: "auto", AllowAuto: true, Min: 1}, "Most documents the /forms/convert routes convert at once, all requests together. auto takes one per CPU, at least 2; when "+gotenberg.FlagAndEnvVar("shared-max-memory")+" is none, also at most one per 512MiB of memory of the container")
			gotenberg.AddLimitFlag(fs, maxQueueSizeFlag, gotenberg.LimitFlag{Unit: gotenberg.CountLimit, Default: "none", AllowNone: true}, "Most documents the /forms/convert routes hold, the ones being converted included. Past it: 429. none sets no limit")
			gotenberg.AddLimitFlag(fs, maxMemoryFlag, gotenberg.LimitFlag{Unit: gotenberg.SizeLimit, Default: "1GiB", Min: leastMemory, Max: largestMemory}, "Most memory one document of the /forms/convert routes may take while it is converted. Past it: 422. Above 1GiB, the most pages, the source, the PDF and the nesting of a document grow with it. Give a size such as 448MiB or 2GiB")

			return fs
		}(),
		New: func() gotenberg.Module { return new(Convert) },
	}
}

// Provision sets the module properties.
func (mod *Convert) Provision(ctx *gotenberg.Context) error {
	flags := ctx.ParsedFlags()

	mod.disabled = flags.Disabled(gotenberg.FeatureConvert)
	if mod.disabled {
		return nil
	}

	provider, err := ctx.Module(new(pdf.Provider))
	if err != nil {
		return fmt.Errorf("get PDF provider: %w", err)
	}
	mod.processor = provider.(pdf.Provider).Processor()

	// A page names what these routes load, as it does for Chromium's and
	// LibreOffice's: the filters set for these hold here too.
	outbound, err := gotenberg.NewOutboundPolicy(&flags, "convert", outboundModules...)
	if err != nil {
		return fmt.Errorf("create outbound policy: %w", err)
	}

	sharedMemory := mod.processor.SharedMemory()

	concurrency := flags.MustLimit(maxConcurrencyFlag)
	mod.maxConcurrency = concurrency.Value
	if concurrency.Auto {
		mod.maxConcurrency = autoMaxConcurrency(sharedMemory > 0)
	}

	queue, err := gotenberg.NewQueue("convert", gotenberg.QueueOptions{
		MaxSize:        flags.MustLimit(maxQueueSizeFlag).Value,
		MaxConcurrency: mod.maxConcurrency,
		ErrorType:      errorType,
	})
	if err != nil {
		return fmt.Errorf("create queue: %w", err)
	}

	mod.converter = newConverter(queue, mod.processor, outbound, flags.MustLimit(maxMemoryFlag))
	mod.converter.libreOffice = flags.Lookup("libreoffice-outbound-deny") != nil && !flags.Disabled(gotenberg.FeatureLibreOffice)

	return nil
}

// newConverter returns the converter whose documents each take memory at most,
// or what all requests share when it is less.
func newConverter(queue *gotenberg.Queue, processor *pdf.Processor, outbound gotenberg.OutboundPolicy, memory gotenberg.Limit) *converter {
	defaults := litho.DefaultLimits()
	perDocument := memory.Value
	if shared := processor.SharedMemory(); shared > 0 {
		perDocument = min(perDocument, shared)
	}

	return &converter{
		queue:       queue,
		processor:   processor,
		outbound:    outbound,
		memory:      memory,
		imagePixels: processor.ImagePixelLimit(),
		limits: models.Limits{
			MaxImagePixels:        processor.ImagePixelLimit().Value,
			MaxConvertMemoryBytes: perDocument,
			MaxConvertInputBytes:  max(minInputBytes, memory.Value/64),
			MaxConvertPages:       int(scaled(int64(defaults.MaxConvertPages), mostPages, memory.Value)),
			MaxConvertOutputBytes: scaled(defaults.MaxConvertOutputBytes, mostOutput, memory.Value),
			MaxConvertDepth:       int(scaled(int64(defaults.MaxConvertDepth), mostDepth, memory.Value)),
		},
	}
}

// scaled returns the limit of a conversion that may take memory: value up to
// [scalingMemory], then more in proportion, to most.
func scaled(value, most, memory int64) int64 {
	if memory <= scalingMemory {
		return value
	}

	return int64(min(float64(value)*(float64(memory)/scalingMemory), float64(most)))
}

// autoMaxConcurrency returns how many documents convert at once when
// --convert-max-concurrency (env CONVERT_MAX_CONCURRENCY) is auto: one per
// CPU, and at least two, so that a long conversion does not hold up the short
// ones. They wait for their memory when they share it. Otherwise the memory of
// the container bounds how many there are.
func autoMaxConcurrency(sharesMemory bool) int64 {
	concurrency := int64(max(runtime.GOMAXPROCS(0), 2))
	if sharesMemory {
		return concurrency
	}

	memory, ok := gotenberg.ContainerMemoryMax()
	if !ok {
		return concurrency
	}

	return max(min(concurrency, int64(min(memory/memoryPerConversion, math.MaxInt32))), 1) //nolint:gosec // bounded.
}

// Validate validates the module properties.
func (mod *Convert) Validate() error {
	if mod.disabled {
		return nil
	}

	err := litho.ValidateLimits(mod.converter.limits)
	if err != nil {
		return fmt.Errorf("invalid conversion limits; check %s: %w", gotenberg.FlagAndEnvVar(maxMemoryFlag), err)
	}

	return nil
}

// Report describes the module's concurrency.
func (mod *Convert) Report() gotenberg.Report {
	if mod.disabled {
		return gotenberg.Report{Name: "Convert", Fields: []gotenberg.ReportField{{Key: "routes", Value: "disabled"}}}
	}

	// What all requests share may hold a document to less than its limit.
	perDocument := mod.converter.memory.String()
	if limit := mod.converter.limits.MaxConvertMemoryBytes; limit < mod.converter.memory.Value {
		perDocument = gotenberg.FormatMemory(uint64(limit)) //nolint:gosec // never negative.
	}

	return gotenberg.Report{
		Name: "Convert",
		Fields: []gotenberg.ReportField{
			{Key: "max_concurrency", Value: mod.maxConcurrency, Text: fmt.Sprintf("max concurrency %d", mod.maxConcurrency)},
			{Key: "max_memory", Value: perDocument, Text: "up to " + perDocument + " a document"},
		},
	}
}

// Routes returns the HTTP routes.
func (mod *Convert) Routes() ([]api.Route, error) {
	if mod.disabled {
		return nil, nil
	}

	return []api.Route{
		documentsRoute(mod.converter, mod.processor),
		htmlRoute(mod.converter, mod.processor),
		markdownRoute(mod.converter, mod.processor),
	}, nil
}

// Interface guards.
var (
	_ gotenberg.Module      = (*Convert)(nil)
	_ gotenberg.Provisioner = (*Convert)(nil)
	_ gotenberg.Validator   = (*Convert)(nil)
	_ gotenberg.Reporter    = (*Convert)(nil)
	_ api.Router            = (*Convert)(nil)
)
