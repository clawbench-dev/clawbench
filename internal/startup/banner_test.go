package startup

import (
	"strings"
	"testing"
	"time"
)

// ---------- runeWidth tests ----------

func TestRuneWidth(t *testing.T) {
	for _, tc := range []struct {
		in   string
		want int
	}{
		{"hello", 5},
		{"中文", 4},
		{"🐾 hello", 8},
		{"🎉", 2},
		{"Ａ", 2},
	} {
		if got := runeWidth(tc.in); got != tc.want {
			t.Errorf("runeWidth(%q) = %d, want %d", tc.in, got, tc.want)
		}
	}
}

// ---------- padRight tests ----------

func TestPadRight(t *testing.T) {
	for _, tc := range []struct {
		in    string
		width int
		want  string
	}{
		{"hi", 5, "hi   "},
		{"中文", 6, "中文  "},
		{"hello", 3, "hello"},
	} {
		if got := padRight(tc.in, tc.width); got != tc.want {
			t.Errorf("padRight(%q, %d) = %q, want %q", tc.in, tc.width, got, tc.want)
		}
	}
}

// ---------- buildLines border alignment tests ----------

func TestBannerBasic(t *testing.T) {
	cfg := BannerConfig{
		Version:      "v1.0.0",
		Scheme:       "http",
		Port:         20000,
		LocalIPs:     []string{"192.168.1.100"},
		AutoPassword: "a1b2c3d4",
		DataDir:      "/home/user/clawbench/.clawbench",
		Agents: []AgentInfo{
			{Name: "codebuddy", Models: 21},
			{Name: "pi", Models: 8},
			{Name: "kimi", Models: 5},
		},
		SSHEnabled:      true,
		SSHPort:         20001,
		TTSEngine:       "edge",
		RAGAvailable:    true,
		TerminalOn:      true,
		TaskCount:       3,
		StartupDuration: 1200 * time.Millisecond,
	}
	lines := buildLines(cfg)

	// Verify all lines have equal display width
	padded := make([]string, len(lines))
	maxW := 0
	for _, l := range lines {
		if rw := runeWidth(l); rw > maxW {
			maxW = rw
		}
	}
	for i, l := range lines {
		padded[i] = padRight(l, maxW)
		if rw := runeWidth(padded[i]); rw != maxW {
			t.Errorf("padded line %d runeWidth=%d, want %d: %q", i, rw, maxW, padded[i])
		}
	}

	// Verify key content
	joined := strings.Join(lines, "\n")
	if !strings.Contains(joined, "v1.0.0") {
		t.Error("banner should contain version")
	}
	if !strings.Contains(joined, "http://localhost:20000") {
		t.Error("banner should contain local URL")
	}
	if !strings.Contains(joined, "http://192.168.1.100:20000") {
		t.Error("banner should contain network URL")
	}
	if !strings.Contains(joined, "a1b2c3d4") {
		t.Error("banner should contain auto-password")
	}
	if !strings.Contains(joined, "codebuddy") {
		t.Error("banner should contain agent name")
	}
	if !strings.Contains(joined, "21 models") {
		t.Error("banner should contain model count")
	}
	if !strings.Contains(joined, "ssh -p 20001") {
		t.Error("banner should contain SSH command")
	}
	if !strings.Contains(joined, "RAG ✦") {
		t.Error("banner should show RAG available")
	}
	if !strings.Contains(joined, "Tasks: 3") {
		t.Error("banner should show task count")
	}
	if !strings.Contains(joined, "1.2s") {
		t.Error("banner should show startup duration")
	}
}

func TestBannerNoAgents(t *testing.T) {
	cfg := BannerConfig{
		Version:         "dev",
		Scheme:          "http",
		Port:            20000,
		AutoPassword:    "abcdefgh",
		DataDir:         "/tmp/.clawbench",
		Agents:          nil,
		TTSEngine:       "edge",
		TaskCount:       0,
		StartupDuration: 300 * time.Millisecond,
	}
	lines := buildLines(cfg)
	joined := strings.Join(lines, "\n")

	if !strings.Contains(joined, "welcome screen") {
		t.Error("banner should mention welcome screen when no agents")
	}

	// Verify alignment
	maxW := 0
	for _, l := range lines {
		if rw := runeWidth(l); rw > maxW {
			maxW = rw
		}
	}
	for i, l := range lines {
		padded := padRight(l, maxW)
		if rw := runeWidth(padded); rw != maxW {
			t.Errorf("padded line %d runeWidth=%d, want %d: %q", i, rw, maxW, padded)
		}
	}
}

