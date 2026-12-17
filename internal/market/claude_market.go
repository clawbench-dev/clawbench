package market

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"

	"clawbench/internal/textutil"

	"clawbench/internal/model"
	"clawbench/internal/skill"
)

// claudeMarketAdapter reads a Claude marketplace repository: a git repo whose
// root has .claude-plugin/marketplace.json declaring plugins. Only the SKILLS
// inside each plugin are installed; commands / agents / hooks / MCP are not.
//
// The clone goes to {DataDir}/market/checkouts/<source>/<slug> — NOT under
// skills/ — because the skill scanner walks the skills tree and would treat
// the whole marketplace repository as one giant skill.
type claudeMarketAdapter struct{}

const marketplaceManifestRel = ".claude-plugin/marketplace.json"

// MarketplaceManifest is .claude-plugin/marketplace.json.
type MarketplaceManifest struct {
	Name   string              `json:"name"`
	Owner  json.RawMessage     `json:"owner"`
	Plugin []MarketplacePlugin `json:"plugins"`
}

// MarketplacePlugin is one plugin entry.
type MarketplacePlugin struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	Version     string          `json:"version"`
	Author      json.RawMessage `json:"author"`
	Source      json.RawMessage `json:"source"`
	Homepage    string          `json:"homepage"`
	Keywords    []string        `json:"keywords"`
}

// pluginSource is the parsed `source` field. A plain string is a relative
// path; an object names another git location.
type pluginSource struct {
	Kind    string // relative | github | git-subdir | url | unsupported
	Path    string // relative path inside the marketplace repo
	Repo    string // github / git URL
	Subdir  string
	Ref     string
	RawKind string // the declared type, for error messages
}

func (p MarketplacePlugin) parsedSource() (pluginSource, error) {
	var asString string
	if err := json.Unmarshal(p.Source, &asString); err == nil {
		if !safeRelPath(asString) {
			return pluginSource{}, newErr(ErrUnsupported, "", "plugin %q has an unsafe relative source %q", p.Name, asString)
		}
		return pluginSource{Kind: pluginSrcRelative, Path: asString, RawKind: pluginSrcRelative}, nil
	}
	var asObj struct {
		Source  string `json:"source"`
		Path    string `json:"path"`
		Repo    string `json:"repo"`
		URL     string `json:"url"`
		Subdir  string `json:"subdir"`
		Ref     string `json:"ref"`
		Type    string `json:"type"`
		Package string `json:"package"`
		Command string `json:"command"`
	}
	if err := json.Unmarshal(p.Source, &asObj); err != nil {
		return pluginSource{}, newErr(ErrUnsupported, "", "plugin %q has an unreadable source", p.Name)
	}
	kind := asObj.Source
	if kind == "" {
		kind = asObj.Type
	}
	ps := pluginSource{RawKind: kind}
	switch kind {
	case pluginSrcGithub:
		ps.Kind = pluginSrcGithub
		ps.Repo = asObj.Repo
		ps.Ref = asObj.Ref
	case pluginSrcSubdir:
		ps.Kind = pluginSrcSubdir
		ps.Repo = asObj.URL
		if ps.Repo == "" {
			ps.Repo = asObj.Repo
		}
		ps.Subdir = asObj.Path
		ps.Ref = asObj.Ref
	case pluginSrcURL:
		ps.Kind = pluginSrcURL
		ps.Repo = asObj.URL
		ps.Ref = asObj.Ref
	case "git":
		ps.Kind = pluginSrcURL
		ps.Repo = asObj.URL
	case pkgNpm, "archive", "command", "pip", "":
		ps.Kind = "unsupported"
	default:
		ps.Kind = "unsupported"
	}
	return ps, nil
}

// marketplaceSlug is a stable checkout directory name for a source.
func marketplaceSlug(src Source) string {
	return model.SkillSlug("market-" + src.ID + "-" + src.URL)
}

