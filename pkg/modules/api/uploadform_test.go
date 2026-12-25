package api

import (
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/labstack/echo/v5"

	"github.com/gotenberg/gotenberg/v9/pkg/gotenberg"
)

// formPart is a part of a test body, whose boundary is "b".
func formPart(header, content string) string {
	return "--b\r\n" + header + "\r\n\r\n" + content + "\r\n"
}

func formValue(field, content string) string {
	return formPart(`Content-Disposition: form-data; name="`+field+`"`, content)
}

func formFile(field, filename, content string) string {
	return formPart(`Content-Disposition: form-data; name="`+field+`"; filename="`+filename+`"`, content)
}

const formEnd = "--b--\r\n"

// newUploadContext returns the context of a request with the given body, and
// the temporary directory, which belongs to the test alone.
func newUploadContext(t *testing.T, mkdirAll gotenberg.MkdirAll, target, contentType string, body io.Reader) (*Context, func(), string, error) {
	t.Helper()

	tempDir := t.TempDir()
	t.Setenv("TMPDIR", tempDir)

	req := httptest.NewRequest(http.MethodPost, target, body)
	req.Header.Set("Content-Type", contentType)
	echoCtx := echo.New().NewContext(req, httptest.NewRecorder())

	ctx, cancel, err := newContext(echoCtx, slog.New(slog.DiscardHandler), gotenberg.NewFileSystem(mkdirAll), time.Minute, gotenberg.Limit{}, downloadFromConfig{disable: true}, archiveConfig{maxEntries: 10, maxRatio: 100})

	return ctx, cancel, tempDir, err
}

