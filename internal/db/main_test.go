package db

import (
	"os"
	"testing"
)

// TestMain installs the two hooks InitDB now requires.
//
// This package's tests build the schema by hand and assert on the ledger, so
// the service-owned migrations are intentionally no-ops here — InitDB would
// otherwise refuse to run (that refusal is the point: a production caller that
// forgets to install them must not silently skip the data conversion).
func TestMain(m *testing.M) {
	InstallNoopMigrationHooksForTest()
	SetStartupRecovery(func() error { return nil })
	os.Exit(m.Run())
}
