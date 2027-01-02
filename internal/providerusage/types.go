// Package providerusage implements the provider-backed usage monitor.
//
// A monitor is either a built-in provider adapter (claude, codex, codebuddy,
// opencode-go, kimi, glm, minimax) or a user-supplied command. Both produce the
// same Snapshot shape: three fixed windows (5h / week / month) plus optional
// extras and balances. The package owns storage, the refresh loop, command
// execution and built-in HTTP adapters; it does not import handler or plugin.
package providerusage

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"strings"
	"time"
)

// Monitor providers.
const (
	ProviderCommand    = "command"
	ProviderClaude     = "claude"
	ProviderCodex      = "codex"
	ProviderCodeBuddy  = "codebuddy"
	ProviderOpenCodeGo = "opencode-go"
	ProviderKimi       = "kimi"
	ProviderGLM        = "glm"
	ProviderMiniMax    = "minimax"
)

const (
	DefaultIntervalSeconds = 60
	DefaultTimeoutSeconds  = 10
	DefaultNotifyThreshold = 80
	MinIntervalSeconds     = 5
	MaxIntervalSeconds     = 24 * 60 * 60
	MinTimeoutSeconds      = 1
	MaxTimeoutSeconds      = 120
	MaxOutputBytes         = 64 * 1024
	MaxStderrBytes         = 4 * 1024
)

// Window keys used everywhere in the API and the UI.
const (
	Window5h    = "5h"
	WindowWeek  = "week"
	WindowMonth = "month"
)

// Shared JSON/template keys and status literals used across this package.
const (
	keyName         = "Name"
	keyErr          = "Err"
	keyCode         = "Code"
	keyWindow       = "Window"
	keyMsg          = "Msg"
	statusExhausted = "exhausted"
	headerAuth      = "Authorization"
)

// Monitor is one configured usage source.
type Monitor struct {
	ID              int64  `json:"id"`
	Name            string `json:"name"`
	Provider        string `json:"provider"`
	Command         string `json:"command,omitempty"`
	IntervalSeconds int    `json:"intervalSeconds"`
	TimeoutSeconds  int    `json:"timeoutSeconds"`
	Enabled         bool   `json:"enabled"`
	NotifyThreshold int    `json:"notifyThreshold"`
	NotifyExhausted bool   `json:"notifyExhausted"`
	HasSecret       bool   `json:"hasSecret"`
	CreatedAt       string `json:"createdAt,omitempty"`
	UpdatedAt       string `json:"updatedAt,omitempty"`

	// Secret is write-only: never serialized into an API response.
	Secret string `json:"-"`
	// NotifyState is the persisted per-window notification stage map (JSON).
	NotifyState string `json:"-"`
}

// MonitorView is a monitor plus its latest cached snapshot.
type MonitorView struct {
	Monitor
	Snapshot *Snapshot `json:"snapshot"`
}

// Normalized trims and fills defaults.
func (m Monitor) Normalized() Monitor {
	m.Name = strings.TrimSpace(m.Name)
	m.Provider = strings.ToLower(strings.TrimSpace(m.Provider))
	m.Command = strings.TrimSpace(m.Command)
	m.Secret = strings.TrimSpace(m.Secret)
	if m.Provider == "" {
		m.Provider = ProviderCommand
	}
	if m.IntervalSeconds <= 0 {
		m.IntervalSeconds = DefaultIntervalSeconds
	}
	if m.IntervalSeconds < MinIntervalSeconds {
		m.IntervalSeconds = MinIntervalSeconds
	}
	if m.IntervalSeconds > MaxIntervalSeconds {
		m.IntervalSeconds = MaxIntervalSeconds
	}
	if m.TimeoutSeconds <= 0 {
		m.TimeoutSeconds = DefaultTimeoutSeconds
	}
	if m.TimeoutSeconds < MinTimeoutSeconds {
		m.TimeoutSeconds = MinTimeoutSeconds
	}
	if m.TimeoutSeconds > MaxTimeoutSeconds {
		m.TimeoutSeconds = MaxTimeoutSeconds
	}
	if m.NotifyThreshold < 0 {
		m.NotifyThreshold = 0
	}
	if m.NotifyThreshold > 100 {
		m.NotifyThreshold = 100
	}
	return m
}

