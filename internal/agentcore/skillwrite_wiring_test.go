package agentcore

import (
	"testing"

	"clawbench/internal/agentcore/tools"
	"clawbench/internal/model"
	"clawbench/internal/skill"
)

// The skill tools are wired by the caller: a run with no skill source gets
// none of them, and skill_write only exists when the run is allowed to change
// managed skills. Both halves matter — advertising a write tool a turn is not
// allowed to use is the same failure as a rule the model was merely asked to
// follow.

func skillLookupForTest() tools.SkillLookup {
	return func() []skill.Skill {
		return []skill.Skill{{
			Name:   "deploy",
			Path:   "/tmp/self-improve/skills/global/deploy/SKILL.md",
			Source: skill.Source{Kind: skill.SourceUserDir, Label: "self-improve", Managed: true},
		}}
	}
}

// TestBuildTools_SkillWriteNeedsTheHook pins that skill_write appears only when
// the caller installed the writer hook.
func TestBuildTools_SkillWriteNeedsTheHook(t *testing.T) {
	t.Run("without the hook", func(t *testing.T) {
		r := &runner{spec: Spec{
			Client: &scriptedClient{},
			Policy: model.ToolPolicy{Allow: []string{model.CapFSRead}},
			Skills: skillLookupForTest(),
		}}
		r.buildTools()
		if r.toolIndex["skill_read"] == nil {
			t.Fatalf("skill_read must be present, got %v", r.availableToolNames())
		}
		if r.toolIndex["skill_write"] != nil {
			t.Fatal("skill_write must not exist without a writer hook: that run may not edit skills")
		}
	})

	t.Run("with the hook", func(t *testing.T) {
		r := &runner{spec: Spec{
			Client:     &scriptedClient{},
			Policy:     model.ToolPolicy{Allow: []string{model.CapFSRead}},
			Skills:     skillLookupForTest(),
			SkillWrite: &tools.SkillWriter{},
		}}
		r.buildTools()
		if r.toolIndex["skill_write"] == nil {
			t.Fatalf("skill_write must be present when the hook is installed, got %v", r.availableToolNames())
		}
	})

	t.Run("no skill source at all", func(t *testing.T) {
		r := &runner{spec: Spec{
			Client:     &scriptedClient{},
			Policy:     model.ToolPolicy{Allow: []string{model.CapFSRead}},
			SkillWrite: &tools.SkillWriter{},
		}}
		r.buildTools()
		for _, name := range []string{"skill_list", "skill_read", "skill_write"} {
			if r.toolIndex[name] != nil {
				t.Fatalf("%s must not exist when the run has no skill source, got %v", name, r.availableToolNames())
			}
		}
	})
}

// TestBuildTools_SkillReadAndWriteShareTheMarks pins that the two tools share
// one read-mark set. If they each got their own, "read before write" could
// never be satisfied.
func TestBuildTools_SkillReadAndWriteShareTheMarks(t *testing.T) {
	r := &runner{spec: Spec{
		Client:     &scriptedClient{},
		Policy:     model.ToolPolicy{Allow: []string{model.CapFSRead}},
		Skills:     skillLookupForTest(),
		SkillWrite: &tools.SkillWriter{},
	}}
	r.buildTools()

	read, ok := r.toolIndex["skill_read"].(tools.SkillReadTool)
	if !ok {
		t.Fatalf("skill_read is not the expected tool type: %T", r.toolIndex["skill_read"])
	}
	write, ok := r.toolIndex["skill_write"].(tools.SkillWriteTool)
	if !ok {
		t.Fatalf("skill_write is not the expected tool type: %T", r.toolIndex["skill_write"])
	}
	if read.Marks == nil || write.ReadMarks == nil {
		t.Fatal("both tools must carry a read-mark set")
	}
	if read.Marks != write.ReadMarks {
		t.Fatal("skill_read and skill_write must share ONE mark set, not two")
	}
}

// TestBuildTools_SkillWriteCreateDirReachesTheTool pins the wiring of the
// directory a new skill is written into. The tool no longer infers it from an
// existing managed skill (an empty library could never get its first skill), so
// the spec has to carry it all the way to the tool.
func TestBuildTools_SkillWriteCreateDirReachesTheTool(t *testing.T) {
	dir := "/tmp/self-improve/skills/p7"
	r := &runner{spec: Spec{
		Client:              &scriptedClient{},
		Policy:              model.ToolPolicy{Allow: []string{model.CapFSRead}},
		Skills:              skillLookupForTest(),
		SkillWrite:          &tools.SkillWriter{},
		SkillWriteCreate:    true,
		SkillWriteCreateDir: dir,
	}}
	r.buildTools()

	write, ok := r.toolIndex["skill_write"].(tools.SkillWriteTool)
	if !ok {
		t.Fatalf("skill_write is not the expected tool type: %T", r.toolIndex["skill_write"])
	}
	if write.CreateDir != dir {
		t.Fatalf("skill_write must carry the configured create dir, got %q", write.CreateDir)
	}
	if !write.AllowCreate {
		t.Fatal("skill_write must carry the create switch")
	}
}
