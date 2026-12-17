package market

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"clawbench/internal/model"
)

func skillTestZip(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, content := range files {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(content)); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func skillIndexServer(t *testing.T, zipBody []byte, version string) (*httptest.Server, string) {
	t.Helper()
	sum := sha256.Sum256(zipBody)
	digest := hex.EncodeToString(sum[:])
	mux := http.NewServeMux()
	var srv *httptest.Server
	mux.HandleFunc("/skills/index.json", func(w http.ResponseWriter, r *http.Request) {
		_, _ = fmt.Fprintf(w, `{"schemaVersion":1,"name":"Corp","skills":[
			{"id":"find-skills","name":"Find Skills","description":"Find things","version":"%s","publisher":"team",
			 "zipUrl":"%s/skills/pkg.zip","sha256":"%s","size":%d},
			{"id":"other","name":"Other","description":"Another one","version":"1.0.0","publisher":"team",
			 "zipUrl":"%s/skills/pkg.zip","sha256":"%s","size":%d}
		]}`, version, srv.URL, digest, len(zipBody), srv.URL, digest, len(zipBody))
	})
	mux.HandleFunc("/skills/pkg.zip", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(zipBody)
	})
	srv = httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv, digest
}

func TestSkillIndexListDetailInstall(t *testing.T) {
	dir := marketTestEnv(t)
	pkg := skillTestZip(t, map[string]string{
		"find-skills/SKILL.md":  "---\nname: find-skills\n---\n# body\n",
		"find-skills/notes.txt": "hello",
	})
	srv, _ := skillIndexServer(t, pkg, "1.2.0")
	src, err := AddSource(KindSkills, NewSourceRequest{Name: "corp", Type: TypeSkillIndex, URL: srv.URL + "/skills/index.json"})
	if err != nil {
		t.Fatalf("add source: %v", err)
	}

	list, err := List(KindSkills, src.ID, Cursor{}, 50)
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(list.Items) != 2 || list.Items[0].ID != "find-skills" || list.Items[0].InstallName != "find-skills" {
		t.Fatalf("list = %+v", list.Items)
	}
	filtered, err := List(KindSkills, src.ID, Cursor{Query: "another"}, 50)
	if err != nil || len(filtered.Items) != 1 || filtered.Items[0].ID != "other" {
		t.Fatalf("filtered = %+v err=%v", filtered.Items, err)
	}
	limited, err := List(KindSkills, src.ID, Cursor{}, 1)
	if err != nil || len(limited.Items) != 1 {
		t.Fatalf("limited = %+v err=%v", limited.Items, err)
	}
	// Entries with an unsafe id are skipped in the list instead of offered.
	badID := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"schemaVersion":1,"skills":[{"id":"../evil","name":"bad"},{"id":"ok","name":"ok"}]}`))
	}))
	t.Cleanup(badID.Close)
	filteredList, err := (skillIndexAdapter{}).List(Source{ID: "s", Type: TypeSkillIndex, URL: badID.URL}, Cursor{}, 10)
	if err != nil || len(filteredList.Items) != 1 || filteredList.Items[0].ID != "ok" {
		t.Fatalf("unsafe id should be filtered: %+v err=%v", filteredList.Items, err)
	}

	d, err := GetDetail(KindSkills, src.ID, "find-skills")
	if err != nil {
		t.Fatalf("detail: %v", err)
	}
	if d.Skill == nil || d.Skill.Preview != "Find things" {
		t.Fatalf("detail = %+v", d)
	}
	wantDir := filepath.Join(dir, "skills", "market", src.ID, "find-skills")
	if d.Skill.InstallDir != wantDir {
		t.Fatalf("install dir = %q, want %q", d.Skill.InstallDir, wantDir)
	}
	if _, err := GetDetail(KindSkills, src.ID, "missing"); err == nil {
		t.Fatal("missing skill should error")
	}
	if d.Skill.SHA256 == "" {
		t.Fatal("detail should carry the package digest")
	}

	res, err := Install(KindSkills, InstallRequest{SourceID: src.ID, ID: "find-skills"})
	if err != nil {
		t.Fatalf("install: %v", err)
	}
	if !res.OK || res.Name != "find-skills" || res.Version != "1.2.0" || res.Replaced {
		t.Fatalf("install result = %+v", res)
	}
	body, err := os.ReadFile(filepath.Join(wantDir, "SKILL.md"))
	if err != nil || !strings.Contains(string(body), "find-skills") {
		t.Fatalf("installed SKILL.md = %q err=%v", body, err)
	}
	res, err = Install(KindSkills, InstallRequest{SourceID: src.ID, ID: "find-skills"})
	if err != nil || !res.Replaced {
		t.Fatalf("reinstall = %+v err=%v", res, err)
	}
}

func TestSkillIndexRejectsBadEntries(t *testing.T) {
	marketTestEnv(t)
	good := skillTestZip(t, map[string]string{"SKILL.md": "---\nname: x\n---\n"})
	srv, digest := skillIndexServer(t, good, "1.0.0")

	// A source whose index is malformed or unsupported.
	badJSON := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("{"))
	}))
	t.Cleanup(badJSON.Close)
	badSchema := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"schemaVersion":2,"skills":[]}`))
	}))
	t.Cleanup(badSchema.Close)
	for _, rawURL := range []string{badJSON.URL, badSchema.URL} {
		if _, err := (skillIndexAdapter{}).List(Source{ID: "s", Type: TypeSkillIndex, URL: rawURL}, Cursor{}, 10); err == nil {
			t.Fatalf("source %s should fail", rawURL)
		}
	}

	src := Source{ID: "corp", Type: TypeSkillIndex, URL: srv.URL + "/skills/index.json", Enabled: true}
	if _, err := (skillIndexAdapter{}).List(Source{ID: "s", URL: "http://127.0.0.1:1/nope"}, Cursor{}, 10); err == nil {
		t.Fatal("unreachable index should fail")
	}

	// Missing sha256, non-loopback http zipUrl, and unsafe ids are refused.
	cases := []string{
		`{"schemaVersion":1,"skills":[{"id":"a","zipUrl":"https://x/a.zip"}]}`,
		`{"schemaVersion":1,"skills":[{"id":"a","zipUrl":"http://example.com/a.zip","sha256":"` + digest + `"}]}`,
		`{"schemaVersion":1,"skills":[{"id":"a","zipUrl":"not a url","sha256":"` + digest + `"}]}`,
	}
	for i, body := range cases {
		bad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte(body))
		}))
		badSrc := Source{ID: "bad", Type: TypeSkillIndex, URL: bad.URL, Enabled: true}
		if _, _, err := ResolveSkillArchive(badSrc, "a"); err == nil {
			bad.Close()
			t.Fatalf("case %d should be refused", i)
		}
		bad.Close()
	}
	if _, _, err := ResolveSkillArchive(src, "missing"); err == nil {
		t.Fatal("missing skill should fail")
	}
	if _, _, err := ResolveSkillArchive(src, "../evil"); err == nil {
		t.Fatal("unsafe id should fail")
	}

	// Wrong sha256 / wrong size.
	sum := sha256.Sum256([]byte("other"))
	wrong := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "index.json") {
			_, _ = fmt.Fprintf(w, `{"schemaVersion":1,"skills":[{"id":"x","zipUrl":"%s/x.zip","sha256":"%s","size":1}]}`, "http://"+r.Host, hex.EncodeToString(sum[:]))
			return
		}
		_, _ = w.Write(good)
	}))
	t.Cleanup(wrong.Close)
	wrongSrc := Source{ID: "w", Type: TypeSkillIndex, URL: wrong.URL + "/index.json", Enabled: true}
	if _, err := installSkillIndex(wrongSrc, InstallRequest{ID: "x"}); err == nil {
		t.Fatal("sha mismatch should fail")
	}

	// Bad zips: traversal, symlink, no SKILL.md, bad index JSON.
	for i, zipBody := range [][]byte{
		[]byte("not a zip"),
		skillTestZip(t, map[string]string{"../evil.txt": "x", "SKILL.md": "x"}),
		skillTestZip(t, map[string]string{"a.txt": "x"}),
	} {
		dir := t.TempDir()
		if err := extractSkillZip(writeTemp(t, zipBody), dir); err == nil && i < 2 {
			t.Fatalf("case %d extraction should fail", i)
		}
	}
	if _, err := skillRootIn(t.TempDir()); err == nil {
		t.Fatal("empty dir has no SKILL.md")
	}
	if got := skillMarketFlatDir("..", "x"); got != "" {
		t.Fatalf("unsafe dir = %q", got)
	}
}

