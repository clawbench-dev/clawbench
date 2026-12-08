package common

import (
	"regexp"
	"strconv"
	"strings"
	"sync"
)

// commandListEntry is the numbered list one chat scope last saw.
//
// There is deliberately no expiry: the list is a number table, and a number
// table does not go stale — it stays the mapping the user read until the next
// "/ls" replaces it. An expiry only added a third state ("your list expired")
// that answered a bare number with a notice instead of doing anything, which is
// worse than either picking the row or treating the number as a message.
type commandListEntry struct {
	sessions []SessionInfo
}

var (
	// sharedListCache is the numbered list each chat scope last saw. It is
	// process-wide because the same chat can be reached through more than one
	// manager instance after a hot reload.
	sharedListCache sync.Map // scopeKey -> commandListEntry
)

// PickState is how a bare number from one chat scope must be read.
type PickState int

const (
	// PickUnavailable: no numbered list was ever shown here, so the number is
	// an ordinary message and must reach the model.
	PickUnavailable PickState = iota
	// PickFresh: a list was shown here; the number picks a row.
	PickFresh
)

// PickStateFor reports how a bare number from this scope must be read.
func PickStateFor(scopeKey string) PickState {
	if hasList(scopeKey) {
		return PickFresh
	}
	return PickUnavailable
}

// RecallList returns the numbered list the user last saw.
func RecallList(scopeKey string) ([]SessionInfo, bool) {
	v, ok := sharedListCache.Load(scopeKey)
	if !ok {
		return nil, false
	}
	entry, ok := v.(commandListEntry)
	if !ok {
		sharedListCache.Delete(scopeKey)
		return nil, false
	}
	return entry.sessions, true
}

// rememberList stores the numbered list, replacing any previous one.
func rememberList(scopeKey string, sessions []SessionInfo) {
	sharedListCache.Store(scopeKey, commandListEntry{sessions: sessions})
}

func hasList(scopeKey string) bool {
	_, ok := RecallList(scopeKey)
	return ok
}

// resetPickCacheForTest forgets every list so cases start from a clean slate.
func resetPickCacheForTest() {
	sharedListCache.Range(func(k, _ any) bool {
		sharedListCache.Delete(k)
		return true
	})
}

// numberedAtRe matches "@3 <message>" / "@3" — the numbered form of an
// explicit target. The separator class carries the ideographic space (U+3000)
// next to ASCII whitespace: a Chinese IME produces "＠３　你好" with a full-width
// space after the row number, and \s is ASCII-only in Go.
var numberedAtRe = regexp.MustCompile(`(?s)^@(\d+)(?:[\s\x{3000}]|$)(.*)`)

// AtPickKind is how the shared rule reads a message that starts with "@".
type AtPickKind int

const (
	// AtNone: the message is not an address attempt, so it keeps its ordinary
	// routing (command word or plain text).
	AtNone AtPickKind = iota
	// AtHit: the address resolved. Route carries the target and the payload.
	AtHit
	// AtMiss: the message WAS an address attempt that cannot be applied.
	// Notice carries what to answer, and nothing may be delivered — falling
	// through would send the text somewhere the user did not name.
	AtMiss
)

// AtPick is the answer to "does this message address a session, and if so
// which one?".
type AtPick struct {
	Kind   AtPickKind
	Route  Route
	Notice string
	// Row is the 1-based row the address named (0 when it named none). An "@N"
	// with no payload is a switch, and switching reuses the row-number path, so
	// the number has to survive resolution.
	Row int
}

// ResolveAtPick turns "@3 你好" into a route targeting the third session of the
// list the user last saw.
//
// A message that LOOKS like an address but cannot be applied is answered, not
// quietly re-read as an ordinary message. The miss covers three shapes: a row
// number that does not exist, no list at all, and the retired
// "@<8 位十六进制> 正文" form.
func ResolveAtPick(text, scopeKey string, messenger SessionMessenger) AtPick {
	token := normalizeAtToken(text)
	m := numberedAtRe.FindStringSubmatch(token)
	if m == nil {
		// The old hex form is no longer an address, but a user working from the
		// previous docs still writes one. It is refused with the value echoed
		// back, so nobody has to guess which word was rejected.
		if hex := SessionCmdRe.FindStringSubmatch(token); hex != nil {
			return AtPick{Kind: AtMiss, Notice: pickInvalidNotice(hex[1])}
		}
		return AtPick{}
	}
	n, err := strconv.Atoi(m[1])
	if err != nil || n < 1 {
		return AtPick{Kind: AtMiss, Notice: pickInvalidNotice(m[1])}
	}
	sessions, ok := pickableList(scopeKey, messenger)
	if !ok {
		return AtPick{Kind: AtMiss, Notice: T("PushPickNoList")}
	}
	if n > len(sessions) {
		return AtPick{Kind: AtMiss, Notice: T("PushPickOutOfRange",
			map[string]any{TemplateCount: len(sessions)})}
	}
	return AtPick{
		Kind:  AtHit,
		Route: Route{Kind: RouteToSession, SessionID: sessions[n-1].ID, Message: m[2]},
		Row:   n,
	}
}

