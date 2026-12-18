package com.clawbench.app;

import android.annotation.SuppressLint;
import android.graphics.Bitmap;
import android.graphics.Canvas;
import android.graphics.Color;
import android.net.Uri;
import android.view.ViewGroup;
import android.webkit.ConsoleMessage;
import android.webkit.WebChromeClient;
import android.webkit.WebResourceError;
import android.webkit.WebResourceRequest;
import android.webkit.WebSettings;
import android.webkit.WebView;
import android.webkit.WebViewClient;
import android.widget.FrameLayout;

import org.json.JSONObject;

import java.io.ByteArrayOutputStream;
import java.util.ArrayList;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;

/**
 * 安卓上「浏览器」的网页视图（每个标签一个），由宿主页面托管。
 *
 * 宿主有两个：独立页面 {@link BrowserActivity}（界面上那一条条 chrome 是原生
 * 画的），以及主界面 {@link MainActivity}（老路径，网页仍盖在页签的空白区上）。
 * 两者共用同一套「一个标签一个 WebView」的管理：标签按 id 管，切标签只是换
 * 显示哪一个（跟桌面端用 `v-show` 保留页面状态是同一个意思）。
 *
 * 动作、快照、注入脚本全部是前端那一套（同一个 {@code browser_*} 工具链）；
 * 这里只负责把宿主的请求转成 WebView 调用，再把状态和结果送回去。
 *
 * 存储：安卓的 WebView 没有独立存储分区的 API，所以这些视图和主界面共用
 * 一份 Cookie/存储。这是平台限制，不是选择。
 */
public class EmbeddedBrowser {

    private static final String TAG = "ClawBench-EmbeddedBrowser";

    /** 一个标签的状态。 */
    private static final class Tab {
        final String id;
        WebView view;
        String url = "";
        String title = "";
        boolean loading = false;
        /** 这个标签最近一次失败的原因码（空串 = 没失败）。 */
        String error = "";
        /** 页内查找的结果（"3/12" 或 "0"；空 = 没在查找）。 */
        String findCount = "";
        /** 网页图标（data:image/png;base64,…）；空 = 还没有。 */
        String favicon = "";

        Tab(String id) {
            this.id = id;
        }
    }

    private final BrowserHost host;
    private final Map<String, Tab> tabs = new LinkedHashMap<>();
    /** 当前显示哪个标签（空 = 都没显示）。 */
    private String activeId = "";
    /** 宿主是否还活着（销毁后所有回调都不该再碰视图）。 */
    private boolean alive = true;

    public EmbeddedBrowser(BrowserHost host) {
        this.host = host;
    }

    /** 有没有任何一个网页视图被建出来过（只有标签登记、还没建视图时为 false）。 */
    public boolean isReady() {
        for (Tab t : tabs.values()) {
            if (t.view != null) return true;
        }
        return false;
    }

    /** 当前标签的视图是否可见（返回键用）。 */
    public boolean isVisible() {
        Tab t = tabs.get(activeId);
        return t != null && t.view != null && t.view.getVisibility() == android.view.View.VISIBLE;
    }

    /** 当前标签能不能后退（返回键用）。 */
    public boolean canGoBack() {
        Tab t = tabs.get(activeId);
        return t != null && t.view != null && t.view.canGoBack();
    }

    /** 当前标签后退一步（返回键用）。 */
    public void back() {
        Tab t = tabs.get(activeId);
        if (t != null && t.view != null && t.view.canGoBack()) t.view.goBack();
    }

    /**
     * 把某个标签的网页视图摆到宿主报来的那块空白上并显示；其余标签的藏起来。
     *
     * rectJson 是 {@code {x,y,w,h,dpr}}：前四个是宿主量到的 CSS 像素（相对
     * 页面左上角），dpr 是设备像素比。原生按 dpr 换算成物理像素。
     *
     * 独立页面那边网页区是整块容器，报的 rect 就是容器的实际位置；主界面那边
     * 报的是页签里量好的空白区——两边走同一条路。
     */
    public void show(String tabId, String rectJson) {
        if (tabId == null || tabId.isEmpty()) return;
        Tab tab = tabs.get(tabId);
        if (tab == null) {
            // 宿主报了一个我们还不认识的标签：先记下来，等它 load 时再建视图。
            tab = new Tab(tabId);
            tabs.put(tabId, tab);
        }
        activeId = tabId;
        // 别的标签一律藏起来（一个位置只该显示一个网页）。
        for (Tab other : tabs.values()) {
            if (other != tab && other.view != null) other.view.setVisibility(android.view.View.GONE);
        }
        try {
            JSONObject r = new JSONObject(rectJson == null ? "{}" : rectJson);
            double dpr = r.optDouble("dpr", 1);
            if (!(dpr > 0)) dpr = 1;
            int x = (int) Math.round(r.optDouble("x", 0) * dpr);
            int y = (int) Math.round(r.optDouble("y", 0) * dpr);
            int w = (int) Math.round(r.optDouble("w", 0) * dpr);
            int h = (int) Math.round(r.optDouble("h", 0) * dpr);
            // 没有尺寸就当作「还没量好」：一个 0×0 的视图盖上去什么也看不见。
            if (w <= 0 || h <= 0) {
                if (tab.view != null) tab.view.setVisibility(android.view.View.GONE);
                return;
            }
            if (tab.view != null) {
                FrameLayout.LayoutParams lp = new FrameLayout.LayoutParams(w, h);
                lp.leftMargin = x;
                lp.topMargin = y;
                tab.view.setLayoutParams(lp);
                tab.view.setVisibility(android.view.View.VISIBLE);
                tab.view.bringToFront();
            }
            // 视图可能还没建（空白标签）：记住位置，等它第一次 load 时用。
            pendingRect = new int[]{x, y, w, h};
        } catch (Exception e) {
            AppLog.w(TAG, "show: bad rect " + rectJson, e);
        }
    }

