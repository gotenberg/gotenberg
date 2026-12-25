package chromium

import (
	"errors"
	"fmt"
	"strings"
	"sync"

	"github.com/gotenberg/gotenberg/v9/pkg/gotenberg"
)

// conversionFailures gathers what the event listeners of one conversion
// record, behind one mutex, and decides which failure the conversion reports.
// Listeners write from chromedp's event goroutines while the conversion runs.
type conversionFailures struct {
	mu sync.Mutex

	crashed                       error
	webSocketDenied               error
	mainPageDenied                error
	headerRefused                 error
	invalidHttpStatusCode         error
	invalidResourceHttpStatusCode reports
	loadingFailed                 error
	resourceLoadingFailed         reports
	consoleExceptions             reports
	consoleMessages               reports
}

// maxReports caps the items of one kind an error names. A page or a form field
// may hold thousands, and the answer and the logs carry them all.
const maxReports = 50

// reports gathers the items an error names, up to [maxReports], and counts the
// ones past it.
type reports struct {
	items   []string
	omitted int
}

// add adds an item.
func (r *reports) add(item string) {
	if len(r.items) >= maxReports {
		r.omitted++
		return
	}
	r.items = append(r.items, item)
}

// empty reports whether no item was added.
func (r *reports) empty() bool {
	return len(r.items) == 0
}

// text returns one item per line, and how many it omits. kind names an item,
// such as "resource".
func (r *reports) text(kind string) string {
	text := strings.Join(r.items, "\n")
	if r.omitted == 0 {
		return text
	}

	return fmt.Sprintf("%s\n(%d more %s(s) omitted)", text, r.omitted, kind)
}

// crash records a renderer crash.
func (f *conversionFailures) crash() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.crashed = ErrChromiumCrashed
}

// denyWebSocket records the first WebSocket handshake the policy refuses.
func (f *conversionFailures) denyWebSocket(err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.webSocketDenied == nil {
		f.webSocketDenied = fmt.Errorf("WebSocket handshake: %w", err)
	}
}

// denyMainPage records the first address the policy refuses to the main page,
// where a redirect or a script leads it.
func (f *conversionFailures) denyMainPage(err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.mainPageDenied == nil {
		f.mainPageDenied = fmt.Errorf("main page: %w", err)
	}
}

// refuseHeader records the first extra HTTP header Chromium refuses.
func (f *conversionFailures) refuseHeader(err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.headerRefused == nil {
		f.headerRefused = err
	}
}

// failMainPageStatus records the main page answering a failing status code.
func (f *conversionFailures) failMainPageStatus(err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.invalidHttpStatusCode = err
}

// failResourceStatus adds a resource answering a failing status code.
func (f *conversionFailures) failResourceStatus(err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.invalidResourceHttpStatusCode.add(err.Error())
}

// failMainPageLoading records the main page failing to load.
func (f *conversionFailures) failMainPageLoading(err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.loadingFailed = err
}

// failResourceLoading adds a resource failing to load.
func (f *conversionFailures) failResourceLoading(err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.resourceLoadingFailed.add(err.Error())
}

// addConsoleException adds an exception thrown in the page.
func (f *conversionFailures) addConsoleException(err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.consoleExceptions.add(err.Error())
}

// addConsoleMessage adds a console message.
func (f *conversionFailures) addConsoleMessage(message string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.consoleMessages.add(message)
}

