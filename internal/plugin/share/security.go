package share

import (
	"errors"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"clawbench/internal/httpx"
	"clawbench/internal/livenotes"
	"clawbench/internal/model"
	"clawbench/internal/sharecore"
	"clawbench/internal/sharestore"
	"clawbench/internal/store"
)

const shareUnlockSegment = "unlock"

// unlockLimiter throttles password guessing per link + client address.
type unlockLimiter struct {
	mu     sync.Mutex
	limit  int
	window time.Duration
	fails  map[string][]time.Time
}

func newUnlockLimiter(limit int, window time.Duration) *unlockLimiter {
	return &unlockLimiter{limit: limit, window: window, fails: make(map[string][]time.Time)}
}

func (l *unlockLimiter) pruneLocked(key string, now time.Time) {
	cutoff := now.Add(-l.window)
	kept := l.fails[key][:0]
	for _, t := range l.fails[key] {
		if t.After(cutoff) {
			kept = append(kept, t)
		}
	}
	if len(kept) == 0 {
		delete(l.fails, key)
	} else {
		l.fails[key] = kept
	}
}

func (l *unlockLimiter) allow(key string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.pruneLocked(key, time.Now())
	return len(l.fails[key]) < l.limit
}

func (l *unlockLimiter) fail(key string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := time.Now()
	l.pruneLocked(key, now)
	l.fails[key] = append(l.fails[key], now)
	// Keep the map bounded: drop stale entries when it grows large.
	if len(l.fails) > 1024 {
		for k := range l.fails {
			l.pruneLocked(k, now)
		}
	}
}

func (l *unlockLimiter) reset(key string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.fails, key)
}

var shareUnlockLimiter = newUnlockLimiter(5, time.Minute)

func clientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

// resolveTokenPasswordHash resolves a public token across the three kinds in
// the same precedence as the meta endpoint. ok=false means the token does not
// resolve to any live/public share.
func resolveTokenPasswordHash(token string) (hash string, ok bool, err error) {
	if liveRoomExists(token) {
		h, found, hashErr := sharestore.GetLiveNoteSharePasswordHash(token)
		if hashErr != nil {
			return "", false, hashErr
		}
		if !found {
			return "", true, nil
		}
		return h, true, nil
	}
	if !model.ShareEnabled {
		return "", false, nil
	}
	if _, exists, noteErr := livenotes.PublicMeetingByTokenShared(token); noteErr != nil {
		return "", false, noteErr
	} else if exists {
		h, _, hashErr := sharestore.GetLiveNoteSharePasswordHash(token)
		return h, true, hashErr
	}
	if s, exists, sessErr := sharestore.GetSessionShareByToken(token); sessErr != nil {
		return "", false, sessErr
	} else if exists {
		return s.PasswordHash, true, nil
	}
	if h, exists, fileErr := sharestore.GetFileSharePasswordHash(token); fileErr != nil {
		return "", false, fileErr
	} else if exists {
		return h, true, nil
	}
	return "", false, nil
}

