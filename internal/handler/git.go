//nolint:goconst,noctx,gosec // JSON response field names are domain strings; git CLI uses exec.Command without context (args validated by isValidGitSHA/isValidGitRefName)
package handler

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"clawbench/internal/model"
	"clawbench/internal/platform"
)

// unescapeGitPath decodes git's C-style octal escape sequences in quoted paths.
// Git wraps paths containing non-ASCII or special characters in double quotes
// and replaces each non-ASCII byte with \NNN (octal). For example:
//
//	"\350\256\276\350\256\241.md" → "设计.md"
//
// If the path is not quoted, it is returned unchanged.
func unescapeGitPath(path string) string {
	if len(path) < 2 || path[0] != '"' || path[len(path)-1] != '"' {
		return path
	}
	// Strip surrounding quotes
	inner := path[1 : len(path)-1]

	var buf strings.Builder
	buf.Grow(len(inner))
	i := 0
	for i < len(inner) {
		if inner[i] == '\\' && i+3 < len(inner) {
			// Try to parse \NNN as octal byte value
			b, ok := parseOctalByte(inner[i+1 : i+4])
			if ok {
				buf.WriteByte(b)
				i += 4
				continue
			}
		}
		buf.WriteByte(inner[i])
		i++
	}
	return buf.String()
}

// parseOctalByte parses a 3-digit octal string into a byte.
// Returns false if s is not exactly 3 octal digits.
func parseOctalByte(s string) (byte, bool) {
	if len(s) != 3 {
		return 0, false
	}
	var n byte
	for i := range 3 {
		ch := s[i]
		if ch < '0' || ch > '7' {
			return 0, false
		}
		n = n*8 + (ch - '0')
	}
	return n, true
}

// validGitSHA matches a hex commit SHA (6-40 hex chars, abbreviated or full).
// Prevents argument injection where a malicious SHA starting with "-" could be
// interpreted as a git flag. (ISS-132)
var validGitSHA = regexp.MustCompile(`^[0-9a-f]{6,40}$`)

