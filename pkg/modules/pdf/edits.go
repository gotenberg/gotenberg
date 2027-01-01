package pdf

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/gotenberg/litho/pkg/models"
	litho "github.com/gotenberg/litho/pkg/pdf"
	"github.com/gotenberg/litho/pkg/plugins"

	"github.com/gotenberg/gotenberg/v9/pkg/modules/api"
)

func (s *deleteStage) edit(_ context.Context, w *litho.Writer, env *runEnv) error {
	pages, skip, err := env.editedPages(s.Pages, s.skips())
	if err != nil || skip {
		return err
	}

	return w.DeletePages(pages...)
}

func (s *insertStage) edit(ctx context.Context, w *litho.Writer, env *runEnv) error {
	if s.At > env.pageCount {
		return fmt.Errorf("%w: \"at\" is %d, after the last page (%d)", litho.ErrInvalidPageNumber, s.At, env.pageCount)
	}

	source, err := env.openFile(ctx, s.Source)
	if err != nil {
		return err
	}

	var sourcePages []int
	if s.SourcePages != "" {
		count, err := source.PageCount(ctx)
		if err != nil {
			return fmt.Errorf("count the pages of %q: %w", s.Source, err)
		}

		sourcePages, err = optionPages("sourcePages", s.SourcePages, count)
		if err != nil {
			return err
		}
	}

	return w.InsertPages(s.At, source, sourcePages...)
}

func (s *rotateStage) edit(_ context.Context, w *litho.Writer, env *runEnv) error {
	pages, skip, err := env.editedPages(s.Pages, s.skips())
	if err != nil || skip {
		return err
	}

	return w.RotatePages(*s.Angle, pages...)
}

func (s *stampTextStage) edit(_ context.Context, w *litho.Writer, env *runEnv) error {
	pages, skip, err := env.editedPages(s.Pages, s.skips())
	if err != nil || skip {
		return err
	}

	position, err := parsePosition(s.Position)
	if err != nil {
		return err
	}

	stamp := litho.TextStamp{
		Text:     s.Text,
		X:        s.X,
		Y:        s.Y,
		Position: position,
		FontSize: derefOr(s.FontSize, 0),
		Opacity:  s.Opacity,
		Rotation: s.Rotation,
	}

	if s.Font != "" {
		stamp.Font = stampFonts[s.Font]
	}
	// A standard font draws Windows-1252 only: other text takes a font
	// installed in the image, matched to the standard font's family.
	stamp.Fonts = env.processor.textFonts

	if s.Color != "" {
		stamp.Color, err = parseColor(s.Color)
		if err != nil {
			return err
		}
	}

	return w.StampText(stamp, pages...)
}

func (s *stampImageStage) edit(_ context.Context, w *litho.Writer, env *runEnv) error {
	pages, skip, err := env.editedPages(s.Pages, s.skips())
	if err != nil || skip {
		return err
	}

	data, err := env.read(s.Image)
	if err != nil {
		return err
	}

	mimeType, err := imageMimeType(s.Image)
	if err != nil {
		return err
	}

	position, err := parsePosition(s.Position)
	if err != nil {
		return err
	}

	return w.StampImage(litho.ImageStamp{
		Data:     data,
		MimeType: mimeType,
		X:        s.X,
		Y:        s.Y,
		Position: position,
		Width:    s.Width,
		Height:   s.Height,
		Opacity:  s.Opacity,
		Rotation: s.Rotation,
	}, pages...)
}

func (s *stampPdfStage) edit(ctx context.Context, w *litho.Writer, env *runEnv) error {
	pages, skip, err := env.editedPages(s.Pages, s.skips())
	if err != nil || skip {
		return err
	}

	source, err := env.openFile(ctx, s.Source)
	if err != nil {
		return err
	}

	page := s.SourcePage
	if page == 0 {
		page = 1
	}

	position, err := parsePosition(s.Position)
	if err != nil {
		return err
	}

	return w.StampPDF(litho.PDFStamp{
		Source:   source,
		Page:     page,
		X:        s.X,
		Y:        s.Y,
		Position: position,
		Scale:    derefOr(s.Scale, 0),
		Opacity:  s.Opacity,
		Rotation: s.Rotation,
	}, pages...)
}

