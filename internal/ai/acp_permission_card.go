package ai

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strings"

	acp "github.com/coder/acp-go-sdk"
)

// The ACP permission request becomes the platform's confirm card: the agent
// blocks on the RPC, the card waits in cardreq, and the user answers from the
// chat panel of the session that asked (see docs/plans/2026-12-20-interaction-card-design.md).

// permissionCardID names the confirm card a permission request opens:
// "perm_<8 hex of the member's clawbench session>_<toolCallID>".
//
// The agent's tool call id is unique only within ONE agent process, while the
// registry keys a card by (session id, card id) and a group timeline session
// carries several members' connections at once: two members of the same
// backend both send "call_write_perm_1", so the old "perm_" + toolCallID
// collided — the later member's Open failed with ErrDuplicateCard and the
// caller answered its request cancelled, silently dropping its tool call with
// no card ever shown. The member's own clawbench session id (the hidden member
// row in a group, the session itself in a 1:1 chat) tells them apart, so the
// id carries a short hash of it.
func permissionCardID(clawbenchSID, toolCallID string) string {
	sum := sha256.Sum256([]byte(clawbenchSID))
	return "perm_" + hex.EncodeToString(sum[:4]) + "_" + toolCallID
}

// permissionCardToolCallID is the inverse of permissionCardID: the agent's
// tool call id, which may itself contain underscores, so only the fixed-width
// hash field is split off.
func permissionCardToolCallID(cardID string) string {
	rest, ok := strings.CutPrefix(cardID, "perm_")
	if !ok {
		return ""
	}
	if _, tc, ok := strings.Cut(rest, "_"); ok {
		return tc
	}
	return ""
}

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

// permissionDetailText renders what the agent wants to do: the command it would
// run, or the file it would touch, falling back to the raw input (trimmed). The
// card's detail is what the user reads before answering, so the actionable
// field beats a JSON dump — and the whole value is shown (the dialog renders
// Markdown and scrolls), not a 120-rune preview cut.
func permissionDetailText(toolInput string) string {
	if strings.TrimSpace(toolInput) == "" {
		return ""
	}
	var parsed map[string]any
	if err := json.Unmarshal([]byte(toolInput), &parsed); err == nil {
		if cmd, _ := parsed["command"].(string); strings.TrimSpace(cmd) != "" {
			return truncateRunes(strings.TrimSpace(cmd), permissionDetailMaxRunes)
		}
		for _, key := range []string{"file_path", "path", "url", "pattern"} {
			if v, _ := parsed[key].(string); strings.TrimSpace(v) != "" {
				return truncateRunes(strings.TrimSpace(v), permissionDetailMaxRunes)
			}
		}
	}
	return truncateRunes(strings.TrimSpace(toolInput), permissionDetailMaxRunes)
}

// permissionDetailMaxRunes is the sanity bound on the permission card body;
// the dialog scrolls, so the full command is normally shown.
const permissionDetailMaxRunes = 4000

// truncateRunes cuts s to at most n runes, marking the cut.
func truncateRunes(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}
