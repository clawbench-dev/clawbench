package service

import (
	"bufio"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"

	"clawbench/internal/platform"
)

// In-app QR sign-in for backends whose CLI can print a scannable code.
//
// A handful of agents (Doubao is the first) can only be signed in by scanning a
// QR code with a phone app — there is no API key and no browser callback. Their
// CLI exposes a machine-readable variant of that flow: `doubao login --qr=png`
// writes the PNG to a temp file, prints `QR_IMAGE=<path>` on stdout, and then
// blocks until the user scans it. This file turns that into a small state
// machine the HTTP layer can poll, so the user does not have to find a terminal
// on the server.
//
// The command ALWAYS comes from BackendSpec.QRLoginCmd (resolved by the
// handler from the registry), never from a request body: this runs a process on
// the machine serving ClawBench, so accepting a caller-supplied string would be
// remote code execution.

const (
	// AgentQRLoginStarting means the process is spawned but the QR image has not
	// been read yet.
	AgentQRLoginStarting = "starting"
	// AgentQRLoginWaiting means the image is ready and the CLI is waiting for a
	// scan.
	AgentQRLoginWaiting = "waiting"
	// AgentQRLoginSuccess means the CLI exited 0 (the account is signed in).
	AgentQRLoginSuccess = "success"
	// AgentQRLoginFailed means the CLI exited non-zero or could not start.
	AgentQRLoginFailed = "failed"
	// AgentQRLoginCancelled means the user closed the dialog (or asked to stop).
	AgentQRLoginCancelled = "cancelled"
	// AgentQRLoginExpired means nobody scanned before the deadline.
	AgentQRLoginExpired = "expired"
	// AgentQRLoginIdle means this process has never started a sign-in for the
	// backend (reported by GET so the client needs no 404 → idle translation).
	AgentQRLoginIdle = "idle"
)

// DefaultAgentQRLoginTimeout bounds one sign-in. The code itself expires much
// sooner, but a person may take a while to pick up the phone; five minutes is
// long enough for that without pinning a process for the rest of the day.
const DefaultAgentQRLoginTimeout = 5 * time.Minute

// qrLoginOutputCap bounds the retained process output. Only the tail is kept:
// the useful part of a failure is the last line, not the banner.
const qrLoginOutputCap = 4 * 1024

var (
	// ErrAgentQRLoginUnavailable means the backend declares no QRLoginCmd.
	ErrAgentQRLoginUnavailable = errors.New("this backend has no in-app QR sign-in")

	qrLoginMu   sync.Mutex
	qrLoginRuns = map[string]*agentQRLoginRun{}

	// Variables so tests can shorten the deadline and replace the argv split.
	agentQRLoginTimeout  = DefaultAgentQRLoginTimeout
	agentQRLoginArgv     = strings.Fields
	agentQRLoginTermWait = 3 * time.Second
)

// AgentQRLoginStatus is the polled view of one backend's sign-in attempt.
type AgentQRLoginStatus struct {
	Backend string `json:"backend"`
	State   string `json:"state"`
	// Image is a data URL (data:image/png;base64,…) so the client needs no
	// second authenticated request and the temp file can disappear immediately.
	Image string `json:"image,omitempty"`
	// Message carries the CLI's failure reason (or a human note for
	// cancelled/expired).
	Message string `json:"message,omitempty"`
}

type agentQRLoginRun struct {
	backend string

	mu      sync.Mutex
	state   string
	image   string
	message string
	output  string
	cmd     *exec.Cmd

	finished chan struct{}
}

func (r *agentQRLoginRun) status() AgentQRLoginStatus {
	r.mu.Lock()
	defer r.mu.Unlock()
	return AgentQRLoginStatus{
		Backend: r.backend,
		State:   r.state,
		Image:   r.image,
		Message: r.message,
	}
}

func (r *agentQRLoginRun) active() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	switch r.state {
	case AgentQRLoginStarting, AgentQRLoginWaiting:
		return true
	}
	return false
}

// finish records a terminal state unless one was already recorded. The first
// terminal state wins: a cancel that lands while the process is exiting must
// not turn "success" into "cancelled".
func (r *agentQRLoginRun) finish(state, message string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	switch r.state {
	case AgentQRLoginSuccess, AgentQRLoginFailed, AgentQRLoginCancelled, AgentQRLoginExpired:
		return false
	}
	r.state = state
	r.message = message
	// The image is the pending credential: once the run is over (or the user
	// gave up) it must not ride along in every polled status response.
	if state == AgentQRLoginCancelled || state == AgentQRLoginExpired {
		r.image = ""
	}
	return true
}

func (r *agentQRLoginRun) setImage(image string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.state != AgentQRLoginStarting && r.state != AgentQRLoginWaiting {
		return
	}
	r.image = image
	r.state = AgentQRLoginWaiting
}

func (r *agentQRLoginRun) appendOutput(line string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.output += line + "\n"
	if len(r.output) > qrLoginOutputCap {
		r.output = r.output[len(r.output)-qrLoginOutputCap:]
	}
}

func (r *agentQRLoginRun) outputTail() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return strings.TrimSpace(r.output)
}

