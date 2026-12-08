package common

import (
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