// isValidGitRefName checks that a git ref name (branch/tag) is safe to pass
// as a CLI argument. Only allows characters valid in git ref names:
// alphanumeric, dot, slash, underscore, hyphen (not leading).
// Tightened from the original permissive regex to prevent shell metacharacters
// like `\`, `;`, `|`, `$`, backticks, `!` from passing validation. (ISS-179)
var validGitRefName = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9./_-]*$`)

// isValidGitSHA returns true if s looks like a valid hex commit SHA.
// Also accepts "HEAD" which is a safe git ref used for working tree diffs.
func isValidGitSHA(s string) bool {
	if s == "HEAD" {
		return true
	}
	return validGitSHA.MatchString(s)
}

// isValidGitRefName returns true if s is safe to pass as a git ref name argument.
func isValidGitRefName(s string) bool {
	return validGitRefName.MatchString(s)
}

// commitInfo represents a git commit in API responses.
type commitInfo struct {
	SHA     string   `json:"sha"`
	Parents []string `json:"parents"` // parent commit SHAs (empty for initial commit, 2+ for merge)
	Msg     string   `json:"msg"`
	Date    string   `json:"date"`
	Author  string   `json:"author"`
	Refs    []string `json:"refs"` // branch/tag names decorating this commit
}

// parseGitLog parses git log output (format: %H|%P|%s|%ad|%an%d) into commitInfo slice.
// %P gives space-separated parent SHAs, %d gives decoration refs like " (HEAD -> main)".
func parseGitLog(output string) []commitInfo {
	var commits []commitInfo
	for _, line := range strings.Split(strings.TrimSpace(output), "\n") {
		if line == "" {
			continue
		}
		// Split into 5 parts: SHA, parents, subject, date, author+refs
		parts := strings.SplitN(line, "|", 5)
		if len(parts) < 5 {
			// Need all 5 parts: SHA, parents, subject, date, author+refs
			continue
		}

		// Parse parents (space-separated, may be empty for root commit)
		var parents []string
		if p := strings.TrimSpace(parts[1]); p != "" {
			parents = strings.Fields(p)
		}

		// The last part contains "author<optional refs>"
		// refs from %d appear as " (HEAD -> main, tag: v1.0)" appended after author
		authorAndRefs := parts[4]
		var author string
		var refs []string
		if idx := strings.LastIndex(authorAndRefs, " ("); idx >= 0 {
			author = strings.TrimSpace(authorAndRefs[:idx])
			refs = parseDecorateRefs(authorAndRefs[idx:])
		} else {
			author = strings.TrimSpace(authorAndRefs)
		}

		commits = append(commits, commitInfo{
			SHA:     parts[0],
			Parents: parents,
			Msg:     parts[2],
			Date:    parts[3],
			Author:  author,
			Refs:    refs,
		})
	}
	return commits
}

// into a clean list of ref names.
func parseDecorateRefs(s string) []string {
	s = strings.TrimSpace(s)
	if len(s) < 2 || s[0] != '(' || s[len(s)-1] != ')' {
		return nil
	}
	s = s[1 : len(s)-1] // strip parens

	var refs []string
	for _, part := range strings.Split(s, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		// Skip "HEAD -> " prefix, keep the branch name it points to
		if strings.HasPrefix(part, "HEAD -> ") {
			refs = append(refs, "HEAD")
			part = strings.TrimPrefix(part, "HEAD -> ")
		}
		// Remote-tracking refs are already excluded by --decorate-refs-exclude,
		// so no need to filter by "/" here. This preserves local branches
		// with slashes like "feature/login".
		if strings.HasPrefix(part, "tag: ") {
			refs = append(refs, part) // keep "tag: v1.0" format
		} else if part != "" {
			refs = append(refs, part)
		}
	}
	return refs
}

// isGitRepo checks if the given path is inside a git repository.
func isGitRepo(projectPath string) bool {
	cmd := exec.Command("git", "rev-parse", "--is-inside-work-tree")
	platform.HideWindow(cmd)
	cmd.Dir = projectPath
	_, err := cmd.Output()
	return err == nil
}

// projectHistoryCache caches git log results to avoid re-running the
// (previously slow) git log --shortstat for the same project history page.
// Keyed by project path + skip offset + current HEAD sha, so any commit or
// branch change automatically invalidates stale entries.
var projectHistoryCache = struct {
	sync.Mutex
	entries map[string]projectHistoryCacheEntry
}{entries: make(map[string]projectHistoryCacheEntry)}

type projectHistoryCacheEntry struct {
	commits  []commitInfo
	hasMore  bool
	loadedAt time.Time
}

const projectHistoryCacheTTL = 30 * time.Second

// projectHistoryHeadSHA returns the current HEAD sha for the project, used as
// part of the cache key. Returns "" if HEAD cannot be resolved (e.g. empty repo).
func projectHistoryHeadSHA(projectPath string) string {
	cmd := exec.Command("git", "rev-parse", "HEAD")
	platform.HideWindow(cmd)
	cmd.Dir = projectPath
	output, err := cmd.Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(output))
}

// resolveRefCommit resolves a local branch name to the commit it points at.
// An empty ref resolves HEAD. The caller passes the returned SHA to git log, so
// the history of a branch can be read without checking it out.
//
// The name is prefixed with refs/heads/ before being handed to git: that
// restricts the parameter to local branches (tags and SHAs are rejected, which
// is what the branch picker offers) and makes a name that starts with "-"
// impossible to be parsed as an option.
func resolveRefCommit(projectPath, ref string) (string, error) {
	if ref == "" {
		sha := projectHistoryHeadSHA(projectPath)
		if sha == "" {
			return "", fmt.Errorf("cannot resolve HEAD")
		}
		return sha, nil
	}
	cmd := exec.Command("git", "rev-parse", "--verify", "--quiet", "refs/heads/"+ref+"^{commit}")
	platform.HideWindow(cmd)
	cmd.Dir = projectPath
	output, err := cmd.Output()
	if err != nil {
		return "", err
	}
	sha := strings.TrimSpace(string(output))
	if sha == "" {
		return "", fmt.Errorf("git rev-parse returned no commit for %q", ref)
	}
	return sha, nil
}

// getProjectHistory returns the project commit history (optionally skipping N
// commits), using a TTL cache keyed by (projectPath, skip, resolved commit).
// The key holds the resolved commit rather than a branch name, so two branches
// pointing at the same commit share one entry and a branch that moved misses
// the cache automatically.
func getProjectHistory(projectPath string, skip int, refSHA string) ([]commitInfo, bool) {
	// Read the configured page size at request time: it is a hot setting, and
	// the value is part of the cache key so a change cannot serve a page of the
	// old size for the next 30 seconds.
	pageSize := model.ConfigInstance.GitHistory.PageSize
	if pageSize <= 0 {
		pageSize = 30
	}
	key := fmt.Sprintf("%s|%d|%s|%d", projectPath, skip, refSHA, pageSize)

	projectHistoryCache.Lock()
	if e, ok := projectHistoryCache.entries[key]; ok && time.Since(e.loadedAt) < projectHistoryCacheTTL {
		projectHistoryCache.Unlock()
		return e.commits, e.hasMore
	}
	projectHistoryCache.Unlock()

	// git log for entire project, with optional skip
	// Format: SHA|parents|subject|date|author+refs
	// --topo-order ensures branches display contiguously
	// --decorate-refs-exclude hides remote-tracking refs
	logArgs := []string{"log", "--format=%H|%P|%s|%ad|%an%d", "--date=iso-strict", "--topo-order", "--decorate-refs-exclude=refs/remotes", fmt.Sprintf("-%d", pageSize)}
	if skip > 0 {
		logArgs = append(logArgs, "--skip", fmt.Sprintf("%d", skip))
	}
	// Walk from the resolved commit instead of the implicit HEAD so a branch
	// other than the checked-out one can be browsed. An empty repo resolves to
	// no commit at all, in which case the implicit HEAD (which also fails) keeps
	// the previous empty-result behavior.
	if refSHA != "" {
		logArgs = append(logArgs, refSHA)
	}
	cmd := exec.Command("git", logArgs...)
	platform.HideWindow(cmd)
	cmd.Dir = projectPath
	output, _ := cmd.CombinedOutput()

	commits := parseGitLog(string(output))
	hasMore := len(commits) == pageSize

	projectHistoryCache.Lock()
	if len(projectHistoryCache.entries) >= 100 {
		// Evict expired entries first; if still full, drop oldest.
		now := time.Now()
		for k, v := range projectHistoryCache.entries {
			if now.Sub(v.loadedAt) >= projectHistoryCacheTTL {
				delete(projectHistoryCache.entries, k)
			}
		}
		if len(projectHistoryCache.entries) >= 100 {
			var oldestKey string
			var oldest time.Time
			for k, v := range projectHistoryCache.entries {
				if oldestKey == "" || v.loadedAt.Before(oldest) {
					oldestKey, oldest = k, v.loadedAt
				}
			}
			if oldestKey != "" {
				delete(projectHistoryCache.entries, oldestKey)
			}
		}
	}
	projectHistoryCache.entries[key] = projectHistoryCacheEntry{commits: commits, hasMore: hasMore, loadedAt: time.Now()}
	projectHistoryCache.Unlock()

	return commits, hasMore
}

// ServeGitProjectHistory returns commit history for the entire project.
// Supports pagination via ?skip=N (skips N commits).
//
// ?ref=<branch> reads the history of that local branch instead of the checked
// out one. It is a read-only view: nothing is checked out, the working tree is
// untouched, and the branch does not even have to be the current one.
func ServeGitProjectHistory(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodGet) {
		return
	}
	projectPath, ok := requireGitRoot(w, r)
	if !ok {
		return
	}

	if !isGitRepo(projectPath) {
		writeJSON(w, http.StatusOK, map[string]interface{}{
			"isGit":   false,
			"commits": []interface{}{},
			"hasMore": false,
		})
		return
	}

	skip := 0
	if s := r.URL.Query().Get("skip"); s != "" {
		_, _ = fmt.Sscanf(s, "%d", &skip)
	}

	ref := r.URL.Query().Get("ref")
	if ref != "" && !isValidGitRefName(ref) {
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "UnknownBranch")
		return
	}
	refSHA, err := resolveRefCommit(projectPath, ref)
	if err != nil && ref != "" {
		// A branch that disappeared between listing and loading is a stale
		// client view, not a server failure — say so instead of returning an
		// empty history that looks like "this branch has no commits".
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "UnknownBranch")
		return
	}

	commits, hasMore := getProjectHistory(projectPath, skip, refSHA)

	writeJSON(w, http.StatusOK, map[string]interface{}{
		"isGit":   true,
		"commits": commits,
		"hasMore": hasMore,
	})
}

// ServeGitBranch returns the current branch name for the project.
// DELETE /api/git/branch deletes a local branch.
func ServeGitBranch(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodDelete {
		serveGitDeleteBranch(w, r)
		return
	}
	if !requireMethod(w, r, http.MethodGet) {
		return
	}
	projectPath, ok := requireGitRoot(w, r)
	if !ok {
		return
	}

	if !isGitRepo(projectPath) {
		writeJSON(w, http.StatusOK, map[string]interface{}{
			"isGit":  false,
			"branch": "",
			"head":   "",
			"dirty":  false,
		})
		return
	}

	cmd := exec.Command("git", "rev-parse", "--abbrev-ref", "HEAD")
	platform.HideWindow(cmd)
	cmd.Dir = projectPath
	output, err := cmd.Output()
	branch := ""
	if err == nil {
		branch = strings.TrimSpace(string(output))
	}
	// Orphan branch (no commits): rev-parse --abbrev-ref HEAD fails,
	// but symbolic-ref --short HEAD can still read the branch name.
	if branch == "" {
		srCmd := exec.Command("git", "symbolic-ref", "--short", "HEAD")
		platform.HideWindow(srCmd)
		srCmd.Dir = projectPath
		srOutput, srErr := srCmd.Output()
		if srErr == nil {
			branch = strings.TrimSpace(string(srOutput))
		}
	}

	headSHA := ""
	revCmd := exec.Command("git", "rev-parse", "HEAD")
	platform.HideWindow(revCmd)
	shaOutput, shaErr := revCmd.Output()
	if shaErr == nil {
		headSHA = strings.TrimSpace(string(shaOutput))
	}

	// Use git status --porcelain to get both dirty status and change count
	// (more efficient than separate git diff --quiet HEAD)
	dirty := false
	changeCount := 0
	statusCmd := exec.Command("git", "status", "--porcelain")
	platform.HideWindow(statusCmd)
	statusCmd.Dir = projectPath
	statusOutput, _ := statusCmd.CombinedOutput()
	trimmed := strings.TrimSpace(string(statusOutput))
	if trimmed != "" {
		dirty = true
		changeCount = strings.Count(trimmed, "\n") + 1
	}

	writeJSON(w, http.StatusOK, map[string]interface{}{
		"isGit":       true,
		"branch":      branch,
		"head":        headSHA,
		"dirty":       dirty,
		"changeCount": changeCount,
	})
}

// gitDiff returns the diff for a file at a specific commit (or HEAD for working tree).
// For working tree diffs, it combines both staged and unstaged changes so that
// users see the complete picture of uncommitted modifications.
func gitDiff(projectPath, relPath, commit string) ([]byte, error) {
	if commit == "" || commit == "HEAD" {
		return workingTreeDiff(projectPath, relPath)
	}

	if parents := getCommitParents(projectPath, commit); len(parents) >= 2 {
		return mergeCommitDiff(projectPath, relPath, commit, parents)
	}

	// Use git show --format="" to get unified diff output. The bare "git show <commit>"
	// without --format="" can return raw blob content for added files without diff markers.
	// With --format="" (empty commit message format), git show produces proper unified diff
	// including @@ -0,0 +1,N @@ hunks for new files, and works for the initial commit too.
	cmd := exec.Command("git", "show", "--format=", commit, "--", relPath)
	platform.HideWindow(cmd)
	cmd.Dir = projectPath
	return cmd.CombinedOutput()
}

// workingTreeDiff returns the diff of one path against HEAD, covering both
// staged and unstaged changes so users see the complete picture of their
// uncommitted modifications. Untracked files diff against /dev/null.
func workingTreeDiff(projectPath, relPath string) ([]byte, error) {
	lsCmd := exec.Command("git", "ls-files", "--error-unmatch", relPath)
	platform.HideWindow(lsCmd)
	lsCmd.Dir = projectPath
	if _, lsErr := lsCmd.CombinedOutput(); lsErr != nil {
		// File is untracked: diff against /dev/null to show full content as added
		cmd := exec.Command("git", "diff", "--no-index", "/dev/null", relPath)
		platform.HideWindow(cmd)
		cmd.Dir = projectPath
		out, err := cmd.CombinedOutput()
		// git diff --no-index exits with code 1 when there are differences, which is not an error
		if err != nil && len(out) == 0 {
			return nil, err
		}
		return out, nil
	}

	// Staged changes (diff between HEAD and index)
	cmdCached := exec.Command("git", "diff", "--cached", "--", relPath)
	platform.HideWindow(cmdCached)
	cmdCached.Dir = projectPath
	cached, cachedErr := cmdCached.CombinedOutput()

	// Unstaged changes (diff between index and working tree)
	cmdUnstaged := exec.Command("git", "diff", "--", relPath)
	platform.HideWindow(cmdUnstaged)
	cmdUnstaged.Dir = projectPath
	unstaged, unstagedErr := cmdUnstaged.CombinedOutput()

	var combined []byte
	if cachedErr == nil && len(cached) > 0 {
		combined = append(combined, cached...)
	}
	if unstagedErr == nil && len(unstaged) > 0 {
		if len(combined) > 0 {
			combined = append(combined, '\n')
		}
		combined = append(combined, unstaged...)
	}

	if cachedErr != nil && unstagedErr != nil {
		return nil, cachedErr
	}
	return combined, nil
}

// mergeCommitDiff renders the diff of a merge commit against its parents.
//
// `git show` gives a combined diff for merges, which only renders the lines the
// merge itself decided (conflict resolutions). Every file the merge took
// verbatim from one side produces no output at all — and the commit file list
// still lists those files, so each one would open to an empty diff. Compare
// against each parent instead and keep the first non-empty result: for a clean
// merge exactly one parent differs, and for a real conflict resolution the first
// parent wins (same convention as `git show -m`).
func mergeCommitDiff(projectPath, relPath, commit string, parents []string) ([]byte, error) {
	for _, parent := range parents {
		parentCmd := exec.Command("git", "diff", parent, commit, "--", relPath)
		platform.HideWindow(parentCmd)
		parentCmd.Dir = projectPath
		out, err := parentCmd.CombinedOutput()
		if err != nil {
			continue
		}
		if strings.TrimSpace(string(out)) != "" {
			return out, nil
		}
	}
	return []byte{}, nil
}

// writeDiffResponse writes the diff response as JSON.
func writeDiffResponse(w http.ResponseWriter, output []byte, cmdErr error) {
	if cmdErr != nil && len(output) == 0 {
		writeJSON(w, http.StatusOK, map[string]interface{}{"diff": "", "empty": true})
		return
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{
		"diff":  string(output),
		"empty": strings.TrimSpace(string(output)) == "",
	})
}

// ServeGitFileDiff returns the diff for a specific file in a specific commit
// (comparing the commit vs its parent), or working tree diff if sha is "HEAD".
func ServeGitFileDiff(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodGet) {
		return
	}
	projectPath, ok := requireGitRoot(w, r)
	if !ok {
		return
	}
	if !isGitRepo(projectPath) {
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "NotAGitRepoShort")
		return
	}

	sha := r.URL.Query().Get("sha")
	filePath := r.URL.Query().Get("path")
	if sha == "" || filePath == "" {
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "MissingShaOrPath")
		return
	}
	if !isValidGitSHA(sha) {
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidSHA")
		return
	}

	if _, ok := validateAndResolvePath(w, r, projectPath, filePath); !ok {
		return
	}

	output, err := gitDiff(projectPath, filePath, sha)
	writeDiffResponse(w, output, err)
}

// ServeGitCommitFiles returns the list of files modified in a specific commit.
func ServeGitCommitFiles(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodGet) {
		return
	}
	projectPath, ok := requireGitRoot(w, r)
	if !ok {
		return
	}
	if !isGitRepo(projectPath) {
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "NotAGitRepoShort")
		return
	}

	sha := r.URL.Query().Get("sha")
	if sha == "" {
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "MissingSha")
		return
	}
	if !isValidGitSHA(sha) {
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidSHA")
		return
	}

	type fileInfo struct {
		Path string `json:"path"`
		Type string `json:"type"` // A=added, M=modified, D=deleted
	}

	// Detect merge commit by checking number of parents
	parents := getCommitParents(projectPath, sha)

	if len(parents) >= 2 {
		// Merge commit: show files grouped by which parent introduced them
		groups := buildMergeFileGroups(projectPath, sha, parents)
		writeJSON(w, http.StatusOK, groups)
		return
	}

	// Regular commit (or orphan): use diff-tree as before
	// -m splits merge commits so their diffs are shown (otherwise empty)
	// -c core.quotePath=false prevents octal escaping of non-ASCII paths
	cmd := exec.Command("git", "-c", "core.quotePath=false", "diff-tree", "-m", "--no-commit-id", "--name-status", "-r", sha)
	platform.HideWindow(cmd)
	cmd.Dir = projectPath
	output, err := cmd.CombinedOutput()

	var files []fileInfo
	if err == nil {
		for _, line := range strings.Split(strings.TrimSpace(string(output)), "\n") {
			if line == "" {
				continue
			}
			parts := strings.SplitN(line, "\t", 2)
			if len(parts) == 2 {
				files = append(files, fileInfo{
					Type: parts[0],
					Path: unescapeGitPath(parts[1]),
				})
			}
		}
	}
	if files == nil {
		files = []fileInfo{}
	}
	writeJSON(w, http.StatusOK, files)
}

// commitDetailFile is one changed path in a commit-detail response.
type commitDetailFile struct {
	Path    string `json:"path"`
	Type    string `json:"type"` // A=added, M=modified, D=deleted
	Added   int    `json:"added"`
	Deleted int    `json:"deleted"`
	// Binary files have no line counts — git prints "-" for both. The card
	// hides the numbers rather than claiming "0 added".
	Binary bool `json:"binary,omitempty"`
}

// commitDetail is everything the commit-hash popover shows, in one response.
type commitDetail struct {
	SHA     string             `json:"sha"`
	Subject string             `json:"subject"`
	Body    string             `json:"body"` // message minus the subject line
	Author  string             `json:"author"`
	Date    string             `json:"date"`
	Refs    []string           `json:"refs"`
	Parents []string           `json:"parents"`
	IsMerge bool               `json:"isMerge"`
	Files   []commitDetailFile `json:"files"`
	// TotalFiles counts every changed path, even past the cap on Files, so the
	// card can say "共 N 个文件" without shipping all of them.
	TotalFiles int `json:"totalFiles"`
	Added      int `json:"added"`
	Deleted    int `json:"deleted"`
}

// commitDetailFieldSep separates the fields of the single `git log` line.
// 0x1f (unit separator) never occurs in commit text, so a multi-line message
// body survives — the line format used by parseGitLog splits on "|" and would
// break on a body containing one.
const commitDetailFieldSep = "\x1f"

// maxCommitDetailFiles caps the file list shipped to the popover. A branch
// merge can touch thousands of paths; the card shows a handful and offers the
// full list through the history view.
const maxCommitDetailFiles = 200

// ServeGitCommitDetail returns one commit's metadata plus the files it changed,
// with per-file line counts.
//
// Separate from /api/git/verify-commits (which stays a cheap batched existence
// check for the annotation pass — a body per SHA there would be paid on every
// render) and from /api/git/commit-files (whose merge response is grouped by
// parent for the history view). The popover calls this once, when it opens.
func ServeGitCommitDetail(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodGet) {
		return
	}
	projectPath, ok := requireGitRoot(w, r)
	if !ok {
		return
	}
	if !isGitRepo(projectPath) {
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "NotAGitRepoShort")
		return
	}

	sha := r.URL.Query().Get("sha")
	if sha == "" {
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "MissingSha")
		return
	}
	if !isValidGitSHA(sha) {
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidSHA")
		return
	}

	detail, found := readCommitDetail(projectPath, sha)
	if !found {
		writeLocalizedErrorf(w, r, http.StatusNotFound, "CommitNotFound")
		return
	}
	writeJSON(w, http.StatusOK, detail)
}

// readCommitDetail reads one commit's metadata and its changed files.
// Returns false when the SHA does not resolve to a commit.
func readCommitDetail(projectPath, sha string) (commitDetail, bool) {
	format := strings.Join([]string{"%H", "%P", "%an", "%ad", "%s", "%b", "%d"}, commitDetailFieldSep)
	cmd := exec.Command("git", "-c", "core.quotePath=false", "log", "-1", "--date=iso-strict", "--format="+format, sha, "--")
	platform.HideWindow(cmd)
	cmd.Dir = projectPath
	output, err := cmd.Output()
	if err != nil {
		return commitDetail{}, false
	}
	parts := strings.SplitN(strings.TrimRight(string(output), "\n"), commitDetailFieldSep, 7)
	if len(parts) != 7 {
		return commitDetail{}, false
	}

	detail := commitDetail{
		SHA:     parts[0],
		Author:  parts[2],
		Date:    parts[3],
		Subject: parts[4],
		Body:    strings.TrimRight(parts[5], "\n"),
		Refs:    parseDecorateRefs(strings.TrimSpace(parts[6])),
	}
	if p := strings.TrimSpace(parts[1]); p != "" {
		detail.Parents = strings.Fields(p)
	}
	detail.IsMerge = len(detail.Parents) >= 2
	if detail.Refs == nil {
		detail.Refs = []string{}
	}

	files, total, added, deleted := readCommitFileCounts(projectPath, detail.SHA, detail.Parents)
	detail.Files = files
	detail.TotalFiles = total
	detail.Added = added
	detail.Deleted = deleted
	return detail, true
}

// readCommitFileCounts lists a commit's changed paths with per-file line
// counts, plus the totals over every path.
//
// A merge commit diffs against its FIRST parent: `git diff-tree` on a merge
// prints nothing (the change is the merge's, not a patch), and the first-parent
// view is what the history view and GitHub both show. Rename detection is off
// on purpose — a rename then arrives as an added + a deleted path, which keeps
// the two git commands below keyed by the same path.
func readCommitFileCounts(projectPath, sha string, parents []string) (files []commitDetailFile, total, added, deleted int) {
	statusArgs := []string{"-c", "core.quotePath=false"}
	numstatArgs := []string{"-c", "core.quotePath=false"}
	if len(parents) > 0 {
		statusArgs = append(statusArgs, "diff", "--name-status", parents[0], sha)
		numstatArgs = append(numstatArgs, "diff", "--numstat", parents[0], sha)
	} else {
		// Root commit: nothing to diff against, so diff-tree against the empty
		// tree via --root.
		statusArgs = append(statusArgs, "diff-tree", "--root", "-r", "--no-commit-id", "--name-status", sha)
		numstatArgs = append(numstatArgs, "diff-tree", "--root", "-r", "--no-commit-id", "--numstat", sha)
	}

	counts := make(map[string]commitDetailFile, 16)
	numstat := exec.Command("git", numstatArgs...)
	platform.HideWindow(numstat)
	numstat.Dir = projectPath
	if out, err := numstat.Output(); err == nil {
		for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
			fields := strings.Split(line, "\t")
			if len(fields) < 3 {
				continue
			}
			entry := commitDetailFile{Path: unescapeGitPath(fields[2])}
			// "-" for a text-unsupported (binary) file.
			if fields[0] == "-" || fields[1] == "-" {
				entry.Binary = true
			} else {
				entry.Added, _ = strconv.Atoi(fields[0])
				entry.Deleted, _ = strconv.Atoi(fields[1])
			}
			counts[entry.Path] = entry
		}
	}

	status := exec.Command("git", statusArgs...)
	platform.HideWindow(status)
	status.Dir = projectPath
	out, err := status.Output()
	if err != nil {
		return []commitDetailFile{}, 0, 0, 0
	}
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		if line == "" {
			continue
		}
		// "<status>\t<path>"; a rename/copy would add a second path, but
		// rename detection is off, so the last field is always the path.
		fields := strings.Split(line, "\t")
		if len(fields) < 2 {
			continue
		}
		path := unescapeGitPath(fields[len(fields)-1])
		entry, ok := counts[path]
		if !ok {
			// numstat and name-status disagree (e.g. a file only one of them
			// reports); keep the row, with zero counts.
			entry = commitDetailFile{Path: path}
		}
		entry.Type = strings.TrimSpace(fields[0])
		files = append(files, entry)
		total++
		added += entry.Added
		deleted += entry.Deleted
	}

	if files == nil {
		files = []commitDetailFile{}
	}
	if len(files) > maxCommitDetailFiles {
		files = files[:maxCommitDetailFiles]
	}
	return files, total, added, deleted
}

// getCommitParents returns the parent SHAs of a commit.
func getCommitParents(projectPath, sha string) []string {
	cmd := exec.Command("git", "cat-file", "-p", sha)
	platform.HideWindow(cmd)
	cmd.Dir = projectPath
	output, err := cmd.Output()
	if err != nil {
		return nil
	}
	var parents []string
	for _, line := range strings.Split(string(output), "\n") {
		if strings.HasPrefix(line, "parent ") {
			parents = append(parents, strings.TrimPrefix(line, "parent "))
		}
		if line == "" {
			break
		}
	}
	return parents
}

// mergeFileGroup represents a group of files introduced by one side of a merge.
type mergeFileGroup struct {
	Label string          `json:"label"`
	Files []mergeFileInfo `json:"files"`
}

type mergeFileInfo struct {
	Path string `json:"path"`
	Type string `json:"type"`
}

// buildMergeFileGroups computes per-parent file groups for a merge commit.
// Files changed by both parents are assigned to parent1 (the current branch).
func buildMergeFileGroups(projectPath, sha string, parents []string) map[string]interface{} { //nolint:gocognit // complex merge analysis
	// Get merge-base between first two parents
	cmd := exec.Command("git", "merge-base", parents[0], parents[1])
	platform.HideWindow(cmd)
	cmd.Dir = projectPath
	output, err := cmd.Output()
	if err != nil {
		return fallbackMergeFiles(projectPath, sha)
	}
	mergeBase := strings.TrimSpace(string(output))

	// Extract branch labels from merge commit message
	labels := extractMergeLabels(projectPath, sha, parents)

	// Collect files per parent: diff merge-base -> parentN
	seen := make(map[string]bool)
	groups := make([]mergeFileGroup, 0, len(parents))

	for i, parent := range parents {
		// -c core.quotePath=false prevents octal escaping of non-ASCII paths
		diffCmd := exec.Command("git", "-c", "core.quotePath=false", "diff", "--name-status", mergeBase, parent)
		platform.HideWindow(diffCmd)
		diffCmd.Dir = projectPath
		diffOutput, diffErr := diffCmd.Output()
		if diffErr != nil {
			continue
		}

		var files []mergeFileInfo
		for _, line := range strings.Split(strings.TrimSpace(string(diffOutput)), "\n") {
			if line == "" {
				continue
			}
			parts := strings.SplitN(line, "\t", 2)
			if len(parts) != 2 {
				continue
			}
			path := unescapeGitPath(parts[1])
			if seen[path] {
				continue
			}
			seen[path] = true
			files = append(files, mergeFileInfo{
				Type: parts[0],
				Path: path,
			})
		}

		label := labels[i]
		if label == "" {
			label = fmt.Sprintf("Parent %d", i+1)
		}

		groups = append(groups, mergeFileGroup{
			Label: label,
			Files: files,
		})
	}

	// Also include files only in the merge result (conflict resolutions)
	// -c core.quotePath=false prevents octal escaping of non-ASCII paths
	cmd = exec.Command("git", "-c", "core.quotePath=false", "diff", "--name-status", mergeBase, sha)
	platform.HideWindow(cmd)
	cmd.Dir = projectPath
	output, err = cmd.Output()
	if err == nil {
		var resolutionFiles []mergeFileInfo
		for _, line := range strings.Split(strings.TrimSpace(string(output)), "\n") {
			if line == "" {
				continue
			}
			parts := strings.SplitN(line, "\t", 2)
			if len(parts) != 2 {
				continue
			}
			path := unescapeGitPath(parts[1])
			if seen[path] {
				continue
			}
			seen[path] = true
			resolutionFiles = append(resolutionFiles, mergeFileInfo{
				Type: parts[0],
				Path: path,
			})
		}
		if len(resolutionFiles) > 0 {
			groups = append(groups, mergeFileGroup{
				Label: "conflict resolution",
				Files: resolutionFiles,
			})
		}
	}

	return map[string]interface{}{
		"merge":  true,
		"groups": groups,
	}
}

// extractMergeLabels parses branch names from the merge commit message.
// For "Merge branch 'X' into Y", returns [Y, X].
// For "Merge branch 'X'" (no into), returns ["", X].
// Falls back to short SHA if parsing fails.
func extractMergeLabels(projectPath, sha string, parents []string) []string { //nolint:gocognit,gocyclo // complex merge message parsing
	labels := make([]string, len(parents))

	cmd := exec.Command("git", "log", "--format=%s", "-1", sha)
	platform.HideWindow(cmd)
	cmd.Dir = projectPath
	output, err := cmd.Output()
	if err != nil {
		return labels
	}
	msg := strings.TrimSpace(string(output))

	// Try "Merge branch 'src' into dst" format
	// e.g. "Merge branch 'main' into fix/android-coverage-gate"
	if idx := strings.Index(msg, "Merge branch '"); idx != -1 {
		rest := msg[idx+len("Merge branch '"):]
		endSrc := strings.Index(rest, "'")
		if endSrc != -1 {
			src := rest[:endSrc]
			// afterSrc starts after the closing quote, e.g. " into fix/..."
			afterSrc := rest[endSrc+1:]
			if strings.HasPrefix(afterSrc, " into ") {
				dst := strings.TrimPrefix(afterSrc, " into ")
				if len(labels) >= 1 {
					labels[0] = dst
				}
				if len(labels) >= 2 {
					labels[1] = src
				}
			} else if len(labels) >= 2 {
				labels[1] = src
			}
		}
	}

	// Try "Merge pull request #N from user/branch" format
	if labels[1] == "" && strings.HasPrefix(msg, "Merge pull request") {
		if idx := strings.LastIndex(msg, "from "); idx != -1 {
			src := msg[idx+5:]
			if slashIdx := strings.LastIndex(src, "/"); slashIdx != -1 {
				src = src[slashIdx+1:]
			}
			if len(labels) >= 2 {
				labels[1] = src
			}
		}
	}

	// Fallback: short SHA for unlabeled parents
	for i, label := range labels {
		if label == "" && i < len(parents) {
			cmd := exec.Command("git", "rev-parse", "--short", parents[i])
			platform.HideWindow(cmd)
			cmd.Dir = projectPath
			output, err := cmd.Output()
			if err == nil {
				labels[i] = strings.TrimSpace(string(output))
			}
		}
	}

	return labels
}

// fallbackMergeFiles uses diff-tree -m with dedup when merge-base fails.
func fallbackMergeFiles(projectPath, sha string) map[string]interface{} {
	// -c core.quotePath=false prevents octal escaping of non-ASCII paths
	cmd := exec.Command("git", "-c", "core.quotePath=false", "diff-tree", "-m", "--no-commit-id", "--name-status", "-r", sha)
	platform.HideWindow(cmd)
	cmd.Dir = projectPath
	output, err := cmd.CombinedOutput()

	type fileInfo struct {
		Path string
		Type string
	}

	var files []fileInfo
	if err == nil {
		seen := make(map[string]bool)
		for _, line := range strings.Split(strings.TrimSpace(string(output)), "\n") {
			if line == "" {
				continue
			}
			parts := strings.SplitN(line, "\t", 2)
			path := unescapeGitPath(parts[1])
			if len(parts) == 2 && !seen[path] {
				seen[path] = true
				files = append(files, fileInfo{
					Type: parts[0],
					Path: path,
				})
			}
		}
	}
	if files == nil {
		files = []fileInfo{}
	}

	mergeFiles := make([]mergeFileInfo, len(files))
	for i, f := range files {
		mergeFiles[i] = mergeFileInfo(f)
	}

	return map[string]interface{}{
		"merge": true,
		"groups": []mergeFileGroup{
			{Label: "all changes", Files: mergeFiles},
		},
	}
}

// ServeGitHistory returns commit history for a specific file.
func ServeGitHistory(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodGet) {
		return
	}
	projectPath, ok := requireGitRoot(w, r)
	if !ok {
		return
	}
	if !isGitRepo(projectPath) {
		writeJSON(w, http.StatusOK, map[string]interface{}{
			"isGit":     false,
			"commits":   []interface{}{},
			"untracked": false,
		})
		return
	}

	relPath := r.URL.Query().Get("path")
	if relPath == "" {
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "MissingPath")
		return
	}

	if _, ok := validateAndResolvePath(w, r, projectPath, relPath); !ok {
		return
	}

	// Check if the file is tracked by Git (in the index or any commit).
	// git ls-files --error-unmatch exits with code 0 and produces no output
	// only when the file is tracked. Otherwise it exits with code 128.
	lsCmd := exec.Command("git", "ls-files", "--error-unmatch", relPath)
	platform.HideWindow(lsCmd)
	lsCmd.Dir = projectPath
	lsOut, lsErr := lsCmd.CombinedOutput()
	untracked := lsErr != nil || len(lsOut) == 0

	// git log --format="%H|%P|%s|%ad|%an%d" --date=iso-strict --topo-order -- <path>
	cmd := exec.Command("git", "log", "--format=%H|%P|%s|%ad|%an%d", "--date=iso-strict", "--topo-order", "--decorate-refs-exclude=refs/remotes", "--", relPath)
	platform.HideWindow(cmd)
	cmd.Dir = projectPath
	output, _ := cmd.CombinedOutput()

	commits := parseGitLog(string(output))

	writeJSON(w, http.StatusOK, map[string]interface{}{"isGit": true, "commits": commits, "untracked": untracked})
}

// ServeGitDiff returns the diff for a specific commit or the working tree diff.
func ServeGitDiff(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodGet) {
		return
	}
	projectPath, ok := requireGitRoot(w, r)
	if !ok {
		return
	}
	if !isGitRepo(projectPath) {
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "NotAGitRepoShort")
		return
	}

	relPath := r.URL.Query().Get("path")
	if relPath == "" {
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "MissingPath")
		return
	}

	if _, ok := validateAndResolvePath(w, r, projectPath, relPath); !ok {
		return
	}

	commit := r.URL.Query().Get("commit")
	if commit != "" && !isValidGitSHA(commit) {
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidSHA")
		return
	}
	output, err := gitDiff(projectPath, relPath, commit)
	writeDiffResponse(w, output, err)
}

// wtFileInfo extends commitInfo with a staged flag for working tree files.
type wtFileInfo struct {
	Path   string `json:"path"`
	Type   string `json:"type"`   // A=added, M=modified, D=deleted, ?=untracked
	Staged bool   `json:"staged"` // true if changes are staged (in index)
}

// parseGitStatusPorcelain parses `git status --porcelain` output into wtFileInfo slice.
// XY format: X=index status, Y=worktree status. ?=untracked.
// Path extraction: skip the 2-char XY prefix, then skip any leading spaces/tabs.
func parseGitStatusPorcelain(output string) []wtFileInfo {
	var files []wtFileInfo
	// Split on "\n" without trimming the whole output: porcelain is a fixed-column
	// format where an unstaged-only change starts with a space (" M path"). Trimming
	// the whole string would strip that leading space from the first line, turning
	// " M" into "M " and misclassifying the file as staged.
	for _, line := range strings.Split(output, "\n") {
		// Drop CR so CRLF output on Windows parses identically.
		line = strings.TrimSuffix(line, "\r")
		if len(line) < 3 {
			continue
		}
		x := line[0] // index (staged) status
		y := line[1] // worktree (unstaged) status
		// Skip the 2-char XY status, then skip leading whitespace to get path
		path := strings.TrimLeft(line[2:], " \t")
		// Handle quoted paths with possible octal escapes (git core.quotePath)
		path = unescapeGitPath(path)
		// If path was not quoted, TrimLeft may have left it as-is —
		// but unescapeGitPath only processes quoted paths, so unquoted
		// paths (no special chars) pass through unchanged.

		// Determine display type and staged status
		switch {
		case x == '?' && y == '?':
			// Untracked file
			files = append(files, wtFileInfo{Path: path, Type: "?", Staged: false})
		case x != ' ' && x != '?':
			// Staged change (add/modify/delete/rename)
			t := string(x)
			if t == "R" {
				// Rename: path is "old -> new", extract new name after arrow
				if idx := strings.Index(path, "->"); idx >= 0 {
					path = strings.TrimLeft(path[idx+2:], " ")
				}
			}
			files = append(files, wtFileInfo{Path: path, Type: t, Staged: true})
			// If also modified in worktree, add a second entry
			if y == 'M' {
				files = append(files, wtFileInfo{Path: path, Type: "M", Staged: false})
			}
		case y != ' ':
			// Unstaged change only
			files = append(files, wtFileInfo{Path: path, Type: string(y), Staged: false})
		}
	}
	return files
}

// ServeGitVerifyCommits checks which SHAs are valid git commit objects.
// Accepts POST with JSON body {"shas": ["abc1234", ...]}.
// Returns {"results": {"abc1234": {"sha":"...","msg":"...","date":"...","author":"..."}, "def5678": null}}
// where null means the SHA is not a valid commit.
// For valid commits, the full commit info is returned for breadcrumb display.
func ServeGitVerifyCommits(w http.ResponseWriter, r *http.Request) { //nolint:gocognit,gocyclo // multi-commit verification loop
	if !requireMethod(w, r, http.MethodPost) {
		return
	}
	projectPath, ok := requireGitRoot(w, r)
	if !ok {
		return
	}
	if !isGitRepo(projectPath) {
		writeJSON(w, http.StatusOK, map[string]interface{}{"results": map[string]interface{}{}})
		return
	}

	var body struct {
		SHAs []string `json:"shas"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || len(body.SHAs) == 0 {
		writeJSON(w, http.StatusOK, map[string]interface{}{"results": map[string]interface{}{}})
		return
	}

	// Cap SHA count to prevent exceeding OS ARG_MAX (~2MB on Linux).
	// 500 SHAs × 40 chars each ≈ 20KB — well within safe limits.
	const maxSHAs = 500
	if len(body.SHAs) > maxSHAs {
		body.SHAs = body.SHAs[:maxSHAs]
	}

	// Validate all SHAs to prevent argument injection (ISS-132)
	for _, sha := range body.SHAs {
		if !isValidGitSHA(sha) {
			writeLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidSHA")
			return
		}
	}

	results := make(map[string]interface{}, len(body.SHAs))

	// Batch: use git log --no-walk=sorted to fetch all commit info in one command
	// --ignore-missing skips invalid SHAs instead of erroring out
	logArgs := make([]string, 0, 5+len(body.SHAs))
	logArgs = append(logArgs, "log", "--no-walk=sorted", "--ignore-missing",
		"--format=%H|%P|%s|%ad|%an%d",
		"--date=iso-strict")
	logArgs = append(logArgs, body.SHAs...)

	logCmd := exec.Command("git", logArgs...)
	platform.HideWindow(logCmd)
	logCmd.Dir = projectPath
	logOutput, _ := logCmd.Output()

	// Parse git log output — only valid commits appear
	// Map full SHA → requested SHA for key normalization (frontend may send abbreviated SHAs)
	// Build a prefix lookup map from requested SHAs for O(1) matching instead of O(N×M) scan.
	reqSHAMap := make(map[string]string, len(body.SHAs)) // prefix→original
	for _, sha := range body.SHAs {
		// Index by the minimum unique prefix length (at least 7 chars for abbreviated SHAs)
		prefixLen := len(sha)
		if prefixLen > 40 {
			prefixLen = 40
		}
		reqSHAMap[sha[:prefixLen]] = sha
	}

	fullToRequested := map[string]string{}
	if len(logOutput) > 0 {
		commits := parseGitLog(string(logOutput))
		for _, c := range commits {
			// Find which requested SHA matches this full SHA (by prefix lookup)
			for prefixLen := 7; prefixLen <= len(c.SHA); prefixLen++ {
				if reqSHA, ok := reqSHAMap[c.SHA[:prefixLen]]; ok {
					fullToRequested[c.SHA] = reqSHA
					break
				}
			}
			// Store under both full SHA and (if matched) requested SHA
			results[c.SHA] = c
		}
	}

	// Re-key results under the original requested SHAs and mark unmatched as nil
	for _, sha := range body.SHAs {
		matched := false
		for fullSHA, reqSHA := range fullToRequested {
			if reqSHA == sha {
				if fullSHA != sha {
					results[sha] = results[fullSHA]
					delete(results, fullSHA)
				}
				matched = true
				break
			}
		}
		if !matched {
			results[sha] = nil
		}
	}

	writeJSON(w, http.StatusOK, map[string]interface{}{"results": results})
}

