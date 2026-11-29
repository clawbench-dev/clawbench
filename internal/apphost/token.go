package apphost

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Tokens 负责签发与校验"作用域令牌"。
//
// # 为什么不是把登录态给应用
//
// 应用是用户自己写的代码，也会被分享给别人跑。把 session cookie 给它，等于把
// 用户本人交出去：它想调什么就能调什么。作用域令牌是一张写清"能做什么"的纸，
// 泄漏的后果被限制在纸上那几行。
//
// # 为什么签名密钥每次启动都换
//
// 令牌只在这一次进程生命周期里有用，重启后旧令牌自动全部失效。这样"应用进程
// 残留下来还在用旧令牌"这件事根本不存在，不需要额外的吊销列表。
type Tokens struct {
	key []byte

	mu  sync.Mutex
	now func() time.Time
}

// TokenTTL 是令牌的有效期。应用调用平台接口都是秒级的往返，不需要很长。
const TokenTTL = 10 * time.Minute

// claims 是令牌里携带的信息。
//
// 项目范围必须写进令牌：应用拿着令牌回调平台时没有 cookie，如果项目由请求头
// 自报，任何应用都能声称自己在另一个项目里——那不是"应用能选项目"，而是它能
// 冒充任意项目。项目在**签发时**由平台从转发请求的 cookie 里取，应用只能原样
// 用它，不能改。
type claims struct {
	AppID   string
	Project string
	Expiry  time.Time
}

// NewTokens 生成一个新的签发器。
func NewTokens() (*Tokens, error) {
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		return nil, err
	}
	return &Tokens{key: key, now: time.Now}, nil
}

// Issue 为一个应用签一张令牌。project 是签发时用户所在的项目（可为空，表示
// 没有打开任何项目），应用无法在后续调用里改成别的项目。
func (t *Tokens) Issue(appID, project string) string {
	t.mu.Lock()
	now := t.now()
	t.mu.Unlock()

	c := claims{AppID: appID, Project: project, Expiry: now.Add(TokenTTL)}
	payload := c.AppID + "|" + url.QueryEscape(c.Project) + "|" + strconv.FormatInt(c.Expiry.UnixNano(), 10)
	return base64.RawURLEncoding.EncodeToString([]byte(payload)) + "." + t.sign(payload)
}

// Verify 校验令牌，返回它属于哪个应用、以及签发时绑定的项目。
//
// 任何一处不对都算失败：格式、签名、过期。错误信息不区分它们——区分了就等于
// 告诉攻击者"你签名是对的，只是过期了"。
func (t *Tokens) Verify(token string) (appID, project string, err error) {
	dot := strings.LastIndex(token, ".")
	if dot <= 0 || dot == len(token)-1 {
		return "", "", fmt.Errorf("malformed token")
	}
	encoded, sig := token[:dot], token[dot+1:]

	// 先解码再验签：Issue 签的是**原文**，不是编码后的串。签"验的是哪个串"
	// 这件事特别容易两边不一致，不一致的症状是"自己签的自己都不认"。
	raw, err := base64.RawURLEncoding.DecodeString(encoded)
	if err != nil {
		return "", "", fmt.Errorf("malformed token")
	}
	if subtle.ConstantTimeCompare([]byte(sig), []byte(t.sign(string(raw)))) != 1 {
		return "", "", fmt.Errorf("invalid token")
	}

	parts := strings.SplitN(string(raw), "|", 3)
	if len(parts) != 3 {
		return "", "", fmt.Errorf("malformed token")
	}

	expiryUnix, err := strconv.ParseInt(parts[2], 10, 64)
	if err != nil {
		return "", "", fmt.Errorf("malformed token")
	}

	t.mu.Lock()
	now := t.now()
	t.mu.Unlock()

	if !now.Before(time.Unix(0, expiryUnix)) {
		return "", "", fmt.Errorf("expired token")
	}
	project, err = url.QueryUnescape(parts[1])
	if err != nil {
		return "", "", fmt.Errorf("malformed token")
	}
	return parts[0], project, nil
}

func (t *Tokens) sign(payload string) string {
	mac := hmac.New(sha256.New, t.key)
	mac.Write([]byte(payload))
	return hex.EncodeToString(mac.Sum(nil))
}
