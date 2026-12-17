package model

// OptionLevel is the shared vocabulary both session option pickers speak:
// permission MODES and THINKING EFFORT.
//
// The problem this solves: each CLI names its own options, and the names do not
// line up. "plan" here, "read-only" there, "acceptEdits" or "auto-accept" or
// "build" for the same idea; "xhigh" here, "extra-high" there, "none" vs "off"
// for the same rung. A user switching agents has no way to tell that Qoder's
// "Accept Edits" is the same grant as Codex's "Workspace access".
//
// A level is a LABEL, never a translation, and never the wire value: the agent's
// own id is what gets sent, and changing it would make the switch fail. The
// level only rides alongside so the UI can name it — and the WORDING lives in
// the client's locale files, so one meaning has one name per language instead of
// being duplicated per backend.
//
// Three layers, in order:
//  1. the backend's own table below (the definition side — each agent says what
//     its own ids mean, so two backends may spell the same id differently);
//  2. the global fallback table (the shared vocabulary: the spellings every
//     agent agrees on, plus the reported NAMES of modes the first layer misses);
//  3. nothing — LevelUnknown, and the UI shows the agent's own label verbatim.
//     Guessing would state a fact we cannot verify.
const (
	// LevelUnknown means this option has no place in the shared vocabulary.
	LevelUnknown = ""

	// ── permission modes: the four-level scale ──
	// ModeLevelReadOnly can inspect the workspace but not change it.
	ModeLevelReadOnly = "readOnly"
	// ModeLevelAskFirst asks before every action that changes files or runs commands.
	ModeLevelAskFirst = "askFirst"
	// ModeLevelAutoEdit edits files without asking; commands still go through.
	ModeLevelAutoEdit = "autoEdit"
	// ModeLevelFullAccess applies no approval at all.
	ModeLevelFullAccess = "fullAccess"
	// ModeLevelUnrestricted also ignores the workspace boundary, which
	// ModeLevelFullAccess still respects. Two levels, not one: merging them
	// would put two identically named rows in one agent's picker.
	ModeLevelUnrestricted = "unrestricted"

	// ── permission modes: off the scale ──
	// These express what the mode DOES rather than how wide the grant is.
	// Placing them on the four-level scale would state a permission fact we
	// cannot verify, and merging two of them would put two identical rows in
	// one agent's picker.
	//
	// The "no approval" family is split on purpose: "不问" refuses out-of-bounds
	// actions, "跳过审批" does not, "完全放开" ignores the boundary altogether.
	ModeLevelAuto       = "auto"
	ModeLevelAutoReview = "autoReview"
	ModeLevelGuarded    = "guarded"
	ModeLevelCompose    = "compose"
	ModeLevelAsk        = "ask"
	ModeLevelDontAsk    = "dontAsk"
	ModeLevelBypass     = "bypass"

	// ── thinking effort ──
	EffortLevelOff      = "off"
	EffortLevelOn       = "on"
	EffortLevelAuto     = "auto"
	EffortLevelAdaptive = "adaptive"
	EffortLevelMinimal  = "minimal"
	EffortLevelLow      = "low"
	EffortLevelMedium   = "medium"
	EffortLevelHigh     = "high"
	EffortLevelXHigh    = "xhigh"
	EffortLevelMax      = "max"
)