// filesIn returns the size of every regular file under dir.
func filesIn(t *testing.T, dir string) map[string]int64 {
	t.Helper()

	files := make(map[string]int64)
	err := filepath.WalkDir(dir, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || !entry.Type().IsRegular() {
			return err
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		files[path] = info.Size()
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	return files
}

type readerFunc func(p []byte) (int, error)

func (f readerFunc) Read(p []byte) (int, error) { return f(p) }

// A file is on disk once, in the working directory, as soon as it arrives.
func TestNewContext_WritesUploadsAsTheyArrive(t *testing.T) {
	const size = 4 << 20

	start, end, _ := strings.Cut(formFile("files", "doc.pdf", "|"), "|")

	var during map[string]int64
	body := io.MultiReader(
		strings.NewReader(start),
		io.LimitReader(readerFunc(func(p []byte) (int, error) {
			for i := range p {
				p[i] = 'x'
			}
			return len(p), nil
		}), size),
		readerFunc(func([]byte) (int, error) {
			during = filesIn(t, os.TempDir())
			return 0, io.EOF
		}),
		strings.NewReader(end+formEnd),
	)

	ctx, cancel, tempDir, err := newUploadContext(t, new(gotenberg.OsMkdirAll), "/", "multipart/form-data; boundary=b", body)
	if err != nil {
		t.Fatalf("newContext: %v", err)
	}
	defer cancel()

	path := ctx.files["doc.pdf"]
	written, ok := during[path]
	if !ok || len(during) != 1 {
		t.Fatalf("files during the upload = %v, want %q alone", during, path)
	}
	if written < size-(128<<10) {
		t.Errorf("%d bytes on disk once %d arrived", written, size)
	}

	after := filesIn(t, tempDir)
	if len(after) != 1 || after[path] != size {
		t.Errorf("files after the upload = %v, want %q alone, of %d bytes", after, path, size)
	}
}

func TestNewContext_FormParts(t *testing.T) {
	disposition := `Content-Disposition: form-data; name="files"; `

	for _, tc := range []struct {
		scenario   string
		body       string
		wantFiles  map[string]string
		wantValues map[string][]string
	}{
		{scenario: "no part", body: formEnd},
		{
			scenario:   "values of one field keep their order",
			body:       formValue("a", "2") + formValue("b", "") + formValue("a", "1") + formEnd,
			wantValues: map[string][]string{"a": {"2", "1"}, "b": {""}},
		},
		{scenario: "empty file", body: formFile("files", "a.txt", "") + formEnd, wantFiles: map[string]string{"a.txt": ""}},
		{scenario: "empty filename is a value", body: formFile("files", "", "x") + formEnd, wantValues: map[string][]string{"files": {"x"}}},
		{scenario: "extended filename", body: formPart(disposition+`filename*=UTF-8''%C3%A9.txt`, "x") + formEnd, wantFiles: map[string]string{"é.txt": "x"}},
		{scenario: "filename with a path", body: formFile("files", "../dir/a.txt", "x") + formEnd, wantFiles: map[string]string{"a.txt": "x"}},
		{scenario: "filename with a backslash path", body: formFile("files", `C:\\dir\\a.txt`, "x") + formEnd, wantFiles: map[string]string{"a.txt": "x"}},
		{scenario: "filename with NUL and control characters", body: formPart(disposition+`filename*=UTF-8''a%00%0D%0Ab.t%00xt`, "x") + formEnd, wantFiles: map[string]string{"ab.txt": "x"}},
		{scenario: "filename without a name", body: formFile("files", "/", "x") + formEnd, wantFiles: map[string]string{"": "x"}},
		{scenario: "file without a field name", body: formPart(`Content-Disposition: form-data; filename="a.txt"`, "x") + formValue("a", "1") + formEnd, wantValues: map[string][]string{"a": {"1"}}},
		{scenario: "part of another disposition", body: formPart(`Content-Disposition: attachment; name="files"; filename="a.txt"`, "x") + formEnd},
		{
			scenario:   "quoted-printable",
			body:       formPart("Content-Transfer-Encoding: quoted-printable\r\n"+disposition+`filename="a.txt"`, "a=3Db=\r\nc") + formPart("Content-Transfer-Encoding: quoted-printable\r\nContent-Disposition: form-data; name=\"a\"", "=E2=82=AC") + formEnd,
			wantFiles:  map[string]string{"a.txt": "a=bc"},
			wantValues: map[string][]string{"a": {"€"}},
		},
		{
			scenario:  "files of one name, by field then by arrival",
			body:      formFile("b", "a.txt", "3") + formFile("a", "a.txt", "1") + formFile("a", "a.txt", "2") + formEnd,
			wantFiles: map[string]string{"a.txt": "1", "a (2).txt": "2", "a (3).txt": "3"},
		},
		{scenario: "text after the end", body: formFile("files", "a.txt", "x") + formEnd + "--b\r\nmore", wantFiles: map[string]string{"a.txt": "x"}},
	} {
		t.Run(tc.scenario, func(t *testing.T) {
			ctx, cancel, tempDir, err := newUploadContext(t, new(gotenberg.OsMkdirAll), "/", "multipart/form-data; boundary=b", strings.NewReader(tc.body))
			if err != nil {
				t.Fatalf("newContext: %v", err)
			}

			files := make(map[string]string)
			for name, path := range ctx.files {
				content, err := os.ReadFile(path)
				if err != nil {
					t.Fatal(err)
				}
				files[name] = string(content)
			}
			if !maps.Equal(files, tc.wantFiles) {
				t.Errorf("files = %q, want %q", files, tc.wantFiles)
			}
			if !maps.EqualFunc(ctx.values, tc.wantValues, slices.Equal[[]string]) {
				t.Errorf("values = %q, want %q", ctx.values, tc.wantValues)
			}

			cancel()
			if left := filesIn(t, tempDir); len(left) != 0 {
				t.Errorf("files left = %v", left)
			}
		})
	}
}

// An archive leaves the working directory with its entries only.
func TestNewContext_RemovesUnpackedArchives(t *testing.T) {
	archive := buildZip(t, zipEntry{name: "a.txt", content: []byte("x")})

	ctx, cancel, tempDir, err := newUploadContext(t, new(gotenberg.OsMkdirAll), "/", "multipart/form-data; boundary=b", strings.NewReader(formFile(ArchivesFormField, "site.zip", string(archive))+formEnd))
	if err != nil {
		t.Fatalf("newContext: %v", err)
	}
	defer cancel()

	left := filesIn(t, tempDir)
	if len(left) != 1 || left[ctx.files["a.txt"]] != 1 {
		t.Errorf("files = %v, want the entry alone", left)
	}
}

// noMkdirAll creates nothing, so that no file can be written.
type noMkdirAll struct{}

func (noMkdirAll) MkdirAll(string, os.FileMode) error { return nil }

func TestNewContext_RefusedForms(t *testing.T) {
	const (
		formType  = "multipart/form-data; boundary=b"
		malformed = "Malformed body: it does not match the 'Content-Type' header boundaries"
		notForm   = "Invalid 'Content-Type' header value: want 'multipart/form-data'"
	)
	file := formFile("files", "a.txt", strings.Repeat("x", 100<<10))

	for _, tc := range []struct {
		scenario    string
		mkdirAll    gotenberg.MkdirAll
		target      string
		contentType string
		body        io.Reader
		wantStatus  int
		wantMessage string
	}{
		{scenario: "cut in the middle of a file", body: strings.NewReader(file), wantStatus: http.StatusBadRequest, wantMessage: malformed},
		{scenario: "cut in a boundary, after a file", body: strings.NewReader(file + "--b"), wantStatus: http.StatusBadRequest, wantMessage: malformed},
		{scenario: "empty", body: strings.NewReader(""), wantStatus: http.StatusBadRequest, wantMessage: malformed},
		{scenario: "malformed header, after a file", body: strings.NewReader(file + formPart("Malformed", "x") + formEnd), wantStatus: http.StatusInternalServerError},
		{
			scenario:   "read error in the middle of a file",
			body:       io.MultiReader(strings.NewReader(file[:50<<10]), readerFunc(func([]byte) (int, error) { return 0, errors.New("broken") })),
			wantStatus: http.StatusBadRequest, wantMessage: "Malformed body: it does not follow the framing its headers announce",
		},
		{scenario: "malformed query, with a large file", target: "/?a=%zz", body: strings.NewReader(formFile("files", "a.txt", strings.Repeat("x", 33<<20)) + formEnd), wantStatus: http.StatusInternalServerError},
		{scenario: "file that cannot be written", mkdirAll: noMkdirAll{}, body: strings.NewReader(formFile("files", "a.EOF", "x") + formEnd), wantStatus: http.StatusInternalServerError},
		{scenario: "multipart/mixed", contentType: "multipart/mixed; boundary=b", body: strings.NewReader(file + formEnd), wantStatus: http.StatusUnsupportedMediaType, wantMessage: notForm},
		{scenario: "multipart/mixed without a boundary", contentType: "multipart/mixed", body: strings.NewReader(file + formEnd), wantStatus: http.StatusUnsupportedMediaType, wantMessage: notForm},
		{scenario: "URL-encoded", contentType: "application/x-www-form-urlencoded", body: strings.NewReader("a=1"), wantStatus: http.StatusUnsupportedMediaType, wantMessage: notForm},
		{scenario: "no boundary", contentType: "multipart/form-data", body: strings.NewReader(file + formEnd), wantStatus: http.StatusUnsupportedMediaType, wantMessage: "Invalid 'Content-Type' header value: no boundary"},
	} {
		t.Run(tc.scenario, func(t *testing.T) {
			if tc.mkdirAll == nil {
				tc.mkdirAll = new(gotenberg.OsMkdirAll)
			}
			if tc.target == "" {
				tc.target = "/"
			}
			if tc.contentType == "" {
				tc.contentType = formType
			}
			if tc.wantMessage == "" {
				tc.wantMessage = http.StatusText(tc.wantStatus)
			}

			_, cancel, tempDir, err := newUploadContext(t, tc.mkdirAll, tc.target, tc.contentType, tc.body)
			cancel()
			if err == nil {
				t.Fatal("expected an error")
			}

			status, message := ParseError(err)
			if status != tc.wantStatus || message != tc.wantMessage {
				t.Errorf("got %d %q, want %d %q (%v)", status, message, tc.wantStatus, tc.wantMessage, err)
			}
			if left := filesIn(t, tempDir); len(left) != 0 {
				t.Errorf("files left = %v", left)
			}
		})
	}
}

// The limits are those of [http.Request.ParseMultipartForm], and so is what
// goes against them.
func TestNewContext_FormLimits(t *testing.T) {
	x := func(n int) string { return strings.Repeat("x", n) }

	// The largest value a form may hold, next to the name of its field.
	const largest = 42<<20 - 200 - 1

	headers := func(n int, part string) string {
		return strings.Replace(part, "\r\n", "\r\n"+strings.Repeat("X-A: b\r\n", n-1), 1)
	}

	for _, tc := range []struct {
		scenario string
		godebug  string
		body     func() string
		refused  bool
	}{
		{scenario: "largest value", body: func() string { return formValue("a", x(largest)) }},
		{scenario: "value too large", body: func() string { return formValue("a", x(largest+1)) }, refused: true},
		{scenario: "a file leaves less room for values", body: func() string { return formFile("a", "a", x(30<<20)) + formValue("a", x(13<<20)) }, refused: true},
		{scenario: "a file over 32 MB does not", body: func() string { return formFile("a", "a", x(33<<20)) + formValue("a", x(41<<20)) }},
		{scenario: "most parts", body: func() string { return strings.Repeat(formFile("a", "a", ""), 1000) }},
		{scenario: "too many parts", body: func() string { return strings.Repeat(formValue("a", ""), 1001) }, refused: true},
		{scenario: "most parts of GODEBUG", godebug: "multipartmaxparts=1,a=b,multipartmaxparts=1001", body: func() string { return strings.Repeat(formValue("a", ""), 1001) }},
		{scenario: "too many parts for GODEBUG", godebug: "multipartmaxparts=2", body: func() string { return strings.Repeat(formValue("a", ""), 3) }, refused: true},
		{scenario: "invalid GODEBUG", godebug: "multipartmaxparts=1,multipartmaxparts=many", body: func() string { return strings.Repeat(formValue("a", ""), 1000) }},
		{scenario: "most headers", body: func() string { return strings.Repeat(headers(5000, formFile("a", "a", "")), 2) }},
		{scenario: "too many headers over several files", body: func() string {
			return headers(5000, formFile("a", "a", "")) + headers(5001, formFile("a", "a", ""))
		}, refused: true},
		{scenario: "headers of values do not add up", body: func() string { return strings.Repeat(headers(9000, formValue("a", "")), 2) }},
		{scenario: "too many headers for GODEBUG", godebug: "multipartmaxheaders=3", body: func() string { return strings.Repeat(headers(2, formFile("a", "a", "")), 2) }, refused: true},
	} {
		t.Run(tc.scenario, func(t *testing.T) {
			t.Setenv("GODEBUG", tc.godebug)

			_, cancel, tempDir, err := newUploadContext(t, new(gotenberg.OsMkdirAll), "/", "multipart/form-data; boundary=b", io.MultiReader(strings.NewReader(tc.body()), strings.NewReader(formEnd)))
			cancel()

			if tc.refused != (err != nil) {
				t.Fatalf("error = %v, want one: %t", err, tc.refused)
			}
			if err != nil {
				if status, _ := ParseError(err); status != http.StatusInternalServerError {
					t.Errorf("status = %d, want %d", status, http.StatusInternalServerError)
				}
			}
			if left := filesIn(t, tempDir); len(left) != 0 {
				t.Errorf("files left = %v", left)
			}
		})
	}
}

// A body limit does not make room in memory for a body that is no form.
func TestReadUploadForm_DiscardsURLEncodedBody(t *testing.T) {
	const size = 32 << 20

	body := io.LimitReader(readerFunc(func(p []byte) (int, error) {
		for i := range p {
			p[i] = 'x'
		}
		return len(p), nil
	}), size)
	req := httptest.NewRequest(http.MethodPost, "/", body)
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Body = http.MaxBytesReader(httptest.NewRecorder(), req.Body, 2*size)

	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	_, err := new(Context).readUploadForm(req)
	runtime.ReadMemStats(&after)

	if !errors.Is(err, http.ErrNotMultipart) {
		t.Errorf("error = %v, want %v", err, http.ErrNotMultipart)
	}
	if n, _ := req.Body.Read(make([]byte, 1)); n != 0 {
		t.Error("the body is not read to its end")
	}
	if allocated := after.TotalAlloc - before.TotalAlloc; allocated > size/8 {
		t.Errorf("%d bytes allocated for a body of %d", allocated, size)
	}
}
