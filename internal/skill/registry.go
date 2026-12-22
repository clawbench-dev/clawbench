package skill

import (
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"clawbench/internal/cfgwrite"
	"clawbench/internal/model"
)

// ScanAll rescans every configured source and rebuilds the registry.
//
// It is safe to call concurrently with InjectedFor: directory IO happens
// outside the lock and results are published in one write-locked swap.
//
// Project-scoped scans are dropped too: their directories were read under the
// previous global view, so a rescan invalidates them along with everything else.
func (r *Registry) ScanAll() {
	bySource, skipped, stamps := r.scanSources()

	r.mu.Lock()
	r.bySource = bySource
	r.skippedBySource = skipped
	r.sourceStamps = stamps
	r.projectSources = make(map[string]projectScan)
	r.projectSkipped = make(map[string][]Skipped)
	r.projectStamps = make(map[string]map[string]dirStamp)
	r.injectedProject = make(map[string][]Skill)
	r.mu.Unlock()

	// 扫描结果变了：删掉的技能要从所有智能体的技能清单里摘掉。
	//
	// 挂在扫描之后（而不是某个删除入口上）是因为技能没有单一的删除入口：
	// 删目录、删 Git 仓库、市场卸载是三条不同的路，扫描是它们唯一的共同
	// 终点。不清理的后果是「同名复活」——删掉的技能名留在清单里，以后重装
	// 一个同名的技能，旧勾选会套到新技能上。
	//
	// 存在判据 = 全局来源 ∪ 各项目技能。项目技能（<项目>/.agents/skills、
	// 项目目录、项目 Git 仓库）同样会被写进 skill_allow，只按全局来源判会把
	// 它们当垃圾清掉（每次扫描都会，等于用户的勾选莫名其妙消失）。
	//
	// 判据为 nil 时跳过这一轮：注册表还没扫过（或一个技能都没有），此时
	// 「不存在」分不清真假，清下去会把所有智能体的清单清空。
	if pruneSkills != nil {
		if exists := r.skillNameSet(); exists != nil {
			pruneSkills(exists)
		}
	}
}

// pruneSkills 由装配处（cmd/server）注册：把扫描结果里已经不存在于任何来
// 源的技能名从所有智能体的技能清单里摘掉。
//
// 回调而不是直接调 agentstore：internal/skill 是底层包（model + cfgwrite），
// 不该反向依赖存储层。与 RegisterAppAgentScope 同一个做法。
var pruneSkills func(exists func(string) bool)

// RegisterSkillPruner installs the "drop stale skill names from agent
// checklists" callback. Pass nil to disable.
func RegisterSkillPruner(fn func(exists func(string) bool)) {
	pruneSkills = fn
}

// projectPathsForPrune 由装配处注册：返回每个注册项目的路径，用来把项目
// 技能也算进「存在」集合。返回 nil 表示拿不到（没注册或查库失败）——那时
// 清理会跳过，宁可这次不清也不误删。
var projectPathsForPrune func() []string

// RegisterProjectPathsForPrune installs the project-path lookup used by the
// skill-checklist cleanup. Pass nil to disable (cleanup then skips).
func RegisterProjectPathsForPrune(fn func() []string) {
	projectPathsForPrune = fn
}

// SkillNameExists 返回「这个技能名现在还存不存在于任何来源」的判据（规范化
// 后比较），供智能体技能清单的兜底清理使用。
//
// 返回 nil 表示现在没法判断（注册表还没扫过）——调用方必须跳过这一轮清理，
// 绝不能拿空集合去清（那会把所有智能体的技能清单清空，而空清单 = 按来源默
// 认表，用户显式勾上的技能会全部失效）。
func (r *Registry) SkillNameExists() func(string) bool {
	return r.skillNameSet()
}

// skillNameSet 返回当前扫描到的全部技能名的存在判据（规范化后）。
//
// 两个必须成立的前提，否则返回 nil（调用方据此跳过清理）：
//
//  1. **注册表已经扫过**。`All()` 不调 `EnsureFresh()`，注册表还没扫过时
//     `bySource` 是空 map → 对所有名字返回 false → 把所有智能体的技能清单
//     清空（空清单 = 按来源默认表，用户显式勾上的技能全部失效）。首次
//     `ScanAll()` 是异步跑的，`GET /api/agents` 可能比它先到。
//  2. **项目技能也要算进去**。项目技能不在 `All()` 里（它在 `projectSources`
//     里，而且 `ScanAll` 刚把它清空了），但它们是可勾的候选、会被写进
//     `skill_allow`。只按全局来源判会把它们每次扫描都误删。
//
// 用 All() 而不是 CatalogFor 的候选列表：判据是「这个技能现在还在不在」，
// 不是「它能不能被这个智能体勾上」——该智能体原生的技能不在候选里但确实
// 存在（它自己会读），按候选判会把它当垃圾清掉。
func (r *Registry) skillNameSet() func(string) bool {
	all := r.All()
	if len(all) == 0 {
		// 注册表还没扫过（或者一个技能都没有）。两种情况下都不能清：
		// 分不清「确实一个都没有」和「还没扫」。
		slog.Warn("skill: registry is empty, skipping checklist cleanup this round")
		return nil
	}
	names := make(map[string]bool, len(all))
	for _, s := range all {
		names[canonicalName(s.Name)] = true
	}
	// 项目技能：按每个注册项目扫一遍，把名字并进存在集合。
	if projectPathsForPrune != nil {
		for _, p := range projectPathsForPrune() {
			scan := r.scanProject(p)
			for _, list := range [][]Skill{scan.dirSkills, scan.repoSkills, scan.userSkills} {
				for _, s := range list {
					names[canonicalName(s.Name)] = true
				}
			}
		}
	}
	return func(name string) bool {
		return names[canonicalName(name)]
	}
}

