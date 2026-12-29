package convert

import (
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"slices"
	"strings"

	"github.com/gotenberg/litho/pkg/models"
	litho "github.com/gotenberg/litho/pkg/pdf"
	"github.com/labstack/echo/v5"

	"github.com/gotenberg/gotenberg/v9/pkg/modules/api"
	"github.com/gotenberg/gotenberg/v9/pkg/modules/pdf"
)

const (
	indexFilename     = "index.html"
	markdownExtension = ".md"
)

// documentsRoute returns the [api.Route] that converts Office, OpenDocument,
// CSV, text and picture files to PDF.
func documentsRoute(c *converter, processor *pdf.Processor) api.Route {
	return api.Route{
		Method:      http.MethodPost,
		Path:        "/forms/convert",
		IsMultipart: true,
		Handler: func(ec *echo.Context) error {
			ctx := ec.Get("context").(*api.Context)
			form := ctx.FormData()
			stages, files, err := processor.FormDataStages(form)
			if err != nil {
				return err
			}

			options := &documentOptions{base: c.base(ctx)}
			options.bind(form)

			var paths []string
			err = form.
				Paths(extensions(), &paths).
				RejectUnknown(documentsHint(form)).
				Validate()
			if err != nil {
				return fmt.Errorf("validate form data: %w", err)
			}

			// A file a stage reads, such as a stamp image, is not a document
			// to convert.
			read := slices.Collect(maps.Values(files))
			paths = slices.DeleteFunc(paths, func(path string) bool { return slices.Contains(read, path) })

			err = checkDocuments(form.Files(), read, c.libreOffice)
			if err != nil {
				return err
			}

			if len(paths) == 0 {
				return badRequest(fmt.Sprintf("Invalid form data: no document to convert; this route reads %s", api.OrList(extensions())))
			}

			var all kinds
			for _, path := range paths {
				all |= formats[extension(ctx.OriginalFilename(path))].kind
			}
			err = options.validateFor(all, form.Sent)
			if err != nil {
				return err
			}

			outputPaths := make([]string, len(paths))
			for i, path := range paths {
				filename := ctx.OriginalFilename(path)
				format := formats[extension(filename)]
				document := *options
				document.filename = filename

				// document.docx -> document.docx.pdf, which names the output,
				// or the archive entry, and the parts of a split.
				outputPaths[i] = ctx.GeneratePathFromFilename(filename + ".pdf")

				err = c.convert(ctx, source{
					filename: filename,
					format:   format.name,
					path:     path,
					from:     func(src io.Reader) *litho.Conversion { return format.from(src, &document) },
				}, outputPaths[i], &options.commonOptions)
				if errors.Is(err, litho.ErrConvertMarginsTooLarge) {
					return api.WrapError(
						fmt.Errorf("convert to PDF: %w", err),
						api.NewSentinelHttpError(http.StatusBadRequest, options.sentMargins.tooLarge(filename)),
					)
				}
				if options.emailAttachments == models.EmailAttachmentsMerged && format.kind == email && pastMergeLimit(err) {
					return fmt.Errorf("convert to PDF: %w", c.mergedTooLarge(err, filename))
				}
				if err != nil {
					return fmt.Errorf("convert to PDF: %w", c.handleError(err, filename, &options.commonOptions, options.password, ""))
				}
			}

			return finish(ctx, processor, stages, outputPaths, files, options.failOnLimitReached)
		},
	}
}