func (s *setMetadataStage) edit(_ context.Context, w *litho.Writer, env *runEnv) error {
	w.SetMetadata(models.Metadata{
		Title:        s.Title,
		Author:       s.Author,
		Subject:      s.Subject,
		Keywords:     s.Keywords,
		Creator:      s.Creator,
		Producer:     s.Producer,
		CreationDate: s.CreationDate,
		ModDate:      s.ModDate,
	})

	if s.Title != "" {
		env.title = &s.Title
	}

	return nil
}

func (*clearMetadataStage) edit(_ context.Context, w *litho.Writer, env *runEnv) error {
	// The rewrite this forces leaves the old entries nowhere in the file, as
	// an incremental update would.
	w.ClearMetadata()
	env.title = new(string)

	return nil
}

func (s *setBookmarksStage) edit(_ context.Context, w *litho.Writer, env *runEnv) error {
	// litho writes a bookmark to a page the document lacks as a dead one.
	err := validateBookmarkPages(s.Bookmarks, "bookmarks", env.pageCount)
	if err != nil {
		return err
	}

	w.SetBookmarks(s.Bookmarks)

	return nil
}

func (s *setFormStage) edit(_ context.Context, w *litho.Writer, env *runEnv) error {
	// litho draws each new value into its widgets; one outside Windows-1252
	// takes a font installed in the image.
	fonts := litho.WithFieldFonts(env.processor.textFonts)
	for _, name := range sortedKeys(s.Fields) {
		if selections, ok := s.selections[name]; ok {
			w.SetFormFieldValues(name, selections, fonts)
			continue
		}

		w.SetFormField(name, s.texts[name], fonts)
	}

	return nil
}

func (*flattenFormStage) edit(_ context.Context, w *litho.Writer, env *runEnv) error {
	// A value without a stored appearance is drawn into the page; one outside
	// Windows-1252 takes a font installed in the image.
	w.FlattenForm(litho.WithFlattenFonts(env.processor.textFonts))

	return nil
}

func (s *flattenTransparencyStage) edit(ctx context.Context, w *litho.Writer, env *runEnv) error {
	report, err := w.FlattenTransparency(ctx)
	if err != nil {
		return err
	}

	var reduced, skipped int
	for _, page := range report.Pages {
		reduced += page.ReducedImages
		skipped += page.SkippedImages
	}

	limit := raise("pdf-max-image-pixels", env.processor.configured.imagePixels)
	err = env.outcome.refusePictures(reduced+skipped, limit)
	if err != nil {
		return err
	}

	env.outcome.warn(ctx, env.logger, s.op(), env.filename, warningImageReduced, reduced, "images past "+limit+" drawn at the resolution of their page")
	env.outcome.warn(ctx, env.logger, s.op(), env.filename, warningPictureUnreadable, skipped, "damaged images left out of their page")

	return nil
}

func (s *convertColorsStage) edit(ctx context.Context, w *litho.Writer, _ *runEnv) error {
	var target litho.ColorTarget

	switch s.Target {
	case "cmyk":
		target = litho.CMYKColorTarget()
	case "rgb":
		target = litho.RGBColorTarget()
	case "gray":
		target = litho.GrayColorTarget()
	default:
		target = litho.OutputIntentColorTarget()
	}

	_, err := w.ConvertColors(ctx, target)

	return err
}

func (s *redactStage) edit(ctx context.Context, w *litho.Writer, env *runEnv) error {
	regions := make([]models.RedactRegion, len(s.Regions))
	for i, r := range s.Regions {
		regions[i] = models.RedactRegion{
			Page: r.Page,
			Rect: [4]float64{r.X, r.Y, r.X + r.Width, r.Y + r.Height},
		}
	}

	// A glyph of a font the document does not embed keeps its advance box
	// unless the redaction has the substitute render draws it with, whose
	// outline may reach past that box.
	var opts []litho.RedactOption
	if env.processor.renderFonts != nil {
		opts = append(opts, litho.WithRedactionGlyphOutlines(env.processor.renderFonts))
	}

	_, err := w.Redact(ctx, regions, opts...)

	return err
}