// scanSources performs the (slow) filesystem reads and returns the new
// bySource map, the per-source skip reports, and the directory stamps taken
// after the walk (used by EnsureFresh), without touching registry state.
func (r *Registry) scanSources() (map[string][]Skill, map[string][]Skipped, map[string]dirStamp) {
	next := make(map[string][]Skill)
	skipped := make(map[string][]Skipped)

	// 1. User-configured local directories. All of them share SourceUserDir
	// priority, so a name present in two of them resolves deterministically by
	// the tie-break in sourceLess (directory path), not by list order.
	for _, dir := range model.ConfigInstance.ResolveSkillsDirs() {
		recordScan(next, skipped, Source{Kind: SourceUserDir, Label: "user dir", Dir: dir})
	}

	// 2. Git repositories, each cloned to {DataDir}/skills/<slug> (global) or
	// {DataDir}/skills/projects/<project id>/<slug> (project-scoped). Only the
	// global ones are scanned here; a project's repos are scanned by
	// scanProject so another project's sessions never see them.
	for _, repo := range model.ConfigInstance.GlobalSkillRepos() {
		dir := RepoDirFor(repo)
		if dir == "" {
			continue
		}
		label := repo.Slug
		if label == "" {
			label = repo.URL
		}
		recordScan(next, skipped, Source{Kind: SourceGit, Label: label, Dir: dir})
	}

	// 3. Native skill directories, one scan per distinct directory.
	scanNativeDirs(next, skipped)

	// 3b. Skills installed from a market ({DataDir}/skills/market/<source>/...
	// assembled by internal/market). ScanDirReport recurses, so the nested
	// source/owner/repo/skill tree is found in one pass.
	if marketRoot := MarketSkillsRoot(); marketRoot != "" {
		if st, statErr := os.Stat(marketRoot); statErr == nil && st.IsDir() {
			recordScan(next, skipped, Source{Kind: SourceMarket, Label: "market", Dir: marketRoot})
		}
	}

	// 4. Skills shipped inside installed apps. The app directory is the only
	// source: uninstalling the app removes the directory and the next scan
	// drops the skills with it.
	scanAppSkillDirs(next, skipped)

	// 5. Skills managed by the self-improvement loop (global scope). They rank
	// as user dirs: the user curated them through the review flow, so they must
	// outrank a working-tree copy.
	if dir := managedScopeDir(0); dir != "" {
		recordScan(next, skipped, Source{Kind: SourceUserDir, Label: "self-improve", Dir: dir, Managed: true})
	}

	// 6. Skills that ship with ClawBench itself (factory content, extracted
	// from the binary on startup). They rank last: anything the user installed
	// or wrote themselves wins a name clash.
	if dir := ShippedSkillsDir(); dir != "" {
		if st, err := os.Stat(dir); err == nil && st.IsDir() {
			recordScan(next, skipped, Source{Kind: SourceShipped, Label: "shipped", Dir: dir})
		}
	}

	stamps := make(map[string]dirStamp)
	for _, dir := range r.sourceRoots() {
		stamps[dir] = stampDir(dir)
	}
	return next, skipped, stamps
}

// recordScan scans one source directory and records what it found. Empty
// results are not recorded: a source with no skills must not shadow a
// same-named key from an earlier pass.
func recordScan(next map[string][]Skill, skipped map[string][]Skipped, src Source) {
	skills, sk := ScanDirReport(src.Dir, src)
	if len(skills) > 0 {
		next[src.Key()] = skills
	}
	if len(sk) > 0 {
		skipped[src.Key()] = sk
	}
}

// MarketSkillsRoot is the root the market installs skills into:
// {DataDir}/skills/market. Empty when no data directory is configured.
func MarketSkillsRoot() string {
	if model.DataDir == "" {
		return ""
	}
	return filepath.Join(model.DataDir, "skills", "market")
}

// nativeDirsByAgent returns every native skill directory mapped to the agents
// that declare it. The shared directory is always present with no owners.
//
// It is the single source of "which directories count as native": both the
// scan and EnsureFresh's freshness check derive their directory list from it,
// so a directory can never be scanned but not watched (or vice versa).
func nativeDirsByAgent() map[string][]string {
	declaredBy := map[string][]string{}
	// SharedSkillsDir is added unconditionally: it is where `npx skills`
	// installs, so it must be discovered even on an install whose agents all
	// happen to be ones that do not read it (Claude, Pi).
	if sharedDir := ResolveNativeSkillsDir(SharedSkillsDir); sharedDir != "" {
		declaredBy[sharedDir] = nil
	}
	for _, agent := range model.GetAgentList() {
		if agent == nil {
			continue
		}
		spec := model.FindSpecByBackend(agent.Backend)
		if spec == nil {
			continue
		}
		for _, dir := range ResolveNativeSkillsDirs(spec.NativeSkillsDirs) {
			declaredBy[dir] = append(declaredBy[dir], agent.ID)
		}
	}
	return declaredBy
}

// sourceRoots lists every directory whose DIRECT children decide whether a
// rescan is needed: user dirs, git checkouts, and native dirs.
func (r *Registry) sourceRoots() []string {
	var dirs []string
	dirs = append(dirs, model.ConfigInstance.ResolveSkillsDirs()...)
	for _, repo := range model.ConfigInstance.GlobalSkillRepos() {
		if dir := RepoDirFor(repo); dir != "" {
			dirs = append(dirs, dir)
		}
	}
	for dir := range nativeDirsByAgent() {
		dirs = append(dirs, dir)
	}
	// The market root, like the apps root, is a stamp: installing a skill
	// adds an entry under it, which is what tells EnsureFresh to rescan.
	if marketRoot := MarketSkillsRoot(); marketRoot != "" {
		dirs = append(dirs, marketRoot)
	}
	// The apps root itself is a stamp, not a scan source: installing or
	// removing an app changes its entries, which is what tells EnsureFresh to
	// rescan. Without it a freshly installed app's skills would wait for the
	// periodic rescan (hours), and an uninstalled app's skills would linger.
	dirs = append(dirs, filepath.Join(model.DataDir, "apps"))
	// The managed tree is a scan source too (global here; per-project roots are
	// added by projectRoots). Its stamp is what makes a just-written skill show
	// up without a manual rescan.
	if root := managedSkillsRoot(); root != "" {
		dirs = append(dirs, root)
	}
	// The shipped-skills tree is replaced on upgrade (same path, new content),
	// so its stamp is what makes a new build's skills show up.
	if dir := ShippedSkillsDir(); dir != "" {
		dirs = append(dirs, dir)
	}
	sort.Strings(dirs)
	return dirs
}

// dirStamp is a cheap fingerprint of a directory's immediate contents.
//
// mtime alone is not enough: several filesystems store timestamps at one-second
// granularity, so a skill installed right after a scan could keep the same
// mtime. The entry count catches add/remove even then. Editing a SKILL.md in
// place changes neither — that still needs a manual rescan (see EnsureFresh).
type dirStamp struct {
	modTime int64
	entries int
}

// stampDir returns the current stamp for dir. A missing or unreadable
// directory yields the zero stamp, which differs from any real one — that is
// how a newly created directory is detected.
func stampDir(dir string) dirStamp {
	if dir == "" {
		return dirStamp{}
	}
	info, err := os.Stat(dir)
	if err != nil {
		return dirStamp{}
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return dirStamp{modTime: info.ModTime().UnixNano()}
	}
	return dirStamp{modTime: info.ModTime().UnixNano(), entries: len(entries)}
}

