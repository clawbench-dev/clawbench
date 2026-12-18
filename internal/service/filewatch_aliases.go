package service

import "clawbench/internal/filewatch"

// File-watch bookkeeping lives in internal/filewatch: fsnotify plumbing,
// per-client debounce and refcounted directory watches — none of it touches a
// session. The handler reads the singleton directly from that package
// (filewatch.GlobalFileWatcher): it is a mutable package variable, and a var
// alias would only copy the pointer at init time.

type (
	FileWatcher = filewatch.FileWatcher
	WatchEvent  = filewatch.WatchEvent
)

const MaxMediaWatchPaths = filewatch.MaxMediaWatchPaths

var (
	InitFileWatcher = filewatch.InitFileWatcher
	StopFileWatcher = filewatch.StopFileWatcher
)
