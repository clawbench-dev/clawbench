//nolint:goconst // JSON response field names are domain strings, not config constants
package handler

import (
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"clawbench/internal/agentcore/tools"
	"clawbench/internal/market"
	"clawbench/internal/middleware"
	"clawbench/internal/model"
	"clawbench/internal/platform"
	"clawbench/internal/selfimprove"
	"clawbench/internal/service"
	"clawbench/internal/skill"
)

// skills.go exposes the cross-agent skill discovery state and a manual sync
// trigger. The settings live in /api/config (skills.*); these endpoints report
// what was actually discovered and let the user force a git pull.

// jsonURL / jsonLastError are response keys spelled the same way here and in
// the sync-state writer below, so they are named once.
const (
	jsonURL       = "url"
	jsonLastError = "last_error"
)

// skillsListResponse is the payload of GET /api/skills.
type skillsListResponse struct {
	Dirs []string `json:"dirs"`
	// Automatic injection is configured per agent (Agent.SkillAllow /
	// SkillUnpicked), including project skills; there is no global switch.
	RefreshHours int    `json:"refresh_hours"`
	LastError    string `json:"last_error"`
	LastSyncAt   int64  `json:"last_sync_at"`
	// Repos are the GLOBAL git sources (visible to every project).
	Repos []configSkillRepo `json:"repos"`
	// ProjectRepos are the git sources scoped to the requesting project. They
	// are reported separately because they only exist inside a project: the
	// settings page shows them under their own heading, and a client without a
	// project cookie never receives them.
	ProjectRepos []configSkillRepo `json:"project_repos"`
	// ProjectDirs are the user skill directories scoped to the requesting
	// project (skills.project_dirs). Empty without a project cookie. Written
	// through PUT /api/skills/project-dirs, like ProjectRepos.
	ProjectDirs []string `json:"project_dirs,omitempty"`
	// ProjectID / ProjectPath name the project the listing is scoped to.
	// ProjectID is 0 when no project is selected or the path is not registered
	// yet, which is what tells the UI to hide the per-project repo section.
	ProjectID   int64           `json:"project_id,omitempty"`
	ProjectPath string          `json:"project_path,omitempty"`
	Skills      []skillInfoJSON `json:"skills"`
	// Skipped lists directories that contain a SKILL.md but could not be
	// loaded, so "I installed it and it is not in the list" has an answer.
	Skipped []skippedSkillJSON `json:"skipped"`
}

// skippedSkillJSON is one skill-shaped directory that failed to load.
type skippedSkillJSON struct {
	// Path is the SKILL.md path, matching Skill.Path.
	Path string `json:"path"`
	// Reason is a stable code (missing_description, invalid_frontmatter,
	// missing_name, unreadable). The UI localizes it; the wire format does not
	// depend on the server's language.
	Reason string `json:"reason"`
}

// skillInfoJSON is one discovered skill. Source describes where it came from.
type skillInfoJSON struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Path        string `json:"path"`
	SourceKind  string `json:"source_kind"`
	SourceLabel string `json:"source_label"`
	// Shared marks the cross-tool shared directory (.agents/skills). The UI
	// labels these "generic" instead of naming an agent, because the directory
	// is shared and its skills are not owned by any single backend.
	Shared bool `json:"shared,omitempty"`
	// AgentID names the agent a skill belongs to, for a genuinely other agent's
	// own directory. It is deliberately EMPTY for the shared directory: those
	// skills belong to no single agent, and emitting the list of every backend
	// that happens to read the directory invited the UI to render exactly that
	// roster (the bug that made shared skills show as "Agent codex,qoder,…").
	AgentID string `json:"agent_id,omitempty"`
	// Backends are the AI backend IDs whose native directory this skill lives
	// in (e.g. "claude", "codex"). The UI renders one icon+name chip per
	// backend so the user sees the recognizable tool rather than the internal
	// agent id. Empty for sources that are not an agent's native directory
	// (user dir, git repo, shared dir) — those keep their own label.
	Backends []string `json:"backends,omitempty"`
	// NameMismatch is true when the frontmatter name disagrees with the skill's
	// directory name. The Agent Skills spec requires them to match, and an agent
	// resolves a skill by directory — so such a skill is injected (the table
	// carries an explicit path) but is NOT offered as a slash command. The UI
	// flags it so the user can fix the skill.
	NameMismatch bool `json:"name_mismatch,omitempty"`
	// ShadowedBy is the SKILL.md path of the same-named skill that actually
	// wins (empty when this row is the winner). The listing shows every copy —
	// a user needs to see what is installed — but only one of them is what
	// "#name" resolves to, and without this field the two rows are
	// indistinguishable.
	ShadowedBy string `json:"shadowed_by,omitempty"`
	// Deletable says whether this copy can be removed from the settings page:
	// true for market installs, user directories and agent-native directories,
	// false for git checkouts, the project working tree, app and built-in
	// skills, and the self-improvement loop's managed skills.
	Deletable bool `json:"deletable,omitempty"`
}

