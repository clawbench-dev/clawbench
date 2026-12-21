package handler

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/coder/websocket"
)

func timeNowPlusSeconds(s int) time.Time { return time.Now().Add(time.Duration(s) * time.Second) }
func timeNowAfter(t time.Time) bool      { return time.Now().After(t) }
func sleepMillis(ms int)                 { time.Sleep(time.Duration(ms) * time.Millisecond) }

// answerOneScan reads one scan command from the device WS connection and
// replies with a fixed scan result.
func answerOneScan(t *testing.T, conn *websocket.Conn) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, data, err := conn.Read(ctx)
	if err != nil {
		return
	}
	var cmd struct {
		Type string `json:"type"`
		ID   string `json:"id"`
	}
	if json.Unmarshal(data, &cmd) != nil || cmd.ID == "" {
		return
	}
	reply, _ := json.Marshal(map[string]any{
		"id": cmd.ID, "ok": true,
		"result": map[string]any{
			"subnet": "192.168.1.0/24", "scanned": 254, "truncated": false, "elapsed_ms": 5,
			"devices": []map[string]any{{"ip": "192.168.1.10", "ports": []map[string]any{{"port": 22, "protocol": "other"}}}},
		},
	})
	_ = conn.Write(ctx, websocket.MessageText, reply)
}

// answerOneProbe reads one probe command from the device WS connection and
// replies reachable=true.
func answerOneProbe(t *testing.T, conn *websocket.Conn) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, data, err := conn.Read(ctx)
	if err != nil {
		return
	}
	var cmd struct {
		Type string `json:"type"`
		ID   string `json:"id"`
	}
	if json.Unmarshal(data, &cmd) != nil || cmd.ID == "" {
		return
	}
	reply, _ := json.Marshal(map[string]any{"id": cmd.ID, "ok": true, "reachable": true})
	_ = conn.Write(ctx, websocket.MessageText, reply)
}
