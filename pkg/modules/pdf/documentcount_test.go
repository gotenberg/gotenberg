package pdf

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/gotenberg/gotenberg/v9/pkg/modules/api"
)

// jsonRanges returns count "ranges" entries, spec with its %d, if any, the
// number of the entry from 1.
func jsonRanges(count int, spec string) string {
	ranges := make([]string, count)
	for i := range ranges {
		ranges[i] = `"` + strings.ReplaceAll(spec, "%d", fmt.Sprint(i+1)) + `"`
	}

	return "[" + strings.Join(ranges, ",") + "]"
}

// A request may ask its splits for 1000 documents and its render stage for
// 1000 images, or for one of each per page of its PDFs when they have more.
// pages_1100.pdf has 1100 pages, pages_12.pdf 12, and pages_3.pdf 3.
func TestCheckOutputCount(t *testing.T) {
	split := func(ranges string) string { return `{"op":"split","ranges":` + ranges + `}` }

	for _, tc := range []struct {
		scenario string
		inputs   []string
		stages   string
		// asked and limit are those of the answer, 0 for a request within the
		// limit, and outputs what it counts, "documents" when empty.
		asked, limit int
		outputs      string
		fix          string
	}{
		{scenario: "1000 ranges", inputs: []string{"pages_3.pdf"}, stages: split(jsonRanges(1000, "1-"))},
		{scenario: "1001 ranges", inputs: []string{"pages_3.pdf"}, stages: split(jsonRanges(1001, "1-")), asked: 1001, limit: 1000, fix: `List fewer "ranges"`},
		{scenario: "a range per page", inputs: []string{"pages_1100.pdf"}, stages: split(jsonRanges(1100, "%d"))},
		{scenario: "a range more than pages", inputs: []string{"pages_1100.pdf"}, stages: split(jsonRanges(1101, "1")), asked: 1101, limit: 1100, fix: `List fewer "ranges"`},
		{scenario: "every page", inputs: []string{"pages_1100.pdf"}, stages: `{"op":"split","every":1}`},
		{scenario: "every page of several inputs", inputs: []string{"pages_1100.pdf", "pages_12.pdf"}, stages: `{"op":"split","every":1}`},
		{scenario: "ranges of several inputs", inputs: []string{"pages_3.pdf", "pages_12.pdf"}, stages: split(jsonRanges(501, "1")), asked: 1002, limit: 1000, fix: `List fewer "ranges"`},
		{scenario: "the pages of every input count", inputs: []string{"pages_1100.pdf", "pages_12.pdf"}, stages: split(jsonRanges(556, "1"))},
		{scenario: "ranges of ranges", inputs: []string{"pages_3.pdf"}, stages: strings.Repeat(split(jsonRanges(30, "1"))+",", 2) + split(jsonRanges(30, "1")), asked: 27000, limit: 1000, fix: `List fewer "ranges"`},
		{scenario: "every page, in two steps", inputs: []string{"pages_1100.pdf"}, stages: `{"op":"split","every":100},{"op":"split","every":1}`},
		{scenario: "every page of overlapping ranges", inputs: []string{"pages_12.pdf"}, stages: split(jsonRanges(100, "1-11")) + `,{"op":"split","every":1}`, asked: 1100, limit: 1000, fix: `Set a larger "every"`},
		{scenario: "every page of a selection", inputs: []string{"pages_12.pdf"}, stages: split(jsonRanges(100, "1-11")) + `,{"op":"select","pages":"odd"},{"op":"delete","pages":"last"},{"op":"split","every":1}`},
		{scenario: "splits between merges", inputs: []string{"pages_3.pdf"}, stages: split(jsonRanges(600, "1")) + `,{"op":"merge"},` + split(jsonRanges(600, "1")), asked: 1199, limit: 1000, fix: `List fewer "ranges"`},
		{scenario: "every page of a merge", inputs: []string{"pages_12.pdf", "pages_12.pdf"}, stages: split(jsonRanges(50, "1-")) + `,{"op":"merge"},{"op":"split","every":1}`, asked: 1299, limit: 1000, fix: `Set a larger "every"`},
		{scenario: "every page with an inserted file", inputs: []string{"pages_12.pdf"}, stages: `{"op":"insert","source":"pages_1100.pdf"},{"op":"split","every":1}`},
		{scenario: "every page with a file inserted twice", inputs: []string{"pages_12.pdf"}, stages: strings.Repeat(`{"op":"insert","source":"pages_1100.pdf"},`, 2) + `{"op":"split","every":1}`, asked: 2212, limit: 1112, fix: `Set a larger "every"`},
		{scenario: "every page with inserted pages", inputs: []string{"pages_12.pdf"}, stages: strings.Repeat(`{"op":"insert","source":"pages_1100.pdf","sourcePages":"1-5"},`, 2) + `{"op":"split","every":1}`},
		{scenario: "every page of a composition", inputs: []string{"pages_12.pdf"}, stages: `{"op":"compose","paperSize":"A4","placements":[{"page":5000}]},{"op":"split","every":1}`, asked: 5000, limit: 1000, fix: `Set a larger "every"`},
		{scenario: "ranges with an input that is no PDF", inputs: []string{"pages_3.pdf", "page.html"}, stages: split(jsonRanges(1000, "1")) + `,{"op":"split","every":1}`, asked: 2000, limit: 1000, fix: `List fewer "ranges"`},
		{scenario: "ranges before an insert that fails", inputs: []string{"pages_3.pdf"}, stages: split(jsonRanges(1001, "1")) + `,{"op":"insert","source":"page.html"}`, asked: 1001, limit: 1000, fix: `List fewer "ranges"`},
		{scenario: "an image per page", inputs: []string{"pages_1100.pdf"}, stages: `{"op":"render"}`},
		{scenario: "an image and a document per page", inputs: []string{"pages_1100.pdf"}, stages: split(jsonRanges(1100, "%d")) + `,{"op":"render"}`},
		{scenario: "an image per page of overlapping ranges", inputs: []string{"pages_12.pdf"}, stages: split(jsonRanges(100, "1-11")) + `,{"op":"render"}`, asked: 1100, limit: 1000, outputs: "images", fix: `Select fewer "pages"`},
		{scenario: "the first page of overlapping ranges", inputs: []string{"pages_12.pdf"}, stages: split(jsonRanges(100, "1-11")) + `,{"op":"render","pages":"1"}`},
		{scenario: "an image per page of a composition", inputs: []string{"pages_12.pdf"}, stages: `{"op":"compose","paperSize":"A4","placements":[{"page":5000}]},{"op":"render"}`, asked: 5000, limit: 1000, outputs: "images", fix: `Select fewer "pages"`},
		{scenario: "a few images of a composition", inputs: []string{"pages_12.pdf"}, stages: `{"op":"compose","paperSize":"A4","placements":[{"page":5000}]},{"op":"render","pages":"last"}`},
		{scenario: "an image per page with an inserted file", inputs: []string{"pages_12.pdf"}, stages: `{"op":"insert","source":"pages_1100.pdf"},{"op":"render"}`},
		{scenario: "an image per page with a file inserted twice", inputs: []string{"pages_12.pdf"}, stages: strings.Repeat(`{"op":"insert","source":"pages_1100.pdf"},`, 2) + `{"op":"merge"},{"op":"render"}`, asked: 2212, limit: 1112, outputs: "images", fix: `Select fewer "pages"`},
		{scenario: "no split", inputs: []string{"pages_3.pdf"}, stages: `{"op":"merge"}`},
		// The stages fail on it, and say why.
		{scenario: "an invalid range", inputs: []string{"pages_3.pdf"}, stages: split(`["9"]`) + `,{"op":"split","every":1}`},
	} {
		t.Run(tc.scenario, func(t *testing.T) {
			ctx, paths := testContext(t, "pages_3.pdf", "pages_12.pdf", "pages_1100.pdf")

			paths["page.html"] = filepath.Join(ctx.DirPath(), "page.html")
			err := os.WriteFile(paths["page.html"], []byte("<p>Not a PDF</p>"), 0o600)
			if err != nil {
				t.Fatal(err)
			}

			var inputs []document
			for _, name := range tc.inputs {
				inputs = append(inputs, document{path: paths[name], filename: name})
			}

			err = testProcessor().checkOutputCount(ctx, mustStages(t, "["+tc.stages+"]"), inputs, paths, "")
			if tc.asked == 0 {
				if err != nil {
					t.Fatalf("got %v, want no error", err)
				}

				return
			}

			op, outputs := "split", "documents"
			if tc.outputs == "images" {
				op, outputs = "render", tc.outputs
			}

			want := fmt.Sprintf("Stage '%s' brings the request to %d %s, past the maximum of %d: one per page of its PDFs, or 1000 when they have fewer pages. %s, or send several requests", op, tc.asked, outputs, tc.limit, tc.fix)
			status, message := api.ParseError(err)
			if status != http.StatusBadRequest || message != want {
				t.Errorf("got %d %q, want 400 %q", status, message, want)
			}
		})
	}
}

