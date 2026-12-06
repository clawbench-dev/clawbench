package handler

import (
	"net/http"
	"os"
	"path/filepath"

	"clawbench/internal/gitignore"
)

const (
	// appFileListDefaultLimit 是一次返回的条目上限。一个项目根目录下完全可能
	// 有 node_modules 这种几万项的目录：JSON 太大既撑爆桥，页面也渲染不动。
	// 500 条在 100KB 上下，是“能一眼看完”和“不用分页”之间的折中。
	appFileListDefaultLimit = 500
	// appFileListMaxLimit 是调用方能申请的上限。再大就该分页了，而不是让一次
	// 代发把主页面内存撑住。
	appFileListMaxLimit = 1000
)

// serveProjectFileList 列 projectPath 下的一层目录，写成 JSON 响应。
func serveProjectFileList(w http.ResponseWriter, projectPath, dirPath string, limit int) {
	baseAbs, err := filepath.Abs(projectPath)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{strReqError: "cannot resolve project path"})
		return
	}

	abs, ok := safeProjectPath(baseAbs, dirPath)
	if !ok {
		writeJSON(w, http.StatusForbidden, map[string]string{strReqError: "path escapes the project"})
		return
	}
	entries, err := os.ReadDir(abs)
	if err != nil {
		if os.IsNotExist(err) {
			writeJSON(w, http.StatusNotFound, map[string]string{strReqError: "directory not found"})
			return
		}
		writeJSON(w, http.StatusBadRequest, map[string]string{strReqError: "cannot read directory"})
		return
	}

	within := func(path string) bool { return isPathUnderBase(path, baseAbs) }
	items := buildDirEntries(abs, entries, within, gitignore.ForDir(abs))
	if items == nil {
		// 空目录也要给 []，否则 JSON 里是 null，页面得为“没有条目”多写一个分支。
		items = []DirEntry{}
	}

	if limit <= 0 {
		limit = appFileListDefaultLimit
	}
	if limit > appFileListMaxLimit {
		limit = appFileListMaxLimit
	}
	// 截断必须在 buildDirEntries 排序之后：它是先分类（目录在前）再按名字排的，
	// 排序前切会得到一个随机的子集，界面上表现为“刷新一次换一批文件”。
	total := len(items)
	truncated := total > limit
	if truncated {
		items = items[:limit]
	}

	// 越界符号链接的 Target 是服务器上的绝对路径。文件管理器需要它来“跳到
	// 外部目录”，但应用页面是外来者，没有理由知道服务器的目录结构：保留
	// symlink/broken 标记（看得见、进不去），把 Target 清掉。
	for i := range items {
		if items[i].Symlink {
			items[i].Target = ""
		}
	}

	rel, parent := projectDirMeta(baseAbs, abs)
	writeJSON(w, http.StatusOK, map[string]any{
		jsonPath:      rel,
		jsonParent:    parent,
		jsonItems:     items,
		jsonTotal:     total,
		jsonTruncated: truncated,
	})
}
