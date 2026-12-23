package ai

import "context"

type PermissionDecision int

const (
	PermissionDefault PermissionDecision = iota
	PermissionAllow
	PermissionDeny
	PermissionAskUser
)

// PermissionHook is installed before serving requests. AskUser bypasses the
// session's auto-approve flag so an escalated request always reaches the user.
var PermissionHook func(ctx context.Context, sessionID, kind, tool, input string) PermissionDecision
