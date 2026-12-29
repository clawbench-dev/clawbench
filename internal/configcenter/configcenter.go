// Package configcenter pulls the enterprise config from the company's config
// center, merges it into the local config.yaml (local-only fields protected),
// and validates the result before it is applied.
package configcenter

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"

	"clawbench/internal/model"

	"gopkg.in/yaml.v3"
)

const DefaultTimeout = 10 * time.Second

// Bootstrap is what GET /api/config-center/bootstrap returns.
type Bootstrap struct {
	Version   int            `json:"version"`
	UpdatedAt string         `json:"updated_at"`
	Config    map[string]any `json:"config"`
}

// UserConfig is what GET /api/config-center/users/{identity}/config returns.
type UserConfig struct {
	Identity string         `json:"identity"`
	Config   map[string]any `json:"config"`
}

// ProtectedPaths are fields every instance owns locally. A shared value would
// break the instance (same port/password) or erase runtime state. The fleet
// validates the same list before publishing; this is the second line of
// defence.
var ProtectedPaths = []string{
	"port",
	"host",
	"password",
	"config_version",
	"tls.cert_dir",
	"port_forward",
	"config_center",
	"auth.enterprise.identity",
}

// IsProtected reports whether path (dotted) is owned locally.
func IsProtected(path string) bool {
	for _, p := range ProtectedPaths {
		if path == p || strings.HasPrefix(path, p+".") {
			return true
		}
	}
	return false
}

// FetchBootstrap pulls the latest published enterprise config.
func FetchBootstrap(ctx context.Context, baseURL string, timeout time.Duration) (Bootstrap, error) {
	var out Bootstrap
	if timeout <= 0 {
		timeout = DefaultTimeout
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	endpoint := strings.TrimRight(strings.TrimSpace(baseURL), "/") + "/api/config-center/bootstrap"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, http.NoBody)
	if err != nil {
		return out, fmt.Errorf("配置中心地址不合法：%w", err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return out, fmt.Errorf("连不上配置中心（%s）：%w", baseURL, err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if resp.StatusCode != http.StatusOK {
		return out, fmt.Errorf("配置中心返回错误（HTTP %d）：%s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	if err := json.Unmarshal(body, &out); err != nil {
		return out, fmt.Errorf("配置中心返回的内容无法解析：%w", err)
	}
	if out.Config == nil {
		return out, errors.New("配置中心返回的配置为空")
	}
	return out, nil
}

// FetchUserConfig pulls one identity's override config.
func FetchUserConfig(ctx context.Context, baseURL, identity string, timeout time.Duration) (map[string]any, error) {
	if timeout <= 0 {
		timeout = 3 * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	endpoint := strings.TrimRight(strings.TrimSpace(baseURL), "/") + "/api/config-center/users/" + url.PathEscape(identity) + "/config"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, http.NoBody)
	if err != nil {
		return nil, err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("配置中心返回错误（HTTP %d）", resp.StatusCode)
	}
	var out UserConfig
	if err := json.Unmarshal(body, &out); err != nil {
		return nil, err
	}
	return out.Config, nil
}

// Merge deep-merges remote into local. Objects merge recursively; arrays and
// scalars replace. Protected paths in remote are ignored. The returned map is
// a fresh copy; inputs are not modified.
func Merge(local, remote map[string]any) (map[string]any, bool) {
	merged := cloneMap(local)
	changed := mergeInto(merged, remote, "")
	return merged, changed
}

func mergeInto(dst, src map[string]any, prefix string) bool {
	changed := false
	keys := make([]string, 0, len(src))
	for k := range src {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		path := k
		if prefix != "" {
			path = prefix + "." + k
		}
		if IsProtected(path) {
			continue
		}
		sv, ok := src[k].(map[string]any)
		if ok {
			dv, _ := dst[k].(map[string]any)
			if dv == nil {
				dv = map[string]any{}
			}
			if mergeInto(dv, sv, path) {
				changed = true
			}
			if !mapsEqual(dst[k], dv) {
				dst[k] = dv
				changed = true
			}
			continue
		}
		if !valuesEqual(dst[k], src[k]) {
			dst[k] = deepCopyValue(src[k])
			changed = true
		}
	}
	return changed
}

// StripProtected returns a copy of remote with protected paths removed. It is
// what the settings hot-reload patch consumes.
func StripProtected(remote map[string]any) map[string]any {
	out := map[string]any{}
	for k, v := range remote {
		if IsProtected(k) {
			continue
		}
		if nested, ok := v.(map[string]any); ok {
			clean := stripProtectedNested(nested, k)
			if len(clean) > 0 {
				out[k] = clean
			}
			continue
		}
		out[k] = deepCopyValue(v)
	}
	return out
}

func stripProtectedNested(in map[string]any, prefix string) map[string]any {
	out := map[string]any{}
	for k, v := range in {
		path := prefix + "." + k
		if IsProtected(path) {
			continue
		}
		if nested, ok := v.(map[string]any); ok {
			clean := stripProtectedNested(nested, path)
			if len(clean) > 0 {
				out[k] = clean
			}
			continue
		}
		out[k] = deepCopyValue(v)
	}
	return out
}

// Validate checks that merged looks like a valid ClawBench config: unknown
// keys and wrong value types are rejected so a bad config cannot make every
// instance fail to start.
func Validate(merged map[string]any) error {
	data, err := yaml.Marshal(merged)
	if err != nil {
		return err
	}
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	var cfg model.Config
	if err := dec.Decode(&cfg); err != nil && err != io.EOF {
		return fmt.Errorf("配置内容不合法：%w", err)
	}
	return nil
}

func cloneMap(in map[string]any) map[string]any {
	out := map[string]any{}
	for k, v := range in {
		out[k] = deepCopyValue(v)
	}
	return out
}

func deepCopyValue(v any) any {
	switch val := v.(type) {
	case map[string]any:
		return cloneMap(val)
	case []any:
		out := make([]any, len(val))
		for i := range val {
			out[i] = deepCopyValue(val[i])
		}
		return out
	default:
		return val
	}
}

func mapsEqual(a, b any) bool {
	return valuesEqual(a, b)
}

func valuesEqual(a, b any) bool {
	ja, ea := json.Marshal(a)
	jb, eb := json.Marshal(b)
	if ea != nil || eb != nil {
		return false
	}
	return bytes.Equal(ja, jb)
}
