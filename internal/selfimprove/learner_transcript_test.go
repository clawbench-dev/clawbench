package selfimprove

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"clawbench/internal/model"
)

// The exported transcript is the input the learning agent reads. It is a
// TEMPORARY file that contains whatever the conversation contained (secrets
// included), so its lifecycle — create, read, remove, sweep leftovers — is part
// of the feature's safety, not an implementation detail.

func TestTranscriptPath_RefusesAMalformedSessionID(t *testing.T) {
	useTempDataDir(t)
	// The id becomes a file name, so anything that could escape transcripts/ is
	// refused outright rather than producing a path outside it.
	for _, bad := range []string{"", "../etc/passwd", "a/b", "with space", strings.Repeat("x", 200)} {
		if got := TranscriptPath(bad); got != "" {
			t.Errorf("TranscriptPath(%q) = %q, want empty", bad, got)
		}
	}
	got := TranscriptPath("sess-1_ok")
	if got == "" {
		t.Fatal("a well-formed id must resolve to a path")
	}
	if filepath.Dir(got) != filepath.Join(Root(), "transcripts") {
		t.Errorf("the transcript must live under transcripts/, got %q", got)
	}
}

func TestExportTranscript_WritesOneLinePerMessage(t *testing.T) {
	useTempDataDir(t)
	msgs := []SourceMessage{
		{ID: 1, Role: "user", Content: "端口是多少"},
		// A blank message renders to nothing and must be skipped, not written as
		// an empty line.
		{ID: 2, Role: "user", Content: "   "},
		{ID: 3, Role: "assistant", Content: "服务端口是 20000。"},
	}
	path, count, err := ExportTranscript("sess-1", msgs)
	if err != nil {
		t.Fatalf("ExportTranscript: %v", err)
	}
	if count != 2 {
		t.Errorf("count = %d, want 2 rendered messages", count)
	}
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read transcript: %v", err)
	}
	body := string(b)
	if !strings.Contains(body, "=== [#1] 用户 ===") {
		t.Errorf("the user line must carry the id and the role label, got %q", body)
	}
	if !strings.Contains(body, "=== [#3] 助手 ===") {
		t.Errorf("the assistant line must carry the id and the role label, got %q", body)
	}
	if !strings.Contains(body, "端口是多少") || !strings.Contains(body, "服务端口是 20000。") {
		t.Errorf("both message bodies must be in the export, got %q", body)
	}
}

// The file holds whatever the conversation held, so it must not be world
// readable.
func TestExportTranscript_WritesAOwnerOnlyFile(t *testing.T) {
	useTempDataDir(t)
	path, _, err := ExportTranscript("sess-1", []SourceMessage{{ID: 1, Role: "user", Content: "x"}})
	if err != nil {
		t.Fatalf("ExportTranscript: %v", err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat transcript: %v", err)
	}
	if runtime.GOOS == "windows" {
		// Windows 没有 POSIX 权限位：Go 的 perm 只是只读位映射，0600 会读回 0666。
		// 这条断言在那里没有意义，跳过而不是把权限写成另一个「看起来通过」的值。
		t.Skip("POSIX permission bits are not modeled on Windows")
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Errorf("transcript mode = %o, want 0600 (it can contain secrets)", perm)
	}
}

func TestExportTranscript_RefusesAMalformedID(t *testing.T) {
	useTempDataDir(t)
	if _, _, err := ExportTranscript("../evil", []SourceMessage{{ID: 1, Role: "user", Content: "x"}}); err == nil {
		t.Fatal("a malformed session id must be refused")
	}
}

// RemoveTranscript deletes the export; removing one that is already gone is a
// no-op (the pass may die between the export and the removal).
func TestRemoveTranscript_RemovesAndToleratesAMissingFile(t *testing.T) {
	useTempDataDir(t)
	path, _, err := ExportTranscript("sess-1", []SourceMessage{{ID: 1, Role: "user", Content: "x"}})
	if err != nil {
		t.Fatalf("ExportTranscript: %v", err)
	}
	RemoveTranscript("sess-1")
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Errorf("the transcript must be removed, stat err = %v", err)
	}
	// Removing it again must not panic or warn.
	RemoveTranscript("sess-1")
	// A malformed id is a no-op too.
	RemoveTranscript("../evil")
}

