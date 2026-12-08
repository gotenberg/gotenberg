package gotenberg

import (
	"reflect"
	"sort"
	"testing"
)

func TestAlphanumericSort(t *testing.T) {
	for _, tc := range []struct {
		scenario     string
		values       []string
		expectedSort []string
	}{
		{
			scenario:     "numeric and letters",
			values:       []string{"10qux.pdf", "2_baz.txt", "2_aza.txt", "1bar.pdf", "Afoo.txt", "Bbar.docx", "25zeta.txt", "3.pdf", "4_foo.pdf"},
			expectedSort: []string{"1bar.pdf", "2_aza.txt", "2_baz.txt", "3.pdf", "4_foo.pdf", "10qux.pdf", "25zeta.txt", "Afoo.txt", "Bbar.docx"},
		},
		{
			scenario:     "numeric suffixes with extensions",
			values:       []string{"sample1_10.pdf", "sample1_11.pdf", "sample1_4.pdf", "sample1_3.pdf", "sample1_1.pdf", "sample1_2.pdf"},
			expectedSort: []string{"sample1_1.pdf", "sample1_2.pdf", "sample1_3.pdf", "sample1_4.pdf", "sample1_10.pdf", "sample1_11.pdf"},
		},
		{
			scenario:     "numeric suffixes",
			values:       []string{"sample1_10", "sample1_11", "sample1_4", "sample1_3", "sample1_1", "sample1_2"},
			expectedSort: []string{"sample1_1", "sample1_2", "sample1_3", "sample1_4", "sample1_10", "sample1_11"},
		},
		{
			scenario:     "hrtime (PHP library)",
			values:       []string{"245654773395259", "245654773395039", "245654773395149", "245654773394919", "245654773394369"},
			expectedSort: []string{"245654773394369", "245654773394919", "245654773395039", "245654773395149", "245654773395259"},
		},
		{
			// https://github.com/gotenberg/gotenberg/issues/1287.
			scenario:     "different basenames with numeric suffixes",
			values:       []string{"RIJNMOND-attach-Opdrachtbevestiging_P0007104.pdf", "Bundle-25029.pdf"},
			expectedSort: []string{"Bundle-25029.pdf", "RIJNMOND-attach-Opdrachtbevestiging_P0007104.pdf"},
		},
		{
			// https://github.com/gotenberg/gotenberg/issues/1287.
			scenario:     "numeric prefix before numeric suffix",
			values:       []string{"RIJNMOND-attach-Opdrachtbevestiging_P0007104.pdf", "25029.pdf"},
			expectedSort: []string{"25029.pdf", "RIJNMOND-attach-Opdrachtbevestiging_P0007104.pdf"},
		},
		{
			scenario:     "same numeric prefix with leading zeros",
			values:       []string{"1.pdf", "001.pdf", "01.pdf"},
			expectedSort: []string{"001.pdf", "01.pdf", "1.pdf"},
		},
	} {
		t.Run(tc.scenario, func(t *testing.T) {
			sort.Sort(AlphanumericSort(tc.values))

			if !reflect.DeepEqual(tc.values, tc.expectedSort) {
				t.Fatalf("expected %+v but got: %+v", tc.expectedSort, tc.values)
			}
		})
	}
}

func TestAlphanumericSortMixedNumericAffixes(t *testing.T) {
	ordered := []string{"1z.pdf", "2a.pdf", "m1.pdf"}
	for _, permutation := range [][3]int{{0, 1, 2}, {0, 2, 1}, {1, 0, 2}, {1, 2, 0}, {2, 0, 1}, {2, 1, 0}} {
		input := []string{ordered[permutation[0]], ordered[permutation[1]], ordered[permutation[2]]}
		files := append([]string(nil), input...)
		sort.Sort(AlphanumericSort(files))
		if !reflect.DeepEqual(files, ordered) {
			t.Errorf("expected %v when sorting %v, got %v", ordered, input, files)
		}
	}
}
