package market

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"net/url"
	"strings"

	"clawbench/internal/cfgwrite"
	"clawbench/internal/i18n"
	"clawbench/internal/model"
)

// OfficialURL is the MCP official registry base URL.
const OfficialURL = "https://registry.modelcontextprotocol.io"

// SkillsShURL is the skills.sh base URL. The bare domain 308-redirects to
// www; pointing at the target directly saves a hop on every request.
const SkillsShURL = "https://www.skills.sh"

// builtinSources are code constants per kind. They never live in config.yaml;
// the config only records which of them are disabled.
var builtinSources = map[string][]Source{
	KindMCP: {
		{ID: "official", Type: TypeMCPRegistry, URL: OfficialURL, Builtin: true},
	},
	KindSkills: {
		{ID: "skillssh", Name: "skills.sh", Type: TypeSkillsSh, URL: SkillsShURL, Builtin: true},
	},
	KindApps: {},
}

// builtinName returns the localized display name of a built-in source, or its
// declared name when it has no translated label. The official registry's label
// is user-visible, so it lives in the locale tables (like every other piece of
// UI copy) instead of being a Chinese-only literal.
func builtinName(id, fallback string) string {
	switch id {
	case "official":
		return i18n.T(i18n.LocalizerForLocale(model.Language), "MarketSourceOfficialMCP")
	default:
		return fallback
	}
}

// builtinSource returns the built-in source with this id in kind, if any.
func builtinSource(kind, id string) (Source, bool) {
	for _, s := range builtinSources[kind] {
		if s.ID == id {
			s.Name = builtinName(s.ID, s.Name)
			return s, true
		}
	}
	return Source{}, false
}

// Sources returns every source of kind, built-ins first, with enabled and
// has_token filled in. The token value itself never leaves this package.
func Sources(kind string) []Source {
	if !ValidKind(kind) {
		return nil
	}
	cfg := readConfig()
	kc := cfg.Markets.Kind(kind)
	// Built-ins are public: they carry no token. Copying an empty builtin here
	// (not the shared map entry) keeps a stray write from mutating the constant.
	out := make([]Source, 0, len(builtinSources[kind])+len(kc.Sources))
	for _, b := range builtinSources[kind] {
		b.Name = builtinName(b.ID, b.Name)
		b.Enabled = !kc.IsMarketSourceDisabled(b.ID)
		out = append(out, b)
	}
	for _, s := range kc.Sources {
		out = append(out, Source{
			ID: s.ID, Name: s.Name, Type: s.Type, URL: s.URL, Token: s.Token,
			Enabled: true, HasToken: s.Token != "",
		})
	}
	return out
}

// AllSources groups every kind's sources, the shape of GET /api/markets.
func AllSources() map[string]any {
	out := make(map[string]any, 3)
	for _, k := range []string{KindMCP, KindSkills, KindApps} {
		out[k] = map[string]any{"sources": Sources(k)}
	}
	return out
}

// FindSource resolves one source of kind by id (built-in or custom). The
// token is filled in for adapters (they put it in the Authorization header);
// handlers must use Sources / toSource for anything client-facing.
func FindSource(kind, id string) (Source, bool) {
	if b, ok := builtinSource(kind, id); ok {
		b.Enabled = !readConfig().Markets.Kind(kind).IsMarketSourceDisabled(b.ID)
		return b, true
	}
	for _, s := range readConfig().Markets.Kind(kind).Sources {
		if s.ID == id {
			return Source{ID: s.ID, Name: s.Name, Type: s.Type, URL: s.URL, Token: s.Token, Enabled: true, HasToken: s.Token != ""}, true
		}
	}
	return Source{}, false
}

// EnabledSources returns the enabled sources of kind, in display order.
func EnabledSources(kind string) []Source {
	var out []Source
	for _, s := range Sources(kind) {
		if s.Enabled {
			out = append(out, s)
		}
	}
	return out
}

