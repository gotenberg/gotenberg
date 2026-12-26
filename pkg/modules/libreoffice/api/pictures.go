package api

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"image"
	"image/color"
	"image/draw"
	_ "image/gif"
	"image/jpeg"
	"image/png"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"runtime/debug"
	"slices"
	"strings"

	"golang.org/x/sync/semaphore"
)

// LibreOffice decodes every picture of the pages it exports at its full size,
// so the memory a conversion needs follows the pixels of its pictures rather
// than the size of the document: a deck of camera photos runs out of memory
// long before any body limit. Shrinking the pictures before LibreOffice reads
// them bounds it. The formats that keep their pictures as files of a zip
// package, OOXML and ODF, size each picture in document units, so a picture
// with fewer pixels keeps its place and size on the page.
// See https://github.com/gotenberg/gotenberg/issues/1760.

// pictureFolders are the folders of a zip package that hold its pictures:
// Word, PowerPoint and Excel's media folders, and ODF's Pictures folder.
var pictureFolders = []string{"word/media/", "ppt/media/", "xl/media/", "Pictures/"}

// maxPicturePixels bounds the pictures [downscalePictures] decodes, about 400
// MB once decoded: a larger one stays as it is.
const maxPicturePixels = 100_000_000

// pictureDecodes lets one picture at a time into the memory of the process,
// whatever the number of requests: a few KB of a flat color decode to
// [maxPicturePixels], and the guards on memory watch LibreOffice, not
// Gotenberg itself.
var pictureDecodes = semaphore.NewWeighted(1)

// largeDecode is the memory a picture takes past which [downscaleEntry] hands
// it back to the system before the next picture, rather than when the garbage
// collector sees fit.
const largeDecode = 64 << 20

// maxPictureMetadata bounds the EXIF data and color profiles
// [downscalePictures] copies from one picture to its smaller version. A picture
// with more stays as it is: real ones hold a few MB at most.
const maxPictureMetadata = 16 << 20

// errPictureMetadata reports a picture with more than [maxPictureMetadata].
var errPictureMetadata = errors.New("too much metadata to copy")

// errPictureMemory reports a picture that takes more memory than the container
// can spare.
var errPictureMemory = errors.New("not enough memory left to decode it")

// downscaledPictures counts the pictures [downscalePictures] reduced, and the
// larger ones it left as they are.
type downscaledPictures struct {
	written int
	kept    int
}

// downscalePictures writes to dst a copy of the zip package at src whose JPEG
// and PNG pictures are at most edge pixels on their longest side, and counts
// the pictures it reduced. It writes none when src is not a zip package or none
// of its pictures is larger. A picture it cannot read, a CMYK JPEG, whose
// colors Go converts without color management, or one of more than
// [maxPicturePixels] stays as it is, and so does one that takes more than half
// of room, the memory the container has left, when room knows it: the memory
// guard of the container kills LibreOffice only while it holds the larger
// half. Every other entry is copied as it is, in its order, so that ODF's
// mimetype stays first and uncompressed.
func downscalePictures(ctx context.Context, logger *slog.Logger, src, dst string, edge int, room func() (uint64, bool)) (downscaledPictures, error) {
	if edge < 1 {
		return downscaledPictures{}, nil
	}

	r, err := zip.OpenReader(src)
	if err != nil {
		// Not a zip package: a legacy binary document, an encrypted OOXML
		// one, or any other format, which LibreOffice reads as it is.
		return downscaledPictures{}, nil
	}
	defer func() {
		_ = r.Close()
	}()

	larger := make(map[*zip.File]bool)
	var kept int
	for _, f := range r.File {
		isLarger, reducible := largerPicture(f, edge)
		switch {
		case isLarger && reducible:
			larger[f] = true
		case isLarger:
			kept++
		}
	}
	if len(larger) == 0 {
		return downscaledPictures{kept: kept}, nil
	}
	// Until the copy is written, every larger picture stays as it is.
	unchanged := downscaledPictures{kept: kept + len(larger)}

	out, err := os.Create(dst)
	if err != nil {
		return unchanged, fmt.Errorf("create the downscaled document: %w", err)
	}

	written, err := writePictures(ctx, logger, r.File, larger, out, func(f *zip.File) ([]byte, error) {
		return downscaleEntry(ctx, f, edge, room)
	})
	closeErr := out.Close()
	if err == nil && closeErr != nil {
		err = fmt.Errorf("close the downscaled document: %w", closeErr)
	}
	if err != nil || written == 0 {
		_ = os.Remove(dst)
		return unchanged, err
	}

	logger.DebugContext(ctx, fmt.Sprintf("downscaled %d of %d pictures to %d pixels on their longest side", written, len(larger), edge))

	return downscaledPictures{written: written, kept: unchanged.kept - written}, nil
}