// freshCheckInterval throttles EnsureFresh. Injecting the skill table happens
// on every turn, and stat-ing a dozen directories per turn buys nothing: a
// skill installed by hand appearing two seconds later is indistinguishable to
// the user.
var freshCheckInterval = 2 * time.Second

// EnsureFresh rescans when a source root's contents changed since the last
// scan, so a skill dropped into a directory by hand shows up without the user
// clicking "rescan".
//
// It compares directory stamps, not contents: the walk is skipped unless
// something was added to or removed from a source root. Directories nested
// below a root (a category folder inside a cloned repository) are not watched —
// those change through a git pull, which already triggers a scan.
//
// Safe to call from any goroutine; the actual rescan is ScanAll.
func (r *Registry) EnsureFresh() {
	now := time.Now()
	r.mu.RLock()
	last := r.lastFreshCheck
	r.mu.RUnlock()

	if now.Sub(last) < freshCheckInterval {
		return
	}

	r.mu.Lock()
	// Re-check under the write lock: a concurrent caller may have just
	// refreshed and rescanned, and the second caller must not repeat it.
	if now.Sub(r.lastFreshCheck) < freshCheckInterval {
		r.mu.Unlock()
		return
	}
	r.lastFreshCheck = now
	stamps := r.sourceStamps
	r.mu.Unlock()

	for _, dir := range r.sourceRoots() {
		if stampDir(dir) != stamps[dir] {
			slog.Info("skill: source directory changed, rescanning", "dir", dir)
			r.ScanAll()
			return
		}
	}
}

// scanNativeDirs scans every native skill directory into next, one scan per
// distinct directory.
//
// A directory declared by several agents (the shared ".agents/skills" is read
// by six backends) is scanned ONCE: its content does not depend on who is
// asking, and scanning per agent would list its skills once per agent.
//
// own-ness is deliberately not decided here — it depends on the agent being
// served, so every native entry is stored as SourceOtherNative and InjectedFor
// re-tags the served agent's own directories.
func scanNativeDirs(next map[string][]Skill, skipped map[string][]Skipped) {
	declaredBy := nativeDirsByAgent()
	sharedDir := ResolveNativeSkillsDir(SharedSkillsDir)

	dirs := make([]string, 0, len(declaredBy))
	for dir := range declaredBy {
		dirs = append(dirs, dir)
	}
	sort.Strings(dirs) // deterministic scan order

	for _, dir := range dirs {
		agents := append([]string(nil), declaredBy[dir]...)
		sort.Strings(agents)
		label := "shared skills"
		if len(agents) > 0 {
			label = strings.Join(agents, "+") + " native"
		}
		src := Source{
			Kind:    SourceOtherNative,
			AgentID: strings.Join(agents, ","),
			Label:   label,
			Dir:     dir,
			Shared:  dir == sharedDir,
		}
		skills, sk := ScanDirReport(dir, src)
		if len(skills) > 0 {
			next[src.Key()] = skills
		}
		if len(sk) > 0 {
			skipped[src.Key()] = sk
		}
	}
}

// scanAppSkillDirs scans {DataDir}/apps/<id>/skills for every installed app.
//
// 只按目录约定找，不读应用清单：技能是不是属于这个应用，由目录位置回答，
// 不需要再和维护清单的那套逻辑耦合。卸载应用会删掉整个目录，下一次扫描
// 自然就看不到这些技能了。
func scanAppSkillDirs(next map[string][]Skill, skipped map[string][]Skipped) {
	root := filepath.Join(model.DataDir, "apps")
	entries, err := os.ReadDir(root)
	if err != nil {
		return
	}
	for _, e := range entries {
		if !e.IsDir() || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		dir := filepath.Join(root, e.Name(), "skills")
		st, statErr := os.Stat(dir)
		if statErr != nil || !st.IsDir() {
			continue
		}
		src := Source{Kind: SourceApp, Label: "app:" + e.Name(), Dir: dir, AppID: e.Name()}
		skills, sk := ScanDirReport(dir, src)
		if len(skills) > 0 {
			next[src.Key()] = skills
		}
		if len(sk) > 0 {
			skipped[src.Key()] = sk
		}
	}
}

// Invalidate drops the per-agent injection cache. Call after a config change or
// a git sync so the next InjectedFor recomputes.
//
// The project-scoped scan cache is intentionally kept: a project's
// .agents/skills directory is unaffected by a config/git change, and dropping
// it would force a filesystem walk on the next turn of every project session.
func (r *Registry) Invalidate() {
	r.mu.Lock()
	r.injectedProject = make(map[string][]Skill)
	r.mu.Unlock()
}

// projectScan is one project's cached scan result.
//
// The halves stay apart because they carry different source labels (working
// tree vs. an explicitly configured directory/repository), not because they are
// injected differently: all of them are candidates, and the per-agent whitelist
// decides whether any of them is injected.
type projectScan struct {
	dirSkills  []Skill
	repoSkills []Skill
	// userSkills are the project-scoped entries of skills.project_dirs.
	userSkills []Skill
	skipped    []Skipped
}

// projectIDFor resolves a project directory to its stable id.
//
// It is a hook rather than a direct store call so this package keeps its
// dependency surface (model only) and stays testable without a database.
// main.go wires it to store.ProjectIDByPath.
var projectIDForPathFn func(path string) (int64, bool)

// SetProjectIDResolver wires the project path → id lookup used to find the
// repositories scoped to a project. Called from main.go during startup.
func SetProjectIDResolver(fn func(path string) (int64, bool)) {
	projectIDForPathFn = fn
}

// projectIDFor returns the id for projectPath, or ok=false when the path is
// empty, unknown, or the resolver is not wired. An unknown path simply means
// "no project-scoped repos": the global view stays intact.
func projectIDFor(projectPath string) (int64, bool) {
	if projectPath == "" || projectIDForPathFn == nil {
		return 0, false
	}
	id, ok := projectIDForPathFn(projectPath)
	if !ok || id <= 0 {
		return 0, false
	}
	return id, true
}