// adapterFor returns the protocol implementation for a source type.
func adapterFor(src Source) (Adapter, error) {
	switch src.Type {
	case TypeMCPRegistry:
		return mcpRegistryAdapter{}, nil
	case TypeSkillsSh:
		return skillsShAdapter{}, nil
	case TypeClaudeMarketplace:
		return claudeMarketAdapter{}, nil
	case TypeAppIndex:
		return appIndexAdapter{}, nil
	case TypeSkillIndex:
		return skillIndexAdapter{}, nil
	default:
		return nil, newErr(ErrConfig, src.ID, "unknown source type %q", src.Type)
	}
}

// readConfig returns the live config snapshot. Callers must not hold the
// returned copy's slices across writes; every write path re-reads under the
// cfgwrite lock.
func readConfig() model.Config {
	cfgwrite.Mu.RLock()
	defer cfgwrite.Mu.RUnlock()
	return model.ConfigInstance
}

// NewSourceRequest is the body of POST /api/markets/{kind}/sources.
type NewSourceRequest struct {
	Name  string `json:"name"`
	Type  string `json:"type"`
	URL   string `json:"url"`
	Token string `json:"token"`
}

// AddSource validates and appends a custom source, returning the stored form.
func AddSource(kind string, req NewSourceRequest) (model.MarketSource, error) {
	name := strings.TrimSpace(req.Name)
	if name == "" {
		return model.MarketSource{}, newErr(ErrConfig, "", "name is required")
	}
	if !ValidType(kind, req.Type) {
		return model.MarketSource{}, newErr(ErrConfig, "", "type %q is not valid for %s (expected one of: %s)",
			req.Type, kind, strings.Join(ValidTypes(kind), ", "))
	}
	rawURL, err := normalizeSourceURLForType(req.Type, req.URL)
	if err != nil {
		return model.MarketSource{}, err
	}
	if req.Type == TypeSkillsSh {
		return model.MarketSource{}, newErr(ErrConfig, "", "skills-sh is a built-in source; add a claude-marketplace repository or clawbench-skill-index instead")
	}

	src := model.MarketSource{ID: newSourceID(), Name: name, Type: req.Type, URL: rawURL, Token: req.Token}

	cfgwrite.Mu.Lock()
	defer cfgwrite.Mu.Unlock()
	kc := model.ConfigInstance.Markets.Kind(kind)
	saved := append(append([]model.MarketSource(nil), kc.Sources...), src)
	patch := marketsPatch(kind, kc, saved)
	if err := cfgwrite.Patch(patch); err != nil {
		return model.MarketSource{}, fmt.Errorf("write config: %w", err)
	}
	applyMarketsPatch(patch)
	return src, nil
}

// UpdateSourceRequest is the body of PATCH /api/markets/{kind}/sources/{id}.
// Nil fields are left alone. An empty Token keeps the stored one (the same
// convention skill repo tokens use).
type UpdateSourceRequest struct {
	Name    *string `json:"name"`
	URL     *string `json:"url"`
	Token   *string `json:"token"`
	Enabled *bool   `json:"enabled"`
}

// UpdateSource applies a PATCH. Built-ins only accept Enabled.
func UpdateSource(kind, id string, req UpdateSourceRequest) (Source, error) {
	if builtin, ok := builtinSource(kind, id); ok {
		return setBuiltinEnabled(kind, builtin, req)
	}
	return updateCustomSource(kind, id, req)
}

// setBuiltinEnabled toggles a built-in source by adding / removing its id in
// the kind's disabled list.
func setBuiltinEnabled(kind string, builtin Source, req UpdateSourceRequest) (Source, error) {
	if req.Name != nil || req.URL != nil || req.Token != nil {
		return Source{}, newErr(ErrConfig, builtin.ID, "built-in sources only support enabling / disabling")
	}
	if req.Enabled == nil {
		return Source{}, newErr(ErrConfig, builtin.ID, "nothing to update")
	}
	cfgwrite.Mu.Lock()
	defer cfgwrite.Mu.Unlock()
	kc := model.ConfigInstance.Markets.Kind(kind)
	disabled := toggleDisabled(kc.Disabled, builtin.ID, !*req.Enabled)
	patch := marketsPatch(kind, kc, kc.Sources)
	km, _ := patch["markets"].(map[string]any)[kind].(map[string]any)
	km["disabled"] = disabled
	if err := cfgwrite.Patch(patch); err != nil {
		return Source{}, fmt.Errorf("write config: %w", err)
	}
	applyMarketsPatch(patch)
	out := builtin
	out.Enabled = *req.Enabled
	return out, nil
}

