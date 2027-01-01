package pdf

import (
	"context"
	"errors"
	"fmt"
	"iter"
	"log/slog"
	"maps"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/gotenberg/litho/pkg/models"
	litho "github.com/gotenberg/litho/pkg/pdf"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"

	"github.com/gotenberg/gotenberg/v9/pkg/gotenberg"
	"github.com/gotenberg/gotenberg/v9/pkg/modules/api"
)

// Processor runs [Stages] on PDF documents with litho. It is safe for
// concurrent use. The zero value uses litho's default limits and HTTP client,
// and remediates, renders and redacts without the system's fonts.
type Processor struct {
	limits models.Limits
	fonts  litho.RemediateOption
	// renderFonts draws the fonts a document does not embed, and bounds their
	// glyphs for a redaction. litho bundles no font program: without it, such
	// a font renders as boxes.
	renderFonts litho.RenderOption
	// textFonts draws the text the standard fonts cannot, outside Windows-1252:
	// a stamp's, or a form value flatten-form draws into the page.
	textFonts  litho.FontSource
	httpClient func(ctx context.Context) *http.Client
	files      fileConcurrency
	// pool is the memory all requests share, nil when they share none.
	pool *litho.MemoryPool
	// sharedMemory is the size of the pool, 0 without a bound.
	sharedMemory int64
	// configured holds the limits as the operator wrote them, for the
	// messages.
	configured configuredLimits

	// disableStages refuses the "stages" field of the conversion routes.
	disableStages bool
}

// stageError locates a failure to a stage and a document, for the client.
type stageError struct {
	op       string
	filename string
	err      error
}

func (e *stageError) Error() string {
	return fmt.Sprintf("stage %q on %q: %s", e.op, e.filename, e.err)
}

func (e *stageError) Unwrap() error { return e.err }

// document is a PDF the stages produced or received, and the filename its
// output carries.
type document struct {
	path     string
	filename string
}

// FailOnLimitReachedFormField is the form field of [FailOnLimitReached].
const FailOnLimitReachedFormField = "failOnLimitReached"

// RunOption changes how [Processor.Run] runs its stages.
type RunOption func(*runOutcome)

// FailOnLimitReached, when fail is true, answers a 400 error where a stage
// would draw a picture past a limit at a lower resolution, or leave it out,
// and warn.
func FailOnLimitReached(fail bool) RunOption {
	return func(o *runOutcome) { o.failOnLimitReached = fail }
}

// Run runs stages on the PDFs at inputPaths, in order, and returns the paths
// of the resulting PDFs, then those of the files a last render or extraction
// writes, or these files alone when that stage drops the PDFs. files maps the
// uploaded filenames the stages read to their paths on disk.
//
// A document keeps its filename through the stages. "merge" and "compose"
// name their output after the first document, and "split" numbers its
// outputs. Without stages,
// Run returns inputPaths.
//
// Run takes the working directory over: it removes what neither inputPaths nor
// files name, then each document once the stages are done with it, inputs
// included. On success, the paths it returns and files are left.
//
// A failure the request causes, such as a page range past the last page or a
// wrong password, returns a 400 error naming the stage and the document.
//
// A "remediate" stage sets the [ResidualHeader] and [RolledBackHeader] output
// headers, summed over the documents, and logs the details of each. What a
// stage leaves out of a page, or draws other than the PDF asks, goes to the
// warnings of the output and to the logs.
func (p *Processor) Run(ctx *api.Context, stages Stages, inputPaths []string, files map[string]string, opts ...RunOption) ([]string, error) {
	p.shareRequestMemory(ctx)

	outcome := new(runOutcome)
	for _, opt := range opts {
		opt(outcome)
	}

	paths, err := p.run(ctx, stages, inputPaths, files, outcome)
	if err != nil {
		return nil, handleError(err, ctx.DirPath(), p.configured)
	}

	if stages.remediates() {
		ctx.SetOutputHeader(ResidualHeader, strconv.Itoa(outcome.residual))
		ctx.SetOutputHeader(RolledBackHeader, strconv.Itoa(outcome.rolledBack))
	}
	ctx.AddWarnings(outcome.warnings...)

	return paths, nil
}

// ShareMemory returns a copy of ctx whose litho work takes its memory from
// what all requests share, --shared-max-memory (env SHARED_MAX_MEMORY). The
// work waits when there is not enough, and what it opens counts until it is
// closed. The work under one copy takes its turn as one request.
func (p *Processor) ShareMemory(ctx context.Context) context.Context {
	return litho.ContextWithMemoryPool(ctx, p.pool)
}

// shareRequestMemory has the work under ctx share memory, see
// [Processor.ShareMemory].
func (p *Processor) shareRequestMemory(ctx *api.Context) {
	// A context built as a literal embeds none.
	if ctx.Context != nil {
		ctx.Context = p.ShareMemory(ctx.Context)
	}
}

// SharedMemory returns the bytes of memory all requests share, or 0 when
// nothing bounds them. See [Processor.ShareMemory].
func (p *Processor) SharedMemory() int64 {
	return p.sharedMemory
}

// Limits returns the budgets litho reads a PDF under, the --pdf-max-* flags.
func (p *Processor) Limits() models.Limits {
	return p.limits
}

// ImagePixelLimit returns the largest picture Gotenberg decodes,
// --pdf-max-image-pixels (env PDF_MAX_IMAGE_PIXELS).
func (p *Processor) ImagePixelLimit() gotenberg.Limit {
	return p.configured.imagePixels
}

