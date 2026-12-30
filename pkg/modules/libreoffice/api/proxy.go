package api

import (
	"archive/zip"
	"bytes"
	"context"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/gotenberg/gotenberg/v9/pkg/gotenberg"
)

// libreOfficeProxy is the [gotenberg.OutboundProxy] LibreOffice routes its
// outbound requests through, so an outbound policy like the one of Chromium and
// webhook fetches also applies to LibreOffice's own libcurl-driven fetches.
//
// The profile ([profileConfigTmpl]) keeps LibreOffice from loading most of the
// content an uploaded document links to, such as its images. What still reaches
// the proxy: the bullet pictures the lists of an HTML document link (<ul
// src="...">), the style sheets it links (<link rel="stylesheet">) before
// LibreOffice 26.8.4, and what a document's macros fetch when
// --libreoffice-enable-macros (LIBREOFFICE_ENABLE_MACROS) runs them. Without a
// filtering proxy in the path those requests would bypass every Go-side SSRF
// guard, because they originate inside the lok subprocess.
//
// The profile does not stop either the bullet pictures of the HTML a DOCX
// embeds (w:altChunk), nor its images and style sheets before LibreOffice
// 26.8.4, nor the template an ODF document names. The proxy therefore refuses
// every request of a conversion that has no reason to send one: see
// [mayRequest].
type libreOfficeProxy struct {
	outbound *gotenberg.OutboundProxy
	logger   *slog.Logger

	// conversionMu guards conversion, the client request lok converts a
	// document for: the proxy logs its refusals with it. See [attach].
	conversionMu sync.Mutex
	conversion   *proxyConversion
}

// proxyConversion is the client request a conversion runs for.
type proxyConversion struct {
	ctx    context.Context
	logger *slog.Logger

	// mayRequest lets the conversion's requests through to the filters. See
	// [mayRequest].
	mayRequest bool
}

// ruleDocumentType names, in the logs, the refusal of a request sent while
// LibreOffice converts a document that has no reason to send one. See
// [mayRequest].
const ruleDocumentType = "document-type"

// newLibreOfficeProxy returns a proxy that applies policy to every request
// LibreOffice sends. Callers must call [libreOfficeProxy.Start] before
// pointing LibreOffice at the proxy and [libreOfficeProxy.Stop] on shutdown.
func newLibreOfficeProxy(logger *slog.Logger, policy gotenberg.OutboundPolicy) *libreOfficeProxy {
	p := &libreOfficeProxy{
		logger: logger.With(slog.String("logger", "libreoffice-proxy")),
	}
	p.outbound = gotenberg.NewOutboundProxy(gotenberg.OutboundProxyOptions{
		Policy:     policy,
		LogRefusal: p.logRefusal,
		Refuse:     p.refuse,
	})

	return p
}

// Start binds the proxy to a free local port and serves in the background
// until [libreOfficeProxy.Stop] is called.
func (p *libreOfficeProxy) Start() error {
	return p.outbound.Start(p.logger)
}

// Stop shuts the proxy down, closing its tunnels. Subsequent calls are no-ops.
func (p *libreOfficeProxy) Stop(ctx context.Context) error {
	return p.outbound.Stop(ctx)
}

// Addr returns the host:port the proxy listens on.
func (p *libreOfficeProxy) Addr() string {
	return p.outbound.Addr()
}

// attach makes the proxy log its refusals with ctx and logger, the client
// request's, so that the records carry its correlation ID and trace, until
// the returned function runs. lok converts one document at a time, so the
// requests the proxy sees meanwhile are that conversion's. Unless mayRequest,
// the proxy refuses them all.
func (p *libreOfficeProxy) attach(ctx context.Context, logger *slog.Logger, mayRequest bool) func() {
	p.conversionMu.Lock()
	defer p.conversionMu.Unlock()

	p.conversion = &proxyConversion{ctx: ctx, logger: logger, mayRequest: mayRequest}

	return func() {
		p.conversionMu.Lock()
		defer p.conversionMu.Unlock()

		p.conversion = nil
	}
}

