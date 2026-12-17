package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"sort"
	"strings"
	"sync"
	"time"
)

// BashTool runs a shell command in the working directory.
//
// This is the widest capability in the set: it can read, write, delete and
// reach the network, and no command allowlist changes that (sed -i, tee,
// redirects, find -exec, and any interpreter all write files). Callers must
// therefore treat "exec granted" as "full access granted" — see
// model.ToolPolicy.Normalized, which closes fs.write in when exec is granted.
type BashTool struct {
	// Secrets, when set, are injected into the child process environment as
	// NAME=value entries. Only the secret_run wrapper populates this; the
	// ordinary bash tool leaves it nil so plain shell calls never see saved
	// credentials.
	Secrets map[string]string
}

func (BashTool) Name() string { return toolBashName }

func (BashTool) Snippet() string { return "Run a shell command (git, builds, tests, find)" }

func (BashTool) Guidelines() []string {
	return []string{
		"Use bash for commands, not for reading or searching files: read, glob and grep are more precise and their output is easier to act on.",
		// The tool card shows this line, not the command: without it a run of
		// shell calls is a wall of pipes in the chat.
		"Always write `description` as one short sentence saying what the command does — it is what the user sees in the chat.",
	}
}

func (BashTool) Spec() Spec {
	return Spec{
		Name: toolBashName,
		Description: "Run a shell command in the working directory. Use it for git, builds, tests and file " +
			"inspection (find, grep, ls). Output is truncated to the first and last part when large.",
		Parameters: map[string]any{
			schemaType: schemaObject,
			schemaProperties: map[string]any{
				argCommand: map[string]any{
					schemaType:        schemaString,
					schemaDescription: "Shell command to run. Runs with /bin/sh -c.",
				},
				argDescription: map[string]any{
					schemaType: schemaString,
					schemaDescription: "One short sentence describing what this command does, in the user's " +
						"language. Shown in the tool card instead of the raw command.",
				},
				"timeout": map[string]any{
					schemaType:        schemaInteger,
					schemaDescription: "Timeout in seconds. Omit for the configured default.",
				},
			},
			schemaRequired: []string{argCommand, argDescription},
		},
	}
}

type bashArgs struct {
	Command string `json:"command"`
	Timeout int    `json:"timeout"`
}

// resolveTimeout picks the budget for one call: the caller's per-call override
// wins, otherwise the environment's default, otherwise 120s. Split out of Run
// purely to keep that function's branch count down — the rule is simple but it
// is two branches of a long function.
func resolveTimeout(argTimeout, envTimeout int) int {
	timeout := 120
	if argTimeout > 0 {
		timeout = argTimeout
	} else if envTimeout > 0 {
		timeout = envTimeout
	}
	// Cap so a huge caller-supplied value cannot overflow time.Duration
	// multiplication (which would wrap into an immediate or unexpected deadline).
	if timeout > maxCommandTimeoutSec {
		timeout = maxCommandTimeoutSec
	}
	return timeout
}

// maxCommandTimeoutSec bounds one command's timeout (one hour).
const maxCommandTimeoutSec = 3600

// secretEnv renders Secrets as sorted NAME=value entries. Sorted for a
// deterministic child environment across runs and tests.
func (bt BashTool) secretEnv() []string {
	if len(bt.Secrets) == 0 {
		return nil
	}
	names := make([]string, 0, len(bt.Secrets))
	for name := range bt.Secrets {
		names = append(names, name)
	}
	sort.Strings(names)
	out := make([]string, 0, len(names))
	for _, name := range names {
		out = append(out, name+"="+bt.Secrets[name])
	}
	return out
}

