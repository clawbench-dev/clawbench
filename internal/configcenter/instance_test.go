package configcenter

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

func TestInstanceCredentialRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config", "config-center-instance.json")
	cred, err := LoadInstanceCredential(path)
	if err != nil || cred.InstanceID != "" || cred.Token != "" {
		t.Fatalf("missing file = %+v, %v", cred, err)
	}
	want := InstanceCredential{InstanceID: "inst-1", Token: "secret-token"}
	if err := SaveInstanceCredential(path, want); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	// Windows 不保留 Unix 权限位（Go 报 0666），这条断言只在别的平台有意义。
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Fatalf("credential file mode = %o, want 600", info.Mode().Perm())
	}
	got, err := LoadInstanceCredential(path)
	if err != nil || got != want {
		t.Fatalf("load = %+v, %v", got, err)
	}
}

func TestInstanceClientRegisterHeartbeatAndProfile(t *testing.T) {
	var heartbeatSeen bool
	var profileSeen UserProfile
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/config-center/instances/register":
			var rep InstanceReport
			_ = json.NewDecoder(r.Body).Decode(&rep)
			if rep.InstanceID == "taken" {
				w.WriteHeader(http.StatusConflict)
				_, _ = w.Write([]byte(`{"error":"instance_exists"}`))
				return
			}
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(map[string]any{"instance_id": rep.InstanceID, "token": "tok-123"})
		case "/api/config-center/instances/heartbeat":
			if r.Header.Get("Authorization") != "Bearer tok-123" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			var rep InstanceReport
			_ = json.NewDecoder(r.Body).Decode(&rep)
			if rep.InstanceID != "inst-1" || rep.AppliedConfigVersion != 3 || rep.Version != "1.0.0" {
				t.Errorf("heartbeat payload = %+v", rep)
			}
			heartbeatSeen = true
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
		case "/api/config-center/users/10086/profile":
			if r.Header.Get("X-Instance-Id") != "inst-1" || r.Header.Get("Authorization") != "Bearer tok-123" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			_ = json.NewDecoder(r.Body).Decode(&profileSeen)
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	ctx := context.Background()
	if _, err := RegisterInstance(ctx, srv.URL, InstanceReport{InstanceID: "taken"}, time.Second); !errors.Is(err, ErrInstanceExists) {
		t.Fatalf("409 err = %v", err)
	}
	token, err := RegisterInstance(ctx, srv.URL, InstanceReport{InstanceID: "inst-1"}, time.Second)
	if err != nil || token != "tok-123" {
		t.Fatalf("register token=%q err=%v", token, err)
	}
	cred := InstanceCredential{InstanceID: "inst-1", Token: token}
	rep := InstanceReport{InstanceID: "inst-1", Version: "1.0.0", AppliedConfigVersion: 3}
	if err := SendHeartbeat(ctx, srv.URL, cred, rep, time.Second); err != nil {
		t.Fatal(err)
	}
	if !heartbeatSeen {
		t.Fatal("heartbeat not seen")
	}
	bad := InstanceCredential{InstanceID: "inst-1", Token: "wrong"}
	if err := SendHeartbeat(ctx, srv.URL, bad, rep, time.Second); !errors.Is(err, ErrInstanceRejected) {
		t.Fatalf("rejected heartbeat err = %v", err)
	}
	if err := ReportUserProfile(ctx, srv.URL, cred, "10086", UserProfile{DisplayName: "Alice", Department: "研发部"}, time.Second); err != nil {
		t.Fatal(err)
	}
	if profileSeen.DisplayName != "Alice" || profileSeen.Department != "研发部" {
		t.Fatalf("profile payload = %+v", profileSeen)
	}
}