// agentIDFor returns the agent id to report for a source.
//
// A shared (.agents/skills) source names no agent: the directory is read by
// several backends, so reporting "codex,qoder,dsh,…" describes who declares
// the path rather than who owns the skill. The UI labels those "generic" and
// must not receive a roster it could render by mistake.
func agentIDFor(src skill.Source) string {
	if src.Shared {
		return ""
	}
	return src.AgentID
}

// backendsFor returns the distinct AI backend IDs whose native directory this
// skill lives in, so the UI can render a recognizable backend icon+name.
//
// Source.AgentID carries AGENT ids (a custom agent's id may differ from its
// backend), so each is resolved through the live agent set. The shared
// directory is deliberately excluded, matching agentIDFor: its roster describes
// who reads the directory, not who owns the skill.
func backendsFor(src skill.Source) []string {
	if src.Shared || src.AgentID == "" {
		return nil
	}
	seen := make(map[string]bool)
	var out []string
	for _, id := range strings.Split(src.AgentID, ",") {
		id = strings.TrimSpace(id)
		if id == "" {
			continue
		}
		backend := id
		if a := model.GetAgent(id); a != nil && a.Backend != "" {
			backend = a.Backend
		}
		if !seen[backend] {
			seen[backend] = true
			out = append(out, backend)
		}
	}
	sort.Strings(out)
	return out
}

// skillSourceLabel renders a skill's origin for the UI.
//
// The scanner labels app skills "app:<id>" because internal/skill cannot see
// app manifests. The settings page has to name the app the user actually
// installed ("待办", not "app:todo-app"), so resolve the display name here and
// fall back to the id when the app is broken or app hosting is off.
func skillSourceLabel(s skill.Skill) string {
	if s.Source.Kind != skill.SourceApp {
		return s.Source.Label
	}
	id := strings.TrimPrefix(s.Source.Label, "app:")
	if id == "" {
		return s.Source.Label
	}
	if appHost != nil {
		for _, m := range appHost.Registry.List() {
			if m.ID == id {
				return m.Name
			}
		}
	}
	return id
}

