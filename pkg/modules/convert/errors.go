package convert

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strings"

	litho "github.com/gotenberg/litho/pkg/pdf"

	"github.com/gotenberg/gotenberg/v9/pkg/gotenberg"
	"github.com/gotenberg/gotenberg/v9/pkg/modules/api"
)

// missingFontsError is a document set in fonts that are not installed, when
// the client refuses their replacements.
type missingFontsError struct {
	fonts []string
}

func (e *missingFontsError) Error() string {
	return fmt.Sprintf("missing fonts: %s", strings.Join(e.fonts, ", "))
}

// errorType classifies a failed conversion for the error.type of its span and
// of the metrics.
func errorType(err error) string {
	var fonts *missingFontsError
	if litho.IsInvalidInput(err) || errors.As(err, &fonts) {
		return gotenberg.ErrorTypeInvalidInput
	}

	return gotenberg.ClassifyError(err)
}

// webURL matches an http or https URL inside a message.
var webURL = regexp.MustCompile(`https?://[^\s'"]*[^\s'":,;.)]`)

// redacted returns message without what a URL may hold of a credential.
func redacted(message string) string {
	return webURL.ReplaceAllStringFunc(message, gotenberg.RedactURL)
}

// loggedError is an error whose message holds no credential.
type loggedError struct{ err error }

func (e loggedError) Error() string { return redacted(e.err.Error()) }

func (e loggedError) Unwrap() error { return e.err }

// reason returns what a litho error says after the kinds of error it wraps,
// which the message of the client words in its own way.
func reason(err error) string {
	message := err.Error()
	for _, kind := range []error{
		litho.ErrInvalidConvertOptions, litho.ErrInvalidPageRange, litho.ErrConvertResourceUnavailable,
		litho.ErrConvertInputTooLarge, litho.ErrImageTooLarge, litho.ErrConvertOutputTooLarge, litho.ErrConvertTooManyPages,
	} {
		_, after, found := strings.Cut(message, kind.Error()+": ")
		if found {
			message = after
		}
	}

	return redacted(raiseField.ReplaceAllString(message, ""))
}

// raiseField matches the advice litho ends the message of a limit with, which
// names a field of its own.
var raiseField = regexp.MustCompile(`; raise Limits\.\w+`)

// orRaise ends the message of a limit with the flag that raises it, or with
// nothing when none does.
func (c *converter) orRaise(err error) string {
	var limit *litho.LimitError
	if !errors.As(err, &limit) {
		return ""
	}

	if limit.Field == "MaxImagePixels" {
		return ", or raise " + raise("pdf-max-image-pixels", c.imagePixels)
	}

	fix := ", or raise " + raise(maxMemoryFlag, c.memory)
	if c.memory.Value < scalingMemory {
		fix += ", above 1GiB"
	}

	return fix
}

// moreMemory names what gives one document more memory.
func (c *converter) moreMemory() string {
	if c.limits.MaxConvertMemoryBytes < c.memory.Value {
		return fmt.Sprintf("the container's memory limit, or --shared-max-memory (env SHARED_MAX_MEMORY), now %s", gotenberg.FormatMemory(uint64(c.limits.MaxConvertMemoryBytes))) //nolint:gosec // never negative.
	}

	return raise(maxMemoryFlag, c.memory)
}

// pastMergeLimit reports whether an email is past a limit with its attached
// files merged. A picture past its own has an answer that fits an email too.
func pastMergeLimit(err error) bool {
	if errors.Is(err, litho.ErrImageTooLarge) {
		return false
	}

	return errors.Is(err, litho.ErrConvertTooManyPages) || errors.Is(err, litho.ErrConvertOutputTooLarge) ||
		errors.Is(err, litho.ErrConvertInputTooLarge) || errors.Is(err, litho.ErrStreamTooLarge) || errors.Is(err, litho.ErrObjectTooLarge)
}

// mergedFile matches the name of the attached file at fault, in the message of
// a merged email.
var mergedFile = regexp.MustCompile(`attachment "((?:[^"\\]|\\.)+)"`)

// mergedTooLarge returns the answer for such an email, which a client can't
// split.
func (c *converter) mergedTooLarge(err error, filename string) error {
	why, fix := reason(err), c.orRaise(err)
	switch {
	case errors.Is(err, litho.ErrConvertTooManyPages):
		why += " pages"
	case errors.Is(err, litho.ErrConvertMemoryBudget):
		why, fix = "too much memory to convert", ", or give the server more memory: "+c.moreMemory()
	}
	if file := mergedFile.FindStringSubmatch(err.Error()); file != nil {
		why = fmt.Sprintf("in '%s', %s", file[1], why)
	}

	return api.WrapError(loggedError{err}, api.NewSentinelHttpError(
		http.StatusUnprocessableEntity,
		fmt.Sprintf("The email '%s' is past a limit with its attached files merged: %s. Set the 'emailAttachments' form field to embedded or listed and convert the files on their own%s", filename, why, fix),
	))
}

// raise names the flag of a limit, its environment variable and its value.
func raise(flag string, limit gotenberg.Limit) string {
	return fmt.Sprintf("--%s (env %s), now %s", flag, gotenberg.EnvVarName(flag), limit)
}

