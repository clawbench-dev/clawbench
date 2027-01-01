// Package tools implements the four tools the built-in agent can use.
//
// Every tool takes an absolute-or-relative path, and WHETHER it may leave the
// turn's working directory is decided in one place (Env.ConfineToWorkDir; see
// resolvePath and resolveAnywhere). The check lives here rather than in each
// tool because a tool that forgets it is not a smaller bug than the others —
// it is arbitrary filesystem access.
package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"clawbench/internal/symwalk"
)

// JSON Schema vocabulary shared by every Spec(). They are literal keyword
// names, not tunables: keeping them here is what stops five copies of "type"
// from drifting apart.
const (
	schemaType        = "type"
	schemaProperties  = "properties"
	schemaDescription = "description"
	schemaRequired    = "required"
	schemaItems       = "items"
	schemaEnum        = "enum"
	schemaAdditional  = "additionalProperties"

	schemaObject  = "object"
	schemaString  = "string"
	schemaInteger = "integer"
	schemaNumber  = "number"
	schemaBoolean = "boolean"
	schemaArray   = "array"
)

// Tool names, and the argument names that recur across specs. A name is the
// identifier the model calls AND the one the spec declares; keeping the two in
// one constant is what stops them from drifting apart.
//
// MCPNamePrefix marks a tool that belongs to an external MCP server.
//
// It lives here rather than in the MCP adapter so the engine's prompt code can
// name the boundary without importing the MCP client: this package is the
// vocabulary every tool shares, and the prefix is part of that vocabulary.
const MCPNamePrefix = "mcp__"

// toolReadName is shared: ReadTool and ReadToolNoVision publish under the same
// identifier.
const (
	toolReadName   = "read"
	toolWriteName  = "write"
	toolEditName   = "edit"
	toolGlobName   = "glob"
	toolGrepName   = "grep"
	toolBashName   = "bash"
	argPath        = "path"
	argPattern     = "pattern"
	argCommand     = "command"
	argContent     = "content"
	argDescription = "description"
	argOffset      = "offset"
	argLimit       = "limit"
)

// argPathDescription documents the shared `path` argument: four specs resolve
// it identically (see Env.resolve), so one rephrasing would make one tool lie
// about the others.
const argPathDescription = "File path, absolute or relative to the working directory."

// Limits applied to tool input/output. They exist so one tool call cannot
// consume the whole context window or the whole turn budget.
const (
	// MaxReadBytes caps a single read.
	MaxReadBytes = 256 * 1024
	// MaxReadLines caps a single read by line count.
	MaxReadLines = 2000
	// MaxWriteBytes caps a single write.
	MaxWriteBytes = 1024 * 1024
	// MaxImageBytes caps an image handed to the model. Anything larger is
	// rejected with an explanation rather than silently truncated: a truncated
	// image is unreadable, not partially readable.
	MaxImageBytes = 8 * 1024 * 1024
	// MaxBashOutputBytes caps captured command output (head and tail kept).
	MaxBashOutputBytes = 30 * 1024
)

// Result is the outcome of one tool call.
type Result struct {
	// Text is what the model reads. Always set, even on failure, so the model
	// can correct itself instead of guessing why nothing happened.
	Text string
	// Image is an optional inline image (a read of a PNG/JPG). Only set by
	// tools that can return binary content the model should actually see.
	Image *Image
	// IsError marks a failure. The text still reaches the model.
	IsError bool
	// Display is a short one-line summary for the tool card, e.g. the path.
	// Empty means "derive from the input".
	Display string
}

// Image is an inline image result.
type Image struct {
	MediaType string
	Data      []byte
}

