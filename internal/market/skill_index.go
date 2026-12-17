package market

import (
	"archive/zip"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"clawbench/internal/model"
	"clawbench/internal/skill"
)

// skillIndexAdapter reads our own skill index format (schemaVersion 1): a JSON
// file listing skill packages as zip downloads with a sha256, mirroring the
// app index. It is what a company-hosted Clawbench Fleet serves for the skill
// center, so skills do not need a git server.
type skillIndexAdapter struct{}

const (
	maxSkillIndexFiles = 5000
	maxSkillIndexBytes = 200 << 20
)

// SkillIndex is index.json for skills.
type SkillIndex struct {
	SchemaVersion int               `json:"schemaVersion"`
	Name          string            `json:"name"`
	Skills        []SkillIndexEntry `json:"skills"`
}

// SkillIndexEntry is one skill in index.json.
type SkillIndexEntry struct {
	ID          string   `json:"id"`
	Name        string   `json:"name"`
	Description string   `json:"description"`
	Version     string   `json:"version"`
	Publisher   string   `json:"publisher"`
	Icon        string   `json:"icon"`
	ZipURL      string   `json:"zipUrl"`
	SHA256      string   `json:"sha256"`
	Size        int64    `json:"size"`
	Categories  []string `json:"categories"`
}

const skillIndexCacheTTL = 30 * time.Second

type skillIndexCacheEntry struct {
	at  time.Time
	idx *SkillIndex
}

var (
	skillIndexCacheMu sync.Mutex
	skillIndexCache   = map[string]skillIndexCacheEntry{}
)

// fetchSkillIndex caches the parsed index briefly. Update checks fetch the
// detail for every installed row in one pass; without this cache a large
// fleet would re-download the same index hundreds of times and exhaust the
// update-check time budget.
func fetchSkillIndex(src Source) (*SkillIndex, error) {
	key := src.ID + "\x00" + src.URL
	skillIndexCacheMu.Lock()
	if entry, ok := skillIndexCache[key]; ok && time.Since(entry.at) < skillIndexCacheTTL {
		skillIndexCacheMu.Unlock()
		return entry.idx, nil
	}
	skillIndexCacheMu.Unlock()

	body, err := getBytes(src, src.URL, maxListBytes)
	if err != nil {
		return nil, err
	}
	var idx SkillIndex
	if err := json.Unmarshal(body, &idx); err != nil {
		return nil, newErr(ErrSource, src.ID, "skill index is not valid JSON: %v", err)
	}
	if idx.SchemaVersion != 1 {
		return nil, newErr(ErrUnsupported, src.ID, "unsupported skill index schemaVersion %d (this build understands 1)", idx.SchemaVersion)
	}
	skillIndexCacheMu.Lock()
	if len(skillIndexCache) >= 64 {
		skillIndexCache = map[string]skillIndexCacheEntry{}
	}
	skillIndexCache[key] = skillIndexCacheEntry{at: time.Now(), idx: &idx}
	skillIndexCacheMu.Unlock()
	return &idx, nil
}

func itemFromSkillEntry(sourceID string, e SkillIndexEntry) Item {
	name := e.Name
	if name == "" {
		name = e.ID
	}
	return Item{
		SourceID:    sourceID,
		ID:          e.ID,
		Name:        name,
		InstallName: e.ID,
		Publisher:   e.Publisher,
		Description: e.Description,
		Version:     e.Version,
		Icon:        e.Icon,
		Categories:  e.Categories,
	}
}

func (skillIndexAdapter) List(src Source, q Cursor, limit int) (ListResult, error) {
	idx, err := fetchSkillIndex(src)
	if err != nil {
		return ListResult{}, err
	}
	needle := strings.ToLower(strings.TrimSpace(q.Query))
	out := ListResult{Items: make([]Item, 0, len(idx.Skills))}
	for _, e := range idx.Skills {
		if !safeSegment(e.ID) {
			continue
		}
		if needle != "" && !strings.Contains(strings.ToLower(e.Name+" "+e.Description+" "+e.ID), needle) {
			continue
		}
		out.Items = append(out.Items, itemFromSkillEntry(src.ID, e))
		if limit > 0 && len(out.Items) >= limit {
			break
		}
	}
	return out, nil
}

