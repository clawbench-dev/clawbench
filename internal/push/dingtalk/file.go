package dingtalk

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"mime/multipart"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const (
	// dingtalkFileMaxBytes is the robot media-upload cap for single-chat files.
	dingtalkFileMaxBytes = 20 * 1024 * 1024
	// maxAutoFiles bounds how many generated files one turn sends back.
	maxAutoFiles = 3
)

var (
	dingtalkMediaUploadURL = "https://oapi.dingtalk.com/media/upload"
	msgKeyFile             = "sampleFile"
)

type mediaUploadResponse struct {
	ErrCode int    `json:"errcode"`
	ErrMsg  string `json:"errmsg"`
	MediaID string `json:"media_id"`
	Type    string `json:"type"`
}

// SendFileMessage uploads a local file and sends it to a DingTalk user as a
// file card. DingTalk renders the file name, size and the client-side
// download/"add to cloud docs" actions itself.
func (m *Manager) SendFileMessage(ctx context.Context, userID, path string) error {
	info, err := os.Stat(path)
	if err != nil {
		return fmt.Errorf("dingtalk: stat file: %w", err)
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("dingtalk: not a regular file: %s", path)
	}
	if info.Size() > dingtalkFileMaxBytes {
		return fmt.Errorf("dingtalk: file too large: %d bytes", info.Size())
	}

	mediaID, err := m.uploadMedia(ctx, path)
	if err != nil {
		return err
	}

	fileType := strings.TrimPrefix(strings.ToLower(filepath.Ext(path)), ".")
	if fileType == "" {
		fileType = "file"
	}
	msgParam, err := json.Marshal(map[string]string{
		"mediaId":  mediaID,
		"fileName": filepath.Base(path),
		"fileType": fileType,
	})
	if err != nil {
		return fmt.Errorf("dingtalk: marshal file msg_param: %w", err)
	}
	reqBody := map[string]any{
		"robotCode": m.cfg.AppKey,
		"userIds":   []string{userID},
		"msgKey":    msgKeyFile,
		"msgParam":  string(msgParam),
	}
	if _, _, err := m.doAuthedJSON(ctx, http.MethodPost, dingtalkRobotSendURL, reqBody); err != nil {
		return err
	}
	slog.Debug("dingtalk: file sent", "user_id", userID, "file", filepath.Base(path), "size", info.Size())
	return nil
}

func (m *Manager) uploadMedia(ctx context.Context, path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", fmt.Errorf("dingtalk: open file: %w", err)
	}
	defer func() { _ = f.Close() }()

	var buf bytes.Buffer
	writer := multipart.NewWriter(&buf)
	part, err := writer.CreateFormFile("media", filepath.Base(path))
	if err != nil {
		return "", fmt.Errorf("dingtalk: build upload: %w", err)
	}
	if _, err := io.Copy(part, f); err != nil {
		return "", fmt.Errorf("dingtalk: read file: %w", err)
	}
	if err := writer.Close(); err != nil {
		return "", fmt.Errorf("dingtalk: build upload: %w", err)
	}

	token, err := m.getAccessToken(ctx)
	if err != nil {
		return "", fmt.Errorf("dingtalk: get token: %w", err)
	}
	query := url.Values{}
	query.Set("access_token", token)
	query.Set("type", "file")
	endpoint := dingtalkMediaUploadURL + "?" + query.Encode()

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, &buf)
	if err != nil {
		return "", fmt.Errorf("dingtalk: upload request: %w", err)
	}
	req.Header.Set("Content-Type", writer.FormDataContentType())

	resp, err := m.httpClient.Do(req)
	if err != nil {
		return "", fmt.Errorf("dingtalk: upload failed: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", fmt.Errorf("dingtalk: upload read: %w", err)
	}
	var result mediaUploadResponse
	if err := json.Unmarshal(body, &result); err != nil {
		return "", fmt.Errorf("dingtalk: upload parse (HTTP %d): %s", resp.StatusCode, truncateBody(body))
	}
	if result.ErrCode != 0 || result.MediaID == "" {
		return "", fmt.Errorf("dingtalk: upload error: %s (code %d)", result.ErrMsg, result.ErrCode)
	}
	return result.MediaID, nil
}

// PushSessionFiles sends generated files back to the DingTalk users related to
// the session. It is opt-in via send_created_files because every file becomes
// a separate robot message.
func PushSessionFiles(sessionID, sessionTitle string, paths []string) bool {
	if len(paths) == 0 || !IsStarted() || db == nil {
		return false
	}
	if GetPushMode() != "dingtalk" || clientOnline() {
		return false
	}
	mgr := GetManager()
	if mgr == nil || mgr.cfg == nil || !mgr.cfg.SendCreatedFiles {
		return false
	}

	seen := map[string]bool{}
	files := make([]string, 0, maxAutoFiles)
	for _, p := range paths {
		if p == "" || seen[p] || len(files) >= maxAutoFiles {
			continue
		}
		seen[p] = true
		info, err := os.Stat(p)
		if err != nil || !info.Mode().IsRegular() || info.Size() > dingtalkFileMaxBytes {
			slog.Debug("dingtalk: skip file reply", "path", p, "error", err)
			continue
		}
		files = append(files, p)
	}
	if len(files) == 0 {
		return false
	}

	subs, err := sessionSubscribers(sessionID)
	if err != nil || len(subs) == 0 {
		slog.Warn("dingtalk: file reply subscribers failed", "error", err, "session_id", sessionID)
		return false
	}

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	sent := 0
	for _, sub := range subs {
		for _, path := range files {
			if err := mgr.SendFileMessage(ctx, sub.UserID, path); err != nil {
				slog.Warn("dingtalk: send file failed", "error", err, "user_id", sub.UserID, "path", path)
				continue
			}
			sent++
		}
	}
	slog.Info("dingtalk: generated files sent", "session_id", sessionID, "files", len(files), "sent", sent)
	return sent > 0
}
