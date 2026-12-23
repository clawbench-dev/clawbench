package handler

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"clawbench/internal/model"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/bcrypt"
)

func TestServeConfigPassword_Success(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	// Set up plaintext password with bcrypt hash
	password := "test-password"
	hash := sha256.Sum256([]byte(password + "clawbench-salt"))
	model.SessionToken = hex.EncodeToString(hash[:])
	model.CookieToken = hex.EncodeToString(hash[:])
	model.PasswordIsSHA256 = false
	bcryptHash, _ := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	model.PasswordHash = bcryptHash
	model.ConfigInstance = model.Config{}
	model.BinDir = t.TempDir()
	model.DataDir = model.BinDir
	_ = os.MkdirAll(filepath.Join(model.DataDir, "config"), 0o755)

	req := newRequest(t, http.MethodPost, "/api/config/password", map[string]string{
		"current_password": password,
		"new_password":     "newpass1",
	})
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeConfigPassword, req)

	assert.Equal(t, http.StatusOK, w.Code)

	var resp map[string]interface{}
	_ = json.Unmarshal(w.Body.Bytes(), &resp)
	assert.Equal(t, false, resp["needs_restart"])

	// Verify config.yaml was written with sha256: prefix
	configData, err := os.ReadFile(filepath.Join(model.DataDir, "config", "config.yaml"))
	require.NoError(t, err)
	assert.Contains(t, string(configData), "sha256:")

	// Verify ConfigInstance.Password was updated
	assert.True(t, model.IsSHA256Password(model.ConfigInstance.Password))
}

func TestServeConfigPassword_WrongCurrentPassword(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	password := "correct-password"
	hash := sha256.Sum256([]byte(password + "clawbench-salt"))
	model.SessionToken = hex.EncodeToString(hash[:])
	model.CookieToken = hex.EncodeToString(hash[:])
	model.PasswordIsSHA256 = false
	bcryptHash, _ := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	model.PasswordHash = bcryptHash
	model.ConfigInstance = model.Config{}

	req := newRequest(t, http.MethodPost, "/api/config/password", map[string]string{
		"current_password": "wrong-password",
		"new_password":     "newpass1",
	})
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeConfigPassword, req)

	assert.Equal(t, http.StatusUnauthorized, w.Code)

	var resp map[string]interface{}
	_ = json.Unmarshal(w.Body.Bytes(), &resp)
	assert.Equal(t, "wrong_password", resp["error"])
}

func TestServeConfigPassword_EmptyFields(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	model.SessionToken = "sometoken"
	model.CookieToken = "sometoken"
	model.ConfigInstance = model.Config{}

	req := newRequest(t, http.MethodPost, "/api/config/password", map[string]string{
		"current_password": "",
		"new_password":     "",
	})
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeConfigPassword, req)

	assert.Equal(t, http.StatusBadRequest, w.Code)

	var resp map[string]interface{}
	_ = json.Unmarshal(w.Body.Bytes(), &resp)
	assert.Equal(t, "empty_password", resp["error"])
}

func TestServeConfigPassword_TooShort(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	password := "test-password"
	hash := sha256.Sum256([]byte(password + "clawbench-salt"))
	model.SessionToken = hex.EncodeToString(hash[:])
	model.CookieToken = hex.EncodeToString(hash[:])
	model.PasswordIsSHA256 = false
	bcryptHash, _ := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	model.PasswordHash = bcryptHash
	model.ConfigInstance = model.Config{}

	req := newRequest(t, http.MethodPost, "/api/config/password", map[string]string{
		"current_password": password,
		"new_password":     "abc1234", // 7 chars — below new min of 8
	})
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeConfigPassword, req)

	assert.Equal(t, http.StatusBadRequest, w.Code)

	var resp map[string]interface{}
	_ = json.Unmarshal(w.Body.Bytes(), &resp)
	assert.Equal(t, "password_too_short", resp["error"])
}

