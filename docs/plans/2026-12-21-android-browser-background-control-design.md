# 安卓浏览器页在后台时 AI 也能操作：认领时机 / 结果回传 / 网页暂停

日期：2026-12-21
状态：已实现
关联：`docs/spec/features/client-browser.md`、`docs/spec/client/android-integration.md`、`android/app/src/main/java/com/clawbench/app/{BrowserActivity,MainActivity,FrontendBridge}.java`、`web/src/composables/useBrowserPanel.ts`、`web/src/utils/clawbenchNative.ts`

## 一、现象与证据

App 开着（主界面在聊天页），浏览器页（`BrowserActivity`）退在后面。AI 调 `browser_*` 操作不了，把浏览器页呼到前台才动。

2026-12-21 21:31 的实测日志（`~/.clawbench/logs/client.log` + `clawbench-2026-12-21.log`）：

| 时刻 | 日志 | 含义 |
|---|---|---|
| 21:31:13 | `browser: 等待客户端执行 name=tabs client_id=d7a49104…` | 手机已被服务端当成「开着浏览器页签」 |
| 21:31:16 | `browser: 客户端执行失败 err=notReady` | 浏览器页根本没开，命令落空 |
| 21:31:27 | `MainActivity: onPause` + `visibilitychange → hidden, but the app is still in front (browser page) — keeping the socket` | 用户把浏览器页呼到前台；WS 保住了（这条已经对） |
| 21:31:31 | `new_tab` → `21:31:34` 成功 | 浏览器页在前台时命令能跑 |
| 21:31:44 | `browser: 等待客户端执行 name=snapshot` | |
| 21:31:47 | `ClawBench-Browser: dispatchBrowserResult: no main activity to deliver a1` | **结果送不回前端**（`MainActivity.instance` 是 null） |
| 21:32:14 | `/api/browser/exec status=409 duration=30.001s` | 前端那个 Promise 永远等不到，超时 |

另外 18:40 的两次 `notReady` 同样是「App 刚启动、浏览器页没开，却已经认领」造成的。

对应三个根因：

1. **认领时机错**：安卓的认领装在主界面启动时（`installAndroidBrowserChannel`），跟浏览器页开没开无关。
2. **结果回传挂在 `MainActivity.instance` 这个可变静态单例上**：它一旦为 null（或被另一个实例的 `onDestroy` 无条件清掉），`BrowserActivity` 的结果就丢，前端只能干等 30 秒超时。注：日志里 21:31:47 之前没有 `onDestroy` 记录——`MainActivity.onDestroy` 现在根本不打日志，这个诊断缺口本身也要补。
3. **浏览器页退到后面就把网页视图暂停了**：`BrowserActivity.onPause → pauseWebView() → view.onPause()`。被主界面盖住时网页在系统眼里不可见：定时器降频、`requestAnimationFrame` 停摆，截图是 `view.draw(canvas)` 画的，这种情况下可能画空白/画到旧帧。

## 二、改动一：认领跟着浏览器页走

**原则**：这台设备在服务端「有浏览器页签」的唯一判据 = `BrowserActivity` 这个实例活着（有标签）。没开就是没开，AI 选中它时由服务端走已有的「请客户端开页签」流程（`browser_open_tab` → `openPage()` → 页打开 → 认领）。

### 代码位置

| 文件 | 位置 | 改什么 |
|---|---|---|
| `web/src/composables/useBrowserPanel.ts` | `installAndroidBrowserChannel`（1017–1050），关键行 1042–1044 | 去掉「装了就无条件认领」。改成读原生答案 `isBrowserPageOpen()`，并监听原生推来的 `browser_page_state` 事件 |
| `web/src/utils/clawbenchNative.ts` | 626 行 `openBrowserPage?()` 旁边 | 声明新可选桥成员 `isBrowserPageOpen?(): boolean` |
| `android/.../MainActivity.java` | `WebAppInterface`（`openBrowserPage()` 4948 行旁） | 新增 `@JavascriptInterface public boolean isBrowserPageOpen()`，返回 `currentBrowserPage() != null`（已有私有方法，4628 行） |
| `android/.../BrowserActivity.java` | `onCreate` 651 行（`currentPage = this` 之后）、`onDestroy` 746 行（`currentPage = null` 之后） | 推 `browser_page_state` 事件给主界面 WebView |
| `android/.../FrontendBridge.java`（新文件，见改动二） | — | 提供 `dispatchBrowserPageState(boolean open)` |

### 前端新逻辑（`installAndroidBrowserChannel`）

