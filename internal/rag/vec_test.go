package rag

import (
	"database/sql"
	"math"
	"testing"

	_ "modernc.org/sqlite"
	_ "modernc.org/sqlite/vec"

	"github.com/stretchr/testify/require"
)

func TestSqliteVec_Available(t *testing.T) {
	db, err := sql.Open("sqlite", ":memory:")
	require.NoError(t, err)
	defer db.Close()

	var version string
	err = db.QueryRow("SELECT vec_version()").Scan(&version)
	require.NoError(t, err, "vec_version() should be available")
	t.Logf("sqlite-vec version: %s", version)
}

func TestSerializeFloat32_Roundtrip(t *testing.T) {
	original := []float32{0.1, -0.2, 0.3, 1.5, -99.9}
	blob := serializeFloat32(original)
	result := deserializeFloat32(blob, len(original))
	for i := range original {
		if math.Abs(float64(original[i]-result[i])) > 1e-6 {
			t.Errorf("index %d: expected %v, got %v", i, original[i], result[i])
		}
	}
}

func TestFloat64ToFloat32(t *testing.T) {
	input := []float64{0.1, -0.2, 0.3, 1.5}
	output := float64ToFloat32(input)
	require.Len(t, output, len(input))
	for i := range input {
		require.InDelta(t, float64(output[i]), input[i], 1e-6)
	}
}
