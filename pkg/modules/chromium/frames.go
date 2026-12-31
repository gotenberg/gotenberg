package chromium

import (
	"context"
	"fmt"
	"log/slog"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	cdprotobrowser "github.com/chromedp/cdproto/browser"
	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/fetch"
	"github.com/chromedp/cdproto/inspector"
	"github.com/chromedp/cdproto/network"
	"github.com/chromedp/cdproto/page"
	"github.com/chromedp/cdproto/target"
	"github.com/chromedp/chromedp"

	"github.com/gotenberg/gotenberg/v9/pkg/gotenberg"
)

// Chromium may give an iframe a process of its own, such as a page from another
// site. [chromiumSwitches] turns off what does so, and an iframe that gets one all
// the same is a target: the Fetch domain of the page does not see its requests,
// and the outbound filters, the file:// prefixes, the extra HTTP headers, the
// user agent and the switch that turns JavaScript off would not apply to it.
// Gotenberg starts each one paused, sets it up as the page, and only then lets it
// run.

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
			enableNetwork(),
			fetch.Enable(),
			disableUnusedDomains(false),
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
// page, and the one of each iframe [filterFrame] filtered. It also holds those of
// the workers [lockWorker] locked, whose requests the session of their page or
// iframe filters.
type tabSessions struct {
	page context.Context
	// paused counts the requests Chromium holds until a filter answers.
	paused atomic.Int64
	// seen counts every request Chromium held so far.
	seen atomic.Int64
	// sharedContext tells that the tab shares its browser context with those of
	// other conversions.
	sharedContext bool

	mu      sync.Mutex
	frames  []context.Context
	workers []context.Context
	blocked bool
	// crashed holds the sessions whose process ended.
	crashed map[context.Context]bool
}

// isMainFrame reports whether frame is the main frame of the tab, which bears
// the ID of the tab's target. The frame of an iframe never does, even in a
// session of its own.
func (s *tabSessions) isMainFrame(frame cdp.FrameID) bool {
	targetID := tabTargetID(s.page)

	return targetID != "" && frame == cdp.FrameID(targetID)
}