    /** 最近一次量到的位置（物理像素），给迟到的视图用。 */
    private int[] pendingRect;

    /** 把所有网页视图藏起来（切走页签、关掉页签）。 */
    public void hide() {
        activeId = "";
        for (Tab t : tabs.values()) {
            if (t.view != null) t.view.setVisibility(android.view.View.GONE);
        }
    }

    /** 关掉一个标签（释放它的 WebView）。 */
    public void closeTab(String tabId) {
        Tab t = tabs.remove(tabId);
        if (t == null) return;
        destroyView(t);
        if (tabId.equals(activeId)) activeId = "";
    }

    /** 载入一个网址（只认 http/https）。 */
    public void load(String tabId, String url) {
        if (tabId == null || tabId.isEmpty()) return;
        if (url == null || url.isEmpty()) return;
        Tab tab = tabs.get(tabId);
        if (tab == null) {
            tab = new Tab(tabId);
            tabs.put(tabId, tab);
        }
        if (!isAllowedUrl(url)) {
            AppLog.w(TAG, "load: refused " + url);
            tab.error = "schemeNotAllowed";
            host.dispatchBrowserState(stateJson(tab));
            return;
        }
        WebView view = ensureView(tab);
        if (view == null) return;
        tab.url = url;
        tab.error = "";
        view.loadUrl(url);
    }

    /** 刷新。 */
    public void reload(String tabId) {
        Tab t = tabs.get(tabId);
        if (t != null && t.view != null) t.view.reload();
    }

    /** 前进。 */
    public void forward(String tabId) {
        Tab t = tabs.get(tabId);
        if (t != null && t.view != null && t.view.canGoForward()) t.view.goForward();
    }

    /** 后退（工具条的后退按钮）。 */
    public void goBack(String tabId) {
        Tab t = tabs.get(tabId);
        if (t != null && t.view != null && t.view.canGoBack()) t.view.goBack();
    }

    /** 停止加载（刷新按钮在加载中变成「停止」）。 */
    public void stopLoading(String tabId) {
        Tab t = tabs.get(tabId);
        if (t != null && t.view != null) {
            t.view.stopLoading();
            t.loading = false;
            pushState(t);
        }
    }

    /**
     * 页内查找：在网页里找一段文字，把「第几个 / 共几个」写回状态。
     *
     * 安卓的 WebView 有 findAllAsync（结果走 findListener），跟桌面端的
     * findInPage 是同一件事。找不到就 count=0。
     */
    public void findInPage(String tabId, String query) {
        Tab t = tabs.get(tabId);
        if (t == null || t.view == null) return;
        if (query == null || query.isEmpty()) {
            t.view.clearMatches();
            t.findCount = "";
            pushState(t);
            return;
        }
        t.view.setFindListener((active, total, done) -> {
            if (!done) return;
            t.findCount = total > 0 ? active + "/" + total : "0";
            pushState(t);
        });
        t.view.findAllAsync(query);
    }

    /**
     * 在网页里跑一段脚本，结果用 {@link BrowserHost#dispatchBrowserResult} 交回去。
     *
     * 结果直接拼进 JSON（{@code evaluateJavascript} 的回调本来就是一段合法
     * JSON），不再二次转义——宿主拿到就能直接解析。
     */
    public void eval(String tabId, String reqId, String code) {
        Tab t = tabs.get(tabId);
        if (t == null || t.view == null) {
            host.dispatchBrowserResult(reqId, "{\"ok\":false,\"error\":\"notReady\"}");
            return;
        }
        if (code == null) code = "";
        t.view.evaluateJavascript(code, value -> {
            String v = value == null ? "null" : value;
            host.dispatchBrowserResult(reqId, "{\"ok\":true,\"value\":" + v + "}");
        });
    }

