package service

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"clawbench/internal/agentcore/tools"
	"clawbench/internal/model"
	"clawbench/internal/selfimprove"
	"clawbench/internal/testfixtures"
)

// The learning pass has to be able to put the FIRST skill into an empty managed
// library, and it has to report what it wrote.
//
// Both were broken and both looked the same from the outside ("整理跑完了，什么都没产出"):
//   - skill_write's create path derived the target directory from an existing
//     managed skill, so an empty library could never receive one;
//   - the adapter never filled the outcome counters, so the pass log printed
//     skills=0 memories=0 even when the agent had written something.
//
// The two tests below drive a real built-in-agent run against a scripted
// endpoint: the tool call has to actually reach the disk, and the counter has to
// come from the tool call rather than from the model's own claim.

// withSelfImproveDataDir points the self-improve store at a temp data directory.
func withSelfImproveDataDir(t *testing.T) {
	t.Helper()
	orig := model.DataDir
	model.DataDir = t.TempDir()
	t.Cleanup(func() { model.DataDir = orig })
	// Project skills live under the project directory; there is no project
	// table here, so map project 1 to a directory under the temp data dir.
	selfimprove.SetProjectPathResolver(func(id int64) (string, bool) {
		if id <= 0 {
			return "", false
		}
		return filepath.Join(model.DataDir, "projects", fmt.Sprintf("p%d", id)), true
	})
	t.Cleanup(func() { selfimprove.SetProjectPathResolver(nil) })
}

// TestLearn_CreatesTheFirstManagedSkill pins the fix: with no managed skill on
// disk at all, the create call writes one into the configured scope directory
// and it is then visible to the same listing the panel and injection use.
func TestLearn_CreatesTheFirstManagedSkill(t *testing.T) {
	withSelfImproveDataDir(t)

	var round atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		if round.Add(1) == 1 {
			// The model asks for a new skill. Everything the tool needs is in
			// the arguments: name, description, body.
			_, _ = io.WriteString(w, `data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"c1",`+
				`"function":{"name":"skill_write","arguments":"{\"name\":\"release-notes\",\"action\":\"create\",`+
				`\"description\":\"How to write release notes.\",\"body\":\"# Release notes\\n\\n## 步骤\\n\\n1. group by user-visible change\"}"}}]}}]}`+"\n\n")
			_, _ = io.WriteString(w, "data: [DONE]\n\n")
			return
		}
		_, _ = io.WriteString(w, `data: {"choices":[{"delta":{"content":"新建了 release-notes"}}]}`+"\n\n")
		_, _ = io.WriteString(w, "data: [DONE]\n\n")
	}))
	defer srv.Close()
	testfixtures.WithBuiltinAgent(t, srv.URL, model.ToolPolicy{Allow: []string{model.CapFSRead, model.CapFSWrite}})

	createDir := selfimprove.ManagedScopeDir(selfimprove.ScopeProject, 1)
	out, err := NewSelfImproveLearner().Learn(context.Background(), selfimprove.LearnSpec{
		SystemPrompt:     "你是整理智能体",
		Prompt:           "读这个文件",
		WorkDir:          t.TempDir(),
		AllowedPaths:     []string{createDir},
		SessionID:        "s1",
		ProjectID:        1,
		Skills:           selfimprove.SkillLookupFor(1), // nothing managed yet
		SkillWriter:      skillWriterForTest(),
		AllowCreateSkill: true,
		CreateDir:        createDir,
		MemoryStore:      selfimprove.NewMemoryToolStore(),
		MemoryScope:      string(selfimprove.ScopeProject),
	})
	if err != nil {
		t.Fatalf("learn failed: %v", err)
	}

	path := filepath.Join(createDir, "release-notes", "SKILL.md")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("the first managed skill was not written at %s: %v", path, err)
	}
	if !strings.Contains(string(data), "name: release-notes") {
		t.Fatalf("the new skill looks wrong: %s", data)
	}
	// And it is findable: the listing the panel and the injected table read.
	managed, err := selfimprove.ListManagedSkills(1)
	if err != nil {
		t.Fatalf("list failed: %v", err)
	}
	if len(managed) != 1 || managed[0].Name != "release-notes" {
		t.Fatalf("the new skill must show up in the managed listing, got %+v", managed)
	}
	if out.SkillsWritten != 1 {
		t.Fatalf("the outcome must report one skill written, got %d", out.SkillsWritten)
	}
	if out.Rounds == 0 || out.ToolCalls == 0 {
		t.Fatalf("the outcome must carry the run's counters, got rounds=%d toolCalls=%d", out.Rounds, out.ToolCalls)
	}
}