func TestServeConfigPassword_SHA256StoredPassword(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	// Simulate password already stored as SHA-256 hash
	password := "stored-sha256-password"
	hash := sha256.Sum256([]byte(password + "clawbench-salt"))
	hashStr := hex.EncodeToString(hash[:])
	model.SessionToken = hashStr
	model.CookieToken = hashStr
	model.PasswordIsSHA256 = true
	model.PasswordHash = nil // No bcrypt when stored as SHA-256
	model.ConfigInstance = model.Config{}
	model.BinDir = t.TempDir()
	model.DataDir = model.BinDir
	_ = os.MkdirAll(filepath.Join(model.DataDir, "config"), 0o755)

	req := newRequest(t, http.MethodPost, "/api/config/password", map[string]string{
		"current_password": password,
		"new_password":     "brand-new1",
	})
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeConfigPassword, req)

	assert.Equal(t, http.StatusOK, w.Code)

	var resp map[string]interface{}
	_ = json.Unmarshal(w.Body.Bytes(), &resp)
	assert.Equal(t, false, resp["needs_restart"])

	// Verify config.yaml was written with sha256: prefix
	configData, err := os.ReadFile(filepath.Join(model.DataDir, "config", "config.yaml"))
	require.NoError(t, err)
	assert.Contains(t, string(configData), "sha256:")
}

func TestServeConfigPassword_SHA256StoredPassword_WrongCurrent(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	password := "correct-sha256-password"
	hash := sha256.Sum256([]byte(password + "clawbench-salt"))
	hashStr := hex.EncodeToString(hash[:])
	model.SessionToken = hashStr
	model.CookieToken = hashStr
	model.PasswordIsSHA256 = true
	model.PasswordHash = nil
	model.ConfigInstance = model.Config{}

	req := newRequest(t, http.MethodPost, "/api/config/password", map[string]string{
		"current_password": "wrong-password",
		"new_password":     "brand-new1",
	})
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeConfigPassword, req)

	assert.Equal(t, http.StatusUnauthorized, w.Code)
}

func TestServeConfigPassword_MethodNotAllowed(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	req := httptest.NewRequest(http.MethodGet, "/api/config/password", http.NoBody)
	withAuthCookie(req, "sometoken")
	w := callHandler(ServeConfigPassword, req)

	assert.Equal(t, http.StatusMethodNotAllowed, w.Code)
}

func TestServeConfigPassword_InvalidJSON(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	model.SessionToken = "sometoken"
	model.CookieToken = "sometoken"
	req := httptest.NewRequest(http.MethodPost, "/api/config/password", http.NoBody)
	req.Header.Set("Content-Type", "application/json")
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeConfigPassword, req)

	assert.Equal(t, http.StatusBadRequest, w.Code)
}

func TestServeConfigPassword_RateLimited(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	password := "test-password"
	hash := sha256.Sum256([]byte(password + "clawbench-salt"))
	model.SessionToken = hex.EncodeToString(hash[:])
	model.CookieToken = hex.EncodeToString(hash[:])
	model.PasswordIsSHA256 = false
	bcryptHash, _ := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	model.PasswordHash = bcryptHash
	model.ConfigInstance = model.Config{}

	// Make failed requests to trigger rate limiting
	// The global login limiter persists across tests, so count from current state
	blocked := false
	for range 10 {
		req := newRequest(t, http.MethodPost, "/api/config/password", map[string]string{
			"current_password": "wrong-password",
			"new_password":     "newpass1",
		})
		withAuthCookie(req, model.SessionToken)
		w := callHandler(ServeConfigPassword, req)
		if w.Code == http.StatusTooManyRequests {
			blocked = true
			break
		}
	}
	assert.True(t, blocked, "expected rate limiting to kick in after repeated failures")
}

