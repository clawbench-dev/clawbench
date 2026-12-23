package service

import (
	"time"

	"clawbench/internal/store"
)

// Project-path resolution and the small cluster / index lookups the handler
// layer calls.
//
// The logic belongs to internal/store (the registry is a store-level concept),
// but archguard rule 3 keeps handlers off internal/store directly: a handler
// asking "which project id is this path?" goes through service.
//
// These are real functions that delegate, not the `var X = store.X` aliases the
// split left behind: an alias is a binding that can be reassigned by anyone in
// the package and reads like a variable at the call site; a function keeps the
// direction explicit.

// GlobalScopeProjectID is the reserved project id for "no project".
const GlobalScopeProjectID = store.GlobalScopeProjectID

// SessionTypeChat is the ordinary 1:1 conversation type (chat_sessions.session_type).
const SessionTypeChat = store.SessionTypeChat

// ProjectIDByPath resolves a path to its project id and reports whether the
// project is registered.
func ProjectIDByPath(path string) (int64, bool, error) {
	return store.ProjectIDByPath(path)
}

// ProjectIDForPath resolves a path to its project id, registering it on a miss.
func ProjectIDForPath(path string) (int64, error) {
	return store.ProjectIDForPath(path)
}

// NormalizeProjectPath canonicalizes a project path.
func NormalizeProjectPath(path string) string {
	return store.NormalizeProjectPath(path)
}

// ReadDBReady reports whether the database is open.
func ReadDBReady() bool {
	return store.ReadDBReady()
}

// MessageIndexCounts reports RAG indexing progress (total / indexed rows).
func MessageIndexCounts() (total int, indexed int, err error) {
	return store.MessageIndexCounts()
}

// GetClusterCache returns the message-cluster cache for the quick-send drawer.
func GetClusterCache() ([]store.ClusterCacheEntry, string, time.Time, error) {
	return store.GetClusterCache()
}

// GetClusterMeta returns the cluster job's progress row.
func GetClusterMeta() store.ClusterMeta {
	return store.GetClusterMeta()
}

// SaveClusterMetaError records a cluster job failure.
func SaveClusterMetaError(progress, phase, errMsg string) error {
	return store.SaveClusterMetaError(progress, phase, errMsg)
}