func (*autotagStage) edit(_ context.Context, w *litho.Writer, env *runEnv) error {
	env.tagging = w.AutoTag()

	return nil
}

func (s *attachStage) edit(_ context.Context, w *litho.Writer, env *runEnv) error {
	data, err := env.read(s.File)
	if err != nil {
		return err
	}

	// The name travels inside the PDF, and a viewer or extractor writes the
	// file under it, so it gets the rule of every name that leaves Gotenberg.
	name := s.Name
	if name == "" {
		name = s.File
	}
	name = api.PortableFilename(name)

	mimeType := s.MimeType
	if mimeType == "" {
		mimeType = mimeTypeOf(name)
	}

	env.attachments = append(env.attachments, attachmentChange{name: name, added: true})

	if s.Relationship == "" {
		w.AddAttachment(name, data, mimeType)

		return nil
	}

	w.AddAssociatedFile(models.AssociatedFile{
		Name:         name,
		Data:         data,
		MimeType:     mimeType,
		Relationship: s.Relationship,
	})

	return nil
}

// edit removes the named file. litho leaves a document without it untouched,
// which would answer the client's mistake with an unchanged PDF.
func (s *detachStage) edit(ctx context.Context, w *litho.Writer, env *runEnv) error {
	names, err := env.attachmentNames(ctx)
	if err != nil {
		return err
	}

	if !slices.Contains(names, s.Name) {
		return missingAttachmentError(s.Name, names)
	}

	env.attachments = append(env.attachments, attachmentChange{name: s.Name})
	w.RemoveAttachment(s.Name)

	return nil
}

func (*decryptStage) edit(_ context.Context, w *litho.Writer, _ *runEnv) error {
	w.RemoveEncryption()

	return nil
}

func (s *remediateStage) edit(ctx context.Context, w *litho.Writer, env *runEnv) error {
	var opts []litho.RemediateOption
	if env.processor.fonts != nil {
		opts = append(opts, env.processor.fonts)
	}

	if s.Language != "" {
		opts = append(opts, litho.WithLanguage(s.Language))
	}

	if s.Aggressive {
		opts = append(opts, litho.WithAggressiveFixes())
	}

	if s.FigureAltText != "" {
		opts = append(opts, litho.WithFigureAltText(s.FigureAltText))
	}

	// The stage was validated when parsed.
	target, pdfua, err := s.Profile.split()
	if err != nil {
		return err
	}

	// litho keeps the language the document states by itself, but its metadata
	// edit would replace the title.
	if strings.TrimSpace(s.Title) != "" {
		titled, err := env.hasTitle(ctx)
		if err != nil {
			return err
		}
		if !titled {
			w.SetMetadata(models.Metadata{Title: s.Title})
		}
	}

	// litho remediates a pair in one run, the PDF/UA engine and the PDF/A one
	// taking turns, and judges every round against both profiles.
	if target != "" && pdfua != "" {
		opts = append(opts, litho.WithPDFUA(pdfuaProfiles[pdfua]))
	}

	var report *models.RemediationReport

	switch {
	case pdfaProfiles[target] != "":
		report, err = w.RemediatePDFA(ctx, pdfaProfiles[target], opts...)
	case target == "":
		report, err = w.RemediatePDFUA(ctx, pdfuaProfiles[pdfua], opts...)
	case s.Xml == "":
		report, err = w.RepairFacturX(ctx, opts...)
	default:
		var xml []byte
		xml, err = env.read(s.Xml)
		if err != nil {
			return err
		}

		// litho picks the embedded file name and relationship the level
		// requires.
		report, err = w.RemediateFacturX(ctx, models.FacturXConfig{
			InvoiceXML:   xml,
			Level:        facturXLevels[s.Level],
			DocumentType: s.DocumentType,
		}, opts...)
	}

	if err != nil {
		return err
	}

	env.report = report
	env.reportProfiles = remediatedProfiles{target: target, pdfua: pdfua}

	return nil
}