// vectorPictures are the extensions of the vector pictures a zip package may
// hold: LibreOffice draws them, it does not decode them to pixels.
var vectorPictures = []string{".emf", ".emz", ".wmf", ".wmz", ".svg", ".svgz", ".svm", ".eps", ".pdf"}

// picturePixels returns the pixels of the raster pictures of the zip package
// at path, from their headers alone. It reports false when path is not a zip
// package, as a legacy binary document, or holds a picture it cannot measure,
// such as an encrypted one or a TIFF.
func picturePixels(path string) (int64, bool) {
	r, err := zip.OpenReader(path)
	if err != nil {
		return 0, false
	}
	defer func() {
		_ = r.Close()
	}()

	var pixels int64
	for _, f := range r.File {
		if !isInPictureFolder(f.Name) || f.Mode().IsDir() || slices.Contains(vectorPictures, strings.ToLower(filepath.Ext(f.Name))) {
			continue
		}

		if f.Flags&0x1 != 0 {
			return 0, false
		}

		cfg, ok := pictureConfig(f)
		if !ok {
			return 0, false
		}

		pixels += int64(cfg.Width) * int64(cfg.Height)
	}

	return pixels, true
}

// pictureConfig reads the header of the picture f.
func pictureConfig(f *zip.File) (image.Config, bool) {
	rc, err := f.Open()
	if err != nil {
		return image.Config{}, false
	}
	defer func() {
		_ = rc.Close()
	}()

	cfg, _, err := image.DecodeConfig(rc)
	if err != nil {
		return image.Config{}, false
	}

	return cfg, true
}

// isInPictureFolder reports whether name is in one of [pictureFolders].
func isInPictureFolder(name string) bool {
	for _, folder := range pictureFolders {
		if strings.HasPrefix(name, folder) {
			return true
		}
	}

	return false
}

// largerPicture reports whether f is a picture of a picture folder larger than
// edge pixels on its longest side, from its header alone, and whether
// [downscalePictures] can reduce it.
func largerPicture(f *zip.File, edge int) (larger, reducible bool) {
	if f.Flags&0x1 != 0 || !f.Mode().IsRegular() {
		// Encrypted, as ODF's entries are under a password.
		return false, false
	}

	if !isInPictureFolder(f.Name) {
		return false, false
	}

	rc, err := f.Open()
	if err != nil {
		return false, false
	}
	defer func() {
		_ = rc.Close()
	}()

	cfg, format, err := image.DecodeConfig(rc)
	if err != nil || max(cfg.Width, cfg.Height) <= edge {
		return false, false
	}

	switch {
	case format != "jpeg" && format != "png",
		format == "jpeg" && cfg.ColorModel == color.CMYKModel,
		int64(cfg.Width)*int64(cfg.Height) > maxPicturePixels:
		return true, false
	default:
		return true, true
	}
}

