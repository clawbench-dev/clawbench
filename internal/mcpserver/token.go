package mcpserver

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"

	"clawbench/internal/model"
)

// TokenFileName 是令牌文件在数据目录里的文件名。
//
// 主进程启动时写入，MCP 子进程启动时读取；两边都通过 DataDir() 定位数据目录，
// 保证 mcp-server 拿到的始终是主进程实际在用的那一份。
const TokenFileName = "mcp-gateway.json" //nolint:gosec // 这是文件名，不是凭证

// TokenFile 是令牌文件的落盘格式。
type TokenFile struct {
	// Token 是 32 字节随机数的 hex（64 个字符）。
	Token string `json:"token"`
	// BaseURL 是主进程的 HTTP 基址，如 http://127.0.0.1:20000。
	BaseURL string `json:"base_url"`
	// ProjectCookie 是项目 cookie 的实际名字（非默认端口会带 cb<port>_ 前缀）。
	// 应用自带的 MCP 进程拿它设 cookie，不必自己从端口推算。
	ProjectCookie string `json:"project_cookie,omitempty"`
}

// TokenPath 返回给定数据目录下的令牌文件路径。
func TokenPath(dataDir string) string {
	return filepath.Join(dataDir, TokenFileName)
}

// GenerateToken 生成一个 32 字节的随机令牌。
func GenerateToken() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("生成 MCP 令牌失败: %w", err)
	}
	return hex.EncodeToString(b), nil
}

// WriteTokenFile 把令牌写入 {dataDir}/mcp-gateway.json（权限 0600）。
//
// 先写同目录临时文件再 rename，避免 MCP 子进程读到写了一半的内容：
// 子进程每次请求都会重读，而不是只在启动时读一次。
func WriteTokenFile(dataDir, baseURL, token string) error {
	if token == "" {
		return errors.New("MCP 令牌不能为空")
	}
	if u, err := url.Parse(baseURL); err != nil || u.Host == "" {
		return fmt.Errorf("无效的 base_url %q", baseURL)
	}
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		return fmt.Errorf("创建数据目录失败: %w", err)
	}
	data, err := json.Marshal(TokenFile{
		Token:         token,
		BaseURL:       baseURL,
		ProjectCookie: model.ScopedCookieName("clawbench_project"),
	})
	if err != nil {
		return fmt.Errorf("序列化令牌文件失败: %w", err)
	}
	tmp, err := os.CreateTemp(dataDir, TokenFileName+".tmp-*")
	if err != nil {
		return fmt.Errorf("创建令牌临时文件失败: %w", err)
	}
	tmpName := tmp.Name()
	// CreateTemp 建出来的就是 0600；写完后统一再设一次，防止 umask 之外的影响。
	if err := tmp.Chmod(0o600); err != nil {
		discardTempFile(tmp)
		return fmt.Errorf("设置令牌文件权限失败: %w", err)
	}
	if _, err := tmp.Write(data); err != nil {
		discardTempFile(tmp)
		return fmt.Errorf("写入令牌文件失败: %w", err)
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return fmt.Errorf("关闭令牌文件失败: %w", err)
	}
	if err := os.Rename(tmpName, TokenPath(dataDir)); err != nil {
		_ = os.Remove(tmpName)
		return fmt.Errorf("替换令牌文件失败: %w", err)
	}
	return nil
}

// discardTempFile 在写令牌文件失败时清掉临时文件。清理失败无关紧要——
// 真正的错误已经由调用方返回。
func discardTempFile(f *os.File) {
	_ = f.Close()
	_ = os.Remove(f.Name())
}

// ReadTokenFile 读取 {dataDir}/mcp-gateway.json。
func ReadTokenFile(dataDir string) (TokenFile, error) {
	path := TokenPath(dataDir)
	data, err := os.ReadFile(path)
	if err != nil {
		return TokenFile{}, fmt.Errorf("读取 MCP 令牌文件 %s 失败: %w", path, err)
	}
	var tf TokenFile
	if err := json.Unmarshal(data, &tf); err != nil {
		return TokenFile{}, fmt.Errorf("解析 MCP 令牌文件 %s 失败: %w", path, err)
	}
	if tf.Token == "" || tf.BaseURL == "" {
		return TokenFile{}, fmt.Errorf("MCP 令牌文件 %s 内容不完整（缺少 token 或 base_url）", path)
	}
	return tf, nil
}

// ReadToken 只读取令牌值，供 Gateway 每次请求前刷新用。
func ReadToken(dataDir string) (string, error) {
	tf, err := ReadTokenFile(dataDir)
	if err != nil {
		return "", err
	}
	return tf.Token, nil
}
