//go:build !windows

package ai

import (
	"bufio"
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// termuxPrefix is the Termux installation root. It is a variable so tests can
// point it at a fixture directory.
var termuxPrefix = "/data/data/com.termux/files/usr"

// resolveTermuxCommand rewrites the exec path/args of a command that cannot be
// exec'd directly on Termux so it runs through the Termux shell (issue #835).
//
// Go spawns agents with a raw execve, bypassing libc, so libtermux-exec's
// LD_PRELOAD rewrite of "/usr/bin/env" never happens. Termux has no
// /usr/bin/env: a CLI script starting with "#!/usr/bin/env node" fails with
// ENOENT before it ever runs. The Termux shell, however, is a normal bionic
// binary whose own execs go through libtermux-exec — so running the CLI via
// `$PREFIX/bin/sh -c 'exec <script> <args>'` (not `sh <script>`, which would
// treat the script as shell code) restores the rewrite. The `exec` lets the
// script replace the shell, so the process tree looks the same as a direct
// spawn.
//
// Only applied when the host looks like Termux (argv[0] or HOME under the
// Termux prefix) and the script's shebang names an interpreter that does not
// exist on the host: the kernel reports a missing interpreter as ENOENT on
// the script itself, indistinguishable from a missing binary, so rewriting on
// every host would mask real errors behind a shell's "not found". A script
// whose interpreter is present keeps the direct spawn.
//
// Returns the path and args to exec unchanged on every other host, and
// rewritten == false so the caller keeps the absolute path exec.Command
// already resolved — returning the bare command name there would destroy the
// PATH lookup and fail with "fork/exec <name>: no such file or directory".
func resolveTermuxCommand(name string, args, env []string) (path string, outArgs []string, rewritten bool) {
	if !isTermuxHost() {
		return name, args, false
	}
	script := executableScriptPath(name, env)
	if script == "" || shebangInterpreterExists(script) {
		return name, args, false
	}
	shell := termuxSh()
	words := make([]string, 0, len(args)+1)
	words = append(words, shellQuote(script))
	for _, a := range args {
		words = append(words, shellQuote(a))
	}
	return shell, []string{shell, "-c", "exec " + strings.Join(words, " ")}, true
}

// applyTermuxCommand applies resolveTermuxCommand to a command that
// exec.Command has already prepared. It only touches cmd.Path/cmd.Args when
// the command was actually rewritten: cmd.Path already holds the absolute path
// exec.Command resolved from PATH, and writing the bare command name back would
// break the exec with "fork/exec <name>: no such file or directory".
func applyTermuxCommand(cmd *exec.Cmd, name string, args, env []string) {
	path, outArgs, rewritten := resolveTermuxCommand(name, args, env)
	if !rewritten {
		return
	}
	cmd.Path = path
	cmd.Args = outArgs
}

// isTermuxHost reports whether this process runs under Termux: the binary or
// the home directory lives under the Termux prefix. Mirrors the check in
// cmd/server/android_resolver.go (issue #679).
func isTermuxHost() bool {
	if len(os.Args) > 0 && strings.HasPrefix(os.Args[0], termuxPrefix) {
		return true
	}
	home, _ := os.LookupEnv("HOME")
	return home != "" && strings.HasPrefix(home, termuxPrefix)
}

// termuxSh returns the Termux shell, preferring $PREFIX/bin/sh when PREFIX is
// set (a launcher may run the binary as "./clawbench" with PREFIX only), else
// the fixed Termux prefix.
func termuxSh() string {
	prefix, _ := os.LookupEnv("PREFIX")
	if prefix == "" {
		prefix = termuxPrefix
	}
	return filepath.Join(prefix, "bin", "sh")
}

// executableScriptPath resolves name the way exec.Command would (through
// PATH when it has no slash) and returns its absolute path when it is an
// executable script (starts with "#!"), else "".
func executableScriptPath(name string, env []string) string {
	if name == "" {
		return ""
	}
	if !strings.ContainsRune(name, '/') {
		pathEnv, _ := lookupEnv(env, "PATH")
		name = lookPathIn(name, pathEnv)
		if name == "" {
			return ""
		}
	}
	abs, err := filepath.Abs(name)
	if err != nil {
		return ""
	}
	f, err := os.Open(abs)
	if err != nil {
		return ""
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil || info.IsDir() || info.Mode()&0o111 == 0 {
		return ""
	}
	// The kernel only interprets a shebang when it is the very first bytes.
	var head [2]byte
	if _, err := f.Read(head[:]); err != nil || !bytes.Equal(head[:], []byte("#!")) {
		return ""
	}
	return abs
}

// shebangInterpreterExists reports whether the interpreter named on the
// script's first line is present on this host. For "#!/usr/bin/env X" the
// checked path is "/usr/bin/env" itself — which is what Termux lacks.
func shebangInterpreterExists(script string) bool {
	line, ok := firstLine(script)
	if !ok {
		return true
	}
	fields := strings.Fields(strings.TrimSpace(strings.TrimPrefix(line, "#!")))
	if len(fields) == 0 {
		return false
	}
	_, err := os.Stat(fields[0])
	return err == nil
}

// firstLine returns the script's first line without its line ending.
func firstLine(script string) (string, bool) {
	f, err := os.Open(script)
	if err != nil {
		return "", false
	}
	defer func() { _ = f.Close() }()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 4096), 64*1024)
	if !sc.Scan() {
		return "", false
	}
	return strings.TrimRight(sc.Text(), "\r"), true
}

// lookPathIn resolves name against an explicit PATH value, the way
// exec.LookPath does against the process environment.
func lookPathIn(name, pathEnv string) string {
	if name == "" {
		return ""
	}
	for _, dir := range filepath.SplitList(pathEnv) {
		if dir == "" {
			continue
		}
		candidate := filepath.Join(dir, name)
		if info, err := os.Stat(candidate); err == nil && !info.IsDir() && info.Mode()&0o111 != 0 {
			return candidate
		}
	}
	return ""
}

func lookupEnv(env []string, key string) (string, bool) {
	prefix := key + "="
	for i := len(env) - 1; i >= 0; i-- {
		if strings.HasPrefix(env[i], prefix) {
			return env[i][len(prefix):], true
		}
	}
	return "", false
}

func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}
