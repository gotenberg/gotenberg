package chromium

import (
	"net/url"
	"strings"
	"sync"

	"github.com/chromedp/cdproto/network"
)

// maxTrackedOrigins bounds the distinct origins kept per conversion so a
// pathological page cannot grow the set without limit.
const maxTrackedOrigins = 64

// maxTrackedRequests bounds each request id to URL map of a conversion: the
// aggregate's, [requestURLs] and [blockedResponses]. Entries are dropped as soon as the request
// settles, so a map normally holds only what is in flight, but a request that
// never reports a loading-finished or loading-failed event never settles.
// Without a cap, a page that opens requests it never resolves would grow the
// maps for the whole conversion, at the cost of one full URL per entry.
// Losing an entry only costs the heaviest-resource URL attribution, the URL of
// a failed load, or the status of a blocked response, for that request.
const maxTrackedRequests = 1024

// maxDataURLLength is how many bytes [networkAggregate] keeps of a data: URL,
// which may be megabytes long. It must stay above what [gotenberg.RedactURL]
// keeps of a URL, so that the span names the resource as it would from the
// whole URL.
const maxDataURLLength = 4096

// networkAggregate accumulates per-conversion network activity from Chromium
// DevTools events. It is safe for concurrent use by the chromedp event listener
// goroutine and the conversion goroutine that reads the snapshot afterwards.
type networkAggregate struct {
	mu sync.Mutex

	requestCount int64
	bytesTotal   int64
	failedCount  int64

	origins        map[string]struct{}
	requestURLByID map[network.RequestID]string

	heaviestURL   string
	heaviestBytes int64
}

// networkStats is an immutable snapshot of a [networkAggregate].
type networkStats struct {
	requestCount  int64
	bytesTotal    int64
	failedCount   int64
	uniqueOrigins int64
	heaviestURL   string
	heaviestBytes int64
}

func newNetworkAggregate() *networkAggregate {
	return &networkAggregate{
		origins:        make(map[string]struct{}),
		requestURLByID: make(map[network.RequestID]string),
	}
}

// onResponseReceived records the response origin and remembers the URL for the
// request id, so a later loading-finished event can attribute its bytes.
func (a *networkAggregate) onResponseReceived(ev *network.EventResponseReceived) {
	if ev == nil || ev.Response == nil {
		return
	}

	rawURL := shortDataURL(ev.Response.URL)

	a.mu.Lock()
	defer a.mu.Unlock()

	if origin := originOf(rawURL); origin != "" {
		if _, ok := a.origins[origin]; !ok && len(a.origins) < maxTrackedOrigins {
			a.origins[origin] = struct{}{}
		}
	}
	if len(a.requestURLByID) < maxTrackedRequests {
		a.requestURLByID[ev.RequestID] = rawURL
	}
}

// onLoadingFinished records a successfully completed request and its size,
// tracking the single heaviest resource.
func (a *networkAggregate) onLoadingFinished(ev *network.EventLoadingFinished) {
	if ev == nil {
		return
	}

	a.mu.Lock()
	defer a.mu.Unlock()

	a.requestCount++

	size := int64(ev.EncodedDataLength)
	a.bytesTotal += size
	if size > a.heaviestBytes {
		a.heaviestBytes = size
		a.heaviestURL = a.requestURLByID[ev.RequestID]
	}

	// The request has settled and nothing reads its URL again. Dropping it
	// keeps the map proportional to the requests in flight rather than to
	// every request the page ever made.
	delete(a.requestURLByID, ev.RequestID)
}

// onLoadingFailed records a request that failed to complete.
func (a *networkAggregate) onLoadingFailed(ev *network.EventLoadingFailed) {
	if ev == nil {
		return
	}

	a.mu.Lock()
	defer a.mu.Unlock()

	a.requestCount++
	a.failedCount++

	// Settled, like a finished request: its URL is never read again.
	delete(a.requestURLByID, ev.RequestID)
}

func (a *networkAggregate) snapshot() networkStats {
	a.mu.Lock()
	defer a.mu.Unlock()

	return networkStats{
		requestCount:  a.requestCount,
		bytesTotal:    a.bytesTotal,
		failedCount:   a.failedCount,
		uniqueOrigins: int64(len(a.origins)),
		heaviestURL:   a.heaviestURL,
		heaviestBytes: a.heaviestBytes,
	}
}

// originOf returns the scheme://host of rawURL, or an empty string when it has
// no host (for example data: or file: URLs).
func originOf(rawURL string) string {
	parsed, err := url.Parse(rawURL)
	if err != nil || parsed.Host == "" {
		return ""
	}
	return parsed.Scheme + "://" + parsed.Host
}

// shortDataURL returns the first [maxDataURLLength] bytes of rawURL when it is
// a longer data: URL, and rawURL itself otherwise. A page that fetches many
// such URLs at once would hold each of them whole. Any other URL stays whole:
// cut inside its credentials, it would no longer be redacted.
func shortDataURL(rawURL string) string {
	if len(rawURL) <= maxDataURLLength || !strings.HasPrefix(rawURL, "data:") {
		return rawURL
	}

	// A slice alone would keep the whole URL in memory.
	return strings.Clone(rawURL[:maxDataURLLength])
}
