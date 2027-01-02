package configcenter

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// InstanceCredential is the identity this instance uses when talking to the
// config center: an instance id chosen locally and the token the config center
// issued for it at first registration. Stored in a local 0600 file, never in
// config.yaml (remote config must not be able to overwrite it).
type InstanceCredential struct {
	InstanceID string `json:"instance_id"`
	Token      string `json:"token"`
}

// InstanceReport is the payload of register and heartbeat.
type InstanceReport struct {
	InstanceID           string         `json:"instance_id"`
	Name                 string         `json:"name"`
	Hostname             string         `json:"hostname"`
	Version              string         `json:"version"`
	AppliedConfigVersion int            `json:"applied_config_version"`
	Meta                 map[string]any `json:"meta,omitempty"`
}

// UserProfile is the directory snapshot reported after enterprise sign-in.
type UserProfile struct {
	Username    string `json:"username"`
	DisplayName string `json:"display_name"`
	Email       string `json:"email"`
	Department  string `json:"department"`
	EmployeeID  string `json:"employee_id"`
	Title       string `json:"title"`
	Source      string `json:"source"`
	VerifiedAt  string `json:"verified_at"`
}

// ErrInstanceRejected means the config center does not recognize this
// instance id/token pair (deleted registration, wrong token): the caller
// should register again with a new id.
var ErrInstanceRejected = errors.New("config center rejected this instance token")

// ErrInstanceExists means the locally generated instance id is already taken
// by another registration; generate a new id and retry.
var ErrInstanceExists = errors.New("instance id is already registered")

// LoadInstanceCredential reads the credential file. A missing file is not an
// error: it returns the zero credential so the caller can register.
func LoadInstanceCredential(path string) (InstanceCredential, error) {
	var cred InstanceCredential
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return cred, nil
		}
		return cred, err
	}
	if len(data) == 0 {
		return cred, nil
	}
	if err := json.Unmarshal(data, &cred); err != nil {
		return InstanceCredential{}, fmt.Errorf("%s: %w", tr("ConfigCenterCredentialCorrupt"), err)
	}
	return cred, nil
}

// SaveInstanceCredential writes the credential file atomically with 0600.
func SaveInstanceCredential(path string, cred InstanceCredential) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(cred, "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

// NewInstanceID returns a random instance id (lowercase hex).
func NewInstanceID() (string, error) {
	buf := make([]byte, 16)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return hex.EncodeToString(buf), nil
}

// RegisterInstance asks the config center to register this instance and
// returns the issued token. A 409 is reported as ErrInstanceExists so the
// caller can generate a fresh id.
func RegisterInstance(ctx context.Context, baseURL string, report InstanceReport, timeout time.Duration) (string, error) {
	if timeout <= 0 {
		timeout = 5 * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	endpoint := strings.TrimRight(strings.TrimSpace(baseURL), "/") + "/api/config-center/instances/register"
	body, err := json.Marshal(report)
	if err != nil {
		return "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return "", fmt.Errorf("%s: %w", tr("ConfigCenterBadURL"), err)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", fmt.Errorf("%s: %w", tr("ConfigCenterUnreachable", map[string]any{"URL": baseURL}), err)
	}
	defer func() { _ = resp.Body.Close() }()
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode == http.StatusConflict {
		return "", ErrInstanceExists
	}
	if resp.StatusCode != http.StatusCreated {
		return "", fmt.Errorf("%s", tr("ConfigCenterRegisterFailed", map[string]any{keyStatus: resp.StatusCode, keyBody: truncateBody(data)}))
	}
	var out struct {
		Token string `json:"token"`
	}
	if err := json.Unmarshal(data, &out); err != nil {
		return "", fmt.Errorf("%s: %w", tr("ConfigCenterRegisterBadResponse"), err)
	}
	if strings.TrimSpace(out.Token) == "" {
		return "", errors.New(tr("ConfigCenterNoToken"))
	}
	return out.Token, nil
}

// SendHeartbeat sends one heartbeat authenticated by the instance token.
func SendHeartbeat(ctx context.Context, baseURL string, cred InstanceCredential, report InstanceReport, timeout time.Duration) error {
	if timeout <= 0 {
		timeout = 5 * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	endpoint := strings.TrimRight(strings.TrimSpace(baseURL), "/") + "/api/config-center/instances/heartbeat"
	report.InstanceID = cred.InstanceID
	body, err := json.Marshal(report)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("%s: %w", tr("ConfigCenterBadURL"), err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+cred.Token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return fmt.Errorf("%s: %w", tr("ConfigCenterUnreachable", map[string]any{"URL": baseURL}), err)
	}
	defer func() { _ = resp.Body.Close() }()
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusNotFound {
		return ErrInstanceRejected
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("%s", tr("ConfigCenterHeartbeatFailed", map[string]any{keyStatus: resp.StatusCode, keyBody: truncateBody(data)}))
	}
	return nil
}

// ReportUserProfile sends the signed-in employee's directory snapshot to the
// config center.
func ReportUserProfile(ctx context.Context, baseURL string, cred InstanceCredential, identity string, profile UserProfile, timeout time.Duration) error {
	if timeout <= 0 {
		timeout = 5 * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	endpoint := strings.TrimRight(strings.TrimSpace(baseURL), "/") + "/api/config-center/users/" + url.PathEscape(identity) + "/profile"
	body, err := json.Marshal(profile)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Instance-Id", cred.InstanceID)
	req.Header.Set("Authorization", "Bearer "+cred.Token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusNotFound {
		return ErrInstanceRejected
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("%s", tr("ConfigCenterProfileFailed", map[string]any{keyStatus: resp.StatusCode, keyBody: truncateBody(data)}))
	}
	return nil
}
