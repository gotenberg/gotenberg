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

// A request may ask its splits for 1000 documents, or for one per page of its
// PDFs when they have more. pages_1100.pdf has 1100 pages, pages_12.pdf 12,
// and pages_3.pdf 3.
func TestCheckDocumentCount(t *testing.T) {
	split := func(ranges string) string { return `{"op":"split","ranges":` + ranges + `}` }

	for _, tc := range []struct {
		scenario string
		inputs   []string
		stages   string
		// asked and limit are those of the answer, 0 for a request within the
		// limit.
		asked, limit int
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

			err = testProcessor().checkDocumentCount(ctx, mustStages(t, "["+tc.stages+"]"), inputs, paths, "")
			if tc.asked == 0 {
				if err != nil {
					t.Fatalf("got %v, want no error", err)
				}

				return
			}

			want := fmt.Sprintf("Stage 'split' brings the request to %d documents, past the maximum of %d: one per page of its PDFs, or 1000 when they have fewer pages. %s, or send several requests", tc.asked, tc.limit, tc.fix)
			status, message := api.ParseError(err)
			if status != http.StatusBadRequest || message != want {
				t.Errorf("got %d %q, want 400 %q", status, message, want)
			}
		})
	}
}

// The request is refused before a stage writes a file.
func TestRun_TooManyDocumentsWritesNothing(t *testing.T) {
	ctx, paths := testContext(t, "pages_3.pdf")

	before, err := os.ReadDir(ctx.DirPath())
	if err != nil {
		t.Fatal(err)
	}

	stages := strings.Repeat(`,{"op":"split","ranges":`+jsonRanges(30, "1-")+`}`, 3)
	_, err = testProcessor().Run(ctx, mustStages(t, `[{"op":"rotate","angle":90}`+stages+`]`), []string{paths["pages_3.pdf"]}, nil)

	status, message := api.ParseError(err)
	if status != http.StatusBadRequest || !strings.Contains(message, "27000 documents") {
		t.Fatalf("got %d %q, want a 400 naming 27000 documents", status, message)
	}

	after, err := os.ReadDir(ctx.DirPath())
	if err != nil {
		t.Fatal(err)
	}
	if len(after) != len(before) {
		t.Errorf("%d files written, want none", len(after)-len(before))
	}
}

// Merges and splits in a row multiply pages far past what a PDF holds: the
// count must not follow them in memory.
func TestCheckDocumentCount_BoundsTheWork(t *testing.T) {
	ctx, paths := testContext(t, "pages_12.pdf")
	inputs := []document{{path: paths["pages_12.pdf"], filename: "pages_12.pdf"}}
	stages := mustStages(t, `[`+strings.Repeat(`{"op":"split","ranges":["1-","1-","1-","1-","1-","1-","1-","1-"]},{"op":"merge"},`, 40)+`{"op":"split","every":1}]`)

	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)

	err := testProcessor().checkDocumentCount(ctx, stages, inputs, paths, "")

	runtime.ReadMemStats(&after)

	status, message := api.ParseError(err)
	if status != http.StatusBadRequest {
		t.Fatalf("got %d %q, want 400", status, message)
	}
	if allocated := after.TotalAlloc - before.TotalAlloc; allocated > 16<<20 {
		t.Errorf("%d MiB allocated to count", allocated>>20)
	}
}

func TestCheckDocumentCount_StopsWithTheContext(t *testing.T) {
	ctx, paths := testContext(t, "pages_12.pdf")

	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	ctx.Context = canceled

	inputs := []document{{path: paths["pages_12.pdf"], filename: "pages_12.pdf"}}
	stages := mustStages(t, `[{"op":"split","ranges":["1","2"]},{"op":"split","every":1}]`)

	err := testProcessor().checkDocumentCount(ctx, stages, inputs, paths, "")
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