// ServeSkills handles GET /api/skills.
func ServeSkills(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodGet) {
		return
	}

	configMutex.RLock()
	cfg := model.ConfigInstance
	configMutex.RUnlock()

	// Scope the listing to the requesting project: its <projectPath>/.agents/skills
	// entries are included, and no other project's are. The cookie is optional —
	// without one this is the global view (the endpoint is authenticated, but a
	// client may not have selected a project yet).
	projectPath := middleware.GetProjectFromCookie(r)
	projectID, projectKnown := projectIDForPath(projectPath)

	found := skill.Global().AllForProject(projectPath)
	// The same source priority dedupe()/ResolveForProject use, so the row the
	// UI marks as effective is the one "#name" will resolve.
	effective := skill.EffectivePathsFrom(found)
	skills := make([]skillInfoJSON, 0, len(found))
	for _, s := range found {
		shadowedBy := ""
		if win := effective[model.CanonicalSkillName(s.Name)]; win != "" && win != s.Path {
			shadowedBy = win
		}
		skills = append(skills, skillInfoJSON{
			Name:         s.Name,
			Description:  s.Description,
			Path:         s.Path,
			SourceKind:   s.Source.Kind.String(),
			SourceLabel:  skillSourceLabel(s),
			AgentID:      agentIDFor(s.Source),
			Backends:     backendsFor(s.Source),
			Shared:       s.Source.Shared,
			NameMismatch: s.NameMismatch,
			ShadowedBy:   shadowedBy,
			Deletable:    skill.Deletable(s),
		})
	}
	sort.Slice(skills, func(i, j int) bool {
		if skills[i].Name != skills[j].Name {
			return skills[i].Name < skills[j].Name
		}
		return skills[i].Path < skills[j].Path
	})

	skippedRows := skill.Global().AllSkipped(projectPath)
	skipped := make([]skippedSkillJSON, 0, len(skippedRows))
	for _, s := range skippedRows {
		skipped = append(skipped, skippedSkillJSON{Path: s.Path, Reason: s.Reason})
	}

	projectRepos := make([]configSkillRepo, 0, len(cfg.Skills.Repos))
	var projectDirs []string
	if projectKnown {
		projectRepos = buildConfigSkillRepos(cfg.ProjectSkillRepos(projectID))
		projectDirs = cfg.ProjectSkillDirs(projectID)
	}

	resp := skillsListResponse{
		Dirs:         cfg.ResolveSkillsDirs(),
		RefreshHours: cfg.Skills.RefreshHours,
		LastError:    cfg.Skills.LastError,
		LastSyncAt:   cfg.Skills.LastSyncAt,
		Repos:        buildConfigSkillRepos(cfg.GlobalSkillRepos()),
		ProjectRepos: projectRepos,
		ProjectDirs:  projectDirs,
		Skills:       skills,
		Skipped:      skipped,
	}
	if projectKnown {
		resp.ProjectID = projectID
		resp.ProjectPath = projectPath
	}
	writeJSON(w, http.StatusOK, resp)
}

// skillsRefreshResponse is the payload of POST /api/skills/refresh.
type skillsRefreshResponse struct {
	OK         bool              `json:"ok"`
	SkillCount int               `json:"skill_count"`
	Errors     map[string]string `json:"errors"`
}

// ServeSkillsRefresh handles POST /api/skills/refresh.
//
// A failure on one repository is reported per-repo in `errors` and does NOT
// make the request fail: the other repositories still synced, and a single
// unreachable remote is a normal condition the UI should surface inline rather
// than as a generic server error.
func ServeSkillsRefresh(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodPost) {
		return
	}

	// Which repositories to pull. The default is the global ones: the settings
	// page's global card must not pull — or report failures from — repos that
	// belong to some other project. `scope=project` adds the requesting
	// project's repos on top of the global ones.
	var projectID int64
	if r.URL.Query().Get("scope") == "project" {
		projectPath, ok := requireProject(w, r)
		if !ok {
			return
		}
		id, err := service.ProjectIDForPath(projectPath)
		if err != nil || id <= 0 {
			writeLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidRequest")
			return
		}
		projectID = id
	}

	// Bound the wait so a slow remote cannot hold the request open forever.
	// The trigger joins an in-flight pass of the same scope rather than
	// starting a second concurrent one.
	type outcome struct{ res skill.SyncResult }
	ch := make(chan outcome, 1)
	go func() {
		ch <- outcome{res: skill.TriggerGitSyncScoped(projectID)}
	}()

	select {
	case out := <-ch:
		errors := out.res.Errors
		if errors == nil {
			errors = map[string]string{}
		}
		writeJSON(w, http.StatusOK, skillsRefreshResponse{
			OK:         len(errors) == 0,
			SkillCount: out.res.SkillCount,
			Errors:     errors,
		})
	case <-time.After(3 * time.Minute):
		writeJSON(w, http.StatusAccepted, skillsRefreshResponse{
			OK:         true,
			SkillCount: len(skill.Global().All()),
			Errors:     map[string]string{},
		})
	}
}

