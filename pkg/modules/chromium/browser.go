package chromium

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	cdprotobrowser "github.com/chromedp/cdproto/browser"
	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/fetch"
	"github.com/chromedp/cdproto/target"
	"github.com/chromedp/chromedp"
	"github.com/shirou/gopsutil/v4/process"

	"github.com/gotenberg/gotenberg/v9/pkg/gotenberg"
	"github.com/gotenberg/gotenberg/v9/pkg/modules/api"
)

// chromiumDisableFeatures is the value of Chromium's --disable-features
// switch.
//
// It restates the "site-per-process,Translate,BlinkGenPropertyTrees" default
// from chromedp.DefaultExecAllocatorOptions (chromedp v0.14.2) on purpose:
// [chromiumSwitches] keys the switches by name, as chromedp does, so this
// value replaces chromedp's instead of merging with it. Revisit this list when
// bumping chromedp.
//
// WebUIOmniboxPopup and WebUIOmniboxAimPopup became enabled by default in
// Chromium 151.0.7922.132. Their presenters build the address-bar popup WebUI
// at browser start, headless included, which leaves a renderer process holding
// ~85 MB of anonymous memory for a UI a PDF service can never show. Chromium
// silently ignores feature names it does not know, so both stay harmless on
// older builds (they exist but default to disabled on the Chromium pinned for
// ppc64el) and once upstream eventually removes them.
// See https://github.com/gotenberg/gotenberg/issues/1656.
//
// OptimizationHints, OptimizationTargetPrediction and
// NetworkTimeServiceQuerying make Chromium call Google services at every
// start, which helps no conversion and logs blocked CONNECTs in locked-down
// deployments.
// See https://github.com/gotenberg/gotenberg/issues/1706.
//
// SpareRendererForSitePerProcess makes Chromium start a renderer ahead of the
// next page, in the browser context of each conversion, which opens none.
//
// IsolateSandboxedIframes would give a sandboxed srcdoc iframe a process of its
// own, which Chromium does not start paused: it would run before its filters,
// see [filterFrame].
//
// DefaultSiteInstanceGroups would give a process of its own to a web page in an
// iframe of a page loaded from a file:// URL, as the HTML and Markdown routes
// load theirs. The headless shell prints an iframe of another process blank.
//
// FetchLaterAPI would let a page leave a request for the moment it goes away,
// when its filters go too.
const chromiumDisableFeatures = "site-per-process,DefaultSiteInstanceGroups,IsolateSandboxedIframes,FetchLaterAPI,Translate,BlinkGenPropertyTrees,WebUIOmniboxPopup,WebUIOmniboxAimPopup,OptimizationHints,OptimizationTargetPrediction,NetworkTimeServiceQuerying,SpareRendererForSitePerProcess"

// chromiumGaiaUrl replaces Chromium's Google sign-in URL with a closed
// loopback port. No feature switch stops the ListAccounts calls Chromium
// makes at every start, so they now fail locally instead of reaching Google.
// See https://github.com/gotenberg/gotenberg/issues/1706.
const chromiumGaiaUrl = "http://127.0.0.1:9"

type browser interface {
	gotenberg.Process
	pdf(ctx context.Context, logger *slog.Logger, url, outputPath string, options PdfOptions, aggregate *networkAggregate) error
	screenshot(ctx context.Context, logger *slog.Logger, url, outputPath string, options ScreenshotOptions, aggregate *networkAggregate) error
}

type browserArguments struct {
	// Executor args.
	binPath string
	// maxMemory is the anonymous resident memory, in bytes, Chromium may
	// hold while it converts, 0 for no limit (see --chromium-max-memory).
	maxMemory                gotenberg.Limit
	allowInsecureLocalhost   bool
	ignoreCertificateErrors  bool
	disableWebSecurity       bool
	allowFileAccessFromFiles bool
	hostResolverRules        string
	hostRules                hostResolverRules
	proxyServer              string
	wsUrlReadTimeout         time.Duration
	hyphenDataDirPath        string
	// policies are Chromium's managed policies, nil for none. Every Chromium
	// gets their certificates in an NSS database: see [prepareChromiumHome].
	policies *policySource
	// debugProtocol logs every DevTools Protocol message, which carries URLs,
	// cookies and header values whole.
	debugProtocol bool

	// Tasks specific.
	outbound             gotenberg.OutboundPolicy
	sharedBrowserContext bool
	clearCache           bool
	clearCookies         bool
	clearStorage         bool
	disableJavaScript    bool
}

// sharesBrowserContext reports whether a conversion with options runs in the
// browser context every conversion shares. In that context, iframes of the same
// site share a process whatever their tab, and a process has one time zone and
// one locale: a conversion that sets them gets a context of its own.
func (a browserArguments) sharesBrowserContext(options Options) bool {
	return a.sharedBrowserContext && options.Timezone == "" && options.Locale == ""
}

// restrictsNetwork reports whether the outbound policy can reject a network
// URL. The default deny-list only rejects file:// URLs, so it does not count.
func (a browserArguments) restrictsNetwork() bool {
	return a.outbound.RestrictsNetwork(defaultDenyListPattern)
}

// usesPinningProxy reports whether Chromium sends its traffic through the
// pinning proxy. An operator egress proxy set with --chromium-proxy-server
// takes its place.
func (a browserArguments) usesPinningProxy() bool {
	return a.proxyServer == ""
}

// hostMapping returns the --chromium-host-resolver-rules mapping that the
// outbound checks apply, or nil. Chromium hands every destination to the
// pinning proxy, so the rules must apply there. Behind the operator's proxy,
// Chromium keeps applying them itself.
func (a browserArguments) hostMapping() gotenberg.HostMapping {
	if !a.usesPinningProxy() || (len(a.hostRules.maps) == 0 && len(a.hostRules.excludes) == 0) {
		return nil
	}
	return a.hostRules.rewrite
}

type chromiumBrowser struct {
	initialCtx         context.Context
	ctx                context.Context
	cancelFunc         context.CancelFunc
	userProfileDirPath string
	// homeDirPath is the HOME of the Chromium that runs, "" when it keeps the
	// one of Gotenberg. Set by Start.
	homeDirPath string
	ctxMu       sync.RWMutex
	isStarted   atomic.Bool
	// lifecycleMu serializes Start and Stop, so that a shutdown never
	// interleaves with a restart on the shared pinning proxy.
	// See https://github.com/gotenberg/gotenberg/issues/1599.
	lifecycleMu sync.Mutex

	arguments    browserArguments
	fs           *gotenberg.FileSystem
	pinningProxy *gotenberg.OutboundProxy

	// pid is the browser process, which the memory watch reads with its
	// descendants, the renderers. Set by Start, under ctxMu.
	pid int
	// pipe carries the few commands chromedp cannot send. Set by Start, under
	// ctxMu.
	pipe *devToolsPipe
	// watchMu guards inFlight and stopWatching: the memory of Chromium is
	// watched while at least one conversion runs.
	watchMu      sync.Mutex
	inFlight     int
	stopWatching context.CancelFunc
	// memoryExceeded holds the memory Chromium held when the watch killed
	// it, 0 until then. Start resets it.
	memoryExceeded atomic.Uint64
}

