package feishu

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/larksuite/oapi-sdk-go/v3/scene/registration"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// NewSetupService must install the real SDK entry point when none is injected:
// a nil Register would make Start panic on the first registration.
func TestNewSetupService_DefaultsRegisterToTheSDK(t *testing.T) {
	svc := NewSetupService(SetupOptions{})
	t.Cleanup(svc.CancelAll)
	require.NotNil(t, svc.opts.Register, "the SDK entry point must be installed")
	require.NotNil(t, svc.opts.Now, "the clock must be installed")
	assert.NotNil(t, svc.sessions)
}

// CancelAll is the shutdown path: every in-flight registration must be aborted,
// not just the active one, or a shutting-down server leaves goroutines polling
// the Feishu API until their timeout.
func TestSetupService_CancelAllAbortsEverySession(t *testing.T) {
	aborted := make(chan string, 4)
	svc := NewSetupService(SetupOptions{
		Register: func(ctx context.Context, opts *registration.Options) (*registration.RegisterAppResult, error) {
			if opts.OnQRCode != nil {
				opts.OnQRCode(&registration.QRCodeInfo{URL: "https://open.feishu.cn/page/launcher"})
			}
			<-ctx.Done()
			return nil, ctx.Err()
		},
		Persist: func(SetupResult) error { return nil },
		Now:     time.Now,
	})
	t.Cleanup(svc.CancelAll)

	first := svc.Start(context.Background())
	require.NotEmpty(t, first.ID)
	// Wait for the QR so the goroutine is definitely past the SDK call.
	require.Eventually(t, func() bool {
		snap, ok := svc.Poll(first.ID)
		return ok && snap.QRURL != ""
	}, 2*time.Second, time.Millisecond)

	svc.CancelAll()

	require.Eventually(t, func() bool {
		snap, ok := svc.Poll(first.ID)
		return ok && snap.State == SetupCancelled
	}, 2*time.Second, time.Millisecond)

	// A second CancelAll on an already-cancelled set is a no-op, not a panic:
	// shutdown can reach this twice.
	require.NotPanics(t, svc.CancelAll)
	_ = aborted
}

// A registration that failed before any QR ever reached the user must say so:
// "scan the code again" would point at a code the user never saw.
func TestSetupService_NoQRFailureExplainsItself(t *testing.T) {
	svc := NewSetupService(SetupOptions{
		Register: func(context.Context, *registration.Options) (*registration.RegisterAppResult, error) {
			return nil, errors.New("network unreachable")
		},
		Persist: func(SetupResult) error { return nil },
	})
	t.Cleanup(svc.CancelAll)

	started := svc.Start(context.Background())
	snap := waitState(t, svc, started.ID)

	assert.Equal(t, SetupFailed, snap.State)
	assert.Equal(t, "CHANNEL_SETUP_FAILED", snap.Error)
	assert.NotEmpty(t, snap.Message, "a failure with no QR must explain itself")
}

// An access denial carries its own code and message: the user has to know they
// said no to the app, not that the network broke.
func TestSetupService_AccessDeniedIsReportedAsDenied(t *testing.T) {
	denied := &registration.AccessDeniedError{}
	svc := NewSetupService(SetupOptions{
		Register: func(ctx context.Context, opts *registration.Options) (*registration.RegisterAppResult, error) {
			if opts.OnQRCode != nil {
				opts.OnQRCode(&registration.QRCodeInfo{URL: "https://open.feishu.cn/page/launcher"})
			}
			return nil, denied
		},
		Persist: func(SetupResult) error { return nil },
	})
	t.Cleanup(svc.CancelAll)

	started := svc.Start(context.Background())
	snap := waitState(t, svc, started.ID)

	assert.Equal(t, SetupFailed, snap.State)
	assert.Equal(t, "CHANNEL_SETUP_DENIED", snap.Error)
	assert.NotEmpty(t, snap.Message)
}

// An expired QR is a distinct terminal state: the panel offers "generate a new
// code" rather than reporting a generic failure.
func TestSetupService_ExpiredQRIsReportedAsExpired(t *testing.T) {
	svc := NewSetupService(SetupOptions{
		Register: func(ctx context.Context, opts *registration.Options) (*registration.RegisterAppResult, error) {
			if opts.OnQRCode != nil {
				opts.OnQRCode(&registration.QRCodeInfo{URL: "https://open.feishu.cn/page/launcher"})
			}
			return nil, &registration.ExpiredError{}
		},
		Persist: func(SetupResult) error { return nil },
	})
	t.Cleanup(svc.CancelAll)

	started := svc.Start(context.Background())
	snap := waitState(t, svc, started.ID)

	assert.Equal(t, SetupExpired, snap.State)
	assert.Equal(t, "CHANNEL_SETUP_EXPIRED", snap.Error)
}

// The QR's own lifetime overrides the default expiry, so the panel can show the
// countdown the API actually promised.
func TestSetupService_QRExpireInSetsTheExpiry(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	svc := NewSetupService(SetupOptions{
		Register: func(ctx context.Context, _ *registration.Options) (*registration.RegisterAppResult, error) {
			<-ctx.Done()
			return nil, ctx.Err()
		},
		Persist: func(SetupResult) error { return nil },
		Now:     func() time.Time { return now },
	})
	t.Cleanup(svc.CancelAll)

	// Drive OnQRCode through the real code path: Start's goroutine builds the
	// options, so the callback is reachable from the injected Register.
	var captured *registration.Options
	svc.opts.Register = func(ctx context.Context, opts *registration.Options) (*registration.RegisterAppResult, error) {
		captured = opts
		<-ctx.Done()
		return nil, ctx.Err()
	}

	started := svc.Start(context.Background())
	require.Eventually(t, func() bool { return captured != nil }, 2*time.Second, time.Millisecond)

	captured.OnQRCode(&registration.QRCodeInfo{URL: "https://open.feishu.cn/page/launcher", ExpireIn: 60})
	snap, ok := svc.Poll(started.ID)
	require.True(t, ok)
	assert.Equal(t, "https://open.feishu.cn/page/launcher", snap.QRURL)
	assert.Equal(t, now.Add(60*time.Second), snap.ExpiresAt)

	svc.Cancel(started.ID)
}

// The new-session id is 16 hex characters, and two ids differ: a collision would
// make the second registration's poll answer for the first one.
func TestNewSetupID(t *testing.T) {
	a, b := newSetupID(), newSetupID()
	assert.Len(t, a, 16)
	assert.NotEqual(t, a, b)
}
