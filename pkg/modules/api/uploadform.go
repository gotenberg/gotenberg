package api

import (
	"bytes"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"net/url"
	"os"
	"strconv"
	"strings"
)

// uploadForm is a parsed "multipart/form-data" body. Its files are in the
// working directory of the request already.
type uploadForm struct {
	values map[string][]string
	files  map[string][]uploadedFile
}

// uploadedFile is a file of an [uploadForm].
type uploadedFile struct {
	// filename is the sanitized filename the file arrived under.
	filename string
	path     string
	size     int64
}

// The limits of a form are those of [multipart.Reader.ReadForm] for a
// [http.Request], and it counts what goes against them the same way. That
// method itself is no option: it keeps files in memory, or in a temporary file
// to copy them from.
const (
	// maxFormParts and maxFormHeaders hold unless GODEBUG says otherwise.
	maxFormParts   = 1000
	maxFormHeaders = 10000

	// formMemory is the room for field names, values and part headers.
	// The first files take up to formFileMemory of it.
	formMemory     = formFileMemory + 10<<20
	formFileMemory = 32 << 20

	// The overheads [multipart.Reader.ReadForm] adds to the lengths it counts.
	formEntryOverhead  = 200
	formHeaderOverhead = 400
	formFileOverhead   = 100
)

// readUploadForm reads the "multipart/form-data" body of req, and writes its
// files straight into the working directory. The error is the one
// [http.Request.ParseMultipartForm] returns for the same request, or the one of
// the disk.
func (ctx *Context) readUploadForm(req *http.Request) (*uploadForm, error) {
	mediaType, _, _ := mime.ParseMediaType(req.Header.Get("Content-Type"))
	switch mediaType {
	case "application/x-www-form-urlencoded":
		// Read to its end so that its sender gets to read the refusal.
		_, _ = io.Copy(io.Discard, req.Body)
		return nil, http.ErrNotMultipart
	case "multipart/mixed":
		// MultipartReader takes this type too.
		return nil, http.ErrNotMultipart
	}

	reader, err := req.MultipartReader()
	if err != nil {
		return nil, err
	}

	form, err := ctx.readParts(reader)
	if err != nil {
		return nil, err
	}

	// Its error comes after those of the body.
	_, err = url.ParseQuery(req.URL.RawQuery)
	if err != nil {
		return nil, err
	}

	return form, nil
}

func (ctx *Context) readParts(reader *multipart.Reader) (*uploadForm, error) {
	form := &uploadForm{
		values: make(map[string][]string),
		files:  make(map[string][]uploadedFile),
	}

	parts := godebugLimit("multipartmaxparts", maxFormParts)
	headers := godebugLimit("multipartmaxheaders", maxFormHeaders)
	memory := int64(formMemory)
	fileMemory := int64(formFileMemory)

	var value bytes.Buffer
	for {
		part, err := reader.NextPart()
		// Not errors.Is: a body cut short gives an error that wraps io.EOF.
		if err == io.EOF {
			return form, nil
		}
		if err != nil {
			return nil, err
		}

		headerCount, headerSize := measureHeader(part.Header)
		if parts == 0 || headerCount > headers || headerSize > memory {
			return nil, multipart.ErrMessageTooLarge
		}
		parts--

		field := part.FormName()
		if field == "" {
			continue
		}
		memory -= int64(len(field)) + formEntryOverhead

		filename := part.FileName()
		if filename == "" {
			value.Reset()
			n, err := io.CopyN(&value, part, memory+1)
			if err != nil && err != io.EOF {
				return nil, err
			}

			memory -= n
			if memory < 0 {
				return nil, multipart.ErrMessageTooLarge
			}

			form.values[field] = append(form.values[field], value.String())
			continue
		}

		headers -= headerCount
		memory -= headerSize + formHeaderOverhead + formEntryOverhead + formFileOverhead
		if memory < 0 {
			return nil, multipart.ErrMessageTooLarge
		}

		filename = SanitizeFilename(filename)
		path, size, err := ctx.createFile(filename, part)
		if err != nil {
			return nil, err
		}

		if size <= fileMemory {
			fileMemory -= size
			memory -= size
		}

		form.files[field] = append(form.files[field], uploadedFile{filename: filename, path: path, size: size})
	}
}

// measureHeader returns the number of values a part header holds, and its size
// in memory.
func measureHeader(header textproto.MIMEHeader) (count int, size int64) {
	for key, values := range header {
		count += len(values)
		size += int64(len(key)) + formEntryOverhead
		for _, value := range values {
			size += int64(len(value))
		}
	}

	return count, size
}

// godebugLimit returns the value of a setting of the GODEBUG environment
// variable, through which Go lets an operator change the limits of
// [multipart.Reader.ReadForm], or fallback without a valid one.
func godebugLimit(name string, fallback int) int {
	limit := fallback
	for setting := range strings.SplitSeq(os.Getenv("GODEBUG"), ",") {
		key, value, _ := strings.Cut(setting, "=")
		if key != name {
			continue
		}

		// The last one wins.
		limit = fallback
		n, err := strconv.Atoi(value)
		if err == nil && n >= 0 {
			limit = n
		}
	}

	return limit
}
