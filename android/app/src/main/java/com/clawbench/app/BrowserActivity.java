package com.clawbench.app;

import android.annotation.SuppressLint;
import android.app.AlertDialog;
import android.content.Intent;
import android.net.Uri;
import android.net.http.SslError;
import android.os.Bundle;
import android.view.GestureDetector;
import android.view.Gravity;
import android.view.MotionEvent;
import android.view.View;
import android.view.inputmethod.EditorInfo;
import android.webkit.CookieManager;
import android.webkit.SslErrorHandler;
import android.webkit.ConsoleMessage;
import android.webkit.WebChromeClient;
import android.webkit.WebResourceError;
import android.webkit.WebResourceRequest;
import android.webkit.WebSettings;
import android.webkit.WebStorage;
import android.webkit.WebView;
import android.webkit.WebViewClient;
import android.widget.EditText;
import android.widget.FrameLayout;
import android.widget.ImageButton;
import android.widget.ImageView;
import android.widget.LinearLayout;
import android.widget.ProgressBar;
import android.widget.TextView;
import android.widget.Toast;

import androidx.appcompat.app.AppCompatActivity;
import androidx.swiperefreshlayout.widget.SwipeRefreshLayout;

import java.net.InetSocketAddress;
import java.net.Socket;
import java.util.LinkedHashMap;
import java.util.Map;
import java.util.concurrent.atomic.AtomicBoolean;

/**
 * 浏览器页面：一个独立 Activity（和主界面并列，谁也不盖谁）。
 *
 * 为什么是独立页面：安卓的 WebView 里放不了第二个 WebView，所以以前浏览器
 * 是把网页当原生视图盖在主界面上——盖在最上层的后果是页面里任何浮层都盖不住
 * 它。改成两个并列的页面之后，网页和界面互不覆盖，遮挡问题从根上消失。
 *
 * 界面完全照 {@code .clawbench/generated/browser_page_demo.html}：
 * 标签条 → 工具条（回到 ClawBench / 后退 / 前进 / 刷新 / 地址栏 / AI 状态 /
 * 查找 / 更多）→ 查找条 → 网页区；溢出菜单是控制台日志 / 桌面模式（带勾）/
 * 清除浏览数据 / 关闭。
 *
 * 颜色不写死：{@link #applyThemeColors()} 按 Web 当前主题（{@link ThemePalette}）
 * 把这一页的每个控件刷一遍，Web 换主题这一页跟着换。
 *
 * 生命周期：
 * - 硬件返回键：先退网页历史，没有历史可退时回到主界面（不销毁这一页，用户
 *   回来还是原来那一个页面）。
 * - 菜单里的「关闭」才是真的关掉这一页。
 * - 主界面再次打开同一个地址时复用这一页（singleTask + onNewIntent）。
 */
public class BrowserActivity extends AppCompatActivity implements BrowserHost {

    private static final String TAG = "ClawBench-Browser";

    /** Intent extra：主界面把当前主题 id 带过来（跨进程偏好不保证立即可见）。 */
    static final String EXTRA_THEME = "theme";

    /**
     * 主界面换主题时发这条广播。浏览器页面在独立进程（:browser），读偏好文件
     * 拿不到刚写进去的新值，所以主题变化走广播通知，而不是让这边轮询偏好。
     */
    static final String ACTION_THEME_CHANGED = "com.clawbench.app.ACTION_THEME_CHANGED";

    /**
     * 当前活着的那一页（没开着就是 null）。
     *
     * 主界面那 12 个 @JavascriptInterface 入口（browserLoad / browserEval …）
     * 要靠它把前端的请求转给这一页——网页现在在这里，不在主界面上。
     */
    private static BrowserActivity currentPage;

    /** 当前活着的那一页；没开着时返回 null。 */
    static BrowserActivity current() {
        return currentPage;
    }

    /** 网页区里每个标签一个 WebView，全部摆在这个容器里（一次只显示一个）。 */
    private FrameLayout webContainer;
    /** 标签条上那一行标签（动态加）。 */
    private LinearLayout tabRow;
    private EditText urlBar;
    private ProgressBar progressBar;
    private ImageView aiBadge;
    private BrowserLogBuffer logBuffer;
    private String mobileUserAgent;
    private boolean desktopMode = false;

    /** 主界面带过来的主题 id；空 = 没带，回落到读偏好。 */
    private String intentTheme = "";

    /** 主题变化广播的接收器；onDestroy 里注销，避免泄漏。 */
    private android.content.BroadcastReceiver themeReceiver;

    /** 当前打开的日志面板（没有就是 null）；主题变化时让它也跟着换色。 */
    private LogBottomSheet logBottomSheet;

    private View tunnelWaitingOverlay;
    private TextView tunnelWaitingText;

    /** 隧道等待线程的互斥开关（同一时刻只该有一个在等）。 */
    private final AtomicBoolean tunnelWaitRunning = new AtomicBoolean(false);

    /** 隧道等待线程的引用（换地址时打断上一个）。 */
    private volatile Thread tunnelWaitThread = null;

    private static final int MAX_TUNNEL_WAIT_MS = 30000;
    private static final int TUNNEL_POLL_INTERVAL_MS = 500;
    private static final int TUNNEL_CONNECT_TIMEOUT_MS = 300;
    private String pendingUrl = null;

    /** 本地端口（等隧道时轮询它）。 */
    private int localPort = 0;

    /** 边缘滑动的判定宽度（屏宽的 15%）。 */
    private int edgeSwipeZonePx;

    /** 触发边缘滑动的最小距离。 */
    private static final int MIN_SWIPE_DP = 80;

    /** 边缘滑动的手势识别器。 */
    private GestureDetector edgeSwipeDetector;

    /** 下拉刷新。 */
    private SwipeRefreshLayout swipeRefreshLayout;

    // ── 多标签 ──────────────────────────────────────────────────────────────
    //
    // 一个标签一个 WebView（切标签只是换显示哪一个），标签的 id 由这里生成。
    // 与前端那一套 `tab-1`、`tab-2` 不同——这一页的 chrome 是原生的，标签由
    // 原生自己管；AI 那边仍然按「当前标签」操作（见下面的执行入口）。

    /** 一个标签。 */
    private static final class Tab {
        final String id;
        String url = "";
        String title = "";
        boolean loading = false;
        String error = "";
        String findCount = "";
        String favicon = "";
        /** 这个标签的网页视图；空白标签还没有。 */
        WebView view;

        Tab(String id) {
            this.id = id;
        }
    }

    private final Map<String, Tab> tabs = new LinkedHashMap<>();
    private String activeTabId = "";
    private int tabSeq = 0;

    BrowserLogBuffer getLogBuffer() {
        return logBuffer;
    }

    /**
     * 当前页面在用的主题 id。
     * 日志面板（{@link LogBottomSheet}）建视图时取一次，保证与页面同色。
     */
    String getCurrentThemeId() {
        if (intentTheme != null && !intentTheme.isEmpty()) return intentTheme;
        return ThemePalette.current(this).id;
    }

