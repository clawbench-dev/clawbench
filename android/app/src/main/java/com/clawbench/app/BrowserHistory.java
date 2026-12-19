package com.clawbench.app;

import java.util.ArrayList;
import java.util.Collections;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;

/**
 * 浏览器的历史记录：只存「看过哪些页」，跨会话留着。
 *
 * 存成一行一行的 `时间戳\t标题\t网址` 放在 SharedPreferences 的一个字符串里——
 * 条数封顶（{@link #MAX_ENTRIES}）、去重按网址（同一页看十次只留最近一次），
 * 所以不需要数据库。读写都是纯逻辑，序列化/反序列化能单测。
 *
 * 这个类同时负责两件从历史里派生的东西（都要单测，都要一致）：
 *  - **常用站点**：新标签页上那一排（按访问次数排，最多 {@link #MAX_SITES} 个）；
 *  - **地址栏联想**：输入时下拉的历史匹配（标题或网址包含输入的内容）。
 */
final class BrowserHistory {

    /** 最多留多少条（再老的丢掉）。 */
    static final int MAX_ENTRIES = 300;
    /** 新标签页上最多摆几个常用站点。 */
    static final int MAX_SITES = 8;
    /** 地址栏联想最多给几条。 */
    static final int MAX_SUGGESTIONS = 6;

    /** 一条历史。 */
    static final class Entry {
        final String url;
        final String title;
        final long visitedAt;
        /**
         * 站点图标（data URL；空 = 还没有）。列表里没有图标时退回首字母占位——
         * 用户打开网页后站点图标已经拿到了，列表里只画首字母会显得「没加载出来」。
         */
        final String favicon;

        Entry(String url, String title, long visitedAt) {
            this(url, title, visitedAt, "");
        }

        Entry(String url, String title, long visitedAt, String favicon) {
            this.url = url == null ? "" : url;
            this.title = title == null ? "" : title;
            this.visitedAt = visitedAt;
            this.favicon = BrowserFavicon.clean(favicon);
        }
    }

    /** 一个新标签页上的常用站点。 */
    static final class Site {
        final String url;
        final String title;
        final int visits;
        /** 站点图标（data URL；空 = 用首字母占位）。 */
        final String favicon;

        Site(String url, String title, int visits) {
            this(url, title, visits, "");
        }

        Site(String url, String title, int visits, String favicon) {
            this.url = url;
            this.title = title;
            this.visits = visits;
            this.favicon = favicon == null ? "" : favicon;
        }
    }

    /** 地址栏下拉里的一条联想。 */
    static final class Suggestion {
        final String url;
        final String title;
        final boolean search;

        Suggestion(String url, String title, boolean search) {
            this.url = url;
            this.title = title;
            this.search = search;
        }
    }

    /** 最新的在前。 */
    private final List<Entry> entries = new ArrayList<>();

    /** 从序列化文本恢复（格式见 {@link #serialize()}）。坏行直接跳过。 */
    static BrowserHistory parse(String raw) {
        BrowserHistory h = new BrowserHistory();
        if (raw == null || raw.isEmpty()) return h;
        for (String line : raw.split("\n")) {
            if (line.isEmpty()) continue;
            // 第四段是站点图标（后加的）：老数据只有三段，照样能读。
            String[] parts = line.split("\t", 4);
            if (parts.length < 3) continue;
            long ts;
            try {
                ts = Long.parseLong(parts[0]);
            } catch (NumberFormatException e) {
                continue;
            }
            h.entries.add(new Entry(parts[2], parts[1], ts,
                    parts.length > 3 ? parts[3] : ""));
            if (h.entries.size() >= MAX_ENTRIES) break;
        }
        return h;
    }

    /** 序列化成一行一条（时间戳、标题、网址、站点图标，用制表符分隔）。 */
    String serialize() {
        StringBuilder sb = new StringBuilder();
        for (Entry e : entries) {
            if (sb.length() > 0) sb.append('\n');
            sb.append(e.visitedAt).append('\t')
                    .append(sanitize(e.title)).append('\t')
                    .append(sanitize(e.url)).append('\t')
                    .append(e.favicon);
        }
        return sb.toString();
    }

    /** 制表符和换行会破坏行格式，换成空格。 */
    private static String sanitize(String s) {
        if (s == null) return "";
        return s.replace('\t', ' ').replace('\n', ' ').replace('\r', ' ');
    }

    /**
     * 记一次访问。
     *
     * 同一个网址再访问一次是「提到最前面 + 更新标题与时间」，不是多一条——
     * 不然看十遍同一个页面历史里就有十条一样的。
     *
     * 图标：新的一条没带图标时沿用这条记录原来那个（页面刚加载完还没收到
     * 图标时记下的历史不该把已有图标擦掉）。
     */
    void record(String url, String title, long visitedAt) {
        record(url, title, visitedAt, "");
    }