// cleanupTranscripts sweeps every leftover export from a pass that died before
// it could delete its own, but leaves directories alone.
func TestCleanupTranscripts_SweepsLeftoverFiles(t *testing.T) {
	useTempDataDir(t)
	dir := filepath.Join(Root(), "transcripts")
	if err := os.MkdirAll(filepath.Join(dir, "a-directory"), 0o700); err != nil {
		t.Fatalf("prepare dir: %v", err)
	}
	leftover := filepath.Join(dir, "stale-session.txt")
	if err := os.WriteFile(leftover, []byte("left over"), 0o600); err != nil {
		t.Fatalf("prepare leftover: %v", err)
	}

	cleanupTranscripts()

	if _, err := os.Stat(leftover); !os.IsNotExist(err) {
		t.Errorf("a leftover transcript must be swept, stat err = %v", err)
	}
	// The directory itself must survive: sweeping it would remove the folder the
	// next pass writes into.
	if _, err := os.Stat(filepath.Join(dir, "a-directory")); err != nil {
		t.Errorf("a directory inside transcripts/ must be left alone: %v", err)
	}
}

// cleanupTranscripts before any transcript directory exists must be a no-op:
// the first pass of a fresh install calls it.
func TestCleanupTranscripts_ToleratesAMissingDirectory(t *testing.T) {
	useTempDataDir(t)
	if err := os.RemoveAll(filepath.Join(Root(), "transcripts")); err != nil {
		t.Fatalf("prepare: %v", err)
	}
	cleanupTranscripts()
}

// when() is the positive form of the conditional sentence in the prompt: the
// first version used a negated helper and read as the opposite of what was
// meant, so both directions are pinned.
func TestWhen_ReturnsTextOnlyWhenTheSwitchIsOn(t *testing.T) {
	if got := when(true, "读 AGENTS.md"); got != "读 AGENTS.md" {
		t.Errorf("when(true) = %q, want the text", got)
	}
	if got := when(false, "读 AGENTS.md"); got != "" {
		t.Errorf("when(false) = %q, want empty", got)
	}
}

// The system prompt must include the project-context sentence ONLY when the
// setting is on, and the create-skill sentence ONLY when creation is allowed.
// Getting this backwards was a real bug (one sentence never appeared, the other
// appeared only with the feature off).
func TestLearnerSystemPrompt_HonoursEachSwitch(t *testing.T) {
	both := learnerSystemPrompt(model.SelfImproveConfig{ProjectContext: true, AllowCreateSkill: true})
	if !strings.Contains(both, "AGENTS.md") {
		t.Errorf("project context must be offered when the switch is on: %q", both)
	}
	if !strings.Contains(both, "可以新建技能") {
		t.Errorf("create-skill must be offered when it is allowed: %q", both)
	}

	neither := learnerSystemPrompt(model.SelfImproveConfig{})
	if strings.Contains(neither, "AGENTS.md") {
		t.Errorf("project context must not be offered when the switch is off: %q", neither)
	}
	if strings.Contains(neither, "可以新建技能") {
		t.Errorf("create-skill must not be offered when it is off: %q", neither)
	}
}

// transcriptLine renders one message with its id and role label; an empty body
// renders to nothing so it is not written into the file.
func TestTranscriptLine_LabelsAndSkipsEmpty(t *testing.T) {
	user := transcriptLine(SourceMessage{ID: 7, Role: "user", Content: "端口是多少"})
	if !strings.Contains(user, "[#7]") || !strings.Contains(user, "用户") {
		t.Errorf("the user line must carry the id and the label, got %q", user)
	}
	if !strings.Contains(user, "端口是多少") {
		t.Errorf("the body must be in the line, got %q", user)
	}

	assistant := transcriptLine(SourceMessage{ID: 8, Role: "assistant", Content: `{"blocks":[{"type":"text","text":"回复"}]}`})
	if !strings.Contains(assistant, "助手") {
		t.Errorf("the assistant line must carry its label, got %q", assistant)
	}

	empty := transcriptLine(SourceMessage{ID: 9, Role: "user", Content: "   "})
	if empty != "" {
		t.Errorf("an empty message must render to nothing, got %q", empty)
	}
}