    /** 当前标签（没有就是 null）。 */
    private Tab activeTab() {
        return tabs.get(activeTabId);
    }

    // ── 给主界面的桥接入口用（AI 的 browser_* 命令落到这一页）─────────────
    //
    // 主界面那边有 12 个 @JavascriptInterface 入口（browserLoad / browserEval /
    // browserCapture …），它们以前作用在主界面自己盖的那块网页上。现在网页在
    // 这一页里，所以那些入口把请求转给当前活着的那一页（见 MainActivity 里
    // `currentBrowserPage()`）。
    //
    // 标签 id 两边是同一套（前端的 `tab-1`、`tab-2`…）：这一页的标签表按前端
    // 报来的 id 建，不自己编号，AI 手里的标签号才对得上。

    /**
     * 前端报来「显示这个标签」：确保标签存在、切过去、把网页视图摆到那块
     * 区域上。
     *
     * 独立页面里网页区是整块容器，所以位置由页面自己算（容器在屏幕上的位置），
     * 不再用前端量出来的坐标——但保留 rectJson 参数：前端报来的坐标仍然用来
     * 判断「这块现在是不是真在屏幕上」（0×0 = 没显示，那就把网页藏起来）。
     */
    void showTab(String tabId, String rectJson) {
        if (tabId == null || tabId.isEmpty()) return;
        Tab tab = tabs.get(tabId);
        if (tab == null) {
            tab = new Tab(tabId);
            tabs.put(tabId, tab);
        }
        switchTab(tabId);
        // 0×0 或没尺寸 = 前端那边这一块现在不显示（切走了/被盖住）→ 藏起来。
        boolean visible = true;
        try {
            org.json.JSONObject r = new org.json.JSONObject(rectJson == null ? "{}" : rectJson);
            visible = r.optDouble("w", 0) > 0 && r.optDouble("h", 0) > 0;
        } catch (Exception e) {
            AppLog.w(TAG, "showTab: bad rect " + rectJson, e);
        }
        if (tab.view != null) {
            tab.view.setVisibility(visible ? View.VISIBLE : View.GONE);
        }
    }

    /** 前端说「都藏起来」（切走页签 / 关掉页签）。 */
    void hideTabs() {
        for (Tab t : tabs.values()) {
            if (t.view != null) t.view.setVisibility(View.GONE);
        }
    }

    /** 关掉一个标签（前端关标签时调）。 */
    void closeTabById(String tabId) {
        closeTab(tabId);
    }

    /** 载入一个网址到某个标签。 */
    void loadInTab(String tabId, String url) {
        if (tabId == null || tabId.isEmpty() || url == null || url.isEmpty()) return;
        if (!EmbeddedBrowser.isAllowedUrl(url)) {
            AppLog.w(TAG, "loadInTab: refused " + url);
            return;
        }
        Tab tab = tabs.get(tabId);
        if (tab == null) {
            tab = new Tab(tabId);
            tabs.put(tabId, tab);
        }
        tab.url = url;
        tab.error = "";
        loadNow(tab, url);
    }

    /** 刷新某个标签。 */
    void reloadTab(String tabId) {
        Tab t = tabs.get(tabId);
        if (t != null && t.view != null) t.view.reload();
    }

    /** 停止加载某个标签。 */
    void stopTab(String tabId) {
        Tab t = tabs.get(tabId);
        if (t != null && t.view != null) t.view.stopLoading();
    }

    /** 某个标签后退。 */
    void goBackTab(String tabId) {
        Tab t = tabs.get(tabId);
        if (t != null && t.view != null && t.view.canGoBack()) t.view.goBack();
    }

    /** 某个标签前进。 */
    void goForwardTab(String tabId) {
        Tab t = tabs.get(tabId);
        if (t != null && t.view != null && t.view.canGoForward()) t.view.goForward();
    }

    /** 页内查找（结果写回标签状态）。 */
    void findInTab(String tabId, String query) {
        Tab t = tabs.get(tabId);
        if (t == null || t.view == null) return;
        if (query == null || query.isEmpty()) {
            t.view.clearMatches();
            t.findCount = "";
            return;
        }
        t.view.setFindListener((active, total, done) -> {
            if (!done) return;
            t.findCount = total > 0 ? active + "/" + total : "0";
        });
        t.view.findAllAsync(query);
    }

    /** 在某个标签的网页里跑一段脚本；结果经 BrowserHost.dispatchBrowserResult 交回。 */
    void evalInTab(String tabId, String reqId, String code) {
        Tab t = tabs.get(tabId);
        if (t == null || t.view == null) {
            dispatchBrowserResult(reqId, "{\"ok\":false,\"error\":\"notReady\"}");
            return;
        }
        if (code == null) code = "";
        t.view.evaluateJavascript(code, value -> {
            String v = value == null ? "null" : value;
            dispatchBrowserResult(reqId, "{\"ok\":true,\"value\":" + v + "}");
        });
    }

    /** 截一张某个标签网页的图（JPEG base64）。 */
    void captureTab(String tabId, String reqId) {
        Tab t = tabs.get(tabId);
        if (t == null || t.view == null) {
            dispatchBrowserResult(reqId, "{\"ok\":false,\"error\":\"notReady\"}");
            return;
        }
        try {
            int w = t.view.getWidth();
            int h = t.view.getHeight();
            if (w <= 0 || h <= 0) {
                dispatchBrowserResult(reqId, "{\"ok\":false,\"error\":\"notVisible\"}");
                return;
            }
            android.graphics.Bitmap bmp = android.graphics.Bitmap.createBitmap(
                    w, h, android.graphics.Bitmap.Config.ARGB_8888);
            android.graphics.Canvas canvas = new android.graphics.Canvas(bmp);
            t.view.draw(canvas);
            int maxW = 1280;
            if (w > maxW) {
                int nh = (int) Math.round(h * (maxW / (double) w));
                android.graphics.Bitmap scaled = android.graphics.Bitmap.createScaledBitmap(
                        bmp, maxW, Math.max(1, nh), true);
                bmp.recycle();
                bmp = scaled;
            }
            java.io.ByteArrayOutputStream out = new java.io.ByteArrayOutputStream();
            bmp.compress(android.graphics.Bitmap.CompressFormat.JPEG, 60, out);
            bmp.recycle();
            String b64 = android.util.Base64.encodeToString(
                    out.toByteArray(), android.util.Base64.NO_WRAP);
            dispatchBrowserResult(reqId, "{\"ok\":true,\"image\":\"" + b64 + "\"}");
        } catch (Exception e) {
            AppLog.w(TAG, "captureTab failed", e);
            dispatchBrowserResult(reqId, "{\"ok\":false,\"error\":\"captureFailed\"}");
        }
    }

