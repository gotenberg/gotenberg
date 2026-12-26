package pdf

import (
	"bytes"
	"compress/zlib"
	"fmt"
	"math/rand/v2"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gotenberg/litho/pkg/models"
	litho "github.com/gotenberg/litho/pkg/pdf"

	"github.com/gotenberg/gotenberg/v9/pkg/gotenberg"
	"github.com/gotenberg/gotenberg/v9/pkg/modules/api"
)

func TestExtractAttachments(t *testing.T) {
	for _, tc := range []struct {
		name    string
		stages  string
		plain   bool
		want    map[string]string
		wantErr string
	}{
		{
			name:   "every attachment",
			stages: `[{"op":"extract-attachments"}]`,
			want:   map[string]string{"page_1_embed_1.xml": "embed_1.xml", "page_1_embed_2.xml": "embed_2.xml", "page_1_page_2.pdf": "page_2.pdf"},
		},
		{
			name:   "one attachment",
			stages: `[{"op":"extract-attachments","name":"embed_2.xml"}]`,
			want:   map[string]string{"page_1_embed_2.xml": "embed_2.xml"},
		},
		{
			name:   "after an encryption",
			stages: `[{"op":"encrypt","userPassword":"u"},{"op":"extract-attachments","name":"embed_1.xml"}]`,
			want:   map[string]string{"page_1_embed_1.xml": "embed_1.xml"},
		},
		{
			name:    "a missing attachment",
			stages:  `[{"op":"extract-attachments","name":"nope.xml"}]`,
			wantErr: `Stage 'extract-attachments' failed on 'page_1.pdf': no attachment named "nope.xml"; the PDF's attachments are: embed_1.xml, embed_2.xml, page_2.pdf`,
		},
		{
			name:    "no attachment",
			stages:  `[{"op":"extract-attachments"}]`,
			plain:   true,
			wantErr: `Stage 'extract-attachments' failed on 'page_1.pdf': the PDF has no attachments`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			processor := testProcessor()
			ctx, paths := testContext(t, "page_1.pdf", "page_2.pdf", "embed_1.xml", "embed_2.xml")
			files := map[string]string{"embed_1.xml": paths["embed_1.xml"], "embed_2.xml": paths["embed_2.xml"], "page_2.pdf": paths["page_2.pdf"]}
			inputs := []string{paths["page_1.pdf"]}

			if !tc.plain {
				var err error
				inputs, err = processor.Run(ctx, mustStages(t, `[{"op":"attach","file":"embed_1.xml"},{"op":"attach","file":"embed_2.xml"},{"op":"attach","file":"page_2.pdf"}]`), inputs, files)
				if err != nil {
					t.Fatal(err)
				}
			}

			outputs, err := processor.Run(ctx, mustStages(t, tc.stages), inputs, files)
			if tc.wantErr != "" {
				status, message := api.ParseError(err)
				if status != http.StatusBadRequest || message != tc.wantErr {
					t.Fatalf("got %d %q, want 400 %q", status, message, tc.wantErr)
				}

				return
			}

			if err != nil {
				t.Fatalf("err = %v, want none", err)
			}

			// The final document comes first, then the attachments.
			extracted := outputs[len(inputs):]
			if len(extracted) != len(tc.want) {
				t.Fatalf("%d attachments, want %d", len(extracted), len(tc.want))
			}

			for _, path := range extracted {
				name := ctx.OriginalFilename(path)

				fixture, ok := tc.want[name]
				if !ok {
					t.Fatalf("unexpected attachment %q", name)
				}

				if filepath.Ext(path) != filepath.Ext(name) {
					t.Errorf("%s on disk as %s, want the same extension", name, filepath.Base(path))
				}

				got, err := os.ReadFile(path)
				if err != nil {
					t.Fatal(err)
				}

				want, err := os.ReadFile(filepath.Join(testdata, fixture))
				if err != nil {
					t.Fatal(err)
				}

				if !bytes.Equal(got, want) {
					t.Errorf("%s differs from %s", name, fixture)
				}
			}
		})
	}
}

