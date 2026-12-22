package api

import (
	"slices"
	"strings"
	"testing"
)

func TestSelectedPages(t *testing.T) {
	tests := []struct {
		name   string
		expr   string
		count  int
		want   []int
		wantOk bool
	}{
		{name: "empty selects every page", expr: "", count: 3, want: []int{1, 2, 3}, wantOk: true},
		{name: "single page", expr: "2", count: 5, want: []int{2}, wantOk: true},
		{name: "range", expr: "2-4", count: 5, want: []int{2, 3, 4}, wantOk: true},
		{name: "list", expr: "1,3,5-6", count: 6, want: []int{1, 3, 5, 6}, wantOk: true},
		{name: "semicolon separates", expr: "1;3", count: 3, want: []int{1, 3}, wantOk: true},
		{name: "order kept", expr: "3,1", count: 3, want: []int{3, 1}, wantOk: true},
		{name: "backward range", expr: "4-2", count: 5, want: []int{4, 3, 2}, wantOk: true},
		{name: "page twice", expr: "2,2", count: 3, want: []int{2, 2}, wantOk: true},
		{name: "overlapping ranges", expr: "1-3,2-4", count: 4, want: []int{1, 2, 3, 2, 3, 4}, wantOk: true},
		{name: "open start", expr: "-3", count: 5, want: []int{1, 2, 3}, wantOk: true},
		{name: "open end", expr: "4-", count: 6, want: []int{4, 5, 6}, wantOk: true},
		{name: "dash alone", expr: "-", count: 3, want: []int{1, 2, 3}, wantOk: true},
		{name: "chained dashes", expr: "1-3-5", count: 6, want: []int{1, 2, 3, 4, 5}, wantOk: true},
		{name: "chained dashes backward", expr: "5-3-1", count: 6, want: []int{5, 4, 3, 2, 1}, wantOk: true},
		{name: "space joins two numbers into a range", expr: "1 3", count: 4, want: []int{1, 2, 3}, wantOk: true},
		{name: "spaces around parts", expr: " 1 , 3 ", count: 4, want: []int{1, 3}, wantOk: true},
		{name: "doubled dash", expr: "1--3", count: 4, want: []int{1, 2, 3}, wantOk: true},
		{name: "empty parts", expr: "1,,3,", count: 4, want: []int{1, 3}, wantOk: true},
		{name: "range clamped to the document", expr: "2-9", count: 4, want: []int{2, 3, 4}, wantOk: true},
		{name: "backward range clamped", expr: "9-3", count: 4, want: []int{4, 3}, wantOk: true},
		{name: "page past the end dropped", expr: "9", count: 4, want: nil, wantOk: true},
		{name: "page 0 dropped", expr: "0", count: 4, want: nil, wantOk: true},
		{name: "range 0 to 2", expr: "0-2", count: 4, want: []int{1, 2}, wantOk: true},
		{name: "range past the end dropped", expr: "1,7-9", count: 4, want: []int{1}, wantOk: true},
		{name: "no pages", expr: "1-3", count: 0, want: nil, wantOk: true},
		{name: "letter", expr: "1,a", count: 4, want: nil, wantOk: false},
		{name: "keyword", expr: "odd", count: 4, want: nil, wantOk: false},
		{name: "number beyond int32", expr: "2147483648", count: 4, want: nil, wantOk: false},
		{name: "largest int32", expr: "2147483647", count: 4, want: nil, wantOk: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := selectedPages(tt.expr, tt.count)
			if ok != tt.wantOk {
				t.Fatalf("selectedPages(%q, %d) ok = %v, want %v", tt.expr, tt.count, ok, tt.wantOk)
			}

			if !slices.Equal(got, tt.want) {
				t.Errorf("selectedPages(%q, %d) = %v, want %v", tt.expr, tt.count, got, tt.want)
			}
		})
	}
}

func TestPageRange(t *testing.T) {
	tests := []struct {
		pages []int
		want  string
	}{
		{pages: nil, want: ""},
		{pages: []int{3}, want: "3"},
		{pages: []int{1, 2, 3}, want: "1-3"},
		{pages: []int{5, 4, 3}, want: "5-3"},
		{pages: []int{1, 2, 3, 7, 9, 10}, want: "1-3,7,9-10"},
		{pages: []int{2, 2}, want: "2,2"},
		{pages: []int{1, 2, 3, 2, 1}, want: "1-3,2-1"},
		{pages: []int{3, 1}, want: "3,1"},
	}

	for _, tt := range tests {
		got := pageRange(tt.pages)
		if got != tt.want {
			t.Errorf("pageRange(%v) = %q, want %q", tt.pages, got, tt.want)
		}

		back, ok := selectedPages(got, 10)
		if len(tt.pages) > 0 && (!ok || !slices.Equal(back, tt.pages)) {
			t.Errorf("selectedPages(%q) = %v, %v, want %v back", got, back, ok, tt.pages)
		}
	}
}

// Repeated ranges select no more pages than [maxSelectedPages], or than the
// document has, and a refused value costs no more memory than its bound.
func TestSelectedPages_Bound(t *testing.T) {
	for _, tc := range []struct {
		name   string
		expr   string
		count  int
		want   int
		wantOk bool
	}{
		{name: "at the bound", expr: strings.Repeat("1-2000,", 50), count: 2000, want: maxSelectedPages, wantOk: true},
		{name: "one page past the bound", expr: strings.Repeat("1-2000,", 50) + "1", count: 2000},
		{name: "far past the bound", expr: strings.Repeat("1-2000,", 500_000), count: 2000},
		{name: "single pages", expr: strings.Repeat("1,", 1_000_000), count: 1},
		{name: "one part of many numbers", expr: strings.Repeat("9-", 1_000_000), count: 1},
		{name: "a longer document once", expr: "", count: 3 * maxSelectedPages, want: 3 * maxSelectedPages, wantOk: true},
		{name: "a longer document twice", expr: "1-,1-", count: 3 * maxSelectedPages},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := selectedPages(tc.expr, tc.count)
			if ok != tc.wantOk || len(got) != tc.want {
				t.Errorf("selectedPages = %d pages, %v, want %d, %v", len(got), ok, tc.want, tc.wantOk)
			}
		})
	}
}