func TestBannerCJKWidth(t *testing.T) {
	cfg := BannerConfig{
		Version:      "v1.0.0",
		Scheme:       "http",
		Port:         20000,
		LocalIPs:     []string{"192.168.1.100"},
		AutoPassword: "测试密码",                // CJK password (unlikely but tests alignment)
		DataDir:      "/home/用户/.clawbench", // CJK path
		Agents: []AgentInfo{
			{Name: "智能体", Models: 5}, // CJK name
		},
		TTSEngine:       "edge",
		RAGAvailable:    true,
		TerminalOn:      true,
		TaskCount:       0,
		StartupDuration: 500 * time.Millisecond,
	}
	lines := buildLines(cfg)

	// All padded lines must have equal rune width
	maxW := 0
	for _, l := range lines {
		if rw := runeWidth(l); rw > maxW {
			maxW = rw
		}
	}
	for i, l := range lines {
		padded := padRight(l, maxW)
		if rw := runeWidth(padded); rw != maxW {
			t.Errorf("CJK: padded line %d runeWidth=%d, want %d: %q", i, rw, maxW, padded)
		}
	}
}

func TestBannerNoSSH(t *testing.T) {
	cfg := BannerConfig{
		Version:      "v1.0.0",
		Scheme:       "https",
		Port:         20000,
		AutoPassword: "",
		DataDir:      "/opt/clawbench/.clawbench",
		Agents: []AgentInfo{
			{Name: "claude", Models: 12},
		},
		SSHEnabled:      false,
		TTSEngine:       "edge",
		RAGAvailable:    false,
		TerminalOn:      true,
		TaskCount:       0,
		StartupDuration: 800 * time.Millisecond,
	}
	lines := buildLines(cfg)
	joined := strings.Join(lines, "\n")

	if strings.Contains(joined, "ssh") {
		t.Error("banner should NOT contain SSH info when disabled")
	}
	if !strings.Contains(joined, "https://localhost:20000") {
		t.Error("banner should use https scheme")
	}
	if !strings.Contains(joined, "password configured") {
		t.Error("banner should show 'password configured' when no auto-password")
	}
	if !strings.Contains(joined, "RAG —") {
		t.Error("banner should show RAG unavailable")
	}
}

func TestBannerAgentNameAlignment(t *testing.T) {
	cfg := BannerConfig{
		Version:      "v1.0.0",
		Scheme:       "http",
		Port:         20000,
		AutoPassword: "test",
		DataDir:      "/tmp/.clawbench",
		Agents: []AgentInfo{
			{Name: "pi", Models: 8},
			{Name: "codebuddy", Models: 21},
			{Name: "qwen", Models: 3},
		},
		TTSEngine:       "edge",
		RAGAvailable:    true,
		TerminalOn:      true,
		TaskCount:       0,
		StartupDuration: 100 * time.Millisecond,
	}
	lines := buildLines(cfg)

	// Find agent lines and verify the "● name" part has the same display width
	var agentLines []string
	for _, l := range lines {
		if strings.HasPrefix(l, "  ● ") {
			agentLines = append(agentLines, l)
		}
	}
	if len(agentLines) != 3 {
		t.Fatalf("expected 3 agent lines, got %d", len(agentLines))
	}

	// Extract the "● name" portion (up to the double-space before model count)
	widths := make([]int, len(agentLines))
	for i, l := range agentLines {
		// The format is "  ● name  N models" — double space separates name from count
		// Find the double-space gap after the padded name
		doubleSpIdx := strings.Index(l, "  ")
		if doubleSpIdx < 0 {
			// Single-word agent with no padding? The "  " separates name from "N models"
			t.Fatalf("agent line %d has no double-space separator: %q", i, l)
		}
		prefix := l[:doubleSpIdx]
		widths[i] = runeWidth(prefix)
	}

	for i, w := range widths {
		if w != widths[0] {
			t.Errorf("agent line %d prefix width=%d, want %d: %q", i, w, widths[0], agentLines[i])
		}
	}
}

func TestFormatDuration(t *testing.T) {
	for _, tt := range []struct {
		d    time.Duration
		want string
	}{
		{0, "0ns"},
		{50 * time.Nanosecond, "50ns"},
		{100 * time.Nanosecond, "100ns"},
		{500 * time.Microsecond, "0.5ms"},
		{1 * time.Second, "1.0s"},
		{1500 * time.Millisecond, "1.5s"},
		{2 * time.Second, "2.0s"},
	} {
		if got := formatDuration(tt.d); got != tt.want {
			t.Errorf("formatDuration(%v) = %q, want %q", tt.d, got, tt.want)
		}
	}
}

