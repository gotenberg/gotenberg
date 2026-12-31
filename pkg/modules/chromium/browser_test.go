package chromium

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/chromedp/cdproto"
	"github.com/chromedp/cdproto/network"
	"github.com/chromedp/chromedp"
	"github.com/dlclark/regexp2/v2"

	"github.com/gotenberg/gotenberg/v9/pkg/gotenberg"
	"github.com/gotenberg/gotenberg/v9/pkg/modules/api"
)

// TestChromiumBrowser_Start_honorsDoneContext checks that a start whose
// context is already done touches no startup resource, so the supervisor never
// leaves a half-started browser behind a request that gave up.
// See https://github.com/gotenberg/gotenberg/issues/1599.
func TestChromiumBrowser_Start_honorsDoneContext(t *testing.T) {
	b := &chromiumBrowser{initialCtx: context.Background()}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	err := b.Start(ctx, slog.New(slog.DiscardHandler))
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected a context.Canceled error, got %v", err)
	}

	if b.userProfileDirPath != "" {
		t.Fatalf("expected no user profile directory to be created, got %q", b.userProfileDirPath)
	}
	if b.isStarted.Load() {
		t.Fatal("expected the browser to stay not started")
	}
}

func TestChromiumBrowser_ConcurrentConversionsIsolateCookies(t *testing.T) {
	binPath := os.Getenv("CHROMIUM_BIN_PATH")
	if binPath == "" {
		for _, name := range []string{"google-chrome", "chromium"} {
			if path, err := exec.LookPath(name); err == nil {
				binPath = path
				break
			}
		}
	}
	if binPath == "" {
		t.Skip("Chromium or Google Chrome is not installed")
	}

	logger := slog.New(slog.DiscardHandler)
	b := newChromiumBrowser(browserArguments{
		binPath:           binPath,
		hyphenDataDirPath: t.TempDir(),
		// The first start of the browser reads its binary, hundreds of
		// megabytes, from the disk: on a CI machine, that often takes 10
		// seconds, and at times more than 15.
		wsUrlReadTimeout: time.Minute,
	}).(*chromiumBrowser)
	if err := b.Start(context.Background(), logger); err != nil {
		t.Fatalf("start Chromium: %v", err)
	}
	profile := b.userProfileDirPath
	t.Cleanup(func() {
		b.ctxMu.Lock()
		stop := b.cancelFunc
		b.ctx = nil
		b.cancelFunc = nil
		b.isStarted.Store(false)
		b.ctxMu.Unlock()
		if stop != nil {
			stop()
		}
		if err := b.stopPinningProxy(); err != nil {
			t.Errorf("stop pinning proxy: %v", err)
		}
		deadline := time.Now().Add(5 * time.Second)
		for {
			err := os.RemoveAll(profile)
			if err == nil {
				break
			}
			if time.Now().After(deadline) {
				t.Errorf("remove Chromium profile: %v", err)
				break
			}
			time.Sleep(100 * time.Millisecond)
		}
	})

	const cookieURL = "http://example.test/"
	localPage := "file://" + filepath.ToSlash(filepath.Join(t.TempDir(), "page.html"))
	ready := make(chan struct{}, 2)
	release := make(chan struct{})
	type result struct {
		identity string
		cookies  []*network.Cookie
		err      error
	}
	results := make(chan result, 2)

	for _, identity := range []string{"alice", "bob"} {
		go func() {
			var cookies []*network.Cookie
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()
			err := b.do(ctx, logger, localPage, Options{LocalPage: localPage}, newNetworkAggregate(), chromedp.Tasks{
				network.Enable(),
				setCookiesActionFunc(logger, []api.Cookie{{Name: "session", Value: identity, Domain: "example.test", Path: "/", HttpOnly: true}}),
				chromedp.ActionFunc(func(ctx context.Context) error {
					ready <- struct{}{}
					select {
					case <-release:
						return nil
					case <-ctx.Done():
						return ctx.Err()
					}
				}),
				chromedp.ActionFunc(func(ctx context.Context) error {
					var err error
					cookies, err = network.GetCookies().WithURLs([]string{cookieURL}).Do(ctx)
					return err
				}),
			})
			results <- result{identity: identity, cookies: cookies, err: err}
		}()
	}

	for range 2 {
		select {
		case <-ready:
		case result := <-results:
			close(release)
			t.Fatalf("%s conversion ended before both cookies were set: %v", result.identity, result.err)
		case <-time.After(15 * time.Second):
			close(release)
			t.Fatal("conversions did not both set their cookies")
		}
	}
	close(release)

	for range 2 {
		result := <-results
		if result.err != nil {
			t.Errorf("%s conversion: %v", result.identity, result.err)
			continue
		}
		var observed []string
		for _, cookie := range result.cookies {
			observed = append(observed, cookie.Name+"="+cookie.Value)
		}
		if !slices.Equal(observed, []string{"session=" + result.identity}) {
			t.Errorf("%s conversion saw cookies %v, want only its own session", result.identity, observed)
		}
	}
}

