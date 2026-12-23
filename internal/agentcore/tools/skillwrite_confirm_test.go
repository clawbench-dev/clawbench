package tools

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// recordingConfirmer answers a scripted outcome and records what it was asked.
type recordingConfirmer struct {
	calls   []confirmCall
	allow   bool
	errText string
}

type confirmCall struct {
	sessionID, tool, title, detail string
}

func (c *recordingConfirmer) Request(_ context.Context, sessionID, tool, title, detail string) error {
	c.calls = append(c.calls, confirmCall{sessionID: sessionID, tool: tool, title: title, detail: detail})
	if c.allow {
		return nil
	}
	if c.errText != "" {
		return errors.New(c.errText)
	}
	return errors.New("用户拒绝执行此操作")
}

// TestSkillWrite_AsksUserBeforePatch pins that an interactive turn does not
// change a skill until the user allows it, and that a refusal leaves the file
// exactly as it was.
func TestSkillWrite_AsksUserBeforePatch(t *testing.T) {
	root := t.TempDir()
	s := managedSkill(t, root, "deploy", "---\nname: deploy\ndescription: Ship it.\n---\n\n- step\n")
	args := mustArgs(t, map[string]any{"name": "deploy", "old_string": "- step", "new_string": "- new step"})

	denied := &recordingConfirmer{allow: false}
	res := (SkillWriteTool{Lookup: staticLookup(s)}).Run(Env{SessionID: "sess-1", Confirm: denied}, args)
	if !res.IsError || !strings.Contains(res.Text, "未获用户确认") {
		t.Fatalf("a denied patch must be refused, got %q", res.Text)
	}
	if len(denied.calls) != 1 || denied.calls[0].tool != "skill_write" || denied.calls[0].title != "修改技能" ||
		denied.calls[0].sessionID != "sess-1" {
		t.Fatalf("the confirm card must name the tool, title and session: %+v", denied.calls)
	}
	if strings.Contains(skillBodyOf(t, s), "new step") {
		t.Fatal("the skill file must be untouched after the user denies the patch")
	}

	allowed := &recordingConfirmer{allow: true}
	res = (SkillWriteTool{Lookup: staticLookup(s)}).Run(Env{SessionID: "sess-1", Confirm: allowed}, args)
	if res.IsError {
		t.Fatalf("an allowed patch must land, got %q", res.Text)
	}
	if len(allowed.calls) != 1 {
		t.Fatalf("expected one confirm request, got %d", len(allowed.calls))
	}
	if !strings.Contains(skillBodyOf(t, s), "- new step") {
		t.Fatal("the allowed patch did not land")
	}
}

// TestSkillWriteCreate_DetailCarriesTheWholeBody pins that the confirm card
// body is not cut to a short preview: the user approves a skill by reading its
// Markdown body in the dialog (which renders Markdown and scrolls), so cutting
// it at 200 runes hid exactly the part being approved.
func TestSkillWriteCreate_DetailCarriesTheWholeBody(t *testing.T) {
	createDir := filepath.Join(t.TempDir(), "managed")
	tool := SkillWriteTool{Lookup: staticLookup(), AllowCreate: true, CreateDir: createDir}
	body := "## 步骤\n\n" + strings.Repeat("一条很长的步骤说明。", 60) + "\n\n- 最后一步"
	args := mustArgs(t, map[string]any{
		"name": "long-skill", "action": "create",
		"description": "A long skill",
		"body":        body,
	})
	confirmer := &recordingConfirmer{allow: true}
	res := tool.Run(Env{SessionID: "sess-4", Confirm: confirmer}, args)
	if res.IsError {
		t.Fatalf("create must succeed when allowed, got %q", res.Text)
	}
	if len(confirmer.calls) != 1 {
		t.Fatalf("expected one confirm request, got %d", len(confirmer.calls))
	}
	detail := confirmer.calls[0].detail
	if !strings.Contains(detail, "## 步骤") || !strings.Contains(detail, "最后一步") {
		t.Fatalf("the card body must carry the whole Markdown body, got %q", detail)
	}
	// Field lines are blank-line separated: Markdown renders one field per block.
	if !strings.Contains(detail, "\n\n正文：\n\n") {
		t.Fatalf("the body field must start its own Markdown block, got %q", detail)
	}
}

// TestSkillWriteCreate_AsksUserBeforeCreating pins the same gate on create: a
// refusal must not leave a half-created skill directory behind.
func TestSkillWriteCreate_AsksUserBeforeCreating(t *testing.T) {
	createDir := filepath.Join(t.TempDir(), "managed")
	tool := SkillWriteTool{
		Lookup:      staticLookup(),
		AllowCreate: true,
		CreateDir:   createDir,
	}
	args := mustArgs(t, map[string]any{
		"name": "release-win", "action": "create",
		"description": "Build the Windows client",
		"body":        "# Windows\n\n## 步骤\n\n1. run it\n",
	})
	path := filepath.Join(createDir, "release-win", "SKILL.md")

	denied := &recordingConfirmer{allow: false}
	res := tool.Run(Env{SessionID: "sess-2", Confirm: denied}, args)
	if !res.IsError || !strings.Contains(res.Text, "未获用户确认") {
		t.Fatalf("a denied create must be refused, got %q", res.Text)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("the skill must not be written when the user denies: stat err=%v", err)
	}

	allowed := &recordingConfirmer{allow: true}
	res = tool.Run(Env{SessionID: "sess-2", Confirm: allowed}, args)
	if res.IsError {
		t.Fatalf("an allowed create must succeed, got %q", res.Text)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("the allowed create must write the skill: %v", err)
	}
}
