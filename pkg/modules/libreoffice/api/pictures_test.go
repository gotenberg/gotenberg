package api

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"hash/crc32"
	"image"
	"image/color"
	"image/draw"
	"image/gif"
	"image/jpeg"
	"image/png"
	"io"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/gotenberg/gotenberg/v9/pkg/gotenberg"
)

// testJpeg returns a w x h JPEG with a JFIF density of 300 dots per inch, an
// EXIF segment and a color profile segment.
func testJpeg(t *testing.T, w, h int) []byte {
	t.Helper()

	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			img.SetRGBA(x, y, color.RGBA{uint8(x), uint8(y), 128, 255})
		}
	}

	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, nil); err != nil {
		t.Fatal(err)
	}

	var segments bytes.Buffer
	writeJpegSegment(&segments, 0xe0, []byte("JFIF\x00\x01\x02\x01\x01\x2c\x01\x2c\x00\x00"))
	writeJpegSegment(&segments, 0xe1, []byte("Exif\x00\x00orientation 6"))
	writeJpegSegment(&segments, 0xe2, []byte("ICC_PROFILE\x00\x01\x01profile"))

	encoded := buf.Bytes()
	return slices.Concat(encoded[:2], segments.Bytes(), encoded[2:])
}

// testPng returns a w x h PNG with transparency, a density of 11811 pixels per
// meter and an sRGB chunk.
func testPng(t *testing.T, w, h int) []byte {
	t.Helper()

	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			img.SetNRGBA(x, y, color.NRGBA{255, 0, 0, uint8(x % 256)})
		}
	}

	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}

	var chunks bytes.Buffer
	phys := make([]byte, 9)
	binary.BigEndian.PutUint32(phys[0:], 11811)
	binary.BigEndian.PutUint32(phys[4:], 11811)
	phys[8] = 1
	writePngChunk(&chunks, "pHYs", phys)
	writePngChunk(&chunks, "sRGB", []byte{0})

	encoded := buf.Bytes()
	return slices.Concat(encoded[:33], chunks.Bytes(), encoded[33:])
}

type testEntry struct {
	name    string
	method  uint16
	content []byte
}

// testPackage writes a zip package of entries, each written with its sizes
// first, and returns its path.
func testPackage(t *testing.T, entries []testEntry) string {
	t.Helper()

	path := filepath.Join(t.TempDir(), "document.odp")
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}

	w := zip.NewWriter(f)
	for _, e := range entries {
		entry, err := w.CreateHeader(&zip.FileHeader{Name: e.name, Method: e.method})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := entry.Write(e.content); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}

	return path
}

func rawEntry(t *testing.T, f *zip.File) []byte {
	t.Helper()

	r, err := f.OpenRaw()
	if err != nil {
		t.Fatal(err)
	}
	content, err := io.ReadAll(r)
	if err != nil {
		t.Fatal(err)
	}

	return content
}

func readEntry(t *testing.T, f *zip.File) []byte {
	t.Helper()

	r, err := f.Open()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = r.Close() }()

	content, err := io.ReadAll(r)
	if err != nil {
		t.Fatalf("read %s: %v", f.Name, err)
	}

	return content
}

