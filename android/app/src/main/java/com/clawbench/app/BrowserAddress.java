package com.clawbench.app;

/**
 * 地址栏输入 → 真正的网址，以及「该不该把它当搜索词」。
 *
 * 与前端 {@code web/src/utils/browserAddress.ts} 的 {@code normalizeAddressInput}
 * 是同一套口径（那边是桌面端的地址栏）：带协议原样用；带空格或不像网址按
 * 搜索词；本机/内网地址补 http；像域名补 https。安卓这边以前只有一句
 * 「没写 http:// 就补上」——用户输「天气」会被当成主机名，打开一个不存在的站。
 */
final class BrowserAddress {

    private BrowserAddress() {
    }

    /** 搜索用的引擎（与前端同一个：国内网络能直接打开，不需要代理）。 */
    static final String SEARCH_BASE_URL = "https://www.bing.com/search?q=";

    /** 本机 / 内网地址：默认走 http（这些机器上一般没有 https 证书）。 */
    private static final java.util.regex.Pattern LOCAL_HOST = java.util.regex.Pattern.compile(
            "^(localhost|127(?:\\.\\d{1,3}){3}|0\\.0\\.0\\.0|10(?:\\.\\d{1,3}){3}"
                    + "|192\\.168(?:\\.\\d{1,3}){2}|172\\.(?:1[6-9]|2\\d|3[01])(?:\\.\\d{1,3}){2}"
                    + "|\\[::1\\])(?::\\d+)?(?:[/?#].*)?$",
            java.util.regex.Pattern.CASE_INSENSITIVE);

    /** 带点的域名，可带端口与路径。 */
    private static final java.util.regex.Pattern HOST = java.util.regex.Pattern.compile(
            "^[^\\s/?#]+\\.[^\\s/?#]+(?::\\d+)?(?:[/?#].*)?$");

    /** 只有主机和端口，没有点（`myhost:8080`）。 */
    private static final java.util.regex.Pattern HOST_PORT = java.util.regex.Pattern.compile(
            "^[^\\s/?#]+:\\d+(?:[/?#].*)?$");

    /**
     * 把地址栏里的输入变成网址。
     *
     * 空输入返回空串（调用方据此跳过）。
     */
    static String normalize(String raw) {
        if (raw == null) return "";
        String text = raw.trim();
        if (text.isEmpty()) return "";
        if (text.matches("(?i)^https?://.*")) return text;
        if (text.matches(".*\\s.*")) return SEARCH_BASE_URL + encode(text);
        if (LOCAL_HOST.matcher(text).matches()) return "http://" + text;
        if (HOST.matcher(text).matches()) return "https://" + text;
        if (HOST_PORT.matcher(text).matches()) return "http://" + text;
        return SEARCH_BASE_URL + encode(text);
    }

    /** 是不是搜索网址（联想列表里那条「搜索」用它）。 */
    static String searchUrlFor(String query) {
        return SEARCH_BASE_URL + encode(query == null ? "" : query.trim());
    }

    private static String encode(String s) {
        try {
            return java.net.URLEncoder.encode(s, "UTF-8").replace("+", "%20");
        } catch (Exception e) {
            return s;
        }
    }
}
