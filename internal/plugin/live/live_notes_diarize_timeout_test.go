//go:build !windows

package live

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// TestConvertToWavHonorsContext pins the reason convertToWav takes a context:
// the ffmpeg subprocess runs under the channel's single 30-minute budget. Before
// this, conversion started before the deadline existed and a stuck ffmpeg could
// hold the whole diarization job forever.
func TestConvertToWavHonorsContext(t *testing.T) {
	requirePosixShell(t)
	binDir := t.TempDir()
	fake := filepath.Join(binDir, "ffmpeg")
	if err := os.WriteFile(fake, []byte("#!/bin/sh\nsleep 5\n"), 0o755); err != nil {
		t.Fatalf("write fake ffmpeg: %v", err)
	}
	t.Setenv("PATH", binDir)

	src := filepath.Join(t.TempDir(), "channel.wav")
	if err := os.WriteFile(src, []byte("not really audio"), 0o600); err != nil {
		t.Fatalf("write source: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	start := time.Now()
	_, cleanup, err := convertToWav(ctx, src)
	cleanup()
	if err == nil {
		t.Fatal("a canceled conversion must fail")
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("convertToWav ignored its context and ran for %v", elapsed)
	}
}