func TestDownscalePictures(t *testing.T) {
	logger := slog.New(slog.DiscardHandler)
	large := testJpeg(t, 400, 200)
	tall := testPng(t, 100, 300)
	small := testJpeg(t, 80, 60)

	src := testPackage(t, []testEntry{
		{name: "mimetype", method: zip.Store, content: []byte("application/vnd.oasis.opendocument.presentation")},
		{name: "content.xml", method: zip.Deflate, content: []byte("<office:document-content/>")},
		{name: "Pictures/large.jpg", method: zip.Store, content: large},
		{name: "Pictures/tall.png", method: zip.Deflate, content: tall},
		{name: "Pictures/small.jpg", method: zip.Store, content: small},
		{name: "Thumbnails/thumbnail.jpg", method: zip.Store, content: large},
	})
	dst := filepath.Join(t.TempDir(), "document.odp")

	written, err := downscalePictures(context.Background(), logger, src, dst, 100, noLimit)
	if err != nil || written.written == 0 {
		t.Fatalf("downscalePictures = %+v, %v, want pictures written", written, err)
	}

	in, err := zip.OpenReader(src)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = in.Close() }()
	out, err := zip.OpenReader(dst)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = out.Close() }()

	var names []string
	for _, f := range out.File {
		names = append(names, f.Name)
	}
	want := []string{"mimetype", "content.xml", "Pictures/large.jpg", "Pictures/tall.png", "Pictures/small.jpg", "Thumbnails/thumbnail.jpg"}
	if !slices.Equal(names, want) {
		t.Fatalf("entries = %v, want %v, in their order", names, want)
	}

	if out.File[0].Method != zip.Store {
		t.Error("mimetype is compressed: ODF wants it stored")
	}

	// Entries other than the larger pictures of a picture folder are copied
	// byte for byte.
	for _, i := range []int{0, 1, 4, 5} {
		if !bytes.Equal(rawEntry(t, in.File[i]), rawEntry(t, out.File[i])) {
			t.Errorf("%s changed", in.File[i].Name)
		}
	}

	for _, i := range []int{2, 3} {
		f := out.File[i]
		if f.Flags&0x8 != 0 {
			t.Errorf("%s has a data descriptor, which LibreOffice refuses on a stored entry", f.Name)
		}
		if f.Method != zip.Store {
			t.Errorf("%s is compressed, want stored", f.Name)
		}
	}

	jpg := readEntry(t, out.File[2])
	cfg, format, err := image.DecodeConfig(bytes.NewReader(jpg))
	if err != nil || format != "jpeg" || cfg.Width != 100 || cfg.Height != 50 {
		t.Errorf("large.jpg = %s %dx%d (%v), want jpeg 100x50", format, cfg.Width, cfg.Height, err)
	}

	segments := maps.Collect(jpegSegments(jpg))
	if string(segments[0xe1]) != "Exif\x00\x00orientation 6" {
		t.Errorf("EXIF segment = %q, want the original one, which holds the orientation", segments[0xe1])
	}
	if string(segments[0xe2]) != "ICC_PROFILE\x00\x01\x01profile" {
		t.Errorf("color profile segment = %q, want the original one", segments[0xe2])
	}
	if jfif := segments[0xe0]; len(jfif) != 14 || binary.BigEndian.Uint16(jfif[8:]) != 75 || binary.BigEndian.Uint16(jfif[10:]) != 75 {
		t.Errorf("JFIF segment = %v, want a density of 75, a quarter of 300 for a quarter of the pixels", jfif)
	}

	pngData := readEntry(t, out.File[3])
	cfg, format, err = image.DecodeConfig(bytes.NewReader(pngData))
	if err != nil || format != "png" || cfg.Width != 33 || cfg.Height != 100 {
		t.Errorf("tall.png = %s %dx%d (%v), want png 33x100", format, cfg.Width, cfg.Height, err)
	}

	chunks := maps.Collect(pngChunks(pngData))
	if !bytes.Equal(chunks["sRGB"], []byte{0}) {
		t.Errorf("sRGB chunk = %v, want the original one", chunks["sRGB"])
	}
	// Each axis scales by its own ratio: 33/100 across, 100/300 down.
	if phys := chunks["pHYs"]; len(phys) != 9 || binary.BigEndian.Uint32(phys[0:]) != 3898 || binary.BigEndian.Uint32(phys[4:]) != 3937 {
		t.Errorf("pHYs chunk = %v, want densities of 3898 across and 3937 down", phys)
	}

	img, err := png.Decode(bytes.NewReader(pngData))
	if err != nil {
		t.Fatal(err)
	}
	if _, _, _, a := img.At(0, 0).RGBA(); a == 0xffff {
		t.Error("tall.png lost its transparency")
	}
}