func (p *Processor) run(ctx *api.Context, stages Stages, inputPaths []string, files map[string]string, outcome *runOutcome) ([]string, error) {
	docs := make([]document, len(inputPaths))
	for i, path := range inputPaths {
		docs[i] = document{path: path, filename: ctx.OriginalFilename(path)}
	}

	password := ""
	if len(stages) > 0 {
		if d, ok := stages[0].(*decryptStage); ok {
			password = d.Password
		}
	}

	stageFilePaths := slices.Collect(maps.Values(files))
	ctx.KeepOnly(slices.Concat(inputPaths, stageFilePaths)...)

	err := p.checkOutputCount(ctx, stages, docs, files, password)
	if err != nil {
		return nil, err
	}

	// Render and the extractions come last, and write no document: they read
	// the final ones.
	var final finalReader
	if len(stages) > 0 {
		if s, ok := stages[len(stages)-1].(finalReader); ok {
			final = s
			stages = stages[:len(stages)-1]
		}
	}

	// Measured here: the PDFs the stages write may be far larger than the ones
	// the request gives.
	var room *extractionRoom
	if _, ok := final.(*extractAttachmentsStage); ok {
		room, err = p.newExtractionRoom(docs, files)
		if err != nil {
			return nil, err
		}
	}

	// optimize rewrites a document decrypted: only decrypt, which removes the
	// encryption on purpose, or encrypt, which applies one, make that safe. A
	// decrypt stage without a password counts: an owner-password-only PDF
	// opens with an empty user password.
	encryptionHandled := slices.ContainsFunc(stages, func(s stage) bool { return s.op() == "encrypt" || s.op() == "decrypt" })

	for i := 0; i < len(stages); {
		switch s := stages[i].(type) {
		case *mergeStage:
			docs, err = p.merge(ctx, s, docs, password)
			i++
		case *splitStage:
			docs, err = p.split(ctx, s, docs, password, files)
			i++
		case *composeStage:
			docs, err = p.compose(ctx, s, docs, password)
			i++
		default:
			end := runEnd(stages, i)
			docs, err = p.runEach(ctx, stages[i:end], docs, password, encryptionHandled, files, outcome)
			i = end
		}

		if err != nil {
			return nil, err
		}

		ctx.KeepOnly(slices.Concat(documentPaths(docs), stageFilePaths)...)

		// Only inputs may be encrypted: decrypt is the first stage, and it
		// removes the encryption from everything it writes.
		password = ""
	}

	var read []string
	switch s := final.(type) {
	case *renderStage:
		read, err = p.render(ctx, s, docs, finalPassword(stages, password), outcome)
	case *extractAttachmentsStage:
		read, err = p.extractAttachments(ctx, s, docs, finalPassword(stages, password), room)
	case *extractTextStage:
		read, err = p.extractText(ctx, s, docs, finalPassword(stages, password))
	}
	if err != nil {
		return nil, err
	}

	if final != nil && final.dropsPdf() {
		ctx.KeepOnly(slices.Concat(read, stageFilePaths)...)

		return read, nil
	}

	paths := make([]string, len(docs), len(docs)+len(read))
	for i, d := range docs {
		paths[i] = d.path
	}

	return append(paths, read...), nil
}

// finalPassword returns the password that opens the final documents: the
// one of the encryption the stages apply, or, without stages, the one of the
// inputs.
func finalPassword(stages Stages, inputPassword string) string {
	if len(stages) == 0 {
		return inputPassword
	}

	for _, s := range stages {
		if e, ok := s.(*encryptStage); ok {
			if e.OwnerPassword != "" {
				return e.OwnerPassword
			}

			return e.UserPassword
		}
	}

	return ""
}

// runEnd returns the index after the run of stages starting at start. A run
// shares one litho pipeline, so it stops before a merge, a split or a
// compose, which reshape the list of documents, and after a stage that
// changes the page
// count, so that every page range in a run counts the same pages.
//
// A run that decrypts also stops before a signature or a timestamp. litho
// signs an encrypted PDF under its own encryption, and refuses to sign one it
// decrypts in the same pipeline ([litho.ErrSignFullRewriteIncompatible]). The
// next run reads the decrypted file the stages wrote, and signs that.
func runEnd(stages Stages, start int) int {
	_, decrypts := stages[start].(*decryptStage)

	end := start
	for end < len(stages) {
		switch stages[end].(type) {
		case *mergeStage, *splitStage, *composeStage:
			return end
		case *signStage, *timestampStage:
			if decrypts {
				return end
			}
		case *selectStage, *deleteStage, *insertStage:
			return end + 1
		}

		end++
	}

	return end
}

// open opens the PDF at path with the processor's limits, and reads its page
// tree: litho opens a truncated or corrupt file lazily, and a route that never
// reads the pages, such as metadata, or a merge of one file, would answer a
// document it cannot read as if it were fine.
func (p *Processor) open(ctx context.Context, logger *slog.Logger, path, password string) (*litho.Reader, error) {
	opts := []litho.OpenOption{litho.WithLimits(p.limits)}
	if logger != nil {
		// litho warns about what it could not do as asked, such as a form
		// value no installed font draws; its debug records stay out.
		opts = append(opts, litho.WithLogger(slog.New(gotenberg.LevelFilter(logger.Handler(), slog.LevelWarn))))
	}
	if password != "" {
		opts = append(opts, litho.WithPassword(password))
	}

	r, err := litho.OpenFile(ctx, path, opts...)
	if err != nil {
		return nil, inputError("open PDF", err)
	}

	_, err = r.PageCount(ctx)
	if err != nil {
		_ = r.Close()

		return nil, inputError("open PDF: count pages", err)
	}

	return r, nil
}