// Env is what a tool is allowed to touch. It is constructed per turn from the
// agent's policy, so a tool cannot widen its own reach.
type Env struct {
	// Root is the working directory. It is the base for relative paths, and —
	// when ConfineToWorkDir is set and AllowedPaths is empty — the fence every
	// path must stay inside.
	Root string
	// ConfineToWorkDir refuses any path that resolves outside the allowed set
	// (see AllowedPaths; with an empty list it falls back to Root alone).
	//
	// The zero value (false) lets the file tools reach anywhere the process
	// can: absolute paths, ".." outside the project, symlinks pointing out.
	// That is the default because the project directory is a starting point,
	// not a fence — and an agent that is refused spends rounds hunting for a
	// way around the refusal instead of doing the task.
	//
	// true is the sandbox: use it when the agent runs on a machine with files
	// the user does not want read. It covers the FILE TOOLS only; a shell can
	// read the whole disk whatever this says.
	ConfineToWorkDir bool
	// AllowedPaths is the set of paths the file tools may touch when
	// ConfineToWorkDir is on. An entry is either a directory (anything under it
	// is allowed) or a file (only that exact path is allowed).
	//
	// Empty means "Root is the only allowed path", which is the behavior this
	// field was added with — a caller that never sets AllowedPaths keeps the
	// single-directory fence exactly as before.
	//
	// Root stays the base for RELATIVE paths; this list only widens what an
	// absolute path may reach. So a turn can say "your working directory is
	// /tmp/export, and you may also read /data/proj/AGENTS.md".
	AllowedPaths []string
	// CommandTimeoutSec bounds one shell command.
	CommandTimeoutSec int
	// Ctx is the turn's context. A tool that spawns a process must honor it,
	// otherwise the user's cancel button stops the loop but leaves the command
	// running.
	Ctx context.Context
	// CallID is the id of the call being executed. Most tools ignore it; a
	// tool that spawns sub-work uses it to attribute that work to this call.
	CallID string
	// SessionID 是这次回合所在的对话编号（ClawBench 自己的 id）。它只为一件事
	// 存在：MCP 工具要把「哪一次对话在调我」告诉服务端（审计要记到对话）。
	// 空表示不知道（后台回合、测试里直接构造的 Env）——工具必须容忍为空。
	SessionID string
	// AgentID 是这次回合的专家 id，和 SessionID 一起作为调用方身份传下去。
	AgentID string
	// Confirm 是「改动前先问用户」的通道。nil 表示这次运行没有可问的用户
	// （自我提升的自动整理就是这种），工具直接执行；非 nil 时，会改用户数据
	// 的工具（skill_write / memory_write）必须先拿到用户同意才动手。
	//
	// 实现是 *confirm.Broker；这里只收接口，tools 包保持叶子依赖。
	Confirm Confirmer
	// OnUpdate, when set, receives the output captured SO FAR while the tool is
	// still running. Nil is the normal case: only tools with long output (bash
	// today) call it, and the caller is free to leave it unset.
	//
	// The argument is the COMPLETE output so far, not a delta — the receiver
	// replaces what it shows. Calls are throttled, and one final call is
	// guaranteed before Run returns; nothing is delivered after that. A tool
	// must therefore never invoke it from a goroutine that outlives Run.
	OnUpdate func(string)
}

// clipText trims and clips s to max runes, appending an ellipsis when cut.
// Used for the previews in confirmation cards (see confirmDetailMaxRunes).
func clipText(s string, limit int) string {
	r := []rune(strings.TrimSpace(s))
	if len(r) <= limit {
		return string(r)
	}
	return string(r[:limit]) + "…"
}

// confirmDetailMaxRunes is the sanity bound on one free-text field in a
// confirmation card's body. The dialog renders the body as Markdown and
// scrolls, so it carries the full text (a skill body may be 8000 runes); this
// bound only keeps a runaway argument from making the card enormous. It used to
// be 120 runes — a one-line preview, which cut the Markdown off mid-document.
const confirmDetailMaxRunes = 8000

// Confirmer asks the user to allow one change before it is applied.
// Implemented by *confirm.Broker; an interface so this package stays a leaf.
type Confirmer interface {
	Request(ctx context.Context, sessionID, tool, title, detail string) error
}

// confirmChange asks the user to approve one change. A nil Confirmer means the
// run has no user to ask (the self-improvement pass), so the change proceeds;
// a non-nil one must return nil for the change to happen.
func (e Env) confirmChange(tool, title, detail string) error {
	if e.Confirm == nil {
		return nil
	}
	ctx := e.Ctx
	if ctx == nil {
		ctx = context.Background()
	}
	return e.Confirm.Request(ctx, e.SessionID, tool, title, detail)
}

