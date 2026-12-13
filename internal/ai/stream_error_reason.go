package ai

import "strings"

// limitErrorPhrases are the message substrings that identify an account-level
// limit (out of credit / over the plan quota / rate limited) when the backend's
// error TYPE is missing or generic. Deliberately PHRASES, not bare words:
// "balance" alone matches "load balancer" and "insufficient" alone matches
// "insufficient permissions", and either false positive would tell a user with
// a working account to go top up — while also disabling the retry that would
// have fixed a transient failure.
var limitErrorPhrases = []string{
	"insufficient balance",
	"insufficient_quota",
	"insufficient quota",
	"insufficient credit",
	"account balance",
	"credit limit",
	"creditlimit",
	"payment required",
	"usage limit reached",
	"usage_not_included",
	"quota exceeded",
	"quota_exceeded",
	"exceeded your current quota", // OpenAI's wording
	"credit balance",              // Anthropic's "Your credit balance is too low"
	"budget limit",
	"too many requests",
	"rate limit",
	"rate-limit",
	"throttl",
}

// authErrorPhrases identify "nobody is signed in / the key is wrong" failures
// that arrive as an ordinary prompt error instead of the protocol's -32000
// AUTH_REQUIRED. oh-my-pi is the first backend that reports it this way: its
// session starts fine and the provider rejects the request, so the JSON-RPC code
// is -32603 and the only evidence is the provider's own text.
//
// Like limitErrorPhrases these are PHRASES, not bare words: "unauthorized"
// alone would also match a permission error on a file path, and a false
// positive would tell a signed-in user to sign in again.
var authErrorPhrases = []string{
	"invalid api key",
	"invalid_api_key",
	"invalid apikey",
	"incorrect api key",
	"api key is invalid",
	"api key not valid",
	"no api key found",
	"missing api key",
	"authentication_error",
	"authentication failed",
	"invalid authentication",
	"unauthorized",
}

// isAuthErrorText reports whether an error message says the agent has no usable
// credential. Scanned only on transport-level error text, never on assistant
// content, so a model discussing API keys cannot trip it.
func isAuthErrorText(text string) bool {
	haystack := strings.ToLower(text)
	for _, phrase := range authErrorPhrases {
		if strings.Contains(haystack, phrase) {
			return true
		}
	}
	return false
}

// isLimitErrorText reports whether an error message names a condition only the
// user can fix (top up, wait out a limit, switch model).
//
// Shared by every backend that has to classify an in-band error frame: OpenCode
// (structured error type + HTTP status + message) and the plain-JSON CLIs
// (grok/pi/stream-json/codex), which only give us the message text.
// Scanning the agent's own error message is safe because assistant content is
// never inspected — a model merely talking about quotas cannot trip this.
func isLimitErrorText(text string) bool {
	haystack := strings.ToLower(text)
	for _, phrase := range limitErrorPhrases {
		if strings.Contains(haystack, phrase) {
			return true
		}
	}
	return false
}

// streamErrorReason picks the warning reason for an in-band error frame.
//
// A limit failure is a PERMANENT failure (abnormalTerminalFailure in the
// service layer) so auto-continue does not re-send a request that can only fail
// again — and so the UI can name the real remedy instead of a generic
// "request failed". Everything else is a request-level failure, which the
// retry path may well fix.
//
// Without a reason the error event still becomes a warning block, but
// classifyTurnAbnormality cannot tell it apart from a clean finish: the turn
// then reports success to auto-continue, auto-cruise, the notification push and
// scheduled tasks.
func streamErrorReason(text string) string {
	if isLimitErrorText(text) {
		return ReasonQuotaExhausted
	}
	return ReasonRequestFailed
}
