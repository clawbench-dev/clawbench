package deviceaccess

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"clawbench/internal/store"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func waitHookEvent(t *testing.T, ch <-chan string, want string) {
	t.Helper()
	select {
	case got := <-ch:
		if got != want {
			t.Fatalf("hook event = %q, want %q", got, want)
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("timed out waiting for hook event %q", want)
	}
}

// TestAddAttachHookReceivesAttachAndDetach covers the attach-hook registry:
// hooks fire on Attach and Detach, and the returned remove func unregisters
// the hook exactly once (a second call is a no-op).
func TestAddAttachHookReceivesAttachAndDetach(t *testing.T) {
	events := make(chan string, 8)
	remove := AddAttachHook(func(deviceID string, online bool) {
		events <- fmt.Sprintf("%s:%v", deviceID, online)
	})

	b := NewBroker()
	s := b.Attach("hook-dev", 1, func(DeviceCommand) bool { return true })
	waitHookEvent(t, events, "hook-dev:true")

	b.Detach(s)
	waitHookEvent(t, events, "hook-dev:false")

	// Removing twice must not panic or affect a different hook's id.
	remove()
	remove()

	// Register a sentinel hook; once it fires we know notifyAttach has run for
	// the event and the removed hook must not have received it.
	other := make(chan string, 8)
	removeOther := AddAttachHook(func(deviceID string, online bool) {
		other <- fmt.Sprintf("%s:%v", deviceID, online)
	})
	defer removeOther()

	s2 := b.Attach("hook-dev", 2, func(DeviceCommand) bool { return true })
	waitHookEvent(t, other, "hook-dev:true")
	select {
	case got := <-events:
		t.Fatalf("removed hook still received %q", got)
	default:
	}
	b.Detach(s2)
	waitHookEvent(t, other, "hook-dev:false")
	select {
	case got := <-events:
		t.Fatalf("removed hook still received %q", got)
	default:
	}
}

// TestRenameAndReportDeviceNameWriteErrors covers the error branches when the
// underlying database write fails (closed handle).
func TestRenameAndReportDeviceNameWriteErrors(t *testing.T) {
	db, err := sql.Open("sqlite", ":memory:")
	require.NoError(t, err)
	_, err = db.Exec(testDeviceDDL)
	require.NoError(t, err)
	restore := store.SetDBForTest(db, db)
	defer restore()

	require.NoError(t, db.Close())

	_, err = RenameDevice("dev-1", "新名字")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "rename device")

	err = ReportDeviceName("dev-1", "reported")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "report device name")
}

// rowsAffectedErrResult is a driver.Result whose RowsAffected always fails,
// used to hit the "count renamed devices" error branch.
type rowsAffectedErrResult struct{}

func (rowsAffectedErrResult) LastInsertId() (int64, error) { return 0, nil }
func (rowsAffectedErrResult) RowsAffected() (int64, error) {
	return 0, errors.New("rows affected unavailable")
}

type rowsErrDriver struct{}

func (rowsErrDriver) Open(string) (driver.Conn, error) { return rowsErrConn{}, nil }

type rowsErrConn struct{}

func (rowsErrConn) Prepare(string) (driver.Stmt, error) { return rowsErrStmt{}, nil }
func (rowsErrConn) Close() error                        { return nil }
func (rowsErrConn) Begin() (driver.Tx, error)           { return nil, errors.New("no tx") }

type rowsErrStmt struct{}

func (rowsErrStmt) Close() error  { return nil }
func (rowsErrStmt) NumInput() int { return -1 }
func (rowsErrStmt) Exec([]driver.Value) (driver.Result, error) {
	return rowsAffectedErrResult{}, nil
}

func (rowsErrStmt) Query([]driver.Value) (driver.Rows, error) {
	return nil, errors.New("no rows")
}

var registerRowsErrDriverOnce sync.Once

func TestRenameDeviceRowsAffectedError(t *testing.T) {
	registerRowsErrDriverOnce.Do(func() {
		sql.Register("deviceaccess-rows-err", rowsErrDriver{})
	})
	db, err := sql.Open("deviceaccess-rows-err", "")
	require.NoError(t, err)
	restore := store.SetDBForTest(db, db)
	defer restore()
	defer db.Close()

	_, err = RenameDevice("dev-1", "新名字")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "count renamed devices")
}

