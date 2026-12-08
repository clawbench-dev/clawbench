package feishu

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"clawbench/internal/push/common"

	"github.com/larksuite/oapi-sdk-go/v3/scene/registration"
)

// SetupState is the lifecycle stage of one QR registration session.
type SetupState string

const (
	SetupWaiting   SetupState = "waiting"   // QR issued, waiting for a scan
	SetupSuccess   SetupState = "success"   // credentials obtained and persisted
	SetupFailed    SetupState = "failed"    // transport error, denial, or persist failure
	SetupExpired   SetupState = "expired"   // the QR outlived its window
	SetupCancelled SetupState = "cancelled" // cancelled by the client or on shutdown
)

// terminal reports whether the session will not change again.
func (s SetupState) terminal() bool {
	switch s {
	case SetupSuccess, SetupFailed, SetupExpired, SetupCancelled:
		return true
	}
	return false
}

// SetupResult is what a successful scan yields: the very pair the user would
// otherwise copy out of the developer console by hand.
type SetupResult struct {
	AppID     string
	AppSecret string
	OpenID    string // the scanning user, when Feishu returns one
}

// SetupSnapshot is the JSON-facing view of one registration session.
//
// Deliberately carries no AppSecret: credentials are written to disk and never
// read back, exactly like the DingTalk and WeChat panels.
type SetupSnapshot struct {
	ID        string     `json:"login_id"`
	State     SetupState `json:"state"`
	QRURL     string     `json:"qr_url"`
	Message   string     `json:"message"`
	Error     string     `json:"error"`
	CreatedAt time.Time  `json:"-"`
	UpdatedAt time.Time  `json:"-"`
	ExpiresAt time.Time  `json:"expires_at"`
}

// setupSessionTTL bounds how long a finished session stays readable, so a
// client that polls late still sees the outcome instead of a 404.
const setupSessionTTL = 10 * time.Minute

// defaultSetupTimeout mirrors the SDK's own registration window.
const defaultSetupTimeout = 10 * time.Minute

// SetupOptions configures a SetupService.
type SetupOptions struct {
	// Domain / LarkDomain override the account hosts. Empty means the SDK
	// defaults (accounts.feishu.cn / accounts.larksuite.com). Tests point these
	// at an httptest server.
	Domain     string
	LarkDomain string
	// Register runs the flow. Nil means registration.RegisterApp. Injected so
	// tests can drive every state without a live Feishu tenant.
	Register func(ctx context.Context, opts *registration.Options) (*registration.RegisterAppResult, error)
	// Persist stores the credentials. Called exactly once, BEFORE the state
	// becomes success: a session that reports success must be durable.
	Persist func(SetupResult) error
	// Reload is called after a successful persist to make the new credentials
	// take effect (hot-reload restart of the Manager). Never called on failure.
	Reload func()
	// Now is the clock, injectable for tests.
	Now func() time.Time
}

// SetupService runs Feishu app registrations in the background.
//
// registration.RegisterApp blocks for up to ten minutes: it polls the scan
// status and only returns once the user has confirmed on their phone. An HTTP
// handler cannot sit on that, so each registration runs in its own goroutine and
// the HTTP layer only reads snapshots.
type SetupService struct {
	opts SetupOptions

	mu       sync.Mutex
	sessions map[string]*setupSession
	activeID string
}

type setupSession struct {
	snap   SetupSnapshot
	cancel context.CancelFunc
}

// NewSetupService creates a SetupService.
func NewSetupService(opts SetupOptions) *SetupService {
	if opts.Now == nil {
		opts.Now = time.Now
	}
	if opts.Register == nil {
		opts.Register = registration.RegisterApp
	}
	return &SetupService{
		opts:     opts,
		sessions: make(map[string]*setupSession),
	}
}

// Start begins a registration, or returns the one already in flight.
//
// Idempotent on purpose: the settings panel is re-rendered on every entry, and a
// second Start that spawned a second goroutine would leave the first one polling
// for up to ten minutes with no way to reach it.
func (s *SetupService) Start(ctx context.Context) SetupSnapshot {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.reapLocked()

	if s.activeID != "" {
		if sess, ok := s.sessions[s.activeID]; ok && !sess.snap.State.terminal() {
			return sess.snap
		}
	}

	id := newSetupID()
	// Detached from the caller's context on purpose: net/http cancels
	// r.Context() the moment the handler returns, which is immediately after the
	// 202 is written. Deriving the goroutine from it would abort the very first
	// request of the flow, so no QR would ever reach the user.
	setupCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	sess := &setupSession{
		snap: SetupSnapshot{
			ID:        id,
			State:     SetupWaiting,
			CreatedAt: s.opts.Now(),
			UpdatedAt: s.opts.Now(),
			ExpiresAt: s.opts.Now().Add(defaultSetupTimeout),
		},
		cancel: cancel,
	}
	s.sessions[id] = sess
	s.activeID = id

	go s.run(setupCtx, id)

	return sess.snap
}

// Poll returns the current snapshot, or false when the id is unknown (the
// client should start a new registration).
func (s *SetupService) Poll(id string) (SetupSnapshot, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	sess, ok := s.sessions[id]
	if !ok {
		return SetupSnapshot{}, false
	}
	return sess.snap, true
}

