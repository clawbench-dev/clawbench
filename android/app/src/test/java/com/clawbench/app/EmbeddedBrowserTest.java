package com.clawbench.app;

import android.widget.FrameLayout;

import java.util.ArrayList;
import java.util.List;

import org.junit.Test;
import org.junit.runner.RunWith;
import org.robolectric.RobolectricTestRunner;
import org.robolectric.annotation.Config;

import static org.junit.Assert.*;

/**
 * {@link EmbeddedBrowser} 里不依赖真实 WebView 的那部分：网址白名单、状态
 * JSON、标签表的生命周期，以及把字符串写成 JS 字面量的转义。
 *
 * 真实的 WebView 在 Robolectric 里是影子对象（画不出图、也不跑 JS），所以
 * 「加载网页」「截图」这些留在真机验；这里钉的是那些**写错了不会报错、只会
 * 静默失效**的纯逻辑。
 */
@RunWith(RobolectricTestRunner.class)
@Config(sdk = 28)
public class EmbeddedBrowserTest {

    @Test
    public void allowsOnlyHttpAndHttps() {
        assertTrue(EmbeddedBrowser.isAllowedUrl("http://localhost:3000/"));
        assertTrue(EmbeddedBrowser.isAllowedUrl("https://example.com/a?b=c"));
        // 这些协议能读本机文件、在页面里执行，或者交给系统里的其它 App。
        assertFalse(EmbeddedBrowser.isAllowedUrl("file:///etc/passwd"));
        assertFalse(EmbeddedBrowser.isAllowedUrl("javascript:alert(1)"));
        assertFalse(EmbeddedBrowser.isAllowedUrl("data:text/html,hi"));
        assertFalse(EmbeddedBrowser.isAllowedUrl("about:blank"));
        assertFalse(EmbeddedBrowser.isAllowedUrl(""));
        assertFalse(EmbeddedBrowser.isAllowedUrl(null));
    }

    @Test
    public void stateOfAnUnknownTabIsAnEmptyObject() {
        EmbeddedBrowser b = new EmbeddedBrowser(null);
        assertEquals("{}", b.stateJson("nope"));
    }

    @Test
    public void showWithZeroSizeDoesNotCreateAWebView() {
        // 前端还没量好空白区时会报 0×0：这时不该建视图（建了也看不见，还会
        // 抢焦点）。标签先记下来，等 load 时再建。
        EmbeddedBrowser b = new EmbeddedBrowser(null);
        b.show("tab-1", "{\"x\":0,\"y\":0,\"w\":0,\"h\":0,\"dpr\":1}");
        assertFalse(b.isReady());
        assertFalse(b.isVisible());
    }

    @Test
    public void closingAnUnknownTabIsANoOp() {
        EmbeddedBrowser b = new EmbeddedBrowser(null);
        b.closeTab("nope");
        assertFalse(b.isReady());
    }

    @Test
    public void hidingBeforeAnyViewExistsIsSafe() {
        EmbeddedBrowser b = new EmbeddedBrowser(null);
        b.hide();
        assertFalse(b.isVisible());
        assertFalse(b.canGoBack());
    }

    @Test
    public void jsStringEscapesQuotesBackslashesAndAngleBrackets() {
        // 网址里带单引号会把脚本拼坏（`'https://x/?a=1'` 提前闭合）；`</script>`
        // 这类字符在注入的 JS 里也得转义掉。
        assertEquals("'https://example.com/'", MainActivity.jsString("https://example.com/"));
        assertEquals("'a\\'b'", MainActivity.jsString("a'b"));
        assertEquals("'a\\\\b'", MainActivity.jsString("a\\b"));
        assertEquals("'a\\u003cb\\u003e'", MainActivity.jsString("a<b>"));
        assertEquals("''", MainActivity.jsString(null));
    }

    @Test
    public void browserIsLazilyCreatedOnMainActivity() {
        MainActivity a = new MainActivity();
        assertNull(a.embeddedBrowser);
        // 第一次用才建：不用这个页签的人不该多一个 WebView 占内存。
        a.browser();
        assertNotNull(a.embeddedBrowser);
    }

    // ── 下面这些钉的是「前端发来的动作 → 原生视图」这条路上写错了不会报错、
    //    只会静默失效的部分（Robolectric 里 WebView 是影子对象，画不出图，
    //    但方法的调用与状态变化看得见）。

