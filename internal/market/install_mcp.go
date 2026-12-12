package market

import (
	"strconv"

	"clawbench/internal/cfgwrite"
	"clawbench/internal/model"
)

// InstallMCP merges one registry entry into config.mcp.servers.
//
// Name collisions are a user decision, never silent: the MCP server name is the
// ACP server name, and renaming makes every agent rebuild its tool cache. So a
// collision without Replace returns ErrConflict with a suggested alternative.
func InstallMCP(req InstallRequest) (*InstallResult, error) {
	src, ad, err := resolveDetailSource(KindMCP, req.SourceID)
	if err != nil {
		return nil, err
	}
	if _, ok := ad.(mcpRegistryAdapter); !ok {
		return nil, newErr(ErrConfig, src.ID, "not an MCP registry source")
	}
	server, err := fetchRegistryServer(src, req.ID)
	if err != nil {
		return nil, err
	}
	srv, version, err := mcpServerFromRegistry(src, req, server)
	if err != nil {
		return nil, err
	}
	return saveMCPServer(src, req, srv, version)
}

// mcpServerFromRegistry builds the model.MCPServer to store from server.json,
// checking that the declared transport is one we can actually run here.
func mcpServerFromRegistry(src Source, req InstallRequest, server registryServer) (model.MCPServer, string, error) {
	detail := mcpDetailFromServer(server)
	if detail.Transport == "" {
		return model.MCPServer{}, "", newErr(ErrUnsupported, src.ID, "server %q declares neither a remote endpoint nor a package we can run", req.ID)
	}
	if detail.Transport == "stdio" && detail.Command == "" {
		return model.MCPServer{}, "", newErr(ErrUnsupported, src.ID, "server %q uses a package type we cannot run", req.ID)
	}
	if detail.Transport == "stdio" && !RunnerAvailable(detail.Command) {
		return model.MCPServer{}, "", &Error{Kind: ErrRuntime, Source: src.ID, Msg: "runner " + detail.Command + " is not installed on this machine; install it first or choose a remote server"}
	}
	name := SanitizeMCPServerName(req.Name)
	if name == "" {
		name = detail.SuggestedName
	}
	if name == "" {
		name = "mcp-server"
	}
	srv := model.MCPServer{Name: name, Transport: detail.Transport}
	switch detail.Transport {
	case model.MCPTransportStdio:
		srv.Command = detail.Command
		srv.Args = detail.Args
		srv.Env = pickInputs(detail.Env, req.Env)
	case model.MCPTransportHTTP, model.MCPTransportSSE:
		srv.URL = detail.URL
		srv.Headers = pickInputs(detail.Headers, req.Headers)
	default:
		return model.MCPServer{}, "", newErr(ErrUnsupported, src.ID, "server %q uses an unsupported transport %q", req.ID, detail.Transport)
	}
	return srv, server.Version, nil
}

// saveMCPServer merges srv into the list under the config lock and writes it.
func saveMCPServer(src Source, req InstallRequest, srv model.MCPServer, version string) (*InstallResult, error) {
	cfgwrite.Mu.Lock()
	defer cfgwrite.Mu.Unlock()
	existing := model.ConfigInstance.MCP.Servers
	name := srv.Name
	next := append([]model.MCPServer(nil), existing...)
	replaced := false
	if mcpNameTaken(name, existing) {
		if !req.Replace {
			return nil, &Error{
				Kind:          ErrConflict,
				Source:        src.ID,
				Msg:           "an MCP server named " + name + " already exists",
				SuggestedName: uniqueMCPName(name, existing),
			}
		}
		for i := range next {
			if next[i].Name == name {
				next[i] = carryOverLocalSecrets(srv, next[i], req)
			}
		}
		replaced = true
	} else {
		// The name is free: store it as requested / suggested. A collision was
		// already turned into a 409 with a suggestion, so there is nothing to
		// disambiguate here — renaming unconditionally would store "demo-2"
		// for every fresh install.
		next = append(next, srv)
	}
	if err := model.ValidateMCPServers(next); err != nil {
		return nil, newErr(ErrConfig, "", "resulting MCP list is invalid: %v", err)
	}
	patch := map[string]any{"mcp": map[string]any{"servers": mcpServersPatch(next)}}
	if err := cfgwrite.Patch(patch); err != nil {
		return nil, newErr(ErrLocal, "", "could not write config: %v", err)
	}
	model.ConfigInstance.MCP.Servers = next
	model.PublishMCPSnapshot(model.ConfigInstance.MCP)
	writeLedger(KindMCP, srv.Name, src.ID, req.ID, version, "")
	return &InstallResult{OK: true, Name: srv.Name, Version: version, Replaced: replaced}, nil
}

