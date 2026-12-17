package cfgmigrate

import (
	"fmt"
	"os"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"testing"

	"clawbench/internal/model"
)

// configKeysSnapshotPath 是「上一版配置长什么样」的快照。
//
// 文件第一行是 `config_version: N`，后面每行一个 yaml 叶子路径（排序去重）。
// 它是版本号策略的硬约束：改了 config.yaml 的字段名 / 删了字段，路径集合就
// 变了 → 这个测试红 → 逼你回 internal/cfgmigrate 加规则并升 ConfigVersion。
const configKeysSnapshotPath = "testdata/config_keys.txt"

// configReferencePath 是面向用户的配置手册，里面写着 config_version 的值。
// 升了版本号忘了改文档，这个测试也会红。
const configReferencePath = "../../docs/user-guide/configuration.md"

// collectConfigPaths 走一遍 model.Config，记下每个叶子字段的 yaml 路径。
// 与 internal/model/config_reference_test.go 的 walker 同一口径（struct 递归、
// slice/map 取元素、无 tag 或 "-" 跳过）。
func collectConfigPaths(t reflect.Type, prefix string, out map[string]bool) {
	for t != nil && t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	if t == nil {
		return
	}
	switch t.Kind() {
	case reflect.Struct:
		for i := range t.NumField() {
			field := t.Field(i)
			tag := strings.Split(field.Tag.Get("yaml"), ",")[0]
			if tag == "" || tag == "-" {
				continue
			}
			collectConfigPaths(field.Type, joinConfigPath(prefix, tag), out)
		}
	case reflect.Slice, reflect.Array:
		collectConfigPaths(t.Elem(), prefix, out)
	case reflect.Map:
		collectConfigPaths(t.Elem(), prefix, out)
	default:
		if prefix != "" {
			out[prefix] = true
		}
	}
}

func joinConfigPath(prefix, key string) string {
	if prefix == "" {
		return key
	}
	return prefix + "." + key
}

// currentConfigKeys 返回当前 model.Config 的全部 yaml 叶子路径（排序）。
func currentConfigKeys() []string {
	set := map[string]bool{}
	collectConfigPaths(reflect.TypeOf(model.Config{}), "", set)
	out := make([]string, 0, len(set))
	for p := range set {
		out = append(out, p)
	}
	sort.Strings(out)
	return out
}

// readConfigKeysSnapshot 读快照，返回版本号与路径集合。
// ok=false 表示文件还不存在（只有生成器在首次生成时会用到）。
func readConfigKeysSnapshot(t *testing.T) (version int, keys []string, ok bool) {
	t.Helper()
	raw, err := os.ReadFile(configKeysSnapshotPath)
	if os.IsNotExist(err) {
		return 0, nil, false
	}
	if err != nil {
		t.Fatalf("read %s: %v", configKeysSnapshotPath, err)
	}
	// 去掉每行末尾的 \r：Windows 的 git 检出把 LF 换成 CRLF，按 \n 切完每行还
	// 挂着 \r，键名比对就会全部不匹配（报「新增的键」是整份 config 的字段）。
	body := strings.ReplaceAll(string(raw), "\r\n", "\n")
	lines := strings.Split(strings.TrimRight(body, "\n"), "\n")
	if len(lines) == 0 || !strings.HasPrefix(lines[0], "config_version:") {
		t.Fatalf("%s must start with `config_version: N`, got %q", configKeysSnapshotPath, lines[0])
	}
	v, err := strconv.Atoi(strings.TrimSpace(strings.TrimPrefix(lines[0], "config_version:")))
	if err != nil {
		t.Fatalf("%s: bad config_version line %q: %v", configKeysSnapshotPath, lines[0], err)
	}
	return v, lines[1:], true
}

