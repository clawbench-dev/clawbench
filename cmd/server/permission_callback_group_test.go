package main

import (
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

/**
 * Group member ACP connections are keyed by the hidden MEMBER row id (decision
 * #61), so the permission card's `clawbenchSID` is a member row for group turns.
 * A member row has no title, is absent from the session list, and opening it
 * shows an empty standalone agent chat — so the card's timeline session must be
 * resolved to the GROUP before anything UI-facing is emitted.
 *
 * This used to be an inline closure wired through
 * `ai.SetPermissionStateChangeCallback`; the card family now resolves inside
 * internal/ai via `resolveTimelineSession`. The source guard pins both ends:
 * main() must install the group-aware resolver, and the permission card sites
 * must route the connection's id through it rather than emitting the raw id.
 */
func TestPermissionCallbackResolvesMemberToGroup(t *testing.T) {
	src, err := os.ReadFile("main.go")
	require.NoError(t, err, "main.go must be readable from the package dir")
	require.Contains(t, string(src),
		"ai.SetTimelineSessionResolver(service.ResolveTimelineSessionID)",
		"main() must install the timeline session resolver (group members + workflow nodes)")

	for _, rel := range []string{
		"../../internal/ai/acp_client.go",
		"../../internal/ai/acp_elicitation.go",
	} {
		body, err := os.ReadFile(rel)
		require.NoError(t, err, "%s must be readable from the package dir", rel)
		require.True(t, strings.Contains(string(body), "resolveTimelineSession(c.connRef.clawbenchSID)"),
			"%s must resolve the member row to its group timeline session", rel)
	}
}