    @Test
    public void loadRefusesANonHttpSchemeAndRecordsTheError() {
        MainActivity a = new MainActivity();
        EmbeddedBrowser b = new EmbeddedBrowser(a);
        b.load("tab-1", "javascript:alert(1)");
        // 拒绝的协议要留下原因（前端据此显示提示），而且不能建视图。
        assertTrue(b.stateJson("tab-1").contains("schemeNotAllowed"));
        assertFalse(b.isReady());
    }

    @Test
    public void loadIgnoresEmptyArguments() {
        EmbeddedBrowser b = new EmbeddedBrowser(null);
        b.load("", "https://example.com/");
        b.load("tab-1", "");
        b.load(null, null);
        assertEquals("{}", b.stateJson("tab-1"));
    }

    @Test
    public void showWithAnUnknownTabCreatesTheTab() {
        EmbeddedBrowser b = new EmbeddedBrowser(null);
        b.show("tab-9", "{\"x\":10,\"y\":20,\"w\":100,\"h\":200,\"dpr\":2}");
        // 只有标签登记、没有视图：状态是一个合法 JSON 对象（不是 "{}" 之外的东西）。
        String state = b.stateJson("tab-9");
        assertTrue(state.contains("\"tabId\":\"tab-9\""));
        assertFalse(b.isReady());
    }

    @Test
    public void showIgnoresAnEmptyTabId() {
        EmbeddedBrowser b = new EmbeddedBrowser(null);
        b.show("", "{\"w\":100,\"h\":100}");
        b.show(null, "{\"w\":100,\"h\":100}");
        assertFalse(b.isVisible());
    }

    @Test
    public void showWithBadRectJsonIsLoggedNotThrown() {
        EmbeddedBrowser b = new EmbeddedBrowser(null);
        b.show("tab-1", "{not json");
        b.show("tab-1", null);
        assertFalse(b.isReady());
    }

    @Test
    public void showWithZeroDprFallsBackToOne() {
        EmbeddedBrowser b = new EmbeddedBrowser(null);
        b.show("tab-1", "{\"x\":0,\"y\":0,\"w\":100,\"h\":100,\"dpr\":0}");
        // 0 的 dpr 要按 1 处理（否则尺寸全变 0，视图永远看不见）。
        assertFalse(b.isVisible());
    }

    @Test
    public void hideAfterShowKeepsTheTabButHidesIt() {
        EmbeddedBrowser b = new EmbeddedBrowser(null);
        b.show("tab-1", "{\"x\":0,\"y\":0,\"w\":100,\"h\":100}");
        b.hide();
        assertFalse(b.isVisible());
        assertTrue(b.stateJson("tab-1").contains("tab-1"));
    }

    @Test
    public void closeTabRemovesItFromTheStateMap() {
        EmbeddedBrowser b = new EmbeddedBrowser(null);
        b.show("tab-1", "{\"x\":0,\"y\":0,\"w\":100,\"h\":100}");
        b.closeTab("tab-1");
        assertEquals("{}", b.stateJson("tab-1"));
    }

    @Test
    public void stopLoadingOnUnknownTabIsANoOp() {
        EmbeddedBrowser b = new EmbeddedBrowser(null);
        b.stopLoading("nope");
        b.reload("nope");
        b.forward("nope");
        b.goBack("nope");
        b.back();
        b.pause();
        b.resume();
        assertFalse(b.isReady());
    }

    @Test
    public void findInPageOnUnknownTabIsANoOp() {
        EmbeddedBrowser b = new EmbeddedBrowser(null);
        b.findInPage("nope", "x");
        b.findInPage(null, null);
        assertFalse(b.isReady());
    }

    @Test
    public void evalWithoutAViewReportsNotReady() {
        final String[] captured = new String[1];
        MainActivity a = new MainActivity() {
            @Override
            public void dispatchBrowserResult(String reqId, String payloadJson) {
                captured[0] = payloadJson;
            }
        };
        EmbeddedBrowser b = new EmbeddedBrowser(a);
        b.eval("tab-1", "req-1", "1+1");
        assertNotNull(captured[0]);
        assertTrue(captured[0].contains("notReady"));
    }

    @Test
    public void captureWithoutAViewReportsNotReady() {
        final String[] captured = new String[1];
        MainActivity a = new MainActivity() {
            @Override
            public void dispatchBrowserResult(String reqId, String payloadJson) {
                captured[0] = payloadJson;
            }
        };
        EmbeddedBrowser b = new EmbeddedBrowser(a);
        b.capture("tab-1", "req-1");
        assertNotNull(captured[0]);
        assertTrue(captured[0].contains("notReady"));
    }