// writeConfigKeysSnapshot 写快照（只在 GEN_CONFIG_SNAPSHOT=1 时被调用）。
func writeConfigKeysSnapshot(t *testing.T, keys []string) {
	t.Helper()
	body := fmt.Sprintf("config_version: %d\n", ConfigVersion) + strings.Join(keys, "\n") + "\n"
	if err := os.WriteFile(configKeysSnapshotPath, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

// TestConfigKeysSnapshot 是版本号策略的硬约束。
//
// 它同时钉三件事：
//  1. 快照里的版本号 == 代码里的 ConfigVersion（升了号没更新快照 → 红）；
//  2. 快照的键集合 == 当前 model.Config 的键集合（改了/删了字段名 → 红）；
//  3. 配置手册里写的 config_version 值 == ConfigVersion（升了号忘了改文档 → 红）。
//
// 第 2 条红了说明你动了配置字段名。正确顺序：先在 internal/cfgmigrate 里加
// 清洗规则、把 ConfigVersion 加一，再跑
//
//	GEN_CONFIG_SNAPSHOT=1 go test ./internal/cfgmigrate/ -run TestConfigKeysSnapshot_Generator
//
// 生成器会拒绝在「有键消失但版本号没升」的情况下改写快照，所以删/改字段绕不过去；
// 只新增字段则可以直接重生成，不需要升版本号。
func TestConfigKeysSnapshot(t *testing.T) {
	want := currentConfigKeys()
	if len(want) < 50 {
		t.Fatalf("reflection produced %d config paths; the walker is broken", len(want))
	}

	snapshotVersion, snapshotKeys, ok := readConfigKeysSnapshot(t)
	if !ok {
		t.Fatalf("读不到 %s。\n\n首次生成：确认 ConfigVersion 已设为当前版本号，"+
			"然后跑 GEN_CONFIG_SNAPSHOT=1 go test ./internal/cfgmigrate/ -run TestConfigKeysSnapshot_Generator",
			configKeysSnapshotPath)
	}

	if snapshotVersion != ConfigVersion {
		t.Errorf("快照版本号 %d 与代码里的 ConfigVersion %d 不一致。\n"+
			"改了清洗规则就升 ConfigVersion，再跑：\n"+
			"  GEN_CONFIG_SNAPSHOT=1 go test ./internal/cfgmigrate/ -run TestConfigKeysSnapshot",
			snapshotVersion, ConfigVersion)
	}

	added, removed := diffKeys(want, snapshotKeys)
	if len(added) > 0 || len(removed) > 0 {
		t.Errorf("config.yaml 的字段集合与快照（版本 %d）不一致。\n"+
			"新增的键：\n  %s\n"+
			"消失的键：\n  %s\n\n"+
			"改了字段名或删了字段 = 老用户的 config.yaml 里还留着旧名字。\n"+
			"必须：1) 在 internal/cfgmigrate 的 Clean 里加一条规则把旧名搬走/删掉；\n"+
			"      2) 把 ConfigVersion 加一；\n"+
			"      3) 跑 GEN_CONFIG_SNAPSHOT=1 go test ./internal/cfgmigrate/ -run TestConfigKeysSnapshot 更新快照；\n"+
			"      4) 同步 docs/user-guide/configuration.md 里 config_version 的值。\n"+
			"只加字段、不动旧名字的话，直接跑第 3 步即可。",
			snapshotVersion,
			joinOrNone(added), joinOrNone(removed))
	}

	// 配置手册里 config_version 那一行必须跟着版本号走。
	docRaw, err := os.ReadFile(configReferencePath)
	if err != nil {
		t.Fatalf("read %s: %v", configReferencePath, err)
	}
	docVersion, ok := documentedConfigVersion(string(docRaw))
	if !ok {
		t.Errorf("%s 里找不到 config_version 那一行；补一行（默认值写当前版本号 %d）",
			configReferencePath, ConfigVersion)
	} else if docVersion != ConfigVersion {
		t.Errorf("%s 写的 config_version 是 %d，代码里是 %d；升版本号要一起改文档",
			configReferencePath, docVersion, ConfigVersion)
	}
}

// documentedConfigVersion 从配置手册里抠出 config_version 那一行的默认值。
func documentedConfigVersion(doc string) (int, bool) {
	for _, line := range strings.Split(doc, "\n") {
		trimmed := strings.TrimSpace(line)
		if !strings.HasPrefix(trimmed, "| `config_version`") {
			continue
		}
		cells := strings.Split(trimmed, "|")
		if len(cells) < 3 {
			return 0, false
		}
		cell := strings.TrimSpace(strings.Trim(cells[2], "` "))
		n, err := strconv.Atoi(cell)
		if err != nil {
			return 0, false
		}
		return n, true
	}
	return 0, false
}

// diffKeys 返回 want 里有而 have 里没有的（added），以及反过来（removed）。
func diffKeys(want, have []string) (added, removed []string) {
	wantSet := make(map[string]bool, len(want))
	for _, k := range want {
		wantSet[k] = true
	}
	haveSet := make(map[string]bool, len(have))
	for _, k := range have {
		haveSet[k] = true
	}
	for _, k := range want {
		if !haveSet[k] {
			added = append(added, k)
		}
	}
	for _, k := range have {
		if !wantSet[k] {
			removed = append(removed, k)
		}
	}
	sort.Strings(added)
	sort.Strings(removed)
	return added, removed
}

func joinOrNone(list []string) string {
	if len(list) == 0 {
		return "（无）"
	}
	return strings.Join(list, "\n  ")
}

// TestConfigKeysSnapshot_Generator 是快照的生成器，平时 skip。
//
// 两道闸：
//   - 消失了键（改名/删除）而 ConfigVersion 没升 → 直接失败，不改写快照。
//     删/改字段必须先在 Clean 里加清洗规则并升版本号，绕不过去。
//   - 只新增字段（老配置里没有这个键，ApplyDefaults 会补默认值）→ 允许重生成，
//     不需要升版本号。
func TestConfigKeysSnapshot_Generator(t *testing.T) {
	if os.Getenv("GEN_CONFIG_SNAPSHOT") == "" {
		t.Skip("set GEN_CONFIG_SNAPSHOT=1 to regenerate testdata/config_keys.txt")
	}
	keys := currentConfigKeys()

	snapshotVersion, snapshotKeys, ok := readConfigKeysSnapshot(t)
	if ok {
		added, removed := diffKeys(keys, snapshotKeys)
		if len(removed) > 0 && snapshotVersion == ConfigVersion {
			t.Fatalf("字段集合里有 %d 个键消失了，但 ConfigVersion 还是 %d。\n"+
				"删/改字段名要先在 internal/cfgmigrate 的 Clean 里加规则把旧名搬走或删掉，"+
				"再把 ConfigVersion 加一，然后重跑生成器。\n消失：%v\n新增：%v",
				len(removed), ConfigVersion, removed, added)
		}
	}
	writeConfigKeysSnapshot(t, keys)
	t.Logf("wrote %s (version %d, %d keys)", configKeysSnapshotPath, ConfigVersion, len(keys))
}
