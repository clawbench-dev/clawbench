package providerusage

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// ProviderInfo describes one built-in provider for the add-monitor drawer.
type ProviderInfo struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	Detected    bool   `json:"detected"`
	RequiresKey bool   `json:"requiresKey"`
	Hint        string `json:"hint,omitempty"`
}

// ListBuiltinProviders returns the built-in adapters and whether this machine
// already has a local login for each one.
func ListBuiltinProviders() []ProviderInfo {
	return []ProviderInfo{
		builtinInfo(ProviderClaude, "Claude Code", tr("UsageProviderClaudeDesc"), false),
		builtinInfo(ProviderCodex, "Codex", tr("UsageProviderCodexDesc"), false),
		builtinInfo(ProviderCodeBuddy, "CodeBuddy", tr("UsageProviderCodeBuddyDesc"), false),
		builtinInfo(ProviderOpenCodeGo, "OpenCode Go", tr("UsageProviderOpenCodeGoDesc"), false),
		builtinInfo(ProviderKimi, "Kimi Code", tr("UsageProviderKimiDesc"), false),
		builtinInfo(ProviderGLM, "GLM / Zhipu", tr("UsageProviderGLMDesc"), true),
		builtinInfo(ProviderMiniMax, "MiniMax", tr("UsageProviderMiniMaxDesc"), true),
		{
			ID: ProviderCommand, Name: tr("UsageProviderCommandName"), RequiresKey: false,
			Description: tr("UsageProviderCommandDesc"),
		},
	}
}

func builtinInfo(id, name, desc string, requiresKey bool) ProviderInfo {
	info := ProviderInfo{ID: id, Name: name, Description: desc, RequiresKey: requiresKey}
	if requiresKey {
		info.Hint = tr("UsageProviderRequiresKey")
		return info
	}
	if detected, hint := detectBuiltin(id); detected {
		info.Detected = true
		info.Hint = hint
	} else {
		info.Hint = hint
	}
	return info
}

func detectBuiltin(id string) (bool, string) {
	switch id {
	case ProviderClaude:
		if claudeAccessToken() != "" {
			return true, tr("UsageProviderDetected", map[string]any{keyName: "Claude Code"})
		}
		return false, tr("UsageProviderNotDetected", map[string]any{keyName: "Claude Code"})
	case ProviderCodex:
		if tok, _ := codexCredentials(); tok != "" {
			return true, tr("UsageProviderDetected", map[string]any{keyName: "Codex"})
		}
		return false, tr("UsageProviderNotDetected", map[string]any{keyName: "Codex"})
	case ProviderCodeBuddy:
		if _, _, _, err := codeBuddyCredentials(); err == nil {
			return true, tr("UsageProviderDetected", map[string]any{keyName: "CodeBuddy"})
		}
		return false, tr("UsageProviderNotDetected", map[string]any{keyName: "CodeBuddy"})
	case ProviderOpenCodeGo:
		if openCodeGoKey() != "" {
			return true, tr("UsageProviderDetected", map[string]any{keyName: "OpenCode Go"})
		}
		return false, tr("UsageProviderNotDetected", map[string]any{keyName: "OpenCode Go"})
	case ProviderKimi:
		if kimiKey() != "" {
			return true, tr("UsageProviderDetected", map[string]any{keyName: "Kimi Code"})
		}
		return false, tr("UsageProviderNotDetected", map[string]any{keyName: "Kimi Code"})
	}
	return false, ""
}

// FetchBuiltin runs the built-in adapter for m.Provider.
func FetchBuiltin(ctx context.Context, m Monitor) (*Snapshot, error) {
	var (
		snap *Snapshot
		err  error
	)
	switch m.Provider {
	case ProviderClaude:
		snap, err = fetchClaude(ctx, m)
	case ProviderCodex:
		snap, err = fetchCodex(ctx, m)
	case ProviderCodeBuddy:
		snap, err = fetchCodeBuddy(ctx, m)
	case ProviderOpenCodeGo:
		snap, err = fetchOpenCodeGo(ctx, m)
	case ProviderKimi:
		snap, err = fetchKimi(ctx, m)
	case ProviderGLM:
		snap, err = fetchGLM(ctx, m)
	case ProviderMiniMax:
		snap, err = fetchMiniMax(ctx, m)
	default:
		return nil, fmt.Errorf("unknown provider %q", m.Provider)
	}
	if err != nil {
		return nil, err
	}
	snap.MonitorID = m.ID
	if snap.FetchedAt == "" {
		snap.FetchedAt = time.Now().UTC().Format(time.RFC3339)
	}
	snap.Normalize()
	return snap, nil
}

// ── helpers ────────────────────────────────────────────────────────────────

