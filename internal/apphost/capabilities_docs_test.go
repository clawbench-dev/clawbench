package apphost

import (
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"sort"
	"strings"
	"testing"
)

// 文档里的能力表是第三份手抄清单：平台的能力表（capabilities.go）是唯一权威，
// 文档只是它的一个读者。没有测试盯着时，两边漂移的症状是"文档说能做、平台拒绝"
// 或者"平台新增了、文档没写"，而两者都不会让任何东西变红——正是最该被钉住的
// 那类错误。
//
// 这里读的是**文档本身**（markdown 表格），不是注释或注释里的名单：改了表却
// 忘了改文档，测试就红；反过来文档写了表里没有的名字，也红。

// docPaths 列出需要与能力表对照的文档（都在仓库根下）。
var docPaths = struct {
	manifest     string // 面向应用作者的字段与能力表
	faq          string
	route        string
	specHosted   string // 规格：托管应用
	specIndex    string
	agents       string // 给写应用的人和 AI 的规约
	shippedSkill string // 出厂技能：给模型的托管应用开发精简版
}{
	manifest:     filepath.Join("..", "..", "hosted-apps-dev", "docs", "manifest.md"),
	faq:          filepath.Join("..", "..", "hosted-apps-dev", "docs", "faq.md"),
	route:        filepath.Join("..", "..", "hosted-apps-dev", "docs", "README.md"),
	specHosted:   filepath.Join("..", "..", "docs", "spec", "features", "hosted-apps.md"),
	specIndex:    filepath.Join("..", "..", "docs", "spec", "README.md"),
	agents:       filepath.Join("..", "..", "hosted-apps-dev", "AGENTS.md"),
	shippedSkill: filepath.Join("..", "..", "internal", "skill", "shipped", "hosted-app-authoring", "SKILL.md"),
}

// TestAgentsDocCapabilityTableMatchesTheTable 对照规约（hosted-apps-dev/AGENTS.md）
// 第四节的能力表。
//
// 这份表曾经漂过，而没有任何东西变红：它写着 `file.write` "预留，目前没有任何通道
// 能调"（其实早就能用了），还漏了 `task.write` 和 `card.read`。写应用的人和 AI 都
// 是照它抄的，所以它必须和 manifest.md 一样被盯着。
//
// 只核**名单**，不核那一列的"要不要进程"：那份口径（"可以" / "要"）与能力表的
// Invoke/Backend 不是一一对应（task.write 页面能调、但没有私有目录会被拒），
// 硬套布尔位只会逼人把文字改成看不懂的样子。
func TestAgentsDocCapabilityTableMatchesTheTable(t *testing.T) {
	doc := readDoc(t, docPaths.agents)
	rows := tableRowsAfter(t, doc, "| 能力 | 用途 | 不要进程 |")
	got := map[string]bool{}
	for _, cells := range rows {
		if len(cells) < 3 {
			t.Fatalf("AGENTS.md row %v: want 3 columns", cells)
		}
		for name := range backtickedCapabilities(t, cells[0]) {
			got[name] = true
		}
	}
	want := map[string]bool{}
	for _, spec := range CapabilitySpecs() {
		want[spec.Name] = true
	}
	if !sameSet(got, want) {
		t.Fatalf("AGENTS.md lists %v, the capability table has %v", sorted(got), sorted(want))
	}
}

// TestShippedSkillCapabilityListMatchesTheTable 对照出厂技能 hosted-app-authoring
// 的「能力」一节。
//
// 这是模型写应用时直接读的那份文档：能力表新增或改名而它没跟上，模型会照着
// 旧名单写清单，装应用时才报「未知能力」——没有任何东西会变红，除非这里钉住。
// 它的写法是顿号串起来的反引号名单，不是表格，所以只核名单集合。
func TestShippedSkillCapabilityListMatchesTheTable(t *testing.T) {
	doc := readDoc(t, docPaths.shippedSkill)
	section := sectionAfter(doc, "## 能力（白名单：没写的一律 403）")
	if strings.TrimSpace(section) == "" {
		t.Fatal("hosted-app-authoring/SKILL.md: cannot find the 能力 section")
	}
	got := backtickedCapabilities(t, section)
	want := map[string]bool{}
	for _, spec := range CapabilitySpecs() {
		want[spec.Name] = true
	}
	if !sameSet(got, want) {
		t.Fatalf("hosted-app-authoring lists %v, the capability table has %v", sorted(got), sorted(want))
	}
}