// writePictures writes the zip package of files to out, each picture of
// pictures as rewrite returns it, and returns how many it rewrote. A picture
// rewrite fails on is copied as it is.
func writePictures(ctx context.Context, logger *slog.Logger, files []*zip.File, pictures map[*zip.File]bool, out io.Writer, rewrite func(*zip.File) ([]byte, error)) (int, error) {
	w := zip.NewWriter(out)

	var written int
	for _, f := range files {
		// The request's deadline stops the rewrite between entries.
		err := ctx.Err()
		if err != nil {
			return 0, err
		}

		if pictures[f] {
			picture, err := rewrite(f)
			if err == nil {
				err = writeStored(w, f, picture)
				if err != nil {
					return 0, err
				}
				written++
				continue
			}

			logger.DebugContext(ctx, fmt.Sprintf("keep the picture '%s' as it is: %s", f.Name, err))
		}

		err = w.Copy(f)
		if err != nil {
			return 0, fmt.Errorf("copy '%s': %w", f.Name, err)
		}
	}

	err := w.Close()
	if err != nil {
		return 0, fmt.Errorf("close the zip package: %w", err)
	}

	return written, nil
}

// writeStored writes content as the entry of f, uncompressed: a JPEG or PNG
// picture is compressed already. The sizes and checksum come first, in the
// local header, with no data descriptor after the content: LibreOffice refuses
// an uncompressed entry with one.
func writeStored(w *zip.Writer, f *zip.File, content []byte) error {
	header := &zip.FileHeader{
		Name:               f.Name,
		Method:             zip.Store,
		Modified:           f.Modified,
		CRC32:              crc32.ChecksumIEEE(content),
		CompressedSize64:   uint64(len(content)),
		UncompressedSize64: uint64(len(content)),
	}

	entry, err := w.CreateRaw(header)
	if err != nil {
		return fmt.Errorf("create '%s': %w", f.Name, err)
	}

	_, err = entry.Write(content)
	if err != nil {
		return fmt.Errorf("write '%s': %w", f.Name, err)
	}

	return nil
}

// downscaleEntry reads the picture f and returns it downscaled to edge pixels
// on its longest side, in its own format. It waits for its turn, see
// [pictureDecodes], and fails with [errPictureMemory] when the picture takes
// more than half of room.
func downscaleEntry(ctx context.Context, f *zip.File, edge int, room func() (uint64, bool)) ([]byte, error) {
	err := pictureDecodes.Acquire(ctx, 1)
	if err != nil {
		return nil, err
	}
	defer pictureDecodes.Release(1)

	fits := func(need uint64) bool {
		left, limited := room()
		return !limited || need <= left/2
	}

	// The header bounds the pixels, not the bytes: an encoded picture is
	// smaller than its pixels, 8 bytes each at most, and its metadata, unless
	// crafted.
	cfg, ok := pictureConfig(f)
	if !ok || cfg.Width < 1 || cfg.Height < 1 {
		return nil, errors.New("unreadable header")
	}
	// #nosec: G115 -- both sides are positive.
	most := 8*uint64(cfg.Width)*uint64(cfg.Height) + maxPictureMetadata
	if f.UncompressedSize64 > min(most, 4*maxPicturePixels) {
		return nil, errors.New("larger than its pixels")
	}
	if f.UncompressedSize64 > largeDecode {
		defer debug.FreeOSMemory()
	}
	if !fits(f.UncompressedSize64) {
		return nil, errPictureMemory
	}

	original, err := entryContent(f)
	if err != nil {
		return nil, err
	}

	if metadataSize(original) > maxPictureMetadata {
		return nil, errPictureMetadata
	}

	need, err := decodeMemory(original, edge)
	if err != nil {
		return nil, err
	}
	if need > largeDecode && f.UncompressedSize64 <= largeDecode {
		defer debug.FreeOSMemory()
	}
	if !fits(need) {
		return nil, errPictureMemory
	}

	return downscalePicture(original, edge)
}

// entryContent returns the content of f, which holds as many bytes as its header
// tells or fails.
func entryContent(f *zip.File) ([]byte, error) {
	rc, err := f.Open()
	if err != nil {
		return nil, err
	}
	defer func() {
		_ = rc.Close()
	}()

	content := make([]byte, f.UncompressedSize64)
	_, err = io.ReadFull(rc, content)
	if err != nil {
		return nil, err
	}

	// The end of the entry is where its checksum is verified.
	_, err = io.ReadFull(rc, make([]byte, 1))
	if !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("read past the size of the entry: %w", errors.Join(err, zip.ErrFormat))
	}

	return content, nil
}

