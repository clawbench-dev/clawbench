package com.clawbench.app;

import org.junit.Test;
import org.junit.runner.RunWith;
import org.robolectric.RobolectricTestRunner;
import org.robolectric.annotation.Config;

import java.util.List;

import static org.junit.Assert.assertEquals;
import static org.junit.Assert.assertFalse;
import static org.junit.Assert.assertTrue;

/**
 * 浏览器的历史记录：序列化、去重、常用站点、地址栏联想。
 *
 * 这些都是**写错了不会报错、只会看起来不对**的地方：同一页看十遍不该有十条
 * 历史；常用站点要按访问次数排、同一 host 只算一个；联想里「搜索」那条永远
 * 排最后。用 Robolectric 是因为 hostOf 走 android.net.Uri。
 */
@RunWith(RobolectricTestRunner.class)
@Config(sdk = 28)
public class BrowserHistoryTest {

    @Test
    public void record_keepsTheNewestFirst() {
        BrowserHistory h = new BrowserHistory();
        h.record("https://a.test/", "A", 1);
        h.record("https://b.test/", "B", 2);
        List<BrowserHistory.Entry> all = h.all();
        assertEquals(2, all.size());
        assertEquals("https://b.test/", all.get(0).url);
        assertEquals("https://a.test/", all.get(1).url);
    }

    @Test
    public void record_dedupesByUrlAndUpdatesTitle() {
        BrowserHistory h = new BrowserHistory();
        for (int i = 0; i < 10; i++) h.record("https://a.test/", "A" + i, i);
        assertEquals(1, h.all().size());
        assertEquals("A9", h.all().get(0).title);
        assertEquals(9, h.all().get(0).visitedAt);
    }

    @Test
    public void record_ignoresNonHttpUrls() {
        BrowserHistory h = new BrowserHistory();
        h.record("file:///etc/passwd", "x", 1);
        h.record("javascript:alert(1)", "x", 1);
        h.record("about:blank", "x", 1);
        assertTrue(h.all().isEmpty());
    }

    @Test
    public void record_capsTheListAndDropsTheOldest() {
        BrowserHistory h = new BrowserHistory();
        for (int i = 0; i < 320; i++) h.record("https://a.test/" + i, "A" + i, i);
        assertEquals(BrowserHistory.MAX_ENTRIES, h.all().size());
        assertEquals("https://a.test/319", h.all().get(0).url);
    }

    @Test
    public void serialize_roundTripsAndSurvivesBadLines() {
        BrowserHistory h = new BrowserHistory();
        h.record("https://a.test/", "A", 1);
        h.record("https://b.test/", "B", 2);
        String raw = h.serialize();
        BrowserHistory back = BrowserHistory.parse(raw);
        assertEquals(2, back.all().size());
        assertEquals("https://b.test/", back.all().get(0).url);
        assertEquals("B", back.all().get(0).title);
        assertEquals(2, back.all().get(0).visitedAt);

        // 坏行跳过（时间戳不是数字 / 字段不够）。
        BrowserHistory broken = BrowserHistory.parse("nope\n1\tonly-two\n3\tC\thttps://c.test/");
        assertEquals(1, broken.all().size());
        assertEquals("https://c.test/", broken.all().get(0).url);
    }

    @Test
    public void serialize_replacesTabsAndNewlinesInTitles() {
        BrowserHistory h = new BrowserHistory();
        h.record("https://a.test/", "a\tb\nc", 1);
        BrowserHistory back = BrowserHistory.parse(h.serialize());
        assertEquals("a b c", back.all().get(0).title);
    }

    @Test
    public void favicon_roundTripsAndLateIconsCanBeFilledIn() {
        String icon = "data:image/png;base64,AAAA";
        BrowserHistory h = new BrowserHistory();
        h.record("https://a.test/", "A", 1, icon);
        // 行格式：④站点图标（第 4 段），老的三段行照样读得出。
        assertTrue(h.serialize().contains("\t" + icon));
        BrowserHistory back = BrowserHistory.parse(h.serialize());
        assertEquals(icon, back.all().get(0).favicon);

        // 图标晚到（记录时还没有）：补上去，常用站点也跟着带图标。
        BrowserHistory late = new BrowserHistory();
        late.record("https://b.test/", "B", 1);
        assertEquals("", late.all().get(0).favicon);
        assertTrue(late.setFavicon("https://b.test/", icon));
        assertEquals(icon, late.all().get(0).favicon);
        assertEquals(icon, late.topSites().get(0).favicon);
        // 同一条再补一次 = 没改（别每次都写偏好）。
        assertFalse(late.setFavicon("https://b.test/", icon));
    }

