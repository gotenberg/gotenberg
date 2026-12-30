package pdf

import (
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strings"

	litho "github.com/gotenberg/litho/pkg/pdf"

	"github.com/gotenberg/gotenberg/v9/pkg/gotenberg"
	"github.com/gotenberg/gotenberg/v9/pkg/modules/api"
)

// stageInputError is a stage failure the request causes that litho does not
// classify, such as detaching a file the document does not embed, or one
// whose litho message Gotenberg words for the client. Its message reaches the
// client, and err, when set, the logs.
type stageInputError struct {
	message string
	err     error
}

func (e *stageInputError) Error() string {
	if e.err == nil {
		return e.message
	}

	return fmt.Sprintf("%s: %s", e.message, e.err)
}

func (e *stageInputError) Unwrap() error {
	return e.err
}

// sourceError is the failure of a file a stage names, such as the source of an
// insert stage, rather than of the document the stage edits.
type sourceError struct {
	name string
	err  error
}

func (e *sourceError) Error() string {
	return fmt.Sprintf("file %q: %s", e.name, e.err)
}

func (e *sourceError) Unwrap() error {
	return e.err
}

// isInvalidInput reports whether the request caused err.
func isInvalidInput(err error) bool {
	var inputErr *stageInputError

	return litho.IsInvalidInput(err) || errors.As(err, &inputErr)
}

// errorType classifies a stage failure for the error.type of its span.
func errorType(err error) string {
	if isInvalidInput(err) {
		return gotenberg.ErrorTypeInvalidInput
	}

	return gotenberg.ClassifyError(err)
}

// editError returns the innermost [litho.EditError] of err, the edit that
// failed, or nil. An edit litho applies for another, such as a signature
// applying the edits queued before it, wraps that one's error.
func editError(err error) *litho.EditError {
	var found *litho.EditError
	for {
		var e *litho.EditError
		if !errors.As(err, &e) || e.Err == nil {
			return found
		}

		found = e
		err = e.Err
	}
}

// clientMessage returns the message of err without the steps litho reports it
// from, such as the pipeline stage or the Writer method that queued the edit,
// which mean nothing to a client. The full chain stays in the logs.
func clientMessage(err error) string {
	var inputErr *stageInputError
	if errors.As(err, &inputErr) {
		return inputErr.message
	}

	if e := editError(err); e != nil {
		return e.Err.Error()
	}

	var stageErr *litho.PipelineStageError
	if errors.As(err, &stageErr) && stageErr.Err != nil {
		return stageErr.Err.Error()
	}

	return err.Error()
}

// configuredLimits holds the limits a refusal names, as the operator wrote
// them.
type configuredLimits struct {
	stream       gotenberg.Limit
	imagePixels  gotenberg.Limit
	renderPixels gotenberg.Limit
}

// raise names the flag of a limit, its environment variable and its value.
func raise(name string, limit gotenberg.Limit) string {
	text := fmt.Sprintf("--%s (env %s)", name, gotenberg.EnvVarName(name))
	if limit.Value > 0 {
		text += ", now " + limit.String()
	}

	return text
}

// raiseField matches the advice litho ends the message of a limit with, which
// names a field of its own.
var raiseField = regexp.MustCompile(`; raise Limits\.\w+`)

// limitFix words the fix of a failure of the stage op on a limit, from the one
// litho says raises it. It returns "" for another failure, and for a limit no
// flag sets.
func limitFix(op string, err error, limits configuredLimits) string {
	var field string
	var limit *litho.LimitError
	switch {
	case errors.As(err, &limit):
		field = limit.Field
	case errors.Is(err, litho.ErrRenderTooLarge):
		field = "MaxRenderPixels"
	}

	switch field {
	case "MaxImagePixels":
		return "; send a smaller image, or raise " + raise("pdf-max-image-pixels", limits.imagePixels)
	case "MaxStreamBytes":
		return "; send a smaller image, or raise " + raise("pdf-max-stream-bytes", limits.stream)
	case "MaxRenderPixels":
		fix := "raise " + raise("pdf-max-render-pixels", limits.renderPixels)
		if op == "render" {
			fix = "draw at a lower 'dpi', or " + fix
		}

		return "; " + fix
	default:
		return ""
	}
}

// lithoFix words the fix of the failures that wrap err.
type lithoFix struct {
	err error
	fix func(message string, limits configuredLimits) string
}