// decodeMemory returns the most memory [downscalePicture] holds at once for
// the picture original: its bytes, its pixels as Go's decoders keep them, and
// the downscaled picture, both as pixels and encoded. The copies of its
// metadata come once the pixels are no longer needed, and
// [maxPictureMetadata] bounds them.
func decodeMemory(original []byte, edge int) (uint64, error) {
	cfg, format, err := image.DecodeConfig(bytes.NewReader(original))
	if err != nil {
		return 0, err
	}
	if cfg.Width < 1 || cfg.Height < 1 {
		return 0, errors.New("no pixels")
	}

	perPixel := 4
	switch model := cfg.ColorModel.(type) {
	case color.Palette:
		perPixel = 1
	default:
		switch model {
		case color.GrayModel:
			perPixel = 1
		case color.Gray16Model:
			perPixel = 2
		case color.YCbCrModel:
			perPixel = 3
		case color.RGBA64Model, color.NRGBA64Model:
			perPixel = 8
		}
	}

	switch {
	case format == "jpeg":
		channels := 3
		switch cfg.ColorModel {
		case color.GrayModel:
			channels = 1
		case color.RGBAModel:
			// The decoder converts its three channels to RGBA.
			perPixel += channels
		}
		if !isBaselineJpeg(original) {
			// A progressive JPEG keeps a 32-bit coefficient per sample until
			// its last scan.
			perPixel += 4 * channels
		}
	case len(original) > 28 && original[28] != 0:
		// The passes of an interlaced PNG hold its pixels once more.
		perPixel *= 2
	}

	w2, h2 := targetSize(cfg.Width, cfg.Height, edge)

	// #nosec: G115 -- every factor is positive.
	return uint64(len(original)) + uint64(perPixel)*uint64(cfg.Width)*uint64(cfg.Height) + 3*4*uint64(w2)*uint64(h2), nil
}

// metadataSize returns the bytes [downscalePicture] copies from the picture
// original to its smaller version.
func metadataSize(original []byte) int {
	var size int
	for marker, payload := range jpegSegments(original) {
		if isExif(marker, payload) || isJpegProfile(marker, payload) {
			size += len(payload)
		}
	}
	for kind, data := range pngChunks(original) {
		if pngColorChunks[kind] {
			size += len(data)
		}
	}

	return size
}

// isExif reports whether a JPEG segment holds EXIF data.
func isExif(marker byte, payload []byte) bool {
	return marker == 0xe1 && bytes.HasPrefix(payload, []byte("Exif\x00\x00"))
}

// isJpegProfile reports whether a JPEG segment holds a part of a color profile.
func isJpegProfile(marker byte, payload []byte) bool {
	return marker == 0xe2 && bytes.HasPrefix(payload, []byte("ICC_PROFILE\x00"))
}

// isBaselineJpeg reports whether the JPEG data is surely a sequential one. It
// reports false past a marker that [jpegSegments] and Go's decoder may read
// differently: a fill byte, or a marker without a segment.
func isBaselineJpeg(data []byte) bool {
	for marker := range jpegSegments(data) {
		switch {
		case marker == 0xc0, marker == 0xc1:
			return true
		case marker == 0xc2, marker <= 0x01, marker == 0xff, marker >= 0xd0 && marker <= 0xd8:
			return false
		}
	}

	return false
}