// pickInvalidNotice renders the "that is not a row" refusal, naming the value
// the user typed.
func pickInvalidNotice(value string) string {
	return T("PushInvalidPick", map[string]any{"Value": value})
}

// pickableList returns the rows an "@N" may name, or ok=false when there is no
// list that can be applied.
//
// A list shown here is used as-is, however long ago it was: the numbers the user
// read are the numbers that must resolve, and the next "/ls" is what replaces
// them. Without a list (never shown, or the process restarted) one is read now,
// because "@" is an explicit address.
func pickableList(scopeKey string, messenger SessionMessenger) ([]SessionInfo, bool) {
	if sessions, ok := RecallList(scopeKey); ok {
		return sessions, true
	}
	if messenger == nil {
		return nil, false
	}
	recent, err := messenger.ListRecentSessions(10)
	if err != nil {
		return nil, false
	}
	return recent, true
}

// normalizeAtToken rewrites the leading address token of a message to ASCII: a
// full-width "＠" becomes "@", and full-width digits inside the row number
// become ASCII digits. Only the token is touched; everything from the first
// non-digit onwards is the user's content.
func normalizeAtToken(text string) string {
	runes := []rune(strings.TrimSpace(text))
	if len(runes) == 0 || (runes[0] != '@' && runes[0] != '＠') {
		return string(runes)
	}
	runes[0] = '@'
	for i := 1; i < len(runes); i++ {
		if runes[i] < '０' || runes[i] > '９' {
			break
		}
		runes[i] = '0' + (runes[i] - '０')
	}
	return string(runes)
}

// PickPayload rebuilds the text to deliver from an "@N" pick: the routing text
// minus the pick token, plus whatever the delivery text added on top of it.
func PickPayload(deliveryText, routingText, rest string) string {
	prefix, ok := strings.CutSuffix(deliveryText, routingText)
	if !ok {
		return rest
	}
	return prefix + rest
}

// RowForSession returns the row number this chat scope last saw sessionID at,
// or 0 when the session is not in the list the user holds.
//
// The number is per scope because the list is: two users who ran "/ls" at
// different moments hold different numbering, so a notification telling them
// "reply 3" has to compute 3 separately for each.
func RowForSession(scopeKey, sessionID string) int {
	if sessionID == "" {
		return 0
	}
	sessions, ok := RecallList(scopeKey)
	if !ok {
		return 0
	}
	for i, s := range sessions {
		if s.ID == sessionID {
			return i + 1
		}
	}
	return 0
}

// ReplyHint renders the "what to do next" line a notification ends with.
//
// hintKey is the base key ("PushReplyHintSend" / "PushReplyHintQueue"). The row
// number comes from THIS user's own list, so the hint is computed per recipient
// rather than once for the broadcast; when the session is not in that list, the
// sentence points at /ls instead of naming a number that would resolve to a
// different session.
func ReplyHint(userID, sessionID, hintKey string) string {
	return ReplyHintFor(userID, sessionID, hintKey, false)
}

// ReplyHintPlain is ReplyHint for a channel that renders no Markdown (WeChat):
// the row number goes without the backticks that would show up literally.
func ReplyHintPlain(userID, sessionID, hintKey string) string {
	return ReplyHintFor(userID, sessionID, hintKey, true)
}

func ReplyHintFor(userID, sessionID, hintKey string, plain bool) string {
	row := RowForSession(userID, sessionID)
	if row == 0 {
		return T(hintKey + "NoRow")
	}
	if plain {
		return T(hintKey+"Plain", map[string]any{"Row": row})
	}
	return T(hintKey, map[string]any{"Row": row})
}

// RememberListForTest stores a numbered list for one scope. Exported so the
// channel packages can set up "this user has seen /ls" without duplicating the
// cache, which lives here.
func RememberListForTest(scopeKey string, sessions []SessionInfo) {
	rememberList(scopeKey, sessions)
}

// ForgetListsForTest drops every stored list, so cases start from a clean slate.
func ForgetListsForTest() {
	resetPickCacheForTest()
}