// projectRoots lists the directories whose contents decide whether a project's
// cached scan is stale: the working-tree skill directory plus one directory
// per skill directory and per repository scoped to the project.
func projectRoots(projectPath string) []string {
	roots := []string{filepath.Join(projectPath, ".agents", "skills")}
	if id, ok := projectIDFor(projectPath); ok {
		roots = append(roots, model.ConfigInstance.ProjectSkillDirs(id)...)
		for _, repo := range model.ConfigInstance.ProjectSkillRepos(id) {
			if dir := RepoDirFor(repo); dir != "" {
				roots = append(roots, dir)
			}
		}
		if dir := managedProjectSkillsDir(projectPath); dir != "" {
			roots = append(roots, dir)
		}
	}
	sort.Strings(roots)
	return roots
}

// managedSkillsRoot is where the self-improvement loop keeps its skills:
// {DataDir}/self-improve/skills. Empty when no data directory is configured.
func managedSkillsRoot() string {
	if model.DataDir == "" {
		return ""
	}
	return filepath.Join(model.DataDir, "self-improve", "skills")
}

// managedScopeDir is one scope of the managed tree. projectID 0 = global.
//
// Global skills live in the data directory; a project's skills live inside the
// project itself (<project>/.clawbench/skills) so they travel with the project.
func managedScopeDir(projectID int64) string {
	root := managedSkillsRoot()
	if root == "" {
		return ""
	}
	if projectID == 0 {
		return filepath.Join(root, "global")
	}
	return ""
}

// managedProjectSkillsDir is the project-scoped managed tree: the project's
// own .clawbench/skills directory. Empty when projectPath is empty.
func managedProjectSkillsDir(projectPath string) string {
	if projectPath == "" {
		return ""
	}
	return filepath.Join(projectPath, ".clawbench", "skills")
}

// scanProject returns the project-scoped skills for projectPath, scanning
// <projectPath>/.agents/skills plus every directory and repository scoped to
// that project, and caching the result until one of those directories' stamps
// changes.
//
// The working-tree half follows the same convention qoder reads
// when their cwd is the project root: skills committed alongside the project,
// visible only to that project's sessions. The other halves are the
// per-project sources the settings page manages (skills.project_dirs and
// skills.repos). An empty projectPath scans nothing.
//
// The cache is validated by directory stamps rather than kept forever: a skill
// committed (or deleted) while the session is open must show up without the
// user clicking "rescan", and a repo pulled by hand must not stay hidden. A
// missing directory stamps as zero, so a directory created later is detected
// the same way.
func (r *Registry) scanProject(projectPath string) projectScan {
	if projectPath == "" {
		return projectScan{}
	}
	roots := projectRoots(projectPath)
	stamps := make(map[string]dirStamp, len(roots))
	for _, root := range roots {
		stamps[root] = stampDir(root)
	}

	r.mu.RLock()
	cached, ok := r.projectSources[projectPath]
	cachedStamps := r.projectStamps[projectPath]
	r.mu.RUnlock()
	if ok && stampsEqual(cachedStamps, stamps) {
		return cached
	}

	var out projectScan
	dir := filepath.Join(projectPath, ".agents", "skills")
	src := Source{Kind: SourceProject, Label: "project", Dir: dir}
	out.dirSkills, out.skipped = ScanDirReport(dir, src)

	if id, ok := projectIDFor(projectPath); ok {
		// User-configured directories scoped to this project. They keep
		// SourceUserDir priority: the user configured them themselves, exactly
		// like a global entry, so they must not sink to working-tree rank.
		for _, userDir := range model.ConfigInstance.ProjectSkillDirs(id) {
			usrc := Source{Kind: SourceUserDir, Label: "user dir", Dir: userDir}
			skills, sk := ScanDirReport(userDir, usrc)
			out.userSkills = append(out.userSkills, skills...)
			out.skipped = append(out.skipped, sk...)
		}
		// The self-improvement loop's project-scoped skills (inside the project's
		// own .clawbench/skills). Same rank as a user dir; they go through the
		// same checklist as every other skill.
		if managedDir := managedProjectSkillsDir(projectPath); managedDir != "" {
			msrc := Source{Kind: SourceUserDir, Label: "self-improve", Dir: managedDir, Managed: true}
			skills, sk := ScanDirReport(managedDir, msrc)
			out.userSkills = append(out.userSkills, skills...)
			out.skipped = append(out.skipped, sk...)
		}
		for _, repo := range model.ConfigInstance.ProjectSkillRepos(id) {
			repoDir := RepoDirFor(repo)
			if repoDir == "" {
				continue
			}
			label := repo.Slug
			if label == "" {
				label = repo.URL
			}
			rsrc := Source{Kind: SourceGit, Label: label, Dir: repoDir}
			skills, sk := ScanDirReport(repoDir, rsrc)
			out.repoSkills = append(out.repoSkills, skills...)
			out.skipped = append(out.skipped, sk...)
		}
	}

	suffix := "\x00" + projectPath
	r.mu.Lock()
	r.projectSources[projectPath] = out
	r.projectStamps[projectPath] = stamps
	if len(out.skipped) > 0 {
		r.projectSkipped[projectPath] = out.skipped
	} else {
		delete(r.projectSkipped, projectPath)
	}
	// The project's injected table is now stale for EVERY agent: drop those
	// cache entries so a skill added or removed mid-session is not masked by a
	// table built a moment earlier.
	for key := range r.injectedProject {
		if strings.HasSuffix(key, suffix) {
			delete(r.injectedProject, key)
		}
	}
	r.mu.Unlock()
	return out
}

// stampsEqual reports whether two directory-stamp sets are identical. Used to
// validate a cached project scan across several source roots.
func stampsEqual(a, b map[string]dirStamp) bool {
	if len(a) != len(b) {
		return false
	}
	for dir, stamp := range b {
		if a[dir] != stamp {
			return false
		}
	}
	return true
}

// InjectedFor returns the deduplicated list of skills to inject into the given
// agent's system prompt, without any project scope. Callers that know the
// session's project should use InjectedForProject instead.
//
// Dedup rule (by canonical name, priority = SourceKind order):
//   - own native > user dir > project > git > other agent's native
//   - when several entries share a name, the highest-priority one wins
//   - the agent's OWN native skills are never injected (the agent already has
//     them); they still shadow same-named entries from lower-priority sources
//   - a skill is injected when the agent's checklist has it on (SkillPicked,
//     which reads the agent's two explicit lists and falls back to the source
//     default table);
//     this applies to EVERY source, project-scoped entries included
//
// Returns nil when nothing applies.
func (r *Registry) InjectedFor(agentID string) []Skill {
	return r.InjectedForProject(agentID, "")
}