type flexFloat float64

func (f *flexFloat) UnmarshalJSON(b []byte) error {
	s := strings.TrimSpace(string(b))
	if s == "null" || s == "" {
		return nil
	}
	s = strings.Trim(s, `"`)
	s = strings.TrimSuffix(s, "%")
	if s == "" {
		return nil
	}
	v, err := strconv.ParseFloat(strings.ReplaceAll(s, ",", ""), 64)
	if err != nil {
		return fmt.Errorf("not a number: %q", s)
	}
	*f = flexFloat(v)
	return nil
}

func fptr(f *flexFloat) *float64 {
	if f == nil {
		return nil
	}
	v := float64(*f)
	return &v
}

func httpJSON(ctx context.Context, method, url string, headers map[string]string, body []byte, out any) error {
	//nolint:gosec // G704: url is built by this package's built-in adapters, not user input
	req, err := http.NewRequestWithContext(ctx, method, url, bytes.NewReader(body))
	if err != nil {
		return err
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("Accept", "application/json")
	if req.Header.Get("User-Agent") == "" {
		req.Header.Set("User-Agent", "ClawBench")
	}
	client := &http.Client{Timeout: 20 * time.Second}
	resp, err := client.Do(req) //nolint:gosec // G704: same as above — the target URL is a built-in provider endpoint
	if err != nil {
		return fmt.Errorf("%s", tr("UsageMonitorErrRequestFailed", map[string]any{keyErr: err.Error()}))
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 2*1024*1024))
	if err != nil {
		return fmt.Errorf("%s", tr("UsageMonitorErrReadResponse", map[string]any{keyErr: err.Error()}))
	}
	if resp.StatusCode >= 400 {
		msg := strings.TrimSpace(string(raw))
		if len(msg) > 300 {
			msg = msg[:300]
		}
		return fmt.Errorf("HTTP %d: %s", resp.StatusCode, msg)
	}
	if out != nil {
		if err := json.Unmarshal(raw, out); err != nil {
			return fmt.Errorf("%s", tr("UsageMonitorErrInvalidJSON", map[string]any{keyErr: err.Error()}))
		}
	}
	return nil
}

func readJSONFile(path string, out any) error {
	raw, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	return json.Unmarshal(raw, out)
}

func findStringKey(v any, keys ...string) string {
	want := map[string]bool{}
	for _, k := range keys {
		want[strings.ToLower(k)] = true
	}
	var walk func(any) string
	walk = func(x any) string {
		switch t := x.(type) {
		case map[string]any:
			for k, val := range t {
				if want[strings.ToLower(k)] {
					if s, ok := val.(string); ok && strings.TrimSpace(s) != "" {
						return strings.TrimSpace(s)
					}
				}
			}
			for _, val := range t {
				if s := walk(val); s != "" {
					return s
				}
			}
		case []any:
			for _, val := range t {
				if s := walk(val); s != "" {
					return s
				}
			}
		}
		return ""
	}
	return walk(v)
}

func homeDir() string {
	h, _ := os.UserHomeDir()
	return h
}

func claudeAccessToken() string {
	dir := strings.TrimSpace(os.Getenv("CLAUDE_CONFIG_DIR"))
	if dir == "" {
		dir = filepath.Join(homeDir(), ".claude")
	}
	var v struct {
		ClaudeAiOauth struct {
			AccessToken string `json:"accessToken"`
		} `json:"claudeAiOauth"`
		AccessToken string `json:"accessToken"`
	}
	if err := readJSONFile(filepath.Join(dir, ".credentials.json"), &v); err != nil {
		return ""
	}
	if v.ClaudeAiOauth.AccessToken != "" {
		return v.ClaudeAiOauth.AccessToken
	}
	return v.AccessToken
}

func codexCredentials() (token, accountID string) {
	dir := strings.TrimSpace(os.Getenv("CODEX_HOME"))
	if dir == "" {
		dir = filepath.Join(homeDir(), ".codex")
	}
	var v struct {
		Tokens struct {
			AccessToken string `json:"access_token"`
			AccountID   string `json:"account_id"`
		} `json:"tokens"`
		APIKey string `json:"OPENAI_API_KEY"`
	}
	if err := readJSONFile(filepath.Join(dir, "auth.json"), &v); err != nil {
		return "", ""
	}
	if v.Tokens.AccessToken != "" {
		return v.Tokens.AccessToken, v.Tokens.AccountID
	}
	return v.APIKey, ""
}

