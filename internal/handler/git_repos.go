package handler

import (
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"clawbench/internal/model"
)

// gitRepoScanMaxDepth bounds how deep the scan looks for nested repositories.
// A workspace of repositories is one level deep and a monorepo's submodules sit
// just under its root; anything deeper is dependency noise, not a project.
const gitRepoScanMaxDepth = 3

// gitRepoScanMaxCount caps one scan. Past this the picker stops being usable
// and the walk starts costing real time on a large tree.
const gitRepoScanMaxCount = 200

// gitRepoNoiseDirs are never descended into: dependency caches and build
// output can contain their own checkouts, and walking them is the expensive
// part of the scan.
var gitRepoNoiseDirs = map[string]struct{}{
	"node_modules": {}, "vendor": {}, "dist": {}, "build": {}, "out": {},
	"target": {}, "venv": {}, ".venv": {}, "__pycache__": {}, "Pods": {},
	"DerivedData": {}, "coverage": {},
}

// gitRepoEntry is one repository the project contains.
type gitRepoEntry struct {
	// Path is project-relative with forward slashes; "." is the project root.
	Path string `json:"path"`
	// Name is the directory name, for the picker's chip.
	Name string `json:"name"`
}

// hasGitDir reports whether dir is the root of a working tree.
//
// .git is a directory in a normal clone and a FILE in a linked worktree or a
// submodule, so presence — not kind — is what identifies a repository.
func hasGitDir(dir string) bool {
	_, err := os.Stat(filepath.Join(dir, ".git"))
	return err == nil
}

// scanGitRepos lists the repositories inside projectPath: the project root
// itself when it is one, plus any nested working tree within
// gitRepoScanMaxDepth.
//
// Hidden directories, dependency/build trees and symlinks are skipped, and a
// nested repository is not descended into — its own checkouts belong to it,
// not to the project. The root is always walked, so the repositories directly
// under a repository root (its submodules) are still found.
func scanGitRepos(projectPath string) []gitRepoEntry {
	repos := []gitRepoEntry{}
	if isGitRepo(projectPath) {
		repos = append(repos, gitRepoEntry{Path: ".", Name: filepath.Base(projectPath)})
	}

	var walk func(dir string, depth int)
	walk = func(dir string, depth int) {
		if depth > gitRepoScanMaxDepth || len(repos) >= gitRepoScanMaxCount {
			return
		}
		entries, err := os.ReadDir(dir)
		if err != nil {
			return
		}
		for _, entry := range entries {
			if len(repos) >= gitRepoScanMaxCount {
				return
			}
			// IsDir() is false for a symlink, so links are not followed: a link
			// loop or a link to a huge external tree must not stall the scan.
			if !entry.IsDir() {
				continue
			}
			name := entry.Name()
			if strings.HasPrefix(name, ".") {
				continue
			}
			if _, noise := gitRepoNoiseDirs[name]; noise {
				continue
			}
			child := filepath.Join(dir, name)
			if hasGitDir(child) {
				rel, relErr := filepath.Rel(projectPath, child)
				if relErr == nil {
					repos = append(repos, gitRepoEntry{Path: filepath.ToSlash(rel), Name: name})
				}
				continue
			}
			walk(child, depth+1)
		}
	}
	walk(projectPath, 1)

	sort.Slice(repos, func(i, j int) bool { return repos[i].Path < repos[j].Path })
	return repos
}

// ServeGitRepos lists the git repositories the current project contains.
//
// GET /api/git/repos
//
// The git panel shows a repository picker only when there is more than one
// repository to choose from; a project that is a single repository keeps its
// previous layout.
func ServeGitRepos(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodGet) {
		return
	}
	projectPath, ok := requireProject(w, r)
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{"repos": scanGitRepos(projectPath)})
}

// requireGitRoot resolves the repository a git request is about.
//
// ?repo=<project-relative path> selects one of the repositories listed by
// ServeGitRepos; empty or "." keeps the project root, so callers that know
// nothing about the picker keep working unchanged.
//
// The path is validated like any other project-relative path (no lexical
// escape, no symlink out of the project) and must actually be a working tree —
// otherwise a request could point git at an arbitrary directory and have it
// walk up into a repository that is not part of the project.
func requireGitRoot(w http.ResponseWriter, r *http.Request) (string, bool) {
	projectPath, ok := requireProject(w, r)
	if !ok {
		return "", false
	}
	rel := strings.TrimSpace(r.URL.Query().Get("repo"))
	if rel == "" || rel == "." {
		return projectPath, true
	}
	absPath, valid := model.ValidatePath(projectPath, rel)
	if !valid || !hasGitDir(absPath) {
		writeLocalizedErrorf(w, r, http.StatusForbidden, "AccessDenied")
		return "", false
	}
	return absPath, true
}
