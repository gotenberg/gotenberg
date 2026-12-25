package libreoffice

import (
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"slices"
	"strings"

	"github.com/labstack/echo/v5"

	"github.com/gotenberg/gotenberg/v9/pkg/modules/api"
	libreofficeapi "github.com/gotenberg/gotenberg/v9/pkg/modules/libreoffice/api"
	"github.com/gotenberg/gotenberg/v9/pkg/modules/pdf"
)

// unattributableFailureMessage is returned when LibreOffice fails and no
// client-supplied input is implicated. Its only format verb is the original
// filename.
const unattributableFailureMessage = "LibreOffice failed to convert the document '%s'. This is usually a resource issue: increase the container's memory and CPU, or reduce the document's size. The request is valid and may be retried."

// convertRoute returns an [api.Route] which can convert LibreOffice documents
// to PDF. When the stages extract the text as Markdown, LibreOffice exports a
// tagged PDF whatever nativeTaggedPdf says. With outputFormat, it saves them as
// Office documents instead, which no stage processes.
func convertRoute(libreOffice libreofficeapi.Converter, processor *pdf.Processor, defaults libreofficeapi.Options) api.Route {
	return api.Route{
		Method:      http.MethodPost,
		Path:        "/forms/libreoffice/convert",
		IsMultipart: true,
		Handler: func(c *echo.Context) error {
			ctx := c.Get("context").(*api.Context)
			form := ctx.FormData()
			stages, files, err := processor.FormDataStages(form)
			if err != nil {
				return err
			}

			var inputPaths []string
			options := defaults

			// Updating the indexes rewrites them with the page numbers of
			// LibreOffice's layout: right for a PDF, but an Office document
			// keeps its own unless the client asks.
			form.Custom("outputFormat", into(&options.OutputFormat, parseOutputFormat))
			if !options.ExportsPdf() {
				options.UpdateIndexes = false
			}

			// A paper size sets the width and height, which paperWidth and
			// paperHeight then override one at a time. Without any, each
			// document keeps its own page size.
			form.PaperSize("paperSize", &options.PaperWidth, &options.PaperHeight)

			err = form.
				MandatoryPaths(libreOffice.Extensions(), &inputPaths).
				String("password", &options.Password).
				Custom("locale", into(&options.Locale, parseLocale)).
				Bool("landscape", &options.Landscape).
				Inches("paperWidth", &options.PaperWidth).
				Inches("paperHeight", &options.PaperHeight).
				String("nativePages", &options.PageRanges).
				Bool("updateIndexes", &options.UpdateIndexes).
				Bool("exportFormFields", &options.ExportFormFields).
				Bool("allowDuplicateFieldNames", &options.AllowDuplicateFieldNames).
				Bool("nativeBookmarks", &options.ExportBookmarks).
				Bool("exportBookmarksToPdfDestination", &options.ExportBookmarksToPdfDestination).
				Bool("exportPlaceholders", &options.ExportPlaceholders).
				Bool("exportNotes", &options.ExportNotes).
				Bool("exportNotesPages", &options.ExportNotesPages).
				Bool("exportOnlyNotesPages", &options.ExportOnlyNotesPages).
				Bool("exportNotesInMargin", &options.ExportNotesInMargin).
				Bool("showTrackedChanges", &options.ShowTrackedChanges).
				Bool("failOnMissingFonts", &options.FailOnMissingFonts).
				Bool("convertOooTargetToPdfTarget", &options.ConvertOooTargetToPdfTarget).
				Bool("exportLinksRelativeFsys", &options.ExportLinksRelativeFsys).
				Bool("exportHiddenSlides", &options.ExportHiddenSlides).
				Bool("skipEmptyPages", &options.SkipEmptyPages).
				Bool("addOriginalDocumentAsStream", &options.AddOriginalDocumentAsStream).
				Bool("singlePage", &options.SinglePageSheets).
				Bool("nativeTaggedPdf", &options.GenerateTaggedPdf).
				Custom("initialView", into(&options.InitialView, initialViews.parse)).
				Int("initialPage", &options.InitialPage, api.Min(1)).
				Custom("magnification", into(&options.Magnification, magnifications.parse)).
				Int("zoom", &options.Zoom, api.Min(1)).
				Custom("pageLayout", into(&options.PageLayout, pageLayouts.parse)).
				Bool("resizeWindowToInitialPage", &options.ResizeWindowToInitialPage).
				Bool("centerWindow", &options.CenterWindow).
				Bool("openInFullScreenMode", &options.OpenInFullScreenMode).
				Bool("displayPDFDocumentTitle", &options.DisplayPDFDocumentTitle).
				Bool("hideViewerMenubar", &options.HideViewerMenubar).
				Bool("hideViewerToolbar", &options.HideViewerToolbar).
				Bool("hideViewerWindowControls", &options.HideViewerWindowControls).
				Bool("useTransitionEffects", &options.UseTransitionEffects).
				Int("openBookmarkLevels", &options.OpenBookmarkLevels, func(value int) error {
					if value != -1 && (value < 1 || value > 10) {
						return errors.New("want -1, or 1 to 10")
					}
					return nil
				}).
				Bool("nativeLosslessImageCompression", &options.LosslessImageCompression).
				Int("nativeQuality", &options.Quality, api.Min(1), api.Max(100)).
				Bool("nativeReduceImageResolution", &options.ReduceImageResolution).
				Int("nativeMaxImageResolution", &options.MaxImageResolution, api.OneOf(75, 150, 300, 600, 1200)).
				Int("downscaleImagesTo", &options.DownscaleImagesTo, api.Min(0)).
				Int("pagesPerExport", &options.PagesPerExport, api.Min(0)).
				String("nativeWatermarkText", &options.NativeWatermarkText).
				Custom("nativeWatermarkColor", into(&options.NativeWatermarkColor, parseColor)).
				Int("nativeWatermarkFontSize", &options.NativeWatermarkFontHeight, api.Min(0)).
				Custom("nativeWatermarkRotation", intoPointer(&options.NativeWatermarkRotateAngle, parseRotation)).
				String("nativeWatermarkFont", &options.NativeWatermarkFontName).
				String("nativeTiledWatermarkText", &options.NativeTiledWatermarkText).
				String("nativePdfa", &options.PdfFormats.PdfA).
				Custom("nativePdfua", func(value string) error {
					switch value {
					case "":
					case pdfuaProfile:
						options.PdfFormats.PdfUa = true
					default:
						return fmt.Errorf("want %s; for PDF/UA-2, add a remediate stage", pdfuaProfile)
					}

					return nil
				}).
				RejectUnknown(formFieldHint(form)).
				Validate()
			if err != nil {
				return fmt.Errorf("validate form data: %w", err)
			}

			if sent := sentPdfOnlyFields(form); !options.ExportsPdf() && len(sent) > 0 {
				return api.NewSentinelHttpError(
					http.StatusBadRequest,
					fmt.Sprintf("Invalid form data: form field 'outputFormat' %s cannot be combined with %s, which only a PDF supports; remove them, or set 'outputFormat' to pdf", options.OutputFormat, strings.Join(sent, ", ")),
				)
			}

			if (options.PaperWidth == 0) != (options.PaperHeight == 0) {
				return api.NewSentinelHttpError(
					http.StatusBadRequest,
					"Invalid form data: set 'paperSize', or both 'paperWidth' and 'paperHeight'",
				)
			}

			// LibreOffice draws the tiled watermark only when the plain
			// watermark text is empty, so it would silently drop one of them.
			if options.NativeWatermarkText != "" && options.NativeTiledWatermarkText != "" {
				return api.NewSentinelHttpError(
					http.StatusBadRequest,
					"Invalid form data: set 'nativeWatermarkText' or 'nativeTiledWatermarkText', not both",
				)
			}

			// A file a stage reads, such as a stamp image, is not a document to
			// convert, although LibreOffice may read its format.
			referenced := slices.Collect(maps.Values(files))
			inputPaths = slices.DeleteFunc(inputPaths, func(path string) bool {
				return slices.Contains(referenced, path)
			})
			if len(inputPaths) == 0 {
				return api.NewSentinelHttpError(
					http.StatusBadRequest,
					"Invalid form data: no document to convert; every uploaded file is read by a stage",
				)
			}

			err = options.PdfFormats.Validate()
			if err != nil {
				return api.WrapError(
					fmt.Errorf("validate PDF formats: %w", err),
					api.NewSentinelHttpError(
						http.StatusBadRequest,
						fmt.Sprintf("Invalid form data: form field 'nativePdfa' is invalid (got '%s', want PDF/A-1b, PDF/A-2b, PDF/A-3b or PDF/A-4).", options.PdfFormats.PdfA),
					),
				)
			}

			// LibreOffice exports PDF/A-4 with PDF/UA as a PDF/UA-2 file
			// that fails PDF/UA-2, while a remediate stage writes one that
			// conforms to both.
			if options.PdfFormats.PdfA == libreofficeapi.PdfA4 && options.PdfFormats.PdfUa {
				return api.NewSentinelHttpError(
					http.StatusBadRequest,
					`Invalid form data: form field 'nativePdfa' PDF/A-4 cannot be combined with 'nativePdfua': LibreOffice then claims PDF/UA-2 without meeting it; remove both and add {"op":"remediate","profile":["PDF/A-4","PDF/UA-2"]} to 'stages'`,
				)
			}

			// Markdown reads its headings, lists and tables from the structure
			// tree, which LibreOffice writes into a tagged PDF only: without
			// it, Markdown has the layout alone to read.
			if stages.ExtractsMarkdown() && !options.GenerateTaggedPdf {
				ctx.Log().DebugContext(ctx, "Markdown extraction requested, enabling tagged PDF because Markdown reads the structure tree")
				options.GenerateTaggedPdf = true
			}

			outputPaths := make([]string, len(inputPaths))
			for i, inputPath := range inputPaths {
				filename := ctx.OriginalFilename(inputPath)

				// document.docx -> document.docx.pdf, which names the output,
				// or the archive entry, and the parts of a split.
				outputPaths[i] = ctx.GeneratePathFromFilename(filename + "." + options.OutputFormat)

				// The filename tells which document a warning, such as one
				// about missing fonts, is about.
				err = libreOffice.Pdf(ctx, ctx.Log().With(slog.String("filename", filename)), inputPath, outputPaths[i], options)
				if err != nil {
					// Blame the client only when one of its inputs is actually
					// implicated, since the server is the only remaining
					// explanation otherwise. A password failure aborts on
					// import, before the export filter applies any page range.
					// See https://github.com/gotenberg/gotenberg/issues/1588.
					var sentinel api.SentinelHttpError
					var missingFonts *libreofficeapi.MissingFontsError
					var memoryLimit *libreofficeapi.MemoryLimitError
					switch {
					case errors.Is(err, libreofficeapi.ErrInvalidPassword):
						sentinel = api.NewSentinelHttpError(http.StatusBadRequest, fmt.Sprintf("The password for the document '%s' is incorrect. Check the 'password' form field.", filename))
					case errors.Is(err, libreofficeapi.ErrLoadFailed) && options.Password == "" && libreofficeapi.DetectPasswordProtection(inputPath) == libreofficeapi.PasswordProtectionRequired:
						sentinel = api.NewSentinelHttpError(http.StatusBadRequest, fmt.Sprintf("The document '%s' is password-protected. Provide its password in the 'password' form field.", filename))
					case errors.Is(err, libreofficeapi.ErrLoadFailed):
						sentinel = api.NewSentinelHttpError(http.StatusBadRequest, fmt.Sprintf("LibreOffice could not read the document '%s'. Ensure the file is not corrupted and that its extension matches its actual format.", filename))
					case errors.Is(err, libreofficeapi.ErrSaveFailed) && options.PageRanges != "":
						sentinel = api.NewSentinelHttpError(http.StatusBadRequest, fmt.Sprintf("LibreOffice could not apply the pages '%s' to the document '%s'. Check the 'nativePages' form field; valid values look like '1-4', '2' or '1,3,5-7'.", options.PageRanges, filename))
					case errors.Is(err, libreofficeapi.ErrSaveFailed) && !options.ExportsPdf():
						sentinel = api.NewSentinelHttpError(http.StatusBadRequest, fmt.Sprintf("LibreOffice could not save the document '%s' as %s. Check the 'outputFormat' form field: xlsx takes a spreadsheet, docx a text document and pptx a presentation.", filename, options.OutputFormat))
					case errors.As(err, &missingFonts):
						sentinel = api.NewSentinelHttpError(http.StatusConflict, fmt.Sprintf("The document '%s' uses fonts that are not installed: %s. Install them on the server, or remove the 'failOnMissingFonts' form field to convert with replacement fonts.", filename, strings.Join(missingFonts.Fonts, ", ")))
					case errors.Is(err, libreofficeapi.ErrMemoryLimitExceeded):
						// The same document runs out again: a 4xx tells the
						// client not to retry it as is.
						found := ""
						if errors.As(err, &memoryLimit) {
							found = ": " + memoryLimit.Detail
						}

						sentinel = api.NewSentinelHttpError(http.StatusUnprocessableEntity, fmt.Sprintf("LibreOffice ran out of memory converting the document '%s'%s. Convert fewer pages at a time with 'nativePages', reduce the document's pictures, or give the server more memory: the container's memory limit, or --libreoffice-max-memory (env LIBREOFFICE_MAX_MEMORY).", filename, found))
					case errors.Is(err, libreofficeapi.ErrSaveFailed), errors.Is(err, libreofficeapi.ErrCrashed):
						sentinel = api.NewSentinelHttpError(http.StatusInternalServerError, fmt.Sprintf(unattributableFailureMessage, filename))
					default:
						return fmt.Errorf("convert to PDF: %w", err)
					}

					return api.WrapError(fmt.Errorf("convert to PDF: %w", err), sentinel)
				}
			}

			if options.ExportsPdf() {
				outputPaths, err = processor.Run(ctx, stages, outputPaths, files)
				if err != nil {
					return fmt.Errorf("run stages: %w", err)
				}
			}

			err = ctx.AddOutputPaths(outputPaths...)
			if err != nil {
				return fmt.Errorf("add output paths: %w", err)
			}

			return nil
		},
	}
}