// A process that outlives the browser process writes to the user profile
// directory again: the directory goes once that process is gone.
func TestRemoveUserProfile_ProcessStillWriting(t *testing.T) {
	path := filepath.Join(t.TempDir(), "profile")
	cmd := exec.Command("/bin/sh", "-c", `while :; do mkdir -p "$1/crashes"; : > "$1/crashes/state"; done`, "sh", path)
	err := cmd.Start()
	if err != nil {
		t.Fatal(err)
	}
	exited := make(chan struct{})
	go func() {
		defer close(exited)
		_ = cmd.Wait()
	}()
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		<-exited
	})

	state := filepath.Join(path, "crashes", "state")
	deadline := time.Now().Add(5 * time.Second)
	for {
		_, err = os.Stat(state)
		if err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the process never wrote: %v", err)
		}
		time.Sleep(5 * time.Millisecond)
	}

	err = removeUserProfile(path, 5*time.Second)
	if err != nil {
		t.Fatalf("remove: %v", err)
	}

	select {
	case <-exited:
	case <-time.After(5 * time.Second):
		t.Fatal("the process still runs")
	}
	_, err = os.Stat(path)
	if !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the directory is there again: stat = %v", err)
	}
}

// The removal ends even if the directory never goes.
func TestRemoveUserProfile_Bounded(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root removes a file whatever the mode of its directory")
	}

	path := t.TempDir()
	err := os.WriteFile(filepath.Join(path, "state"), nil, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	err = os.Chmod(path, 0o500) //nolint:gosec // G302: a directory needs its execute bit.
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(path, 0o700) }) //nolint:gosec // G302: a directory needs its execute bit.

	start := time.Now()
	err = removeUserProfile(path, 100*time.Millisecond)
	if !errors.Is(err, os.ErrPermission) {
		t.Errorf("error = %v, want a permission error", err)
	}
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Errorf("the removal took %s, want about 100ms", elapsed)
	}
}

// A failed start must not leave its user profile directory behind: every
// supervisor retry creates a new one.
func TestChromiumBrowser_Start_removesProfileOnFailure(t *testing.T) {
	t.Setenv("TMPDIR", t.TempDir())

	b := newChromiumBrowser(browserArguments{
		binPath:           filepath.Join(t.TempDir(), "missing-chromium"),
		hyphenDataDirPath: t.TempDir(),
		wsUrlReadTimeout:  5 * time.Second,
	}).(*chromiumBrowser)

	err := b.Start(context.Background(), slog.New(slog.DiscardHandler))
	if err == nil {
		t.Fatal("expected an error from Start, got nil")
	}

	entries, err := os.ReadDir(b.fs.WorkingDirPath())
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("read working directory: %v", err)
	}
	if len(entries) != 0 {
		t.Fatalf("expected no user profile directory left, got %d entries", len(entries))
	}
	if b.userProfileDirPath != "" {
		t.Fatalf("expected the user profile directory path to be reset, got %q", b.userProfileDirPath)
	}
}