// inputError wraps a litho failure with the step it failed at, for the logs.
// One litho refuses as invalid input, such as a malformed document, keeps
// litho's own message for the client: the step means nothing to it, and
// litho's message already names what failed, such as the page.
func inputError(step string, err error) error {
	wrapped := fmt.Errorf("%s: %w", step, err)
	if litho.IsInvalidInput(err) {
		return &stageInputError{message: err.Error(), err: wrapped}
	}

	return wrapped
}

// write runs pipeline, the stages ops, into a new file named filename and
// returns its document. The pipeline runs its stages as it writes, so the
// pdf.write span holds the spans of the edits.
func (p *Processor) write(ctx *api.Context, pipeline *litho.Pipeline, ops []string, filename string, opts ...litho.WriteOption) (_ document, err error) {
	spanCtx, span := gotenberg.Tracer().Start(ctx, "pdf.write",
		trace.WithAttributes(attribute.StringSlice("gotenberg.pdf.stages", ops)),
	)
	defer func() {
		_ = gotenberg.SetSpanStatus(span, err, errorType(err))
		span.End()
	}()

	path := ctx.GeneratePath(".pdf")

	out, err := os.Create(path)
	if err != nil {
		return document{}, fmt.Errorf("create output file: %w", err)
	}

	var client *http.Client
	if p.httpClient != nil {
		client = p.httpClient(ctx)
	}

	writeCtx := litho.ContextWithHTTPClient(spanCtx, client)
	var dropped []models.DroppedSignature
	_, err = pipeline.WriteTo(writeCtx, out, append(opts, litho.WithPipelineTempDir(ctx.DirPath()), litho.WithDroppedSignatures(&dropped))...)

	closeErr := out.Close()
	if err != nil {
		return document{}, err
	}

	if closeErr != nil {
		return document{}, fmt.Errorf("close output file: %w", closeErr)
	}

	if len(dropped) > 0 {
		ctx.Log().InfoContext(ctx, fmt.Sprintf("%s removed %d signature(s) to write '%s'", strings.Join(ops, ", "), len(dropped), filename))
	}

	ctx.RegisterDiskPath(path, filename)

	return document{path: path, filename: filename}, nil
}

// merge appends every document, in order, into one named after the first.
// With file bookmarks, each document gets a top-level bookmark at its first
// page, its own outline nested under it, even when it is the only one.
func (p *Processor) merge(ctx *api.Context, s *mergeStage, docs []document, password string) ([]document, error) {
	if len(docs) == 0 {
		return docs, nil
	}

	if s.FileBookmarks != nil {
		err := checkLabelNames(s.FileBookmarks, docs)
		if err != nil {
			return nil, &stageError{op: "merge", filename: docs[0].filename, err: err}
		}
	}

	// A single document without file bookmarks is not rewritten, but it is
	// read all the same: merge must not hand back a file the other routes
	// refuse.
	if len(docs) == 1 && s.FileBookmarks == nil {
		r, err := p.open(ctx, ctx.Log(), docs[0].path, password)
		if err != nil {
			return nil, &stageError{op: "merge", filename: docs[0].filename, err: err}
		}

		_ = r.Close()

		return docs, nil
	}

	readers := make([]*litho.Reader, 0, len(docs))
	defer func() {
		for _, r := range readers {
			_ = r.Close()
		}
	}()

	for _, d := range docs {
		r, err := p.open(ctx, ctx.Log(), d.path, password)
		if err != nil {
			return nil, &stageError{op: "merge", filename: d.filename, err: err}
		}

		readers = append(readers, r)
	}

	var pipeline *litho.Pipeline

	switch {
	case s.FileBookmarks == nil:
		pipeline = litho.NewPipeline().Open(readers[0]).Merge(readers[1:])
	case len(readers) == 1:
		// litho merges two documents or more. One document keeps its pages
		// and gains the bookmark in an update, as set-bookmarks does.
		outline, err := readers[0].Bookmarks(ctx)
		if err != nil {
			return nil, &stageError{op: "merge", filename: docs[0].filename, err: err}
		}

		bookmarks := []models.Bookmark{{
			Title:      fileBookmarkLabels(ctx, s.FileBookmarks, readers, docs)[0],
			PageNumber: 1,
			Children:   outline,
		}}

		pipeline = litho.NewPipeline().Open(readers[0]).Apply(func(_ context.Context, w *litho.Writer) error {
			w.SetBookmarks(bookmarks)
			return nil
		})
	default:
		pipeline = litho.NewPipeline().Open(readers[0]).Merge(readers[1:], litho.WithBookmarks(litho.BookmarkOptions{
			Handling:       models.BookmarkUpdate,
			WrapEachSource: true,
			SourceLabels:   fileBookmarkLabels(ctx, s.FileBookmarks, readers, docs),
		}))
	}

	merged, err := p.write(ctx, pipeline, []string{"merge"}, docs[0].filename, signatureRemoval(s)...)
	if err != nil {
		return nil, &stageError{op: "merge", filename: failedSource(err, readers, docs), err: err}
	}

	return []document{merged}, nil
}

// checkLabelNames refuses a label of b for a filename no document has.
func checkLabelNames(b *fileBookmarks, docs []document) error {
	for _, name := range sortedKeys(b.Labels) {
		if !slices.ContainsFunc(docs, func(d document) bool { return d.filename == name }) {
			return &stageInputError{message: fmt.Sprintf(`"fileBookmarks.labels" must name an uploaded PDF, got %q; the uploaded PDFs are %s`, name, documentNames(docs))}
		}
	}

	return nil
}

