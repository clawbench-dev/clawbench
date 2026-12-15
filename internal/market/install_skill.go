package market

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"clawbench/internal/model"
	"clawbench/internal/platform"
	"clawbench/internal/skill"
)

// InstallSkill installs a skill into {DataDir}/skills/market/<source>/... and
// rescans. Two source types:
//
//   - skills-sh: clone the repository the skill page names (once, cached) and
//     copy the one skill directory whose name matches;
//   - claude-marketplace: clone the marketplace (see claude_market.go) and
//     copy the plugin's skills.
//
// Every path piece is validated as a single safe segment before it is joined,
// so a name from a remote page can never escape the skills root.
func InstallSkill(req InstallRequest) (*InstallResult, error) {
	src, ad, err := resolveDetailSource(KindSkills, req.SourceID)
	if err != nil {
		return nil, err
	}
	switch src.Type {
	case TypeClaudeMarketplace:
		return installMarketplaceSkill(src, req)
	case TypeSkillsSh:
		fetcher, ok := ad.(skillsShAdapter)
		if !ok {
			return nil, newErr(ErrConfig, src.ID, "not a skills.sh source")
		}
		return installSkillsSh(fetcher, src, req)
	case TypeSkillIndex:
		return installSkillIndex(src, req)
	default:
		return nil, newErr(ErrConfig, src.ID, "not a skill source")
	}
}

// installSkillsSh clones the skill's repository into the market checkout cache
// (once per source+repo) and copies the matching skill directory.
func installSkillsSh(fetcher skillsShAdapter, src Source, req InstallRequest) (*InstallResult, error) {
	segs := splitItemID(req.ID)
	if len(segs) != 3 {
		return nil, newErr(ErrSource, src.ID, "skill id %q must be owner/repo/skill", req.ID)
	}
	owner, repo, skillName := segs[0], segs[1], segs[2]
	for _, s := range []string{src.ID, owner, repo, skillName} {
		if !safeSegment(s) {
			return nil, newErr(ErrVerify, src.ID, "skill id %q contains an unsafe path segment %q", req.ID, s)
		}
	}
	info, err := fetcher.ResolveInstall(src, req.ID)
	if err != nil {
		return nil, err
	}
	checkout, err := ensureRepoClone(src, info.RepoURL, "skills-"+owner+"-"+repo)
	if err != nil {
		return nil, err
	}
	srcDir, err := findSkillDir(checkout, skillName)
	if err != nil {
		return nil, newErr(ErrNotFound, src.ID, "the repository %s has no SKILL.md for %q: %v", info.RepoURL, skillName, err)
	}

	root, err := skillInstallRoot(src.ID)
	if err != nil {
		return nil, err
	}
	dst := joinPath(root, owner, repo, skillName)
	_, statErr := os.Stat(dst)
	replaced := statErr == nil
	if err := copyDirReplacing(srcDir, dst); err != nil {
		return nil, newErr(ErrLocal, src.ID, "could not copy skill %q: %v", skillName, err)
	}
	skill.RescanFilesystem()
	// The repository HEAD is the change marker an update check compares.
	writeLedger(KindSkills, skillName, src.ID, req.ID, "", remoteHead(info.RepoURL))
	return &InstallResult{OK: true, Name: skillName, Replaced: replaced}, nil
}

// ensureRepoClone makes sure repoURL is checked out in the market cache and
// returns the directory. The clone is reused across skills of one repository.
func ensureRepoClone(src Source, repoURL, slugHint string) (string, error) {
	url := repoCheckoutURL(repoURL)
	if url == "" {
		return "", newErr(ErrSource, src.ID, "the skill page names no repository")
	}
	dir, err := marketCacheDir(src.ID, model.SkillSlug(slugHint+"-"+url))
	if err != nil {
		return "", err
	}
	if _, statErr := os.Stat(filepath.Join(dir, ".git")); statErr == nil {
		return dir, nil
	}
	if cloneErr := skill.CloneRepoURL(url, src.Token, dir); cloneErr != nil {
		return "", newErr(ErrSource, src.ID, "could not clone %s: %v", url, cloneErr)
	}
	return dir, nil
}