func newChromiumBrowser(arguments browserArguments) browser {
	arguments.outbound.HostMapping = arguments.hostMapping()

	b := &chromiumBrowser{
		initialCtx:   context.Background(),
		arguments:    arguments,
		fs:           gotenberg.NewFileSystem(new(gotenberg.OsMkdirAll)),
		pinningProxy: gotenberg.NewOutboundProxy(gotenberg.OutboundProxyOptions{Policy: arguments.outbound}),
	}
	b.isStarted.Store(false)

	return b
}

func (b *chromiumBrowser) Start(ctx context.Context, logger *slog.Logger) (err error) {
	b.lifecycleMu.Lock()
	defer b.lifecycleMu.Unlock()

	err = ctx.Err()
	if err != nil {
		return fmt.Errorf("start browser: %w", err)
	}

	if b.isStarted.Load() {
		return errors.New("browser is already started")
	}

	debug := &debugLogger{logger: logger}
	b.userProfileDirPath = b.fs.NewDirPath()

	// See https://github.com/gotenberg/gotenberg/issues/1293.
	err = os.MkdirAll(b.userProfileDirPath, 0o755)
	if err != nil {
		return fmt.Errorf("could not create user profile directory: %w", err)
	}

	// Stop only cleans up after a successful start, and every supervisor retry
	// creates a new directory.
	defer func() {
		if err == nil {
			return
		}

		rmErr := removeUserProfile(b.userProfileDirPath, profileRemovalWait)
		if rmErr != nil {
			logger.ErrorContext(context.Background(), fmt.Sprintf("remove Chromium's user profile directory after a failed start: %s", rmErr))
		}
		b.userProfileDirPath = ""
		b.homeDirPath = ""
	}()

	err = os.Symlink(b.arguments.hyphenDataDirPath, fmt.Sprintf("%s/hyphen-data", b.userProfileDirPath))
	if err != nil {
		return fmt.Errorf("create symlink to hyphen-data directory: %w", err)
	}

	// --chromium-start-timeout bounds the start, from the certificates of the
	// managed policies to the DevTools handshake.
	// See https://github.com/gotenberg/gotenberg/issues/524.
	startCtx, cancelStartTimeout := context.WithTimeout(ctx, b.arguments.wsUrlReadTimeout)
	defer cancelStartTimeout()

	err = b.applyPolicies(startCtx, logger)
	if err != nil {
		return fmt.Errorf("apply Chromium's managed policies: %w", err)
	}

	// The pinning proxy starts first, as Chromium's switches name its address.
	if b.arguments.usesPinningProxy() {
		err = b.pinningProxy.Start(logger.With(slog.String("logger", "pinning-proxy")))
		if err != nil {
			return fmt.Errorf("start pinning proxy: %w", err)
		}

		// Tear it down on a failed start so a supervisor retry can re-bind.
		// See https://github.com/gotenberg/gotenberg/issues/1559.
		defer func() {
			if err == nil {
				return
			}

			stopErr := b.stopPinningProxy()
			if stopErr != nil {
				logger.ErrorContext(context.Background(), fmt.Sprintf("stop pinning proxy after failed start: %s", stopErr))
			}
		}()
	}

	process, err := b.launch(logger, debug)
	if err != nil {
		return fmt.Errorf("launch Chromium: %w", err)
	}

	// Until the start succeeds, its context may abort it.
	abortStart := context.AfterFunc(startCtx, process.stop)
	defer func() {
		if err == nil {
			return
		}

		abortStart()
		process.stop()
		<-process.exited

		if ctx.Err() != nil {
			err = fmt.Errorf("start Chromium: %w: %w", ctx.Err(), err)
			return
		}
		if errors.Is(startCtx.Err(), context.DeadlineExceeded) {
			err = &gotenberg.StartTimeoutError{Engine: "chromium", Limit: b.arguments.wsUrlReadTimeout, Err: err}
			return
		}
		err = fmt.Errorf("start Chromium: %w", err)
	}()

	initialPage, err := process.pipe.initialPage()
	if err != nil {
		return fmt.Errorf("discover the initial page: %w", process.exitError(startCtx, err))
	}

	deadline, _ := startCtx.Deadline()
	bridge, err := newDevToolsBridge(process.pipe, deadline)
	if err != nil {
		return fmt.Errorf("bridge DevTools: %w", err)
	}
	// Nothing listens anymore once the start is over.
	defer bridge.closeListener()

	// The browser outlives the start, so its context derives from the
	// process's, which derives from initialCtx.
	allocatorCtx, allocatorCancel := chromedp.NewRemoteAllocator(process.ctx, bridge.url(), chromedp.NoModifyURL)
	contextOpts := []chromedp.ContextOption{
		chromedp.WithTargetID(initialPage),
		chromedp.WithErrorf(func(format string, v ...any) {
			if format == "executor for %q doesn't exist" {
				// The end of a session chromedp does not drive: the browser
				// session auto-attaches shared and service workers, see
				// lockBrowserWorkers, and chromedp drives a session of its
				// own to each.
				debug.Printf(format, v...)
				return
			}
			// chromedp's default.
			log.Printf("ERROR: "+format, v...)
		}),
	}
	if b.arguments.debugProtocol {
		contextOpts = append(contextOpts, chromedp.WithDebugf(debug.Printf))
	}
	browserCtx, cancel := chromedp.NewContext(allocatorCtx, contextOpts...)
	// chromedp cancels browserCtx when it loses the connection, but does not
	// kill a process it did not start.
	stopKillOnLostConnection := context.AfterFunc(browserCtx, process.stop)
	stop := func() {
		// chromedp first detaches from the tab over the live connection.
		stopKillOnLostConnection()
		cancel()
		allocatorCancel()
		process.stop()
		<-process.exited
	}

	err = chromedp.Run(browserCtx)
	if err == nil {
		err = lockBrowserWorkers(startCtx, browserCtx, logger)
	}
	if err == nil && !abortStart() {
		// startCtx was done right as Chromium came up: the browser is going
		// down.
		err = startCtx.Err()
	}
	if err != nil {
		stop()
		return fmt.Errorf("connect to Chromium: %w", process.exitError(startCtx, err))
	}

	b.ctxMu.Lock()
	defer b.ctxMu.Unlock()

	// We have to keep the context around, as we need it to create new tabs
	// later.
	b.ctx = browserCtx
	b.cancelFunc = stop
	b.pid = process.cmd.Process.Pid
	b.pipe = process.pipe
	b.memoryExceeded.Store(0)
	b.isStarted.Store(true)

	return nil
}

