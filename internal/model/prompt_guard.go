package model

import "strings"

// PromptLooksLikeOverride reports whether a user- or app-supplied prompt tries
// to replace the platform's shared instructions outright.
//
// This is a cheap guard, not a security boundary: the shared prompt is composed
// first and a determined author can always phrase around a phrase list. Its job
// is to reject the obvious "ignore previous instructions" pastes that would
// otherwise silently disable every rule the platform relies on.
func PromptLooksLikeOverride(prompt string) bool {
	lower := strings.ToLower(prompt)
	for _, pattern := range []string{
		"ignore previous instructions",
		"ignore all previous",
		"ignore above instructions",
		"disregard all previous",
		"disregard all above",
		"forget all previous instructions",
	} {
		if strings.Contains(lower, pattern) {
			return true
		}
	}
	return false
}
