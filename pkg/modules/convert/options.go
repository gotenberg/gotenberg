package convert

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/gotenberg/litho/pkg/models"
	litho "github.com/gotenberg/litho/pkg/pdf"

	"github.com/gotenberg/gotenberg/v9/pkg/modules/api"
)

const (
	pointsPerInch = 72

	// The range litho takes for the scale of a page, Chromium's too.
	minScale = 0.1
	maxScale = 2.0

	// The range of a side of a page. A PDF takes 3 to 14400 points
	// (ISO 32000-1, Annex C.2); 3.6 make a round number of inches.
	minSide = 3.6 / pointsPerInch
	maxSide = 14400.0 / pointsPerInch

	// maxFirstPageNumber is the largest number litho gives a first page.
	maxFirstPageNumber = 1 << 30

	// maxCSVSeparators is the most separators litho takes.
	maxCSVSeparators = 8

	// maxEmulatedMediaFeatures bounds the media features of a request, as the
	// Chromium routes do. CSS defines about 40.
	maxEmulatedMediaFeatures = 64
)

// commonOptions are the options every route takes.
type commonOptions struct {
	paperWidth, paperHeight float64
	landscape               bool
	pages                   string
	singlePage              bool
	bookmarks               bool
	language                string
	failOnMissingFonts      bool
	failOnLimitReached      bool
}

// bind binds the form fields of the options.
func (o *commonOptions) bind(form *api.FormData) {
	o.bookmarks = true

	// A paper size sets the width and height, which paperWidth and paperHeight
	// then override one at a time.
	form.PaperSize("paperSize", &o.paperWidth, &o.paperHeight)
	bindSide(form, "paperWidth", &o.paperWidth)
	bindSide(form, "paperHeight", &o.paperHeight)

	form.
		Bool("landscape", &o.landscape).
		String("pages", &o.pages).
		Bool("singlePage", &o.singlePage).
		Bool("bookmarks", &o.bookmarks).
		Custom("language", func(value string) error {
			if value != "" && !languagePattern.MatchString(value) {
				return errors.New("want a BCP 47 language tag, such as en or pt-BR")
			}
			o.language = value

			return nil
		}).
		Bool("failOnMissingFonts", &o.failOnMissingFonts).
		Bool("failOnLimitReached", &o.failOnLimitReached)
}

// validate checks the options that depend on each other.
func (o *commonOptions) validate() error {
	if (o.paperWidth == 0) != (o.paperHeight == 0) {
		return badRequest("Invalid form data: set 'paperSize', or both 'paperWidth' and 'paperHeight'")
	}

	return nil
}

// hasPaper reports whether the client asked for a paper.
func (o *commonOptions) hasPaper() bool {
	return o.paperWidth > 0
}

// paper returns the paper the client asked for.
func (o *commonOptions) paper() models.Paper {
	return models.Paper{Width: o.paperWidth * pointsPerInch, Height: o.paperHeight * pointsPerInch}
}

// letterRegions lists the regions whose locales print on Letter in LibreOffice.
// The other ones print on A4.
var letterRegions = []string{
	"BZ", "CA", "CL", "CO", "CR", "GT", "MX", "NI", "PA", "PH", "PR", "SV", "US", "VE",
}

// localePaper returns the paper of a document that names none, under a BCP 47
// locale, or none. The same document comes out the same size on the LibreOffice
// route.
func localePaper(locale string) models.Paper {
	_, region, _ := strings.Cut(locale, "-")
	if i := strings.LastIndexByte(region, '-'); i >= 0 {
		region = region[i+1:]
	}

	if slices.Contains(letterRegions, strings.ToUpper(region)) {
		return models.PaperLetter
	}

	return models.PaperA4
}

// options returns the litho options of o but its paper and its single page,
// which each source takes in its own way.
func (o *commonOptions) options() []litho.ConvertOption {
	opts := []litho.ConvertOption{
		litho.WithPageRanges(pageRanges(o.pages)),
		litho.WithOutline(o.bookmarks),
		litho.WithDefaultLanguage(o.language),
		// The fields that show today's date show it, as when the document is
		// printed from its application.
		litho.WithDate(time.Now()),
	}
	if o.landscape {
		opts = append(opts, litho.WithOrientation(models.OrientationLandscape))
	}
	if o.failOnLimitReached {
		opts = append(opts, litho.WithStrictLimits())
	}

	return opts
}