func TestServeConfig_Get_HasPassword(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	cfg := model.Config{}
	model.ConfigInstance = cfg

	// With password set
	model.SessionToken = "sometoken"
	model.CookieToken = "sometoken"
	req := newRequest(t, http.MethodGet, "/api/config", nil)
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeConfig, req)

	assert.Equal(t, http.StatusOK, w.Code)
	var resp map[string]interface{}
	_ = json.Unmarshal(w.Body.Bytes(), &resp)
	assert.Equal(t, true, resp["has_password"])

	// Without password
	model.SessionToken = ""
	model.CookieToken = ""
	req = newRequest(t, http.MethodGet, "/api/config", nil)
	withAuthCookie(req, "")
	w = callHandler(ServeConfig, req)

	assert.Equal(t, http.StatusOK, w.Code)
	_ = json.Unmarshal(w.Body.Bytes(), &resp)
	assert.Equal(t, false, resp["has_password"])
}

func TestServeConfigPassword_TooLong(t *testing.T) {
	_, teardown := setupTestEnv(t)
	// Reset rate limiter to avoid interference from previous tests
	globalLoginLimiter = &loginLimiter{records: make(map[string]*ipRecord)}
	defer teardown()

	password := "test-password"
	hash := sha256.Sum256([]byte(password + "clawbench-salt"))
	model.SessionToken = hex.EncodeToString(hash[:])
	model.CookieToken = hex.EncodeToString(hash[:])
	model.PasswordIsSHA256 = false
	bcryptHash, _ := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	model.PasswordHash = bcryptHash
	model.ConfigInstance = model.Config{}

	// 33 chars with letter+digit — exceeds new max of 32
	longPassword := "a1" + strings.Repeat("a", 31)

	req := newRequest(t, http.MethodPost, "/api/config/password", map[string]string{
		"current_password": password,
		"new_password":     longPassword,
	})
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeConfigPassword, req)

	assert.Equal(t, http.StatusBadRequest, w.Code)

	var resp map[string]interface{}
	_ = json.Unmarshal(w.Body.Bytes(), &resp)
	assert.Equal(t, "password_too_long", resp["error"])
}

func TestServeConfigPassword_NoPasswordHash(t *testing.T) {
	_, teardown := setupTestEnv(t)
	// Reset rate limiter to avoid interference from previous tests
	globalLoginLimiter = &loginLimiter{records: make(map[string]*ipRecord)}
	defer teardown()

	// Simulate no password set (no bcrypt hash, not SHA-256)
	model.SessionToken = ""
	model.CookieToken = ""
	model.PasswordIsSHA256 = false
	model.PasswordHash = nil
	model.ConfigInstance = model.Config{}

	req := newRequest(t, http.MethodPost, "/api/config/password", map[string]string{
		"current_password": "any-password",
		"new_password":     "newpass1",
	})
	// No auth cookie needed when no password is set, but require one for auth middleware
	withAuthCookie(req, "")
	w := callHandler(ServeConfigPassword, req)

	// Should fail with wrong_password since neither SHA-256 nor bcrypt matches
	assert.Equal(t, http.StatusUnauthorized, w.Code)

	var resp map[string]interface{}
	_ = json.Unmarshal(w.Body.Bytes(), &resp)
	assert.Equal(t, "wrong_password", resp["error"])
}

