package agentcore

import (
	"bytes"
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"clawbench/internal/agentcore/tools"
)

const (
	// toolSearchName is the tool that loads deferred MCP declarations.
	toolSearchName = "tool_search"
	// maxToolSearchResults caps how many declarations one search loads. Every
	// loaded tool's schema rides every later request of the run, so a vague
	// query must not pull the whole catalog back into the prompt.
	maxToolSearchResults = 12

	// JSON Schema keywords for the specs below. Literal vocabulary, shared
	// with subagent.go so the two schemas cannot drift apart (the tools
	// package keeps its own copies; it is a separate package by design).
	schemaTypeKey   = "type"
	schemaObject    = "object"
	schemaStringVal = "string"
)

// toolSearchTool loads the full declaration (description + parameter schema)
// of deferred tools — MCP tools that the prompt lists by name and one-line
// snippet only.
//
// Every tool's schema is sent with every model call, so a session with 100+
// MCP tools spends thousands of tokens per request just declaring them.
// Deferring keeps the cheap part (the name list) in the prompt and pays for a
// schema only when the model asks for it. It lives in this package because it
// needs the runner's per-run loaded set.
type toolSearchTool struct{ r *runner }

func (t *toolSearchTool) Name() string { return toolSearchName }

func (t *toolSearchTool) Snippet() string {
	return "load the description and parameters of an MCP tool listed by name only"
}

func (t *toolSearchTool) Guidelines() []string {
	return []string{
		"Tools whose name starts with " + tools.MCPNamePrefix + " are listed by name only. " +
			"Before calling one whose parameters you have not seen, call tool_search with a keyword " +
			"(e.g. \"todo update\"); a loaded tool stays callable for the rest of this conversation.",
	}
}

func (t *toolSearchTool) Spec() tools.Spec {
	return tools.Spec{
		Name: toolSearchName,
		Description: "Load the full declaration (description and parameter schema) of MCP tools that are " +
			"listed by name only. Pass keywords that match tool names or descriptions (e.g. \"todo update\"); " +
			"leave query empty to list every loadable tool without loading any. Matched tools become callable " +
			"from the next round on.",
		Parameters: map[string]any{
			schemaTypeKey: schemaObject,
			"properties": map[string]any{
				"query": map[string]any{
					schemaTypeKey: schemaStringVal,
					"description": "Keywords matching a tool name or description, e.g. \"todo update\"; empty lists all loadable tools.",
				},
			},
		},
	}
}

func (t *toolSearchTool) Run(env tools.Env, raw json.RawMessage) tools.Result {
	_ = env
	var args struct {
		Query string `json:"query"`
	}
	if trimmed := bytes.TrimSpace(raw); len(trimmed) > 0 {
		if err := json.Unmarshal(trimmed, &args); err != nil {
			return tools.Result{Text: "invalid arguments: " + err.Error(), IsError: true}
		}
	}
	r := t.r
	candidates := r.deferredTools()
	if len(candidates) == 0 {
		return tools.Result{Text: "No MCP tools are available in this session."}
	}

	query := strings.TrimSpace(args.Query)
	if query == "" {
		var b strings.Builder
		fmt.Fprintf(&b, "%d MCP tools can be loaded. Call tool_search with a keyword to load one:\n", len(candidates))
		for _, c := range candidates {
			b.WriteString("- ")
			b.WriteString(c.Name())
			if s := c.Snippet(); s != "" {
				b.WriteString(": ")
				b.WriteString(s)
			}
			b.WriteString("\n")
		}
		return tools.Result{Text: strings.TrimRight(b.String(), "\n"), Display: fmt.Sprintf("%d tools", len(candidates))}
	}

	all := matchDeferredTools(candidates, query, len(candidates))
	if len(all) == 0 {
		names := make([]string, 0, len(candidates))
		for _, c := range candidates {
			names = append(names, c.Name())
		}
		already := r.loadedNames()
		text := fmt.Sprintf("No MCP tool matches %q. Loadable tools: %s.", query, strings.Join(names, ", "))
		if len(already) > 0 {
			text += " Already loaded: " + strings.Join(already, ", ") + "."
		}
		return tools.Result{Text: text}
	}
	matches := all
	if len(matches) > maxToolSearchResults {
		matches = matches[:maxToolSearchResults]
	}

	truncated := ""
	if len(all) > len(matches) {
		truncated = fmt.Sprintf(" (%d of %d matches; add keywords to narrow it)", len(matches), len(all))
	}

	var b strings.Builder
	fmt.Fprintf(&b, "Loaded %d tool(s)%s; they are callable from the next round on:\n", len(matches), truncated)
	for _, m := range matches {
		r.markDeferredLoaded(m.Name())
		spec := m.Spec()
		b.WriteString("\n- ")
		b.WriteString(spec.Name)
		b.WriteString("\n  description: ")
		b.WriteString(spec.Description)
		if len(spec.Parameters) > 0 {
			if p, err := json.Marshal(spec.Parameters); err == nil {
				b.WriteString("\n  parameters: ")
				b.Write(p)
			}
		}
		b.WriteString("\n")
	}
	return tools.Result{Text: strings.TrimRight(b.String(), "\n"), Display: fmt.Sprintf("%d tools", len(matches))}
}

// loadedNames returns the names already loaded this run, sorted.
func (r *runner) loadedNames() []string {
	if len(r.loadedDeferred) == 0 {
		return nil
	}
	out := make([]string, 0, len(r.loadedDeferred))
	for name := range r.loadedDeferred {
		out = append(out, name)
	}
	sort.Strings(out)
	return out
}

// matchDeferredTools scores the candidates against the query tokens and returns
// the best matches (at most limit).
//
// Name matches outweigh description matches: a keyword that appears in the tool
// name is almost always the one the model meant. Ties break on the name so the
// result is stable across runs.
func matchDeferredTools(candidates []tools.Tool, query string, limit int) []tools.Tool {
	tokens := strings.Fields(strings.ToLower(query))
	if len(tokens) == 0 {
		return nil
	}
	type scored struct {
		tool  tools.Tool
		score int
	}
	var hits []scored
	for _, c := range candidates {
		name := strings.ToLower(c.Name())
		text := name + " " + strings.ToLower(c.Snippet())
		if s, ok := c.(interface{ Spec() tools.Spec }); ok {
			text += " " + strings.ToLower(s.Spec().Description)
		}
		score := 0
		for _, tok := range tokens {
			switch {
			case name == tok || strings.HasSuffix(name, "__"+tok):
				score += 10
			case strings.Contains(name, tok):
				score += 4
			case strings.Contains(text, tok):
				score++
			}
		}
		if score > 0 {
			hits = append(hits, scored{tool: c, score: score})
		}
	}
	sort.SliceStable(hits, func(i, j int) bool {
		if hits[i].score != hits[j].score {
			return hits[i].score > hits[j].score
		}
		return hits[i].tool.Name() < hits[j].tool.Name()
	})
	if len(hits) > limit {
		hits = hits[:limit]
	}
	out := make([]tools.Tool, 0, len(hits))
	for _, h := range hits {
		out = append(out, h.tool)
	}
	return out
}
