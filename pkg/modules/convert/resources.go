package convert

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/gotenberg/gotenberg/v9/pkg/gotenberg"
	"github.com/gotenberg/gotenberg/v9/pkg/modules/api"
)

// defaultUserAgent is the User-Agent of the requests of a page when the client
// sets none.
const defaultUserAgent = "Gotenberg"

// uploads is the file system of the files a page names: the ones of the
// request, by filename. Nothing else of the disk is in it.
type uploads struct {
	paths map[string]string

	mu      sync.Mutex
	missing []string
}

func newUploads(paths map[string]string) *uploads {
	return &uploads{paths: paths}
}

// Open opens the uploaded file name.
func (u *uploads) Open(name string) (fs.File, error) {
	path, err := u.path("open", name)
	if err != nil {
		return nil, err
	}

	f, err := os.Open(path)
	if err != nil {
		return nil, named(name, err)
	}

	return f, nil
}

// Stat describes the uploaded file name.
func (u *uploads) Stat(name string) (fs.FileInfo, error) {
	path, err := u.path("stat", name)
	if err != nil {
		return nil, err
	}

	info, err := os.Stat(path)
	if err != nil {
		return nil, named(name, err)
	}

	return info, nil
}

// path returns the path on disk of the file name.
func (u *uploads) path(op, name string) (string, error) {
	path, ok := u.paths[name]
	if ok {
		return path, nil
	}

	u.mu.Lock()
	defer u.mu.Unlock()

	if !slices.Contains(u.missing, name) {
		u.missing = append(u.missing, name)
	}

	return "", &fs.PathError{Op: op, Path: name, Err: fs.ErrNotExist}
}

// missingMarkdown returns the first Markdown file asked for that the request
// has not, or "".
func (u *uploads) missingMarkdown() string {
	u.mu.Lock()
	defer u.mu.Unlock()

	i := slices.IndexFunc(u.missing, func(name string) bool { return extension(name) == markdownExtension })
	if i < 0 {
		return ""
	}

	return u.missing[i]
}

// named replaces the path of a file error by name: disk paths stay inside.
func named(name string, err error) error {
	var pathErr *fs.PathError
	if errors.As(err, &pathErr) {
		return &fs.PathError{Op: pathErr.Op, Path: name, Err: pathErr.Err}
	}

	return err
}

// requestOptions are what the requests of a page carry.
type requestOptions struct {
	userAgent string
	cookies   []api.Cookie
	headers   []api.ExtraHttpHeader
}

// bind binds the form fields of the options.
func (o *requestOptions) bind(form *api.FormData) {
	form.
		Cookies("cookies", &o.cookies).
		String("userAgent", &o.userAgent).
		ExtraHttpHeaders("extraHttpHeaders", &o.headers)
}

// jar returns the cookies of o, for an [http.Client]. A cookie no request can
// carry is a 400 error.
func (o *requestOptions) jar() (http.CookieJar, error) {
	if len(o.cookies) == 0 {
		return nil, nil
	}

	jar, err := cookiejar.New(nil)
	if err != nil {
		return nil, fmt.Errorf("create cookie jar: %w", err)
	}

	for i, c := range o.cookies {
		domain := strings.TrimPrefix(c.Domain, ".")
		cookie := &http.Cookie{Name: c.Name, Value: c.Value, Domain: domain, Path: c.Path, Secure: c.Secure, HttpOnly: c.HttpOnly} //nolint:gosec // the client chooses its attributes.

		path := c.Path
		if path == "" {
			path = "/"
		}
		target := &url.URL{Scheme: "https", Host: domain, Path: path}

		// A jar drops a cookie it refuses without a word, and reading one back
		// sorts all those of its domain: a jar per cookie tells at a cost that
		// does not depend on the others.
		probe, err := cookiejar.New(nil)
		if err != nil {
			return nil, fmt.Errorf("create cookie jar: %w", err)
		}
		probe.SetCookies(target, []*http.Cookie{cookie})

		if cookie.Valid() != nil || len(probe.Cookies(target)) == 0 {
			// The error may quote the value of the cookie, often a session:
			// the message says which cookie, and nothing of it.
			return nil, badRequest(fmt.Sprintf("Invalid form data: form field 'cookies' is invalid: cookie %d ('%s') has a name, a value, a domain or a path no request can carry", i, c.Name))
		}

		jar.SetCookies(target, []*http.Cookie{cookie})
	}

	return jar, nil
}

// client returns the client that fetches the resources of a page, bounded by
// the outbound rules and by the deadline of ctx.
func (o *requestOptions) client(ctx context.Context, logger *slog.Logger, outbound *gotenberg.OutboundPolicy) (*http.Client, error) {
	jar, err := o.jar()
	if err != nil {
		return nil, err
	}

	timeout := time.Minute
	deadline, ok := ctx.Deadline()
	if ok {
		timeout = time.Until(deadline)
	}

	userAgent := o.userAgent
	if userAgent == "" {
		userAgent = defaultUserAgent
	}

	client := outbound.NewHttpClient(timeout)
	client.Jar = jar
	client.Transport = &pageTransport{
		base:      gotenberg.NewTracingTransport(client.Transport),
		logger:    logger,
		userAgent: userAgent,
		headers:   api.NewExtraHttpHeaderSelector(logger, o.headers),
	}

	return client, nil
}

// errUnreachable is what the client learns of a request that got no answer:
// a refusal by the outbound rules reads as any other failure.
var errUnreachable = errors.New("the server gave no answer")

// pageTransport sends the requests of a page with the headers the client asked
// for, and keeps the reason of a failure in the logs.
type pageTransport struct {
	base      http.RoundTripper
	logger    *slog.Logger
	userAgent string
	headers   *api.ExtraHttpHeaderSelector
}

// RoundTrip sends req, a redirection being one more request.
func (t *pageTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	ctx := req.Context()
	rawURL := req.URL.String()

	// A RoundTripper must not modify the request.
	req = req.Clone(ctx)
	req.Header.Set("User-Agent", t.userAgent)
	for _, header := range t.headers.Select(ctx, rawURL) {
		req.Header.Set(header.Name, header.Value)
	}

	resp, err := t.base.RoundTrip(req)
	switch {
	case err == nil:
		return resp, nil
	case ctx.Err() != nil:
		return nil, ctx.Err()
	case gotenberg.FilterRule(err) != "":
		gotenberg.LogOutboundRefusal(ctx, t.logger, "outbound request blocked by the conversion filters", rawURL, err)
	default:
		t.logger.WarnContext(ctx, fmt.Sprintf("fetch '%s': %s", gotenberg.RedactURL(rawURL), err))
	}

	return nil, errUnreachable
}