// listenForCrash records the end of the process behind the session of ctx.
func (s *tabSessions) listenForCrash(ctx context.Context) {
	chromedp.ListenTarget(ctx, func(ev any) {
		if _, ok := ev.(*inspector.EventTargetCrashed); ok {
			s.mu.Lock()
			defer s.mu.Unlock()

			if s.crashed == nil {
				s.crashed = make(map[context.Context]bool)
			}
			s.crashed[ctx] = true
		}
	})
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

// addWorker holds the session of a worker, as [tabSessions.add] does for an
// iframe.
func (s *tabSessions) addWorker(worker context.Context) bool {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.blocked {
		return false
	}
	// A page may start and end many.
	s.workers = append(slices.DeleteFunc(s.workers, ended), worker)

	return true
}

// openWorkers returns the sessions of the workers that have not ended.
func (s *tabSessions) openWorkers() []context.Context {
	s.mu.Lock()
	defer s.mu.Unlock()

	return slices.DeleteFunc(slices.Clone(s.workers), ended)
}

// ended reports whether the session of ctx has ended.
func ended(ctx context.Context) bool {
	return ctx.Err() != nil
}

// open returns the sessions of the page and its iframes that have not ended, and
// whose process runs.
func (s *tabSessions) open() []context.Context {
	s.mu.Lock()
	defer s.mu.Unlock()

	var sessions []context.Context
	for _, session := range append([]context.Context{s.page}, s.frames...) {
		if session.Err() == nil && !s.crashed[session] {
			sessions = append(sessions, session)
		}
	}

	return sessions
}

// tabQuietDelay is how long [tabSessions.quiet] listens for requests. An
// ordinary tab closes sooner.
const tabQuietDelay = 50 * time.Millisecond

// kill ends the processes of the page and its iframes, and reports whether it
// did. A page in an endless loop answers neither [tabSessions.block] nor the
// request to close, and would hold its conversion until both time out. Chromium
// ends the process from outside the loop, while the filters are in place: no
// script is left to run once they are gone. Ending the loop alone would let the
// page send a request at that moment.
//
// It gives up with patience unless the page first falls silent, see
// [tabSessions.quiet]: a page that sends requests is busy, not stuck, and
// Chromium sends what it holds if the session ends first. It also does nothing
// in a shared browser context, where the tabs of two conversions may share a
// process. ctx bounds it once it started.
func (s *tabSessions) kill(ctx, patience context.Context, logger *slog.Logger) bool {
	if s.sharedContext {
		return false
	}

	for !s.quiet(patience) {
		if patience.Err() != nil {
			return false
		}
	}

	logger.DebugContext(ctx, "the tab is slow to close, end its processes")

	// An iframe ends before the page that holds it, whose end would take its
	// session, and its filters, away.
	for _, session := range slices.Backward(s.open()) {
		running := func() bool {
			return ctx.Err() == nil && slices.Contains(s.open(), session)
		}
		go func() {
			// Chromium answers only a refusal, such as for a navigation the
			// page started since the last stop: the process that would answer
			// otherwise is the one that ends.
			for running() {
				err := page.Crash().Do(cdp.WithExecutor(ctx, chromedp.FromContext(session).Target))
				if err != nil && running() {
					logger.DebugContext(ctx, fmt.Sprintf("end a process of a closing tab: %s", err))
					s.stopLoading(ctx, logger)
					time.Sleep(tabSettleDelay)
				}
			}
		}()
		for running() {
			time.Sleep(time.Millisecond)
		}
	}

	return true
}

// stopLoading cancels the navigations of the page and its iframes. Until a slow
// one ends, Chromium neither passes [tabSessions.block] on to the page nor
// accepts to end its process.
func (s *tabSessions) stopLoading(ctx context.Context, logger *slog.Logger) {
	err := page.StopLoading().Do(cdp.WithExecutor(ctx, chromedp.FromContext(s.page).Target))
	if err != nil {
		logger.DebugContext(ctx, fmt.Sprintf("stop loading a closing tab: %s", err))
	}
}

// quiet waits for tabQuietDelay, and reports whether Chromium held no
// request meanwhile. Chromium answers after the events it already queued, so
// that a burst of requests it has yet to report does not pass for silence.
func (s *tabSessions) quiet(ctx context.Context) bool {
	seen := s.seen.Load()

	select {
	case <-time.After(tabQuietDelay):
	case <-ctx.Done():
		return false
	}

	err := cdp.Execute(cdp.WithExecutor(ctx, chromedp.FromContext(s.page).Browser), cdprotobrowser.CommandGetVersion, nil, nil)

	return err == nil && s.paused.Load() == 0 && s.seen.Load() == seen
}

// tabBlockTimeout bounds how long [tabSessions.block] waits for a page or an
// iframe too busy to answer.
const tabBlockTimeout = time.Second

// tabSettleDelay is how long [tabSessions.block] gives the last requests to
// reach Chromium. It adds to every conversion.
const tabSettleDelay = 5 * time.Millisecond

// block makes the page, its iframes and their workers refuse every URL from now
// on, and waits for the answers to the requests Chromium already holds: it sends
// those left when their session ends. A stuck page does not answer:
// [tabSessions.kill] ends it instead, and block reports it. tabBlockTimeout
// bounds the wait for the page, and ctx the one for its requests: a page that
// still sends some when ctx ends must not close, see [closeTab].
func (s *tabSessions) block(ctx context.Context, logger *slog.Logger) (killed bool) {
	s.mu.Lock()
	s.blocked = true
	s.mu.Unlock()

	blockCtx, cancel := context.WithTimeout(ctx, tabBlockTimeout)
	defer cancel()
	answerCtx, answerCancel := context.WithCancel(blockCtx)
	defer answerCancel()

	if s.page.Err() == nil {
		s.stopLoading(blockCtx, logger)
	}

	kill := make(chan bool, 1)
	go func() {
		done := s.kill(ctx, answerCtx, logger)
		kill <- done
		if done {
			// A process that ended answers nothing.
			answerCancel()
		}
	}()

	var wg sync.WaitGroup
	for _, session := range append(s.open(), s.openWorkers()...) {
		wg.Go(func() {
			// A session that ends meanwhile, as that of a worker the page
			// terminates, answers nothing.
			sessionCtx, sessionCancel := context.WithCancel(answerCtx)
			defer sessionCancel()
			defer context.AfterFunc(session, sessionCancel)()

			err := network.SetBlockedURLs([]string{"*"}).Do(cdp.WithExecutor(sessionCtx, chromedp.FromContext(session).Target))
			if err != nil {
				logger.DebugContext(ctx, fmt.Sprintf("block the requests of a closing tab: %s", err))
			}
		})
	}
	wg.Wait()

	// Either no kill starts from here on, or the tab closes after it.
	answered := blockCtx.Err() == nil
	answerCancel()
	killed = <-kill

	if killed || !answered {
		// Nothing tells the last request of a page that did not answer, and
		// what it sent before its end may take longer to reach Chromium when
		// it kept the processor busy.
		for ctx.Err() == nil && !s.quiet(ctx) {
		}
		return killed
	}

	// The end of a session lifts its block, a moment before the page ends: a
	// frozen page runs no script then.
	if s.page.Err() == nil {
		err := page.SetWebLifecycleState(page.SetWebLifecycleStateStateFrozen).Do(cdp.WithExecutor(ctx, chromedp.FromContext(s.page).Target))
		if err != nil {
			logger.DebugContext(ctx, fmt.Sprintf("freeze a closing tab: %s", err))
		}
	}

	// A request sent just before the block may still be on its way to Chromium.
	ticker := time.NewTicker(tabSettleDelay)
	defer ticker.Stop()
	for {
		select {
		case <-ticker.C:
			if s.paused.Load() == 0 {
				return false
			}
		case <-ctx.Done():
			return false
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