// Tool is one callable tool.
type Tool interface {
	// Name is the identifier the model uses. It must match the spec.
	Name() string
	// Snippet is a one-line "what is this for" shown in the system prompt's
	// tool list.
	//
	// It is deliberately separate from Spec().Description: the prompt lists
	// every tool together, so the model needs a compact phrase to CHOOSE
	// between them, while the schema description can afford detail about one.
	// Listing bare names (as the first version did) tells the model nothing
	// about which to reach for, and it then shells out to bash for things a
	// dedicated tool does better.
	Snippet() string
	// Guidelines are usage rules for this tool, rendered into the prompt's
	// rules section.
	//
	// They live here rather than in a central table so a tool's advice cannot
	// drift away from the tool. Most tools return nil; the ones with a real
	// footgun (reading through the shell, rewriting a whole file for a
	// one-line change) return one line each.
	Guidelines() []string
	// Spec is the declaration sent to the model.
	Spec() Spec
	// Run executes one call with raw JSON arguments.
	Run(env Env, args json.RawMessage) Result
}

// CapabilityGated is an OPTIONAL interface for a caller-supplied tool (see
// agentcore.Spec.ExtraTools) that only makes sense while the run holds one of
// the agent's capabilities.
//
// It exists because ExtraTools are assembled for the PARENT's policy, and a
// sub-task may narrow its policy (mode "read" / "write"). Without this the
// credential tools — gated on exec when they are attached — stayed declared to
// a read-only child, which then ran secret_run (a shell) anyway.
//
// A tool that does not implement it is offered to every run, as before.
type CapabilityGated interface {
	// RequiredCapability returns the capability constant (model.CapFSRead /
	// model.CapFSWrite / model.CapExec) the tool needs to be declared at all.
	RequiredCapability() string
}

// Spec is a tool declaration.
type Spec struct {
	Name        string
	Description string
	Parameters  map[string]any
}

// resolve turns a caller-supplied path into an absolute path, applying this
// turn's confinement rule.
//
// Every tool goes through here rather than calling resolvePath directly, so the
// "may it leave the allowed set" decision has exactly one implementation and
// cannot drift between tools.
func (e Env) resolve(p string) (string, error) {
	if e.ConfineToWorkDir {
		return resolvePathIn(e.Root, e.allowedPaths(), p)
	}
	return resolveAnywhere(e.Root, p)
}

// allowedPaths is the confinement set: AllowedPaths when set, otherwise Root
// alone (the single-directory fence this started as).
func (e Env) allowedPaths() []string {
	if len(e.AllowedPaths) > 0 {
		return e.AllowedPaths
	}
	if e.Root == "" {
		return nil
	}
	return []string{e.Root}
}

// walkOptions is the directory-walk policy for this turn: what Entry.Rel is
// relative to, and whether a directory reached through a symlink may be entered.
//
// With ConfineToWorkDir on, a link that resolves outside the allowed set is not
// entered. That is the same fence every other tool's path check applies: a
// poisoned repository's `resources -> /etc` must not become readable just because
// the model asked glob or grep instead of read. With the fence off, any target
// is fine — that is the "project with a link to another disk" layout the fence
// exists to allow.
func (e Env) walkOptions(relBase string) symwalk.Options {
	opts := symwalk.Options{Base: relBase}
	if !e.ConfineToWorkDir {
		return opts
	}
	reals := realAllowed(e.allowedPaths())
	opts.CanEnter = func(realPath string) bool { return withinAny(reals, realPath) }
	return opts
}

// realAllowed resolves each allowed entry the same way a candidate is resolved:
// absolute, then symlinks followed on the deepest existing prefix.
//
// The result is INDEX-ALIGNED with the input (one output per input, in order):
// pathAllowed pairs the raw and the resolved form of the same entry, so a
// dropped element here would silently compare one entry against another's
// resolved path. An entry that cannot be resolved keeps its cleaned absolute
// form — a missing path still fences (nothing is inside it) rather than
// silently disabling the check.
func realAllowed(paths []string) []string {
	out := make([]string, 0, len(paths))
	for _, p := range paths {
		abs := p
		if a, err := filepath.Abs(p); err == nil {
			abs = a
		}
		abs = filepath.Clean(abs)
		if resolved, evalErr := filepath.EvalSymlinks(abs); evalErr == nil {
			out = append(out, resolved)
			continue
		}
		// Follow symlinks on the deepest existing ancestor (the entry may not
		// exist yet), which is what keeps a symlinked data directory usable.
		if resolved, resErr := resolveExistingPrefix(abs); resErr == nil && resolved != "" {
			out = append(out, resolved)
			continue
		}
		out = append(out, abs)
	}
	return out
}

