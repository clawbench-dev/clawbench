package ai

import (
	"encoding/json"
	"strings"

	acp "github.com/coder/acp-go-sdk"
)

// The ACP permission request becomes the platform's confirm card: the agent
// blocks on the RPC, the card waits in cardreq, and the user answers from the
// chat panel of the session that asked (see docs/plans/2026-12-20-interaction-card-design.md).

// permissionOptionKind maps an ACP option kind onto the confirm card's kind
// vocabulary (cardkit.validateConfirmPayload only accepts those four; anything
// else must be dropped rather than passed through, or the card payload is
// refused as malformed).
func permissionOptionKind(kind acp.PermissionOptionKind) string {
	switch kind {
	case acp.PermissionOptionKindAllowOnce:
		return "allow_once"
	case acp.PermissionOptionKindAllowAlways:
		return "allow_always"
	case acp.PermissionOptionKindRejectOnce:
		return "reject_once"
	case acp.PermissionOptionKindRejectAlways:
		return "reject_always"
	}
	return ""
}

// permissionDetailText renders what the agent wants to do in one line: the
// command it would run, or the file it would touch, falling back to the raw
// input (trimmed). The card's detail is a sentence the user reads before
// answering, so the actionable field beats a JSON dump.
func permissionDetailText(toolInput string) string {
	if strings.TrimSpace(toolInput) == "" {
		return ""
	}
	var parsed map[string]any
	if err := json.Unmarshal([]byte(toolInput), &parsed); err == nil {
		if cmd, _ := parsed["command"].(string); strings.TrimSpace(cmd) != "" {
			return truncateRunes(strings.TrimSpace(cmd), 120)
		}
		for _, key := range []string{"file_path", "path", "url", "pattern"} {
			if v, _ := parsed[key].(string); strings.TrimSpace(v) != "" {
				return truncateRunes(strings.TrimSpace(v), 120)
			}
		}
	}
	return truncateRunes(strings.TrimSpace(toolInput), 120)
}

// truncateRunes cuts s to at most n runes, marking the cut.
func truncateRunes(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}
