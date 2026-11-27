package codebuddy

import (
	"bufio"
	"encoding/json"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	acp "github.com/coder/acp-go-sdk"

	"clawbench/internal/model"
)

// ---------------------------------------------------------------------------
// On-disk ListSessions for CodeBuddy.
//
// CodeBuddy's ACP implementation does NOT support the session/list RPC
// (SessionCapabilities.List=false; calling session/list returns
// "-32601 Method not found"). However, every CodeBuddy session is persisted
// as a JSONL file on disk at ~/.codebuddy/projects/<project-slug>/<uuid>.jsonl.
// The UUID in the filename IS the ACP session ID (verified empirically), and
// each JSONL record carries the authoritative absolute cwd and ai-title.
//
// We scan these files to enumerate sessions as a fallback, mapping each to an
// acp.SessionInfo so the @resume drawer works for CodeBuddy too.
// ---------------------------------------------------------------------------

// codebuddyDiskSession is a parsed session from a CodeBuddy JSONL file.
type codebuddyDiskSession struct {
	SessionID   string
	Cwd         string
	Title       string
	UpdatedAtMs int64
}

// codebuddyJSONLRecord is a single line in a CodeBuddy session JSONL file.
type codebuddyJSONLRecord struct {
	Type      string          `json:"type"`
	SessionID string          `json:"sessionId"`
	Cwd       string          `json:"cwd"`
	AITitle   string          `json:"aiTitle"`
	Timestamp int64           `json:"timestamp"`
	Role      string          `json:"role"`
	Content   json.RawMessage `json:"content"`
}

// listCodebuddySessionsFromDisk is the ai.ListSessionsFromDiskFn implementation
// for CodeBuddy. It scans ~/.codebuddy/projects for session JSONL files.
//
// When cwd (the current project root) is non-empty, the scan is scoped to the
// single project directory whose slug derives from cwd. This avoids walking the
// entire ~/.codebuddy/projects tree on every request — only the current
// project's sessions are returned (matching what the frontend displays, which
// filters by project root).
func listCodebuddySessionsFromDisk(agent *model.Agent, cwd string) ([]acp.SessionInfo, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}
	projectsDir := filepath.Join(home, ".codebuddy", "projects")

	disks := scanCodebuddyProjectsScoped(projectsDir, cwd)
	sessions := convertDiskSessions(disks)
	slog.Info("codebuddy on-disk ListSessions", "found", len(sessions), "cwd", cwd, "scoped", cwd != "")
	return sessions, nil
}

// scanCodebuddyProjectsScoped scans the given CodeBuddy projects directory. If
// cwd is non-empty, only the project directory whose slug derives from cwd is
// scanned; otherwise the whole projects tree is walked.
func scanCodebuddyProjectsScoped(projectsDir, cwd string) []codebuddyDiskSession {
	if cwd != "" {
		projectDir := filepath.Join(projectsDir, cwdToCodebuddySlug(cwd))
		return scanCodebuddySessionsDir(projectDir)
	}
	return scanCodebuddySessionsDir(projectsDir)
}

// scanCodebuddyProjectDir scans the project directory for the given cwd under
// a CodeBuddy home directory. Used by tests to avoid touching the real home.
func scanCodebuddyProjectDir(home, cwd string) []codebuddyDiskSession {
	return scanCodebuddyProjectsScoped(filepath.Join(home, "projects"), cwd)
}

// CodeBuddy derives the project directory name with compressWorkspacePathName()
// in its CLI (dist/codebuddy-headless.js):
//
//	normalizeWorkspacePathBase(p) =
//	  p.replace(/[/\\:]/g, "-").replace(/^-+/, "").replace(/-+$/, "").replace(/-+/g, "-")
//
// and a normalized name longer than 255 bytes is cut to 180 bytes on a code
// point boundary, then suffixed with "-<djb2 base36 of the full name>".
//
// Every step matters. On Windows both the drive colon and the backslash
// separators become "-", and the resulting run collapses: "C:\Users" →
// "C-Users", NOT "C--Users" (which is what Claude Code uses). A Unix-only
// "/"→"-" transform yields a directory name that does not exist at all on
// Windows, so the resume drawer scans zero sessions.
const (
	codebuddySlugMaxBytes  = 255
	codebuddySlugKeepBytes = 180
)

// cwdToCodebuddySlug derives CodeBuddy's project directory name from an
// absolute path. CodeBuddy stores sessions under
//
//	~/.codebuddy/projects/<slug>/<uuid>.jsonl
//
// E.g.
//
//	/home/xulongzhe/projects/clawbench → home-xulongzhe-projects-clawbench
//	C:\Users\lee\projects\demo         → C-Users-lee-projects-demo
//
// The caller passes an already absolute, symlink-resolved cwd
// (model.NormalizeProjectPath), which matches the realpathSync() input the CLI
// uses before compressing.
func cwdToCodebuddySlug(cwd string) string {
	slug := normalizeCodebuddySlugBase(cwd)
	if len(slug) <= codebuddySlugMaxBytes {
		return slug
	}
	return truncateToByteLimitOnCodePoint(slug, codebuddySlugKeepBytes) + "-" + djb2Base36(slug)
}

