package selfimprove

import (
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"clawbench/internal/model"
)

func useTempDataDir(t *testing.T) string {
	t.Helper()
	orig := model.DataDir
	dir := t.TempDir()
	model.DataDir = dir
	t.Cleanup(func() { model.DataDir = orig })
	if err := EnsureDirs(); err != nil {
		t.Fatalf("EnsureDirs: %v", err)
	}
	return dir
}

func TestSuggestionCRUDAndFilters(t *testing.T) {
	useTempDataDir(t)
	base := time.Date(2026, 12, 14, 3, 0, 0, 0, time.UTC)

	sug := []Suggestion{
		{ID: "a", ProjectID: 1, Status: StatusPending, CreatedAt: base},
		{ID: "b", ProjectID: 1, Status: StatusAgreed, CreatedAt: base.Add(time.Minute)},
		{ID: "c", ProjectID: 2, Status: StatusPending, CreatedAt: base.Add(2 * time.Minute)},
	}
	for _, s := range sug {
		if err := SaveSuggestion(s); err != nil {
			t.Fatalf("SaveSuggestion(%s): %v", s.ID, err)
		}
	}

	got, ok, err := GetSuggestion("a")
	if err != nil || !ok {
		t.Fatalf("GetSuggestion(a) ok=%v err=%v", ok, err)
	}
	if got.ProjectID != 1 || got.Status != StatusPending {
		t.Fatalf("unexpected suggestion: %+v", got)
	}

	if _, ok, err := GetSuggestion("missing"); err != nil || ok {
		t.Fatalf("missing suggestion: ok=%v err=%v", ok, err)
	}

	// projectID=1, 所有状态；按 CreatedAt 降序。
	all1, _ := ListSuggestions(1, "")
	if len(all1) != 2 || all1[0].ID != "b" || all1[1].ID != "a" {
		t.Fatalf("ListSuggestions(1, \"\") = %+v", all1)
	}
	// 按状态过滤。
	pending, _ := ListSuggestions(-1, StatusPending)
	if len(pending) != 2 {
		t.Fatalf("pending count = %d", len(pending))
	}
	// 全项目。
	every, _ := ListSuggestions(-1, "")
	if len(every) != 3 {
		t.Fatalf("all count = %d", len(every))
	}

	counts, err := CountSuggestions(-1)
	if err != nil {
		t.Fatalf("CountSuggestions: %v", err)
	}
	if counts[StatusPending] != 2 || counts[StatusAgreed] != 1 {
		t.Fatalf("counts = %+v", counts)
	}
	counts1, _ := CountSuggestions(1)
	if counts1[StatusPending] != 1 || counts1[StatusAgreed] != 1 {
		t.Fatalf("counts project 1 = %+v", counts1)
	}

	if err := DeleteSuggestion("a"); err != nil {
		t.Fatalf("DeleteSuggestion: %v", err)
	}
	if _, ok, _ := GetSuggestion("a"); ok {
		t.Fatalf("a should be deleted")
	}
	// 重复删除是幂等的。
	if err := DeleteSuggestion("a"); err != nil {
		t.Fatalf("repeat delete: %v", err)
	}
}

func TestListSkipsCorruptButGetErrors(t *testing.T) {
	useTempDataDir(t)
	if err := SaveSuggestion(Suggestion{ID: "good", Status: StatusPending}); err != nil {
		t.Fatal(err)
	}
	// 直接写一个坏文件。
	bad := filepath.Join(suggestionsDir(), "bad.json")
	if err := os.WriteFile(bad, []byte("{not json"), 0o644); err != nil {
		t.Fatal(err)
	}
	list, err := ListSuggestions(-1, "")
	if err != nil {
		t.Fatalf("ListSuggestions: %v", err)
	}
	if len(list) != 1 || list[0].ID != "good" {
		t.Fatalf("list should skip corrupt: %+v", list)
	}
	if _, ok, err := GetSuggestion("bad"); err == nil || !ok {
		t.Fatalf("GetSuggestion(bad) should error, got ok=%v err=%v", ok, err)
	}
}

func TestPruneRejected(t *testing.T) {
	useTempDataDir(t)
	base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	for i := 0; i < 205; i++ {
		s := Suggestion{
			ID:        fmt.Sprintf("r%03d", i),
			Status:    StatusRejected,
			CreatedAt: base.Add(time.Duration(i) * time.Minute),
		}
		if err := SaveSuggestion(s); err != nil {
			t.Fatal(err)
		}
	}
	for i := 0; i < 3; i++ {
		s := Suggestion{ID: fmt.Sprintf("p%d", i), Status: StatusPending, CreatedAt: base}
		if err := SaveSuggestion(s); err != nil {
			t.Fatal(err)
		}
	}

	if err := PruneRejected(200); err != nil {
		t.Fatalf("PruneRejected: %v", err)
	}
	rejected, _ := ListSuggestions(-1, StatusRejected)
	if len(rejected) != 200 {
		t.Fatalf("rejected after prune = %d, want 200", len(rejected))
	}
	// 最旧的 5 条应被删掉，最新的 200 条保留。
	for i := 0; i < 5; i++ {
		if _, ok, _ := GetSuggestion(fmt.Sprintf("r%03d", i)); ok {
			t.Fatalf("r%03d should have been pruned", i)
		}
	}
	if _, ok, _ := GetSuggestion("r005"); !ok {
		t.Fatalf("r005 should be kept")
	}
	pending, _ := ListSuggestions(-1, StatusPending)
	if len(pending) != 3 {
		t.Fatalf("pending should be untouched, got %d", len(pending))
	}
}