// Cancel aborts a registration. Idempotent: an unknown or finished id is a no-op.
func (s *SetupService) Cancel(id string) {
	s.mu.Lock()
	sess, ok := s.sessions[id]
	if ok && s.activeID == id {
		s.activeID = ""
	}
	s.mu.Unlock()

	if !ok {
		return
	}
	sess.cancel()
}

// CancelAll aborts every registration. Called on server shutdown.
func (s *SetupService) CancelAll() {
	s.mu.Lock()
	sessions := make([]*setupSession, 0, len(s.sessions))
	for _, sess := range s.sessions {
		sessions = append(sessions, sess)
	}
	s.mu.Unlock()

	for _, sess := range sessions {
		sess.cancel()
	}
}

// run drives one registration to a terminal state and records it.
func (s *SetupService) run(ctx context.Context, id string) {
	var qrSent atomic.Bool
	opts := &registration.Options{
		Source:     "clawbench",
		Domain:     s.opts.Domain,
		LarkDomain: s.opts.LarkDomain,
		// The avatar/name are only pre-fill: the user still edits them on the
		// confirmation page, so nothing here is a commitment.
		//
		// English on purpose, and NOT localized with model.Language: this string
		// becomes the description of a Feishu app that lives in the user's Feishu
		// tenant, long after this process is gone. Following the ClawBench UI
		// language would mean the same tenant gets a different app description
		// depending on which language the operator happened to be using when they
		// scanned the code — and switching the UI to English would silently mint
		// an English app. The app belongs to Feishu, so its metadata does not
		// follow our interface.
		AppPreset: &registration.AppPreset{
			Name: "ClawBench",
			Desc: "ClawBench message push bot",
		},
		OnQRCode: func(info *registration.QRCodeInfo) {
			s.mu.Lock()
			qrSent.Store(true)
			if sess, ok := s.sessions[id]; ok {
				sess.snap.QRURL = info.URL
				if info.ExpireIn > 0 {
					sess.snap.ExpiresAt = sess.snap.CreatedAt.Add(
						time.Duration(info.ExpireIn) * time.Second)
				}
				sess.snap.UpdatedAt = s.opts.Now()
			}
			s.mu.Unlock()
		},
	}

	res, err := s.opts.Register(ctx, opts)
	if err != nil {
		s.finish(id, err, qrSent.Load())
		return
	}
	if res == nil || res.ClientID == "" || res.ClientSecret == "" {
		s.finish(id, errors.New("feishu: registration returned no credentials"), qrSent.Load())
		return
	}

	openID := ""
	if res.UserInfo != nil {
		openID = res.UserInfo.OpenID
	}
	result := SetupResult{
		AppID:     res.ClientID,
		AppSecret: res.ClientSecret,
		OpenID:    openID,
	}
	if s.opts.Persist != nil {
		if err := s.opts.Persist(result); err != nil {
			s.finish(id, err, qrSent.Load())
			return
		}
	}

	s.mu.Lock()
	if sess, ok := s.sessions[id]; ok {
		sess.snap.State = SetupSuccess
		sess.snap.UpdatedAt = s.opts.Now()
	}
	s.mu.Unlock()

	if s.opts.Reload != nil {
		s.opts.Reload()
	}
}

// finish records a terminal failure, classifying the SDK's error types.
func (s *SetupService) finish(id string, err error, qrSent bool) {
	state := SetupFailed
	code := "CHANNEL_SETUP_FAILED"
	message := ""

	var denied *registration.AccessDeniedError
	var expired *registration.ExpiredError
	switch {
	case errors.As(err, &denied):
		code = "CHANNEL_SETUP_DENIED"
		message = common.T("FeishuSetupDenied")
	case errors.As(err, &expired):
		state = SetupExpired
		code = "CHANNEL_SETUP_EXPIRED"
		message = common.T("FeishuSetupExpired")
	case errors.Is(err, context.Canceled):
		state = SetupCancelled
		code = "CHANNEL_SETUP_CANCELLED"
		message = common.T("FeishuSetupCancelled")
	}
	// A registration that never produced a QR failed before the user could do
	// anything; saying "scan again" would be misleading.
	if !qrSent && message == "" {
		message = common.T("FeishuSetupNoQR")
	}

	if state != SetupCancelled {
		slog.Warn("feishu: registration failed", "error", err, "code", code)
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if sess, ok := s.sessions[id]; ok {
		sess.snap.State = state
		sess.snap.Error = code
		if sess.snap.Message == "" {
			sess.snap.Message = message
		}
		sess.snap.UpdatedAt = s.opts.Now()
	}
}

// reapLocked drops finished sessions past their TTL.
func (s *SetupService) reapLocked() {
	now := s.opts.Now()
	for id, sess := range s.sessions {
		if sess.snap.State.terminal() && now.Sub(sess.snap.UpdatedAt) > setupSessionTTL {
			delete(s.sessions, id)
			if s.activeID == id {
				s.activeID = ""
			}
		}
	}
}

// newSetupID returns a random session id (16 hex characters).
func newSetupID() string {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return time.Now().Format("20060102150405.000000")
	}
	return hex.EncodeToString(b[:])
}