// ServeGitWorkingTreeFiles returns uncommitted file changes for the project or a specific file.
func ServeGitWorkingTreeFiles(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodGet) {
		return
	}
	projectPath, ok := requireGitRoot(w, r)
	if !ok {
		return
	}
	if !isGitRepo(projectPath) {
		writeJSON(w, http.StatusOK, map[string]interface{}{"isGit": false, "hasUncommitted": false, "files": []interface{}{}})
		return
	}

	relPath := r.URL.Query().Get("path")

	// For specific file: check if it has uncommitted changes
	if relPath != "" {
		if _, ok := validateAndResolvePath(w, r, projectPath, relPath); !ok {
			return
		}
		cmd := exec.Command("git", "diff", "--name-status", "HEAD", "--", relPath)
		platform.HideWindow(cmd)
		cmd.Dir = projectPath
		output, err := cmd.CombinedOutput()
		hasUncommitted := err == nil && strings.TrimSpace(string(output)) != ""
		// Also check untracked
		if !hasUncommitted {
			lsCmd := exec.Command("git", "ls-files", "--error-unmatch", relPath)
			platform.HideWindow(lsCmd)
			lsCmd.Dir = projectPath
			_, lsErr := lsCmd.CombinedOutput()
			hasUncommitted = lsErr != nil // not tracked = untracked file
		}
		writeJSON(w, http.StatusOK, map[string]interface{}{"isGit": true, "hasUncommitted": hasUncommitted, "files": []interface{}{}})
		return
	}

	// For project: return all uncommitted files using git status --porcelain
	// -c core.quotePath=false prevents octal escaping of non-ASCII paths
	cmd := exec.Command("git", "-c", "core.quotePath=false", "status", "--porcelain")
	platform.HideWindow(cmd)
	cmd.Dir = projectPath
	output, _ := cmd.CombinedOutput()
	allFiles := parseGitStatusPorcelain(string(output))

	writeJSON(w, http.StatusOK, map[string]interface{}{
		"isGit":          true,
		"hasUncommitted": len(allFiles) > 0,
		"files":          allFiles,
	})
}

