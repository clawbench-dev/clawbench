package service

import "clawbench/internal/store"

// Project-path resolution, re-exported so handlers do not have to import
// internal/store directly (archguard rule 3: the handler layer goes through
// service for persistence).
//
// These are thin pass-throughs on purpose. The logic belongs to store (the
// registry is a store-level concept), but a handler asking "which project id is
// this path?" is a normal thing to do — the rule exists to keep handlers off
// the DB, not to forbid the lookup.

var (
	// ProjectIDByPath resolves a path to its project id and reports whether the
	// project is registered.
	ProjectIDByPath = store.ProjectIDByPath
	// ProjectIDForPath resolves a path to its project id, registering it on a
	// miss.
	ProjectIDForPath = store.ProjectIDForPath
	// NormalizeProjectPath canonicalizes a project path.
	NormalizeProjectPath = store.NormalizeProjectPath
)

// GlobalScopeProjectID is the reserved project id for "no project".
const GlobalScopeProjectID = store.GlobalScopeProjectID

// SessionTypeChat is the ordinary 1:1 conversation type (chat_sessions.session_type).
const SessionTypeChat = store.SessionTypeChat

var (
	// ReadDBReady reports whether the database is open.
	ReadDBReady = store.ReadDBReady
	// MessageIndexCounts reports RAG indexing progress (total / indexed rows).
	MessageIndexCounts = store.MessageIndexCounts
	// Cluster cache reads/writes for the message-cluster drawer.
	GetClusterCache      = store.GetClusterCache
	GetClusterMeta       = store.GetClusterMeta
	SaveClusterMetaError = store.SaveClusterMetaError
)