// checkDocuments returns a 400 error for an uploaded file the /forms/convert
// route does not read, naming the route that does, or the formats this one
// reads when none does. read holds the paths of the files the stages read.
// libreOffice tells whether the LibreOffice route is there.
func checkDocuments(uploaded map[string]string, read []string, libreOffice bool) error {
	for _, filename := range slices.Sorted(maps.Keys(uploaded)) {
		_, known := formats[extension(filename)]
		if known || slices.Contains(read, uploaded[filename]) {
			continue
		}

		fix := "it reads " + strings.Join(extensions(), ", ")
		if libreOffice {
			fix = "send it to /forms/libreoffice/convert, which reads more formats"
		}
		switch extension(filename) {
		case ".html", ".htm":
			fix = "send it to /forms/convert/html, as index.html"
		case markdownExtension:
			fix = "send it to /forms/convert/markdown"
		case ".pdf":
			fix = "it is a PDF already: send it to /forms/pdf/pipe, or name it in a stage"
		}

		return badRequest(fmt.Sprintf("Invalid form data: this route does not read '%s'; %s", filename, fix))
	}

	return nil
}

// htmlRoute returns the [api.Route] that converts an HTML page to PDF.
func htmlRoute(c *converter, processor *pdf.Processor) api.Route {
	return api.Route{
		Method:      http.MethodPost,
		Path:        "/forms/convert/html",
		IsMultipart: true,
		Handler: func(ec *echo.Context) error {
			ctx := ec.Get("context").(*api.Context)
			form := ctx.FormData()
			stages, files, err := processor.FormDataStages(form)
			if err != nil {
				return err
			}

			options := new(pageOptions)
			options.bind(form)

			var path string
			err = form.
				MandatoryPath(indexFilename, &path).
				RejectUnknown(pageHint(form, "/forms/chromium/convert/html")).
				Validate()
			if err != nil {
				return fmt.Errorf("validate form data: %w", err)
			}

			err = options.validate()
			if err != nil {
				return err
			}

			page, _, err := c.pageOptions(ctx, form, options)
			if err != nil {
				return err
			}

			outputPath := pageOutputPath(ctx)
			err = c.convert(ctx, source{
				filename: indexFilename,
				format:   "html",
				path:     path,
				from:     func(src io.Reader) *litho.Conversion { return litho.FromHTML(src, page...) },
			}, outputPath, &options.commonOptions)
			if err != nil {
				return fmt.Errorf("convert to PDF: %w", c.handleError(err, indexFilename, &options.commonOptions, "", ""))
			}

			return finish(ctx, processor, stages, []string{outputPath}, files, options.failOnLimitReached)
		},
	}
}

// markdownRoute returns the [api.Route] that converts Markdown files to PDF:
// one alone, or the ones an index.html places.
func markdownRoute(c *converter, processor *pdf.Processor) api.Route {
	return api.Route{
		Method:      http.MethodPost,
		Path:        "/forms/convert/markdown",
		IsMultipart: true,
		Handler: func(ec *echo.Context) error {
			ctx := ec.Get("context").(*api.Context)
			form := ctx.FormData()
			stages, files, err := processor.FormDataStages(form)
			if err != nil {
				return err
			}

			options := new(pageOptions)
			options.bind(form)

			var paths []string
			var index, template string
			err = form.
				Path(indexFilename, &index).
				Content(indexFilename, &template).
				MandatoryPaths([]string{markdownExtension}, &paths).
				RejectUnknown(pageHint(form, "/forms/chromium/convert/markdown")).
				Validate()
			if err != nil {
				return fmt.Errorf("validate form data: %w", err)
			}

			err = options.validate()
			if err != nil {
				return err
			}

			if index == "" && len(paths) > 1 {
				return badRequest(fmt.Sprintf(`Invalid form data: %d Markdown files need an 'index.html' that says where each goes, with {{ toHTML "%s" }}`, len(paths), ctx.OriginalFilename(paths[0])))
			}

			page, named, err := c.pageOptions(ctx, form, options)
			if err != nil {
				return err
			}
			markdown := widen(page, func(opt litho.HTMLOption) litho.MarkdownOption { return opt })

			// The template names every file it prints: the source is empty.
			src := source{filename: indexFilename, format: "markdown"}
			if index == "" {
				src.filename, src.path = ctx.OriginalFilename(paths[0]), paths[0]
			} else {
				markdown = append(markdown, litho.WithMarkdownTemplate(template))
			}
			src.from = func(in io.Reader) *litho.Conversion { return litho.FromMarkdown(in, markdown...) }

			outputPath := pageOutputPath(ctx)
			err = c.convert(ctx, src, outputPath, &options.commonOptions)
			if err != nil {
				return fmt.Errorf("convert to PDF: %w", c.handleError(err, src.filename, &options.commonOptions, "", named.missingMarkdown()))
			}

			return finish(ctx, processor, stages, []string{outputPath}, files, options.failOnLimitReached)
		},
	}
}

