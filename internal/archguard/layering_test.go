package archguard

import (
	"fmt"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"
)

// This file is the "import layering" guard.
//
// Background: internal/service had no enforced boundary. Nothing checked
// which package might import which, so the path of least resistance for a new
// feature was "drop another file into internal/service" and "let the handler
// query the database directly". The rules were only in people's heads.
//
// This guard reads the import graph of production code (never *_test.go — an
// out-of-package test may legitimately import anything to set up a fixture,
// e.g. internal/service/docs_drift_test.go imports internal/api, and
// internal/ai/backend_plugins_test.go imports backends/all) and fails when a
// direction that should not exist appears.
//
// Three rules, in the order a reviewer would want to read them:
//
//  1. internal/service must not depend on the delivery layer: no handler,
//     plugin, plugins (the plugin interface package), api, middleware.
//     The service package is the centre of the backend; anything it depends on
//     it can never be split away from later.
//
//  2. One plugin must not import another plugin's package. Plugins are peers;
//     the only shared packages are internal/plugins (the interface) and
//     internal/plugin/config (defaults every plugin reads), plus the
//     internal/plugin/all registry which by design imports everyone.
//
//  3. internal/handler must not gain a new direct dependency on internal/store.
//     Handlers are supposed to go through service for persistence. They already
//     do query the store directly in 14 files; that is frozen in
//     handlerStoreAllowlist and may only shrink.
//
// The allowlists are keyed by repo-relative path (slash-separated, so the same
// entries work on Windows). Entries carry a reason because "why is this one
// allowed" is the first question anyone asked reading them.

// rule1Forbidden lists the packages internal/service must never import.
var rule1Forbidden = []string{
	"clawbench/internal/handler",
	"clawbench/internal/plugin",
	"clawbench/internal/plugins",
	"clawbench/internal/api",
	"clawbench/internal/middleware",
	"clawbench/internal/archguard",
}

// pluginSharedPackages are the only internal packages one plugin may import
// from another plugin's tree.
var pluginSharedPackages = []string{
	"clawbench/internal/plugin/config",
}

// handlerStoreAllowlist freezes the existing direct store usage in handlers.
// These files may keep importing internal/store; nothing new may. Remove an
// entry once the handler has been moved onto a service function — this list
// must only ever get shorter.
//
// Each entry is a known, deliberate shortcut: usually a read that the service
// layer only exposes in a session-scoped form (RAG index state, project id
// lookup, skill markdown). They are candidates for a follow-up cleanup, not
// patterns to copy.
var handlerStoreAllowlist = map[string]string{
	"internal/handler/handler.go":               "project id lookup for the per-request plumbing (ProjectIDByPath)",
	"internal/handler/agent.go":                 "agent table reads for the settings/agent list endpoints",
	"internal/handler/agent_install.go":         "install discovery reads agent state directly",
	"internal/handler/agent_selftest_deep.go":   "self-test reads tool-call rows for the deep check",
	"internal/handler/apps_backend_common.go":   "hosted-app backend resolves its project scope",
	"internal/handler/chat.go":                  "chat endpoints read session metadata before delegating",
	"internal/handler/chat_session.go":          "session CRUD reads/writes store rows",
	"internal/handler/message_clusters.go":      "cluster cache read/write",
	"internal/handler/project.go":               "project registry is a store-level concept",
	"internal/handler/rag_api.go":               "RAG index status query",
	"internal/handler/session_move.go":          "moving a session needs a transactional store read",
	"internal/handler/session_resume.go":        "resume reads the last session row",
	"internal/handler/session_sync.go":          "sync compares client and server rows",
	"internal/handler/skills.go":                "skill markdown rows",
}

// pluginAllowlist freezes the handful of cross-plugin imports that existed
// before rule 2. Adding a new one is what the rule exists to prevent.
var pluginAllowlist = map[string]string{
	"internal/plugin/share/file_share.go":    "sharing a meeting file needs the live plugin's note path resolver",
	"internal/plugin/share/session_share.go": "same resolver for session shares of meeting notes",
	"internal/plugin/all/all.go":             "registry: imports every plugin to call its Register",
}