func TestDownscalePictures_NothingToWrite(t *testing.T) {
	logger := slog.New(slog.DiscardHandler)

	// 16 x 8 pixels, an Adobe CMYK JPEG.
	cmyk, err := os.ReadFile("testdata/cmyk.jpg")
	if err != nil {
		t.Fatal(err)
	}

	// A header that claims a large picture, then nothing.
	truncated := testJpeg(t, 400, 400)[:400]

	for _, tc := range []struct {
		name string
		src  func(t *testing.T) string
	}{
		{name: "not a zip package", src: func(t *testing.T) string {
			path := filepath.Join(t.TempDir(), "document.doc")
			if err := os.WriteFile(path, []byte("\xd0\xcf\x11\xe0 a compound file"), 0o600); err != nil {
				t.Fatal(err)
			}
			return path
		}},
		{name: "no larger picture", src: func(t *testing.T) string {
			return testPackage(t, []testEntry{{name: "word/media/image1.jpeg", content: testJpeg(t, 10, 5)}})
		}},
		{name: "CMYK picture", src: func(t *testing.T) string {
			return testPackage(t, []testEntry{{name: "word/media/image1.jpeg", content: cmyk}})
		}},
		{name: "unreadable picture", src: func(t *testing.T) string {
			return testPackage(t, []testEntry{{name: "word/media/image1.jpeg", content: truncated}})
		}},
		{name: "larger picture out of a picture folder", src: func(t *testing.T) string {
			return testPackage(t, []testEntry{{name: "word/embeddings/image1.jpeg", content: testJpeg(t, 400, 400)}})
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dst := filepath.Join(t.TempDir(), "out")

			written, err := downscalePictures(context.Background(), logger, tc.src(t), dst, 10, noLimit)
			if err != nil || written.written != 0 {
				t.Fatalf("downscalePictures = %+v, %v, want none written", written, err)
			}

			if _, err := os.Stat(dst); !os.IsNotExist(err) {
				t.Errorf("a document was left at %s", dst)
			}
		})
	}
}