func writeTemp(t *testing.T, data []byte) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "pkg.zip")
	if err := os.WriteFile(p, data, 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestSkillIndexUpdateCheckAndSourceType(t *testing.T) {
	marketTestEnv(t)
	if !ValidType(KindSkills, TypeSkillIndex) {
		t.Fatal("skill index must be a valid skill source type")
	}
	if _, err := adapterFor(Source{ID: "s", Type: TypeSkillIndex, URL: "http://127.0.0.1:1/i.json"}); err != nil {
		t.Fatalf("adapter: %v", err)
	}
	src := Source{ID: "corp", Type: TypeSkillIndex, URL: "http://127.0.0.1:1/i.json", Enabled: true}
	lookup := func(string, string) *Detail {
		return &Detail{Item: Item{Version: "2.0.0"}}
	}
	row := LedgerRow{Kind: KindSkills, LocalKey: "find-skills", SourceID: "corp", ItemID: "find-skills", Version: "1.0.0"}
	if !rowOutdated(KindSkills, src, row, lookup) {
		t.Fatal("a newer skill version should be outdated")
	}
	row.Version = "2.0.0"
	if rowOutdated(KindSkills, src, row, lookup) {
		t.Fatal("same version must not be outdated")
	}
	hashLookup := func(string, string) *Detail {
		return &Detail{Item: Item{Version: "2.0.0"}, Skill: &SkillDetail{SHA256: "bbb"}}
	}
	row.Hash = "aaa"
	if !rowOutdated(KindSkills, src, row, hashLookup) {
		t.Fatal("changed package hash should be outdated")
	}
	if rowOutdated(KindSkills, src, row, func(string, string) *Detail { return nil }) {
		t.Fatal("missing detail must not be outdated")
	}
	if got := latestLabel(KindSkills, src, row, lookup); got != "2.0.0" {
		t.Fatalf("latest label = %q", got)
	}
	if got := latestLabel(KindSkills, Source{Type: TypeSkillsSh}, row, lookup); got != "" {
		t.Fatalf("skills.sh label = %q", got)
	}
	if got := skillMarketFlatDir("corp", "x"); got != filepath.Join(model.DataDir, "skills", "market", "corp", "x") {
		t.Fatalf("flat dir = %q", got)
	}
}

func patchCentralUncompressedSize(t *testing.T, data []byte, size uint32) []byte {
	t.Helper()
	out := append([]byte(nil), data...)
	sig := []byte{0x50, 0x4b, 0x01, 0x02}
	idx := bytes.Index(out, sig)
	if idx < 0 || idx+28 > len(out) {
		t.Fatal("central directory header not found")
	}
	binary.LittleEndian.PutUint32(out[idx+24:idx+28], size)
	return out
}

func TestSkillIndexExtractionGuards(t *testing.T) {
	marketTestEnv(t)
	// Symlink entries are refused.
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	hdr := &zip.FileHeader{Name: "link"}
	hdr.SetMode(os.ModeSymlink | 0o777)
	w, err := zw.CreateHeader(hdr)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write([]byte("/etc/passwd")); err != nil {
		t.Fatal(err)
	}
	skill, err := zw.Create("SKILL.md")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := skill.Write([]byte("---\nname: x\n---\n")); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := extractSkillZip(writeTemp(t, buf.Bytes()), t.TempDir()); err == nil {
		t.Fatal("symlink entry should be refused")
	}

	// An entry whose declared size lies about its content is refused.
	good := skillTestZip(t, map[string]string{"SKILL.md": strings.Repeat("x", 200)})
	forged := patchCentralUncompressedSize(t, good, 0)
	if err := extractSkillZip(writeTemp(t, forged), t.TempDir()); err == nil {
		t.Fatal("forged uncompressed size should be refused")
	}
}

func TestSkillIndexFetchIsCached(t *testing.T) {
	marketTestEnv(t)
	var hits int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&hits, 1)
		_, _ = w.Write([]byte(`{"schemaVersion":1,"skills":[{"id":"a","name":"A"}]}`))
	}))
	defer srv.Close()
	src := Source{ID: "cachetest", Type: TypeSkillIndex, URL: srv.URL + "/index.json", Enabled: true}
	if _, err := (skillIndexAdapter{}).List(src, Cursor{}, 10); err != nil {
		t.Fatal(err)
	}
	if _, err := (skillIndexAdapter{}).Detail(src, "a"); err != nil {
		t.Fatal(err)
	}
	if _, err := (skillIndexAdapter{}).Detail(src, "a"); err != nil {
		t.Fatal(err)
	}
	if got := atomic.LoadInt32(&hits); got != 1 {
		t.Fatalf("index fetched %d times, want 1", got)
	}
}