func codeBuddyCredentials() (token, domain, account string, err error) {
	path := strings.TrimSpace(os.Getenv("CODEBUDDY_CLI_AUTH_FILE"))
	if path == "" {
		base := strings.TrimSpace(os.Getenv("XDG_DATA_HOME"))
		if base == "" {
			base = filepath.Join(homeDir(), ".local", "share")
		}
		path = filepath.Join(base, "CodeBuddyExtension", "Data", "Public", "auth", "Tencent-Cloud.coding-copilot.info")
	}
	var v struct {
		Auth struct {
			AccessToken string `json:"accessToken"`
			Domain      string `json:"domain"`
		} `json:"auth"`
		Account struct {
			Nickname string `json:"nickname"`
		} `json:"account"`
	}
	if err := readJSONFile(path, &v); err != nil {
		return "", "", "", fmt.Errorf("%s", tr("UsageMonitorErrCodeBuddyNoFile"))
	}
	if v.Auth.AccessToken == "" {
		return "", "", "", fmt.Errorf("%s", tr("UsageMonitorErrCodeBuddyNoToken"))
	}
	domain = strings.TrimSpace(v.Auth.Domain)
	if !codeBuddyDomainAllowed(domain) {
		return "", "", "", fmt.Errorf("%s", tr("UsageMonitorErrCodeBuddyDomain", map[string]any{"Domain": domain}))
	}
	return v.Auth.AccessToken, domain, v.Account.Nickname, nil
}

func codeBuddyDomainAllowed(domain string) bool {
	d := strings.ToLower(strings.TrimSpace(domain))
	for _, suffix := range []string{"codebuddy.cn", "workbuddy.ai", "copilot.qq.com"} {
		if d == suffix || strings.HasSuffix(d, "."+suffix) {
			return true
		}
	}
	return false
}

func openCodeGoKey() string {
	if k := strings.TrimSpace(os.Getenv("OPENCODE_GO_API_KEY")); k != "" {
		return k
	}
	base := strings.TrimSpace(os.Getenv("XDG_DATA_HOME"))
	if base == "" {
		base = filepath.Join(homeDir(), ".local", "share")
	}
	for _, p := range []string{
		filepath.Join(base, "opencode", "auth.json"),
		filepath.Join(homeDir(), ".config", "opencode", "auth.json"),
	} {
		var v map[string]struct {
			Key string `json:"key"`
		}
		if err := readJSONFile(p, &v); err != nil {
			continue
		}
		for _, id := range []string{"opencode-go", "opencode"} {
			if e, ok := v[id]; ok && strings.TrimSpace(e.Key) != "" {
				return strings.TrimSpace(e.Key)
			}
		}
	}
	return ""
}

func kimiKey() string {
	if k := strings.TrimSpace(os.Getenv("KIMI_API_KEY")); k != "" {
		return k
	}
	p := filepath.Join(homeDir(), ".kimi", "credentials", "kimi-code.json")
	var raw any
	if err := readJSONFile(p, &raw); err != nil {
		return ""
	}
	return findStringKey(raw, "access_token", "accessToken", "api_key", "apiKey", "token")
}

func apiKeyFor(m Monitor, envNames ...string) string {
	if k := strings.TrimSpace(m.Secret); k != "" {
		return k
	}
	for _, name := range envNames {
		if k := strings.TrimSpace(os.Getenv(name)); k != "" {
			return k
		}
	}
	return ""
}

// ── Claude Code ────────────────────────────────────────────────────────────

type claudeWindow struct {
	Utilization *flexFloat `json:"utilization"`
	ResetsAt    string     `json:"resets_at"`
}

func claudeToWindow(w *claudeWindow) *Window {
	if w == nil || w.Utilization == nil {
		return nil
	}
	return &Window{UsedPercent: fptr(w.Utilization), ResetsAt: w.ResetsAt}
}