// pathAllowed reports whether candidate is inside the allowed set: inside any
// entry that names a directory, or exactly equal to an entry that names a file.
//
// absPaths is the cleaned absolute form of the set, realPaths their
// symlink-resolved form (index-aligned, from realAllowed). BOTH must hold, for
// the SAME entry: the raw form catches the obvious escape, the resolved form
// catches one that only appears after following a symlink (root/resources ->
// /etc makes root/resources/secret.txt look inside while it is not).
//
// Testing the two independently ("either one is inside") was the first version
// and it let a symlink escape straight through: the raw check said "inside
// root" and returned true before the resolved check ran.
func pathAllowed(absPaths, realPaths []string, candidate, resolved string) bool {
	for i := range absPaths {
		if !isWithin(absPaths[i], candidate) {
			continue
		}
		if i >= len(realPaths) || !isWithin(realPaths[i], resolved) {
			continue
		}
		return true
	}
	return false
}

// withinAny reports whether p is at or inside any root.
func withinAny(roots []string, p string) bool {
	for _, r := range roots {
		if isWithin(r, p) {
			return true
		}
	}
	return false
}

// resolvePathIn turns a caller-supplied path into an absolute path that is
// guaranteed to be inside one of allowed (when that list is non-empty), and
// always inside root.
//
// It deliberately does NOT use filepath-securejoin (an indirect dependency
// today): the check needed here is "after cleaning, is this still under an
// allowed entry", and doing it explicitly keeps the failure mode visible in this
// file instead of behind a library call.
//
// Both the allowed entries AND the candidate are compared in their
// symlink-resolved form. Comparing a raw root against a resolved candidate is
// what broke the whole sandbox when the working directory itself is a link
// (macOS "/tmp", "~/work/proj -> /data/proj"): every path then resolved to
// somewhere outside the raw root string, so read/write/edit/glob/grep all
// failed with "outside the working directory" and nothing the user could do
// made it work.
//
// The escape check is unaffected: a symlink escaping the set is caught by
// resolving the DEEPEST EXISTING ancestor and re-checking containment against
// the resolved entries — a write to root/link/new.txt where link points at
// /etc still fails even though the final component does not exist yet.
func resolvePathIn(root string, allowed []string, p string) (string, error) {
	if strings.TrimSpace(p) == "" {
		return "", fmt.Errorf("path is required")
	}
	if root == "" && len(allowed) == 0 {
		return "", fmt.Errorf("no working directory is set for this turn")
	}
	// Relative paths resolve against root ONLY. AllowedPaths widens what an
	// absolute path may reach; it does not add a second base for relative ones
	// (two bases would make "src/x.go" ambiguous).
	absRoot := root
	if absRoot != "" {
		abs, err := filepath.Abs(absRoot)
		if err != nil {
			return "", fmt.Errorf("resolve working directory: %w", err)
		}
		absRoot = abs
	}

	candidate := p
	if !filepath.IsAbs(candidate) {
		if absRoot == "" {
			return "", fmt.Errorf("no working directory is set for this turn, so a relative path cannot be resolved")
		}
		candidate = filepath.Join(absRoot, candidate)
	}
	candidate = filepath.Clean(candidate)

	// The allowed entries: AllowedPaths when set, otherwise root alone.
	entries := allowed
	if len(entries) == 0 {
		if absRoot == "" {
			return "", fmt.Errorf("no working directory is set for this turn")
		}
		entries = []string{absRoot}
	}
	absEntries := absAllowedEntries(absRoot, entries)

	// Re-check after following the deepest existing ancestor's symlinks.
	resolved, err := resolveExistingPrefix(candidate)
	if err != nil {
		return "", err
	}
	if !pathAllowed(absEntries, realAllowed(absEntries), candidate, resolved) {
		// A single allowed entry IS the working directory, and the sentence says
		// so (that is what users read and what the tests pin). Only when the set
		// is genuinely wider does the message have to talk about a set.
		if len(absEntries) == 1 {
			return "", fmt.Errorf("path %q is outside the working directory (%s)", p, absEntries[0])
		}
		return "", fmt.Errorf("path %q is outside the allowed directories (%s)", p, strings.Join(absEntries, ", "))
	}
	return candidate, nil
}