// applyPolicies gives the Chromium that starts a home directory with the
// certificates of the managed policies. It reads the policy files again if they
// changed: the headless shell reads the certificates once, so a policy file that
// changes applies to the next Chromium.
func (b *chromiumBrowser) applyPolicies(ctx context.Context, logger *slog.Logger) error {
	b.homeDirPath = ""

	source := b.arguments.policies
	if source == nil {
		return nil
	}

	changed, err := source.refresh(ctx)
	if err != nil {
		logger.WarnContext(ctx, fmt.Sprintf("read Chromium's managed policies again: %s; Chromium keeps the certificates of the last read; check the directory at CHROMIUM_MANAGED_POLICIES_DIR_PATH", err))
	}

	if changed {
		logger.InfoContext(ctx, "Chromium's managed policies changed")

		for _, warning := range source.policies.warnings() {
			logger.WarnContext(ctx, warning)
		}
	}

	if source.database == nil {
		return nil
	}

	logger.DebugContext(ctx, fmt.Sprintf("hand Chromium %d certificate(s) of the managed policies", len(source.policies.certificates)))

	homeDirPath := filepath.Join(b.userProfileDirPath, chromiumHomeDirName)

	err = prepareChromiumHome(homeDirPath, source.database)
	if err != nil {
		return fmt.Errorf("prepare Chromium's home directory: %w", err)
	}

	b.homeDirPath = homeDirPath

	return nil
}

// chromiumProcess is a Chromium process Gotenberg drives over
// --remote-debugging-pipe.
type chromiumProcess struct {
	cmd  *exec.Cmd
	pipe *devToolsPipe
	// ctx is done once the process must go: stop kills it then.
	ctx  context.Context
	stop context.CancelFunc
	// exited is closed once the process has exited, after which waitErr
	// holds how.
	exited  chan struct{}
	waitErr error
}

// launch starts Chromium with the switches of [chromiumSwitches]. Its output
// goes to the debug logs. The process lives until its stop function is
// called, or Gotenberg exits.
func (b *chromiumBrowser) launch(logger *slog.Logger, debug *debugLogger) (*chromiumProcess, error) {
	proxyServer := b.arguments.proxyServer
	if b.arguments.usesPinningProxy() {
		proxyServer = "http://" + b.pinningProxy.Addr()
	}

	pipe, chromiumEnds, err := newDevToolsPipe()
	if err != nil {
		return nil, fmt.Errorf("create DevTools pipe: %w", err)
	}

	output, chromiumOutput, err := os.Pipe()
	if err != nil {
		pipe.close()
		closeFiles(chromiumEnds...)
		return nil, fmt.Errorf("create output pipe: %w", err)
	}

	cmd := exec.Command(b.arguments.binPath, chromiumSwitches(b.arguments, b.userProfileDirPath, proxyServer)...) //nolint:gosec
	cmd.ExtraFiles = chromiumEnds
	cmd.Stdout = chromiumOutput
	cmd.Stderr = chromiumOutput
	// The profile directory goes with Chromium, and the dumps with it.
	cmd.Env = append(os.Environ(), "BREAKPAD_DUMP_LOCATION="+crashDumpsDirPath(b.userProfileDirPath))
	if b.homeDirPath != "" {
		// Chromium opens the NSS database of its home directory: see
		// [prepareChromiumHome].
		cmd.Env = append(cmd.Env, chromiumHomeEnvironment(b.homeDirPath)...)
	}
	setParentDeathSignal(cmd)

	err = os.MkdirAll(crashDumpsDirPath(b.userProfileDirPath), 0o700)
	if err != nil {
		pipe.close()
		closeFiles(append(chromiumEnds, output, chromiumOutput)...)
		return nil, fmt.Errorf("create crash dumps directory: %w", err)
	}

	logger.DebugContext(context.Background(), fmt.Sprintf("start Chromium: %s", strings.Join(cmd.Args, " ")))

	err = cmd.Start()
	if err == nil {
		limitErr := disableCoreDumps(cmd.Process.Pid)
		if limitErr != nil {
			logger.WarnContext(context.Background(), limitErr.Error())
		}
	}
	// Chromium holds its own copies now.
	closeFiles(append(chromiumEnds, chromiumOutput)...)
	if err != nil {
		pipe.close()
		closeFiles(output)
		return nil, fmt.Errorf("start Chromium: %w", err)
	}

	go func() {
		_, _ = io.Copy(debug, output)
		closeFiles(output)
	}()

	processCtx, stop := context.WithCancel(b.initialCtx)
	process := &chromiumProcess{
		cmd:    cmd,
		pipe:   pipe,
		ctx:    processCtx,
		stop:   stop,
		exited: make(chan struct{}),
	}

	go func() {
		process.waitErr = cmd.Wait()
		pipe.close()
		close(process.exited)
		// chromedp would first read all that Chromium left behind, and only
		// then notice the lost connection.
		stop()
	}()

	context.AfterFunc(processCtx, func() {
		err := cmd.Process.Kill()
		if err != nil && !errors.Is(err, os.ErrProcessDone) {
			logger.ErrorContext(context.Background(), fmt.Sprintf("kill Chromium: %s", err))
		}
		pipe.close()
	})

	return process, nil
}

// crashDumpsDirPath returns the directory Chromium writes its crash dumps to.
func crashDumpsDirPath(userProfileDirPath string) string {
	return filepath.Join(userProfileDirPath, "crashes")
}

// removeCrashDumps removes what the processes [tabSessions.kill] ended left
// behind. Chromium reports the end of a process once its dump is complete.
func (b *chromiumBrowser) removeCrashDumps(logger *slog.Logger) {
	// The pattern is valid: Glob has no other error.
	dumps, _ := filepath.Glob(filepath.Join(crashDumpsDirPath(b.userProfileDirPath), "*", "*.dmp"))
	for _, dump := range dumps {
		err := os.Remove(dump)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			logger.ErrorContext(context.Background(), fmt.Sprintf("remove a Chromium crash dump: %s", err))
		}
	}
}

// exitError adds to err, an error the start ran into, its cause: the start
// ran out of time, or Chromium exited.
func (p *chromiumProcess) exitError(startCtx context.Context, err error) error {
	select {
	case <-p.exited:
		if startCtx.Err() == nil {
			return fmt.Errorf("Chromium exited (%v): %w", p.waitErr, err)
		}
	case <-startCtx.Done():
	}

	return fmt.Errorf("%w: %w", startCtx.Err(), err)
}

