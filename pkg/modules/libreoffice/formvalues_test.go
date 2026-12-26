package libreoffice

import (
	"os"
	"path/filepath"
	"testing"
)

func TestFormValues(t *testing.T) {
	for _, tc := range []struct {
		name    string
		parse   func(string) (int, error)
		value   string
		want    int
		wantErr bool
	}{
		{"default watermark color", parseColor, "#7ffe7f", 8388223, false},
		{"upper-case color", parseColor, "#FF0000", 16711680, false},
		{"color without hash", parseColor, "ff0000", 0, true},
		{"short color", parseColor, "#fff", 0, true},
		{"color name", parseColor, "red", 0, true},
		{"rotation in degrees", parseRotation, "45", 450, false},
		{"fractional rotation", parseRotation, "12.5", 125, false},
		{"negative rotation", parseRotation, "-90", -900, false},
		{"full turn", parseRotation, "405", 450, false},
		{"rotation not a number", parseRotation, "45deg", 0, true},
		{"smallest page count", parsePageCount, "1", 1, false},
		{"largest page count", parsePageCount, "32767", 32767, false},
		{"no page", parsePageCount, "0", 0, true},
		{"page count past LibreOffice's", parsePageCount, "32768", 0, true},
		{"fractional page count", parsePageCount, "1.5", 0, true},
		{"initial view", initialViews.parse, "outline", 1, false},
		{"magnification", magnifications.parse, "zoom", 4, false},
		{"page layout", pageLayouts.parse, "twoColumnRight", 3, false},
		{"one column page layout", pageLayouts.parse, "oneColumn", 2, false},
		{"page layout LibreOffice cannot write", pageLayouts.parse, "twoColumnLeft", 0, true},
		{"page layout number", pageLayouts.parse, "2", 0, true},
		{"case matters", initialViews.parse, "Outline", 0, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := tc.parse(tc.value)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("parse(%q) = %d, want an error", tc.value, got)
				}
				return
			}
			if err != nil || got != tc.want {
				t.Fatalf("parse(%q) = %d, %v, want %d", tc.value, got, err, tc.want)
			}
		})
	}
}

// TestNamedInput checks that LibreOffice opens a document under the name the
// client gave it, and under the name on disk when that is not possible.
func TestNamedInput(t *testing.T) {
	dir := t.TempDir()
	disk := writeTestFile(t, dir, "0b0e7bd6.docx", []byte("document"))
	other := writeTestFile(t, dir, "other.docx", []byte("other"))

	for _, tc := range []struct {
		name     string
		filename string
		// target is what the filename links to, "" for no link.
		target string
		want   bool
	}{
		{"plain", "Q3 report_(final)-v2.docx", disk, true},
		{"beyond ASCII", "Résumé 報告.docx", disk, true},
		{"upper-case extension", "REPORT.DOCX", disk, true},
		{"percent", "100%20.docx", disk, true},
		{"hash", "report #1.docx", disk, true},
		{"another extension", "report.odt", disk, false},
		{"another file", "other.docx", "", false},
		{"another document", "swapped.docx", other, false},
		{"no link", "missing.docx", "", false},
		{"folder", "../0b0e7bd6.docx", "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.target != "" {
				err := os.Symlink(filepath.Base(tc.target), filepath.Join(dir, tc.filename))
				if err != nil {
					t.Fatalf("link: %v", err)
				}
			}

			want := disk
			if tc.want {
				want = filepath.Join(dir, tc.filename)
			}
			if got := namedInput(disk, tc.filename); got != want {
				t.Errorf("path = %q, want %q", got, want)
			}
		})
	}
}