// worktreeInfo represents a git worktree in API responses.
type worktreeInfo struct {
	Path         string `json:"path"`
	DisplayPath  string `json:"displayPath"`
	Branch       string `json:"branch"`
	IsCurrent    bool   `json:"isCurrent"`
	IsMain       bool   `json:"isMain"`
	Dirty        bool   `json:"dirty"`
	ChangeCount  int    `json:"changeCount"`
	UntrackedCnt int    `json:"untrackedCount"`
	Locked       bool   `json:"locked"`
	Missing      bool   `json:"missing"`
}

// parseWorktreePorcelain parses `git worktree list --porcelain` output into worktreeInfo slice.
// Blocks are separated by blank lines. Each block has lines like:
//
//	worktree /path
//	HEAD abc123
//	branch refs/heads/name
//	locked            (optional, may have reason text)
//
// DisplayPath is relative to projectPath with "." prefix (e.g. "./subdir"),
// or absolute path if the worktree is not under projectPath.
func parseWorktreePorcelain(output, projectPath string) []worktreeInfo {
	// Resolve symlinks on projectPath so comparisons work on macOS
	// where /var is a symlink to /private/var.
	if resolved, err := filepath.EvalSymlinks(projectPath); err == nil {
		projectPath = resolved
	}

	var trees []worktreeInfo
	blocks := strings.Split(strings.TrimSpace(output), "\n\n")
	for _, block := range blocks {
		block = strings.TrimSpace(block)
		if block == "" {
			continue
		}
		info := parseWorktreeBlock(block)
		if info.Path == "" {
			continue
		}
		info.DisplayPath = worktreeDisplayPath(info.Path, projectPath)
		// The main worktree is the repository's primary working tree. Its .git
		// is a directory (the repo's git dir), whereas linked worktrees have a
		// .git FILE whose contents point at the per-worktree git dir.
		if fi, err := os.Stat(filepath.Join(info.Path, ".git")); err == nil && fi.IsDir() {
			info.IsMain = true
		}
		info.IsCurrent = info.Path == projectPath
		trees = append(trees, info)
	}
	return trees
}