// chromiumSwitches returns the command line Gotenberg starts Chromium with.
// proxyServer is the address of the proxy Chromium sends its traffic to.
func chromiumSwitches(arguments browserArguments, userProfileDirPath, proxyServer string) []string {
	// A string value gives --name=value, true gives --name, and false leaves
	// the switch out.
	switches := map[string]any{
		// The switches of chromedp.DefaultExecAllocatorOptions (chromedp
		// v0.14.2), which Gotenberg keeps while it starts Chromium itself.
		// Revisit this list when bumping chromedp.
		//
		// All but disable-popup-blocking: a popup is a page of its own, never
		// part of the PDF, and no filter sees what it loads. Without a user to
		// click, Chromium's popup blocker refuses them all.
		"no-first-run":                           true,
		"no-default-browser-check":               true,
		"headless":                               true,
		"hide-scrollbars":                        true,
		"mute-audio":                             true,
		"disable-background-networking":          true,
		"enable-features":                        "NetworkService,NetworkServiceInProcess",
		"disable-background-timer-throttling":    true,
		"disable-backgrounding-occluded-windows": true,
		"disable-breakpad":                       true,
		"disable-client-side-phishing-detection": true,
		"disable-default-apps":                   true,
		"disable-dev-shm-usage":                  true,
		"disable-extensions":                     true,
		"disable-hang-monitor":                   true,
		"disable-ipc-flooding-protection":        true,
		"disable-prompt-on-repost":               true,
		"disable-renderer-backgrounding":         true,
		"disable-sync":                           true,
		"force-color-profile":                    "srgb",
		"metrics-recording-only":                 true,
		"safebrowsing-disable-auto-update":       true,
		"enable-automation":                      true,
		"password-store":                         "basic",
		"use-mock-keychain":                      true,

		// Gotenberg's own.
		"no-sandbox": true,
		// The headless shell hints fonts in full by default, which moves letters:
		// see https://github.com/puppeteer/puppeteer/issues/2410. Chromium
		// ignores this switch, and hints them slightly, as fontconfig says.
		"font-render-hinting": "slight",
		"user-data-dir":       userProfileDirPath,
		// See https://github.com/gotenberg/gotenberg/issues/831.
		"disable-pdf-tagging": true,
		// See https://github.com/gotenberg/gotenberg/issues/1177.
		"no-zygote": true,
		// See https://github.com/gotenberg/gotenberg/issues/1293.
		"disable-component-update": false,
		// See https://github.com/gotenberg/gotenberg/issues/1656.
		"disable-features": chromiumDisableFeatures,
		// A web page may ask for a process of its own with a header, such as
		// Origin-Agent-Cluster, whatever the features above. In an iframe, its
		// requests must pass the filters even when the page removes the iframe,
		// which ends the session that filters such a process.
		"disable-site-isolation-trials": true,
		// See https://github.com/gotenberg/gotenberg/issues/1706.
		"gaia-url": chromiumGaiaUrl,
		// WebRTC sends UDP packets to any address a page names, and no proxy
		// sees them: neither the pinning proxy nor the operator's could apply
		// its rules. Chromium then sends none, and connects to a TURN server
		// over TCP, through the proxy.
		"webrtc-ip-handling-policy": "disable_non_proxied_udp",
		// The same policy under the name the headless shell reads. Each
		// browser ignores the switch of the other.
		"force-webrtc-ip-handling-policy": "disable_non_proxied_udp",
		// The headless shell has no popup blocker: it refuses every new
		// window with this switch, which Chromium ignores.
		"block-new-web-contents": true,
		// The languages Chromium asks for by default. The headless shell has
		// none: it sends no Accept-Language header without this switch. The
		// locale form field and the extra HTTP headers still win.
		"accept-lang": "en-US,en",
		// DevTools over file descriptors 3 and 4, and no port: see
		// [devToolsPipe].
		"remote-debugging-pipe": true,
	}

	if arguments.allowInsecureLocalhost {
		// See https://github.com/gotenberg/gotenberg/issues/488.
		switches["allow-insecure-localhost"] = true
	}

	if arguments.ignoreCertificateErrors {
		switches["ignore-certificate-errors"] = true
	}

	if arguments.disableWebSecurity {
		switches["disable-web-security"] = true
	}

	if arguments.allowFileAccessFromFiles {
		// See https://github.com/gotenberg/gotenberg/issues/356.
		switches["allow-file-access-from-files"] = true
	}

	if arguments.hostResolverRules != "" && !arguments.usesPinningProxy() {
		// Behind the pinning proxy, Chromium resolves nothing but the proxy
		// itself, and would apply a rule such as "MAP * ~NOTFOUND" to its
		// 127.0.0.1 address. The pinning proxy applies the rules instead.
		// See https://github.com/gotenberg/gotenberg/issues/488.
		switches["host-resolver-rules"] = arguments.hostResolverRules
	}

	if proxyServer != "" {
		// Default: route Chromium through the internal pinning proxy so that
		// Chromium never performs its own DNS lookup for the navigation URL
		// or any sub-resource. The proxy resolves and validates each URL
		// once per request and dials the pinned IP, closing the DNS
		// rebinding window between Gotenberg's validation and Chromium's
		// connect.
		//
		// The operator's egress proxy, set with --chromium-proxy-server,
		// takes its place: that proxy owns outbound safety, and routing
		// through an internal proxy would override it. Custom host-resolver
		// mappings keep the pinning proxy, which applies them, so that the
		// outbound policy still covers WebSocket handshakes. Without it,
		// nothing could block those.
		// See https://github.com/gotenberg/gotenberg/issues/376.
		switches["proxy-server"] = proxyServer
	}

	if arguments.usesPinningProxy() && (arguments.restrictsNetwork() || arguments.hostMapping() != nil) {
		// Chromium implicitly bypasses the proxy for loopback and
		// link-local destinations. A WebSocket handshake is never surfaced
		// as a fetch.EventRequestPaused, so listenForEventRequestPaused
		// cannot filter it; the pinning proxy is the only layer that sees
		// it. Left alone, a page could open a WebSocket to 127.0.0.1, ::1,
		// localhost, or the link-local cloud metadata endpoint
		// (169.254.169.254) and reach it unfiltered. "<-loopback>" removes
		// the implicit bypass so those handshakes also traverse the
		// pinning proxy and are judged by the outbound policy like
		// every other request.
		//
		// Gated on a policy that can reject a network URL: without one,
		// loopback is not restricted, and routing it through the proxy
		// would only turn a refused loopback sub-resource into a 502
		// response instead of a loading failure. Host-resolver mappings
		// also need it, since a rule may send "localhost" elsewhere and
		// only the proxy applies the rules.
		switches["proxy-bypass-list"] = "<-loopback>"
	}

	args := make([]string, 0, len(switches)+1)
	for name, value := range switches {
		switch value := value.(type) {
		case string:
			args = append(args, fmt.Sprintf("--%s=%s", name, value))
		case bool:
			if value {
				args = append(args, "--"+name)
			}
		}
	}
	slices.Sort(args)

	// The first tab opens on a blank page, which --no-first-run alone does
	// not ensure.
	return append(args, "about:blank")
}

// closeFiles closes files, ignoring errors: callers close copies another
// process holds, or ends they no longer read.
func closeFiles(files ...*os.File) {
	for _, f := range files {
		_ = f.Close()
	}
}

const (
	// profileRemovalWait is how long a stop waits for the removal of the user
	// profile directory, which takes less than 100 ms on an idle machine.
	profileRemovalWait = 500 * time.Millisecond

	// profileRemovalTimeout is how long the removal is tried.
	profileRemovalTimeout = 10 * time.Second
)

// removeUserProfile removes the user profile directory at path once every
// process of its Chromium is gone, which it kills. It tries for timeout.
//
// The browser process is not the last to go. The network service writes its
// state to the directory when it loses the browser, and the crash handler,
// which is no child of the browser, creates its folder again.
func removeUserProfile(path string, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)

	for {
		var err error
		running := killProfileProcesses(path)
		if running > 0 {
			err = fmt.Errorf("%d process(es) of Chromium still running", running)
		} else {
			err = os.RemoveAll(path)
			if err == nil {
				return nil
			}
		}

		if time.Now().After(deadline) {
			// What a process that does not die holds may still go.
			return errors.Join(err, os.RemoveAll(path))
		}

		time.Sleep(5 * time.Millisecond)
	}
}

