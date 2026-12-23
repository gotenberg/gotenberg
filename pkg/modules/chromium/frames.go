package chromium

import (
	"context"
	"fmt"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/fetch"
	"github.com/chromedp/cdproto/network"
	"github.com/chromedp/cdproto/target"
	"github.com/chromedp/chromedp"

	"github.com/gotenberg/gotenberg/v9/pkg/gotenberg"
)

// Chromium gives some iframes a process of their own: any web page in a page
// loaded from a file:// URL, as the HTML and Markdown routes load theirs, and
// some pages from another site. Such an iframe is a target, and the
// Fetch domain of the page does not see its requests: the outbound filters, the
// file:// prefixes, the extra HTTP headers, the user agent and the switch that
// turns JavaScript off would not apply to it. Gotenberg starts each one paused,
// sets it up as the page, and only then lets it run.

// frameFilter is what [filterFrame] does to an iframe.
type frameFilter struct {
	// sessions holds the iframe once it is filtered.
	sessions *tabSessions
	// listen registers the listeners of the conversion that filter requests.
	listen func(ctx context.Context)
	// setup is what the conversion sets on the page before it loads, and that
	// does not reach the iframe by itself.
	setup []chromedp.Action
	// resume lets the paused target attached to a session run.
	resume func(session target.SessionID) error
}

// listenForFrames filters with [filterFrame] every iframe the target of ctx
// starts paused, see [pauseChildrenOnStart].
func listenForFrames(ctx context.Context, logger *slog.Logger, filter frameFilter) {
	chromedp.ListenTarget(ctx, func(ev any) {
		if e, ok := ev.(*target.EventAttachedToTarget); ok && isFrame(e) {
			go filterFrame(ctx, logger, e, filter)
		}
	})
}

// isFrame reports whether ev attaches an iframe.
func isFrame(ev *target.EventAttachedToTarget) bool {
	return ev.TargetInfo != nil && ev.TargetInfo.Type == "iframe"
}

// filterFrame applies filter to the paused iframe ev attaches, makes its own
// workers and iframes start paused, and then lets it run. The iframe's context
// derives from parent, and ends with the iframe or with parent. If a step
// fails, the iframe stays paused: it never runs unfiltered.
func filterFrame(parent context.Context, logger *slog.Logger, ev *target.EventAttachedToTarget, filter frameFilter) {
	frameCtx, cancel := chromedp.NewContext(parent, chromedp.WithTargetID(ev.TargetInfo.TargetID))

	chromedp.ListenBrowser(frameCtx, func(browserEvent any) {
		if e, ok := browserEvent.(*target.EventTargetDestroyed); ok && e.TargetID == ev.TargetInfo.TargetID {
			// Not inline: cancel waits for commands this listener would block.
			go cancel()
		}
	})
	filter.listen(frameCtx)

	err := attachToPausedFrame(frameCtx)
	if err == nil {
		err = chromedp.Run(frameCtx, append([]chromedp.Action{
			network.Enable(),
			fetch.Enable(),
			pauseChildrenOnStart(),
		}, filter.setup...)...)
	}
	if err == nil && !filter.sessions.add(frameCtx) {
		// The tab is closing.
		return
	}
	if err == nil && ev.WaitingForDebugger {
		err = filter.resume(ev.SessionID)
	}

	switch {
	case err == nil:
		logger.DebugContext(parent, fmt.Sprintf("iframe '%s' filtered", gotenberg.RedactURL(ev.TargetInfo.URL)))
	case frameCtx.Err() == nil:
		logger.ErrorContext(parent, fmt.Sprintf("filter iframe '%s', it stays paused: %s", gotenberg.RedactURL(ev.TargetInfo.URL), err))
	}
}

// tabSessions holds the sessions of a tab that filter requests: the one of its
// page, and the one of each iframe [filterFrame] filtered.
type tabSessions struct {
	page context.Context
	// paused counts the requests Chromium holds until a filter answers.
	paused atomic.Int64

	mu      sync.Mutex
	frames  []context.Context
	blocked bool
}

// add holds the session of an iframe. It reports false once [tabSessions.block]
// was called: the iframe must not run.
func (s *tabSessions) add(frame context.Context) bool {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.blocked {
		return false
	}
	s.frames = append(s.frames, frame)

	return true
}

// tabBlockTimeout bounds how long [tabSessions.block] waits for a page or an
// iframe too busy to answer.
const tabBlockTimeout = time.Second

// tabSettleDelay is how long [tabSessions.block] gives the last requests to
// reach Chromium. It adds to every conversion.
const tabSettleDelay = 5 * time.Millisecond

// block makes the page and its iframes refuse every URL from now on, and waits
// for the answers to the requests Chromium already holds: it sends those left
// when their session ends. ctx bounds it, as tabBlockTimeout does.
func (s *tabSessions) block(ctx context.Context, logger *slog.Logger) {
	s.mu.Lock()
	s.blocked = true
	sessions := append([]context.Context{s.page}, s.frames...)
	s.mu.Unlock()

	ctx, cancel := context.WithTimeout(ctx, tabBlockTimeout)
	defer cancel()

	var wg sync.WaitGroup
	for _, session := range sessions {
		if session.Err() != nil {
			continue
		}
		wg.Go(func() {
			err := network.SetBlockedURLs([]string{"*"}).Do(cdp.WithExecutor(ctx, chromedp.FromContext(session).Target))
			if err != nil {
				logger.DebugContext(ctx, fmt.Sprintf("block the requests of a closing tab: %s", err))
			}
		})
	}
	wg.Wait()

	// A request sent just before the block may still be on its way to Chromium.
	ticker := time.NewTicker(tabSettleDelay)
	defer ticker.Stop()
	for {
		select {
		case <-ticker.C:
			if s.paused.Load() == 0 {
				return
			}
		case <-ctx.Done():
			return
		}
	}
}

// attachToPausedFrame opens the session of the iframe ctx targets. chromedp
// ends its attachment with a script, which an iframe without a document yet
// refuses: the session is then open all the same.
func attachToPausedFrame(ctx context.Context) error {
	err := chromedp.Run(ctx)
	if err != nil && chromedp.FromContext(ctx).Target == nil {
		return fmt.Errorf("attach: %w", err)
	}

	return nil
}