// InjectedForProject is InjectedFor with project scope: the session's project
// root contributes its <projectPath>/.agents/skills entries at SourceProject
// priority (below the agent's own native dirs and the user's configured dirs),
// and the repositories scoped to that project contribute at SourceGit
// priority.
//
// Project entries — the working tree, project repos and project user dirs — are
// candidates like global skills; whether each is injected follows the same
// checklist rule (SkillPicked). The listing and "#name" resolution are
// unaffected.
//
// A project skill is injected even for a backend that loads the directory
// itself: unlike the shared ~/.agents/skills (whose ownership is declared per
// backend via NativeSkillsDirs), the project directory is not a declared native
// dir, so dedupe never treats it as own.
//
// An empty projectPath is exactly InjectedFor.
func (r *Registry) InjectedForProject(agentID, projectPath string) []Skill {
	agent := model.GetAgent(agentID)
	if agent == nil {
		return nil
	}
	// A skill installed by hand since the last scan must be visible on the next
	// turn, not after someone clicks "rescan".
	r.EnsureFresh()
	spec := model.FindSpecByBackend(agent.Backend)
	var ownDirs []string
	var autoLoads bool
	if spec != nil {
		ownDirs = ResolveNativeSkillsDirs(spec.NativeSkillsDirs)
		autoLoads = spec.AutoLoadsNativeSkills
	}

	// Scan the project directories before reading the injection cache: the scan
	// is stamp-validated (steady state: a stat + readdir per root) and is what
	// drops this project's cached tables when a skill appears or disappears
	// mid-session. Project-scoped repos and user directories are explicit user
	// configuration, like a global entry, so they are always scanned.
	project := r.scanProject(projectPath)

	cacheKey := agentID + "\x00" + projectPath
	r.mu.RLock()
	if cached, ok := r.injectedProject[cacheKey]; ok {
		r.mu.RUnlock()
		return cached
	}
	r.mu.RUnlock()

	// Every source is a candidate: global directories, the project's working
	// tree, and the project-scoped repos/dirs. The agent's own dot-directory is
	// never injected (it already has those skills); the cross-tool shared
	// directory is injected unless the backend loads it itself — that is what
	// AutoLoadsNativeSkills decides (see dedupe).
	//
	// The per-agent checklist then applies to EVERYTHING, project sources
	// included. There is no global "inject project skills" switch: a project
	// skill is injected only when the checklist has it on, which keeps the
	// whole automatic table under one per-agent decision. The listing and
	// "#name" resolution are unaffected (see AllForProject and
	// ResolveForProject).
	candidates := r.candidatesFor(ownDirs)
	candidates = append(candidates, project.userSkills...)
	candidates = append(candidates, project.repoSkills...)
	candidates = append(candidates, project.dirSkills...)
	// Dedupe ONCE, after every source is in the list: deduping the global set
	// first would drop an own-native winner and let a same-named project copy
	// sneak back in.
	injected := filterByAllow(dedupeForAgent(candidates, ownDirs, autoLoads, agent), agent.SkillAllowSet(), agent)

	r.mu.Lock()
	r.injectedProject[cacheKey] = injected
	r.mu.Unlock()

	return injected
}

// filterByAllow keeps only the skills this agent's checklist has on.
//
// 勾没勾只有一条规则（SkillPicked）：显式勾上 → 勾；显式取消 → 不勾；两边都没
// 写 → 按默认表。应用带来的技能不再「强制生效」：它们默认勾上（应用自带 = 你
// 主动加的），用户取消就真的不注入。
func filterByAllow(skills []Skill, allow map[string]bool, agent *model.Agent) []Skill {
	out := make([]Skill, 0, len(skills))
	for _, s := range skills {
		if !skillVisibleToAgent(s, agent) {
			continue
		}
		if !skillPicked(s, allow, agent) {
			continue
		}
		out = append(out, s)
	}
	return out
}

// skillVisibleToAgent 是应用归属规则（与设置页列表、MCP 的 AppScoped 同一套）：
//   - 应用自带的技能只属于它自己的智能体；别的智能体看不到、拿不到；
//   - 声明了 agents 的应用，它的技能不给普通智能体（老应用没声明 agents，
//     照旧对所有智能体可用）。
func skillVisibleToAgent(s Skill, agent *model.Agent) bool {
	if s.Source.Kind != SourceApp {
		return true
	}
	if agent != nil && agent.SourceApp != "" {
		return s.Source.AppID == agent.SourceApp
	}
	return !AppAgentScoped(s.Source.AppID)
}

// SkillPicked reports whether this agent's checklist has the skill on.
//
// 规则（与 docs/plans/2026-12-17-agent-capability-checklist-design.md 的默认表
// 一致）：
//  1. 显式勾上（SkillAllow 里有它）→ 勾；
//  2. 显式取消（SkillUnpicked 里有它）→ 不勾；
//  3. 两边都没写 → 按来源：
//     · ClawBench 自带（自我提升托管、出厂自带）、应用自带、你主动加的
//     （用户目录 / Git 仓库 / 市场安装）→ 勾；
//     · 扫描发现的（别的智能体目录、项目工作树）→ 不勾。
//
// 这是技能勾选状态的唯一判据：注入（filterByAllow）与设置页的勾选框都调它，
// 两处不可能说法不一致。
func SkillPicked(s Skill, agent *model.Agent) bool {
	if agent == nil {
		return skillDefaultPicked(s)
	}
	key := canonicalName(s.Name)
	if agent.SkillAllowSet()[key] {
		return true
	}
	if agent.SkillUnpickedSet()[key] {
		return false
	}
	return skillDefaultPicked(s)
}

// skillPicked is the injection-side call: it already holds the ticked set, so
// it avoids rebuilding it per skill.
func skillPicked(s Skill, allow map[string]bool, agent *model.Agent) bool {
	if allow[canonicalName(s.Name)] {
		return true
	}
	if agent != nil && agent.SkillUnpickedSet()[canonicalName(s.Name)] {
		return false
	}
	return skillDefaultPicked(s)
}

// skillDefaultPicked is the "两边都没写" branch of the rule: the sources that
// count as "主动加的" are on, scanned ones are off.
func skillDefaultPicked(s Skill) bool {
	switch {
	case s.Source.Managed:
		// 自我提升托管的技能：用户走审批流程留下的长期规则，默认勾上。
		return true
	case s.Source.Kind == SourceShipped:
		// 出厂自带（ClawBench 自己带的内容）。
		return true
	case s.Source.Kind == SourceApp:
		// 应用自带：装应用就是「主动加」。
		return true
	case s.Source.Kind == SourceUserDir, s.Source.Kind == SourceGit, s.Source.Kind == SourceMarket:
		// 你主动加的：自己的目录、Git 仓库、市场安装。
		return true
	default:
		// 扫描发现：别的智能体目录、项目工作树。
		return false
	}
}

