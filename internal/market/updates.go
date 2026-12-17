package market

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"clawbench/internal/skill"
)

// Update describes one installed entry whose source has a newer version.
type Update struct {
	Kind           string `json:"kind"`
	LocalKey       string `json:"local_key"`
	Name           string `json:"name"`
	SourceID       string `json:"source_id"`
	ItemID         string `json:"item_id"`
	CurrentVersion string `json:"current_version"`
	LatestVersion  string `json:"latest_version"`
}

const (
	// updatesBudget bounds one GET /api/markets/updates. Sources that have not
	// answered by then are skipped: a slow custom source must not hold the page.
	updatesBudget = 8 * time.Second
	// maxUpdateChecksPerKind bounds how many ledger rows one request checks.
	maxUpdateChecksPerKind = 200
)

// CheckUpdates walks the ledger and reports rows whose source still exists,
// is enabled, and has a newer version (MCP / apps) or a different content hash
// (skills). A source that errors or times out is skipped, never fatal.
func CheckUpdates() []Update {
	kinds := []string{KindMCP, KindSkills, KindApps}
	perKind := make([][]Update, len(kinds))
	var wg sync.WaitGroup
	for i, kind := range kinds {
		wg.Add(1)
		go func(i int, kind string) {
			defer wg.Done()
			perKind[i] = checkUpdatesForKind(kind)
		}(i, kind)
	}
	wg.Wait()
	out := []Update{}
	for _, list := range perKind {
		out = append(out, list...)
	}
	return out
}

func checkUpdatesForKind(kind string) []Update {
	rows, err := LedgerRows(kind)
	if err != nil || len(rows) == 0 {
		return nil
	}
	if len(rows) > maxUpdateChecksPerKind {
		rows = rows[:maxUpdateChecksPerKind]
	}
	ctx, cancel := context.WithTimeout(context.Background(), updatesBudget)
	defer cancel()

	// Fetch each distinct (source, item) detail at most once.
	type checkKey struct{ source, item string }
	cache := map[checkKey]*Detail{}
	lookup := func(sourceID, itemID string) *Detail {
		k := checkKey{sourceID, itemID}
		if d, ok := cache[k]; ok {
			return d
		}
		var d *Detail
		if ctx.Err() == nil {
			if got, err := GetDetail(kind, sourceID, itemID); err == nil {
				d = got
			}
		}
		cache[k] = d
		return d
	}

	var out []Update
	for _, row := range rows {
		src, ok := FindSource(kind, row.SourceID)
		if !ok || !src.Enabled || !locallyInstalled(kind, row) || !rowOutdated(kind, src, row, lookup) {
			continue
		}
		out = append(out, Update{
			Kind: kind, LocalKey: row.LocalKey, Name: row.LocalKey,
			SourceID: row.SourceID, ItemID: row.ItemID,
			CurrentVersion: row.Version, LatestVersion: latestLabel(kind, src, row, lookup),
		})
	}
	return out
}

// rowOutdated reports whether one ledger row differs from what the source
// currently offers: a version change for MCP / apps, a content hash change for
// skills. An unfetchable detail counts as "not outdated" (skip, do not warn).
func rowOutdated(kind string, src Source, row LedgerRow, lookup func(string, string) *Detail) bool {
	if kind == KindSkills {
		if src.Type == TypeSkillIndex {
			d := lookup(row.SourceID, row.ItemID)
			if d == nil {
				return false
			}
			if d.Version != "" && d.Version != row.Version {
				return true
			}
			return d.Skill != nil && d.Skill.SHA256 != "" && row.Hash != "" && !hashesEqual(d.Skill.SHA256, row.Hash)
		}
		return skillOutdated(src, row)
	}
	d := lookup(row.SourceID, row.ItemID)
	return d != nil && d.Version != "" && d.Version != row.Version
}

// locallyInstalled reports whether the ledger row still has something on this
// machine. Uninstalling through the normal pages does not touch the ledger, so
// without this check a removed entry would keep offering an update with no row
// to show. A row whose local copy is gone is skipped, not reported.
func locallyInstalled(kind string, row LedgerRow) bool {
	localKey := row.LocalKey
	switch kind {
	case KindMCP:
		for _, s := range readConfig().MCP.Servers {
			if strings.EqualFold(s.Name, localKey) {
				return true
			}
		}
		return false
	case KindSkills:
		if _, err := os.Stat(filepath.Join(marketSkillsRoot(), "skillssh", localKey)); err == nil {
			return true
		}
		if dir := skillMarketFlatDir(row.SourceID, localKey); dir != "" {
			if st, err := os.Stat(dir); err == nil && st.IsDir() {
				return true
			}
		}
		for _, s := range skill.Global().All() {
			if strings.EqualFold(s.Name, localKey) {
				return true
			}
		}
		return false
	case KindApps:
		dir := filepath.Join(rootDataDir(), "apps", localKey)
		st, err := os.Stat(dir)
		return err == nil && st.IsDir()
	default:
		return false
	}
}

// skillOutdated reports a skills.sh skill whose recorded repository HEAD no
// longer matches the remote. Rows without a recorded hash are never outdated
// (marketplace skills, and installs that could not read the HEAD).
func skillOutdated(src Source, row LedgerRow) bool {
	if row.Hash == "" {
		return false
	}
	hash := skillContentHash(src, row.ItemID)
	return hash != "" && hash != row.Hash
}

// latestLabel is the "new" value shown for an outdated row. Skills return ""
// on purpose: their change is a content hash, which means nothing to a user
// (the UI renders a generic "可更新" for an empty version).
func latestLabel(kind string, src Source, row LedgerRow, lookup func(string, string) *Detail) string {
	if kind == KindSkills {
		if src.Type == TypeSkillIndex {
			if d := lookup(row.SourceID, row.ItemID); d != nil {
				return d.Version
			}
		}
		return ""
	}
	if d := lookup(row.SourceID, row.ItemID); d != nil {
		return d.Version
	}
	return ""
}

// skillContentHash returns the remote HEAD commit of a skills.sh skill's
// repository, or "" when it cannot be fetched.
//
// Installs write an empty hash, so the value is only ever a change marker: a
// skill whose repository has a new HEAD is "outdated". Reading the page and
// then the remote costs one request each, so a failure just means "skip".
func skillContentHash(src Source, itemID string) string {
	ad, err := adapterFor(src)
	if err != nil {
		return ""
	}
	sh, ok := ad.(skillsShAdapter)
	if !ok {
		return ""
	}
	info, err := sh.ResolveInstall(src, itemID)
	if err != nil || info.RepoURL == "" {
		return ""
	}
	_ = info
	return remoteHead(info.RepoURL)
}

// UpdateRequestFor builds the install request for a ledger row, checking that
// the source still exists and is enabled. The handler dispatches the result
// (apps need the app host to commit).
func UpdateRequestFor(kind, localKey string) (InstallRequest, error) {
	row, ok := LedgerRowFor(kind, localKey)
	if !ok {
		return InstallRequest{}, &Error{Kind: ErrNotFound, Msg: "no record of installed entry " + localKey}
	}
	src, found := FindSource(kind, row.SourceID)
	if !found || !src.Enabled {
		return InstallRequest{}, &Error{Kind: ErrNotFound, Msg: "the source this entry came from is gone or disabled"}
	}
	return InstallRequest{SourceID: row.SourceID, ID: row.ItemID, Replace: true, Name: row.LocalKey}, nil
}
