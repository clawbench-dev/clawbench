package market

import (
	"path/filepath"

	"clawbench/internal/model"
)

// rootDataDir is the data directory, or "" when it has not been set (tests
// that do not touch disk).
func rootDataDir() string { return model.DataDir }

// skillInstallRoot returns the per-source directory market skills are written
// under: {DataDir}/skills/market/<sourceID>.
func skillInstallRoot(sourceID string) (string, error) {
	if !safeSegment(sourceID) {
		return "", &Error{Kind: ErrLocal, Msg: "unsafe source id"}
	}
	root := marketSkillsRoot()
	if root == "" {
		return "", &Error{Kind: ErrLocal, Msg: "data directory is not configured"}
	}
	return filepath.Join(root, sourceID), nil
}