// killProfileProcesses kills the processes of the Chromium whose user profile
// directory is at path, and returns how many it found. All of them, the crash
// handler included, name the directory in their command line. A process that
// ended but that nothing reaped has no command line anymore.
func killProfileProcesses(path string) int {
	processes, err := process.Processes()
	if err != nil {
		// Without the list, the removal is still worth trying.
		return 0
	}

	running := 0
	for _, p := range processes {
		cmdline, err := p.Cmdline()
		if err != nil || !strings.Contains(cmdline, path) {
			continue
		}

		running++
		// A failure shows in the next count.
		_ = p.Kill()
	}

	return running
}

func (b *chromiumBrowser) Stop(logger *slog.Logger) error {
	b.lifecycleMu.Lock()
	defer b.lifecycleMu.Unlock()

	if !b.isStarted.Load() {
		// No big deal? Like calling cancel twice.
		return nil
	}

	// Always remove the user profile directory created by Chromium. Gotenberg
	// may exit right after this stop, so it waits for the removal, but not for
	// long: past [profileRemovalWait], the removal goes on alone.
	defer func(userProfileDirPath string, stoppedAt time.Time) {
		removed := make(chan struct{})
		go func() {
			defer close(removed)

			err := removeUserProfile(userProfileDirPath, profileRemovalTimeout)
			if err != nil {
				logger.ErrorContext(context.Background(), fmt.Sprintf("remove Chromium's user profile directory: %s", err))
			} else {
				logger.DebugContext(context.Background(), fmt.Sprintf("'%s' Chromium's user profile directory removed", userProfileDirPath))
			}

			// Also, remove Chromium-specific files in the temporary directory.
			// Chromium names them org.chromium.Chromium.XXXXXX; older
			// releases prefixed a dot.
			err = gotenberg.GarbageCollect(context.Background(), logger, os.TempDir(), []string{"org.chromium.Chromium.*", ".org.chromium.Chromium.*", "com.google.Chrome.*", ".com.google.Chrome.*"}, stoppedAt)
			if err != nil {
				logger.ErrorContext(context.Background(), err.Error())
			}
		}()

		select {
		case <-removed:
		case <-time.After(profileRemovalWait):
			logger.DebugContext(context.Background(), "Chromium's user profile directory takes long to remove, do not wait for it")
		}
	}(b.userProfileDirPath, time.Now())

	b.ctxMu.Lock()
	defer b.ctxMu.Unlock()

	b.cancelFunc()
	b.ctx = nil
	b.userProfileDirPath = ""
	b.homeDirPath = ""
	b.isStarted.Store(false)

	// Stop the pinning proxy after Chromium shutdown so that any
	// in-flight requests Chromium issues during teardown complete. The
	// Stop call is a no-op when the proxy was not started (operator
	// configured --chromium-proxy-server or --chromium-host-resolver-rules).
	err := b.stopPinningProxy()
	if err != nil {
		logger.ErrorContext(context.Background(), fmt.Sprintf("stop pinning proxy: %s", err))
	}

	return nil
}

// stopPinningProxy stops the pinning proxy, giving its in-flight handlers a
// few seconds to complete.
func (b *chromiumBrowser) stopPinningProxy() error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	return b.pinningProxy.Stop(ctx)
}

func (b *chromiumBrowser) Healthy(logger *slog.Logger) bool {
	// Good to know: the supervisor does not call this method if no first start
	// or if the process is restarting.

	if !b.isStarted.Load() {
		// Non-started browser but not restarting?
		return false
	}

	b.ctxMu.RLock()
	defer b.ctxMu.RUnlock()

	if b.ctx == nil {
		// Stopped since the check above.
		return false
	}

	// Create a timeout based on the existing browser context (b.ctx).
	// IMPORTANT: We do NOT call chromedp.NewContext here.
	// We want to execute this against the main browser connection,
	// avoiding the creation of a new target (tab).
	ctx, cancel := context.WithTimeout(b.ctx, 5*time.Second)
	defer cancel()

	// Check if the browser is responsive by asking for its version.
	// This involves a simple JSON payload roundtrip over the websocket.
	// See https://github.com/gotenberg/gotenberg/issues/1169.
	err := chromedp.Run(ctx, chromedp.ActionFunc(func(ctx context.Context) error {
		_, _, _, _, _, err := cdprotobrowser.GetVersion().Do(ctx)
		return err
	}))
	if err != nil {
		logger.ErrorContext(context.Background(), fmt.Sprintf("browser health check failed: %s", err))
		return false
	}

	return true
}

func (b *chromiumBrowser) pdf(ctx context.Context, logger *slog.Logger, url, outputPath string, options PdfOptions, aggregate *networkAggregate) error {
	// Note: no error wrapping because it leaks on errors we want to display to
	// the end user.
	return b.do(ctx, logger, url, options.Options, aggregate, chromedp.Tasks{
		enableNetwork(),
		fetch.Enable(),
		disableUnusedDomains(b.readsConsole(options.Options)),
		pauseChildrenActionFunc(logger),
		clearCacheActionFunc(logger, b.arguments.clearCache),
		clearCookiesActionFunc(logger, b.arguments.clearCookies),
		clearStorageActionFunc(logger, b.arguments.clearStorage, url),
		disableJavaScriptActionFunc(logger, b.arguments.disableJavaScript),
		setCookiesActionFunc(logger, options.Cookies),
		userAgentOverride(logger, options.UserAgent, options.Locale),
		emulateTimezoneActionFunc(logger, options.Timezone),
		emulateLocaleActionFunc(logger, options.Locale),
		emulateMediaFeaturesActionFunc(logger, options.EmulatedMediaFeatures),
		setDeviceMetricsOverride(logger, pdfWindowWidth, pdfWindowHeight, options.DeviceScaleFactor),
		setFontFamiliesActionFunc(logger),
		navigateActionFunc(logger, url, options.SkipNetworkIdleEvent, options.SkipNetworkAlmostIdleEvent),
		hideDefaultWhiteBackgroundActionFunc(logger, options.OmitBackground, options.PrintBackground),
		forceExactColorsActionFunc(logger, options.PrintBackground),
		emulateMediaTypeActionFunc(logger, options.EmulatedMediaType, options.EmulatedMediaFeatures),
		waitForWindowStatusBeforePrintActionFunc(logger, b.arguments.disableJavaScript, options.WaitForWindowStatus),
		waitForExpressionBeforePrintActionFunc(logger, b.arguments.disableJavaScript, options.WaitForExpression),
		waitForSelectorVisibleBeforePrintActionFunc(logger, options.WaitForSelector),
		waitDelayBeforePrintActionFunc(logger, b.arguments.disableJavaScript, options.WaitDelay),
		// PDF specific.
		printToPdfActionFunc(ctx, logger, outputPath, options, b.arguments.disableJavaScript),
		missingFontsActionFunc(logger, options.Options, func(ctx context.Context) error { return emulatePrint(ctx, options) }),
	})
}

