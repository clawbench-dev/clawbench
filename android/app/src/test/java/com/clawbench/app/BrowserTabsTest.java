package com.clawbench.app;

import org.junit.Test;
import org.junit.runner.RunWith;
import org.robolectric.RobolectricTestRunner;
import org.robolectric.annotation.Config;

import java.util.ArrayList;
import java.util.List;

import static org.junit.Assert.assertEquals;
import static org.junit.Assert.assertFalse;
import static org.junit.Assert.assertTrue;

/**
 * 会话恢复（上次开着哪些标签）的存/读。
 *
 * 这段写错过两次，两次都是**不报错、只是下次打开时行为不对**，所以钉死：
 *  - 当前标签必须靠每条自己的 active 标记认，不能靠数组下标（恢复时跳过一个
 *    不合法网址，下标就对不上号了）；
 *  - 只留 http/https（`about:blank` 存进去恢复出来是个空标签）；
 *  - 条数封顶；坏数据跳过不抛。
 */
@RunWith(RobolectricTestRunner.class)
@Config(sdk = 28)
public class BrowserTabsTest {

    private static BrowserTabs.Entry e(String url, String title, boolean active) {
        return new BrowserTabs.Entry(url, title, active);
    }

    @Test
    public void roundTripKeepsUrlTitleAndActiveFlag() {
        String raw = BrowserTabs.serialize(List.of(
                e("https://a.test/", "A", false),
                e("https://b.test/", "B", true)), 8);
        List<BrowserTabs.Entry> back = BrowserTabs.parse(raw, 8);
        assertEquals(2, back.size());
        assertEquals("https://a.test/", back.get(0).url);
        assertEquals("A", back.get(0).title);
        assertFalse(back.get(0).active);
        assertEquals("https://b.test/", back.get(1).url);
        assertTrue(back.get(1).active);
    }

    @Test
    public void roundTripKeepsFaviconToo() {
        String icon = "data:image/png;base64,AAAA";
        String raw = BrowserTabs.serialize(List.of(
                new BrowserTabs.Entry("https://a.test/", "A", true, icon),
                new BrowserTabs.Entry("https://b.test/", "B", false)), 8);
        List<BrowserTabs.Entry> back = BrowserTabs.parse(raw, 8);
        assertEquals(icon, back.get(0).favicon);
        assertEquals("", back.get(1).favicon);
    }

    @Test
    public void dropsBlankAndNonHttpTabs() {
        String raw = BrowserTabs.serialize(List.of(
                e("about:blank", "", false),
                e("file:///etc/passwd", "x", false),
                e("", "", false),
                e("https://a.test/", "A", true)), 8);
        List<BrowserTabs.Entry> back = BrowserTabs.parse(raw, 8);
        assertEquals(1, back.size());
        assertEquals("https://a.test/", back.get(0).url);
    }

    @Test
    public void capsTheNumberOfSavedTabs() {
        List<BrowserTabs.Entry> many = new ArrayList<>();
        for (int i = 0; i < 20; i++) many.add(e("https://s" + i + ".test/", "S" + i, i == 0));
        assertEquals(8, BrowserTabs.parse(BrowserTabs.serialize(many, 8), 8).size());
    }

    @Test
    public void theActiveFlagSurvivesSkippedEntries() {
        // 第二条不合法被跳过——当前标签是第三条，靠它自己的标记认出来，
        // 用数组下标就会错（旧写法就是这么错的）。
        String raw = BrowserTabs.serialize(List.of(
                e("https://a.test/", "A", false),
                e("https://b.test/", "B", true),
                e("about:blank", "", false),
                e("https://c.test/", "C", false)), 8);
        List<BrowserTabs.Entry> back = BrowserTabs.parse(raw, 8);
        assertEquals(3, back.size());
        assertEquals("https://b.test/", back.get(1).url);
        assertTrue(back.get(1).active);
    }

    @Test
    public void garbageIsIgnoredInsteadOfThrowing() {
        assertTrue(BrowserTabs.parse("not json", 8).isEmpty());
        assertTrue(BrowserTabs.parse("{\"a\":1}", 8).isEmpty());
        assertTrue(BrowserTabs.parse(null, 8).isEmpty());
        assertTrue(BrowserTabs.parse("", 8).isEmpty());
    }

    @Test
    public void serializeOfAnEmptyListIsAnEmptyArray() {
        assertEquals("[]", BrowserTabs.serialize(new ArrayList<>(), 8));
        assertEquals("[]", BrowserTabs.serialize(null, 8));
    }
}
