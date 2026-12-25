package pdf

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"

	"github.com/gotenberg/litho/pkg/models"
	litho "github.com/gotenberg/litho/pkg/pdf"
	"go.opentelemetry.io/otel/attribute"

	"github.com/gotenberg/gotenberg/v9/pkg/gotenberg"
	"github.com/gotenberg/gotenberg/v9/pkg/modules/api"
)

const (
	// extractionRatio is how many times the size of its PDFs a request may
	// extract. Deflate, the usual filter of an attachment, reaches 1,000 on
	// content that repeats itself, and hardly passes 20 on documents.
	extractionRatio = 100

	// minExtractedSize is what a file counts for at least: the block even a
	// file of one byte takes on most disks.
	minExtractedSize = 4096
)

// extractionRoom bounds the files a request extracts, all its PDFs together. A
// PDF may name one attachment thousands of times, each a file of its own, or
// hold highly compressed ones: the limit of a stream alone would let a few
// kilobytes fill the disk. It is safe for concurrent use.
type extractionRoom struct {
	size   int64
	taken  atomic.Int64
	stream gotenberg.Limit
}

// newExtractionRoom returns the room of a request that gives docs, and files
// for its stages to name: extractionRatio times their size, or the maximum of
// a stream when it is larger, so that one attachment within that maximum
// always fits.
func (p *Processor) newExtractionRoom(docs []document, files map[string]string) (*extractionRoom, error) {
	paths := documentPaths(docs)
	for _, path := range files {
		if !slices.Contains(paths, path) {
			paths = append(paths, path)
		}
	}

	var given int64
	for _, path := range paths {
		info, err := os.Stat(path)
		if err != nil {
			return nil, fmt.Errorf("measure the files of the request: %w", err)
		}
		given += info.Size()
	}

	stream := p.limits.MaxStreamBytes
	if stream == 0 {
		stream = litho.DefaultLimits().MaxStreamBytes
	}

	return &extractionRoom{size: max(stream, extractionRatio*given), stream: p.configured.stream}, nil
}

// take takes n bytes of the room, or fails when it has less left.
func (r *extractionRoom) take(n int64) error {
	if r.taken.Add(n) <= r.size {
		return nil
	}

	return &stageInputError{message: fmt.Sprintf(
		`the attachments of the request take more than %s once extracted, the most for the size of its PDFs; set "name" to extract one, send fewer PDFs, or raise %s`,
		r.stream.Format(r.size), raise("pdf-max-stream-bytes", r.stream),
	)}
}

// extractionWriter writes a file within room, which already counts the next
// counted bytes of it.
type extractionWriter struct {
	io.Writer
	room    *extractionRoom
	counted int64
}

func (w *extractionWriter) Write(b []byte) (int, error) {
	n := int64(len(b))
	if n > w.counted {
		err := w.room.take(n - w.counted)
		if err != nil {
			return 0, err
		}
		w.counted = n
	}
	w.counted -= n

	return w.Writer.Write(b)
}

// extractedFile is an attachment written to disk, and the name it comes back
// under.
type extractedFile struct {
	path string
	name string
}

// extractAttachments writes the files each document embeds, the one s names
// or every one, and returns their paths, document after document. A file
// factur-x.xml embedded in invoice.pdf comes back as invoice_factur-x.xml, so
// that documents embedding the same name do not collide in the ZIP.
func (p *Processor) extractAttachments(ctx *api.Context, s *extractAttachmentsStage, docs []document, password string, room *extractionRoom) ([]string, error) {
	extracted := make([][]extractedFile, len(docs))

	err := p.forEachInputPathIndexed(ctx, documentPaths(docs), func(i int, _ string) error {
		var err error
		extracted[i], err = p.extractAttachmentsOne(ctx, s, docs[i], password, room)
		if err != nil {
			return &stageError{op: s.op(), filename: docs[i].filename, err: err}
		}

		return nil
	})
	if err != nil {
		for _, f := range slices.Concat(extracted...) {
			_ = os.Remove(f.path)
		}

		return nil, err
	}

	// Named here rather than per document: the names must be unique across
	// documents, and numbered in document order whichever finishes first.
	var paths []string
	taken := make(map[string]int)

	for _, files := range extracted {
		for _, f := range files {
			ctx.RegisterDiskPath(f.path, uniqueName(f.name, taken))
			paths = append(paths, f.path)
		}
	}

	return paths, nil
}

