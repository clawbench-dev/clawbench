package market

import (
	"encoding/json"
	"net/url"
	"os/exec"
	"regexp"
	"strconv"
	"strings"

	"clawbench/internal/i18n"
	"clawbench/internal/model"
)

// mcpRegistryAdapter speaks the official MCP Registry v0.1 protocol
// (GET /v0.1/servers, version=latest). Any server implementing the same
// protocol works as a custom source; this file is the only place that knows
// the wire shape, so a future v1 only changes here.
type mcpRegistryAdapter struct{}

// The v0.1 list response.
type registryListResp struct {
	Servers []struct {
		Server registryServer `json:"server"`
		Meta   struct {
			Official *struct {
				IsLatest bool `json:"isLatest"`
			} `json:"io.modelcontextprotocol.registry/official"`
		} `json:"_meta"`
	} `json:"servers"`
	Metadata struct {
		NextCursor string `json:"nextCursor"`
	} `json:"metadata"`
}

// registryServer is server.json as the registry returns it.
type registryServer struct {
	Name        string `json:"name"`
	Title       string `json:"title"`
	Description string `json:"description"`
	Version     string `json:"version"`
	WebsiteURL  string `json:"websiteUrl"`
	Repository  struct {
		URL string `json:"url"`
	} `json:"repository"`
	Packages []registryPackage `json:"packages"`
	Remotes  []registryRemote  `json:"remotes"`
}

type registryPackage struct {
	RegistryType    string            `json:"registryType"`
	Identifier      string            `json:"identifier"`
	Version         string            `json:"version"`
	RuntimeHint     string            `json:"runtimeHint"`
	Transport       registryTransport `json:"transport"`
	EnvironmentVars []registryInput   `json:"environmentVariables"`
}

type registryRemote struct {
	Type    string          `json:"type"`
	URL     string          `json:"url"`
	Headers []registryInput `json:"headers"`
}

type registryTransport struct {
	Type string `json:"type"`
}

type registryInput struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	IsRequired  bool   `json:"isRequired"`
	IsSecret    bool   `json:"isSecret"`
	Default     string `json:"default"`
}

// mcpDetailResp is GET /v0.1/servers/{name}/versions/{version} or the single
// entry the registry puts in `server`.
type registryDetailResp struct {
	Server registryServer `json:"server"`
}

var mcpNameIllegal = regexp.MustCompile(`[^a-zA-Z0-9_-]+`)

// SuggestedMCPServerName derives a valid ACP server name from a registry name
// such as "io.github.modelcontextprotocol/filesystem": take the last segment
// and replace invalid characters. The name is a suggestion the user confirms.
func SuggestedMCPServerName(registryName string) string {
	name := registryName
	if i := strings.LastIndex(name, "/"); i >= 0 {
		name = name[i+1:]
	}
	name = mcpNameIllegal.ReplaceAllString(name, "-")
	name = strings.Trim(name, "-")
	if name == "" {
		name = "mcp-server"
	}
	return name
}

// SanitizeMCPServerName applies the ACP name rule (letters, digits, _, -) to a
// user-supplied name.
func SanitizeMCPServerName(name string) string {
	name = mcpNameIllegal.ReplaceAllString(strings.TrimSpace(name), "-")
	return strings.Trim(name, "-")
}

// itemFromRegistry converts one registry entry to the common Item shape.
func itemFromRegistry(r registryServer) Item {
	publisher := ""
	if i := strings.LastIndex(r.Name, "/"); i >= 0 {
		ns := r.Name[:i]
		if j := strings.LastIndex(ns, "."); j >= 0 {
			ns = ns[j+1:]
		}
		publisher = ns
	}
	name := r.Title
	if name == "" {
		name = SuggestedMCPServerName(r.Name)
	}
	return Item{
		ID:          r.Name,
		Name:        name,
		InstallName: SuggestedMCPServerName(r.Name),
		Publisher:   publisher,
		Description: r.Description,
		Version:     r.Version,
		Verified:    strings.HasPrefix(r.Name, "io.modelcontextprotocol/") || strings.HasPrefix(r.Name, "io.github."),
		Categories:  transportCategories(r),
	}
}

// transportCategories labels an item by what installing it does (stdio runs a
// process; remote sends requests to an address).
func transportCategories(r registryServer) []string {
	cats := []string{}
	if len(r.Remotes) > 0 {
		cats = append(cats, i18n.T(i18n.LocalizerForLocale(model.Language), "MarketCategoryRemote"))
	}
	for _, p := range r.Packages {
		switch p.RegistryType {
		case pkgNpm:
			cats = append(cats, pkgNpm)
		case "pypi":
			cats = append(cats, "pypi")
		case "oci":
			cats = append(cats, "docker")
		}
	}
	return cats
}

func (mcpRegistryAdapter) List(src Source, q Cursor, limit int) (ListResult, error) {
	params := map[string]string{"version": "latest", "limit": strconv.Itoa(limit)}
	if q.Query != "" {
		params["search"] = q.Query
	}
	if q.After != "" {
		params["cursor"] = q.After
	}
	u, err := withQuery(joinURL(src.URL, "/v0.1/servers"), params)
	if err != nil {
		return ListResult{}, newErr(ErrSource, src.ID, "bad url: %v", err)
	}
	body, err := getBytes(src, u, maxListBytes)
	if err != nil {
		return ListResult{}, err
	}
	var parsed registryListResp
	if err := json.Unmarshal(body, &parsed); err != nil {
		return ListResult{}, newErr(ErrSource, src.ID, "the registry returned invalid JSON: %v", err)
	}
	out := ListResult{Items: make([]Item, 0, len(parsed.Servers)), NextCursor: parsed.Metadata.NextCursor}
	for _, s := range parsed.Servers {
		// Keep only the latest version. A registry that ignores version=latest
		// lists every historical entry; showing them would duplicate rows.
		if s.Meta.Official != nil && !s.Meta.Official.IsLatest {
			continue
		}
		it := itemFromRegistry(s.Server)
		it.SourceID = src.ID
		out.Items = append(out.Items, it)
	}
	return out, nil
}

