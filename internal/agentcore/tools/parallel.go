package tools

// ParallelSafe reports whether a tool may run concurrently with other calls in
// the same batch.
//
// The default is NOT safe: a tool that does not implement this interface is run
// serially. Failing closed here means a new tool someone forgot to classify
// cannot start racing on the filesystem or the turn budget by accident.
type ParallelSafe interface{ ParallelSafe() bool }

// Deferred marks a tool whose full declaration is withheld from the model
// until the built-in tool_search loads it. The prompt still lists it by name
// and one-line snippet, so the model knows it exists; the schema (which is the
// expensive part, paid on every model call) is only sent once it is loaded.
//
// Only tools that supply this interface can opt in; everything else is
// declared up front, which is the safe default.
type Deferred interface{ Deferred() bool }

// The read-only tools declare it true. They take no locks and write nothing,
// so two of them in one batch cannot interfere.
func (ReadTool) ParallelSafe() bool { return true }

// ReadToolNoVision shares read's implementation and is just as read-only.
func (ReadToolNoVision) ParallelSafe() bool { return true }

func (GlobTool) ParallelSafe() bool { return true }

func (GrepTool) ParallelSafe() bool { return true }

// EditTool, WriteTool, BashTool and the MCP tools deliberately do NOT
// implement ParallelSafe: they change files, spawn processes or reach external
// systems, and a batch that edits two files at once is exactly the case order
// matters in. Nothing in that list can be reasoned about from here — only the
// tool knows what it touches, so failing closed is the only honest default.
//
// The built-in agent's `task` tool (internal/agentcore) is the one non-read-only
// declaration: a `task` call IS the model's statement that this piece of work
// is independent of the others in the batch, and that judgement is the only one
// available — one sub-agent looks exactly like another from the outside. What
// it can still edit is bounded by its own copied, never-widened policy.
