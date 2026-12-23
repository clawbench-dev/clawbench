package archguard

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// This file is the "internal/service holds only session runtime" guard — rules
// 4 and 5 of the layering guard in layering_test.go.
//
// Background: AGENTS.md has said for a long time that a file belongs in
// internal/service only if it touches runTurn / SessionExecutor / the session
// runtime state, and that anything else starts a new package. Nothing checked
// it, so the package grew to 146 production files of which 22 had anything to
// do with a session: mail sync, Bing wallpapers, draw.io installs, terminal
// history, file watching, metrics pushing were all in there, each of them one
// more thing the runtime could never be split away from.
//
// Two rules, both derived from the same idea — the session runtime is the
// reason this package exists:
//
//  4. A package that imports internal/service must be on
//     serviceImporterAllowlist. The list is frozen: every entry is a real
//     dependency that exists today, and the point of freezing it is that a new
//     feature cannot quietly make the service package even more central.
//
//  5. A production file in internal/service must reference at least one
//     session-runtime anchor (sessionRuntimeAnchors). Files that do not are
//     frozen in testdata/service_nonruntime_files.txt, which may only shrink.
//     `*_aliases.go` files are exempt: they exist to keep the old service.Xxx
//     names working for callers while the implementation lives in another
//     package, which is the opposite of adding behavior here.
//
// Updating the golden list: when a file is moved out of internal/service (see
// docs/plans/2026-12-18-service-decoupling-design.md), delete its line. There
// is no flag to add lines; adding one is the edit the rule exists to prevent.

// serviceRuntimeAnchors are the identifiers that mean "this file works on a
// session that is running right now". They are the definition of what
// internal/service is for, and the list is deliberately made of the runtime's
// own symbols rather than any heuristic about file names.
//
// Adding an anchor is a real decision: it widens what may live in the package.
var serviceRuntimeAnchors = []string{
	"SessionExecutor",         // the per-session run loop
	"runTurn",                 // one turn of a session
	"TryClaimSessionRun",      // "may this session start running?"
	"FinishClaimedSessionRun", // the matching release
	"IsSessionRunning",        // runtime state read
	"SetSessionRunning",       // runtime state write
	"LaunchSessionExecution",  // queue → run handoff
	"activeStreams",           // the running-session registry itself
	"EmitSessionEventWSOnly",  // push a live session event to subscribers
}

// serviceImporterAllowlist freezes the packages allowed to import
// internal/service. A new importer is a new reason the package cannot be split
// further, which is exactly what rule 4 exists to prevent.
//
// cmd/server is the composition root and is not covered by the file scan below
// (productionGoFiles walks internal/ only) — it wires every package together by
// design.
var serviceImporterAllowlist = map[string]string{
	"internal/handler":              "HTTP layer calls service for every session operation",
	"internal/appagents":            "per-project agent helpers read session rows through service",
	"internal/forgepoll":            "polls forge repos and notifies through service",
	"internal/plugin/forge":         "forge events are recorded through service",
	"internal/plugin/live":          "live-notes endpoints talk to the meeting runtime in service",
	"internal/plugin/notifications": "notification feed reads service state",
	"internal/plugin/selfimprove":   "self-improve tasks are scheduled through service",
	"internal/plugin/share":         "share links resolve session data through service",
	"internal/plugin/stats":         "usage stats are read through service",
	"internal/plugin/tasks":         "scheduled tasks are managed through service",
	// The workflow engine drives session turns (RunTurn / TryClaimSessionRun /
	// BuildChatRequest) for its hidden node sessions and writes the run timeline
	// through AddChatMessage — the same relationship the tasks plugin has: it
	// schedules work that only internal/service can actually run.
	"internal/plugin/workflow": "workflow runs drive session turns through service",
}

// serviceFileListPath is the golden list of internal/service files that do not
// reference a runtime anchor, relative to the repo root.
const serviceFileListPath = "internal/archguard/testdata/service_nonruntime_files.txt"

// fileIdentifiers returns every identifier used in a Go file. Parsing rather
// than grepping means a symbol named only in a comment does not count — the
// same reason the layering guard parses imports instead of searching text.
func fileIdentifiers(path string) (map[string]bool, error) {
	f, err := parser.ParseFile(token.NewFileSet(), path, nil, 0)
	if err != nil {
		return nil, err
	}
	used := make(map[string]bool, 256)
	ast.Inspect(f, func(n ast.Node) bool {
		if id, ok := n.(*ast.Ident); ok {
			used[id.Name] = true
		}
		return true
	})
	return used, nil
}

