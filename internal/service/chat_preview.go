package service

import "clawbench/internal/chatcontent"

// ChatMessagePreview derives the one-line preview shown by the conversation
// index (the left rail / drawer). It is stored on chat_history.preview at write
// time so reading the index never has to parse every assistant reply's JSON.
//
// The preview is the assistant's conclusion, capped at the preview length.
// Group sessions apply the same protocol policy as the chat renderer, so a
// private mention never leaks into the index. The implementation lives in
// internal/chatcontent so the start-up backfill migration and this path derive
// the same line.
func ChatMessagePreview(content string, isGroup bool) string {
	return chatcontent.Preview(content, isGroup)
}

// chatMessagePreviewForSession resolves the group policy from the session row.
// Used by finalize paths, which have a session id but no session type at hand.
func chatMessagePreviewForSession(sessionID, content string) string {
	return ChatMessagePreview(content, IsGroupSession(sessionID))
}
