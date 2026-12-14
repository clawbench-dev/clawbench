package model

import "testing"

func TestApplyDefaultsLiveTCPPort(t *testing.T) {
	cfg := Config{Port: 20000}
	ApplyDefaults(&cfg, nil)
	if cfg.Live.TCPPort != 20010 {
		t.Fatalf("default live.tcp_port = %d, want main+10 (20010)", cfg.Live.TCPPort)
	}

	// Explicit 0 means disabled and must not be overwritten.
	cfg = Config{Port: 20000}
	ApplyDefaults(&cfg, map[string]bool{"live.tcp_port": true})
	if cfg.Live.TCPPort != 0 {
		t.Fatalf("explicit 0 was overwritten to %d", cfg.Live.TCPPort)
	}

	// A custom main port shifts the derived default.
	cfg = Config{Port: 8080}
	ApplyDefaults(&cfg, nil)
	if cfg.Live.TCPPort != 8090 {
		t.Fatalf("derived live.tcp_port = %d, want 8090", cfg.Live.TCPPort)
	}

	// An explicit port wins.
	cfg = Config{Port: 20000, Live: LiveConfig{TCPPort: 25000}}
	ApplyDefaults(&cfg, map[string]bool{"live.tcp_port": true})
	if cfg.Live.TCPPort != 25000 {
		t.Fatalf("explicit live.tcp_port = %d, want 25000", cfg.Live.TCPPort)
	}
}
