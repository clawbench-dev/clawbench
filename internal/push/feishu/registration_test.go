package feishu

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/larksuite/oapi-sdk-go/v3/scene/registration"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fakeRegister drives RegisterApp's contract without a live tenant: it hands the
// QR URL to the callback, then returns whatever the test scripted.
type fakeRegister struct {
	qrURL  string
	expire int
	result *registration.RegisterAppResult
	err    error
}

func (f *fakeRegister) run(ctx context.Context, opts *registration.Options) (*registration.RegisterAppResult, error) {
	if f.qrURL != "" && opts.OnQRCode != nil {
		opts.OnQRCode(&registration.QRCodeInfo{URL: f.qrURL, ExpireIn: f.expire})
	}
	if f.err != nil {
		return nil, f.err
	}
	return f.result, nil
}

// waitState blocks until the session reaches a terminal state, so tests never
// race the registration goroutine.
func waitState(t *testing.T, svc *SetupService, id string) SetupSnapshot {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		snap, ok := svc.Poll(id)
		require.True(t, ok)
		if snap.State.terminal() {
			return snap
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatalf("session %s never reached a terminal state", id)
	return SetupSnapshot{}
}

// TestSetupService_SuccessPersistsCredentials pins the whole happy path: the QR
// reaches the caller, the credentials are persisted exactly once, and the reload
// hook fires only after a durable write.
func TestSetupService_SuccessPersistsCredentials(t *testing.T) {
	fake := &fakeRegister{
		qrURL:  "https://open.feishu.cn/page/launcher?user_code=ABCD-1234",
		expire: 600,
		result: &registration.RegisterAppResult{
			ClientID:     "cli_from_scan",
			ClientSecret: "secret_from_scan",
			UserInfo:     &registration.UserInfo{OpenID: "ou_scanner"},
		},
	}

	// The callbacks run on the registration goroutine; guard them so the
	// assertions below are not a data race.
	var mu sync.Mutex
	var persisted []SetupResult
	reloaded := 0
	svc := NewSetupService(SetupOptions{
		Register: fake.run,
		Persist: func(r SetupResult) error {
			mu.Lock()
			defer mu.Unlock()
			persisted = append(persisted, r)
			return nil
		},
		Reload: func() {
			mu.Lock()
			defer mu.Unlock()
			reloaded++
		},
	})
	t.Cleanup(svc.CancelAll)

	started := svc.Start(context.Background())
	require.Equal(t, SetupWaiting, started.State)

	snap := waitState(t, svc, started.ID)
	assert.Equal(t, SetupSuccess, snap.State)
	assert.Equal(t, fake.qrURL, snap.QRURL)
	assert.Empty(t, snap.Error)

	mu.Lock()
	defer mu.Unlock()
	require.Len(t, persisted, 1)
	assert.Equal(t, "cli_from_scan", persisted[0].AppID)
	assert.Equal(t, "secret_from_scan", persisted[0].AppSecret)
	assert.Equal(t, "ou_scanner", persisted[0].OpenID)
	assert.Equal(t, 1, reloaded)
}

// TestSetupService_PersistFailureIsTerminal pins that a session reporting
// success is only ever reported after a durable write: if the write fails, the
// session must fail too, and the reload hook must not run.
func TestSetupService_PersistFailureIsTerminal(t *testing.T) {
	fake := &fakeRegister{
		qrURL:  "https://open.feishu.cn/page/launcher?user_code=ABCD-1234",
		result: &registration.RegisterAppResult{ClientID: "cli_x", ClientSecret: "sec_x"},
	}
	var mu sync.Mutex
	reloaded := 0
	svc := NewSetupService(SetupOptions{
		Register: fake.run,
		Persist:  func(SetupResult) error { return errors.New("disk full") },
		Reload: func() {
			mu.Lock()
			defer mu.Unlock()
			reloaded++
		},
	})
	t.Cleanup(svc.CancelAll)

	started := svc.Start(context.Background())
	snap := waitState(t, svc, started.ID)

	assert.Equal(t, SetupFailed, snap.State)
	assert.Equal(t, "CHANNEL_SETUP_FAILED", snap.Error)
	mu.Lock()
	defer mu.Unlock()
	assert.Zero(t, reloaded)
}

// TestSetupService_MapsSDKOutcomes pins that each SDK error keeps its own state
// instead of collapsing into a generic failure: "you cancelled" and "the code
// expired" need different advice.
func TestSetupService_MapsSDKOutcomes(t *testing.T) {
	tests := []struct {
		name      string
		err       error
		wantState SetupState
		wantCode  string
	}{
		{
			name:      "denied on the phone",
			err:       &registration.AccessDeniedError{RegisterAppError: &registration.RegisterAppError{Code: "access_denied"}},
			wantState: SetupFailed,
			wantCode:  "CHANNEL_SETUP_DENIED",
		},
		{
			name:      "QR expired",
			err:       &registration.ExpiredError{RegisterAppError: &registration.RegisterAppError{Code: "expired_token"}},
			wantState: SetupExpired,
			wantCode:  "CHANNEL_SETUP_EXPIRED",
		},
		{
			name:      "cancelled locally",
			err:       context.Canceled,
			wantState: SetupCancelled,
			wantCode:  "CHANNEL_SETUP_CANCELLED",
		},
		{
			name:      "anything else",
			err:       errors.New("network down"),
			wantState: SetupFailed,
			wantCode:  "CHANNEL_SETUP_FAILED",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			svc := NewSetupService(SetupOptions{
				Register: (&fakeRegister{qrURL: "https://open.feishu.cn/page/launcher", err: tc.err}).run,
				Persist:  func(SetupResult) error { return nil },
			})
			t.Cleanup(svc.CancelAll)
			started := svc.Start(context.Background())
			snap := waitState(t, svc, started.ID)
			assert.Equal(t, tc.wantState, snap.State)
			assert.Equal(t, tc.wantCode, snap.Error)
		})
	}
}