// updateCustomSource edits or (enabled=false) removes a user-added source.
func updateCustomSource(kind, id string, req UpdateSourceRequest) (Source, error) {
	cfgwrite.Mu.Lock()
	defer cfgwrite.Mu.Unlock()
	kc := model.ConfigInstance.Markets.Kind(kind)
	idx := -1
	for i, s := range kc.Sources {
		if s.ID == id {
			idx = i
			break
		}
	}
	if idx < 0 {
		return Source{}, &Error{Kind: ErrNotFound, Msg: "source not found"}
	}
	next := append([]model.MarketSource(nil), kc.Sources...)
	s := &next[idx]
	if err := applySourceFields(s, req); err != nil {
		return Source{}, err
	}
	// A custom source has no separate "enabled" flag: PATCH enabled=false
	// removes it from the list, enabled=true is a no-op (it is listed).
	if req.Enabled != nil && !*req.Enabled {
		next = append(next[:idx], next[idx+1:]...)
	}
	patch := marketsPatch(kind, kc, next)
	if err := cfgwrite.Patch(patch); err != nil {
		return Source{}, fmt.Errorf("write config: %w", err)
	}
	applyMarketsPatch(patch)
	return Source{ID: s.ID, Name: s.Name, Type: s.Type, URL: s.URL, Enabled: true, HasToken: s.Token != ""}, nil
}

// applySourceFields applies the optional name / url / token fields in place.
// An empty token keeps the stored one (the skill repo convention).
func applySourceFields(s *model.MarketSource, req UpdateSourceRequest) error {
	if req.Name != nil {
		name := strings.TrimSpace(*req.Name)
		if name == "" {
			return newErr(ErrConfig, s.ID, "name must not be empty")
		}
		s.Name = name
	}
	if req.URL != nil {
		u, err := normalizeSourceURLForType(s.Type, *req.URL)
		if err != nil {
			return err
		}
		s.URL = u
	}
	if req.Token != nil && *req.Token != "" {
		s.Token = *req.Token
	}
	return nil
}

// DeleteSource removes a custom source. Built-ins are refused.
func DeleteSource(kind, id string) error {
	if _, ok := builtinSource(kind, id); ok {
		return newErr(ErrConfig, id, "built-in sources cannot be deleted; disable it instead")
	}
	cfgwrite.Mu.Lock()
	defer cfgwrite.Mu.Unlock()
	kc := model.ConfigInstance.Markets.Kind(kind)
	next := make([]model.MarketSource, 0, len(kc.Sources))
	found := false
	for _, s := range kc.Sources {
		if s.ID == id {
			found = true
			continue
		}
		next = append(next, s)
	}
	if !found {
		return &Error{Kind: ErrNotFound, Msg: "source not found"}
	}
	patch := marketsPatch(kind, kc, next)
	if err := cfgwrite.Patch(patch); err != nil {
		return fmt.Errorf("write config: %w", err)
	}
	applyMarketsPatch(patch)
	return nil
}

// marketsPatch builds the cfgwrite patch for one kind's source list.
func marketsPatch(kind string, kc model.MarketKindConfig, sources []model.MarketSource) map[string]any {
	if sources == nil {
		sources = []model.MarketSource{}
	}
	disabled := kc.Disabled
	if disabled == nil {
		disabled = []string{}
	}
	return map[string]any{
		"markets": map[string]any{
			kind: map[string]any{
				"disabled": disabled,
				"sources":  marketSourcesPatch(sources),
			},
		},
	}
}