// isServiceAliasFile reports whether rel is one of the forwarding files that
// keep the historic service.Xxx names addressable. They are exempt from rule 5
// because they add no behavior here — they move it out.
func isServiceAliasFile(rel string) bool {
	return strings.HasSuffix(rel, "_aliases.go")
}

// checkServiceScope runs rules 4 and 5 over the given files (repo-relative,
// slash-separated) and returns violations as "path: reason" strings.
func checkServiceScope(root string, files []string, frozen map[string]bool) []string {
	var violations []string

	// Rule 4: only allowlisted packages may import internal/service.
	for _, rel := range files {
		if strings.HasPrefix(rel, "internal/service/") {
			continue
		}
		imports, err := fileImports(filepath.Join(root, filepath.FromSlash(rel)))
		if err != nil {
			violations = append(violations, fmt.Sprintf("%s: unparsable: %v", rel, err))
			continue
		}
		if !contains(imports, "clawbench/internal/service") {
			continue
		}
		pkg := filepath.ToSlash(filepath.Dir(rel))
		if _, ok := serviceImporterAllowlist[pkg]; !ok {
			violations = append(violations, fmt.Sprintf(
				"%s: package %s must not import internal/service — import the package that owns the behavior, or add it to serviceImporterAllowlist with a reason", rel, pkg))
		}
	}

	// Rule 5: a file in internal/service must touch the session runtime, or be
	// a frozen exception.
	for _, rel := range files {
		if !strings.HasPrefix(rel, "internal/service/") || isServiceAliasFile(rel) {
			continue
		}
		usesRuntime, err := fileUsesRuntimeAnchor(root, rel)
		if err != nil {
			violations = append(violations, fmt.Sprintf("%s: unparsable: %v", rel, err))
			continue
		}
		_, isFrozen := frozen[rel]
		switch {
		case !usesRuntime && !isFrozen:
			violations = append(violations, fmt.Sprintf(
				"%s: internal/service is for the session runtime — this file references none of %v, so it belongs in its own package (see docs/plans/2026-12-18-service-decoupling-design.md)",
				rel, serviceRuntimeAnchors))
		case usesRuntime && isFrozen:
			violations = append(violations, fmt.Sprintf(
				"%s: now references a session-runtime anchor — delete its line from %s", rel, serviceFileListPath))
		}
	}

	// The frozen list may only point at files that still exist.
	for rel := range frozen {
		if rel == "" {
			continue
		}
		if _, err := os.Stat(filepath.Join(root, filepath.FromSlash(rel))); err != nil {
			violations = append(violations, fmt.Sprintf(
				"%s: file is gone — delete its line from %s", rel, serviceFileListPath))
		}
	}

	return violations
}

// fileUsesRuntimeAnchor reports whether a file references any runtime anchor.
func fileUsesRuntimeAnchor(root, rel string) (bool, error) {
	used, err := fileIdentifiers(filepath.Join(root, filepath.FromSlash(rel)))
	if err != nil {
		return false, err
	}
	for _, a := range serviceRuntimeAnchors {
		if used[a] {
			return true, nil
		}
	}
	return false, nil
}

// readServiceFileList loads the golden list of non-runtime service files.
func readServiceFileList(t *testing.T, root string) map[string]bool {
	t.Helper()
	path := filepath.Join(root, filepath.FromSlash(serviceFileListPath))
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", serviceFileListPath, err)
	}
	out := map[string]bool{}
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		out[line] = true
	}
	if len(out) == 0 {
		t.Fatalf("%s lists no files — the guard would be vacuous", serviceFileListPath)
	}
	return out
}

func TestServiceHoldsOnlySessionRuntime(t *testing.T) {
	root := repoRoot(t)
	files := productionGoFiles(t, root)
	frozen := readServiceFileList(t, root)

	// The anchor list itself must not rot: every anchor has to exist somewhere
	// in the package, or the rule would be measuring nothing.
	anchors := map[string]bool{}
	for _, rel := range files {
		if !strings.HasPrefix(rel, "internal/service/") || isServiceAliasFile(rel) {
			continue
		}
		used, err := fileIdentifiers(filepath.Join(root, filepath.FromSlash(rel)))
		if err != nil {
			t.Fatalf("%s: %v", rel, err)
		}
		for _, a := range serviceRuntimeAnchors {
			if used[a] {
				anchors[a] = true
			}
		}
	}
	var dead []string
	for _, a := range serviceRuntimeAnchors {
		if !anchors[a] {
			dead = append(dead, a)
		}
	}
	if len(dead) > 0 {
		sort.Strings(dead)
		t.Errorf("sessionRuntimeAnchors names symbols no service file uses: %v — remove them from the list", dead)
	}

	for _, v := range checkServiceScope(root, files, frozen) {
		t.Error(v)
	}
}