// handleError turns a failed conversion into the answer of the client. missing
// is the Markdown file the page names that the request has not, or "".
func (c *converter) handleError(err error, filename string, o *commonOptions, password, missing string) error {
	sentinel := func(status int, format string, args ...any) error {
		return api.WrapError(loggedError{err}, api.NewSentinelHttpError(status, fmt.Sprintf(format, args...)))
	}

	var fonts *missingFontsError

	switch {
	case errors.Is(err, context.DeadlineExceeded), errors.Is(err, context.Canceled), errors.Is(err, gotenberg.ErrMaximumQueueSizeExceeded):
		return err
	case errors.As(err, &fonts):
		return sentinel(http.StatusConflict, "The document '%s' uses fonts that are not installed: %s. Install them on the server, or remove the 'failOnMissingFonts' form field to convert with replacement fonts.", filename, strings.Join(fonts.fonts, ", "))
	case errors.Is(err, litho.ErrConvertEncrypted) && formats[extension(filename)].kind == email:
		return sentinel(http.StatusBadRequest, "The email '%s' is encrypted. Open it in the mail application of its recipient, and send a decrypted copy.", filename)
	case errors.Is(err, litho.ErrConvertEncrypted) && formats[extension(filename)].kind == book:
		return sentinel(http.StatusBadRequest, "The book '%s' is copy-protected. Send a copy without protection.", filename)
	case errors.Is(err, litho.ErrConvertEncrypted) && password == "":
		return sentinel(http.StatusBadRequest, "The document '%s' is password-protected. Provide its password in the 'password' form field.", filename)
	case errors.Is(err, litho.ErrConvertEncrypted):
		return sentinel(http.StatusBadRequest, "The password for the document '%s' is incorrect. Check the 'password' form field.", filename)
	case errors.Is(err, litho.ErrConvertResourceUnavailable) && missing != "":
		return sentinel(http.StatusBadRequest, "Invalid form data: file '%s' is invalid (it names '%s', which the request does not have)", filename, missing)
	case errors.Is(err, litho.ErrConvertResourceUnavailable):
		return sentinel(http.StatusConflict, "The document '%s' names a resource that does not load: %s", filename, reason(err))
	case errors.Is(err, litho.ErrInvalidPageRange):
		return sentinel(http.StatusBadRequest, "Invalid form data: form field 'pages' is invalid (got '%s') for the document '%s': %s", o.pages, filename, reason(err))
	case errors.Is(err, litho.ErrInvalidConvertOptions):
		return sentinel(http.StatusBadRequest, "Invalid form data for the document '%s': %s", filename, reason(err))
	// From here to the malformed document, the document is valid and past a
	// limit: 422 tells the client not to send it again as is.
	case errors.Is(err, litho.ErrConvertMemoryBudget):
		return sentinel(http.StatusUnprocessableEntity, "The document '%s' takes too much memory to convert. Convert a smaller document, reduce its pictures, or give the server more memory: %s", filename, c.moreMemory())
	case errors.Is(err, litho.ErrConvertTooManyPages):
		return sentinel(http.StatusUnprocessableEntity, "The document '%s' makes a PDF of too many pages: %s. Split it into smaller documents%s", filename, reason(err), c.orRaise(err))
	case errors.Is(err, litho.ErrConvertOutputTooLarge):
		return sentinel(http.StatusUnprocessableEntity, "The document '%s' makes too large a PDF: %s. Split it into smaller documents%s", filename, reason(err), c.orRaise(err))
	case errors.Is(err, litho.ErrImageTooLarge) && o.failOnLimitReached:
		return sentinel(http.StatusUnprocessableEntity, "The document '%s' holds a picture too large to keep whole: %s. Send a smaller picture, remove the 'failOnLimitReached' form field to convert with it reduced, or raise %s", filename, reason(err), raise("pdf-max-image-pixels", c.imagePixels))
	case errors.Is(err, litho.ErrConvertInputTooLarge) && o.failOnLimitReached:
		return sentinel(http.StatusUnprocessableEntity, "The document '%s' passes a limit: %s. Convert a smaller document, or remove the 'failOnLimitReached' form field to allow a simpler drawing%s", filename, reason(err), c.orRaise(err))
	case errors.Is(err, litho.ErrConvertInputTooLarge) && o.singlePage:
		return sentinel(http.StatusUnprocessableEntity, "The document '%s' is too large to convert: %s. Split it into smaller documents, or remove the 'singlePage' form field%s", filename, reason(err), c.orRaise(err))
	case errors.Is(err, litho.ErrConvertInputTooLarge):
		return sentinel(http.StatusUnprocessableEntity, "The document '%s' is too large to convert: %s. Split it into smaller documents%s", filename, reason(err), c.orRaise(err))
	case errors.Is(err, litho.ErrConvertMalformed):
		return sentinel(http.StatusBadRequest, "Gotenberg could not read the document '%s'. Ensure the file is not corrupted and that its extension matches its actual format.", filename)
	case litho.IsInvalidInput(err):
		return sentinel(http.StatusBadRequest, "Gotenberg could not convert the document '%s': %s", filename, reason(err))
	case errors.Is(err, litho.ErrConvertNoFonts):
		return sentinel(http.StatusInternalServerError, "Gotenberg could not convert the document '%s': the server has no font. Install fonts in its image, see https://gotenberg.dev/docs/troubleshooting#install-fonts", filename)
	default:
		return loggedError{err}
	}
}
