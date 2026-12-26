package pdf

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"go.opentelemetry.io/otel"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"

	"github.com/gotenberg/gotenberg/v9/pkg/modules/api"
)

// dirWatcher is an [sdktrace.SpanProcessor] that records what the working
// directory holds each time a stage starts to write.
type dirWatcher struct {
	t        *testing.T
	ctx      *api.Context
	uploads  map[string]string
	recorded []string
}

func (w *dirWatcher) OnStart(_ context.Context, s sdktrace.ReadWriteSpan) {
	if s.Name() == "pdf.write" || s.Name() == "pdf.render" {
		w.recorded = append(w.recorded, w.held())
	}
}

func (*dirWatcher) OnEnd(sdktrace.ReadOnlySpan)      {}
func (*dirWatcher) Shutdown(context.Context) error   { return nil }
func (*dirWatcher) ForceFlush(context.Context) error { return nil }

// held returns the names of the files of the working directory, sorted. A star
// marks a file a stage wrote.
func (w *dirWatcher) held() string {
	w.t.Helper()

	entries, err := os.ReadDir(w.ctx.DirPath())
	if err != nil {
		w.t.Fatal(err)
	}

	names := make([]string, len(entries))
	for i, entry := range entries {
		names[i] = entry.Name()
		if w.uploads[entry.Name()] == "" {
			names[i] = "*" + w.ctx.OriginalFilename(filepath.Join(w.ctx.DirPath(), entry.Name()))
		}
	}
	slices.Sort(names)

	return strings.Join(names, " ")
}

