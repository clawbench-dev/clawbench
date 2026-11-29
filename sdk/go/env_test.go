package app

import "testing"

func TestPort(t *testing.T) {
	t.Setenv(EnvPort, "30001")
	port, err := Port()
	if err != nil {
		t.Fatalf("Port: %v", err)
	}
	if port != 30001 {
		t.Fatalf("port %d", port)
	}
}

func TestPort_RejectsMissingAndInvalid(t *testing.T) {
	t.Setenv(EnvPort, "")
	if _, err := Port(); err == nil {
		t.Fatal("expected an error when APP_PORT is unset")
	}

	t.Setenv(EnvPort, "not-a-port")
	if _, err := Port(); err == nil {
		t.Fatal("expected an error for a non-numeric port")
	}

	t.Setenv(EnvPort, "70000")
	if _, err := Port(); err == nil {
		t.Fatal("expected an error for an out-of-range port")
	}
}

func TestWorkspace(t *testing.T) {
	t.Setenv(EnvWorkspace, "/tmp/ws")
	dir, err := Workspace()
	if err != nil {
		t.Fatalf("Workspace: %v", err)
	}
	if dir != "/tmp/ws" {
		t.Fatalf("dir %q", dir)
	}

	t.Setenv(EnvWorkspace, "")
	if _, err := Workspace(); err == nil {
		t.Fatal("expected an error when APP_WORKSPACE is unset")
	}
}