    /** 某个标签当前状态的 JSON（前端对齐用）。 */
    String tabStateJson(String tabId) {
        Tab t = tabs.get(tabId);
        if (t == null) return "{}";
        org.json.JSONObject o = new org.json.JSONObject();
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
            // 字段都是基本类型，不该发生。
        }
        return o.toString();
    }

    // ── 宿主接口（BrowserHost）──────────────────────────────────────────────
    //
    // 网页视图的管理（建视图、执行脚本、截图、状态 JSON）与主界面那一套是同一
    // 份 {@link EmbeddedBrowser} 的逻辑；这一页自己管是因为两个 Activity 不能
    // 共用一个视图容器。下面的方法与 EmbeddedBrowser 里的方法一一对应。

    @Override
    public FrameLayout browserRootContainer() {
        return webContainer;
    }

    @Override
    public void dispatchBrowserState(String stateJson) {
        // 这一页的界面是原生的：状态直接刷到控件上（地址栏、前进后退能不能点）。
        runOnUiThread(() -> applyStateToChrome());
    }

    @Override
    public void dispatchBrowserResult(String reqId, String payloadJson) {
        // 原生页面里没有前端那一层「等结果」的调用方（AI 的命令走原生执行，
        // 见 MainActivity 的 browserEval 转发），这里只记一条日志。
        AppLog.d(TAG, "browserResult " + reqId + ": " + payloadJson);
    }

    // ── 生命周期 ────────────────────────────────────────────────────────────

    @SuppressLint("SetJavaScriptEnabled")
    @Override
    protected void onCreate(Bundle savedInstanceState) {
        super.onCreate(savedInstanceState);
        setContentView(R.layout.activity_browser);

        webContainer = findViewById(R.id.webContainer);
        tabRow = findViewById(R.id.tabRow);
        urlBar = findViewById(R.id.urlBar);
        progressBar = findViewById(R.id.progressBar);
        aiBadge = findViewById(R.id.aiBadge);
        tunnelWaitingOverlay = findViewById(R.id.tunnelWaitingOverlay);
        tunnelWaitingText = findViewById(R.id.tunnelWaitingText);
        swipeRefreshLayout = findViewById(R.id.swipeRefreshLayout);

        logBuffer = new BrowserLogBuffer(500);
        currentPage = this;
        intentTheme = getIntent().getStringExtra(EXTRA_THEME);
        setupToolbar();
        setupFindBar();
        setupSwipeRefresh();
        setupEdgeSwipe();
        applyThemeColors();
        registerThemeReceiver();

        // 从 Intent 里的地址开第一个标签
        int port = getIntent().getIntExtra("port", 0);
        String protocol = getIntent().getStringExtra("protocol");
        String host = getIntent().getStringExtra("host");
        String path = getIntent().getStringExtra("path");
        localPort = port;
        if (port > 0 && protocol != null) {
            String urlPath = (path != null && !path.isEmpty()) ? path : "/";
            String initialUrl = protocol + "://localhost:" + port + urlPath;
            openTab(initialUrl);
        } else {
            // 没有地址（比如用户从主界面底部导航点进来）：给一个空白标签。
            openTab("");
        }
    }

    @Override
    protected void onNewIntent(Intent intent) {
        super.onNewIntent(intent);
        setIntent(intent);

        String theme = intent.getStringExtra(EXTRA_THEME);
        if (theme != null && !theme.isEmpty()) {
            intentTheme = theme;
            applyThemeColors();
            if (logBottomSheet != null) logBottomSheet.refreshTheme(theme);
        }

        int port = intent.getIntExtra("port", 0);
        String protocol = intent.getStringExtra("protocol");
        String host = intent.getStringExtra("host");
        String path = intent.getStringExtra("path");

        if (port <= 0 || protocol == null) return;

        String urlPath = (path != null && !path.isEmpty()) ? path : "/";
        String newUrl = protocol + "://localhost:" + port + urlPath;
        localPort = port;

        // 同一个地址且当前标签就是它：不重复加载（用户只是切回来）。
        Tab cur = activeTab();
        if (cur != null && newUrl.equals(cur.url)) {
            AppLog.i(TAG, "onNewIntent: same URL, skip reload: " + newUrl);
            return;
        }
        openTab(newUrl);
    }

    @Override
    protected void onPause() {
        super.onPause();
        pauseWebView();
    }

    @Override
    protected void onResume() {
        super.onResume();
        resumeWebView();
        // 用户在别处换了主题再切回来：重新读一次当前主题，颜色跟着变。
        applyThemeColors();
    }

    @Override
    protected void onDestroy() {
        Thread t = tunnelWaitThread;
        if (t != null && t.isAlive()) {
            t.interrupt();
        }
        if (currentPage == this) currentPage = null;
        if (themeReceiver != null) {
            try {
                unregisterReceiver(themeReceiver);
            } catch (Exception ignored) {
                // 已经注销过就忽略
            }
            themeReceiver = null;
        }
        // 不清浏览数据：要跨会话留着（用户自己从菜单里清）。
        for (Tab tab : tabs.values()) {
            destroyTabView(tab);
        }
        tabs.clear();
        activeTabId = "";
        super.onDestroy();
    }

    /** 硬件返回键：先退网页历史，没有历史可退时回到主界面。 */
    @Override
    public void onBackPressed() {
        Tab tab = activeTab();
        if (tab != null && tab.view != null && tab.view.canGoBack()) {
            tab.view.goBack();
        } else {
            navigateBackToMain();
        }
    }

    // ── 标签管理 ────────────────────────────────────────────────────────────

    /**
     * 开一个新标签并切过去。
     *
     * @param url 网址；空串表示空白标签（用户自己敲地址）
     */
    Tab openTab(String url) {
        tabSeq += 1;
        Tab tab = new Tab("t" + tabSeq);
        tabs.put(tab.id, tab);
        if (url != null && !url.isEmpty()) {
            tab.url = url;
            waitForTunnelAndLoad(tab, url);
        }
        switchTab(tab.id);
        return tab;
    }

    /** 切到一个标签：只显示它的网页，其余藏起来；地址栏/按钮跟着它走。 */
    private void switchTab(String tabId) {
        if (!tabs.containsKey(tabId)) return;
        activeTabId = tabId;
        for (Tab t : tabs.values()) {
            if (t.view != null) {
                t.view.setVisibility(t.id.equals(tabId) ? View.VISIBLE : View.GONE);
            }
        }
        Tab tab = tabs.get(tabId);
        if (tab != null) {
            urlBar.setText(tab.url == null ? "" : tab.url);
        }
        renderTabStrip();
        applyStateToChrome();
    }

    /** 关掉一个标签；关掉最后一个时留一个空白标签（不让这一页空着）。 */
    private void closeTab(String tabId) {
        Tab tab = tabs.remove(tabId);
        if (tab == null) return;
        destroyTabView(tab);
        if (tabs.isEmpty()) {
            openTab("");
            return;
        }
        if (tabId.equals(activeTabId)) {
            switchTab(tabs.keySet().iterator().next());
        } else {
            renderTabStrip();
        }
    }

    /** 把网页视图拆掉（先离开页面再 destroy，避免留下活着的文档）。 */
    private void destroyTabView(Tab tab) {
        WebView v = tab.view;
        tab.view = null;
        if (v == null) return;
        try {
            v.loadUrl("about:blank");
            if (v.getParent() instanceof android.view.ViewGroup) {
                ((android.view.ViewGroup) v.getParent()).removeView(v);
            }
            v.destroy();
        } catch (Exception e) {
            AppLog.w(TAG, "destroyTabView failed", e);
        }
    }

    /**
     * 按标签表重画标签条（完全照 demo：地球图标 + 标题 + 关闭，右边「+」）。
     *
     * 每次都整体重建：标签数很少（上限 8 个），重建比增量更新省心，也不会留
     * 下过期的回调。
     */
    private void renderTabStrip() {
        if (tabRow == null) return;
        tabRow.removeAllViews();
        ThemePalette p = currentPalette();
        for (Tab tab : tabs.values()) {
            boolean active = tab.id.equals(activeTabId);

            LinearLayout chip = new LinearLayout(this);
            chip.setOrientation(LinearLayout.HORIZONTAL);
            chip.setGravity(Gravity.CENTER_VERTICAL);
            chip.setPadding(dp(8), 0, dp(6), 0);
            LinearLayout.LayoutParams clp = new LinearLayout.LayoutParams(
                    LinearLayout.LayoutParams.WRAP_CONTENT, dp(26));
            clp.setMarginEnd(dp(4));
            chip.setLayoutParams(clp);
            chip.setBackground(chipBackground(active, p));

            ImageView icon = new ImageView(this);
            icon.setImageResource(R.drawable.ic_browser_tab);
            icon.setLayoutParams(new LinearLayout.LayoutParams(dp(13), dp(13)));
            icon.setImageTintList(android.content.res.ColorStateList.valueOf(
                    active ? p.accent : p.textHint));
            chip.addView(icon);

            TextView title = new TextView(this);
            title.setText(tabTitle(tab));
            title.setSingleLine(true);
            title.setEllipsize(android.text.TextUtils.TruncateAt.END);
            title.setTextSize(13);
            title.setTextColor(active ? p.textPrimary : p.textSecondary);
            LinearLayout.LayoutParams tlp = new LinearLayout.LayoutParams(
                    0, LinearLayout.LayoutParams.WRAP_CONTENT, 1f);
            tlp.setMarginStart(dp(6));
            title.setLayoutParams(tlp);
            chip.addView(title);

            TextView close = new TextView(this);
            close.setText("×");
            close.setTextSize(14);
            close.setTextColor(p.textHint);
            close.setGravity(Gravity.CENTER);
            close.setLayoutParams(new LinearLayout.LayoutParams(dp(16), dp(16)));
            close.setOnClickListener(v -> closeTab(tab.id));
            chip.addView(close);

            chip.setOnClickListener(v -> switchTab(tab.id));
            tabRow.addView(chip);
        }
    }

    /** 标签上显示的文字：标题优先，没有就用网址，再没有就是「新标签页」。 */
    private String tabTitle(Tab tab) {
        if (tab.title != null && !tab.title.isEmpty()) return tab.title;
        if (tab.url != null && !tab.url.isEmpty()) return tab.url;
        return getString(R.string.browser_tab_untitled);
    }

    /** 标签底色：选中的用页面底色，没选中的透明（与 demo 同）。 */
    private android.graphics.drawable.Drawable chipBackground(boolean active, ThemePalette p) {
        android.graphics.drawable.GradientDrawable d =
                new android.graphics.drawable.GradientDrawable();
        d.setShape(android.graphics.drawable.GradientDrawable.RECTANGLE);
        d.setCornerRadius(dp(6));
        d.setColor(active ? p.bgPrimary : android.graphics.Color.TRANSPARENT);
        return d;
    }

    // ── 网页视图 ────────────────────────────────────────────────────────────

    @SuppressLint("SetJavaScriptEnabled")
    private WebView ensureView(Tab tab) {
        if (tab.view != null) return tab.view;
        if (webContainer == null || isFinishing() || isDestroyed()) return null;

        WebView wv = new WebView(this);
        wv.setBackgroundColor(android.graphics.Color.WHITE);
        WebSettings s = wv.getSettings();
        s.setJavaScriptEnabled(true);
        s.setDomStorageEnabled(true);
        s.setDatabaseEnabled(true);
        s.setCacheMode(WebSettings.LOAD_DEFAULT);
        s.setMixedContentMode(WebSettings.MIXED_CONTENT_ALWAYS_ALLOW);
        s.setUseWideViewPort(true);
        s.setLoadWithOverviewMode(true);
        s.setBuiltInZoomControls(true);
        s.setDisplayZoomControls(false);
        s.setSupportMultipleWindows(false);
        s.setJavaScriptCanOpenWindowsAutomatically(false);
        String ua = s.getUserAgentString();
        mobileUserAgent = ua + " ClawBench-Browser/1.0";
        s.setUserAgentString(mobileUserAgent);
        wv.setOverScrollMode(WebView.OVER_SCROLL_NEVER);

        // 日志与错误：与旧页面同一套（BrowserJavascriptInterface + 控制台日志）
        wv.addJavascriptInterface(new BrowserJavascriptInterface(logBuffer), "BrowserNative");
        wv.setWebViewClient(new PageClient(tab));
        wv.setWebChromeClient(new PageChromeClient(tab));

        wv.setLayoutParams(new FrameLayout.LayoutParams(
                FrameLayout.LayoutParams.MATCH_PARENT, FrameLayout.LayoutParams.MATCH_PARENT));
        wv.setVisibility(tab.id.equals(activeTabId) ? View.VISIBLE : View.GONE);
        webContainer.addView(wv);
        tab.view = wv;
        return wv;
    }

    /** 这一页的 WebViewClient：只认 localhost，别的一律交给系统浏览器。 */
    private class PageClient extends WebViewClient {
        private final Tab tab;

        PageClient(Tab tab) {
            this.tab = tab;
        }

        @Override
        public void onPageStarted(WebView view, String url, android.graphics.Bitmap favicon) {
            super.onPageStarted(view, url, favicon);
            tab.loading = true;
            if (url != null) tab.url = url;
            tab.error = "";
            view.evaluateJavascript(JSErrorInjector.buildScript("BrowserNative"), null);
            if (tab.id.equals(activeTabId)) applyStateToChrome();
            renderTabStrip();
        }

        @Override
        public void onPageFinished(WebView view, String url) {
            tab.loading = false;
            if (url != null) tab.url = url;
            String title = view.getTitle();
            if (title != null) tab.title = title;
            swipeRefreshLayout.setRefreshing(false);
            if (tab.id.equals(activeTabId)) applyStateToChrome();
            renderTabStrip();
        }

        @Override
        public boolean shouldOverrideUrlLoading(WebView view, WebResourceRequest request) {
            Uri url = request.getUrl();
            String host = url.getHost();
            // 沙箱只放行本机地址；外部的交给系统浏览器。
            if ("localhost".equals(host) || "127.0.0.1".equals(host)) {
                return false;
            }
            startActivity(new Intent(Intent.ACTION_VIEW, url));
            return true;
        }

        @Override
        public void onReceivedSslError(WebView view, SslErrorHandler handler, SslError error) {
            String host = null;
            String currentUrl = view.getUrl();
            if (currentUrl != null) host = Uri.parse(currentUrl).getHost();
            // 本机自签证书直接放行；别的站点问一句。
            if ("localhost".equals(host) || "127.0.0.1".equals(host)) {
                handler.proceed();
                return;
            }
            new AlertDialog.Builder(BrowserActivity.this)
                    .setTitle(R.string.browser_ssl_title)
                    .setMessage(R.string.browser_ssl_message)
                    .setPositiveButton(R.string.browser_ssl_positive, (d, w) -> handler.proceed())
                    .setNegativeButton(R.string.browser_ssl_negative, (d, w) -> handler.cancel())
                    .setCancelable(false)
                    .show();
        }

        @Override
        public void onReceivedError(WebView view, WebResourceRequest request, WebResourceError error) {
            super.onReceivedError(view, request, error);
            swipeRefreshLayout.setRefreshing(false);
            if (request != null && request.isForMainFrame()) {
                tab.loading = false;
                tab.error = "loadFailed";
                AppLog.w(TAG, "page load failed: " + request.getUrl());
                if (tab.id.equals(activeTabId)) applyStateToChrome();
                Toast.makeText(BrowserActivity.this, R.string.error_connection_failed,
                        Toast.LENGTH_SHORT).show();
            }
        }
    }

    /** 这一页的 WebChromeClient：进度条、标题、图标、控制台日志。 */
    private class PageChromeClient extends WebChromeClient {
        private final Tab tab;

        PageChromeClient(Tab tab) {
            this.tab = tab;
        }

        @Override
        public boolean onConsoleMessage(ConsoleMessage consoleMessage) {
            String tag = "WebView:" + consoleMessage.messageLevel();
            String msg = consoleMessage.message() + " (" + consoleMessage.sourceId()
                    + ":" + consoleMessage.lineNumber() + ")";
            char level;
            switch (consoleMessage.messageLevel()) {
                case ERROR:
                    AppLog.e(tag, msg);
                    level = 'E';
                    break;
                case WARNING:
                    AppLog.w(tag, msg);
                    level = 'W';
                    break;
                default:
                    AppLog.d(tag, msg);
                    level = 'D';
                    break;
            }
            logBuffer.add(level, tag, msg);
            return true;
        }

        @Override
        public void onProgressChanged(WebView view, int newProgress) {
            if (!tab.id.equals(activeTabId)) return;
            if (newProgress < 100) {
                progressBar.setVisibility(View.VISIBLE);
                progressBar.setProgress(newProgress);
            } else {
                progressBar.setVisibility(View.GONE);
            }
        }

        @Override
        public void onReceivedTitle(WebView view, String title) {
            if (title != null) tab.title = title;
            renderTabStrip();
        }

        @Override
        public void onReceivedIcon(WebView view, android.graphics.Bitmap icon) {
            if (icon == null) return;
            try {
                java.io.ByteArrayOutputStream out = new java.io.ByteArrayOutputStream();
                icon.compress(android.graphics.Bitmap.CompressFormat.PNG, 100, out);
                tab.favicon = "data:image/png;base64," + android.util.Base64.encodeToString(
                        out.toByteArray(), android.util.Base64.NO_WRAP);
            } catch (Exception e) {
                AppLog.w(TAG, "onReceivedIcon failed", e);
            }
        }
    }

    // ── 工具条 ──────────────────────────────────────────────────────────────

    private void setupToolbar() {
        // 回到 ClawBench（这一页唯一的出口）
        findViewById(R.id.btnHome).setOnClickListener(v -> navigateBackToMain());

        // 后退 / 前进
        findViewById(R.id.btnGoBack).setOnClickListener(v -> {
            Tab t = activeTab();
            if (t != null && t.view != null) {
                if (t.view.canGoBack()) t.view.goBack();
                else Toast.makeText(this, R.string.browser_no_history, Toast.LENGTH_SHORT).show();
            }
        });
        findViewById(R.id.btnGoForward).setOnClickListener(v -> {
            Tab t = activeTab();
            if (t != null && t.view != null) {
                if (t.view.canGoForward()) t.view.goForward();
                else Toast.makeText(this, R.string.browser_no_history, Toast.LENGTH_SHORT).show();
            }
        });

        // 刷新
        findViewById(R.id.btnRefresh).setOnClickListener(v -> {
            Tab t = activeTab();
            if (t != null && t.view != null) t.view.reload();
        });

        // 新建标签
        findViewById(R.id.btnAddTab).setOnClickListener(v -> openTab(""));

        // 页内查找
        findViewById(R.id.btnFind).setOnClickListener(v -> showFindBar());

        // 溢出菜单
        findViewById(R.id.btnMore).setOnClickListener(v -> showOverflowMenu());

        // 地址栏：回车导航
        urlBar.setOnEditorActionListener((v, actionId, event) -> {
            if (actionId == EditorInfo.IME_ACTION_GO || actionId == EditorInfo.IME_ACTION_DONE) {
                navigateToUrl();
                return true;
            }
            return false;
        });
    }

    /** 地址栏回车：只在本机地址上加载，外部的交给系统浏览器。 */
    private void navigateToUrl() {
        String input = urlBar.getText().toString().trim();
        if (input.isEmpty()) return;
        if (!input.startsWith("http://") && !input.startsWith("https://")) {
            input = "http://" + input;
        }
        try {
            Uri uri = Uri.parse(input);
            String host = uri.getHost();
            if ("localhost".equals(host) || "127.0.0.1".equals(host)) {
                int uriPort = uri.getPort();
                if (uriPort > 0) localPort = uriPort;
                Tab tab = activeTab();
                if (tab == null) tab = openTab("");
                tab.url = input;
                waitForTunnelAndLoad(tab, input);
            } else {
                startActivity(new Intent(Intent.ACTION_VIEW, uri));
            }
        } catch (Exception e) {
            AppLog.w(TAG, "Invalid URL: " + input, e);
        }
        urlBar.clearFocus();
    }

    /** 地址栏/按钮状态跟着当前标签走。 */
    private void applyStateToChrome() {
        Tab tab = activeTab();
        if (tab == null) return;
        if (tab.url != null && !tab.url.isEmpty()) urlBar.setText(tab.url);
        boolean canBack = tab.view != null && tab.view.canGoBack();
        boolean canForward = tab.view != null && tab.view.canGoForward();
        View back = findViewById(R.id.btnGoBack);
        View fwd = findViewById(R.id.btnGoForward);
        if (back != null) back.setEnabled(canBack);
        if (fwd != null) fwd.setEnabled(canForward);
    }

    /** 溢出菜单：完全照 demo（日志 / 桌面模式 / 清除数据 / 关闭）。 */
    private void showOverflowMenu() {
        android.widget.PopupMenu popup =
                new android.widget.PopupMenu(this, findViewById(R.id.btnMore));
        popup.getMenuInflater().inflate(R.menu.browser_menu, popup.getMenu());
        try {
            java.lang.reflect.Field field = popup.getClass().getDeclaredField("mPopup");
            field.setAccessible(true);
            Object helper = field.get(popup);
            Class<?> helperClass = Class.forName(helper.getClass().getName());
            java.lang.reflect.Method forceShowIcon =
                    helperClass.getMethod("setForceShowIcon", boolean.class);
            forceShowIcon.invoke(helper, true);
        } catch (Exception e) {
            AppLog.w(TAG, "failed to force show menu icons", e);
        }
        popup.getMenu().findItem(R.id.action_desktop_mode).setChecked(desktopMode);
        popup.setOnMenuItemClickListener(item -> {
            int id = item.getItemId();
            if (id == R.id.action_log) {
                showLogBottomSheet();
                return true;
            } else if (id == R.id.action_desktop_mode) {
                toggleDesktopMode();
                return true;
            } else if (id == R.id.action_clear_data) {
                showClearDataDialog();
                return true;
            } else if (id == R.id.action_close) {
                finish();
                return true;
            }
            return false;
        });
        popup.show();
    }

    // ── 页内查找 ────────────────────────────────────────────────────────────

    private void showFindBar() {
        findViewById(R.id.findBar).setVisibility(View.VISIBLE);
        EditText findInput = findViewById(R.id.findInput);
        findInput.setText("");
        findInput.requestFocus();
        findViewById(R.id.findResultCount).setVisibility(View.GONE);
    }

    private void setupFindBar() {
        EditText findInput = findViewById(R.id.findInput);
        findInput.setOnEditorActionListener((v, actionId, event) -> {
            if (actionId == EditorInfo.IME_ACTION_SEARCH) {
                executeFind();
                return true;
            }
            return false;
        });
        findViewById(R.id.btnFindNext).setOnClickListener(v -> {
            Tab t = activeTab();
            if (t != null && t.view != null) t.view.findNext(true);
        });
        findViewById(R.id.btnFindPrev).setOnClickListener(v -> {
            Tab t = activeTab();
            if (t != null && t.view != null) t.view.findNext(false);
        });
        findViewById(R.id.btnFindClose).setOnClickListener(v -> clearFind());
    }

    private void executeFind() {
        Tab t = activeTab();
        if (t == null || t.view == null) return;
        String query = ((EditText) findViewById(R.id.findInput)).getText().toString();
        t.view.setFindListener((active, total, done) -> {
            if (!done) return;
            TextView countView = findViewById(R.id.findResultCount);
            if (total > 0) {
                countView.setText(getString(R.string.browser_find_count,
                        String.valueOf(active + 1), String.valueOf(total)));
            } else {
                countView.setText(R.string.browser_find_no_results);
            }
            countView.setVisibility(View.VISIBLE);
        });
        t.view.findAllAsync(query);
    }

    private void clearFind() {
        Tab t = activeTab();
        if (t != null && t.view != null) t.view.clearMatches();
        findViewById(R.id.findBar).setVisibility(View.GONE);
        findViewById(R.id.findResultCount).setVisibility(View.GONE);
    }

    // ── 下拉刷新 / 边缘滑动 ─────────────────────────────────────────────────

    private void setupSwipeRefresh() {
        swipeRefreshLayout.setOnRefreshListener(() -> {
            Tab t = activeTab();
            if (t != null && t.view != null) t.view.reload();
            else swipeRefreshLayout.setRefreshing(false);
        });
    }

    private void setupEdgeSwipe() {
        float density = getResources().getDisplayMetrics().density;
        edgeSwipeZonePx = (int) (getResources().getDisplayMetrics().widthPixels * 0.15);
        int minSwipePx = (int) (MIN_SWIPE_DP * density);

        edgeSwipeDetector = new GestureDetector(this, new GestureDetector.SimpleOnGestureListener() {
            @Override
            public boolean onFling(MotionEvent e1, MotionEvent e2, float velocityX, float velocityY) {
                if (e1 == null || e2 == null) return false;
                float startX = e1.getX();
                float dx = e2.getX() - e1.getX();
                float dy = Math.abs(e2.getY() - e1.getY());
                if (Math.abs(dx) < minSwipePx || Math.abs(dx) < dy * 1.5f) return false;
                Tab t = activeTab();
                if (t == null || t.view == null) return false;
                if (startX < edgeSwipeZonePx && dx > 0) {
                    if (t.view.canGoBack()) {
                        t.view.goBack();
                        return true;
                    }
                } else if (startX > (getResources().getDisplayMetrics().widthPixels - edgeSwipeZonePx)
                        && dx < 0) {
                    if (t.view.canGoForward()) {
                        t.view.goForward();
                        return true;
                    }
                }
                return false;
            }
        });
    }

    @Override
    public boolean dispatchTouchEvent(MotionEvent ev) {
        if (ev.getAction() == MotionEvent.ACTION_DOWN) {
            float x = ev.getX();
            if (x < edgeSwipeZonePx
                    || x > (getResources().getDisplayMetrics().widthPixels - edgeSwipeZonePx)) {
                edgeSwipeDetector.onTouchEvent(ev);
            }
        } else {
            edgeSwipeDetector.onTouchEvent(ev);
        }
        return super.dispatchTouchEvent(ev);
    }

    // ── 桌面模式 / 清除数据 / 日志 ──────────────────────────────────────────

    /** 桌面模式：换 UA 按电脑网页渲染（放菜单里，带勾选）。 */
    private void toggleDesktopMode() {
        desktopMode = !desktopMode;
        Tab tab = activeTab();
        if (tab == null || tab.view == null) return;
        WebSettings settings = tab.view.getSettings();
        if (desktopMode) {
            settings.setUserAgentString("Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36"
                    + " (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36");
            settings.setUseWideViewPort(true);
            settings.setLoadWithOverviewMode(false);
        } else {
            settings.setUserAgentString(mobileUserAgent);
            settings.setUseWideViewPort(true);
            settings.setLoadWithOverviewMode(true);
        }
        tab.view.reload();
    }

    private void showLogBottomSheet() {
        LogBottomSheet sheet = LogBottomSheet.newInstance();
        logBottomSheet = sheet;
        sheet.show(getSupportFragmentManager(), "log_bottom_sheet");
    }

    /** 清浏览数据前问一句（数据默认留着，用户明确点了才清）。 */
    private void showClearDataDialog() {
        new AlertDialog.Builder(this)
                .setTitle(R.string.browser_clear_title)
                .setMessage(R.string.browser_clear_message)
                .setPositiveButton(R.string.browser_clear_positive, (d, w) -> clearBrowsingData())
                .setNegativeButton(R.string.browser_clear_negative, null)
                .show();
    }

    /** 清 Cookie / 站点存储 / 缓存 / 表单 / 历史，然后重新载入当前页。 */
    private void clearBrowsingData() {
        CookieManager.getInstance().removeAllCookies(null);
        WebStorage.getInstance().deleteAllData();
        Tab t = activeTab();
        if (t != null && t.view != null) {
            t.view.clearCache(true);
            t.view.clearFormData();
            t.view.clearHistory();
        }
        Toast.makeText(this, R.string.browser_clear_done, Toast.LENGTH_SHORT).show();
        if (t != null && t.view != null && t.view.getUrl() != null) {
            t.view.reload();
        }
    }

    // ── 隧道等待 ────────────────────────────────────────────────────────────

    /**
     * 等 SSH 隧道就绪再加载（打开端口时隧道可能还没起来）。
     * 等待期间盖一块提示；超时后点一下重试。
     */
    private void waitForTunnelAndLoad(Tab tab, String url) {
        if (localPort <= 0) {
            loadNow(tab, url);
            return;
        }
        Thread prev = tunnelWaitThread;
        if (prev != null && prev.isAlive()) prev.interrupt();

        tunnelWaitingOverlay.setVisibility(View.VISIBLE);
        tunnelWaitingText.setText(R.string.browser_tunnel_waiting);
        tunnelWaitingOverlay.setOnClickListener(null);
        tunnelWaitingOverlay.setClickable(false);

        tunnelWaitRunning.set(true);
        Thread t = new Thread(() -> {
            int elapsed = 0;
            try {
                while (elapsed < MAX_TUNNEL_WAIT_MS) {
                    if (Thread.interrupted()) return;
                    if (testLocalPort(localPort)) {
                        AppLog.i(TAG, "tunnel ready after " + elapsed + "ms, loading " + url);
                        runOnUiThread(() -> loadNow(tab, url));
                        return;
                    }
                    Thread.sleep(TUNNEL_POLL_INTERVAL_MS);
                    elapsed += TUNNEL_POLL_INTERVAL_MS;
                }
                AppLog.w(TAG, "tunnel wait timed out for port " + localPort);
                runOnUiThread(() -> {
                    tunnelWaitingText.setText(R.string.browser_tunnel_failed);
                    tunnelWaitingOverlay.setOnClickListener(v -> waitForTunnelAndLoad(tab, url));
                    tunnelWaitingOverlay.setClickable(true);
                });
            } catch (InterruptedException e) {
                AppLog.i(TAG, "tunnel wait interrupted");
            } finally {
                tunnelWaitRunning.set(false);
            }
        }, "tunnel-wait");
        tunnelWaitThread = t;
        t.start();
    }

    /** 隧道好了：收起提示、显示网页区、载入网址。 */
    private void loadNow(Tab tab, String url) {
        tunnelWaitingOverlay.setVisibility(View.GONE);
        WebView v = ensureView(tab);
        if (v == null) return;
        tab.url = url;
        tab.error = "";
        urlBar.setText(url);
        v.loadUrl(url);
    }

    /** 本机端口通不通（短超时，本机连接几乎是瞬间的）。 */
    private boolean testLocalPort(int port) {
        try (Socket socket = new Socket()) {
            socket.connect(new InetSocketAddress("127.0.0.1", port), TUNNEL_CONNECT_TIMEOUT_MS);
            return true;
        } catch (Exception e) {
            AppLog.d(TAG, "testLocalPort: port " + port + " not reachable: " + e.getMessage());
            return false;
        }
    }

    // ── 前后台 / 返回主界面 ─────────────────────────────────────────────────

    void pauseWebView() {
        for (Tab t : tabs.values()) {
            if (t.view != null) t.view.onPause();
        }
    }

    void resumeWebView() {
        for (Tab t : tabs.values()) {
            if (t.view != null) t.view.onResume();
        }
    }

    /** 回到主界面（不销毁这一页：回来还是原来那个标签）。 */
    private void navigateBackToMain() {
        navigateBackToMain(null);
    }

    /**
     * 回到主界面。
     *
     * 这里是同一任务内的返回（把主界面那个任务提到前台），不再「先 moveTaskToBack
     * 再重新 startActivity」——那样多一层切换开销，用户感觉是卡了一下。
     */
    void navigateBackToMain(String sessionId) {
        // 告诉主界面「这是从浏览器页面回来的」：它据此只做轻量同步（检查连接
        // 活着 + 刷未读），不做整套重同步——那才是「切回来不跟手」的原因。
        MainActivity main = MainActivity.instance;
        if (main != null) main.markResumedFromBrowserPage();
        try {
            Intent intent = new Intent(this, MainActivity.class);
            intent.setAction(Intent.ACTION_MAIN);
            intent.addCategory(Intent.CATEGORY_LAUNCHER);
            intent.addFlags(Intent.FLAG_ACTIVITY_SINGLE_TOP
                    | Intent.FLAG_ACTIVITY_CLEAR_TOP
                    | Intent.FLAG_ACTIVITY_REORDER_TO_FRONT);
            if (sessionId != null && !sessionId.isEmpty()) {
                intent.putExtra("session_id", sessionId);
            }
            startActivity(intent);
            // 不 finish()：这一页只是退到后面去，回来还是原来那个标签（网页
            // 状态也留着）。真正关掉这一页的是菜单里的「关闭」。
        } catch (Exception e) {
            AppLog.w(TAG, "failed to bring main task to front", e);
        }
    }

    // ── 主题 ────────────────────────────────────────────────────────────────

    private ThemePalette currentPalette() {
        return (intentTheme != null && !intentTheme.isEmpty())
                ? ThemePalette.forId(intentTheme)
                : ThemePalette.current(this);
    }

    /** 页面开着时主界面换了主题：收到广播就重新上色。 */
    private void registerThemeReceiver() {
        themeReceiver = new android.content.BroadcastReceiver() {
            @Override
            public void onReceive(android.content.Context context, Intent intent) {
                String theme = intent != null ? intent.getStringExtra(EXTRA_THEME) : null;
                if (theme == null || theme.isEmpty()) return;
                intentTheme = theme;
                applyThemeColors();
                if (logBottomSheet != null) logBottomSheet.refreshTheme(theme);
            }
        };
        android.content.IntentFilter filter =
                new android.content.IntentFilter(ACTION_THEME_CHANGED);
        // 发的是同包内广播（setPackage 限定本应用）。API 33+ 必须显式声明可见性；
        // 这里用 NOT_EXPORTED 就够——广播只在同一应用内发，外部应用收不到也发不进来。
        if (android.os.Build.VERSION.SDK_INT >= android.os.Build.VERSION_CODES.TIRAMISU) {
            registerReceiver(themeReceiver, filter, android.content.Context.RECEIVER_NOT_EXPORTED);
        } else {
            registerReceiver(themeReceiver, filter);
        }
    }

    /**
     * 把 Web 当前的主题配色应用到本页。
     *
     * 浏览器是独立的一页，颜色必须跟着 Web 里选的主题走：Web 端切主题时经桥
     * 把主题 id 交给原生、原生存进偏好，这里用 {@link ThemePalette#forId} 取
     * 同一份（表是从 web/css/variables.css 抄的，36 个主题都有）。
     *
     * 布局里的 @color/browser_* 是 gruvbox-dark 那一套死值，所以颜色全部在
     * 代码里按主题重新刷一遍。页面打开时调一次，回前台时再调一次——用户在
     * 主界面换了主题再切回来，这里跟着变。
     */
    private void applyThemeColors() {
        ThemePalette p = currentPalette();

        // 页面与工具条。布局根节点自己带着 @color/browser_background（写死的
        // gruvbox-dark），只刷 android.R.id.content 会被它盖住，所以拿根节点刷。
        View content = findViewById(android.R.id.content);
        View root = (content instanceof android.view.ViewGroup
                && ((android.view.ViewGroup) content).getChildCount() > 0)
                ? ((android.view.ViewGroup) content).getChildAt(0)
                : content;
        if (root != null) root.setBackgroundColor(p.bgPrimary);
        // 窗口底也刷一遍：切换动画期间露出的那块不然还是写死的深色。
        getWindow().getDecorView().setBackgroundColor(p.bgPrimary);

        View toolbar = findViewById(R.id.browserToolbar);
        if (toolbar != null) toolbar.setBackgroundColor(p.bgSecondary);
        View tabStrip = findViewById(R.id.tabStrip);
        if (tabStrip != null) tabStrip.setBackgroundColor(p.bgSecondary);
        View findBar = findViewById(R.id.findBar);
        if (findBar != null) findBar.setBackgroundColor(p.bgSecondary);

        // 地址栏 / 查找框：底与文字。原来的 bg_url_bar 是「bg-primary 填充 +
        // bg-tertiary 描边」，所以这里按同一套在代码里重建，不能只
        // setBackgroundColor（那样描边就没了）。
        if (urlBar != null) {
            urlBar.setTextColor(p.textPrimary);
            urlBar.setHintTextColor(p.textHint);
            urlBar.setBackground(fieldBackground(p));
        }
        EditText findInput = findViewById(R.id.findInput);
        if (findInput != null) {
            findInput.setTextColor(p.textPrimary);
            findInput.setHintTextColor(p.textHint);
            findInput.setBackground(fieldBackground(p));
        }

        // 图标按钮：同一个 tint
        int[] iconBtns = {R.id.btnGoBack, R.id.btnGoForward, R.id.btnRefresh,
                R.id.btnFind, R.id.btnMore, R.id.btnAddTab,
                R.id.btnFindPrev, R.id.btnFindNext, R.id.btnFindClose};
        for (int id : iconBtns) {
            View v = findViewById(id);
            if (v instanceof ImageView) {
                ((ImageView) v).setImageTintList(
                        android.content.res.ColorStateList.valueOf(p.textSecondary));
            }
        }
        // 「回到 ClawBench」与 AI 状态灯用强调色（这一页唯一出口 + AI 在动）
        View home = findViewById(R.id.btnHome);
        if (home instanceof ImageView) {
            ((ImageView) home).setImageTintList(
                    android.content.res.ColorStateList.valueOf(p.accent));
        }
        if (aiBadge != null) {
            aiBadge.setImageTintList(android.content.res.ColorStateList.valueOf(p.accent));
        }

        // 查找结果计数
        TextView count = findViewById(R.id.findResultCount);
        if (count != null) count.setTextColor(p.textHint);

        // 隧道等待提示
        if (tunnelWaitingText != null) tunnelWaitingText.setTextColor(p.textHint);
        if (tunnelWaitingOverlay != null) tunnelWaitingOverlay.setBackgroundColor(p.bgPrimary);

        // 进度条：加载进度用主题强调色
        if (progressBar != null
                && android.os.Build.VERSION.SDK_INT >= android.os.Build.VERSION_CODES.LOLLIPOP) {
            progressBar.setProgressTintList(android.content.res.ColorStateList.valueOf(p.accent));
        }

        // 下拉刷新的颜色
        if (swipeRefreshLayout != null) {
            swipeRefreshLayout.setProgressBackgroundColorSchemeColor(p.bgSecondary);
            swipeRefreshLayout.setColorSchemeColors(p.accent);
        }

        // 标签条上的标签（它们每次重建都读主题，这里重画一次让已开着的跟着变）
        renderTabStrip();

        // 状态栏 / 导航栏：与主界面同一套
        getWindow().setStatusBarColor(p.bgSecondary);
        getWindow().setNavigationBarColor(p.bgPrimary);
        applySystemBarIconTone(p);
    }

    /** 输入框底：主题 bg-primary 填充 + bg-tertiary 描边（原来写死在 bg_url_bar 里）。 */
    private android.graphics.drawable.Drawable fieldBackground(ThemePalette p) {
        android.graphics.drawable.GradientDrawable d =
                new android.graphics.drawable.GradientDrawable();
        d.setShape(android.graphics.drawable.GradientDrawable.RECTANGLE);
        // 圆角胶囊：与 demo 的地址栏一致（border-radius 999px）
        d.setCornerRadius(dp(999));
        d.setColor(p.bgPrimary);
        d.setStroke(dp(1), p.bgTertiary);
        return d;
    }

    /** dp 换算成像素（输入框描边这类纯装饰尺寸用）。 */
    private int dp(int value) {
        return Math.round(value * getResources().getDisplayMetrics().density);
    }

    /** 浅色主题用深色状态栏图标，深色主题用浅色（与 MainActivity 同一套）。 */
    private void applySystemBarIconTone(ThemePalette p) {
        if (android.os.Build.VERSION.SDK_INT >= android.os.Build.VERSION_CODES.R) {
            android.view.WindowInsetsController c =
                    getWindow().getDecorView().getWindowInsetsController();
            if (c == null) return;
            int mask = android.view.WindowInsetsController.APPEARANCE_LIGHT_STATUS_BARS
                    | android.view.WindowInsetsController.APPEARANCE_LIGHT_NAVIGATION_BARS;
            c.setSystemBarsAppearance(p.light ? mask : 0, mask);
        } else if (android.os.Build.VERSION.SDK_INT >= android.os.Build.VERSION_CODES.M) {
            int flags = View.SYSTEM_UI_FLAG_LIGHT_STATUS_BAR;
            if (android.os.Build.VERSION.SDK_INT >= android.os.Build.VERSION_CODES.O) {
                flags |= View.SYSTEM_UI_FLAG_LIGHT_NAVIGATION_BAR;
            }
            View decor = getWindow().getDecorView();
            int cur = decor.getSystemUiVisibility();
            decor.setSystemUiVisibility(p.light ? (cur | flags) : (cur & ~flags));
        }
    }
}
