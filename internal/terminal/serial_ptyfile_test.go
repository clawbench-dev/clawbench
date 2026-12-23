package terminal

import "testing"

func TestSerialBackendHasNoPTYFile(t *testing.T) {
	b := &serialBackend{}
	if got := b.ptyFile(); got != nil {
		t.Fatalf("serial backend must not expose a PTY file, got %v", got)
	}
}