// absAllowedEntries makes each AllowedPaths entry absolute.
//
// A relative entry means "relative to root", same as a path argument would. The
// result keeps ONE ELEMENT PER INPUT (blank ones resolved to "") because
// realAllowed is index-aligned with it and pathAllowed pairs the two by index.
func absAllowedEntries(absRoot string, entries []string) []string {
	absEntries := make([]string, 0, len(entries))
	for _, e := range entries {
		switch {
		case strings.TrimSpace(e) == "":
			absEntries = append(absEntries, "")
		case filepath.IsAbs(e):
			absEntries = append(absEntries, filepath.Clean(e))
		case absRoot != "":
			absEntries = append(absEntries, filepath.Clean(filepath.Join(absRoot, e)))
		default:
			absEntries = append(absEntries, "")
		}
	}
	return absEntries
}

// resolvePath is the single-directory form of resolvePathIn, kept for the
// existing tests and for callers that have exactly one directory to allow.
func resolvePath(root, p string) (string, error) {
	return resolvePathIn(root, nil, p)
}

// resolveAnywhere is resolvePath without the fence: the path is still made
// absolute (relative paths stay relative to the working directory, so "src/x.go"
// means the same thing either way) and cleaned, but containment is not checked.
//
// The containment re-check is skipped too, which is the point: a symlink inside
// the project that points at another directory is a legitimate layout once the
// fence is off.
func resolveAnywhere(root, p string) (string, error) {
	if strings.TrimSpace(p) == "" {
		return "", fmt.Errorf("path is required")
	}
	if filepath.IsAbs(p) {
		return filepath.Clean(p), nil
	}
	if root == "" {
		return "", fmt.Errorf("no working directory is set for this turn, so a relative path cannot be resolved")
	}
	absRoot, err := filepath.Abs(root)
	if err != nil {
		return "", fmt.Errorf("resolve working directory: %w", err)
	}
	return filepath.Clean(filepath.Join(absRoot, p)), nil
}

// isWithin reports whether child is root or inside it.
func isWithin(root, child string) bool {
	rel, err := filepath.Rel(root, child)
	if err != nil {
		return false
	}
	if rel == "." {
		return true
	}
	// ".." or a leading ".."+separator means the child escaped.
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// resolveExistingPrefix follows symlinks on the deepest existing ancestor of p
// and re-appends the non-existent remainder.
//
// This is what makes a write through a symlinked directory safe: p itself does
// not exist yet, but the directory it would be created in does, and that
// directory may be a link pointing outside root.
func resolveExistingPrefix(p string) (string, error) {
	var missing []string
	cur := p
	for {
		resolved, err := filepath.EvalSymlinks(cur)
		if err == nil {
			// Rebuild the tail onto the resolved ancestor.
			for i := len(missing) - 1; i >= 0; i-- {
				resolved = filepath.Join(resolved, missing[i])
			}
			return resolved, nil
		}
		if !os.IsNotExist(err) {
			return "", fmt.Errorf("resolve path: %w", err)
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			// Reached the filesystem root without finding an existing ancestor.
			return p, nil
		}
		missing = append(missing, filepath.Base(cur))
		cur = parent
	}
}

// decodeArgs unmarshals tool arguments, tolerating an empty payload.
func decodeArgs(raw json.RawMessage, dst any) error {
	if len(raw) == 0 {
		return fmt.Errorf("no arguments were provided")
	}
	if err := json.Unmarshal(raw, dst); err != nil {
		return fmt.Errorf("arguments are not valid JSON for this tool: %w", err)
	}
	return nil
}

// All returns the tools enabled by a capability set, in a stable order.
//
// The mapping lives here so "which capability enables which tool" has exactly
// one definition. A caller that granted exec but forgot to register Bash would
// otherwise produce an agent that thinks it can run commands and cannot.
func All(fsRead, fsWrite, exec bool) []Tool {
	var out []Tool
	if fsRead {
		out = append(out, ReadTool{}, GlobTool{}, GrepTool{})
	}
	if fsWrite {
		out = append(out, WriteTool{}, EditTool{})
	}
	if exec {
		out = append(out, BashTool{})
	}
	return out
}