// fakeChromiumBinary writes an executable shell script standing for Chromium.
func fakeChromiumBinary(t *testing.T, script string) string {
	t.Helper()

	path := filepath.Join(t.TempDir(), "chromium")
	err := os.WriteFile(path, []byte("#!/bin/sh\n"+script+"\n"), 0o700)
	if err != nil {
		t.Fatalf("write fake Chromium: %v", err)
	}

	return path
}

// --chromium-start-timeout bounds the DevTools handshake: a Chromium that
// never answers on its pipe fails the start in time, and is killed.
func TestChromiumBrowser_Start_timesOut(t *testing.T) {
	b := newChromiumBrowser(browserArguments{
		binPath:           fakeChromiumBinary(t, "exec sleep 30"),
		hyphenDataDirPath: t.TempDir(),
		wsUrlReadTimeout:  500 * time.Millisecond,
	}).(*chromiumBrowser)

	start := time.Now()
	err := b.Start(context.Background(), slog.New(slog.DiscardHandler))
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected a context.DeadlineExceeded error, got %v", err)
	}
	if !strings.Contains(err.Error(), "--chromium-start-timeout (CHROMIUM_START_TIMEOUT)") {
		t.Fatalf("expected the error to name the flag and its environment variable, got %v", err)
	}
	if elapsed := time.Since(start); elapsed > 10*time.Second {
		t.Fatalf("expected the start to end with its timeout, took %s", elapsed)
	}
	if b.isStarted.Load() {
		t.Fatal("expected the browser to stay not started")
	}
}

// A Chromium that exits before the handshake fails the start with its exit
// status.
func TestChromiumBrowser_Start_chromiumExits(t *testing.T) {
	b := newChromiumBrowser(browserArguments{
		binPath:           fakeChromiumBinary(t, "exit 3"),
		hyphenDataDirPath: t.TempDir(),
		wsUrlReadTimeout:  10 * time.Second,
	}).(*chromiumBrowser)

	err := b.Start(context.Background(), slog.New(slog.DiscardHandler))
	if err == nil || !strings.Contains(err.Error(), "Chromium exited (exit status 3)") {
		t.Fatalf("expected an error with Chromium's exit status, got %v", err)
	}
}

// TestChromiumDisableFeatures guards the override described in
// https://github.com/gotenberg/gotenberg/issues/1656. Gotenberg replaces
// chromedp's --disable-features value rather than extending it, as
// chromiumSwitches keys the switches by name. Dropping one of chromedp's own
// entries while editing this list would silently re-enable it.
func TestChromiumDisableFeatures(t *testing.T) {
	for _, feature := range []string{
		// chromedp.DefaultExecAllocatorOptions.
		"site-per-process",
		// A sandboxed srcdoc iframe with a process of its own runs before its
		// filters.
		"IsolateSandboxedIframes",
		// The headless shell prints an iframe of another process blank.
		"DefaultSiteInstanceGroups",
		// A request sent once the page is gone.
		"FetchLaterAPI",
		"Translate",
		"BlinkGenPropertyTrees",
		// The address-bar popup WebUI, built even in headless.
		"WebUIOmniboxPopup",
		"WebUIOmniboxAimPopup",
		// A renderer for a next page no conversion opens.
		"SpareRendererForSitePerProcess",
	} {
		if !slices.Contains(strings.Split(chromiumDisableFeatures, ","), feature) {
			t.Errorf("expected %q to be disabled, got %q", feature, chromiumDisableFeatures)
		}
	}
}