// The request is refused before a stage writes a file.
func TestRun_TooManyOutputsWritesNothing(t *testing.T) {
	split := `,{"op":"split","ranges":` + jsonRanges(30, "1-") + `}`

	for _, tc := range []struct{ scenario, stages, want string }{
		{"documents", strings.Repeat(split, 3), "27000 documents"},
		{"images", `,{"op":"compose","paperSize":"A4","placements":[{"page":2000}]},{"op":"render","dpi":1}`, "2000 images"},
	} {
		t.Run(tc.scenario, func(t *testing.T) {
			ctx, paths := testContext(t, "pages_3.pdf")

			before, err := os.ReadDir(ctx.DirPath())
			if err != nil {
				t.Fatal(err)
			}

			_, err = testProcessor().Run(ctx, mustStages(t, `[{"op":"rotate","angle":90}`+tc.stages+`]`), []string{paths["pages_3.pdf"]}, nil)

			status, message := api.ParseError(err)
			if status != http.StatusBadRequest || !strings.Contains(message, tc.want) {
				t.Fatalf("got %d %q, want a 400 naming %s", status, message, tc.want)
			}

			after, err := os.ReadDir(ctx.DirPath())
			if err != nil {
				t.Fatal(err)
			}
			if len(after) != len(before) {
				t.Errorf("%d files written, want none", len(after)-len(before))
			}
		})
	}
}

