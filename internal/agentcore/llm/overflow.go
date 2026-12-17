// Recognizing a prompt that is too long for the model's window.
//
// The engine cannot always know a prompt will not fit: a single round can add
// hundreds of kilobytes of tool output, and the local estimate is a character
// heuristic that under-counts tool-heavy text by more than half (measured: an
// estimated 452k for a prompt the provider counted at 1,049,910). So the one
// reliable signal is the provider's own refusal — and every provider words it
// differently.
//
// The pattern list is copied from pi (pi-mono packages/coding-agent/
// src/core/overflow.ts) because it is the result of that project actually
// hitting each of these providers: a table written from one vendor's message
// stops working the moment the user switches model.

package llm

import "regexp"

// overflowPatterns match the providers' "the prompt does not fit" refusals.
//
// Deliberately loose on wording and tight on meaning: each pattern names
// something only an over-long prompt produces. They are matched
// case-insensitively against the whole error string, which for our clients
// includes the HTTP status and the provider's JSON body.
var overflowPatterns = []*regexp.Regexp{
	regexp.MustCompile(`(?i)prompt is too long`),
	regexp.MustCompile(`(?i)request_too_large`),
	regexp.MustCompile(`(?i)input is too long for requested model`),
	regexp.MustCompile(`(?i)exceeds the context window`),
	regexp.MustCompile(`(?i)exceeds (?:the )?(?:model'?s )?maximum context length(?: of [\d,]+ tokens?|\s*\([\d,]+\))`),
	regexp.MustCompile(`(?i)input token count.*exceeds the maximum`),
	regexp.MustCompile(`(?i)maximum prompt length is \d+`),
	regexp.MustCompile(`(?i)reduce the length of the messages`),
	regexp.MustCompile(`(?i)maximum context length is \d+ tokens`),
	regexp.MustCompile(`(?i)exceeds (?:the )?maximum allowed input length of [\d,]+ tokens?`),
	regexp.MustCompile(`(?i)input \(\d+ tokens\) is longer than the model'?s context length \(\d+ tokens\)`),
	regexp.MustCompile(`(?i)exceeds the limit of \d+`),
	regexp.MustCompile(`(?i)exceeds the available context size`),
	regexp.MustCompile(`(?i)greater than the context length`),
	regexp.MustCompile(`(?i)context window exceeds limit`),
	regexp.MustCompile(`(?i)exceeded model token limit`),
	regexp.MustCompile(`(?i)too large for model with \d+ maximum context length`),
	regexp.MustCompile(`(?i)model_context_window_exceeded`),
	regexp.MustCompile(`(?i)prompt too long; exceeded (?:max )?context length`),
	regexp.MustCompile(`(?i)context[_ ]length[_ ]exceeded`),
	regexp.MustCompile(`(?i)too many tokens`),
	regexp.MustCompile(`(?i)token limit exceeded`),
	// A gateway that answers 400/413 with no body at all. Loose, but it is the
	// only signal such an endpoint gives; the caller's retry is bounded to one
	// attempt, so a wrong guess costs one summarizer call, not a loop.
	//
	// Ours renders as "endpoint returned status 400" with no body; pi's own
	// text ends "(no body)", so both forms are matched.
	regexp.MustCompile(`(?i)^(?:endpoint returned status )?4(?:00|13)\s*(?:status code)?\s*(?:\(no body\))?$`),
	regexp.MustCompile(`(?i)^4(?:00|13)\s*(?:status code)?\s*\(no body\)`),
}

// nonOverflowPatterns exclude errors that look like an overflow but are not.
//
// These are the phrases that share wording with the patterns above while
// describing something else entirely: a rate limit ("too many requests"), a
// throttled provider, an overloaded service. Treating one of those as an
// overflow would compact a conversation that fits and then retry into the same
// rate limit — losing context for nothing.
var nonOverflowPatterns = []*regexp.Regexp{
	regexp.MustCompile(`(?i)^(Throttling error|Service unavailable):`),
	regexp.MustCompile(`(?i)rate limit`),
	regexp.MustCompile(`(?i)too many requests`),
}

// IsContextOverflow reports whether err is the provider refusing a prompt that
// does not fit the model's context window.
//
// It reads the error TEXT, because that is all a refusal carries: the provider
// sends no usage numbers with a 400, so the measured-size path the engine
// otherwise relies on has nothing to work with.
func IsContextOverflow(err error) bool {
	if err == nil {
		return false
	}
	return IsContextOverflowText(err.Error())
}

// IsContextOverflowText is IsContextOverflow for a raw message, for callers
// that hold the provider's body rather than a wrapped error.
func IsContextOverflowText(text string) bool {
	if text == "" {
		return false
	}
	for _, p := range nonOverflowPatterns {
		if p.MatchString(text) {
			return false
		}
	}
	for _, p := range overflowPatterns {
		if p.MatchString(text) {
			return true
		}
	}
	return false
}
