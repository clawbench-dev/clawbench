package model

// MarketsConfig is the market source configuration (config.yaml `markets`).
//
// Only user-added sources are persisted. The built-in sources are code
// constants (see internal/market) and cannot be removed through config, so a
// hand-edited or truncated config can never make the official registry vanish;
// the user can only disable it by id in the kind's Disabled list.
type MarketsConfig struct {
	MCP    MarketKindConfig `yaml:"mcp"`
	Skills MarketKindConfig `yaml:"skills"`
	Apps   MarketKindConfig `yaml:"apps"`
}

// MarketKindConfig groups the sources of one market kind (mcp / skills / apps).
type MarketKindConfig struct {
	// Disabled lists the ids of BUILT-IN sources the user turned off. Custom
	// sources express "disabled" by being absent from Sources, so this list
	// never mentions them.
	Disabled []string `yaml:"disabled,omitempty"`
	// Sources are the user-added sources. The id is generated server-side.
	Sources []MarketSource `yaml:"sources,omitempty"`
}

// MarketSource is one user-configured market source.
type MarketSource struct {
	ID   string `yaml:"id"`
	Name string `yaml:"name"`
	// Type is one of mcp-registry / skills-sh / claude-marketplace /
	// clawbench-app-index / clawbench-skill-index. It is validated per kind
	// when saved.
	Type string `yaml:"type"`
	URL  string `yaml:"url"`
	// Token authenticates against a private source. It is write-only: the API
	// returns has_token instead of the value.
	Token string `yaml:"token,omitempty"`
}

// MarketKindConfig returns the configuration block for one kind.
func (m MarketsConfig) Kind(kind string) MarketKindConfig {
	switch kind {
	case "mcp":
		return m.MCP
	case "skills":
		return m.Skills
	case "apps":
		return m.Apps
	default:
		return MarketKindConfig{}
	}
}

// WithKind returns a copy of m with one kind's block replaced.
func (m MarketsConfig) WithKind(kind string, kc MarketKindConfig) MarketsConfig {
	switch kind {
	case "mcp":
		m.MCP = kc
	case "skills":
		m.Skills = kc
	case "apps":
		m.Apps = kc
	}
	return m
}

// IsMarketSourceDisabled reports whether a built-in source id is disabled.
func (kc MarketKindConfig) IsMarketSourceDisabled(id string) bool {
	for _, d := range kc.Disabled {
		if d == id {
			return true
		}
	}
	return false
}