func TestServeConfigPassword_WriteFailure(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("skipping on Windows: directory permission model differs")
	}
	if os.Getuid() == 0 {
		t.Skip("skipping as root: root bypasses filesystem permissions")
	}
	if os.Getuid() == 0 {
		t.Skip("skipping as root: root bypasses filesystem permissions")
	}
	_, teardown := setupTestEnv(t)
	// Reset rate limiter to avoid interference from previous tests
	globalLoginLimiter = &loginLimiter{records: make(map[string]*ipRecord)}
	defer teardown()

	password := "test-password"
	hash := sha256.Sum256([]byte(password + "clawbench-salt"))
	model.SessionToken = hex.EncodeToString(hash[:])
	model.CookieToken = hex.EncodeToString(hash[:])
	model.PasswordIsSHA256 = false
	bcryptHash, _ := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	model.PasswordHash = bcryptHash
	model.ConfigInstance = model.Config{Password: password}

	// Create a temp dir and make its config subdirectory read-only to trigger write failure
	origDataDir := model.DataDir
	failDir := t.TempDir()
	configDir := filepath.Join(failDir, "config")
	_ = os.MkdirAll(configDir, 0o755)
	_ = os.Chmod(configDir, 0o555)
	model.DataDir = failDir
	defer func() {
		_ = os.Chmod(configDir, 0o755) // restore for cleanup
		model.DataDir = origDataDir
	}()

	req := newRequest(t, http.MethodPost, "/api/config/password", map[string]string{
		"current_password": password,
		"new_password":     "newpass1",
	})
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeConfigPassword, req)

	assert.Equal(t, http.StatusInternalServerError, w.Code)

	var resp map[string]interface{}
	_ = json.Unmarshal(w.Body.Bytes(), &resp)
	assert.Equal(t, "write_failed", resp["error"])

	// Verify in-memory config was rolled back
	assert.Equal(t, password, model.ConfigInstance.Password)
}

func TestServeConfigPassword_NoLetter(t *testing.T) {
	_, teardown := setupTestEnv(t)
	globalLoginLimiter = &loginLimiter{records: make(map[string]*ipRecord)}
	defer teardown()

	password := "test-password"
	hash := sha256.Sum256([]byte(password + "clawbench-salt"))
	model.SessionToken = hex.EncodeToString(hash[:])
	model.CookieToken = hex.EncodeToString(hash[:])
	model.PasswordIsSHA256 = false
	bcryptHash, _ := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	model.PasswordHash = bcryptHash
	model.ConfigInstance = model.Config{}

	req := newRequest(t, http.MethodPost, "/api/config/password", map[string]string{
		"current_password": password,
		"new_password":     "12345678", // all digits, no letter
	})
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeConfigPassword, req)

	assert.Equal(t, http.StatusBadRequest, w.Code)

	var resp map[string]interface{}
	_ = json.Unmarshal(w.Body.Bytes(), &resp)
	assert.Equal(t, "password_no_letter_digit", resp["error"])
}

func TestServeConfigPassword_NoDigit(t *testing.T) {
	_, teardown := setupTestEnv(t)
	globalLoginLimiter = &loginLimiter{records: make(map[string]*ipRecord)}
	defer teardown()

	password := "test-password"
	hash := sha256.Sum256([]byte(password + "clawbench-salt"))
	model.SessionToken = hex.EncodeToString(hash[:])
	model.CookieToken = hex.EncodeToString(hash[:])
	model.PasswordIsSHA256 = false
	bcryptHash, _ := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	model.PasswordHash = bcryptHash
	model.ConfigInstance = model.Config{}

	req := newRequest(t, http.MethodPost, "/api/config/password", map[string]string{
		"current_password": password,
		"new_password":     "abcdefgh", // all letters, no digit
	})
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeConfigPassword, req)

	assert.Equal(t, http.StatusBadRequest, w.Code)

	var resp map[string]interface{}
	_ = json.Unmarshal(w.Body.Bytes(), &resp)
	assert.Equal(t, "password_no_letter_digit", resp["error"])
}

func TestServeConfigPassword_Boundary32(t *testing.T) {
	_, teardown := setupTestEnv(t)
	globalLoginLimiter = &loginLimiter{records: make(map[string]*ipRecord)}
	defer teardown()

	password := "test-password"
	hash := sha256.Sum256([]byte(password + "clawbench-salt"))
	model.SessionToken = hex.EncodeToString(hash[:])
	model.CookieToken = hex.EncodeToString(hash[:])
	model.PasswordIsSHA256 = false
	bcryptHash, _ := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	model.PasswordHash = bcryptHash
	model.ConfigInstance = model.Config{}
	model.BinDir = t.TempDir()
	model.DataDir = model.BinDir
	_ = os.MkdirAll(filepath.Join(model.DataDir, "config"), 0o755)

	// Exactly 32 chars with letter+digit — should succeed
	boundaryPassword := "a1" + strings.Repeat("a", 30) // 32 chars
	req := newRequest(t, http.MethodPost, "/api/config/password", map[string]string{
		"current_password": password,
		"new_password":     boundaryPassword,
	})
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeConfigPassword, req)

	assert.Equal(t, http.StatusOK, w.Code)
}