func (bt BashTool) Run(env Env, raw json.RawMessage) Result {
	var args bashArgs
	if err := decodeArgs(raw, &args); err != nil {
		return Result{Text: err.Error(), IsError: true}
	}
	if strings.TrimSpace(args.Command) == "" {
		return Result{Text: "command is empty", IsError: true}
	}

	timeout := resolveTimeout(args.Timeout, env.CommandTimeoutSec)

	// The whole tool call is timed, not just the command: what the caller waits
	// for is the sum of the command and the pipe wait below.
	start := time.Now()

	// Derive the deadline from the TURN's context so the user's cancel button
	// actually stops the command. A background context here would leave an
	// orphan process running after the reply was cancelled.
	base := env.Ctx
	if base == nil {
		base = context.Background()
	}
	ctx, cancel := context.WithTimeout(base, time.Duration(timeout)*time.Second)
	defer cancel()

	// Kill the whole process group on cancel: a shell script spawns children
	// that inherit the pipes, and killing only the leader leaves them running.
	shell, flag := shellCommand()
	cmd := exec.CommandContext(ctx, shell, flag, args.Command)
	cmd.Dir = env.Root
	if envVars := bt.secretEnv(); len(envVars) > 0 {
		cmd.Env = append(os.Environ(), envVars...)
	}
	killGroup := setProcessGroup(cmd)
	killOnCancel := cmd.Cancel

	// WaitDelay bounds how long Wait keeps waiting for the output pipes after
	// the shell has exited. Wait reads it when it runs, so the deadline path can
	// replace it before the kill.
	//
	// The two reasons Wait can keep waiting after the shell is gone need
	// different bounds. A background child that simply holds the pipes
	// (`npm run dev &` , `sleep 5 &`) must not extend the call by more than a
	// couple of seconds — bashWaitDelay. Without it, waitpid has already
	// returned, so the context watcher is gone and Cancel is never called: the
	// tool call waits for the child (or, for a daemon, forever) while the
	// timeout has no effect. Go closes its pipes after this delay, Wait returns
	// exec.ErrWaitDelay, and the output captured so far is kept.
	//
	// When the DEADLINE fired, the whole group was just killed, and anything
	// that left the group (a daemon that setsid'd, a reparented grandchild) can
	// still hold a pipe open for the rest of its own life. That is the case
	// where the timeout appeared to do nothing at all: a 300-second budget
	// produced a 28-minute tool call. cancelWaitDelay is the hard stop for it.
	cmd.WaitDelay = bashWaitDelay(timeout)
	waitForPipes := cmd.WaitDelay
	if killOnCancel != nil {
		cmd.Cancel = func() error {
			cmd.WaitDelay = cancelWaitDelay
			waitForPipes = cancelWaitDelay
			return killOnCancel()
		}
	}
	// Keep stdout and stderr separate so the model can tell "the command
	// failed" from "the command printed to stderr but worked". Both capture
	// writers enforce the size cap as bytes arrive: a command that prints
	// gigabytes must not grow the server's memory before it is truncated.
	//
	// These are writers, not os.Pipe ends, and that is what makes WaitDelay
	// work: exec then owns the pipe and the copying goroutine, and closes them
	// when the delay expires. With StdoutPipe the pipe is the CALLER's, and Go
	// cannot close it — the child holds the write end, so Wait keeps waiting for
	// as long as the background process lives, which is the bug this bounds.
	outW := newBoundedOutput(MaxBashOutputBytes)
	errW := newBoundedOutput(MaxBashOutputBytes)

	// Progress to the caller while the command runs. The callback gets the
	// merged view, assembled exactly like the final text below, so the live
	// display and the result cannot disagree about where stderr starts.
	progress := newProgressReporter(env.OnUpdate)
	snapshot := func() string { return bashOutputText(outW, errW) }
	if progress != nil {
		outW.onWrite = func() { progress.update(snapshot()) }
		errW.onWrite = func() { progress.update(snapshot()) }
	}
	cmd.Stdout = outW
	cmd.Stderr = errW

	runErr := cmd.Run()
	// Everything up to here is the command; a non-zero remainder is the pipe
	// wait, and it is what a caller perceives as "the timeout did nothing".
	pipeWait := time.Since(start)

	// Nothing may be delivered after Run returns: the reporter's final call
	// closes it, so a stray write after this point is dropped, not delivered.
	// The notes appended below (timeout, exit status) are deliberately not part
	// of progress: the live view shows what the command printed.
	finalText := bashOutputText(outW, errW)
	progress.final(finalText)

	// What actually happened, now that Wait has returned. The three outcomes are
	// distinct and were previously conflated:
	//   - timedOut: the turn was cancelled, or our deadline fired AND the kill
	//     is what ended the command.
	//   - leftBackground: the shell itself exited, but a child it started kept
	//     the output pipes open until WaitDelay closed them (ErrWaitDelay).
	//   - cancelled: the user stopped the turn.
	//
	// The kill flag, not ctx.Err() alone, decides "timed out": exec calls Cancel
	// only when the context ends, and a command that finished normally can leave
	// a background child holding the pipes long enough for the deadline to
	// elapse afterwards. Reporting that as "timed out and was killed" is false —
	// nothing killed it — and it hid the real problem: the call had already been
	// held for the command's whole budget by a child the deadline never reached.
	killedByDeadline := killGroup.Load()
	timedOut := ctx.Err() == context.DeadlineExceeded && killedByDeadline
	cancelled := ctx.Err() == context.Canceled && killedByDeadline
	leftBackground := errors.Is(runErr, exec.ErrWaitDelay) && !timedOut && !cancelled

	var b strings.Builder
	b.WriteString(finalText)

	if cancelled {
		fmt.Fprintf(&b, "\n[the command was stopped because the turn was cancelled]")
		return Result{Text: b.String(), IsError: true, Display: firstLine(args.Command)}
	}
	if timedOut {
		fmt.Fprintf(&b, "\n[command timed out after %d seconds and was killed]", timeout)
		return Result{Text: b.String(), IsError: true, Display: firstLine(args.Command)}
	}
	if leftBackground {
		// The shell itself finished; a child it started kept the output pipes
		// open. Saying "timed out and was killed" here was the lie that made this
		// state undiagnosable — nothing was killed, and nothing timed out.
		//
		// The pipe wait is part of how long the call took, so the note says how
		// long that was: a short budget plus a long wait is what a caller sees as
		// "the timeout did nothing".
		fmt.Fprintf(&b, "\n[the command exited%s but left a background process holding its output; "+
			"the output above was captured up to that point and may be truncated. "+
			"The call returned after %s, of which the last %s was spent waiting for that process]",
			exitSuffix(runErr), roundDuration(pipeWait), roundDuration(waitForPipes))
		return Result{Text: b.String(), IsError: false, Display: firstLine(args.Command)}
	}
	if runErr != nil {
		fmt.Fprintf(&b, "\n[exit status: %v]", runErr)
		return Result{Text: b.String(), IsError: true, Display: firstLine(args.Command)}
	}
	return Result{Text: b.String(), Display: firstLine(args.Command)}
}

