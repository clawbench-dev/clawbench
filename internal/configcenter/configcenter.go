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
	"math"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"

	"clawbench/internal/model"

	"gopkg.in/yaml.v3"
)

const DefaultTimeout = 10 * time.Second

// Template placeholder names shared by the HTTP error messages.
const (
	keyBody   = "Body"
	keyStatus = "Status"
)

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
// defense.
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

// hasProtectedDescendant reports whether a protected path lives under path
// (e.g. "auth" contains "auth.enterprise.identity"). Such a container may only
// be merged as an object: a scalar or null from the config center would
// replace the whole container and silently erase the protected leaf.
func hasProtectedDescendant(path string) bool {
	prefix := path + "."
	for _, p := range ProtectedPaths {
		if strings.HasPrefix(p, prefix) {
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
		return out, fmt.Errorf("%s: %w", tr("ConfigCenterBadURL"), err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return out, fmt.Errorf("%s: %w", tr("ConfigCenterUnreachable", map[string]any{"URL": baseURL}), err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if resp.StatusCode != http.StatusOK {
		return out, fmt.Errorf("%s", tr("ConfigCenterHTTPError", map[string]any{keyStatus: resp.StatusCode, keyBody: truncateBody(body)}))
	}
	if err := json.Unmarshal(body, &out); err != nil {
		return out, fmt.Errorf("%s: %w", tr("ConfigCenterBadResponse"), err)
	}
	if out.Config == nil {
		return out, errors.New(tr("ConfigCenterEmptyConfig"))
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
	defer func() { _ = resp.Body.Close() }()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if resp.StatusCode == http.StatusNotFound {
		return nil, nil // no per-user override
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%s", tr("ConfigCenterHTTPError", map[string]any{keyStatus: resp.StatusCode, keyBody: truncateBody(body)}))
	}
	var out UserConfig
	if err := json.Unmarshal(body, &out); err != nil {
		return nil, err
	}
	return out.Config, nil
}

// truncateBody keeps an error message readable: a proxy or an HTML error page
// can be megabytes and must not be copied into the config file / log line.
func truncateBody(body []byte) string {
	s := strings.TrimSpace(string(body))
	const limit = 200
	if len(s) <= limit {
		return s
	}
	runes := []rune(s)
	if len(runes) <= limit {
		return s
	}
	return string(runes[:limit]) + "…"
}

// Merge deep-merges remote into local. Objects merge recursively; arrays and
// scalars replace. Protected paths in remote are ignored, and a container that
// holds a protected path is never replaced wholesale by a non-object value.
// The returned map is a fresh copy; inputs are not modified.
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
			clean := stripProtectedNested(sv, path)
			if len(clean) == 0 {
				continue
			}
			dv, _ := dst[k].(map[string]any)
			if dv == nil {
				dv = map[string]any{}
			}
			if mergeInto(dv, clean, path) {
				changed = true
			}
			if !mapsEqual(dst[k], dv) {
				dst[k] = dv
				changed = true
			}
			continue
		}
		if hasProtectedDescendant(path) {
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
		if hasProtectedDescendant(k) {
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
		if hasProtectedDescendant(path) {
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
	if err := validateFractionalNumbers("", merged); err != nil {
		return err
	}
	data, err := yaml.Marshal(merged)
	if err != nil {
		return err
	}
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	var cfg model.Config
	if err := dec.Decode(&cfg); err != nil && !errors.Is(err, io.EOF) {
		return fmt.Errorf("%s: %w", tr("ConfigCenterInvalidConfig"), err)
	}
	return nil
}

// fractionalAllowed lists the config paths whose value is a float. yaml.v3
// silently truncates 1.5 into an int field, so every other path with a
// fractional number is rejected here.
var fractionalAllowed = map[string]bool{
	"tts.speed":                 true,
	"summarize.auto_junk_ratio": true,
}

func validateFractionalNumbers(path string, v any) error {
	switch val := v.(type) {
	case nil:
		if path != "" {
			return fmt.Errorf("%s", tr("ConfigCenterNullValue", map[string]any{"Path": path}))
		}
		return errors.New(tr("ConfigCenterEmptyValue"))
	case map[string]any:
		for k, child := range val {
			next := k
			if path != "" {
				next = path + "." + k
			}
			if err := validateFractionalNumbers(next, child); err != nil {
				return err
			}
		}
	case []any:
		for _, item := range val {
			if err := validateFractionalNumbers(path, item); err != nil {
				return err
			}
		}
	case float64:
		if val != math.Trunc(val) && !fractionalAllowed[path] {
			return fmt.Errorf("%s", tr("ConfigCenterNotInteger", map[string]any{"Path": path}))
		}
	}
	return nil
}

// ValidateEnterprise applies the enterprise-login invariants to a merged raw
// config before it is written at startup. The settings endpoint checks the
// same rules interactively; startup must not accept a config the UI would
// reject (e.g. OIDC login enabled with missing issuer/client credentials).
//
// It deliberately does not require a password in the file: a fresh install
// generates an auto-password during ApplyDefaults (which runs after the pull),
// and that counts as a local credential in the running process.
func ValidateEnterprise(merged map[string]any) error {
	data, err := yaml.Marshal(merged)
	if err != nil {
		return err
	}
	var cfg model.Config
	if err := yaml.Unmarshal(data, &cfg); err != nil {
		return err
	}
	ent := cfg.Auth.Enterprise
	ent.ApplyEnterpriseDefaults()
	if err := ent.Validate(); err != nil {
		return fmt.Errorf("%s: %w", tr("ConfigCenterInvalidEnterprise"), err)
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

// MergeMarkets merges the remote markets block into the local one, keeping
// local hand-added market sources that the enterprise list does not define
// (matched by id or url). Other fields of a kind (disabled, ...) follow the
// remote value. It is shared by startup pull and manual sync so a restart
// behaves the same as clicking "sync now".
func MergeMarkets(base, remote map[string]any) map[string]any {
	out := cloneMap(base)
	if out == nil {
		out = map[string]any{}
	}
	for _, kind := range []string{"mcp", "skills", "apps"} {
		rk, ok := remote[kind].(map[string]any)
		if !ok {
			continue
		}
		bk, _ := out[kind].(map[string]any)
		if bk == nil {
			bk = map[string]any{}
		}
		nk := cloneMap(bk)
		for k, v := range rk {
			nk[k] = deepCopyValue(v)
		}
		if rs, ok := rk["sources"].([]any); ok {
			ls, _ := bk["sources"].([]any)
			nk["sources"] = mergeSourceLists(rs, ls)
		}
		out[kind] = nk
	}
	return out
}

func mergeSourceLists(remote, local []any) []any {
	ids := map[string]bool{}
	urls := map[string]bool{}
	for _, raw := range remote {
		if m, ok := raw.(map[string]any); ok {
			if id, _ := m["id"].(string); id != "" {
				ids[id] = true
			}
			if u, _ := m["url"].(string); u != "" {
				urls[u] = true
			}
		}
	}
	out := make([]any, 0, len(remote)+len(local))
	for _, raw := range remote {
		out = append(out, deepCopyValue(raw))
	}
	for _, raw := range local {
		if m, ok := raw.(map[string]any); ok {
			id, _ := m["id"].(string)
			u, _ := m["url"].(string)
			if (id != "" && ids[id]) || (u != "" && urls[u]) {
				continue
			}
		}
		out = append(out, deepCopyValue(raw))
	}
	return out
}

// Equal reports whether two raw config maps are deeply equal (numbers compare
// by value regardless of int/float64 origin).
func Equal(a, b map[string]any) bool {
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
