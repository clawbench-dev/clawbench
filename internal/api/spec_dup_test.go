package api

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// TestSpecHasNoDuplicateOperationIDs guards the selector: duplicate ids would
// make operationId-based selection ambiguous.
func TestSpecHasNoDuplicateOperationIDs(t *testing.T) {
	s, err := load()
	require.NoError(t, err)

	seen := map[string]string{}
	for path, item := range s.Paths {
		for _, method := range methodOrder {
			op := item.method(method)
			if op == nil || op.OperationID == "" {
				continue
			}
			where := strings.ToUpper(method) + " " + path
			if prev, dup := seen[op.OperationID]; dup {
				t.Errorf("duplicate operationId %q: %s and %s", op.OperationID, prev, where)
			}
			seen[op.OperationID] = where
		}
	}
}