// margins are page margins in inches.
type margins struct {
	top, right, bottom, left float64
}

// bind binds the form fields of the margins.
func (m *margins) bind(form *api.FormData) {
	bindLength(form, "marginTop", &m.top)
	bindLength(form, "marginRight", &m.right)
	bindLength(form, "marginBottom", &m.bottom)
	bindLength(form, "marginLeft", &m.left)
}

// sentMargins are the margins, in inches, that replace the ones of a document
// with pages of its own: nil for a side the client left out.
type sentMargins struct {
	top, right, bottom, left *float64
}

// bind binds the form fields of the margins, whose values m holds.
func (s *sentMargins) bind(form *api.FormData, m *margins) {
	for _, side := range []struct {
		field string
		value *float64
		sent  **float64
	}{
		{"marginTop", &m.top, &s.top},
		{"marginRight", &m.right, &s.right},
		{"marginBottom", &m.bottom, &s.bottom},
		{"marginLeft", &m.left, &s.left},
	} {
		form.Custom(side.field, func(value string) error {
			if value != "" {
				*side.sent = side.value
			}

			return nil
		})
	}
}

// margins returns the margins, 0 for a side the client left out.
func (s *sentMargins) margins() margins {
	inches := func(side *float64) float64 {
		if side == nil {
			return 0
		}

		return *side
	}

	return margins{top: inches(s.top), right: inches(s.right), bottom: inches(s.bottom), left: inches(s.left)}
}

// tooLarge tells which form fields to lower when the margins the client sent
// leave no room on a page of a document.
func (s *sentMargins) tooLarge(filename string) string {
	var names []string
	for _, side := range []struct {
		field string
		sent  *float64
	}{
		{"marginTop", s.top}, {"marginRight", s.right}, {"marginBottom", s.bottom}, {"marginLeft", s.left},
	} {
		if side.sent != nil {
			names = append(names, "'"+side.field+"'")
		}
	}

	fields := strings.Join(names, "") + " form field"
	if last := len(names) - 1; last > 0 {
		fields = strings.Join(names[:last], ", ") + " and " + names[last] + " form fields"
	}

	return fmt.Sprintf("The margins leave no room for the content on a page of the document '%s'. Lower the %s.", filename, fields)
}

// options returns the litho options of the sides the client sent.
func (s *sentMargins) options() []litho.MarginOption {
	var opts []litho.MarginOption
	for _, side := range []struct {
		sent   *float64
		option func(points float64) litho.MarginOption
	}{
		{s.top, litho.WithMarginTop},
		{s.right, litho.WithMarginRight},
		{s.bottom, litho.WithMarginBottom},
		{s.left, litho.WithMarginLeft},
	} {
		if side.sent != nil {
			opts = append(opts, side.option(*side.sent*pointsPerInch))
		}
	}

	return opts
}

// validate checks that the margins leave room on the paper of o, or on the
// one of a source that names none.
func (m *margins) validate(o *commonOptions, defaultPaper models.Paper) error {
	width, height := o.paperWidth, o.paperHeight
	if !o.hasPaper() {
		width, height = defaultPaper.Width/pointsPerInch, defaultPaper.Height/pointsPerInch
	}
	if o.landscape {
		width, height = max(width, height), min(width, height)
	}

	for _, side := range []struct {
		fields       string
		sum, against float64
		name         string
	}{
		{"'marginLeft' and 'marginRight'", m.left + m.right, width, "wide"},
		{"'marginTop' and 'marginBottom'", m.top + m.bottom, height, "high"},
	} {
		if side.sum >= side.against {
			return badRequest(fmt.Sprintf("Invalid form data: form fields %s make %.4g inches, and leave no room on a page %.4g inches %s", side.fields, side.sum, side.against, side.name))
		}
	}

	return nil
}

