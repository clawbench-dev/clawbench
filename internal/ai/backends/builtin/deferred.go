package builtin

import "clawbench/internal/agentcore"

// activeDeferred remembers, per conversation, which deferred (MCP) tools
// tool_search has already loaded.
//
// It is process-wide and keyed by the ClawBench session id, because the loaded
// set has to survive across turns: each turn builds a fresh runner, and a
// provider refuses a call to a tool that is not declared in the current
// request. Without this the model would search for the same tool again on every
// turn of the same conversation. Memory only — a restart starts empty, which
// just means the model searches once more. The service layer clears a
// conversation's entry when its session is archived or deleted
// (agentcore.ForgetDeferredSession).
var activeDeferred = agentcore.DefaultDeferredStore