// pageOptions returns the litho options of an HTML or a Markdown page, and the
// files it may name.
func (c *converter) pageOptions(ctx *api.Context, form *api.FormData, options *pageOptions) ([]litho.HTMLOption, *uploads, error) {
	client, err := options.requests.client(ctx, ctx.Log(), &c.outbound)
	if err != nil {
		return nil, nil, err
	}

	named := newUploads(form.Files())
	opts := append(options.page(), litho.WithResources(named), litho.WithHTTPClient(client))
	for _, opt := range c.base(ctx) {
		opts = append(opts, opt)
	}

	return opts, named, nil
}

// pageOutputPath returns the path of the PDF of a page, which answers under
// the filename the client asked for.
func pageOutputPath(ctx *api.Context) string {
	// See https://github.com/gotenberg/gotenberg/issues/1130.
	return ctx.GeneratePathFromFilename(ctx.OutputFilename(ctx.GeneratePath(".pdf")))
}

// finish runs the stages on the PDFs and hands their output over.
func finish(ctx *api.Context, processor *pdf.Processor, stages pdf.Stages, paths []string, files map[string]string, failOnLimitReached bool) error {
	paths, err := processor.Run(ctx, stages, paths, files, pdf.FailOnLimitReached(failOnLimitReached))
	if err != nil {
		return fmt.Errorf("run stages: %w", err)
	}

	err = ctx.AddOutputPaths(paths...)
	if err != nil {
		return fmt.Errorf("add output paths: %w", err)
	}

	return nil
}

// engineFields maps the form fields of the Chromium and LibreOffice routes to
// what does their work on these ones.
var engineFields = map[string]string{
	"nativeTaggedPdf": "every PDF this route writes is tagged",
	"nativePdfa":      `add {"op":"remediate","profile":"PDF/A-2b"} to 'stages'`,
	"nativePdfua":     `add {"op":"remediate","profile":"PDF/UA-1"} to 'stages'`,
}

// scriptFields lists the fields of the Chromium routes that wait for a
// script, or watch it.
var scriptFields = []string{
	"waitDelay", "waitForExpression", "waitForSelector", "waitForWindowStatus",
	"skipNetworkIdleEvent", "skipNetworkAlmostIdleEvent",
	"failOnConsoleExceptions", "failOnConsoleMessageTypes",
}

// documentsHint returns the [api.FormData.RejectUnknown] hint of the
// /forms/convert route.
func documentsHint(form *api.FormData) func(field, value string, file bool) string {
	hint := pdf.FormFieldHintOf(form)

	return func(field, value string, file bool) string {
		fix, ok := engineFields[field]
		if ok && !file {
			return fix
		}

		return hint(field, value, file)
	}
}

// pageHint returns the [api.FormData.RejectUnknown] hint of the HTML and
// Markdown routes. chromium is the route that runs the scripts of a page.
func pageHint(form *api.FormData, chromium string) func(field, value string, file bool) string {
	hint := documentsHint(form)

	return func(field, value string, file bool) string {
		if !file && slices.Contains(scriptFields, field) {
			return fmt.Sprintf("this route runs no JavaScript, so there is nothing to wait for: use %s, on an image with Chromium, for a page that needs it", chromium)
		}

		return hint(field, value, file)
	}
}
