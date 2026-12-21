package com.clawbench.app;

import android.webkit.WebView;

import org.junit.After;
import org.junit.Before;
import org.junit.Test;

import static org.junit.Assert.assertFalse;
import static org.junit.Assert.assertTrue;
import static org.mockito.ArgumentMatchers.any;
import static org.mockito.ArgumentMatchers.anyString;
import static org.mockito.ArgumentMatchers.contains;
import static org.mockito.Mockito.doAnswer;
import static org.mockito.Mockito.mock;
import static org.mockito.Mockito.never;
import static org.mockito.Mockito.verify;

/**
 * 前端 WebView 登记处（{@link FrontendBridge}）的测试。
 *
 * 它替代了「读 MainActivity.instance 这个可变静态单例」那条路：实例被回收、
 * 或被另一个实例的 onDestroy 清掉之后，浏览器命令的结果就送不出去，前端那个
 * 等结果的 Promise 永远不 resolve，AI 的命令只能等满 30 秒超时（2026-12-21
 * 21:31 的日志里那行 `dispatchBrowserResult: no main activity to deliver a1`）。
 */
public class FrontendBridgeTest {

    @Before
    public void setUp() {
        FrontendBridge.register(null);
    }

    @After
    public void tearDown() {
        FrontendBridge.register(null);
    }

    /** 一个会把 post() 同步执行的假 WebView（真 WebView 是 View，要回主线程）。 */
    private WebView fakeWebView() {
        WebView wv = mock(WebView.class);
        doAnswer(inv -> {
            Runnable r = inv.getArgument(0);
            if (r != null) r.run();
            return true;
        }).when(wv).post(any(Runnable.class));
        return wv;
    }

    @Test
    public void dispatchBrowserResult_reachesTheRegisteredWebView() {
        WebView wv = fakeWebView();
        FrontendBridge.register(wv);

        FrontendBridge.dispatchBrowserResult("a1", "{\"ok\":true}");

        verify(wv).evaluateJavascript(
                contains("window.__clawbenchBrowserResult("), any());
        verify(wv).evaluateJavascript(contains("a1"), any());
        verify(wv).evaluateJavascript(contains("{\"ok\":true}"), any());
    }

    @Test
    public void dispatchBrowserResult_escapesTheReqId() {
        WebView wv = fakeWebView();
        FrontendBridge.register(wv);

        FrontendBridge.dispatchBrowserResult("a'b", "{}");

        // jsString 把单引号转义成 \'，reqId 不会把脚本拼坏。
        verify(wv).evaluateJavascript(contains("a\\'b"), any());
    }

    @Test
    public void dispatchBrowserResult_doesNothingWithoutARegisteredWebView() {
        // 没有前端页面在收：什么也不做，不能抛。
        FrontendBridge.dispatchBrowserResult("a1", "{}");
    }

    @Test
    public void dispatchBrowserResult_stopsAfterUnregister() {
        WebView wv = fakeWebView();
        FrontendBridge.register(wv);
        FrontendBridge.unregister(wv);

        FrontendBridge.dispatchBrowserResult("a1", "{}");

        verify(wv, never()).evaluateJavascript(anyString(), any());
    }

    /**
     * 旧实例销毁时不能把新实例刚登记的那个清掉——这正是「无条件 instance = null」
     * 那个老毛病在登记处的翻版。
     */
    @Test
    public void unregisterOfAnotherWebView_doesNotClearTheRegisteredOne() {
        WebView live = fakeWebView();
        WebView old = fakeWebView();
        FrontendBridge.register(live);

        FrontendBridge.unregister(old);

        FrontendBridge.dispatchBrowserResult("a1", "{}");
        verify(live).evaluateJavascript(contains("__clawbenchBrowserResult"), any());
    }

    @Test
    public void dispatchBrowserState_reachesTheRegisteredWebView() {
        WebView wv = fakeWebView();
        FrontendBridge.register(wv);

        FrontendBridge.dispatchBrowserState("{\"url\":\"https://a.test/\"}");

        verify(wv).evaluateJavascript(contains("browser_state"), any());
        verify(wv).evaluateJavascript(contains("https://a.test/"), any());
    }

    @Test
    public void dispatchBrowserPageState_reportsOpenAndClosed() {
        WebView wv = fakeWebView();
        FrontendBridge.register(wv);

        FrontendBridge.dispatchBrowserPageState(true);
        verify(wv).evaluateJavascript(contains("browser_page_state"), any());
        verify(wv).evaluateJavascript(contains("open: true"), any());

        FrontendBridge.dispatchBrowserPageState(false);
        verify(wv).evaluateJavascript(contains("open: false"), any());
    }

    /**
     * 源码守卫：`BrowserActivity` 的结果回传不许再读 `MainActivity.instance`。
     */
    @Test
    public void browserActivity_doesNotRouteResultsThroughMainActivityInstance() throws Exception {
        String src = readJavaSource("BrowserActivity.java");
        int start = src.indexOf("void dispatchBrowserResult(String reqId, String payloadJson)");
        assertTrue("BrowserActivity 里找不到 dispatchBrowserResult", start >= 0);
        String body = src.substring(start, Math.min(src.length(), start + 500));
        assertFalse("结果回传不许再读 MainActivity.instance",
                body.contains("MainActivity.instance"));
        assertTrue("要交给 FrontendBridge 那个登记处",
                body.contains("FrontendBridge.dispatchBrowserResult("));
    }

    /** 读一个主源码文件（单测从 app 目录跑，也可能从仓库根跑）。 */
    private static String readJavaSource(String name) throws Exception {
        java.io.File f = new java.io.File("app/src/main/java/com/clawbench/app/" + name);
        if (!f.exists()) f = new java.io.File("../app/src/main/java/com/clawbench/app/" + name);
        try (java.io.FileInputStream in = new java.io.FileInputStream(f)) {
            byte[] buf = new byte[(int) f.length()];
            int n = in.read(buf);
            return new String(buf, 0, n, java.nio.charset.StandardCharsets.UTF_8);
        }
    }
}