// serveShareUnlock verifies a link's access password and sets the unlock cookie.
//
// POST /api/share/{token}/unlock {password}
func serveShareUnlock(w http.ResponseWriter, r *http.Request, token string) {
	if !httpx.RequireMethod(w, r, http.MethodPost) {
		return
	}
	if !sharecore.ValidToken(token) {
		http.NotFound(w, r)
		return
	}
	hash, exists, err := resolveTokenPasswordHash(token)
	if err != nil {
		slog.Error("share: unlock lookup failed", "err", err)
		model.WriteError(w, model.Internal(err))
		return
	}
	if !exists {
		http.NotFound(w, r)
		return
	}
	if hash == "" {
		httpx.WriteJSON(w, http.StatusOK, map[string]bool{"ok": true})
		return
	}

	key := token + "|" + clientIP(r)
	if !shareUnlockLimiter.allow(key) {
		httpx.WriteLocalizedErrorf(w, r, http.StatusTooManyRequests, "ShareUnlockTooMany")
		return
	}
	var body struct {
		Password string `json:"password"`
	}
	if !httpx.DecodeJSON(w, r, &body) {
		return
	}
	if !sharecore.CheckPassword(hash, body.Password) {
		shareUnlockLimiter.fail(key)
		httpx.WriteLocalizedErrorf(w, r, http.StatusUnauthorized, "SharePasswordWrong")
		return
	}
	shareUnlockLimiter.reset(key)
	http.SetCookie(w, &http.Cookie{
		Name:     sharecore.UnlockCookieName,
		Value:    sharecore.UnlockCookieValue(token, hash),
		Path:     "/api/share/" + token,
		MaxAge:   sharecore.UnlockCookieMaxAge,
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
	})
	httpx.WriteJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// normalizeShareKind maps the UI's file/dir split onto the stored share kind.
func normalizeShareKind(kind string) string {
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case "file", "dir":
		return sharestore.ShareKindFile
	case "session":
		return sharestore.ShareKindSession
	case "meeting", "live":
		return sharestore.ShareKindMeeting
	}
	return ""
}

// shareOwnedByProject checks that a token belongs to the project in the
// request cookie. Unknown and foreign tokens are indistinguishable.
func shareOwnedByProject(kind, token, projectPath string) (bool, error) {
	switch kind {
	case sharestore.ShareKindFile:
		owner, found, err := sharestore.GetFileShareProjectByToken(token)
		return found && owner == projectPath, err
	case sharestore.ShareKindSession:
		owner, found, err := sharestore.GetSessionShareProjectByToken(token)
		return found && owner == projectPath, err
	case sharestore.ShareKindMeeting:
		projectID, err := store.ProjectIDForPath(projectPath)
		if err != nil {
			return false, err
		}
		pid, found, err := livenotes.LiveNoteProjectID(token)
		return found && pid == projectID, err
	}
	return false, nil
}

