package com.clawbench.app;

/**
 * 站点图标（favicon）的清洗：存进历史 / 书签 / 最近关闭的是一条 data URL
 * （`data:image/png;base64,...`，见 BrowserActivity.onReceivedIcon）。
 *
 * 为什么不直接存：这些字符串跟记录一起塞在 SharedPreferences 里，一个畸形或
 * 超大值（比如整张截图的 base64）会把整份偏好撑大，下次启动读一遍就卡。
 * 只认 data:image/ 开头、封顶长度，存不下就不存——界面上退回首字母占位。
 */
final class BrowserFavicon {

    /** 一条图标最多留多少字符（32×32 的 favicon 的 data URL 一般 2KB 上下）。 */
    static final int MAX_LENGTH = 8192;

    private BrowserFavicon() {
    }

    /** 清洗一条图标值；不合规 / 太长返回空串（调用方据此退回字母占位）。 */
    static String clean(String favicon) {
        if (favicon == null) return "";
        String s = favicon.trim();
        if (s.isEmpty() || s.length() > MAX_LENGTH) return "";
        if (!s.startsWith("data:image/")) return "";
        if (s.indexOf(',') < 0) return "";
        // 制表符 / 换行会破坏历史那一行一条的格式。
        if (s.indexOf('\t') >= 0 || s.indexOf('\n') >= 0 || s.indexOf('\r') >= 0) return "";
        return s;
    }
}