func marketSourcesPatch(sources []model.MarketSource) []map[string]any {
	out := make([]map[string]any, 0, len(sources))
	for _, s := range sources {
		m := map[string]any{"id": s.ID, "name": s.Name, "type": s.Type, keyURL: s.URL}
		if s.Token != "" {
			m["token"] = s.Token
		}
		out = append(out, m)
	}
	return out
}

// applyMarketsPatch updates the in-memory config so the next read sees the
// change without a restart. cfgwrite.Patch only writes the file.
func applyMarketsPatch(patch map[string]any) {
	markets, _ := patch["markets"].(map[string]any)
	for kind, raw := range markets {
		km, _ := raw.(map[string]any)
		kc := model.MarketKindConfig{}
		if ds, ok := km["disabled"].([]string); ok {
			kc.Disabled = ds
		}
		if ss, ok := km["sources"].([]map[string]any); ok {
			for _, s := range ss {
				src := model.MarketSource{}
				src.ID, _ = s["id"].(string)
				src.Name, _ = s["name"].(string)
				src.Type, _ = s["type"].(string)
				src.URL, _ = s[keyURL].(string)
				src.Token, _ = s["token"].(string)
				kc.Sources = append(kc.Sources, src)
			}
		}
		model.ConfigInstance.Markets = model.ConfigInstance.Markets.WithKind(kind, kc)
	}
}

// toggleDisabled returns disabled with id added or removed.
func toggleDisabled(disabled []string, id string, disable bool) []string {
	out := make([]string, 0, len(disabled)+1)
	for _, d := range disabled {
		if d != id {
			out = append(out, d)
		}
	}
	if disable {
		out = append(out, id)
	}
	return out
}

// normalizeSourceURLForType picks the URL rules for a source type: HTTP
// sources (MCP registry, app index) must be http(s); a claude-marketplace
// source is a git repository, which may also be file:// (local testing) or an
// ssh / scp-style remote, the same shapes skills.repos has always accepted.
func normalizeSourceURLForType(typ, raw string) (string, error) {
	if typ == TypeClaudeMarketplace {
		return normalizeGitURL(raw)
	}
	return normalizeSourceURL(raw)
}

// normalizeGitURL accepts a git remote in the forms git itself understands:
// http(s)://, ssh://, file://, or user@host:path. A bare local path is refused
// (ambiguous with a typo).
func normalizeGitURL(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", newErr(ErrConfig, "", "url is required")
	}
	if strings.Contains(raw, "://") {
		u, err := url.Parse(raw)
		if err != nil || u.Host == "" && u.Scheme != "file" {
			return "", newErr(ErrConfig, "", "invalid git URL %q", raw)
		}
		return strings.TrimRight(raw, "/"), nil
	}
	// scp-style: user@host:path (git's own shorthand for ssh).
	if at := strings.Index(raw, "@"); at > 0 {
		if colon := strings.Index(raw[at:], ":"); colon > 0 {
			return raw, nil
		}
	}
	return "", newErr(ErrConfig, "", "url must be a git remote (https://, ssh://, file:// or user@host:path)")
}

// normalizeSourceURL trims and validates a source URL: http(s) only, a host
// is required, no trailing slash (adapters join paths themselves).
func normalizeSourceURL(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", newErr(ErrConfig, "", "url is required")
	}
	u, err := url.Parse(raw)
	if err != nil {
		return "", newErr(ErrConfig, "", "invalid url %q: %v", raw, err)
	}
	if u.Scheme != schemeHTTP && u.Scheme != schemeHTTPS {
		return "", newErr(ErrConfig, "", "url must start with http:// or https://")
	}
	if u.Host == "" {
		return "", newErr(ErrConfig, "", "url %q has no host", raw)
	}
	return strings.TrimRight(raw, "/"), nil
}

// newSourceID mints a server-side id. A random suffix (not a counter) means two
// browsers adding a source at the same time cannot collide.
func newSourceID() string {
	var b [6]byte
	_, _ = rand.Read(b[:])
	return "custom-" + hex.EncodeToString(b[:])
}