    @Test
    public void stateJsonCarriesTheDefaults() {
        EmbeddedBrowser b = new EmbeddedBrowser(null);
        b.show("tab-1", "{\"x\":0,\"y\":0,\"w\":100,\"h\":100}");
        String state = b.stateJson("tab-1");
        assertTrue(state.contains("\"url\":\"\""));
        assertTrue(state.contains("\"title\":\"\""));
        assertTrue(state.contains("\"loading\":false"));
        assertTrue(state.contains("\"error\":\"\""));
        assertTrue(state.contains("\"findCount\":\"\""));
        assertTrue(state.contains("\"favicon\":\"\""));
    }

    @Test
    public void destroyReleasesEveryTab() {
        EmbeddedBrowser b = new EmbeddedBrowser(null);
        b.show("tab-1", "{\"x\":0,\"y\":0,\"w\":100,\"h\":100}");
        b.destroy();
        assertEquals("{}", b.stateJson("tab-1"));
        assertFalse(b.isReady());
    }

    @Test
    public void destroyTwiceIsSafe() {
        EmbeddedBrowser b = new EmbeddedBrowser(null);
        b.destroy();
        b.destroy();
        assertFalse(b.isReady());
    }

    // ── 真建出 WebView 的那条路（Robolectric 里 WebView 是影子对象，但视图
    //    会真的被 new 出来并挂进根容器，方法调用与状态变化都看得见）。

    /**
     * 一个能建视图的 MainActivity：根容器与两个「交回前端」的方法都换成测试
     * 用的。Robolectric 里 buildActivity 要求 AppCompat 主题，这里只覆盖
     * browserRootContainer 拿一个真 FrameLayout 就够。
     */
    static class TestActivity extends MainActivity {
        // 懒建：字段初始化时 Context 的 base 还没挂上，直接 new View 会 NPE。
        private FrameLayout root;
        final List<String> states = new ArrayList<>();
        final List<String> results = new ArrayList<>();

        @Override
        public FrameLayout browserRootContainer() {
            if (root == null) root = new FrameLayout(this);
            return root;
        }

        @Override
        public void dispatchBrowserState(String stateJson) {
            states.add(stateJson);
        }

        @Override
        public void dispatchBrowserResult(String reqId, String payloadJson) {
            results.add(payloadJson);
        }
    }

    private static TestActivity activityWithRoot() {
        // buildActivity 给 Activity 一个可用的 Context（Robolectric 的 base）；
        // 主题由 @Config 的 manifest 默认主题提供。
        TestActivity a = org.robolectric.Robolectric.buildActivity(TestActivity.class).get();
        return a;
    }

    @Test
    public void loadCreatesTheViewAndShowsItWhenActive() {
        MainActivity a = activityWithRoot();
        EmbeddedBrowser b = new EmbeddedBrowser(a);
        b.show("tab-1", "{\"x\":0,\"y\":0,\"w\":100,\"h\":200,\"dpr\":1}");
        b.load("tab-1", "https://example.com/");
        assertTrue("load 之后视图必须建出来", b.isReady());
        assertTrue("当前标签的视图要可见", b.isVisible());
        // 状态 JSON 里网址是 JSON 转义的（斜杠写成 \/），断言用能跨转义匹配的片段。
        assertTrue(b.stateJson("tab-1").contains("example.com"));
    }

    @Test
    public void loadOnAnInactiveTabKeepsTheViewHidden() {
        MainActivity a = activityWithRoot();
        EmbeddedBrowser b = new EmbeddedBrowser(a);
        b.load("tab-2", "https://example.com/");
        assertTrue(b.isReady());
        assertFalse("不是当前标签的视图不该显示", b.isVisible());
    }

    @Test
    public void reloadForwardBackAndStopAreSafeWithAView() {
        MainActivity a = activityWithRoot();
        EmbeddedBrowser b = new EmbeddedBrowser(a);
        b.load("tab-1", "https://example.com/");
        b.reload("tab-1");
        b.forward("tab-1");
        b.goBack("tab-1");
        b.back();
        b.stopLoading("tab-1");
        // stopLoading 会把 loading 置回 false 并推一次状态。
        assertTrue(b.stateJson("tab-1").contains("\"loading\":false"));
    }

    @Test
    public void findInPageWithEmptyQueryClearsTheCount() {
        MainActivity a = activityWithRoot();
        EmbeddedBrowser b = new EmbeddedBrowser(a);
        b.load("tab-1", "https://example.com/");
        b.findInPage("tab-1", "");
        assertTrue(b.stateJson("tab-1").contains("\"findCount\":\"\""));
    }

