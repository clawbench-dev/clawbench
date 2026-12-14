package selfimprove

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// SessionProgress records how far one archived session has been processed. It
// is the reason a nightly pass never re-reads the same conversation: the next
// pass only picks up sessions that were never processed, or that got new
// messages after LastMessageID.
//
//	{DataDir}/self-improve/processed/<session_id>.json
type SessionProgress struct {
	SessionID string `json:"sessionId"`
	ProjectID int64  `json:"projectId"`
	// LastMessageID is the highest chat_history id fed to the model. 0 means
	// the session had no messages when it was attempted.
	LastMessageID int64 `json:"lastMessageId"`
	// Messages is how many messages were considered this time.
	Messages int `json:"messages"`
	// Proposed is how many records landed in the review queue (memory + skill).
	Proposed int `json:"proposed"`
	// Memory and Skills split Proposed by type, for the "proposed M" line.
	Memory int `json:"memory,omitempty"`
	Skills int `json:"skills,omitempty"`
	// Confirmed is how many existing memories were re-confirmed (metadata
	// only), and Dropped how many validated findings the per-session budget
	// cut. Both are recorded so a quiet pass can be told apart from a cut one.
	Confirmed int `json:"confirmed,omitempty"`
	Dropped   int `json:"dropped,omitempty"`
	// OK is false when the analysis failed; Error says why. A failed session
	// is retried on the next pass.
	OK        bool      `json:"ok"`
	Error     string    `json:"error,omitempty"`
	Processed time.Time `json:"processedAt"`
}

func processedDir() string { return filepath.Join(Root(), "processed") }

func progressPath(sessionID string) (string, error) {
	if !validID(sessionID) {
		return "", fmt.Errorf("selfimprove: invalid session id %q", sessionID)
	}
	return filepath.Join(processedDir(), sessionID+".json"), nil
}

// SaveProgress writes one session's progress record atomically.
func SaveProgress(p SessionProgress) error {
	path, err := progressPath(p.SessionID)
	if err != nil {
		return err
	}
	if Root() == "" {
		return errors.New("selfimprove: data dir not resolved")
	}
	data, err := json.MarshalIndent(p, "", "  ")
	if err != nil {
		return fmt.Errorf("selfimprove: encode progress %s: %w", p.SessionID, err)
	}
	storeMu.Lock()
	defer storeMu.Unlock()
	return writeFileAtomic(path, data)
}

// LoadProgress returns one session's progress. A missing file is (zero, false,
// nil), not an error: "never processed" is the normal state.
func LoadProgress(sessionID string) (SessionProgress, bool, error) {
	path, err := progressPath(sessionID)
	if err != nil {
		return SessionProgress{}, false, err
	}
	storeMu.Lock()
	defer storeMu.Unlock()
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return SessionProgress{}, false, nil
	}
	if err != nil {
		return SessionProgress{}, false, fmt.Errorf("selfimprove: read progress %s: %w", sessionID, err)
	}
	var p SessionProgress
	if err := json.Unmarshal(data, &p); err != nil {
		return SessionProgress{}, false, fmt.Errorf("selfimprove: decode progress %s: %w", sessionID, err)
	}
	return p, true, nil
}

// ListProgress returns every progress record, newest first. Corrupt files are
// skipped: one bad record must not hide the rest of the pass.
func ListProgress() []SessionProgress {
	storeMu.Lock()
	defer storeMu.Unlock()
	entries, err := os.ReadDir(processedDir())
	if err != nil {
		return nil
	}
	out := make([]SessionProgress, 0, len(entries))
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		data, err := os.ReadFile(filepath.Join(processedDir(), e.Name()))
		if err != nil {
			continue
		}
		var p SessionProgress
		if json.Unmarshal(data, &p) != nil || p.SessionID == "" {
			continue
		}
		out = append(out, p)
	}
	sortByProcessedDesc(out)
	return out
}

// PruneOrphanProgress deletes progress records older than cutoff whose
// session is no longer listed by the source. Those sessions were purged; the
// progress file is the only thing left and serves nothing (design 18.6).
// known is the set of session ids the source still reports.
func PruneOrphanProgress(known map[string]bool, cutoff time.Time) int {
	storeMu.Lock()
	defer storeMu.Unlock()
	entries, err := os.ReadDir(processedDir())
	if err != nil {
		return 0
	}
	removed := 0
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		id := strings.TrimSuffix(e.Name(), ".json")
		if known[id] {
			continue
		}
		info, err := e.Info()
		if err != nil || !info.ModTime().Before(cutoff) {
			continue
		}
		if os.Remove(filepath.Join(processedDir(), e.Name())) == nil {
			removed++
		}
	}
	return removed
}

func sortByProcessedDesc(list []SessionProgress) {
	sort.Slice(list, func(i, j int) bool {
		return list[i].Processed.After(list[j].Processed)
	})
}