// skillsRescanResponse is the payload of POST /api/skills/rescan.
type skillsRescanResponse struct {
	OK         bool `json:"ok"`
	SkillCount int  `json:"skill_count"`
}

// ServeSkillsRescan handles POST /api/skills/rescan.
//
// A pure-local rescan: it re-reads every configured directory (user dirs, git
// checkouts, native agent dirs) and rebuilds the registry, but performs NO
// network IO. Use it after dropping a skill into a directory by hand; use
// /api/skills/refresh when the goal is to fetch the latest from git remotes.
func ServeSkillsRescan(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodPost) {
		return
	}
	writeJSON(w, http.StatusOK, skillsRescanResponse{
		OK:         true,
		SkillCount: skill.RescanFilesystem(),
	})
}

// skillsDeleteRequest is the body of POST /api/skills/delete.
type skillsDeleteRequest struct {
	Path string `json:"path"`
}

// ServeSkillsDelete handles POST /api/skills/delete: remove one discovered
// skill's directory from disk (market installs, user directories, agent-native
// directories), drop its market ledger row when it came from a market, and
// rescan. Read-only sources (git checkouts, the project working tree, app and
// built-in skills, managed skills) are refused with 400.
//
// The path is the SKILL.md path from GET /api/skills, so the deletion can only
// ever hit something the registry itself reported.
func ServeSkillsDelete(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodPost) {
		return
	}
	var req skillsDeleteRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	if req.Path == "" {
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidRequest")
		return
	}
	projectPath := middleware.GetProjectFromCookie(r)
	removed, err := skill.DeleteSkill(projectPath, req.Path)
	if err != nil {
		switch {
		case errors.Is(err, skill.ErrSkillNotFound):
			writeLocalizedErrorf(w, r, http.StatusNotFound, "NotFound")
		case errors.Is(err, skill.ErrSkillNotDeletable):
			writeLocalizedErrorf(w, r, http.StatusBadRequest, "SkillNotDeletable")
		default:
			slog.Warn("skills: delete failed", "path", req.Path, "error", err)
			writeLocalizedErrorf(w, r, http.StatusInternalServerError, "InternalError")
		}
		return
	}
	// A market-installed skill also has a provenance row; without dropping it
	// the update check would keep offering an update for a copy that is gone.
	// DeleteLedger is a no-op for skills that were never installed from a
	// market, so it is safe to call unconditionally.
	market.DeleteLedger(market.KindSkills, removed.Name)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "name": removed.Name})
}

// maxSkillsWriteBody bounds POST /api/skills/write. 工具自己把一次写入限在
// 8000 字以内（skillWriteMaxBodyRunes），这里只用来挡住明显过大的请求体。
const maxSkillsWriteBody = 256 << 10