// carryOverLocalSecrets keeps the user-owned secrets of the server being
// replaced when the request supplies none.
//
// The ledger deliberately stores no secrets, so an update (which has no user
// input) arrives with an empty Env / Headers. Overwriting the server with that
// would silently strip the token the user typed at install time — the server
// still shows up, but every call fails auth. A request that DOES supply values
// (fresh install, or a direct edit) always wins.
func carryOverLocalSecrets(fresh, old model.MCPServer, req InstallRequest) model.MCPServer {
	if len(req.Env) == 0 && len(old.Env) > 0 && fresh.Transport == model.MCPTransportStdio {
		fresh.Env = old.Env
	}
	if len(req.Headers) == 0 && len(old.Headers) > 0 &&
		(fresh.Transport == model.MCPTransportHTTP || fresh.Transport == model.MCPTransportSSE) {
		fresh.Headers = old.Headers
	}
	return fresh
}

func uniqueMCPName(name string, existing []model.MCPServer) string {
	n := 2
	for mcpNameTaken(name+"-"+strconv.Itoa(n), existing) {
		n++
	}
	return name + "-" + strconv.Itoa(n)
}

func mcpNameTaken(name string, existing []model.MCPServer) bool {
	for _, s := range existing {
		if s.Name == name {
			return true
		}
	}
	return false
}

// pickInputs selects the values the user supplied for declared inputs. Only
// declared names are kept (an unknown env var would be a silent, useless
// extra); a declared input with no value falls back to its default.
func pickInputs(declared []EnvVar, given map[string]string) map[string]string {
	out := map[string]string{}
	for _, d := range declared {
		if v, ok := given[d.Name]; ok && v != "" {
			out[d.Name] = v
			continue
		}
		if d.Default != "" {
			out[d.Name] = d.Default
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// mcpServersPatch renders servers as a generic slice for cfgwrite.Patch.
func mcpServersPatch(servers []model.MCPServer) []map[string]any {
	out := make([]map[string]any, 0, len(servers))
	for _, s := range servers {
		m := map[string]any{"name": s.Name, "transport": s.Transport}
		if s.Command != "" {
			m["command"] = s.Command
		}
		if len(s.Args) > 0 {
			m["args"] = s.Args
		}
		if len(s.Env) > 0 {
			m["env"] = s.Env
		}
		if s.URL != "" {
			m["url"] = s.URL
		}
		if len(s.Headers) > 0 {
			m["headers"] = s.Headers
		}
		out = append(out, m)
	}
	return out
}

// resolveDetailSource finds the source and its adapter.
func resolveDetailSource(kind, sourceID string) (Source, Adapter, error) {
	if sourceID == "" {
		return Source{}, nil, newErr(ErrConfig, "", "source_id is required")
	}
	src, ok := FindSource(kind, sourceID)
	if !ok {
		return Source{}, nil, &Error{Kind: ErrNotFound, Msg: "source " + sourceID + " not found"}
	}
	if !src.Enabled {
		return Source{}, nil, newErr(ErrConfig, src.ID, "this source is disabled")
	}
	ad, err := adapterFor(src)
	if err != nil {
		return Source{}, nil, err
	}
	return src, ad, nil
}