// parseWorktreeBlock parses a single worktree block from git worktree list --porcelain output.
func parseWorktreeBlock(block string) worktreeInfo {
	var info worktreeInfo
	for _, line := range strings.Split(block, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		switch {
		case strings.HasPrefix(line, "worktree "):
			path := strings.TrimPrefix(line, "worktree ")
			if resolved, err := filepath.EvalSymlinks(path); err == nil {
				path = resolved
			}
			info.Path = path
		case strings.HasPrefix(line, "branch "):
			branch := strings.TrimPrefix(line, "branch refs/heads/")
			info.Branch = branch
		case line == "locked" || strings.HasPrefix(line, "locked "):
			info.Locked = true
		}
	}
	return info
}

// worktreeDisplayPath computes a human-readable display path relative to projectPath.
func worktreeDisplayPath(path, projectPath string) string {
	if strings.HasPrefix(path, projectPath+"/") {
		return "." + path[len(projectPath):]
	}
	if path == projectPath {
		return "."
	}
	return path
}

// branchInfo represents a git branch in API responses.
type branchInfo struct {
	Name           string `json:"name"`
	IsCurrent      bool   `json:"isCurrent"`
	IsDefault      bool   `json:"isDefault"`
	Ahead          int    `json:"ahead"`
	Behind         int    `json:"behind"`
	RemoteTracking string `json:"remoteTracking"`
}

// parseTrackInfo parses git tracking info like "[ahead 3, behind 2]" into ahead/behind counts.
func parseTrackInfo(s string) (ahead, behind int) {
	s = strings.TrimSpace(s)
	if len(s) < 2 || s[0] != '[' || s[len(s)-1] != ']' {
		return 0, 0
	}
	s = s[1 : len(s)-1] // strip brackets
	for _, part := range strings.Split(s, ", ") {
		part = strings.TrimSpace(part)
		if strings.HasPrefix(part, "ahead ") {
			_, _ = fmt.Sscanf(part, "ahead %d", &ahead)
		} else if strings.HasPrefix(part, "behind ") {
			_, _ = fmt.Sscanf(part, "behind %d", &behind)
		}
	}
	return ahead, behind
}