// The stages hold on disk the document they read, the one they write and the
// files they name, not what came before.
func TestRunKeepsWhatIsRead(t *testing.T) {
	for _, tc := range []struct {
		name   string
		inputs []string
		// other uploads, which the stages name or not.
		others []string
		stages string
		// want is what is on disk as each stage starts to write, then once
		// the stages are done.
		want    []string
		wantErr string
	}{
		{
			name:   "no stage",
			inputs: []string{"page_1.pdf"},
			others: []string{"embed_1.xml"},
			want:   []string{"page_1.pdf"},
		},
		{
			name:   "a merge, then edits",
			inputs: []string{"page_1.pdf", "pages_3.pdf"},
			others: []string{"embed_1.xml"},
			stages: `[{"op":"merge"},{"op":"delete","pages":"1"},{"op":"select","pages":"1-2"},{"op":"rotate","angle":90}]`,
			want:   []string{"page_1.pdf pages_3.pdf", "*page_1.pdf", "*page_1.pdf", "*page_1.pdf", "*page_1.pdf"},
		},
		{
			name:   "a merge that writes nothing",
			inputs: []string{"page_1.pdf"},
			stages: `[{"op":"merge"},{"op":"rotate","angle":90}]`,
			want:   []string{"page_1.pdf", "*page_1.pdf"},
		},
		{
			name:   "a merge alone that writes nothing",
			inputs: []string{"page_1.pdf"},
			stages: `[{"op":"merge"}]`,
			want:   []string{"page_1.pdf"},
		},
		{
			name:   "many documents",
			inputs: []string{"page_1.pdf", "page_2.pdf", "pages_3.pdf"},
			stages: `[{"op":"rotate","angle":90}]`,
			want: []string{
				"page_1.pdf page_2.pdf pages_3.pdf",
				"*page_1.pdf page_2.pdf pages_3.pdf",
				"*page_1.pdf *page_2.pdf pages_3.pdf",
				"*page_1.pdf *page_2.pdf *pages_3.pdf",
			},
		},
		{
			name:   "a split, then a merge",
			inputs: []string{"pages_3.pdf"},
			stages: `[{"op":"split","every":2},{"op":"merge"}]`,
			want:   []string{"pages_3.pdf", "*pages_3_0.pdf pages_3.pdf", "*pages_3_0.pdf *pages_3_1.pdf", "*pages_3_0.pdf"},
		},
		{
			name:   "a split of two documents",
			inputs: []string{"page_1.pdf", "page_2.pdf"},
			stages: `[{"op":"split","every":1}]`,
			want:   []string{"page_1.pdf page_2.pdf", "*page_1_0.pdf page_2.pdf", "*page_1_0.pdf *page_2_0.pdf"},
		},
		{
			name:   "a file two stages name",
			inputs: []string{"pages_3.pdf"},
			others: []string{"page_1.pdf", "watermark.png"},
			stages: `[{"op":"insert","source":"page_1.pdf","at":1},{"op":"stamp-pdf","source":"page_1.pdf"},{"op":"delete","pages":"2"},{"op":"insert","source":"page_1.pdf","at":0}]`,
			want:   []string{"page_1.pdf pages_3.pdf", "*pages_3.pdf page_1.pdf", "*pages_3.pdf page_1.pdf", "*pages_3.pdf page_1.pdf"},
		},
		{
			name:   "a render reads the document the request answers",
			inputs: []string{"page_1.pdf"},
			stages: `[{"op":"rotate","angle":90},{"op":"render","dpi":10}]`,
			want:   []string{"page_1.pdf", "*page_1.pdf", "*page_1.pdf *page_1_1.png"},
		},
		{
			name:   "a signature after a decryption",
			inputs: []string{"page_1.pdf", "page_2.pdf"},
			others: []string{"pem/cert.pem", "pem/key.pem"},
			stages: `[{"op":"decrypt"},{"op":"rotate","angle":90},{"op":"sign","certificate":"cert.pem","key":"key.pem"}]`,
			want: []string{
				"cert.pem key.pem page_1.pdf page_2.pdf",
				"*page_1.pdf cert.pem key.pem page_2.pdf",
				"*page_1.pdf *page_2.pdf cert.pem key.pem",
				"*page_1.pdf *page_2.pdf cert.pem key.pem",
				"*page_1.pdf *page_2.pdf cert.pem key.pem",
			},
		},
		{
			name:    "a stage that fails after another",
			inputs:  []string{"page_1.pdf", "pages_3.pdf"},
			stages:  `[{"op":"merge"},{"op":"delete","pages":"1"},{"op":"rotate","angle":90,"pages":"9"}]`,
			wantErr: "Stage 'rotate' failed on 'page_1.pdf': ",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, paths := testContext(t, append(slices.Clone(tc.inputs), tc.others...)...)

			watcher := &dirWatcher{t: t, ctx: ctx, uploads: paths}
			provider := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(watcher))
			previous := otel.GetTracerProvider()
			otel.SetTracerProvider(provider)
			t.Cleanup(func() {
				otel.SetTracerProvider(previous)

				// The default provider goes on sending spans to the first one
				// that replaced it.
				_ = provider.Shutdown(context.Background())
			})

			// What an engine may leave.
			err := os.WriteFile(filepath.Join(ctx.DirPath(), "leftover.tmp"), nil, 0o600)
			if err != nil {
				t.Fatal(err)
			}

			inputs := make([]string, len(tc.inputs))
			for i, name := range tc.inputs {
				inputs[i] = paths[name]
			}

			var stages Stages
			if tc.stages != "" {
				stages = mustStages(t, tc.stages)
			}
			files := make(map[string]string)
			for _, name := range stages.Files() {
				files[name] = paths[name]
			}

			outputs, err := testProcessor().Run(ctx, stages, inputs, files)
			if tc.wantErr != "" {
				status, message := api.ParseError(err)
				if status != http.StatusBadRequest || !strings.HasPrefix(message, tc.wantErr) {
					t.Fatalf("got %d %q, want 400 %q", status, message, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}

			got := append(watcher.recorded, watcher.held())
			if !slices.Equal(got, tc.want) {
				t.Errorf("working directory = %q\nwant %q", got, tc.want)
			}
			for _, path := range outputs {
				if filepath.Ext(path) == ".pdf" {
					pageCount(t, path)
				}
			}
		})
	}
}

// Documents processed at once are each removed after their own stages, never
// under the reader of another.
func TestRunKeepsWhatIsRead_Concurrent(t *testing.T) {
	names := []string{"page_1.pdf", "page_2.pdf", "pages_3.pdf", "pages_12.pdf", "titled_alpha.pdf", "titled_bravo.pdf"}
	ctx, paths := testContext(t, append(names, "page_1_with_bookmarks.pdf")...)

	inputs := make([]string, len(names))
	for i, name := range names {
		inputs[i] = paths[name]
	}

	processor := testProcessor()
	processor.files = newFileConcurrency(4)

	outputs, err := processor.Run(ctx, mustStages(t, `[{"op":"insert","source":"page_1_with_bookmarks.pdf","at":0},{"op":"split","every":1},{"op":"stamp-pdf","source":"page_1_with_bookmarks.pdf"}]`), inputs, map[string]string{"page_1_with_bookmarks.pdf": paths["page_1_with_bookmarks.pdf"]})
	if err != nil {
		t.Fatal(err)
	}

	entries, err := os.ReadDir(ctx.DirPath())
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != len(outputs)+1 {
		t.Errorf("%d files on disk, want the %d outputs and the file the stages name", len(entries), len(outputs))
	}
	for _, path := range outputs {
		if n := pageCount(t, path); n != 1 {
			t.Errorf("%s has %d pages, want 1", ctx.OriginalFilename(path), n)
		}
	}
}