// Changing the password must persist it even when the previous password was
// auto-generated. writeConfigYAML strips the password while the
// PasswordIsAutoGenerated marker is set, so ServeConfigPassword has to clear it
// — otherwise the very password the user just chose would be dropped.
func TestServeConfigPassword_ClearsAutoGeneratedMarker(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	password := "test-password"
	hash := sha256.Sum256([]byte(password + "clawbench-salt"))
	model.SessionToken = hex.EncodeToString(hash[:])
	model.CookieToken = hex.EncodeToString(hash[:])
	model.PasswordIsSHA256 = false
	bcryptHash, _ := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	model.PasswordHash = bcryptHash
	model.ConfigInstance = model.Config{}
	model.BinDir = t.TempDir()
	model.DataDir = model.BinDir
	_ = os.MkdirAll(filepath.Join(model.DataDir, "config"), 0o755)

	// The install started with an auto-generated password.
	model.ConfigInstance.Password = "cafebabecafebabecafebabecafebabe"
	model.PasswordIsAutoGenerated = true
	defer func() { model.PasswordIsAutoGenerated = false }()

	req := newRequest(t, http.MethodPost, "/api/config/password", map[string]string{
		"current_password": password,
		"new_password":     "brand-new1",
	})
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeConfigPassword, req)

	require.Equal(t, http.StatusOK, w.Code)
	assert.False(t, model.PasswordIsAutoGenerated,
		"marker must be cleared so the new password is treated as user configuration")

	configData, err := os.ReadFile(filepath.Join(model.DataDir, "config", "config.yaml"))
	require.NoError(t, err)
	assert.Contains(t, string(configData), "password:",
		"the newly set password must actually be written to config.yaml")
}

// The change-password dialog decides whether to show the "current password"
// field from `password_auto_generated`: the flag has to reach the client, and it
// has to be false for a password the user chose.
func TestServeConfig_Get_PasswordAutoGenerated(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	model.ConfigInstance = model.Config{}
	model.SessionToken = "sometoken"
	model.CookieToken = "sometoken"
	origAuto := model.PasswordIsAutoGenerated
	defer func() { model.PasswordIsAutoGenerated = origAuto }()

	model.PasswordIsAutoGenerated = true
	req := newRequest(t, http.MethodGet, "/api/config", nil)
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeConfig, req)

	assert.Equal(t, http.StatusOK, w.Code)
	var resp map[string]interface{}
	_ = json.Unmarshal(w.Body.Bytes(), &resp)
	assert.Equal(t, true, resp["password_auto_generated"])

	model.PasswordIsAutoGenerated = false
	req = newRequest(t, http.MethodGet, "/api/config", nil)
	withAuthCookie(req, model.SessionToken)
	w = callHandler(ServeConfig, req)

	assert.Equal(t, http.StatusOK, w.Code)
	resp = map[string]interface{}{}
	_ = json.Unmarshal(w.Body.Bytes(), &resp)
	assert.Equal(t, false, resp["password_auto_generated"])
}