// fileBookmarkLabels returns the label of each document's bookmark, in order
// (see [fileBookmarks]). A title that cannot be read is skipped, with a
// warning.
func fileBookmarkLabels(ctx *api.Context, b *fileBookmarks, readers []*litho.Reader, docs []document) []string {
	labels := make([]string, len(docs))

	for i, d := range docs {
		if label, ok := b.Labels[d.filename]; ok {
			labels[i] = label
			continue
		}

		for _, source := range b.sources() {
			switch source {
			case "title":
				metadata, err := readers[i].Metadata(ctx)
				if err != nil {
					ctx.Log().WarnContext(ctx, fmt.Sprintf("read the title of '%s' for its bookmark: %s", d.filename, err))
					continue
				}

				if title := metadata["Title"]; strings.TrimSpace(title) != "" {
					labels[i] = title
				}
			case "filename":
				labels[i] = strings.TrimSuffix(d.filename, filepath.Ext(d.filename))
				if strings.TrimSpace(labels[i]) == "" {
					labels[i] = d.filename
				}
			}

			if labels[i] != "" {
				break
			}
		}
	}

	return labels
}

// compose draws the pages the placements of s name, each from the document
// its source names, on new pages, and returns that one document, named after
// the first.
func (p *Processor) compose(ctx *api.Context, s *composeStage, docs []document, password string) ([]document, error) {
	if len(docs) == 0 {
		return docs, nil
	}

	failed := func(err error) error {
		return &stageError{op: "compose", filename: docs[0].filename, err: err}
	}

	sources := make([]int, len(s.Placements))
	placed := make([]bool, len(docs))

	for i, pl := range s.Placements {
		source, err := composeSource(pl.Source, docs)
		if err != nil {
			return nil, failed(err)
		}

		sources[i] = source
		placed[source] = true
	}

	for i, ok := range placed {
		if !ok {
			return nil, failed(&stageInputError{message: fmt.Sprintf(`"placements" must place every uploaded PDF: %q is not placed`, docs[i].filename)})
		}
	}

	readers := make([]*litho.Reader, 0, len(docs))
	defer func() {
		for _, r := range readers {
			_ = r.Close()
		}
	}()

	for _, d := range docs {
		r, err := p.open(ctx, ctx.Log(), d.path, password)
		if err != nil {
			return nil, &stageError{op: "compose", filename: d.filename, err: err}
		}

		readers = append(readers, r)
	}

	placements := make([]litho.Placement, len(s.Placements))
	for i, pl := range s.Placements {
		placements[i] = litho.Placement{
			Source:     readers[sources[i]],
			Page:       pl.SourcePage,
			TargetPage: pl.Page,
			X:          pl.X,
			Y:          pl.Y,
			Scale:      derefOr(pl.Scale, 0),
			Rotation:   pl.Rotation,
		}
	}

	pipeline := litho.NewPipeline().Compose(s.width*pointsPerInch, s.height*pointsPerInch, placements)

	composed, err := p.write(ctx, pipeline, []string{"compose"}, docs[0].filename, signatureRemoval(s)...)
	if err != nil {
		return nil, &stageError{op: "compose", filename: failedSource(err, readers, docs), err: err}
	}

	return []document{composed}, nil
}

// failedSource names the document of docs, each read by the reader of the same
// index, that made writing them as one fail: the encrypted one when err tells
// the output cannot keep its encryption, else the first.
func failedSource(err error, readers []*litho.Reader, docs []document) string {
	if errors.Is(err, litho.ErrEncryptionDropped) {
		i := slices.IndexFunc(readers, (*litho.Reader).IsEncrypted)
		if i >= 0 {
			return docs[i].filename
		}
	}

	return docs[0].filename
}

// pointsPerInch converts the inches of a compose stage's page size to the
// points litho takes.
const pointsPerInch = 72

// composeSource returns the index, in docs, of the document a placement's
// source names: the only one when name is empty.
func composeSource(name string, docs []document) (int, error) {
	if name == "" {
		if len(docs) == 1 {
			return 0, nil
		}

		return 0, &stageInputError{message: fmt.Sprintf(`"source" must name one of the uploaded PDFs when several are uploaded: %s`, documentNames(docs))}
	}

	for i, d := range docs {
		if d.filename == name {
			return i, nil
		}
	}

	return 0, &stageInputError{message: fmt.Sprintf(`"source" must name an uploaded PDF, got %q; the uploaded PDFs are %s`, name, documentNames(docs))}
}

// documentNames lists the filenames of docs, in order, for a client.
func documentNames(docs []document) string {
	names := make([]string, len(docs))
	for i, d := range docs {
		names[i] = d.filename
	}

	return strings.Join(names, ", ")
}

// split turns each document into several, numbered from 0 after it.
func (p *Processor) split(ctx *api.Context, s *splitStage, docs []document, password string, files map[string]string) ([]document, error) {
	parts := make([][]document, len(docs))

	err := p.forEachInputPathIndexed(ctx, documentPaths(docs), func(i int, _ string) error {
		var err error
		parts[i], err = p.splitOne(ctx, s, docs[i], password)
		if err != nil {
			return &stageError{op: "split", filename: docs[i].filename, err: err}
		}
		removeConsumed(ctx, docs[i], files)

		return nil
	})
	if err != nil {
		return nil, err
	}

	var out []document
	for _, part := range parts {
		out = append(out, part...)
	}

	return out, nil
}

