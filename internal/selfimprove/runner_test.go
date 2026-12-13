package selfimprove

import (
	"testing"

	"clawbench/internal/model"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestParseProposals_FencedJSON(t *testing.T) {
	raw := "好的，结果如下：\n```json\n{\"suggestions\":[{\"skill\":\"dev\",\"section\":\"测试\",\"problem\":\"缺\",\"desired\":\"补\",\"evidence\":\"12/13\",\"confidence\":\"fact\"}]}\n```"
	got, err := parseProposals(raw)
	require.NoError(t, err)
	require.Len(t, got, 1)
	assert.Equal(t, "dev", got[0].Skill)
}

func TestParseProposals_RejectsGarbage(t *testing.T) {
	_, err := parseProposals("这不是 JSON")
	assert.Error(t, err)
}

func TestNormalizeProposal_Rules(t *testing.T) {
	skills := []ManagedSkill{{Name: "dev", Scope: ScopeProject, ProjectID: 3}}
	cfg := model.SelfImproveConfig{AllowCrossProject: true, AllowPromoteGlobal: false}

	ok := proposal{Skill: "dev", Section: "测试", Problem: "缺", Desired: "补", Evidence: "12/13 对话", Confidence: "fact"}
	got, accepted := normalizeProposal(ok, 3, skills, cfg)
	require.True(t, accepted)
	assert.Equal(t, ScopeProject, got.Scope, "global must be downgraded unless promotion is allowed")
	assert.Equal(t, ConfidenceFact, got.Confidence)

	// Missing evidence is rejected: a rule with no pointer to a turn is exactly
	// what must never be written.
	noEvidence := ok
	noEvidence.Evidence = " "
	_, accepted = normalizeProposal(noEvidence, 3, skills, cfg)
	assert.False(t, accepted)

	// Unknown skill is rejected when creation is off.
	unknown := ok
	unknown.Skill = "does-not-exist"
	_, accepted = normalizeProposal(unknown, 3, skills, cfg)
	assert.False(t, accepted)

	// A bad name is rejected even when creation is on.
	cfg.AllowCreateSkill = true
	bad := ok
	bad.Skill = "../evil"
	bad.NewSkill = &struct {
		Name        string `json:"name"`
		Description string `json:"description"`
	}{Name: "../evil", Description: "x"}
	_, accepted = normalizeProposal(bad, 3, skills, cfg)
	assert.False(t, accepted)
}

func TestNormalizeProposal_GlobalAllowed(t *testing.T) {
	skills := []ManagedSkill{{Name: "dev", Scope: ScopeProject, ProjectID: 3}}
	cfg := model.SelfImproveConfig{AllowCrossProject: true, AllowPromoteGlobal: true}
	p := proposal{Skill: "dev", Scope: "global", Section: "沟通", Problem: "太术语", Desired: "用白话", Evidence: "用户说过", Confidence: "fact"}
	got, accepted := normalizeProposal(p, 3, skills, cfg)
	require.True(t, accepted)
	assert.Equal(t, ScopeGlobal, got.Scope)
}
