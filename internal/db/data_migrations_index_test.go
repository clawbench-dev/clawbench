package db

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

// shapeMigrations 是一份索引，索引最怕对着代码漂移。这里把「列出的函数必须
// 真实存在、而且 InitDB 所在的 schema_init.go 里确实调用了它」钉住，免得有
// 一天索引里躺着一个早就改名的函数。
func TestShapeMigrationIndexMatchesTheCode(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	var all strings.Builder
	var initBody string
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		body, readErr := os.ReadFile(f)
		if readErr != nil {
			t.Fatal(readErr)
		}
		all.Write(body)
		if f == "schema_init.go" {
			initBody = string(body)
		}
	}

	for _, m := range shapeMigrations {
		assert.NotEmpty(t, m.probe, "%s: probe must say how it decides", m.fn)
		assert.NotEmpty(t, m.reason, "%s: reason must say what it converts", m.fn)

		decl := regexp.MustCompile(`(?m)^func ` + regexp.QuoteMeta(m.fn) + `\(`)
		assert.True(t, decl.MatchString(all.String()),
			"shapeMigrations lists %s but no such function exists in package db", m.fn)

		call := regexp.MustCompile(`(?m)[^\w]` + regexp.QuoteMeta(m.fn) + `\(`)
		assert.True(t, call.MatchString(initBody),
			"%s is listed as a start-up migration but schema_init.go never calls it", m.fn)
	}
}

// 具名迁移的名单也不该重名：两个不同函数用同一个名字，第二个永远不会跑。
func TestNamedMigrationNamesAreUnique(t *testing.T) {
	seen := map[string]bool{}
	for _, m := range dataMigrations {
		assert.False(t, seen[m.name], "duplicate migration name %q", m.name)
		seen[m.name] = true
		assert.NotNil(t, m.run, "%s has no function", m.name)
	}
}