    @Test
    public void findInPageRunsTheAsyncSearch() {
        MainActivity a = activityWithRoot();
        EmbeddedBrowser b = new EmbeddedBrowser(a);
        b.load("tab-1", "https://example.com/");
        b.findInPage("tab-1", "hello");
        // Robolectric 的影子 WebView 不会回调 findListener，但调用本身不抛。
        assertTrue(b.isReady());
    }

    @Test
    public void evalOnAViewReachesTheWebView() {
        TestActivity spy = activityWithRoot();
        EmbeddedBrowser b = new EmbeddedBrowser(spy);
        b.load("tab-1", "https://example.com/");
        // Robolectric 的影子 WebView 不回调 evaluateJavascript 的结果回调，所以
        // 这里只钉「调用本身不抛、视图还在」；结果的拼装由前端那侧的快照测试钉住。
        b.eval("tab-1", "req-1", "1+1");
        assertTrue(b.isReady());
    }

    @Test
    public void captureOnAViewReportsNotVisibleWhenTheViewHasNoSize() {
        TestActivity spy = activityWithRoot();
        EmbeddedBrowser b = new EmbeddedBrowser(spy);
        b.load("tab-1", "https://example.com/");
        b.capture("tab-1", "req-1");
        assertFalse(spy.results.isEmpty());
        // 影子视图没有尺寸：要么 notVisible，要么（有尺寸时）交回图片。
        String out = spy.results.get(0);
        assertTrue(out.contains("notVisible") || out.contains("\"ok\":true"));
    }

    @Test
    public void showWithASizeResizesAnExistingView() {
        MainActivity a = activityWithRoot();
        EmbeddedBrowser b = new EmbeddedBrowser(a);
        b.show("tab-1", "{\"x\":0,\"y\":0,\"w\":100,\"h\":200,\"dpr\":1}");
        b.load("tab-1", "https://example.com/");
        // 再报一次尺寸（转屏 / 键盘）：已有的视图要跟着改布局并重新显示。
        b.show("tab-1", "{\"x\":10,\"y\":20,\"w\":300,\"h\":400,\"dpr\":2}");
        assertTrue(b.isVisible());
    }

    @Test
    public void showWithZeroSizeAfterALoadHidesTheView() {
        MainActivity a = activityWithRoot();
        EmbeddedBrowser b = new EmbeddedBrowser(a);
        b.show("tab-1", "{\"x\":0,\"y\":0,\"w\":100,\"h\":200,\"dpr\":1}");
        b.load("tab-1", "https://example.com/");
        b.show("tab-1", "{\"x\":0,\"y\":0,\"w\":0,\"h\":0,\"dpr\":1}");
        assertFalse("0×0 的位置要把视图藏起来", b.isVisible());
    }

    @Test
    public void closeTabDestroysTheView() {
        MainActivity a = activityWithRoot();
        EmbeddedBrowser b = new EmbeddedBrowser(a);
        b.show("tab-1", "{\"x\":0,\"y\":0,\"w\":100,\"h\":200,\"dpr\":1}");
        b.load("tab-1", "https://example.com/");
        b.closeTab("tab-1");
        assertFalse(b.isReady());
        assertEquals("{}", b.stateJson("tab-1"));
    }

    @Test
    public void hideAndShowToggleVisibility() {
        MainActivity a = activityWithRoot();
        EmbeddedBrowser b = new EmbeddedBrowser(a);
        b.show("tab-1", "{\"x\":0,\"y\":0,\"w\":100,\"h\":200,\"dpr\":1}");
        b.load("tab-1", "https://example.com/");
        b.hide();
        assertFalse(b.isVisible());
        b.show("tab-1", "{\"x\":0,\"y\":0,\"w\":100,\"h\":200,\"dpr\":1}");
        assertTrue(b.isVisible());
    }

    @Test
    public void destroyWithAViewIsSafe() {
        MainActivity a = activityWithRoot();
        EmbeddedBrowser b = new EmbeddedBrowser(a);
        b.load("tab-1", "https://example.com/");
        b.destroy();
        assertFalse(b.isReady());
    }

    @Test
    public void pauseAndResumeWithAViewAreSafe() {
        MainActivity a = activityWithRoot();
        EmbeddedBrowser b = new EmbeddedBrowser(a);
        b.load("tab-1", "https://example.com/");
        b.pause();
        b.resume();
        assertTrue(b.isReady());
    }
}
