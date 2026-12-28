package convert

import (
	"io"
	"path/filepath"
	"slices"
	"strings"

	"github.com/gotenberg/litho/pkg/models"
	litho "github.com/gotenberg/litho/pkg/pdf"
)

// kinds is a set of kinds of documents that take the same form fields.
type kinds uint8

const (
	word kinds = 1 << iota
	sheet
	slides
	csv
	text
	picture
	email
	book

	office = word | sheet | slides
)

// format is a document format of the /forms/convert route.
type format struct {
	// name names the format in the traces.
	name string
	kind kinds
	from func(src io.Reader, o *documentOptions) *litho.Conversion
}

var (
	docx = format{"docx", word, func(src io.Reader, o *documentOptions) *litho.Conversion {
		// A Word document that names no size prints on Letter in LibreOffice,
		// whatever the locale.
		return litho.FromDOCX(src, append(o.word(), litho.WithDefaultPaper(models.PaperLetter))...)
	}}
	odt = format{"odt", word, func(src io.Reader, o *documentOptions) *litho.Conversion {
		return litho.FromODT(src, o.word()...)
	}}
	rtf = format{"rtf", word, func(src io.Reader, o *documentOptions) *litho.Conversion {
		return litho.FromRTF(src, append(o.word(), litho.WithDefaultPaper(models.PaperLetter))...)
	}}
	xlsx = format{"xlsx", sheet, func(src io.Reader, o *documentOptions) *litho.Conversion {
		return litho.FromXLSX(src, o.spreadsheet()...)
	}}
	ods = format{"ods", sheet, func(src io.Reader, o *documentOptions) *litho.Conversion {
		return litho.FromODS(src, o.spreadsheet()...)
	}}
	pptx = format{"pptx", slides, func(src io.Reader, o *documentOptions) *litho.Conversion {
		return litho.FromPPTX(src, o.presentation()...)
	}}
	odp = format{"odp", slides, func(src io.Reader, o *documentOptions) *litho.Conversion {
		return litho.FromODP(src, o.presentation()...)
	}}
	csvFile = format{"csv", csv, func(src io.Reader, o *documentOptions) *litho.Conversion {
		return litho.FromCSV(src, o.csv()...)
	}}
	tsvFile = format{"tsv", csv, func(src io.Reader, o *documentOptions) *litho.Conversion {
		opts := o.csv()
		if len(o.csvSeparators) == 0 {
			opts = append(opts, litho.WithCSVSeparators('\t'))
		}

		return litho.FromCSV(src, opts...)
	}}
	textFile = format{"text", text, func(src io.Reader, o *documentOptions) *litho.Conversion {
		return litho.FromText(src, o.text()...)
	}}
	image = format{"image", picture, func(src io.Reader, o *documentOptions) *litho.Conversion {
		return litho.FromImage(src, o.image()...)
	}}
	eml = format{"eml", email, func(src io.Reader, o *documentOptions) *litho.Conversion {
		return litho.FromEML(src, o.email()...)
	}}
	msg = format{"msg", email, func(src io.Reader, o *documentOptions) *litho.Conversion {
		return litho.FromMSG(src, o.email()...)
	}}
	epub = format{"epub", book, func(src io.Reader, o *documentOptions) *litho.Conversion {
		return litho.FromEPUB(src, o.book()...)
	}}
)

// formats maps the extensions the /forms/convert route reads to their format.
var formats = map[string]format{
	".docx": docx, ".docm": docx, ".dotx": docx, ".dotm": docx,
	".odt": odt, ".ott": odt, ".fodt": odt,
	".rtf":  rtf,
	".xlsx": xlsx, ".xlsm": xlsx, ".xltx": xlsx, ".xltm": xlsx,
	".ods": ods, ".ots": ods, ".fods": ods,
	".pptx": pptx, ".pptm": pptx, ".potx": pptx, ".potm": pptx, ".ppsx": pptx, ".ppsm": pptx,
	".odp": odp, ".otp": odp, ".fodp": odp,
	".csv": csvFile, ".tsv": tsvFile,
	".txt": textFile,
	".png": image, ".jpg": image, ".jpeg": image, ".gif": image, ".webp": image, ".bmp": image,
	".tif": image, ".tiff": image, ".jp2": image, ".ico": image, ".svg": image, ".svgz": image,
	".emf": image, ".wmf": image, ".emz": image, ".wmz": image,
	".eml": eml, ".msg": msg, ".epub": epub,
}

// extensions returns the extensions of formats, sorted.
func extensions() []string {
	all := make([]string, 0, len(formats))
	for ext := range formats {
		all = append(all, ext)
	}
	slices.Sort(all)

	return all
}

// extension returns the extension of filename in lowercase.
func extension(filename string) string {
	return strings.ToLower(filepath.Ext(filename))
}
