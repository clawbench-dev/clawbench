package com.clawbench.app;

import org.json.JSONArray;
import org.json.JSONObject;

import java.util.ArrayList;
import java.util.List;

/**
 * 书签（「收藏本页」那只星标 + 菜单里的「书签」列表）。
 *
 * 存成一条 JSON（偏好里），最多 {@link #MAX_ENTRIES} 条；同一网址只留一条
 * （再收藏一次是更新标题，不是多一条）。纯逻辑、可单测——这一段写错了不会
 * 报错，只会「点了星标，列表里没有」。
 */
final class BrowserBookmarks {

    static final int MAX_ENTRIES = 200;

    /** 一个书签。 */
    static final class Entry {
        final String url;
        final String title;
        final long addedAt;
        /** 站点图标（data URL；空 = 还没有，列表里用首字母占位）。 */
        final String favicon;

        Entry(String url, String title, long addedAt) {
            this(url, title, addedAt, "");
        }

        Entry(String url, String title, long addedAt, String favicon) {
            this.url = url == null ? "" : url;
            this.title = title == null ? "" : title;
            this.addedAt = addedAt;
            this.favicon = BrowserFavicon.clean(favicon);
        }
    }

    /** 最新的在前。 */
    private final List<Entry> entries = new ArrayList<>();

    /** 从存下来的 JSON 恢复（坏数据跳过，不抛）。 */
    static BrowserBookmarks parse(String raw) {
        BrowserBookmarks bookmarks = new BrowserBookmarks();
        if (raw == null || raw.isEmpty()) return bookmarks;
        try {
            JSONArray arr = new JSONArray(raw);
            for (int i = 0; i < arr.length() && bookmarks.entries.size() < MAX_ENTRIES; i++) {
                JSONObject o = arr.optJSONObject(i);
                if (o == null) continue;
                String url = o.optString("url", "");
                if (url.isEmpty() || !EmbeddedBrowser.isAllowedUrl(url)) continue;
                bookmarks.entries.add(new Entry(url, o.optString("title", ""),
                        o.optLong("addedAt", 0), o.optString("favicon", "")));
            }
        } catch (Exception e) {
            AppLog.w("ClawBench-Browser", "BrowserBookmarks.parse failed", e);
        }
        return bookmarks;
    }

    /** 写成 JSON（给偏好存）。 */
    String serialize() {
        JSONArray arr = new JSONArray();
        for (Entry e : entries) {
            try {
                JSONObject o = new JSONObject();
                o.put("url", e.url);
                o.put("title", e.title);
                o.put("addedAt", e.addedAt);
                if (!e.favicon.isEmpty()) o.put("favicon", e.favicon);
                arr.put(o);
            } catch (Exception ignored) {
                // 字段都是基本类型，不该发生。
            }
        }
        return arr.toString();
    }

    /**
     * 收藏 / 取消收藏（点星标就是这一下）。
     *
     * @return true = 这次是「加进书签」，false = 这次是「取消收藏」
     */
    boolean toggle(String url, String title, long now) {
        return toggle(url, title, now, "");
    }

    boolean toggle(String url, String title, long now, String favicon) {
        if (url == null || url.isEmpty() || !EmbeddedBrowser.isAllowedUrl(url)) return false;
        if (contains(url)) {
            remove(url);
            return false;
        }
        add(url, title, now, favicon);
        return true;
    }

    /** 加一条（同一网址已在书签里则更新标题并提到最前）。 */
    void add(String url, String title, long now) {
        add(url, title, now, "");
    }

    void add(String url, String title, long now, String favicon) {
        if (url == null || url.isEmpty() || !EmbeddedBrowser.isAllowedUrl(url)) return;
        String kept = BrowserFavicon.clean(favicon);
        for (Entry e : entries) {
            if (e.url.equals(url)) {
                if (kept.isEmpty()) kept = e.favicon;
                break;
            }
        }
        entries.removeIf(e -> e.url.equals(url));
        entries.add(0, new Entry(url, title, now, kept));
        while (entries.size() > MAX_ENTRIES) entries.remove(entries.size() - 1);
    }

    /**
     * 补上某个书签的站点图标（收藏时图标可能还没到，之后 onReceivedIcon 补）。
     *
     * @return 改了没有（没改就别写偏好）
     */
    boolean setFavicon(String url, String favicon) {
        String clean = BrowserFavicon.clean(favicon);
        if (clean.isEmpty() || url == null) return false;
        for (int i = 0; i < entries.size(); i++) {
            Entry e = entries.get(i);
            if (!e.url.equals(url) || clean.equals(e.favicon)) continue;
            entries.set(i, new Entry(e.url, e.title, e.addedAt, clean));
            return true;
        }
        return false;
    }

    /** 删一条。 */
    void remove(String url) {
        if (url == null) return;
        entries.removeIf(e -> e.url.equals(url));
    }

    /** 这个网址收藏了没有（星标是实心还是空心看它）。 */
    boolean contains(String url) {
        if (url == null || url.isEmpty()) return false;
        for (Entry e : entries) if (e.url.equals(url)) return true;
        return false;
    }

    /** 还在书签里的这一条（取标题用；没有返回 null）。 */
    Entry get(String url) {
        if (url == null) return null;
        for (Entry e : entries) if (e.url.equals(url)) return e;
        return null;
    }

    /** 全部书签，最新的在前。 */
    List<Entry> all() {
        return new ArrayList<>(entries);
    }

    void clear() {
        entries.clear();
    }
}