func fetchClaude(ctx context.Context, m Monitor) (*Snapshot, error) {
	token := strings.TrimSpace(m.Secret)
	if token == "" {
		token = claudeAccessToken()
	}
	if token == "" {
		return nil, fmt.Errorf("%s", tr("UsageMonitorErrNoClaudeLogin"))
	}
	var resp struct {
		FiveHour       *claudeWindow `json:"five_hour"`
		SevenDay       *claudeWindow `json:"seven_day"`
		SevenDayOpus   *claudeWindow `json:"seven_day_opus"`
		SevenDaySonnet *claudeWindow `json:"seven_day_sonnet"`
		Limits         []struct {
			Scope struct {
				Model struct {
					DisplayName string `json:"display_name"`
				} `json:"model"`
			} `json:"scope"`
			Percent *flexFloat `json:"percent"`
			Resets  string     `json:"resets_at"`
		} `json:"limits"`
	}
	headers := map[string]string{
		headerAuth:          "Bearer " + token,
		"anthropic-beta":    "oauth-2025-04-20",
		"anthropic-version": "2023-06-01",
	}
	if err := httpJSON(ctx, http.MethodGet, "https://api.anthropic.com/api/oauth/usage", headers, nil, &resp); err != nil {
		return nil, err
	}
	snap := &Snapshot{Windows: NewEmptyWindows()}
	snap.Windows[Window5h] = claudeToWindow(resp.FiveHour)
	snap.Windows[WindowWeek] = claudeToWindow(resp.SevenDay)
	if w := claudeToWindow(resp.SevenDayOpus); w != nil {
		w.Label = tr("UsageMonitorLabelOpusWeek")
		snap.Extras = append(snap.Extras, w)
	}
	if w := claudeToWindow(resp.SevenDaySonnet); w != nil {
		w.Label = tr("UsageMonitorLabelSonnetWeek")
		snap.Extras = append(snap.Extras, w)
	}
	seen := map[string]bool{"opus": true, "sonnet": true}
	for _, lim := range resp.Limits {
		name := strings.TrimSpace(lim.Scope.Model.DisplayName)
		if name == "" || lim.Percent == nil {
			continue
		}
		lower := strings.ToLower(name)
		if seen[lower] {
			continue
		}
		seen[lower] = true
		snap.Extras = append(snap.Extras, &Window{
			Label: tr("UsageMonitorLabelModelWeek", map[string]any{keyName: name}), UsedPercent: fptr(lim.Percent), ResetsAt: lim.Resets,
		})
	}
	return snap, nil
}

// ── Codex ──────────────────────────────────────────────────────────────────

type codexWindow struct {
	UsedPercent        *flexFloat `json:"used_percent"`
	LimitWindowSeconds *flexFloat `json:"limit_window_seconds"`
	ResetAfterSeconds  *flexFloat `json:"reset_after_seconds"`
	ResetAt            *flexFloat `json:"reset_at"`
}

func codexToWindow(w *codexWindow, now time.Time) *Window {
	if w == nil || w.UsedPercent == nil {
		return nil
	}
	reset := timeFromUnixPtr(fptr(w.ResetAt))
	if reset == "" && w.ResetAfterSeconds != nil {
		reset = now.Add(time.Duration(*w.ResetAfterSeconds) * time.Second).UTC().Format(time.RFC3339)
	}
	return &Window{UsedPercent: fptr(w.UsedPercent), ResetsAt: reset}
}

func codexWindowKind(w *codexWindow) string {
	if w == nil || w.LimitWindowSeconds == nil {
		return ""
	}
	secs := int64(*w.LimitWindowSeconds)
	switch {
	case secs >= 17000 && secs <= 19000:
		return Window5h
	case secs >= 600000 && secs <= 610000:
		return WindowWeek
	case secs >= 2500000 && secs <= 2700000:
		return WindowMonth
	}
	return ""
}

func fetchCodex(ctx context.Context, m Monitor) (*Snapshot, error) {
	token, accountID := codexCredentials()
	if s := strings.TrimSpace(m.Secret); s != "" {
		token = s
	}
	if token == "" {
		return nil, fmt.Errorf("%s", tr("UsageMonitorErrNoCodexLogin"))
	}
	headers := map[string]string{headerAuth: "Bearer " + token}
	if accountID != "" {
		headers["ChatGPT-Account-Id"] = accountID
	}
	var resp struct {
		PlanType  string `json:"plan_type"`
		RateLimit *struct {
			PrimaryWindow   *codexWindow `json:"primary_window"`
			SecondaryWindow *codexWindow `json:"secondary_window"`
		} `json:"rate_limit"`
		AdditionalRateLimits []struct {
			LimitName string `json:"limit_name"`
			RateLimit *struct {
				PrimaryWindow *codexWindow `json:"primary_window"`
			} `json:"rate_limit"`
		} `json:"additional_rate_limits"`
		Credits *struct {
			HasCredits bool       `json:"has_credits"`
			Unlimited  bool       `json:"unlimited"`
			Balance    *flexFloat `json:"balance"`
		} `json:"credits"`
	}
	url := "https://chatgpt.com/backend-api/codex/usage"
	if err := httpJSON(ctx, http.MethodGet, url, headers, nil, &resp); err != nil {
		// Older CLI builds used the /wham/usage path; fall back once on 404.
		if strings.Contains(err.Error(), "HTTP 404") {
			if err2 := httpJSON(ctx, http.MethodGet, "https://chatgpt.com/backend-api/wham/usage", headers, nil, &resp); err2 != nil {
				return nil, err2
			}
		} else {
			return nil, err
		}
	}
	now := time.Now()
	snap := &Snapshot{Plan: resp.PlanType, Windows: NewEmptyWindows()}
	if resp.RateLimit != nil {
		codexAddWindow(snap, resp.RateLimit.PrimaryWindow, Window5h, now)
		codexAddWindow(snap, resp.RateLimit.SecondaryWindow, WindowWeek, now)
	}
	for _, add := range resp.AdditionalRateLimits {
		if add.RateLimit == nil {
			continue
		}
		w := codexToWindow(add.RateLimit.PrimaryWindow, now)
		if w != nil {
			w.Label = add.LimitName
			snap.Extras = append(snap.Extras, w)
		}
	}
	if resp.Credits != nil && resp.Credits.HasCredits && !resp.Credits.Unlimited && resp.Credits.Balance != nil {
		bal := float64(*resp.Credits.Balance)
		snap.Balances = append(snap.Balances, &Window{Label: "Credits", Remaining: &bal, Unit: "usd"})
	}
	return snap, nil
}

