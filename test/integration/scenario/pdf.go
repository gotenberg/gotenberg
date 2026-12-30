package scenario

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/draw"
	"io"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/gotenberg/litho/pkg/models"
	litho "github.com/gotenberg/litho/pkg/pdf"
)

// The PDF assertions read the produced documents with litho, in process.
// litho's validators are scored against veraPDF in litho's own test suite.

// pdfPath resolves a PDF of the response: a filename in the request's
// directory, or a "*_" pattern matched against the test store.
func (s *scenario) pdfPath(name string) (string, error) {
	if !strings.HasPrefix(name, "*_") {
		path := filepath.Join(s.workdir, s.resp.Header().Get("Gotenberg-Trace"), name)

		_, err := os.Stat(path)
		if err != nil {
			return "", fmt.Errorf("PDF %q does not exist: %w", path, err)
		}

		return path, nil
	}

	substr := strings.TrimPrefix(name, "*_")
	var found string
	err := filepath.Walk(s.teststoreDir, func(path string, info os.FileInfo, pathErr error) error {
		if pathErr != nil {
			return pathErr
		}
		if found == "" && strings.Contains(info.Name(), substr) {
			found = path
		}
		return nil
	})
	if err != nil {
		return "", fmt.Errorf("walk %q: %w", s.teststoreDir, err)
	}

	if found == "" {
		return "", fmt.Errorf("no PDF matches %q", name)
	}

	return found, nil
}