```ts
const pageOpen = (): boolean => {
  try { return getNative()?.isBrowserPageOpen?.() === true } catch { return false }
}
const syncClaim = (): void => {
  if (pageOpen()) void claimBrowser()
  else if (claimed.value) releaseBrowser()
}
// 安装时对齐一次（主界面重建后浏览器页可能还活着）
syncClaim()
// 浏览器页开/关：原生推事件
window.addEventListener('browser_page_state', syncClaim)
// 重连后补认领：只在浏览器页还开着时补
window.addEventListener('clawbench-reconnect', syncClaim)
```

要点：

- **不做老壳兼容**：`isBrowserPageOpen` 不存在就当作「没开」→ 不认领。APK 与前端同包发布（`build.sh --android` 会把 APK 嵌进二进制），不存在只升一边。
- `browser_open_tab` 那条路不变：`openPage()` 打开浏览器页 → `onCreate` 推事件 → 认领。8 秒 `ClaimWait` 里完成没问题（页创建到认领约 1–2 秒）。
- 服务端 `ws.OnClientDisconnected → broker.Release` 兜底不变：主界面 WebView 一死，WS 断，认领自动清。所以「主界面被杀、浏览器页还活着」时 AI 也不会往空气里发命令；用户回到主界面重新加载后 `syncClaim()` 会把认领补回来。
- 需要同步改的测试：
  - `web/src/composables/__tests__/useBrowserPanel.test.ts` 的 `installAndroidBrowserChannel` 两条（272–299）：装一个假原生 `isBrowserPageOpen`，改为断言「没开页不认领 / 开了页认领 / 事件开了就认领、关了释放」。
  - `web/src/components/browser/__tests__/browserTabStrip.css.test.ts` 210–216 行那条正则钉着旧写法 `if (!claimed.value) return void claimBrowser()`，要跟着新规则改。
  - `web/src/utils/__tests__/clawbenchNativeHostContract.test.ts` 加一条：`isBrowserPageOpen` 必须被桥接。

## 三、改动二：结果回传去单例（前端 WebView 登记处）

**原则**：谁在接收前端 JS 调用，就登记那个 WebView 实例本身；「交给谁」不再经过 `MainActivity.instance` 这种会被任意实例改写/清空的静态引用。

### 新文件 `android/app/src/main/java/com/clawbench/app/FrontendBridge.java`

一个很薄的静态登记处（同包可见，`final class`）：

```java
final class FrontendBridge {
    private static WeakReference<WebView> webViewRef;

    static synchronized void register(WebView wv) { webViewRef = wv == null ? null : new WeakReference<>(wv); }

    /** 只注销自己：旧实例的销毁不能把新实例刚登记的 WebView 清掉。 */
    static synchronized void unregister(WebView wv) {
        if (wv != null && webViewRef != null && webViewRef.get() == wv) webViewRef = null;
    }

    private static WebView current() { synchronized (FrontendBridge.class) { return webViewRef == null ? null : webViewRef.get(); } }

    private static void evalJs(String script) {
        WebView wv = current();
        if (wv == null) return;
        wv.post(() -> {                       // WebView 是 View：post 回主线程
            try { wv.evaluateJavascript(script, null); }
            catch (Exception e) { AppLog.d(TAG, "evalJs failed", e); }
        });
    }

    static void dispatchBrowserResult(String reqId, String payloadJson) {
        evalJs("if (typeof window.__clawbenchBrowserResult === 'function')"
             + " window.__clawbenchBrowserResult(" + MainActivity.jsString(reqId) + ", "
             + (payloadJson == null ? "{}" : payloadJson) + ")");
    }

    static void dispatchBrowserState(String stateJson) {
        evalJs("window.dispatchEvent(new CustomEvent('browser_state', { detail: " + stateJson + " }))");
    }

    static void dispatchBrowserPageState(boolean open) {
        evalJs("window.dispatchEvent(new CustomEvent('browser_page_state', { detail: { open: " + open + " } }))");
    }
}
```

### 接线