func TestShrink(t *testing.T) {
	for _, tc := range []struct {
		name         string
		pix          []byte
		w, h, w2, h2 int
		want         []byte
	}{
		{name: "whole factor", pix: []byte{0, 100, 200, 100, 50, 50, 50, 50}, w: 4, h: 2, w2: 2, h2: 1, want: []byte{50, 100}},
		// The middle pixel is shared: a third of it goes to each side.
		{name: "fractional factor", pix: []byte{0, 90, 180}, w: 3, h: 1, w2: 2, h2: 1, want: []byte{30, 150}},
		{name: "same size", pix: []byte{1, 2, 3, 4}, w: 2, h: 2, w2: 2, h2: 2, want: []byte{1, 2, 3, 4}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := shrink(func(y int) []byte { return tc.pix[y*tc.w : (y+1)*tc.w] }, tc.w, tc.h, 1, tc.w2, tc.h2)
			if !bytes.Equal(got, tc.want) {
				t.Errorf("shrink = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestTargetSize(t *testing.T) {
	for _, tc := range []struct {
		w, h, edge, w2, h2 int
	}{
		{w: 4000, h: 3000, edge: 3072, w2: 3072, h2: 2304},
		{w: 3000, h: 4000, edge: 3072, w2: 2304, h2: 3072},
		{w: 10000, h: 1, edge: 100, w2: 100, h2: 1},
	} {
		if w2, h2 := targetSize(tc.w, tc.h, tc.edge); w2 != tc.w2 || h2 != tc.h2 {
			t.Errorf("targetSize(%d, %d, %d) = %d, %d, want %d, %d", tc.w, tc.h, tc.edge, w2, h2, tc.w2, tc.h2)
		}
	}
}

// LibreOffice reads the downscaled copy, under the document's own name, and
// the original when nothing is downscaled.
func TestApi_Pdf_DownscaleImagesTo(t *testing.T) {
	src := testPackage(t, []testEntry{{name: "ppt/media/image1.jpeg", content: testJpeg(t, 400, 200)}})

	for _, tc := range []struct {
		name       string
		edge       int
		downscaled bool
	}{
		{name: "downscaled", edge: 100, downscaled: true},
		{name: "already small enough", edge: 400},
		{name: "off", edge: 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var got string
			a := &Api{
				supervisor: &gotenberg.ProcessSupervisorMock{
					RunMock: func(_ context.Context, _ *slog.Logger, task func() error) error { return task() },
				},
				libreOffice: &libreOfficeMock{
					pdfMock: func(_ context.Context, _ *slog.Logger, inputPath, _ string, _ Options) (documentPages, error) {
						got = inputPath
						return documentPages{}, nil
					},
				},
			}
			meter := gotenberg.Meter()
			a.pdfOutputSizeCounter, _ = meter.Int64Histogram("gotenberg.libreoffice.pdf.output.size")
			a.crashRetriesCounter, _ = meter.Int64Counter("gotenberg.libreoffice.conversion.retries")

			options := DefaultOptions()
			options.DownscaleImagesTo = tc.edge
			err := a.Pdf(context.Background(), slog.New(slog.DiscardHandler), src, filepath.Join(t.TempDir(), "out.pdf"), options)
			if err != nil {
				t.Fatal(err)
			}

			if (got != src) != tc.downscaled {
				t.Fatalf("LibreOffice read %s, want the downscaled copy: %t", got, tc.downscaled)
			}
			if filepath.Base(got) != filepath.Base(src) {
				t.Errorf("LibreOffice read %s, want the document's own name", got)
			}

			_, err = os.Stat(got)
			if removed := errors.Is(err, os.ErrNotExist); removed != tc.downscaled {
				t.Errorf("the file LibreOffice read is gone: %t, want %t", removed, tc.downscaled)
			}
		})
	}
}

// A picture that declares no density gets LibreOffice's, scaled: ODF crops by
// lengths, which follow the density.
func TestDownscalePicture_DefaultDensity(t *testing.T) {
	plainJpeg := new(bytes.Buffer)
	if err := jpeg.Encode(plainJpeg, image.NewRGBA(image.Rect(0, 0, 400, 200)), nil); err != nil {
		t.Fatal(err)
	}

	got, err := downscalePicture(plainJpeg.Bytes(), 100)
	if err != nil {
		t.Fatal(err)
	}

	var jfif []byte
	for marker, payload := range jpegSegments(got) {
		if marker == 0xe0 {
			jfif = payload
		}
	}
	if len(jfif) != 14 || jfif[7] != 1 || binary.BigEndian.Uint16(jfif[8:]) != 24 || binary.BigEndian.Uint16(jfif[10:]) != 24 {
		t.Errorf("JFIF segment = %v, want 24 dots per inch, a quarter of 96", jfif)
	}

	plainPng := new(bytes.Buffer)
	if err := png.Encode(plainPng, image.NewRGBA(image.Rect(0, 0, 400, 200))); err != nil {
		t.Fatal(err)
	}

	got, err = downscalePicture(plainPng.Bytes(), 100)
	if err != nil {
		t.Fatal(err)
	}

	var phys []byte
	for kind, data := range pngChunks(got) {
		if kind == "pHYs" {
			phys = data
		}
	}
	if len(phys) != 9 || phys[8] != 1 || binary.BigEndian.Uint32(phys[0:]) != 945 || binary.BigEndian.Uint32(phys[4:]) != 945 {
		t.Errorf("pHYs chunk = %v, want 945 pixels per meter, a quarter of 96 dots per inch", phys)
	}
}

func TestPicturePixels(t *testing.T) {
	tests := []struct {
		name    string
		entries []testEntry
		want    int64
		wantOk  bool
	}{
		{name: "no pictures", entries: []testEntry{{name: "content.xml", content: []byte("<x/>")}}, wantOk: true},
		{
			name: "raster pictures add up",
			entries: []testEntry{
				{name: "word/media/image1.jpeg", content: testJpeg(t, 400, 200)},
				{name: "ppt/media/image2.png", content: testPng(t, 100, 100)},
				{name: "other/image3.png", content: testPng(t, 1000, 1000)},
			},
			want:   400*200 + 100*100,
			wantOk: true,
		},
		{name: "vector pictures skipped", entries: []testEntry{{name: "Pictures/logo.svg", content: []byte("<svg/>")}, {name: "Pictures/a.png", content: testPng(t, 10, 10)}}, want: 100, wantOk: true},
		{name: "unmeasurable picture", entries: []testEntry{{name: "word/media/image1.tiff", content: []byte("II*\x00")}}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := picturePixels(testPackage(t, tt.entries))
			if got != tt.want || ok != tt.wantOk {
				t.Errorf("picturePixels = %d, %t, want %d, %t", got, ok, tt.want, tt.wantOk)
			}
		})
	}

	notZip := filepath.Join(t.TempDir(), "document.doc")
	if err := os.WriteFile(notZip, []byte("not a zip"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, ok := picturePixels(notZip); ok {
		t.Error("picturePixels measured a document that is not a zip package")
	}
}

// A placeholder keeps its picture's aspect, EXIF data and physical size, and
// leaves out its colors. Smaller pictures and other entries stay as they are.
func TestPlaceholderPictures(t *testing.T) {
	small := testPng(t, 20, 10)
	src := testPackage(t, []testEntry{
		{name: "mimetype", content: []byte("application/vnd.oasis.opendocument.presentation")},
		{name: "Pictures/photo.jpg", content: testJpeg(t, 3000, 1500)},
		{name: "Pictures/chart.png", content: testPng(t, 1000, 2000)},
		{name: "Pictures/icon.png", content: small},
		{name: "content.xml", content: []byte("<content/>")},
	})
	dst := filepath.Join(t.TempDir(), "placeholder.odp")

	written, err := placeholderPictures(context.Background(), slog.New(slog.DiscardHandler), src, dst)
	if err != nil || !written {
		t.Fatalf("placeholderPictures = %t, %v", written, err)
	}

	r, err := zip.OpenReader(dst)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()

	entries := make(map[string][]byte)
	var names []string
	for _, f := range r.File {
		rc, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		entries[f.Name], err = io.ReadAll(rc)
		_ = rc.Close()
		if err != nil {
			t.Fatal(err)
		}
		names = append(names, f.Name)
	}
	if want := []string{"mimetype", "Pictures/photo.jpg", "Pictures/chart.png", "Pictures/icon.png", "content.xml"}; !slices.Equal(names, want) {
		t.Errorf("entries = %v, want %v", names, want)
	}
	if !bytes.Equal(entries["Pictures/icon.png"], small) || string(entries["content.xml"]) != "<content/>" {
		t.Error("an entry that needs no placeholder changed")
	}

	for name, want := range map[string]image.Point{"Pictures/photo.jpg": {32, 16}, "Pictures/chart.png": {16, 32}} {
		cfg, _, err := image.DecodeConfig(bytes.NewReader(entries[name]))
		if err != nil || cfg.Width != want.X || cfg.Height != want.Y {
			t.Errorf("%s: %dx%d (%v), want %dx%d", name, cfg.Width, cfg.Height, err, want.X, want.Y)
		}
	}

	photo := entries["Pictures/photo.jpg"]
	if !bytes.Contains(photo, []byte("Exif\x00\x00orientation 6")) || bytes.Contains(photo, []byte("ICC_PROFILE")) {
		t.Error("the JPEG placeholder lost its EXIF data or kept its color profile")
	}
	for marker, payload := range jpegSegments(photo) {
		if marker == 0xe0 && (payload[7] != 1 || binary.BigEndian.Uint16(payload[8:]) != 3) {
			t.Errorf("JFIF segment = %v, want a density of 3, 300 for 32 pixels in 3000", payload)
		}
	}

	chunks := maps.Collect(pngChunks(entries["Pictures/chart.png"]))
	if _, has := chunks["sRGB"]; has {
		t.Error("the PNG placeholder kept its color chunk")
	}
	if phys := chunks["pHYs"]; len(phys) != 9 || binary.BigEndian.Uint32(phys[0:]) != 189 {
		t.Errorf("pHYs chunk = %v, want 189 pixels per meter, 11811 for 16 pixels in 1000", phys)
	}
}

// A package with no picture larger than a placeholder gets no copy.
func TestPlaceholderPictures_None(t *testing.T) {
	src := testPackage(t, []testEntry{{name: "Pictures/icon.png", content: testPng(t, 20, 10)}})
	dst := filepath.Join(t.TempDir(), "placeholder.odp")

	written, err := placeholderPictures(context.Background(), slog.New(slog.DiscardHandler), src, dst)
	if err != nil || written {
		t.Fatalf("placeholderPictures = %t, %v, want no copy", written, err)
	}
	if _, err := os.Stat(dst); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a copy was written: %v", err)
	}
}

// noLimit is the memory left in a container without a limit.
func noLimit() (uint64, bool) { return 0, false }

// A picture that takes more than half of the memory the container has left
// stays as it is, and the others are downscaled.
func TestDownscalePictures_MemoryLeft(t *testing.T) {
	logger := slog.New(slog.DiscardHandler)
	large := testPng(t, 1000, 1000)
	src := testPackage(t, []testEntry{
		{name: "word/media/large.png", method: zip.Store, content: large},
		{name: "word/media/small.png", method: zip.Store, content: testPng(t, 200, 200)},
	})
	need, err := decodeMemory(large, 100)
	if err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		name string
		left uint64
		want int
	}{
		{name: "enough for both", left: 2 * need, want: 100},
		{name: "one byte short for the large one", left: 2*need - 2, want: 1000},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dst := filepath.Join(t.TempDir(), "out.docx")
			written, err := downscalePictures(context.Background(), logger, src, dst, 100, func() (uint64, bool) { return tc.left, true })
			want := downscaledPictures{written: 2}
			if tc.want > 100 {
				want = downscaledPictures{written: 1, kept: 1}
			}
			if err != nil || written != want {
				t.Fatalf("downscalePictures = %+v, %v, want %+v", written, err, want)
			}

			r, err := zip.OpenReader(dst)
			if err != nil {
				t.Fatal(err)
			}
			defer r.Close()
			for i, want := range []int{tc.want, 100} {
				if cfg, ok := pictureConfig(r.File[i]); !ok || cfg.Width != want {
					t.Errorf("%s is %d pixels wide, want %d", r.File[i].Name, cfg.Width, want)
				}
			}
		})
	}
}