func TestSkillIndexLoopbackHTTPS(t *testing.T) {
	marketTestEnv(t)
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"schemaVersion":1,"skills":[{"id":"secure","name":"Secure"}]}`))
	}))
	defer srv.Close()
	src := Source{ID: "tlstest", Type: TypeSkillIndex, URL: srv.URL + "/index.json", Enabled: true}
	list, err := (skillIndexAdapter{}).List(src, Cursor{}, 10)
	if err != nil {
		t.Fatalf("loopback https index failed: %v", err)
	}
	if len(list.Items) != 1 || list.Items[0].ID != "secure" {
		t.Fatalf("items = %+v", list.Items)
	}
}

func TestArchiveURLAllowed(t *testing.T) {
	cases := []struct {
		url, source string
		ok          bool
	}{
		{"https://apps.example.com/a.zip", "http://apps.example.com/index.json", true},
		{"http://127.0.0.1:30000/a.zip", "http://10.0.0.5:30000/index.json", true},
		{"http://10.0.0.5:30000/a.zip", "http://10.0.0.5:30000/index.json", true},
		{"http://10.0.0.5:30001/a.zip", "http://10.0.0.5:30000/index.json", false},
		{"http://evil.example.com/a.zip", "http://10.0.0.5:30000/index.json", false},
		{"ftp://10.0.0.5/a.zip", "http://10.0.0.5:30000/index.json", false},
		{"not a url", "http://10.0.0.5:30000/index.json", false},
	}
	for _, tc := range cases {
		if got := archiveURLAllowed(tc.url, tc.source); got != tc.ok {
			t.Fatalf("archiveURLAllowed(%q, %q) = %v, want %v", tc.url, tc.source, got, tc.ok)
		}
	}
}

func TestSkillIndexLocallyInstalled(t *testing.T) {
	marketTestEnv(t)
	dst := skillMarketFlatDir("corp", "find-skills")
	if err := os.MkdirAll(dst, 0o755); err != nil {
		t.Fatal(err)
	}
	row := LedgerRow{Kind: KindSkills, LocalKey: "find-skills", SourceID: "corp"}
	if !locallyInstalled(KindSkills, row) {
		t.Fatal("flat market install dir should count as installed")
	}
	row.LocalKey = "missing"
	if locallyInstalled(KindSkills, row) {
		t.Fatal("missing skill should not count as installed")
	}
}
