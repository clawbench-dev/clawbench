package service

import "clawbench/internal/builtintask"

// Running a background task on the built-in agent lives in internal/builtintask:
// it resolves the agent, builds the llm client and drives agentcore.RunSync,
// with no session state involved. It was in this package only because the
// first caller happened to be here.
//
// live_notes (about to move to internal/livenotes) calls it directly, so the
// aliases below exist for the callers that stay: btw.go, selfimprove_learner.go.

type BuiltinAgentTask = builtintask.BuiltinAgentTask

const BuiltinAgentID = builtintask.BuiltinAgentID

var (
	BuiltinAgentAvailable    = builtintask.BuiltinAgentAvailable
	RunBuiltinAgentTask      = builtintask.RunBuiltinAgentTask
	RunBuiltinAgentTaskStats = builtintask.RunBuiltinAgentTaskStats
)

// The checks below are unexported helpers inside builtintask; the service tests
// still exercise them (they are the three reasons a background task can refuse
// to run), so they are exported there and forwarded here.
const builtinAgentBackendID = builtintask.BuiltinAgentID

var builtinAgentForModel = builtintask.BuiltinAgentForModel
