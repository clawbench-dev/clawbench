package com.clawbench.app;

import android.webkit.WebView;

import java.lang.ref.WeakReference;

/**
 * 前端 WebView 的登记处：原生要往前端页面里送东西（浏览器命令的结果、状态、
 * 浏览器页开关）时，交给这里登记的那个 WebView。
 *
 * 以前这些回调挂在 `MainActivity.instance` 这个可变静态单例上：它一旦为 null
 * （Activity 被系统回收、或另一个实例的 `onDestroy` 把它清了），`BrowserActivity`
 * 的结果就送不出去——前端那个等待的 Promise 永远等不到，AI 的命令只能等满
 * 30 秒超时。2026-12-21 21:31 的日志里那行
 * `dispatchBrowserResult: no main activity to deliver a1` 就是它。
 *
 * 现在登记的是「正在收前端 JS 调用的那个 WebView」本身（弱引用），注销时比对
 * 实例：**旧实例的销毁不会把新实例刚登记的那个清掉**。调用方拿到 null 就是
 * 现在没有前端页面在收，直接什么都不做。
 */
final class FrontendBridge {

    private static final String TAG = "ClawBench-Bridge";

    private static WeakReference<WebView> webViewRef;

    private FrontendBridge() {}

    /** 登记前端 WebView（`MainActivity.setupWebView` 里调）。 */
    static synchronized void register(WebView wv) {
        webViewRef = wv == null ? null : new WeakReference<>(wv);
    }

    /**
     * 注销前端 WebView（`MainActivity.destroyWebView` 里调）。
     *
     * 只注销自己那一个：传具体那个 WebView，跟当前登记的不是同一个就什么也不做。
     */
    static synchronized void unregister(WebView wv) {
        if (wv == null) return;
        if (webViewRef != null && webViewRef.get() == wv) webViewRef = null;
    }

    /** 现在登记着的那个前端 WebView（没有就是 null）。 */
    private static synchronized WebView current() {
        return webViewRef == null ? null : webViewRef.get();
    }

    /** 把一段脚本送到前端页面里跑；没有前端页面时什么也不做。 */
    private static void evalJs(String script) {
        WebView wv = current();
        if (wv == null) return;
        // WebView 是 View：evaluateJavascript 要在它自己的线程（主线程）上跑。
        wv.post(() -> {
            try {
                wv.evaluateJavascript(script, null);
            } catch (Exception e) {
                AppLog.d(TAG, "evalJs failed", e);
            }
        });
    }

    /**
     * 把一次异步请求（执行脚本 / 截图）的结果交回前端。
     *
     * 前端按 reqId 找到那个还在等的 Promise：原生到 JS 只有 `evaluateJavascript`
     * 这一条路，没法直接 resolve 一个 Promise，所以约定一个全局函数
     * `window.__clawbenchBrowserResult(reqId, payload)`，由前端建好。
     */
    static void dispatchBrowserResult(String reqId, String payloadJson) {
        if (reqId == null) return;
        evalJs("if (typeof window.__clawbenchBrowserResult === 'function')"
                + " window.__clawbenchBrowserResult(" + MainActivity.jsString(reqId) + ", "
                + (payloadJson == null ? "{}" : payloadJson) + ")");
    }

    /** 把嵌入浏览器的状态推给前端（`browser_state` 事件）。 */
    static void dispatchBrowserState(String stateJson) {
        evalJs("window.dispatchEvent(new CustomEvent('browser_state', { detail: "
                + (stateJson == null ? "{}" : stateJson) + " }))");
    }

    /**
     * 原生浏览器页面开 / 关了（`browser_page_state` 事件）。
     *
     * 前端据此认领或释放这台设备的「开着浏览器页签」——认领的唯一判据就是
     * 这一页还活着（见 `useBrowserPanel.installAndroidBrowserChannel`）。
     */
    static void dispatchBrowserPageState(boolean open) {
        evalJs("window.dispatchEvent(new CustomEvent('browser_page_state',"
                + " { detail: { open: " + open + " } }))");
    }
}
