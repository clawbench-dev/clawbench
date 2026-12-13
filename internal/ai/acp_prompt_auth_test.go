package ai

import (
	"errors"
	"fmt"
	"testing"

	"clawbench/internal/ai/acptest"
	"clawbench/internal/model"

	acp "github.com/coder/acp-go-sdk"
	"github.com/stretchr/testify/assert"
)

// ===========================================================================
// Prompt-time auth failures
// ===========================================================================
//
// Most agents refuse the SESSION when nobody is signed in (-32000), which the
// connection path already turns into a login banner. oh-my-pi instead starts the
// session and fails the first prompt with -32603 + the provider's own
// "401 invalid api key" text. These tests pin the extra classification and the
// fields it must carry, because without them the user sees a raw provider blob
// plus a retry button that can never work.

func TestIsACPAuthError_ByHTTPStatus(t *testing.T) {
	err := &acp.RequestError{
		Code:    -32603,
		Message: "Internal error: Provider request failed",
		Data:    acptest.Raw(map[string]any{"provider": "minimax", "httpStatus": 401}),
	}
	assert.True(t, isACPAuthError(err), "an httpStatus of 401 in the error data is an auth failure")
}

func TestIsACPAuthError_ByProviderText(t *testing.T) {
	cases := []string{
		`Internal error: Provider request failed: 401 {"type":"error","error":{"type":"authentication_error","message":"invalid api key"}}`,
		"No API key found for minimax-cn.",
		`{"error":{"message":"Incorrect API key provided"}}`,
		"401 Unauthorized",
	}
	for _, msg := range cases {
		err := &acp.RequestError{Code: -32603, Message: msg}
		assert.True(t, isACPAuthError(err), "message should classify as auth: %s", msg)
	}
}

func TestIsACPAuthError_Negatives(t *testing.T) {
	cases := []*acp.RequestError{
		{Code: -32603, Message: "Internal error: bad substitution"},
		{Code: -32603, Message: "Insufficient Balance", Data: acptest.Raw(map[string]any{"errorName": "provider.quota"})},
		{Code: -32603, Message: "connection reset by peer"},
	}
	for _, err := range cases {
		assert.False(t, isACPAuthError(err), "must not classify as auth: %s", err.Message)
	}
	assert.False(t, isACPAuthError(errors.New("acp: prompt: peer disconnected")),
		"a non-RequestError carries no provider auth evidence")
}

// Quota wins over auth: a 402 that also mentions an API key is still a billing
// failure, and the two reasons drive different UI affordances.
func TestPromptErrorReason_Auth(t *testing.T) {
	auth := &acp.RequestError{
		Code:    -32603,
		Message: "Internal error: Provider request failed: 401 invalid api key",
		Data:    acptest.Raw(map[string]any{"httpStatus": 401}),
	}
	assert.Equal(t, ReasonAuthRequired, promptErrorReason(auth))
	assert.Equal(t, ReasonAuthRequired, promptErrorReason(fmt.Errorf("acp: prompt: %w", auth)),
		"the wrapped error is what the branch actually receives")

	quotaWithKey := &acp.RequestError{
		Code:    -32603,
		Message: "Insufficient Balance for this api key",
		Data:    acptest.Raw(map[string]any{"errorName": "provider.quota", "httpStatus": 402}),
	}
	assert.Equal(t, ReasonQuotaExhausted, promptErrorReason(quotaWithKey),
		"a quota failure must stay quota even when the text mentions a key")
}

// The banner renders its action from these structured fields, not from the
// message text, so a missing field is a dead button.
func TestACPAuthFields_CarryLoginAffordance(t *testing.T) {
	agent := &model.Agent{ID: "omp", Backend: "omp", Name: "OMP"}
	evt := StreamEvent{Type: "warning", Reason: ReasonAuthRequired}
	acpAuthFields(&evt, agent)

	assert.Equal(t, "omp", evt.Backend)
	assert.Equal(t, "omp", evt.LoginCmd, "omp's LoginCmd opens its TUI for /login")
	assert.NotEmpty(t, evt.LoginHint)
	assert.False(t, evt.LoginQR, "omp has no in-app QR sign-in")
}
