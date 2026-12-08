package store

import (
	"errors"
	"testing"
)

// A write that runs after the store was torn down must report, not crash.
//
// The writers that reach this state are background ones (a grace-window timer, a
// socket teardown) whose caller is already gone, so a nil *sql.DB dereference
// would take the process down on Windows instead of surfacing anywhere useful.
func TestWriteExec_NilHandleIsAnError(t *testing.T) {
	restore := SetDBForTest(nil, nil)
	t.Cleanup(restore)

	if _, err := WriteExec("UPDATE t SET x = 1"); !errors.Is(err, ErrDBNotReady) {
		t.Fatalf("WriteExec err = %v, want ErrDBNotReady", err)
	}
	if _, err := WriteExecContext(t.Context(), "UPDATE t SET x = 1"); !errors.Is(err, ErrDBNotReady) {
		t.Fatalf("WriteExecContext err = %v, want ErrDBNotReady", err)
	}
}