// ValidateMonitor checks the fields a caller can set.
func ValidateMonitor(m Monitor) error {
	if m.Name == "" {
		return fmt.Errorf("monitor name is required")
	}
	if len([]rune(m.Name)) > 100 {
		return fmt.Errorf("monitor name is too long")
	}
	if !IsValidProvider(m.Provider) {
		return fmt.Errorf("unknown provider %q", m.Provider)
	}
	if m.Provider == ProviderCommand && m.Command == "" {
		return fmt.Errorf("command is required for a custom command monitor")
	}
	if len(m.Command) > 8192 {
		return fmt.Errorf("command is too long")
	}
	return nil
}

// IsValidProvider reports whether p is a known built-in provider or "command".
func IsValidProvider(p string) bool {
	switch p {
	case ProviderCommand, ProviderClaude, ProviderCodex, ProviderCodeBuddy,
		ProviderOpenCodeGo, ProviderKimi, ProviderGLM, ProviderMiniMax:
		return true
	}
	return false
}

// Window is one quota window (or a balance row when Label is set).
type Window struct {
	Label       string   `json:"label,omitempty"`
	UsedPercent *float64 `json:"usedPercent,omitempty"`
	Used        *float64 `json:"used,omitempty"`
	Limit       *float64 `json:"limit,omitempty"`
	Remaining   *float64 `json:"remaining,omitempty"`
	Unit        string   `json:"unit,omitempty"`
	ResetsAt    string   `json:"resetsAt,omitempty"`
	Status      string   `json:"status,omitempty"`
}

// Snapshot is one query result for a monitor.
type Snapshot struct {
	MonitorID int64              `json:"monitorId"`
	Plan      string             `json:"plan,omitempty"`
	Account   string             `json:"account,omitempty"`
	FetchedAt string             `json:"fetchedAt,omitempty"`
	Stale     bool               `json:"stale,omitempty"`
	Error     string             `json:"error,omitempty"`
	Windows   map[string]*Window `json:"windows"`
	Extras    []*Window          `json:"extras,omitempty"`
	Balances  []*Window          `json:"balances,omitempty"`
}

// commandOutput is the JSON contract a custom command writes to stdout.
type commandOutput struct {
	Plan     string             `json:"plan"`
	Account  string             `json:"account"`
	Windows  map[string]*Window `json:"windows"`
	Extras   []*Window          `json:"extras"`
	Balances []*Window          `json:"balances"`
}

// NewEmptyWindows returns a map with the three fixed keys all nil.
func NewEmptyWindows() map[string]*Window {
	return map[string]*Window{Window5h: nil, WindowWeek: nil, WindowMonth: nil}
}

// Normalize validates and fills derived fields on a window.
func (w *Window) Normalize() error {
	if w == nil {
		return nil
	}
	w.Unit = strings.ToLower(strings.TrimSpace(w.Unit))
	if w.ResetsAt != "" {
		if t, err := ParseTime(w.ResetsAt); err == nil {
			w.ResetsAt = t.UTC().Format(time.RFC3339)
		}
	}
	w.fillDerived()
	if w.UsedPercent == nil {
		if w.Used == nil && w.Remaining == nil && w.Status != "" {
			// Status-only window (e.g. unlimited or unavailable) is allowed.
			return nil
		}
		return fmt.Errorf("%s", tr("UsageMonitorErrWindowField"))
	}
	if math.IsNaN(*w.UsedPercent) || math.IsInf(*w.UsedPercent, 0) {
		return fmt.Errorf("%s", tr("UsageMonitorErrNotFinite"))
	}
	if w.Status == "" {
		w.Status = statusForPercent(*w.UsedPercent)
	}
	return nil
}

// fillDerived derives whichever of UsedPercent / Remaining / Used is missing
// from the other two when Limit is known.
func (w *Window) fillDerived() {
	if w.Limit == nil {
		return
	}
	if w.UsedPercent == nil && w.Used != nil && *w.Limit > 0 {
		p := (*w.Used / *w.Limit) * 100
		w.UsedPercent = &p
	}
	if w.Remaining == nil && w.Used != nil {
		r := *w.Limit - *w.Used
		w.Remaining = &r
	}
	if w.Used == nil && w.Remaining != nil {
		u := *w.Limit - *w.Remaining
		w.Used = &u
	}
}

// statusForPercent maps a used percentage to its display status.
func statusForPercent(pct float64) string {
	switch {
	case pct >= 100:
		return statusExhausted
	case pct >= 80:
		return "warning"
	default:
		return "ok"
	}
}