// A picture whose metadata or bytes outweigh its pixels stays as it is.
func TestDownscaleEntry_Oversized(t *testing.T) {
	exif := append([]byte("Exif\x00\x00"), make([]byte, 65000)...)
	withExif := func(count int) []byte {
		picture := testJpeg(t, 200, 200)
		var segments bytes.Buffer
		for range count {
			writeJpegSegment(&segments, 0xe1, exif)
		}
		return slices.Concat(picture[:2], segments.Bytes(), picture[2:])
	}
	withProfile := func(size int) []byte {
		picture := testPng(t, 1500, 1500)
		var chunks bytes.Buffer
		writePngChunk(&chunks, "iCCP", make([]byte, size))
		return slices.Concat(picture[:33], chunks.Bytes(), picture[33:])
	}
	filled := func(size int) []byte {
		return append(testPng(t, 200, 200), make([]byte, size)...)
	}

	for _, tc := range []struct {
		name    string
		picture []byte
		err     string
	}{
		{name: "EXIF data", picture: withExif(1)},
		{name: "too much EXIF data", picture: withExif(maxPictureMetadata/65000 + 1), err: errPictureMetadata.Error()},
		{name: "color profile", picture: withProfile(1 << 20)},
		{name: "too large a color profile", picture: withProfile(maxPictureMetadata + 1), err: errPictureMetadata.Error()},
		{name: "more bytes than pixels", picture: filled(maxPictureMetadata + 8*200*200), err: "larger than its pixels"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, err := zip.OpenReader(testPackage(t, []testEntry{{name: "word/media/a.png", method: zip.Deflate, content: tc.picture}}))
			if err != nil {
				t.Fatal(err)
			}
			defer r.Close()

			_, err = downscaleEntry(t.Context(), r.File[0], 100, noLimit)
			if (tc.err == "") != (err == nil) || (err != nil && err.Error() != tc.err) {
				t.Errorf("downscaleEntry = %v, want %q", err, tc.err)
			}
		})
	}
}

