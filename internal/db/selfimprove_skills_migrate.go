package db

import (
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"strconv"

	"clawbench/internal/model"
	"clawbench/internal/store"
)

// ── 自我提升的项目级技能搬进项目目录 ─────────────────────────────────────

// migProjectSkillsIntoProject is the ledger name of the project-skills move.
const migProjectSkillsIntoProject = "migProjectSkillsIntoProject"

// legacyProjectSkillsDirRE matches the old per-project skill folder name
// ("p<id>") under {DataDir}/self-improve/skills.
var legacyProjectSkillsDirRE = regexp.MustCompile(`^p(\d+)$`)

// MigrateProjectSkillsIntoProject moves every project-scoped managed skill out
// of the data directory into the project it belongs to:
//
//	{DataDir}/self-improve/skills/p<id>/<name>/SKILL.md
//	  →  <project>/.clawbench/skills/<name>/SKILL.md
//
// Project skills used to live next to the global ones in the data directory;
// they now live inside the project directory so they travel with the project.
// Global skills ({DataDir}/self-improve/skills/global) stay where they are.
//
// It reports true when the pass completed: a project id that no longer
// resolves (deleted project) is left in place and logged — there is nowhere to
// move it to, and retrying forever would not help.
func MigrateProjectSkillsIntoProject() bool { //nolint:gocyclo // many independent branches; splitting would obscure the flow
	if model.DataDir == "" {
		return true
	}
	root := filepath.Join(model.DataDir, "self-improve", "skills")
	entries, err := os.ReadDir(root)
	if err != nil {
		return true // no legacy tree: nothing to convert
	}
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		m := legacyProjectSkillsDirRE.FindStringSubmatch(e.Name())
		if m == nil {
			continue
		}
		id, convErr := strconv.ParseInt(m[1], 10, 64)
		if convErr != nil || id <= 0 {
			continue
		}
		projectPath, ok, pathErr := store.ProjectPathForID(id)
		if pathErr != nil || !ok || projectPath == "" {
			slog.Warn("project skill folder has no resolvable project; leaving it in the data directory",
				"dir", filepath.Join(root, e.Name()), "project", id, "err", pathErr)
			continue
		}
		srcDir := filepath.Join(root, e.Name())
		dstDir := filepath.Join(projectPath, ".clawbench", "skills")
		if err := os.MkdirAll(dstDir, 0o755); err != nil {
			slog.Warn("could not create the project's skills directory", "dir", dstDir, "err", err)
			continue
		}
		skills, readErr := os.ReadDir(srcDir)
		if readErr != nil {
			slog.Warn("could not read a legacy project skill folder", "dir", srcDir, "err", readErr)
			continue
		}
		for _, s := range skills {
			if !s.IsDir() {
				continue
			}
			from := filepath.Join(srcDir, s.Name())
			to := filepath.Join(dstDir, s.Name())
			if _, statErr := os.Stat(to); statErr == nil {
				slog.Warn("project skill already exists in the project directory; leaving the old copy in place",
					"name", s.Name(), "old", from, "current", to)
				continue
			}
			if renameErr := os.Rename(from, to); renameErr != nil {
				slog.Warn("could not move a project skill into the project directory",
					"from", from, "to", to, "err", renameErr)
				continue
			}
		}
		// Only removes the folder when it is empty: anything skipped stays.
		_ = os.Remove(srcDir)
	}
	return true
}
