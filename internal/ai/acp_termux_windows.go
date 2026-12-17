//go:build windows

package ai

// resolveTermuxCommand is a no-op on Windows: Termux does not exist there and
// Windows has no shebang.
func resolveTermuxCommand(name string, args, env []string) (string, []string) {
	return name, args
}