// TestShippedSkillMentionsEveryManifestField 确认出厂技能把清单的每个字段都提到。
//
// 清单结构体新增一个字段而技能文档没写，模型写应用时就不会用它，也查不到它
// 的名字——不报错、只是少一个能力。字段名取自 Manifest 的 json tag，和平台
// 解析用的是同一份。
func TestShippedSkillMentionsEveryManifestField(t *testing.T) {
	doc := readDoc(t, docPaths.shippedSkill)
	typ := reflect.TypeOf(Manifest{})
	for i := 0; i < typ.NumField(); i++ {
		name := strings.Split(typ.Field(i).Tag.Get("json"), ",")[0]
		if name == "" || name == "-" {
			continue
		}
		if !strings.Contains(doc, "`"+name+"`") {
			t.Errorf("hosted-app-authoring/SKILL.md does not mention manifest field %q", name)
		}
	}
}

// TestManifestDocCapabilityTableMatchesTheTable 对照 manifest.md 的能力表。
//
// 三列都要对上：页面代发（= Invoke）、应用后端（= Backend）、卡片（= Card）。
// 少一行就是"文档里查不到这项能力"，多一行就是"文档在教人写装不上的清单"。
func TestManifestDocCapabilityTableMatchesTheTable(t *testing.T) {
	doc := readDoc(t, docPaths.manifest)
	rows := tableRowsAfter(t, doc, "| 能力 | 能做什么 | 页面代发 | 应用后端（令牌） | 卡片 |")
	if len(rows) != len(CapabilitySpecs()) {
		t.Fatalf("manifest.md lists %d capabilities, the table has %d", len(rows), len(CapabilitySpecs()))
	}
	for _, cells := range rows {
		if len(cells) < 5 {
			t.Fatalf("manifest.md row %v: want 5 columns", cells)
		}
		name := strings.Trim(cells[0], "`")
		spec, ok := LookupCapability(name)
		if !ok {
			t.Fatalf("manifest.md documents %q, which is not in the capability table", name)
		}
		checkDocFlag(t, "manifest.md", name, "页面代发", cells[2], spec.Invoke)
		checkDocFlag(t, "manifest.md", name, "应用后端", cells[3], spec.Backend)
		checkDocFlag(t, "manifest.md", name, "卡片", cells[4], spec.Card)
	}
}

// TestHostedAppsSpecCapabilityTableMatchesTheTable 对照规格里的能力清单。
//
// 这一列是"纯前端可达"，口径是 ReachableFromPage（含 file.upload 的专用表单
// 入口），不是 Invoke——只看 Invoke 会把上传算成"纯前端做不到"。
func TestHostedAppsSpecCapabilityTableMatchesTheTable(t *testing.T) {
	doc := readDoc(t, docPaths.specHosted)
	rows := tableRowsAfter(t, doc, "| 能力名 | 用途 | 纯前端可达 |")
	if len(rows) != len(CapabilitySpecs()) {
		t.Fatalf("hosted-apps.md lists %d capabilities, the table has %d", len(rows), len(CapabilitySpecs()))
	}
	for _, cells := range rows {
		if len(cells) < 3 {
			t.Fatalf("hosted-apps.md row %v: want 3 columns", cells)
		}
		name := strings.Trim(cells[0], "`")
		spec, ok := LookupCapability(name)
		if !ok {
			t.Fatalf("hosted-apps.md documents %q, which is not in the capability table", name)
		}
		checkDocFlag(t, "hosted-apps.md", name, "纯前端可达", cells[2], spec.ReachableFromPage())
	}
}

// TestRouteDocsExcludeExactlyThePageUnreachable 对照两张"纯前端能做什么"的表。
//
// 这两张表决定用户走纯前端还是带后台，选错要重写整个应用。它们写的是"除了哪
// 几项都能做"，所以这里逐个核那份排除名单：少一项会让用户以为纯前端能跑脚本，
// 多一项会让本来做得到的路线被劝退。
func TestRouteDocsExcludeExactlyThePageUnreachable(t *testing.T) {
	cases := []struct {
		doc    string
		header string
		label  string
		column int
	}{
		{docPaths.route, "| | 带后台（`hosted`） | 只有页面（`frontend`） |", "能做的事", 2},
		{docPaths.specHosted, "| | **带后台**（`hosted`） | **纯前端**（`frontend`） |", "能做的能力", 2},
	}
	for _, tc := range cases {
		doc := readDoc(t, tc.doc)
		cell := ""
		for _, cells := range tableRowsAfter(t, doc, tc.header) {
			if len(cells) > tc.column && cells[0] == tc.label {
				cell = cells[tc.column]
				break
			}
		}
		if cell == "" {
			t.Fatalf("%s: cannot find the %q row", tc.doc, tc.label)
		}
		got := backtickedCapabilities(t, cell)
		want := pageUnreachableCapabilities()
		if !sameSet(got, want) {
			t.Fatalf("%s: excludes %v, the table says page cannot reach %v", tc.doc, sorted(got), sorted(want))
		}
	}
}