// downscalePicture returns the JPEG or PNG picture original downscaled to edge
// pixels on its longest side, in its own format. A JPEG keeps its EXIF data,
// which holds its orientation, and its color profile; a PNG keeps its color
// chunks. Either keeps its physical size: its density shrinks with its pixels.
func downscalePicture(original []byte, edge int) ([]byte, error) {
	img, format, err := image.Decode(bytes.NewReader(original))
	if err != nil {
		return nil, err
	}

	bounds := img.Bounds()
	w, h := bounds.Dx(), bounds.Dy()
	w2, h2 := targetSize(w, h, edge)

	var small image.Image
	if gray, ok := img.(*image.Gray); ok {
		row := func(y int) []byte { return gray.Pix[y*gray.Stride : y*gray.Stride+w] }
		small = &image.Gray{Pix: shrink(row, w, h, 1, w2, h2), Stride: w2, Rect: image.Rect(0, 0, w2, h2)}
	} else {
		// RGBA is premultiplied: averaging it weighs each color by its
		// opacity, as compositing does. One row at a time: the whole picture
		// would take as much memory again.
		rgba := image.NewRGBA(image.Rect(0, 0, w, 1))
		row := func(y int) []byte {
			draw.Draw(rgba, rgba.Bounds(), img, image.Pt(bounds.Min.X, bounds.Min.Y+y), draw.Src)
			return rgba.Pix
		}
		small = &image.RGBA{Pix: shrink(row, w, h, 4, w2, h2), Stride: 4 * w2, Rect: image.Rect(0, 0, w2, h2)}
	}

	var buf bytes.Buffer
	switch format {
	case "jpeg":
		err = jpeg.Encode(&buf, small, &jpeg.Options{Quality: 90})
		if err != nil {
			return nil, err
		}
		return withJpegSegments(buf.Bytes(), original, w, h, w2, h2, true), nil
	case "png":
		err = png.Encode(&buf, small)
		if err != nil {
			return nil, err
		}
		return withPngChunks(buf.Bytes(), original, w, h, w2, h2, true)
	default:
		return nil, fmt.Errorf("unsupported format %s", format)
	}
}

// targetSize returns w x h scaled down to edge pixels on its longest side.
func targetSize(w, h, edge int) (int, int) {
	if w >= h {
		return edge, max(1, (h*edge+w/2)/w)
	}

	return max(1, (w*edge+h/2)/h), edge
}

// shrink averages h rows of w pixels of c 8-bit channels, which source returns
// by their number, down to w2 x h2 pixels: each target pixel is the mean of the source
// area it covers, every source pixel weighted by the share of it that the
// target pixel covers. In units of 1/w2 of a source pixel across and 1/h2
// down, a target pixel covers w x h units and a source pixel w2 x h2, so every
// weight is a whole number. It reads each source row once, in order.
func shrink(source func(y int) []byte, w, h, c, w2, h2 int) []byte {
	out := make([]byte, w2*h2*c)
	row := make([]uint64, w2*c)
	acc := make([]uint64, w2*c)
	// #nosec: G115 -- w and h are positive.
	area := uint64(w) * uint64(h)

	y2 := 0
	for y := range h {
		shrinkRow(source(y), w, c, w2, row)

		// Source row y spans [y*h2, (y+1)*h2), target row y2 [y2*h, (y2+1)*h).
		lo, hi := y*h2, (y+1)*h2
		for lo < hi {
			end := (y2 + 1) * h
			// #nosec: G115 -- end > lo: the weight is positive.
			weight := uint64(min(hi, end) - lo)
			for i, sum := range row {
				acc[i] += sum * weight
			}
			lo = min(hi, end)

			if lo == end {
				line := out[y2*w2*c : (y2+1)*w2*c]
				for i, sum := range acc {
					// #nosec: G115 -- a mean of bytes fits a byte.
					line[i] = byte((sum + area/2) / area)
					acc[i] = 0
				}
				y2++
			}
		}
	}

	return out
}

// shrinkRow sums row, w pixels of c channels, into the w2 pixels of sums, each
// source pixel weighted by the units of it each target pixel covers.
func shrinkRow(row []byte, w, c, w2 int, sums []uint64) {
	clear(sums)

	x2 := 0
	for x := range w {
		// Source pixel x spans [x*w2, (x+1)*w2), target pixel x2 [x2*w, (x2+1)*w).
		lo, hi := x*w2, (x+1)*w2
		for lo < hi {
			end := (x2 + 1) * w
			// #nosec: G115 -- end > lo: the weight is positive.
			weight := uint64(min(hi, end) - lo)
			for k := range c {
				sums[x2*c+k] += uint64(row[x*c+k]) * weight
			}
			lo = min(hi, end)

			if lo == end {
				x2++
			}
		}
	}
}