| 文件 | 位置 | 改什么 |
|---|---|---|
| `MainActivity.java` | `setupWebView()` 954 行（`BackgroundService.updateWebViewRef(webView)` 旁） | `FrontendBridge.register(webView)` |
| `MainActivity.java` | `destroyWebView()` 3003 行 | `FrontendBridge.unregister(view)`（传具体那个 `view`，只清自己） |
| `MainActivity.java` | `dispatchBrowserState` 3223–3237、`dispatchBrowserResult` 3247–3263 | 方法体改为委托 `FrontendBridge`（`BrowserHost` 接口与 `EmbeddedBrowser` 不动） |
| `MainActivity.java` | `onDestroy()` 2946–2969：2967 行 `instance = null` | 改成 `if (instance == this) instance = null;`（抽一个包级静态 `clearInstanceIfSelf(MainActivity a)` 便于单测），并补一行 `AppLog.i(TAG, "MainActivity: onDestroy — instance cleared=" + …)`，补上「21:31:47 到底谁清的」这个诊断缺口 |
| `BrowserActivity.java` | `dispatchBrowserResult` 576–583 | 改为 `FrontendBridge.dispatchBrowserResult(reqId, payloadJson)`，不再读 `MainActivity.instance` |
| `BrowserActivity.java` | 3152 行 `markResumedFromBrowserPage` | **不动**：它只是「告诉主界面走轻量同步」的优化，主界面不在了本来就会整套重建，语义不变 |

注意：`MainActivity.dispatchBrowserResult` 原来带 `isFinishing() || isDestroyed()` 检查；改成登记处后由「注销时机」保证——`destroyWebView()` 在 `onDestroy` 里先于 `instance = null` 执行，注销后 `current()` 返回 null，`evalJs` 直接 no-op。

### 测试

- 新增 `android/app/src/test/java/com/clawbench/app/FrontendBridgeTest.java`：
  - 登记 mock WebView（把 `post(Runnable)` stub 成同步执行）→ `dispatchBrowserResult` 调 `evaluateJavascript`，脚本里含 `__clawbenchBrowserResult`、reqId（含转义）与 payload。
  - 另一个 WebView 调 `unregister` 不会清掉已登记的那个（「旧实例销毁误清」正是这次要杜绝的）。
  - 登记后注销同一个 → `dispatchBrowserResult` 不再调 `evaluateJavascript`。
- 新增 `MainActivityInstanceTest`（或并入现有 `WebViewLifecycleTest`）：`clearInstanceIfSelf` 只在 `instance == 参数` 时清空。
- 源码守卫（放 `BrowserActivityChromeMobileTest` 或新测试）：`BrowserActivity.java` 的 `dispatchBrowserResult` 里不许再出现 `MainActivity.instance`。

## 四、改动三：只要 App 还在前台就不暂停网页视图

**原则**：网页视图只在「整个 App 都不在前台」时暂停。用户在浏览器页 ↔ 主界面之间来回切是正常用法（回聊天界面看 AI 干活），这时网页必须继续跑。

### 为什么用 `onStop` 而不是 `onPause`

切页的顺序是 `BrowserActivity.onPause → MainActivity.onResume`，在 `onPause` 那一刻 `MainActivity.isForeground` 还是 false，判不出来；而 `onStop` 在 `MainActivity.onResume` 之后才到（A.onPause → B.onResume → A.onStop），此时 `MainActivity.isForeground`（`MainActivity.java:136`，`onResume` 置 true / `onPause` 置 false）已经是准确的答案。

### 代码位置（`BrowserActivity.java`）

- `onPause()` 719–726：**删掉** `pauseWebView()` 这一句，保留 `foreground = false; launching = false; persistTabs(); persistHistory();`。
- `onResume()` 729–736 不动（里面已经有 `resumeWebView()`，从 stopped 回来时一定会走到它）。
- 新增 `onStop()`（放在 `onResume` 之后）：

```java
/** 这一页退到后面时该不该暂停网页：只有整个 App 都不在前台才暂停。 */
boolean shouldPauseWebOnStop() {
    return !MainActivity.isForeground;
}

@Override
protected void onStop() {
    super.onStop();
    if (shouldPauseWebOnStop()) pauseWebView();
}
```

场景核对：

| 场景 | onStop 时 `MainActivity.isForeground` | 结果 |
|---|---|---|
| 浏览器页 → 返回主界面 | true（主界面已 onResume） | 不暂停，网页继续跑 |
| 浏览器页 → 按 Home / 切到别的 App / 锁屏 | false | 暂停（省电，与原行为一致） |
| 主界面 → 打开浏览器页 | —（主界面 onPause 只暂停它自己那个 WebView） | 网页正常运行 |
| 从后台回到浏览器页 | `onResume` → `resumeWebView()` | 恢复 |

### 不改的部分及理由

- `MainActivity.onPause` 里的 `pauseWebView()`（3045 行）**保持原样**：它暂停的是主界面那个 WebView，实测被暂停期间前端 JS 仍能接 `browser_command`、跑注入脚本、POST 结果（21:31:31–34 的成功记录）。只影响渲染。
- `MainActivity.isAppInForeground()`（4179–4181，`isForeground || BrowserActivity.isInForeground()`）不动，前端断连判定继续用它。