// StartAgentQRLogin starts (or returns the already-running) sign-in for one
// backend. It is idempotent while a run is active: two clicks on the button
// must not spawn two CLIs fighting over the same account store.
func StartAgentQRLogin(backendID, command string) (AgentQRLoginStatus, error) {
	command = strings.TrimSpace(command)
	if command == "" {
		return AgentQRLoginStatus{}, ErrAgentQRLoginUnavailable
	}

	qrLoginMu.Lock()
	if existing, ok := qrLoginRuns[backendID]; ok && existing.active() {
		qrLoginMu.Unlock()
		return existing.status(), nil
	}
	run := &agentQRLoginRun{
		backend:  backendID,
		state:    AgentQRLoginStarting,
		finished: make(chan struct{}),
	}
	qrLoginRuns[backendID] = run
	qrLoginMu.Unlock()

	go run.exec(command)
	return run.status(), nil
}

// GetAgentQRLogin reports the current state, or false when this backend has
// never been started in this process.
func GetAgentQRLogin(backendID string) (AgentQRLoginStatus, bool) {
	qrLoginMu.Lock()
	run, ok := qrLoginRuns[backendID]
	qrLoginMu.Unlock()
	if !ok {
		return AgentQRLoginStatus{}, false
	}
	return run.status(), true
}

// CancelAgentQRLogin stops a running sign-in. Reports whether there was
// anything to cancel.
func CancelAgentQRLogin(backendID string) bool {
	qrLoginMu.Lock()
	run, ok := qrLoginRuns[backendID]
	qrLoginMu.Unlock()
	if !ok || !run.active() {
		return false
	}
	if !run.finish(AgentQRLoginCancelled, "") {
		return false
	}
	run.terminate()
	return true
}

// ShutdownAgentQRLogins stops every running sign-in. Called on server shutdown
// so a pending login does not outlive the process that owns its state.
func ShutdownAgentQRLogins() {
	qrLoginMu.Lock()
	runs := make([]*agentQRLoginRun, 0, len(qrLoginRuns))
	for _, run := range qrLoginRuns {
		runs = append(runs, run)
	}
	qrLoginMu.Unlock()

	for _, run := range runs {
		if run.active() && run.finish(AgentQRLoginCancelled, "") {
			run.terminate()
		}
	}
}

func (r *agentQRLoginRun) exec(command string) {
	defer close(r.finished)

	argv := agentQRLoginArgv(command)
	if len(argv) == 0 {
		r.finish(AgentQRLoginFailed, ErrAgentQRLoginUnavailable.Error())
		return
	}

	//nolint:noctx // The process is bounded by agentQRLoginTimeout, not by a
	// caller context: cancellation must go through terminate() (SIGINT first),
	// because CommandContext would SIGKILL the npm wrapper and orphan the native
	// runtime it spawned.
	cmd := exec.Command(argv[0], argv[1:]...)
	platform.HideWindow(cmd)
	reader, writer := io.Pipe()
	cmd.Stdout = writer
	cmd.Stderr = writer

	r.mu.Lock()
	r.cmd = cmd
	r.mu.Unlock()

	if err := cmd.Start(); err != nil {
		_ = writer.Close()
		r.finish(AgentQRLoginFailed, err.Error())
		return
	}

	timer := time.AfterFunc(agentQRLoginTimeout, func() {
		if r.finish(AgentQRLoginExpired, "") {
			r.terminate()
		}
	})

	scanDone := make(chan struct{})
	go func() {
		defer close(scanDone)
		scanner := bufio.NewScanner(reader)
		scanner.Buffer(make([]byte, 0, 64*1024), 256*1024)
		for scanner.Scan() {
			r.handleLine(scanner.Text())
		}
	}()

	err := cmd.Wait()
	timer.Stop()
	_ = writer.Close()
	<-scanDone

	if err == nil {
		r.finish(AgentQRLoginSuccess, "")
	} else {
		message := r.outputTail()
		if message == "" {
			message = err.Error()
		}
		r.finish(AgentQRLoginFailed, message)
	}
}

func (r *agentQRLoginRun) handleLine(line string) {
	line = strings.TrimRight(line, "\r")
	if line == "" {
		return
	}
	const prefix = "QR_IMAGE="
	if strings.HasPrefix(line, prefix) {
		path := strings.TrimSpace(strings.TrimPrefix(line, prefix))
		if image, err := readQRImage(path); err == nil {
			r.setImage(image)
			return
		}
	}
	r.appendOutput(line)
}

// readQRImage reads the PNG the CLI just wrote and returns it as a data URL.
// The file lives in a scoped temp directory the CLI deletes when it exits, so
// it must be read while the process is still running. A short retry covers the
// (unlikely) case where the line is flushed before the file is closed.
func readQRImage(path string) (string, error) {
	var lastErr error
	for range 5 {
		data, err := os.ReadFile(path)
		if err == nil {
			if len(data) == 0 {
				lastErr = fmt.Errorf("empty QR image")
			} else {
				return "data:image/png;base64," + base64.StdEncoding.EncodeToString(data), nil
			}
		} else {
			lastErr = err
		}
		time.Sleep(100 * time.Millisecond)
	}
	return "", lastErr
}

// terminate asks the process to exit and kills it if it does not.
//
// SIGINT rather than a hard kill because `doubao` on PATH is the npm wrapper:
// it forwards SIGINT/SIGTERM to the native runtime it spawned, while SIGKILL
// would leave that child running (the wrapper cannot forward a signal it never
// receives). Windows does not implement os.Interrupt for child processes, so
// the delayed Kill is what actually stops it there.
func (r *agentQRLoginRun) terminate() {
	r.mu.Lock()
	cmd := r.cmd
	r.mu.Unlock()
	if cmd == nil || cmd.Process == nil {
		return
	}
	_ = cmd.Process.Signal(os.Interrupt)
	proc := cmd.Process
	time.AfterFunc(agentQRLoginTermWait, func() { _ = proc.Kill() })
}