// defaultDensity is the density, in dots per inch, LibreOffice gives a picture
// that declares none: ODF crops a picture by lengths, which a picture of fewer
// pixels at that density would no longer match.
const defaultDensity = 96

// withJpegSegments returns the JPEG encoded with the EXIF segment of original,
// its color profile segments when colors, and a JFIF segment whose densities
// keep the physical size of original's w x h pixels at w2 x h2. Go's encoder
// writes none of them.
func withJpegSegments(encoded, original []byte, w, h, w2, h2 int, colors bool) []byte {
	// Dots per inch, unless the original counts them per centimeter.
	units, densityX, densityY := byte(1), uint32(defaultDensity), uint32(defaultDensity)

	var segments bytes.Buffer
	for marker, payload := range jpegSegments(original) {
		switch {
		case marker == 0xe0 && len(payload) >= 14 && bytes.HasPrefix(payload, []byte("JFIF\x00")):
			// Units of 0 give the aspect ratio of the pixels alone, which
			// LibreOffice reads as no density.
			if payload[7] == 1 || payload[7] == 2 {
				x, y := binary.BigEndian.Uint16(payload[8:]), binary.BigEndian.Uint16(payload[10:])
				if x > 0 && y > 0 {
					units, densityX, densityY = payload[7], uint32(x), uint32(y)
				}
			}
		case isExif(marker, payload), colors && isJpegProfile(marker, payload):
			writeJpegSegment(&segments, marker, payload)
		}
	}

	// Per JFIF 1.02, its segment comes first, after the start of image:
	// version 1.02, the units, the densities, and no thumbnail, which would
	// show the original.
	jfif := []byte("JFIF\x00\x01\x02\x00\x00\x00\x00\x00\x00\x00")
	jfif[7] = units
	// #nosec: G115 -- a density shrinks with its side, and the original fit 16 bits.
	binary.BigEndian.PutUint16(jfif[8:], uint16(scaleDensity(densityX, w2, w)))
	// #nosec: G115 -- as above.
	binary.BigEndian.PutUint16(jfif[10:], uint16(scaleDensity(densityY, h2, h)))

	var result bytes.Buffer
	result.Grow(len(encoded) + segments.Len() + 18)
	result.Write(encoded[:2])
	writeJpegSegment(&result, 0xe0, jfif)
	result.Write(segments.Bytes())
	result.Write(encoded[2:])

	return result.Bytes()
}

// jpegSegments yields the marker and payload of each segment of the JPEG data
// before its image data.
func jpegSegments(data []byte) func(yield func(byte, []byte) bool) {
	return func(yield func(byte, []byte) bool) {
		if len(data) < 2 || data[0] != 0xff || data[1] != 0xd8 {
			return
		}

		for i := 2; i+4 <= len(data); {
			if data[i] != 0xff {
				return
			}

			marker := data[i+1]
			if marker == 0xda || marker == 0xd9 {
				// Start of scan or end of image: the segments are over.
				return
			}

			length := int(binary.BigEndian.Uint16(data[i+2:]))
			if length < 2 || i+2+length > len(data) {
				return
			}

			if !yield(marker, data[i+4:i+2+length]) {
				return
			}
			i += 2 + length
		}
	}
}

// writeJpegSegment writes a segment of marker with payload.
func writeJpegSegment(buf *bytes.Buffer, marker byte, payload []byte) {
	buf.Write([]byte{0xff, marker})
	// #nosec: G115 -- a payload read from a segment fits its 16-bit length.
	_ = binary.Write(buf, binary.BigEndian, uint16(len(payload)+2))
	buf.Write(payload)
}

// pngColorChunks are the chunks of a PNG that tell its colors.
var pngColorChunks = map[string]bool{"iCCP": true, "sRGB": true, "gAMA": true, "cHRM": true}