// parseBranchForEachRef parses `git for-each-ref --format='%(refname:short)|%(upstream:short)|%(upstream:track)' refs/heads/`
// output into branchInfo slice.
// Each line: branchName|upstreamShort|[ahead N, behind M]
func parseBranchForEachRef(output string) []branchInfo {
	var branches []branchInfo
	for _, line := range strings.Split(strings.TrimSpace(output), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		parts := strings.SplitN(line, "|", 3)
		if len(parts) < 1 {
			continue
		}
		info := branchInfo{Name: parts[0]}
		if len(parts) > 1 {
			info.RemoteTracking = parts[1]
		}
		if len(parts) > 2 {
			info.Ahead, info.Behind = parseTrackInfo(parts[2])
		}
		branches = append(branches, info)
	}
	return branches
}

// detectDefaultBranch determines the default branch using a fallback chain:
// 1. git symbolic-ref refs/remotes/origin/HEAD → strip prefix
// 2. Check if "main" branch exists
// 3. Check if "master" branch exists
// 4. Empty string if none found
func detectDefaultBranch(projectPath string) string {
	// Try symbolic-ref for origin/HEAD
	cmd := exec.Command("git", "symbolic-ref", "refs/remotes/origin/HEAD")
	platform.HideWindow(cmd)
	cmd.Dir = projectPath
	out, err := cmd.Output()
	if err == nil {
		ref := strings.TrimSpace(string(out))
		// ref is like refs/remotes/origin/main
		if strings.HasPrefix(ref, "refs/remotes/origin/") {
			name := strings.TrimPrefix(ref, "refs/remotes/origin/")
			if name != "" {
				return name
			}
		}
	}

	// Fallback: check if "main" exists
	cmd = exec.Command("git", "rev-parse", "--verify", "main")
	platform.HideWindow(cmd)
	cmd.Dir = projectPath
	if err := cmd.Run(); err == nil {
		return "main"
	}

	// Fallback: check if "master" exists
	cmd = exec.Command("git", "rev-parse", "--verify", "master")
	platform.HideWindow(cmd)
	cmd.Dir = projectPath
	if err := cmd.Run(); err == nil {
		return "master"
	}

	return ""
}

// ServeGitBranches returns all local branches for the project.
func ServeGitBranches(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodGet) {
		return
	}
	projectPath, ok := requireGitRoot(w, r)
	if !ok {
		return
	}

	if !isGitRepo(projectPath) {
		writeJSON(w, http.StatusOK, map[string]interface{}{
			"isGit":         false,
			"branches":      []interface{}{},
			"defaultBranch": "",
			"currentBranch": "",
		})
		return
	}

	// Get all branches with tracking info
	cmd := exec.Command("git", "for-each-ref", "--format=%(refname:short)|%(upstream:short)|%(upstream:track)", "refs/heads/")
	platform.HideWindow(cmd)
	cmd.Dir = projectPath
	output, _ := cmd.CombinedOutput()
	branches := parseBranchForEachRef(string(output))

	// Get current branch
	cmd = exec.Command("git", "symbolic-ref", "--short", "HEAD")
	platform.HideWindow(cmd)
	cmd.Dir = projectPath
	curOut, curErr := cmd.Output()
	currentBranch := ""
	if curErr == nil {
		currentBranch = strings.TrimSpace(string(curOut))
	}

	// Detect default branch
	defaultBranch := detectDefaultBranch(projectPath)

	// Set IsCurrent and IsDefault on each branch
	for i := range branches {
		branches[i].IsCurrent = branches[i].Name == currentBranch
		branches[i].IsDefault = branches[i].Name == defaultBranch
	}

	// Get stash count
	stashCount := 0
	stashListCmd := exec.Command("git", "stash", "list")
	platform.HideWindow(stashListCmd)
	stashListCmd.Dir = projectPath
	stashListOut, _ := stashListCmd.Output()
	for _, ch := range string(stashListOut) {
		if ch == '\n' {
			stashCount++
		}
	}
	if strings.TrimSpace(string(stashListOut)) != "" {
		stashCount++ // last entry has no trailing newline
	}

	if branches == nil {
		branches = []branchInfo{}
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{
		"isGit":         true,
		"branches":      branches,
		"defaultBranch": defaultBranch,
		"currentBranch": currentBranch,
		"stashCount":    stashCount,
		// Advertises that /api/git/project-history understands ?ref=. The web
		// bundle can be newer than the running binary (disk mode serves whatever
		// was last built), and a picker talking to an older server would show one
		// branch's name over another branch's commits — worse than no picker.
		"refView": true,
	})
}

// ServeGitWorktrees returns all git worktrees for the project.
// DELETE /api/git/worktrees deletes a git worktree.
func ServeGitWorktrees(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodDelete {
		serveGitDeleteWorktree(w, r)
		return
	}
	if !requireMethod(w, r, http.MethodGet) {
		return
	}
	projectPath, ok := requireGitRoot(w, r)
	if !ok {
		return
	}

	if !isGitRepo(projectPath) {
		writeJSON(w, http.StatusOK, map[string]interface{}{
			"isGit":     false,
			"worktrees": []interface{}{},
		})
		return
	}

	cmd := exec.Command("git", "worktree", "list", "--porcelain")
	platform.HideWindow(cmd)
	cmd.Dir = projectPath
	output, _ := cmd.CombinedOutput()

	trees := parseWorktreePorcelain(string(output), projectPath)

	// Check if worktree paths still exist
	for i := range trees {
		if _, err := os.Stat(trees[i].Path); os.IsNotExist(err) {
			trees[i].Missing = true
		}
	}

	// Check dirty status for each worktree in parallel
	type dirtyResult struct {
		Index        int
		Dirty        bool
		ChangeCount  int
		UntrackedCnt int
	}
	results := make(chan dirtyResult, len(trees))
	for i, wt := range trees {
		go func(idx int, path string) {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			statusCmd := exec.CommandContext(ctx, "git", "-C", path, "status", "--porcelain")
			platform.HideWindow(statusCmd)
			out, err := statusCmd.CombinedOutput()
			if err != nil {
				results <- dirtyResult{Index: idx}
				return
			}
			dirty := false
			changeCount := 0
			untrackedCnt := 0
			for _, line := range strings.Split(string(out), "\n") {
				if len(line) >= 2 {
					dirty = true
					changeCount++
					if line[0] == '?' && line[1] == '?' {
						untrackedCnt++
					}
				}
			}
			results <- dirtyResult{Index: idx, Dirty: dirty, ChangeCount: changeCount, UntrackedCnt: untrackedCnt}
		}(i, wt.Path)
	}
	for range trees {
		res := <-results
		trees[res.Index].Dirty = res.Dirty
		trees[res.Index].ChangeCount = res.ChangeCount
		trees[res.Index].UntrackedCnt = res.UntrackedCnt
	}

	if trees == nil {
		trees = []worktreeInfo{}
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{
		"isGit":     true,
		"worktrees": trees,
	})
}

// checkoutMu serializes git checkout operations to prevent concurrent branch switches.
var checkoutMu sync.Mutex

