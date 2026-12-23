//nolint:goconst // JSON 字段名是领域字符串，不是配置常量
package handler

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"

	"clawbench/internal/appagents"
	"clawbench/internal/apphost"
	"clawbench/internal/plugin/workflow"
)

// 安装入口不是应用能力：能力是应用调平台，方向相反。这里是登录用户在设置里给
// 平台装东西，所以不接应用令牌，也不进能力表——一条令牌能装应用，等于一个应用
// 能给自己提权。

// appInstallUploadSlack 是 multipart 头部与字段名的余量，避免一个正好等于上限
// 的包因为几十字节的头部被拒。
const appInstallUploadSlack = 1 << 20

// ServeAppInstall 装一个上传上来的应用：multipart，字段 `file`，内容是 zip。
func ServeAppInstall(w http.ResponseWriter, r *http.Request) {
	if !requireAppHost(w) {
		return
	}
	if !requireMethod(w, r, http.MethodPost) {
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, apphost.MaxInstallArchiveBytes+appInstallUploadSlack)
	file, header, err := r.FormFile("file")
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{
			strReqError: "missing file field, or the upload is not a form / larger than 50MB",
		})
		return
	}
	defer func() { _ = file.Close() }()

	if header.Size > apphost.MaxInstallArchiveBytes {
		writeJSON(w, http.StatusRequestEntityTooLarge, map[string]string{
			strReqError: "the archive is larger than 50MB",
		})
		return
	}

	// 先落到临时文件：解 zip 需要随机读（zip.Reader 要 ReaderAt），而请求体
	// 是一次性的流。临时文件在系统临时目录，不在应用目录里——解压失败时用户
	// 不会在应用列表里看到一个半成品。
	tmp, err := os.CreateTemp("", "clawbench-app-*.zip")
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{strReqError: err.Error()})
		return
	}
	tmpPath := tmp.Name()
	defer func() {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
	}()
	if _, copyErr := tmp.ReadFrom(file); copyErr != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{strReqError: "could not read the upload: " + copyErr.Error()})
		return
	}
	_ = tmp.Close()

	staged, err := appHost.Registry.StageArchive(tmpPath)
	if err != nil {
		writeInstallError(w, err)
		return
	}
	defer staged.Cleanup()
	commitAppInstall(w, r, staged)
}

// commitAppInstall 落位并写出上传安装的响应（ServeAppInstall 的出口）。
//
// 只是一个薄壳：真正的落位在 commitApp，市场安装走同一条路径，但要自己拼
// 响应形状（ok / version）。两边共用 commitApp 才不会出现「上传的路径修了、
// 市场的路径没修」这类分叉。
func commitAppInstall(w http.ResponseWriter, r *http.Request, staged *apphost.Staged) {
	name, replaced, err := commitApp(r.Context(), staged)
	if err != nil {
		// 升级时 agent 同步失败不算安装失败：目录已经换好，下次扫描会重试。
		var syncErr *agentSyncErr
		if errors.As(err, &syncErr) {
			slog.Warn("app upgrade: agents were not synced", "app", staged.ID, "error", syncErr.err)
			writeJSON(w, http.StatusOK, map[string]any{
				"id":             staged.ID,
				"name":           name,
				"kind":           staged.Kind,
				"replaced":       true,
				"agentSyncError": syncErr.err.Error(),
			})
			return
		}
		// 新装时 agent 建不出来（多半是清单里的专家和已有重名）：目录已回滚，
		// 按「给的东西不对」报 400；其余（磁盘、权限）才是 500。
		if isNewInstallAgentSync(err) {
			writeJSON(w, http.StatusBadRequest, map[string]string{strReqError: err.Error()})
			return
		}
		writeJSON(w, http.StatusInternalServerError, map[string]string{strReqError: err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"id":       staged.ID,
		"name":     name,
		"kind":     staged.Kind,
		"replaced": replaced,
	})
}

// agentSyncErr wraps a SyncApp failure during an UPGRADE: the directory is
// already committed, so this is a warning, not an install failure.
type agentSyncErr struct{ err error }

func (e *agentSyncErr) Error() string { return e.err.Error() }
func (e *agentSyncErr) Unwrap() error { return e.err }

// newInstallSyncErr marks a SyncApp failure on a NEW install: the app directory
// is rolled back and the caller reports 400 (the app's agents are the problem).
type newInstallSyncErr struct{ err error }

func (e *newInstallSyncErr) Error() string { return e.err.Error() }
func (e *newInstallSyncErr) Unwrap() error { return e.err }

func isNewInstallAgentSync(err error) bool {
	var e *newInstallSyncErr
	return errors.As(err, &e)
}

// commitApp 落位，并在覆盖前先停掉正在跑的旧版本。成功返回应用名与是否覆盖；
// 失败时已经按「新装回滚 / 升级保留」的规则处理过目录。
//
// 顺序和删除一致：先停进程，再换目录。反过来等于在一棵正在被执行的目录树上换
// 内容——进程还占着端口，平台却已经指向新目录，谁也说不清现在跑的是哪个。停不
// 下来不该挡安装（Stop 是幂等的，进程本来就可能没在跑），但要留一行日志。
func commitApp(ctx context.Context, staged *apphost.Staged) (string, bool, error) {
	if staged.Replaced && appHost.Supervisor != nil {
		if _, err := appHost.Supervisor.Stop(ctx, staged.ID); err != nil {
			slog.Warn("install: could not stop the previous copy", "app", staged.ID, "error", err)
		}
	}
	if err := staged.Commit(); err != nil {
		return "", false, err
	}

	// Materialize the agents the manifest declares. SyncAppOnInstall is the
	// authority on name collisions and the default AI, and a (re)install also
	// turns on every agent the app declares — disabled or not, whatever
	// disabled it. A new install that cannot create its agents is rolled back;
	// an upgrade keeps the new directory (the old one is already gone) and the
	// next app-list scan retries.
	if err := appagents.SyncAppOnInstall(appHost.Registry, staged.ID); err != nil {
		if !staged.Replaced {
			_ = appHost.Registry.Remove(staged.ID)
			return "", false, &newInstallSyncErr{err: err}
		}
		return staged.Name, true, &agentSyncErr{err: err}
	}
	// 应用自带的工作流同样在这里落库：图不合法（结构错误）时与智能体同样处理。
	if err := workflow.SyncApp(appHost.Registry, staged.ID); err != nil {
		if !staged.Replaced {
			_ = appHost.Registry.Remove(staged.ID)
			return "", false, &newInstallSyncErr{err: err}
		}
		return staged.Name, true, &agentSyncErr{err: err}
	}
	return staged.Name, staged.Replaced, nil
}

// writeInstallError 把安装失败分成"给的东西不对"和"服务端出错"两类。
//
// 分不清的后果是具体的：用户把压缩包选错了、忘了放 manifest，得到的是 500，
// 看起来像程序坏了；而真正的磁盘满/权限问题被报成 400，看起来像自己填错了。
func writeInstallError(w http.ResponseWriter, err error) {
	if errors.Is(err, apphost.ErrNotAnApp) {
		writeJSON(w, http.StatusBadRequest, map[string]string{strReqError: err.Error()})
		return
	}
	writeJSON(w, http.StatusInternalServerError, map[string]string{strReqError: err.Error()})
}
