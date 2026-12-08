package upgrade

import (
	"bytes"
	"log/slog"
	"os"
	"testing"
)

func TestMain(m *testing.M) {
	// The desktop release API fetches SHA256SUMS from github.com. Unit tests
	// must not depend on the network.
	desktopChecksumsFetch = func(string) map[string]string { return nil }
	os.Exit(m.Run())
}

func captureLogs(t *testing.T) func() string {
	t.Helper()
	var buf bytes.Buffer
	orig := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(orig) })
	return buf.String
}