func (p *Processor) splitOne(ctx *api.Context, s *splitStage, d document, password string) ([]document, error) {
	r, err := p.open(ctx, ctx.Log(), d.path, password)
	if err != nil {
		return nil, err
	}
	defer func() { _ = r.Close() }()

	pageCount, err := r.PageCount(ctx)
	if err != nil {
		return nil, fmt.Errorf("count pages: %w", err)
	}

	// Every range is checked before any part is written, at a cost that grows
	// with the ranges' length alone.
	for _, spec := range s.Ranges {
		err = validatePages(spec, pageCount)
		if err != nil {
			return nil, pageOptionError("ranges", spec, err)
		}
	}

	base := strings.TrimSuffix(d.filename, filepath.Ext(d.filename))
	var parts []document

	// Each group is resolved when its part is written, so a split holds one
	// group in memory at a time, and the request's deadline stops it between
	// parts.
	for pages, err := range splitGroups(s, pageCount) {
		if err != nil {
			return nil, err
		}

		err = ctx.Err()
		if err != nil {
			return nil, err
		}

		part, err := p.write(ctx, litho.NewPipeline().Open(r).Split(pages), []string{"split"}, fmt.Sprintf("%s_%d.pdf", base, len(parts)), signatureRemoval(s)...)
		if err != nil {
			return nil, err
		}

		parts = append(parts, part)
	}

	return parts, nil
}

// splitGroups yields the pages of each part a split produces, in order,
// resolving each group when the loop reaches it. It stops after a group that
// fails to resolve, yielding its error.
func splitGroups(s *splitStage, pageCount int) iter.Seq2[[]int, error] {
	return func(yield func([]int, error) bool) {
		if s.Every != nil {
			// A part holds the whole document at most, and the bound keeps
			// start+every from overflowing: every = MaxInt wrapped start
			// negative, and the loop appended page numbers until memory ran
			// out (GHSA-5w6x-29mm-wm9w).
			every := min(*s.Every, pageCount)

			for start := 1; start <= pageCount; start += every {
				var pages []int
				for page := start; page < start+every && page <= pageCount; page++ {
					pages = append(pages, page)
				}

				if !yield(pages, nil) {
					return
				}
			}

			return
		}

		for _, part := range s.Ranges {
			pages, err := optionPages("ranges", part, pageCount)
			if !yield(pages, err) || err != nil {
				return
			}
		}
	}
}

// runEach runs a run of stages on every document.
func (p *Processor) runEach(ctx *api.Context, run Stages, docs []document, password string, encryptionHandled bool, files map[string]string, outcome *runOutcome) ([]document, error) {
	out := make([]document, len(docs))

	err := p.forEachInputPathIndexed(ctx, documentPaths(docs), func(i int, _ string) error {
		var err error
		out[i], err = p.runOne(ctx, run, docs[i], password, encryptionHandled, files, outcome)
		if err != nil {
			return err
		}
		removeConsumed(ctx, docs[i], files)

		return nil
	})
	if err != nil {
		return nil, err
	}

	return out, nil
}

// removeConsumed removes the file of d, whose stages have written their output
// and closed their readers, before the next document is processed: many
// documents would otherwise be on disk twice. It keeps a file of files, which
// another stage may read.
func removeConsumed(ctx *api.Context, d document, files map[string]string) {
	for _, path := range files {
		if path == d.path {
			return
		}
	}

	err := os.Remove(d.path)
	if err != nil {
		ctx.Log().WarnContext(ctx, fmt.Sprintf("remove '%s', which its stages are done with: %s", d.filename, err))
	}
}