func TestRecoverWriting(t *testing.T) {
	useTempDataDir(t)
	if err := SaveSuggestion(Suggestion{ID: "w", Status: StatusWriting, Error: "boom"}); err != nil {
		t.Fatal(err)
	}
	if err := SaveSuggestion(Suggestion{ID: "p", Status: StatusPending}); err != nil {
		t.Fatal(err)
	}
	if err := RecoverWriting(); err != nil {
		t.Fatalf("RecoverWriting: %v", err)
	}
	w, _, _ := GetSuggestion("w")
	if w.Status != StatusAgreed {
		t.Fatalf("writing should become agreed, got %s", w.Status)
	}
	if w.Error != "boom" {
		t.Fatalf("error should be preserved, got %q", w.Error)
	}
	p, _, _ := GetSuggestion("p")
	if p.Status != StatusPending {
		t.Fatalf("pending should be untouched, got %s", p.Status)
	}
}

func TestDraftsAcrossDaysAndSince(t *testing.T) {
	useTempDataDir(t)
	d1 := time.Date(2026, 12, 13, 10, 0, 0, 0, time.UTC)
	d2 := time.Date(2026, 12, 14, 9, 0, 0, 0, time.UTC)
	dr := []Draft{
		{At: d1, ProjectID: 7, SessionID: "s1"},
		{At: d1.Add(time.Hour), ProjectID: 7, SessionID: "s2"},
		{At: d2, ProjectID: 7, SessionID: "s3"},
		{At: d2, ProjectID: 8, SessionID: "other"},
	}
	for _, d := range dr {
		if err := AppendDraft(d); err != nil {
			t.Fatalf("AppendDraft: %v", err)
		}
	}

	all, err := ReadDrafts(7, time.Time{})
	if err != nil {
		t.Fatalf("ReadDrafts: %v", err)
	}
	if len(all) != 3 {
		t.Fatalf("project 7 drafts = %d, want 3", len(all))
	}
	// 升序。
	if !all[0].At.Equal(d1) || !all[2].At.Equal(d2) {
		t.Fatalf("drafts not in ascending order: %+v", all)
	}

	since, _ := ReadDrafts(7, d1.Add(30*time.Minute))
	if len(since) != 2 {
		t.Fatalf("since drafts = %d, want 2", len(since))
	}
	for _, d := range since {
		if d.At.Before(d1.Add(30 * time.Minute)) {
			t.Fatalf("draft before since returned: %+v", d)
		}
	}
	// 含边界：since 精确等于第一条 d1。
	inclusive, _ := ReadDrafts(7, d1)
	if len(inclusive) != 3 {
		t.Fatalf("inclusive since = %d, want 3", len(inclusive))
	}
}

func TestReadDraftsSkipsBadLines(t *testing.T) {
	useTempDataDir(t)
	at := time.Date(2026, 12, 14, 9, 0, 0, 0, time.UTC)
	if err := AppendDraft(Draft{At: at, ProjectID: 1, SessionID: "good1"}); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(draftDirFor(1), at.Format("2006-01-02")+".jsonl")
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	f.WriteString("{broken json\n")
	f.Close()
	if err := AppendDraft(Draft{At: at.Add(time.Second), ProjectID: 1, SessionID: "good2"}); err != nil {
		t.Fatal(err)
	}
	got, err := ReadDrafts(1, time.Time{})
	if err != nil {
		t.Fatalf("ReadDrafts: %v", err)
	}
	if len(got) != 2 || got[0].SessionID != "good1" || got[1].SessionID != "good2" {
		t.Fatalf("bad line should be skipped, got %+v", got)
	}
}

func TestRunStateRoundtripAndNever(t *testing.T) {
	useTempDataDir(t)
	st, err := LoadRunState()
	if err != nil {
		t.Fatalf("LoadRunState missing: %v", err)
	}
	if st.Status != "never" {
		t.Fatalf("missing state status = %q, want never", st.Status)
	}

	at := time.Date(2026, 12, 14, 3, 0, 0, 0, time.UTC)
	want := RunState{At: &at, Status: "ok", Suggestions: 5, Applied: 2, DurationMs: 1234}
	if err := SaveRunState(want); err != nil {
		t.Fatalf("SaveRunState: %v", err)
	}
	got, err := LoadRunState()
	if err != nil {
		t.Fatalf("LoadRunState: %v", err)
	}
	if got.Status != "ok" || got.Suggestions != 5 || got.Applied != 2 || got.DurationMs != 1234 || got.At == nil {
		t.Fatalf("roundtrip mismatch: %+v", got)
	}
}

func TestConcurrentSaveAndRead(t *testing.T) {
	useTempDataDir(t)
	const workers, each = 10, 20
	var wg sync.WaitGroup
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func(w int) {
			defer wg.Done()
			for i := 0; i < each; i++ {
				s := Suggestion{
					ID:     fmt.Sprintf("w%02d-%02d", w, i),
					Status: StatusPending,
				}
				if err := SaveSuggestion(s); err != nil {
					t.Errorf("SaveSuggestion: %v", err)
				}
			}
		}(w)
	}
	wg.Wait()

	all, err := ListSuggestions(-1, "")
	if err != nil {
		t.Fatalf("ListSuggestions: %v", err)
	}
	if len(all) != workers*each {
		t.Fatalf("concurrent saves = %d, want %d", len(all), workers*each)
	}
}