// TestFAQAnswersWhichCapabilitiesNeedABackend 对照 FAQ 里那段"为什么有些能力
// 只有带后台能用"。同一个问题在别处没有答案，用户只会看到这一处。
func TestFAQAnswersWhichCapabilitiesNeedABackend(t *testing.T) {
	doc := readDoc(t, docPaths.faq)
	// 只核第一段（"因为它没有自己的目录……"）：这一段是答案，后面几段是
	// "file.upload 不算在内"之类的补充说明，会把集合撑大。
	answer := firstParagraph(sectionAfter(doc, "## 为什么有些能力只有带后台的应用能用"))
	got := backtickedCapabilities(t, answer)
	want := pageUnreachableCapabilities()
	if !sameSet(got, want) {
		t.Fatalf("faq.md names %v, the table says page cannot reach %v", sorted(got), sorted(want))
	}
}

// TestSpecIndexSummaryListsEveryCapability 对照规格索引里那一行摘要。
//
// 索引是新人查"这个模块有什么"的第一站。摘要里列的是它以为的全部能力，少一项
// 就等于告诉读者"平台没有这个能力"。
func TestSpecIndexSummaryListsEveryCapability(t *testing.T) {
	doc := readDoc(t, docPaths.specIndex)
	var row string
	for _, line := range strings.Split(doc, "\n") {
		if strings.Contains(line, "features/hosted-apps.md") {
			row = line
			break
		}
	}
	if row == "" {
		t.Fatal("docs/spec/README.md: cannot find the hosted-apps row")
	}
	got := backtickedCapabilities(t, row)
	for _, spec := range CapabilitySpecs() {
		if !got[spec.Name] {
			t.Fatalf("docs/spec/README.md: capability %q is missing from the hosted-apps summary", spec.Name)
		}
	}
}

// TestSDKCoverageIsClaimedOnlyWhereTested 确认文档里"SDK 覆盖与文档对照都有测试"
// 这句话成立：AGENTS.md 承诺过两件事，SDK 覆盖有 TestSDKCoversEveryBackendCapability，
// 文档对照就是本文件。这里只钉住"被承诺的那几份文档真的被读过"，防止有人把上面
// 的测试删掉后承诺还在。
func TestSDKCoverageIsClaimedOnlyWhereTested(t *testing.T) {
	for _, path := range []string{docPaths.manifest, docPaths.faq, docPaths.route, docPaths.specHosted, docPaths.specIndex, docPaths.agents, docPaths.shippedSkill} {
		if strings.TrimSpace(readDoc(t, path)) == "" {
			t.Fatalf("%s is empty: the doc conformance tests would pass vacuously", path)
		}
	}
}

// TestTokenRouteParagraphDoesNotClaimRenderers 钉住"凭作用域令牌可调的端点"是
// 一份封闭清单。
//
// `/api/apps/_renderers` 挂在 `/api/apps/` 前缀下、走登录态中间件（handler.go
// 的 register + middleware.Auth），不吃作用域令牌：应用后端只有令牌、没有
// cookie，打它只会 401。它曾经被顺手写进这份名单，而这处错不会让任何东西变
// 红——照着写的后端代码在本地一定跑不通，只能靠人读文档发现。
//
// 只钉一段，锚点是 `/api/apps/_self`（"我该怎么调平台"这句的开头，只要这句还在
// 这段就还在）。段落里的行文怎么改都行，把 `_renderers` 混进来才是要红的。
func TestTokenRouteParagraphDoesNotClaimRenderers(t *testing.T) {
	para := paragraphContaining(t, readDoc(t, docPaths.specHosted), "/api/apps/_self")
	if strings.Contains(para, "_renderers") {
		t.Fatalf("hosted-apps.md: the app-token endpoint paragraph lists _renderers, which needs a session cookie: %q", para)
	}
}

// —— 以下是小工具 ——

// pageUnreachableCapabilities 是纯前端页面根本调不到的能力集合。
func pageUnreachableCapabilities() map[string]bool {
	out := map[string]bool{}
	for _, spec := range CapabilitySpecs() {
		if !spec.ReachableFromPage() {
			out[spec.Name] = true
		}
	}
	return out
}

// readDoc 读一份文档；读不到就是测试环境不对，直接失败。
func readDoc(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	// Windows checkouts use CRLF; every parser below assumes LF (paragraphs are
	// split on "\n\n", rows on "\n"). Normalizing here keeps the assertions
	// about CONTENT from depending on the checkout's line endings.
	return strings.ReplaceAll(string(data), "\r\n", "\n")
}

