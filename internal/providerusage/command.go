package providerusage

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"time"
)

type cappedBuffer struct {
	buf      bytes.Buffer
	limit    int
	overflow bool
}

func (c *cappedBuffer) Write(p []byte) (int, error) {
	if c.buf.Len() >= c.limit {
		c.overflow = true
		return len(p), nil
	}
	remain := c.limit - c.buf.Len()
	if len(p) > remain {
		_, _ = c.buf.Write(p[:remain])
		c.overflow = true
		return len(p), nil
	}
	_, _ = c.buf.Write(p)
	return len(p), nil
}

func (c *cappedBuffer) String() string { return c.buf.String() }

// RunCommand executes a custom command and parses its stdout as a snapshot.
func RunCommand(ctx context.Context, m Monitor) (*Snapshot, error) {
	timeout := time.Duration(m.TimeoutSeconds) * time.Second
	if timeout <= 0 {
		timeout = DefaultTimeoutSeconds * time.Second
	}
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	var cmd *exec.Cmd
	if runtime.GOOS == "windows" {
		cmd = exec.CommandContext(runCtx, "cmd.exe", "/C", m.Command)
	} else {
		cmd = exec.CommandContext(runCtx, "sh", "-c", m.Command)
	}
	env := os.Environ()
	env = append(env, "CLAWBENCH_USAGE_MONITOR="+m.Name, "CLAWBENCH_USAGE_PROVIDER="+m.Provider)
	if m.Secret != "" {
		env = append(env, "CLAWBENCH_USAGE_KEY="+m.Secret)
	}
	cmd.Env = env
	stdout := &cappedBuffer{limit: MaxOutputBytes}
	stderr := &cappedBuffer{limit: MaxStderrBytes}
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	cmd.WaitDelay = 2 * time.Second
	configureCommand(cmd)

	err := cmd.Run()
	if runCtx.Err() == context.DeadlineExceeded {
		return nil, fmt.Errorf("%s", tr("UsageMonitorErrCommandTimeout", map[string]any{"Seconds": m.TimeoutSeconds}))
	}
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			msg := strings.TrimSpace(stderr.String())
			if msg == "" {
				msg = exitErr.Error()
			}
			if len(msg) > 300 {
				msg = msg[:300]
			}
			return nil, fmt.Errorf("%s", tr("UsageMonitorErrCommandExit", map[string]any{keyCode: exitErr.ExitCode(), keyMsg: msg}))
		}
		return nil, fmt.Errorf("%s", tr("UsageMonitorErrCommandFailed", map[string]any{keyErr: err.Error()}))
	}
	if stdout.overflow {
		return nil, fmt.Errorf("%s", tr("UsageMonitorErrCommandTooLarge", map[string]any{"Bytes": MaxOutputBytes}))
	}
	return ParseCommandOutput([]byte(stdout.String()), m.ID, time.Now())
}

// TestRequest is the dry-run payload from the add-monitor drawer.
type TestRequest struct {
	Provider        string `json:"provider"`
	Command         string `json:"command"`
	Secret          string `json:"secret"`
	TimeoutSeconds  int    `json:"timeoutSeconds"`
	IntervalSeconds int    `json:"intervalSeconds"`
	Name            string `json:"name"`
}

// TestMonitor runs one probe without saving the monitor.
func TestMonitor(ctx context.Context, req TestRequest) (*Snapshot, error) {
	m := Monitor{
		Name:            req.Name,
		Provider:        req.Provider,
		Command:         req.Command,
		Secret:          req.Secret,
		TimeoutSeconds:  req.TimeoutSeconds,
		IntervalSeconds: req.IntervalSeconds,
	}.Normalized()
	if m.Name == "" {
		m.Name = "test"
	}
	if !IsValidProvider(m.Provider) {
		return nil, fmt.Errorf("%w: unknown provider %q", ErrInvalid, m.Provider)
	}
	if m.Provider == ProviderCommand && m.Command == "" {
		return nil, fmt.Errorf("%w: command is required", ErrInvalid)
	}
	return runOne(ctx, m)
}

func runOne(ctx context.Context, m Monitor) (*Snapshot, error) {
	if m.Provider == ProviderCommand {
		return RunCommand(ctx, m)
	}
	return FetchBuiltin(ctx, m)
}
