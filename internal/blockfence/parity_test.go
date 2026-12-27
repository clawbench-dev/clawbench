package blockfence

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

// corpus is the shared Go/TS fixture. The TypeScript mirror
// (web/src/utils/__tests__/blockFenceParity.test.ts) reads the same file, so
// both implementations are pinned to identical results.
//
// The two implementations (internal/blockfence Go / web/src/utils/blockFence.ts)
// are hand-written mirrors: a fence rule changed on one side only would make a
// block visible to one half of the app and invisible to the other (a cb-card
// the backend recognises but the chat never renders, or a cb-schedule the
// engine strips but the frontend still shows).
type corpus struct {
	Cases []struct {
		Name     string `json:"name"`
		Text     string `json:"text"`
		Language string `json:"language"`
		Want     []struct {
			Start   int             `json:"start"`
			End     int             `json:"end"`
			Raw     string          `json:"raw"`
			Content string          `json:"content"`
			Name    string          `json:"name"`
			Valid   bool            `json:"valid"`
			Data    json.RawMessage `json:"data"`
		} `json:"want"`
	} `json:"cases"`
	ReplaceCases []struct {
		Name        string `json:"name"`
		Text        string `json:"text"`
		Language    string `json:"language"`
		HitName     string `json:"hitName"`
		Replacement string `json:"replacement"`
		Want        string `json:"want"`
	} `json:"replaceCases"`
}

func loadParityCorpus(t *testing.T) corpus {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", "parity_corpus.json"))
	if err != nil {
		t.Fatalf("read parity corpus: %v", err)
	}
	var c corpus
	if err := json.Unmarshal(data, &c); err != nil {
		t.Fatalf("parse parity corpus: %v", err)
	}
	if len(c.Cases) == 0 {
		t.Fatal("parity corpus must not be empty")
	}
	if len(c.ReplaceCases) == 0 {
		t.Fatal("parity corpus must have replace cases")
	}
	return c
}

func TestParityCorpus(t *testing.T) {
	c := loadParityCorpus(t)
	for _, tc := range c.Cases {
		t.Run(tc.Name, func(t *testing.T) {
			blocks := Scan(tc.Text, tc.Language)
			if len(blocks) != len(tc.Want) {
				t.Fatalf("got %d blocks, want %d: %+v", len(blocks), len(tc.Want), blocks)
			}
			for i, w := range tc.Want {
				b := blocks[i]
				// start/end in the corpus are Go byte offsets; the TS mirror
				// checks its own (UTF-16) span slices to the same raw text.
				if b.Start != w.Start || b.End != w.End {
					t.Errorf("block %d span = [%d,%d), want [%d,%d)", i, b.Start, b.End, w.Start, w.End)
				}
				if b.Start < 0 || b.End > len(tc.Text) || tc.Text[b.Start:b.End] != b.Raw {
					t.Errorf("block %d span [%d,%d) does not slice to raw %q", i, b.Start, b.End, b.Raw)
				}
				if b.Raw != w.Raw {
					t.Errorf("block %d raw = %q, want %q", i, b.Raw, w.Raw)
				}
				if b.Content != w.Content {
					t.Errorf("block %d content = %q, want %q", i, b.Content, w.Content)
				}
				if b.Name != w.Name {
					t.Errorf("block %d name = %q, want %q", i, b.Name, w.Name)
				}
				if b.Valid != w.Valid {
					t.Errorf("block %d valid = %v, want %v (reason=%q)", i, b.Valid, w.Valid, b.Reason)
				}
				if len(w.Data) == 0 || string(w.Data) == "null" {
					if b.Data != nil {
						t.Errorf("block %d data = %s, want none", i, b.Data)
					}
					continue
				}
				var gotObj, wantObj any
				if err := json.Unmarshal(b.Data, &gotObj); err != nil {
					t.Errorf("block %d data is not valid JSON: %v", i, err)
					continue
				}
				if err := json.Unmarshal(w.Data, &wantObj); err != nil {
					t.Fatalf("corpus data is not valid JSON: %v", err)
				}
				if !reflect.DeepEqual(gotObj, wantObj) {
					t.Errorf("block %d data = %v, want %v", i, gotObj, wantObj)
				}
			}
		})
	}
}

func TestParityReplace(t *testing.T) {
	c := loadParityCorpus(t)
	for _, tc := range c.ReplaceCases {
		t.Run(tc.Name, func(t *testing.T) {
			got := Replace(tc.Text, tc.Language, func(b Block) bool { return b.Name == tc.HitName }, func(Block) string { return tc.Replacement })
			if got != tc.Want {
				t.Errorf("replace = %q, want %q", got, tc.Want)
			}
		})
	}
}