// modeLevelByID is the DEFINITION side for modes: backend → its own mode id →
// the shared level.
//
// Ids are compared after normalizeOptionKey (case, surrounding space, and the
// `-` / `_` / space split), because the same backend spells the same idea two
// ways across versions: CodeBuddy reports "dontAsk" while Command Code reports
// "dont-ask", and Hermes "accept_edits" against everyone else's "acceptEdits".
//
// A backend absent from this table has no mode picker at all, which is a normal
// state for CLIs that expose none.
//
// Keep this table sorted by backend so a reader can diff it against
// backends/<name>/register.go.
var modeLevelByID = map[string]map[string]string{
	"antigravity": {},
	"builtin": {
		ModeRead:  ModeLevelReadOnly,
		ModeWrite: ModeLevelAskFirst,
		ModeFull:  ModeLevelFullAccess,
	},
	"claude": {
		"plan":              ModeLevelReadOnly,
		"default":           ModeLevelAskFirst,
		"acceptedits":       ModeLevelAutoEdit,
		"bypasspermissions": ModeLevelBypass,
		// "auto" is Claude's own review loop, not a rung on the scale.
		"auto": ModeLevelAuto,
	},
	"cline": {},
	"codebuddy": {
		"plan":              ModeLevelReadOnly,
		"default":           ModeLevelAskFirst,
		"acceptedits":       ModeLevelAutoEdit,
		"bypasspermissions": ModeLevelBypass,
		// Three modes that ask nothing, each with its own name: they differ in
		// tightness, so one shared label would put duplicates in the picker.
		"dontask":    ModeLevelDontAsk,
		"fullaccess": ModeLevelUnrestricted,
		// "auto" is the agent's own decide-for-me mode, not a rung.
		"auto": ModeLevelAuto,
	},
	"codex": {
		"readonly":        ModeLevelReadOnly,
		"workspacewrite":  ModeLevelAutoEdit,
		"agentfullaccess": ModeLevelFullAccess,
		// "agent" is Codex's own review loop, not a permission level.
		"agent": ModeLevelAutoReview,
	},
	"commandcode": {
		"plan":       ModeLevelReadOnly,
		"default":    ModeLevelAskFirst,
		"autoaccept": ModeLevelAutoEdit,
		"dontask":    ModeLevelDontAsk,
		"bypass":     ModeLevelBypass,
	},
	"copilot": {},
	"cursor": {
		"plan": ModeLevelReadOnly,
		// "agent" is Cursor's everyday mode: it acts on its own but asks before
		// anything consequential, which is this scale's ask-first level.
		"agent": ModeLevelAskFirst,
		// "ask" only answers questions about the code and never acts, so it is
		// NOT read-only (which implies acting after approval).
		"ask": ModeLevelAsk,
	},
	"doubao": {
		"plan":              ModeLevelReadOnly,
		"default":           ModeLevelAskFirst,
		"bypasspermissions": ModeLevelBypass,
	},
	"dsh":  {},
	"grok": {},
	"hermes": {
		"default":     ModeLevelAskFirst,
		"acceptedits": ModeLevelAutoEdit,
		"dontask":     ModeLevelDontAsk,
	},
	"kimi": {
		// Kimi advertises a single mode. It still needs a level so the picker
		// names it like every other backend's.
		"default": ModeLevelAskFirst,
	},
	"kiro": {},
	"mimo": {
		"build": ModeLevelAutoEdit,
		"plan":  ModeLevelReadOnly,
		// "compose" is a MiMo-specific authoring mode, not a permission level.
		"compose": ModeLevelCompose,
	},
	"minimax":  {},
	"openclaw": {},
	"opencode": {
		"build": ModeLevelAutoEdit,
		"plan":  ModeLevelReadOnly,
	},
	"pi": {},
	"qoder": {
		"default":           ModeLevelAskFirst,
		"acceptedits":       ModeLevelAutoEdit,
		"bypasspermissions": ModeLevelBypass,
		"plan":              ModeLevelReadOnly,
	},
	"qodercn": {},
	"qwen":    {},
	"trae":    {},
	"zcode": {
		"plan":  ModeLevelReadOnly,
		"build": ModeLevelAutoEdit,
		"edit":  ModeLevelAskFirst,
		"yolo":  ModeLevelFullAccess,
		// "guarded" adds a review gate on top of the agent's own behavior; it
		// is not a rung on the permission scale.
		"guarded": ModeLevelGuarded,
	},
}

// modeLevelByName is the FALLBACK layer for modes: the agent's own reported
// label → the shared level.
//
// It answers for what the definition side above missed: a backend nobody has
// classified yet, and a user-defined ACP agent ("custom-acp") whose ids are
// whatever that tool invented. Matching the reported NAME is what makes one row
// work across backends — the name is the human-facing layer, and the same words
// mean the same thing everywhere.
//
// Never consulted when the definition side already answered.
var modeLevelByName = map[string]string{
	"auto":              ModeLevelAuto,
	"autoreview":        ModeLevelAutoReview,
	"guarded":           ModeLevelGuarded,
	"compose":           ModeLevelCompose,
	"ask":               ModeLevelAsk,
	"dontask":           ModeLevelDontAsk,
	"bypasspermissions": ModeLevelBypass,
	"bypassapprovals":   ModeLevelBypass,
	"bypass":            ModeLevelBypass,
	"fullaccess":        ModeLevelUnrestricted,
}

// effortLevelByBackend is the DEFINITION side for THINKING EFFORT: backend →
// its own effort id → the shared level.
//
// Backends whose ids already ARE the shared vocabulary are written with
// effortLevels(...) so the list stays readable, but they are still declared
// here: that is what lets a backend whose "high" means something else say so in
// one place instead of every consumer guessing.
//
// A backend absent from this table (the ACP-only ones whose effort list arrives
// over the wire) is answered by the fallback below.
var effortLevelByBackend = map[string]map[string]string{
	"antigravity": effortLevels("low", "medium", "high"),
	"builtin":     effortLevels("auto", "low", "medium", "high"),
	"claude":      effortLevels("low", "medium", "high", "xhigh", "max"),
	"cline":       effortLevels("none", "low", "medium", "high", "xhigh"),
	"codebuddy":   effortLevels("low", "medium", "high", "xhigh"),
	"dsh":         effortLevels("off", "low", "high", "max"),
	"grok":        effortLevels("none", "minimal", "low", "medium", "high", "xhigh", "max"),
	"kimi":        effortLevels("off", "on"),
	"mimo":        effortLevels("minimal", "high", "max"),
	"omp":         effortLevels("off", "auto", "low", "medium", "high"),
	"opencode":    effortLevels("minimal", "high", "max"),
	"pi":          effortLevels("off", "minimal", "low", "medium", "high", "xhigh"),
	"zcode":       effortLevels("low", "high", "max"),
}

