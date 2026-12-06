package common

import (
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

// commandListTTL bounds how long a numbered list stays valid. A list read hours
// ago must not pin a session whose order has long since changed.
const commandListTTL = 10 * time.Minute

// pickNoticeTTL is how long a bare number still gets "the list has expired"
// instead of being delivered to a session as a message. Past commandListTTL the
// numbers are no longer safe to apply, but for this window the user is told why.
const pickNoticeTTL = 30 * time.Minute

type commandListEntry struct {
	sessions []SessionInfo
	at       time.Time
}

var (
	// sharedListCache is the numbered list each chat scope last saw. It is
	// process-wide because the same chat can be reached through more than one
	// manager instance after a hot reload.
	sharedListCache sync.Map // scopeKey -> commandListEntry
	// sharedListShown records when a numbered list was last shown, even after
	// its picks expire: the window in which a bare number still gets "list
	// expired" instead of being delivered as a message.
	sharedListShown sync.Map // scopeKey -> time.Time
)

// PickState is how a bare number from one chat scope must be read.
type PickState int

const (
	// PickUnavailable: no numbered list was ever shown here, so the number is
	// an ordinary message and must reach the model.
	PickUnavailable PickState = iota
	// PickFresh: the list the user saw is still valid; the number picks a row.
	PickFresh
	// PickExpired: a list was shown, but too long ago to apply. The user must be
	// told, otherwise the number silently becomes a message and looks ignored.
	PickExpired
)

// PickStateFor reports how a bare number from this scope must be read.
func PickStateFor(scopeKey string) PickState {
	if hasFreshList(scopeKey) {
		return PickFresh
	}
	if at, seen := listShownAt(scopeKey); seen && time.Since(at) <= pickNoticeTTL {
		return PickExpired
	}
	return PickUnavailable
}

// RecallList returns the numbered list the user last saw, while it is fresh.
func RecallList(scopeKey string) ([]SessionInfo, bool) {
	v, ok := sharedListCache.Load(scopeKey)
	if !ok {
		return nil, false
	}
	entry, ok := v.(commandListEntry)
	if !ok || time.Since(entry.at) > commandListTTL {
		sharedListCache.Delete(scopeKey)
		return nil, false
	}
	return entry.sessions, true
}

// rememberList stores the numbered list for the pick window.
func rememberList(scopeKey string, sessions []SessionInfo) {
	now := time.Now()
	sharedListCache.Store(scopeKey, commandListEntry{sessions: sessions, at: now})
	sharedListShown.Store(scopeKey, now)
}

func hasFreshList(scopeKey string) bool {
	_, ok := RecallList(scopeKey)
	return ok
}

func listShownAt(scopeKey string) (time.Time, bool) {
	v, ok := sharedListShown.Load(scopeKey)
	if !ok {
		return time.Time{}, false
	}
	at, ok := v.(time.Time)
	return at, ok
}

// resetPickCacheForTest forgets every list so cases start from a clean slate.
func resetPickCacheForTest() {
	sharedListCache.Range(func(k, _ any) bool {
		sharedListCache.Delete(k)
		return true
	})
	sharedListShown.Range(func(k, _ any) bool {
		sharedListShown.Delete(k)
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
}

// ResolveAtPick turns "@3 你好" into a route targeting the third session of the
// list the user last saw.
//
// A message that LOOKS like an address but cannot be applied is answered, not
// quietly re-read as an ordinary message. The miss covers three shapes: a row
// number that does not exist, an expired list, and the retired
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
		return AtPick{Kind: AtMiss, Notice: T("PushPickListExpired")}
	}
	if n > len(sessions) {
		return AtPick{Kind: AtMiss, Notice: T("PushPickOutOfRange",
			map[string]any{TemplateCount: len(sessions)})}
	}
	return AtPick{
		Kind:  AtHit,
		Route: Route{Kind: RouteToSession, SessionID: sessions[n-1].ID, Message: m[2]},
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
// The three states are deliberately asymmetric with the bare-number rule:
//   - PickFresh is the list the user saw, used as-is;
//   - PickExpired is refused. Re-reading a list here is the silent bug: row 3 of
//     a list shown ten minutes ago would resolve to row 3 of a DIFFERENT list;
//   - PickUnavailable reads one now, because "@" is an explicit address.
func pickableList(scopeKey string, messenger SessionMessenger) ([]SessionInfo, bool) {
	switch PickStateFor(scopeKey) {
	case PickFresh:
		return RecallList(scopeKey)
	case PickExpired:
		return nil, false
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