// cancelWaitDelay is how long Wait may keep waiting for the output pipes after
// the DEADLINE fired and the process group was killed.
//
// It exists because killing the group does not end every holder of the pipes: a
// descendant that left the group (setsid, a daemonized child) keeps its copy of
// the write end, so Wait cannot see EOF. Without a bound here, Wait waited for
// that descendant's whole lifetime and the command's timeout had no visible
// effect — a 300-second budget once produced a 28-minute tool call, and a
// `./scripts/...` run with the 120-second default produced a 27-minute one.
//
// Two seconds on top of the budget: enough for a killed shell's own children to
// be reaped and their tail output drained, short enough that the deadline is
// what the caller sees.
const cancelWaitDelay = 2 * time.Second

// roundDuration renders a wait for a message: whole seconds above one second,
// milliseconds below it.
func roundDuration(d time.Duration) time.Duration {
	if d >= time.Second {
		return d.Round(time.Second)
	}
	return d.Round(time.Millisecond)
}

// bashOutputText assembles the merged stdout/stderr view. Both the progress
// snapshot and the result text go through it, so the live display and the
// final text agree on ordering and the "[stderr]" label.
func bashOutputText(outW, errW *boundedOutput) string {
	var b strings.Builder
	if outW.Len() > 0 {
		b.WriteString(outW.String())
	}
	if errW.Len() > 0 {
		if b.Len() > 0 {
			b.WriteString("\n")
		}
		b.WriteString("[stderr]\n")
		b.WriteString(errW.String())
	}
	if b.Len() == 0 {
		b.WriteString("(no output)")
	}
	return b.String()
}

// exitSuffix renders the exit status part of a "left a background process"
// note, or "" when the shell exited cleanly.
func exitSuffix(err error) string {
	if err == nil || errors.Is(err, exec.ErrWaitDelay) {
		return ""
	}
	return fmt.Sprintf(" with %v", err)
}

