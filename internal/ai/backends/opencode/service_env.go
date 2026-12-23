package opencode

import (
	"encoding/json"
	"errors"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
)

// disableFreeModelsEnv hides OpenCode's built-in free models ("opencode/*-free")
// when set to "1" or "true".
const disableFreeModelsEnv = "OPENCODE_DISABLE_FREE_MODELS"

// serviceConfigEnv returns the environment `opencode acp` needs in order to
// offer the same models as the user's own OpenCode.
//
// OpenCode v2 keeps environment for its background server in the `env` map of
// service.json, and applies it only when it launches `opencode serve --service`.
// `opencode acp` hosts its own server in-process and never reads that map, so a
// user who turned the free models off there still got all of them in ClawBench's
// model picker (`opencode models`, which asks the background server, did not
// list them).
//
// Only the model-visibility switch is forwarded, not the whole map: spawn-hook
// entries are appended after the model-provider environment, so forwarding e.g.
// an OPENAI_API_KEY from here would silently override the provider bound to the
// agent. The value wins over an inherited one, matching how OpenCode merges the
// map over process.env.
//
// The file is read on every spawn so that a change takes effect on the next
// model refresh, without restarting ClawBench.
func serviceConfigEnv() []string {
	path := serviceConfigPath()
	if path == "" {
		return nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			slog.Warn("opencode: cannot read service config", slog.String("path", path), slog.String("error", err.Error()))
		}
		return nil
	}
	var cfg struct {
		Env map[string]string `json:"env"`
	}
	if err := json.Unmarshal(data, &cfg); err != nil {
		slog.Warn("opencode: cannot parse service config", slog.String("path", path), slog.String("error", err.Error()))
		return nil
	}
	value, ok := cfg.Env[disableFreeModelsEnv]
	if !ok {
		return nil
	}
	return []string{disableFreeModelsEnv + "=" + value}
}

// serviceConfigPath locates service.json with OpenCode's own rules:
// OPENCODE_CONFIG_DIR, else $XDG_CONFIG_HOME/opencode, else ~/.config/opencode
// (on Windows too).
func serviceConfigPath() string {
	const name = "service.json"
	if dir := os.Getenv("OPENCODE_CONFIG_DIR"); dir != "" {
		return filepath.Join(dir, name)
	}
	if dir := os.Getenv("XDG_CONFIG_HOME"); dir != "" {
		return filepath.Join(dir, "opencode", name)
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return ""
	}
	return filepath.Join(home, ".config", "opencode", name)
}
