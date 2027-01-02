package handler

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"clawbench/internal/configcenter"
	"clawbench/internal/i18n"
	"clawbench/internal/model"
	"clawbench/internal/version"
)

const configCenterHeartbeatInterval = 30 * time.Second

// instanceCredMu serializes registration and credential file writes between
// the heartbeat loop and login-triggered profile reports.
var instanceCredMu sync.Mutex

func configCenterCredentialPath() string {
	return filepath.Join(model.DataDir, "config", "config-center-instance.json")
}

func readConfigCenterState() (string, int) {
	configMutex.RLock()
	defer configMutex.RUnlock()
	return strings.TrimSpace(model.ConfigInstance.ConfigCenter.URL), model.ConfigInstance.ConfigCenter.LastVersion
}

func buildInstanceReport(instanceID string, applied int) configcenter.InstanceReport {
	host, _ := os.Hostname()
	return configcenter.InstanceReport{
		InstanceID:           instanceID,
		Name:                 host,
		Hostname:             host,
		Version:              version.Get(),
		AppliedConfigVersion: applied,
	}
}

// ensureInstanceCredential returns this instance's config-center credential,
// registering it on first use. Must be called with instanceCredMu held? No:
// it takes the lock itself.
func ensureInstanceCredential(ctx context.Context, centerURL string) (configcenter.InstanceCredential, error) {
	instanceCredMu.Lock()
	defer instanceCredMu.Unlock()
	return ensureInstanceCredentialLocked(ctx, centerURL)
}

func ensureInstanceCredentialLocked(ctx context.Context, centerURL string) (configcenter.InstanceCredential, error) {
	path := configCenterCredentialPath()
	cred, err := configcenter.LoadInstanceCredential(path)
	if err != nil {
		return cred, err
	}
	if cred.InstanceID != "" && cred.Token != "" {
		return cred, nil
	}
	if cred.InstanceID == "" {
		id, idErr := configcenter.NewInstanceID()
		if idErr != nil {
			return cred, idErr
		}
		cred.InstanceID = id
	}
	_, applied := readConfigCenterState()
	for range 2 {
		token, regErr := configcenter.RegisterInstance(ctx, centerURL, buildInstanceReport(cred.InstanceID, applied), 5*time.Second)
		if errors.Is(regErr, configcenter.ErrInstanceExists) {
			id, idErr := configcenter.NewInstanceID()
			if idErr != nil {
				return cred, idErr
			}
			cred.InstanceID = id
			continue
		}
		if regErr != nil {
			return cred, regErr
		}
		cred.Token = token
		if saveErr := configcenter.SaveInstanceCredential(path, cred); saveErr != nil {
			return cred, saveErr
		}
		return cred, nil
	}
	return cred, errors.New(i18n.BackgroundText("ConfigCenterRegisterConflict"))
}

// resetInstanceCredential forgets the rejected token and picks a fresh
// instance id: the old id is still taken by the old registration, so
// re-registering it would hit 409.
func resetInstanceCredential() {
	instanceCredMu.Lock()
	defer instanceCredMu.Unlock()
	id, err := configcenter.NewInstanceID()
	if err != nil {
		return
	}
	_ = configcenter.SaveInstanceCredential(configCenterCredentialPath(), configcenter.InstanceCredential{InstanceID: id})
}

// StartConfigCenterHeartbeat registers this instance with the config center
// (if configured) and keeps sending heartbeats every 30 seconds. Failures are
// logged and retried; they never stop the instance.
func StartConfigCenterHeartbeat() {
	startConfigCenterHeartbeat(context.Background())
}

// startConfigCenterHeartbeat returns a channel that is closed when the
// background loop exits (nil when nothing was started). Tests wait on it so
// the loop cannot still be writing into a TempDir being removed.
func startConfigCenterHeartbeat(parent context.Context) <-chan struct{} {
	centerURL, _ := readConfigCenterState()
	if centerURL == "" {
		return nil
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		lastLogged := ""
		logOnce := func(err error) {
			msg := err.Error()
			if msg == lastLogged {
				return
			}
			lastLogged = msg
			slog.Warn("config center heartbeat failed", "err", err)
		}
		beat := func() {
			centerURL, applied := readConfigCenterState()
			if centerURL == "" {
				return
			}
			ctx, cancel := context.WithTimeout(parent, 10*time.Second)
			defer cancel()
			for range 2 {
				cred, err := ensureInstanceCredential(ctx, centerURL)
				if err != nil {
					logOnce(err)
					return
				}
				err = configcenter.SendHeartbeat(ctx, centerURL, cred, buildInstanceReport(cred.InstanceID, applied), 5*time.Second)
				if err == nil {
					lastLogged = ""
					return
				}
				if errors.Is(err, configcenter.ErrInstanceRejected) {
					resetInstanceCredential()
					continue
				}
				logOnce(err)
				return
			}
		}
		beat()
		ticker := time.NewTicker(configCenterHeartbeatInterval)
		defer ticker.Stop()
		for {
			select {
			case <-parent.Done():
				return
			case <-ticker.C:
				beat()
			}
		}
	}()
	return done
}

// reportEnterpriseProfileAsync sends the signed-in employee's directory
// snapshot to the config center without blocking login. It returns a channel
// closed when the goroutine exits (nil when nothing was started), so tests can
// wait for it instead of racing a TempDir removal.
func reportEnterpriseProfileAsync(id *model.EnterpriseIdentity) <-chan struct{} {
	if id == nil || id.IsZero() {
		return nil
	}
	snapshot := *id
	identityKey := enterpriseIdentityKey(id)
	if identityKey == "" {
		return nil
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		centerURL, _ := readConfigCenterState()
		if centerURL == "" {
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		profile := configcenter.UserProfile{
			Username:    snapshot.Username,
			DisplayName: snapshot.DisplayName,
			Email:       snapshot.Email,
			Department:  snapshot.Department,
			EmployeeID:  snapshot.EmployeeID,
			Title:       snapshot.Title,
			Source:      snapshot.Source,
			VerifiedAt:  snapshot.VerifiedAt.Format(time.RFC3339),
		}
		for range 2 {
			cred, err := ensureInstanceCredential(ctx, centerURL)
			if err != nil {
				slog.Warn("config center: register for profile report failed", "identity", identityKey, "err", err)
				return
			}
			err = configcenter.ReportUserProfile(ctx, centerURL, cred, identityKey, profile, 5*time.Second)
			if err == nil {
				return
			}
			if errors.Is(err, configcenter.ErrInstanceRejected) {
				resetInstanceCredential()
				continue
			}
			slog.Warn("config center: report user profile failed", "identity", identityKey, "err", err)
			return
		}
	}()
	return done
}
