package convert

import (
	_ "embed"
	"fmt"
	"time"

	"github.com/gotenberg/litho/pkg/models"
)

// bandStyle gives header.html and footer.html the page Chromium draws its
// header and footer templates in.
//
//go:embed band.css
var bandStyle string

// lastPageStyle makes the elements of class totalPages show the number of the
// last page: once the first page is not numbered 1, the page count reads
// "Page 11 of 3".
const lastPageStyle = "\n.totalPages::after { content: counter(last-page); }"

// pageBand returns the header or the footer of o, id being which. The template
// is one of Chromium's: its elements of class date, title, pageNumber and
// totalPages show these values, and its own styles win over the ones of its
// page. The margin of the pages that show it grows when the template is
// taller, where Chromium lets the template cover the text; the other pages
// keep their margin.
func (o *pageOptions) pageBand(id string, now time.Time) models.PageBand {
	template, pages := o.header, o.headerPages
	if id == "footer" {
		template, pages = o.footer, o.footerPages
	}

	style := bandStyle
	if o.firstPageNumber != 1 {
		style += lastPageStyle
	}

	return models.PageBand{
		HTML: fmt.Sprintf(
			"<style>%s\n.date::after { content: \"%s\"; }</style><div id=\"%s\">%s</div>",
			style, now.Format("1/2/06, 3:04 PM"), id, template,
		),
		PageRanges:           pageRanges(pages),
		GrowMargin:           true,
		FillMargin:           true,
		IgnoreDocumentStyles: true,
	}
}
