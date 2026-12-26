package api

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/gotenberg/litho/pkg/models"
)

// sharedResourcesPdf returns a PDF of two pages that share one resource
// dictionary, as LibreOffice writes them: the first page draws Im1, the second
// Im2.
func sharedResourcesPdf() []byte {
	picture := "<< /Type /XObject /Subtype /Image /Width 1 /Height 1 /ColorSpace /DeviceGray /BitsPerComponent 8 /Length 1 >>\nstream\nA\nendstream"
	page := func(contents int) string {
		return fmt.Sprintf("<< /Type /Page /Parent 2 0 R /MediaBox [0 0 100 100] /Resources 3 0 R /Contents %d 0 R >>", contents)
	}
	content := func(name string) string {
		data := "q 10 0 0 10 0 0 cm /" + name + " Do Q"
		return fmt.Sprintf("<< /Length %d >>\nstream\n%s\nendstream", len(data), data)
	}

	objects := []string{
		"<< /Type /Catalog /Pages 2 0 R >>",
		"<< /Type /Pages /Count 2 /Kids [4 0 R 5 0 R] >>",
		"<< /XObject << /Im1 8 0 R /Im2 9 0 R >> >>",
		page(6), page(7), content("Im1"), content("Im2"), picture, picture,
	}

	var pdf bytes.Buffer
	pdf.WriteString("%PDF-1.7\n")
	offsets := make([]int, len(objects))
	for i, object := range objects {
		offsets[i] = pdf.Len()
		fmt.Fprintf(&pdf, "%d 0 obj\n%s\nendobj\n", i+1, object)
	}

	start := pdf.Len()
	fmt.Fprintf(&pdf, "xref\n0 %d\n0000000000 65535 f \n", len(objects)+1)
	for _, offset := range offsets {
		fmt.Fprintf(&pdf, "%010d 00000 n \n", offset)
	}
	fmt.Fprintf(&pdf, "trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(objects)+1, start)

	return pdf.Bytes()
}

func TestSeparatePageResources(t *testing.T) {
	original := sharedResourcesPdf()
	path := filepath.Join(t.TempDir(), "out.pdf")
	err := os.WriteFile(path, original, 0o600)
	if err != nil {
		t.Fatal(err)
	}

	err = separatePageResources(context.Background(), path, models.Limits{})
	if err != nil {
		t.Fatalf("expected no error, got %v", err)
	}

	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}

	added, ok := bytes.CutPrefix(got, original)
	if !ok {
		t.Fatal("expected the PDF to keep what LibreOffice wrote")
	}
	for _, name := range []string{"/Im1 ", "/Im2 "} {
		if count := bytes.Count(added, []byte(name)); count != 1 {
			t.Errorf("expected one page to list %s, got %d in %q", name, count, added)
		}
	}
}

func TestSeparatePageResources_KeepsPdf(t *testing.T) {
	onePage, err := os.ReadFile("../../../../test/integration/testdata/page_1.pdf")
	if err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		name    string
		pdf     []byte
		wantErr bool
	}{
		{name: "one page", pdf: onePage},
		{name: "not a PDF", pdf: []byte("not a PDF"), wantErr: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, "out.pdf")
			err := os.WriteFile(path, tc.pdf, 0o600)
			if err != nil {
				t.Fatal(err)
			}

			err = separatePageResources(context.Background(), path, models.Limits{})
			if (err != nil) != tc.wantErr {
				t.Errorf("expected error: %t, got %v", tc.wantErr, err)
			}

			got, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(got, tc.pdf) {
				t.Error("expected the PDF to stay as it was")
			}

			entries, err := os.ReadDir(dir)
			if err != nil {
				t.Fatal(err)
			}
			if len(entries) != 1 {
				t.Errorf("expected no file left behind, got %v", entries)
			}
		})
	}
}