// withPngChunks returns the PNG encoded with the color chunks of original when
// colors, and a pHYs chunk whose densities keep the physical size of
// original's w x h pixels at w2 x h2. Go's encoder writes neither.
func withPngChunks(encoded, original []byte, w, h, w2, h2 int, colors bool) ([]byte, error) {
	const signature = 8
	if len(encoded) < signature+25 {
		return nil, errors.New("encoded PNG too short")
	}

	// Pixels per meter, 96 dots per inch unless the original says.
	densityX, densityY := uint32(defaultDensity*10000/254), uint32(defaultDensity*10000/254)

	var chunks bytes.Buffer
	for kind, data := range pngChunks(original) {
		switch {
		case colors && pngColorChunks[kind]:
			writePngChunk(&chunks, kind, data)
		case kind == "pHYs" && len(data) == 9 && data[8] == 1:
			// Pixels per meter across, then down, then the unit, 1 for the
			// meter; 0 gives the aspect ratio of the pixels alone, which
			// LibreOffice reads as no density.
			x, y := binary.BigEndian.Uint32(data[0:]), binary.BigEndian.Uint32(data[4:])
			if x > 0 && y > 0 {
				densityX, densityY = x, y
			}
		}
	}

	phys := make([]byte, 9)
	binary.BigEndian.PutUint32(phys[0:], scaleDensity(densityX, w2, w))
	binary.BigEndian.PutUint32(phys[4:], scaleDensity(densityY, h2, h))
	phys[8] = 1
	writePngChunk(&chunks, "pHYs", phys)

	// After the signature and the 25 bytes of IHDR, before any palette or
	// image data, as the color chunks must be.
	at := signature + 25
	result := make([]byte, 0, len(encoded)+chunks.Len())
	result = append(result, encoded[:at]...)
	result = append(result, chunks.Bytes()...)

	return append(result, encoded[at:]...), nil
}

// pngChunks yields the type and data of each chunk of the PNG data.
func pngChunks(data []byte) func(yield func(string, []byte) bool) {
	return func(yield func(string, []byte) bool) {
		if len(data) < 8 || string(data[:8]) != "\x89PNG\r\n\x1a\n" {
			return
		}

		for i := 8; i+12 <= len(data); {
			length := int(binary.BigEndian.Uint32(data[i:]))
			if length < 0 || i+12+length > len(data) {
				return
			}

			kind := string(data[i+4 : i+8])
			if !yield(kind, data[i+8:i+8+length]) || kind == "IDAT" {
				return
			}
			i += 12 + length
		}
	}
}

// writePngChunk writes a chunk of kind with data.
func writePngChunk(buf *bytes.Buffer, kind string, data []byte) {
	// #nosec: G115 -- a chunk read from a PNG fits its 32-bit length.
	_ = binary.Write(buf, binary.BigEndian, uint32(len(data)))
	crc := crc32.NewIEEE()
	_, _ = crc.Write([]byte(kind))
	_, _ = crc.Write(data)
	buf.WriteString(kind)
	buf.Write(data)
	_ = binary.Write(buf, binary.BigEndian, crc.Sum32())
}

// scaleDensity returns density scaled by n2/n, at least 1: a side of n pixels
// that becomes n2 keeps its physical length.
func scaleDensity(density uint32, n2, n int) uint32 {
	// #nosec: G115 -- n2 <= n: the density shrinks, and the original fit 32 bits.
	return uint32(max(1, (int64(density)*int64(n2)+int64(n)/2)/int64(n)))
}

// copyPath returns where a copy of inputPath goes: a new folder beside it
// named after kind, under the same name, which LibreOffice may read as the
// document's title.
func copyPath(inputPath, kind string) (string, error) {
	dir, err := os.MkdirTemp(filepath.Dir(inputPath), kind+"-")
	if err != nil {
		return "", fmt.Errorf("create the folder of the %s document: %w", kind, err)
	}

	return filepath.Join(dir, filepath.Base(inputPath)), nil
}

