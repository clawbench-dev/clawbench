//go:build !windows

package cfgwrite

import (
	"fmt"
	"os"
	"path/filepath"
	"syscall"
)

// lockConfigDir takes the cross-process lock shared with the fleet platform,
// which also writes the local fields of this same config.yaml. Without it a
// concurrent read-modify-write from either side would drop the other's keys.
func lockConfigDir(configDir string) (func(), error) {
	lockPath := filepath.Join(configDir, ".config.lock")
	f, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, fmt.Errorf("failed to open config lock: %w", err)
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		_ = f.Close()
		return nil, fmt.Errorf("failed to lock config: %w", err)
	}
	return func() {
		_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
		_ = f.Close()
	}, nil
}
