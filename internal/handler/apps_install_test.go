package handler

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"errors"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"clawbench/internal/agentstore"
	"clawbench/internal/apphost"
	"clawbench/internal/model"
	"clawbench/internal/store"
	"clawbench/internal/testfixtures"
)

// withInstallHost 装配一个只带清单注册表的应用托管（起停器为空——安装流程
// 对没在跑的应用不需要它）。
func withInstallHost(t *testing.T) *apphost.Registry {
	t.Helper()
	reg := apphost.NewRegistry(t.TempDir())
	SetAppHost(&AppHostRuntime{Registry: reg})
	t.Cleanup(func() { SetAppHost(nil) })
	return reg
}

// zipBody 造一个 multipart 请求体，`file` 字段是一份 zip。
func zipBody(t *testing.T, entries map[string]string) (*bytes.Buffer, string) {
	t.Helper()
	var archive bytes.Buffer
	zw := zip.NewWriter(&archive)
	for name, body := range entries {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}

	var form bytes.Buffer
	mw := multipart.NewWriter(&form)
	fw, err := mw.CreateFormFile("file", "app.zip")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fw.Write(archive.Bytes()); err != nil {
		t.Fatal(err)
	}
	if err := mw.Close(); err != nil {
		t.Fatal(err)
	}
	return &form, mw.FormDataContentType()
}

func postInstall(t *testing.T, form *bytes.Buffer, contentType string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/api/apps/_install", form)
	req.Header.Set("Content-Type", contentType)
	rec := httptest.NewRecorder()
	ServeAppInstall(rec, req)
	return rec
}

const testAppManifest = `{"id":"hello","name":"Hello","kind":"frontend","entry":"index.html"}`

func TestServeAppInstallUploadsAnArchive(t *testing.T) {
	reg := withInstallHost(t)
	form, ct := zipBody(t, map[string]string{
		"hello/manifest.json": testAppManifest,
		"hello/index.html":    "<h1>hi</h1>",
	})

	rec := postInstall(t, form, ct)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
	var body struct {
		ID       string `json:"id"`
		Name     string `json:"name"`
		Replaced bool   `json:"replaced"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body.ID != "hello" || body.Name != "Hello" || body.Replaced {
		t.Fatalf("body = %+v", body)
	}
	if _, ok := reg.Get("hello"); !ok {
		t.Fatal("the app was not registered")
	}
	if _, err := os.Stat(filepath.Join(reg.Root(), "hello", "index.html")); err != nil {
		t.Fatalf("page missing: %v", err)
	}
}

func TestServeAppInstallOverwritesTheSameApp(t *testing.T) {
	reg := withInstallHost(t)
	form, ct := zipBody(t, map[string]string{
		"hello/manifest.json": testAppManifest,
		"hello/index.html":    "old",
	})
	if rec := postInstall(t, form, ct); rec.Code != http.StatusOK {
		t.Fatalf("first install: %d %s", rec.Code, rec.Body.String())
	}

	form2, ct2 := zipBody(t, map[string]string{
		"hello/manifest.json": testAppManifest,
		"hello/index.html":    "new",
	})
	rec := postInstall(t, form2, ct2)
	if rec.Code != http.StatusOK {
		t.Fatalf("second install: %d %s", rec.Code, rec.Body.String())
	}
	var body struct {
		Replaced bool `json:"replaced"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &body)
	if !body.Replaced {
		t.Fatal("an overwrite must report replaced=true")
	}
	got, err := os.ReadFile(filepath.Join(reg.Root(), "hello", "index.html"))
	if err != nil || string(got) != "new" {
		t.Fatalf("page = %q, err = %v", got, err)
	}
}