### 测试

`android/app/src/test/java/com/clawbench/app/WebViewLifecycleTest.java`：
- `browserActivity_shouldPauseWebOnStop_followsAppForeground`：`MainActivity.isForeground=false` → true；`true` → false。
- 源码守卫：`BrowserActivity.onPause` 里不再有 `pauseWebView()`，`onStop` 里有 `if (shouldPauseWebOnStop()) pauseWebView();`。
- 现有的 `browserActivity_pauseWebView_callsWebViewPauseOnly` / `resumeWebView` 两条不动（方法本身没变）。

## 五、验证

### 自动化（改完即跑）

```bash
# 前端（三个文件，几秒）
npx vitest run web/src/composables/__tests__/useBrowserPanel.test.ts \
  web/src/utils/__tests__/clawbenchNativeHostContract.test.ts \
  web/src/components/browser/__tests__/browserTabStrip.css.test.ts

# 安卓单测（只跑受影响的类，别跑全量）
cd android && ./gradlew testDebugUnitTest \
  --tests "com.clawbench.app.WebViewLifecycleTest" \
  --tests "com.clawbench.app.FrontendBridgeTest" \
  --tests "com.clawbench.app.BrowserActivityChromeMobileTest" \
  --tests "com.clawbench.app.MainActivityTunnelBridgeTest"

# 前端类型与构建（AGENTS：纯前端改动完成后必须构建）
npm run typecheck && npm run build

# 安卓包 + 服务端（APK 嵌进二进制，要走 build.sh）
./build.sh --android && ./build.sh --restart
```

### 真机验收清单（手机 + 服务端 `clawbench-*.log` 对照）

1. **没开浏览器页不认领**：冷启动 App，不开浏览器页。`GET /api/browser/clients` 里这台手机 `tab_open=false`；日志里没有 `browser: 认领`。
2. **AI 选中它自动开页**：AI `browser_use_client` 选手机 → `browser: 请客户端打开浏览器页签` → 浏览器页自己弹出 → `browser: 认领` → `browser_navigate` 成功（以前是 `notReady`）。
3. **回到聊天页仍能操作**：在浏览器页按返回回主界面，不呼出浏览器页，AI 调 `browser_snapshot` / `browser_click` / `browser_screenshot`。成功，且截图不是空白；日志里不再出现 `dispatchBrowserResult: no main activity to deliver`。`MainActivity: onPause` 后 `ClawBench-Browser` 里没有 WebView 暂停记录。
4. **关浏览器页释放认领**：浏览器页菜单「关闭」→ 日志 `/api/browser/release` → `clients` 里 `tab_open=false`。
5. **真退后台再回来**：Home 键 → WS 断开 → `ws: client disconnected`（服务端清认领）→ 回前台 → `browser: 认领` 自动补回（浏览器页还开着的情况下）。
6. **后台不被暂停**：Home 键（App 真退后台）后回浏览器页，网页仍正常渲染（`onStop` 暂停 → `onResume` 恢复）。

### 同步更新的文档

- `docs/spec/features/client-browser.md`：「认领的生命周期」那三条改成「= 浏览器页的生命周期」（安卓上由原生页面开关驱动）；安卓端那段补一句「被主界面盖住不暂停网页」。
- `docs/spec/client/android-integration.md`：JS Bridge 表加 `isBrowserPageOpen()` 一行；`browser_page_state` 事件说明。

## 六、风险与回滚

- **认领更严格了**：任何「浏览器页开着却没认领」的路径（比如原生推事件时主界面 WebView 还没加载完）都会让 AI 走到 `askOpenTab`（8 秒等待）。兜底：`clawbench-reconnect` 和通道安装时都会按 `isBrowserPageOpen()` 补一次。若真机遇到，先看日志有没有 `browser: 认领`。
- **`FrontendBridge` 与 `BackgroundService.webViewRef` 有重叠**（都拿弱引用指向主界面 WebView）：本次不合并——服务端那条是「服务回调页面」用，范围更大（端口映射、隧道），属于另一块；先不扩大改动面。
- **回滚**：三处彼此独立，任何一处可以单独 revert；改动都是新增/替换调用，不动协议、不动服务端、不动 openapi。
- **不在本次范围**：空白标签（还没有网页视图）时 `evalInTab` 直接回 `notReady`，文案没说明原因（建议以后改成「当前标签是空白页，先 browser_navigate」）。