// effortLevelFallback is the FALLBACK layer for thinking effort: the shared
// vocabulary plus the spellings that mean the same rung.
//
// It answers for the backends whose effort list is advertised over ACP rather
// than declared above (codex, cursor, openclaw, qwen …), and for a level a
// backend starts advertising tomorrow.
var effortLevelFallback = map[string]string{
	"off":       EffortLevelOff,
	"none":      EffortLevelOff,
	"on":        EffortLevelOn,
	"auto":      EffortLevelAuto,
	"adaptive":  EffortLevelAdaptive,
	"minimal":   EffortLevelMinimal,
	"low":       EffortLevelLow,
	"medium":    EffortLevelMedium,
	"high":      EffortLevelHigh,
	"xhigh":     EffortLevelXHigh,
	"extrahigh": EffortLevelXHigh,
	"max":       EffortLevelMax,
}

// effortLevels declares a backend's effort ids, each resolved through the shared
// vocabulary. A backend whose ids mean something else writes an explicit map.
func effortLevels(ids ...string) map[string]string {
	out := make(map[string]string, len(ids))
	for _, id := range ids {
		key := normalizeOptionKey(id)
		if level, ok := effortLevelFallback[key]; ok {
			out[key] = level
		} else {
			out[key] = key
		}
	}
	return out
}

// ModeLevel reports the shared level of one mode: the backend's own table first,
// then the fallback table matched on the agent's reported NAME. Anything neither
// table knows answers LevelUnknown, and the UI shows the agent's own label.
func ModeLevel(backendID, modeID, reportedName string) string {
	if levels, ok := modeLevelByID[backendID]; ok {
		if level, ok := levels[normalizeOptionKey(modeID)]; ok {
			return level
		}
	}
	return modeLevelByName[normalizeOptionKey(reportedName)]
}

// EffortLevel reports the shared level of one thinking effort: the backend's own
// table first, then the fallback table. Unknown ids answer LevelUnknown and the
// UI shows the agent's own label.
func EffortLevel(backendID, effortID string) string {
	key := normalizeOptionKey(effortID)
	if levels, ok := effortLevelByBackend[backendID]; ok {
		if level, ok := levels[key]; ok {
			return level
		}
	}
	return effortLevelFallback[key]
}

// ModeIDsWithLevel lists, for one backend, every mode id the definition side
// declares. Used by tests that pin a backend's reported modes against this
// table: a backend whose agent starts advertising a mode this table does not
// know would silently show up untranslated, and that is worth failing on rather
// than discovering in the UI.
func ModeIDsWithLevel(backendID string) []string {
	levels, ok := modeLevelByID[backendID]
	if !ok {
		return nil
	}
	out := make([]string, 0, len(levels))
	for id := range levels {
		out = append(out, id)
	}
	return out
}

// EffortIDsWithLevel lists, for one backend, every effort id the definition side
// declares. Same purpose as ModeIDsWithLevel, for the effort table.
func EffortIDsWithLevel(backendID string) []string {
	levels, ok := effortLevelByBackend[backendID]
	if !ok {
		return nil
	}
	out := make([]string, 0, len(levels))
	for id := range levels {
		out = append(out, id)
	}
	return out
}

// normalizeOptionKey folds the spelling differences between backends so one
// table row covers them: case, surrounding space, the apostrophe in "Don't
// Ask", and the camelCase/hyphen/underscore split ("dontAsk" / "dont-ask" /
// "dont_ask").
//
// Non-ASCII bytes are dropped: they are either the rest of the typographic
// apostrophe (U+2019) or something no key in these tables uses.
func normalizeOptionKey(id string) string {
	out := make([]byte, 0, len(id))
	for i := range len(id) {
		c := id[i]
		if c >= 0x80 {
			continue
		}
		switch c {
		case '-', '_', ' ', '\'':
			// Separators carry no meaning here: dropping them is what makes
			// "don't ask" / "Don't Ask" / "dontAsk" one key.
			continue
		}
		if c >= 'A' && c <= 'Z' {
			c += 'a' - 'A'
		}
		out = append(out, c)
	}
	return string(out)
}