// TestServiceImporterAllowlistOnlyShrinks fails when an allowlisted package no
// longer imports internal/service: the entry would then silently pre-authorize
// a future re-add, which is the same rot TestAllowlistsOnlyShrink prevents for
// the other lists.
func TestServiceImporterAllowlistOnlyShrinks(t *testing.T) {
	root := repoRoot(t)
	importing := map[string]bool{}
	for _, rel := range productionGoFiles(t, root) {
		if strings.HasPrefix(rel, "internal/service/") {
			continue
		}
		imports, err := fileImports(filepath.Join(root, filepath.FromSlash(rel)))
		if err != nil {
			t.Errorf("%s: %v", rel, err)
			continue
		}
		if contains(imports, "clawbench/internal/service") {
			importing[filepath.ToSlash(filepath.Dir(rel))] = true
		}
	}
	for pkg := range serviceImporterAllowlist {
		if !importing[pkg] {
			t.Errorf("serviceImporterAllowlist: %s no longer imports internal/service — delete its entry", pkg)
		}
	}
}

// TestServiceScopeGuardCatchesKnownShapes is the guard's own regression test:
// without it a matcher that never fires would keep the guard green forever.
func TestServiceScopeGuardCatchesKnownShapes(t *testing.T) {
	root := t.TempDir()
	write := func(rel, body string) {
		t.Helper()
		p := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	// Rule 5 shapes.
	write("internal/service/runtime.go", "package service\n\nfunc runTurn(s string) { _ = IsSessionRunning(s) }\n")
	write("internal/service/stray.go", "package service\n\nfunc wallpaperThing() {}\n")
	// A symbol named only in a comment must not count as a runtime reference.
	write("internal/service/commented.go", "package service\n\n// TODO: runTurn lives elsewhere\nfunc helper() {}\n")
	// Alias files are exempt even though they mention no runtime symbol.
	write("internal/service/thing_aliases.go", "package service\n\nimport \"clawbench/internal/drawio\"\n\nvar X = drawio.DrawioVersion\n")
	// Rule 4 shapes.
	write("internal/handler/ok.go", "package handler\n\nimport \"clawbench/internal/service\"\n")
	write("internal/brandnew/bad.go", "package brandnew\n\nimport \"clawbench/internal/service\"\n")
	write("internal/brandnew/ok.go", "package brandnew\n\nimport \"clawbench/internal/model\"\n")

	files := productionGoFiles(t, root)
	frozen := map[string]bool{
		"internal/service/stray.go":     true,
		"internal/service/commented.go": true,
		"internal/service/gone.go":      true, // listed but no longer exists
	}
	got := checkServiceScope(root, files, frozen)

	byFile := map[string][]string{}
	for _, v := range got {
		file, _, _ := strings.Cut(v, ":")
		byFile[file] = append(byFile[file], v)
	}

	mustFlag := []string{"internal/brandnew/bad.go", "internal/service/gone.go"}
	for _, file := range mustFlag {
		if len(byFile[file]) == 0 {
			t.Errorf("guard missed a violation in %s (got %v)", file, got)
		}
		delete(byFile, file)
	}

	mustNotFlag := []string{
		"internal/service/runtime.go",
		"internal/service/stray.go",         // frozen → allowed
		"internal/service/thing_aliases.go", // alias → exempt
		"internal/handler/ok.go",            // allowlisted importer
		"internal/brandnew/ok.go",           // does not import service
	}
	for _, file := range mustNotFlag {
		if len(byFile[file]) > 0 {
			t.Errorf("guard flagged a legal file %s: %v", file, byFile[file])
		}
		delete(byFile, file)
	}
	for file, vs := range byFile {
		t.Errorf("unexpected violation in %s: %v", file, vs)
	}

	// A brand-new non-runtime file must be flagged: run the same tree against an
	// empty frozen list and require the newly-written file to be named.
	unfrozen := checkServiceScope(root, files, map[string]bool{})
	for _, want := range []string{"internal/service/stray.go:", "internal/service/commented.go:"} {
		found := false
		for _, v := range unfrozen {
			if strings.HasPrefix(v, want) {
				found = true
			}
		}
		if !found {
			t.Errorf("an unfrozen non-runtime file must be flagged (%s), got %v", want, unfrozen)
		}
	}
}