// ServeGitCheckout switches the current branch. Supports stash and force options.
// POST /api/git/checkout  { "branch": string, "stash": bool, "force": bool }
func ServeGitCheckout(w http.ResponseWriter, r *http.Request) { //nolint:gocyclo // multi-mode git checkout
	if !requireMethod(w, r, http.MethodPost) {
		return
	}
	projectPath, ok := requireGitRoot(w, r)
	if !ok {
		return
	}

	if !isGitRepo(projectPath) {
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "NotAGitRepoShort")
		return
	}

	var body struct {
		Branch string `json:"branch"`
		Stash  bool   `json:"stash"`
		Force  bool   `json:"force"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidRequestBody")
		return
	}
	if strings.TrimSpace(body.Branch) == "" {
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidRequestBody")
		return
	}
	// Validate branch name to prevent argument injection (ISS-151)
	if !isValidGitRefName(body.Branch) {
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidBranchName")
		return
	}

	// Acquire checkout mutex (non-blocking)
	if !checkoutMu.TryLock() {
		writeJSON(w, http.StatusConflict, map[string]interface{}{
			"success": false,
			"error":   "checkout_in_progress",
		})
		return
	}
	defer checkoutMu.Unlock()

	// Check dirty status
	statusCmd := exec.Command("git", "status", "--porcelain")
	platform.HideWindow(statusCmd)
	statusCmd.Dir = projectPath
	statusOut, _ := statusCmd.CombinedOutput()
	dirtyLines := 0
	for _, line := range strings.Split(strings.TrimSpace(string(statusOut)), "\n") {
		if len(line) >= 2 {
			dirtyLines++
		}
	}
	isDirty := dirtyLines > 0

	if isDirty && !body.Stash && !body.Force {
		writeJSON(w, http.StatusOK, map[string]interface{}{
			"success":        false,
			"error":          "dirty_worktree",
			"untrackedCount": dirtyLines,
		})
		return
	}

	// Stash if requested and dirty
	stashed := false
	if body.Stash && isDirty {
		stashCmd := exec.Command("git", "stash")
		platform.HideWindow(stashCmd)
		stashCmd.Dir = projectPath
		stashOut, stashErr := stashCmd.CombinedOutput()
		if stashErr != nil {
			writeJSON(w, http.StatusOK, map[string]interface{}{
				"success": false,
				"error":   "stash_failed",
			})
			return
		}
		_ = stashOut
		stashed = true
	}

	// Switch branch — use "--" separator to prevent branch name from being
	// interpreted as a git flag (ISS-151).
	switchArgs := []string{"switch"}
	if body.Force {
		switchArgs = append(switchArgs, "-f")
	}
	switchArgs = append(switchArgs, "--", body.Branch)
	switchCmd := exec.Command("git", switchArgs...)
	platform.HideWindow(switchCmd)
	switchCmd.Dir = projectPath
	switchOut, switchErr := switchCmd.CombinedOutput()

	if switchErr != nil {
		errMsg := strings.TrimSpace(string(switchOut))
		errorCode := "checkout_failed"
		if strings.Contains(errMsg, "conflict") {
			errorCode = "checkout_conflict"
		} else if strings.Contains(errMsg, "hook") {
			errorCode = "hook_rejected"
		} else if strings.Contains(errMsg, "did not match") || strings.Contains(errMsg, "not found") {
			errorCode = "branch_not_found"
		}
		writeJSON(w, http.StatusOK, map[string]interface{}{
			"success":     false,
			"error":       errorCode,
			"errorDetail": errMsg,
		})
		return
	}

	// Get stash count
	stashListCmd := exec.Command("git", "stash", "list")
	platform.HideWindow(stashListCmd)
	stashListCmd.Dir = projectPath
	stashListOut, _ := stashListCmd.Output()
	stashCount := 0
	for _, line := range strings.Split(strings.TrimSpace(string(stashListOut)), "\n") {
		if line != "" {
			stashCount++
		}
	}

	writeJSON(w, http.StatusOK, map[string]interface{}{
		"success":    true,
		"branch":     body.Branch,
		"stashed":    stashed,
		"stashCount": stashCount,
	})
}

// fetchTimeout bounds a fetch. The request may wait on a remote that never
// answers, and the UI must get an answer instead of an endless spinner.
const fetchTimeout = 60 * time.Second

// fetchMu serializes fetches: two `git fetch` runs on one repo fight over the
// same ref locks. It is deliberately NOT checkoutMu — a fetch only updates
// remote-tracking refs, so it must not block (or be blocked by) a branch switch.
var fetchMu sync.Mutex

// ServeGitFetch downloads new commits from every remote without touching the
// working tree or the current branch.
//
// POST /api/git/fetch
//
// Fetch, not pull, on purpose: the history panel is a place to *look* at what
// the remote has. Moving the branch (and with it the user's files) belongs to a
// deliberate pull elsewhere. After a fetch the ahead/behind numbers next to the
// branch are current, and nothing on disk has changed.
func ServeGitFetch(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodPost) {
		return
	}
	projectPath, ok := requireGitRoot(w, r)
	if !ok {
		return
	}
	if !isGitRepo(projectPath) {
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "NotAGitRepoShort")
		return
	}

	if !fetchMu.TryLock() {
		writeJSON(w, http.StatusConflict, map[string]interface{}{
			"success": false,
			"error":   "git_busy",
		})
		return
	}
	defer fetchMu.Unlock()

	ctx, cancel := context.WithTimeout(r.Context(), fetchTimeout)
	defer cancel()

	cmd := exec.CommandContext(ctx, "git", "fetch", "--all")
	platform.HideWindow(cmd)
	cmd.Dir = projectPath
	out, err := cmd.CombinedOutput()
	msg := strings.TrimSpace(string(out))

	if ctx.Err() == context.DeadlineExceeded {
		writeJSON(w, http.StatusOK, map[string]interface{}{
			"success": false,
			"error":   "fetch_timeout",
		})
		return
	}
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]interface{}{
			"success":     false,
			"error":       "fetch_failed",
			"errorDetail": msg,
		})
		return
	}

	writeJSON(w, http.StatusOK, map[string]interface{}{
		"success": true,
		// Empty when nothing new arrived: `git fetch` prints nothing in that case,
		// and the UI falls back to its own "fetched" wording.
		"summary": lastNonEmptyLine(msg),
	})
}

// divergenceAheadLimit / divergenceBehindLimit bound one response. The toolbar
// counter already carries the total; these only cap how much of the detail is
// shipped, so a branch that is thousands of commits from its upstream cannot
// turn the history panel into a multi-megabyte download.
const (
	divergenceAheadLimit  = 500
	divergenceBehindLimit = 50
)

// divergenceCommit is one commit that exists only on the upstream.
type divergenceCommit struct {
	SHA    string `json:"sha"`
	Msg    string `json:"msg"`
	Date   string `json:"date"`
	Author string `json:"author"`
}

// divergenceInfo answers "which commits are the difference from the upstream".
// The toolbar's ahead/behind counters only say how many.
type divergenceInfo struct {
	HasUpstream bool   `json:"hasUpstream"`
	Upstream    string `json:"upstream"`
	// Ahead: SHAs of commits on the branch but not on the upstream, newest
	// first. The history list already holds these rows; it only needs the set to
	// mark them "unpushed".
	Ahead []string `json:"ahead"`
	// Behind: commits on the upstream but not on the branch, newest first, with
	// metadata so the panel can list them without a second request.
	Behind      []divergenceCommit `json:"behind"`
	AheadCount  int                `json:"aheadCount"`
	BehindCount int                `json:"behindCount"`
}

// gitUpstreamOf resolves the remote-tracking branch a local ref tracks.
// Returns an error when there is none (detached HEAD, or never pushed).
func gitUpstreamOf(projectPath, target string) (string, error) {
	cmd := exec.Command("git", "rev-parse", "--abbrev-ref", "--symbolic-full-name", target+"@{upstream}")
	platform.HideWindow(cmd)
	cmd.Dir = projectPath
	out, err := cmd.Output()
	if err != nil {
		return "", err
	}
	name := strings.TrimSpace(string(out))
	if name == "" {
		return "", fmt.Errorf("no upstream for %s", target)
	}
	return name, nil
}

// gitOutput runs a read-only git command and returns its stdout.
func gitOutput(projectPath string, args ...string) (string, error) {
	cmd := exec.Command("git", args...)
	platform.HideWindow(cmd)
	cmd.Dir = projectPath
	out, err := cmd.Output()
	return string(out), err
}

// ServeGitDivergence returns the commits that differ between a branch and its
// upstream: the local-only SHAs (to mark rows already on screen) and the
// remote-only commits (to list above the history).
//
// GET /api/git/divergence?ref=<branch>
//
// Deliberately a separate endpoint rather than more fields on
// /api/git/project-history: that response is cached by (path, skip, HEAD sha),
// so remote refs moving after a fetch would never invalidate it. This one is
// computed fresh every time and reads only local refs — no network.
func ServeGitDivergence(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodGet) {
		return
	}
	projectPath, ok := requireGitRoot(w, r)
	if !ok {
		return
	}
	if !isGitRepo(projectPath) {
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "NotAGitRepoShort")
		return
	}

	target, lookup, ok := resolveDivergenceTarget(w, r, projectPath)
	if !ok {
		return
	}

	writeJSON(w, http.StatusOK, collectDivergence(projectPath, target, lookup))
}

// resolveDivergenceTarget maps ?ref= to the two spellings git needs: the full
// ref for rev-list/log, and the short name for @{upstream} (a full
// refs/heads/... path is not accepted there).
//
// Only local branches are addressable — same restriction as resolveRefCommit,
// which also makes a name starting with "-" impossible to read as an option.
func resolveDivergenceTarget(w http.ResponseWriter, r *http.Request, projectPath string) (target, lookup string, ok bool) {
	ref := strings.TrimSpace(r.URL.Query().Get("ref"))
	if ref == "" {
		return "HEAD", "HEAD", true
	}
	if !isValidGitRefName(ref) {
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "UnknownBranch")
		return "", "", false
	}
	// Distinguish "this branch does not exist" from "this branch has no
	// upstream": both would otherwise look like an empty comparison.
	if _, err := resolveRefCommit(projectPath, ref); err != nil {
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "UnknownBranch")
		return "", "", false
	}
	return "refs/heads/" + ref, ref, true
}

// collectDivergence reads the comparison from local refs only — no network.
func collectDivergence(projectPath, target, lookup string) divergenceInfo {
	info := divergenceInfo{Ahead: []string{}, Behind: []divergenceCommit{}}
	upstream, err := gitUpstreamOf(projectPath, lookup)
	if err != nil {
		// No upstream: the caller hides the whole comparison instead of drawing
		// "↑0 ↓0", which would read as "in sync".
		return info
	}
	info.HasUpstream = true
	info.Upstream = upstream

	info.AheadCount = gitRevCount(projectPath, upstream+".."+target)
	info.BehindCount = gitRevCount(projectPath, target+".."+upstream)
	info.Ahead = gitRevList(projectPath, upstream+".."+target, divergenceAheadLimit)
	info.Behind = gitLogCommits(projectPath, target+".."+upstream, divergenceBehindLimit)
	return info
}

// gitRevCount returns the number of commits in a revision range, or 0 when git
// cannot answer (the caller treats that as "nothing known").
func gitRevCount(projectPath, revRange string) int {
	out, err := gitOutput(projectPath, "rev-list", "--count", revRange)
	if err != nil {
		return 0
	}
	n, _ := strconv.Atoi(strings.TrimSpace(out))
	return n
}

// gitRevList returns up to limit commit SHAs in a revision range.
func gitRevList(projectPath, revRange string, limit int) []string {
	out, err := gitOutput(projectPath, "rev-list", "--max-count", strconv.Itoa(limit), revRange)
	shas := []string{}
	if err != nil {
		return shas
	}
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		if sha := strings.TrimSpace(line); sha != "" {
			shas = append(shas, sha)
		}
	}
	return shas
}

// gitLogCommits returns up to limit commits in a revision range, newest first.
//
// \x1f separates the fields: a commit subject may contain "|", and a stray pipe
// would shift date and author into the wrong columns.
func gitLogCommits(projectPath, revRange string, limit int) []divergenceCommit {
	commits := []divergenceCommit{}
	out, err := gitOutput(projectPath, "log",
		"--max-count", strconv.Itoa(limit),
		"--format=%H%x1f%s%x1f%ad%x1f%an", "--date=iso-strict", revRange)
	if err != nil {
		return commits
	}
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		parts := strings.Split(line, "\x1f")
		if len(parts) < 4 {
			continue
		}
		commits = append(commits, divergenceCommit{
			SHA: parts[0], Msg: parts[1], Date: parts[2], Author: parts[3],
		})
	}
	return commits
}

// lastNonEmptyLine returns the last line with content in s.
func lastNonEmptyLine(s string) string {
	lines := strings.Split(s, "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		if line := strings.TrimSpace(lines[i]); line != "" {
			return line
		}
	}
	return ""
}

// tagInfo represents a git tag in API responses.
type tagInfo struct {
	Name   string `json:"name"`
	SHA    string `json:"sha"`
	Date   string `json:"date"`
	Author string `json:"author"`
	Msg    string `json:"msg"`
}

// ServeGitTags returns all tags with commit info.
// DELETE /api/git/tags deletes a local tag.
func ServeGitTags(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodDelete {
		serveGitDeleteTag(w, r)
		return
	}
	if !requireMethod(w, r, http.MethodGet) {
		return
	}
	projectPath, ok := requireGitRoot(w, r)
	if !ok {
		return
	}

	if !isGitRepo(projectPath) {
		writeJSON(w, http.StatusOK, map[string]interface{}{
			"isGit": false,
			"tags":  []interface{}{},
		})
		return
	}

	// List tags with commit metadata using for-each-ref
	// Format: tagname|objectname|creatordate|creator
	cmd := exec.Command("git", "for-each-ref",
		"--format=%(refname:short)|%(objectname)|%(creatordate:iso)|%(creator)",
		"refs/tags/")
	platform.HideWindow(cmd)
	cmd.Dir = projectPath
	output, _ := cmd.CombinedOutput()

	var tags []tagInfo
	for _, line := range strings.Split(strings.TrimSpace(string(output)), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		parts := strings.SplitN(line, "|", 4)
		if len(parts) < 2 {
			continue
		}
		name := parts[0]
		sha := parts[1]
		date := ""
		author := ""
		if len(parts) > 2 {
			date = parts[2]
		}
		if len(parts) > 3 {
			// creator format: "Name email timestamp" — take name portion
			author = parts[3]
			if idx := strings.LastIndex(author, " "); idx > 0 {
				author = author[:idx]
			}
		}

		// Get tag message (annotated tags have messages, lightweight tags don't)
		msg := ""
		msgCmd := exec.Command("git", "tag", "-n1", name)
		platform.HideWindow(msgCmd)
		msgCmd.Dir = projectPath
		msgOut, _ := msgCmd.Output()
		if len(msgOut) > 0 {
			// Output format: "tagname            message"
			fields := strings.SplitN(strings.TrimSpace(string(msgOut)), "  ", 2)
			if len(fields) > 1 {
				msg = strings.TrimSpace(fields[1])
			}
		}

		tags = append(tags, tagInfo{
			Name:   name,
			SHA:    sha,
			Date:   date,
			Author: author,
			Msg:    msg,
		})
	}

	if tags == nil {
		tags = []tagInfo{}
	}

	writeJSON(w, http.StatusOK, map[string]interface{}{
		"isGit": true,
		"tags":  tags,
	})
}

// serveGitDeleteBranch deletes a local branch.
func serveGitDeleteBranch(w http.ResponseWriter, r *http.Request) {
	projectPath, ok := requireGitRoot(w, r)
	if !ok {
		return
	}

	if !isGitRepo(projectPath) {
		writeJSON(w, http.StatusBadRequest, map[string]interface{}{
			"success": false,
			"error":   "not_git_repo",
		})
		return
	}

	var body struct {
		Name string `json:"name"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || strings.TrimSpace(body.Name) == "" {
		writeJSON(w, http.StatusBadRequest, map[string]interface{}{
			"success": false,
			"error":   "invalid_request",
		})
		return
	}
	// Validate branch name to prevent argument injection (ISS-151)
	if !isValidGitRefName(body.Name) {
		writeJSON(w, http.StatusBadRequest, map[string]interface{}{
			"success": false,
			"error":   "invalid_branch_name",
		})
		return
	}

	// Check if it's the current branch
	cmd := exec.Command("git", "symbolic-ref", "--short", "HEAD")
	platform.HideWindow(cmd)
	cmd.Dir = projectPath
	curOut, _ := cmd.Output()
	currentBranch := strings.TrimSpace(string(curOut))
	if currentBranch == body.Name {
		writeJSON(w, http.StatusOK, map[string]interface{}{
			"success": false,
			"error":   "cannot_delete_current",
		})
		return
	}

	// Check if it's the default branch
	defaultBranch := detectDefaultBranch(projectPath)
	if defaultBranch == body.Name {
		writeJSON(w, http.StatusOK, map[string]interface{}{
			"success": false,
			"error":   "cannot_delete_default",
		})
		return
	}

	// Try safe delete first (-d), fall back to force (-D)
	// Use "--" separator to prevent branch name from being interpreted as a flag (ISS-151)
	cmd = exec.Command("git", "branch", "-d", "--", body.Name)
	platform.HideWindow(cmd)
	cmd.Dir = projectPath
	out, err := cmd.CombinedOutput()
	if err != nil {
		errMsg := strings.TrimSpace(string(out))
		if strings.Contains(errMsg, "not fully merged") || strings.Contains(errMsg, "not merged") {
			cmd = exec.Command("git", "branch", "-D", "--", body.Name)
			platform.HideWindow(cmd)
			cmd.Dir = projectPath
			out, err = cmd.CombinedOutput()
		}
		if err != nil {
			errMsg = strings.TrimSpace(string(out))
			errorCode := "delete_failed"
			if strings.Contains(errMsg, "not found") || strings.Contains(errMsg, "did not match") {
				errorCode = "branch_not_found"
			}
			writeJSON(w, http.StatusOK, map[string]interface{}{
				"success":     false,
				"error":       errorCode,
				"errorDetail": errMsg,
			})
			return
		}
	}

	writeJSON(w, http.StatusOK, map[string]interface{}{
		"success": true,
	})
}