// ServeSkillsWrite handles POST /api/skills/write — the endpoint behind the
// built-in MCP tool skill_write.
//
// The work is done by the SAME tool the built-in agent itself carries
// (internal/agentcore/tools.SkillWriteTool): "only managed skills", "old_string
// must match exactly once", "the file must still be a valid skill afterwards"
// are hard rules that live in exactly one place. This handler only hands the
// request over — writing a second copy of those checks here is how the two
// paths end up disagreeing.
//
// The request body IS that tool's argument object (name / action / old_string /
// new_string / description / body); a refusal comes back as 400 with the
// tool's own sentence in `error`, which the model can act on.
func ServeSkillsWrite(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodPost) {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxSkillsWriteBody)
	raw, err := io.ReadAll(r.Body)
	if err != nil {
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidRequest")
		return
	}

	// 作用域与内置专家那条路同一口径：能解析出当前项目就写项目作用域，否则
	// 写全局作用域（两者都在托管技能目录里，见 internal/selfimprove/skills.go）。
	projectPath := middleware.GetProjectFromCookie(r)
	var projectID int64
	if strings.TrimSpace(projectPath) != "" {
		id, pidErr := service.ProjectIDForPath(projectPath)
		if pidErr != nil || id <= 0 {
			writeLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidRequest")
			return
		}
		projectID = id
	}
	scope := selfimprove.ScopeProject
	if projectID <= 0 {
		scope = selfimprove.ScopeGlobal
	}

	siCfg := model.ConfigInstance.SelfImprove
	res := (tools.SkillWriteTool{
		// 与夜间整理同一张技能表：只有托管技能能写，用户自己的、Git 装的、
		// 市场装的一律在工具里被拒。
		Lookup:      selfimprove.SkillLookupFor(projectID),
		Writer:      tools.SkillWriter{Announce: func(line string) { slog.Info("skills: " + line) }},
		AllowCreate: siCfg.AllowCreateSkill,
		CreateDir:   selfimprove.ManagedScopeDir(scope, projectID),
		// ReadMarks 留空：那条「先用 skill_read 读一遍」的记号只属于内置专家
		// 自己的一次回合；MCP 这条路上没有 skill_read 工具，规则 3（old_string
		// 必须逐字且唯一匹配）照样生效。
	}).Run(tools.Env{Ctx: r.Context(), Root: projectPath}, raw)

	if res.IsError {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": res.Text})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":      true,
		"message": res.Text,
		"display": res.Display,
	})
}

// PersistSkillSyncState records the git sync worker's outcome in config. It is
// injected into the worker via skill.SetPersistSyncStateFn so the skill package
// never has to import this one.
//
// On a disk-write failure the in-memory config is restored, so the worker's
// view of the sync state never diverges from disk.
func PersistSkillSyncState(res skill.SyncResult) error {
	configMutex.Lock()
	defer configMutex.Unlock()

	snapshot := model.ConfigInstance

	patch := map[string]any{
		"skills": map[string]any{
			jsonLastError:  model.ConfigInstance.Skills.LastError,
			"last_sync_at": model.ConfigInstance.Skills.LastSyncAt,
			"repos":        skillReposPatch(model.ConfigInstance.Skills.Repos),
		},
	}
	if err := writeConfigYAML(patch); err != nil {
		model.ConfigInstance = snapshot
		return err
	}
	return nil
}

// skillReposPatch renders the repository list for a config.yaml write.
//
// Project scope must survive every write: a writer that dropped project_id
// would silently turn every project repo into a global one.
func skillReposPatch(repos []model.SkillRepo) []any {
	out := make([]any, 0, len(repos))
	for _, r := range repos {
		entry := map[string]any{
			jsonURL:       r.URL,
			jsonSlug:      r.Slug,
			"token":       r.Token,
			jsonLastError: r.LastError,
		}
		if r.ProjectID > 0 {
			entry["project_id"] = r.ProjectID
		}
		out = append(out, entry)
	}
	return out
}

// projectIDForPath resolves the project cookie's path to its stable id.
//
// ok is false when no project is selected or the path is not registered yet;
// callers then fall back to the global view rather than failing the request.
// It is read-only on purpose (ProjectIDByPath): a GET must not create rows.
func projectIDForPath(projectPath string) (int64, bool) {
	if projectPath == "" || !service.ReadDBReady() {
		return 0, false
	}
	id, known, err := service.ProjectIDByPath(projectPath)
	if err != nil || !known || id <= 0 {
		return 0, false
	}
	return id, true
}

// skillsProjectReposRequest is the body of PUT /api/skills/project-repos.
type skillsProjectReposRequest struct {
	Repos []skillsProjectRepoInput `json:"repos"`
}

// skillsProjectRepoInput is one repo as SENT by the client. The token is
// write-only: an empty value keeps the stored one.
type skillsProjectRepoInput struct {
	URL   string `json:"url"`
	Slug  string `json:"slug"`
	Token string `json:"token"`
}

// skillsProjectReposResponse echoes the project's list after the write, so the
// UI can render it without a second GET.
type skillsProjectReposResponse struct {
	OK    bool              `json:"ok"`
	Repos []configSkillRepo `json:"repos"`
}

