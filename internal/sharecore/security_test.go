package sharecore

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestValidatePassword(t *testing.T) {
	assert.Error(t, ValidatePassword("abc"))
	assert.NoError(t, ValidatePassword("abcd"))
	assert.NoError(t, ValidatePassword("12345678"))
	assert.Error(t, ValidatePassword("a"))
	assert.NoError(t, ValidatePassword("密码密码"))
	assert.Error(t, ValidatePassword(string(make([]rune, 65))))
}

func TestHashAndCheckPassword(t *testing.T) {
	hash, err := HashPassword("s3cret-pass")
	require.NoError(t, err)
	assert.NotEqual(t, "s3cret-pass", hash)
	assert.True(t, CheckPassword(hash, "s3cret-pass"))
	assert.False(t, CheckPassword(hash, "wrong-pass"))
	assert.False(t, CheckPassword("", "s3cret-pass"))
}

func TestUnlockCookieValueChangesWithPassword(t *testing.T) {
	h1, err := HashPassword("pass-one")
	require.NoError(t, err)
	h2, err := HashPassword("pass-two")
	require.NoError(t, err)

	v1 := UnlockCookieValue("tok123", h1)
	assert.Equal(t, v1, UnlockCookieValue("tok123", h1))
	assert.NotEqual(t, v1, UnlockCookieValue("tok123", h2))
	assert.NotEqual(t, v1, UnlockCookieValue("tok456", h1))
}

func TestHasUnlockCookie(t *testing.T) {
	hash, err := HashPassword("pass-one")
	require.NoError(t, err)

	// No password: always allowed.
	assert.True(t, HasUnlockCookie(httptest.NewRequest(http.MethodGet, "/", http.NoBody), "tok", ""))

	// Password set, no cookie: refused.
	req := httptest.NewRequest(http.MethodGet, "/", http.NoBody)
	assert.False(t, HasUnlockCookie(req, "tok", hash))

	// Wrong cookie: refused.
	req.AddCookie(&http.Cookie{Name: UnlockCookieName, Value: "forged"})
	assert.False(t, HasUnlockCookie(req, "tok", hash))

	// Correct cookie for the token: allowed.
	req = httptest.NewRequest(http.MethodGet, "/", http.NoBody)
	req.AddCookie(&http.Cookie{Name: UnlockCookieName, Value: UnlockCookieValue("tok", hash)})
	assert.True(t, HasUnlockCookie(req, "tok", hash))
	// Same cookie does not unlock another token.
	assert.False(t, HasUnlockCookie(req, "other", hash))
}

// HashPassword 先过 ValidatePassword：不合规的密码不该进 bcrypt（那样既慢
// 又给了一个绕过长度规则的哈希）。
func TestHashPassword_RejectsInvalid(t *testing.T) {
	_, err := HashPassword("abc")
	require.ErrorIs(t, err, ErrPasswordInvalid)

	_, err = HashPassword(string(make([]rune, 65)))
	require.ErrorIs(t, err, ErrPasswordInvalid)

	// 72 字节以上的多字节密码：bcrypt 会截断，所以这里必须拒。
	long := ""
	for range 25 {
		long += "密码密" // 9 字节 × 25 = 225 字节
	}
	_, err = HashPassword(long)
	require.ErrorIs(t, err, ErrPasswordInvalid)
}

// bcrypt 自己失败时把错误交出去，不能返回一个空哈希当成功
// （调用方会把它存进库里，用户之后无论输什么都解不开）。
func TestHashPassword_PropagatesBcryptFailure(t *testing.T) {
	orig := bcryptGenerate
	bcryptGenerate = func(password []byte, cost int) ([]byte, error) {
		return nil, errors.New("bcrypt exploded")
	}
	t.Cleanup(func() { bcryptGenerate = orig })

	hash, err := HashPassword("valid-pass")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "bcrypt exploded")
	assert.Empty(t, hash)
}