// appAgentScopeFn reports whether an installed app declares its own agents.
// Wired by handler.SetAppHost; false means "legacy app, its skills are global".
var appAgentScopeFn = func(appID string) bool { return false }

// RegisterAppAgentScope installs the "does this app declare agents?" lookup.
// Pass nil to restore the legacy behavior (every app skill is global).
func RegisterAppAgentScope(fn func(appID string) bool) {
	if fn == nil {
		appAgentScopeFn = func(string) bool { return false }
		return
	}
	appAgentScopeFn = fn
}

// AppAgentScoped reports whether appID declares its own agents. The handler
// also uses it to decide which app skills to show on an agent's settings page.
func AppAgentScoped(appID string) bool {
	if appID == "" {
		return false
	}
	return appAgentScopeFn(appID)
}

// candidatesFor collects every skill entry visible to an agent, re-tagging the
// agent's own native directories as SourceOwnNative (the scan stored them as
// SourceOtherNative, since a directory's kind depends on who is asking).
//
// A skill whose path lives under one of the agent's own directories counts as
// own. Containment (not equality) is used because a declared directory is a
// tree: a skill may sit several levels below it, or the declared path may be
// the skill itself (single-skill repository layout).
func (r *Registry) candidatesFor(ownDirs []string) []Skill {
	r.mu.RLock()
	defer r.mu.RUnlock()

	var out []Skill
	for _, skills := range r.bySource {
		for _, s := range skills {
			if isUnderAny(s.Path, ownDirs) {
				s.Source.Kind = SourceOwnNative
			}
			out = append(out, s)
		}
	}
	return out
}

// isUnderAny reports whether path is inside (or equal to) one of dirs.
func isUnderAny(path string, dirs []string) bool {
	for _, dir := range dirs {
		if path == dir {
			return true
		}
		if rel, err := filepath.Rel(dir, path); err == nil &&
			rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return true
		}
	}
	return false
}

// dedupeWinners groups candidates by canonical name and keeps the
// highest-priority entry per name, sorted by name then path.
func dedupeWinners(candidates []Skill) []Skill {
	return dedupeWinnersForAgent(candidates, nil)
}

// dedupeWinnersForAgent is dedupeWinners with one extra rule for an app-provided
// agent: a skill shipped by THAT agent's own app outranks every other source
// with the same name (including the user's own copy). The user's rule for app
// agents is "only the app's built-in skills by default; on a name clash the
// app's copy wins". Normal agents keep the global order (user > project > app).
func dedupeWinnersForAgent(candidates []Skill, agent *model.Agent) []Skill {
	appID := ""
	if agent != nil {
		appID = agent.SourceApp
	}
	best := make(map[string]Skill, len(candidates))
	for _, s := range candidates {
		key := canonicalName(s.Name)
		if key == "" {
			continue
		}
		cur, exists := best[key]
		if !exists || (appID != "" && appSkillLess(s, cur, appID)) || (appID == "" && sourceLess(s.Source, cur.Source)) {
			best[key] = s
		}
	}

	out := make([]Skill, 0, len(best))
	for _, s := range best {
		out = append(out, s)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Name != out[j].Name {
			return out[i].Name < out[j].Name
		}
		return out[i].Path < out[j].Path
	})
	return out
}

// appSkillLess reports whether a should replace b for an app agent. The own
// app's skill always wins; among the rest the normal source order applies.
func appSkillLess(a, b Skill, appID string) bool {
	aOwn := a.Source.Kind == SourceApp && a.Source.AppID == appID
	bOwn := b.Source.Kind == SourceApp && b.Source.AppID == appID
	if aOwn != bOwn {
		return aOwn
	}
	return sourceLess(a.Source, b.Source)
}

// dedupeForAgent is dedupeWinners plus the injection rule.
//
// The agent's OWN dot-directory is never injected: the agent already has those
// skills, and re-injecting would duplicate the table it built itself.
//
// A skill from the cross-tool SHARED directory is treated differently: it is
// not "built in" to the agent, so it stays injectable unless the backend loads
// that directory itself (AutoLoadsNativeSkills). That flag is what keeps a
// backend that really does read .agents/skills from receiving a second copy,
// while a backend that does not read it can still get the skill by whitelist.
//
// It also carries the app-agent name-collision rule. The own-native exclusion
// is unchanged: it is about the backend loading its own directory, not about
// app ownership.
func dedupeForAgent(candidates []Skill, ownDirs []string, autoLoads bool, agent *model.Agent) []Skill {
	winners := dedupeWinnersForAgent(candidates, agent)
	out := make([]Skill, 0, len(winners))
	for _, s := range winners {
		if s.Source.Kind == SourceOwnNative && isUnderAny(s.Path, ownDirs) {
			if !s.Source.Shared {
				// The agent's own dot-directory: built in, never injected.
				continue
			}
			if autoLoads {
				// Shared directory, loaded by the agent itself.
				continue
			}
		}
		out = append(out, s)
	}
	return out
}

// sourceLess orders two sources by dedup priority so the winner never flips
// between scans.
//
// Within a kind the tie-break is the directory path, NOT AgentID: native
// sources are keyed by directory (several agents share one), and user
// directories carry no agent at all. Ordering by path keeps the result
// independent of the order agents or directories happen to be listed in.
func sourceLess(a, b Source) bool {
	if a.Kind != b.Kind {
		return a.Kind < b.Kind
	}
	return a.Dir < b.Dir
}

// OwnNative returns the skills found under an agent's own native directories,
// regardless of whether the backend auto-loads them. Used to register the
// agent's skills as slash commands.
func (r *Registry) OwnNative(agentID string) []Skill {
	agent := model.GetAgent(agentID)
	if agent == nil {
		return nil
	}
	spec := model.FindSpecByBackend(agent.Backend)
	if spec == nil {
		return nil
	}
	ownDirs := ResolveNativeSkillsDirs(spec.NativeSkillsDirs)
	if len(ownDirs) == 0 {
		return nil
	}

	r.mu.RLock()
	defer r.mu.RUnlock()
	var out []Skill
	for _, skills := range r.bySource {
		for _, s := range skills {
			if isUnderAny(s.Path, ownDirs) {
				out = append(out, s)
			}
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Name != out[j].Name {
			return out[i].Name < out[j].Name
		}
		return out[i].Path < out[j].Path
	})
	return out
}