// ServeShareSettings updates the access password and/or expiry of any share
// kind. PATCH /api/share/settings
func ServeShareSettings(w http.ResponseWriter, r *http.Request) {
	if !httpx.RequireMethod(w, r, http.MethodPatch) {
		return
	}
	projectPath, ok := httpx.RequireProject(w, r)
	if !ok {
		return
	}
	var body struct {
		Kind     string  `json:"kind"`
		Token    string  `json:"token"`
		Password *string `json:"password"`
		TTLDays  *int    `json:"ttlDays"`
	}
	if !httpx.DecodeJSON(w, r, &body) {
		return
	}
	kind := normalizeShareKind(body.Kind)
	if kind == "" || !sharecore.ValidToken(body.Token) {
		httpx.WriteLocalizedErrorf(w, r, http.StatusBadRequest, "BadRequest")
		return
	}
	owned, err := shareOwnedByProject(kind, body.Token, projectPath)
	if err != nil {
		slog.Error("share: settings ownership check failed", "err", err)
		model.WriteError(w, model.Internal(err))
		return
	}
	if !owned {
		httpx.WriteLocalizedErrorf(w, r, http.StatusNotFound, "NotFound")
		return
	}

	var passwordHash *string
	if body.Password != nil {
		hash, hashErr := hashSharePassword(*body.Password)
		if hashErr != nil {
			writeSharePasswordError(w, r, hashErr)
			return
		}
		passwordHash = hash
	}
	expiresSet := false
	var expiresAt any
	if body.TTLDays != nil {
		if !sharestore.ValidShareTTLDays(*body.TTLDays) {
			httpx.WriteLocalizedErrorf(w, r, http.StatusBadRequest, "BadRequest")
			return
		}
		expiresSet = true
		expiresAt = sharestore.ShareExpiryForDays(*body.TTLDays)
	}
	found, err := sharestore.UpdateShareSecurity(kind, body.Token, passwordHash, expiresSet, expiresAt)
	if err != nil {
		slog.Error("share: update settings failed", "err", err)
		model.WriteError(w, model.Internal(err))
		return
	}
	if !found {
		httpx.WriteLocalizedErrorf(w, r, http.StatusNotFound, "NotFound")
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// hashSharePassword hashes a new password, returning a pointer to an empty
// string when the caller clears the password.
func hashSharePassword(password string) (*string, error) {
	if password == "" {
		empty := ""
		return &empty, nil
	}
	hash, err := sharecore.HashPassword(password)
	if err != nil {
		return nil, err
	}
	return &hash, nil
}

// writeSharePasswordError turns a password hashing failure into a response.
func writeSharePasswordError(w http.ResponseWriter, r *http.Request, err error) {
	if errors.Is(err, sharecore.ErrPasswordInvalid) {
		httpx.WriteLocalizedErrorf(w, r, http.StatusBadRequest, "SharePasswordInvalid")
		return
	}
	slog.Error("share: hash password failed", "err", err)
	model.WriteError(w, model.Internal(err))
}

// ServeShareViews lists the recorded visits of one share link.
// GET /api/share/views?kind=&token=
func ServeShareViews(w http.ResponseWriter, r *http.Request) {
	if !httpx.RequireMethod(w, r, http.MethodGet) {
		return
	}
	projectPath, ok := httpx.RequireProject(w, r)
	if !ok {
		return
	}
	kind := normalizeShareKind(r.URL.Query().Get("kind"))
	token := r.URL.Query().Get("token")
	if kind == "" || !sharecore.ValidToken(token) {
		httpx.WriteLocalizedErrorf(w, r, http.StatusBadRequest, "BadRequest")
		return
	}
	owned, err := shareOwnedByProject(kind, token, projectPath)
	if err != nil {
		slog.Error("share: views ownership check failed", "err", err)
		model.WriteError(w, model.Internal(err))
		return
	}
	if !owned {
		httpx.WriteLocalizedErrorf(w, r, http.StatusNotFound, "NotFound")
		return
	}
	views, err := sharestore.ListShareViews(kind, token)
	if err != nil {
		slog.Error("share: list views failed", "err", err)
		model.WriteError(w, model.Internal(err))
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"views": views})
}

// metaLocked reports whether a link's password gate blocks this request, and
// writes the minimal locked meta response when it does.
func metaLocked(w http.ResponseWriter, r *http.Request, token, hash string) bool {
	if sharecore.HasUnlockCookie(r, token, hash) {
		return false
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]bool{"passwordRequired": true})
	return true
}

// recordShareView logs a visit without failing the response on a write error.
func recordShareView(r *http.Request, kind, token string) {
	if err := sharestore.RecordShareView(kind, token, clientIP(r), r.UserAgent()); err != nil {
		slog.Warn("share: record view failed", "err", err)
	}
}

// buildCreateSecurity resolves the password hash and expiry for a create or
// rotate request, preserving existing values when the request omits them.
func buildCreateSecurity(password *string, ttlDays *int, existingFound bool, existingHash, existingExpires string) (hash string, expiresAt any, invalidPassword bool, ok bool) {
	hash = existingHash
	if password != nil {
		if *password == "" {
			hash = ""
		} else {
			h, err := sharecore.HashPassword(*password)
			if err != nil {
				return "", nil, errors.Is(err, sharecore.ErrPasswordInvalid), false
			}
			hash = h
		}
	} else if !existingFound {
		hash = ""
	}
	if ttlDays != nil {
		if !sharestore.ValidShareTTLDays(*ttlDays) {
			return "", nil, false, false
		}
		expiresAt = sharestore.ShareExpiryForDays(*ttlDays)
	} else if existingFound {
		if existingExpires != "" {
			expiresAt = existingExpires
		}
	} else {
		expiresAt = sharestore.ShareExpiryForDays(model.ConfigInstance.Share.LinkTTLDays)
	}
	return hash, expiresAt, false, true
}
