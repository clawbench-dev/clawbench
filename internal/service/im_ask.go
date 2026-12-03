package service

import (
	"log/slog"
	"path/filepath"
	"strings"

	"clawbench/internal/askquestion"
	"clawbench/internal/model"
	"clawbench/internal/push"
)

// notifyAskQuestions forwards AskUserQuestion cards produced by a turn to the
// active IM channel. The desktop renders the same blocks as interactive cards;
// without this an IM user would only see the turn end and never learn that the
// agent is waiting for an answer.
func notifyAskQuestions(sessionID string, blocks []model.ContentBlock) {
	questions := askQuestionsFromBlocks(blocks)
	slog.Debug("im: ask questions extracted", "session_id", sessionID,
		"blocks", len(blocks), "questions", len(questions))
	if len(questions) == 0 {
		return
	}
	title, _ := GetSessionTitle(sessionID)
	push.AskQuestion(sessionID, title, questions)
}

func askQuestionsFromBlocks(blocks []model.ContentBlock) []model.AskQuestionCard {
	var cards []model.AskQuestionCard
	for _, b := range blocks {
		if b.Type != "tool_use" || !strings.EqualFold(b.Name, "AskUserQuestion") || b.ParentToolCallID != "" {
			continue
		}
		for _, item := range askquestion.NormalizeInput(b.Input) {
			card := model.AskQuestionCard{
				Header:      item.Header,
				MultiSelect: item.MultiSelect,
				Question:    item.Question,
			}
			for _, opt := range item.Options {
				card.Options = append(card.Options, model.AskQuestionOption{
					Label:       opt.Label,
					Description: opt.Description,
				})
			}
			cards = append(cards, card)
		}
	}
	return cards
}

// notifyCreatedFiles forwards files written by a turn. Channel implementations
// decide whether file replies are enabled (DingTalk: send_created_files) and
// apply their own size/count caps.
//
// The upload can take tens of seconds (up to 10 files, 32 MiB); it runs off the
// turn's critical path so Finalize and the terminal event do not wait for the
// DingTalk media API. The file list is extracted synchronously (it reads the
// turn's blocks, which the caller owns).
func notifyCreatedFiles(sessionID string, blocks []model.ContentBlock) {
	paths := createdFilePaths(blocks, GetSessionProjectPath(sessionID))
	if len(paths) == 0 {
		return
	}
	title, _ := GetSessionTitle(sessionID)
	go func() {
		defer func() {
			if r := recover(); r != nil {
				slog.Error("im: created-file push panicked", "session_id", sessionID, "panic", r)
			}
		}()
		push.SessionFiles(sessionID, title, paths)
	}()
}

// createdFilePaths returns the files written by completed Write tool calls.
// Relative paths are resolved against the session's project directory, which
// is the working directory the backend ran in.
func createdFilePaths(blocks []model.ContentBlock, projectPath string) []string {
	var paths []string
	seen := map[string]bool{}
	for _, b := range blocks {
		if b.Type != "tool_use" || !b.Done || b.Status == "interrupted" || b.ParentToolCallID != "" {
			continue
		}
		if !strings.EqualFold(b.Name, "write") {
			continue
		}
		path := b.FilePath
		if path == "" {
			if p, ok := b.Input["file_path"].(string); ok {
				path = p
			}
		}
		if path == "" {
			continue
		}
		if !filepath.IsAbs(path) && projectPath != "" {
			path = filepath.Join(projectPath, path)
		}
		if seen[path] {
			continue
		}
		seen[path] = true
		paths = append(paths, path)
	}
	return paths
}