// normalizeCodebuddySlugBase mirrors the CLI's normalizeWorkspacePathBase:
// "/", "\" and ":" become "-", then leading/trailing dashes are dropped and
// runs of dashes collapse to a single one.
func normalizeCodebuddySlugBase(p string) string {
	replaced := strings.NewReplacer("/", "-", `\`, "-", ":", "-").Replace(p)
	replaced = strings.TrimLeft(replaced, "-")
	replaced = strings.TrimRight(replaced, "-")
	for strings.Contains(replaced, "--") {
		replaced = strings.ReplaceAll(replaced, "--", "-")
	}
	return replaced
}

// truncateToByteLimitOnCodePoint cuts s at the last code point that keeps the
// UTF-8 byte length within limit, so a multi-byte character is never split.
func truncateToByteLimitOnCodePoint(s string, limit int) string {
	used, cut := 0, 0
	for cut < len(s) {
		_, size := utf8.DecodeRuneInString(s[cut:])
		if used+size > limit {
			break
		}
		used += size
		cut += size
	}
	return s[:cut]
}

// djb2Base36 is the CLI's hash suffix for over-long directory names.
func djb2Base36(s string) string {
	const digits = "0123456789abcdefghijklmnopqrstuvwxyz"
	h := uint32(5381)
	for i := range len(s) {
		h = 33*h ^ uint32(s[i])
	}
	if h == 0 {
		return "0"
	}
	var buf [7]byte // uint32 in base36 is at most 7 chars
	i := len(buf)
	for h > 0 {
		i--
		buf[i] = digits[h%36]
		h /= 36
	}
	return string(buf[i:])
}

// convertDiskSessions maps parsed disk sessions to acp.SessionInfo values,
// producing an ISO-8601 UpdatedAt (RFC3339 UTC) that the frontend's
// new Date() can parse, and a Title pointer.
func convertDiskSessions(disks []codebuddyDiskSession) []acp.SessionInfo {
	sessions := make([]acp.SessionInfo, 0, len(disks))
	for _, d := range disks {
		title := d.Title
		var updatedAt *string
		if d.UpdatedAtMs > 0 {
			s := time.UnixMilli(d.UpdatedAtMs).UTC().Format(time.RFC3339)
			updatedAt = &s
		}
		sessions = append(sessions, acp.SessionInfo{
			SessionId: acp.SessionId(d.SessionID),
			Cwd:       d.Cwd,
			Title:     &title,
			UpdatedAt: updatedAt,
		})
	}
	return sessions
}

// scanCodebuddySessionsDir scans a CodeBuddy projects directory tree for
// session JSONL files and parses each into a codebuddyDiskSession.
//
// CodeBuddy's on-disk layout is two levels deep:
//
//	~/.codebuddy/projects/<project-slug>/<session-uuid>.jsonl
//
// so we walk recursively. Sub-directories named "subagents" are skipped — they
// hold sub-agent (delegated task) sessions named agent-<hash>.jsonl, which are
// NOT top-level sessions and cannot be resumed via LoadSession. Non-JSONL
// files, corrupt files, and files missing a cwd are also skipped. Returns
// sessions sorted by most-recent-updated first.
func scanCodebuddySessionsDir(dir string) []codebuddyDiskSession {
	var sessions []codebuddyDiskSession
	_ = filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return nil //nolint:nilerr // skip unreadable entries
		}
		if d.IsDir() {
			if d.Name() == "subagents" {
				return filepath.SkipDir // sub-agent sessions are not resumable top-level sessions
			}
			return nil
		}
		if !strings.HasSuffix(d.Name(), ".jsonl") {
			return nil
		}
		sessionID := strings.TrimSuffix(d.Name(), ".jsonl")
		s, ok := parseCodebuddyJSONL(path)
		if !ok {
			return nil
		}
		s.SessionID = sessionID
		sessions = append(sessions, s)
		return nil
	})

	sortSessionsByUpdatedAtDesc(sessions)
	return sessions
}

// parseCodebuddyJSONL reads one CodeBuddy session JSONL file and extracts the
// authoritative cwd, title (from ai-title), and latest timestamp. Returns ok=false
// if the file cannot be parsed or carries no cwd.
func parseCodebuddyJSONL(path string) (codebuddyDiskSession, bool) {
	f, err := os.Open(path)
	if err != nil {
		return codebuddyDiskSession{}, false
	}
	defer func() { _ = f.Close() }()

	var s codebuddyDiskSession
	scanner := bufio.NewScanner(f)
	buf := make([]byte, 0, 64*1024)
	scanner.Buffer(buf, 4*1024*1024)

	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var rec codebuddyJSONLRecord
		if err := json.Unmarshal([]byte(line), &rec); err != nil {
			continue // skip malformed records
		}
		if rec.Cwd != "" && s.Cwd == "" {
			s.Cwd = rec.Cwd
		}
		if rec.Type == "ai-title" && rec.AITitle != "" {
			s.Title = rec.AITitle
		}
		if rec.Timestamp > s.UpdatedAtMs {
			s.UpdatedAtMs = rec.Timestamp
		}
	}

	if err := scanner.Err(); err != nil {
		slog.Warn("codebuddy on-disk ListSessions: scan error", "path", path, "error", err)
	}
	if s.Cwd == "" {
		return codebuddyDiskSession{}, false
	}
	return s, true
}

// sortSessionsByUpdatedAtDesc sorts sessions most-recently-updated first.
// Sessions without a timestamp sort last.
func sortSessionsByUpdatedAtDesc(sessions []codebuddyDiskSession) {
	for i := 1; i < len(sessions); i++ {
		for j := i; j > 0; j-- {
			if sessions[j].UpdatedAtMs > sessions[j-1].UpdatedAtMs {
				sessions[j], sessions[j-1] = sessions[j-1], sessions[j]
			} else {
				break
			}
		}
	}
}

// scanCodebuddySessionsFromHome scans a given home directory's
// ~/codebuddy/projects layout. Used by tests to avoid touching the real home.
func scanCodebuddySessionsFromHome(home string) []codebuddyDiskSession {
	return scanCodebuddySessionsDir(filepath.Join(home, "projects"))
}
