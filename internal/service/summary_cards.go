package service

import (
	"regexp"
	"strconv"
	"strings"

	"clawbench/internal/ai"
	"clawbench/internal/askquestion"
	"clawbench/internal/model"
)

var scheduledTaskIDRe = regexp.MustCompile(`<scheduled-task\s+id="(\d+)"`)

// isSummaryCardTool reports whether a tool_use block should be persisted into
// summaryCards.tools. Only AskUserQuestion qualifies: PermissionApproval is an
// actionable prompt bound to a live session (responding needs the session ID +
// tool call ID), so in the read-only summary view it would only ever render a
// button that cannot work — it is omitted entirely.
//
// The summary card's Done flag is always true (see extractSummaryCards): a
// summary is a post-finalize historical digest, so a persisted ask card is
// never awaiting an answer.
func isSummaryCardTool(name string) bool {
	return strings.EqualFold(name, "askuserquestion")
}

// extractSummaryCards walks content blocks and builds the compact card
// metadata persisted in summaries.summary_cards. Only answerable tool_use
// blocks, scheduled-task IDs, and <clawbench-ask-question> cards are retained.
func extractSummaryCards(blocks []model.ContentBlock) *model.SummaryCards {
	cards := &model.SummaryCards{}
	for _, b := range blocks {
		// Sub-agent content (parent_tool_call_id set) is rendered nested under its
		// Agent card, not at the top level. In the summary view the heavy blocks
		// are stripped and only these cards survive — so a sub-agent's tool calls
		// must NOT leak into the top-level summary cards (they would masquerade as
		// the main agent's actions). Skip them here; the summary view is a compact
		// top-level digest.
		if b.ParentToolCallID != "" {
			continue
		}
		switch b.Type {
		case "tool_use":
			if isSummaryCardTool(b.Name) {
				// Done is forced TRUE, never copied from the block. An
				// AskUserQuestion is a request for input: it produces no
				// tool_result, so its block stays Done=false forever (ACP only
				// flips Done on a completed/failed tool call). That flag is
				// meaningful only while the turn is live; a summary is written
				// on the terminal path and is a read-only historical digest, so
				// there is by definition nothing left to await.
				//
				// Copying the flag leaked the pending state into the summary
				// view, where the frontend's showAskPending() (which cannot
				// distinguish "false" from "absent") rendered the card's
				// spinner forever. The content path already normalizes this
				// (parseAssistantContent forces done=true on non-live rows);
				// this is the summary-view counterpart of that rule.
				cards.Tools = append(cards.Tools, model.SummaryTool{
					Name:   b.Name,
					ID:     b.ID,
					Input:  b.Input,
					Done:   true,
					Status: b.Status,
					Output: b.Output,
				})
			}
			// A tool the turn stopped waiting for never reported a result, so the
			// file may not have been touched at all: do not claim a change (the
			// banner offers a diff for it).
			if b.Done && b.Status != ai.ToolStatusInterrupted {
				extractFileChanges(cards, b)
			}
		case contentKeyText:
			extractFromText(cards, b.Text)
		case blockTypeWarning, eventTypeError:
			// Preserve warning/error banners across the summary view, where the
			// heavy content blocks are stripped (content = {"blocks":[]}).
			cards.Warnings = append(cards.Warnings, model.SummaryWarning{
				Type:        b.Type,
				Text:        b.Text,
				Reason:      b.Reason,
				ErrorCode:   b.ErrorCode,
				HTTPStatus:  b.HTTPStatus,
				ErrorSource: b.ErrorSource,
				ErrorDetail: b.ErrorDetail,
				LoginCmd:    b.LoginCmd,
				Backend:     b.Backend,
				LoginQR:     b.LoginQR,
			})
		}
	}
	return cards
}

// extractFileChanges records created/modified file paths from a done tool_use
// block, mirroring the frontend extractFileChanges semantics (write → created,
// edit → modified, deduplicated). Requires a detected file path. The tool call
// ID is captured per path so the frontend can fetch the diff on demand.
//
// The name match is case-insensitive: backends do not agree on casing (the
// builtin agent reports bare lowercase `write`/`edit`, ACP backends mostly
// PascalCase), so an exact match would drop a whole backend family from the
// summary view's file list.
func extractFileChanges(cards *model.SummaryCards, b model.ContentBlock) {
	path := b.FilePath
	if path == "" {
		if p, ok := b.Input["file_path"].(string); ok {
			path = p
		}
	}
	if path == "" {
		return
	}
	switch strings.ToLower(b.Name) {
	case "write":
		cards.CreatedFiles = appendFileChange(cards.CreatedFiles, path, b.ID)
	case "edit":
		cards.ModifiedFiles = appendFileChange(cards.ModifiedFiles, path, b.ID)
	}
}

// appendFileChange appends a path to the change list, merging the tool ID into
// an existing entry for the same path (deduplicated per path and per ID).
func appendFileChange(list model.SummaryFileChanges, path, toolID string) model.SummaryFileChanges {
	for i := range list {
		if list[i].Path == path {
			if toolID != "" && !containsString(list[i].ToolIDs, toolID) {
				list[i].ToolIDs = append(list[i].ToolIDs, toolID)
			}
			return list
		}
	}
	fc := model.SummaryFileChange{Path: path}
	if toolID != "" {
		fc.ToolIDs = []string{toolID}
	}
	return append(list, fc)
}

// containsString reports whether s is present in slice.
func containsString(slice []string, s string) bool {
	for _, existing := range slice {
		if existing == s {
			return true
		}
	}
	return false
}

// extractFromText parses scheduled-task IDs and clawbench-ask-question cards from a text block.
func extractFromText(cards *model.SummaryCards, text string) {
	for _, m := range scheduledTaskIDRe.FindAllStringSubmatch(text, -1) {
		id, err := strconv.ParseInt(m[1], 10, 64)
		if err != nil {
			continue
		}
		cards.TaskIDs = append(cards.TaskIDs, id)
	}
	// Parsing is delegated to internal/askquestion so the summary cards agree
	// with the content blocks: the old regex here required a literal
	// </clawbench-ask-question>, so a tag with a non-standard close produced a tool card
	// but no summary card.
	for _, item := range askquestion.AllItems(askquestion.Extract(text)) {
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
		// A card with neither question text nor options is unanswerable.
		if card.Question != "" || len(card.Options) > 0 {
			cards.AskQuestions = append(cards.AskQuestions, card)
		}
	}
}
