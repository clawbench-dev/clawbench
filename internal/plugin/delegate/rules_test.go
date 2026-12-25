package delegate

import (
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/stretchr/testify/require"
)

func TestGroupRulesFollowLeadSnapshot(t *testing.T) {
	_, pid, g := setup(t)
	const rules = "执行和验收拆成两个任务，由不同智能体负责。\n验收通过后再汇报。"
	g.Rules = "  " + rules + "\n"
	g.Members[0].Brief = strings.Repeat("职责", 1200)
	require.NoError(t, saveGroup(&g, pid))
	require.Equal(t, rules, g.Rules)
	sid := lead(t, pid, g)
	memberID, err := openMemberSession(sid, pid, g.Members[0].ID)
	require.NoError(t, err)
	require.Empty(t, LeadPrompt(memberID))
	g.Rules = "  "
	require.NoError(t, saveGroup(&g, pid))
	require.NotContains(t, LeadPrompt(lead(t, pid, g)), "分组设定的协作规则")
	require.NoError(t, editMember(sid, pid, g.Members[1]))
	prompt := LeadPrompt(sid)
	require.Equal(t, 1, strings.Count(prompt, rules))
	require.Contains(t, prompt, "Reviewer")
	require.LessOrEqual(t, utf8.RuneCountInString(prompt), 1200)
}
