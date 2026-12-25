package pdf

import (
	"cmp"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/gotenberg/gotenberg/v9/pkg/modules/api"
)

// minDocumentLimit is how many documents a request may ask its splits for
// whatever its PDFs hold. A request whose PDFs have more pages may ask for one
// per page.
const minDocumentLimit = 1000

// maxCountedPages caps the page counts of [documentCounter], which stages may
// multiply far past any PDF, so that no sum overflows an int.
const maxCountedPages = 1 << 30

// checkDocumentCount refuses stages that ask for more documents than
// [minDocumentLimit] and than the pages of the PDFs the request gives, inputs
// and inserted files: a few overlapping "ranges", or a few splits in a row,
// would fill the disk otherwise.
//
// It counts the inputs, plus what every split adds to the documents it gets:
// the documents the request ends with, and the ones its merges take in. It
// works from page counts, before any stage writes, at a cost that grows with
// the stages and with that limit, never with the documents asked for.
//
// It returns nil on a stage whose outcome it cannot tell, such as an invalid
// page range: the stages fail there too, and their error says why.
func (p *Processor) checkDocumentCount(ctx *api.Context, stages Stages, inputs []document, files map[string]string, password string) error {
	last, lastEvery := -1, -1
	for i, s := range stages {
		split, ok := s.(*splitStage)
		if !ok {
			continue
		}

		last = i
		if split.Every != nil {
			lastEvery = i
		}
	}

	if last < 0 || splitsPagesOnce(stages[:last+1]) {
		return nil
	}

	counter := &documentCounter{processor: p, ctx: ctx, inputs: inputs, files: files, password: password, inserted: make(map[string]int)}

	// The pages of each document, which only a split by "every" depends on.
	var pages []int
	if lastEvery >= 0 {
		var err error
		pages, err = counter.inputPages()
		if err != nil {
			return ctx.Err()
		}
	}

	count := int64(len(inputs))
	asked := count

	for i, s := range stages[:last+1] {
		switch s := s.(type) {
		case *splitStage:
			parts := s.parts(count, pages)
			asked += parts - count
			count = parts

			if asked > minDocumentLimit {
				limit, err := counter.limit(stages)
				if err != nil {
					return ctx.Err()
				}

				if asked > limit {
					return documentCountError(s, asked, limit)
				}
			}
		case *mergeStage, *composeStage:
			count = min(count, 1)
		}

		if i < lastEvery {
			var err error
			pages, err = counter.after(s, pages)
			if err != nil {
				return ctx.Err()
			}
		}
	}

	return nil
}

// splitsPagesOnce reports whether the only split of stages, the last one, cuts
// the pages of the inputs by "every": it cannot make more documents than they
// have pages, and needs no count.
func splitsPagesOnce(stages Stages) bool {
	for _, s := range stages[:len(stages)-1] {
		switch s.(type) {
		case *splitStage, *insertStage, *composeStage:
			return false
		}
	}

	return stages[len(stages)-1].(*splitStage).Every != nil
}

// parts returns how many documents s makes of count documents. pages holds
// the page count of each when s splits by Every.
func (s *splitStage) parts(count int64, pages []int) int64 {
	if s.Every == nil {
		return count * int64(len(s.Ranges))
	}

	var parts int64
	for _, n := range pages {
		parts += int64((n-1) / *s.Every + 1)
	}

	return parts
}

// documentCountError is the answer to a request whose split stage s brings it
// to asked documents, past limit.
func documentCountError(s *splitStage, asked, limit int64) error {
	fix := `List fewer "ranges"`
	if s.Every != nil {
		fix = `Set a larger "every"`
	}

	return api.WrapError(
		fmt.Errorf("stages ask for %d documents, past the maximum of %d", asked, limit),
		api.NewSentinelHttpError(http.StatusBadRequest, fmt.Sprintf(
			"Stage 'split' brings the request to %d documents, past the maximum of %d: one per page of its PDFs, or %d when they have fewer pages. %s, or send several requests",
			asked, limit, minDocumentLimit, fix,
		)),
	)
}

