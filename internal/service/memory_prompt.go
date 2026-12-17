package service

import (
	"clawbench/internal/model"
	core "clawbench/internal/selfimprove"
	"clawbench/internal/store"
)

// memory_prompt.go is the system-prompt side of the self-improve memory store:
// the confirmed memories are appended as a standing block, right after the
// skill table, so a chat turn and a scheduled task see the same memories.
//
// Every producer of the system prompt that calls AppendSkillsSection must also
// call AppendMemorySection (service/chat_request.go for direct sends, queue
// drain, push and the deep self-test; service/scheduler.go for tasks).
// memory_prompt_test.go pins both calls.
//
// The append is deliberately fail-open: a missing data dir, a corrupt
// memory file or a broken project lookup returns the prompt unchanged. Memory
// is a nicety; a turn that cannot start because of it is strictly worse.

// AppendMemorySection appends the confirmed memories for projectPath (global
// plus that project's own) to a system prompt. Returns the input unchanged
// when the feature or memory injection is off, there is nothing to inject, or
// reading fails.
func AppendMemorySection(systemPrompt, projectPath string) string {
	cfg := model.ConfigInstance.SelfImprove
	if !cfg.Enabled || !cfg.MemoryInjectEnabled {
		return systemPrompt
	}
	projectID := int64(0)
	if projectPath != "" {
		// A turn can be built before the database is up (startup, standalone
		// tooling); the read pool would be nil.
		if !store.ReadDBReady() {
			return systemPrompt
		}
		id, ok, err := store.ProjectIDByPath(projectPath)
		if err != nil || !ok {
			return systemPrompt
		}
		projectID = id
	}
	global, project := core.ListLiveMemory(projectID)
	section := core.RenderMemorySection(global, project, cfg.MemoryInjectLimit)
	if section == "" {
		return systemPrompt
	}
	return systemPrompt + "\n\n" + section
}