// TestSetupService_StartIsIdempotent pins that re-entering the settings panel
// does not spawn a second registration: the first one would keep polling for ten
// minutes with no way to reach it.
func TestSetupService_StartIsIdempotent(t *testing.T) {
	release := make(chan struct{})
	svc := NewSetupService(SetupOptions{
		Register: func(ctx context.Context, opts *registration.Options) (*registration.RegisterAppResult, error) {
			if opts.OnQRCode != nil {
				opts.OnQRCode(&registration.QRCodeInfo{URL: "https://open.feishu.cn/page/launcher"})
			}
			select {
			case <-release:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
			return &registration.RegisterAppResult{ClientID: "a", ClientSecret: "b"}, nil
		},
		Persist: func(SetupResult) error { return nil },
	})
	t.Cleanup(svc.CancelAll)

	first := svc.Start(context.Background())
	second := svc.Start(context.Background())

	assert.Equal(t, first.ID, second.ID, "a second Start must reuse the session in flight")
	close(release)
	waitState(t, svc, first.ID)

	// Done: the next Start is a fresh session.
	release2 := make(chan struct{})
	svc.opts.Register = func(ctx context.Context, opts *registration.Options) (*registration.RegisterAppResult, error) {
		if opts.OnQRCode != nil {
			opts.OnQRCode(&registration.QRCodeInfo{URL: "https://open.feishu.cn/page/launcher"})
		}
		select {
		case <-release2:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
		return &registration.RegisterAppResult{ClientID: "c", ClientSecret: "d"}, nil
	}
	third := svc.Start(context.Background())
	assert.NotEqual(t, first.ID, third.ID)
	close(release2)
}

// TestSetupService_CancelStopsTheRegistration pins that cancelling reaches the
// running goroutine rather than only flipping a flag.
func TestSetupService_CancelStopsTheRegistration(t *testing.T) {
	svc := NewSetupService(SetupOptions{
		Register: func(ctx context.Context, opts *registration.Options) (*registration.RegisterAppResult, error) {
			if opts.OnQRCode != nil {
				opts.OnQRCode(&registration.QRCodeInfo{URL: "https://open.feishu.cn/page/launcher"})
			}
			<-ctx.Done()
			return nil, ctx.Err()
		},
		Persist: func(SetupResult) error { return nil },
	})
	t.Cleanup(svc.CancelAll)

	started := svc.Start(context.Background())
	svc.Cancel(started.ID)

	snap := waitState(t, svc, started.ID)
	assert.Equal(t, SetupCancelled, snap.State)
}

// TestSetupService_PollUnknownID pins that a reaped or never-seen session reports
// false, so the HTTP layer can answer 404 and the panel starts a fresh flow
// instead of polling a dead id forever.
func TestSetupService_PollUnknownID(t *testing.T) {
	svc := NewSetupService(SetupOptions{Register: (&fakeRegister{}).run})
	t.Cleanup(svc.CancelAll)
	_, ok := svc.Poll("nope")
	assert.False(t, ok)
}

// TestSetupService_ReapsFinishedSessions pins that a finished session does not
// accumulate: after its TTL the id is gone rather than readable forever.
func TestSetupService_ReapsFinishedSessions(t *testing.T) {
	now := time.Now()
	fake := &fakeRegister{
		qrURL:  "https://open.feishu.cn/page/launcher",
		result: &registration.RegisterAppResult{ClientID: "a", ClientSecret: "b"},
	}
	svc := NewSetupService(SetupOptions{
		Register: fake.run,
		Persist:  func(SetupResult) error { return nil },
		Now:      func() time.Time { return now },
	})
	t.Cleanup(svc.CancelAll)

	first := svc.Start(context.Background())
	waitState(t, svc, first.ID)

	// Advance past the TTL; the next Start reaps the old session.
	now = now.Add(setupSessionTTL + time.Minute)
	svc.Start(context.Background())

	_, ok := svc.Poll(first.ID)
	assert.False(t, ok, "a finished session past its TTL must be gone")
}

// TestSetupService_MissingCredentialsIsAFailure pins that an API that returns
// nothing usable never reports success — a green card with no credentials would
// leave the channel dead while the panel claims otherwise.
func TestSetupService_MissingCredentialsIsAFailure(t *testing.T) {
	svc := NewSetupService(SetupOptions{
		Register: func(ctx context.Context, opts *registration.Options) (*registration.RegisterAppResult, error) {
			if opts.OnQRCode != nil {
				opts.OnQRCode(&registration.QRCodeInfo{URL: "https://open.feishu.cn/page/launcher"})
			}
			return &registration.RegisterAppResult{ClientID: "cli_only"}, nil
		},
		Persist: func(SetupResult) error { return nil },
	})
	t.Cleanup(svc.CancelAll)

	started := svc.Start(context.Background())
	snap := waitState(t, svc, started.ID)
	assert.Equal(t, SetupFailed, snap.State)
	assert.Equal(t, "CHANNEL_SETUP_FAILED", snap.Error)
}