// documentCounter follows the page counts of the documents of a request
// through its stages, without running them.
type documentCounter struct {
	processor *Processor
	ctx       *api.Context
	inputs    []document
	files     map[string]string
	password  string

	// read holds the page count of each input, and inserted the one of each
	// file a stage inserts, once read.
	read     []int
	inserted map[string]int
}

// inputPages returns the page count of each input, 0 for one that cannot be
// read: the first stage fails on it.
func (c *documentCounter) inputPages() ([]int, error) {
	if c.read != nil {
		return c.read, nil
	}

	pages := make([]int, len(c.inputs))
	err := c.processor.forEachInputPathIndexed(c.ctx, documentPaths(c.inputs), func(i int, path string) error {
		n, err := c.filePages(path, c.password)
		if err != nil {
			return c.ctx.Err()
		}
		pages[i] = n

		return nil
	})
	if err != nil {
		return nil, err
	}

	c.read = pages

	return pages, nil
}

// insertedPages returns the page count of the uploaded file named name.
func (c *documentCounter) insertedPages(name string) (int, error) {
	n, ok := c.inserted[name]
	if ok {
		return n, nil
	}

	n, err := c.filePages(c.files[name], "")
	if err != nil {
		return 0, err
	}
	c.inserted[name] = n

	return n, nil
}

// filePages returns the page count of the PDF at path.
func (c *documentCounter) filePages(path, password string) (int, error) {
	// Without a logger: the stage that reads the PDF logs what it finds.
	r, err := c.processor.open(c.ctx, nil, path, password)
	if err != nil {
		return 0, err
	}
	defer func() { _ = r.Close() }()

	return r.PageCount(c.ctx)
}

// limit returns the most documents the request may ask for: the pages of its
// inputs and of the files stages insert, each file once, or
// [minDocumentLimit]. A file that cannot be read adds none.
func (c *documentCounter) limit(stages Stages) (int64, error) {
	pages, err := c.inputPages()
	if err != nil {
		return 0, err
	}

	var total int64
	for _, n := range pages {
		total += int64(n)
	}

	for _, s := range stages {
		insert, ok := s.(*insertStage)
		if !ok {
			continue
		}

		_, err := c.insertedPages(insert.Source)
		if err != nil && c.ctx.Err() != nil {
			return 0, c.ctx.Err()
		}
	}
	for _, n := range c.inserted {
		total += int64(n)
	}

	return max(total, minDocumentLimit), nil
}

// after returns the page counts of the documents s makes of documents of
// pages pages.
func (c *documentCounter) after(s stage, pages []int) ([]int, error) {
	err := c.ctx.Err()
	if err != nil || len(pages) == 0 {
		return pages, err
	}

	switch s := s.(type) {
	case *mergeStage:
		total := 0
		for _, n := range pages {
			total = addPages(total, n)
		}

		return []int{total}, nil
	case *composeStage:
		highest := 1
		for _, pl := range s.Placements {
			highest = max(highest, pl.Page)
		}

		return []int{min(highest, maxCountedPages)}, nil
	case *splitStage:
		return c.afterSplit(s, pages)
	case *selectStage:
		return c.mapPages(pages, func(n int) (int, error) { return countPages(s.Pages, n) })
	case *deleteStage:
		return c.mapPages(pages, func(n int) (int, error) {
			deleted, err := countPages(s.Pages, n)
			if err == nil && deleted == n {
				err = errors.New("no page left")
			}

			return n - deleted, err
		})
	case *insertStage:
		inserted, err := c.insertedPages(s.Source)
		if err == nil && s.SourcePages != "" {
			inserted, err = countPages(s.SourcePages, inserted)
		}
		if err != nil {
			return nil, err
		}

		return c.mapPages(pages, func(n int) (int, error) { return addPages(n, inserted), nil })
	default:
		// The other stages edit pages, and keep their number.
		return pages, nil
	}
}

// afterSplit returns the page counts of the parts s makes of documents of
// pages pages. The parts are within the limit: see
// [Processor.checkDocumentCount].
func (c *documentCounter) afterSplit(s *splitStage, pages []int) ([]int, error) {
	var parts []int

	for _, n := range pages {
		if s.Every != nil {
			for ; n > *s.Every; n -= *s.Every {
				parts = append(parts, *s.Every)
			}
			parts = append(parts, n)

			continue
		}

		for _, spec := range s.Ranges {
			err := c.ctx.Err()
			if err != nil {
				return nil, err
			}

			part, err := countPages(spec, n)
			if err != nil {
				return nil, err
			}
			parts = append(parts, part)
		}
	}

	return parts, nil
}