// refuse refuses every request but those of a conversion that may send some,
// whatever the filters would decide. Outside a conversion, LibreOffice has no
// request to send.
func (p *libreOfficeProxy) refuse(string) error {
	p.conversionMu.Lock()
	defer p.conversionMu.Unlock()

	if p.conversion != nil && p.conversion.mayRequest {
		return nil
	}

	return gotenberg.RefuseOutbound(ruleDocumentType, "LibreOffice sends no request for this document")
}

// mayRequest reports whether converting inputPath may send requests: the
// bullet pictures and the style sheets an HTML document links, and what a
// document's macros open when enableMacros. No other document needs one.
//
// The client chooses the extension, and LibreOffice reads a DOCX by its
// content whatever its name: a zip package is no HTML document.
func mayRequest(inputPath string, enableMacros bool) bool {
	if enableMacros {
		return true
	}

	switch strings.ToLower(filepath.Ext(inputPath)) {
	case ".htm", ".html", ".xhtml":
		return !isZipPackage(inputPath)
	default:
		return false
	}
}

// isZipPackage reports whether the file at path is a zip package, as OOXML and
// ODF documents are, or may be one: it starts as a zip package does, it holds
// the directory that ends one, or it cannot be read.
func isZipPackage(path string) bool {
	f, err := os.Open(path)
	if err != nil {
		return true
	}
	defer func() {
		_ = f.Close()
	}()

	signature := make([]byte, 2)
	_, err = io.ReadFull(f, signature)
	if err == nil && bytes.Equal(signature, []byte("PK")) {
		return true
	}

	r, err := zip.OpenReader(path)
	if err != nil {
		return false
	}
	_ = r.Close()

	return true
}

// logRefusal records a request to rawURL the filters refused, with the
// attached conversion's context and logger, or fallback and the proxy's own
// logger outside a conversion.
func (p *libreOfficeProxy) logRefusal(fallback context.Context, rawURL string, err error) {
	ctx, logger := fallback, p.logger

	p.conversionMu.Lock()
	if p.conversion != nil {
		ctx, logger = p.conversion.ctx, p.conversion.logger
	}
	p.conversionMu.Unlock()

	gotenberg.LogOutboundRefusal(ctx, logger, "outbound request blocked by the LibreOffice filters", rawURL, err)
}

