package com.clawbench.app;

import org.json.JSONArray;
import org.json.JSONObject;

import java.util.ArrayList;
import java.util.List;

/**
 * 「上次开着哪些标签」的存/读（会话恢复）。
 *
 * 抽成纯逻辑是为了能单测：这段以前写错过两次，而两次都是**不报错、只是下次
 * 打开时行为不对**：
 *  - 当前标签用数组下标记（`browser_active_tab`）→ 恢复时跳过一个不合法网址
 *    之后下标就对不上号，当前标签标错。现在每条自己带 `active` 标记。
 *  - 只认 http/https：`about:blank` 这种空白页存进去恢复出来是个空标签。
 */
final class BrowserTabs {

    private BrowserTabs() {
    }

    /** 存下来的一条。 */
    static final class Entry {
        final String url;
        final String title;
        final boolean active;
        /** 站点图标（data URL；空 = 还没有，用首字母占位）。会话恢复 / 最近关闭都存它。 */
        final String favicon;

        Entry(String url, String title, boolean active) {
            this(url, title, active, "");
        }

        Entry(String url, String title, boolean active, String favicon) {
            this.url = url == null ? "" : url;
            this.title = title == null ? "" : title;
            this.active = active;
            this.favicon = BrowserFavicon.clean(favicon);
        }
    }

    /** 把标签表写成 JSON（只留能恢复的，最多 max 个）。 */
    static String serialize(List<Entry> entries, int max) {
        JSONArray arr = new JSONArray();
        if (entries != null) {
            for (Entry e : entries) {
                if (e == null || !EmbeddedBrowser.isAllowedUrl(e.url)) continue;
                try {
                    JSONObject o = new JSONObject();
                    o.put("url", e.url);
                    o.put("title", e.title);
                    o.put("active", e.active);
                    if (!e.favicon.isEmpty()) o.put("favicon", e.favicon);
                    arr.put(o);
                } catch (Exception ignored) {
                    // 字段都是基本类型，不该发生。
                }
                if (arr.length() >= max) break;
            }
        }
        return arr.toString();
    }

    /** 读回标签表；坏数据跳过，不抛。 */
    static List<Entry> parse(String raw, int max) {
        List<Entry> out = new ArrayList<>();
        if (raw == null || raw.isEmpty()) return out;
        try {
            JSONArray arr = new JSONArray(raw);
            for (int i = 0; i < arr.length() && out.size() < max; i++) {
                JSONObject o = arr.optJSONObject(i);
                if (o == null) continue;
                String url = o.optString("url", "");
                if (url.isEmpty() || !EmbeddedBrowser.isAllowedUrl(url)) continue;
                out.add(new Entry(url, o.optString("title", ""), o.optBoolean("active", false),
                        o.optString("favicon", "")));
            }
        } catch (Exception e) {
            AppLog.w("ClawBench-Browser", "BrowserTabs.parse failed", e);
        }
        return out;
    }
}