// lithoFixes words the fix of the litho errors whose message alone leaves the
// client without one. [limitFix] does it for the other limits.
var lithoFixes = []lithoFix{
	{
		err: litho.ErrTextNotEncodable,
		fix: func(string, configuredLimits) string {
			return "the standard fonts draw Windows-1252 text only (Latin letters with their accents, the euro sign and the usual punctuation); stamp other text with a stamp-pdf stage and a page Chromium renders, or with nativeWatermarkText on LibreOffice"
		},
	},
	{
		err: litho.ErrNoFontCovers,
		fix: func(message string, _ configuredLimits) string {
			return message + "; the fonts installed in the image draw Latin, Greek, Cyrillic, Chinese, Japanese and Korean text, among others: install a font that has these characters, see https://gotenberg.dev/docs/troubleshooting#install-fonts"
		},
	},
	{
		err: litho.ErrInvalidImage,
		fix: func(message string, _ configuredLimits) string {
			return message + "; send a valid PNG or JPEG image, its extension naming its format (.png, .jpg or .jpeg)"
		},
	},
	{
		err: litho.ErrPDFA1ForbidsObjectStreams,
		fix: func(string, configuredLimits) string {
			return `PDF/A-1 does not allow object streams; set "objectStreams" to false in the "optimize" stage`
		},
	},
	{
		err: litho.ErrNoInvoiceAttachment,
		fix: func(string, configuredLimits) string {
			return `no hybrid invoice attachment found; upload the XML of the invoice, and set "xml" and "level"`
		},
	},
	{
		err: litho.ErrNoPageLeft,
		fix: func(message string, _ configuredLimits) string {
			return message + "; leave at least one page out of 'pages'"
		},
	},
	{
		err: litho.ErrImageTooLarge,
		fix: func(message string, limits configuredLimits) string {
			return message + "; send a smaller image, or raise " + raise("pdf-max-image-pixels", limits.imagePixels)
		},
	},
	{
		err: litho.ErrPageContentTooLarge,
		fix: func(message string, limits configuredLimits) string {
			return message + "; the content of a page may take a quarter of " + raise("pdf-max-stream-bytes", limits.stream)
		},
	},
	{
		err: litho.ErrStreamTooLarge,
		fix: func(message string, limits configuredLimits) string {
			return message + "; send a smaller file, or raise " + raise("pdf-max-stream-bytes", limits.stream)
		},
	},
	{
		err: litho.ErrSignaturesDropped,
		fix: func(string, configuredLimits) string {
			return `the PDF is signed, and this stage rewrites it, which would remove its signatures; set "dropSignatures" to true to remove them`
		},
	},
	{
		// Only PDF/A brings this one: the stages refuse to sign what they
		// encrypt, and sign what they decrypt in a run of its own.
		err: litho.ErrSignFullRewriteIncompatible,
		fix: func(string, configuredLimits) string {
			return `the PDF is encrypted, and PDF/A forbids encryption; to remove it, start the 'stages' form field with a "decrypt" stage`
		},
	},
	{
		err: litho.ErrIncompatibleProfiles,
		fix: func(message string, _ configuredLimits) string {
			return message + "; the pairs are " + validPairs()
		},
	},
}

// handleError turns a stage failure the request caused into a 400 response
// naming the stage and the document. dirPath, the request's working
// directory, is stripped from the message so that disk paths never reach the
// client. limits are the ones the message may name.
func handleError(err error, dirPath string, limits configuredLimits) error {
	if err == nil {
		return nil
	}

	if errors.Is(err, ErrInvalidStages) {
		return api.WrapError(err, api.NewSentinelHttpError(
			http.StatusBadRequest,
			fmt.Sprintf("Invalid form data: form field 'stages' is invalid: %s", strings.TrimPrefix(err.Error(), ErrInvalidStages.Error()+": ")),
		))
	}

	var se *stageError
	if !errors.As(err, &se) {
		return err
	}

	// The file at fault may be one the stage names, not the document it edits.
	filename := se.filename
	var source *sourceError
	if errors.As(err, &source) {
		filename = source.name
	}

	// The timestamp authority URL comes from the client, and the outbound
	// guard may refuse it. Keep the reason, which can reveal the policy, in
	// the logs only.
	if errors.Is(err, litho.ErrTimestampAuthority) || errors.Is(err, litho.ErrValidationData) {
		return api.WrapError(err, api.NewSentinelHttpError(
			http.StatusBadRequest,
			fmt.Sprintf("Stage '%s' failed on '%s': the timestamp authority could not be reached or refused the request", se.op, filename),
		))
	}

	// Only a decrypt stage, the first, opens an encrypted PDF: the routes of
	// the other stages take no password. The read routes take a "password"
	// form field.
	if errors.Is(err, litho.ErrInvalidPassword) && se.op != "decrypt" {
		message := fmt.Sprintf(`Stage '%s' failed on '%s': the PDF is encrypted; open it with a "decrypt" stage first, such as [{"op":"decrypt","password":"..."},{"op":"%s"}] on /forms/pdf/pipe`, se.op, filename, se.op)
		if _, ok := stageFactories[se.op]; !ok {
			message = fmt.Sprintf("Reading '%s' failed: the PDF is encrypted, and the 'password' form field is missing or wrong", filename)
		}

		return api.WrapError(err, api.NewSentinelHttpError(http.StatusBadRequest, message))
	}

	// An output made of several PDFs keeps the encryption of none. The PDF
	// opened without a password, so decrypt takes none either.
	if errors.Is(err, litho.ErrEncryptionDropped) {
		return api.WrapError(err, api.NewSentinelHttpError(
			http.StatusBadRequest,
			fmt.Sprintf(`Stage '%s' failed on '%s': the PDF is encrypted, and the result can't keep its encryption; to remove it, start the 'stages' form field with a "decrypt" stage, such as [{"op":"decrypt"},{"op":"%s"}] on /forms/pdf/pipe`, se.op, filename, se.op),
		))
	}

	// The decrypt stage is where the password goes: name it as the read
	// routes do.
	if errors.Is(err, litho.ErrInvalidPassword) && se.op == "decrypt" {
		return api.WrapError(err, api.NewSentinelHttpError(
			http.StatusBadRequest,
			fmt.Sprintf("Stage 'decrypt' failed on '%s': the PDF is encrypted, and the 'password' is missing or wrong", filename),
		))
	}

	// litho classifies its own errors, so a new litho error never reaches the
	// client as a 500 by omission.
	if isInvalidInput(err) {
		message := strings.ReplaceAll(clientMessage(se.err), dirPath+"/", "")
		message = raiseField.ReplaceAllString(message, "")
		i := slices.IndexFunc(lithoFixes, func(f lithoFix) bool { return errors.Is(err, f.err) })
		if i >= 0 {
			message = lithoFixes[i].fix(message, limits)
		} else {
			message += limitFix(se.op, err, limits)
		}

		return api.WrapError(err, api.NewSentinelHttpError(
			http.StatusBadRequest,
			fmt.Sprintf("Stage '%s' failed on '%s': %s", se.op, filename, message),
		))
	}

	return err
}