func TestServeAppInstallRejectsJunk(t *testing.T) {
	withInstallHost(t)

	t.Run("no file field", func(t *testing.T) {
		var form bytes.Buffer
		mw := multipart.NewWriter(&form)
		if err := mw.Close(); err != nil {
			t.Fatal(err)
		}
		rec := postInstall(t, &form, mw.FormDataContentType())
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400", rec.Code)
		}
	})

	t.Run("not a zip", func(t *testing.T) {
		var form bytes.Buffer
		mw := multipart.NewWriter(&form)
		fw, err := mw.CreateFormFile("file", "app.zip")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := fw.Write([]byte("definitely not a zip")); err != nil {
			t.Fatal(err)
		}
		if err := mw.Close(); err != nil {
			t.Fatal(err)
		}
		rec := postInstall(t, &form, mw.FormDataContentType())
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
		}
		if !bytes.Contains(rec.Body.Bytes(), []byte("not a readable zip")) {
			t.Fatalf("body = %s", rec.Body.String())
		}
	})

	t.Run("no manifest", func(t *testing.T) {
		form, ct := zipBody(t, map[string]string{"hello/index.html": "x"})
		rec := postInstall(t, form, ct)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
		}
	})

	t.Run("wrong method", func(t *testing.T) {
		rec := httptest.NewRecorder()
		ServeAppInstall(rec, httptest.NewRequest(http.MethodGet, "/api/apps/_install", http.NoBody))
		if rec.Code != http.StatusMethodNotAllowed {
			t.Fatalf("status = %d, want 405", rec.Code)
		}
	})

	t.Run("hosting off", func(t *testing.T) {
		SetAppHost(nil)
		form, ct := zipBody(t, map[string]string{"hello/manifest.json": testAppManifest})
		rec := postInstall(t, form, ct)
		if rec.Code != http.StatusServiceUnavailable {
			t.Fatalf("status = %d, want 503", rec.Code)
		}
		SetAppHost(&AppHostRuntime{Registry: apphost.NewRegistry(t.TempDir())})
	})
}

// 路由：安装请求必须由平台路由接住，而不是被当成"某个应用 id 是 _install"
// 转发出去。走真实的分派函数，因为生产里路径就是唯一的决定者。
func TestInstallRoutesReachThePlatformHandler(t *testing.T) {
	withInstallHost(t)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/apps/_install", http.NoBody)
	testRouter(req).ServeHTTP(rec, req)
	// 空请求体只会得到"缺 file 字段"的 400；落到转发层会是 404（没有这个
	// 应用）或 409（没在跑），都不是这个码。
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
}

// TestServeAppInstallReinstallReenablesAgents: 覆盖安装（重装）把应用声明的
// 智能体一律重新启用，不管它当初为什么被停用（这里模拟用户手动停用）。
func TestServeAppInstallReinstallReenablesAgents(t *testing.T) {
	withInstallHost(t)

	db, err := testfixtures.InMemoryDB()
	if err != nil {
		t.Fatalf("in-memory db: %v", err)
	}
	cleanup := store.SetDBForTest(db, db)
	origList := model.GetAgentList()
	origMap := make(map[string]*model.Agent, len(origList))
	for _, a := range origList {
		origMap[a.ID] = a
	}
	origDefault := model.DefaultAgentID
	t.Cleanup(func() {
		cleanup()
		_ = db.Close()
		model.DefaultAgentID = origDefault
		model.ReplaceAgents(origMap, origList)
	})

	model.ReplaceAgents(nil, nil)
	def := &model.Agent{
		ID: "codebuddy", Name: "Default", Backend: "codebuddy",
		AcpCommand:     "codebuddy --acp",
		Models:         []model.AgentModel{{ID: "glm-5", Name: "GLM 5", Default: true}},
		PreferredModel: "glm-5",
	}
	if err := agentstore.SaveAgent(db, def); err != nil {
		t.Fatalf("save default agent: %v", err)
	}
	model.ReplaceAgents(map[string]*model.Agent{def.ID: def}, []*model.Agent{def})
	model.SetDefaultAgentID(def.ID)

	form, ct := zipBody(t, map[string]string{
		"hello/manifest.json": agentAppManifest,
		"hello/index.html":    "<h1>v1</h1>",
	})
	if rec := postInstall(t, form, ct); rec.Code != http.StatusOK {
		t.Fatalf("first install: %d %s", rec.Code, rec.Body.String())
	}
	const id = "app.hello.a1"
	if model.GetAgent(id) == nil {
		t.Fatalf("%s was not created", id)
	}

	if err := agentstore.SetAgentDisabled(id, true); err != nil {
		t.Fatalf("disable: %v", err)
	}
	model.UpdateAgent(id, func(a *model.Agent) { a.Disabled = true })

	form2, ct2 := zipBody(t, map[string]string{
		"hello/manifest.json": agentAppManifest,
		"hello/index.html":    "<h1>v2</h1>",
	})
	if rec := postInstall(t, form2, ct2); rec.Code != http.StatusOK {
		t.Fatalf("reinstall: %d %s", rec.Code, rec.Body.String())
	}
	if model.GetAgent(id).Disabled {
		t.Fatal("a reinstall must turn the app's agent back on")
	}
	var disabled int
	if err := store.ReadDB().QueryRow("SELECT disabled FROM agents WHERE id = ?", id).Scan(&disabled); err != nil {
		t.Fatalf("read back: %v", err)
	}
	if disabled != 0 {
		t.Fatalf("disabled = %d in the DB, want 0", disabled)
	}
}