func (b *chromiumBrowser) screenshot(ctx context.Context, logger *slog.Logger, url, outputPath string, options ScreenshotOptions, aggregate *networkAggregate) error {
	// Note: no error wrapping because it leaks on errors we want to display to
	// the end user.
	return b.do(ctx, logger, url, options.Options, aggregate, chromedp.Tasks{
		enableNetwork(),
		fetch.Enable(),
		disableUnusedDomains(b.readsConsole(options.Options)),
		pauseChildrenActionFunc(logger),
		clearCacheActionFunc(logger, b.arguments.clearCache),
		clearCookiesActionFunc(logger, b.arguments.clearCookies),
		clearStorageActionFunc(logger, b.arguments.clearStorage, url),
		disableJavaScriptActionFunc(logger, b.arguments.disableJavaScript),
		setCookiesActionFunc(logger, options.Cookies),
		userAgentOverride(logger, options.UserAgent, options.Locale),
		emulateTimezoneActionFunc(logger, options.Timezone),
		emulateLocaleActionFunc(logger, options.Locale),
		emulateMediaFeaturesActionFunc(logger, options.EmulatedMediaFeatures),
		setDeviceMetricsOverride(logger, options.Width, options.Height, options.DeviceScaleFactor),
		navigateActionFunc(logger, url, options.SkipNetworkIdleEvent, options.SkipNetworkAlmostIdleEvent),
		hideDefaultWhiteBackgroundActionFunc(logger, options.OmitBackground, true),
		forceExactColorsActionFunc(logger, true),
		emulateMediaTypeActionFunc(logger, options.EmulatedMediaType, options.EmulatedMediaFeatures),
		waitForWindowStatusBeforePrintActionFunc(logger, b.arguments.disableJavaScript, options.WaitForWindowStatus),
		waitForExpressionBeforePrintActionFunc(logger, b.arguments.disableJavaScript, options.WaitForExpression),
		waitForSelectorVisibleBeforePrintActionFunc(logger, options.WaitForSelector),
		waitDelayBeforePrintActionFunc(logger, b.arguments.disableJavaScript, options.WaitDelay),
		// Screenshot specific.
		loadLazyImagesActionFunc(logger),
		b.captureScreenshotActionFunc(logger, outputPath, options),
		missingFontsActionFunc(logger, options.Options, func(context.Context) error { return nil }),
	})
}

// readsConsole reports whether a conversion with options listens to the console
// messages or the exceptions of its page, see [chromiumBrowser.listen].
func (b *chromiumBrowser) readsConsole(options Options) bool {
	return !b.arguments.disableJavaScript && (options.FailOnConsoleExceptions || len(options.FailOnConsoleMessageTypes) != 0)
}

// newIsolatedTarget creates a browser context and opens a blank tab in it, so
// cookies, cache, and storage never leak to another conversion, even a
// concurrent one. The caller must dispose the browser context.
//
// chromedp.WithNewBrowserContext does not work here: it opens the tab without
// a new window, which headless Chromium rejects with "no browser is open", and
// it leaks the browser context on that failure.
func (b *chromiumBrowser) newIsolatedTarget(ctx context.Context, logger *slog.Logger) (cdp.BrowserContextID, target.ID, error) {
	c := chromedp.FromContext(b.ctx)
	if c == nil || c.Browser == nil {
		return "", "", errors.New("browser not allocated")
	}
	executor := cdp.WithExecutor(ctx, c.Browser)

	browserContextID, err := target.CreateBrowserContext().WithDisposeOnDetach(true).Do(executor)
	if err != nil {
		return "", "", fmt.Errorf("create browser context: %w", err)
	}

	targetID, err := target.CreateTarget("about:blank").
		WithBrowserContextID(browserContextID).
		WithNewWindow(true).
		Do(executor)
	if err != nil {
		b.disposeBrowserContext(logger, browserContextID)
		return "", "", fmt.Errorf("create target: %w", err)
	}

	return browserContextID, targetID, nil
}

// disposeBrowserContext disposes a browser context created by
// [chromiumBrowser.newIsolatedTarget]. It uses the context of the browser, as
// the conversion's one may already be done: nothing is left to dispose once the
// browser is gone.
func (b *chromiumBrowser) disposeBrowserContext(logger *slog.Logger, browserContextID cdp.BrowserContextID) {
	c := chromedp.FromContext(b.ctx)
	if c == nil || c.Browser == nil {
		return
	}

	ctx, cancel := context.WithTimeout(b.ctx, 5*time.Second)
	defer cancel()

	err := target.DisposeBrowserContext(browserContextID).Do(cdp.WithExecutor(ctx, c.Browser))
	if err != nil && b.ctx.Err() == nil {
		logger.ErrorContext(ctx, fmt.Sprintf("dispose browser context: %s", err))
	}
}

func (b *chromiumBrowser) do(ctx context.Context, logger *slog.Logger, url string, options Options, aggregate *networkAggregate, tasks chromedp.Tasks) (err error) {
	if !b.isStarted.Load() {
		return errors.New("browser not started, cannot handle tasks")
	}

	deadline, ok := ctx.Deadline()
	if !ok {
		return errors.New("context has no deadline")
	}

	// We validate the "main" URL against the outbound policy.
	// The page the HTML and Markdown routes wrote is Gotenberg's own: the lists
	// govern what it loads, not the page.
	if !isLocalPage(url, options.LocalPage) {
		err := b.arguments.outbound.Filter(ctx, url, deadline)
		if err != nil {
			return fmt.Errorf("filter URL: %w", err)
		}
	}

	b.ctxMu.RLock()
	defer b.ctxMu.RUnlock()

	defer b.watchMemory(logger)()

	oomBefore, oomCounted := gotenberg.ContainerOOMEvents()
	defer func() {
		oomAfter, ok := gotenberg.ContainerOOMEvents()
		if oomCounted && ok && oomAfter > oomBefore {
			err = outOfMemoryError(err)
		}
	}()

	// Killed for its memory, Chromium fails the conversion wherever it was,
	// creating the tab included.
	defer func() {
		if used := b.memoryExceeded.Load(); err != nil && used > 0 {
			err = fmt.Errorf("handle tasks: %w: %w", &memoryLimitError{held: used, limit: b.arguments.maxMemory}, err)
		}
	}()

	// The tab derives from the browser, not from the request, but must not
	// outlive it: the supervisor holds the request's slot until do returns.
	openCtx, openCancel := endWithRequest(b.ctx, ctx, deadline)
	defer openCancel()

	failures := new(conversionFailures)

	sharedContext := b.arguments.sharesBrowserContext(options)

	var tabOpts []chromedp.ContextOption
	if !sharedContext {
		browserContextID, targetID, err := b.newIsolatedTarget(openCtx, logger)
		if err != nil {
			err = fmt.Errorf("create isolated browser context: %w", requestError(ctx, err))
			return failures.err(err, b.ctx.Err() != nil, options.FailOnResourceLoadingFailed)
		}
		// Deferred before closeTab, so it runs after the tab is closed.
		defer b.disposeBrowserContext(logger, browserContextID)
		tabOpts = append(tabOpts, chromedp.WithTargetID(targetID))
	}

	// chromedp drops the session of a tab, its filters with it, as soon as the
	// tab's context ends. The page is still there, and what it then requests is
	// not filtered. So the tab outlives its tasks until closeTab returns, with
	// time left to kill Chromium if the tab does not close.
	graceCtx, graceCancel := context.WithDeadline(b.ctx, deadline.Add(tabCloseTimeout+time.Second))
	defer graceCancel()
	tabCtx, tabCancel := chromedp.NewContext(graceCtx, tabOpts...)
	defer tabCancel()

	taskCtx, taskCancel := endWithRequest(tabCtx, ctx, deadline)
	defer taskCancel()

	sessions := &tabSessions{page: tabCtx, sharedContext: sharedContext}
	b.listen(ctx, tabCtx, taskCtx, taskCancel, logger, options, aggregate, failures, sessions)

	crashedOptions := eventTargetCrashedOptions{failures: failures, cancel: taskCancel}
	openingCtx, opened := context.WithCancel(taskCtx)
	defer opened()
	listenForEventTargetCrashed(openingCtx, logger, crashedOptions)

	// A tab that opens is blank: it may end with the request.
	keepTab := context.AfterFunc(taskCtx, tabCancel)
	runErr := chromedp.Run(tabCtx)
	keepTab()
	if runErr == nil {
		listenForTabCrashed(taskCtx, logger, tabTargetID(tabCtx), crashedOptions)
		opened()

		// Until the tab is closed, Chromium may answer with a screenshot nobody
		// waits for anymore.
		defer b.pipe.forgetScreenshot(chromedp.FromContext(tabCtx).Target.SessionID)
		defer func() {
			// What the page does from now on fails no conversion.
			taskCancel()
			killed, err := closeTab(tabCtx, logger, sessions)
			if killed {
				b.removeCrashDumps(logger)
			}
			switch {
			case errors.Is(err, context.DeadlineExceeded) && b.arguments.restrictsNetwork():
				// The page still runs, and would send what it wants once its
				// filters are gone. The conversions in flight fail with it.
				logger.WarnContext(ctx, fmt.Sprintf("Chromium did not close a tab within %s, kill it so that no request bypasses the outbound filters: %s", tabCloseTimeout, err))
				killChromium(ctx, logger, b.pid)
			case err != nil:
				logger.DebugContext(ctx, err.Error())
			}
		}()
		runErr = chromedp.Run(taskCtx, tasks...)
		awaitCrash(taskCtx, runErr)
	}

	runErr = requestError(ctx, runErr)

	return failures.err(runErr, b.ctx.Err() != nil, options.FailOnResourceLoadingFailed)
}