func TestBannerBorderAlignmentWithCJK(t *testing.T) {
	// Verify that the actual rendered output has consistent border alignment
	// even with CJK/emoji content. We simulate the PrintBanner rendering
	// and verify all lines have equal display width.
	cfg := BannerConfig{
		Version:      "v1.0.0",
		Scheme:       "http",
		Port:         20000,
		LocalIPs:     []string{"192.168.1.100"},
		AutoPassword: "测试密码",                // CJK
		DataDir:      "/home/用户/.clawbench", // CJK
		Agents: []AgentInfo{
			{Name: "智能体", Models: 5}, // CJK
			{Name: "codebuddy", Models: 21},
		},
		SSHEnabled:      true,
		SSHPort:         20001,
		TTSEngine:       "edge",
		RAGAvailable:    true,
		TerminalOn:      true,
		TaskCount:       3,
		StartupDuration: 1 * time.Second,
	}

	lines := buildLines(cfg)

	// Compute max display width
	maxW := 0
	for _, l := range lines {
		if rw := runeWidth(l); rw > maxW {
			maxW = rw
		}
	}

	// Verify every padded line has exactly maxW display width
	for i, l := range lines {
		padded := padRight(l, maxW)
		if rw := runeWidth(padded); rw != maxW {
			t.Errorf("CJK border: line %d padded runeWidth=%d, want %d: %q", i, rw, maxW, padded)
		}
	}

}

// ---------- charWidth tests ----------

func TestCharWidth(t *testing.T) {
	for _, tc := range []struct {
		name string
		r    rune
		want int
	}{
		{"ascii", 'h', 1},
		{"low codepoint", 'A', 1},
		{"cjk", '中', 2},
		{"hangul", '가', 2},
		{"fullwidth", 'Ａ', 2},
		{"emoji", '🐾', 2},
		{"excluded codepoint", 0x303F, 1},
	} {
		if got := charWidth(tc.r); got != tc.want {
			t.Errorf("charWidth(%s U+%04X) = %d, want %d", tc.name, tc.r, got, tc.want)
		}
	}
}

// ---------- firstNonEmpty tests ----------