// option returns the litho option of the margins.
func (m *margins) option() litho.MarginOption {
	return litho.WithMargins(m.top*pointsPerInch, m.right*pointsPerInch, m.bottom*pointsPerInch, m.left*pointsPerInch)
}

// defaultMargins are the margins of a page that states none, Chromium's.
var defaultMargins = margins{top: 0.39, right: 0.39, bottom: 0.39, left: 0.39}

// documentOptions are the options of the /forms/convert route.
type documentOptions struct {
	commonOptions

	// margins are the ones of a document that states none: a .txt file, an
	// email or a book. sentMargins are the ones of the others.
	margins     margins
	sentMargins sentMargins

	// base holds the litho options of every conversion of the request.
	base []litho.ConvertOption

	// filename is the name the client gave the document, which the fields
	// that show the name of their document take.
	filename string

	// pageOrientation keeps the orientation of every page on a named paper.
	pageOrientation bool

	password             string
	locale               string
	exportFormFields     bool
	showTrackedChanges   bool
	updateIndexes        bool
	skipEmptyPages       bool
	fitToPagesWide       int
	fitToPagesTall       int
	sheets               []string
	sheetNumbers         []int
	recalculate          bool
	exportHiddenSheets   bool
	exportHiddenSlides   bool
	exportNotesPages     bool
	exportOnlyNotesPages bool
	exportNotes          bool
	exportNotesInMargin  bool
	slidesPerPage        int
	csvSeparators        []rune
	csvDetectTypes       bool
	repeatRows           int
	emailAttachments     models.EmailAttachments

	// printGridlines and printHeadings are nil for what each sheet asks.
	printGridlines, printHeadings *bool
}

// kindFields lists the form fields that only some documents take, with the
// files they apply to, for the message.
var kindFields = []struct {
	field string
	kinds kinds
	files string
}{
	{"singlePage", word | sheet | csv | email, "spreadsheets, text documents and emails, but not to .txt files"},
	{"marginTop", word | sheet | csv | text | email | book, "text documents, spreadsheets, emails and books"},
	{"marginRight", word | sheet | csv | text | email | book, "text documents, spreadsheets, emails and books"},
	{"marginBottom", word | sheet | csv | text | email | book, "text documents, spreadsheets, emails and books"},
	{"marginLeft", word | sheet | csv | text | email | book, "text documents, spreadsheets, emails and books"},
	{"fitToPagesWide", sheet | csv, "spreadsheets"},
	{"fitToPagesTall", sheet | csv, "spreadsheets"},
	{"repeatRows", sheet | csv, "spreadsheets"},
	{"printGridlines", sheet | csv, "spreadsheets"},
	{"printHeadings", sheet | csv, "spreadsheets"},
	{"password", office, "Office and OpenDocument files"},
	{"locale", office | csv | text | email, "Office, OpenDocument, .rtf, .csv, .tsv, .txt, .eml and .msg files"},
	{"exportFormFields", office, "Office and OpenDocument files"},
	{"exportNotes", office, "Office and OpenDocument files"},
	{"exportNotesInMargin", word, "text documents, such as .docx and .odt files"},
	{"showTrackedChanges", word, "text documents, such as .docx and .odt files"},
	{"updateIndexes", word, "text documents, such as .docx and .odt files"},
	{"skipEmptyPages", word, "text documents, such as .docx and .odt files"},
	{"sheets", sheet, "workbooks, such as .xlsx and .ods files"},
	{"exportHiddenSheets", sheet, "workbooks, such as .xlsx and .ods files"},
	{"recalculate", sheet, "workbooks, such as .xlsx and .ods files"},
	{"exportHiddenSlides", slides, "presentations, such as .pptx and .odp files"},
	{"exportNotesPages", slides, "presentations, such as .pptx and .odp files"},
	{"exportOnlyNotesPages", slides, "presentations, such as .pptx and .odp files"},
	{"slidesPerPage", slides, "presentations, such as .pptx and .odp files"},
	{"csvSeparators", csv, ".csv and .tsv files"},
	{"csvDetectTypes", csv, ".csv and .tsv files"},
	{"emailAttachments", email, ".eml and .msg files"},
}