// ensureMarketplace makes sure the source's repository is checked out and
// returns its root. It pulls on the next call only if the manifest is missing;
// a marketplace listing is served from the on-disk clone (cached).
func ensureMarketplace(src Source) (string, error) {
	dir, err := marketCacheDir(src.ID, marketplaceSlug(src))
	if err != nil {
		return "", err
	}
	if _, statErr := os.Stat(filepath.Join(dir, marketplaceManifestRel)); statErr == nil {
		return dir, nil
	}
	if err := skill.CloneRepoURL(src.URL, src.Token, dir); err != nil {
		return "", newErr(ErrSource, src.ID, "could not clone the marketplace repository: %v", err)
	}
	if _, statErr := os.Stat(filepath.Join(dir, marketplaceManifestRel)); statErr != nil {
		return "", newErr(ErrSource, src.ID, "the repository has no %s", marketplaceManifestRel)
	}
	return dir, nil
}

// loadMarketplace reads and parses the manifest at a checkout root.
func loadMarketplace(src Source, root string) (*MarketplaceManifest, error) {
	data, err := os.ReadFile(filepath.Join(root, marketplaceManifestRel))
	if err != nil {
		return nil, newErr(ErrSource, src.ID, "could not read %s: %v", marketplaceManifestRel, err)
	}
	var m MarketplaceManifest
	if err := json.Unmarshal(data, &m); err != nil {
		return nil, newErr(ErrSource, src.ID, "%s is not valid JSON: %v", marketplaceManifestRel, err)
	}
	if len(m.Plugin) == 0 {
		return nil, newErr(ErrSource, src.ID, "%s declares no plugins", marketplaceManifestRel)
	}
	return &m, nil
}

func (claudeMarketAdapter) List(src Source, q Cursor, limit int) (ListResult, error) {
	root, err := ensureMarketplace(src)
	if err != nil {
		return ListResult{}, err
	}
	m, err := loadMarketplace(src, root)
	if err != nil {
		return ListResult{}, err
	}
	needle := strings.ToLower(strings.TrimSpace(q.Query))
	out := ListResult{Items: make([]Item, 0, len(m.Plugin))}
	for _, p := range m.Plugin {
		if needle != "" && !strings.Contains(strings.ToLower(p.Name+" "+p.Description), needle) {
			continue
		}
		out.Items = append(out.Items, Item{
			SourceID:    src.ID,
			ID:          p.Name,
			Name:        p.Name,
			InstallName: p.Name,
			Publisher:   ownerString(m.Owner),
			Description: p.Description,
			Version:     p.Version,
			Categories:  p.Keywords,
		})
	}
	return out, nil
}

func (claudeMarketAdapter) Detail(src Source, id string) (*Detail, error) {
	p, root, err := findPlugin(src, id)
	if err != nil {
		return nil, err
	}
	pluginDir, err := resolvePluginDir(src, root, p)
	if err != nil {
		return nil, err
	}
	skills, extra, err := pluginSkills(src, pluginDir)
	if err != nil {
		return nil, err
	}
	d := &Detail{Item: Item{
		SourceID: src.ID, ID: p.Name, Name: p.Name, Publisher: ownerString(p.Author),
		Description: p.Description, Version: p.Version,
	}, Homepage: p.Homepage}
	d.Skill = &SkillDetail{
		Files:      skills,
		Preview:    extra.preview,
		InstallDir: "",
	}
	return d, nil
}

// pluginScan reports what a plugin directory contains.
type pluginScan struct {
	skills  []string // skill directory paths (absolute)
	preview string   // SKILL.md body of the first skill
	count   map[string]int
}

// pluginSkills counts skills and non-skill components. Every skill is a
// directory containing SKILL.md under skills/ (the Agent Skills layout).
func pluginSkills(src Source, dir string) (int, pluginScan, error) {
	sc := pluginScan{count: map[string]int{}}
	skillsDir := filepath.Join(dir, "skills")
	entries, err := os.ReadDir(skillsDir)
	if err != nil {
		if os.IsNotExist(err) {
			return 0, sc, nil
		}
		return 0, sc, newErr(ErrSource, src.ID, "could not read the plugin's skills directory: %v", err)
	}
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		skillFile := filepath.Join(skillsDir, e.Name(), "SKILL.md")
		if _, statErr := os.Stat(skillFile); statErr != nil {
			continue
		}
		sc.skills = append(sc.skills, filepath.Join(skillsDir, e.Name()))
		if sc.preview == "" {
			if data, readErr := os.ReadFile(skillFile); readErr == nil {
				sc.preview = textutil.TruncateRunes(string(data), 1500, "…")
			}
		}
	}
	// Non-skill components: reported, never installed.
	for _, sub := range []string{"commands", "agents", "hooks"} {
		n := countFiles(filepath.Join(dir, sub))
		if n > 0 {
			sc.count[sub] = n
		}
	}
	if _, statErr := os.Stat(filepath.Join(dir, ".mcp.json")); statErr == nil {
		sc.count["mcp"] = 1
	}
	return len(sc.skills), sc, nil
}

