package dingtalk

import (
	"strings"

	"clawbench/internal/push/common"
)

// defaultDisplayName is the bot name shown when config.yaml does not set one.
const defaultDisplayName = "ClawBench"

// displayName is the configured sender prefix. DingTalk fixes the robot's
// display name at the app level, so a per-session title cannot replace the
// sender itself; prefixing every message heading is the closest equivalent.
func (m *Manager) displayName() string {
	if m != nil {
		if cfg := m.config(); strings.TrimSpace(cfg.DisplayName) != "" {
			return strings.TrimSpace(cfg.DisplayName)
		}
	}
	return defaultDisplayName
}

// sessionDisplayLabel renders "ClawBench | <session>" for message titles.
// The session part falls back to the short ID when the title is empty.
func (m *Manager) sessionDisplayLabel(sessionID, sessionTitle string) string {
	title := strings.TrimSpace(sessionTitle)
	if title == "" {
		title = common.ShortSessionID(sessionID)
	}
	if title == "" {
		return m.displayName()
	}
	return m.displayName() + " | " + title
}
