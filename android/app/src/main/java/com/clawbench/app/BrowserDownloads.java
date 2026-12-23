package com.clawbench.app;

import android.app.DownloadManager;
import android.content.Context;
import android.net.Uri;
import android.os.Environment;
import android.webkit.CookieManager;

/**
 * 浏览器页面里的下载：把一次下载交给系统 DownloadManager。
 *
 * 为什么要有这个类：以前浏览器页面**没有装下载监听**（{@code setDownloadListener}），
 * 点网页里的下载链接什么都不会发生——既不下载也不提示。装上监听之后还需要两件
 * 事：带上网页的 Cookie（不然要登录的文件下下来是 401 的页面），以及从
 * {@code Content-Disposition} 里取一个像样的文件名。
 *
 * 文件名解析是纯函数（不碰 Android API），所以能单测。
 */
final class BrowserDownloads {

    private BrowserDownloads() {
    }

    /**
     * 一次下载的文件名（已清洗）。
     *
     * 优先级：{@code Content-Disposition} 里的 filename → 网址路径最后一段 →
     * 兜底 "download"。网址里的查询串和锚点要先剥掉，不然文件名会带一长串
     * {@code ?a=1&b=2}。
     *
     * **必须清洗**：这个名字是对方站点给的，`filename="../x"` 会拼出
     * `ClawBench/../x`（写到别处去），带路径分隔符的名字也拼不出文件。
     * 清洗规则与 {@code MainActivity} 里那条（文件管理器下载）一致。
     */
    static String fileNameFrom(String url, String contentDisposition) {
        return sanitize(rawFileNameFrom(url, contentDisposition));
    }

    /** 取原始文件名（不清洗，只给 {@link #fileNameFrom} 用）。 */
    static String rawFileNameFrom(String url, String contentDisposition) {
        if (contentDisposition != null && !contentDisposition.isEmpty()) {
            String name = parseContentDispositionFilename(contentDisposition);
            if (name != null && !name.isEmpty()) return name;
        }
        String decoded = url == null ? "" : Uri.decode(url);
        int queryIdx = decoded.indexOf('?');
        if (queryIdx >= 0) decoded = decoded.substring(0, queryIdx);
        int fragmentIdx = decoded.indexOf('#');
        if (fragmentIdx >= 0) decoded = decoded.substring(0, fragmentIdx);
        int lastSlash = decoded.lastIndexOf('/');
        if (lastSlash >= 0 && lastSlash < decoded.length() - 1) {
            String tail = decoded.substring(lastSlash + 1);
            if (!tail.isEmpty()) return tail;
        }
        return "download";
    }

    /**
     * 把文件名洗成能安全拼进 {@code ClawBench/} 的样子。
     *
     * 路径分隔符与 Windows 的非法字符换成下划线；`..` 单独处理（只靠换分隔符
     * 挡不住 `..` 本身，但 `..` 没有分隔符就只是名字，拼不出路径）；超长的
     * 截到 200 字（文件系统上限 255 字节，中文名会占 3 字节）。
     */
    static String sanitize(String name) {
        if (name == null) return "download";
        String safe = name.replaceAll("[\\\\/:*?\"<>|]", "_").trim();
        if (safe.isEmpty() || safe.equals(".") || safe.equals("..")) return "download";
        if (safe.length() > 200) safe = safe.substring(0, 200);
        return safe;
    }

    /** 从 Content-Disposition 里取文件名（先 filename*=，再 filename=）。 */
    static String parseContentDispositionFilename(String contentDisposition) {
        if (contentDisposition == null) return null;
        java.util.regex.Matcher extMatcher = java.util.regex.Pattern.compile(
                "filename\\*\\s*=\\s*(?:UTF-8|utf-8)''(.+?)(?:\\s*;|$)")
                .matcher(contentDisposition);
        if (extMatcher.find()) {
            try {
                return java.net.URLDecoder.decode(extMatcher.group(1), "UTF-8");
            } catch (Exception ignored) {
                // 解不出来就走 filename=
            }
        }
        java.util.regex.Matcher matcher = java.util.regex.Pattern.compile(
                "filename\\s*=\\s*\"?([^\";]+)\"?")
                .matcher(contentDisposition);
        if (matcher.find()) {
            return matcher.group(1).trim();
        }
        return null;
    }

    /**
     * 把一次下载交给系统下载管理器。
     *
     * @return 是否成功入队（false 时调用方给一句提示，别静默失败）
     */
    static boolean enqueue(Context context, String url, String userAgent,
                           String contentDisposition, String mimeType, long contentLength) {
        if (context == null || url == null || url.isEmpty()) return false;
        try {
            DownloadManager.Request request = new DownloadManager.Request(Uri.parse(url));
            // 带上网页的 Cookie：要登录的文件不带就会下到一个 401 页面。
            String cookies = CookieManager.getInstance().getCookie(url);
            if (cookies != null) request.addRequestHeader("Cookie", cookies);
            if (userAgent != null && !userAgent.isEmpty()) {
                request.addRequestHeader("User-Agent", userAgent);
            }
            if (mimeType != null && !mimeType.isEmpty()) request.setMimeType(mimeType);
            // fileNameFrom 已经把名字洗过了（见那边）。
            String fileName = fileNameFrom(url, contentDisposition);
            request.setTitle(fileName);
            request.setDescription(context.getString(R.string.download_description));
            request.setNotificationVisibility(
                    DownloadManager.Request.VISIBILITY_VISIBLE_NOTIFY_COMPLETED);
            request.setDestinationInExternalPublicDir(
                    Environment.DIRECTORY_DOWNLOADS, "ClawBench/" + fileName);
            DownloadManager dm =
                    (DownloadManager) context.getSystemService(Context.DOWNLOAD_SERVICE);
            if (dm == null) return false;
            dm.enqueue(request);
            return true;
        } catch (Exception e) {
            AppLog.w("ClawBench-Browser", "download failed for " + url, e);
            return false;
        }
    }
}
