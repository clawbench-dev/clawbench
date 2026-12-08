package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"clawbench/internal/gitignore"
	"clawbench/internal/symwalk"
)

// GlobTool lists files by pattern.
//
// It exists so the model can find files instead of guessing paths. Without it
// every "read the config" turn burns a round on a wrong guess, and with a
// read-only policy bash is not available to fall back on.
type GlobTool struct{}

// maxGlobResults bounds a listing. A pattern like "**/*" over a large repo
// would otherwise fill the context with paths and answer nothing.
const maxGlobResults = 300

// globSkipDirs are never descended into. They are large, generated, and
// almost never what the model is looking for.
var globSkipDirs = map[string]bool{
	".git":         true,
	"node_modules": true,
	"vendor":       true,
	"dist":         true,
	"build":        true,
	".venv":        true,
	"__pycache__":  true,
	"target":       true,
	".idea":        true,
}

func (GlobTool) Name() string { return toolGlobName }

func (GlobTool) Snippet() string { return "Find files by name pattern" }

func (GlobTool) Guidelines() []string {
	return []string{"Use glob to locate a file before reading it, instead of guessing paths."}
}

func (GlobTool) Spec() Spec {
	return Spec{
		Name: toolGlobName,
		Description: "Find files by name pattern. Supports ** to match across directories, " +
			"e.g. \"**/*.go\" or \"web/src/**/*.vue\". Returns paths relative to the working directory.",
		Parameters: map[string]any{
			schemaType: schemaObject,
			schemaProperties: map[string]any{
				argPattern: map[string]any{
					schemaType:        schemaString,
					schemaDescription: "Glob pattern, relative to the working directory.",
				},
			},
			schemaRequired: []string{argPattern},
		},
	}
}

type globArgs struct {
	Pattern string `json:"pattern"`
}

func (GlobTool) Run(env Env, raw json.RawMessage) Result {
	var args globArgs
	if err := decodeArgs(raw, &args); err != nil {
		return Result{Text: err.Error(), IsError: true}
	}
	pattern := strings.TrimSpace(args.Pattern)
	if pattern == "" {
		return Result{Text: "pattern is required", IsError: true}
	}

	absRoot, err := filepath.Abs(env.Root)
	if err != nil {
		return Result{Text: fmt.Sprintf("cannot resolve working directory: %v", err), IsError: true}
	}

	// The pattern's literal prefix decides where the walk starts, so a
	// pattern confined to a subdirectory does not scan the whole tree. With
	// the work-directory fence off, an absolute prefix outside the project is
	// a legitimate place to search.
	base := globWalkBase(env, absRoot, pattern)

	var matches []string
	ignore := ignoreMatcher(base)
	outcome := symwalk.Walk(context.Background(), base, env.walkOptions(absRoot),
		func(e symwalk.Entry) symwalk.Result {
			return collectGlobMatch(pattern, absRoot, ignore, e, &matches)
		})
	if outcome.RootError != nil {
		return Result{Text: fmt.Sprintf("cannot list files: %v", outcome.RootError), IsError: true}
	}

	if len(matches) == 0 {
		return Result{Text: fmt.Sprintf("No files match %q.", pattern), Display: pattern}
	}
	sort.Strings(matches)
	var b strings.Builder
	for _, m := range matches {
		b.WriteString(m)
		b.WriteString("\n")
	}
	if len(matches) >= maxGlobResults {
		fmt.Fprintf(&b, "\n[stopped after %d matches; narrow the pattern to see more]", maxGlobResults)
	}
	return Result{Text: strings.TrimRight(b.String(), "\n"), Display: pattern}
}

// globWalkBase picks the directory the walk starts from: the pattern's literal
// prefix when it names an existing directory, root otherwise.
//
// Resolving the prefix rather than walking everything matters for a pattern
// confined to a subdirectory of a large tree; an unresolvable prefix (outside
// the fence, missing, a plain file) is not an error, it just means the whole
// root has to be scanned for the pattern to have any chance of matching.
func globWalkBase(env Env, absRoot, pattern string) string {
	literal := literalPrefix(pattern)
	if literal == "" {
		return absRoot
	}
	candidate := literal
	if !filepath.IsAbs(candidate) {
		candidate = filepath.Join(absRoot, candidate)
	}
	resolved, err := env.resolve(candidate)
	if err != nil {
		return absRoot
	}
	info, err := os.Stat(resolved)
	if err != nil || !info.IsDir() {
		return absRoot
	}
	return resolved
}