func (skillIndexAdapter) Detail(src Source, id string) (*Detail, error) {
	idx, err := fetchSkillIndex(src)
	if err != nil {
		return nil, err
	}
	for _, e := range idx.Skills {
		if e.ID != id {
			continue
		}
		if !safeSegment(e.ID) {
			return nil, newErr(ErrSource, src.ID, "skill id %q is not a safe name", e.ID)
		}
		d := &Detail{Item: itemFromSkillEntry(src.ID, e)}
		d.Skill = &SkillDetail{
			Preview:    e.Description,
			InstallDir: skillMarketFlatDir(src.ID, e.ID),
			SHA256:     e.SHA256,
		}
		return d, nil
	}
	return nil, &Error{Kind: ErrNotFound, Source: src.ID, Msg: "skill " + id + " is not in this index"}
}

// skillMarketFlatDir is the install directory for an indexed skill:
// {DataDir}/skills/market/<source>/<skill>.
func skillMarketFlatDir(sourceID, id string) string {
	if model.DataDir == "" || !safeSegment(sourceID) || !safeSegment(id) {
		return ""
	}
	return joinPath(model.DataDir, "skills", "market", sourceID, id)
}

// ResolveSkillArchive returns the download URL and expected sha256 for a skill
// entry, rejecting entries without an integrity value or an unsafe URL.
func ResolveSkillArchive(src Source, id string) (SkillIndexEntry, string, error) {
	if !safeSegment(id) {
		return SkillIndexEntry{}, "", newErr(ErrVerify, src.ID, "skill id %q is not a safe name", id)
	}
	idx, err := fetchSkillIndex(src)
	if err != nil {
		return SkillIndexEntry{}, "", err
	}
	var entry SkillIndexEntry
	for _, e := range idx.Skills {
		if e.ID == id {
			entry = e
			break
		}
	}
	if entry.ID == "" {
		return SkillIndexEntry{}, "", &Error{Kind: ErrNotFound, Source: src.ID, Msg: "skill " + id + " is not in this index"}
	}
	if entry.SHA256 == "" {
		return SkillIndexEntry{}, "", newErr(ErrVerify, src.ID, "skill %q declares no sha256; refusing to install it", id)
	}
	raw, err := url.Parse(strings.TrimSpace(entry.ZipURL))
	if err != nil || raw.Host == "" {
		return SkillIndexEntry{}, "", newErr(ErrSource, src.ID, "skill %q has an invalid zipUrl %q", id, entry.ZipURL)
	}
	if !archiveURLAllowed(raw.String(), src.URL) {
		return SkillIndexEntry{}, "", newErr(ErrSource, src.ID, "skill %q must use an https zipUrl (or the same http origin as the source)", id)
	}
	return entry, raw.String(), nil
}

func installSkillIndex(src Source, req InstallRequest) (*InstallResult, error) {
	entry, zipURL, err := ResolveSkillArchive(src, req.ID)
	if err != nil {
		return nil, err
	}
	tmp, err := os.CreateTemp("", "clawbench-skill-*.zip")
	if err != nil {
		return nil, newErr(ErrLocal, src.ID, "could not create a temp file: %v", err)
	}
	tmpPath := tmp.Name()
	_ = tmp.Close()
	defer func() { _ = os.Remove(tmpPath) }()
	sum, size, err := downloadToFile(src, zipURL, tmpPath)
	if err != nil {
		return nil, err
	}
	if entry.Size > 0 && size != entry.Size {
		return nil, newErr(ErrVerify, src.ID, "skill %q size mismatch: index says %d bytes, downloaded %d", entry.ID, entry.Size, size)
	}
	if !hashesEqual(entry.SHA256, sum) {
		return nil, newErr(ErrVerify, src.ID, "skill %q sha256 mismatch: index says %s, downloaded %s", entry.ID, entry.SHA256, sum)
	}
	extractDir, err := os.MkdirTemp("", "clawbench-skill-extract-*")
	if err != nil {
		return nil, newErr(ErrLocal, src.ID, "could not create a temp directory: %v", err)
	}
	defer func() { _ = os.RemoveAll(extractDir) }()
	if extractErr := extractSkillZip(tmpPath, extractDir); extractErr != nil {
		return nil, newErr(ErrVerify, src.ID, "skill %q: %v", entry.ID, extractErr)
	}
	root, err := skillRootIn(extractDir)
	if err != nil {
		return nil, newErr(ErrVerify, src.ID, "skill %q: %v", entry.ID, err)
	}
	dst := skillMarketFlatDir(src.ID, entry.ID)
	if dst == "" {
		return nil, newErr(ErrVerify, src.ID, "skill %q has an unsafe install path", entry.ID)
	}
	_, statErr := os.Stat(dst)
	replaced := statErr == nil
	if err := copyDirReplacing(root, dst); err != nil {
		return nil, newErr(ErrLocal, src.ID, "could not copy skill %q: %v", entry.ID, err)
	}
	skill.RescanFilesystem()
	writeLedger(KindSkills, entry.ID, src.ID, entry.ID, entry.Version, entry.SHA256)
	return &InstallResult{OK: true, Name: entry.ID, Version: entry.Version, Replaced: replaced}, nil
}