func countFiles(dir string) int {
	n := 0
	_ = filepath.WalkDir(dir, func(_ string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		n++
		return nil
	})
	return n
}

// findPlugin locates one plugin in the marketplace.
func findPlugin(src Source, id string) (MarketplacePlugin, string, error) {
	root, err := ensureMarketplace(src)
	if err != nil {
		return MarketplacePlugin{}, "", err
	}
	m, err := loadMarketplace(src, root)
	if err != nil {
		return MarketplacePlugin{}, "", err
	}
	for _, p := range m.Plugin {
		if p.Name == id {
			return p, root, nil
		}
	}
	return MarketplacePlugin{}, "", &Error{Kind: ErrNotFound, Source: src.ID, Msg: "plugin " + id + " is not in this marketplace"}
}

// resolvePluginDir returns the absolute directory of a plugin's content.
//
// relative sources live inside the marketplace checkout. github / url /
// git-subdir are cloned into a per-plugin cache directory. npm / archive /
// command are refused with a clear message.
func resolvePluginDir(src Source, root string, p MarketplacePlugin) (string, error) {
	ps, err := p.parsedSource()
	if err != nil {
		return "", err
	}
	switch ps.Kind {
	case "relative":
		dir := filepath.Join(root, filepath.FromSlash(ps.Path))
		// Stay inside the checkout: a safeRelPath is already enforced, but
		// resolve symlinks too so a link cannot escape.
		absRoot, _ := filepath.Abs(root)
		absDir, _ := filepath.Abs(dir)
		if !strings.HasPrefix(absDir+string(filepath.Separator), absRoot+string(filepath.Separator)) {
			return "", newErr(ErrUnsupported, src.ID, "plugin %q points outside the marketplace checkout", p.Name)
		}
		return dir, nil
	case pluginSrcGithub, pluginSrcURL, pluginSrcSubdir:
		if ps.Repo == "" {
			return "", newErr(ErrUnsupported, src.ID, "plugin %q has no repository URL", p.Name)
		}
		url := ps.Repo
		if ps.Kind == pluginSrcGithub && !strings.Contains(url, "://") {
			url = "https://github.com/" + url + ".git"
		}
		slug := model.SkillSlug("plugin-" + src.ID + "-" + p.Name + "-" + url)
		dir, derr := marketCacheDir(src.ID, slug)
		if derr != nil {
			return "", derr
		}
		if _, statErr := os.Stat(dir); statErr != nil {
			if cerr := skill.CloneRepoURL(url, src.Token, dir); cerr != nil {
				return "", newErr(ErrSource, src.ID, "could not clone plugin %q: %v", p.Name, cerr)
			}
		}
		if ps.Subdir != "" {
			if !safeRelPath(ps.Subdir) {
				return "", newErr(ErrUnsupported, src.ID, "plugin %q has an unsafe subdir", p.Name)
			}
			return filepath.Join(dir, filepath.FromSlash(ps.Subdir)), nil
		}
		return dir, nil
	default:
		return "", newErr(ErrUnsupported, src.ID, "plugin %q uses source type %q, which ClawBench does not install", p.Name, ps.RawKind)
	}
}

// ownerString renders the owner / author field, which may be a string or an
// object with "name".
func ownerString(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		return s
	}
	var obj struct {
		Name string `json:"name"`
	}
	if err := json.Unmarshal(raw, &obj); err == nil {
		return obj.Name
	}
	return ""
}

// marketSkillsRoot is {DataDir}/skills/market/<source>/<plugin>/<skill>.
func marketSkillsRoot() string {
	return filepath.Join(rootDataDir(), "skills", "market")
}