// codexAddWindow puts one rate-limit window into its slot: the three fixed
// windows fill their slot (first one wins), any other window goes to Extras.
func codexAddWindow(snap *Snapshot, cw *codexWindow, slot string, now time.Time) {
	w := codexToWindow(cw, now)
	if w == nil {
		return
	}
	kind := codexWindowKind(cw)
	if kind == "" {
		kind = slot
	}
	if snap.Windows[kind] == nil {
		snap.Windows[kind] = w
		return
	}
	if kind != Window5h && kind != WindowWeek && kind != WindowMonth {
		w.Label = tr("UsageMonitorLabelAdditionalWindow")
		snap.Extras = append(snap.Extras, w)
	}
}

// ── CodeBuddy ──────────────────────────────────────────────────────────────

func fetchCodeBuddy(ctx context.Context, m Monitor) (*Snapshot, error) {
	token, domain, account, err := codeBuddyCredentials()
	if err != nil {
		return nil, err
	}
	if s := strings.TrimSpace(m.Secret); s != "" {
		token = s
	}
	body, _ := json.Marshal(map[string]any{
		"PageNumber":               1,
		"PageSize":                 100,
		"ProductCode":              "p_tcaca",
		"Status":                   []int{0, 3},
		"OnlyValidPeriod":          true,
		"PackageEndTimeRangeBegin": time.Now().Format("2006-01-02 15:04:05"),
		"PackageEndTimeRangeEnd":   time.Now().AddDate(3, 0, 0).Format("2006-01-02 15:04:05"),
	})
	var resp struct {
		Code int    `json:"code"`
		Msg  string `json:"msg"`
		Data struct {
			Response struct {
				Data struct {
					TotalDosage *flexFloat `json:"TotalDosage"`
					Accounts    []struct {
						CycleTotalCapacity  *flexFloat `json:"CycleTotalCapacity"`
						CycleRemainCapacity *flexFloat `json:"CycleRemainCapacity"`
						CycleUsedCapacity   *flexFloat `json:"CycleUsedCapacity"`
					} `json:"Accounts"`
				} `json:"Data"`
			} `json:"Response"`
		} `json:"data"`
	}
	headers := map[string]string{
		headerAuth:   "Bearer " + token,
		"User-Agent": "ClawBench",
	}
	if err := httpJSON(ctx, http.MethodPost, "https://"+domain+"/v2/billing/meter/get-user-resource", headers, body, &resp); err != nil {
		return nil, err
	}
	if resp.Code != 0 {
		return nil, fmt.Errorf("%s", tr("UsageMonitorErrCodeBuddyAPI", map[string]any{keyCode: resp.Code, keyMsg: resp.Msg}))
	}
	snap := &Snapshot{Account: account, Windows: NewEmptyWindows()}
	accounts := resp.Data.Response.Data.Accounts
	total, remain, used := codeBuddyTotals(accounts)
	if total == 0 && resp.Data.Response.Data.TotalDosage != nil {
		total = float64(*resp.Data.Response.Data.TotalDosage)
	}
	if total > 0 {
		if used == 0 && remain > 0 {
			used = total - remain
		}
		if remain == 0 && used > 0 {
			remain = total - used
		}
		snap.Balances = append(snap.Balances, &Window{
			Label: tr("UsageMonitorLabelCreditsPack"), Used: &used, Limit: &total, Remaining: &remain, Unit: "credits",
		})
	}
	return snap, nil
}