// Normalize fills the three fixed window keys, derives percent/remaining and
// sorts extras by label so output is stable.
func (s *Snapshot) Normalize() {
	if s.Windows == nil {
		s.Windows = NewEmptyWindows()
	}
	for _, key := range []string{Window5h, WindowWeek, WindowMonth} {
		if _, ok := s.Windows[key]; !ok {
			s.Windows[key] = nil
		}
	}
	for _, w := range s.Windows {
		_ = w.Normalize()
	}
	for _, w := range s.Extras {
		_ = w.Normalize()
	}
	for _, w := range s.Balances {
		_ = w.Normalize()
	}
	sort.SliceStable(s.Extras, func(i, j int) bool { return s.Extras[i].Label < s.Extras[j].Label })
}

// ParseCommandOutput decodes a command's stdout into a normalized snapshot.
func ParseCommandOutput(data []byte, monitorID int64, now time.Time) (*Snapshot, error) {
	data = bytes.TrimSpace(data)
	if len(data) == 0 {
		return nil, fmt.Errorf("%s", tr("UsageMonitorErrEmptyOutput"))
	}
	var raw commandOutput
	dec := json.NewDecoder(bytes.NewReader(data))
	if err := dec.Decode(&raw); err != nil {
		return nil, fmt.Errorf("%s", tr("UsageMonitorErrInvalidJSON", map[string]any{keyErr: err.Error()}))
	}
	// Reject trailing garbage so a command that prints logs after the JSON is
	// caught instead of silently accepting a partial result.
	if dec.More() {
		return nil, fmt.Errorf("%s", tr("UsageMonitorErrTrailingJSON"))
	}
	snap := &Snapshot{
		MonitorID: monitorID,
		Plan:      strings.TrimSpace(raw.Plan),
		Account:   strings.TrimSpace(raw.Account),
		FetchedAt: now.UTC().Format(time.RFC3339),
		Windows:   NewEmptyWindows(),
		Extras:    raw.Extras,
		Balances:  raw.Balances,
	}
	for key, w := range raw.Windows {
		if w == nil {
			continue
		}
		kind := normalizeWindowKind(key)
		if kind == "" {
			if w.Label == "" {
				w.Label = key
			}
			snap.Extras = append(snap.Extras, w)
			continue
		}
		if err := w.Normalize(); err != nil {
			return nil, fmt.Errorf("%s", tr("UsageMonitorErrWindowInvalid", map[string]any{"Key": key, keyErr: err.Error()}))
		}
		snap.Windows[kind] = w
	}
	for _, w := range snap.Extras {
		if err := w.Normalize(); err != nil {
			return nil, fmt.Errorf("%s", tr("UsageMonitorErrExtraInvalid", map[string]any{"Label": w.Label, keyErr: err.Error()}))
		}
	}
	for _, b := range snap.Balances {
		if err := b.Normalize(); err != nil {
			return nil, fmt.Errorf("%s", tr("UsageMonitorErrBalanceInvalid", map[string]any{"Label": b.Label, keyErr: err.Error()}))
		}
	}
	return snap, nil
}

func normalizeWindowKind(key string) string {
	switch strings.ToLower(strings.TrimSpace(key)) {
	case "5h", "five_hour", "fivehour", "rolling", "session":
		return Window5h
	case "week", "7d", "weekly":
		return WindowWeek
	case "month", "30d", "monthly":
		return WindowMonth
	}
	return ""
}

// ParseTime accepts RFC3339 strings and unix seconds/milliseconds.
func ParseTime(s string) (time.Time, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return time.Time{}, fmt.Errorf("empty time")
	}
	if t, err := time.Parse(time.RFC3339Nano, s); err == nil {
		return t, nil
	}
	// Unix timestamp strings (seconds or milliseconds) are tolerated for
	// built-in adapters and hand-written commands.
	var n int64
	if _, err := fmt.Sscanf(s, "%d", &n); err == nil && n > 0 {
		if n > 1e12 {
			return time.UnixMilli(n), nil
		}
		return time.Unix(n, 0), nil
	}
	return time.Time{}, fmt.Errorf("unrecognized time %q", s)
}

func timeFromUnixPtr(sec *float64) string {
	if sec == nil || *sec <= 0 {
		return ""
	}
	return time.Unix(int64(*sec), 0).UTC().Format(time.RFC3339)
}

func timeFromUnixMilliPtr(ms *float64) string {
	if ms == nil || *ms <= 0 {
		return ""
	}
	return time.UnixMilli(int64(*ms)).UTC().Format(time.RFC3339)
}