// collectGlobMatch is the walk visitor: it appends path's display form to matches
// when the pattern matches, and stops the walk once the result cap is reached.
//
// Directories are pruned before any matching, so neither globSkipDirs nor the
// .gitignore rules contribute their own paths. Symlinks are followed (see
// symwalk), which is what makes a file behind a linked-in directory reachable by
// pattern instead of invisible here while the file manager shows it.
func collectGlobMatch(pattern, absRoot string, ignore *gitignore.Matcher, e symwalk.Entry, matches *[]string) symwalk.Result {
	if e.Blocked {
		// A directory the turn is not allowed to enter: listing it would invite a
		// read of a path that read itself refuses.
		return symwalk.Continue
	}
	if e.IsDir {
		if globSkipDirs[e.Name] {
			return symwalk.SkipDir
		}
		if skipIgnored(ignore, e) {
			return symwalk.SkipDir
		}
		return symwalk.Continue
	}
	if skipIgnored(ignore, e) {
		return symwalk.Continue
	}
	display, ok := globDisplayPath(pattern, absRoot, e.Path)
	if !ok {
		return symwalk.Continue
	}
	*matches = append(*matches, display)
	if len(*matches) >= maxGlobResults {
		return symwalk.Stop
	}
	return symwalk.Continue
}

// globDisplayPath returns the form of path shown to the model when the pattern
// matches. ok is false when it matches neither form.
func globDisplayPath(pattern, absRoot, path string) (string, bool) {
	rel, err := filepath.Rel(absRoot, path)
	if err != nil {
		return "", false // not representable relative to the root: left out
	}
	rel = filepath.ToSlash(rel)
	// Outside the project, "relative to the working directory" would be a
	// chain of ".."; the absolute path is the readable form there.
	display := rel
	if strings.HasPrefix(rel, "../") {
		display = filepath.ToSlash(path)
	}
	if !globMatch(pattern, rel) && (display == rel || !globMatch(pattern, display)) {
		return "", false
	}
	return display, true
}

// literalPrefix returns the leading path segments of a pattern that contain no
// wildcard, i.e. the directory the walk can start from.
func literalPrefix(pattern string) string {
	parts := strings.Split(filepath.ToSlash(pattern), "/")
	var literal []string
	for _, p := range parts {
		if strings.ContainsAny(p, "*?[") {
			break
		}
		literal = append(literal, p)
	}
	// The last literal segment is the file name itself only when no wildcard
	// stopped the loop. When one did, that segment is a directory: dropping it
	// would widen the walk for nothing ("sub/*.go" -> "sub", not "").
	if len(literal) == len(parts) && !strings.HasSuffix(pattern, "/") {
		literal = literal[:len(literal)-1]
	}
	return strings.Join(literal, "/")
}

// globMatch matches a slash-separated path against a pattern with ** support.
//
// filepath.Match has no ** semantics, and ** is exactly what callers need
// ("find every .go under internal/"). The implementation is a small recursive
// matcher rather than a regexp so a pattern with many segments cannot build a
// pathological expression.
func globMatch(pattern, path string) bool {
	return matchSegments(strings.Split(pattern, "/"), strings.Split(path, "/"))
}

func matchSegments(pat, path []string) bool {
	for len(pat) > 0 {
		if pat[0] == "**" {
			// "**" matches zero or more path segments.
			rest := pat[1:]
			for i := 0; i <= len(path); i++ {
				if matchSegments(rest, path[i:]) {
					return true
				}
			}
			return false
		}
		if len(path) == 0 {
			return false
		}
		ok, err := filepath.Match(pat[0], path[0])
		if err != nil || !ok {
			return false
		}
		pat, path = pat[1:], path[1:]
	}
	return len(path) == 0
}
