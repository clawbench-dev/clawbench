package rag

import (
	"testing"
	"unicode/utf8"
)

func TestTextMatchPositions_Cases(t *testing.T) {
	for _, tc := range []struct {
		name     string
		query    string
		text     string
		minRuns  int
		wantRuns []MatchRange // checked exactly when non-nil
	}{
		{name: "english single term", query: "quick", text: "The quick brown fox", wantRuns: []MatchRange{{4, 9}}},
		{name: "english case insensitive", query: "Quick", text: "the quick brown fox", wantRuns: []MatchRange{{4, 9}}},
		{name: "english multiple terms", query: "quick brown", text: "The quick brown fox jumps quickly", minRuns: 2},
		{name: "chinese text", query: "数据库查询", text: "使用数据库查询进行全文检索", minRuns: 1},
		{name: "mixed cjk latin", query: "API错误", text: "处理API错误日志中的问题", minRuns: 1},
		{name: "no match", query: "xyz", text: "Hello world", wantRuns: []MatchRange{}},
		{name: "empty query", query: "", text: "text", wantRuns: []MatchRange{}},
		{name: "empty text", query: "query", text: "", wantRuns: []MatchRange{}},
		{name: "both empty", query: "", text: "", wantRuns: []MatchRange{}},
	} {
		positions := textMatchPositions(tc.query, tc.text)
		if tc.wantRuns != nil {
			if len(positions) != len(tc.wantRuns) {
				t.Fatalf("%s: got %v, want %v", tc.name, positions, tc.wantRuns)
			}
			for i := range tc.wantRuns {
				if positions[i] != tc.wantRuns[i] {
					t.Errorf("%s: position %d got %+v, want %+v", tc.name, i, positions[i], tc.wantRuns[i])
				}
			}
			continue
		}
		if len(positions) < tc.minRuns {
			t.Fatalf("%s: expected at least %d ranges, got %d", tc.name, tc.minRuns, len(positions))
		}
		n := utf8.RuneCountInString(tc.text)
		for _, mp := range positions {
			if mp.Start < 0 || mp.End > n || mp.Start >= mp.End {
				t.Errorf("%s: invalid range %+v (text has %d runes)", tc.name, mp, n)
			}
		}
	}
}

func TestTextMatchPositions_OverlappingRanges(t *testing.T) {
	positions := textMatchPositions("aa", "aaa")
	// "aa" matches at byte [0:2], then search continues from byte 2 where only "a" remains.
	// So only 1 match: [0:2] in rune offsets.
	if len(positions) != 1 {
		t.Fatalf("expected 1 range, got %d", len(positions))
	}
	if positions[0].Start != 0 || positions[0].End != 2 {
		t.Errorf("expected [0:2], got [%d:%d]", positions[0].Start, positions[0].End)
	}
}

func TestTextMatchPositions_WholeQueryFallback(t *testing.T) {
	// If segmented terms don't individually match but the whole query does,
	// the whole-query fallback should still highlight
	positions := textMatchPositions("error handling", "error handling in Go")
	if len(positions) == 0 {
		t.Fatal("expected match positions for whole query fallback")
	}
	// Should match "error" and "handling" at minimum
}

func TestTextMatchPositions_MultipleOccurrences(t *testing.T) {
	positions := textMatchPositions("test", "test one test two test")
	// "test" appears 3 times at non-overlapping positions
	if len(positions) != 3 {
		t.Errorf("expected 3 non-overlapping ranges, got %d", len(positions))
	}
}

func TestTextMatchPositions_MultipleNonOverlapping(t *testing.T) {
	positions := textMatchPositions("go", "go language and go tools")
	if len(positions) != 2 {
		t.Errorf("expected 2 non-overlapping ranges, got %d", len(positions))
	}
}

func TestMergeRanges(t *testing.T) {
	tests := []struct {
		name   string
		input  []MatchRange
		expect []MatchRange
	}{
		{"empty", nil, nil},
		{"single", []MatchRange{{1, 3}}, []MatchRange{{1, 3}}},
		{"adjacent", []MatchRange{{1, 3}, {3, 5}}, []MatchRange{{1, 5}}},
		{"overlapping", []MatchRange{{1, 4}, {2, 5}}, []MatchRange{{1, 5}}},
		{"disjoint", []MatchRange{{1, 3}, {5, 7}}, []MatchRange{{1, 3}, {5, 7}}},
		{"unsorted", []MatchRange{{5, 7}, {1, 3}}, []MatchRange{{1, 3}, {5, 7}}},
		{"triple_merge", []MatchRange{{1, 3}, {3, 5}, {5, 8}}, []MatchRange{{1, 8}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := mergeRanges(tt.input)
			if len(result) != len(tt.expect) {
				t.Fatalf("expected %v, got %v", tt.expect, result)
			}
			for i, r := range result {
				if r != tt.expect[i] {
					t.Errorf("position %d: expected %+v, got %+v", i, tt.expect[i], r)
				}
			}
		})
	}
}

func TestTextMatchPositionsExported(t *testing.T) {
	positions := TextMatchPositions("quick", "The quick brown fox")
	if len(positions) == 0 {
		t.Fatal("exported wrapper returned no positions")
	}
}