// Merges and splits in a row multiply pages far past what a PDF holds: the
// count must not follow them in memory.
func TestCheckOutputCount_BoundsTheWork(t *testing.T) {
	ctx, paths := testContext(t, "pages_12.pdf")
	inputs := []document{{path: paths["pages_12.pdf"], filename: "pages_12.pdf"}}
	stages := mustStages(t, `[`+strings.Repeat(`{"op":"split","ranges":["1-","1-","1-","1-","1-","1-","1-","1-"]},{"op":"merge"},`, 40)+`{"op":"split","every":1}]`)

	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)

	err := testProcessor().checkOutputCount(ctx, stages, inputs, paths, "")

	runtime.ReadMemStats(&after)

	status, message := api.ParseError(err)
	if status != http.StatusBadRequest {
		t.Fatalf("got %d %q, want 400", status, message)
	}
	if allocated := after.TotalAlloc - before.TotalAlloc; allocated > 16<<20 {
		t.Errorf("%d MiB allocated to count", allocated>>20)
	}
}

func TestCheckOutputCount_StopsWithTheContext(t *testing.T) {
	ctx, paths := testContext(t, "pages_12.pdf")

	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	ctx.Context = canceled

	inputs := []document{{path: paths["pages_12.pdf"], filename: "pages_12.pdf"}}
	stages := mustStages(t, `[{"op":"split","ranges":["1","2"]},{"op":"split","every":1}]`)

	err := testProcessor().checkOutputCount(ctx, stages, inputs, paths, "")
	if !errors.Is(err, context.Canceled) {
		t.Errorf("got %v, want context.Canceled", err)
	}
}

