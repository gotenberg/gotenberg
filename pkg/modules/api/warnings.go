package api

import (
	"slices"
	"strings"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"
)

// WarningsHeader is the output header that says what the output lacks, or
// draws differently, compared with the input. It holds entries separated by a
// comma and a space, each a code, a colon and what the client can do about it:
//
//	missing-fonts: some fonts are not installed and others replace them; send failOnMissingFonts=true to get their names
//
// A program reads the codes, which stay the same, and a person the messages,
// which may change. The logs hold the details.
const WarningsHeader = "Gotenberg-Warnings"

// WarningMissingFonts is the code of [WarningsHeader] for a document set in
// fonts that are not installed, drawn with others.
const WarningMissingFonts = "missing-fonts"

// maxWarningCodes is the most entries [WarningsHeader] lists.
const maxWarningCodes = 10

// warningMessages holds the message of each code. A message is a header value
// shared by every document: plain ASCII, without a comma, which separates the
// entries, nor anything the document says, which goes to the logs.
var warningMessages = map[string]string{
	WarningMissingFonts:          "some fonts are not installed and others replace them; send failOnMissingFonts=true to get their names",
	"font-not-loaded":            "a font of the document does not load and another replaces it; check the font file and its URL",
	"missing-glyph":              "no installed font has some of the characters; install a font that has them",
	"text-not-laid-out":          "a text could not be laid out and is left out; the logs of Gotenberg tell which",
	"css-unsupported":            "some CSS rules do not apply on this route; compare with the Chromium routes",
	"css-invalid":                "some CSS values are not valid and are ignored; the logs of Gotenberg tell which",
	"resource-refused":           "the page may not read some of its resources; upload them with the page",
	"resource-no-network":        "some pictures of an email or a book are on the network and are left out; loading them would tell the sender of an email that it was opened",
	"resource-http-status":       "a server answered some resources with an error status; send failOnResourceLoadingFailed=true to get the first one",
	"resource-failed":            "some resources do not load; send failOnResourceLoadingFailed=true to get the first one",
	"script-not-run":             "this route runs no script; use the Chromium routes on an image with Chromium if the page needs them",
	"picture-format-unsupported": "a picture is in a format this route does not read and is left out; send it as PNG or JPEG",
	"picture-missing":            "the document links to a picture it does not hold; embed it in the document",
	"picture-unreadable":         "a picture is damaged or too large to decode and is left out; replace it",
	"image-reduced":              "a large picture is drawn at a lower resolution; send failOnLimitReached=true to refuse it instead",
	"not-tagged":                 "autotag could not tag a PDF and left it without tags; the logs of Gotenberg tell why",
	"attachment-removed":         "the PDF/A profile forbids some attached files and they are removed; use PDF/A-3 or PDF/A-4f to keep them",
	"pictures-downscaled":        "downscaleImagesTo shrank some pictures; raise it to keep more detail",
	"pictures-not-downscaled":    "downscaleImagesTo could not shrink some pictures and they stay as they are; send failOnLimitReached=true to refuse them instead",
	"chart-no-cache":             "a chart does not store its values; save the document again in its application",
	"part-malformed":             "a part of the document is damaged and is left out or simplified; open and save it again in its application",
	"single-page-split":          "the content does not fit on one page and the PDF has several; lower scale or split the document",
	"form-widget-omitted":        "some form controls print as text or as an empty frame; the logs of Gotenberg tell which",
	"form-field-omitted":         "some form controls print but can't be filled in; the logs of Gotenberg tell which",
	"link-unresolved":            "a link leads to a place the document does not have; its text prints alone",
	"value-format-unsupported":   "some numbers or dates print in a default format; the logs of Gotenberg tell which",
	"page-setup-unsupported":     "some page settings do not apply; the logs of Gotenberg tell which",
	"content-unsupported":        "some content is left out or simplified; compare with the Chromium or LibreOffice route; a file that emailAttachments could not merge stays attached",
	"encoding-guessed":           "a text file does not name its encoding and is read as Windows-1252; send it as UTF-8 or set locale on /forms/convert",
	"limit-reached":              "content past a limit is simplified; send failOnLimitReached=true to refuse it instead",
}

// AddWarnings adds the codes to [WarningsHeader], each once with its message,
// in alphabetical order, up to ten, and to the gotenberg.warnings attribute of
// the request's span. Like [Context.AddOutputPaths], it is not safe for
// concurrent use.
func (ctx *Context) AddWarnings(codes ...string) {
	if len(codes) == 0 {
		return
	}

	codes = slices.Compact(slices.Sorted(slices.Values(append(codes, ctx.warnings...))))
	ctx.warnings = codes[:min(len(codes), maxWarningCodes)]

	entries := make([]string, len(ctx.warnings))
	for i, code := range ctx.warnings {
		entries[i] = code
		if message, ok := warningMessages[code]; ok {
			entries[i] += ": " + message
		}
	}

	ctx.SetOutputHeader(WarningsHeader, strings.Join(entries, ", "))
	trace.SpanFromContext(ctx.Context).SetAttributes(attribute.StringSlice("gotenberg.warnings", ctx.warnings))
}
