package tools

import (
	"clawbench/internal/gitignore"
	"clawbench/internal/symwalk"
)

// ignoreMatcher returns the .gitignore matcher governing dir, or nil when dir
// is not inside a repository. A nil *gitignore.Matcher is safe and reports
// nothing ignored, which is the pre-existing behaviour for plain directories.
//
// Built once per grep/glob call on purpose: ForDir walks up to the repository
// root and may load its state, and matchers are cached by root for 10s, so this
// is one cheap lookup rather than one per walked entry.
func ignoreMatcher(dir string) *gitignore.Matcher {
	return gitignore.ForDir(dir)
}

// skipIgnored reports whether a walk entry should be dropped because git would
// ignore it. Callers prune an ignored directory (the whole subtree is ignored,
// so descending would only re-read the same rules for each file) and pass over
// an ignored file.
//
// Callers keep globSkipDirs as an independent hard-coded filter: that list also
// protects plain directories with no .git, where the matcher is nil.
func skipIgnored(m *gitignore.Matcher, e symwalk.Entry) (ignored, isDir bool) {
	if m == nil || e.Blocked {
		return false, false
	}
	// IsDir is the LSTAT view used by git: a symlink counts as a file even
	// when its target is a directory, and Ignored documents the same rule.
	return m.Ignored(e.Path, e.IsDir), e.IsDir
}