func TestFirstNonEmpty(t *testing.T) {
	for _, tc := range []struct {
		in   []string
		want string
	}{
		{[]string{"a", "b", "c"}, "a"},
		{[]string{"", "b", "c"}, "b"},
		{[]string{"", "", ""}, ""},
		{nil, ""},
	} {
		if got := firstNonEmpty(tc.in...); got != tc.want {
			t.Errorf("firstNonEmpty(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

// ---------- FprintBanner tests ----------

func TestFprintBanner_WritesBox(t *testing.T) {
	var buf strings.Builder
	cfg := BannerConfig{
		Version:         "v1.0.0",
		Scheme:          "http",
		Port:            20000,
		AutoPassword:    "test1234",
		DataDir:         "/tmp/.clawbench",
		Agents:          []AgentInfo{{Name: "test", Models: 1}},
		TTSEngine:       "edge",
		TaskCount:       0,
		StartupDuration: 100 * time.Millisecond,
	}
	FprintBanner(&buf, cfg)

	output := buf.String()
	// Should contain box borders
	if !strings.Contains(output, "┌") {
		t.Error("banner should contain top-left border")
	}
	if !strings.Contains(output, "┐") {
		t.Error("banner should contain top-right border")
	}
	if !strings.Contains(output, "└") {
		t.Error("banner should contain bottom-left border")
	}
	if !strings.Contains(output, "┘") {
		t.Error("banner should contain bottom-right border")
	}
	// Should contain version
	if !strings.Contains(output, "v1.0.0") {
		t.Error("banner should contain version")
	}
}

// ---------- Network URL banner ----------

func TestBannerMultipleIPs(t *testing.T) {
	cfg := BannerConfig{
		Version:      "v1.0.0",
		Scheme:       "http",
		Port:         20000,
		LocalIPs:     []string{"192.168.1.100", "10.0.0.5", "fd00::1"},
		AutoPassword: "test1234",
		DataDir:      "/tmp/.clawbench",
		Agents: []AgentInfo{
			{Name: "codebuddy", Models: 5},
		},
		TTSEngine:       "edge",
		TaskCount:       0,
		StartupDuration: 100 * time.Millisecond,
	}
	lines := buildLines(cfg)
	joined := strings.Join(lines, "\n")

	if !strings.Contains(joined, "http://localhost:20000") {
		t.Error("banner should contain local URL")
	}
	if !strings.Contains(joined, "http://192.168.1.100:20000") {
		t.Error("banner should contain first network URL")
	}
	if !strings.Contains(joined, "http://10.0.0.5:20000") {
		t.Error("banner should contain second network URL")
	}
	if !strings.Contains(joined, "http://[fd00::1]:20000") {
		t.Error("banner should contain IPv6 network URL with brackets")
	}

	// Verify alignment
	maxW := 0
	for _, l := range lines {
		if rw := runeWidth(l); rw > maxW {
			maxW = rw
		}
	}
	for i, l := range lines {
		padded := padRight(l, maxW)
		if rw := runeWidth(padded); rw != maxW {
			t.Errorf("padded line %d runeWidth=%d, want %d: %q", i, rw, maxW, padded)
		}
	}
}

func TestBannerNoIPs(t *testing.T) {
	cfg := BannerConfig{
		Version:         "v1.0.0",
		Scheme:          "http",
		Port:            20000,
		LocalIPs:        nil,
		AutoPassword:    "test1234",
		DataDir:         "/tmp/.clawbench",
		TTSEngine:       "edge",
		TaskCount:       0,
		StartupDuration: 100 * time.Millisecond,
	}
	lines := buildLines(cfg)
	joined := strings.Join(lines, "\n")

	if !strings.Contains(joined, "http://localhost:20000") {
		t.Error("banner should contain local URL")
	}
	if strings.Contains(joined, "Network:") {
		t.Error("banner should NOT contain Network line when no IPs")
	}
}

func TestBanner_FrontendMode(t *testing.T) {
	cfg := BannerConfig{
		Version:         "v1.0.0",
		Scheme:          "http",
		Port:            20000,
		DataDir:         "/tmp/.clawbench",
		TTSEngine:       "edge",
		FrontendMode:    "embedded",
		TaskCount:       0,
		StartupDuration: 100 * time.Millisecond,
	}
	lines := buildLines(cfg)
	joined := strings.Join(lines, "\n")
	if !strings.Contains(joined, "embedded") {
		t.Error("banner should contain frontend mode")
	}
}

// ---------- blank line before credential line ----------

func TestBanner_BlankLineBeforePassword(t *testing.T) {
	cfg := BannerConfig{
		Version:         "v1.0.0",
		Scheme:          "http",
		Port:            20000,
		LocalIPs:        []string{"192.168.1.100"},
		AutoPassword:    "a1b2c3d4",
		DataDir:         "/tmp/.clawbench",
		TTSEngine:       "edge",
		TaskCount:       0,
		StartupDuration: 100 * time.Millisecond,
	}
	lines := buildLines(cfg)

	idx := -1
	for i, l := range lines {
		if strings.Contains(l, "Password:") {
			idx = i
			break
		}
	}
	if idx < 0 {
		t.Fatal("banner should contain a Password line")
	}
	if idx == 0 || lines[idx-1] != "" {
		t.Errorf("line before Password should be blank, got %q", lines[idx-1])
	}
	// The blank line must not be the header gap: the line before it is an address.
	if idx < 2 || !strings.Contains(lines[idx-2], "http://") {
		t.Errorf("blank line should directly follow the address lines, got %q", lines[idx-2])
	}
}

func TestBanner_BlankLineBeforeAuthConfigured(t *testing.T) {
	// Same separation must hold for the "password configured" variant.
	cfg := BannerConfig{
		Version:         "v1.0.0",
		Scheme:          "https",
		Port:            20000,
		AutoPassword:    "",
		DataDir:         "/tmp/.clawbench",
		TTSEngine:       "edge",
		TaskCount:       0,
		StartupDuration: 100 * time.Millisecond,
	}
	lines := buildLines(cfg)

	idx := -1
	for i, l := range lines {
		if strings.Contains(l, "Auth:") {
			idx = i
			break
		}
	}
	if idx < 0 {
		t.Fatal("banner should contain an Auth line")
	}
	if idx == 0 || lines[idx-1] != "" {
		t.Errorf("line before Auth should be blank, got %q", lines[idx-1])
	}
	if idx < 2 || !strings.Contains(lines[idx-2], "https://localhost:20000") {
		t.Errorf("blank line should directly follow the local URL, got %q", lines[idx-2])
	}
}