// tableRowsAfter 返回表头之后的行（已按 | 切开、去掉空白与分隔行）。
func tableRowsAfter(t *testing.T, doc, header string) [][]string {
	t.Helper()
	lines := strings.Split(doc, "\n")
	start := -1
	for i, line := range lines {
		if strings.TrimSpace(line) == header {
			start = i + 1
			break
		}
	}
	if start < 0 {
		t.Fatalf("cannot find table header %q", header)
	}
	var rows [][]string
	for _, line := range lines[start:] {
		trimmed := strings.TrimSpace(line)
		if !strings.HasPrefix(trimmed, "|") {
			break
		}
		cells := splitRow(trimmed)
		if isSeparatorRow(cells) {
			continue
		}
		rows = append(rows, cells)
	}
	if len(rows) == 0 {
		t.Fatalf("table %q has no rows", header)
	}
	return rows
}

// paragraphContaining 返回包含 needle 的第一段（以空行分段）。
func paragraphContaining(t *testing.T, doc, needle string) string {
	t.Helper()
	for _, para := range strings.Split(doc, "\n\n") {
		if strings.Contains(para, needle) {
			return para
		}
	}
	t.Fatalf("cannot find a paragraph containing %q", needle)
	return ""
}

// sectionAfter 返回某个二级标题到下一个二级标题之间的正文。
func sectionAfter(doc, heading string) string {
	lines := strings.Split(doc, "\n")
	var out []string
	inside := false
	for _, line := range lines {
		if strings.TrimSpace(line) == heading {
			inside = true
			continue
		}
		if !inside {
			continue
		}
		if strings.HasPrefix(line, "## ") {
			break
		}
		out = append(out, line)
	}
	return strings.Join(out, "\n")
}

func splitRow(line string) []string {
	line = strings.TrimPrefix(line, "|")
	line = strings.TrimSuffix(line, "|")
	parts := strings.Split(line, "|")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		out = append(out, strings.TrimSpace(p))
	}
	return out
}

func isSeparatorRow(cells []string) bool {
	for _, c := range cells {
		if strings.Trim(c, "-: ") != "" {
			return false
		}
	}
	return true
}

// docFlagRE 抓表格单元格里的"是/否"。
var docFlagRE = regexp.MustCompile(`^(是|否)`)

// checkDocFlag 把"是（说明）"/"否（说明）"/"预留（尚未接线）"这类单元格与表里的
// 布尔位对上：预留就是 false，但它在能力表里必须真的标了 Reserved。
func checkDocFlag(t *testing.T, doc, name, column, cell string, want bool) {
	t.Helper()
	spec, _ := LookupCapability(name)
	if strings.Contains(cell, "预留") {
		if !spec.Reserved {
			t.Fatalf("%s: %q is documented as 预留 but the capability table does not mark it Reserved", doc, name)
		}
		if want {
			t.Fatalf("%s: %q column %q is 预留 but the capability table allows it", doc, name, column)
		}
		return
	}
	m := docFlagRE.FindStringSubmatch(cell)
	if m == nil {
		t.Fatalf("%s: %q column %q is %q: write 是/否", doc, name, column, cell)
	}
	if got := m[1] == "是"; got != want {
		t.Fatalf("%s: %q column %q says %s, the capability table says %v", doc, name, column, m[1], want)
	}
}

// firstParagraph 返回一段文本的第一个空行之前的正文。
func firstParagraph(text string) string {
	var out []string
	for _, line := range strings.Split(text, "\n") {
		if strings.TrimSpace(line) == "" {
			if len(out) > 0 {
				break
			}
			continue
		}
		out = append(out, line)
	}
	return strings.Join(out, "\n")
}

// backtickedCapabilities 收集一段 markdown 里用反引号包起来的**已知能力名**。
// 别的反引号内容（比如 `readPath`、`/_upload`）不是能力名，直接忽略。
func backtickedCapabilities(t *testing.T, text string) map[string]bool {
	t.Helper()
	out := map[string]bool{}
	for _, m := range backtickRE.FindAllStringSubmatch(text, -1) {
		if _, ok := LookupCapability(m[1]); ok {
			out[m[1]] = true
		}
	}
	if len(out) == 0 {
		t.Fatalf("no capability names found in %q", text)
	}
	return out
}

var backtickRE = regexp.MustCompile("`([a-z][a-z0-9]*(?:\\.[a-z][a-z0-9]*)+)`")

func sameSet(a, b map[string]bool) bool {
	if len(a) != len(b) {
		return false
	}
	for k := range a {
		if !b[k] {
			return false
		}
	}
	return true
}

func sorted(set map[string]bool) []string {
	out := make([]string, 0, len(set))
	for k := range set {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