// err returns the failure the conversion reports, given the error of the
// chromedp run, whether the browser went away, and whether a resource that
// fails to load fails the conversion.
//
// The order matters. A crashed renderer is the root cause of every other
// failure, and a refused WebSocket, main page or header cancels the
// conversion, so they come before the cancellation they cause. Event-driven main page failures come
// before the run error, since canceling the run on them turns it into a less
// informative context error. See
// https://github.com/gotenberg/gotenberg/issues/1492 and
// https://github.com/gotenberg/gotenberg/issues/1640.
func (f *conversionFailures) err(runErr error, browserGone, failOnResourceLoadingFailed bool) error {
	f.mu.Lock()
	defer f.mu.Unlock()

	if f.crashed != nil {
		return fmt.Errorf("handle tasks: %w", f.crashed)
	}

	if f.webSocketDenied != nil {
		return fmt.Errorf("handle tasks: %w", f.webSocketDenied)
	}

	if f.mainPageDenied != nil {
		return fmt.Errorf("handle tasks: %w", f.mainPageDenied)
	}

	if f.headerRefused != nil {
		return fmt.Errorf("handle tasks: %w", f.headerRefused)
	}

	// The browser context is only ever canceled when the browser process dies
	// or is stopped, never on a request timeout. Gated on runErr, so that a
	// successful conversion is never discarded by a browser death right after
	// it.
	if runErr != nil && browserGone {
		return fmt.Errorf("handle tasks: %w", ErrChromiumCrashed)
	}

	// See https://github.com/gotenberg/gotenberg/issues/613.
	if f.invalidHttpStatusCode != nil {
		return fmt.Errorf("%v: %w", f.invalidHttpStatusCode, ErrInvalidHttpStatusCode)
	}

	// See https://github.com/gotenberg/gotenberg/issues/1021.
	if !f.invalidResourceHttpStatusCode.empty() {
		return fmt.Errorf("%s: %w", f.invalidResourceHttpStatusCode.text("resource"), ErrInvalidResourceHttpStatusCode)
	}

	// See https://github.com/gotenberg/gotenberg/issues/913 and
	// https://github.com/gotenberg/gotenberg/issues/959.
	if f.loadingFailed != nil {
		return fmt.Errorf("%v: %w", f.loadingFailed, ErrLoadingFailed)
	}

	if runErr != nil {
		return runError(runErr)
	}

	// See https://github.com/gotenberg/gotenberg/issues/262.
	if !f.consoleExceptions.empty() {
		return fmt.Errorf("%s: %w", f.consoleExceptions.text("exception"), ErrConsoleExceptions)
	}

	// See https://github.com/gotenberg/gotenberg/issues/1667.
	if !f.consoleMessages.empty() {
		return fmt.Errorf("%s: %w", f.consoleMessages.text("console message"), ErrConsoleMessages)
	}

	// See https://github.com/gotenberg/gotenberg/issues/1021.
	if failOnResourceLoadingFailed && !f.resourceLoadingFailed.empty() {
		return fmt.Errorf("%s: %w", f.resourceLoadingFailed.text("resource"), ErrResourceLoadingFailed)
	}

	return nil
}

// runError maps the error of a chromedp run to the sentinel of the Chromium
// failure it reports, when there is one.
func runError(runErr error) error {
	errMessage := runErr.Error()

	switch {
	case strings.Contains(errMessage, "Printing failed (-32000)"):
		return ErrPrintingFailed
	case strings.Contains(errMessage, "Page is too large. (-32000)"):
		return fmt.Errorf("%w: %v", errScreenshotTooLarge, runErr)
	case strings.Contains(errMessage, "Unable to capture screenshot (-32000)"):
		return fmt.Errorf("%w: %v", ErrScreenshotFailed, runErr)
	case isInvalidPrinterSettingsError(errMessage):
		return ErrInvalidPrinterSettings
	case strings.Contains(errMessage, "Page range syntax error"):
		return ErrPageRangesSyntaxError
	case strings.Contains(errMessage, "Page range exceeds page count (-32000)"):
		return ErrPageRangesExceedsPageCount
	case strings.Contains(errMessage, "rpcc: message too large"):
		return ErrRpccMessageTooLarge
	default:
		return fmt.Errorf("handle tasks: %w", runErr)
	}
}

// errContainerOutOfMemory is an [ErrChromiumCrashed] due to the memory of the
// container, and not to the page.
var errContainerOutOfMemory = fmt.Errorf("the container ran out of memory: %w", ErrChromiumCrashed)

// containerOOMEvents reads how many times the container ran out of memory.
// Tests replace it.
var containerOOMEvents = gotenberg.ContainerOOMEvents

// watchOutOfMemory returns a function that tells whether the container ran out
// of memory since the call to watchOutOfMemory. It always answers no where the
// kernel does not count it, see [gotenberg.ContainerOOMEvents].
func watchOutOfMemory() (ranOut func() bool) {
	before, counted := containerOOMEvents()

	return func() bool {
		after, ok := containerOOMEvents()
		return counted && ok && after > before
	}
}

// outOfMemoryError returns err, the failure of a conversion, or
// [errContainerOutOfMemory] when the lack of memory explains it. Short of
// memory, the kernel may kill the GPU process of Chromium during a screenshot,
// or the renderer during a print. Chromium refuses the screenshot or the PDF
// with the same error as for any other reason, and tells of the crash later, or
// never. Only a screenshot too large for any server is still the client's to
// fix.
func outOfMemoryError(err error, ranOut func() bool) error {
	failed := errors.Is(err, ErrScreenshotFailed) || errors.Is(err, ErrPrintingFailed)
	if !failed || errors.Is(err, errScreenshotTooLarge) || !ranOut() {
		return err
	}

	// Not wrapped: err blames the client.
	return fmt.Errorf("%w: %v", errContainerOutOfMemory, err)
}