// placeholderEdge is the longest side, in pixels, of a placeholder picture.
const placeholderEdge = 32

// placeholderHeaderBytes bounds what [placeholderEntry] reads of a picture: its
// segments or chunks before the image data, EXIF data and density included,
// fit well within it.
const placeholderHeaderBytes = 1 << 20

// placeholderPictures writes to dst a copy of the zip package at src whose
// JPEG and PNG pictures larger than [placeholderEdge] pixels are flat
// placeholders of that size, with their aspect, orientation and physical
// size, to the precision of their density, and reports whether it wrote one. The copy lays out as the document
// does, as a document sizes each picture in document units, but LibreOffice
// decodes a few pixels per picture. It reads each picture's header alone, and
// writes none when src is not a zip package or has no such picture. Every
// other entry is copied as it is, in its order.
func placeholderPictures(ctx context.Context, logger *slog.Logger, src, dst string) (bool, error) {
	r, err := zip.OpenReader(src)
	if err != nil {
		return false, nil
	}
	defer func() {
		_ = r.Close()
	}()

	pictures := make(map[*zip.File]bool)
	for _, f := range r.File {
		if _, _, ok := placeholderConfig(f); ok {
			pictures[f] = true
		}
	}
	if len(pictures) == 0 {
		return false, nil
	}

	out, err := os.Create(dst)
	if err != nil {
		return false, fmt.Errorf("create the placeholder document: %w", err)
	}

	written, err := writePictures(ctx, logger, r.File, pictures, out, placeholderEntry)
	closeErr := out.Close()
	if err == nil && closeErr != nil {
		err = fmt.Errorf("close the placeholder document: %w", closeErr)
	}
	if err != nil || written == 0 {
		_ = os.Remove(dst)
		return false, err
	}

	return true, nil
}

// placeholderConfig returns the header and format of f when it is a JPEG or
// PNG picture of a picture folder larger than [placeholderEdge] pixels on its
// longest side.
func placeholderConfig(f *zip.File) (image.Config, string, bool) {
	if f.Flags&0x1 != 0 || !f.Mode().IsRegular() || !isInPictureFolder(f.Name) {
		return image.Config{}, "", false
	}

	rc, err := f.Open()
	if err != nil {
		return image.Config{}, "", false
	}
	defer func() {
		_ = rc.Close()
	}()

	cfg, format, err := image.DecodeConfig(rc)
	if err != nil || (format != "jpeg" && format != "png") || max(cfg.Width, cfg.Height) <= placeholderEdge {
		return image.Config{}, "", false
	}

	return cfg, format, true
}

// placeholderEntry returns the placeholder of the picture f: a flat gray
// picture of [placeholderEdge] pixels on its longest side, in f's format, with
// f's EXIF data, which holds its orientation, and densities that keep its
// physical size.
func placeholderEntry(f *zip.File) ([]byte, error) {
	cfg, format, ok := placeholderConfig(f)
	if !ok {
		return nil, errors.New("not a picture to replace")
	}

	rc, err := f.Open()
	if err != nil {
		return nil, err
	}
	defer func() {
		_ = rc.Close()
	}()

	header, err := io.ReadAll(io.LimitReader(rc, placeholderHeaderBytes))
	if err != nil {
		return nil, err
	}

	w2, h2 := targetSize(cfg.Width, cfg.Height, placeholderEdge)
	flat := image.NewGray(image.Rect(0, 0, w2, h2))
	for i := range flat.Pix {
		flat.Pix[i] = 0x80
	}

	var buf bytes.Buffer
	if format == "jpeg" {
		err = jpeg.Encode(&buf, flat, nil)
		if err != nil {
			return nil, err
		}
		return withJpegSegments(buf.Bytes(), header, cfg.Width, cfg.Height, w2, h2, false), nil
	}

	err = png.Encode(&buf, flat)
	if err != nil {
		return nil, err
	}
	return withPngChunks(buf.Bytes(), header, cfg.Width, cfg.Height, w2, h2, false)
}
