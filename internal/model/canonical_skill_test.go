package model

import (
	"testing"

	"github.com/stretchr/testify/require"
)

// TestCanonicalSkillName pins the ONE normalisation the registry, the settings
// handler and the injection filter share. If the writer and the reader
// canonicalise differently, a silenced skill keeps being injected — the user's
// choice silently has no effect.
func TestCanonicalSkillName_TrimsCaseAndOneSlash(t *testing.T) {
	cases := map[string]string{
		"  Git-Commit  ": "git-commit",
		"/my-skill":      "my-skill",
		"/My_Skill/":     "my_skill/", // only ONE leading slash and whitespace are trimmed
		"":               "",
		"   ":            "",
		"//double":       "/double",
		"UPPER":          "upper",
	}
	for in, want := range cases {
		require.Equal(t, want, CanonicalSkillName(in), in)
	}
}

// TestNormalizeSkillNames covers the write side of the per-agent whitelist:
// names are canonicalised, blanks and duplicates drop, and the result is
// sorted so a save/load round-trip is stable.
func TestNormalizeSkillNames(t *testing.T) {
	require.Equal(t, []string{}, NormalizeSkillNames(nil), "empty input must marshal as []")

	got := NormalizeSkillNames([]string{"  Git-Commit ", "/my-skill", "MY-SKILL", "", "  "})
	require.Equal(t, []string{"git-commit", "my-skill"}, got)
}
