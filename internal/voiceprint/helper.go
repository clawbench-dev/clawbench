package voiceprint

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"sync"
	"time"

	"clawbench/internal/platform"
)

// Segment is one diarization span, in seconds from the start of the audio.
type Segment struct {
	Start   float64 `json:"start"`
	End     float64 `json:"end"`
	Speaker int     `json:"speaker"`
}

// DiarizeResult is what the helper prints.
type DiarizeResult struct {
	Segments []Segment `json:"segments"`
	Speakers int       `json:"speakers"`
}

var client struct {
	mu    sync.Mutex
	cmd   *exec.Cmd
	in    *bufio.Writer
	out   *bufio.Reader
	idle  *time.Timer
	alive bool
}

const helperIdle = 10 * time.Minute

// EmbedPCM returns a unit-length embedding for 16-bit little-endian mono PCM.
// The helper process stays alive between calls because loading the model costs
// roughly ten times the inference itself.
func EmbedPCM(pcm []byte, rate int) ([]float32, error) {
	client.mu.Lock()
	defer client.mu.Unlock()

	req := map[string]any{
		"cmd":     "embed",
		"model":   CampplusPath(),
		"threads": 2,
		"rate":    rate,
		"pcm":     base64.StdEncoding.EncodeToString(pcm),
	}
	var lastErr error
	for range 2 {
		if err := ensureClientLocked(); err != nil {
			return nil, err
		}
		line, err := json.Marshal(req)
		if err != nil {
			return nil, err
		}
		if _, writeErr := client.in.Write(append(line, '\n')); writeErr != nil {
			lastErr = writeErr
			stopClientLocked()
			continue
		}
		if flushErr := client.in.Flush(); flushErr != nil {
			lastErr = flushErr
			stopClientLocked()
			continue
		}
		resp, err := client.out.ReadBytes('\n')
		if err != nil {
			lastErr = err
			stopClientLocked()
			continue
		}
		var out struct {
			OK     bool      `json:"ok"`
			Error  string    `json:"error"`
			Vector []float32 `json:"vector"`
		}
		if err := json.Unmarshal(resp, &out); err != nil {
			lastErr = err
			stopClientLocked()
			continue
		}
		if !out.OK {
			// A model-side refusal (too little audio) is not a broken process.
			return nil, errors.New(out.Error)
		}
		touchClientLocked()
		return out.Vector, nil
	}
	return nil, fmt.Errorf("voiceprint helper: %w", lastErr)
}

// Diarize runs the offline diarizer on a 16 kHz mono wav file. It is a
// one-shot call: diarization is a background job, not a per-sentence check.
func Diarize(ctx context.Context, wav string, clusters int, threshold float64) (DiarizeResult, error) {
	var res DiarizeResult
	cmd := exec.CommandContext(
		ctx, HelperPath(),
		"diarize",
		"--seg-model", PyannotePath(),
		"--emb-model", CampplusPath(),
		"--wav", wav,
		"--clusters", fmt.Sprint(clusters),
		"--threshold", fmt.Sprintf("%.2f", threshold),
		"--threads", "2",
	)
	cmd.Env = helperEnv()
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	platform.HideWindow(cmd)
	out, err := cmd.Output()
	if err != nil {
		msg := stderr.String()
		if msg == "" {
			msg = err.Error()
		}
		return res, errors.New(msg)
	}
	if err := json.Unmarshal(out, &res); err != nil {
		return res, fmt.Errorf("bad helper output: %w", err)
	}
	return res, nil
}

func ensureClientLocked() error {
	if client.alive && client.cmd != nil && client.cmd.Process != nil {
		return nil
	}
	if !fileExists(HelperPath()) {
		return fmt.Errorf("voiceprint helper is not installed (%s)", HelperPath())
	}
	cmd := exec.CommandContext(context.Background(), HelperPath(), "serve")
	cmd.Env = helperEnv()
	platform.HideWindow(cmd)
	in, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		return err
	}
	client.cmd = cmd
	client.in = bufio.NewWriter(in)
	client.out = bufio.NewReader(out)
	client.alive = true
	touchClientLocked()
	return nil
}

func touchClientLocked() {
	if client.idle != nil {
		client.idle.Stop()
	}
	client.idle = time.AfterFunc(helperIdle, func() {
		client.mu.Lock()
		stopClientLocked()
		client.mu.Unlock()
	})
}

func stopClientLocked() {
	if client.idle != nil {
		client.idle.Stop()
		client.idle = nil
	}
	if client.cmd != nil && client.cmd.Process != nil {
		_ = client.cmd.Process.Kill()
		_, _ = client.cmd.Process.Wait()
	}
	client.cmd = nil
	client.in = nil
	client.out = nil
	client.alive = false
}

// StopHelper releases the background process. Tests and shutdown call it.
func StopHelper() {
	client.mu.Lock()
	stopClientLocked()
	client.mu.Unlock()
}

func helperEnv() []string {
	env := os.Environ()
	lib := LibDir()
	if fileExists(lib) || dirExists(lib) {
		env = append(env, "LD_LIBRARY_PATH="+lib+":"+os.Getenv("LD_LIBRARY_PATH"))
	}
	return env
}

func dirExists(path string) bool {
	st, err := os.Stat(path)
	return err == nil && st.IsDir()
}
