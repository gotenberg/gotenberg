package api

import (
	"strconv"
	"strings"
)

// maxSelectedPages bounds the pages [selectedPages] lists for a document of
// fewer pages. Nothing but repeated ranges selects more pages than a document
// has: "1-2000," is 7 bytes of a form field and 2000 pages. A list this long
// takes under 1 MB, and no document is exported as many times.
const maxSelectedPages = 100_000

// selectedPages lists, in the order LibreOffice's PDF export renders them, the
// 1-based pages that the PageRange value expr selects in a document of count
// pages. An empty expr selects every page, as the export does.
//
// It ports StringRangeEnumerator (tools/source/memtools/multisel.cxx), which
// the export walks page by page: ranges keep their order, a range such as
// "5-3" runs backward, a page selected twice is rendered twice, and the parts
// of a range outside the document are dropped. ok is false when expr holds a
// character other than a digit, '-', ',', ';' or a space, or a number beyond
// int32: LibreOffice then keeps only the ranges before the error, which this
// port does not promise to match. It is false too when expr selects more than
// count and [maxSelectedPages] pages.
func selectedPages(expr string, count int) (pages []int, ok bool) {
	if expr == "" {
		expr = "1-" + strconv.Itoa(count)
	}

	// The export numbers pages from 0 and turns each number of expr into its
	// index by an offset of -1.
	enum := rangeEnumerator{minimum: 0, maximum: count - 1, room: max(count, maxSelectedPages)}
	if enum.minimum > enum.maximum {
		return nil, true
	}

	if !enum.parse(expr) || enum.room < 0 {
		return nil, false
	}

	for _, r := range enum.ranges {
		step := 1
		if r.last < r.first {
			step = -1
		}

		for i := r.first; ; i += step {
			pages = append(pages, i+1)
			if i == r.last {
				break
			}
		}
	}

	return pages, true
}

// pageRange writes pages as a PageRange value that LibreOffice reads back as
// the same pages, in the same order: runs of consecutive pages, forward or
// backward, become "first-last".
func pageRange(pages []int) string {
	var b strings.Builder

	for i := 0; i < len(pages); {
		j := i
		if i+1 < len(pages) && (pages[i+1] == pages[i]+1 || pages[i+1] == pages[i]-1) {
			step := pages[i+1] - pages[i]
			for j+1 < len(pages) && pages[j+1] == pages[j]+step {
				j++
			}
		}

		if b.Len() > 0 {
			b.WriteByte(',')
		}

		b.WriteString(strconv.Itoa(pages[i]))
		if j > i {
			b.WriteByte('-')
			b.WriteString(strconv.Itoa(pages[j]))
		}

		i = j + 1
	}

	return b.String()
}

// pageSpan is a range of page indexes, from first to last, which runs
// backward when last is less than first.
type pageSpan struct {
	first, last int
}

// rangeEnumerator holds the state of StringRangeEnumerator, with the page
// indexes it accepts.
type rangeEnumerator struct {
	minimum, maximum int
	ranges           []pageSpan

	// room is how many more pages the ranges may select, negative once they
	// select too many.
	room int
}

// add keeps the range from first to last, both in the document, unless the
// ranges then select too many pages.
func (e *rangeEnumerator) add(first, last int) {
	e.room -= max(first-last, last-first) + 1
	if e.room >= 0 {
		e.ranges = append(e.ranges, pageSpan{first, last})
	}
}

func (e *rangeEnumerator) valid(i int) bool {
	return i >= 0 && i >= e.minimum && i <= e.maximum
}

// insert adds the range from first to last, or the single page first, or
// last when first is out of the document, as insertRange does.
func (e *rangeEnumerator) insert(first, last int, sequence bool) {
	if !sequence {
		switch {
		case e.valid(first):
			e.add(first, first)
		case e.valid(last):
			e.add(last, last)
		}

		return
	}

	if (first < e.minimum && last < e.minimum) || (first > e.maximum && last > e.maximum) {
		return
	}

	first = min(max(first, e.minimum), e.maximum)
	last = min(max(last, e.minimum), e.maximum)

	if e.valid(first) && e.valid(last) {
		e.add(first, last)
	}
}

// insertJoined adds the numbers of one comma-separated part, as
// insertJoinedRanges does: "1-3-5" is 1 to 3, then 4 to 5.
func (e *rangeEnumerator) insertJoined(numbers []int) {
	switch len(numbers) {
	case 0:
		return
	case 1:
		e.insert(numbers[0], -1, false)
		return
	}

	for i := 0; i < len(numbers)-1; i++ {
		first, last := numbers[i], numbers[i+1]
		if i > 0 {
			if first > last {
				first--
			} else if first < last {
				first++
			}
		}

		e.insert(first, last, first != last)
	}
}

// parse reads expr as setRange does and reports whether it holds only the
// characters setRange accepts and numbers that fit an int32. It stops, and
// reports false, as soon as the ranges select too many pages or a part joins
// too many numbers.
func (e *rangeEnumerator) parse(expr string) bool {
	var numbers []int
	sequence := false

	for i := 0; i < len(expr); {
		start := i
		for i < len(expr) && expr[i] >= '0' && expr[i] <= '9' {
			i++
		}

		if i > start {
			n, err := strconv.ParseInt(expr[start:i], 10, 32)
			if err != nil {
				return false
			}

			if len(numbers) > maxSelectedPages {
				return false
			}

			numbers = append(numbers, int(n)-1)
			sequence = false
		}

		if i == len(expr) {
			break
		}

		switch expr[i] {
		case '-':
			sequence = true
			if len(numbers) == 0 {
				// A range open at its start begins before the first page.
				numbers = append(numbers, e.minimum-1)
			}
		case ',', ';':
			if sequence && len(numbers) > 0 {
				// A range open at its end runs past the last page.
				numbers = append(numbers, e.maximum+1)
			}

			e.insertJoined(numbers)
			if e.room < 0 {
				return false
			}

			numbers = nil
			sequence = false
		case ' ':
		default:
			return false
		}

		i++
	}

	if sequence && len(numbers) > 0 {
		numbers = append(numbers, e.maximum+1)
	}

	e.insertJoined(numbers)

	return true
}