// serveGitDeleteWorktree removes a git worktree.
func serveGitDeleteWorktree(w http.ResponseWriter, r *http.Request) {
	projectPath, ok := requireGitRoot(w, r)
	if !ok {
		return
	}

	if !isGitRepo(projectPath) {
		writeJSON(w, http.StatusBadRequest, map[string]interface{}{
			"success": false,
			"error":   "not_git_repo",
		})
		return
	}

	var body struct {
		Path  string `json:"path"`
		Force bool   `json:"force"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || strings.TrimSpace(body.Path) == "" {
		writeJSON(w, http.StatusBadRequest, map[string]interface{}{
			"success": false,
			"error":   "invalid_request",
		})
		return
	}

	// Resolve symlinks on body.Path so comparisons work on macOS
	// where /var is a symlink to /private/var.
	deletePath := resolveSymlinkPath(body.Path)

	// ISS-208: List worktrees and verify deletePath matches a known worktree.
	if !validateWorktreePath(w, projectPath, deletePath) {
		return
	}

	// Remove worktree — use resolved deletePath instead of raw body.Path
	// to prevent command injection via path traversal (ISS-208).
	if !removeWorktree(w, projectPath, deletePath, body.Force) {
		return
	}

	writeJSON(w, http.StatusOK, map[string]interface{}{
		"success": true,
	})
}

// resolveSymlinkPath resolves symlinks on the given path.
func resolveSymlinkPath(p string) string {
	if resolved, err := filepath.EvalSymlinks(p); err == nil {
		return resolved
	}
	return p
}

// validateWorktreePath checks that deletePath matches a known worktree.
// Returns true if validation passes (and writes error JSON if not).
func validateWorktreePath(w http.ResponseWriter, projectPath, deletePath string) bool {
	cmd := exec.Command("git", "worktree", "list", "--porcelain")
	platform.HideWindow(cmd)
	cmd.Dir = projectPath
	output, _ := cmd.CombinedOutput()
	trees := parseWorktreePorcelain(string(output), projectPath)

	for _, wt := range trees {
		if wt.Path == deletePath {
			if wt.IsCurrent {
				writeJSON(w, http.StatusOK, map[string]interface{}{
					"success": false,
					"error":   "cannot_delete_current",
				})
				return false
			}
			return true
		}
	}
	writeJSON(w, http.StatusForbidden, map[string]interface{}{
		"success": false,
		"error":   "path_not_allowed",
	})
	return false
}

// removeWorktree attempts to remove a git worktree, handling dirty worktree cases.
// Returns true if removal succeeded.
func removeWorktree(w http.ResponseWriter, projectPath, deletePath string, force bool) bool {
	cmd := exec.Command("git", "worktree", "remove", deletePath)
	platform.HideWindow(cmd)
	cmd.Dir = projectPath
	cmd.Env = append(os.Environ(), "LC_ALL=C")
	out, err := cmd.CombinedOutput()
	if err == nil {
		return true
	}

	errMsg := strings.TrimSpace(string(out))
	isDirty := isDirtyWorktreeError(errMsg)

	if isDirty && !force {
		writeJSON(w, http.StatusOK, map[string]interface{}{
			"success": false,
			"error":   "dirty_worktree",
		})
		return false
	}

	if isDirty {
		return forceRemoveWorktree(w, projectPath, deletePath)
	}

	writeJSON(w, http.StatusOK, map[string]interface{}{
		"success":     false,
		"error":       "delete_failed",
		"errorDetail": errMsg,
	})
	return false
}

// isDirtyWorktreeError checks if the git error message indicates a dirty worktree.
func isDirtyWorktreeError(errMsg string) bool {
	return strings.Contains(errMsg, "modified") || strings.Contains(errMsg, "untracked") || strings.Contains(errMsg, "uncommitted")
}

// forceRemoveWorktree force-removes a dirty worktree.
func forceRemoveWorktree(w http.ResponseWriter, projectPath, deletePath string) bool {
	cmd := exec.Command("git", "worktree", "remove", "--force", deletePath)
	platform.HideWindow(cmd)
	cmd.Dir = projectPath
	cmd.Env = append(os.Environ(), "LC_ALL=C")
	out, err := cmd.CombinedOutput()
	if err == nil {
		return true
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{
		"success":     false,
		"error":       "delete_failed",
		"errorDetail": strings.TrimSpace(string(out)),
	})
	return false
}

// serveGitDeleteTag deletes a local tag.
func serveGitDeleteTag(w http.ResponseWriter, r *http.Request) {
	projectPath, ok := requireGitRoot(w, r)
	if !ok {
		return
	}

	if !isGitRepo(projectPath) {
		writeJSON(w, http.StatusBadRequest, map[string]interface{}{
			"success": false,
			"error":   "not_git_repo",
		})
		return
	}

	var body struct {
		Name string `json:"name"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || strings.TrimSpace(body.Name) == "" {
		writeJSON(w, http.StatusBadRequest, map[string]interface{}{
			"success": false,
			"error":   "invalid_request",
		})
		return
	}
	// Validate tag name to prevent argument injection (ISS-152)
	if !isValidGitRefName(body.Name) {
		writeJSON(w, http.StatusBadRequest, map[string]interface{}{
			"success": false,
			"error":   "invalid_tag_name",
		})
		return
	}

	// Use "--" separator to prevent tag name from being interpreted as a flag (ISS-152)
	cmd := exec.Command("git", "tag", "-d", "--", body.Name)
	platform.HideWindow(cmd)
	cmd.Dir = projectPath
	out, err := cmd.CombinedOutput()
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]interface{}{
			"success":     false,
			"error":       "delete_failed",
			"errorDetail": strings.TrimSpace(string(out)),
		})
		return
	}

	writeJSON(w, http.StatusOK, map[string]interface{}{
		"success": true,
	})
}