// TestOpenInboundStreamValidation covers the early-return guards: empty stream
// id, unknown/offline device, and a session that has no stream sender.
func TestOpenInboundStreamValidation(t *testing.T) {
	b := NewBroker()

	_, err := b.OpenInboundStream("dev-1", "", ProtoSSH, "127.0.0.1", 22)
	require.ErrorIs(t, err, ErrStreamNotFound)

	_, err = b.OpenInboundStream("offline", "s1", ProtoSSH, "127.0.0.1", 22)
	require.ErrorIs(t, err, ErrDeviceOffline)

	// Attached without a stream sender: the connection predates the data plane.
	session := b.Attach("dev-no-stream", 1, func(DeviceCommand) bool { return true })
	defer b.Detach(session)
	_, err = b.OpenInboundStream("dev-no-stream", "s1", ProtoSSH, "127.0.0.1", 22)
	require.ErrorIs(t, err, ErrUnsupportedCommand)
	assert.Equal(t, 0, b.ActiveStreams())
}

// TestOpenInboundStreamSendFailure: if writing the ready frame fails the
// device is gone; the stream must not linger and OpenInboundStream reports
// ErrDeviceOffline.
func TestOpenInboundStreamSendFailure(t *testing.T) {
	b := NewBroker()
	session := b.Attach("dev-fail", 1, func(DeviceCommand) bool { return true })
	defer b.Detach(session)
	session.SetStreamSender(func(StreamFrame) bool { return false })

	_, err := b.OpenInboundStream("dev-fail", "s1", ProtoSSH, "127.0.0.1", 22)
	require.ErrorIs(t, err, ErrDeviceOffline)
	assert.Equal(t, 0, b.ActiveStreams())
}

// TestOpenInboundStreamHandshakeAndData: the device opens an inbound stream,
// receives the server's ready frame, and both directions flow on the returned
// handle.
func TestOpenInboundStreamHandshakeAndData(t *testing.T) {
	b := NewBroker()
	var mu sync.Mutex
	var frames []StreamFrame
	session := b.Attach("dev-in", 1, func(DeviceCommand) bool { return true })
	defer b.Detach(session)
	session.SetStreamSender(func(f StreamFrame) bool {
		mu.Lock()
		frames = append(frames, f)
		mu.Unlock()
		return true
	})

	s, err := b.OpenInboundStream("dev-in", "in-1", ProtoSSH, "127.0.0.1", 22)
	require.NoError(t, err)
	defer b.CloseStream(s.id)
	require.Equal(t, 1, b.ActiveStreams())

	mu.Lock()
	require.Len(t, frames, 1)
	assert.Equal(t, "in-1", frames[0].StreamID)
	assert.Equal(t, "ready", frames[0].Kind)
	assert.True(t, frames[0].OK)
	mu.Unlock()

	require.True(t, b.DeliverStreamData("dev-in", s.id, []byte("ping")))
	chunk, ok := s.Read(context.Background())
	require.True(t, ok)
	assert.Equal(t, "ping", string(chunk))

	b.CloseStreamFromDevice("dev-in", s.id)
	_, ok = s.Read(context.Background())
	assert.False(t, ok)
}

// TestOpenInboundStreamLimit: once the per-device stream cap is reached the
// next inbound stream is refused with ErrStreamLimit and the count is unchanged.
func TestOpenInboundStreamLimit(t *testing.T) {
	b := NewBroker()
	session := b.Attach("dev-cap", 1, func(DeviceCommand) bool { return true })
	defer b.Detach(session)
	session.SetStreamSender(func(StreamFrame) bool { return true })

	ids := make([]string, 0, maxStreamsPerDevice)
	for i := range maxStreamsPerDevice {
		s, err := b.OpenInboundStream("dev-cap", fmt.Sprintf("cap-%d", i), ProtoSSH, "127.0.0.1", 22)
		require.NoError(t, err)
		ids = append(ids, s.id)
	}
	t.Cleanup(func() {
		for _, id := range ids {
			b.CloseStream(id)
		}
	})
	_, err := b.OpenInboundStream("dev-cap", "cap-overflow", ProtoSSH, "127.0.0.1", 22)
	require.ErrorIs(t, err, ErrStreamLimit)
	assert.Equal(t, maxStreamsPerDevice, b.ActiveStreams())
}
