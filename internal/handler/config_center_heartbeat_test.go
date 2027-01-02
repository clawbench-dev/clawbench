package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"clawbench/internal/configcenter"
	"clawbench/internal/model"
)

func withConfigCenterTestDir(t *testing.T) {
	t.Helper()
	origDir := model.DataDir
	origCfg := model.ConfigInstance
	t.Cleanup(func() {
		model.DataDir = origDir
		model.ConfigInstance = origCfg
	})
	model.DataDir = t.TempDir()
	model.ConfigInstance = model.Config{}
}

func TestEnsureInstanceCredentialRetriesOnConflict(t *testing.T) {
	withConfigCenterTestDir(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var rep configcenter.InstanceReport
		_ = json.NewDecoder(r.Body).Decode(&rep)
		if rep.InstanceID == "taken" {
			w.WriteHeader(http.StatusConflict)
			return
		}
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(map[string]any{"token": "tok-new"})
	}))
	defer srv.Close()

	path := configCenterCredentialPath()
	if err := configcenter.SaveInstanceCredential(path, configcenter.InstanceCredential{InstanceID: "taken"}); err != nil {
		t.Fatal(err)
	}
	cred, err := ensureInstanceCredential(context.Background(), srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	if cred.InstanceID == "taken" || cred.Token != "tok-new" {
		t.Fatalf("credential after conflict = %+v", cred)
	}
	saved, err := configcenter.LoadInstanceCredential(path)
	if err != nil || saved != cred {
		t.Fatalf("saved credential = %+v, %v", saved, err)
	}
}

func TestHeartbeatRegistersAndReportsAppliedVersion(t *testing.T) {
	withConfigCenterTestDir(t)
	model.ConfigInstance.ConfigCenter.URL = "http://placeholder"
	model.ConfigInstance.ConfigCenter.LastVersion = 4

	heartbeat := make(chan configcenter.InstanceReport, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/config-center/instances/register":
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(map[string]any{"token": "tok-1"})
		case "/api/config-center/instances/heartbeat":
			if r.Header.Get("Authorization") != "Bearer tok-1" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			var rep configcenter.InstanceReport
			_ = json.NewDecoder(r.Body).Decode(&rep)
			select {
			case heartbeat <- rep:
			default:
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()
	model.ConfigInstance.ConfigCenter.URL = srv.URL

	ctx, cancel := context.WithCancel(context.Background())
	loopDone := startConfigCenterHeartbeat(ctx)
	t.Cleanup(func() {
		cancel()
		<-loopDone // wait for the loop to stop before TempDir is removed
	})

	select {
	case rep := <-heartbeat:
		if rep.AppliedConfigVersion != 4 || rep.InstanceID == "" {
			t.Fatalf("heartbeat = %+v", rep)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("no heartbeat sent")
	}
	cred, err := configcenter.LoadInstanceCredential(configCenterCredentialPath())
	if err != nil || cred.InstanceID == "" || cred.Token != "tok-1" {
		t.Fatalf("credential = %+v, %v", cred, err)
	}
}

func TestReportEnterpriseProfileAsyncSendsDirectorySnapshot(t *testing.T) {
	withConfigCenterTestDir(t)
	profiles := make(chan configcenter.UserProfile, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/config-center/instances/register":
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(map[string]any{"token": "tok-2"})
		case "/api/config-center/users/10086/profile":
			if r.Header.Get("X-Instance-Id") == "" || r.Header.Get("Authorization") != "Bearer tok-2" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			var p configcenter.UserProfile
			_ = json.NewDecoder(r.Body).Decode(&p)
			profiles <- p
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()
	model.ConfigInstance.ConfigCenter.URL = srv.URL

	verified := time.Date(2026, 12, 30, 10, 0, 0, 0, time.UTC)
	profileDone := reportEnterpriseProfileAsync(&model.EnterpriseIdentity{
		Username: "alice", DisplayName: "Alice Zhang", Email: "alice@example.com",
		Department: "研发部", EmployeeID: "10086", Title: "工程师", Source: "oidc", VerifiedAt: verified,
	})

	select {
	case p := <-profiles:
		if p.DisplayName != "Alice Zhang" || p.Department != "研发部" || p.EmployeeID != "10086" || p.Source != "oidc" || p.VerifiedAt != verified.Format(time.RFC3339) {
			t.Fatalf("profile = %+v", p)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("no profile reported")
	}
	<-profileDone
	if _, err := os.Stat(filepath.Join(model.DataDir, "config", "config-center-instance.json")); err != nil {
		t.Fatalf("credential file missing: %v", err)
	}
}