// extractAttachmentsOne writes the files d embeds, and returns the ones it
// wrote, even when it fails.
func (p *Processor) extractAttachmentsOne(ctx *api.Context, s *extractAttachmentsStage, d document, password string, room *extractionRoom) (_ []extractedFile, err error) {
	spanCtx, span := gotenberg.Tracer().Start(ctx, "pdf.extract-attachments")
	defer func() {
		_ = gotenberg.SetSpanStatus(span, err, errorType(err))
		span.End()
	}()

	r, err := p.open(spanCtx, ctx.Log(), d.path, password)
	if err != nil {
		return nil, err
	}
	defer func() { _ = r.Close() }()

	embedded, err := r.EmbeddedFiles(spanCtx)
	if err != nil {
		return nil, fmt.Errorf("read the embedded files: %w", err)
	}

	files, err := selectAttachments(embedded, s.Name)
	if err != nil {
		return nil, err
	}

	span.SetAttributes(attribute.Int("gotenberg.pdf.attachment.count", len(files)))

	base := strings.TrimSuffix(d.filename, filepath.Ext(d.filename))
	out := make([]extractedFile, 0, len(files))

	for _, f := range files {
		name := attachmentFilename(base, f.Name)
		path := ctx.GeneratePath(filepath.Ext(name))

		err = writeAttachment(spanCtx, path, f, room)
		if err != nil {
			return out, fmt.Errorf("write attachment %q: %w", f.Name, err)
		}

		out = append(out, extractedFile{path: path, name: name})
	}

	return out, nil
}

// selectAttachments returns the files named name, or every file when name is
// empty. Finding none is the client's mistake, not an empty answer.
func selectAttachments(files []models.EmbeddedFile, name string) ([]models.EmbeddedFile, error) {
	if name == "" {
		if len(files) == 0 {
			return nil, &stageInputError{message: "the PDF has no attachments"}
		}

		return files, nil
	}

	var selected []models.EmbeddedFile
	var names []string

	for _, f := range files {
		if f.Name == name {
			selected = append(selected, f)
		}
		names = append(names, f.Name)
	}

	if len(selected) == 0 {
		return nil, missingAttachmentError(name, names)
	}

	return selected, nil
}

// attachmentFilename returns the name an attachment comes back under: the
// document's base name, then the attachment's. The attachment's name comes
// from the PDF as it holds it, so it goes through [api.PortableFilename]
// first: a directory in it would otherwise drop the base name.
func attachmentFilename(base, name string) string {
	return base + "_" + api.PortableFilename(name)
}

// uniqueName returns name, or a numbered variant of it, invoice_factur-x_2.xml
// for instance, when taken already holds it, and records the result in taken.
// taken maps each name to the number its next variant tries first: a PDF may
// hold thousands of attachments of one name, and trying every number again for
// each would cost the square of their count.
func uniqueName(name string, taken map[string]int) string {
	next, exists := taken[name]
	if !exists {
		taken[name] = 2

		return name
	}

	ext := filepath.Ext(name)
	stem := strings.TrimSuffix(name, ext)

	for {
		candidate := fmt.Sprintf("%s_%d%s", stem, next, ext)
		next++

		_, exists = taken[candidate]
		if !exists {
			taken[name] = next
			taken[candidate] = 2

			return candidate
		}
	}
}

// writeAttachment streams the decoded content of f into a new file at path.
// litho bounds the decoded bytes by the stream budget, --pdf-max-stream-bytes:
// an attachment past it, or past room, leaves no file behind.
func writeAttachment(ctx context.Context, path string, f models.EmbeddedFile, room *extractionRoom) error {
	if f.Open == nil {
		return fmt.Errorf("attachment %q has no content", f.Name)
	}

	err := room.take(minExtractedSize)
	if err != nil {
		return err
	}

	in, err := f.Open(ctx)
	if litho.IsInvalidInput(err) {
		return attachmentInputError(f.Name, err)
	}

	if err != nil {
		return fmt.Errorf("open: %w", err)
	}
	defer func() { _ = in.Close() }()

	out, err := os.Create(path) //nolint:gosec // path is generated within the request's directory.
	if err != nil {
		return fmt.Errorf("create file: %w", err)
	}

	_, err = io.Copy(&extractionWriter{Writer: out, room: room, counted: minExtractedSize}, in)
	closeErr := out.Close()

	if err == nil && closeErr == nil {
		return nil
	}

	_ = os.Remove(path)

	if litho.IsInvalidInput(err) {
		return attachmentInputError(f.Name, err)
	}

	if err != nil {
		return fmt.Errorf("copy: %w", err)
	}

	return fmt.Errorf("close file: %w", closeErr)
}

// attachmentInputError words a failure the attachment's data caused. The
// client knows the attachment by its name, not by the step.
func attachmentInputError(name string, err error) error {
	return &stageInputError{message: fmt.Sprintf("attachment %q: %s", name, err), err: err}
}