// codeBuddyTotals sums the per-account capacity fields.
func codeBuddyTotals(accounts []struct {
	CycleTotalCapacity  *flexFloat `json:"CycleTotalCapacity"`
	CycleRemainCapacity *flexFloat `json:"CycleRemainCapacity"`
	CycleUsedCapacity   *flexFloat `json:"CycleUsedCapacity"`
},
) (total, remain, used float64) {
	for _, a := range accounts {
		if a.CycleTotalCapacity != nil {
			total += float64(*a.CycleTotalCapacity)
		}
		if a.CycleRemainCapacity != nil {
			remain += float64(*a.CycleRemainCapacity)
		}
		if a.CycleUsedCapacity != nil {
			used += float64(*a.CycleUsedCapacity)
		}
	}
	return total, remain, used
}

// ── OpenCode Go ────────────────────────────────────────────────────────────

func fetchOpenCodeGo(ctx context.Context, m Monitor) (*Snapshot, error) {
	key := apiKeyFor(m, "OPENCODE_GO_API_KEY")
	if key == "" {
		key = openCodeGoKey()
	}
	if key == "" {
		return nil, fmt.Errorf("%s", tr("UsageMonitorErrNoOpenCodeKey"))
	}
	var resp struct {
		Usage struct {
			Rolling *struct {
				Status   string     `json:"status"`
				Percent  *flexFloat `json:"percent"`
				ResetsAt string     `json:"resetsAt"`
			} `json:"rolling"`
			Weekly *struct {
				Status   string     `json:"status"`
				Percent  *flexFloat `json:"percent"`
				ResetsAt string     `json:"resetsAt"`
			} `json:"weekly"`
			Monthly *struct {
				Status   string     `json:"status"`
				Percent  *flexFloat `json:"percent"`
				ResetsAt string     `json:"resetsAt"`
			} `json:"monthly"`
		} `json:"usage"`
	}
	headers := map[string]string{headerAuth: "Bearer " + key}
	if err := httpJSON(ctx, http.MethodGet, "https://opencode.ai/zen/go/v1/usage", headers, nil, &resp); err != nil {
		return nil, err
	}
	snap := &Snapshot{Windows: NewEmptyWindows()}
	put := func(kind string, status string, pct *flexFloat, resets string) {
		if pct == nil {
			return
		}
		w := &Window{UsedPercent: fptr(pct), ResetsAt: resets}
		if strings.EqualFold(status, "rate-limited") {
			w.Status = statusExhausted
		}
		snap.Windows[kind] = w
	}
	if resp.Usage.Rolling != nil {
		put(Window5h, resp.Usage.Rolling.Status, resp.Usage.Rolling.Percent, resp.Usage.Rolling.ResetsAt)
	}
	if resp.Usage.Weekly != nil {
		put(WindowWeek, resp.Usage.Weekly.Status, resp.Usage.Weekly.Percent, resp.Usage.Weekly.ResetsAt)
	}
	if resp.Usage.Monthly != nil {
		put(WindowMonth, resp.Usage.Monthly.Status, resp.Usage.Monthly.Percent, resp.Usage.Monthly.ResetsAt)
	}
	return snap, nil
}

// ── Kimi Code ──────────────────────────────────────────────────────────────

type kimiDetail struct {
	Limit     *flexFloat `json:"limit"`
	Used      *flexFloat `json:"used"`
	Remaining *flexFloat `json:"remaining"`
	ResetTime string     `json:"resetTime"`
}

func kimiToWindow(d kimiDetail) *Window {
	if d.Limit == nil || *d.Limit <= 0 {
		return nil
	}
	limit := float64(*d.Limit)
	var used float64
	switch {
	case d.Used != nil:
		used = float64(*d.Used)
	case d.Remaining != nil:
		used = limit - float64(*d.Remaining)
	default:
		return nil
	}
	pct := (used / limit) * 100
	w := &Window{UsedPercent: &pct, Used: &used, Limit: &limit, ResetsAt: d.ResetTime}
	rem := limit - used
	w.Remaining = &rem
	return w
}

func fetchKimi(ctx context.Context, m Monitor) (*Snapshot, error) {
	key := apiKeyFor(m, "KIMI_API_KEY")
	if key == "" {
		key = kimiKey()
	}
	if key == "" {
		return nil, fmt.Errorf("%s", tr("UsageMonitorErrNoKimiLogin"))
	}
	base := strings.TrimRight(strings.TrimSpace(os.Getenv("KIMI_BASE_URL")), "/")
	if base == "" {
		base = "https://api.kimi.com/coding/v1"
	}
	var resp struct {
		Usage  *kimiDetail `json:"usage"`
		Limits []struct {
			Window struct {
				Duration *flexFloat `json:"duration"`
				TimeUnit string     `json:"timeUnit"`
			} `json:"window"`
			Detail kimiDetail `json:"detail"`
		} `json:"limits"`
	}
	headers := map[string]string{headerAuth: "Bearer " + key}
	if err := httpJSON(ctx, http.MethodGet, base+"/usages", headers, nil, &resp); err != nil {
		return nil, err
	}
	snap := &Snapshot{Windows: NewEmptyWindows()}
	if resp.Usage != nil {
		snap.Windows[WindowWeek] = kimiToWindow(*resp.Usage)
	}
	for _, item := range resp.Limits {
		w := kimiToWindow(item.Detail)
		if w == nil || item.Window.Duration == nil {
			continue
		}
		minutes, ok := kimiWindowMinutes(float64(*item.Window.Duration), item.Window.TimeUnit)
		if !ok {
			continue
		}
		kimiPlaceWindow(snap, w, minutes)
	}
	return snap, nil
}

