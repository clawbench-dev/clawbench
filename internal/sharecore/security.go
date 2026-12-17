package sharecore

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"

	"golang.org/x/crypto/bcrypt"
)

// UnlockCookieName is the cookie that remembers a viewer entered a link's
// access password. It is scoped by the caller to the link's own API path
// (/api/share/{token}), so cookies of two different links never overlap.
const UnlockCookieName = "clawbench_share_unlock"

// UnlockCookieMaxAge is how long an unlocked browser stays unlocked. The link
// itself may expire sooner; every request still checks the link's expiry.
const UnlockCookieMaxAge = 12 * 60 * 60

// ErrPasswordInvalid means the password does not meet the length limits.
var ErrPasswordInvalid = errors.New("share password must be 4-64 characters")

// ValidatePassword checks an access password before it is hashed.
//
// Four characters is the floor because a one-character password on a public
// link is decoration, not protection. 64 runes / 72 bytes is the ceiling
// bcrypt itself accepts.
func ValidatePassword(password string) error {
	n := len([]rune(password))
	if n < 4 || n > 64 || len(password) > 72 {
		return ErrPasswordInvalid
	}
	return nil
}

// bcryptGenerate 是 bcrypt 的哈希函数。
//
// 字段化只为测试能注入失败：真实 bcrypt 只在密码超过 72 字节时报错，而那种
// 输入已经被 ValidatePassword 挡在门外，所以失败分支在正常情况下走不到。
var bcryptGenerate = bcrypt.GenerateFromPassword

// HashPassword turns a validated password into the stored bcrypt hash.
func HashPassword(password string) (string, error) {
	if err := ValidatePassword(password); err != nil {
		return "", err
	}
	raw, err := bcryptGenerate([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		return "", err
	}
	return string(raw), nil
}

// CheckPassword reports whether password matches the stored hash.
func CheckPassword(hash, password string) bool {
	if hash == "" {
		return false
	}
	return bcrypt.CompareHashAndPassword([]byte(hash), []byte(password)) == nil
}

// UnlockCookieValue derives the cookie value from the link token and its
// stored password hash.
//
// Using the hash as the HMAC key needs no server-side secret and makes a
// password change invalidate every unlocked browser automatically: the new
// hash yields a different cookie value, so old cookies stop matching.
func UnlockCookieValue(token, passwordHash string) string {
	mac := hmac.New(sha256.New, []byte(passwordHash))
	mac.Write([]byte(token))
	return hex.EncodeToString(mac.Sum(nil))
}

// HasUnlockCookie reports whether the request carries a valid unlock cookie
// for this link. A link without a password is always open.
func HasUnlockCookie(r *http.Request, token, passwordHash string) bool {
	if passwordHash == "" {
		return true
	}
	cookie, err := r.Cookie(UnlockCookieName)
	if err != nil || cookie == nil {
		return false
	}
	want := UnlockCookieValue(token, passwordHash)
	return hmac.Equal([]byte(cookie.Value), []byte(want))
}
