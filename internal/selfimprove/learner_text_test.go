package selfimprove

import (
	"strings"
	"testing"

	"clawbench/internal/model"
	"clawbench/internal/skill"
)

// fullMessageText is what the exported transcript carries: the text, each tool
// call's name, its INPUT and its OUTPUT. The old path kept only the tool name
// and threw away exactly the part a skill has to record — what was run, against
// what, and what came back.

func TestFullMessageText_UserMessageIsPlainText(t *testing.T) {
	got := fullMessageText(SourceMessage{ID: 1, Role: "user", Content: "端口是多少"})
	if got != "端口是多少" {
		t.Fatalf("user content must be used verbatim, got %q", got)
	}
}

func TestFullMessageText_PlainTextAssistantRowIsUsedAsIs(t *testing.T) {
	// Assistant rows written before the blocks format (or by another client)
	// are plain text, not JSON — they must come through untouched.
	got := fullMessageText(SourceMessage{ID: 2, Role: "assistant", Content: "这是一段纯文本回复"})
	if got != "这是一段纯文本回复" {
		t.Fatalf("plain-text assistant content must be used as-is, got %q", got)
	}
}

func TestFullMessageText_DecodesBlocksJSON(t *testing.T) {
	content := `{"blocks":[{"type":"text","text":"先看看文件"},` +
		`{"type":"tool_use","name":"read","input":{"path":"go.mod"},"output":"module clawbench\n"}]}`
	got := fullMessageText(SourceMessage{ID: 3, Role: "assistant", Content: content})

	if !strings.Contains(got, "先看看文件") {
		t.Errorf("the text block must be kept, got %q", got)
	}
	if !strings.Contains(got, "工具 read") {
		t.Errorf("the tool name must be kept, got %q", got)
	}
	if !strings.Contains(got, `"path":"go.mod"`) {
		t.Errorf("the tool INPUT must be kept (that is what the old path dropped), got %q", got)
	}
	if !strings.Contains(got, "module clawbench") {
		t.Errorf("the tool OUTPUT must be kept, got %q", got)
	}
}

func TestFullMessageText_MarksFailedToolCalls(t *testing.T) {
	content := `{"blocks":[{"type":"tool_use","name":"bash","input":{"command":"false"},"output":"exit 1","status":"error"}]}`
	got := fullMessageText(SourceMessage{ID: 4, Role: "assistant", Content: content})
	if !strings.Contains(got, "（失败）") {
		t.Errorf("a failed tool call must be marked, got %q", got)
	}
}

func TestFullMessageText_SkipsEmptyAndNamelessBlocks(t *testing.T) {
	content := `{"blocks":[{"type":"text","text":"   "},` +
		`{"type":"tool_use","name":"","output":"orphan"},` +
		`{"type":"thinking","text":"内部思考"},` +
		`{"type":"text","text":"真正的话"}]}`
	got := fullMessageText(SourceMessage{ID: 5, Role: "assistant", Content: content})

	if strings.Contains(got, "orphan") {
		t.Errorf("a tool block with no name carries nothing usable, got %q", got)
	}
	if strings.Contains(got, "内部思考") {
		t.Errorf("thinking blocks are dropped on purpose, got %q", got)
	}
	if got != "真正的话" {
		t.Errorf("only the real text block should survive, got %q", got)
	}
}

func TestFullMessageText_ToolBlockWithoutInputOrOutput(t *testing.T) {
	// A tool call with neither input nor output still names the tool: that is
	// still a fact about what the session did.
	content := `{"blocks":[{"type":"tool_use","name":"glob"}]}`
	got := fullMessageText(SourceMessage{ID: 6, Role: "assistant", Content: content})
	if got != "[工具 glob]" {
		t.Errorf("a bare tool call must still name the tool, got %q", got)
	}
	if strings.Contains(got, "输入:") || strings.Contains(got, "输出:") {
		t.Errorf("empty input/output must not print empty sections, got %q", got)
	}
}

func TestFullMessageText_BlocksJoinWithOneNewline(t *testing.T) {
	content := `{"blocks":[{"type":"text","text":"第一段"},{"type":"text","text":"第二段"}]}`
	got := fullMessageText(SourceMessage{ID: 7, Role: "assistant", Content: content})
	if got != "第一段\n第二段" {
		t.Errorf("blocks must be joined with a single newline, got %q", got)
	}
}

func TestWriteBlock_SeparatesOnlyAfterTheFirst(t *testing.T) {
	var b strings.Builder
	writeBlock(&b, "one")
	if b.String() != "one" {
		t.Fatalf("the first block must not be preceded by a newline, got %q", b.String())
	}
	writeBlock(&b, "two")
	if b.String() != "one\ntwo" {
		t.Fatalf("later blocks must be separated by one newline, got %q", b.String())
	}
}

// SkillLookupFor offers ONLY the managed skills visible to this project: the
// loop may only change what it owns, so a user's own skill or a market install
// must never appear (that is also what keeps skill_write off them).
func TestSkillLookupFor_OnlyManagedSkillsOfThisProject(t *testing.T) {
	useTempDataDir(t)

	_, err := CreateManagedSkill(ScopeProject, 1, "proj-skill", "项目里的", "# 项目里的\n")
	if err != nil {
		t.Fatalf("create project skill: %v", err)
	}
	if _, err := CreateManagedSkill(ScopeGlobal, 0, "global-skill", "全局的", "# 全局的\n"); err != nil {
		t.Fatalf("create global skill: %v", err)
	}
	if _, err := CreateManagedSkill(ScopeProject, 2, "other-project", "别的项目的", "# 别的项目的\n"); err != nil {
		t.Fatalf("create other-project skill: %v", err)
	}

	lookup := SkillLookupFor(1)
	got := lookup()
	names := make(map[string]skill.Skill, len(got))
	for _, s := range got {
		names[s.Name] = s
	}
	if _, ok := names["proj-skill"]; !ok {
		t.Errorf("this project's managed skill must be offered, got %v", names)
	}
	if _, ok := names["global-skill"]; !ok {
		t.Errorf("the global managed skill is visible to every project, got %v", names)
	}
	if _, ok := names["other-project"]; ok {
		t.Errorf("another project's skill must not be offered, got %v", names)
	}
	// Every offered skill must be marked managed and carry the real path.
	for name, s := range names {
		if !s.Source.Managed {
			t.Errorf("%s must be marked Managed so skill_write accepts it", name)
		}
		if s.Path == "" {
			t.Errorf("%s must carry its on-disk path", name)
		}
		if s.Description == "" {
			t.Errorf("%s must carry its description", name)
		}
	}
}

func TestSkillLookupFor_EmptyWhenNothingIsManaged(t *testing.T) {
	useTempDataDir(t)
	if got := SkillLookupFor(1)(); len(got) != 0 {
		t.Errorf("no managed skills must answer an empty list, got %v", got)
	}
}

// skillWriterHook announces each write; there is no version history to record,
// so the session id is deliberately unused.
func TestSkillWriterHook_AnnouncesTheWrite(t *testing.T) {
	hook := skillWriterHook("session-1")
	if hook.Announce == nil {
		t.Fatal("the hook must install an Announce callback")
	}
	// Announcing must not panic or fail on any input.
	hook.Announce("wrote skill deploy")
}

var _ = model.ContentBlock{}