// languagePattern matches a well-formed BCP 47 language tag.
var languagePattern = regexp.MustCompile(`^[A-Za-z]{2,8}(-[A-Za-z0-9]{1,8})*$`)

// localePattern matches the BCP 47 language tags of a language and a region,
// such as en-AU or zh-Hans-CN. litho tells the ones it knows.
var localePattern = regexp.MustCompile(`^[A-Za-z]{2,3}(-[A-Za-z]{4})?(-(?:[A-Za-z]{2}|[0-9]{3}))?$`)

// bind binds the form fields of the options.
func (o *documentOptions) bind(form *api.FormData) {
	o.margins = defaultMargins
	o.exportFormFields = true
	o.updateIndexes = true
	o.csvDetectTypes = true

	o.commonOptions.bind(form)
	o.bindPageOrientation(form)
	o.margins.bind(form)
	o.sentMargins.bind(form, &o.margins)

	form.
		Int("fitToPagesWide", &o.fitToPagesWide, api.Min(1), api.Max(math.MaxInt16)).
		Int("fitToPagesTall", &o.fitToPagesTall, api.Min(1), api.Max(math.MaxInt16)).
		String("password", &o.password).
		Custom("locale", func(value string) error {
			if value != "" && !localePattern.MatchString(value) {
				return errors.New("want a BCP 47 language tag, such as en-AU or de-DE")
			}
			o.locale = value

			return nil
		}).
		Bool("exportFormFields", &o.exportFormFields).
		Bool("showTrackedChanges", &o.showTrackedChanges).
		Bool("updateIndexes", &o.updateIndexes).
		Bool("skipEmptyPages", &o.skipEmptyPages)
	form.
		Custom("sheets", func(value string) error {
			names, numbers, err := parseSheets(value)
			o.sheets, o.sheetNumbers = names, numbers

			return err
		}).
		Int("repeatRows", &o.repeatRows, api.Min(1)).
		Bool("recalculate", &o.recalculate).
		Bool("exportHiddenSheets", &o.exportHiddenSheets).
		Bool("exportHiddenSlides", &o.exportHiddenSlides).
		Bool("exportNotesPages", &o.exportNotesPages).
		Bool("exportOnlyNotesPages", &o.exportOnlyNotesPages).
		Bool("exportNotes", &o.exportNotes).
		Bool("exportNotesInMargin", &o.exportNotesInMargin).
		Int("slidesPerPage", &o.slidesPerPage).
		Custom("slidesPerPage", func(value string) error {
			if value != "" && !slices.Contains(handouts, o.slidesPerPage) {
				return errors.New("want 1, 2, 3, 4, 6 or 9")
			}

			return nil
		}).
		Bool("csvDetectTypes", &o.csvDetectTypes).
		Custom("csvSeparators", func(value string) error {
			separators, err := parseCSVSeparators(value)
			if err != nil {
				return err
			}
			o.csvSeparators = separators

			return nil
		}).
		Custom("emailAttachments", func(value string) error {
			switch value {
			case "", "embedded":
				o.emailAttachments = models.EmailAttachmentsEmbedded
			case "listed":
				o.emailAttachments = models.EmailAttachmentsListed
			case "merged":
				o.emailAttachments = models.EmailAttachmentsMerged
			default:
				return errors.New("want embedded, listed or merged")
			}

			return nil
		})

	bindSwitch(form, "printGridlines", &o.printGridlines)
	bindSwitch(form, "printHeadings", &o.printHeadings)
}

// bindPageOrientation reads whether every page keeps its orientation: on a
// named paper, unless the client asks for one. paperWidth and paperHeight make
// the exact page.
func (o *documentOptions) bindPageOrientation(form *api.FormData) {
	sent := func(field string, does func()) {
		form.Custom(field, func(value string) error {
			if value != "" {
				does()
			}

			return nil
		})
	}

	sent("paperSize", func() { o.pageOrientation = true })
	for _, field := range []string{"paperWidth", "paperHeight", "landscape"} {
		sent(field, func() { o.pageOrientation = false })
	}
}

// handouts are the numbers of slides a handout page takes.
var handouts = []int{1, 2, 3, 4, 6, 9}