// remoteHead asks git for the current HEAD of a public repository without
// cloning. Best effort: a failure returns "" (no change marker).
func remoteHead(repoURL string) string {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", "ls-remote", repoURL, "HEAD")
	platform.HideWindow(cmd)
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	var out bytes.Buffer
	cmd.Stdout = &out
	if err := cmd.Run(); err != nil {
		return ""
	}
	fields := strings.Fields(out.String())
	if len(fields) == 0 {
		return ""
	}
	return fields[0]
}

// findSkillDir locates the directory under root whose SKILL.md belongs to
// name: a directory named `name`, or one whose frontmatter names it. The
// shallowest match wins, so a repo root SKILL.md does not shadow skills/<name>.
func findSkillDir(root, name string) (string, error) {
	var byFrontmatter []string
	var dirs []string
	_ = filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			// Unreadable entries are skipped: one bad subdirectory must not
			// hide a matching skill elsewhere in the repository.
			return nil //nolint:nilerr // deliberate skip
		}
		if d.IsDir() && (d.Name() == ".git" || d.Name() == "node_modules") {
			return filepath.SkipDir
		}
		if d.IsDir() {
			dirs = append(dirs, p)
			return nil
		}
		if d.Name() != "SKILL.md" {
			return nil
		}
		if filepath.Base(filepath.Dir(p)) == name {
			dirs = append(dirs, "\x00"+filepath.Dir(p)) // exact name marker
			return nil
		}
		if fm := skillFrontmatterName(p); fm == name {
			byFrontmatter = append(byFrontmatter, filepath.Dir(p))
		}
		return nil
	})
	var exact []string
	for _, d := range dirs {
		if strings.HasPrefix(d, "\x00") {
			exact = append(exact, d[1:])
		}
	}
	sort.Slice(exact, func(i, j int) bool { return len(exact[i]) < len(exact[j]) })
	if len(exact) > 0 {
		return exact[0], nil
	}
	if len(byFrontmatter) > 0 {
		sort.Slice(byFrontmatter, func(i, j int) bool { return len(byFrontmatter[i]) < len(byFrontmatter[j]) })
		return byFrontmatter[0], nil
	}
	return "", &Error{Msg: "no matching directory"}
}

// skillFrontmatterName reads `name:` from a SKILL.md's leading frontmatter.
func skillFrontmatterName(path string) string {
	data, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	lines := strings.Split(string(data), "\n")
	if len(lines) == 0 || strings.TrimSpace(lines[0]) != "---" {
		return ""
	}
	for _, line := range lines[1:] {
		t := strings.TrimSpace(line)
		if t == "---" {
			break
		}
		if rest, ok := strings.CutPrefix(t, "name:"); ok {
			return strings.Trim(strings.TrimSpace(rest), `"'`)
		}
	}
	return ""
}