// countPages gives the length of what parsePages expands.
func TestCountPages(t *testing.T) {
	rnd := rand.New(rand.NewPCG(1, 2))
	parts := []func(n int) string{
		func(int) string { return "even" },
		func(int) string { return " Odd " },
		func(int) string { return "last" },
		func(n int) string { return fmt.Sprint(1 + rnd.IntN(n)) },
		func(n int) string { return fmt.Sprintf("%d-", 1+rnd.IntN(n)) },
		func(n int) string { return fmt.Sprintf("-%d", 1+rnd.IntN(n)) },
		func(n int) string {
			first := 1 + rnd.IntN(n)
			return fmt.Sprintf("%d - %d", first, first+rnd.IntN(n-first+1))
		},
	}

	specs := []string{"all", " ALL ", "", "1-3,!1-3", "0", "!", "-", "x", "3-1", "99"}
	for range 5000 {
		n := 1 + rnd.IntN(12)
		spec := make([]string, 1+rnd.IntN(4))
		for i := range spec {
			spec[i] = parts[rnd.IntN(len(parts))](n)
			if rnd.IntN(3) == 0 {
				spec[i] = "! " + spec[i]
			}
		}

		for _, spec := range slices.Concat(specs, []string{strings.Join(spec, ",")}) {
			pages, wantErr := parsePages(spec, n)
			got, err := countPages(spec, n)
			if got != len(pages) || (err != nil) != (wantErr != nil) {
				t.Fatalf("countPages(%q, %d) = %d, %v, want %d, %v", spec, n, got, err, len(pages), wantErr)
			}
		}
	}
}

// TestExistingPages compares [existingPages] and [countExistingPages] to a
// page by page reading of random selections, many of which name pages past the
// end.
func TestExistingPages(t *testing.T) {
	selects := func(spec string, page, pageCount int) bool {
		included, excluded, hasIncluded := false, false, false
		for part := range strings.SplitSeq(spec, ",") {
			part, exclude := strings.CutPrefix(part, "!")

			var in bool
			first, last, isRange := strings.Cut(part, "-")
			switch {
			case part == "all":
				in = true
			case part == "even":
				in = page%2 == 0
			case part == "odd":
				in = page%2 == 1
			case part == "last":
				in = page == pageCount
			case isRange:
				from, errFrom := strconv.Atoi(strings.TrimSpace(first))
				to, errTo := strconv.Atoi(strings.TrimSpace(last))
				in = (errFrom != nil || page >= from) && (errTo != nil || page <= to)
			default:
				in = strconv.Itoa(page) == part
			}

			hasIncluded = hasIncluded || !exclude
			included = included || in && !exclude
			excluded = excluded || in && exclude
		}

		return (included || !hasIncluded) && !excluded
	}

	rnd := rand.New(rand.NewPCG(3, 4))
	page := func() int { return 1 + rnd.IntN(9) }
	parts := []func() string{
		func() string { return "even" },
		func() string { return "odd" },
		func() string { return "last" },
		func() string { return strconv.Itoa(page()) },
		func() string { return fmt.Sprintf("%d-", page()) },
		func() string { return fmt.Sprintf("-%d", page()) },
		func() string {
			first := page()
			return fmt.Sprintf("%d - %d", first, first+rnd.IntN(4))
		},
	}

	check := func(spec string, n int) {
		t.Helper()

		var want []int
		for p := 1; p <= n; p++ {
			if selects(spec, p, n) {
				want = append(want, p)
			}
		}

		got, err := existingPages("pages", spec, n)
		slices.Sort(got)
		count, errCount := countExistingPages(spec, n)
		if err != nil || errCount != nil || !slices.Equal(got, want) || count != len(want) {
			t.Fatalf("existingPages(%q, %d) = %v, %v and count %d, %v, want %v", spec, n, got, err, count, errCount, want)
		}
	}

	check("all", 1)
	for range 20000 {
		spec := make([]string, 1+rnd.IntN(4))
		for i := range spec {
			spec[i] = parts[rnd.IntN(len(parts))]()
			if rnd.IntN(3) == 0 {
				spec[i] = "!" + spec[i]
			}
		}
		check(strings.Join(spec, ","), 1+rnd.IntN(6))
	}

	for _, spec := range []string{"", "0", "!", "-", "x", "3-1", "all,1", "1-last", "99999999999"} {
		_, err := existingPages("pages", spec, 3)
		_, errCount := countExistingPages(spec, 3)
		if err == nil || errCount == nil {
			t.Errorf("existingPages(%q) = %v, countExistingPages = %v, want errors", spec, err, errCount)
		}
	}
}
