package builtintask

import (
	"testing"

	"clawbench/internal/model"
	"clawbench/internal/testfixtures"

	"github.com/stretchr/testify/require"
)

// builtinAgentClient is called with an agent that already passed
// builtinAgentAvailable, but it re-checks the provider: the endpoint is chosen
// here, and a nil provider would otherwise be dereferenced. Keeping the check
// local means the function is safe to call on its own.
func TestBuiltinAgentClient_RequiresAProvider(t *testing.T) {
	testfixtures.WithAgentMap(t)

	_, _, err := BuiltinAgentClient(&model.Agent{
		ID:      BuiltinAgentID,
		Name:    "ClawBench Agent",
		Backend: BuiltinAgentID,
	})
	require.Error(t, err, "an agent without a bound provider has no endpoint to call")
}
