package apphost

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestKnownCapabilitiesComeFromTheTable 确认清单校验用的名单就是能力表本身：
// 两边各维护一份时，加能力只改一处的那一半会悄悄失效。
func TestKnownCapabilitiesComeFromTheTable(t *testing.T) {
	specs := CapabilitySpecs()
	if len(specs) != len(KnownCapabilities()) {
		t.Fatalf("table has %d capabilities, validator has %d", len(specs), len(KnownCapabilities()))
	}
	for _, spec := range specs {
		if !IsKnownCapability(spec.Name) {
			t.Fatalf("%q is in the table but not recognized by the manifest validator", spec.Name)
		}
		if strings.TrimSpace(spec.Summary) == "" {
			t.Fatalf("%q has no summary: the docs table would show an empty row", spec.Name)
		}
		if !spec.Invoke && !spec.Backend && !spec.Card && !spec.Reserved {
			t.Fatalf("%q is reachable through no entry and is not marked Reserved", spec.Name)
		}
	}
	if _, ok := LookupCapability("FILE.READ"); !ok {
		t.Fatal("lookup must be case-insensitive, like manifest validation")
	}
}

// TestUnknownCapabilityRejectedByManifest 确认未声明在表里的能力名会让清单加载失败，
// 而不是被静默忽略。
func TestUnknownCapabilityRejectedByManifest(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "manifest.json")
	body := `{"id":"bad","name":"Bad","kind":"frontend","capabilities":["teleport"]}`
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadManifest(path); err == nil {
		t.Fatal("unknown capability must fail manifest validation")
	}
}

// TestCardCapabilityNamesMatchFrontend 确认能力表的 Card 列和前端卡片桥里的
// 清单一致。两边各写一份名单时，加了一项"卡片可用"的能力而前端没跟上，
// 卡片调用会一直报"没声明"。
func TestCardCapabilityNamesMatchFrontend(t *testing.T) {
	src, err := os.ReadFile(filepath.Join("..", "..", "web", "src", "utils", "cardCapabilities.ts"))
	if err != nil {
		t.Fatalf("read card capabilities: %v", err)
	}
	inList := map[string]bool{}
	collecting := false
	for _, line := range strings.Split(string(src), "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "export const CARD_CAPABILITIES") {
			collecting = true
			continue
		}
		if !collecting {
			continue
		}
		if trimmed == "] as const" {
			break
		}
		name := strings.Trim(strings.TrimSuffix(strings.TrimSpace(trimmed), ","), "'")
		if name != "" {
			inList[name] = true
		}
	}
	if len(inList) == 0 {
		t.Fatal("could not parse CARD_CAPABILITIES")
	}
	for _, spec := range CapabilitySpecs() {
		if spec.Card != inList[spec.Name] {
			t.Fatalf("%q: table Card=%v, frontend list=%v", spec.Name, spec.Card, inList[spec.Name])
		}
	}
}
