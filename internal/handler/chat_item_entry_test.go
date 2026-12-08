package handler

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"clawbench/internal/model"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// 应用条目（Kind == "item"）是唯一一种"没有 Path、却带着图片路径"的附件。
// 这两个方向都必须钉住：
//   - 不校验标题/正文（它们不是路径，走 os.Stat 会让整条消息 404）；
//   - 图片必须只收平台自己分配的上传文件，否则应用能把项目里任意文件塞进对话。
func TestValidatedItemEntry(t *testing.T) {
	base := t.TempDir()
	uploads := filepath.Join(base, ".clawbench", "uploads")
	require.NoError(t, os.MkdirAll(uploads, 0o755))
	uploadName := strings.Repeat("a", 64) + ".png"
	require.NoError(t, os.WriteFile(filepath.Join(uploads, uploadName), []byte("png"), 0o600))

	t.Run("文字条目不需要任何路径", func(t *testing.T) {
		rec := httptest.NewRecorder()
		entry, ok := validatedItemEntry(rec, httptest.NewRequest(http.MethodPost, "/api/ai/chat", http.NoBody), base, model.FileEntry{
			Kind: "item", Title: " 把导出功能补上 ", Subtitle: "待办 · 未完成", Text: "待办 #12",
		})
		require.True(t, ok, "a text-only item must validate: its title is not a path")
		assert.Equal(t, "item", entry.Kind)
		assert.Equal(t, "把导出功能补上", entry.Title)
		assert.Empty(t, entry.Images)
	})

	t.Run("来源应用随条目保留（点卡片要回到那个应用）", func(t *testing.T) {
		rec := httptest.NewRecorder()
		entry, ok := validatedItemEntry(rec, httptest.NewRequest(http.MethodPost, "/api/ai/chat", http.NoBody), base, model.FileEntry{
			Kind: "item", Title: "把导出功能补上", AppID: " todo-app ",
		})
		require.True(t, ok)
		assert.Equal(t, "todo-app", entry.AppID, "首尾空白要去掉：它会被持久化并拿来匹配页签")
	})

	t.Run("来源应用里的控制字符被拒（会被持久化并渲染）", func(t *testing.T) {
		rec := httptest.NewRecorder()
		entry, ok := validatedItemEntry(rec, httptest.NewRequest(http.MethodPost, "/api/ai/chat", http.NoBody), base, model.FileEntry{
			Kind: "item", Title: "x", AppID: "todo\x00app",
		})
		require.True(t, ok)
		assert.Empty(t, entry.AppID)
	})

	t.Run("上传图片被解析成项目里的绝对路径", func(t *testing.T) {
		rec := httptest.NewRecorder()
		entry, ok := validatedItemEntry(rec, httptest.NewRequest(http.MethodPost, "/api/ai/chat", http.NoBody), base, model.FileEntry{
			Kind: "item", Title: "带图待办", Images: []string{".clawbench/uploads/" + uploadName, ".clawbench/uploads/" + uploadName},
		})
		require.True(t, ok)
		// 重复的图片只留一份：同一张图被拖两次不该在 prompt 里出现两行。
		assert.Equal(t, []string{filepath.Join(uploads, uploadName)}, entry.Images)
	})

	t.Run("空条目被拒绝", func(t *testing.T) {
		rec := httptest.NewRecorder()
		_, ok := validatedItemEntry(rec, httptest.NewRequest(http.MethodPost, "/api/ai/chat", http.NoBody), base, model.FileEntry{
			Kind: "item", Title: "   ",
		})
		assert.False(t, ok)
		assert.Equal(t, http.StatusBadRequest, rec.Code)
	})

	t.Run("项目里的任意文件不能当条目的图片", func(t *testing.T) {
		require.NoError(t, os.WriteFile(filepath.Join(base, "go.mod"), []byte("module x"), 0o600))
		rec := httptest.NewRecorder()
		_, ok := validatedItemEntry(rec, httptest.NewRequest(http.MethodPost, "/api/ai/chat", http.NoBody), base, model.FileEntry{
			Kind: "item", Title: "带图待办", Images: []string{"go.mod"},
		})
		assert.False(t, ok, "only platform uploads may travel inside an item")
		assert.Equal(t, http.StatusForbidden, rec.Code)
	})

	t.Run("图片数量有上限", func(t *testing.T) {
		rec := httptest.NewRecorder()
		images := make([]string, appItemMaxImages+1)
		for i := range images {
			images[i] = ".clawbench/uploads/" + uploadName
		}
		_, ok := validatedItemEntry(rec, httptest.NewRequest(http.MethodPost, "/api/ai/chat", http.NoBody), base, model.FileEntry{
			Kind: "item", Title: "图太多", Images: images,
		})
		assert.False(t, ok)
		assert.Equal(t, http.StatusBadRequest, rec.Code)
	})
}