// tabCloseTimeout bounds how long a tab may take to close.
const tabCloseTimeout = 5 * time.Second

// endWithRequest derives from parent a context that ends with request, and at
// deadline. It ends with the request's own cause, so that a wait tells a
// deadline from a client that went away.
func endWithRequest(parent, request context.Context, deadline time.Time) (context.Context, context.CancelFunc) {
	causeCtx, causeCancel := context.WithCancelCause(parent)
	stop := context.AfterFunc(request, func() { causeCancel(context.Cause(request)) })
	ctx, cancel := context.WithDeadline(causeCtx, deadline)

	return ctx, func() {
		stop()
		cancel()
		causeCancel(nil)
	}
}

// closeTab closes the tab of ctx, and returns once it is gone. A page may send
// a last request as it closes, which outlives the filters: sessions blocks it.
// It reports whether that took the end of the page's processes. With
// [context.DeadlineExceeded], the page may still run: the caller must not drop
// its filters.
func closeTab(ctx context.Context, logger *slog.Logger, sessions *tabSessions) (killed bool, err error) {
	ctx, cancel := context.WithTimeout(ctx, tabCloseTimeout)
	defer cancel()

	c := chromedp.FromContext(ctx)
	gone := make(chan struct{})
	markGone := sync.OnceFunc(func() { close(gone) })
	chromedp.ListenBrowser(ctx, func(ev any) {
		if e, ok := ev.(*target.EventTargetDestroyed); ok && e.TargetID == c.Target.TargetID {
			markGone()
		}
	})

	killed = sessions.block(ctx, logger)

	if ctx.Err() != nil {
		// Chromium sends the requests it holds when a tab closes.
		return killed, fmt.Errorf("answer the last requests of the tab: %w", ctx.Err())
	}

	err = target.CloseTarget(c.Target.TargetID).Do(cdp.WithExecutor(ctx, c.Browser))
	if err != nil {
		return killed, fmt.Errorf("close tab: %w", err)
	}

	select {
	case <-gone:
		return killed, nil
	case <-ctx.Done():
		return killed, fmt.Errorf("wait for the tab to close: %w", ctx.Err())
	}
}

// outOfMemoryError returns the error of a conversion that failed with err
// while the container ran out of memory. Chromium prints and draws in processes
// of their own, and reports the same failure whether the kernel killed one of
// them or the page is too large: the first may succeed once retried. An error
// that memory does not explain stays as it is, and so do the one of
// --chromium-max-memory, which says more, and the one of a screenshot too large
// for any server.
func outOfMemoryError(err error) error {
	if errors.Is(err, ErrChromiumMemoryLimitExceeded) || errors.Is(err, errScreenshotTooLarge) {
		return err
	}

	if errors.Is(err, ErrPrintingFailed) || errors.Is(err, ErrScreenshotFailed) || errors.Is(err, ErrChromiumCrashed) {
		return fmt.Errorf("%w: %v", ErrContainerOutOfMemory, err) //nolint:errorlint // the cause must not match its own sentinel.
	}

	return err
}

// watchMemory counts a conversion in flight, and watches the memory of
// Chromium while one is: a page that never stops allocating would get the
// container OOM-killed, Gotenberg with it, since on cgroup v2 Kubernetes kills
// every process of the container together. Killing Chromium first fails the
// conversions in flight alone, and the supervisor restarts it before the next
// one. An idle Chromium is not watched, so that a limit under its idle memory
// fails conversions rather than restarting it forever. The caller holds ctxMu
// for reading, and calls the returned function once the conversion ends.
func (b *chromiumBrowser) watchMemory(logger *slog.Logger) func() {
	if b.arguments.maxMemory.Value == 0 || b.pid == 0 {
		return func() {}
	}

	b.watchMu.Lock()
	defer b.watchMu.Unlock()

	b.inFlight++
	if b.inFlight == 1 {
		ctx, cancel := context.WithCancel(context.Background())
		b.stopWatching = cancel
		pid := b.pid

		go gotenberg.WatchMemory(ctx, logger, pid, uint64(b.arguments.maxMemory.Value), func(used uint64) { //nolint:gosec // a memory fits an int64.
			b.memoryExceeded.Store(used)
			logger.WarnContext(ctx, fmt.Sprintf("Chromium holds %s of memory, over the %s of --chromium-max-memory (env CHROMIUM_MAX_MEMORY): kill it", b.arguments.maxMemory.Format(int64(used)), b.arguments.maxMemory)) //nolint:gosec // a memory fits an int64.
			killChromium(ctx, logger, pid)
		})
	}

	return func() {
		b.watchMu.Lock()
		defer b.watchMu.Unlock()

		b.inFlight--
		if b.inFlight == 0 {
			b.stopWatching()
			b.stopWatching = nil
		}
	}
}

