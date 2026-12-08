package aislowpeer

import "os"

// Main serves the test peer on stdio. Called by the test binary's -peer flag.
func Main() {
	in := os.Stdin
	out := os.Stdout
	_, _ = New(in, out)
	select {}
}