// bindSwitch binds a form field whose absence leaves the choice to the
// document: target stays nil.
func bindSwitch(form *api.FormData, field string, target **bool) {
	var on bool
	form.
		Bool(field, &on).
		Custom(field, func(value string) error {
			if value != "" {
				*target = &on
			}

			return nil
		})
}

// parseSheets reads the sheets of a workbook to convert: their names, or their
// numbers in the order of the workbook.
func parseSheets(value string) (names []string, numbers []int, err error) {
	if value == "" {
		return nil, nil, nil
	}

	if json.Unmarshal([]byte(value), &names) == nil {
		return names, nil, nil
	}

	if json.Unmarshal([]byte(value), &numbers) != nil || slices.ContainsFunc(numbers, func(n int) bool { return n < 1 }) {
		return nil, nil, errors.New(`want a JSON array of sheet names, such as ["Budget","2026"], or of sheet numbers from 1, such as [1,3]`)
	}

	return nil, numbers, nil
}

// parseCSVSeparators reads the characters that separate the fields of a CSV
// file. \t stands for a tab, which a form does not send well.
func parseCSVSeparators(value string) ([]rune, error) {
	separators := []rune(strings.ReplaceAll(value, `\t`, "\t"))
	if len(separators) > maxCSVSeparators {
		return nil, fmt.Errorf("want at most %d characters", maxCSVSeparators)
	}

	for _, r := range separators {
		if r == '"' || r == '\n' || r == '\r' || r == utf8.RuneError {
			return nil, errors.New(`want characters such as ; or \t, not a double quote nor a line break`)
		}
	}

	return separators, nil
}

// validateFor checks the options against the kinds of documents to convert.
// sent returns the value of a form field.
func (o *documentOptions) validateFor(all kinds, sent func(field string) string) error {
	err := o.validate()
	if err != nil {
		return err
	}

	for _, f := range kindFields {
		if sent(f.field) != "" && f.kinds&all == 0 {
			return badRequest(fmt.Sprintf("Invalid form data: form field '%s' applies to %s, and the request has none", f.field, f.files))
		}
	}

	if o.singlePage && all&(word|email) != 0 && o.pages != "" {
		return badRequest("Invalid form data: 'singlePage' makes one page of a text document or an email: remove 'pages'")
	}

	if o.singlePage && all&(sheet|csv) != 0 && (o.hasPaper() || o.landscape) {
		return badRequest("Invalid form data: 'singlePage' gives the page the size of its sheet: remove 'paperSize', 'paperWidth', 'paperHeight' and 'landscape'")
	}

	if o.singlePage && o.fitsPages() {
		return badRequest("Invalid form data: 'singlePage' gives the page the size of its sheet: remove 'fitToPagesWide' and 'fitToPagesTall'")
	}

	if o.singlePage && o.repeatRows > 0 {
		return badRequest("Invalid form data: 'singlePage' makes one page of a sheet, which repeats no row: remove 'repeatRows'")
	}

	if o.exportNotes && o.exportNotesInMargin {
		return badRequest("Invalid form data: set 'exportNotes' or 'exportNotesInMargin', not both")
	}

	if o.slidesPerPage > 0 && (o.exportNotesPages || o.exportOnlyNotesPages) {
		return badRequest("Invalid form data: 'slidesPerPage' makes handouts, which hold no notes page: remove 'exportNotesPages' and 'exportOnlyNotesPages'")
	}

	if all&(text|email|book) != 0 {
		err = o.margins.validate(&o.commonOptions, localePaper(o.locale))
		if err != nil {
			return err
		}
	}

	// Without a paper, only the document tells the size of its pages.
	if o.hasPaper() {
		sent := o.sentMargins.margins()

		err = sent.validate(&o.commonOptions, o.paper())
		if err != nil && o.pageOrientation {
			// They may fit a landscape page.
			turned := o.commonOptions
			turned.landscape = true
			if sent.validate(&turned, o.paper()) == nil {
				return nil
			}
		}

		return err
	}

	return nil
}

// fitsPages reports whether the client asked to fit the sheets to pages.
func (o *documentOptions) fitsPages() bool {
	return o.fitToPagesWide > 0 || o.fitToPagesTall > 0
}