// Catalog is the per-agent skill view rendered by the agent settings panel.
//
// Builtin lists the agent's own skills (its native directory, excluding the
// cross-tool shared directory). They are shown read-only: ClawBench never
// injects them, because the agent already has them.
//
// Others lists every other global source. A row is "locked" when it belongs to
// one of the agent's native directories but is not its own dot-directory (the
// shared .agents/skills that several backends load themselves) — the checkbox
// would have no effect there.
type Catalog struct {
	Builtin []Skill
	Others  []Skill
	// AutoLoads reports whether the backend loads its native directories
	// itself. A shared-directory row in Others is "locked" (the checkbox has no
	// effect) exactly when this is true; the agent's own dot-directory rows are
	// in Builtin and are locked regardless.
	AutoLoads bool
}

// CatalogFor returns the deduplicated skill set visible to agentID, split into
// built-in and other sources.
//
// projectPath adds the current project's sources (working tree, project repos
// and project user dirs), so the settings page can show and tick them. An empty
// path is the global-only view; the agent page passes the project cookie.
func (r *Registry) CatalogFor(agentID, projectPath string) Catalog {
	agent := model.GetAgent(agentID)
	if agent == nil {
		return Catalog{}
	}
	r.EnsureFresh()
	spec := model.FindSpecByBackend(agent.Backend)
	var ownDirs []string
	if spec != nil {
		ownDirs = ResolveNativeSkillsDirs(spec.NativeSkillsDirs)
	}
	project := r.scanProject(projectPath)

	candidates := r.candidatesFor(ownDirs)
	candidates = append(candidates, project.userSkills...)
	candidates = append(candidates, project.repoSkills...)
	candidates = append(candidates, project.dirSkills...)

	out := Catalog{AutoLoads: spec != nil && spec.AutoLoadsNativeSkills}
	// Built-in skills are shown unconditionally: the agent loads them itself and
	// the user cannot remove them. Dedupe them only among themselves so an app
	// skill with the same name cannot hide the built-in row — otherwise the
	// page looks like the agent has only the app's skills.
	var builtins, rest []Skill
	builtinNames := make(map[string]bool)
	for _, s := range candidates {
		if s.Source.Kind == SourceOwnNative && !s.Source.Shared {
			builtins = append(builtins, s)
			builtinNames[canonicalName(s.Name)] = true
			continue
		}
		rest = append(rest, s)
	}
	out.Builtin = append(out.Builtin, dedupeWinners(builtins)...)
	for _, s := range dedupeWinnersForAgent(rest, agent) {
		// A same-named non-builtin row is shown only when it is the app agent's
		// own skill (that is the copy actually injected). Otherwise the built-in
		// wins injection and the extra row would claim a switch that does
		// nothing.
		if builtinNames[canonicalName(s.Name)] {
			ownApp := s.Source.Kind == SourceApp && s.Source.AppID == agent.SourceApp
			if !ownApp {
				continue
			}
		}
		out.Others = append(out.Others, s)
	}
	return out
}

// All returns every discovered skill across all sources, sorted for display.
//
// Native entries are reported as SourceOtherNative, because "own" is relative
// to an agent and this view has no agent in scope; callers that need the
// per-agent view use InjectedFor.
func (r *Registry) All() []Skill {
	r.mu.RLock()
	defer r.mu.RUnlock()

	var out []Skill
	for _, skills := range r.bySource {
		out = append(out, skills...)
	}
	sortSkills(out)
	return out
}

// AllForProject returns every discovered skill across all sources plus the
// project-scoped skills for projectPath, sorted for display.
//
// This is the view GET /api/skills renders: the caller passes the requesting
// project (from the cookie), so a project's own .agents/skills appear in the
// list while another project's never do.
//
// Project entries whose path is already listed globally are dropped: when the
// project root is $HOME, <project>/.agents/skills IS the shared ~/.agents/skills
// that scanNativeDirs already scans, and the same SKILL.md would otherwise be
// listed twice (the UI keys rows by path, so duplicates break its :key). The
// global entry wins; the dedup only affects this listing, not injection
// (dedupe collapses same-named entries by source priority).
func (r *Registry) AllForProject(projectPath string) []Skill {
	r.EnsureFresh()
	out := r.All()
	if projectPath != "" {
		seen := make(map[string]bool, len(out))
		for _, s := range out {
			seen[s.Path] = true
		}
		project := r.scanProject(projectPath)
		// userSkills, dirSkills and repoSkills are appended separately:
		// append() onto one cached slice would write into the registry's own
		// backing array.
		for _, list := range [][]Skill{project.userSkills, project.dirSkills, project.repoSkills} {
			for _, s := range list {
				if !seen[s.Path] {
					seen[s.Path] = true
					out = append(out, s)
				}
			}
		}
	}
	sortSkills(out)
	return out
}