func (mcpRegistryAdapter) Detail(src Source, id string) (*Detail, error) {
	// Try the version-pinned endpoint first; registries that only implement
	// list fall back to scanning the latest page for the name.
	r, err := fetchRegistryServer(src, id)
	if err != nil {
		return nil, err
	}
	return detailFromRegistry(src, r), nil
}

func fetchRegistryServer(src Source, id string) (registryServer, error) {
	// The registry's detail route takes the name as ONE path segment, so the
	// "/" in "io.github.x/y" must be escaped (%2F).
	u := joinURL(src.URL, "/v0.1/servers/"+escapeNameSeg(id)+"/versions/latest")
	body, err := getBytes(src, u, maxDetailBytes)
	if err != nil {
		return registryServer{}, err
	}
	var parsed registryDetailResp
	if err := json.Unmarshal(body, &parsed); err != nil {
		return registryServer{}, newErr(ErrSource, src.ID, "the registry returned invalid JSON for %q: %v", id, err)
	}
	if parsed.Server.Name == "" {
		return registryServer{}, &Error{Kind: ErrNotFound, Source: src.ID, Msg: "server " + id + " was not found in the registry"}
	}
	return parsed.Server, nil
}

// escapeNameSeg escapes a name for one path segment (keeps no "/").
func escapeNameSeg(name string) string {
	var b strings.Builder
	for _, r := range name {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9',
			r == '-', r == '_', r == '.', r == '~':
			b.WriteRune(r)
		default:
			b.WriteString(url.PathEscape(string(r)))
		}
	}
	return b.String()
}

// detailFromRegistry turns server.json into the detail payload. Remote wins
// over local packages (the design's rule); we do NOT run anything here.
func detailFromRegistry(src Source, r registryServer) *Detail {
	it := itemFromRegistry(r)
	it.SourceID = src.ID
	d := &Detail{Item: it, Homepage: r.WebsiteURL, License: ""}
	d.MCP = mcpDetailFromServer(r)
	return d
}

func mcpDetailFromServer(r registryServer) *MCPDetail {
	d := &MCPDetail{
		Env:           []EnvVar{},
		Headers:       []EnvVar{},
		ToolNames:     []string{},
		SuggestedName: SuggestedMCPServerName(r.Name),
	}
	if len(r.Remotes) > 0 {
		rm := pickRemote(r.Remotes)
		d.Transport = transportHTTP
		if rm.Type == transportSSE {
			d.Transport = transportSSE
		}
		d.URL = rm.URL
		for _, h := range rm.Headers {
			d.Headers = append(d.Headers, EnvVar{
				Name: h.Name, Required: h.IsRequired, Secret: h.IsSecret,
				Description: h.Description, Default: h.Default,
			})
		}
		return d
	}
	if len(r.Packages) > 0 {
		p := pickPackage(r.Packages)
		applyPackage(d, p)
		return d
	}
	// No installable form: report it as unsupported at install time; the
	// detail still renders so the user sees what the entry claims to be.
	d.Transport = ""
	return d
}

// pickRemote prefers streamable-http over sse.
func pickRemote(remotes []registryRemote) registryRemote {
	for _, r := range remotes {
		if r.Type == "streamable-http" {
			return r
		}
	}
	return remotes[0]
}

// pickPackage prefers npm, then pypi, then oci (the runners we document).
func pickPackage(pkgs []registryPackage) registryPackage {
	for _, want := range []string{pkgNpm, pkgPypi, pkgOCI} {
		for _, p := range pkgs {
			if p.RegistryType == want {
				return p
			}
		}
	}
	return pkgs[0]
}

// applyPackage fills the stdio command from a package entry.
func applyPackage(d *MCPDetail, p registryPackage) {
	d.Transport = "stdio"
	ident := p.Identifier
	ver := p.Version
	switch p.RegistryType {
	case pkgNpm:
		d.Command = "npx"
		d.Args = []string{"-y", npmSpec(ident, ver)}
	case pkgPypi:
		d.Command = "uvx"
		d.Args = []string{ident}
	case pkgOCI:
		d.Command = "docker"
		d.Args = []string{"run", "-i", "--rm", ident}
	default:
		d.Command = ""
		d.Args = []string{}
	}
	// runtimeHint overrides the default runner (npx / uvx / dnx …).
	if p.RuntimeHint != "" {
		d.Command = p.RuntimeHint
	}
	for _, ev := range p.EnvironmentVars {
		d.Env = append(d.Env, EnvVar{
			Name: ev.Name, Required: ev.IsRequired, Secret: ev.IsSecret,
			Description: ev.Description, Default: ev.Default,
		})
	}
}

// npmSpec pins an npm package to its exact version, scoped names stay intact.
func npmSpec(ident, version string) string {
	if version == "" {
		return ident
	}
	return ident + "@" + version
}

// RunnerAvailable reports whether a stdio server's runner is on PATH.
func RunnerAvailable(command string) bool {
	if command == "" {
		return false
	}
	_, err := exec.LookPath(command)
	return err == nil
}