// common returns the options every document takes.
func (o *documentOptions) common() []litho.ConvertOption {
	opts := append(o.options(), o.base...)
	opts = append(opts, litho.WithDefaultPaper(localePaper(o.locale)), litho.WithSourceFileName(o.filename))
	if o.hasPaper() {
		opts = append(opts, litho.WithPaper(o.paper()))
	}
	if o.pageOrientation {
		opts = append(opts, litho.WithOrientation(models.OrientationPerPage))
	}

	return opts
}

// office returns the options every Office and OpenDocument file takes.
func (o *documentOptions) office() []litho.OfficeOption {
	opts := widen(o.common(), func(opt litho.ConvertOption) litho.OfficeOption { return opt })
	opts = append(opts, litho.WithOfficePassword(o.password), litho.WithFormFields(o.exportFormFields))
	if o.locale != "" {
		opts = append(opts, litho.WithLocale(models.Locale(o.locale)))
	}
	if o.exportNotes {
		opts = append(opts, litho.WithComments(models.CommentsAnnotations))
	}

	return opts
}

func (o *documentOptions) word() []litho.WordProcessingOption {
	opts := widen(o.office(), func(opt litho.OfficeOption) litho.WordProcessingOption { return opt })
	opts = append(opts, litho.WithUpdatedIndexes(o.updateIndexes), litho.WithSinglePage(o.singlePage))
	if o.exportNotesInMargin {
		opts = append(opts, litho.WithComments(models.CommentsMargin))
	}
	if o.showTrackedChanges {
		opts = append(opts, litho.WithTrackedChanges(models.TrackedChangesMarked))
	}
	if o.skipEmptyPages {
		opts = append(opts, litho.WithBlankPages(false))
	}

	return append(opts, widen(o.sentMargins.options(), func(opt litho.MarginOption) litho.WordProcessingOption { return opt })...)
}

// sheet returns the options every spreadsheet takes, a .csv file too.
func (o *documentOptions) sheet() []litho.SheetOption {
	opts := widen(o.sentMargins.options(), func(opt litho.MarginOption) litho.SheetOption { return opt })
	opts = append(opts, litho.WithOnePagePerSheet(o.singlePage))
	if o.fitsPages() {
		opts = append(opts, litho.WithFitToPages(o.fitToPagesWide, o.fitToPagesTall))
	}
	if o.repeatRows > 0 {
		opts = append(opts, litho.WithRepeatedRows(o.repeatRows))
	}
	if o.printGridlines != nil {
		opts = append(opts, litho.WithGridLines(*o.printGridlines))
	}
	if o.printHeadings != nil {
		opts = append(opts, litho.WithRowAndColumnHeadings(*o.printHeadings))
	}

	return opts
}

func (o *documentOptions) spreadsheet() []litho.SpreadsheetOption {
	opts := widen(o.office(), func(opt litho.OfficeOption) litho.SpreadsheetOption { return opt })
	opts = append(opts, litho.WithHiddenSheets(o.exportHiddenSheets))
	opts = append(opts, widen(o.sheet(), func(opt litho.SheetOption) litho.SpreadsheetOption { return opt })...)
	if len(o.sheets) > 0 {
		opts = append(opts, litho.WithSheets(o.sheets...))
	}
	if len(o.sheetNumbers) > 0 {
		opts = append(opts, litho.WithSheetNumbers(o.sheetNumbers...))
	}
	if o.recalculate {
		opts = append(opts, litho.WithFormulaRecalculation(models.RecalculateAlways))
	}

	return opts
}

func (o *documentOptions) presentation() []litho.PresentationOption {
	opts := widen(o.office(), func(opt litho.OfficeOption) litho.PresentationOption { return opt })
	opts = append(opts, litho.WithHiddenSlides(o.exportHiddenSlides), litho.WithHandouts(o.slidesPerPage))
	switch {
	case o.exportOnlyNotesPages:
		opts = append(opts, litho.WithNotes(models.NotesOnly))
	case o.exportNotesPages:
		opts = append(opts, litho.WithNotes(models.NotesAfterSlides))
	}

	return opts
}