// One picture decodes at a time: another request waits, until its deadline.
func TestDownscaleEntry_WaitsForItsTurn(t *testing.T) {
	if err := pictureDecodes.Acquire(t.Context(), 1); err != nil {
		t.Fatal(err)
	}
	defer pictureDecodes.Release(1)

	r, err := zip.OpenReader(testPackage(t, []testEntry{{name: "word/media/a.png", content: testPng(t, 200, 200)}}))
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()

	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
	defer cancel()
	if _, err := downscaleEntry(ctx, r.File[0], 100, noLimit); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("downscaleEntry = %v, want the deadline", err)
	}
}

func TestDecodeMemory(t *testing.T) {
	encode := func(img image.Image) []byte {
		var b bytes.Buffer
		if err := png.Encode(&b, img); err != nil {
			t.Fatal(err)
		}
		return b.Bytes()
	}
	frame := image.Rect(0, 0, 1000, 500)
	interlaced := encode(image.NewNRGBA(frame))
	interlaced[28] = 1
	binary.BigEndian.PutUint32(interlaced[29:], crc32.ChecksumIEEE(interlaced[12:29]))
	baseline := testJpeg(t, 1000, 500)
	progressive := bytes.Replace(baseline, []byte{0xff, 0xc0}, []byte{0xff, 0xc2}, 1)
	// A fill byte before a marker is legal, and Go's decoder skips it.
	filled := append([]byte{0xff, 0xd8, 0xff}, baseline[2:]...)

	for _, tc := range []struct {
		name     string
		original []byte
		perPixel int
	}{
		{name: "gray", original: encode(image.NewGray(frame)), perPixel: 1},
		{name: "palette", original: encode(image.NewPaletted(frame, color.Palette{color.Black, color.White})), perPixel: 1},
		{name: "8 bits", original: encode(image.NewRGBA(frame)), perPixel: 4},
		{name: "16 bits", original: encode(image.NewRGBA64(frame)), perPixel: 8},
		{name: "interlaced", original: interlaced, perPixel: 8},
		{name: "baseline JPEG", original: baseline, perPixel: 3},
		{name: "progressive JPEG", original: progressive, perPixel: 15},
		{name: "JPEG with a fill byte", original: filled, perPixel: 15},
	} {
		got, err := decodeMemory(tc.original, 100)
		if want := uint64(len(tc.original) + tc.perPixel*1000*500 + 12*100*50); err != nil || got != want {
			t.Errorf("%s: decodeMemory = %d, %v, want %d", tc.name, got, err, want)
		}
	}
}