// withoutAgents clears the agent list for the duration of the test, so an app
// that declares agents fails SyncApp with ErrNoDefaultAgent.
func withoutAgents(t *testing.T) {
	t.Helper()
	origList := model.GetAgentList()
	origMap := make(map[string]*model.Agent, len(origList))
	for _, a := range origList {
		origMap[a.ID] = a
	}
	model.ReplaceAgents(nil, nil)
	t.Cleanup(func() { model.ReplaceAgents(origMap, origList) })
}

const agentAppManifest = `{"id":"hello","name":"Hello","kind":"frontend","entry":"index.html","agents":[
	{"id":"a1","name":"Agent One","prompt":"you are the app agent"}]}`

func TestServeAppInstallNewAgentSyncFailureRollsBack(t *testing.T) {
	reg := withInstallHost(t)
	withoutAgents(t)
	form, ct := zipBody(t, map[string]string{
		"hello/manifest.json": agentAppManifest,
		"hello/index.html":    "<h1>hi</h1>",
	})
	rec := postInstall(t, form, ct)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
	if _, ok := reg.Get("hello"); ok {
		t.Fatal("a new install whose agents cannot be created must be rolled back")
	}
	if _, err := os.Stat(filepath.Join(reg.Root(), "hello")); err == nil {
		t.Fatal("the app directory must be removed on rollback")
	}
}

func TestServeAppInstallUpgradeAgentSyncFailureIsWarning(t *testing.T) {
	reg := withInstallHost(t)
	form, ct := zipBody(t, map[string]string{
		"hello/manifest.json": testAppManifest,
		"hello/index.html":    "v1",
	})
	if rec := postInstall(t, form, ct); rec.Code != http.StatusOK {
		t.Fatalf("first install: %d %s", rec.Code, rec.Body.String())
	}

	withoutAgents(t)
	form2, ct2 := zipBody(t, map[string]string{
		"hello/manifest.json": agentAppManifest,
		"hello/index.html":    "v2",
	})
	rec := postInstall(t, form2, ct2)
	if rec.Code != http.StatusOK {
		t.Fatalf("upgrade status = %d, body = %s", rec.Code, rec.Body.String())
	}
	var body struct {
		Replaced       bool   `json:"replaced"`
		AgentSyncError string `json:"agentSyncError"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &body)
	if !body.Replaced || body.AgentSyncError == "" {
		t.Fatalf("upgrade body = %+v", body)
	}
	// The new directory is kept: the old one is already gone, and the next
	// scan retries the agent sync.
	if _, err := os.Stat(filepath.Join(reg.Root(), "hello", "index.html")); err != nil {
		t.Fatalf("upgrade must keep the committed directory: %v", err)
	}
}

func TestInstallErrorClassification(t *testing.T) {
	if !isNewInstallAgentSync(&newInstallSyncErr{err: errors.New("x")}) {
		t.Fatal("newInstallSyncErr must be recognized")
	}
	if isNewInstallAgentSync(errors.New("x")) {
		t.Fatal("a plain error is not a new-install sync error")
	}
	syncErr := &agentSyncErr{err: errors.New("boom")}
	if syncErr.Error() != "boom" || syncErr.Unwrap() == nil {
		t.Fatalf("agentSyncErr = %v", syncErr)
	}
	newErr := &newInstallSyncErr{err: errors.New("boom")}
	if newErr.Error() != "boom" || newErr.Unwrap() == nil {
		t.Fatalf("newInstallSyncErr = %v", newErr)
	}

	w := callHandler(func(w http.ResponseWriter, r *http.Request) {
		writeInstallError(w, apphost.ErrNotAnApp)
	}, newRequest(t, http.MethodPost, "/api/apps/_install", nil))
	if w.Code != http.StatusBadRequest {
		t.Fatalf("ErrNotAnApp status = %d", w.Code)
	}
	w = callHandler(func(w http.ResponseWriter, r *http.Request) {
		writeInstallError(w, errors.New("disk full"))
	}, newRequest(t, http.MethodPost, "/api/apps/_install", nil))
	if w.Code != http.StatusInternalServerError {
		t.Fatalf("plain error status = %d", w.Code)
	}
}