func extractSkillZip(zipPath, dest string) error {
	zr, err := zip.OpenReader(zipPath)
	if err != nil {
		return errors.New("not a readable zip archive")
	}
	defer func() { _ = zr.Close() }()
	if len(zr.File) > maxSkillIndexFiles {
		return fmt.Errorf("archive holds %d entries, more than the %d allowed", len(zr.File), maxSkillIndexFiles)
	}
	var total int64
	for _, f := range zr.File {
		name := strings.ReplaceAll(f.Name, `\`, "/")
		name = strings.TrimPrefix(name, "./")
		if name == "" || strings.HasSuffix(name, "/") {
			continue
		}
		if strings.HasPrefix(name, "__MACOSX/") || strings.HasSuffix(name, ".DS_Store") {
			continue
		}
		if !safeRelPath(name) {
			return fmt.Errorf("archive entry %q points outside the skill directory", f.Name)
		}
		if f.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("archive entry %q is a symlink", f.Name)
		}
		if f.UncompressedSize64 > uint64(maxSkillIndexBytes) {
			return fmt.Errorf("archive expands beyond %d MiB", maxSkillIndexBytes>>20)
		}
		size := int64(f.UncompressedSize64)
		if total+size > maxSkillIndexBytes {
			return fmt.Errorf("archive expands beyond %d MiB", maxSkillIndexBytes>>20)
		}
		target := filepath.Join(dest, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return err
		}
		written, err := writeZipEntry(f, target, maxSkillIndexBytes-total)
		if err != nil {
			return err
		}
		total += written
	}
	return nil
}

func writeZipEntry(f *zip.File, target string, remaining int64) (int64, error) {
	if f.UncompressedSize64 > uint64(maxSkillIndexBytes) {
		return 0, fmt.Errorf("archive entry is larger than declared")
	}
	declared := int64(f.UncompressedSize64)
	capBytes := remaining
	if declared < capBytes {
		capBytes = declared
	}
	rc, err := f.Open()
	if err != nil {
		return 0, err
	}
	defer func() { _ = rc.Close() }()
	out, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return 0, err
	}
	n, copyErr := io.Copy(out, io.LimitReader(rc, capBytes+1))
	closeErr := out.Close()
	if copyErr != nil {
		return 0, copyErr
	}
	if closeErr != nil {
		return 0, closeErr
	}
	if n > declared {
		return 0, errors.New("archive entry is larger than declared")
	}
	if n > remaining {
		return 0, errors.New("archive expands beyond the size limit")
	}
	return n, nil
}

// skillRootIn finds the directory holding SKILL.md: the archive root, or the
// single wrapper directory packaging tools add.
func skillRootIn(dir string) (string, error) {
	if st, err := os.Stat(filepath.Join(dir, "SKILL.md")); err == nil && !st.IsDir() {
		return dir, nil
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return "", err
	}
	var dirs []string
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		name := e.Name()
		if strings.HasPrefix(name, ".") || name == "__MACOSX" {
			continue
		}
		dirs = append(dirs, filepath.Join(dir, name))
	}
	if len(dirs) == 1 {
		return skillRootIn(dirs[0])
	}
	return "", errors.New("no SKILL.md at the top level")
}
