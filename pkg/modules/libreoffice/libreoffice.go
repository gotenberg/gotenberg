package libreoffice

import (
	"fmt"

	flag "github.com/spf13/pflag"

	"github.com/gotenberg/gotenberg/v9/pkg/gotenberg"
	"github.com/gotenberg/gotenberg/v9/pkg/modules/api"
	libreofficeapi "github.com/gotenberg/gotenberg/v9/pkg/modules/libreoffice/api"
	"github.com/gotenberg/gotenberg/v9/pkg/modules/pdf"
)

func init() {
	gotenberg.MustRegisterModule(new(LibreOffice))
}

// LibreOffice is a module that provides a route for converting documents to
// PDF with LibreOffice.
type LibreOffice struct {
	api       libreofficeapi.Converter
	processor *pdf.Processor
	disabled  bool
	defaults  libreofficeapi.Options
}

// Descriptor returns a [LibreOffice]'s module descriptor.
func (mod *LibreOffice) Descriptor() gotenberg.ModuleDescriptor {
	return gotenberg.ModuleDescriptor{
		ID: "libreoffice",
		FlagSet: func() *flag.FlagSet {
			fs := flag.NewFlagSet("libreoffice", flag.ExitOnError)
			fs.Bool("libreoffice-disable-routes", false, "Disable the routes")
			gotenberg.DeprecateDisableFlag(fs, gotenberg.FeatureLibreOffice)
			fs.Int("libreoffice-downscale-images-to", 0, "Set the default of the downscaleImagesTo form field: the JPEG and PNG pictures of an OOXML or ODF document shrink to that many pixels on their longest side before LibreOffice reads them, which bounds the memory a conversion needs. 0 keeps them as they are")
			fs.Int("libreoffice-pages-per-export", 0, "Set the default of the pagesPerExport form field: a document of more pages exports in parts of that many pages, each from a fresh load, merged into one PDF, which bounds the memory LibreOffice holds for pictures to one part. A document whose pictures fit --libreoffice-max-memory, or else half of the container's memory, exports in one part. 0 exports in one part")

			return fs
		}(),
		New: func() gotenberg.Module { return new(LibreOffice) },
	}
}

// Provision sets the module properties.
func (mod *LibreOffice) Provision(ctx *gotenberg.Context) error {
	flags := ctx.ParsedFlags()

	// A disabled LibreOffice gives no converter, and has no route to hand it.
	mod.disabled = flags.Disabled(gotenberg.FeatureLibreOffice)
	if mod.disabled {
		return nil
	}

	mod.defaults = libreofficeapi.DefaultOptions()
	mod.defaults.DownscaleImagesTo = flags.MustInt("libreoffice-downscale-images-to")
	mod.defaults.PagesPerExport = flags.MustInt("libreoffice-pages-per-export")

	provider, err := ctx.Module(new(libreofficeapi.Provider))
	if err != nil {
		return fmt.Errorf("get LibreOffice converter provider: %w", err)
	}

	libreOfficeApi, err := provider.(libreofficeapi.Provider).LibreOffice()
	if err != nil {
		return fmt.Errorf("get LibreOffice converter: %w", err)
	}

	mod.api = libreOfficeApi

	provider, err = ctx.Module(new(pdf.Provider))
	if err != nil {
		return fmt.Errorf("get PDF provider: %w", err)
	}

	mod.processor = provider.(pdf.Provider).Processor()

	return nil
}

// Validate checks the module properties.
func (mod *LibreOffice) Validate() error {
	if mod.defaults.DownscaleImagesTo < 0 {
		return fmt.Errorf("the pixels pictures downscale to must be 0 or more, got %d; set --libreoffice-downscale-images-to (env LIBREOFFICE_DOWNSCALE_IMAGES_TO)", mod.defaults.DownscaleImagesTo)
	}

	if mod.defaults.PagesPerExport < 0 {
		return fmt.Errorf("the pages per export must be 0 or more, got %d; set --libreoffice-pages-per-export (env LIBREOFFICE_PAGES_PER_EXPORT)", mod.defaults.PagesPerExport)
	}

	return nil
}

// Routes returns the HTTP routes.
func (mod *LibreOffice) Routes() ([]api.Route, error) {
	if mod.disabled {
		return nil, nil
	}

	return []api.Route{
		convertRoute(mod.api, mod.processor, mod.defaults),
	}, nil
}

// Interface guards.
var (
	_ gotenberg.Module      = (*LibreOffice)(nil)
	_ gotenberg.Provisioner = (*LibreOffice)(nil)
	_ gotenberg.Validator   = (*LibreOffice)(nil)
	_ api.Router            = (*LibreOffice)(nil)
)