// ServeSkillsProjectRepos handles PUT /api/skills/project-repos: it replaces
// the repository list of the REQUESTING project only.
//
// Scope comes from the project cookie, not from the payload — that is what
// makes a wholesale replacement safe: the client can only ever rewrite its own
// project's slice, while the global repos and every other project's repos are
// kept as they are. The global list stays under PATCH /api/config
// (skills.repos).
//
// No network IO: adding a repo only persists it; the client then calls
// POST /api/skills/refresh?scope=project to clone it (the same two-step as the
// global card, which persists first and syncs after).
func ServeSkillsProjectRepos(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodPut) {
		return
	}
	projectPath, ok := requireProject(w, r)
	if !ok {
		return
	}
	// Registering on demand is deliberate: this is a write, and an
	// unregistered path would otherwise make the feature silently unusable.
	projectID, err := service.ProjectIDForPath(projectPath)
	if err != nil || projectID <= 0 {
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidRequest")
		return
	}

	var req skillsProjectReposRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	if !validSkillRepoURLs(req.Repos) {
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidRequest")
		return
	}

	configMutex.Lock()
	defer configMutex.Unlock()

	snapshot := model.ConfigInstance
	merged := mergeProjectRepos(model.ConfigInstance.Skills.Repos, projectID, req.Repos)

	model.ConfigInstance.Skills.Repos = merged
	if err := writeConfigYAML(map[string]any{
		"skills": map[string]any{"repos": skillReposPatch(merged)},
	}); err != nil {
		model.ConfigInstance = snapshot
		writeLocalizedErrorf(w, r, http.StatusInternalServerError, "InternalError")
		return
	}

	// No git IO here, but the scan result is stale: a removed repo's skills must
	// disappear and a re-added one must appear without waiting for a restart.
	skill.Global().Invalidate()
	skill.Global().ScanAll()

	writeJSON(w, http.StatusOK, skillsProjectReposResponse{
		OK:    true,
		Repos: buildConfigSkillRepos(model.ConfigInstance.ProjectSkillRepos(projectID)),
	})
}

// skillsProjectDirsRequest is the body of PUT /api/skills/project-dirs.
type skillsProjectDirsRequest struct {
	Dirs []string `json:"dirs"`
}

// skillsProjectDirsResponse echoes the project's directory list after the
// write, so the UI can render it without a second GET.
type skillsProjectDirsResponse struct {
	OK   bool     `json:"ok"`
	Dirs []string `json:"dirs"`
}

// ServeSkillsProjectDirs handles PUT /api/skills/project-dirs: it replaces the
// user skill directories of the REQUESTING project only.
//
// Same shape as ServeSkillsProjectRepos: scope comes from the project cookie,
// so a wholesale replacement can only ever rewrite this project's slice — the
// global list (skills.dirs) and every other project's directories are kept.
//
// A relative entry is resolved against the requesting PROJECT's root (not the
// server's CWD, not rejected): the settings field reads "directory", and the
// natural reading of a bare name is "inside this project". normalizeSkillDir
// owns the rule.
func ServeSkillsProjectDirs(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodPut) {
		return
	}
	projectPath, ok := requireProject(w, r)
	if !ok {
		return
	}
	projectID, err := service.ProjectIDForPath(projectPath)
	if err != nil || projectID <= 0 {
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidRequest")
		return
	}

	var req skillsProjectDirsRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	// Normalize (relative → project-rooted) and validate in one pass, before
	// anything touches config: a directory that does not exist would otherwise
	// scan as empty forever and look like a silent no-op.
	dirs := make([]string, 0, len(req.Dirs))
	for _, d := range req.Dirs {
		norm := normalizeSkillDir(d, projectPath)
		if norm == "" {
			writeLocalizedErrorf(w, r, http.StatusBadRequest, "SkillDirEmpty")
			return
		}
		if info, statErr := os.Stat(norm); statErr != nil || !info.IsDir() {
			writeLocalizedErrorf(w, r, http.StatusBadRequest, "SkillDirNotDirectory",
				map[string]any{i18nParamPath: norm})
			return
		}
		dirs = append(dirs, norm)
	}

	configMutex.Lock()
	defer configMutex.Unlock()

	snapshot := model.ConfigInstance
	merged := mergeProjectDirs(model.ConfigInstance.Skills.ProjectDirs, projectID, dirs)

	model.ConfigInstance.Skills.ProjectDirs = merged
	if err := writeConfigYAML(map[string]any{
		"skills": map[string]any{"project_dirs": merged},
	}); err != nil {
		model.ConfigInstance = snapshot
		writeLocalizedErrorf(w, r, http.StatusInternalServerError, "InternalError")
		return
	}

	// A removed directory's skills must disappear and an added one must appear
	// without waiting for a restart. Project scans are stamp-validated, so the
	// rescan also drops this project's cached view.
	skill.Global().Invalidate()
	skill.Global().ScanAll()

	writeJSON(w, http.StatusOK, skillsProjectDirsResponse{
		OK:   true,
		Dirs: model.ConfigInstance.ProjectSkillDirs(projectID),
	})
}