// runOne runs a run of stages on one document through a single litho
// pipeline. encryptionHandled tells that the stages decrypt or encrypt.
func (p *Processor) runOne(ctx *api.Context, run Stages, d document, password string, encryptionHandled bool, files map[string]string, outcome *runOutcome) (document, error) {
	r, err := p.open(ctx, ctx.Log(), d.path, password)
	if err != nil {
		return document{}, &stageError{op: run[0].op(), filename: d.filename, err: err}
	}
	defer func() { _ = r.Close() }()

	pageCount, err := r.PageCount(ctx)
	if err != nil {
		return document{}, &stageError{op: run[0].op(), filename: d.filename, err: fmt.Errorf("count pages: %w", err)}
	}

	// The first rewrite drops the signatures of the PDF, which the edits
	// before it keep: it decides whether litho may.
	var firstRewrite rewriter
	for _, s := range run {
		if rw, ok := s.(rewriter); ok {
			firstRewrite = rw
			break
		}
	}

	env := &runEnv{processor: p, logger: ctx.Log(), filename: d.filename, outcome: outcome, pageCount: pageCount, files: files, source: r}
	defer env.close()

	pipeline := litho.NewPipeline().Open(r)
	var (
		writeOpts         []litho.WriteOption
		optimizing        bool
		compactionSkipped bool
		// litho applies most edits when a later stage or the write runs: a
		// label per editor names the stage that queued a failed edit.
		labels = make(map[string]stage, len(run))
	)

	for i, s := range run {
		switch s := s.(type) {
		case *selectStage:
			pages, err := optionPages("pages", s.Pages, pageCount)
			if err != nil {
				return document{}, &stageError{op: s.op(), filename: d.filename, err: err}
			}

			pipeline.Split(pages)
		case writeOptioner:
			var (
				opts []litho.WriteOption
				err  error
			)

			// optimize rewrites the document, which only the reader tells
			// is safe.
			if o, ok := s.(*optimizeStage); ok {
				opts, err = o.guardedWriteOptions(ctx, r, encryptionHandled)
				opts = append(opts, litho.WithCompactionSkipped(&compactionSkipped))
				optimizing = true
			} else {
				opts, err = s.writeOptions()
			}

			if err != nil {
				return document{}, &stageError{op: s.op(), filename: d.filename, err: err}
			}

			writeOpts = append(writeOpts, opts...)
		case editor:
			label := strconv.Itoa(i)
			labels[label] = s

			pipeline.Apply(func(ctx context.Context, w *litho.Writer) (err error) {
				ctx, span := gotenberg.Tracer().Start(ctx, "pdf."+s.op())
				defer func() {
					_ = gotenberg.SetSpanStatus(span, err, errorType(err))
					span.End()
				}()

				err = s.edit(ctx, w, env)
				if err != nil {
					return &stageError{op: s.op(), filename: d.filename, err: err}
				}

				return nil
			}, litho.WithEditLabel(label))
		default:
			return document{}, fmt.Errorf("stage %q has no executor", s.op())
		}
	}

	ops := make([]string, len(run))
	for i, s := range run {
		ops[i] = s.op()
	}

	if firstRewrite != nil {
		writeOpts = append(writeOpts, signatureRemoval(firstRewrite)...)
	}

	out, err := p.write(ctx, pipeline, ops, d.filename, writeOpts...)
	if err != nil {
		// litho refuses the rewrite that would drop the signatures: the first
		// rewriting stage decides. Without one, any edit rewrites a PDF litho
		// repaired on reading, and no stage can allow it.
		if errors.Is(err, litho.ErrSignaturesDropped) {
			if firstRewrite != nil {
				return document{}, &stageError{op: firstRewrite.op(), filename: d.filename, err: err}
			}

			return document{}, &stageError{op: run[len(run)-1].op(), filename: d.filename, err: &stageInputError{message: "the PDF is signed and damaged, and any edit rewrites it while repairing it, which would remove its signatures"}}
		}

		// The encrypted PDF is the one a stage takes pages from, not the
		// document it writes.
		if errors.Is(err, litho.ErrEncryptionDropped) {
			for _, s := range run {
				for _, name := range s.files() {
					if slices.Contains(env.encryptedFiles, name) {
						return document{}, &stageError{op: s.op(), filename: name, err: err}
					}
				}
			}
		}

		// The stage that applied a failed edit, whose error wraps it, is not
		// the one that queued it.
		if e := editError(err); e != nil {
			if s, ok := labels[e.Label]; ok {
				if errors.Is(err, litho.ErrFormFieldNotFound) {
					err = formFieldError(ctx, r, Stages{s}, err)
				}

				return document{}, &stageError{op: s.op(), filename: d.filename, err: err}
			}
		}

		var se *stageError
		if errors.As(err, &se) {
			return document{}, err
		}

		// litho fills the form at write, whatever stage comes last: name the
		// one that asked, and the fields the PDF has instead.
		if errors.Is(err, litho.ErrFormFieldNotFound) {
			return document{}, &stageError{op: "set-form", filename: d.filename, err: formFieldError(ctx, r, run, err)}
		}

		return document{}, &stageError{op: run[len(run)-1].op(), filename: d.filename, err: err}
	}

	if optimizing && compactionSkipped {
		ctx.Log().WarnContext(ctx, fmt.Sprintf("optimize wrote '%s' without compacting it: litho appended an update to the document rather than rewriting it", d.filename))
	}

	if env.report != nil {
		outcome.add(ctx, d.filename, env.report, env.reportProfiles)
	}

	// A document tagged already has what the stage is for.
	if env.tagging != nil && env.tagging.Skipped != nil && !errors.Is(env.tagging.Skipped, litho.ErrAutoTagAlreadyTagged) {
		outcome.warn(ctx, ctx.Log(), "autotag", d.filename, warningNotTagged, 1, fmt.Sprintf("document left without tags: %s", env.tagging.Skipped))
	}

	return out, nil
}

// signatureRemoval returns the write options that let litho drop the
// signatures of the PDF the rewrite s writes, when s allows it: litho refuses
// it otherwise (see [litho.ErrSignaturesDropped]).
func signatureRemoval(s rewriter) []litho.WriteOption {
	if !s.dropsSignatures() {
		return nil
	}

	return []litho.WriteOption{litho.WithSignatureRemoval()}
}

// maxFormFieldsInMessage bounds the field names an unknown field's message
// lists, of the stages and of the PDF each.
const maxFormFieldsInMessage = 20

// formFieldError words err, a [litho.ErrFormFieldNotFound] of a set-form
// stage of run on the document r reads, for the client: the fields the stages
// name that the PDF lacks, and the fields it has.
func formFieldError(ctx context.Context, r *litho.Reader, run Stages, err error) error {
	fields, readErr := r.FormFields(ctx)
	if readErr != nil {
		return fmt.Errorf("%w; read the form fields: %w", err, readErr)
	}

	var names []string
	known := make(map[string]bool, len(fields))
	for _, f := range fields {
		// An XFA form names its fields in its own template, which set-form
		// does not fill.
		if f.Type == models.FormFieldXFA {
			continue
		}

		if !known[f.Name] {
			known[f.Name] = true
			names = append(names, f.Name)
		}
	}

	// litho names the first field it misses alone, in the stages' order:
	// naming the others helps more.
	var missing []string
	seen := make(map[string]bool)
	for _, s := range run {
		set, ok := s.(*setFormStage)
		if !ok {
			continue
		}

		for _, name := range sortedKeys(set.Fields) {
			if !known[name] && !seen[name] {
				seen[name] = true
				missing = append(missing, name)
			}
		}
	}

	quoted := make([]string, min(len(missing), maxFormFieldsInMessage))
	for i := range quoted {
		quoted[i] = strconv.Quote(missing[i])
	}

	var message string
	switch {
	case len(missing) == 0:
		message = "a form field the stage names was not found"
	case len(missing) == 1:
		message = fmt.Sprintf("form field %s not found", quoted[0])
	case len(missing) > len(quoted):
		message = fmt.Sprintf("form fields %s, and %d more, not found", strings.Join(quoted, ", "), len(missing)-len(quoted))
	default:
		message = fmt.Sprintf("form fields %s not found", strings.Join(quoted, ", "))
	}

	switch {
	case len(names) == 0:
		message += "; the PDF has no form fields"
	case len(names) > maxFormFieldsInMessage:
		message += fmt.Sprintf("; the PDF's fields are: %s, and %d more", strings.Join(names[:maxFormFieldsInMessage], ", "), len(names)-maxFormFieldsInMessage)
	default:
		message += "; the PDF's fields are: " + strings.Join(names, ", ")
	}

	return &stageInputError{message: message, err: err}
}

