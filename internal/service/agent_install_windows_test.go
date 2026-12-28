//go:build windows

package service

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"clawbench/internal/platform"

	"github.com/stretchr/testify/require"
)

func TestRunAgentInstallCommand_WindowsNpmPrefix(t *testing.T) {
	t.Setenv("SHELL", "")
	bin := t.TempDir()
	exe, err := os.Executable()
	require.NoError(t, err)
	t.Setenv("CLAWBENCH_TEST_ARGV_EXE", exe)
	t.Setenv("PATH", bin+";"+filepath.Join(os.Getenv("SystemRoot"), "System32"))
	t.Setenv("PATHEXT", ".COM;.EXE;.BAT;.CMD")

	// Mimic npm.cmd's %* forwarding to a native executable without requiring
	// Node.js, npm or a registry. The child test checks the actual argv.
	shim := "@echo off\r\n" +
		`"%CLAWBENCH_TEST_ARGV_EXE%" "-test.run=^TestAgentInstallArgvHelper$" -- %*` + "\r\n"
	require.NoError(t, os.WriteFile(filepath.Join(bin, "npm.cmd"), []byte(shim), 0o600))

	for _, home := range []string{`C:\Users\Alice\clawbench`, `C:\Users\Alice Smith\clawbench`} {
		t.Run(home, func(t *testing.T) {
			t.Setenv("CLAWBENCH_HOME", home)
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			command := platform.WithManagedNpmPrefix("npm install -g pkg")
			output, err := runAgentInstallCommand(ctx, command)
			require.NoError(t, err, "%s", output)
			require.Contains(t, output, "PASS")
		})
	}
}

func TestAgentInstallArgvHelper(t *testing.T) {
	if os.Getenv("CLAWBENCH_TEST_ARGV_EXE") == "" {
		return
	}
	separator := slices.Index(os.Args, "--")
	require.NotEqual(t, -1, separator)
	require.Equal(t, []string{"install", "-g", "pkg", "--prefix=" + platform.ManagedNpmPrefix()}, os.Args[separator+1:])
}
