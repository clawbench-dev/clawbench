package tools

// ParallelSafe reports whether a tool may run concurrently with other calls in
// the same batch.
//
// The default is NOT safe: a tool that does not implement this interface is run
// serially. Failing closed here means a new tool someone forgot to classify
// cannot start racing on the filesystem or the turn budget by accident.
type ParallelSafe interface{ ParallelSafe() bool }

// The read-only tools declare it true. They take no locks and write nothing,
// so two of them in one batch cannot interfere.
func (ReadTool) ParallelSafe() bool { return true }

// ReadToolNoVision shares read's implementation and is just as read-only.
func (ReadToolNoVision) ParallelSafe() bool { return true }

func (GlobTool) ParallelSafe() bool { return true }

func (GrepTool) ParallelSafe() bool { return true }

// EditTool, WriteTool, BashTool and sub-agent work deliberately do NOT
// implement ParallelSafe: they change files or the budget, and a batch that
// edits two files at once is exactly the case order matters in.
