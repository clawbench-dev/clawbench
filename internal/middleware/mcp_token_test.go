package middleware

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"
)

const testMCPToken = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

// newMCPRequest 造一个来自本机的请求，可按需改 RemoteAddr / 头。
func newMCPRequest(t *testing.T, remoteAddr, token, origin string) *http.Request {
	t.Helper()
	r := httptest.NewRequest(http.MethodGet, "/api/health", http.NoBody)
	r.RemoteAddr = remoteAddr
	if token != "" {
		r.Header.Set(MCPTokenHeader, token)
	}
	if origin != "" {
		r.Header.Set("Origin", origin)
	}
	return r
}

func TestIsMCPTokenRequest(t *testing.T) {
	SetMCPToken(testMCPToken)
	t.Cleanup(func() { SetMCPToken("") })

	cases := []struct {
		name       string
		remoteAddr string
		token      string
		origin     string
		want       bool
	}{
		{"本机+令牌正确", "127.0.0.1:54321", testMCPToken, "", true},
		{"本机 IPv6+令牌正确", "[::1]:54321", testMCPToken, "", true},
		{"本机 Origin 也放行", "127.0.0.1:54321", testMCPToken, "http://127.0.0.1:20000", true},
		{"localhost Origin 放行", "127.0.0.1:54321", testMCPToken, "http://localhost:20000", true},
		{"令牌错误", "127.0.0.1:54321", "wrong", "", false},
		{"缺令牌", "127.0.0.1:54321", "", "", false},
		{"远程地址即使令牌正确也拒", "10.1.2.3:5000", testMCPToken, "", false},
		{"浏览器来源必须拒", "127.0.0.1:54321", testMCPToken, "https://evil.example.com", false},
		{"空 Origin 与非法 Origin 区分", "127.0.0.1:54321", testMCPToken, "not a url %%%", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.want, IsMCPTokenRequest(newMCPRequest(t, tc.remoteAddr, tc.token, tc.origin)))
		})
	}
}

func TestIsMCPTokenRequestWithoutConfiguredToken(t *testing.T) {
	SetMCPToken("")
	t.Cleanup(func() { SetMCPToken("") })
	require.False(t, IsMCPTokenRequest(newMCPRequest(t, "127.0.0.1:1", "", "")),
		"未配置令牌时一律拒绝")
}

// ClassifyMCPToken 的三值：这是确认闸区分「浏览器」和「冒充者」的依据。
func TestClassifyMCPToken(t *testing.T) {
	SetMCPToken(testMCPToken)
	t.Cleanup(func() { SetMCPToken("") })

	cases := []struct {
		name       string
		remoteAddr string
		token      string
		origin     string
		want       MCPAuth
	}{
		{"没带令牌=浏览器", "127.0.0.1:1", "", "", MCPAuthNone},
		{"带且正确=Valid", "127.0.0.1:1", testMCPToken, "", MCPAuthValid},
		{"值错=Invalid", "127.0.0.1:1", "wrong", "", MCPAuthAttemptedInvalid},
		{"Origin 错=Invalid", "127.0.0.1:1", testMCPToken, "https://evil.example.com", MCPAuthAttemptedInvalid},
		{"远程来源=Invalid", "10.0.0.2:1", testMCPToken, "", MCPAuthAttemptedInvalid},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.want, ClassifyMCPToken(newMCPRequest(t, tc.remoteAddr, tc.token, tc.origin)))
		})
	}

	// 令牌未配置：带了令牌也算无效尝试（fail-closed），不是浏览器。
	SetMCPToken("")
	require.Equal(t, MCPAuthAttemptedInvalid,
		ClassifyMCPToken(newMCPRequest(t, "127.0.0.1:1", "anything", "")),
		"令牌没配好时，带令牌的请求必须按无效处理，不能当浏览器放行")
}
