package market

import (
	"encoding/json"
	"net/url"
	"os"
	"path/filepath"
	"strings"
)

// appIndexAdapter reads our own index.json format. There is no app-store
// standard, so schemaVersion 1 is defined here; fields are only ever added.
type appIndexAdapter struct{}

// AppIndex is index.json.
type AppIndex struct {
	SchemaVersion int             `json:"schemaVersion"`
	Name          string          `json:"name"`
	Apps          []AppIndexEntry `json:"apps"`
}

// AppIndexEntry is one app in index.json.
type AppIndexEntry struct {
	ID                 string   `json:"id"`
	Name               string   `json:"name"`
	Description        string   `json:"description"`
	Version            string   `json:"version"`
	Author             string   `json:"author"`
	Icon               string   `json:"icon"`
	ZipURL             string   `json:"zipUrl"`
	SHA256             string   `json:"sha256"`
	Size               int64    `json:"size"`
	MinPlatformVersion string   `json:"minPlatformVersion"`
	Homepage           string   `json:"homepage"`
	Categories         []string `json:"categories"`
	Capabilities       []string `json:"capabilities"`
}

// fetchAppIndex downloads and validates an index.
func fetchAppIndex(src Source) (*AppIndex, error) {
	body, err := getBytes(src, src.URL, maxListBytes)
	if err != nil {
		return nil, err
	}
	var idx AppIndex
	if err := json.Unmarshal(body, &idx); err != nil {
		return nil, newErr(ErrSource, src.ID, "index.json is not valid JSON: %v", err)
	}
	if idx.SchemaVersion != 1 {
		return nil, newErr(ErrUnsupported, src.ID, "unsupported index schemaVersion %d (this build understands 1)", idx.SchemaVersion)
	}
	return &idx, nil
}

func (appIndexAdapter) List(src Source, q Cursor, limit int) (ListResult, error) {
	idx, err := fetchAppIndex(src)
	if err != nil {
		return ListResult{}, err
	}
	needle := strings.ToLower(strings.TrimSpace(q.Query))
	out := ListResult{Items: make([]Item, 0, len(idx.Apps))}
	for _, a := range idx.Apps {
		if needle != "" && !strings.Contains(strings.ToLower(a.Name+" "+a.Description), needle) {
			continue
		}
		it := itemFromApp(src.ID, a)
		out.Items = append(out.Items, it)
	}
	return out, nil
}

func itemFromApp(sourceID string, a AppIndexEntry) Item {
	return Item{
		SourceID:    sourceID,
		ID:          a.ID,
		Name:        a.Name,
		InstallName: a.ID,
		Publisher:   a.Author,
		Description: a.Description,
		Version:     a.Version,
		Icon:        a.Icon,
		Categories:  a.Categories,
	}
}

func (appIndexAdapter) Detail(src Source, id string) (*Detail, error) {
	idx, err := fetchAppIndex(src)
	if err != nil {
		return nil, err
	}
	for _, a := range idx.Apps {
		if a.ID != id {
			continue
		}
		if normalizeAppID(a.ID) == "" {
			return nil, newErr(ErrSource, src.ID, "app id %q is not a valid app id (lower-case letters, digits, hyphens)", a.ID)
		}
		it := itemFromApp(src.ID, a)
		d := &Detail{Item: it, Homepage: a.Homepage}
		// capabilities is optional in the index; the wire shape must still be
		// an array so clients can read its length without a null check.
		caps := a.Capabilities
		if caps == nil {
			caps = []string{}
		}
		d.App = &AppDetail{
			Size:               a.Size,
			SHA256:             a.SHA256,
			Capabilities:       caps,
			MinPlatformVersion: a.MinPlatformVersion,
		}
		// The manifest inside the archive is the authority on agents / mcp /
		// skills counts; the index does not repeat them.
		return d, nil
	}
	return nil, &Error{Kind: ErrNotFound, Source: src.ID, Msg: "app " + id + " is not in this index"}
}

// ResolveAppArchive returns the absolute download URL and expected sha256 for
// an app entry, validating that the archive URL is https (or loopback http)
// and that a sha256 is present — an app without one is never installed.
func ResolveAppArchive(src Source, id string) (entry AppIndexEntry, zipURL string, err error) {
	idx, err := fetchAppIndex(src)
	if err != nil {
		return AppIndexEntry{}, "", err
	}
	for _, a := range idx.Apps {
		if a.ID == id {
			entry = a
			break
		}
	}
	if entry.ID == "" {
		return AppIndexEntry{}, "", &Error{Kind: ErrNotFound, Source: src.ID, Msg: "app " + id + " is not in this index"}
	}
	if entry.SHA256 == "" {
		return AppIndexEntry{}, "", newErr(ErrVerify, src.ID, "app %q declares no sha256; refusing to install it", id)
	}
	raw, err := url.Parse(strings.TrimSpace(entry.ZipURL))
	if err != nil || raw.Host == "" {
		return AppIndexEntry{}, "", newErr(ErrSource, src.ID, "app %q has an invalid zipUrl %q", id, entry.ZipURL)
	}
	if !archiveURLAllowed(raw.String(), src.URL) {
		return AppIndexEntry{}, "", newErr(ErrSource, src.ID, "app %q must use an https zipUrl (or the same http origin as the source)", id)
	}
	return entry, raw.String(), nil
}

// DownloadAppArchive downloads the package to a temp file and verifies its
// sha256. The file is removed by the caller (the handler stages it and then
// commits), so the temp file lives in the system temp dir, not the app tree.
func DownloadAppArchive(src Source, entry AppIndexEntry, zipURL string) (string, error) {
	tmp, err := os.CreateTemp("", "clawbench-market-app-*.zip")
	if err != nil {
		return "", newErr(ErrLocal, src.ID, "could not create a temp file: %v", err)
	}
	tmpPath := tmp.Name()
	_ = tmp.Close()
	sum, size, err := downloadToFile(src, zipURL, tmpPath)
	if err != nil {
		_ = os.Remove(tmpPath)
		return "", err
	}
	if entry.Size > 0 && size != entry.Size {
		_ = os.Remove(tmpPath)
		return "", newErr(ErrVerify, src.ID, "app %q size mismatch: index says %d bytes, downloaded %d", entry.ID, entry.Size, size)
	}
	if !hashesEqual(entry.SHA256, sum) {
		_ = os.Remove(tmpPath)
		return "", newErr(ErrVerify, src.ID, "app %q sha256 mismatch: index says %s, downloaded %s", entry.ID, entry.SHA256, sum)
	}
	return tmpPath, nil
}

// marketCacheDir is where a cloned marketplace repository lives:
// {DataDir}/market/checkouts/<source>/<slug>. It is NOT under skills/, so the
// skill scanner does not walk the marketplace repo as if it were skills.
func marketCacheDir(sourceID, slug string) (string, error) {
	if sourceID == "" || !safeSegment(sourceID) || !safeSegment(slug) {
		return "", &Error{Kind: ErrLocal, Msg: "unsafe market cache path"}
	}
	return filepath.Join(rootDataDir(), "market", "checkouts", sourceID, slug), nil
}
