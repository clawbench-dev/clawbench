package model

// ModeTier groups every backend's session modes into four permission levels,
// from narrowest to widest.
//
// The problem this solves: each CLI names its own modes, and the names do not
// line up. "plan" here, "read-only" there, "acceptEdits" or "auto-accept" or
// "build" for the same idea. A user switching agents has no way to tell that
// Qoder's "Accept Edits" is the same grant as Codex's "Workspace access".
//
// The tier is a LABEL, never a translation. The agent's own id is what gets
// sent on the wire; changing it would make the switch fail. The tier only
// rides alongside so the UI can group and order the list.
//
// Modes that express something other than a permission grant — Codex's
// "Auto review", ZCode's "Guarded", MiMo's "Compose" — have NO tier. They are
// left at TierUnknown and displayed under their own name: guessing a level for
// them would state a permission fact we cannot verify.
const (
	// TierUnknown means this mode does not fit the four-level scale. The UI
	// shows the agent's own name and does not sort it into a tier.
	TierUnknown = 0
	// TierReadOnly can inspect the workspace but not change it.
	TierReadOnly = 1
	// TierAskFirst asks before every action that changes files or runs commands.
	TierAskFirst = 2
	// TierAutoEdit edits files without asking; commands still go through.
	TierAutoEdit = 3
	// TierFullAccess applies no approval at all.
	TierFullAccess = 4
)

// modeTierByID maps an agent's own mode id to its tier.
//
// Ids are compared lowercased and trimmed, because the same backend spells the
// same idea two ways across versions: CodeBuddy reports "dontAsk" while
// Command Code reports "dont-ask", and Hermes "accept_edits" against everyone
// else's "acceptEdits".
//
// A backend absent from this table has no tiered modes at all, which is a
// normal state for CLIs that expose no mode picker.
//
// Keep this table sorted by backend so a reader can diff it against
// backends/<name>/register.go.
var modeTierByID = map[string]map[string]int{
	"antigravity": {},
	"builtin": {
		ModeRead:  TierReadOnly,
		ModeWrite: TierAskFirst,
		ModeFull:  TierFullAccess,
	},
	"claude": {
		"plan":              TierReadOnly,
		"default":           TierAskFirst,
		"acceptedits":       TierAutoEdit,
		"bypasspermissions": TierFullAccess,
		// "auto" deliberately has no tier: Claude's auto is not the same grant
		// as CodeBuddy's identically named mode, and neither is documented
		// well enough here to place on the scale.
	},
	"cline": {},
	"codebuddy": {
		"plan":              TierReadOnly,
		"default":           TierAskFirst,
		"acceptedits":       TierAutoEdit,
		"bypasspermissions": TierFullAccess,
		"fullaccess":        TierFullAccess,
		// "dontAsk" is full access too: nothing is asked. It is NOT identical
		// to bypassPermissions (that one also permits leaving the workspace),
		// but both sit at the top of this scale and splitting the top level
		// in two would break the four-tier reading the UI is built on.
		"dontask": TierFullAccess,
		// "auto" has no tier, for the same reason as claude's.
	},
	"codex": {
		"readonly":       TierReadOnly,
		"workspacewrite": TierAutoEdit,
		"agentfullaccess": TierFullAccess,
		// "agent" is Codex's own review loop, not a permission level.
	},
	"commandcode": {
		"plan":        TierReadOnly,
		"default":     TierAskFirst,
		"autoaccept": TierAutoEdit,
		"dontask":    TierFullAccess,
		"bypass":      TierFullAccess,
	},
	"copilot": {},
	"cursor": {
		"plan": TierReadOnly,
		// "agent" is Cursor's everyday mode: it acts on its own but asks before
		// anything consequential, which is this scale's ask-first level.
		"agent": TierAskFirst,
		// "ask" only answers questions about the code and never acts, so it is
		// NOT read-only (which implies acting after approval) — it has no tier
		// and keeps its own name.
	},
	"doubao": {
		"plan":               TierReadOnly,
		"default":            TierAskFirst,
		"bypasspermissions": TierFullAccess,
	},
	"dsh":       {},
	"grok":      {},
	"hermes": {
		"default":      TierAskFirst,
		"acceptedits": TierAutoEdit,
		"dontask":     TierFullAccess,
	},
	"kimi": {
		// Kimi advertises a single mode. It still needs a tier so the picker can
		// order it like every other backend's.
		"default": TierAskFirst,
	},
	"kiro": {},
	"mimo": {
		"build": TierAutoEdit,
		"plan":  TierReadOnly,
		// "compose" is a MiMo-specific authoring mode, not a permission level.
	},
	"minimax": {},
	"openclaw": {},
	"opencode": {
		"build": TierAutoEdit,
		"plan":  TierReadOnly,
	},
	"pi": {},
	"qoder": {
		"default":           TierAskFirst,
		"acceptedits":       TierAutoEdit,
		"bypasspermissions": TierFullAccess,
		"plan":              TierReadOnly,
	},
	"qodercn":   {},
	"qwen":      {},
	"trae":      {},
	"zcode": {
		"plan":    TierReadOnly,
		"build":   TierAutoEdit,
		"edit":    TierAskFirst,
		"yolo":    TierFullAccess,
		// "guarded" adds a review gate on top of the agent's own behaviour; it
		// is not a rung on the permission scale.
	},
}

// ModeTier reports the permission tier of one mode id for one backend.
// Unregistered backends, unregistered ids and the empty id all answer
// TierUnknown.
func ModeTier(backendID, modeID string) int {
	tiers, ok := modeTierByID[backendID]
	if !ok {
		return TierUnknown
	}
	return tiers[normalizeModeID(modeID)]
}

// normalizeModeID folds the spelling differences between backends so one
// table row covers them: case, surrounding space, and the camelCase/hyphen/
// underscore split ("dontAsk" / "dont-ask" / "dont_ask").
func normalizeModeID(id string) string {
	out := make([]byte, 0, len(id))
	for i := 0; i < len(id); i++ {
		c := id[i]
		switch c {
		case '-', '_', ' ':
			// Separators carry no meaning here: dropping them is what makes
			// "dont-ask" / "dontAsk" / "dont ask" one key.
			continue
		}
		if c >= 'A' && c <= 'Z' {
			c += 'a' - 'A'
		}
		out = append(out, c)
	}
	return string(out)
}

// TieredModeIDs lists, for one backend, every mode id that HAS a tier.
//
// Used by tests that pin a backend's reported modes against this table: a
// backend whose agent starts advertising a mode this table does not know would
// silently show up untiered, and that is worth failing on rather than
// discovering in the UI.
func TieredModeIDs(backendID string) []string {
	tiers, ok := modeTierByID[backendID]
	if !ok {
		return nil
	}
	out := make([]string, 0, len(tiers))
	for id := range tiers {
		out = append(out, id)
	}
	return out
}
