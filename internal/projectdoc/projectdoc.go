// Package projectdoc reads a project's own description files: AGENTS.md and
// its siblings, falling back to README.md.
//
// It exists as its own package because more than one feature needs the same
// answer to "what is this project?" — the next-step recommendation, the voice
// input enhancer, the live-notes background, and the self-improvement review —
// and the reader used to live inside internal/service. The self-improvement
// core cannot import internal/service (service imports IT, so that would be a
// cycle), which is exactly the situation this package resolves: the knowledge
// of which files describe a project belongs in a place anyone can reach, not
// inside the package that happens to have needed it first.
//
// Only standard library dependencies: a leaf package any feature may import.
package projectdoc

import (
	"os"
	"path/filepath"
	"strings"
)

// Files are the project description files, checked in order. Their content
// rarely changes, which makes the read a good prompt-cacheable prefix.
//
// README.md is last: it describes the project for a human first and is a weak
// substitute for a rules file, but a project with no AGENTS.md still gets
// something rather than nothing.
var Files = []string{"AGENTS.md", "CLAUDE.md", "CODEBUDDY.md", "GEMINI.md", "README.md"}

// MaxBytes caps how much of the chosen file is returned, so a very large
// AGENTS.md (or README.md) cannot bloat a prompt. 4096 is the original bound
// chosen for the cheap recommendation call; callers that want to expose more
// of it read the file themselves.
const MaxBytes = 4096

// Read returns the project's context file, capped at MaxBytes, as a single
// ["--- NAME.md ---\n" + text] slice for prompt assembly. Only the FIRST
// non-empty file in Files is used — files are never stacked. Missing,
// unreadable, or empty files are skipped.
//
// Returns nil for an empty project path or a project with no readable file.
func Read(projectPath string) []string {
	name, text := Document(projectPath)
	if text == "" {
		return nil
	}
	return []string{"--- " + name + " ---\n" + text}
}

// Document returns the first project context file that exists, with its name
// and its text. Both are "" when the project has none.
//
// The name is returned alongside the text because callers key a cache on
// which file was read: swapping AGENTS.md for README.md changes the answer
// even if the derived text happens to be similar.
func Document(projectPath string) (name, text string) {
	if projectPath == "" {
		return "", ""
	}
	for _, candidate := range Files {
		if t := read(projectPath, candidate); t != "" {
			return candidate, t
		}
	}
	return "", ""
}

// read reads a single project file, capped at MaxBytes, returning "" if the
// file is missing, unreadable, or empty/whitespace-only.
func read(projectPath, name string) string {
	data, err := os.ReadFile(filepath.Join(projectPath, name))
	if err != nil {
		return ""
	}
	text := string(data)
	if len(text) > MaxBytes {
		text = text[:MaxBytes]
	}
	if strings.TrimSpace(text) == "" {
		return ""
	}
	return text
}