// A WebSocket the outbound policy rejects must reach the pinning proxy, so
// the implicit loopback proxy bypass is removed whenever a policy can reject
// a network URL. See GHSA-73vq-mh8c-27wg.
func TestBrowserArguments_restrictsNetwork(t *testing.T) {
	re := func(patterns ...string) []*regexp2.Regexp {
		var res []*regexp2.Regexp
		for _, p := range patterns {
			res = append(res, regexp2.MustCompile(p, regexp2.None))
		}
		return res
	}

	private, err := gotenberg.ParseOutboundRule("private")
	if err != nil {
		t.Fatalf("parse rule: %v", err)
	}

	for _, tc := range []struct {
		scenario string
		args     browserArguments
		expect   bool
	}{
		{scenario: "default deny-list only", args: browserArguments{outbound: gotenberg.OutboundPolicy{DenyList: re(defaultDenyListPattern)}}, expect: false},
		{scenario: "no lists", args: browserArguments{}, expect: false},
		{scenario: "allow-list", args: browserArguments{outbound: gotenberg.OutboundPolicy{AllowList: re(`^https://example\.com`), DenyList: re(defaultDenyListPattern)}}, expect: true},
		{scenario: "custom deny-list", args: browserArguments{outbound: gotenberg.OutboundPolicy{DenyList: re(`^http://internal`)}}, expect: true},
		{scenario: "default and custom deny-list", args: browserArguments{outbound: gotenberg.OutboundPolicy{DenyList: re(defaultDenyListPattern, `^http://internal`)}}, expect: true},
		{scenario: "deny private IPs", args: browserArguments{outbound: gotenberg.OutboundPolicy{DenyList: re(defaultDenyListPattern), DenyPrivateIPs: true}}, expect: true},
		{scenario: "deny public IPs", args: browserArguments{outbound: gotenberg.OutboundPolicy{DenyPublicIPs: true}}, expect: true},
		{scenario: "outbound deny", args: browserArguments{outbound: gotenberg.OutboundPolicy{DenyList: re(defaultDenyListPattern), Deny: []gotenberg.OutboundRule{private}}}, expect: true},
	} {
		t.Run(tc.scenario, func(t *testing.T) {
			if got := tc.args.restrictsNetwork(); got != tc.expect {
				t.Fatalf("restrictsNetwork() = %t, want %t", got, tc.expect)
			}
		})
	}
}

func TestIsInvalidPrinterSettingsError(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
		want bool
	}{
		{"invalid printer settings", &cdproto.Error{Code: -32000, Message: "Show invalid printer settings error"}, true},
		{"scale out of range", &cdproto.Error{Code: -32602, Message: "scale is outside of [0.1 - 2] range"}, true},
		{"negative left margin", &cdproto.Error{Code: -32602, Message: "left margin is negative"}, true},
		{"negative bottom margin", &cdproto.Error{Code: -32602, Message: "bottom margin is negative"}, true},
		{"zero paper width", &cdproto.Error{Code: -32602, Message: "paper width is zero or negative"}, true},
		{"zero paper height", &cdproto.Error{Code: -32602, Message: "paper height is zero or negative"}, true},
		{"empty printable area", &cdproto.Error{Code: -32602, Message: "invalid print parameters: printable area is empty"}, true},
		{"empty content area", &cdproto.Error{Code: -32602, Message: "invalid print parameters: content area is empty"}, true},
		{"invalid print parameters", &cdproto.Error{Code: -32602, Message: "invalid print parameters"}, true},
		{"printing failed", &cdproto.Error{Code: -32000, Message: "Printing failed"}, false},
		{"page range exceeds page count", &cdproto.Error{Code: -32000, Message: "Page range exceeds page count"}, false},
		{"unknown", errors.New("boom"), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// Mirrors how the print task wraps the error returned by Chromium.
			err := fmt.Errorf("print to PDF: %w", tc.err)
			if got := isInvalidPrinterSettingsError(err.Error()); got != tc.want {
				t.Errorf("isInvalidPrinterSettingsError(%q) = %t, want %t", err.Error(), got, tc.want)
			}
		})
	}
}

// TestChromiumBrowser_Healthy_stopped checks a browser that Stop clears
// between the two checks of Healthy.
func TestChromiumBrowser_Healthy_stopped(t *testing.T) {
	b := newChromiumBrowser(browserArguments{}).(*chromiumBrowser)
	b.isStarted.Store(true)

	if b.Healthy(slog.New(slog.DiscardHandler)) {
		t.Error("a stopped browser is healthy")
	}
}