// killChromium kills the browser process. The renderers exit with it, and Stop
// kills any that linger when the supervisor restarts it.
func killChromium(ctx context.Context, logger *slog.Logger, pid int) {
	if pid == 0 {
		return
	}

	err := syscall.Kill(pid, syscall.SIGKILL)
	if err != nil && !errors.Is(err, syscall.ESRCH) {
		logger.ErrorContext(ctx, fmt.Sprintf("kill Chromium: %s", err))
	}
}

// requestError returns the error of a run that ctx, the request's context,
// may have ended. The tab is canceled when the request ends, so the run
// reports context.Canceled even when the request ran out of time: the
// request's own error then comes first, so that a deadline still maps to a 503
// and a client that went away to a 499. A wait that ran out of time already
// says so, and names its form field.
func requestError(ctx context.Context, runErr error) error {
	if runErr == nil || errors.Is(runErr, ErrWaitTimeout) {
		return runErr
	}

	ctxErr := ctx.Err()
	if deadline, ok := ctx.Deadline(); ctxErr == nil && ok && !time.Now().Before(deadline) {
		// The tab has the same deadline, on a timer that may fire first.
		ctxErr = context.DeadlineExceeded
	}
	if ctxErr == nil {
		return runErr
	}

	return fmt.Errorf("%w: %w", ctxErr, runErr)
}

// listen registers the event listeners of one conversion. Those that filter
// requests live as long as the tab, on tabCtx. The others live on taskCtx: they
// record what fails the conversion in failures, and some cancel taskCtx so
// that the conversion stops at once. Their log records about the page carry
// requestCtx, the client request's, for its trace.
func (b *chromiumBrowser) listen(requestCtx, tabCtx, taskCtx context.Context, taskCancel context.CancelFunc, logger *slog.Logger, options Options, aggregate *networkAggregate, failures *conversionFailures, sessions *tabSessions) {
	// Accumulate per-conversion network activity for telemetry.
	listenForNetworkActivity(taskCtx, aggregate)

	// We validate all other requests against our allowed / deny lists.
	// If a request does not pass the validation, we make it fail. It also set
	// the extra HTTP headers, if any.
	// See https://github.com/gotenberg/gotenberg/issues/1011.
	requestPausedOptions := eventRequestPausedOptions{
		requestCtx:          requestCtx,
		localPage:           options.LocalPage,
		outbound:            &b.arguments.outbound,
		allowedFilePrefixes: options.AllowedFilePrefixes,
		extraHttpHeaders:    options.ExtraHttpHeaders,
		headerSelector:      api.NewExtraHttpHeaderSelector(logger, options.ExtraHttpHeaders),
		sessions:            sessions,
		failures:            failures,
		cancel:              taskCancel,
	}

	// WebSocket handshakes never surface as fetch.EventRequestPaused, so
	// listenForEventRequestPaused above cannot filter them. Validate them
	// against the same outbound policy.
	// See https://github.com/gotenberg/gotenberg/issues/1011.
	webSocketOptions := eventWebSocketCreatedOptions{
		outbound: &b.arguments.outbound,
		failures: failures,
		cancel:   taskCancel,
	}
	if b.arguments.usesPinningProxy() {
		webSocketOptions.decideTunnel = b.pinningProxy.DecideTunnel
	}

	// The page and the iframes with a process of their own each have a session,
	// which sees its own requests alone.
	filter := frameFilter{
		sessions: sessions,
		setup: []chromedp.Action{
			disableJavaScriptActionFunc(logger, b.arguments.disableJavaScript),
			userAgentOverride(logger, options.UserAgent, options.Locale),
			emulateTimezoneActionFunc(logger, options.Timezone),
			emulateLocaleActionFunc(logger, options.Locale),
			emulateMediaFeaturesActionFunc(logger, options.EmulatedMediaFeatures),
		},
		resume: b.pipe.resume,
	}
	filter.listen = func(ctx context.Context) {
		sessions.listenForCrash(ctx)
		listenForEventRequestPaused(ctx, logger, requestPausedOptions)
		listenForEventWebSocketCreated(ctx, logger, webSocketOptions)

		// Workers load what they want out of reach of the listeners above.
		// They start paused, see pauseChildrenActionFunc, and stay locked out
		// of file:// URLs.
		listenForWorkers(ctx, logger, sessions)

		listenForFrames(ctx, logger, filter)
	}
	filter.listen(tabCtx)

	// See:
	// https://github.com/gotenberg/gotenberg/issues/613.
	// https://github.com/gotenberg/gotenberg/issues/1021.
	if len(options.FailOnHttpStatusCodes) != 0 || len(options.FailOnResourceHttpStatusCodes) != 0 {
		listenForEventResponseReceived(taskCtx, logger, eventResponseReceivedOptions{
			failOnHttpStatusCodes:           options.FailOnHttpStatusCodes,
			failOnResourceOnHttpStatusCode:  options.FailOnResourceHttpStatusCodes,
			ignoreResourceHttpStatusDomains: options.IgnoreResourceHttpStatusDomains,
			failures:                        failures,
			cancelOnMainPageError:           taskCancel,
		})
	}

	// Both need the Runtime domain, see readsConsole.
	// See https://github.com/gotenberg/gotenberg/issues/262.
	if options.FailOnConsoleExceptions && !b.arguments.disableJavaScript {
		listenForEventExceptionThrown(taskCtx, logger, failures)
	}

	// See https://github.com/gotenberg/gotenberg/issues/1667.
	if len(options.FailOnConsoleMessageTypes) != 0 && !b.arguments.disableJavaScript {
		listenForEventConsoleAPICalled(taskCtx, logger, eventConsoleAPICalledOptions{
			types:    options.FailOnConsoleMessageTypes,
			failures: failures,
		})
	}

	// See:
	// https://github.com/gotenberg/gotenberg/issues/913.
	// https://github.com/gotenberg/gotenberg/issues/959.
	// https://github.com/gotenberg/gotenberg/issues/1021.
	listenForEventLoadingFailed(taskCtx, logger, eventLoadingFailedOptions{
		ignoreResourceLoadingFailedDomains: options.IgnoreResourceLoadingFailedDomains,
		failures:                           failures,
		cancelOnMainPageError:              taskCancel,
	})
}

// invalidPrinterSettingsMessages are the errors Chromium returns when it
// rejects the Page.printToPDF parameters. The InvalidParams (-32602) messages
// come from GetPrintPagesParams in Chromium's
// components/printing/browser/print_to_pdf/pdf_print_utils.cc.
var invalidPrinterSettingsMessages = []string{
	"Show invalid printer settings error (-32000)",
	"scale is outside of [0.1 - 2] range (-32602)",
	"margin is negative (-32602)",
	"paper width is zero or negative (-32602)",
	"paper height is zero or negative (-32602)",
	"printable area is empty (-32602)",
	"content area is empty (-32602)",
	"invalid print parameters (-32602)",
}

// isInvalidPrinterSettingsError reports whether errMessage carries one of the
// errors Chromium returns for aberrant Page.printToPDF parameters.
func isInvalidPrinterSettingsError(errMessage string) bool {
	return slices.ContainsFunc(invalidPrinterSettingsMessages, func(message string) bool {
		return strings.Contains(errMessage, message)
	})
}

// Interface guards.
var (
	_ gotenberg.Process = (*chromiumBrowser)(nil)
	_ browser           = (*chromiumBrowser)(nil)
)