    /**
     * 截一张当前网页的图，JPEG 的 base64 交回去。
     *
     * 安卓 WebView 没有 capturePage，只能把它画到一张 Bitmap 上；宽超过 1280
     * 就等比缩下来（与桌面端同一个上限：4K 截图压成 base64 有两兆，模型读的是
     * 布局不是像素）。
     */
    public void capture(String tabId, String reqId) {
        Tab t = tabs.get(tabId);
        if (t == null || t.view == null) {
            host.dispatchBrowserResult(reqId, "{\"ok\":false,\"error\":\"notReady\"}");
            return;
        }
        try {
            int w = t.view.getWidth();
            int h = t.view.getHeight();
            if (w <= 0 || h <= 0) {
                host.dispatchBrowserResult(reqId, "{\"ok\":false,\"error\":\"notVisible\"}");
                return;
            }
            Bitmap bmp = Bitmap.createBitmap(w, h, Bitmap.Config.ARGB_8888);
            Canvas canvas = new Canvas(bmp);
            t.view.draw(canvas);
            int maxW = 1280;
            if (w > maxW) {
                int nh = (int) Math.round(h * (maxW / (double) w));
                Bitmap scaled = Bitmap.createScaledBitmap(bmp, maxW, Math.max(1, nh), true);
                bmp.recycle();
                bmp = scaled;
            }
            ByteArrayOutputStream out = new ByteArrayOutputStream();
            bmp.compress(Bitmap.CompressFormat.JPEG, 60, out);
            bmp.recycle();
            String b64 = android.util.Base64.encodeToString(out.toByteArray(), android.util.Base64.NO_WRAP);
            host.dispatchBrowserResult(reqId, "{\"ok\":true,\"image\":\"" + b64 + "\"}");
        } catch (Exception e) {
            AppLog.w(TAG, "capture failed", e);
            host.dispatchBrowserResult(reqId, "{\"ok\":false,\"error\":\"captureFailed\"}");
        }
    }

    /** 某个标签当前状态的 JSON（宿主同步用）。 */
    public String stateJson(String tabId) {
        Tab t = tabs.get(tabId);
        if (t == null) return "{}";
        return stateJson(t);
    }

    private String stateJson(Tab t) {
        JSONObject o = new JSONObject();
        try {
            o.put("tabId", t.id);
            o.put("url", t.url == null ? "" : t.url);
            o.put("title", t.title == null ? "" : t.title);
            o.put("canGoBack", t.view != null && t.view.canGoBack());
            o.put("canGoForward", t.view != null && t.view.canGoForward());
            o.put("loading", t.loading);
            o.put("error", t.error == null ? "" : t.error);
            o.put("findCount", t.findCount == null ? "" : t.findCount);
            o.put("favicon", t.favicon == null ? "" : t.favicon);
        } catch (Exception e) {
            // 不该发生：字段都是基本类型。
        }
        return o.toString();
    }

    private void pushState(Tab t) {
        host.dispatchBrowserState(stateJson(t));
    }

    /** 应用生命周期：宿主切后台时一起停，避免两个 WebView 抢资源。 */
    public void pause() {
        for (Tab t : tabs.values()) {
            if (t.view != null) t.view.onPause();
        }
    }

    /** 应用生命周期：回到前台。 */
    public void resume() {
        for (Tab t : tabs.values()) {
            if (t.view != null) t.view.onResume();
        }
    }

    /** 宿主销毁时释放全部视图。 */
    public void destroy() {
        alive = false;
        List<Tab> all = new ArrayList<>(tabs.values());
        tabs.clear();
        activeId = "";
        for (Tab t : all) destroyView(t);
    }

    private void destroyView(Tab t) {
        WebView v = t.view;
        t.view = null;
        if (v == null) return;
        try {
            v.loadUrl("about:blank");
            if (v.getParent() instanceof ViewGroup) ((ViewGroup) v.getParent()).removeView(v);
            v.destroy();
        } catch (Exception e) {
            AppLog.w(TAG, "destroyView failed", e);
        }
    }

    /**
     * 只放行 http / https。
     *
     * `file:` 能读本机文件、`javascript:` 在页面里执行、自定义协议会交给系统
     * 里的其它 App——与桌面端同一条规矩（`desktop/src/main/browserPolicy.ts`）。
     */
    static boolean isAllowedUrl(String url) {
        if (url == null) return false;
        try {
            Uri u = Uri.parse(url);
            String scheme = u.getScheme();
            if (scheme == null) return false;
            return "http".equalsIgnoreCase(scheme) || "https".equalsIgnoreCase(scheme);
        } catch (Exception e) {
            return false;
        }
    }

