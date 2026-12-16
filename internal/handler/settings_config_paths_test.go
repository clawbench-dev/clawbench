package handler

import (
	"os"
	"reflect"
	"regexp"
	"sort"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"clawbench/internal/model"
)

// TestPatchablePathsExistInConfig keeps the settings whitelist and the config
// file in step.
//
// PatchableConfigPaths decides which keys a PATCH may write into config.yaml,
// but nothing forces those keys to exist in model.Config. A typo — or a field
// that was renamed in the struct and not here — still answers 200 and still
// lands on disk, under a key nothing ever reads: the switch looks saved, the
// file grows an orphan line, and the value silently does nothing. The reverse
// drift (a real config field that can never be written from the UI) is fine
// and common — those are the "file only" settings.
func TestPatchablePathsExistInConfig(t *testing.T) {
	known := map[string]bool{}
	collectConfigTypePaths(reflect.TypeOf(model.Config{}), "", known)
	if len(known) < 50 {
		t.Fatalf("reflection produced %d config paths; the walker is broken", len(known))
	}

	var missing []string
	for path := range PatchableConfigPaths {
		if !known[path] {
			missing = append(missing, path)
		}
	}
	sort.Strings(missing)

	assert.Empty(t, missing,
		"these PATCHable paths do not exist in model.Config; the PATCH writes "+
			"config.yaml under a key nothing reads: %v", missing)
}

// TestHotReloadFieldsArePatchable guards the other direction: a path listed as
// hot-reloadable but not writable is dead weight, and it hides the fact that
// the field it names was removed.
func TestHotReloadFieldsArePatchable(t *testing.T) {
	var orphans []string
	for path := range hotReloadFields {
		// IsPatchablePath，不是 PatchableConfigPaths：功能字段（tasks.enabled
		// 这类）由 internal/plugin/config 声明，只看核心表会把它们全判成孤儿。
		if !IsPatchablePath(path) {
			orphans = append(orphans, path)
		}
	}
	sort.Strings(orphans)

	assert.Empty(t, orphans,
		"these paths are marked hot-reloadable but are not PATCHable; either "+
			"the field was removed or the whitelist entry is missing: %v", orphans)
}

// TestSelfImproveSettingsPageKeysArePatchable guards the wiring between the
// settings page and the PATCH whitelist.
//
// The page writes the WHOLE self_improve block on every change, so a single
// key it renders that is not patchable makes every row on the page answer 400
// forbidden_field — including rows whose own key is fine. That is exactly what
// happened when history_keep_versions / history_keep_days were removed from the
// config: the rows stayed on the page and the whole panel became unsaveable.
//
// The scan is textual on purpose (a Go test cannot import TypeScript); only
// literal `setting-key="self_improve.…"` values are checked — the other rows
// bind a variable.
func TestSelfImproveSettingsPageKeysArePatchable(t *testing.T) {
	const page = "../../web/src/components/settings/SelfImproveSetting.vue"
	src, err := os.ReadFile(page)
	require.NoError(t, err, "the settings page must be readable from internal/handler")

	re := regexp.MustCompile(`setting-key="(self_improve\.[a-z_]+)"`)
	matches := re.FindAllStringSubmatch(string(src), -1)
	require.NotEmpty(t, matches, "no self_improve row found — the scan is broken")

	for _, m := range matches {
		assert.Truef(t, IsPatchablePath(m[1]),
			"%s binds %q but the PATCH whitelist rejects it: saving ANY row on this page "+
				"answers 400 forbidden_field (the page sends the whole block)", page, m[1])
	}
}

// collectConfigTypePaths records every dotted yaml path in a type tree, both
// leaves and the containers on the way to them (mcp.servers is a list of
// structs and is itself a whitelisted path).
func collectConfigTypePaths(t reflect.Type, prefix string, out map[string]bool) {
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
			collectConfigTypePaths(field.Type, joinConfigPath(prefix, tag), out)
		}
	case reflect.Slice, reflect.Array:
		collectConfigTypePaths(t.Elem(), prefix, out)
	case reflect.Map:
		collectConfigTypePaths(t.Elem(), prefix, out)
	}
	if prefix != "" {
		out[prefix] = true
	}
}

func joinConfigPath(prefix, key string) string {
	if prefix == "" {
		return key
	}
	return prefix + "." + key
}
