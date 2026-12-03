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

	"clawbench/internal/push/common"
)

const (
	// Qoder's attachment budget (im-channel-core LIMITS): at most ten files per
	// turn, images capped at 10 MiB, anything else at 16 MiB, 32 MiB in total.
	dingtalkImageMaxBytes = 10 * 1024 * 1024
	dingtalkFileMaxBytes  = 16 * 1024 * 1024
	dingtalkTurnMaxBytes  = 32 * 1024 * 1024
	maxAutoFiles          = 10
)

var (
	dingtalkMediaUploadURL = "https://oapi.dingtalk.com/media/upload"
	msgKeyFile             = "sampleFile"
	// msgKeyImage renders an uploaded picture inline in the chat instead of as
	// a downloadable card — the reason a screenshot arrives as an image.
	msgKeyImage = "sampleImageMsg"
)

// inlineImageExts are the raster types sent as pictures. Qoder classifies by
// PNG/JPEG/GIF/WebP mime type; the inbound robot side only has extensions.
var inlineImageExts = map[string]bool{
	"png": true, "jpg": true, "jpeg": true, "gif": true, "webp": true,
}

// attachmentKind classifies one file for the robot media API.
func attachmentKind(path string) string {
	if inlineImageExts[strings.TrimPrefix(strings.ToLower(filepath.Ext(path)), ".")] {
		return "image"
	}
	return "file"
}

// attachmentMaxBytes is the upload cap for one attachment kind.
func attachmentMaxBytes(kind string) int64 {
	if kind == "image" {
		return dingtalkImageMaxBytes
	}
	return dingtalkFileMaxBytes
}

type mediaUploadResponse struct {
	ErrCode int    `json:"errcode"`
	ErrMsg  string `json:"errmsg"`
	MediaID string `json:"media_id"`
	Type    string `json:"type"`
}

// SendFileMessage uploads a local file and sends it to a DingTalk user. Images
// arrive as inline pictures, everything else as the file card DingTalk renders
// with its own download/"add to cloud docs" actions.
func (m *Manager) SendFileMessage(ctx context.Context, userID, path string) error {
	msgKey, msgParam, err := m.fileMsgParam(ctx, path)
	if err != nil {
		return err
	}
	return m.sendRobotMessageOnce(ctx, dingtalkRobotSendURL,
		map[string]any{"userIds": []string{userID}}, msgKey, msgParam, true)
}

// SendGroupFileMessage sends the same attachment into a group chat. The group
// send API takes the identical msgKey/msgParam payload (only the recipient
// field differs), so the picture or file card renders the same way.
func (m *Manager) SendGroupFileMessage(ctx context.Context, conversationID, path string) error {
	msgKey, msgParam, err := m.fileMsgParam(ctx, path)
	if err != nil {
		return err
	}
	return m.sendRobotMessageOnce(ctx, dingtalkGroupSendURL,
		map[string]any{"openConversationId": conversationID}, msgKey, msgParam, false)
}

// fileMsgParam validates the file, uploads it, and renders the message key and
// parameters. Split out of the send so both recipient kinds share the cap, the
// upload path and the image/file classification.
func (m *Manager) fileMsgParam(ctx context.Context, path string) (string, map[string]string, error) {
	info, err := os.Stat(path)
	if err != nil {
		return "", nil, fmt.Errorf("dingtalk: stat file: %w", err)
	}
	if !info.Mode().IsRegular() {
		return "", nil, fmt.Errorf("dingtalk: not a regular file: %s", path)
	}
	kind := attachmentKind(path)
	if info.Size() > attachmentMaxBytes(kind) {
		return "", nil, fmt.Errorf("dingtalk: file too large: %d bytes (%s)", info.Size(), kind)
	}

	mediaID, err := m.uploadMedia(ctx, path, kind)
	if err != nil {
		return "", nil, err
	}

	if kind == "image" {
		slog.Debug("dingtalk: image uploaded", "file", filepath.Base(path), "size", info.Size())
		return msgKeyImage, map[string]string{"photoURL": mediaID}, nil
	}
	fileType := strings.TrimPrefix(strings.ToLower(filepath.Ext(path)), ".")
	if fileType == "" {
		fileType = "file"
	}
	slog.Debug("dingtalk: file uploaded", "file", filepath.Base(path), "size", info.Size())
	return msgKeyFile, map[string]string{
		"mediaId":  mediaID,
		"fileName": filepath.Base(path),
		"fileType": fileType,
	}, nil
}