// bashWaitDelay is how long Wait waits for the output pipes after the shell
// exited.
//
// It is capped by the command's own timeout so a very long budget does not allow
// the wait to outlive the turn, and floored so a very short budget still drains
// the tail of ordinary output.
//
// It is deliberately shorter than the command's budget: the case this exists for
// is "the shell exited, a background child still holds the pipe". When the whole
// budget has already gone to the command, waiting the same amount again would
// double the wall time of a turn the user is waiting on — and, for `nohup ... &`
// style daemons, would keep doubling it.
func bashWaitDelay(timeoutSec int) time.Duration {
	if timeoutSec <= 0 {
		return minBashWaitDelay
	}
	d := time.Duration(timeoutSec) * time.Second / 2
	if d > maxBashWaitDelay {
		d = maxBashWaitDelay
	}
	if d < minBashWaitDelay {
		d = minBashWaitDelay
	}
	return d
}

const (
	// minBashWaitDelay is the floor: enough for the tail of a normal command's
	// output to be read after the shell exits.
	minBashWaitDelay = 500 * time.Millisecond
	// maxBashWaitDelay is the ceiling: a daemon started by the command must not
	// hold a tool call open longer than this once the shell is gone.
	maxBashWaitDelay = 2 * time.Second
)

// boundedOutput captures a command's output under a fixed memory budget.
//
// The previous implementation buffered the whole stream and truncated
// afterwards, so `cat` on a multi-gigabyte file (or a runaway `yes`) could
// exhaust the process's memory before the cap was ever applied — and this
// process also serves every other chat, terminal and HTTP request. Here the
// cap is enforced while writing: the first half is kept, the last half is
// kept, and the middle is counted and dropped.
//
// Both ends matter: the head says what the command did, the tail says how it
// ended (an error, a summary line, a final test result). Keeping only the head
// hides the failure, which is the part the model needs.
type boundedOutput struct {
	limit int
	head  []byte
	tail  []byte
	total int

	// mu serializes Write, Len and String: the progress snapshot reads them
	// while exec's pipe copier is still writing. It is an ordinary
	// (non-reentrant) mutex, so onWrite must not call back into the buffer.
	mu      sync.Mutex
	onWrite func()
}

func newBoundedOutput(limit int) *boundedOutput {
	return &boundedOutput{limit: limit}
}

func (b *boundedOutput) Write(p []byte) (int, error) {
	written := len(p)
	// The progress hook renders this same buffer, so it runs AFTER the lock is
	// released: the mutex is not reentrant, and calling it under the lock
	// deadlocks on the first write (Len/String would re-lock).
	if hook := b.append(p); hook != nil {
		hook()
	}
	return written, nil
}

// append stores the bytes and returns the progress hook, if any, for the caller
// to run once the lock is gone.
func (b *boundedOutput) append(p []byte) func() {
	b.mu.Lock()
	defer b.mu.Unlock()
	written := len(p)
	half := b.limit / 2
	if half <= 0 {
		// A non-positive budget keeps nothing, but the command still runs:
		// returning an error here would make exec kill it.
		b.total += written
		return b.onWrite
	}
	for len(p) > 0 {
		if len(b.head) < half {
			n := half - len(b.head)
			if n > len(p) {
				n = len(p)
			}
			b.head = append(b.head, p[:n]...)
			p = p[n:]
			continue
		}
		// Bounded chunking keeps a single huge Write from allocating a
		// transient copy as large as itself.
		n := len(p)
		if n > half {
			n = half
		}
		b.tail = append(b.tail, p[:n]...)
		if len(b.tail) > half {
			b.tail = append(b.tail[:0], b.tail[len(b.tail)-half:]...)
		}
		p = p[n:]
	}
	b.total += written
	return b.onWrite
}

// Len reports how many bytes the command produced, not how many were kept.
func (b *boundedOutput) Len() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.total
}

func (b *boundedOutput) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	// Copied under the lock: the underlying values are re-sliced by Write, so
	// reading them unlocked races.
	head, tail, total := string(b.head), string(b.tail), b.total
	if total <= b.limit {
		return head + tail
	}
	omitted := total - len(head) - len(tail)
	return head + fmt.Sprintf("\n[... %d bytes omitted ...]\n", omitted) + tail
}

// firstLine renders a command's first line for the tool card.
func firstLine(cmd string) string {
	if i := strings.IndexByte(cmd, '\n'); i >= 0 {
		return cmd[:i]
	}
	return cmd
}
