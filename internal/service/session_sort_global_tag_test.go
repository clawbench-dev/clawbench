package service_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"clawbench/internal/model"
	"clawbench/internal/service"
	"clawbench/internal/store"
)

func tagIDsOf(sessions []model.ChatSession) []string {
	out := make([]string, 0, len(sessions))
	for _, s := range sessions {
		out = append(out, s.ID)
	}
	return out
}

// TestGlobalList_TagFilterAndInUseTags covers the global list's tag filter:
// sessions in ANY project can be narrowed by a tag (global tag, or a project
// tag of that session's own project), and the chip list counts every project.
func TestGlobalList_TagFilterAndInUseTags(t *testing.T) {
	setupDB(t)
	projA, projB := "/test/global-tag-a", "/test/global-tag-b"

	a1 := helperCreateSession(t, projA, "claude", "A1")
	b1 := helperCreateSession(t, projB, "claude", "B1")
	b2 := helperCreateSession(t, projB, "claude", "B2")

	// A project-scoped tag on project B only, and a global tag on A.
	require.NoError(t, service.SetSessionTags(b1, projB, []service.SessionTagRef{{Name: "bug", Scope: service.SessionTagScopeProject}}))
	require.NoError(t, service.SetSessionTags(b2, projB, []service.SessionTagRef{{Name: "bug", Scope: service.SessionTagScopeProject}}))
	require.NoError(t, service.SetSessionTags(a1, projA, []service.SessionTagRef{{Name: "shared", Scope: service.SessionTagScopeGlobal}}))

	spec := service.SessionSortSpec{Mode: service.SessionSortRecent, TagName: "bug"}
	rows, _, err := service.GetGlobalSessionsPaged(10, "", "", nil, spec)
	require.NoError(t, err)
	assert.ElementsMatch(t, []string{b1, b2}, tagIDsOf(rows), "a project tag matches sessions in that project, from the global list")

	spec.TagName = "shared"
	rows, _, err = service.GetGlobalSessionsPaged(10, "", "", nil, spec)
	require.NoError(t, err)
	assert.Equal(t, []string{a1}, tagIDsOf(rows), "a global tag matches from the global list too")

	// Chips: every project's in-use tags, with counts.
	tags, err := service.ListGlobalTagsInUse()
	require.NoError(t, err)
	byName := map[string]int{}
	for _, tg := range tags {
		byName[tg.Name] = tg.Count
	}
	assert.Equal(t, 2, byName["bug"])
	assert.Equal(t, 1, byName["shared"])

	// The project-scoped view stays scoped to its own project.
	projTags, err := service.ListProjectTagsInUse(projA)
	require.NoError(t, err)
	for _, tg := range projTags {
		assert.NotEqual(t, "bug", tg.Name, "project A's chip list must not show project B's tag")
	}

	// An archived session does not keep a chip alive.
	_, err = store.WriteExec("UPDATE chat_sessions SET archived = 1 WHERE id = ?", b2)
	require.NoError(t, err)
	tags, err = service.ListGlobalTagsInUse()
	require.NoError(t, err)
	for _, tg := range tags {
		if tg.Name == "bug" {
			assert.Equal(t, 1, tg.Count)
		}
	}
}