func (m *Manager) uploadMedia(ctx context.Context, path, kind string) (string, error) {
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
	query.Set("type", kind)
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

// selectSessionFiles applies the per-kind and per-turn budgets and drops
// anything unusable, keeping the caller's order. rejected counts real files
// that were dropped because of a budget (the user is told about those; a
// missing path or a duplicate is not news).
func selectSessionFiles(paths []string) (files []string, rejected int) {
	seen := map[string]bool{}
	total := int64(0)
	files = make([]string, 0, maxAutoFiles)
	for _, p := range paths {
		if p == "" || seen[p] {
			continue
		}
		seen[p] = true
		info, err := os.Stat(p)
		if err != nil || !info.Mode().IsRegular() {
			slog.Debug("dingtalk: skip file reply", "path", p, "error", err)
			continue
		}
		if len(files) >= maxAutoFiles || info.Size() > attachmentMaxBytes(attachmentKind(p)) || total+info.Size() > dingtalkTurnMaxBytes {
			slog.Debug("dingtalk: skip file reply", "path", p, "size", info.Size(), "reason", "over budget")
			rejected++
			continue
		}
		total += info.Size()
		files = append(files, p)
	}
	return files, rejected
}

// PushSessionFiles sends generated files back to the DingTalk users related to
// the session. It is opt-in via send_created_files because every file becomes
// a separate robot message. A file that could not be sent is reported once per
// chat rather than left silently missing (Qoder's turnAttachmentDeliveryFailed).
func PushSessionFiles(sessionID, sessionTitle string, paths []string) bool {
	if len(paths) == 0 {
		return false
	}
	if !IsStarted() {
		pushBlocked("files", sessionID, "manager_not_started")
		return false
	}
	if db == nil {
		pushBlocked("files", sessionID, "no_db_adapter")
		return false
	}
	if mode := GetPushMode(); mode != "dingtalk" {
		pushBlocked("files", sessionID, "push_mode="+mode)
		return false
	}
	if clientOnline(sessionID) {
		pushBlocked("files", sessionID, "ui_client_online")
		return false
	}
	mgr := GetManager()
	if mgr == nil || mgr.cfg == nil {
		pushBlocked("files", sessionID, "no_manager")
		return false
	}
	if !mgr.cfg.SendCreatedFiles {
		pushBlocked("files", sessionID, "send_created_files_disabled")
		return false
	}

	files, rejected := selectSessionFiles(paths)
	if len(files) == 0 && rejected == 0 {
		return false
	}

	subs, groups, err := sessionPushTargets(sessionID)
	if err != nil {
		slog.Warn("dingtalk: file reply subscribers failed", "error", err, "session_id", sessionID)
		return false
	}
	targets := make([]chatTarget, 0, len(subs)+len(groups))
	for _, g := range groups {
		// A group turn gets one shared attachment, not one per member.
		targets = append(targets, chatTarget{conversationID: g.ConversationID})
	}
	for _, sub := range subs {
		targets = append(targets, userTarget(sub.UserID))
	}
	if len(targets) == 0 {
		slog.Warn("dingtalk: no recipient for file reply", "session_id", sessionID)
		return false
	}

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	sent := 0
	for _, target := range targets {
		failed := 0
		for _, path := range files {
			var sendErr error
			if target.isGroup() {
				sendErr = mgr.SendGroupFileMessage(ctx, target.conversationID, path)
			} else {
				sendErr = mgr.SendFileMessage(ctx, target.userID, path)
			}
			if sendErr != nil {
				slog.Warn("dingtalk: send file failed", "error", sendErr, "path", path, "user_id", target.userID)
				failed++
				continue
			}
			sent++
		}
		if failed > 0 || rejected > 0 {
			// A budget rejection is as invisible as a failed send: tell the chat
			// instead of letting the screenshot vanish.
			note := common.T("PushAttachmentDeliveryFailed")
			if err := mgr.sendChatMarkdown(ctx, target, sessionTitle, note); err != nil {
				slog.Warn("dingtalk: attachment failure note failed", "error", err, "user_id", target.userID)
			}
		}
	}
	slog.Info("dingtalk: generated files sent", "session_id", sessionID, "files", len(files), "sent", sent)
	return sent > 0
}