// kimiWindowMinutes converts a duration + time unit into minutes.
func kimiWindowMinutes(d float64, timeUnit string) (float64, bool) {
	unit := strings.ToUpper(timeUnit)
	switch {
	case strings.Contains(unit, "MINUTE"):
		return d, true
	case strings.Contains(unit, "HOUR"):
		return d * 60, true
	case strings.Contains(unit, "DAY"):
		return d * 24 * 60, true
	default:
		return 0, false
	}
}

// kimiPlaceWindow puts one limit window into the fixed slot its length maps
// to; anything else (or a second week window) goes to Extras.
func kimiPlaceWindow(snap *Snapshot, w *Window, minutes float64) {
	switch {
	case minutes >= 290 && minutes <= 310:
		snap.Windows[Window5h] = w
	case minutes >= 10000 && minutes <= 10160:
		if snap.Windows[WindowWeek] == nil {
			snap.Windows[WindowWeek] = w
		} else {
			w.Label = tr("UsageMonitorLabelRollingWeek")
			snap.Extras = append(snap.Extras, w)
		}
	default:
		w.Label = tr("UsageMonitorLabelMinuteWindow", map[string]any{"Minutes": int(minutes)})
		snap.Extras = append(snap.Extras, w)
	}
}

// ── GLM / 智谱 ─────────────────────────────────────────────────────────────

// glmResponse is the payload of the GLM usage quota endpoint.
type glmResponse struct {
	Success bool   `json:"success"`
	Code    int    `json:"code"`
	Msg     string `json:"msg"`
	Data    *struct {
		Level  string `json:"level"`
		Limits []struct {
			Type          string     `json:"type"`
			Unit          *flexFloat `json:"unit"`
			Percentage    *flexFloat `json:"percentage"`
			NextResetTime *flexFloat `json:"nextResetTime"`
			Usage         *flexFloat `json:"usage"`
			CurrentValue  *flexFloat `json:"currentValue"`
		} `json:"limits"`
	} `json:"data"`
}

func fetchGLM(ctx context.Context, m Monitor) (*Snapshot, error) {
	key := apiKeyFor(m, "ZAI_API_KEY", "GLM_API_KEY")
	if key == "" {
		return nil, fmt.Errorf("%s", tr("UsageMonitorErrNoGLMKey"))
	}
	base := strings.TrimRight(strings.TrimSpace(os.Getenv("GLM_BASE_URL")), "/")
	if base == "" {
		base = "https://api.z.ai"
	}
	var resp glmResponse
	url := base + "/api/monitor/usage/quota/limit"
	headers := map[string]string{headerAuth: "Bearer " + key}
	err := httpJSON(ctx, http.MethodGet, url, headers, nil, &resp)
	if err != nil && (strings.Contains(err.Error(), "HTTP 401") || strings.Contains(err.Error(), "HTTP 403")) {
		// Some deployments accept the key without the Bearer prefix.
		headers[headerAuth] = key
		resp = glmResponse{}
		err = httpJSON(ctx, http.MethodGet, url, headers, nil, &resp)
	}
	if err != nil {
		return nil, err
	}
	if !resp.Success || (resp.Code != 0 && resp.Code != 200) {
		return nil, fmt.Errorf("%s", tr("UsageMonitorErrGLMAPI", map[string]any{keyCode: resp.Code, keyMsg: resp.Msg}))
	}
	if resp.Data == nil {
		return nil, fmt.Errorf("%s", tr("UsageMonitorErrGLMMissingData"))
	}
	snap := &Snapshot{Plan: resp.Data.Level, Windows: NewEmptyWindows()}
	for _, lim := range resp.Data.Limits {
		glmAddWindow(snap, lim.Type, lim.Unit, lim.Percentage, lim.Usage, lim.CurrentValue, lim.NextResetTime)
	}
	return snap, nil
}

