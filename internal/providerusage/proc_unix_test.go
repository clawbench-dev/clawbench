//go:build !windows

package providerusage

import (
	"os/exec"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestConfigureCommand_CancelWithoutProcess(t *testing.T) {
	cmd := exec.Command("true")
	configureCommand(cmd)
	// Cancel before the process starts must be a no-op, not a panic.
	assert.NotNil(t, cmd.Cancel)
	assert.NoError(t, cmd.Cancel())
}