// normalizeSkillDir turns one directory entry into an absolute path. An
// absolute entry is canonicalized as-is; a RELATIVE one is resolved against
// base (the requesting project's root) — the natural reading of a bare name in
// the per-project settings is "inside this project", not the server's CWD.
// Returns "" for a blank entry.
func normalizeSkillDir(d, base string) string {
	if d == "" {
		return ""
	}
	if filepath.IsAbs(d) {
		return model.NormalizeProjectPath(d)
	}
	if base == "" {
		if home := platform.UserHomeDir(); home != "" {
			base = home
		}
	}
	return model.NormalizeProjectPath(filepath.Join(base, d))
}

// mergeProjectDirs returns all project-scoped directories with projectID's
// slice replaced by dirs. Blank entries are dropped; global directories are
// not part of this list at all.
func mergeProjectDirs(all []model.SkillDir, projectID int64, dirs []string) []model.SkillDir {
	merged := make([]model.SkillDir, 0, len(all)+len(dirs))
	for _, d := range all {
		if d.ProjectID != projectID {
			merged = append(merged, d)
		}
	}
	for _, d := range dirs {
		if d == "" {
			continue
		}
		merged = append(merged, model.SkillDir{Path: d, ProjectID: projectID})
	}
	return merged
}

// validSkillRepoURLs applies the same rule as the global list (PATCH
// /api/config, skills.repos): a malformed value must not reach `git clone`.
// Empty entries are allowed — mergeProjectRepos drops them, matching the
// global parser.
func validSkillRepoURLs(repos []skillsProjectRepoInput) bool {
	for _, in := range repos {
		u := strings.TrimSpace(in.URL)
		if u == "" {
			continue
		}
		if _, err := url.ParseRequestURI(u); err != nil {
			return false
		}
	}
	return true
}

// mergeProjectRepos returns all repos with projectID's slice replaced by req.
//
// Tokens are write-only, so an entry without one inherits the token stored for
// the same URL in THIS project (see parseSkillRepos for the rationale).
func mergeProjectRepos(all []model.SkillRepo, projectID int64, req []skillsProjectRepoInput) []model.SkillRepo {
	existing := make(map[string]model.SkillRepo, len(req))
	for _, repo := range all {
		if repo.ProjectID == projectID {
			existing[repo.URL] = repo
		}
	}
	merged := make([]model.SkillRepo, 0, len(all)+len(req))
	for _, repo := range all {
		if repo.ProjectID != projectID {
			merged = append(merged, repo)
		}
	}
	for _, in := range req {
		u := strings.TrimSpace(in.URL)
		if u == "" {
			continue
		}
		slug := strings.TrimSpace(in.Slug)
		if slug == "" {
			slug = model.SkillSlug(u)
		}
		token := in.Token
		if token == "" {
			token = existing[u].Token
		}
		merged = append(merged, model.SkillRepo{
			URL:       u,
			Slug:      slug,
			Token:     token,
			ProjectID: projectID,
		})
	}
	return merged
}