// installMarketplaceSkill copies skills of a claude-marketplace plugin into
// {DataDir}/skills/market/<source>/<plugin>/<skill>.
//
// The item id is "<plugin>/<skill>" when the UI picked a single skill, or just
// "<plugin>" to install every skill the plugin carries.
func installMarketplaceSkill(src Source, req InstallRequest) (*InstallResult, error) {
	parts := splitItemID(req.ID)
	pluginName := parts[0]
	onlySkill := ""
	if len(parts) > 1 {
		onlySkill = parts[1]
	}
	p, root, err := findPlugin(src, pluginName)
	if err != nil {
		return nil, err
	}
	pluginDir, err := resolvePluginDir(src, root, p)
	if err != nil {
		return nil, err
	}
	_, sc, err := pluginSkills(src, pluginDir)
	if err != nil {
		return nil, err
	}
	if len(sc.skills) == 0 {
		return nil, newErr(ErrUnsupported, src.ID, "plugin %q contains no skills", pluginName)
	}
	if !safeSegment(pluginName) {
		return nil, newErr(ErrVerify, src.ID, "plugin name %q is unsafe", pluginName)
	}
	selected, err := selectPluginSkills(src, sc.skills, onlySkill)
	if err != nil {
		return nil, err
	}
	installRoot, err := skillInstallRoot(src.ID)
	if err != nil {
		return nil, err
	}
	replaced := false
	for _, dir := range selected {
		name := filepath.Base(dir)
		target := joinPath(installRoot, pluginName, name)
		if _, statErr := os.Stat(target); statErr == nil {
			replaced = true
		}
		if err := copyDirReplacing(dir, target); err != nil {
			return nil, newErr(ErrLocal, src.ID, "could not copy skill %q: %v", name, err)
		}
		// One row per SKILL, keyed by the skill's name: the skills page
		// matches ledger keys against installed skill names, so a plugin-keyed
		// row would never show an update badge. The item id points at the
		// single-skill detail so POST .../update re-installs only this skill.
		writeLedger(KindSkills, name, src.ID, pluginName+"/"+name, p.Version, "")
	}
	skill.RescanFilesystem()
	result := &InstallResult{OK: true, Name: pluginName, Version: p.Version, Replaced: replaced}
	if onlySkill != "" {
		result.Name = onlySkill
	}
	return result, nil
}

// selectPluginSkills filters a plugin's skill directories by name, sorting the
// result so the install order is stable.
func selectPluginSkills(src Source, dirs []string, only string) ([]string, error) {
	var out []string
	for _, dir := range dirs {
		name := filepath.Base(dir)
		if only != "" && name != only {
			continue
		}
		if !safeSegment(name) {
			return nil, newErr(ErrVerify, src.ID, "skill directory name %q is unsafe", name)
		}
		out = append(out, dir)
	}
	if len(out) == 0 {
		return nil, &Error{Kind: ErrNotFound, Source: src.ID, Msg: "skill " + only + " is not in this plugin"}
	}
	sort.Slice(out, func(i, j int) bool { return filepath.Base(out[i]) < filepath.Base(out[j]) })
	return out, nil
}

// copyDirReplacing copies a directory tree (regular files only, symlinks and
// devices skipped) to dst, replacing any previous copy atomically.
func copyDirReplacing(src, dst string) error {
	parent := filepath.Dir(dst)
	if err := os.MkdirAll(parent, 0o755); err != nil {
		return err
	}
	tmp, err := os.MkdirTemp(parent, ".tmp-copy-")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(tmp) }()
	err = filepath.WalkDir(src, func(p string, d os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		rel, relErr := filepath.Rel(src, p)
		if relErr != nil {
			return relErr
		}
		if d.IsDir() && (d.Name() == ".git" || d.Name() == "node_modules") {
			return filepath.SkipDir
		}
		target := filepath.Join(tmp, rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		if !d.Type().IsRegular() {
			return nil // symlinks and devices are not installed
		}
		return copyRegularFile(p, target)
	})
	if err != nil {
		return err
	}
	return swapIntoPlace(tmp, dst)
}

// copyRegularFile copies one file. WalkDir paths come from a directory we
// cloned and only regular files are passed in, so the read is not following a
// link out of the tree.
func copyRegularFile(p, target string) error {
	// #nosec G122 -- p comes from WalkDir over a clone; symlinks were skipped
	// by the caller and the write lands under the fresh temp root `target`.
	data, err := os.ReadFile(p)
	if err != nil {
		return err
	}
	return os.WriteFile(target, data, 0o644)
}

// swapIntoPlace moves tmp to dst, keeping the old copy until the rename
// succeeded so a failed swap never leaves dst missing.
func swapIntoPlace(tmp, dst string) error {
	backup := dst + ".old"
	_ = os.RemoveAll(backup)
	hadOld := false
	if _, statErr := os.Stat(dst); statErr == nil {
		if err := os.Rename(dst, backup); err != nil {
			return err
		}
		hadOld = true
	}
	if err := os.Rename(tmp, dst); err != nil {
		if hadOld {
			_ = os.Rename(backup, dst)
		}
		return err
	}
	_ = os.RemoveAll(backup)
	return nil
}