// glmAddWindow turns one GLM limit into a window: unit 3 is the 5h window,
// unit 6 the week window, everything else goes to Extras.
func glmAddWindow(snap *Snapshot, typ string, unit, percentage, usage, currentValue, nextResetTime *flexFloat) {
	pct := percentage
	if pct == nil && currentValue != nil && usage != nil && *usage > 0 {
		v := (*currentValue / *usage) * 100
		pct = &v
	}
	if pct == nil {
		return
	}
	w := &Window{UsedPercent: fptr(pct), ResetsAt: timeFromUnixMilliPtr(fptr(nextResetTime))}
	if unit != nil {
		switch int(*unit) {
		case 3:
			snap.Windows[Window5h] = w
			return
		case 6:
			snap.Windows[WindowWeek] = w
			return
		}
	}
	if strings.EqualFold(typ, "TIME_LIMIT") {
		w.Label = tr("UsageMonitorLabelMCPMonthly")
	} else if w.Label == "" {
		w.Label = typ
	}
	snap.Extras = append(snap.Extras, w)
}

// ── MiniMax ────────────────────────────────────────────────────────────────

func parsePercentFlex(f *flexFloat) *float64 {
	if f == nil {
		return nil
	}
	v := float64(*f)
	return &v
}

func fetchMiniMax(ctx context.Context, m Monitor) (*Snapshot, error) {
	key := apiKeyFor(m, "MINIMAX_API_KEY")
	if key == "" {
		return nil, fmt.Errorf("%s", tr("UsageMonitorErrNoMiniMaxKey"))
	}
	base := strings.TrimRight(strings.TrimSpace(os.Getenv("MINIMAX_BASE_URL")), "/")
	if base == "" {
		base = "https://api.minimax.io"
	}
	var resp struct {
		ModelRemains []struct {
			ModelName              string     `json:"model_name"`
			CurrentIntervalPercent *flexFloat `json:"current_interval_used_percent"`
			CurrentIntervalStatus  int        `json:"current_interval_status"`
			EndTime                *flexFloat `json:"end_time"`
			CurrentWeeklyPercent   *flexFloat `json:"current_weekly_used_percent"`
			CurrentWeeklyStatus    int        `json:"current_weekly_status"`
			WeeklyEndTime          *flexFloat `json:"weekly_end_time"`
		} `json:"model_remains"`
		BaseResp struct {
			StatusCode int    `json:"status_code"`
			StatusMsg  string `json:"status_msg"`
		} `json:"base_resp"`
	}
	headers := map[string]string{headerAuth: "Bearer " + key}
	if err := httpJSON(ctx, http.MethodGet, base+"/backend/account/token_plan/remains_percent", headers, nil, &resp); err != nil {
		return nil, err
	}
	if resp.BaseResp.StatusCode != 0 {
		return nil, fmt.Errorf("%s", tr("UsageMonitorErrMiniMaxAPI", map[string]any{keyCode: resp.BaseResp.StatusCode, "Msg": resp.BaseResp.StatusMsg}))
	}
	var row *struct {
		ModelName              string     `json:"model_name"`
		CurrentIntervalPercent *flexFloat `json:"current_interval_used_percent"`
		CurrentIntervalStatus  int        `json:"current_interval_status"`
		EndTime                *flexFloat `json:"end_time"`
		CurrentWeeklyPercent   *flexFloat `json:"current_weekly_used_percent"`
		CurrentWeeklyStatus    int        `json:"current_weekly_status"`
		WeeklyEndTime          *flexFloat `json:"weekly_end_time"`
	}
	for i := range resp.ModelRemains {
		if strings.EqualFold(resp.ModelRemains[i].ModelName, "general") {
			row = &resp.ModelRemains[i]
			break
		}
	}
	if row == nil && len(resp.ModelRemains) > 0 {
		row = &resp.ModelRemains[0]
	}
	if row == nil {
		return nil, fmt.Errorf("%s", tr("UsageMonitorErrMiniMaxNoQuota"))
	}
	snap := &Snapshot{Windows: NewEmptyWindows()}
	mk := func(pct *flexFloat, status int, end *flexFloat) *Window {
		if status == 3 {
			return &Window{Status: "unlimited"}
		}
		if pct == nil {
			return nil
		}
		w := &Window{UsedPercent: parsePercentFlex(pct), ResetsAt: timeFromUnixMilliPtr(fptr(end))}
		if status == 2 {
			w.Status = statusExhausted
		}
		return w
	}
	snap.Windows[Window5h] = mk(row.CurrentIntervalPercent, row.CurrentIntervalStatus, row.EndTime)
	snap.Windows[WindowWeek] = mk(row.CurrentWeeklyPercent, row.CurrentWeeklyStatus, row.WeeklyEndTime)
	return snap, nil
}