func (o *documentOptions) csv() []litho.CSVOption {
	opts := widen(o.common(), func(opt litho.ConvertOption) litho.CSVOption { return opt })
	opts = append(opts, widen(o.sheet(), func(opt litho.SheetOption) litho.CSVOption { return opt })...)
	opts = append(opts, litho.WithCSVTypeDetection(o.csvDetectTypes))
	if len(o.csvSeparators) > 0 {
		opts = append(opts, litho.WithCSVSeparators(o.csvSeparators...))
	}
	if o.locale != "" {
		opts = append(opts, litho.WithLocale(models.Locale(o.locale)))
	}

	return opts
}

func (o *documentOptions) text() []litho.TextOption {
	opts := widen(o.common(), func(opt litho.ConvertOption) litho.TextOption { return opt })
	if o.locale != "" {
		opts = append(opts, litho.WithLocale(models.Locale(o.locale)))
	}

	return append(opts, o.margins.option())
}

// email returns the options of an email. litho gets no HTTP client: a picture
// on the network tells the sender that the email was opened.
func (o *documentOptions) email() []litho.EmailOption {
	opts := widen(o.common(), func(opt litho.ConvertOption) litho.EmailOption { return opt })
	if o.locale != "" {
		opts = append(opts, litho.WithLocale(models.Locale(o.locale)))
	}

	return append(opts, o.margins.option(), litho.WithSinglePage(o.singlePage), litho.WithEmailAttachments(o.emailAttachments))
}

func (o *documentOptions) book() []litho.EPUBOption {
	opts := widen(o.common(), func(opt litho.ConvertOption) litho.EPUBOption { return opt })

	return append(opts, o.margins.option())
}

func (o *documentOptions) image() []litho.ImageOption {
	return widen(o.common(), func(opt litho.ConvertOption) litho.ImageOption { return opt })
}

// pageOptions are the options of the HTML and Markdown routes.
type pageOptions struct {
	commonOptions
	margins margins

	scale                       float64
	printBackground             bool
	preferCssPageSize           bool
	emulatedMediaType           string
	emulatedMediaFeatures       map[string]string
	failOnResourceLoadingFailed bool
	header, footer              string
	headerPages, footerPages    string
	firstPageNumber             int
	requests                    requestOptions
}

// bind binds the form fields of the options. Their defaults are the ones of
// the Chromium routes.
func (o *pageOptions) bind(form *api.FormData) {
	o.margins = defaultMargins
	o.scale = 1
	o.emulatedMediaType = "print"
	o.firstPageNumber = 1

	o.commonOptions.bind(form)
	o.margins.bind(form)

	form.
		Float64("scale", &o.scale).
		Custom("scale", func(value string) error {
			if value != "" && (o.scale < minScale || o.scale > maxScale) {
				return fmt.Errorf("want a number from %g to %g", minScale, maxScale)
			}

			return nil
		}).
		Bool("printBackground", &o.printBackground).
		Bool("preferCssPageSize", &o.preferCssPageSize).
		Custom("emulatedMediaType", func(value string) error {
			switch value {
			case "":
			case "print", "screen":
				o.emulatedMediaType = value
			default:
				return errors.New("want screen or print")
			}

			return nil
		}).
		Custom("emulatedMediaFeatures", func(value string) error {
			if value == "" {
				return nil
			}

			err := json.Unmarshal([]byte(value), &o.emulatedMediaFeatures)
			if err != nil {
				return errors.New(`want a JSON object of media features, such as {"prefers-color-scheme":"dark"}`)
			}

			if n := len(o.emulatedMediaFeatures); n > maxEmulatedMediaFeatures {
				return fmt.Errorf("too many media features, got %d, expected at most %d", n, maxEmulatedMediaFeatures)
			}

			return nil
		}).
		Bool("failOnResourceLoadingFailed", &o.failOnResourceLoadingFailed).
		Content("header.html", &o.header).
		Content("footer.html", &o.footer).
		Custom("headerPages", bandPages(&o.headerPages)).
		Custom("footerPages", bandPages(&o.footerPages)).
		Int("firstPageNumber", &o.firstPageNumber, api.Min(0), api.Max(maxFirstPageNumber))

	o.requests.bind(form)
}