// ResidualHeader is the output header counting the violations remediation
// could not fix, over every profile it remediated to. The output still claims
// each profile: a non-zero count means it does not conform to one of them at
// least.
const ResidualHeader = "Gotenberg-Remediation-Residual"

// RolledBackHeader is the output header counting the fixes remediation
// discarded because they changed the content beyond its tolerance.
const RolledBackHeader = "Gotenberg-Remediation-Rolled-Back"

// The codes of the warnings of the stages, in [api.WarningsHeader]. litho's are
// the ones a conversion gives for the same loss.
const (
	warningImageReduced      = "image-reduced"
	warningMissingGlyph      = string(models.WarningMissingGlyph)
	warningNotTagged         = "not-tagged"
	warningAttachmentRemoved = "attachment-removed"
	warningPictureUnreadable = string(models.WarningPictureUnreadable)
)

// removedAttachment starts the fix of a [models.RemediationReport] that removed
// a file attached to the document, which the profile forbids.
const removedAttachment = "removed attached file "

// runOutcome sums what the stages of a run say of its documents.
type runOutcome struct {
	mu         sync.Mutex
	residual   int
	rolledBack int
	warnings   []string

	failOnLimitReached bool
}

// refusePictures returns the error of count pictures that a stage changed
// because of limit, when the request asks to fail rather than to warn.
func (o *runOutcome) refusePictures(count int, limit string) error {
	if !o.failOnLimitReached || count == 0 {
		return nil
	}

	return &stageInputError{message: fmt.Sprintf("%d image(s) cannot be drawn at their full resolution, damaged or past %s; send smaller images, raise the limit, or remove the '%s' form field to accept them reduced", count, limit, FailOnLimitReachedFormField)}
}

// warn adds a warning when count is not 0, and logs it with message: what the
// op stage did count times on the document named filename.
func (o *runOutcome) warn(ctx context.Context, logger *slog.Logger, op, filename, code string, count int, message string) {
	if count == 0 {
		return
	}

	o.mu.Lock()
	o.warnings = append(o.warnings, code)
	o.mu.Unlock()

	logger.WarnContext(ctx, message,
		slog.String("stage", op),
		slog.String("filename", filename),
		slog.String("code", code),
		slog.Int("count", count),
	)
}

// remediatedProfiles names the profiles a remediation targets: target, the
// PDF/A one or Factur-X, and pdfua, the PDF/UA one, each "" for none.
type remediatedProfiles struct {
	target string
	pdfua  string
}

// of returns the profile a residual violation of the standard spec, a
// [models.Violation] Specification, belongs to. ISO 14289 states the PDF/UA
// requirements, and ISO 32005 the structure rules PDF/UA-2 applies; every
// other standard belongs to the PDF/A side, the Factur-X rules included.
func (p remediatedProfiles) of(spec string) string {
	if p.target == "" || p.pdfua != "" && (strings.HasPrefix(spec, "ISO_14289") || spec == "ISO_32005") {
		return p.pdfua
	}

	return p.target
}

// add sums report, and logs what it says of the document named filename,
// remediated to profiles: a warning when the output falls short of a profile,
// its residual grouped by profile.
func (o *runOutcome) add(ctx *api.Context, filename string, report *models.RemediationReport, profiles remediatedProfiles) {
	o.mu.Lock()
	o.residual += len(report.Residual)
	o.rolledBack += len(report.RolledBack)
	o.mu.Unlock()

	var removed []string
	for _, fix := range report.Fixed {
		if strings.HasPrefix(fix, removedAttachment) {
			removed = append(removed, fix)
		}
	}
	if len(removed) > 0 {
		o.warn(ctx, ctx.Log(), "remediate", filename, warningAttachmentRemoved, len(removed), fmt.Sprintf("attached files the profile forbids are removed: %s", strings.Join(removed, "; ")))
	}

	residual := make(map[string][]string)
	for _, v := range report.ResidualViolations() {
		profile := profiles.of(v.Specification)
		residual[profile] = append(residual[profile], v.Error())
	}

	fonts := make([]string, len(report.FontRefusals))
	for i, refusal := range report.FontRefusals {
		fonts[i] = fmt.Sprintf("%s: %s", refusal.BaseFont, refusal.Err)
	}

	attrs := []any{
		slog.String("filename", filename),
		slog.Int("fixed", len(report.Fixed)),
		slog.Any("residual", residual),
		slog.Any("rolled_back", report.RolledBack),
		slog.Any("font_refusals", fonts),
	}

	if len(residual) == 0 && len(report.RolledBack) == 0 && len(fonts) == 0 {
		ctx.Log().DebugContext(ctx, "remediation complete", attrs...)
		return
	}

	ctx.Log().WarnContext(ctx, "remediation incomplete", attrs...)
}

