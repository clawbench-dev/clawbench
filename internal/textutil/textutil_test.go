package textutil

import "testing"

func TestTruncateRunes(t *testing.T) {
	cases := []struct {
		name   string
		in     string
		n      int
		suffix string
		want   string
	}{
		{"short unchanged", "你好，世界", 10, "…", "你好，世界"},
		{"exact length unchanged", "abcd", 4, "…", "abcd"},
		{"truncates by runes not bytes", "你好，世界", 3, "…", "你好，…"},
		{"n zero returns s", "你好，世界", 0, "…", "你好，世界"},
		{"negative n returns s", "你好，世界", -1, "…", "你好，世界"},
		{"custom suffix", "hello", 2, "...(truncated)", "he...(truncated)"},
		{"empty", "", 3, "…", ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := TruncateRunes(c.in, c.n, c.suffix); got != c.want {
				t.Errorf("TruncateRunes(%q, %d, %q) = %q, want %q", c.in, c.n, c.suffix, got, c.want)
			}
		})
	}
}