// The attach stage writes the name a viewer extracts the file under, so it
// writes it through api.PortableFilename: no directory, no drive.
func TestAttachWritesAPortableName(t *testing.T) {
	processor := testProcessor()
	ctx, paths := testContext(t, "page_1.pdf", "embed_1.xml")
	files := map[string]string{"embed_1.xml": paths["embed_1.xml"]}

	attached, err := processor.Run(ctx, mustStages(t, `[{"op":"attach","file":"embed_1.xml","name":"../../C:evil.xml"}]`), []string{paths["page_1.pdf"]}, files)
	if err != nil {
		t.Fatal(err)
	}

	outputs, err := processor.Run(ctx, mustStages(t, `[{"op":"extract-attachments","name":"C_evil.xml"}]`), attached, files)
	if err != nil {
		t.Fatalf("extract the attachment by its portable name: %v", err)
	}

	if got := ctx.OriginalFilename(outputs[len(outputs)-1]); got != "page_1_C_evil.xml" {
		t.Fatalf("extracted %q, want %q", got, "page_1_C_evil.xml")
	}
}

func TestAttachmentFilename(t *testing.T) {
	for _, tc := range []struct {
		name string
		want string
	}{
		{name: "factur-x.xml", want: "invoice_factur-x.xml"},
		{name: "../../etc/passwd", want: "invoice_passwd"},
		{name: `C:\temp\data.xml`, want: "invoice_data.xml"},
		{name: "da\x00ta\x1f.xml", want: "invoice_data.xml"},
		{name: "C:payload.exe", want: "invoice_C_payload.exe"},
		{name: "embedded", want: "invoice_embedded"},
		{name: "", want: "invoice_file"},
		{name: "..", want: "invoice_file"},
		{name: "dir/", want: "invoice_file"},
	} {
		if got := attachmentFilename("invoice", tc.name); got != tc.want {
			t.Errorf("attachmentFilename(%q) = %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestUniqueName(t *testing.T) {
	taken := make(map[string]int)

	var got []string
	for _, name := range []string{"a_2.xml", "a.xml", "a.xml", "a.xml", "b", "a_3.xml", "a.xml"} {
		got = append(got, uniqueName(name, taken))
	}

	want := []string{"a_2.xml", "a.xml", "a_3.xml", "a_4.xml", "b", "a_3_2.xml", "a_5.xml"}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("uniqueName = %q, want %q", got, want)
		}
	}
}

// The cost of a name must not grow with the files that share it.
func TestUniqueName_ManyOfOneName(t *testing.T) {
	const files = 5000

	taken := make(map[string]int)
	last := ""

	allocs := testing.AllocsPerRun(1, func() {
		clear(taken)
		for range files {
			last = uniqueName("a.xml", taken)
		}
	})

	if want := fmt.Sprintf("a_%d.xml", files); last != want {
		t.Errorf("the last name is %q, want %q", last, want)
	}
	if allocs > 10*files {
		t.Errorf("%.0f allocations for %d files", allocs, files)
	}
}

// TestExtractAttachmentsStreamBudget pins that an attachment under a single
// FlateDecode filter, which litho streams, decodes no further than
// --pdf-max-stream-bytes: past it, the stage fails as the client's mistake and
// leaves no partial attachment on disk.
func TestExtractAttachmentsStreamBudget(t *testing.T) {
	const budget = 1 << 20

	ctx, _ := testContext(t)
	path := filepath.Join(ctx.DirPath(), "bomb.pdf")
	err := os.WriteFile(path, attachmentPDF(t, make([]byte, 3*budget), "a.bin"), 0o600)
	if err != nil {
		t.Fatal(err)
	}

	processor := testProcessor()
	processor.limits = models.Limits{MaxStreamBytes: budget}

	_, err = processor.Run(ctx, mustStages(t, `[{"op":"extract-attachments"}]`), []string{path}, nil)

	status, message := api.ParseError(err)
	want := `Stage 'extract-attachments' failed on 'bomb.pdf': attachment "a.bin": FlateDecode output exceeds 1048576 bytes: decoded stream exceeds the stream size limit; send a smaller file, or raise --pdf-max-stream-bytes (env PDF_MAX_STREAM_BYTES)`
	if status != http.StatusBadRequest || message != want {
		t.Fatalf("got %d %q, want 400 %q", status, message, want)
	}

	entries, err := os.ReadDir(ctx.DirPath())
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 {
		t.Errorf("%d files in the request directory, want only bomb.pdf", len(entries))
	}
}

// The files a request extracts are bounded together, however many names or
// PDFs they come from: past the bound, the request fails and leaves none. The
// bound follows the size of the PDFs, so that a large one always passes.
func TestExtractAttachmentsRoom(t *testing.T) {
	const budget = 1 << 20

	random := make([]byte, 600<<10)
	_, _ = rand.NewChaCha8([32]byte{}).Read(random)

	names := func(n int) []string {
		out := make([]string, n)
		for i := range out {
			out[i] = fmt.Sprintf("%04d.bin", i)
		}

		return out
	}

	for _, tc := range []struct {
		name  string
		pdfs  int
		names int
		data  []byte
		// wantFiles is how many files come back, 0 for a refusal.
		wantFiles int
	}{
		{name: "one attachment as large as a stream may be", pdfs: 1, names: 1, data: make([]byte, budget), wantFiles: 1},
		{name: "one stream under many names, up to the bound", pdfs: 1, names: 16, data: make([]byte, budget/16), wantFiles: 16},
		{name: "one stream under many names, past the bound", pdfs: 1, names: 17, data: make([]byte, budget/16)},
		{name: "many PDFs, past the bound together", pdfs: 3, names: 8, data: make([]byte, budget/16)},
		{name: "small files, up to the bound", pdfs: 1, names: budget / minExtractedSize, data: []byte("a"), wantFiles: budget / minExtractedSize},
		{name: "small files, past the bound", pdfs: 1, names: budget/minExtractedSize + 1, data: []byte("a")},
		{name: "a PDF larger than the bound", pdfs: 2, names: 20, data: random, wantFiles: 40},
	} {
		for _, concurrency := range []int{1, 4} {
			t.Run(fmt.Sprintf("%s, concurrency %d", tc.name, concurrency), func(t *testing.T) {
				ctx, _ := testContext(t)
				inputs := make([]string, tc.pdfs)
				content := attachmentPDF(t, tc.data, names(tc.names)...)
				for i := range inputs {
					inputs[i] = filepath.Join(ctx.DirPath(), fmt.Sprintf("doc%d.pdf", i))
					err := os.WriteFile(inputs[i], content, 0o600)
					if err != nil {
						t.Fatal(err)
					}
				}

				processor := testProcessor()
				processor.limits = models.Limits{MaxStreamBytes: budget}
				processor.configured.stream = gotenberg.NewLimit(gotenberg.SizeLimit, budget)
				processor.files = newFileConcurrency(concurrency)

				outputs, err := processor.Run(ctx, mustStages(t, `[{"op":"extract-attachments"}]`), inputs, nil)

				entries, readErr := os.ReadDir(ctx.DirPath())
				if readErr != nil {
					t.Fatal(readErr)
				}
				if got := len(entries) - len(inputs); got != tc.wantFiles {
					t.Errorf("%d extracted files on disk, want %d", got, tc.wantFiles)
				}

				if tc.wantFiles > 0 {
					if err != nil {
						t.Fatal(err)
					}
					for _, path := range outputs[len(inputs):] {
						if size := fileSize(t, path); size != int64(len(tc.data)) {
							t.Errorf("an extracted file has %d bytes, want %d", size, len(tc.data))
						}
					}
					return
				}

				status, message := api.ParseError(err)
				prefix, message, _ := strings.Cut(message, ".pdf': ")
				want := `the attachments of the request take more than 1.1MB once extracted, the most for the size of its PDFs; set "name" to extract one, send fewer PDFs, or raise --pdf-max-stream-bytes (env PDF_MAX_STREAM_BYTES), now 1048576 bytes`
				if status != http.StatusBadRequest || !strings.HasPrefix(prefix, "Stage 'extract-attachments' failed on 'doc") || message != want {
					t.Fatalf("got %d %q %q, want 400 %q", status, prefix, message, want)
				}
			})
		}
	}
}

// The files the stages attach count as given, each once, and what the stages
// write does not.
func TestNewExtractionRoom(t *testing.T) {
	dir := t.TempDir()
	write := func(name string, size int) string {
		path := filepath.Join(dir, name)
		err := os.WriteFile(path, make([]byte, size), 0o600)
		if err != nil {
			t.Fatal(err)
		}

		return path
	}
	doc, attached := write("doc.pdf", 1000), write("a.xml", 500)

	processor := testProcessor()
	processor.limits = models.Limits{MaxStreamBytes: 1}

	room, err := processor.newExtractionRoom([]document{{path: doc}}, map[string]string{"a.xml": attached, "doc.pdf": doc})
	if err != nil || room.size != extractionRatio*1500 {
		t.Errorf("room = %+v, %v, want 100 times 1500 bytes", room, err)
	}

	room, err = testProcessor().newExtractionRoom([]document{{path: doc}}, nil)
	if want := litho.DefaultLimits().MaxStreamBytes; err != nil || room.size != want {
		t.Errorf("room = %+v, %v, want the default maximum of a stream, %d", room, err, want)
	}
}

// attachmentPDF returns a one-page PDF that embeds data, under a single
// FlateDecode filter, once for each of names, which are sorted.
func attachmentPDF(t *testing.T, data []byte, names ...string) []byte {
	t.Helper()

	var z bytes.Buffer
	w := zlib.NewWriter(&z)
	_, err := w.Write(data)
	if err != nil {
		t.Fatal(err)
	}
	err = w.Close()
	if err != nil {
		t.Fatal(err)
	}

	var entries strings.Builder
	for _, name := range names {
		fmt.Fprintf(&entries, "(%s) 4 0 R ", name)
	}

	var b bytes.Buffer
	var offsets []int
	object := func(body string, stream []byte) {
		offsets = append(offsets, b.Len())
		fmt.Fprintf(&b, "%d 0 obj\n%s\n", len(offsets), body)
		if stream != nil {
			b.WriteString("stream\n")
			b.Write(stream)
			b.WriteString("\nendstream\n")
		}
		b.WriteString("endobj\n")
	}

	b.WriteString("%PDF-1.7\n")
	object("<< /Type /Catalog /Pages 2 0 R /Names << /EmbeddedFiles << /Names ["+entries.String()+"] >> >> >>", nil)
	object("<< /Type /Pages /Kids [3 0 R] /Count 1 >>", nil)
	object("<< /Type /Page /Parent 2 0 R /MediaBox [0 0 200 200] >>", nil)
	object("<< /Type /Filespec /F (a.bin) /EF << /F 5 0 R >> >>", nil)
	object(fmt.Sprintf("<< /Type /EmbeddedFile /Filter /FlateDecode /Length %d >>", z.Len()), z.Bytes())

	xref := b.Len()
	fmt.Fprintf(&b, "xref\n0 %d\n0000000000 65535 f \n", len(offsets)+1)
	for _, offset := range offsets {
		fmt.Fprintf(&b, "%010d 00000 n \n", offset)
	}
	fmt.Fprintf(&b, "trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(offsets)+1, xref)

	return b.Bytes()
}