// profileConfigTmpl is the registrymodifications.xcu LibreOffice loads at
// startup, in the lok process. It does four things:
//
//   - Routes every HTTP and HTTPS fetch through proxyHost:proxyPort so
//     LibreOffice's own libcurl fetches hit the in-process SSRF proxy.
//   - Sets BlockUntrustedRefererLinks so LibreOffice refuses to load content
//     linked from a document that sits in an untrusted location.
//   - Never updates a document's links on load, in Writer (Link 2) and Calc
//     (Link 1, as Calc numbers the choices differently). LibreOfficeKit cannot
//     set the load-time update mode itself, so the profile does.
//   - Turns off the document lock files. Each request converts its own copy
//     in its own working directory, so a lock protects nothing. A lock left by
//     a crashed lok names a profile the restarted lok does not have, and
//     LibreOffice then refuses to load the document the conversion retries.
//     See https://github.com/gotenberg/gotenberg/issues/1763.
//
// The second and third settings close the local-read and direct-fetch vectors
// the proxy cannot see. A document that links an absolute path
// (file:///etc/...) or any URL is loaded from the per-request temp dir,
// which is never a trusted location, so LibreOffice drops the linked content
// instead of resolving it. Embedded content (stored inside the document)
// is unaffected. The HTML import still loads the bullet pictures the lists of a
// page link, see [withoutLocalBullets] for those that are local files, and its
// style sheets before LibreOffice 26.8.4. A document's
// macros, once --libreoffice-enable-macros (LIBREOFFICE_ENABLE_MACROS) runs
// them, may open URLs. Those requests go through the proxy.
//
// The %s placeholders accept the proxy host and port respectively (host
// first, port second, repeated for HTTP and HTTPS).
const profileConfigTmpl = `<?xml version="1.0" encoding="UTF-8"?>
<oor:items xmlns:oor="http://openoffice.org/2001/registry" xmlns:xs="http://www.w3.org/2001/XMLSchema" xmlns:xsi="http://www.w3.org/2001/XMLSchema-instance">
  <item oor:path="/org.openoffice.Office.Common/Security/Scripting"><prop oor:name="BlockUntrustedRefererLinks" oor:op="fuse"><value>true</value></prop></item>
  <item oor:path="/org.openoffice.Office.Writer/Content/Update"><prop oor:name="Link" oor:op="fuse"><value>2</value></prop></item>
  <item oor:path="/org.openoffice.Office.Calc/Content/Update"><prop oor:name="Link" oor:op="fuse"><value>1</value></prop></item>
  <item oor:path="/org.openoffice.Office.Common/Misc"><prop oor:name="UseDocumentOOoLockFile" oor:op="fuse"><value>false</value></prop></item>
  <item oor:path="/org.openoffice.Inet/Settings"><prop oor:name="ooInetProxyType" oor:op="fuse"><value>1</value></prop></item>
  <item oor:path="/org.openoffice.Inet/Settings"><prop oor:name="ooInetHTTPProxyName" oor:op="fuse"><value>%s</value></prop></item>
  <item oor:path="/org.openoffice.Inet/Settings"><prop oor:name="ooInetHTTPProxyPort" oor:op="fuse"><value>%s</value></prop></item>
  <item oor:path="/org.openoffice.Inet/Settings"><prop oor:name="ooInetHTTPSProxyName" oor:op="fuse"><value>%s</value></prop></item>
  <item oor:path="/org.openoffice.Inet/Settings"><prop oor:name="ooInetHTTPSProxyPort" oor:op="fuse"><value>%s</value></prop></item>
  <item oor:path="/org.openoffice.Inet/Settings"><prop oor:name="ooInetNoProxy" oor:op="fuse"><value></value></prop></item>
</oor:items>
`

// writeProfileConfig drops a registrymodifications.xcu file into
// userProfileDirPath/user/ that points LibreOffice's UCB layer at proxyAddr
// for both HTTP and HTTPS, blocks linked content from untrusted locations,
// never updates links on load and turns off document lock files. proxyAddr
// must be a host:port pair.
func writeProfileConfig(userProfileDirPath, proxyAddr string) error {
	host, port, err := net.SplitHostPort(proxyAddr)
	if err != nil {
		return fmt.Errorf("split proxy address %q: %w", proxyAddr, err)
	}

	userDir := userProfileDirPath + "/user"
	err = os.MkdirAll(userDir, 0o755)
	if err != nil {
		return fmt.Errorf("create LibreOffice user profile directory: %w", err)
	}

	body := fmt.Sprintf(profileConfigTmpl, host, port, host, port)
	err = os.WriteFile(userDir+"/registrymodifications.xcu", []byte(body), 0o600)
	if err != nil {
		return fmt.Errorf("write registrymodifications.xcu: %w", err)
	}

	return nil
}

// proxyEnv overlays http_proxy/https_proxy on env so LibreOffice's libcurl
// path also routes through proxyAddr. LibreOffice runs inside the lok process,
// which inherits them. The environment variables supplement the
// registrymodifications.xcu config so coverage stays intact if LibreOffice
// upgrades and one of the two paths regresses.
func proxyEnv(env []string, proxyAddr string) []string {
	proxyURL := "http://" + proxyAddr

	filtered := env[:0:0]
	for _, kv := range env {
		switch strings.ToLower(strings.SplitN(kv, "=", 2)[0]) {
		case "http_proxy", "https_proxy", "no_proxy":
			continue
		}
		filtered = append(filtered, kv)
	}

	return append(filtered,
		"http_proxy="+proxyURL,
		"https_proxy="+proxyURL,
		"HTTP_PROXY="+proxyURL,
		"HTTPS_PROXY="+proxyURL,
		"no_proxy=",
		"NO_PROXY=",
	)
}