    @SuppressLint("SetJavaScriptEnabled")
    private WebView ensureView(Tab tab) {
        if (tab.view != null) return tab.view;
        if (!alive) return null;
        android.content.Context ctx = host instanceof android.content.Context
                ? (android.content.Context) host
                : null;
        if (ctx == null) {
            AppLog.w(TAG, "ensureView: host is not a Context");
            return null;
        }
        if (host instanceof android.app.Activity) {
            android.app.Activity act = (android.app.Activity) host;
            if (act.isFinishing() || act.isDestroyed()) return null;
        }
        FrameLayout root = host.browserRootContainer();
        if (root == null) {
            AppLog.w(TAG, "ensureView: root container not found");
            return null;
        }
        WebView wv = new WebView(ctx);
        wv.setBackgroundColor(Color.WHITE);
        WebSettings s = wv.getSettings();
        s.setJavaScriptEnabled(true);
        s.setDomStorageEnabled(true);
        s.setDatabaseEnabled(true);
        s.setCacheMode(WebSettings.LOAD_DEFAULT);
        s.setUseWideViewPort(true);
        s.setLoadWithOverviewMode(true);
        s.setMixedContentMode(WebSettings.MIXED_CONTENT_ALWAYS_ALLOW);
        s.setBuiltInZoomControls(true);
        s.setDisplayZoomControls(false);
        // 网页里点「新窗口打开」的链接：不弹窗，在当前标签里加载（跟桌面端
        // 把新窗口请求转成新标签不同，安卓这边先求简单：别丢链接）。
        s.setSupportMultipleWindows(false);
        s.setJavaScriptCanOpenWindowsAutomatically(false);
        wv.setOverScrollMode(WebView.OVER_SCROLL_NEVER);

        final Tab self = tab;
        wv.setWebViewClient(new WebViewClient() {
            @Override
            public void onPageStarted(WebView view, String url, android.graphics.Bitmap favicon) {
                self.loading = true;
                if (url != null) self.url = url;
                self.error = "";
                pushState(self);
            }

            @Override
            public void onPageFinished(WebView view, String url) {
                self.loading = false;
                if (url != null) self.url = url;
                String title = view.getTitle();
                if (title != null) self.title = title;
                pushState(self);
            }

            @Override
            public boolean shouldOverrideUrlLoading(WebView view, WebResourceRequest request) {
                String url = request.getUrl() == null ? "" : request.getUrl().toString();
                if (!isAllowedUrl(url)) {
                    AppLog.w(TAG, "refused navigation: " + url);
                    self.error = "schemeNotAllowed";
                    pushState(self);
                    return true;
                }
                return false;
            }

            @Override
            public void onReceivedError(WebView view, WebResourceRequest request, WebResourceError error) {
                if (request != null && !request.isForMainFrame()) return;
                self.loading = false;
                self.error = "loadFailed";
                pushState(self);
            }
        });

        wv.setWebChromeClient(new WebChromeClient() {
            @Override
            public boolean onConsoleMessage(ConsoleMessage m) {
                AppLog.d(TAG, "WebView: " + m.message());
                return true;
            }

            @Override
            public void onReceivedTitle(WebView view, String title) {
                if (title != null) self.title = title;
                pushState(self);
            }

            @Override
            public void onReceivedIcon(WebView view, android.graphics.Bitmap icon) {
                if (icon == null) return;
                try {
                    ByteArrayOutputStream out = new ByteArrayOutputStream();
                    icon.compress(Bitmap.CompressFormat.PNG, 100, out);
                    self.favicon = "data:image/png;base64,"
                            + android.util.Base64.encodeToString(out.toByteArray(), android.util.Base64.NO_WRAP);
                    pushState(self);
                } catch (Exception e) {
                    AppLog.w(TAG, "onReceivedIcon failed", e);
                }
            }
        });

        FrameLayout.LayoutParams lp = new FrameLayout.LayoutParams(0, 0);
        if (pendingRect != null && self.id.equals(activeId)) {
            lp = new FrameLayout.LayoutParams(pendingRect[2], pendingRect[3]);
            lp.leftMargin = pendingRect[0];
            lp.topMargin = pendingRect[1];
        }
        root.addView(wv, lp);
        tab.view = wv;
        // 迟到的视图：位置已经在 pendingRect 里记着，这里把它摆好。
        if (pendingRect != null && self.id.equals(activeId)) {
            wv.setVisibility(android.view.View.VISIBLE);
        } else {
            wv.setVisibility(android.view.View.GONE);
        }
        return wv;
    }
}