// Converting a picture row by row gives the pixels of the whole conversion,
// chroma subsampling and transparency included.
func TestDownscalePicture_RowByRow(t *testing.T) {
	frame := image.Rect(0, 0, 97, 61)
	subsampled := image.NewYCbCr(frame, image.YCbCrSubsampleRatio420)
	for i := range subsampled.Y {
		subsampled.Y[i] = byte(i * 7)
	}
	for i := range subsampled.Cb {
		subsampled.Cb[i], subsampled.Cr[i] = byte(i*5), byte(i*11)
	}
	transparent := image.NewNRGBA(frame)
	for i := range transparent.Pix {
		transparent.Pix[i] = byte(i * 13)
	}

	var asJpeg, asPng bytes.Buffer
	if err := jpeg.Encode(&asJpeg, subsampled, nil); err != nil {
		t.Fatal(err)
	}
	if err := png.Encode(&asPng, transparent); err != nil {
		t.Fatal(err)
	}

	for name, original := range map[string][]byte{"jpeg": asJpeg.Bytes(), "png": asPng.Bytes()} {
		img, _, err := image.Decode(bytes.NewReader(original))
		if err != nil {
			t.Fatal(err)
		}
		whole := image.NewRGBA(frame)
		draw.Draw(whole, frame, img, image.Point{}, draw.Src)
		w2, h2 := targetSize(97, 61, 20)
		pix := shrink(func(y int) []byte { return whole.Pix[y*whole.Stride : (y+1)*whole.Stride] }, 97, 61, 4, w2, h2)
		want := &image.RGBA{Pix: pix, Stride: 4 * w2, Rect: image.Rect(0, 0, w2, h2)}

		encoded, err := downscalePicture(original, 20)
		if err != nil {
			t.Fatal(err)
		}
		got, _, err := image.Decode(bytes.NewReader(encoded))
		if err != nil {
			t.Fatal(err)
		}
		var expected bytes.Buffer
		if name == "jpeg" {
			err = jpeg.Encode(&expected, want, &jpeg.Options{Quality: 90})
		} else {
			err = png.Encode(&expected, want)
		}
		if err != nil {
			t.Fatal(err)
		}
		reference, _, err := image.Decode(&expected)
		if err != nil {
			t.Fatal(err)
		}
		for y := range h2 {
			for x := range w2 {
				if got.At(x, y) != reference.At(x, y) {
					t.Fatalf("%s: pixel %d,%d is %v, want %v", name, x, y, got.At(x, y), reference.At(x, y))
				}
			}
		}
	}
}