// While the live password is the auto-generated one there is nothing for the
// user to type: nobody chose that string, and the route already requires a
// logged-in session. An empty current_password must therefore be accepted and
// the new password stored as a real user password.
func TestServeConfigPassword_AutoGenerated_SkipsCurrentPassword(t *testing.T) {
	_, teardown := setupTestEnv(t)
	globalLoginLimiter = &loginLimiter{records: make(map[string]*ipRecord)}
	defer teardown()

	password := "test-password"
	hash := sha256.Sum256([]byte(password + "clawbench-salt"))
	model.SessionToken = hex.EncodeToString(hash[:])
	model.CookieToken = hex.EncodeToString(hash[:])
	model.PasswordIsSHA256 = false
	bcryptHash, _ := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	model.PasswordHash = bcryptHash
	model.ConfigInstance = model.Config{}
	model.BinDir = t.TempDir()
	model.DataDir = model.BinDir
	_ = os.MkdirAll(filepath.Join(model.DataDir, "config"), 0o755)

	model.ConfigInstance.Password = "cafebabecafebabecafebabecafebabe"
	model.PasswordIsAutoGenerated = true
	defer func() { model.PasswordIsAutoGenerated = false }()

	req := newRequest(t, http.MethodPost, "/api/config/password", map[string]string{
		"current_password": "",
		"new_password":     "brand-new1",
	})
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeConfigPassword, req)

	require.Equal(t, http.StatusOK, w.Code, "auto-generated password must not be demanded as the old one")
	assert.False(t, model.PasswordIsAutoGenerated, "the new password is a user choice, so the marker must clear")

	newHash := sha256.Sum256([]byte("brand-new1" + "clawbench-salt"))
	assert.Equal(t, hex.EncodeToString(newHash[:]), model.SessionToken,
		"auth state must switch to the new password immediately")
}

// The relaxation above is scoped to the auto-generated state: once the user has
// a password of their own, an empty current_password is still refused.
func TestServeConfigPassword_UserPassword_StillRequiresCurrent(t *testing.T) {
	_, teardown := setupTestEnv(t)
	globalLoginLimiter = &loginLimiter{records: make(map[string]*ipRecord)}
	defer teardown()

	password := "test-password"
	hash := sha256.Sum256([]byte(password + "clawbench-salt"))
	model.SessionToken = hex.EncodeToString(hash[:])
	model.CookieToken = hex.EncodeToString(hash[:])
	model.PasswordIsSHA256 = false
	bcryptHash, _ := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	model.PasswordHash = bcryptHash
	model.ConfigInstance = model.Config{}

	origAuto := model.PasswordIsAutoGenerated
	model.PasswordIsAutoGenerated = false
	defer func() { model.PasswordIsAutoGenerated = origAuto }()

	req := newRequest(t, http.MethodPost, "/api/config/password", map[string]string{
		"current_password": "",
		"new_password":     "brand-new1",
	})
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeConfigPassword, req)

	require.Equal(t, http.StatusBadRequest, w.Code)
	assert.Contains(t, w.Body.String(), "empty_password")
	assert.Equal(t, hex.EncodeToString(hash[:]), model.SessionToken,
		"a rejected request must not touch the live password")
}

// TestServeConfigPassword_EnterpriseKeepsLocalPassword pins the third door of
// the enterprise-login invariant.
//
// With directory login on, an empty new password would leave the company
// directory as the only way in (there is no offline login), so this endpoint
// must refuse it with a reason of its own instead of the generic
// "current_password and new_password are required".
func TestServeConfigPassword_EnterpriseKeepsLocalPassword(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	origCfg := model.ConfigInstance
	origSession := model.SessionToken
	t.Cleanup(func() {
		model.ConfigInstance = origCfg
		model.SessionToken = origSession
	})

	model.SessionToken = "sometoken"
	model.CookieToken = "sometoken"
	model.ConfigInstance = model.Config{}
	model.ConfigInstance.Auth.Enterprise.Enabled = true

	req := newRequest(t, http.MethodPost, "/api/config/password", map[string]string{
		"current_password": "whatever",
		"new_password":     "",
	})
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeConfigPassword, req)

	assert.Equal(t, http.StatusBadRequest, w.Code)
	var resp map[string]interface{}
	_ = json.Unmarshal(w.Body.Bytes(), &resp)
	assert.Equal(t, "enterprise_requires_local_password", resp["error"])
}
