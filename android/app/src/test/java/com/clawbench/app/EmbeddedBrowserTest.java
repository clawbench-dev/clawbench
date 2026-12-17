package com.clawbench.app;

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
}