// fileImports parses one Go file and returns its import paths. Comments and
// strings never appear as imports because the file is parsed, not grepped.
func fileImports(path string) ([]string, error) {
	f, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.ImportsOnly)
	if err != nil {
		return nil, err
	}
	out := make([]string, 0, len(f.Imports))
	for _, imp := range f.Imports {
		p, err := strconv.Unquote(imp.Path.Value)
		if err != nil {
			return nil, fmt.Errorf("%s: bad import literal %s: %w", path, imp.Path.Value, err)
		}
		out = append(out, p)
	}
	return out, nil
}

// productionGoFiles returns every non-test .go file under internal/, as
// slash-separated paths relative to the repo root.
func productionGoFiles(t *testing.T, root string) []string {
	t.Helper()
	var files []string
	err := filepath.WalkDir(filepath.Join(root, "internal"), func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		name := d.Name()
		if !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			return nil
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		files = append(files, filepath.ToSlash(rel))
		return nil
	})
	if err != nil {
		t.Fatalf("walk internal/: %v", err)
	}
	if len(files) == 0 {
		t.Fatal("guard would be vacuous: no production .go files found under internal/")
	}
	sort.Strings(files)
	return files
}

// checkLayering runs the three rules over the given files and returns
// violations as "path: reason" strings. It takes the file list explicitly so
// the test below can feed it synthetic cases.
func checkLayering(root string, files []string) []string {
	var violations []string
	for _, rel := range files {
		imports, err := fileImports(filepath.Join(root, filepath.FromSlash(rel)))
		if err != nil {
			violations = append(violations, fmt.Sprintf("%s: unparsable: %v", rel, err))
			continue
		}
		for _, imp := range imports {
			// Rule 1: service must not reach into the delivery layer.
			if strings.HasPrefix(rel, "internal/service/") {
				for _, bad := range rule1Forbidden {
					if imp == bad || strings.HasPrefix(imp, bad+"/") {
						violations = append(violations, fmt.Sprintf("%s: internal/service must not import %s", rel, imp))
					}
				}
			}
			// Rule 2: one plugin must not import another plugin.
			if owner := pluginOwner(rel); owner != "" {
				if dep := pluginOwnerOfImport(imp); dep != "" && dep != owner {
					if _, ok := pluginAllowlist[rel]; !ok {
						violations = append(violations, fmt.Sprintf("%s: plugin %q must not import plugin %q (%s)", rel, owner, dep, imp))
					}
				}
			}
			// Rule 3: handlers must not gain new direct store imports.
			if strings.HasPrefix(rel, "internal/handler/") && (imp == "clawbench/internal/store" || strings.HasPrefix(imp, "clawbench/internal/store/")) {
				if _, ok := handlerStoreAllowlist[rel]; !ok {
					violations = append(violations, fmt.Sprintf("%s: handler must not import internal/store directly — add a service function instead", rel))
				}
			}
		}
	}
	return violations
}

// pluginOwner returns the plugin id of a file like internal/plugin/live/x.go,
// or "" when the file is not inside one plugin's package.
func pluginOwner(rel string) string {
	rest, ok := strings.CutPrefix(rel, "internal/plugin/")
	if !ok {
		return ""
	}
	id, _, ok := strings.Cut(rest, "/")
	if !ok || id == "" {
		return ""
	}
	if id == "config" {
		return ""
	}
	return id
}

// pluginOwnerOfImport returns the plugin id an import path points into, or "".
func pluginOwnerOfImport(imp string) string {
	rest, ok := strings.CutPrefix(imp, "clawbench/internal/plugin/")
	if !ok {
		return ""
	}
	for _, shared := range pluginSharedPackages {
		if imp == shared || strings.HasPrefix(imp, shared+"/") {
			return ""
		}
	}
	id, _, _ := strings.Cut(rest, "/")
	if id == "config" {
		return ""
	}
	return id
}