// mapPages returns the result of f for every one of pages.
func (c *documentCounter) mapPages(pages []int, f func(n int) (int, error)) ([]int, error) {
	out := make([]int, len(pages))
	for i, n := range pages {
		err := c.ctx.Err()
		if err != nil {
			return nil, err
		}

		out[i], err = f(n)
		if err != nil {
			return nil, err
		}
	}

	return out, nil
}

// addPages adds two page counts, up to [maxCountedPages].
func addPages(a, b int) int {
	if a > maxCountedPages-b {
		return maxCountedPages
	}

	return a + b
}

// countPages returns how many pages [parsePages] resolves spec to in a
// document of pageCount pages. It expands no page: its cost grows with the
// length of spec alone, where a count that stages multiplied would have
// [parsePages] allocate for millions of pages.
func countPages(spec string, pageCount int) (int, error) {
	err := validatePages(spec, pageCount)
	if err != nil {
		return 0, err
	}

	if strings.EqualFold(strings.TrimSpace(spec), "all") {
		return pageCount, nil
	}

	// The odd pages and the even ones are counted apart, as a keyword selects
	// one or the other.
	var spans [2][]pageSpan
	hasIncluded := false

	for text := range strings.SplitSeq(spec, ",") {
		text, exclude := strings.CutPrefix(strings.TrimSpace(text), "!")
		text = strings.ToLower(strings.TrimSpace(text))
		hasIncluded = hasIncluded || !exclude

		span := pageSpan{first: 1, last: pageCount, exclude: exclude}
		switch text {
		case "even":
			spans[0] = append(spans[0], span)
			continue
		case "odd":
			spans[1] = append(spans[1], span)
			continue
		case "last":
			span.first = pageCount
		default:
			first, last, isRange := strings.Cut(text, "-")
			span.first = pageNumber(first, 1)
			span.last = pageNumber(last, pageCount)
			if !isRange {
				span.last = span.first
			}
		}

		spans[0], spans[1] = append(spans[0], span), append(spans[1], span)
	}

	// Exclusions alone take pages out of the whole document.
	if !hasIncluded {
		all := pageSpan{first: 1, last: pageCount}
		spans[0], spans[1] = append(spans[0], all), append(spans[1], all)
	}

	count := countSpans(spans[0], 0) + countSpans(spans[1], 1)
	if count == 0 {
		return 0, fmt.Errorf("%q selects no pages", spec)
	}

	return count, nil
}

// pageSpan is the pages first to last, included or excluded.
type pageSpan struct {
	first, last int
	exclude     bool
}

// pageNumber parses an endpoint of a range litho validated, or returns missing
// for an open one.
func pageNumber(text string, missing int) int {
	n, err := strconv.Atoi(strings.TrimSpace(text))
	if err != nil {
		return missing
	}

	return n
}

// countSpans returns how many pages, odd with a parity of 1 and even with 0,
// lie in an included span and in no excluded one.
func countSpans(spans []pageSpan, parity int) int {
	// Between two edges, the same spans hold every page.
	type edge struct{ page, included, excluded int }

	edges := make([]edge, 0, 2*len(spans))
	for _, s := range spans {
		start, end := edge{page: s.first}, edge{page: s.last + 1}
		if s.exclude {
			start.excluded, end.excluded = 1, -1
		} else {
			start.included, end.included = 1, -1
		}
		edges = append(edges, start, end)
	}
	slices.SortFunc(edges, func(a, b edge) int { return cmp.Compare(a.page, b.page) })

	// upTo counts the pages of the parity below page.
	upTo := func(page int) int { return (page - 1 + parity) / 2 }

	count, included, excluded := 0, 0, 0
	for i, e := range edges {
		if included > 0 && excluded == 0 {
			count += upTo(e.page) - upTo(edges[i-1].page)
		}
		included += e.included
		excluded += e.excluded
	}

	return count
}