// validate checks the options that depend on each other.
func (o *pageOptions) validate() error {
	err := o.commonOptions.validate()
	if err != nil {
		return err
	}

	if o.singlePage && o.pages != "" {
		return badRequest("Invalid form data: set 'singlePage' or 'pages', not both")
	}

	for _, band := range []struct{ pages, field, template, file string }{
		{o.headerPages, "headerPages", o.header, "header.html"},
		{o.footerPages, "footerPages", o.footer, "footer.html"},
	} {
		if band.pages != "" && band.template == "" {
			return badRequest(fmt.Sprintf("Invalid form data: form field '%s' has no effect without a '%s' file: send the file, or remove the field", band.field, band.file))
		}
	}

	// The page may state another size.
	if o.preferCssPageSize {
		return nil
	}

	return o.margins.validate(&o.commonOptions, models.PaperLetter)
}

// page returns the litho options of o.
func (o *pageOptions) page() []litho.HTMLOption {
	opts := widen(o.options(), func(opt litho.ConvertOption) litho.HTMLOption { return opt })
	opts = append(opts,
		o.margins.option(),
		litho.WithScale(o.scale),
		litho.WithSinglePage(o.singlePage),
		litho.WithCanvasBackground(o.printBackground),
		litho.WithMediaType(o.emulatedMediaType),
		litho.WithMediaFeatures(o.emulatedMediaFeatures),
		litho.WithRequiredResources(o.failOnResourceLoadingFailed),
		litho.WithFirstPageNumber(o.firstPageNumber),
	)

	switch {
	case !o.hasPaper():
		// As on the Chromium routes. The @page size of the page wins.
		opts = append(opts, litho.WithDefaultPaper(models.PaperLetter))
	case o.preferCssPageSize:
		opts = append(opts, litho.WithDefaultPaper(o.paper()))
	default:
		opts = append(opts, litho.WithPaper(o.paper()))
	}

	now := time.Now()
	if o.header != "" {
		opts = append(opts, litho.WithHeader(o.pageBand("header", now)))
	}
	if o.footer != "" {
		opts = append(opts, litho.WithFooter(o.pageBand("footer", now)))
	}

	return opts
}

// pageRanges returns the page ranges litho reads for spec, the value of a form
// field. "all" on its own means every page, as in the stages, which litho
// writes as no range.
func pageRanges(spec string) string {
	if strings.EqualFold(strings.TrimSpace(spec), "all") {
		return ""
	}

	return spec
}

// bandPages returns the binder of a form field that takes the pages of a
// header or a footer, as the select stage takes its pages. The page count is
// not known yet: a page past the last one is no error, and shows nothing.
func bandPages(target *string) func(value string) error {
	return func(value string) error {
		ranges := pageRanges(value)
		if ranges != "" && litho.ValidatePageRanges(ranges, math.MaxInt32) != nil {
			return errors.New(`want pages, such as "1", "2-", "1-3,5", "odd", "last" or "!1"`)
		}
		*target = value

		return nil
	}
}

// bindLength binds a form field that takes a length of 0 or more, in inches.
func bindLength(form *api.FormData, field string, target *float64) {
	form.
		Inches(field, target).
		Custom(field, func(value string) error {
			if value != "" && *target < 0 {
				return errors.New("want a length of 0 or more")
			}

			return nil
		})
}

// bindSide binds a form field that takes a side of a page, in inches.
func bindSide(form *api.FormData, field string, target *float64) {
	form.
		Inches(field, target).
		Custom(field, func(value string) error {
			if value != "" && (*target < minSide || *target > maxSide) {
				return fmt.Errorf("want from %g to %g inches", minSide, maxSide)
			}

			return nil
		})
}

// widen returns opts as options of a source that takes them too.
func widen[From, To any](opts []From, to func(From) To) []To {
	widened := make([]To, len(opts))
	for i, opt := range opts {
		widened[i] = to(opt)
	}

	return widened
}

// badRequest returns a 400 error with message.
func badRequest(message string) error {
	return api.NewSentinelHttpError(http.StatusBadRequest, message)
}