func documentPaths(docs []document) []string {
	paths := make([]string, len(docs))
	for i, d := range docs {
		paths[i] = d.path
	}

	return paths
}

// runEnv is what an edit needs besides the writer: the page count page ranges
// count against, the uploaded files, and the readers to close once the
// pipeline has written.
type runEnv struct {
	processor *Processor
	// logger is the request's, which the documents the run opens log to.
	logger *slog.Logger
	// filename names the document the run edits, and outcome takes the
	// warnings about it.
	filename  string
	outcome   *runOutcome
	pageCount int
	files     map[string]string
	readers   []*litho.Reader
	// encryptedFiles names the files opened so far that are encrypted.
	encryptedFiles []string
	// report is what the remediation of the document said, if any, and
	// reportProfiles the profiles it remediated to.
	report         *models.RemediationReport
	reportProfiles remediatedProfiles
	// tagging is what autotag did, if the run has it, once the document is
	// written.
	tagging *models.AutoTagReport
	// source is the document the run edits, and attachments the attach and
	// detach stages the run applied to it so far, in order.
	source      *litho.Reader
	attachments []attachmentChange
	// title is the title the run gave the document so far, empty once it
	// cleared the metadata, or nil when it left the source's.
	title *string
}

// hasTitle reports whether the document states a title, as the run has staged
// it. A blank one counts as none.
func (env *runEnv) hasTitle(ctx context.Context) (bool, error) {
	if env.title != nil {
		return strings.TrimSpace(*env.title) != "", nil
	}

	metadata, err := env.source.Metadata(ctx)
	if errors.Is(err, litho.ErrNoMetadata) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("read the metadata: %w", err)
	}

	return strings.TrimSpace(metadata["Title"]) != "", nil
}

// attachmentChange is a file an attach stage embeds, or a detach stage
// removes.
type attachmentChange struct {
	name  string
	added bool
}

// attachmentNames returns the names of the files the document embeds as the
// run has staged it: the source's, with the run's attach and detach stages so
// far applied. The writer stages them, so the source alone is out of date.
func (env *runEnv) attachmentNames(ctx context.Context) ([]string, error) {
	files, err := env.source.EmbeddedFiles(ctx)
	if err != nil {
		return nil, fmt.Errorf("read the embedded files: %w", err)
	}

	var names []string
	for _, f := range files {
		if !slices.Contains(names, f.Name) {
			names = append(names, f.Name)
		}
	}

	for _, change := range env.attachments {
		names = slices.DeleteFunc(names, func(name string) bool { return name == change.name })
		if change.added {
			names = append(names, change.name)
		}
	}

	return names, nil
}

// editedPages resolves the optional page range specification of a stage that
// edits pages. Empty means every page, which litho takes as an empty list: a
// selection left with no page is told by skip, never by the list. Only
// lenient, the "onEmptySelection" option set to "skip", allows one.
func (env *runEnv) editedPages(spec string, lenient bool) (pages []int, skip bool, err error) {
	if strings.TrimSpace(spec) == "" {
		return nil, false, nil
	}

	if lenient {
		pages, err = existingPages("pages", spec, env.pageCount)

		return pages, len(pages) == 0, err
	}

	pages, err = optionPages("pages", spec, env.pageCount)

	return pages, false, err
}

// read returns the content of an uploaded file.
func (env *runEnv) read(name string) ([]byte, error) {
	path, ok := env.files[name]
	if !ok {
		return nil, fmt.Errorf("file %q was not uploaded", name)
	}

	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read file %q: %w", name, err)
	}

	return data, nil
}

// openFile opens an uploaded PDF, kept open until the pipeline has written.
func (env *runEnv) openFile(ctx context.Context, name string) (*litho.Reader, error) {
	path, ok := env.files[name]
	if !ok {
		return nil, fmt.Errorf("file %q was not uploaded", name)
	}

	r, err := env.processor.open(ctx, env.logger, path, "")
	if errors.Is(err, litho.ErrInvalidPassword) {
		// The password of a decrypt stage opens the document the run edits,
		// not the files its stages name.
		return nil, &stageInputError{message: fmt.Sprintf("the PDF 'source' names, %q, needs a password to open; decrypt it first, in a request to /forms/pdf/decrypt", name)}
	}
	if err != nil {
		return nil, &sourceError{name: name, err: err}
	}

	env.readers = append(env.readers, r)
	if r.IsEncrypted() {
		env.encryptedFiles = append(env.encryptedFiles, name)
	}

	return r, nil
}

func (env *runEnv) close() {
	for _, r := range env.readers {
		_ = r.Close()
	}
}

// editor is a stage that queues edits on a litho writer.
type editor interface {
	stage
	edit(ctx context.Context, w *litho.Writer, env *runEnv) error
}

// writeOptioner is a stage that sets options of the final write.
type writeOptioner interface {
	stage
	writeOptions() ([]litho.WriteOption, error)
}

// mimeTypeOf returns the MIME type of a file from its extension, or the
// generic binary type.
func mimeTypeOf(name string) string {
	t := mime.TypeByExtension(strings.ToLower(filepath.Ext(name)))
	if t == "" {
		return "application/octet-stream"
	}

	mediaType, _, err := mime.ParseMediaType(t)
	if err != nil {
		return t
	}

	return mediaType
}
