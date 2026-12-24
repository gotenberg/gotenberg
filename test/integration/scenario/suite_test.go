package scenario

import "testing"

func TestExcludeTag(t *testing.T) {
	for _, tc := range []struct {
		filter, expect string
	}{
		{filter: "", expect: "~@skipped"},
		{filter: "chromium", expect: "chromium && ~@skipped"},
		{filter: "health,version", expect: "health && ~@skipped,version && ~@skipped"},
	} {
		t.Run(tc.filter, func(t *testing.T) {
			got := excludeTag(tc.filter, "@skipped")
			if got != tc.expect {
				t.Errorf("got %q, want %q", got, tc.expect)
			}
		})
	}
}
