package dbutil

import "testing"

// Placeholders is three lines, but every caller concatenates its result
// straight into SQL. The shapes that matter are the two ends: n <= 0 must
// yield an empty string (not a stray ","), and n = 1 must yield a bare "?"
// with no trailing comma.
func TestPlaceholders(t *testing.T) {
	cases := []struct {
		name string
		n    int
		want string
	}{
		{"zero", 0, ""},
		{"negative", -3, ""},
		{"one", 1, "?"},
		{"two", 2, "?,?"},
		{"three", 3, "?,?,?"},
		{"many", 5, "?,?,?,?,?"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := Placeholders(tc.n); got != tc.want {
				t.Errorf("Placeholders(%d) = %q, want %q", tc.n, got, tc.want)
			}
		})
	}
}

// The count of bind markers must equal n — a caller builds the arg slice from
// the same n, and a mismatch is a runtime SQL error at the call site.
func TestPlaceholdersMarkerCountMatchesN(t *testing.T) {
	for n := 1; n <= 8; n++ {
		got := Placeholders(n)
		count := 1
		for _, r := range got {
			if r == ',' {
				count++
			}
		}
		if count != n {
			t.Errorf("Placeholders(%d) = %q has %d markers, want %d", n, got, count, n)
		}
	}
}