// AllSkipped returns the directories that look like skills but could not be
// loaded, across every global source plus the project directory.
//
// The listing API renders these so "I installed it and it is not in the list"
// has an answer. Paths are deduplicated because two sources may overlap (a
// project root that is also $HOME), and sorted for deterministic output.
func (r *Registry) AllSkipped(projectPath string) []Skipped {
	r.EnsureFresh()
	if projectPath != "" {
		r.scanProject(projectPath) // populate projectSkipped
	}

	r.mu.RLock()
	defer r.mu.RUnlock()

	seen := make(map[string]bool)
	var out []Skipped
	appendAll := func(list []Skipped) {
		for _, s := range list {
			if s.Path == "" || seen[s.Path] {
				continue
			}
			seen[s.Path] = true
			out = append(out, s)
		}
	}
	for _, list := range r.skippedBySource {
		appendAll(list)
	}
	// Only the requested project's report: projectSkipped holds an entry per
	// scanned project, and another project's paths must not leak into this view.
	if projectPath != "" {
		appendAll(r.projectSkipped[projectPath])
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out
}

// EffectivePathsFrom returns canonical name → winning SKILL.md path for a
// listing, using the same source priority as dedupe/ResolveForProject.
//
// The settings page uses it to mark shadowed rows: two skills with the same
// name are both listed, but only one of them is what "#name" resolves to. It
// takes an already-fetched listing so the caller does not pay for a second
// scan.
func EffectivePathsFrom(skills []Skill) map[string]string {
	best := make(map[string]Skill, len(skills))
	for _, s := range skills {
		key := canonicalName(s.Name)
		if key == "" {
			continue
		}
		if cur, ok := best[key]; !ok || sourceLess(s.Source, cur.Source) {
			best[key] = s
		}
	}
	out := make(map[string]string, len(best))
	for key, s := range best {
		out[key] = s.Path
	}
	return out
}

// ResolveForProject returns the highest-priority skill whose canonical name
// matches, from the project-scoped view (every global source plus
// <projectPath>/.agents/skills).
//
// This backs the user's explicit "#name" reference in the chat input. It is
// deliberately NOT gated by the per-agent whitelist: that list controls
// AUTOMATIC injection (InjectedForProject), whereas an explicit reference is a
// direct user instruction and must keep working regardless of configuration.
// Both callers rely on this asymmetry, so do not add the gate here.
//
// Name comparison uses canonicalName (lowercased, leading "/" stripped), the
// same identity dedupe() uses. The winner is chosen with sourceLess, so the
// resolved skill is the same entry the listing view (GET /api/skills) shows for
// that name. Note that view reports every native directory as "other" — own-ness
// is relative to an agent, and this view has no agent in scope — so a project
// skill outranks a native-directory skill of the same name, and a user-dir
// skill outranks a project one.
// Returns false for an empty name or no match.
func (r *Registry) ResolveForProject(name, projectPath string) (Skill, bool) {
	key := canonicalName(name)
	if key == "" {
		return Skill{}, false
	}
	var best Skill
	found := false
	for _, s := range r.AllForProject(projectPath) {
		if canonicalName(s.Name) != key {
			continue
		}
		if !found || sourceLess(s.Source, best.Source) {
			best = s
			found = true
		}
	}
	return best, found
}

// sortSkills orders skills by name then path for deterministic output.
func sortSkills(skills []Skill) {
	sort.Slice(skills, func(i, j int) bool {
		if skills[i].Name != skills[j].Name {
			return skills[i].Name < skills[j].Name
		}
		return skills[i].Path < skills[j].Path
	})
}

// RepoDir returns the global checkout directory for a repo slug:
// {DataDir}/skills/<slug>. Returns "" when DataDir or slug is unset, or when
// the slug is not a single safe path segment.
//
// A slug is always derived by model.SkillSlug (which strips separators), but a
// hand-edited config.yaml can carry anything, so the shape is re-checked here:
// the checkout path must stay a direct child of the skills root.
func RepoDir(slug string) string {
	return RepoDirFor(model.SkillRepo{Slug: slug})
}

// RepoDirFor returns the checkout directory for a repo, honoring its scope:
// {DataDir}/skills/<slug> for a global repo, and
// {DataDir}/skills/projects/<project id>/<slug> for a project-scoped one.
//
// The two roots are separate so the same URL can be configured globally and
// for one project without the two checkouts fighting over one directory.
// Returns "" when DataDir or the slug is unusable, or when the slug is not a
// single safe path segment.
func RepoDirFor(repo model.SkillRepo) string {
	if model.DataDir == "" || repo.Slug == "" {
		return ""
	}
	if repo.Slug == "." || repo.Slug == ".." || strings.ContainsAny(repo.Slug, `/\`) {
		slog.Warn("skill: rejecting repo slug that is not a single path segment", "slug", repo.Slug)
		return ""
	}
	if repo.ProjectID > 0 {
		return filepath.Join(model.DataDir, "skills", "projects",
			strconv.FormatInt(repo.ProjectID, 10), repo.Slug)
	}
	return filepath.Join(model.DataDir, "skills", repo.Slug)
}

// ForgetProjectSkills removes every skill source scoped to projectID (git
// repositories and user directories) and deletes its repo checkouts. Called
// after a project is deleted.
//
// The entries live in config.yaml, not in a table, so they survive the row
// deletions. They must go with the project: the settings page only lists the
// CURRENT project's sources, so a leftover entry could never be removed through
// the UI, and the background sync — whose full pass does not check whether a
// project still exists — would keep cloning/pulling it forever.
//
// Best-effort at the call site (the project rows are already gone); the error
// is returned so the caller can log it.
func ForgetProjectSkills(projectID int64) error {
	if projectID <= 0 {
		return nil
	}

	cfgwrite.Mu.Lock()
	repos := model.ConfigInstance.Skills.Repos
	kept := make([]model.SkillRepo, 0, len(repos))
	for _, r := range repos {
		if r.ProjectID != projectID {
			kept = append(kept, r)
		}
	}
	dirs := model.ConfigInstance.Skills.ProjectDirs
	keptDirs := make([]model.SkillDir, 0, len(dirs))
	for _, d := range dirs {
		if d.ProjectID != projectID {
			keptDirs = append(keptDirs, d)
		}
	}
	if len(kept) == len(repos) && len(keptDirs) == len(dirs) {
		cfgwrite.Mu.Unlock()
		return nil
	}
	snapshot := model.ConfigInstance
	model.ConfigInstance.Skills.Repos = kept
	model.ConfigInstance.Skills.ProjectDirs = keptDirs
	// A typed slice is fine here: cfgwrite assigns it to the raw YAML map and
	// yaml.Marshal encodes it with the struct tags, project_id included.
	err := cfgwrite.Patch(map[string]any{
		"skills": map[string]any{"repos": kept, "project_dirs": keptDirs},
	})
	if err != nil {
		model.ConfigInstance = snapshot
	}
	cfgwrite.Mu.Unlock()
	if err != nil {
		return fmt.Errorf("skill: forget project repos: %w", err)
	}

	// Every checkout this project had lives under one id-keyed directory. The
	// projectID > 0 guard above is what keeps this from resolving to the shared
	// skills root.
	if model.DataDir != "" {
		dir := filepath.Join(model.DataDir, "skills", "projects", strconv.FormatInt(projectID, 10))
		if rmErr := os.RemoveAll(dir); rmErr != nil {
			slog.Warn("skill: remove project checkouts failed", "project_id", projectID, "error", rmErr)
		}
	}
	// Drop the cached scans so the project's skills disappear from every view
	// without waiting for the next sync.
	Global().ScanAll()
	return nil
}

// ResetForTest clears the global registry. For testing only.
func ResetForTest() {
	r := Global()
	r.mu.Lock()
	defer r.mu.Unlock()
	r.bySource = make(map[string][]Skill)
	r.skippedBySource = make(map[string][]Skipped)
	r.sourceStamps = make(map[string]dirStamp)
	r.lastFreshCheck = time.Time{}
	r.projectSources = make(map[string]projectScan)
	r.projectSkipped = make(map[string][]Skipped)
	r.projectStamps = make(map[string]map[string]dirStamp)
	r.injectedProject = make(map[string][]Skill)
}
