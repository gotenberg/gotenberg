package chromium

import (
	"context"
	"fmt"
	"log/slog"

	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/log"
	"github.com/chromedp/cdproto/network"
	"github.com/chromedp/cdproto/runtime"
	"github.com/chromedp/cdproto/target"
	"github.com/chromedp/chromedp"

	"github.com/gotenberg/gotenberg/v9/pkg/gotenberg"
)

// Web workers are targets of their own. No fetch.EventRequestPaused listener
// sees what they load, and the Fetch domain does not exist on them, so with
// --chromium-allow-file-access-from-files (CHROMIUM_ALLOW_FILE_ACCESS_FROM_FILES)
// a worker could read any file:// URL, out of reach of the per-request
// file:// prefixes. Gotenberg starts every worker paused, blocks file:// URLs
// on it, and only then lets it run. A worker never needs a file:// URL: one
// that a file:// page starts without that flag cannot read file:// URLs
// anyway, nor can one that a network page starts. So the lock applies
// whatever the flags.

// childTargets selects the targets a page, an iframe or a worker starts that
// run scripts out of reach of its Fetch domain: dedicated workers, and iframes
// with a process of their own. Any other child target is not auto-attached, as
// it would wait for a debugger that never resumes it.
var childTargets = target.Filter{{Type: "worker"}, {Type: "iframe"}, {Exclude: true}}

// browserWorkers selects the workers no page owns: shared and service
// workers. The browser session auto-attaches them.
var browserWorkers = target.Filter{{Type: "shared_worker"}, {Type: "service_worker"}, {Exclude: true}}

// pauseChildrenOnStart makes the [childTargets] of the target ctx runs against
// start paused, so that [lockWorker] and [filterFrame] get to each before it
// runs. It replaces chromedp's auto-attach of the target, which lets them run
// at once.
func pauseChildrenOnStart() chromedp.Action {
	return target.SetAutoAttach(true, true).WithFlatten(true).WithFilter(childTargets)
}

// pauseChildrenActionFunc runs [pauseChildrenOnStart] on the page, before it
// navigates.
func pauseChildrenActionFunc(logger *slog.Logger) chromedp.ActionFunc {
	return func(ctx context.Context) error {
		logger.DebugContext(ctx, "start workers and iframes paused")

		err := pauseChildrenOnStart().Do(ctx)
		if err != nil {
			return fmt.Errorf("start workers and iframes paused: %w", err)
		}

		return nil
	}
}

// lockBrowserWorkers makes Chromium start shared and service workers paused,
// and locks each with [lockWorker] for as long as browserCtx lives. ctx
// bounds the command.
func lockBrowserWorkers(ctx, browserCtx context.Context, logger *slog.Logger) error {
	c := chromedp.FromContext(browserCtx)
	if c == nil || c.Browser == nil {
		return fmt.Errorf("lock workers: %w", chromedp.ErrInvalidContext)
	}

	chromedp.ListenBrowser(browserCtx, func(ev any) {
		if e, ok := ev.(*target.EventAttachedToTarget); ok && isPausedWorker(e) {
			go lockWorker(browserCtx, logger, e.TargetInfo, nil)
		}
	})

	err := target.SetAutoAttach(true, true).WithFlatten(true).WithFilter(browserWorkers).Do(cdp.WithExecutor(ctx, c.Browser))
	if err != nil {
		return fmt.Errorf("start shared and service workers paused: %w", err)
	}

	return nil
}

// listenForWorkers locks with [lockWorker] every worker the target of ctx
// starts paused, see [pauseChildrenOnStart]. sessions holds each one.
func listenForWorkers(ctx context.Context, logger *slog.Logger, sessions *tabSessions) {
	chromedp.ListenTarget(ctx, func(ev any) {
		if e, ok := ev.(*target.EventAttachedToTarget); ok && isPausedWorker(e) {
			go lockWorker(ctx, logger, e.TargetInfo, sessions)
		}
	})
}

// isPausedWorker reports whether ev attaches a worker that waits for a
// debugger. A target Gotenberg attaches to itself never waits, so locking a
// worker does not lock it again.
func isPausedWorker(ev *target.EventAttachedToTarget) bool {
	if !ev.WaitingForDebugger || ev.TargetInfo == nil {
		return false
	}

	switch ev.TargetInfo.Type {
	case "worker", "shared_worker", "service_worker":
		return true
	default:
		return false
	}
}

// lockWorker blocks file:// URLs on the paused worker info names, makes its
// own dedicated workers start paused, and then lets it run. The worker's
// context derives from parent, and ends with the worker or with parent. If a
// step fails, the worker stays paused: it never runs unlocked. sessions, nil
// for a worker no page owns, holds the worker until its tab closes.
func lockWorker(parent context.Context, logger *slog.Logger, info *target.Info, sessions *tabSessions) {
	workerCtx, cancel := chromedp.NewContext(parent, chromedp.WithTargetID(info.TargetID))

	chromedp.ListenBrowser(workerCtx, func(ev any) {
		if e, ok := ev.(*target.EventTargetDestroyed); ok && e.TargetID == info.TargetID {
			// Not inline: cancel waits for commands this listener would block.
			go cancel()
		}
	})
	listenForWorkers(workerCtx, logger, sessions)

	err := chromedp.Run(workerCtx,
		enableNetwork(),
		network.SetBlockedURLs([]string{"file://*"}),
		// Nothing reads what a worker logs, see [disableUnusedDomains]. The
		// other domains do not exist on it.
		log.Disable(),
		runtime.Disable(),
		pauseChildrenOnStart(),
	)
	if err == nil && sessions != nil && !sessions.addWorker(workerCtx) {
		// The tab is closing.
		return
	}
	if err == nil {
		err = chromedp.Run(workerCtx, runtime.RunIfWaitingForDebugger())
	}
	if err != nil {
		if parent.Err() == nil {
			logger.ErrorContext(parent, fmt.Sprintf("lock %s '%s', it stays paused: %s", info.Type, gotenberg.RedactURL(info.URL), err))
		}
		return
	}

	logger.DebugContext(parent, fmt.Sprintf("%s '%s' locked out of file:// URLs", info.Type, gotenberg.RedactURL(info.URL)))
}
