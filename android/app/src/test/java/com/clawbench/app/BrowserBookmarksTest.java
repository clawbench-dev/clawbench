package com.clawbench.app;

import org.junit.Test;
import org.junit.runner.RunWith;
import org.robolectric.RobolectricTestRunner;
import org.robolectric.annotation.Config;

import java.util.List;

import static org.junit.Assert.assertEquals;
import static org.junit.Assert.assertFalse;
import static org.junit.Assert.assertNull;
import static org.junit.Assert.assertTrue;

/**
 * 书签（「收藏本页」那只星标 + 菜单里的书签列表）。
 *
 * 这一段写错了不会报错，只会「点了星标，书签列表里没有」——所以钉死：
 * 切换（加点/取消）、同一网址只留一条、只收 http/https、封顶、坏数据不抛。
 */
@RunWith(RobolectricTestRunner.class)
@Config(sdk = 28)
public class BrowserBookmarksTest {

    @Test
    public void toggleAddsThenRemoves() {
        BrowserBookmarks b = new BrowserBookmarks();
        assertFalse(b.contains("https://a.test/"));
        assertTrue("第一次点星标是「加上」", b.toggle("https://a.test/", "A", 1));
        assertTrue(b.contains("https://a.test/"));
        assertFalse("再点一次是「取消」", b.toggle("https://a.test/", "A", 2));
        assertFalse(b.contains("https://a.test/"));
        assertTrue(b.all().isEmpty());
    }

    @Test
    public void bookmarksTheSameUrlOnceAndKeepsTheNewestFirst() {
        BrowserBookmarks b = new BrowserBookmarks();
        b.add("https://a.test/", "A1", 1);
        b.add("https://b.test/", "B", 2);
        b.add("https://a.test/", "A2", 3);
        List<BrowserBookmarks.Entry> all = b.all();
        assertEquals(2, all.size());
        assertEquals("https://a.test/", all.get(0).url);
        assertEquals("A2", all.get(0).title);
    }

    @Test
    public void refusesNonHttpUrls() {
        BrowserBookmarks b = new BrowserBookmarks();
        b.add("file:///etc/passwd", "x", 1);
        b.add("javascript:alert(1)", "x", 1);
        b.add("about:blank", "x", 1);
        assertTrue(b.all().isEmpty());
        assertFalse(b.toggle("file:///etc/passwd", "x", 1));
    }

    @Test
    public void roundTripsThroughJson() {
        BrowserBookmarks b = new BrowserBookmarks();
        b.add("https://a.test/", "A", 7);
        BrowserBookmarks back = BrowserBookmarks.parse(b.serialize());
        assertEquals(1, back.all().size());
        assertEquals("https://a.test/", back.all().get(0).url);
        assertEquals("A", back.all().get(0).title);
        assertEquals(7, back.all().get(0).addedAt);
    }

    @Test
    public void garbageIsIgnoredInsteadOfThrowing() {
        assertTrue(BrowserBookmarks.parse("not json").all().isEmpty());
        assertTrue(BrowserBookmarks.parse("{\"a\":1}").all().isEmpty());
        assertTrue(BrowserBookmarks.parse(null).all().isEmpty());
        assertTrue(BrowserBookmarks.parse("").all().isEmpty());
        // 坏行跳过，好的留着。
        String raw = "[{\"url\":\"https://a.test/\",\"title\":\"A\",\"addedAt\":1},"
                + "{\"url\":\"file:///x\",\"title\":\"bad\"},{\"nope\":1},null]";
        assertEquals(1, BrowserBookmarks.parse(raw).all().size());
    }

    @Test
    public void getReturnsTheEntryOrNull() {
        BrowserBookmarks b = new BrowserBookmarks();
        b.add("https://a.test/", "A", 1);
        assertEquals("A", b.get("https://a.test/").title);
        assertNull(b.get("https://b.test/"));
    }

    @Test
    public void capsTheNumberOfBookmarks() {
        BrowserBookmarks b = new BrowserBookmarks();
        for (int i = 0; i < BrowserBookmarks.MAX_ENTRIES + 10; i++) {
            b.add("https://a.test/" + i, "A" + i, i);
        }
        assertEquals(BrowserBookmarks.MAX_ENTRIES, b.all().size());
    }

    @Test
    public void clearEmptiesEverything() {
        BrowserBookmarks b = new BrowserBookmarks();
        b.add("https://a.test/", "A", 1);
        b.clear();
        assertTrue(b.all().isEmpty());
    }
}