func TestServiceAndPluginLayering(t *testing.T) {
	root := repoRoot(t)
	files := productionGoFiles(t, root)
	for _, v := range checkLayering(root, files) {
		t.Error(v)
	}
}

// TestAllowlistsOnlyShrink catches the two ways a frozen list rots: an entry
// that points at a file which no longer has the import it froze (the entry
// should be deleted, otherwise it silently pre-authorizes a future re-add).
func TestAllowlistsOnlyShrink(t *testing.T) {
	root := repoRoot(t)
	for rel := range handlerStoreAllowlist {
		imports, err := fileImports(filepath.Join(root, filepath.FromSlash(rel)))
		if err != nil {
			t.Errorf("handlerStoreAllowlist: %s: %v", rel, err)
			continue
		}
		if !contains(imports, "clawbench/internal/store") {
			t.Errorf("handlerStoreAllowlist: %s no longer imports internal/store — delete its entry", rel)
		}
	}
	for rel := range pluginAllowlist {
		owner := pluginOwner(rel)
		imports, err := fileImports(filepath.Join(root, filepath.FromSlash(rel)))
		if err != nil {
			t.Errorf("pluginAllowlist: %s: %v", rel, err)
			continue
		}
		crosses := false
		for _, imp := range imports {
			if dep := pluginOwnerOfImport(imp); dep != "" && dep != owner {
				crosses = true
			}
		}
		if owner != "" && !crosses {
			t.Errorf("pluginAllowlist: %s no longer imports another plugin — delete its entry", rel)
		}
	}
}

func contains(list []string, want string) bool {
	for _, v := range list {
		if v == want {
			return true
		}
	}
	return false
}

// TestGuardCatchesKnownShapes is the guard's own regression test: it feeds
// synthetic source files through the same parser + rule code and asserts the
// shapes that matter are caught (and that the shapes that must not be caught
// are not). Without this, a broken matcher would keep the guard green forever.
func TestGuardCatchesKnownShapes(t *testing.T) {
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

	write("internal/service/bad.go", "package service\n\nimport \"clawbench/internal/handler\"\n")
	write("internal/service/bad2.go", "package service\n\nimport (\n\t_ \"clawbench/internal/plugin/live\"\n)\n")
	write("internal/service/ok.go", "package service\n\nimport (\n\t\"clawbench/internal/store\"\n\t\"clawbench/internal/model\"\n)\n")
	// An import path that only appears inside a comment or a string must not
	// match — this is the case a text-based guard gets wrong.
	write("internal/service/commented.go", "package service\n\n// import \"clawbench/internal/handler\"\nvar s = \"clawbench/internal/plugin/live\"\n")
	write("internal/plugin/live/bad.go", "package live\n\nimport \"clawbench/internal/plugin/mail\"\n")
	write("internal/plugin/live/ok.go", "package live\n\nimport \"clawbench/internal/plugin/config\"\n")
	write("internal/plugin/all/all.go", "package all\n\nimport _ \"clawbench/internal/plugin/live\"\n")
	write("internal/handler/bad.go", "package handler\n\nimport \"clawbench/internal/store\"\n")
	write("internal/handler/ok.go", "package handler\n\nimport \"clawbench/internal/service\"\n")

	files := productionGoFiles(t, root)
	got := checkLayering(root, files)
	want := map[string]bool{
		"internal/service/bad.go":  false,
		"internal/service/bad2.go": false,
		"internal/plugin/live/bad.go": false,
		"internal/handler/bad.go":  false,
	}
	hitBy := map[string][]string{}
	for _, v := range got {
		file, _, _ := strings.Cut(v, ":")
		hitBy[file] = append(hitBy[file], v)
	}
	for file := range want {
		if len(hitBy[file]) == 0 {
			t.Errorf("guard missed a violation in %s (got %v)", file, got)
		}
		delete(hitBy, file)
	}
	for file, vs := range hitBy {
		t.Errorf("guard flagged a legal import in %s: %v", file, vs)
	}
}