    @Test
    public void record_keepsTheExistingFaviconWhenTheNewVisitHasNone() {
        String icon = "data:image/png;base64,AAAA";
        BrowserHistory h = new BrowserHistory();
        h.record("https://a.test/", "A", 1, icon);
        h.record("https://a.test/", "A2", 2);
        assertEquals(icon, h.all().get(0).favicon);
    }

    @Test
    public void favicon_dropsJunkAndOverlongValuesInsteadOfStoringThem() {
        BrowserHistory h = new BrowserHistory();
        h.record("https://a.test/", "A", 1, "https://evil.test/icon.png");
        assertEquals("", h.all().get(0).favicon);
        StringBuilder huge = new StringBuilder("data:image/png;base64,");
        for (int i = 0; i < BrowserFavicon.MAX_LENGTH; i++) huge.append('A');
        h.record("https://b.test/", "B", 1, huge.toString());
        assertEquals("", h.all().get(0).favicon);
        h.record("https://c.test/", "C", 1, "data:image/png;base64,\tA");
        assertEquals("", h.all().get(0).favicon);
    }

    @Test
    public void topSites_rankByVisitsNotRecency() {
        BrowserHistory h = new BrowserHistory();
        h.record("https://often.test/1", "Often 1", 1);
        h.record("https://often.test/2", "Often 2", 2);
        h.record("https://often.test/3", "Often 3", 3);
        h.record("https://rare.test/", "Rare", 4);
        List<BrowserHistory.Site> sites = h.topSites();
        assertEquals("https://often.test/3", sites.get(0).url);
        assertEquals(3, sites.get(0).visits);
        assertEquals("https://rare.test/", sites.get(1).url);
    }

    @Test
    public void topSites_countOnePerHostAndKeepItsMostRecentPage() {
        BrowserHistory h = new BrowserHistory();
        h.record("https://a.test/old", "Old", 1);
        h.record("https://a.test/new", "New", 2);
        List<BrowserHistory.Site> sites = h.topSites();
        assertEquals(1, sites.size());
        assertEquals("https://a.test/new", sites.get(0).url);
        assertEquals(2, sites.get(0).visits);
    }

    @Test
    public void topSites_capTheNumberOfSites() {
        BrowserHistory h = new BrowserHistory();
        for (int i = 0; i < 20; i++) h.record("https://s" + i + ".test/", "S" + i, i);
        assertEquals(BrowserHistory.MAX_SITES, h.topSites().size());
    }

    @Test
    public void suggest_matchesTitleAndUrlAndEndsWithASearchRow() {
        BrowserHistory h = new BrowserHistory();
        h.record("https://github.com/a/b", "octocat/Hello-World", 1);
        List<BrowserHistory.Suggestion> out = h.suggest("github");
        assertEquals(2, out.size());
        assertFalse(out.get(0).search);
        assertEquals("https://github.com/a/b", out.get(0).url);
        assertTrue(out.get(1).search);
        assertEquals("github", out.get(1).url);
    }

    @Test
    public void suggest_matchesTheTitleToo() {
        BrowserHistory h = new BrowserHistory();
        h.record("https://x.test/1", "构建 · 接口说明", 1);
        List<BrowserHistory.Suggestion> out = h.suggest("接口");
        assertEquals("https://x.test/1", out.get(0).url);
    }

    @Test
    public void suggest_givesNothingForAnEmptyInput() {
        BrowserHistory h = new BrowserHistory();
        h.record("https://a.test/", "A", 1);
        assertTrue(h.suggest("   ").isEmpty());
        assertTrue(h.suggest(null).isEmpty());
    }

    @Test
    public void suggest_keepsTheSearchRowWhenHistoryIsFull() {
        BrowserHistory h = new BrowserHistory();
        for (int i = 0; i < 20; i++) h.record("https://a" + i + ".test/", "a" + i, i);
        List<BrowserHistory.Suggestion> out = h.suggest("a");
        assertEquals(BrowserHistory.MAX_SUGGESTIONS, out.size());
        assertTrue(out.get(out.size() - 1).search);
    }

    @Test
    public void removeAndClear() {
        BrowserHistory h = new BrowserHistory();
        h.record("https://a.test/", "A", 1);
        h.record("https://b.test/", "B", 2);
        h.remove("https://a.test/");
        assertEquals(1, h.all().size());
        h.clear();
        assertTrue(h.all().isEmpty());
    }

    @Test
    public void contains_and_hostOf() {
        BrowserHistory h = new BrowserHistory();
        h.record("https://a.test/x", "A", 1);
        assertTrue(h.contains("https://a.test/x"));
        assertFalse(h.contains("https://a.test/y"));
        assertEquals("a.test", BrowserHistory.hostOf("https://a.test/x"));
        assertEquals("", BrowserHistory.hostOf(""));
        assertEquals("", BrowserHistory.hostOf(null));
    }
}