    void record(String url, String title, long visitedAt, String favicon) {
        if (url == null || url.isEmpty()) return;
        if (!EmbeddedBrowser.isAllowedUrl(url)) return;
        String kept = BrowserFavicon.clean(favicon);
        for (Entry e : entries) {
            if (e.url.equals(url)) {
                if (kept.isEmpty()) kept = e.favicon;
                break;
            }
        }
        entries.removeIf(e -> e.url.equals(url));
        entries.add(0, new Entry(url, title, visitedAt, kept));
        while (entries.size() > MAX_ENTRIES) entries.remove(entries.size() - 1);
    }

    /**
     * 补上某条历史的站点图标（图标往往比页面标题晚到一点）。
     *
     * @return 改了没有（没改就别写偏好）
     */
    boolean setFavicon(String url, String favicon) {
        String clean = BrowserFavicon.clean(favicon);
        if (clean.isEmpty() || url == null) return false;
        for (int i = 0; i < entries.size(); i++) {
            Entry e = entries.get(i);
            if (!e.url.equals(url) || clean.equals(e.favicon)) continue;
            entries.set(i, new Entry(e.url, e.title, e.visitedAt, clean));
            return true;
        }
        return false;
    }

    /** 删掉一条（历史面板里点「×」）。 */
    void remove(String url) {
        entries.removeIf(e -> e.url.equals(url));
    }

    /** 清空全部。 */
    void clear() {
        entries.clear();
    }

    /** 全部历史，最新的在前。 */
    List<Entry> all() {
        return Collections.unmodifiableList(entries);
    }

    /** 这条网址看过没有（新标签页 / 测试用）。 */
    boolean contains(String url) {
        for (Entry e : entries) if (e.url.equals(url)) return true;
        return false;
    }

    /**
     * 常用站点：按访问次数排，次数相同看最近一次访问时间。
     *
     * 同一个站点（同一个 host）只算一个，取它最近访问的那一页——不然一个
     * github 下的十个页面会把整排占满。
     */
    List<Site> topSites() {
        Map<String, Site> byHost = new LinkedHashMap<>();
        Map<String, Integer> counts = new LinkedHashMap<>();
        for (Entry e : entries) {
            String host = hostOf(e.url);
            if (host.isEmpty()) continue;
            counts.merge(host, 1, Integer::sum);
            // 遍历是「最新在前」，所以每个 host 第一次遇到的就是最近那一页。
            if (!byHost.containsKey(host)) {
                byHost.put(host, new Site(e.url, e.title, 1, e.favicon));
            }
        }
        List<Site> sites = new ArrayList<>();
        for (Map.Entry<String, Site> e : byHost.entrySet()) {
            Site s = e.getValue();
            sites.add(new Site(s.url, s.title, counts.getOrDefault(e.getKey(), 1), s.favicon));
        }
        sites.sort((a, b) -> Integer.compare(b.visits, a.visits));
        if (sites.size() > MAX_SITES) sites = new ArrayList<>(sites.subList(0, MAX_SITES));
        return sites;
    }

    /** 最近访问（新标签页下面那一列），最多 {@code limit} 条。 */
    List<Entry> recent(int limit) {
        if (limit <= 0) return Collections.emptyList();
        return entries.size() <= limit
                ? Collections.unmodifiableList(entries)
                : Collections.unmodifiableList(entries.subList(0, limit));
    }

    /**
     * 地址栏联想：输入里包含在标题或网址里的历史，外加一条「搜索」。
     *
     * 搜索那一条永远排在最后：用户输的东西也可能就是他要搜的词，而历史命中
     * 更可能是他想要的。输入为空时不给联想。
     */
    List<Suggestion> suggest(String input) {
        List<Suggestion> out = new ArrayList<>();
        String q = input == null ? "" : input.trim().toLowerCase();
        if (q.isEmpty()) return out;
        for (Entry e : entries) {
            String title = e.title == null ? "" : e.title;
            String url = e.url == null ? "" : e.url;
            if (url.toLowerCase().contains(q) || title.toLowerCase().contains(q)) {
                out.add(new Suggestion(url, title.isEmpty() ? url : title, false));
                if (out.size() >= MAX_SUGGESTIONS - 1) break;
            }
        }
        out.add(new Suggestion(q, q, true));
        return out;
    }

    /** 网址的 host（取不到返回空串）。 */
    static String hostOf(String url) {
        if (url == null || url.isEmpty()) return "";
        try {
            android.net.Uri u = android.net.Uri.parse(url);
            String host = u.getHost();
            return host == null ? "" : host;
        } catch (Exception e) {
            return "";
        }
    }
}
