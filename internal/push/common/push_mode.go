package common

import (
	"clawbench/internal/cfgwrite"
	"clawbench/internal/model"
)

// DefaultPushMode is what an unset push_mode means: the built-in channel, not
// any IM backend. Every channel resolves the empty string to it, and they must
// agree — a channel that answered something else would push or stay silent
// depending on which file the check lived in.
const DefaultPushMode = "native"

// PushMode returns the configured push mode, resolving an empty value to
// DefaultPushMode.
func PushMode() string {
	mode := model.ConfigInstance.PushMode
	if mode == "" {
		return DefaultPushMode
	}
	return mode
}

// PushAlways reports whether IM/webhook pushes ignore a connected UI client
// (config.yaml push_always, default false). Read on every send, so flipping it
// — from the settings page or the /push command — takes effect immediately.
//
// Like PushMode, this is a lock-free read of the global config: the writers
// (PATCH /api/config and SetPushAlways) hold cfgwrite.Mu, but readers on the
// push goroutines deliberately do not, matching the rest of the codebase
// (see the note on configMutex in internal/handler/settings.go).
func PushAlways() bool {
	return model.ConfigInstance.PushAlways
}

// SetPushAlways flips push_always in memory and persists it to config.yaml.
//
// The push side mutates this setting from outside the settings handler (the
// /push IM command), so it takes the same write lock and uses the same
// cfgwrite path as PATCH /api/config. On a failed write the in-memory value is
// restored: a switch that reads "on" but reverts at the next restart is worse
// than a visible failure.
func SetPushAlways(v bool) error {
	cfgwrite.Mu.Lock()
	defer cfgwrite.Mu.Unlock()

	prev := model.ConfigInstance.PushAlways
	model.ConfigInstance.PushAlways = v
	if err := cfgwrite.Patch(map[string]any{"push_always": v}); err != nil {
		model.ConfigInstance.PushAlways = prev
		return err
	}
	return nil
}