func (s *signStage) edit(_ context.Context, w *litho.Writer, env *runEnv) error {
	certificate, err := env.read(s.Certificate)
	if err != nil {
		return err
	}

	var signer plugins.Signer
	if s.Key == "" {
		// A PEM certificate alone is not a PKCS #12 store: litho would report
		// a malformed one.
		if bytes.Contains(certificate, []byte("-----BEGIN")) {
			return &stageInputError{message: fmt.Sprintf(`"certificate" %q is a PEM file: "key" is required, the PEM private key that goes with it`, s.Certificate)}
		}

		signer, err = litho.ParseSignerPKCS12(certificate, s.CertificatePassword)
		if errors.Is(err, litho.ErrSignerPKCS12Password) {
			return &stageInputError{message: fmt.Sprintf(`the PKCS #12 certificate %q did not open: "certificatePassword" is missing or wrong`, s.Certificate), err: err}
		}
		if err != nil {
			return &stageInputError{message: fmt.Sprintf(`"certificate" %q is not a valid PKCS #12 file, such as a .p12 or a .pfx; for a PEM certificate, send its "key" too`, s.Certificate), err: err}
		}
	} else {
		var key []byte
		key, err = env.read(s.Key)
		if err == nil {
			signer, err = litho.ParseSignerPEM(certificate, key)
			if err != nil {
				return &stageInputError{message: fmt.Sprintf(`"certificate" %q and "key" %q are not a PEM certificate and its PEM private key: %s`, s.Certificate, s.Key, err), err: err}
			}
		}
	}

	if err != nil {
		return err
	}

	var opts []litho.SignOption
	if s.Reason != "" {
		opts = append(opts, litho.WithSignatureReason(s.Reason))
	}

	if s.Location != "" {
		opts = append(opts, litho.WithSignatureLocation(s.Location))
	}

	if s.ContactInfo != "" {
		opts = append(opts, litho.WithSignatureContactInfo(s.ContactInfo))
	}

	if s.Name != "" {
		opts = append(opts, litho.WithSignerName(s.Name))
	}

	if s.Pades {
		opts = append(opts, litho.WithPAdES())
	}

	if s.TimestampUrl != "" {
		opts = append(opts, litho.WithTimestampAuthority(s.TimestampUrl))
	}

	w.Sign(signer, opts...)

	return nil
}

func (s *timestampStage) edit(_ context.Context, w *litho.Writer, _ *runEnv) error {
	w.Timestamp(s.TimestampUrl)

	return nil
}

func (s *optimizeStage) writeOptions() ([]litho.WriteOption, error) {
	return s.compaction(true), nil
}

// compaction returns the write options of the passes the stage selects. litho
// compacts on a full rewrite only: on a document no other stage rewrites, it
// appends an update or copies the source byte for byte, and the stage would
// change nothing. packObjectStreams false leaves object streams out whatever
// the stage asks.
func (s *optimizeStage) compaction(packObjectStreams bool) []litho.WriteOption {
	opts := []litho.WriteOption{litho.WithFullRewrite()}

	if packObjectStreams && boolOr(s.ObjectStreams, true) {
		opts = append(opts, litho.WithObjectStreams())
	}

	if boolOr(s.Dedup, true) {
		opts = append(opts, litho.WithDedup())
	}

	if boolOr(s.RecompressImages, true) {
		opts = append(opts, litho.WithImageRecompression())
	}

	if boolOr(s.CompressStreams, true) {
		opts = append(opts, litho.WithStreamCompression())
	}

	if boolOr(s.SubsetFonts, true) {
		opts = append(opts, litho.WithFontSubsetting())
	}

	if s.ImageQuality != nil {
		opts = append(opts, litho.WithImageQuality(*s.ImageQuality))
	}

	if s.MaxImageDpi != nil {
		opts = append(opts, litho.WithMaxImageDPI(float64(*s.MaxImageDpi)))
	}

	return opts
}