// downscaledInput warns of the pictures it reduced and of those it could not,
// or fails on the latter when the request asks so.
func TestDownscaledInput(t *testing.T) {
	reducible := testEntry{name: "word/media/a.png", content: testPng(t, 200, 200)}
	encoded := new(bytes.Buffer)
	if err := gif.Encode(encoded, image.NewPaletted(image.Rect(0, 0, 200, 200), color.Palette{color.Black, color.White}), nil); err != nil {
		t.Fatal(err)
	}
	other := testEntry{name: "word/media/b.gif", content: encoded.Bytes()}

	for _, tc := range []struct {
		name    string
		entries []testEntry
		fail    bool
		want    []string
		kept    int
		copied  bool
	}{
		{name: "none larger", entries: []testEntry{{name: "word/media/a.png", content: testPng(t, 50, 50)}}, fail: true},
		{name: "reduced", entries: []testEntry{reducible}, fail: true, want: []string{WarningPicturesDownscaled}, copied: true},
		{name: "kept", entries: []testEntry{other}, want: []string{WarningPicturesNotDownscaled}},
		{name: "both", entries: []testEntry{reducible, other}, want: []string{WarningPicturesNotDownscaled, WarningPicturesDownscaled}, copied: true},
		{name: "refused", entries: []testEntry{reducible, other}, fail: true, kept: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			src := testPackage(t, tc.entries)
			var codes []string
			options := Options{DownscaleImagesTo: 100, FailOnLimitReached: tc.fail, OnWarning: func(code string) { codes = append(codes, code) }}

			got, err := downscaledInput(t.Context(), slog.New(slog.DiscardHandler), src, options)
			if tc.kept > 0 {
				var refused *PicturesNotDownscaledError
				if !errors.As(err, &refused) || refused.Count != tc.kept {
					t.Fatalf("downscaledInput = %v, want %d pictures refused", err, tc.kept)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if (got != src) != tc.copied || !slices.Equal(codes, tc.want) {
				t.Errorf("downscaledInput = %s, warnings %v, want a copy: %t, warnings %v", got, codes, tc.copied, tc.want)
			}
		})
	}
}
