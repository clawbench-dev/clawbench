//go:build windows

package cfgwrite

import (
	"fmt"
	"os"
	"path/filepath"

	"golang.org/x/sys/windows"
)

// lockConfigDir takes the cross-process lock shared with the fleet platform,
// which also writes the local fields of this same config.yaml. Windows has no
// flock, so this is a blocking exclusive byte-range lock on the first byte of
// the same lock file. The OVERLAPPED must stay alive while the lock is held.
func lockConfigDir(configDir string) (func(), error) {
	lockPath := filepath.Join(configDir, ".config.lock")
	f, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, fmt.Errorf("failed to open config lock: %w", err)
	}
	ov := &windows.Overlapped{}
	if err := windows.LockFileEx(
		windows.Handle(f.Fd()),
		windows.LOCKFILE_EXCLUSIVE_LOCK,
		0, 1, 0, ov,
	); err != nil {
		_ = f.Close()
		return nil, fmt.Errorf("failed to lock config: %w", err)
	}
	return func() {
		_ = windows.UnlockFileEx(windows.Handle(f.Fd()), 0, 1, 0, ov)
		_ = f.Close()
	}, nil
}
