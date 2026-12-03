package service

import (
	"encoding/json"
	"fmt"

	"clawbench/internal/ai"
	"clawbench/internal/model"
)

// convertLegacyCardContent rewrites an old assistant row's blocks so a raw
// <scheduled-task> tag becomes a card block.
//
// The row itself is not written back: the conversion is a read-time view. That
// keeps old data immutable while letting it use the current card renderer, and
// it means a failed conversion simply leaves the original content in place.
func convertLegacyCardContent(content string, messageID int64) string {
	var payload map[string]json.RawMessage
	if err := json.Unmarshal([]byte(content), &payload); err != nil {
		return content
	}
	rawBlocks, ok := payload["blocks"]
	if !ok {
		return content
	}
	var blocks []model.ContentBlock
	if err := json.Unmarshal(rawBlocks, &blocks); err != nil {
		return content
	}
	converted := ai.ConvertCardBlocks(blocks, fmt.Sprintf("card-%d", messageID))
	if !hasCardBlock(converted) {
		return content
	}
	encoded, err := json.Marshal(converted)
	if err != nil {
		return content
	}
	payload["blocks"] = encoded
	out, err := json.Marshal(payload)
	if err != nil {
		return content
	}
	return string(out)
}

func hasCardBlock(blocks []model.ContentBlock) bool {
	for _, b := range blocks {
		if b.Type == "card" {
			return true
		}
	}
	return false
}
