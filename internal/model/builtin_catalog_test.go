package model

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// An intranet install cannot download models.dev. With no snapshot on disk the
// embedded one must be loaded so the built-in agent still knows which models
// read images.
func TestLoadCatalogFromDisk_FallsBackToBuiltin(t *testing.T) {
	origDataDir, origSnapshot := DataDir, CatalogSnapshot()
	t.Cleanup(func() { DataDir = origDataDir; catalogPtr.Store(origSnapshot) })
	DataDir = t.TempDir()
	catalogPtr.Store(nil)

	if err := LoadCatalogFromDisk(); err != nil {
		t.Fatalf("load: %v", err)
	}
	cat := CatalogSnapshot()
	if cat == nil || len(cat.Providers) == 0 {
		t.Fatal("an empty data dir must fall back to the embedded catalog")
	}
	if !ModelSupportsVision(ProviderProtocolAnthropic, "claude-sonnet-4-5") &&
		!ModelSupportsVision(ProviderProtocolOpenAI, "gpt-4o") {
		t.Fatal("the embedded catalog must carry vision flags for well-known models")
	}
}

// A snapshot the data dir already has wins when it is newer than the embedded
// one; otherwise every release would silently roll the user back.
func TestLoadCatalogFromDisk_NewerDiskSnapshotWins(t *testing.T) {
	origDataDir, origSnapshot := DataDir, CatalogSnapshot()
	t.Cleanup(func() { DataDir = origDataDir; catalogPtr.Store(origSnapshot) })
	DataDir = t.TempDir()
	catalogPtr.Store(nil)

	disk := &Catalog{
		FetchedAt:   time.Now().UTC().Add(24 * time.Hour),
		Source:      "test",
		PriceSchema: CatalogPriceSchema,
		Providers: map[string]CatalogProvider{
			"anthropic": {
				ID: "anthropic", Protocol: ProviderProtocolAnthropic,
				Models: []CatalogModel{{ID: "claude-a", Vision: true}},
			},
		},
	}
	data, err := MarshalCatalog(disk)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(CatalogPath()), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(CatalogPath(), data, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := LoadCatalogFromDisk(); err != nil {
		t.Fatalf("load: %v", err)
	}
	got := CatalogSnapshot()
	if got == nil || got.Source != "test" {
		t.Fatalf("a newer disk snapshot must win, got %+v", got)
	}
}

// An older disk snapshot loses to the embedded one.
func TestLoadCatalogFromDisk_OlderDiskSnapshotLosesToBuiltin(t *testing.T) {
	origDataDir, origSnapshot := DataDir, CatalogSnapshot()
	t.Cleanup(func() { DataDir = origDataDir; catalogPtr.Store(origSnapshot) })
	DataDir = t.TempDir()
	catalogPtr.Store(nil)

	disk := &Catalog{
		FetchedAt:   time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC),
		Source:      "old",
		PriceSchema: CatalogPriceSchema,
		Providers: map[string]CatalogProvider{
			"anthropic": {ID: "anthropic", Protocol: ProviderProtocolAnthropic},
		},
	}
	data, _ := MarshalCatalog(disk)
	_ = os.MkdirAll(filepath.Dir(CatalogPath()), 0o755)
	_ = os.WriteFile(CatalogPath(), data, 0o600)

	if err := LoadCatalogFromDisk(); err != nil {
		t.Fatalf("load: %v", err)
	}
	if got := CatalogSnapshot(); got == nil || got.Source == "old" {
		t.Fatalf("the embedded catalog must win over an older disk snapshot, got %+v", got)
	}
}