// responsePdfPaths returns every PDF of the response or webhook request.
func (s *scenario) responsePdfPaths() ([]string, error) {
	_, err := os.Stat(s.teststoreDir)
	if err != nil {
		return nil, fmt.Errorf("directory %q does not exist: %w", s.teststoreDir, err)
	}

	var paths []string
	err = filepath.Walk(s.teststoreDir, func(path string, info os.FileInfo, pathErr error) error {
		if pathErr != nil {
			return pathErr
		}
		if strings.EqualFold(filepath.Ext(info.Name()), ".pdf") {
			paths = append(paths, path)
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("walk %q: %w", s.teststoreDir, err)
	}

	// An assertion over every PDF must not pass vacuously.
	if len(paths) == 0 {
		return nil, fmt.Errorf("no PDF in %q to check", s.teststoreDir)
	}

	return paths, nil
}

// withPdf opens the PDF at path with litho and runs fn on it.
func withPdf(ctx context.Context, path string, fn func(r *litho.Reader) error) error {
	r, err := litho.OpenFile(ctx, path)
	if err != nil {
		return fmt.Errorf("open PDF %q: %w", path, err)
	}
	defer func() { _ = r.Close() }()

	return fn(r)
}

// withResponsePdfs runs fn on every PDF of the response or webhook request.
func (s *scenario) withResponsePdfs(ctx context.Context, fn func(path string, r *litho.Reader) error) error {
	paths, err := s.responsePdfPaths()
	if err != nil {
		return err
	}

	for _, path := range paths {
		err = withPdf(ctx, path, func(r *litho.Reader) error { return fn(path, r) })
		if err != nil {
			return err
		}
	}

	return nil
}

// withNamedPdf runs fn on the PDF name resolves to.
func (s *scenario) withNamedPdf(ctx context.Context, name string, fn func(r *litho.Reader) error) error {
	path, err := s.pdfPath(name)
	if err != nil {
		return err
	}

	return withPdf(ctx, path, fn)
}

func (s *scenario) thePdfsShouldBeValidWithAToleranceOf(ctx context.Context, _, profile string, tolerance int) error {
	return s.withResponsePdfs(ctx, func(path string, r *litho.Reader) error {
		var (
			violations []models.Violation
			err        error
		)

		switch profile {
		case "PDF/A-1b":
			violations, err = r.ValidatePDFAReport(ctx, models.PDFA1b)
		case "PDF/A-2b":
			violations, err = r.ValidatePDFAReport(ctx, models.PDFA2b)
		case "PDF/A-3b":
			violations, err = r.ValidatePDFAReport(ctx, models.PDFA3b)
		case "PDF/A-4":
			violations, err = r.ValidatePDFAReport(ctx, models.PDFA4)
		case "PDF/UA-1":
			violations, err = r.ValidatePDFUAReport(ctx, models.PDFUA1)
		case "PDF/UA-2":
			violations, err = r.ValidatePDFUAReport(ctx, models.PDFUA2)
		default:
			return fmt.Errorf("unknown profile %q", profile)
		}

		if err != nil {
			return fmt.Errorf("validate %q against %s: %w", path, profile, err)
		}

		// Count failed rules, as veraPDF does, not occurrences.
		failed := make(map[string]struct{})
		for _, v := range violations {
			failed[fmt.Sprintf("%s-%d", v.Clause, v.TestNumber)] = struct{}{}
		}

		if len(failed) > tolerance {
			return fmt.Errorf("expected at most %d failed rule(s) against %s, but %q fails %d: %v", tolerance, profile, path, len(failed), violations)
		}

		return nil
	})
}

func (s *scenario) thePdfShouldHavePages(ctx context.Context, name string, pages int) error {
	return s.withNamedPdf(ctx, name, func(r *litho.Reader) error {
		actual, err := r.PageCount(ctx)
		if err != nil {
			return fmt.Errorf("count pages: %w", err)
		}

		if actual != pages {
			return fmt.Errorf("expected %d pages, but actual is %d", pages, actual)
		}

		return nil
	})
}

// thePdfsShouldLookTheSame compares the pixels of a page of two PDFs: letters
// drawn as boxes or blanks still extract as text.
func (s *scenario) thePdfsShouldLookTheSame(ctx context.Context, first, second, should string, page int) error {
	a, err := s.drawPdfPage(ctx, first, page)
	if err != nil {
		return err
	}

	b, err := s.drawPdfPage(ctx, second, page)
	if err != nil {
		return err
	}

	same := a.Bounds() == b.Bounds() && bytes.Equal(a.Pix, b.Pix)
	if want := should == "should"; same != want {
		return fmt.Errorf("expected page %d of %q and %q to look the same: %t, but actual is %t", page, first, second, want, same)
	}

	return nil
}

// drawPdfPage draws a page of the named PDF.
func (s *scenario) drawPdfPage(ctx context.Context, name string, page int) (*image.RGBA, error) {
	var drawn *image.RGBA

	err := s.withNamedPdf(ctx, name, func(r *litho.Reader) error {
		return r.RenderPage(ctx, page, func(img image.Image) error {
			drawn = image.NewRGBA(img.Bounds())
			draw.Draw(drawn, drawn.Bounds(), img, img.Bounds().Min, draw.Src)
			return nil
		})
	})
	if err != nil {
		return nil, fmt.Errorf("draw page %d of %q: %w", page, name, err)
	}

	return drawn, nil
}

// pdfImages returns the images of every page of the named PDF.
func (s *scenario) pdfImages(ctx context.Context, name string) ([][]models.ImageMeta, error) {
	var perPage [][]models.ImageMeta

	err := s.withNamedPdf(ctx, name, func(r *litho.Reader) error {
		pages, err := r.PageCount(ctx)
		if err != nil {
			return fmt.Errorf("count pages: %w", err)
		}

		for page := 1; page <= pages; page++ {
			images, err := r.ExtractImages(ctx, page)
			if err != nil {
				return fmt.Errorf("extract the images of page %d: %w", page, err)
			}

			perPage = append(perPage, images)
		}

		return nil
	})

	return perPage, err
}

func (s *scenario) thePdfShouldHaveImages(ctx context.Context, name string, images int) error {
	perPage, err := s.pdfImages(ctx, name)
	if err != nil {
		return err
	}

	actual := 0
	for _, pageImages := range perPage {
		actual += len(pageImages)
	}

	if actual != images {
		return fmt.Errorf("expected %d image(s), but actual is %d", images, actual)
	}

	return nil
}

func (s *scenario) thePdfImagesShouldBePixels(ctx context.Context, name string, width, height int) error {
	perPage, err := s.pdfImages(ctx, name)
	if err != nil {
		return err
	}

	var count int
	for page, pageImages := range perPage {
		for _, image := range pageImages {
			if image.Width != width || image.Height != height {
				return fmt.Errorf("expected every image to be %dx%d pixels, but image %s of page %d is %dx%d", width, height, image.Filename, page+1, image.Width, image.Height)
			}
			count++
		}
	}

	if count == 0 {
		return errors.New("expected images, but the PDF has none")
	}

	return nil
}

func (s *scenario) thePdfShouldReuseImageXObjects(ctx context.Context, name string, images, pages int) error {
	perPage, err := s.pdfImages(ctx, name)
	if err != nil {
		return err
	}

	return checkImageXObjectReuse(perPage, images, pages)
}

// checkImageXObjectReuse checks every page shows images placements, all of the
// same images XObjects.
func checkImageXObjectReuse(perPage [][]models.ImageMeta, images, pages int) error {
	if len(perPage) != pages {
		return fmt.Errorf("expected %d page(s), but actual is %d", pages, len(perPage))
	}

	objects := make(map[int]struct{})
	for i, pageImages := range perPage {
		if len(pageImages) != images {
			return fmt.Errorf("expected %d image appearance(s) on page %d, but actual is %d", images, i+1, len(pageImages))
		}

		for _, img := range pageImages {
			if img.ObjectNum == 0 {
				return fmt.Errorf("an image of page %d is a direct object, which cannot be shared", i+1)
			}
			objects[img.ObjectNum] = struct{}{}
		}
	}

	if len(objects) != images {
		return fmt.Errorf("expected %d unique image XObject(s) shared across %d page(s), but actual is %d", images, pages, len(objects))
	}

	return nil
}

func (s *scenario) thePdfShouldBeSetToLandscapeOrientation(ctx context.Context, name, kind string) error {
	return s.withNamedPdf(ctx, name, func(r *litho.Reader) error {
		page, err := r.Page(ctx, 1)
		if err != nil {
			return fmt.Errorf("read the first page: %w", err)
		}

		if kind == "should NOT" && page.Height < page.Width {
			return fmt.Errorf("expected height %g to be greater than width %g", page.Height, page.Width)
		}

		if kind == "should" && page.Width < page.Height {
			return fmt.Errorf("expected width %g to be greater than height %g", page.Width, page.Height)
		}

		return nil
	})
}

func (s *scenario) thePdfShouldBeTagged(ctx context.Context, name, kind string) error {
	return s.withNamedPdf(ctx, name, func(r *litho.Reader) error {
		tagged, err := r.IsTagged(ctx)
		if err != nil {
			return fmt.Errorf("read tagging: %w", err)
		}

		if want := kind != "should NOT"; tagged != want {
			return fmt.Errorf("expected tagged PDF to be %t, but actual is %t", want, tagged)
		}

		return nil
	})
}

func (s *scenario) thePdfShouldHaveADocumentOutline(ctx context.Context, name, kind string) error {
	return s.withNamedPdf(ctx, name, func(r *litho.Reader) error {
		bookmarks, err := r.Bookmarks(ctx)
		if err != nil {
			return fmt.Errorf("read bookmarks: %w", err)
		}

		hasOutline := len(bookmarks) > 0
		if want := kind != "should NOT"; hasOutline != want {
			return fmt.Errorf("expected a document outline to be %t, but actual is %t", want, hasOutline)
		}

		return nil
	})
}

// pdfPageText extracts the text of a single page of the named PDF. Some
// fixtures carry their only text in annotation appearances (e.g., page_1.pdf),
// so the extraction includes it. A stamp is an artifact, as the header and
// footer of a converted document are, so artifacts are left out unless the
// step asks for them.
func (s *scenario) pdfPageText(ctx context.Context, name string, page int, artifacts bool) (string, error) {
	var text string

	err := s.withNamedPdf(ctx, name, func(r *litho.Reader) error {
		var err error
		if artifacts {
			text, err = r.ExtractText(ctx, page, litho.WithAnnotationText(), litho.WithArtifacts())
		} else {
			text, err = r.ExtractText(ctx, page, litho.WithAnnotationText())
		}
		if err != nil {
			return fmt.Errorf("extract the text of page %d: %w", page, err)
		}

		return nil
	})

	return text, err
}

func (s *scenario) thePdfsShouldBeFlatten(ctx context.Context, _, should string) error {
	return s.withResponsePdfs(ctx, func(path string, r *litho.Reader) error {
		hasFields, err := r.HasFormFields(ctx)
		if err != nil {
			return fmt.Errorf("read the form fields of %q: %w", path, err)
		}

		if should == "should" && hasFields {
			return fmt.Errorf("PDF %q is not flatten", path)
		}

		if should == "should NOT" && !hasFields {
			return fmt.Errorf("PDF %q is flatten", path)
		}

		return nil
	})
}

func (s *scenario) thePdfsShouldAllowAction(ctx context.Context, _, should, action string) error {
	return s.withResponsePdfs(ctx, func(path string, r *litho.Reader) error {
		permissions := r.Permissions()

		var allowed bool
		switch action {
		case "printing":
			allowed = permissions.Print
		case "copying":
			allowed = permissions.ExtractText
		case "modifying":
			allowed = permissions.ModifyContent
		case "annotating":
			allowed = permissions.ModifyAnnotations
		default:
			return fmt.Errorf("unsupported permission action %q", action)
		}

		if want := should == "should"; allowed != want {
			return fmt.Errorf("expected %q to allow %s to be %t, but actual is %t", path, action, want, allowed)
		}

		return nil
	})
}

func (s *scenario) thePdfsShouldBeEncrypted(ctx context.Context, _, should string) error {
	paths, err := s.responsePdfPaths()
	if err != nil {
		return err
	}

	for _, path := range paths {
		var encrypted bool

		r, err := litho.OpenFile(ctx, path)
		switch {
		case errors.Is(err, litho.ErrInvalidPassword):
			encrypted = true
		case err != nil:
			return fmt.Errorf("open PDF %q: %w", path, err)
		default:
			encrypted = r.IsEncrypted()
			_ = r.Close()
		}

		if want := should == "should"; encrypted != want {
			return fmt.Errorf("expected %q to be encrypted to be %t, but actual is %t", path, want, encrypted)
		}
	}

	return nil
}

// embeddedFiles returns the files embedded in the PDF r reads.
func embeddedFiles(ctx context.Context, path string, r *litho.Reader) ([]models.EmbeddedFile, error) {
	files, err := r.EmbeddedFiles(ctx)
	if err != nil {
		return nil, fmt.Errorf("read the embedded files of %q: %w", path, err)
	}

	return files, nil
}

func (s *scenario) thePdfsShouldHaveEmbeddedFile(ctx context.Context, _, should, embed string) error {
	return s.withResponsePdfs(ctx, func(path string, r *litho.Reader) error {
		files, err := embeddedFiles(ctx, path, r)
		if err != nil {
			return err
		}

		found := false
		for _, f := range files {
			found = found || f.Name == embed
		}

		if want := should == "should"; found != want {
			return fmt.Errorf("expected %q to embed %q to be %t, but actual is %t", path, embed, want, found)
		}

		return nil
	})
}

func (s *scenario) thePdfsShouldHaveEmbeddedFileWithRelationship(ctx context.Context, _, embed, relationship string) error {
	return s.withResponsePdfs(ctx, func(path string, r *litho.Reader) error {
		files, err := embeddedFiles(ctx, path, r)
		if err != nil {
			return err
		}

		for _, f := range files {
			if f.Name != embed {
				continue
			}

			if f.Relationship != relationship {
				return fmt.Errorf("expected %q in %q to have relationship %q, but actual is %q", embed, path, relationship, f.Relationship)
			}

			return nil
		}

		return fmt.Errorf("%q does not embed %q", path, embed)
	})
}

func (s *scenario) thePdfsShouldDeclareFacturXConformanceLevel(ctx context.Context, _, conformanceLevel string) error {
	level := regexp.MustCompile(`fx:ConformanceLevel(?:>|=")\s*` + regexp.QuoteMeta(conformanceLevel) + `\s*(?:<|")`)

	return s.withResponsePdfs(ctx, func(path string, r *litho.Reader) error {
		openXMP, err := r.XMPMetadata(ctx)
		if err != nil || openXMP == nil {
			return fmt.Errorf("read the XMP of %q: %w", path, err)
		}

		rc, err := openXMP(ctx)
		if err != nil {
			return fmt.Errorf("open the XMP of %q: %w", path, err)
		}

		data, err := io.ReadAll(rc)
		_ = rc.Close()
		if err != nil {
			return fmt.Errorf("read the XMP of %q: %w", path, err)
		}

		xmp := string(data)

		if !strings.Contains(xmp, "urn:factur-x:pdfa:CrossIndustryDocument:invoice:1p0#") {
			return fmt.Errorf("missing Factur-X namespace in the XMP of %q", path)
		}

		if !strings.Contains(xmp, "pdfaExtension:schemas") {
			return fmt.Errorf("missing PDF/A extension schema in the XMP of %q", path)
		}

		if !level.MatchString(xmp) {
			return fmt.Errorf("missing fx:ConformanceLevel %q in the XMP of %q", conformanceLevel, path)
		}

		return nil
	})
}

func (s *scenario) thePdfShouldHaveMetadata(ctx context.Context, name, key, expected string) error {
	return s.withNamedPdf(ctx, name, func(r *litho.Reader) error {
		metadata, err := r.Metadata(ctx)
		if err != nil {
			return fmt.Errorf("read metadata: %w", err)
		}

		if metadata[key] != expected {
			return fmt.Errorf("expected metadata %q to be %q, but actual is %q (all: %v)", key, expected, metadata[key], metadata)
		}

		return nil
	})
}

// pageLayoutEntry matches the catalog's /PageLayout entry (ISO 32000-1, Table
// 28) and captures its name.
var pageLayoutEntry = regexp.MustCompile(`/PageLayout\s*/([A-Za-z]+)`)

// thePdfShouldHavePageLayout reads the /PageLayout of the named PDF from its
// raw bytes, which holds only while the catalog is not in a compressed object
// stream, as LibreOffice writes it. A PDF without the entry has no page
// layout, rather than the viewer's default.
func (s *scenario) thePdfShouldHavePageLayout(_ context.Context, name, should, layout string) error {
	path, err := s.pdfPath(name)
	if err != nil {
		return err
	}

	data, err := os.ReadFile(path) //nolint:gosec // path is built from test-controlled values.
	if err != nil {
		return fmt.Errorf("read PDF %q: %w", path, err)
	}

	// The last entry wins, as an incremental update supersedes the earlier
	// catalogs.
	var actual string
	for _, match := range pageLayoutEntry.FindAllSubmatch(data, -1) {
		actual = string(match[1])
	}

	if should == "should" && actual != layout {
		return fmt.Errorf("expected the page layout to be %q, but actual is %q", layout, actual)
	}

	if should == "should NOT" && actual == layout {
		return fmt.Errorf("expected the page layout NOT to be %q", layout)
	}

	return nil
}

// thePdfShouldHaveAnnotation checks whether a page of the named PDF has an
// annotation of the given /Subtype, such as "Text" or "Link".
func (s *scenario) thePdfShouldHaveAnnotation(ctx context.Context, name, should, subtype string, page int) error {
	return s.withNamedPdf(ctx, name, func(r *litho.Reader) error {
		annotations, err := r.ExtractAnnotations(ctx, page)
		if err != nil {
			return fmt.Errorf("extract the annotations of page %d: %w", page, err)
		}

		found := slices.ContainsFunc(annotations, func(a models.Annotation) bool { return a.Subtype == subtype })

		if should == "should" && !found {
			return fmt.Errorf("expected a %q annotation at page %d, but there is none", subtype, page)
		}

		if should == "should NOT" && found {
			return fmt.Errorf("expected no %q annotation at page %d", subtype, page)
		}

		return nil
	})
}

// thePdfLinksShouldLeadTo checks where the links of a page lead, whatever their
// order in the page: the page numbers, then the URIs, as want lists them.
func (s *scenario) thePdfLinksShouldLeadTo(ctx context.Context, name string, page int, want string) error {
	return s.withNamedPdf(ctx, name, func(r *litho.Reader) error {
		annotations, err := r.ExtractAnnotations(ctx, page)
		if err != nil {
			return fmt.Errorf("extract the annotations of page %d: %w", page, err)
		}

		var pages []int
		var uris []string
		for _, a := range annotations {
			switch {
			case a.Subtype != "Link":
			case a.DestPage > 0:
				pages = append(pages, a.DestPage)
			default:
				uris = append(uris, a.URI)
			}
		}

		slices.Sort(pages)
		slices.Sort(uris)

		targets := make([]string, 0, len(pages)+len(uris))
		for _, page := range pages {
			targets = append(targets, strconv.Itoa(page))
		}

		targets = append(targets, uris...)

		if actual := strings.Join(targets, ", "); actual != want {
			return fmt.Errorf("expected the links of page %d to lead to %q, but actual is %q", page, want, actual)
		}

		return nil
	})
}

// thePdfBookmarksShouldBe checks the bookmarks of the first level, each its
// title and its page number.
func (s *scenario) thePdfBookmarksShouldBe(ctx context.Context, name, want string) error {
	return s.withNamedPdf(ctx, name, func(r *litho.Reader) error {
		bookmarks, err := r.Bookmarks(ctx)
		if err != nil {
			return fmt.Errorf("read bookmarks: %w", err)
		}

		actual := make([]string, 0, len(bookmarks))
		for _, b := range bookmarks {
			actual = append(actual, fmt.Sprintf("%s %d", b.Title, b.PageNumber))
		}

		if got := strings.Join(actual, ", "); got != want {
			return fmt.Errorf("expected the bookmarks to be %q, but actual is %q", want, got)
		}

		return nil
	})
}

// thePdfTextShouldRunAt checks the direction text advances along on a page,
// in degrees counter-clockwise from the page's horizontal, as litho reads it
// from the glyphs, within a degree. text must be the characters of
// consecutive glyphs.
func (s *scenario) thePdfTextShouldRunAt(ctx context.Context, name, text string, page int, degrees float64) error {
	return s.withNamedPdf(ctx, name, func(r *litho.Reader) error {
		elements, err := r.ExtractTextElements(ctx, page)
		if err != nil {
			return fmt.Errorf("extract the text elements of page %d: %w", page, err)
		}

		first, ok := findText(elements, text)
		if !ok {
			return fmt.Errorf("no text %q at page %d", text, page)
		}

		actual := first.Angle * 180 / math.Pi
		// The difference, folded into (-180, 180].
		diff := math.Mod(actual-degrees+540, 360) - 180
		if math.Abs(diff) > 1 {
			return fmt.Errorf("expected %q to run at %g degrees, but actual is %g", text, degrees, actual)
		}

		return nil
	})
}

// thePdfTextShouldStartAt checks where text starts on a page: the baseline of
// its first glyph, in points from the left and top edges. text must be the
// characters of consecutive glyphs.
func (s *scenario) thePdfTextShouldStartAt(ctx context.Context, name, text string, number int, x, y float64) error {
	return s.withNamedPdf(ctx, name, func(r *litho.Reader) error {
		page, err := r.Page(ctx, number)
		if err != nil {
			return fmt.Errorf("read page %d: %w", number, err)
		}

		elements, err := r.ExtractTextElements(ctx, number)
		if err != nil {
			return fmt.Errorf("extract the text elements of page %d: %w", number, err)
		}

		first, ok := findText(elements, text)
		if !ok {
			return fmt.Errorf("no text %q at page %d", text, number)
		}

		// LibreOffice rounds the positions it lays text at.
		top := page.Height - first.Y
		if math.Abs(first.X-x) > 1 || math.Abs(top-y) > 1 {
			return fmt.Errorf("expected %q to start at %g,%g points at page %d, but actual is %.1f,%.1f", text, x, y, number, first.X, top)
		}

		return nil
	})
}

// findText returns the first of the consecutive elements whose characters are
// text.
func findText(elements []models.TextElement, text string) (models.TextElement, bool) {
	for i := range elements {
		var run strings.Builder
		for j := i; j < len(elements) && run.Len() < len(text); j++ {
			run.WriteString(elements[j].Text)
		}

		if run.String() == text {
			return elements[i], true
		}
	}

	return models.TextElement{}, false
}

func (s *scenario) thePdfShouldHaveFormField(ctx context.Context, name, field, expected string) error {
	return s.withNamedPdf(ctx, name, func(r *litho.Reader) error {
		values, err := r.FormData(ctx)
		if err != nil {
			return fmt.Errorf("read form data: %w", err)
		}

		actual, ok := values[field]
		if !ok {
			return fmt.Errorf("no form field %q (all: %v)", field, values)
		}

		if actual != expected {
			return fmt.Errorf("expected form field %q to be %q, but actual is %q", field, expected, actual)
		}

		return nil
	})
}

func (s *scenario) thePdfPageShouldBeRotatedBy(ctx context.Context, name string, page, angle int) error {
	return s.withNamedPdf(ctx, name, func(r *litho.Reader) error {
		p, err := r.Page(ctx, page)
		if err != nil {
			return fmt.Errorf("read page %d: %w", page, err)
		}

		if p.Rotate != angle {
			return fmt.Errorf("expected page %d to be rotated by %d, but actual is %d", page, angle, p.Rotate)
		}

		return nil
	})
}

func (s *scenario) thePdfsShouldBeSigned(ctx context.Context, _, should string) error {
	return s.withResponsePdfs(ctx, func(path string, r *litho.Reader) error {
		signatures, err := r.ExtractSignatures(ctx)
		if err != nil {
			return fmt.Errorf("read the signatures of %q: %w", path, err)
		}

		if want := should == "should"; (len(signatures) > 0) != want {
			return fmt.Errorf("expected %q to be signed to be %t, but it has %d signature(s)", path, want, len(signatures))
		}

		return nil
	})
}

func (s *scenario) thePdfShouldHaveSize(ctx context.Context, name, width, height string) error {
	return s.thePdfPageShouldHaveSize(ctx, name, 1, width, height)
}

func (s *scenario) thePdfPageShouldHaveSize(ctx context.Context, name string, number int, width, height string) error {
	w, err := strconv.ParseFloat(width, 64)
	if err != nil {
		return fmt.Errorf("parse width %q: %w", width, err)
	}

	h, err := strconv.ParseFloat(height, 64)
	if err != nil {
		return fmt.Errorf("parse height %q: %w", height, err)
	}

	return s.withNamedPdf(ctx, name, func(r *litho.Reader) error {
		page, err := r.Page(ctx, number)
		if err != nil {
			return fmt.Errorf("read page %d: %w", number, err)
		}

		// One point of tolerance absorbs the rounding of millimeter sizes.
		if abs(page.Width-w) > 1 || abs(page.Height-h) > 1 {
			return fmt.Errorf("expected page %d to be %gx%g points, but actual is %gx%g", number, w, h, page.Width, page.Height)
		}

		return nil
	})
}

func abs(f float64) float64 {
	if f < 0 {
		return -f
	}

	return f
}