// guardedWriteOptions returns the write options of the stage on the document
// r reads, and refuses a rewrite that would silently lose what the document
// carries. encryptionHandled tells that the stages remove the encryption on
// purpose, with decrypt, or apply one of their own, with encrypt.
func (s *optimizeStage) guardedWriteOptions(ctx context.Context, r *litho.Reader, encryptionHandled bool) ([]litho.WriteOption, error) {
	// A rewrite writes the document decrypted.
	if r.IsEncrypted() && !encryptionHandled {
		return nil, &stageInputError{message: `the PDF is encrypted, and optimizing would write it decrypted: on /forms/pdf/pipe, add a "decrypt" stage before "optimize" to remove the encryption, or an "encrypt" stage to keep one`}
	}

	// ISO 19005-1, 6.1.4 forbids the cross-reference stream that object
	// streams need: a PDF/A-1 document keeps its claim with the other passes.
	// A declaration litho cannot read counts as none, as a document without
	// XMP does.
	part, err := r.DeclaredPDFAPart(ctx)
	if err != nil {
		part = 0
	}

	return s.compaction(part != 1), nil
}

func (s *encryptStage) writeOptions() ([]litho.WriteOption, error) {
	permissions := int32(-1)

	if s.Permissions != nil {
		permissions = models.Permissions{
			Print:             boolOr(s.Permissions.Print, true),
			PrintHighQuality:  boolOr(s.Permissions.PrintHighQuality, true),
			ModifyContent:     boolOr(s.Permissions.ModifyContent, true),
			ExtractText:       boolOr(s.Permissions.ExtractText, true),
			ModifyAnnotations: boolOr(s.Permissions.ModifyAnnotations, true),
			FillForms:         boolOr(s.Permissions.FillForms, true),
			Assemble:          boolOr(s.Permissions.Assemble, true),
		}.Mask()
	}

	return []litho.WriteOption{litho.WithEncryption(models.EncryptConfig{
		UserPassword:  s.UserPassword,
		OwnerPassword: s.OwnerPassword,
		Algorithm:     encryptAlgorithms[s.Algorithm],
		Permissions:   permissions,
	})}, nil
}

// missingAttachmentError reports that the document embeds no file named name,
// and lists the names it does embed.
func missingAttachmentError(name string, names []string) error {
	if len(names) == 0 {
		return &stageInputError{message: fmt.Sprintf("no attachment named %q; the PDF has none", name)}
	}

	return &stageInputError{message: fmt.Sprintf("no attachment named %q; the PDF's attachments are: %s", name, strings.Join(names, ", "))}
}

// Interface guards.
var (
	_ editor        = (*deleteStage)(nil)
	_ editor        = (*insertStage)(nil)
	_ editor        = (*rotateStage)(nil)
	_ editor        = (*stampTextStage)(nil)
	_ editor        = (*stampImageStage)(nil)
	_ editor        = (*stampPdfStage)(nil)
	_ editor        = (*setMetadataStage)(nil)
	_ editor        = (*clearMetadataStage)(nil)
	_ editor        = (*setBookmarksStage)(nil)
	_ editor        = (*setFormStage)(nil)
	_ editor        = (*flattenFormStage)(nil)
	_ editor        = (*flattenTransparencyStage)(nil)
	_ editor        = (*convertColorsStage)(nil)
	_ editor        = (*redactStage)(nil)
	_ editor        = (*autotagStage)(nil)
	_ editor        = (*attachStage)(nil)
	_ editor        = (*detachStage)(nil)
	_ editor        = (*decryptStage)(nil)
	_ editor        = (*remediateStage)(nil)
	_ editor        = (*signStage)(nil)
	_ editor        = (*timestampStage)(nil)
	_ writeOptioner = (*optimizeStage)(nil)
	_ writeOptioner = (*encryptStage)(nil)
)