// TestLearn_CountsOnlySuccessfulWrites pins that a refused write is not counted.
//
// A skill_write that the tool refused (here: create with allow_create_skill
// off) is the guard working, not a change to the library. Counting it would put
// a number in the pass log that the disk does not agree with.
func TestLearn_CountsOnlySuccessfulWrites(t *testing.T) {
	withSelfImproveDataDir(t)

	var round atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		if round.Add(1) == 1 {
			_, _ = io.WriteString(w, `data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"c1",`+
				`"function":{"name":"skill_write","arguments":"{\"name\":\"release-notes\",\"action\":\"create\",`+
				`\"description\":\"How to write release notes.\",\"body\":\"# Release notes\\n\\n## 步骤\\n\\n1. group by user-visible change\"}"}}]}}]}`+"\n\n")
			_, _ = io.WriteString(w, "data: [DONE]\n\n")
			return
		}
		_, _ = io.WriteString(w, `data: {"choices":[{"delta":{"content":"没法新建"}}]}`+"\n\n")
		_, _ = io.WriteString(w, "data: [DONE]\n\n")
	}))
	defer srv.Close()
	testfixtures.WithBuiltinAgent(t, srv.URL, model.ToolPolicy{Allow: []string{model.CapFSRead, model.CapFSWrite}})

	createDir := selfimprove.ManagedScopeDir(selfimprove.ScopeProject, 1)
	out, err := NewSelfImproveLearner().Learn(context.Background(), selfimprove.LearnSpec{
		SystemPrompt:     "你是整理智能体",
		Prompt:           "读这个文件",
		WorkDir:          t.TempDir(),
		AllowedPaths:     []string{createDir},
		SessionID:        "s1",
		ProjectID:        1,
		Skills:           selfimprove.SkillLookupFor(1),
		SkillWriter:      skillWriterForTest(),
		AllowCreateSkill: false, // the guard that refuses the call
		CreateDir:        createDir,
		MemoryStore:      selfimprove.NewMemoryToolStore(),
		MemoryScope:      string(selfimprove.ScopeProject),
	})
	if err != nil {
		t.Fatalf("learn failed: %v", err)
	}
	if out.SkillsWritten != 0 {
		t.Fatalf("a refused write must not be counted, got %d", out.SkillsWritten)
	}
	if _, err := os.Stat(filepath.Join(createDir, "release-notes")); err == nil {
		t.Fatal("the refused create must not have written anything")
	}
}

// skillWriterForTest is the same announce-only hook the loop installs.
func skillWriterForTest() tools.SkillWriter {
	return tools.SkillWriter{Announce: func(string) {}}
}

// The max_skill_writes setting caps how many skill writes one pass may land:
// with the cap at 1, a second create is refused by the tool and nothing is
// written for it.
func TestLearn_MaxSkillWritesCapsWrites(t *testing.T) {
	withSelfImproveDataDir(t)
	orig := model.ConfigInstance.SelfImprove
	t.Cleanup(func() { model.ConfigInstance.SelfImprove = orig })
	model.ConfigInstance.SelfImprove.MaxSkillWrites = 1

	var round atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		switch round.Add(1) {
		case 1:
			_, _ = io.WriteString(w, `data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"c1",`+
				`"function":{"name":"skill_write","arguments":"{\"name\":\"first-skill\",\"action\":\"create\",`+
				`\"description\":\"First.\",\"body\":\"# First\\n\\n## 步骤\\n\\n1. one\"}"}}]}}]}`+"\n\n")
		case 2:
			_, _ = io.WriteString(w, `data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"c2",`+
				`"function":{"name":"skill_write","arguments":"{\"name\":\"second-skill\",\"action\":\"create\",`+
				`\"description\":\"Second.\",\"body\":\"# Second\\n\\n## 步骤\\n\\n1. two\"}"}}]}}]}`+"\n\n")
		default:
			_, _ = io.WriteString(w, `data: {"choices":[{"delta":{"content":"done"}}]}`+"\n\n")
		}
		_, _ = io.WriteString(w, "data: [DONE]\n\n")
	}))
	defer srv.Close()
	testfixtures.WithBuiltinAgent(t, srv.URL, model.ToolPolicy{Allow: []string{model.CapFSRead, model.CapFSWrite}})

	createDir := selfimprove.ManagedScopeDir(selfimprove.ScopeProject, 1)
	out, err := NewSelfImproveLearner().Learn(context.Background(), selfimprove.LearnSpec{
		SystemPrompt:     "你是整理智能体",
		Prompt:           "读这个文件",
		WorkDir:          t.TempDir(),
		AllowedPaths:     []string{createDir},
		SessionID:        "s1",
		ProjectID:        1,
		Skills:           selfimprove.SkillLookupFor(1),
		SkillWriter:      skillWriterForTest(),
		AllowCreateSkill: true,
		CreateDir:        createDir,
		MemoryStore:      selfimprove.NewMemoryToolStore(),
		MemoryScope:      string(selfimprove.ScopeProject),
	})
	if err != nil {
		t.Fatalf("learn failed: %v", err)
	}
	if out.SkillsWritten != 1 {
		t.Fatalf("the cap must allow exactly one skill write, got %d", out.SkillsWritten)
	}
	if _, err := os.Stat(filepath.Join(createDir, "second-skill")); err == nil {
		t.Fatal("the write past max_skill_writes must be refused")
	}
}

func TestSelfImproveMaxInputTokens(t *testing.T) {
	cases := []struct {
		configured, window, want int
	}{
		{0, 0, 0},
		{0, 128000, 96000},
		{0, 2000000, 600000},
		{5000, 128000, 5000},
	}
	for _, c := range cases {
		if got := selfImproveMaxInputTokens(c.configured, c.window); got != c.want {
			t.Errorf("selfImproveMaxInputTokens(%d, %d) = %d, want %d", c.configured, c.window, got, c.want)
		}
	}
}

func TestSelfImproveModelWindowFallsBackForUnknownModel(t *testing.T) {
	// A provider-scoped id the catalog does not know (custom endpoint / stale
	// catalog) must not resolve to 0: that silently disabled compaction.
	if got := selfImproveModelWindow("p999:totally-unknown-model"); got != selfImproveDefaultContextWindow {
		t.Fatalf("selfImproveModelWindow(unknown) = %d, want %d", got, selfImproveDefaultContextWindow)
	}
}
