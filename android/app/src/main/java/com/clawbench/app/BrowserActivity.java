package com.clawbench.app;

import android.annotation.SuppressLint;
import android.app.AlertDialog;
import android.content.ClipData;
import android.content.ClipboardManager;
import android.content.Context;
import android.content.Intent;
import android.content.SharedPreferences;
import android.content.res.ColorStateList;
import android.graphics.Bitmap;
import android.graphics.BitmapFactory;
import android.graphics.Color;
import android.graphics.drawable.GradientDrawable;
import android.net.Uri;
import android.net.http.SslError;
import android.os.Bundle;
import android.text.TextUtils;
import android.util.LruCache;
import android.view.ContextMenu;
import android.view.Gravity;
import android.view.MenuItem;
import android.view.View;
import android.view.ViewGroup;
import android.view.inputmethod.EditorInfo;
import android.widget.HorizontalScrollView;
import android.webkit.CookieManager;
import android.webkit.ConsoleMessage;
import android.webkit.SslErrorHandler;
import android.webkit.ValueCallback;
import android.webkit.WebChromeClient;
import android.webkit.WebResourceError;
import android.webkit.WebResourceRequest;
import android.webkit.WebSettings;
import android.webkit.WebStorage;
import android.webkit.WebView;
import android.webkit.WebViewClient;
import android.widget.BaseAdapter;
import android.widget.EditText;
import android.widget.FrameLayout;
import android.widget.ImageView;
import android.widget.LinearLayout;
import android.widget.ListView;
import android.widget.ProgressBar;
import android.widget.TextView;
import android.widget.Toast;

import androidx.appcompat.app.AppCompatActivity;
import androidx.swiperefreshlayout.widget.SwipeRefreshLayout;

import org.json.JSONArray;
import org.json.JSONObject;

import java.net.InetSocketAddress;
import java.net.Socket;
import java.text.SimpleDateFormat;
import java.util.ArrayList;
import java.util.Date;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Locale;
import java.util.Map;
import java.util.concurrent.atomic.AtomicBoolean;

/**
 * 浏览器页面：一个独立 Activity（和主界面并列，谁也不盖谁）。
 *
 * 为什么是独立页面：安卓的 WebView 里放不了第二个 WebView，所以以前浏览器
 * 是把网页当原生视图盖在主界面上——盖在最上层的后果是页面里任何浮层都盖不住
 * 它。改成两个并列的页面之后，网页和界面互不覆盖，遮挡问题从根上消失。
 *
 * 界面照 Chrome 移动版（用户给的截图）：顶部一条工具条
 * （首页 / 地址栏（只显示域名）/「+」/ AI 状态 / 标签数 / 更多），
 * 没有后退、前进、刷新按钮（返回键退历史，刷新在菜单里）。往下是进度条、
 * 查找条、网页区 / 新标签页 / 加载失败页。
 * 浮层：地址栏搜索页（点地址栏展开）、标签切换器（带缩略图 + 搜索标签页）、
 * 右上角弹出菜单、列表抽屉（历史记录 / 书签 / 最近打开的标签页共用）。
 *
 * 颜色不写死：{@link #applyThemeColors()} 按 Web 当前主题（{@link ThemePalette}）
 * 把这一页的每个控件刷一遍，Web 换主题这一页跟着换。
 *
 * 生命周期：
 * - 硬件返回键：先关浮层，再退网页历史，都没有时回到主界面（不销毁这一页）。
 * - 菜单里的「关闭」才是真的关掉这一页。
 * - 主界面再次打开同一个地址时复用这一页（singleTask + onNewIntent）。
 */
public class BrowserActivity extends AppCompatActivity {

    private static final String TAG = "ClawBench-Browser";

    /** Intent extra：主界面把当前主题 id 带过来（跨进程偏好不保证立即可见）。 */
    static final String EXTRA_THEME = "theme";

    /**
     * 主界面换主题时发这条广播。
     *
     * 页面与主界面现在同进程，本来可以直接读偏好——但偏好是异步落盘的，刚写进去
     * 的值不保证马上读得到；广播是同步送达的，所以主题变化走这条，不靠轮询。
     */
    static final String ACTION_THEME_CHANGED = "com.clawbench.app.ACTION_THEME_CHANGED";

    /** 标签上限：与桌面端同一个数（开多了吃内存）。 */
    private static final int MAX_TABS = 8;

    /** 选文件（网页里的上传控件）的请求码。 */
    private static final int REQUEST_FILE_CHOOSER = 4201;

    /** 偏好文件名（与 ThemePalette / MainActivity 同一个）。 */
    private static final String PREFS_NAME = ThemePalette.PREFS_NAME;
    private static final String KEY_HISTORY = "browser_history";
    private static final String KEY_SAVED_TABS = "browser_saved_tabs";
    private static final String KEY_DESKTOP_MODE = "browser_desktop_mode";
    private static final String KEY_BOOKMARKS = "browser_bookmarks";
    private static final String KEY_RECENT_CLOSED = "browser_recent_closed";

    /** 「最近打开的标签页」最多留几条。 */
    private static final int RECENT_CLOSED_MAX = 20;

    /** 桌面模式的 UA（菜单里勾上之后所有标签都用它）。 */
    private static final String DESKTOP_UA = "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36"
            + " (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36";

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

    /**
     * 浏览器页面此刻是不是在用户眼前（或者正在被打开）。
     *
     * `launching` 是给「主界面刚调 startActivity、这一页的 onResume 还没跑」那
     * 一小段窗口用的：那会儿主界面已经走了 onPause，单看 `foreground` 会判成
     * 「App 进后台了」，前端就把 WebSocket 断掉——服务端随即清掉浏览器认领，
     * AI 的 browser_* 命令没人接（正是「切到浏览器页面就没反应」）。
     */
    private static volatile boolean foreground = false;
    private static volatile boolean launching = false;

    /** 主界面在 startActivity 之前调：接下来这一下 onPause 是被这一页盖住，不是进后台。 */
    static void markLaunching() {
        launching = true;
    }

    /**
     * 主界面回到前台时清掉「正在打开」那个标记。
     *
     * 正常路径上这一页的 onResume 会清（见下）；清不掉只剩一种可能——那次
     * startActivity 根本没打开这一页（异常 / 被系统拦了）。留着它会让
     * `isAppInForeground` 永远为真，App 真退到后台也不断连。
     */
    static void clearLaunching() {
        launching = false;
    }

    /** 这一页在用户眼前吗（含「正在被打开」那一瞬）。 */
    static boolean isInForeground() {
        return foreground || launching;
    }

    /** 网页区里每个标签一个 WebView，全部摆在这个容器里（一次只显示一个）。 */
    private FrameLayout webContainer;
    /** 顶部地址栏：只显示域名，点一下展开搜索页（不是输入框）。 */
    private TextView urlBar;
    /** 地址栏胶囊外框（放大镜 + 网址 + 收藏星标）；新标签页上整条收起刷它的显隐。 */
    private View urlBarBox;
    private LinearLayout topTabRow;
    private HorizontalScrollView topTabScroll;
    private ProgressBar progressBar;
    private ImageView aiBadge;
    private TextView btnTabs;
    /** 页签条末尾的「+」（新建标签）。 */
    private View btnStripNewTab;
    private View btnMore;
    private View btnStop;
    private BrowserLogBuffer logBuffer;
    private BrowserHistory history;
    private BrowserBookmarks bookmarks;
    /** 最近关掉的标签（菜单 →「最近打开的标签页」），最新的在前。 */
    private final List<BrowserTabs.Entry> recentlyClosed = new ArrayList<>();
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

    /** 本机地址提示横幅：打开 127.0.0.1 / localhost 且没有映射时出现。 */
    private View loopbackOfferBanner;
    private TextView loopbackOfferText;
    /** 横幅对应的目标端口（0 = 当前没在问）。 */
    private int loopbackOfferPort = 0;
    /** 横幅是在哪个标签上弹出来的（切标签 / 关标签时据此收起或定位）。 */
    private String loopbackOfferTabId = "";
    /** 横幅对应的原始网址（确认后据此改写）。 */
    private String loopbackOfferUrl = "";
    /** 用户点过「不用」的端口：本次打开期间不再问。 */
    private final java.util.Set<Integer> loopbackDeclinedPorts = new java.util.HashSet<>();

    /** 新标签页（空白标签时盖住网页区）：搜索框 + 常用站点 + 「继续使用此标签页」。 */
    private View newTabPage;
    private LinearLayout newTabSites;
    private EditText newTabSearch;
    private View newTabContinue;
    private View continueFavBox;
    private TextView continueFav;
    private ImageView continueFavIcon;
    private TextView continueTitle;
    private TextView continueUrl;

    /** 地址栏搜索页（点顶部地址栏展开）：输入框 + 当前页卡片 + 常用站点 + 联想。 */
    private View addressOverlay;
    private EditText overlayInput;
    private View overlayPageCard;
    private LinearLayout overlaySites;
    private View overlayPageFavBox;
    private TextView overlayPageFav;
    private ImageView overlayPageFavIcon;
    private TextView overlayPageTitle;
    private TextView overlayPageUrl;

    /**
     * 站点图标（data URL → 位图）的解码缓存：同一个站点的图标会被标签切换器、
     * 列表抽屉、常用站点反复用到，每次现解码没必要。
     */
    private final LruCache<String, Bitmap> faviconCache = new LruCache<>(64);

    /** 标签切换器浮层（带缩略图的卡片网格 + 搜索标签页）。 */
    private View tabSwitcher;
    private LinearLayout tabCardGrid;
    private EditText tabSearch;
    private TextView tabSearchEmpty;
    /** 标签切换器里的搜索词（空 = 不过滤）。 */
    private String tabFilter = "";
    /** 上次画标签网格时用的列数（屏宽变了要重画，见 setupOverlays 里的布局回调）。 */
    private int tabGridRenderedCols = 0;
    /** 标签网格最多排几列（再宽也不无限加：标签上限 8 个 + 一张「新标签页」）。 */
    private static final int MAX_TAB_GRID_COLUMNS = 8;
    /** 一张标签卡片至少要有这么宽，列数按它从可用宽度算出来。 */
    private static final int TAB_CARD_MIN_WIDTH_DP = 150;

    /** 右上角菜单、列表抽屉（历史/书签/最近关闭共用）、它们共用的遮罩。 */
    private View menuPopup;
    private View sheetScrim;
    private View listSheet;
    private TextView sheetTitle;
    private TextView sheetEmpty;
    private TextView btnSheetClear;
    private ListView sheetList;
    /** 列表抽屉现在显示的是哪一种（见 SHEET_* 常量）。 */
    private int sheetMode = SHEET_HISTORY;

    private static final int SHEET_HISTORY = 1;
    private static final int SHEET_BOOKMARKS = 2;
    private static final int SHEET_RECENT_CLOSED = 3;

    /** 地址栏联想下拉（在搜索页里）。 */
    private ListView suggestList;
    private final List<BrowserHistory.Suggestion> suggestions = new ArrayList<>();

    /** 加载失败页（取代以前一句 Toast）。 */
    private View loadErrorView;
    private TextView loadErrorText;
    private TextView loadErrorUrl;

    /** 页内查找条。 */
    private View findBar;

    /** 网页里选了文件时，等系统选完要交回去的回调。 */
    private ValueCallback<Uri[]> pendingFileCallback;

    /** 长按菜单里那一条的命中结果（网页里的链接 / 图片）。 */
    private WebView.HitTestResult longPressHit;

    /** 隧道等待线程的互斥开关（同一时刻只该有一个在等）。 */
    private final AtomicBoolean tunnelWaitRunning = new AtomicBoolean(false);

    /** 隧道等待线程的引用（换地址时打断上一个）。 */
    private volatile Thread tunnelWaitThread = null;

    private static final int MAX_TUNNEL_WAIT_MS = 30000;
    private static final int TUNNEL_POLL_INTERVAL_MS = 500;
    private static final int TUNNEL_CONNECT_TIMEOUT_MS = 300;
    private String pendingUrl = null;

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
        /** 标签切换器里那张预览图（离开这个标签 / 打开切换器时抓一张）；null = 还没抓到。 */
        Bitmap thumbnail;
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

    /**
     * 按 id 找标签；找不到就落到当前标签上（没有就开一个空白标签）。
     *
     * @param tabId 前端/桥接入口报来的 id，可能不是这一页认识的
     */
    private Tab resolveTab(String tabId) {
        if (tabId != null && !tabId.isEmpty()) {
            Tab t = tabs.get(tabId);
            if (t != null) return t;
        }
        Tab active = activeTab();
        if (active == null) active = openTab("");
        return active;
    }

    /**
     * 前端报来「显示这个标签」。
     *
     * 只认这一页自己的标签（认得就切过去）；前端那一套 id 不认识就什么也不做。
     * 早先这里会「按前端的 id 新建标签」——那是把两套标签混在一起的源头。
     */
    void showTab(String tabId, String rectJson) {
        if (tabId == null || tabId.isEmpty()) return;
        if (tabs.containsKey(tabId)) switchTab(tabId);
    }

    /**
     * 前端说「都藏起来」（切走页签 / 关掉页签）——**这里什么也不做**。
     *
     * 这条指令是给「网页盖在主界面页签上」那套用的：那时不藏的话，一块网页会
     * 浮在别的界面上。现在网页在这一页自己的布局里，只有当前标签可见，不存在
     * 盖住别人的问题。反过来，照做的话会把这一页的网页全藏掉——用户从主界面
     * 再点回来就是一片空白（面板那边空白标签一直在报「藏起来」）。
     */
    void hideTabs() {
        AppLog.d(TAG, "hideTabs: ignored (page owns its own visibility)");
    }

    /** 关掉一个标签（前端关标签时调）。 */
    void closeTabById(String tabId) {
        if (tabId != null && tabs.containsKey(tabId)) closeTab(tabId);
    }

    /** 载入一个网址到某个标签。 */
    void loadInTab(String tabId, String url) {
        if (url == null || url.isEmpty()) return;
        if (!EmbeddedBrowser.isAllowedUrl(url)) {
            AppLog.w(TAG, "loadInTab: refused " + url);
            return;
        }
        Tab tab = resolveTab(tabId);
        if (tab == null) return;
        tab.url = url;
        tab.error = "";
        loadNow(tab, url);
    }

    /** 刷新某个标签。 */
    void reloadTab(String tabId) {
        Tab t = resolveTab(tabId);
        if (t != null && t.view != null) t.view.reload();
    }

    /** 停止加载某个标签。 */
    void stopTab(String tabId) {
        Tab t = resolveTab(tabId);
        if (t != null && t.view != null) t.view.stopLoading();
    }

    /** 某个标签后退。 */
    void goBackTab(String tabId) {
        Tab t = resolveTab(tabId);
        if (t != null && t.view != null && t.view.canGoBack()) t.view.goBack();
    }

    /** 某个标签前进。 */
    void goForwardTab(String tabId) {
        Tab t = resolveTab(tabId);
        if (t != null && t.view != null && t.view.canGoForward()) t.view.goForward();
    }

    /** 页内查找（结果写回标签状态）。 */
    void findInTab(String tabId, String query) {
        Tab t = resolveTab(tabId);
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

    /**
     * AI 正在动这一页：把工具条上那个小机器人亮出来（demo 里的 AI 状态）。
     * 一条命令执行完就熄掉——它不是常驻指示灯。
     */
    private void setAiWorking(boolean working) {
        if (aiBadge == null) return;
        aiBadge.setVisibility(working ? View.VISIBLE : View.GONE);
    }

    /** 在某个标签的网页里跑一段脚本；结果经 BrowserHost.dispatchBrowserResult 交回。 */
    void evalInTab(String tabId, String reqId, String code) {
        Tab t = resolveTab(tabId);
        if (t == null || t.view == null) {
            dispatchBrowserResult(reqId, "{\"ok\":false,\"error\":\"notReady\"}");
            return;
        }
        if (code == null) code = "";
        setAiWorking(true);
        t.view.evaluateJavascript(code, value -> {
            setAiWorking(false);
            String v = value == null ? "null" : value;
            dispatchBrowserResult(reqId, "{\"ok\":true,\"value\":" + v + "}");
        });
    }

    /** 截一张某个标签网页的图（JPEG base64）。 */
    void captureTab(String tabId, String reqId) {
        Tab t = resolveTab(tabId);
        if (t == null || t.view == null) {
            dispatchBrowserResult(reqId, "{\"ok\":false,\"error\":\"notReady\"}");
            return;
        }
        setAiWorking(true);
        try {
            int w = t.view.getWidth();
            int h = t.view.getHeight();
            if (w <= 0 || h <= 0) {
                dispatchBrowserResult(reqId, "{\"ok\":false,\"error\":\"notVisible\"}");
                return;
            }
            Bitmap bmp = Bitmap.createBitmap(w, h, Bitmap.Config.ARGB_8888);
            android.graphics.Canvas canvas = new android.graphics.Canvas(bmp);
            t.view.draw(canvas);
            int maxW = 1280;
            if (w > maxW) {
                int nh = (int) Math.round(h * (maxW / (double) w));
                Bitmap scaled = Bitmap.createScaledBitmap(bmp, maxW, Math.max(1, nh), true);
                bmp.recycle();
                bmp = scaled;
            }
            java.io.ByteArrayOutputStream out = new java.io.ByteArrayOutputStream();
            bmp.compress(Bitmap.CompressFormat.JPEG, 60, out);
            bmp.recycle();
            String b64 = android.util.Base64.encodeToString(
                    out.toByteArray(), android.util.Base64.NO_WRAP);
            dispatchBrowserResult(reqId, "{\"ok\":true,\"image\":\"" + b64 + "\"}");
        } catch (Exception e) {
            AppLog.w(TAG, "captureTab failed", e);
            dispatchBrowserResult(reqId, "{\"ok\":false,\"error\":\"captureFailed\"}");
        } finally {
            setAiWorking(false);
        }
    }

    /** 某个标签当前状态的 JSON（前端对齐用）。 */
    String tabStateJson(String tabId) {
        Tab t = resolveTab(tabId);
        if (t == null) return "{}";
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
            // 字段都是基本类型，不该发生。
        }
        return o.toString();
    }

    /**
     * 全部标签的列表（JSON 数组），给 AI 的 browser_tabs 用。
     *
     * 安卓上主界面里已经没有浏览器页签（内置那个不再出现），所以 AI 的标签
     * 命令得有一条不经过前端面板的路——这一页自己就是那份数据的主人。
     */
    String tabsJson() {
        JSONArray arr = new JSONArray();
        for (Tab t : tabs.values()) {
            try {
                JSONObject o = new JSONObject();
                o.put("id", t.id);
                o.put("title", t.title == null ? "" : t.title);
                o.put("url", t.url == null ? "" : t.url);
                o.put("active", t.id.equals(activeTabId));
                arr.put(o);
            } catch (Exception ignored) {
                // 字段都是基本类型，不该发生。
            }
        }
        return arr.toString();
    }

    /** 切到某个标签（AI 的 browser_tab 用）。 */
    void switchToTab(String tabId) {
        if (tabId != null && tabs.containsKey(tabId)) switchTab(tabId);
    }

    /** 新开一个标签（AI 的 browser_new_tab 用）；返回新标签的 id。 */
    String newTabFromAi(String url) {
        if (url != null && !url.isEmpty() && !EmbeddedBrowser.isAllowedUrl(url)) {
            AppLog.w(TAG, "newTabFromAi: refused " + url);
            return "";
        }
        Tab tab = openTab(url == null ? "" : url);
        return tab == null ? "" : tab.id;
    }

    // ── 状态与结果 ──────────────────────────────────────────────────────────

    /** 状态变了：刷到这一页自己的控件上（地址栏、前进后退能不能点）。 */
    void dispatchBrowserState(String stateJson) {
        runOnUiThread(this::applyStateToChrome);
    }

    /**
     * 把一次异步请求（执行脚本 / 截图）的结果交回前端。
     *
     * 走 `FrontendBridge` 那个登记处（弱引用指向「正在收前端 JS 调用的那个
     * WebView」），不再经过 `MainActivity.instance`：那个静态引用会被任意一个
     * 实例的 `onDestroy` 清掉，清掉之后这里就只能记一条日志，前端那个等结果的
     * Promise 永远不 resolve，AI 的命令只能等满 30 秒超时。
     */
    void dispatchBrowserResult(String reqId, String payloadJson) {
        FrontendBridge.dispatchBrowserResult(reqId, payloadJson);
    }

    // ── 生命周期 ────────────────────────────────────────────────────────────

    @SuppressLint("SetJavaScriptEnabled")
    @Override
    protected void onCreate(Bundle savedInstanceState) {
        super.onCreate(savedInstanceState);
        setContentView(R.layout.activity_browser);

        webContainer = findViewById(R.id.webContainer);
        urlBar = findViewById(R.id.urlBar);
        urlBarBox = findViewById(R.id.urlBarBox);
        topTabRow = findViewById(R.id.topTabRow);
        topTabScroll = findViewById(R.id.topTabScroll);
        progressBar = findViewById(R.id.progressBar);
        aiBadge = findViewById(R.id.aiBadge);
        btnTabs = findViewById(R.id.btnTabs);
        btnStripNewTab = findViewById(R.id.btnStripNewTab);
        btnMore = findViewById(R.id.btnMore);
        btnStop = findViewById(R.id.btnStop);
        tunnelWaitingOverlay = findViewById(R.id.tunnelWaitingOverlay);
        tunnelWaitingText = findViewById(R.id.tunnelWaitingText);
        loopbackOfferBanner = findViewById(R.id.loopbackOfferBanner);
        loopbackOfferText = findViewById(R.id.loopbackOfferText);
        if (loopbackOfferBanner != null) {
            View create = findViewById(R.id.btnLoopbackOfferCreate);
            if (create != null) create.setOnClickListener(v -> confirmLoopbackOffer());
            View dismiss = findViewById(R.id.btnLoopbackOfferDismiss);
            if (dismiss != null) dismiss.setOnClickListener(v -> dismissLoopbackOffer());
            View close = findViewById(R.id.btnLoopbackOfferClose);
            if (close != null) close.setOnClickListener(v -> dismissLoopbackOffer());
        }
        swipeRefreshLayout = findViewById(R.id.swipeRefreshLayout);
        newTabPage = findViewById(R.id.newTabPage);
        newTabSites = findViewById(R.id.newTabSites);
        newTabSearch = findViewById(R.id.newTabSearch);
        newTabContinue = findViewById(R.id.newTabContinue);
        continueFavBox = findViewById(R.id.continueFavBox);
        continueFav = findViewById(R.id.continueFav);
        continueFavIcon = findViewById(R.id.continueFavIcon);
        continueTitle = findViewById(R.id.continueTitle);
        continueUrl = findViewById(R.id.continueUrl);
        addressOverlay = findViewById(R.id.addressOverlay);
        overlayInput = findViewById(R.id.overlayInput);
        overlayPageCard = findViewById(R.id.overlayPageCard);
        overlaySites = findViewById(R.id.overlaySites);
        overlayPageFavBox = findViewById(R.id.overlayPageFavBox);
        overlayPageFav = findViewById(R.id.overlayPageFav);
        overlayPageFavIcon = findViewById(R.id.overlayPageFavIcon);
        overlayPageTitle = findViewById(R.id.overlayPageTitle);
        overlayPageUrl = findViewById(R.id.overlayPageUrl);
        tabSwitcher = findViewById(R.id.tabSwitcher);
        tabCardGrid = findViewById(R.id.tabCardGrid);
        tabSearch = findViewById(R.id.tabSearch);
        tabSearchEmpty = findViewById(R.id.tabSearchEmpty);
        menuPopup = findViewById(R.id.menuPopup);
        sheetScrim = findViewById(R.id.sheetScrim);
        listSheet = findViewById(R.id.listSheet);
        sheetTitle = findViewById(R.id.sheetTitle);
        sheetEmpty = findViewById(R.id.sheetEmpty);
        btnSheetClear = findViewById(R.id.btnSheetClear);
        sheetList = findViewById(R.id.sheetList);
        suggestList = findViewById(R.id.suggestList);
        loadErrorView = findViewById(R.id.loadErrorView);
        loadErrorText = findViewById(R.id.loadErrorText);
        loadErrorUrl = findViewById(R.id.loadErrorUrl);
        findBar = findViewById(R.id.findBar);

        logBuffer = new BrowserLogBuffer(500);
        history = BrowserHistory.parse(prefs().getString(KEY_HISTORY, ""));
        bookmarks = BrowserBookmarks.parse(prefs().getString(KEY_BOOKMARKS, ""));
        desktopMode = prefs().getBoolean(KEY_DESKTOP_MODE, false);
        // 最近关掉的标签（BrowserTabs 那套行列只要 url/title，这里用不上 active）。
        for (BrowserTabs.Entry e : BrowserTabs.parse(
                prefs().getString(KEY_RECENT_CLOSED, ""), RECENT_CLOSED_MAX)) {
            recentlyClosed.add(e);
        }
        currentPage = this;
        // 这一页活了：告诉主界面的前端「这台设备现在有浏览器页签了」——它据此
        // 认领（AI 的命令才会推过来）。页开着才认领，见 useBrowserPanel 的
        // installAndroidBrowserChannel。
        FrontendBridge.dispatchBrowserPageState(true);
        intentTheme = getIntent().getStringExtra(EXTRA_THEME);

        setupTopBar();
        setupAddressOverlay();
        setupFindBar();
        setupSwipeRefresh();
        setupGestureExclusion();
        setupClearButtons();
        setupOverlays();
        setupNewTabPage();
        setupSuggestions();
        applyThemeColors();
        registerThemeReceiver();

        // 从 Intent 里的地址开第一个标签
        int port = getIntent().getIntExtra("port", 0);
        String protocol = getIntent().getStringExtra("protocol");
        String host = getIntent().getStringExtra("host");
        String path = getIntent().getStringExtra("path");
        if (port > 0 && protocol != null) {
            String urlPath = (path != null && !path.isEmpty()) ? path : "/";
            String initialUrl = protocol + "://localhost:" + port + urlPath;
            // 记下「上一次要打开的地址」：onNewIntent 靠它判「同一个地址，别重复加载」。
            pendingUrl = initialUrl;
            openTab(initialUrl);
        } else if (!restoreTabs()) {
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

        // 同一个地址且当前标签就是它：不重复加载（用户只是切回来）。
        // 比较的是「上一次要打开的那个地址」而不是 tab.url——后者会被重定向
        // 后的最终地址覆盖，那样同一个地址再来时经常判不相等，多开一个标签。
        Tab cur = activeTab();
        if (cur != null && newUrl.equals(pendingUrl)) {
            AppLog.i(TAG, "onNewIntent: same URL, skip reload: " + newUrl);
            switchTab(cur.id);
            return;
        }
        pendingUrl = newUrl;
        openTab(newUrl);
    }

    @Override
    protected void onPause() {
        super.onPause();
        foreground = false;
        launching = false;
        // 网页不在这里暂停：这一下多半是被主界面盖住（用户回聊天页看 AI 干活），
        // 网页必须继续跑——暂停了它系统就当成不可见，截图可能画成空白。
        // 只有整个 App 都不在前台时才暂停，见 onStop。
        persistTabs();
        persistHistory();
    }

    @Override
    protected void onResume() {
        super.onResume();
        foreground = true;
        launching = false;
        resumeWebView();
        // 用户在别处换了主题再切回来：重新读一次当前主题，颜色跟着变。
        applyThemeColors();
    }

    /**
     * 这一页退到后面时该不该暂停网页：只有整个 App 都不在前台才暂停。
     *
     * 判据用 `MainActivity.isForeground`（它 onResume 置 true、onPause 置 false）：
     * 切页的顺序是「这一页 onPause → 主界面 onResume → 这一页 onStop」，到 onStop
     * 这一刻它已经是准确答案；在 onPause 那一刻还判不出来（主界面还没回来）。
     */
    boolean shouldPauseWebOnStop() {
        return !MainActivity.isForeground;
    }

    @Override
    protected void onStop() {
        super.onStop();
        if (shouldPauseWebOnStop()) pauseWebView();
    }

    @Override
    protected void onDestroy() {
        foreground = false;
        launching = false;
        Thread t = tunnelWaitThread;
        if (t != null && t.isAlive()) {
            t.interrupt();
        }
        if (currentPage == this) currentPage = null;
        // 这一页没了：告诉主界面的前端「这台设备不再有浏览器页签」，它据此释放
        // 认领——留着一条已经不存在的认领，AI 会把命令推给空气直到超时。
        FrontendBridge.dispatchBrowserPageState(false);
        // 选文件期间页面被销毁：网页那边还等这个回调，不回一次就永远等下去。
        if (pendingFileCallback != null) {
            try {
                pendingFileCallback.onReceiveValue(null);
            } catch (Exception ignored) {
                // 页面已经在走了，交不回也没关系。
            }
            pendingFileCallback = null;
        }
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

    /**
     * 硬件返回键：先关浮层，再退网页历史，都没有时回到主界面。
     */
    @Override
    public void onBackPressed() {
        if (addressOverlay != null && addressOverlay.getVisibility() == View.VISIBLE) {
            hideAddressOverlay();
            return;
        }
        if (tabSwitcher != null && tabSwitcher.getVisibility() == View.VISIBLE) {
            hideTabSwitcher();
            return;
        }
        if (isSheetsVisible()) {
            hideSheets();
            return;
        }
        if (findBar != null && findBar.getVisibility() == View.VISIBLE) {
            clearFind();
            return;
        }
        Tab tab = activeTab();
        if (tab != null && tab.view != null && tab.view.canGoBack()) {
            tab.view.goBack();
        } else {
            navigateBackToMain();
        }
    }

    // ── 偏好（历史 / 会话恢复 / 桌面模式） ──────────────────────────────────

    private SharedPreferences prefs() {
        return getSharedPreferences(PREFS_NAME, Context.MODE_PRIVATE);
    }

    /** 把历史写回偏好（一条一行的文本，见 BrowserHistory.serialize）。 */
    private void persistHistory() {
        try {
            prefs().edit().putString(KEY_HISTORY, history == null ? "" : history.serialize()).apply();
        } catch (Exception e) {
            AppLog.w(TAG, "persistHistory failed", e);
        }
    }

    /** 把当前标签表写回偏好：下次打开这一页还能接着看（会话恢复）。 */
    private void persistTabs() {
        try {
            List<BrowserTabs.Entry> entries = new ArrayList<>();
            for (Tab t : tabs.values()) {
                if (t.url == null || t.url.isEmpty()) continue;
                // 当前标签用每条自己的标记（不写数组下标：下标在恢复时跳过某个
                // 不合法网址之后会对不上号，当前标签就标错了）。
                entries.add(new BrowserTabs.Entry(t.url, t.title, t.id.equals(activeTabId),
                        t.favicon));
            }
            prefs().edit()
                    .putString(KEY_SAVED_TABS, BrowserTabs.serialize(entries, MAX_TABS))
                    .apply();
        } catch (Exception e) {
            AppLog.w(TAG, "persistTabs failed", e);
        }
    }

    /**
     * 恢复上次的标签（会话恢复）。
     *
     * @return 恢复了没有（没恢复时调用方会开一个空白标签）
     */
    private boolean restoreTabs() {
        try {
            List<BrowserTabs.Entry> saved =
                    BrowserTabs.parse(prefs().getString(KEY_SAVED_TABS, ""), MAX_TABS);
            if (saved.isEmpty()) return false;
            String activeId = "";
            for (BrowserTabs.Entry e : saved) {
                Tab tab = openTabInBackground(e.title);
                tab.url = e.url;
                tab.favicon = e.favicon;
                if (e.active) activeId = tab.id;
                loadRestored(tab, e.url);
            }
            if (tabs.isEmpty()) return false;
            switchTab(activeId.isEmpty() ? tabs.keySet().iterator().next() : activeId);
            return true;
        } catch (Exception e) {
            AppLog.w(TAG, "restoreTabs failed", e);
            return false;
        }
    }

    /**
     * 恢复一个标签的网址：与地址栏回车同一条规则（只有端口有映射才等隧道）。
     */
    private void loadRestored(Tab tab, String url) {
        loadOrWaitForTunnel(tab, url);
    }

    // ── 标签管理 ────────────────────────────────────────────────────────────

    /**
     * 开一个新标签并切过去。
     *
     * @param url 网址；空串表示空白标签（用户自己敲地址）
     */
    Tab openTab(String url) {
        if (tabs.size() >= MAX_TABS) {
            AppLog.w(TAG, "openTab: tab limit reached (" + MAX_TABS + ")");
            Toast.makeText(this, getString(R.string.browser_tab_limit, MAX_TABS),
                    Toast.LENGTH_SHORT).show();
            // 返回 null 而不是当前标签：调用方拿它当「新开的那个」，把当前标签的
            // id 交回去会让 AI 以为真开了新标签（newTabFromAi 就是这么用的）。
            return null;
        }
        Tab tab = openTabInBackground("");
        if (url != null && !url.isEmpty()) {
            tab.url = url;
            loadOrWaitForTunnel(tab, url);
        }
        switchTab(tab.id);
        return tab;
    }

    /** 建一个标签（不切过去、不载入）——恢复会话与 openTab 共用。 */
    private Tab openTabInBackground(String title) {
        tabSeq += 1;
        Tab tab = new Tab("t" + tabSeq);
        tab.title = title == null ? "" : title;
        tabs.put(tab.id, tab);
        return tab;
    }

    /** 切到一个标签：只显示它的网页，其余藏起来；地址栏/按钮跟着它走。 */
    private void switchTab(String tabId) {
        if (!tabs.containsKey(tabId)) return;
        // 离开当前标签前抓一张它的缩略图（标签切换器里那张预览）。
        Tab leaving = activeTab();
        if (leaving != null && !leaving.id.equals(tabId)) captureThumbnail(leaving);
        activeTabId = tabId;
        if (!loopbackOfferTabId.isEmpty() && !loopbackOfferTabId.equals(tabId)) {
            hideLoopbackOffer();
        }
        for (Tab t : tabs.values()) {
            if (t.view != null) {
                t.view.setVisibility(t.id.equals(tabId) ? View.VISIBLE : View.GONE);
            }
        }
        hideTabSwitcher();
        applyStateToChrome();
    }

    /** 关掉一个标签；关掉最后一个时留一个空白标签（不让这一页空着）。 */
    private void closeTab(String tabId) {
        Tab tab = tabs.remove(tabId);
        if (tab == null) return;
        if (tabId.equals(loopbackOfferTabId)) hideLoopbackOffer();
        // 记住它：菜单里「最近打开的标签页」能把它重新打开。
        pushRecentlyClosed(tab.url, tab.title, tab.favicon);
        destroyTabView(tab);
        if (tabs.isEmpty()) {
            activeTabId = "";
            openTab("");
            return;
        }
        if (tabId.equals(activeTabId)) {
            switchTab(tabs.keySet().iterator().next());
        } else {
            applyStateToChrome();
        }
    }

    /** 关掉全部标签（标签切换器上的「关闭全部」）：留一个空白标签。 */
    private void closeAllTabs() {
        List<Tab> all = new ArrayList<>(tabs.values());
        tabs.clear();
        for (Tab t : all) {
            pushRecentlyClosed(t.url, t.title, t.favicon);
            destroyTabView(t);
        }
        activeTabId = "";
        hideTabSwitcher();
        openTab("");
    }

    /** 把网页视图拆掉（先离开页面再 destroy，避免留下活着的文档）。 */
    private void destroyTabView(Tab tab) {
        WebView v = tab.view;
        tab.view = null;
        if (v == null) return;
        try {
            v.loadUrl("about:blank");
            if (v.getParent() instanceof ViewGroup) {
                ((ViewGroup) v.getParent()).removeView(v);
            }
            v.destroy();
        } catch (Exception e) {
            AppLog.w(TAG, "destroyTabView failed", e);
        }
    }

    // ── 顶部工具条 / 状态 ───────────────────────────────────────────────────

    private void setupTopBar() {
        // 首页：回新标签页（Chrome 那个房子）
        findViewById(R.id.btnHome).setOnClickListener(v -> goHome());

        // 地址栏：只显示域名，点一下展开搜索页（它本身不是输入框）
        urlBar.setOnClickListener(v -> showAddressOverlay());

        // 后退 / 前进 / 刷新（工具条上那三颗；没有历史的那两颗由 applyStateToChrome 置灰）
        findViewById(R.id.btnBack).setOnClickListener(v -> {
            Tab t = activeTab();
            if (t != null && t.view != null && t.view.canGoBack()) t.view.goBack();
        });
        findViewById(R.id.btnForward).setOnClickListener(v -> {
            Tab t = activeTab();
            if (t != null && t.view != null && t.view.canGoForward()) t.view.goForward();
        });
        findViewById(R.id.btnReload).setOnClickListener(v -> {
            Tab t = activeTab();
            if (t != null && t.view != null && t.url != null && !t.url.isEmpty()) t.view.reload();
        });

        // 地址栏里的收藏星标：点一下只切换收藏、不展开搜索页（已收藏实心、未收藏空心）
        findViewById(R.id.btnUrlStar).setOnClickListener(v -> toggleBookmarkForCurrent());

        // 「+」新建标签（在顶部页签条上，不在工具条上）
        if (btnStripNewTab != null) btnStripNewTab.setOnClickListener(v -> openTab(""));

        // 标签数 → 标签切换器
        btnTabs.setOnClickListener(v -> showTabSwitcher());

        // 更多 → 右上角菜单；加载中换成「停止」
        if (btnMore != null) btnMore.setOnClickListener(v -> showMenuPopup());
        if (btnStop != null) {
            btnStop.setOnClickListener(v -> {
                Tab t = activeTab();
                if (t != null && t.view != null) {
                    t.view.stopLoading();
                    t.loading = false;
                    applyStateToChrome();
                }
            });
        }

        // 底部 Footer：一键回主应用（不用按返回键一路退网页历史）
        View backToApp = findViewById(R.id.btnBackToApp);
        if (backToApp != null) backToApp.setOnClickListener(v -> navigateBackToMain());
    }

    /** 首页：把当前标签退回「新标签页」（Chrome 那个房子按钮就是起始页）。 */
    private void goHome() {
        hideAddressOverlay();
        Tab tab = activeTab();
        if (tab == null) {
            openTab("");
            return;
        }
        if (tab.view != null) {
            try {
                tab.view.loadUrl("about:blank");
            } catch (Exception e) {
                AppLog.w(TAG, "goHome: loadUrl failed", e);
            }
        }
        tab.url = "";
        tab.title = "";
        tab.error = "";
        tab.favicon = "";
        tab.loading = false;
        tab.thumbnail = null;
        applyStateToChrome();
    }

    /** 归一化之后的地址：本机端口有映射才等隧道，其余直接加载。 */
    private void navigateToAddress(String input) {
        if (input == null || input.isEmpty()) return;
        try {
            Uri uri = Uri.parse(input);
            String host = uri.getHost();
            if (host == null || host.isEmpty()) {
                AppLog.w(TAG, "navigateToAddress: no host in " + input);
                return;
            }
            Tab tab = activeTab();
            if (tab == null) tab = openTab("");
            if (tab == null) return;
            // 地址栏搜索页发起的跳转：离开输入模式。以前点常用站点那条漏了这一步
            // （页面在下面打开了，搜索页还盖着它）；放在这里当成「一导航就收」的
            // 唯一出口。校验不过（空 / 没 host）上面已 return，留着让用户接着改。
            if (isAddressOverlayVisible()) hideAddressOverlay();
            tab.url = input;
            loadOrWaitForTunnel(tab, input);
        } catch (Exception e) {
            AppLog.w(TAG, "Invalid URL: " + input, e);
        }
    }

    /** 地址栏 / 按钮 / 标签数 / 顶部页签条 / 新标签页 / 错误页 跟着当前标签走。 */
    private void applyStateToChrome() {
        Tab tab = activeTab();
        if (btnTabs != null) btnTabs.setText(String.valueOf(Math.max(1, tabs.size())));
        renderTopTabs();
        if (tab == null) return;
        boolean blank = tab.url == null || tab.url.isEmpty();

        // 地址栏只显示域名（Chrome 那样，不显示 https:// 和长路径）；
        // 新标签页上整条地址栏（连里面那颗收藏星标）都收起来（那一页自己中间有搜索框）。
        if (urlBar != null) urlBar.setText(blank ? "" : shortHost(tab.url));
        if (urlBarBox != null) urlBarBox.setVisibility(blank ? View.GONE : View.VISIBLE);
        // 新标签页上地址栏收起来了：靠一个弹性占位把标签数和菜单顶到
        // 最右，不然剩下的按钮会全挤在左边（截图里就是这样）。
        View spacer = findViewById(R.id.toolbarSpacer);
        if (spacer != null) spacer.setVisibility(blank ? View.VISIBLE : View.GONE);

        boolean canBack = tab.view != null && tab.view.canGoBack();
        boolean canForward = tab.view != null && tab.view.canGoForward();
        // 工具条上那两颗按当前标签的历史栈置灰
        View backBtn = findViewById(R.id.btnBack);
        View forwardBtn = findViewById(R.id.btnForward);
        if (backBtn != null) {
            backBtn.setEnabled(canBack);
            backBtn.setAlpha(canBack ? 1f : 0.35f);
        }
        if (forwardBtn != null) {
            forwardBtn.setEnabled(canForward);
            forwardBtn.setAlpha(canForward ? 1f : 0.35f);
        }

        // 空白标签 → 新标签页；有网址 → 网页区。
        if (newTabPage != null) newTabPage.setVisibility(blank ? View.VISIBLE : View.GONE);
        if (webContainer != null) webContainer.setVisibility(blank ? View.INVISIBLE : View.VISIBLE);
        if (swipeRefreshLayout != null) swipeRefreshLayout.setEnabled(!blank);
        if (blank) renderNewTabPage();

        // 加载失败页
        boolean failed = !blank && tab.error != null && !tab.error.isEmpty();
        if (loadErrorView != null) {
            loadErrorView.setVisibility(failed ? View.VISIBLE : View.GONE);
            if (failed) {
                loadErrorText.setText(R.string.browser_load_failed);
                loadErrorUrl.setText(tab.url);
            }
        }

        // 加载中：「更多」换成「停止」（Chrome 移动版就是这样）
        if (btnStop != null) btnStop.setVisibility(tab.loading ? View.VISIBLE : View.GONE);
        if (btnMore != null) btnMore.setVisibility(tab.loading ? View.GONE : View.VISIBLE);

        updateStarIcon();
    }

    /** 星标：收藏了就是实心 + 强调色（空心 = 没收藏）。 */
    private void updateStarIcon() {
        Tab tab = activeTab();
        boolean marked = tab != null && bookmarks != null && bookmarks.contains(tab.url);
        ThemePalette p = currentPalette();
        int[] stars = {R.id.btnUrlStar};
        for (int id : stars) {
            View star = findViewById(id);
            if (!(star instanceof ImageView)) continue;
            ((ImageView) star).setImageResource(
                    marked ? R.drawable.ic_browser_star_filled : R.drawable.ic_browser_star);
            ((ImageView) star).setImageTintList(ColorStateList.valueOf(
                    marked ? p.accent : p.textSecondary));
            star.setContentDescription(getString(
                    marked ? R.string.browser_bookmark_remove : R.string.browser_bookmark_add));
        }
    }

    // ── 顶部页签条 ──────────────────────────────────────────────────────────

    /**
     * 重画顶部页签条：每个标签 = 站点图标 + 标题（放不下省略）；加载中标题后面
     * 转一个小圈；选中的那张底色换成页面色、上圆角、带关闭 ×，别的没有 ×
     * （参考图就是这样，触屏上没有悬停）。放不下整条横向滚。
     */
    private void renderTopTabs() {
        if (topTabRow == null) return;
        ThemePalette p = currentPalette();
        topTabRow.removeAllViews();
        View activeView = null;
        for (Tab t : tabs.values()) {
            boolean active = t.id.equals(activeTabId);
            LinearLayout item = new LinearLayout(this);
            item.setOrientation(LinearLayout.HORIZONTAL);
            item.setGravity(Gravity.CENTER_VERTICAL);
            LinearLayout.LayoutParams ilp = new LinearLayout.LayoutParams(
                    ViewGroup.LayoutParams.WRAP_CONTENT, dp(32));
            ilp.setMarginEnd(dp(2));
            item.setLayoutParams(ilp);
            item.setMinimumWidth(dp(64));
            item.setPadding(dp(9), 0, active ? dp(4) : dp(9), 0);
            item.setBackground(tabStripBackground(active, p));

            // 站点图标（拿不到就画地球）
            ImageView icon = new ImageView(this);
            LinearLayout.LayoutParams iconLp = new LinearLayout.LayoutParams(dp(14), dp(14));
            iconLp.setMarginEnd(dp(5));
            icon.setLayoutParams(iconLp);
            icon.setScaleType(ImageView.ScaleType.FIT_CENTER);
            Bitmap fav = decodeFavicon(t.favicon);
            if (fav != null) {
                icon.setImageBitmap(fav);
            } else {
                icon.setImageResource(R.drawable.ic_browser_globe);
                icon.setImageTintList(ColorStateList.valueOf(p.textMuted));
            }
            item.addView(icon);

            // 标题（放不下省略）
            TextView title = new TextView(this);
            title.setText(tabTitle(t));
            title.setSingleLine(true);
            title.setEllipsize(TextUtils.TruncateAt.END);
            title.setMaxWidth(dp(110));
            title.setTextSize(12.5f);
            title.setTextColor(active ? p.textPrimary : p.textSecondary);
            if (active) {
                title.setTypeface(android.graphics.Typeface.create(
                        "sans-serif-medium", android.graphics.Typeface.NORMAL));
            }
            item.addView(title);

            // 加载中的小圈
            if (t.loading) {
                ProgressBar spin = new ProgressBar(this, null,
                        android.R.attr.progressBarStyleSmall);
                LinearLayout.LayoutParams slp = new LinearLayout.LayoutParams(dp(12), dp(12));
                slp.setMarginStart(dp(4));
                spin.setLayoutParams(slp);
                spin.setIndeterminateTintList(ColorStateList.valueOf(p.accent));
                item.addView(spin);
            }

            // 关闭叉：只有选中的那张有（参考图就是这样）
            if (active) {
                ImageView close = new ImageView(this);
                close.setLayoutParams(new LinearLayout.LayoutParams(dp(22), dp(22)));
                close.setPadding(dp(5), dp(5), dp(5), dp(5));
                close.setImageResource(R.drawable.ic_browser_close);
                close.setImageTintList(ColorStateList.valueOf(p.textMuted));
                close.setContentDescription(getString(R.string.browser_tab_close));
                close.setOnClickListener(v -> closeTab(t.id));
                item.addView(close);
            }

            item.setOnClickListener(v -> switchTab(t.id));
            topTabRow.addView(item);
            if (active) activeView = item;
        }
        // 选中的那张不在可见区才滚它进来（已在可见区就别动，每次刷新都跳一下很吵）
        final View target = activeView;
        if (target != null && topTabScroll != null) {
            topTabScroll.post(() -> {
                int viewport = topTabScroll.getWidth();
                if (viewport <= 0) return;
                int left = target.getLeft();
                int right = left + target.getWidth();
                int scrollX = topTabScroll.getScrollX();
                if (left >= scrollX && right <= scrollX + viewport) return;
                int to = left - (viewport - target.getWidth()) / 2;
                topTabScroll.smoothScrollTo(Math.max(0, to), 0);
            });
        }
    }

    /** 顶部页签的底：选中的那张用页面底色、上圆角（和下面工具条连成一片）；别的透明。 */
    private GradientDrawable tabStripBackground(boolean active, ThemePalette p) {
        GradientDrawable d = new GradientDrawable();
        d.setShape(GradientDrawable.RECTANGLE);
        float r = dp(8);
        d.setCornerRadii(new float[]{r, r, r, r, 0, 0, 0, 0});
        d.setColor(active ? p.bgPrimary : Color.TRANSPARENT);
        return d;
    }

    // ── 输入框里那个「一键清空」的圆叉 ──────────────────────────────────────

    /**
     * 四个输入框都装上一键清空：地址栏搜索页、新标签页搜索、标签搜索、页内查找。
     *
     * 叉在输入框**内部右侧**（布局里是紧挨输入框的那颗 ImageButton，图形是
     * lucide 的 circle-x），**有字才出现**——空框只剩一行提示词时不该有个叉摆着。
     * 点一下清空、焦点留在框里：用户多半是要接着打别的字，键盘不该跟着收起来。
     */
    private void setupClearButtons() {
        bindClearButton(findViewById(R.id.overlayInput), findViewById(R.id.btnOverlayClear));
        bindClearButton(findViewById(R.id.newTabSearch), findViewById(R.id.btnNewTabSearchClear));
        bindClearButton(findViewById(R.id.tabSearch), findViewById(R.id.btnTabSearchClear));
        bindClearButton(findViewById(R.id.findInput), findViewById(R.id.btnFindClear));
    }

    /** 给一个输入框接上清空按钮（显隐跟着框里的字走）。 */
    private void bindClearButton(EditText input, View clearBtn) {
        if (input == null || clearBtn == null) return;
        clearBtn.setOnClickListener(v -> {
            input.setText("");
            input.requestFocus();
        });
        input.addTextChangedListener(new android.text.TextWatcher() {
            @Override
            public void beforeTextChanged(CharSequence s, int start, int count, int after) {
            }

            @Override
            public void onTextChanged(CharSequence s, int start, int before, int count) {
            }

            @Override
            public void afterTextChanged(android.text.Editable s) {
                clearBtn.setVisibility(s != null && s.length() > 0 ? View.VISIBLE : View.GONE);
            }
        });
        clearBtn.setVisibility(input.getText().length() > 0 ? View.VISIBLE : View.GONE);
    }

    // ── 地址栏搜索页（点顶部地址栏展开） ────────────────────────────────────

    /** 打开搜索页：预填当前网址（全选），下面摆当前页卡片 + 常用站点。 */
    private void showAddressOverlay() {
        if (addressOverlay == null) return;
        hideSheets();
        Tab tab = activeTab();
        String url = tab == null || tab.url == null ? "" : tab.url;
        addressOverlay.setVisibility(View.VISIBLE);
        overlayInput.setText(url);
        overlayInput.setSelection(overlayInput.getText().length());
        renderOverlayContent("");
        overlayInput.requestFocus();
        showSoftKeyboard(overlayInput);
    }

    private void hideAddressOverlay() {
        if (addressOverlay == null) return;
        hideSuggestions();
        addressOverlay.setVisibility(View.GONE);
        overlayInput.clearFocus();
        hideSoftKeyboard(overlayInput);
    }

    private boolean isAddressOverlayVisible() {
        return addressOverlay != null && addressOverlay.getVisibility() == View.VISIBLE;
    }

    /**
     * 搜索页上那几个按钮的点击：返回 / 分享 / 复制链接 / 编辑网址。
     *
     * 以前这四个只设了 tint、**一个都没绑点击**——看起来是按钮，点了没反应。
     * 现在绑在这里（单元测试钉住每个 id 后面都跟着 setOnClickListener）。
     */
    private void setupAddressOverlay() {
        View back = findViewById(R.id.btnOverlayBack);
        if (back != null) back.setOnClickListener(v -> hideAddressOverlay());

        View share = findViewById(R.id.btnOverlayShare);
        if (share != null) share.setOnClickListener(v -> shareCurrentPage());

        View copy = findViewById(R.id.btnOverlayCopy);
        if (copy != null) copy.setOnClickListener(v -> copyCurrentPageLink());

        View edit = findViewById(R.id.btnOverlayEdit);
        if (edit != null) edit.setOnClickListener(v -> editCurrentPageUrl());
    }

    /** 搜索页 / 当前页卡片对应的那一页的网址（还没打开网页时为空串）。 */
    private String overlayPageUrl() {
        Tab tab = activeTab();
        return tab == null || tab.url == null ? "" : tab.url;
    }

    /** 分享当前页：拉起系统分享面板，把网址当成文本发出去。 */
    private void shareCurrentPage() {
        String url = overlayPageUrl();
        if (url.isEmpty() && overlayInput != null) {
            url = overlayInput.getText().toString().trim();
        }
        if (url.isEmpty()) return;
        try {
            Intent send = new Intent(Intent.ACTION_SEND);
            send.setType("text/plain");
            send.putExtra(Intent.EXTRA_TEXT, url);
            startActivity(Intent.createChooser(send, getString(R.string.browser_share)));
        } catch (Exception e) {
            AppLog.w(TAG, "shareCurrentPage failed", e);
        }
    }

    /** 复制当前页的链接，给一句「已复制」。 */
    private void copyCurrentPageLink() {
        String url = overlayPageUrl();
        if (url.isEmpty()) return;
        try {
            ClipboardManager cm = (ClipboardManager) getSystemService(Context.CLIPBOARD_SERVICE);
            if (cm == null) return;
            cm.setPrimaryClip(ClipData.newPlainText(getString(R.string.browser_link_copy), url));
            Toast.makeText(this, R.string.browser_link_copied, Toast.LENGTH_SHORT).show();
        } catch (Exception e) {
            AppLog.w(TAG, "copyCurrentPageLink failed", e);
        }
    }

    /** 编辑当前页的网址：放进输入框、全选、弹键盘（接着打字就是改它）。 */
    private void editCurrentPageUrl() {
        String url = overlayPageUrl();
        if (url.isEmpty() || overlayInput == null) return;
        overlayInput.setText(url);
        overlayInput.setSelection(0, overlayInput.getText().length());
        overlayInput.requestFocus();
        showSoftKeyboard(overlayInput);
    }

    /**
     * 搜索页里「输入为空」时的那两块：当前页卡片 + 常用站点。
     * 输入非空时改成联想列表（见 updateSuggestions）。
     */
    private void renderOverlayContent(String input) {
        boolean typing = input != null && !input.trim().isEmpty();
        if (overlayPageCard != null) overlayPageCard.setVisibility(typing ? View.GONE : View.VISIBLE);
        if (overlaySites != null) overlaySites.setVisibility(typing ? View.GONE : View.VISIBLE);
        if (suggestList != null) suggestList.setVisibility(typing ? View.VISIBLE : View.GONE);
        if (!typing) {
            renderOverlayPageCard();
            renderOverlaySites();
        }
    }

    /** 搜索页上的当前页卡片：站点字块 + 标题 + 网址（三个小按钮：分享 / 复制 / 编辑）。 */
    private void renderOverlayPageCard() {
        if (overlayPageCard == null) return;
        Tab tab = activeTab();
        boolean has = tab != null && tab.url != null && !tab.url.isEmpty();
        overlayPageCard.setVisibility(has ? View.VISIBLE : View.GONE);
        if (!has) return;
        ThemePalette p = currentPalette();
        if (overlayPageFavBox != null) {
            overlayPageFavBox.setBackground(roundBox(p.bgTertiary, 8));
        }
        overlayPageFav.setTextColor(p.textSecondary);
        showFaviconSlot(overlayPageFavIcon, overlayPageFav, tab.favicon,
                tab.title.isEmpty() ? tab.url : tab.title);
        overlayPageTitle.setText(tab.title.isEmpty() ? tab.url : tab.title);
        overlayPageTitle.setTextColor(p.textPrimary);
        overlayPageUrl.setText(shortHost(tab.url));
        overlayPageUrl.setTextColor(p.textHint);
    }

    /** 搜索页上的常用站点（与桌面端、新标签页同一套口径：按访问次数排）。 */
    private void renderOverlaySites() {
        if (overlaySites == null || history == null) return;
        List<BrowserHistory.Site> sites = history.topSites();
        List<BrowserHistory.Site> top4 = sites.size() > 4 ? sites.subList(0, 4) : sites;
        overlaySites.removeAllViews();
        overlaySites.setVisibility(top4.isEmpty() ? View.GONE : View.VISIBLE);
        for (BrowserHistory.Site s : top4) {
            overlaySites.addView(buildSiteItem(s, dp(40)));
        }
    }

    /** 提交搜索页里的输入：归一化后导航（导航自己会把搜索页收起）。 */
    private void submitOverlayInput() {
        String input = overlayInput == null ? "" : overlayInput.getText().toString().trim();
        if (input.isEmpty()) return;
        navigateToAddress(BrowserAddress.normalize(input));
    }

    private void showSoftKeyboard(View view) {
        try {
            android.view.inputmethod.InputMethodManager imm =
                    (android.view.inputmethod.InputMethodManager)
                            getSystemService(Context.INPUT_METHOD_SERVICE);
            if (imm != null) imm.showSoftInput(view, android.view.inputmethod.InputMethodManager.SHOW_IMPLICIT);
        } catch (Exception ignored) {
            // 输入法不可用不影响导航
        }
    }

    private void hideSoftKeyboard(View view) {
        try {
            android.view.inputmethod.InputMethodManager imm =
                    (android.view.inputmethod.InputMethodManager)
                            getSystemService(Context.INPUT_METHOD_SERVICE);
            if (imm != null) imm.hideSoftInputFromWindow(view.getWindowToken(), 0);
        } catch (Exception ignored) {
            // 忽略
        }
    }

    // ── 菜单 / 列表抽屉 / 标签切换器（浮层） ────────────────────────────────

    private void setupOverlays() {
        if (sheetScrim != null) sheetScrim.setOnClickListener(v -> hideSheets());

        if (menuPopup != null) {
            findViewById(R.id.miNewTab).setOnClickListener(v -> {
                hideSheets();
                openTab("");
            });
            findViewById(R.id.miHistory).setOnClickListener(v -> {
                hideSheets();
                showListSheet(SHEET_HISTORY);
            });
            findViewById(R.id.miBookmarks).setOnClickListener(v -> {
                hideSheets();
                showListSheet(SHEET_BOOKMARKS);
            });
            findViewById(R.id.miRecentClosed).setOnClickListener(v -> {
                hideSheets();
                showListSheet(SHEET_RECENT_CLOSED);
            });
            findViewById(R.id.miSwitcher).setOnClickListener(v -> {
                hideSheets();
                showTabSwitcher();
            });
            findViewById(R.id.miFind).setOnClickListener(v -> {
                hideSheets();
                showFindBar();
            });
            findViewById(R.id.miClear).setOnClickListener(v -> {
                hideSheets();
                showClearDataDialog();
            });
            findViewById(R.id.miDesktop).setOnClickListener(v -> {
                hideSheets();
                toggleDesktopMode();
            });
            updateDesktopModeMenuItem();
            findViewById(R.id.miLog).setOnClickListener(v -> {
                hideSheets();
                showLogBottomSheet();
            });
            findViewById(R.id.miClose).setOnClickListener(v -> finish());
        }

        if (tabSwitcher != null) {
            findViewById(R.id.btnTabsClose).setOnClickListener(v -> hideTabSwitcher());
            findViewById(R.id.btnCloseAllTabs).setOnClickListener(v -> closeAllTabs());
            // 屏宽变了（横竖屏切换、分屏拖分隔条）：列数跟着变，要重画一遍。
            // 只在「算出来的列数和上次画的不一样」时才重画——否则会和布局互相
            // 触发，绕不完。
            if (tabCardGrid != null) {
                tabCardGrid.addOnLayoutChangeListener(
                        (v, l, t, r, b, oldL, oldT, oldR, oldB) -> {
                            if (tabSwitcher.getVisibility() != View.VISIBLE) return;
                            if (tabGridColumns() != tabGridRenderedCols) renderTabSwitcher();
                        });
            }
            if (tabSearch != null) {
                tabSearch.addTextChangedListener(new android.text.TextWatcher() {
                    @Override
                    public void beforeTextChanged(CharSequence s, int a, int b, int c) {
                    }

                    @Override
                    public void onTextChanged(CharSequence s, int a, int b, int c) {
                    }

                    @Override
                    public void afterTextChanged(android.text.Editable s) {
                        tabFilter = s == null ? "" : s.toString().trim();
                        renderTabSwitcher();
                    }
                });
            }
        }

        if (listSheet != null) {
            findViewById(R.id.btnSheetClose).setOnClickListener(v -> hideSheets());
            if (btnSheetClear != null) {
                btnSheetClear.setOnClickListener(v -> {
                    if (sheetMode == SHEET_HISTORY) {
                        history.clear();
                        persistHistory();
                    } else if (sheetMode == SHEET_RECENT_CLOSED) {
                        recentlyClosed.clear();
                        persistRecentClosed();
                    } else if (sheetMode == SHEET_BOOKMARKS) {
                        bookmarks.clear();
                        persistBookmarks();
                    }
                    renderListSheet();
                });
            }
        }

        // 加载失败页的「重试」
        View retry = findViewById(R.id.btnRetry);
        if (retry != null) {
            retry.setOnClickListener(v -> {
                Tab t = activeTab();
                if (t == null || t.url == null || t.url.isEmpty()) return;
                t.error = "";
                applyStateToChrome();
                loadNow(t, t.url);
            });
        }
    }

    /** 打开右上角菜单（顶部一排圆形快捷按钮 + 分组菜单）。 */
    private void showMenuPopup() {
        hideAddressOverlay();
        hideTabSwitcher();
        if (sheetScrim != null) sheetScrim.setVisibility(View.VISIBLE);
        if (menuPopup != null) menuPopup.setVisibility(View.VISIBLE);
        if (listSheet != null) listSheet.setVisibility(View.GONE);
        applyStateToChrome();
    }

    /** 打开列表抽屉（历史记录 / 书签 / 最近打开的标签页 共用同一个）。 */
    private void showListSheet(int mode) {
        sheetMode = mode;
        if (sheetScrim != null) sheetScrim.setVisibility(View.VISIBLE);
        if (menuPopup != null) menuPopup.setVisibility(View.GONE);
        if (listSheet != null) listSheet.setVisibility(View.VISIBLE);
        renderListSheet();
    }

    /** 收起菜单与列表抽屉。 */
    private void hideSheets() {
        if (sheetScrim != null) sheetScrim.setVisibility(View.GONE);
        if (menuPopup != null) menuPopup.setVisibility(View.GONE);
        if (listSheet != null) listSheet.setVisibility(View.GONE);
    }

    private boolean isSheetsVisible() {
        return (menuPopup != null && menuPopup.getVisibility() == View.VISIBLE)
                || (listSheet != null && listSheet.getVisibility() == View.VISIBLE);
    }

    /** 打开标签切换器（带缩略图的卡片网格 + 搜索标签页）。 */
    private void showTabSwitcher() {
        hideAddressOverlay();
        hideSheets();
        captureThumbnail(activeTab());
        tabFilter = "";
        if (tabSearch != null) tabSearch.setText("");
        renderTabSwitcher();
        if (tabSwitcher != null) tabSwitcher.setVisibility(View.VISIBLE);
    }

    private void hideTabSwitcher() {
        if (tabSwitcher != null) tabSwitcher.setVisibility(View.GONE);
        if (tabSearch != null) tabSearch.clearFocus();
    }

    /** 抓一张标签当前画面的缩略图（标签切换器里那张预览）。 */
    private void captureThumbnail(Tab tab) {
        if (tab == null || tab.view == null) return;
        try {
            int w = tab.view.getWidth();
            int h = tab.view.getHeight();
            if (w <= 0 || h <= 0) return;
            int tw = Math.min(240, w);
            int th = Math.max(1, Math.round(h * (tw / (float) w)));
            Bitmap bmp = Bitmap.createBitmap(tw, th, Bitmap.Config.ARGB_8888);
            android.graphics.Canvas canvas = new android.graphics.Canvas(bmp);
            float scale = tw / (float) w;
            canvas.scale(scale, scale);
            tab.view.draw(canvas);
            tab.thumbnail = bmp;
        } catch (Exception e) {
            AppLog.w(TAG, "captureThumbnail failed", e);
        }
    }

    /** 按当前搜索词筛标签（标题或网址包含它）。 */
    private List<Tab> filteredTabs() {
        List<Tab> all = new ArrayList<>(tabs.values());
        String q = tabFilter == null ? "" : tabFilter.toLowerCase(Locale.ROOT);
        if (q.isEmpty()) return all;
        List<Tab> out = new ArrayList<>();
        for (Tab t : all) {
            String title = t.title == null ? "" : t.title.toLowerCase(Locale.ROOT);
            String url = t.url == null ? "" : t.url.toLowerCase(Locale.ROOT);
            if (title.contains(q) || url.contains(q)) out.add(t);
        }
        return out;
    }

    /**
     * 标签网格排几列：按「一张卡片至少 150dp 宽」从可用宽度算。
     *
     * 以前写死两列，手机上正好（每张 ~160dp），可平板 / 横屏一宽，两列的卡片
     * 就跟着被拉得很大（用户的原话是「平板就很大」）。现在列数跟着宽度走：
     * 手机还是 2 列，宽屏按能放下几张就排几列。
     */
    private int tabGridColumns() {
        int width = tabCardGrid != null ? tabCardGrid.getWidth() : 0;
        // 还没量到宽度时（比如切换器第一次打开）先用屏宽顶一下，
        // 布局那次回调会用真实宽度重算（见 setupOverlays 的布局监听）。
        if (width <= 0) width = getResources().getDisplayMetrics().widthPixels;
        int cols = width / dp(TAB_CARD_MIN_WIDTH_DP);
        return Math.min(MAX_TAB_GRID_COLUMNS, Math.max(2, cols));
    }

    /** 重画标签切换器里的卡片（列数跟着宽度走，带缩略图；最后一张是「打开新标签页」）。 */
    private void renderTabSwitcher() {
        if (tabCardGrid == null) return;
        ThemePalette p = currentPalette();
        tabCardGrid.removeAllViews();
        List<Tab> list = filteredTabs();
        boolean searching = tabFilter != null && !tabFilter.isEmpty();
        if (tabSearchEmpty != null) {
            tabSearchEmpty.setVisibility(searching && list.isEmpty() ? View.VISIBLE : View.GONE);
        }
        int cols = tabGridColumns();
        tabGridRenderedCols = cols;

        // 卡片先排成一串，再按列数切行；搜索时不放「打开新标签页」那张。
        List<View> cards = new ArrayList<>();
        for (Tab t : list) cards.add(buildTabCard(t, p));
        if (!searching) cards.add(buildNewTabCard(p));

        for (int i = 0; i < cards.size(); i += cols) {
            LinearLayout row = new LinearLayout(this);
            row.setOrientation(LinearLayout.HORIZONTAL);
            row.setLayoutParams(new LinearLayout.LayoutParams(
                    ViewGroup.LayoutParams.MATCH_PARENT, ViewGroup.LayoutParams.WRAP_CONTENT));
            for (int j = 0; j < cols; j++) {
                int idx = i + j;
                LinearLayout.LayoutParams lp = new LinearLayout.LayoutParams(0,
                        ViewGroup.LayoutParams.WRAP_CONTENT, 1f);
                lp.setMargins(dp(5), dp(5), dp(5), dp(5));
                if (idx < cards.size()) row.addView(cards.get(idx), lp);
                else row.addView(new View(this), lp);
            }
            tabCardGrid.addView(row);
        }
    }

    /** 一张标签卡片：上面是缩略图（没有就一块占位），下面是图标 + 标题 + ×。 */
    private View buildTabCard(Tab tab, ThemePalette p) {
        boolean active = tab.id.equals(activeTabId);
        LinearLayout card = new LinearLayout(this);
        card.setOrientation(LinearLayout.VERTICAL);
        card.setBackground(cardBackground(active, p));
        card.setPadding(dp(7), dp(7), dp(7), dp(7));

        // 缩略图；还没抓到 / 空白标签时：有站点图标就画图标，没有用首字母。
        FrameLayout thumbWrap = new FrameLayout(this);
        LinearLayout.LayoutParams thumbLp = new LinearLayout.LayoutParams(
                ViewGroup.LayoutParams.MATCH_PARENT, dp(104));
        thumbWrap.setLayoutParams(thumbLp);
        thumbWrap.setBackground(roundBox(p.bgTertiary, 8));
        Bitmap siteIcon = decodeFavicon(tab.favicon);
        if (tab.thumbnail != null) {
            ImageView thumb = new ImageView(this);
            thumb.setImageBitmap(tab.thumbnail);
            thumb.setScaleType(ImageView.ScaleType.CENTER_CROP);
            thumb.setLayoutParams(new FrameLayout.LayoutParams(
                    ViewGroup.LayoutParams.MATCH_PARENT, ViewGroup.LayoutParams.MATCH_PARENT));
            thumbWrap.addView(thumb);
        } else if (siteIcon != null) {
            ImageView mark = new ImageView(this);
            mark.setImageBitmap(siteIcon);
            mark.setScaleType(ImageView.ScaleType.FIT_CENTER);
            FrameLayout.LayoutParams mlp = new FrameLayout.LayoutParams(dp(36), dp(36), Gravity.CENTER);
            thumbWrap.addView(mark, mlp);
        } else {
            TextView mark = new TextView(this);
            mark.setText(tabTopicLetter(tab));
            mark.setTextSize(21);
            mark.setTextColor(p.textHint);
            mark.setGravity(Gravity.CENTER);
            mark.setLayoutParams(new FrameLayout.LayoutParams(
                    ViewGroup.LayoutParams.MATCH_PARENT, ViewGroup.LayoutParams.MATCH_PARENT));
            thumbWrap.addView(mark);
        }
        card.addView(thumbWrap);

        LinearLayout head = new LinearLayout(this);
        head.setOrientation(LinearLayout.HORIZONTAL);
        head.setGravity(Gravity.CENTER_VERTICAL);
        LinearLayout.LayoutParams headLp = new LinearLayout.LayoutParams(
                ViewGroup.LayoutParams.MATCH_PARENT, ViewGroup.LayoutParams.WRAP_CONTENT);
        headLp.topMargin = dp(7);
        head.setLayoutParams(headLp);

        // 有缩略图的卡片：标题前补一个小站点图标（没有缩略图时上面那块里已经画了）。
        if (tab.thumbnail != null && siteIcon != null) {
            ImageView icon = new ImageView(this);
            icon.setImageBitmap(siteIcon);
            icon.setScaleType(ImageView.ScaleType.FIT_CENTER);
            LinearLayout.LayoutParams ilp = new LinearLayout.LayoutParams(dp(14), dp(14));
            ilp.setMarginEnd(dp(4));
            head.addView(icon, ilp);
        }

        TextView title = new TextView(this);
        title.setText(tabTitle(tab));
        title.setSingleLine(true);
        title.setEllipsize(TextUtils.TruncateAt.END);
        title.setTextSize(12);
        title.setTextColor(active ? p.textPrimary : p.textSecondary);
        title.setLayoutParams(new LinearLayout.LayoutParams(
                0, ViewGroup.LayoutParams.WRAP_CONTENT, 1f));
        head.addView(title);

        TextView close = new TextView(this);
        close.setText("×");
        close.setTextSize(14);
        close.setTextColor(p.textHint);
        close.setGravity(Gravity.CENTER);
        close.setLayoutParams(new LinearLayout.LayoutParams(dp(19), dp(19)));
        close.setContentDescription(getString(R.string.browser_tab_close));
        close.setOnClickListener(v -> {
            closeTab(tab.id);
            renderTabSwitcher();
        });
        head.addView(close);
        card.addView(head);

        card.setOnClickListener(v -> switchTab(tab.id));
        return card;
    }

    /** 卡片上的首字母：标题或网址的第一个字。 */
    private String tabTopicLetter(Tab tab) {
        String s = tab.title != null && !tab.title.isEmpty() ? tab.title : tab.url;
        return letterOf(s == null ? "" : s);
    }

    /** 网格最后那张「打开新标签页」卡片。 */
    private View buildNewTabCard(ThemePalette p) {
        LinearLayout card = new LinearLayout(this);
        card.setOrientation(LinearLayout.VERTICAL);
        card.setGravity(Gravity.CENTER);
        card.setMinimumHeight(dp(142));
        GradientDrawable bg = new GradientDrawable();
        bg.setShape(GradientDrawable.RECTANGLE);
        bg.setCornerRadius(dp(9));
        bg.setColor(p.bgSecondary);
        bg.setStroke(dp(1), p.accent);
        card.setBackground(bg);

        TextView plus = new TextView(this);
        plus.setText(R.string.browser_new_tab_plus);
        plus.setTextSize(21);
        plus.setTextColor(p.accent);
        plus.setGravity(Gravity.CENTER);
        card.addView(plus);

        TextView label = new TextView(this);
        label.setText(R.string.browser_new_tab_action);
        label.setTextSize(12);
        label.setTextColor(p.textPrimary);
        label.setGravity(Gravity.CENTER);
        card.addView(label);

        card.setOnClickListener(v -> {
            hideTabSwitcher();
            openTab("");
        });
        return card;
    }

    /** 卡片的底：选中的用强调色描边，没选中的用面板底色。 */
    private GradientDrawable cardBackground(boolean active, ThemePalette p) {
        GradientDrawable d = new GradientDrawable();
        d.setShape(GradientDrawable.RECTANGLE);
        d.setCornerRadius(dp(9));
        d.setColor(p.bgSecondary);
        d.setStroke(dp(active ? 2 : 1), active ? p.accent : p.bgTertiary);
        return d;
    }

    /** 标签上显示的文字：标题优先，没有就用网址，再没有就是「新标签页」。 */
    private String tabTitle(Tab tab) {
        if (tab.title != null && !tab.title.isEmpty()) return tab.title;
        if (tab.url != null && !tab.url.isEmpty()) return tab.url;
        return getString(R.string.browser_tab_untitled);
    }

    // ── 书签（收藏本页那只星标） ────────────────────────────────────────────

    /** 点星标：当前页收藏 / 取消收藏，给一句提示。 */
    private void toggleBookmarkForCurrent() {
        Tab tab = activeTab();
        if (tab == null || tab.url == null || tab.url.isEmpty()) {
            Toast.makeText(this, R.string.browser_bookmarks_empty, Toast.LENGTH_SHORT).show();
            return;
        }
        if (bookmarks == null) bookmarks = new BrowserBookmarks();
        boolean added = bookmarks.toggle(tab.url, tab.title, System.currentTimeMillis(),
                tab.favicon);
        persistBookmarks();
        updateStarIcon();
        Toast.makeText(this, added ? R.string.browser_bookmark_added
                : R.string.browser_bookmark_removed, Toast.LENGTH_SHORT).show();
    }

    private void persistBookmarks() {
        try {
            prefs().edit()
                    .putString(KEY_BOOKMARKS, bookmarks == null ? "" : bookmarks.serialize())
                    .apply();
        } catch (Exception e) {
            AppLog.w(TAG, "persistBookmarks failed", e);
        }
    }

    /** 最近关掉的标签：关标签时记一条（最新的在前，封顶 20 条，带站点图标）。 */
    private void pushRecentlyClosed(String url, String title, String favicon) {
        if (url == null || url.isEmpty() || !EmbeddedBrowser.isAllowedUrl(url)) return;
        recentlyClosed.removeIf(e -> e.url.equals(url));
        recentlyClosed.add(0, new BrowserTabs.Entry(url, title, false, favicon));
        while (recentlyClosed.size() > RECENT_CLOSED_MAX) {
            recentlyClosed.remove(recentlyClosed.size() - 1);
        }
        persistRecentClosed();
    }

    private void persistRecentClosed() {
        try {
            prefs().edit()
                    .putString(KEY_RECENT_CLOSED,
                            BrowserTabs.serialize(recentlyClosed, RECENT_CLOSED_MAX))
                    .apply();
        } catch (Exception e) {
            AppLog.w(TAG, "persistRecentClosed failed", e);
        }
    }

    // ── 列表抽屉（历史记录 / 书签 / 最近打开的标签页） ──────────────────────

    /** 重画列表抽屉里那一列（三种模式共用同一套行）。 */
    private void renderListSheet() {
        if (sheetList == null) return;
        ThemePalette p = currentPalette();
        List<SheetRow> rows = new ArrayList<>();
        if (sheetMode == SHEET_HISTORY) {
            if (sheetTitle != null) sheetTitle.setText(R.string.browser_history);
            for (BrowserHistory.Entry e : history.all()) {
                rows.add(new SheetRow(e.url, e.title, formatHistoryTime(e.visitedAt), false, true,
                        e.favicon));
            }
            if (sheetEmpty != null) sheetEmpty.setText(R.string.browser_history_empty);
        } else if (sheetMode == SHEET_BOOKMARKS) {
            if (sheetTitle != null) sheetTitle.setText(R.string.browser_bookmarks);
            for (BrowserBookmarks.Entry e : bookmarks.all()) {
                rows.add(new SheetRow(e.url, e.title, "", true, false, e.favicon));
            }
            if (sheetEmpty != null) sheetEmpty.setText(R.string.browser_bookmarks_empty);
        } else {
            if (sheetTitle != null) sheetTitle.setText(R.string.browser_recent_closed);
            for (BrowserTabs.Entry e : recentlyClosed) {
                rows.add(new SheetRow(e.url, e.title, "", false, false, e.favicon));
            }
            if (sheetEmpty != null) sheetEmpty.setText(R.string.browser_recent_closed_empty);
        }
        boolean empty = rows.isEmpty();
        if (sheetEmpty != null) {
            sheetEmpty.setVisibility(empty ? View.VISIBLE : View.GONE);
            sheetEmpty.setTextColor(p.textHint);
        }
        if (sheetTitle != null) sheetTitle.setTextColor(p.textPrimary);
        if (btnSheetClear != null) {
            btnSheetClear.setVisibility(empty ? View.GONE : View.VISIBLE);
            btnSheetClear.setTextColor(p.textSecondary);
        }
        sheetList.setVisibility(empty ? View.GONE : View.VISIBLE);
        sheetList.setAdapter(new BaseAdapter() {
            @Override
            public int getCount() {
                return rows.size();
            }

            @Override
            public Object getItem(int position) {
                return rows.get(position);
            }

            @Override
            public long getItemId(int position) {
                return position;
            }

            @Override
            public View getView(int position, View convertView, ViewGroup parent) {
                SheetRow row = rows.get(position);
                LinearLayout root = new LinearLayout(BrowserActivity.this);
                root.setOrientation(LinearLayout.HORIZONTAL);
                root.setGravity(Gravity.CENTER_VERTICAL);
                root.setPadding(dp(8), dp(8), dp(8), dp(8));

                if (row.time != null && !row.time.isEmpty()) {
                    TextView time = new TextView(BrowserActivity.this);
                    time.setText(row.time);
                    time.setTextSize(11);
                    time.setTextColor(p.textHint);
                    time.setLayoutParams(new LinearLayout.LayoutParams(dp(50),
                            ViewGroup.LayoutParams.WRAP_CONTENT));
                    root.addView(time);
                }

                root.addView(buildFaviconSlot(row.favicon,
                        row.title.isEmpty() ? row.url : row.title, dp(23), 6, 11));

                LinearLayout main = new LinearLayout(BrowserActivity.this);
                main.setOrientation(LinearLayout.VERTICAL);
                LinearLayout.LayoutParams mlp = new LinearLayout.LayoutParams(
                        0, ViewGroup.LayoutParams.WRAP_CONTENT, 1f);
                mlp.setMarginStart(dp(9));
                main.setLayoutParams(mlp);

                TextView title = new TextView(BrowserActivity.this);
                title.setText(row.title.isEmpty() ? row.url : row.title);
                title.setSingleLine(true);
                title.setEllipsize(TextUtils.TruncateAt.END);
                title.setTextSize(13);
                title.setTextColor(p.textPrimary);
                main.addView(title);

                TextView url = new TextView(BrowserActivity.this);
                url.setText(row.url);
                url.setSingleLine(true);
                url.setEllipsize(TextUtils.TruncateAt.END);
                url.setTextSize(11);
                url.setTextColor(p.textHint);
                main.addView(url);
                root.addView(main);

                if (row.removable) {
                    TextView del = new TextView(BrowserActivity.this);
                    del.setText("×");
                    del.setTextSize(14);
                    del.setTextColor(p.textHint);
                    del.setGravity(Gravity.CENTER);
                    del.setLayoutParams(new LinearLayout.LayoutParams(dp(25), dp(25)));
                    del.setOnClickListener(v -> {
                        if (sheetMode == SHEET_HISTORY) {
                            history.remove(row.url);
                            persistHistory();
                        } else if (sheetMode == SHEET_BOOKMARKS) {
                            bookmarks.remove(row.url);
                            persistBookmarks();
                            updateStarIcon();
                        } else {
                            recentlyClosed.removeIf(e -> e.url.equals(row.url));
                            persistRecentClosed();
                        }
                        renderListSheet();
                    });
                    root.addView(del);
                }

                root.setOnClickListener(v -> {
                    boolean fromClosed = sheetMode == SHEET_RECENT_CLOSED;
                    hideSheets();
                    if (fromClosed) {
                        // 「最近打开的标签页」点了就是重新打开它（新开一个标签）。
                        if (tabs.size() >= MAX_TABS) {
                            Toast.makeText(BrowserActivity.this,
                                    getString(R.string.browser_tab_limit, MAX_TABS),
                                    Toast.LENGTH_SHORT).show();
                            return;
                        }
                        recentlyClosed.removeIf(e -> e.url.equals(row.url));
                        persistRecentClosed();
                        Tab tab = openTabInBackground("");
                        tab.url = row.url;
                        switchTab(tab.id);
                        navigateToAddress(row.url);
                    } else {
                        navigateToAddress(row.url);
                    }
                });
                return root;
            }
        });
    }

    /** 列表抽屉里的一行。 */
    private static final class SheetRow {
        final String url;
        final String title;
        final String time;
        final boolean removable;
        /** 这一行点了是「打开网址」还是「重新打开这个标签」（后者从最近关闭里移走）。 */
        final boolean reopenTab;
        /** 站点图标（data URL；空 = 用首字母占位）。 */
        final String favicon;

        SheetRow(String url, String title, String time, boolean removable, boolean reopenTab,
                 String favicon) {
            this.favicon = favicon == null ? "" : favicon;
            this.url = url == null ? "" : url;
            this.title = title == null ? "" : title;
            this.time = time == null ? "" : time;
            this.removable = removable;
            this.reopenTab = reopenTab;
        }
    }

    /** 历史里的时间：今天只给时分，别的给月-日。 */
    private String formatHistoryTime(long ts) {
        java.util.Calendar then = java.util.Calendar.getInstance();
        then.setTimeInMillis(ts);
        java.util.Calendar now = java.util.Calendar.getInstance();
        boolean sameDay = then.get(java.util.Calendar.YEAR) == now.get(java.util.Calendar.YEAR)
                && then.get(java.util.Calendar.DAY_OF_YEAR) == now.get(java.util.Calendar.DAY_OF_YEAR);
        SimpleDateFormat fmt = new SimpleDateFormat(
                sameDay ? "HH:mm" : "MM-dd", Locale.ROOT);
        return fmt.format(new Date(ts));
    }

    // ── 新标签页 ────────────────────────────────────────────────────────────

    private void setupNewTabPage() {
        if (newTabSearch == null) return;
        newTabSearch.setOnEditorActionListener((v, actionId, event) -> {
            if (actionId == EditorInfo.IME_ACTION_GO || actionId == EditorInfo.IME_ACTION_DONE) {
                String input = newTabSearch.getText().toString().trim();
                if (!input.isEmpty()) {
                    newTabSearch.setText("");
                    navigateToAddress(BrowserAddress.normalize(input));
                }
                return true;
            }
            return false;
        });
        View more = findViewById(R.id.btnContinueMore);
        if (more != null) more.setOnClickListener(v -> showListSheet(SHEET_HISTORY));
    }

    /** 重画新标签页：常用站点（按访问次数）+ 「继续使用此标签页」。 */
    private void renderNewTabPage() {
        if (newTabPage == null || history == null) return;
        ThemePalette p = currentPalette();

        List<BrowserHistory.Site> sites = history.topSites();
        List<BrowserHistory.Site> top4 = sites.size() > 4 ? sites.subList(0, 4) : sites;
        if (newTabSites != null) {
            newTabSites.removeAllViews();
            newTabSites.setVisibility(top4.isEmpty() ? View.GONE : View.VISIBLE);
            for (BrowserHistory.Site s : top4) {
                newTabSites.addView(buildSiteItem(s, dp(44)));
            }
        }

        // 「继续使用此标签页」：最近访问的那一页（没有就不显示这一块）。
        List<BrowserHistory.Entry> recent = history.recent(1);
        if (newTabContinue != null) {
            boolean has = !recent.isEmpty();
            newTabContinue.setVisibility(has ? View.VISIBLE : View.GONE);
            if (has) {
                BrowserHistory.Entry e = recent.get(0);
                if (continueFavBox != null) {
                    continueFavBox.setBackground(roundBox(p.bgSecondary, 10));
                }
                continueFav.setTextColor(p.textPrimary);
                showFaviconSlot(continueFavIcon, continueFav, e.favicon,
                        e.title.isEmpty() ? e.url : e.title);
                continueTitle.setText(e.title.isEmpty() ? e.url : e.title);
                continueTitle.setTextColor(p.textPrimary);
                continueUrl.setText(shortHost(e.url));
                continueUrl.setTextColor(p.textHint);
                View card = findViewById(R.id.newTabContinueCard);
                if (card != null) card.setOnClickListener(v -> navigateToAddress(e.url));
            }
        }
    }

    /** 一个常用站点（图标位 + 下面一行名字）——新标签页与搜索页共用。 */
    private View buildSiteItem(BrowserHistory.Site s, int boxPx) {
        ThemePalette p = currentPalette();
        LinearLayout item = new LinearLayout(this);
        item.setOrientation(LinearLayout.VERTICAL);
        item.setGravity(Gravity.CENTER_HORIZONTAL);
        item.setLayoutParams(new LinearLayout.LayoutParams(
                0, ViewGroup.LayoutParams.WRAP_CONTENT, 1f));

        View slot = buildFaviconSlot(s.favicon, s.title.isEmpty() ? s.url : s.title,
                boxPx, 999, 13);
        item.addView(slot);

        TextView name = new TextView(this);
        name.setText(s.title.isEmpty() ? s.url : s.title);
        name.setSingleLine(true);
        name.setEllipsize(TextUtils.TruncateAt.END);
        name.setTextSize(11);
        name.setTextColor(p.textSecondary);
        name.setGravity(Gravity.CENTER);
        name.setLayoutParams(new LinearLayout.LayoutParams(
                ViewGroup.LayoutParams.MATCH_PARENT, ViewGroup.LayoutParams.WRAP_CONTENT));
        item.addView(name);

        item.setOnClickListener(v -> navigateToAddress(s.url));
        return item;
    }

    /** 常用站点 / 最近访问上那个方块里的字：标题或网址的第一个字符（大写）。 */
    private String letterOf(String s) {
        if (s == null || s.isEmpty()) return "?";
        String t = s.trim();
        return t.substring(0, 1).toUpperCase(Locale.ROOT);
    }

    /**
     * 把网页图标（data URL）解成位图；没有 / 解不出返回 null（调用方退回字母占位）。
     */
    private Bitmap decodeFavicon(String favicon) {
        if (favicon == null || favicon.isEmpty()) return null;
        Bitmap cached = faviconCache.get(favicon);
        if (cached != null) return cached;
        if (!favicon.startsWith("data:image/")) return null;
        int comma = favicon.indexOf(',');
        if (comma < 0) return null;
        try {
            byte[] bytes = android.util.Base64.decode(favicon.substring(comma + 1),
                    android.util.Base64.DEFAULT);
            Bitmap bmp = BitmapFactory.decodeByteArray(bytes, 0, bytes.length);
            if (bmp != null) faviconCache.put(favicon, bmp);
            return bmp;
        } catch (Exception e) {
            AppLog.d(TAG, "decodeFavicon failed", e);
            return null;
        }
    }

    /**
     * 图标位（列表行 / 常用站点 / 标签卡片共用）：有网页图标就画图标，没有就用
     * 首字母——同一个底块、同一个大小，两种占位不会让行高跳。
     */
    private View buildFaviconSlot(String favicon, String fallbackText, int sizePx,
                                  int radiusDp, float letterSp) {
        ThemePalette p = currentPalette();
        FrameLayout box = new FrameLayout(this);
        box.setBackground(roundBox(p.bgTertiary, radiusDp));
        box.setLayoutParams(new LinearLayout.LayoutParams(sizePx, sizePx));
        Bitmap bmp = decodeFavicon(favicon);
        if (bmp != null) {
            ImageView icon = new ImageView(this);
            icon.setImageBitmap(bmp);
            icon.setScaleType(ImageView.ScaleType.FIT_CENTER);
            int pad = Math.max(dp(2), Math.round(sizePx * 0.16f));
            icon.setPadding(pad, pad, pad, pad);
            box.addView(icon, new FrameLayout.LayoutParams(
                    ViewGroup.LayoutParams.MATCH_PARENT, ViewGroup.LayoutParams.MATCH_PARENT));
        } else {
            TextView letter = new TextView(this);
            letter.setText(letterOf(fallbackText));
            letter.setTextSize(letterSp);
            letter.setTextColor(p.textSecondary);
            letter.setGravity(Gravity.CENTER);
            box.addView(letter, new FrameLayout.LayoutParams(
                    ViewGroup.LayoutParams.MATCH_PARENT, ViewGroup.LayoutParams.MATCH_PARENT));
        }
        return box;
    }

    /**
     * 把图标填进布局里那个静态图标位（「继续使用此标签页」卡片、搜索页的当前页
     * 卡片）：有图标就显示图标，没有就显示首字母。
     */
    private void showFaviconSlot(ImageView icon, TextView letter, String favicon,
                                 String fallbackText) {
        if (icon == null || letter == null) return;
        Bitmap bmp = decodeFavicon(favicon);
        if (bmp != null) {
            icon.setImageBitmap(bmp);
            icon.setVisibility(View.VISIBLE);
            letter.setVisibility(View.GONE);
        } else {
            letter.setText(letterOf(fallbackText));
            letter.setVisibility(View.VISIBLE);
            icon.setVisibility(View.GONE);
        }
    }

    /** 网址的 host[:port]（地址栏与新标签页上那行小字）。 */
    private String shortHost(String url) {
        try {
            Uri u = Uri.parse(url);
            String host = u.getHost();
            if (host == null || host.isEmpty()) return url == null ? "" : url;
            int port = u.getPort();
            return port > 0 ? host + ":" + port : host;
        } catch (Exception e) {
            return url == null ? "" : url;
        }
    }

    /** 圆角方块底（站点图标位、卡片底）。 */
    private GradientDrawable roundBox(int color, int radiusDp) {
        GradientDrawable d = new GradientDrawable();
        d.setShape(GradientDrawable.RECTANGLE);
        d.setCornerRadius(dp(radiusDp));
        d.setColor(color);
        return d;
    }

    /** 把 TextView 的图标（drawableStart 那几颗）刷成指定颜色——图标跟着文字走。 */
    private void tintCompoundDrawables(TextView v, int color) {
        for (android.graphics.drawable.Drawable d : v.getCompoundDrawables()) {
            if (d != null) {
                // mutate()：同一个图标资源被好几个控件共用（ic_browser_close 还挂在
                // 停止键 / 查找关闭 / 抽屉关闭上），不隔离颜色会串到别人身上。
                d.mutate().setTint(color);
            }
        }
    }

    // ── 地址栏搜索页里的联想 ────────────────────────────────────────────────

    private void setupSuggestions() {
        if (overlayInput == null || suggestList == null) return;
        overlayInput.addTextChangedListener(new android.text.TextWatcher() {
            @Override
            public void beforeTextChanged(CharSequence s, int start, int count, int after) {
            }

            @Override
            public void onTextChanged(CharSequence s, int start, int before, int count) {
            }

            @Override
            public void afterTextChanged(android.text.Editable s) {
                if (!isAddressOverlayVisible()) return;
                String text = s == null ? "" : s.toString();
                renderOverlayContent(text);
                updateSuggestions(text);
            }
        });
        overlayInput.setOnEditorActionListener((v, actionId, event) -> {
            if (actionId == EditorInfo.IME_ACTION_GO || actionId == EditorInfo.IME_ACTION_DONE) {
                submitOverlayInput();
                return true;
            }
            return false;
        });
        suggestList.setOnItemClickListener((parent, view, position, id) -> {
            if (position < 0 || position >= suggestions.size()) return;
            BrowserHistory.Suggestion s = suggestions.get(position);
            String target = s.search ? BrowserAddress.searchUrlFor(s.url) : s.url;
            navigateToAddress(target);
        });
    }

    /** 按当前输入刷新联想列表（历史命中 + 一条搜索）。 */
    private void updateSuggestions(String input) {
        suggestions.clear();
        suggestions.addAll(history.suggest(input));
        if (suggestions.isEmpty()) {
            hideSuggestions();
            return;
        }
        ThemePalette p = currentPalette();
        suggestList.setAdapter(new BaseAdapter() {
            @Override
            public int getCount() {
                return suggestions.size();
            }

            @Override
            public Object getItem(int position) {
                return suggestions.get(position);
            }

            @Override
            public long getItemId(int position) {
                return position;
            }

            @Override
            public View getView(int position, View convertView, ViewGroup parent) {
                BrowserHistory.Suggestion s = suggestions.get(position);
                LinearLayout row = new LinearLayout(BrowserActivity.this);
                row.setOrientation(LinearLayout.HORIZONTAL);
                row.setGravity(Gravity.CENTER_VERTICAL);
                row.setPadding(dp(15), dp(9), dp(15), dp(9));

                TextView title = new TextView(BrowserActivity.this);
                title.setText(s.search ? getString(R.string.browser_suggest_search, s.title) : s.title);
                title.setSingleLine(true);
                title.setEllipsize(TextUtils.TruncateAt.END);
                title.setTextSize(13);
                title.setTextColor(p.textPrimary);
                title.setLayoutParams(new LinearLayout.LayoutParams(
                        0, ViewGroup.LayoutParams.WRAP_CONTENT, 1f));
                row.addView(title);

                TextView kind = new TextView(BrowserActivity.this);
                kind.setText(s.search ? R.string.browser_suggest_kind_search
                        : R.string.browser_suggest_kind_history);
                kind.setTextSize(11);
                kind.setTextColor(p.textHint);
                row.addView(kind);
                return row;
            }
        });
        suggestList.setVisibility(View.VISIBLE);
    }

    private void hideSuggestions() {
        if (suggestList != null) suggestList.setVisibility(View.GONE);
    }

    // ── 网页视图 ────────────────────────────────────────────────────────────

    @SuppressLint("SetJavaScriptEnabled")
    private WebView ensureView(Tab tab) {
        if (tab.view != null) return tab.view;
        if (webContainer == null || isFinishing() || isDestroyed()) return null;

        WebView wv = new WebView(this);
        wv.setBackgroundColor(Color.WHITE);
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
        applyUserAgent(s);
        wv.setOverScrollMode(WebView.OVER_SCROLL_NEVER);

        // 日志与错误：与旧页面同一套（BrowserJavascriptInterface + 控制台日志）
        wv.addJavascriptInterface(new BrowserJavascriptInterface(logBuffer), "BrowserNative");
        wv.setWebViewClient(new PageClient(tab));
        wv.setWebChromeClient(new PageChromeClient(tab));
        // 下载：点网页里的下载链接交给系统下载管理器（以前没有监听，点了没反应）。
        wv.setDownloadListener((url, userAgent, contentDisposition, mimetype, contentLength) -> {
            boolean ok = BrowserDownloads.enqueue(this, url, userAgent,
                    contentDisposition, mimetype, contentLength);
            Toast.makeText(this, ok ? R.string.download_started : R.string.download_failed,
                    Toast.LENGTH_SHORT).show();
        });
        // 长按链接 / 图片：由 onCreateContextMenu 装我们自己的几项（见下）。
        //
        // **registerForContextMenu 不能少**：showContextMenu() 只会回调通过
        // registerForContextMenu 挂上的那个 OnCreateContextMenuListener，没注册
        // 的话 onCreateContextMenu 一次都不会被调到——菜单不出现，而 return true
        // 还把 WebView 默认的长按（选文字）吞掉了，比不处理更糟。
        registerForContextMenu(wv);
        wv.setOnLongClickListener(v -> {
            WebView.HitTestResult hit = ((WebView) v).getHitTestResult();
            if (hit == null) return false;
            int type = hit.getType();
            boolean isLink = type == WebView.HitTestResult.SRC_ANCHOR_TYPE
                    || type == WebView.HitTestResult.SRC_IMAGE_ANCHOR_TYPE;
            boolean isImage = type == WebView.HitTestResult.IMAGE_TYPE
                    || type == WebView.HitTestResult.SRC_IMAGE_ANCHOR_TYPE;
            if (!isLink && !isImage) return false;
            longPressHit = hit;
            ((WebView) v).showContextMenu();
            return true;
        });

        wv.setLayoutParams(new FrameLayout.LayoutParams(
                ViewGroup.LayoutParams.MATCH_PARENT, ViewGroup.LayoutParams.MATCH_PARENT));
        wv.setVisibility(tab.id.equals(activeTabId) ? View.VISIBLE : View.GONE);
        webContainer.addView(wv);
        tab.view = wv;
        return wv;
    }

    /** 桌面模式：换 UA 并按电脑网页渲染（对所有标签生效，且记进偏好）。 */
    private void applyUserAgent(WebSettings s) {
        if (desktopMode) {
            s.setUserAgentString(DESKTOP_UA);
            s.setUseWideViewPort(true);
            s.setLoadWithOverviewMode(false);
        } else {
            s.setUserAgentString(mobileUserAgent);
            s.setUseWideViewPort(true);
            s.setLoadWithOverviewMode(true);
        }
    }

    /**
     * 长按菜单：网页里的链接给「复制链接 / 在新标签打开」，图片给「复制图片地址」。
     *
     * WebView 的长按在链接上不会自己弹任何菜单（Chromium 没有默认的 context
     * menu），所以以前长按链接什么都不发生。这里用 Activity 的
     * onCreateContextMenu 接住它——WebView 把 {@link WebView.HitTestResult}
     * 当作 ContextMenuInfo 传过来。
     */
    @Override
    public void onCreateContextMenu(ContextMenu menu, View v, ContextMenu.ContextMenuInfo menuInfo) {
        if (!(v instanceof WebView)) {
            super.onCreateContextMenu(menu, v, menuInfo);
            return;
        }
        WebView.HitTestResult hit = longPressHit != null ? longPressHit : ((WebView) v).getHitTestResult();
        if (hit == null) return;
        int type = hit.getType();
        String extra = hit.getExtra() == null ? "" : hit.getExtra();
        if (type == WebView.HitTestResult.SRC_ANCHOR_TYPE
                || type == WebView.HitTestResult.SRC_IMAGE_ANCHOR_TYPE) {
            if (EmbeddedBrowser.isAllowedUrl(extra)) {
                menu.add(0, MENU_LINK_COPY, 0, R.string.browser_link_copy);
                menu.add(0, MENU_LINK_NEW_TAB, 1, R.string.browser_link_new_tab);
            }
        }
        if (type == WebView.HitTestResult.IMAGE_TYPE
                || type == WebView.HitTestResult.SRC_IMAGE_ANCHOR_TYPE) {
            if (!extra.isEmpty()) menu.add(0, MENU_IMAGE_COPY, 2, R.string.browser_image_copy);
        }
    }

    @Override
    public boolean onContextItemSelected(MenuItem item) {
        WebView.HitTestResult hit = longPressHit;
        longPressHit = null;
        if (hit == null) return super.onContextItemSelected(item);
        String extra = hit.getExtra() == null ? "" : hit.getExtra();
        switch (item.getItemId()) {
            case MENU_LINK_COPY:
                copyToClipboard(getString(R.string.browser_link_copied), extra);
                return true;
            case MENU_LINK_NEW_TAB: {
                if (!EmbeddedBrowser.isAllowedUrl(extra)) return true;
                if (tabs.size() >= MAX_TABS) {
                    Toast.makeText(this, getString(R.string.browser_tab_limit, MAX_TABS),
                            Toast.LENGTH_SHORT).show();
                    return true;
                }
                Tab tab = openTabInBackground("");
                tab.url = extra;
                switchTab(tab.id);
                navigateToAddress(extra);
                return true;
            }
            case MENU_IMAGE_COPY:
                copyToClipboard(getString(R.string.browser_link_copied), extra);
                return true;
            default:
                return super.onContextItemSelected(item);
        }
    }

    private static final int MENU_LINK_COPY = 1;
    private static final int MENU_LINK_NEW_TAB = 2;
    private static final int MENU_IMAGE_COPY = 3;

    private void copyToClipboard(String toast, String text) {
        if (text == null || text.isEmpty()) return;
        ClipboardManager cm = (ClipboardManager) getSystemService(Context.CLIPBOARD_SERVICE);
        if (cm != null) cm.setPrimaryClip(ClipData.newPlainText("link", text));
        Toast.makeText(this, toast, Toast.LENGTH_SHORT).show();
    }

    /** 网页里点了「选文件」：起系统选择器，结果在 onActivityResult 里交回去。 */
    @Override
    protected void onActivityResult(int requestCode, int resultCode, Intent data) {
        if (requestCode == REQUEST_FILE_CHOOSER) {
            if (pendingFileCallback != null) {
                Uri[] result = WebChromeClient.FileChooserParams.parseResult(resultCode, data);
                pendingFileCallback.onReceiveValue(result);
                pendingFileCallback = null;
            }
            return;
        }
        super.onActivityResult(requestCode, resultCode, data);
    }

    /** 这一页的 WebViewClient：http/https 一律在本页打开，别的交给系统。 */
    private class PageClient extends WebViewClient {
        private final Tab tab;

        PageClient(Tab tab) {
            this.tab = tab;
        }

        @Override
        public void onPageStarted(WebView view, String url, Bitmap favicon) {
            super.onPageStarted(view, url, favicon);
            tab.loading = true;
            // about:blank 是「首页」按钮清页面的产物：不算一个网址，否则新标签页
            // 会被判成「有网页」而露出来。
            if (url != null && !"about:blank".equals(url)) tab.url = url;
            tab.error = "";
            view.evaluateJavascript(JSErrorInjector.buildScript("BrowserNative"), null);
            if (tab.id.equals(activeTabId)) applyStateToChrome();
        }

        @Override
        public void onPageFinished(WebView view, String url) {
            tab.loading = false;
            if (url != null && !"about:blank".equals(url)) tab.url = url;
            String title = view.getTitle();
            if (title != null) tab.title = title;
            if (swipeRefreshLayout != null) swipeRefreshLayout.setRefreshing(false);
            // 记进历史（同一网址只留最近一次；带上站点图标，列表里才不是首字母）。
            if (url != null && EmbeddedBrowser.isAllowedUrl(url) && history != null) {
                history.record(url, tab.title, System.currentTimeMillis(), tab.favicon);
                persistHistory();
            }
            if (tab.id.equals(activeTabId)) applyStateToChrome();
        }

        @Override
        public boolean shouldOverrideUrlLoading(WebView view, WebResourceRequest request) {
            Uri url = request.getUrl();
            if (url == null) return true;
            // 这一页就是用户的浏览器：http/https 一律在这里打开（以前只放行
            // 本机地址，别的丢给系统浏览器——用户在地址栏敲个网址回车就被
            // 甩到手机自带浏览器去了）。只拦非 http/https（tel: / mailto: 之类），
            // 那些还是交给系统。
            String scheme = url.getScheme();
            if (scheme != null
                    && (scheme.equalsIgnoreCase("http") || scheme.equalsIgnoreCase("https"))) {
                return false;
            }
            try {
                startActivity(new Intent(Intent.ACTION_VIEW, url));
            } catch (Exception e) {
                AppLog.w(TAG, "no activity for " + url, e);
            }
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
            if (swipeRefreshLayout != null) swipeRefreshLayout.setRefreshing(false);
            if (request != null && request.isForMainFrame()) {
                tab.loading = false;
                tab.error = "loadFailed";
                AppLog.w(TAG, "page load failed: " + request.getUrl());
                if (tab.id.equals(activeTabId)) applyStateToChrome();
            }
        }
    }

    /** 这一页的 WebChromeClient：进度条、标题、图标、控制台日志、选文件。 */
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
            if (progressBar == null) return;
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
            if (tab.id.equals(activeTabId)) applyStateToChrome();
        }

        @Override
        public void onReceivedIcon(WebView view, Bitmap icon) {
            if (icon == null) return;
            try {
                java.io.ByteArrayOutputStream out = new java.io.ByteArrayOutputStream();
                icon.compress(Bitmap.CompressFormat.PNG, 100, out);
                tab.favicon = "data:image/png;base64," + android.util.Base64.encodeToString(
                        out.toByteArray(), android.util.Base64.NO_WRAP);
            } catch (Exception e) {
                AppLog.w(TAG, "onReceivedIcon failed", e);
                return;
            }
            // 图标比页面加载完晚到一点：补进历史 / 书签里（标签切换器、列表抽屉、
            // 常用站点都从那里读图标），并把已经开着的那些浮层重画一遍。
            if (history != null && history.setFavicon(tab.url, tab.favicon)) persistHistory();
            if (bookmarks != null && bookmarks.setFavicon(tab.url, tab.favicon)) persistBookmarks();
            if (tab.id.equals(activeTabId) && isAddressOverlayVisible()) renderOverlayPageCard();
            renderTopTabs();
            if (tabSwitcher != null && tabSwitcher.getVisibility() == View.VISIBLE) {
                renderTabSwitcher();
            }
            if (newTabPage != null && newTabPage.getVisibility() == View.VISIBLE) {
                renderNewTabPage();
            }
        }

        /**
         * 网页里的 {@code <input type="file">}：以前没有这个回调，点上传按钮
         * 什么都不会发生。起系统文件选择器，结果在 onActivityResult 交回去。
         */
        @Override
        public boolean onShowFileChooser(WebView webView, ValueCallback<Uri[]> callback,
                                         FileChooserParams params) {
            if (pendingFileCallback != null) {
                pendingFileCallback.onReceiveValue(null);
            }
            pendingFileCallback = callback;
            Intent picker;
            try {
                picker = params.createIntent();
            } catch (Exception e) {
                picker = new Intent(Intent.ACTION_GET_CONTENT);
                picker.addCategory(Intent.CATEGORY_OPENABLE);
                picker.setType("*/*");
                if (params.getMode() == FileChooserParams.MODE_OPEN_MULTIPLE) {
                    picker.putExtra(Intent.EXTRA_ALLOW_MULTIPLE, true);
                }
            }
            try {
                startActivityForResult(picker, REQUEST_FILE_CHOOSER);
            } catch (Exception e) {
                AppLog.w(TAG, "no file picker available", e);
                pendingFileCallback.onReceiveValue(null);
                pendingFileCallback = null;
                return false;
            }
            return true;
        }
    }

    // ── 页内查找 ────────────────────────────────────────────────────────────

    private void showFindBar() {
        if (findBar == null) return;
        findBar.setVisibility(View.VISIBLE);
        EditText findInput = findViewById(R.id.findInput);
        findInput.setText("");
        findInput.requestFocus();
        View count = findViewById(R.id.findResultCount);
        if (count != null) count.setVisibility(View.GONE);
    }

    private void setupFindBar() {
        if (findBar == null) return;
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
            if (countView == null) return;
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
        if (findBar != null) findBar.setVisibility(View.GONE);
        View count = findViewById(R.id.findResultCount);
        if (count != null) count.setVisibility(View.GONE);
    }

    // ── 下拉刷新 / 系统返回手势排除 ──────────────────────────────────────────

    /**
     * 下拉刷新，只在网页真的停在最顶上时才认。
     *
     * 以前这里只挂了刷新动作，没告诉 SwipeRefreshLayout「网页能不能再往上滚」。
     * 控件默认拿它的直接子视图（网页容器那个 FrameLayout）去问
     * {@code canScrollVertically(-1)}——一个 FrameLayout 永远滚不动，答案恒是
     * 「不能往上滚」，于是**不管网页在哪一段，只要手指往下拉就会被当成下拉刷新**：
     * 用户的原话是「每次下拉基本上都会触发刷新」。真相在网页视图里，所以这里
     * 自己回答：当前标签的 WebView 滚下去过（偏移 > 0）就不许刷新。
     */
    private void setupSwipeRefresh() {
        if (swipeRefreshLayout == null) return;
        swipeRefreshLayout.setOnChildScrollUpCallback((parent, child) -> {
            Tab t = activeTab();
            WebView wv = t == null ? null : t.view;
            if (wv == null) return false;
            return wv.getScrollY() > 0 || wv.canScrollVertically(-1);
        });
        swipeRefreshLayout.setOnRefreshListener(() -> {
            Tab t = activeTab();
            if (t != null && t.view != null) t.view.reload();
            else swipeRefreshLayout.setRefreshing(false);
        });
    }

    /**
     * 网页区左右两缘别抢系统的「返回」手势。
     *
     * 安卓 10 起从屏幕左右边缘往里划就被系统当成返回（落到 onBackPressed →
     * 网页能退就退一页）。可网页里横向滑一下（看表格、滑图片、左右翻页）是常事，
     * 手指起在边上就会被判成返回——用户的原话是「往下滑滚动经常变成返回上一页」。
     *
     * 以前这里自己写了一个**比系统还宽一倍多**的返回手势（屏宽 15% 起手、横向
     * 位移过 80dp 就 goBack），两套叠在一起，几乎一碰边就退页。现在把自绘那套整段
     * 删掉，只留下向系统申请的那一条窄带（{@link View#setSystemGestureExclusionRects}）：
     * 网页区两缘不再触发系统返回，要返回走菜单里的「后退」或硬件返回键。
     *
     * 系统每侧只认 200dp 的高度（超出的它自己裁掉），所以那一带以外仍是系统返回——
     * 这是系统定的，应用改不了。
     */
    private void setupGestureExclusion() {
        if (android.os.Build.VERSION.SDK_INT < android.os.Build.VERSION_CODES.Q) return;
        excludeEdgeBackGesture(swipeRefreshLayout);
        excludeEdgeBackGesture(newTabPage);
    }

    /** 把 {@code v} 的左右两缘各报一条窄带给系统（见 {@link #setupGestureExclusion}）。 */
    private void excludeEdgeBackGesture(View v) {
        if (v == null || android.os.Build.VERSION.SDK_INT < android.os.Build.VERSION_CODES.Q) {
            return;
        }
        v.addOnLayoutChangeListener(
                (view, l, t, r, b, oldL, oldT, oldR, oldB) -> applyEdgeExclusion(view));
        applyEdgeExclusion(v);
    }

    /** 按当前尺寸算左右两条窄带报上去（还没量好就先不报，布局完那次回调会再来）。 */
    private void applyEdgeExclusion(View v) {
        int w = v.getWidth();
        int h = v.getHeight();
        if (w <= 0 || h <= 0) return;
        int band = dp(24);
        List<android.graphics.Rect> rects = new ArrayList<>();
        rects.add(new android.graphics.Rect(0, 0, band, h));
        rects.add(new android.graphics.Rect(w - band, 0, w, h));
        v.setSystemGestureExclusionRects(rects);
    }

    // ── 桌面模式 / 清除数据 / 日志 ──────────────────────────────────────────

    /**
     * 桌面模式：换 UA 按电脑网页渲染（菜单里带勾）。
     *
     * 以前只改当前标签，新开的标签、切过去的标签还是手机版，而且不记进偏好
     * （退出再进就没了）。现在对所有标签生效并持久化。
     */
    private void toggleDesktopMode() {
        desktopMode = !desktopMode;
        try {
            prefs().edit().putBoolean(KEY_DESKTOP_MODE, desktopMode).apply();
        } catch (Exception e) {
            AppLog.w(TAG, "persist desktop mode failed", e);
        }
        for (Tab t : tabs.values()) {
            if (t.view == null) continue;
            applyUserAgent(t.view.getSettings());
            t.view.reload();
        }
        updateDesktopModeMenuItem();
        Toast.makeText(this,
                desktopMode ? R.string.browser_desktop_mode_on : R.string.browser_desktop_mode_off,
                Toast.LENGTH_SHORT).show();
    }

    /**
     * 桌面模式那一项的文案跟着当前模式走。
     *
     * 以前这一项的文字写死在布局里（永远「桌面模式」），切到桌面模式后菜单里
     * 还是写「桌面模式」——看不出点它会切回移动端。现在：移动端时显示「桌面模式」
     * （点了切到桌面模式），桌面模式时显示「移动端模式」（点了切回来）。
     */
    private void updateDesktopModeMenuItem() {
        View item = findViewById(R.id.miDesktop);
        if (item instanceof TextView) {
            ((TextView) item).setText(desktopMode
                    ? R.string.browser_mobile_mode
                    : R.string.browser_desktop_mode);
        }
    }

    private void showLogBottomSheet() {
        // 连点两次菜单会叠出两个面板：已经有开着的那一个就不再新建。
        if (logBottomSheet != null && logBottomSheet.isAdded()) return;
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

    /**
     * 清这一页访问过的那些站点的 Cookie / 站点存储 / 缓存 / 历史，然后重载当前页。
     *
     * **不能用 `removeAllCookies` / `deleteAllData`**：那两个是进程级的，而浏览器
     * 页面与主界面现在同进程——照做会把 ClawBench 自己的会话 Cookie（下一个请求
     * 401，用户被踢回登录页）和同源 localStorage（dock 顺序、面板状态、设置项）
     * 一起清掉。改成按「这一页打开过的 origin」逐个清，并跳过主界面那个服务端。
     */
    private void clearBrowsingData() {
        java.util.Set<String> origins = new java.util.LinkedHashSet<>();
        for (Tab t : tabs.values()) {
            String origin = originOf(t.url);
            if (origin != null) origins.add(origin);
        }
        String own = ownServerOrigin();
        CookieManager cm = CookieManager.getInstance();
        for (String origin : origins) {
            if (origin.equals(own)) continue; // 主界面自己的登录态不动
            WebStorage.getInstance().deleteOrigin(origin);
            clearCookiesFor(cm, origin);
        }
        Tab t = activeTab();
        if (t != null && t.view != null) {
            t.view.clearCache(true);
            t.view.clearHistory();
        }
        if (history != null) {
            history.clear();
            persistHistory();
        }
        Toast.makeText(this, R.string.browser_clear_done, Toast.LENGTH_SHORT).show();
        if (t != null && t.view != null && t.view.getUrl() != null) {
            t.view.reload();
        }
    }

    /** 取一个网址的 origin（scheme://host[:port]）；取不到返回 null。 */
    private static String originOf(String url) {
        if (url == null || url.isEmpty()) return null;
        try {
            Uri u = Uri.parse(url);
            String scheme = u.getScheme();
            String host = u.getHost();
            if (scheme == null || host == null) return null;
            int port = u.getPort();
            return scheme + "://" + host + (port > 0 ? ":" + port : "");
        } catch (Exception e) {
            return null;
        }
    }

    /** 主界面连的那个服务端的 origin（它自己的 Cookie 与站点存储不能清）。 */
    private String ownServerOrigin() {
        SharedPreferences sp = getSharedPreferences(ThemePalette.PREFS_NAME, Context.MODE_PRIVATE);
        return originOf(sp.getString("server_url", ""));
    }

    /** 把一个 origin 上的 Cookie 逐个过期掉（CookieManager 没有「按域全清」的接口）。 */
    private void clearCookiesFor(CookieManager cm, String origin) {
        String existing = cm.getCookie(origin);
        if (existing == null || existing.isEmpty()) return;
        boolean secure = origin.startsWith("https://");
        String suffix = "=; Path=/; Max-Age=0" + (secure ? "; Secure" : "");
        for (String pair : existing.split(";")) {
            int eq = pair.indexOf('=');
            if (eq <= 0) continue;
            String name = pair.substring(0, eq).trim();
            if (name.isEmpty()) continue;
            cm.setCookie(origin, name + suffix);
        }
    }

    // ── 隧道等待 ────────────────────────────────────────────────────────────

    /**
     * 本机地址（localhost / 127.0.0.1）里写的那个端口；不是本机地址或没写端口
     * 就是 0。
     *
     * 端口只从这一次要打开的网址里取：以前它存在一个共享字段里，输入不带端口
     * 的 `http://localhost/` 时会沿用上一个本机地址的端口，等的是一个跟当前
     * 地址毫无关系的端口。
     */
    static int loopbackPortOf(String url) {
        if (url == null || url.isEmpty()) return 0;
        try {
            Uri u = Uri.parse(url);
            String host = u.getHost();
            if (!"localhost".equals(host) && !"127.0.0.1".equals(host)) return 0;
            return Math.max(u.getPort(), 0);
        } catch (Exception e) {
            return 0;
        }
    }

    /**
     * 打开一个网址：只有「本机地址 + 这个端口有映射」才等隧道，其余直接加载。
     *
     * 映射可能由用户手动建，也可能是聊天里点链接时自动建的；打开本机地址
     * 而还没有映射时，先按原地址加载（默认不映射），并在页面上给一条可关闭
     * 的横幅问用户要不要建一条。点「不用」= 本次打开期间这个端口不再问。
     */
    private void loadOrWaitForTunnel(Tab tab, String url) {
        int port = loopbackPortOf(url);
        if (port > 0 && BackgroundService.hasForwardedPort(this, port)) {
            if (tab != null && tab.id.equals(loopbackOfferTabId)) hideLoopbackOffer();
            waitForTunnelAndLoad(tab, url, port);
            return;
        }
        loadNow(tab, url);
        if (port > 0 && !loopbackDeclinedPorts.contains(port) && !isOwnServerLoopback()) {
            showLoopbackOffer(tab, port, url);
        } else if (tab != null && tab.id.equals(loopbackOfferTabId)) {
            hideLoopbackOffer();
        }
    }

    /** 服务端与这台设备同机（页面自己就是从本机地址加载的）：127.0.0.1 就是同一台机器。 */
    private boolean isOwnServerLoopback() {
        try {
            String server = prefs().getString("server_url", "");
            if (server == null || server.isEmpty()) return false;
            String h = Uri.parse(server).getHost();
            if (h == null) return false;
            h = h.replace("[", "").replace("]", "");
            return "localhost".equals(h) || "127.0.0.1".equals(h) || "::1".equals(h);
        } catch (Exception e) {
            return false;
        }
    }

    /** 弹本机地址提示横幅（只在当前标签上显示，切走就收起）。 */
    private void showLoopbackOffer(Tab tab, int port, String url) {
        if (tab == null || !tab.id.equals(activeTabId)) return;
        loopbackOfferPort = port;
        loopbackOfferTabId = tab.id;
        loopbackOfferUrl = url;
        if (loopbackOfferBanner == null) return;
        String host;
        try {
            Uri u = Uri.parse(url);
            host = (u.getHost() == null ? "" : u.getHost()) + ":" + port;
        } catch (Exception ignored) {
            host = ":" + port;
        }
        if (loopbackOfferText != null) {
            loopbackOfferText.setText(getString(R.string.browser_loopback_offer_title, host));
        }
        loopbackOfferBanner.setVisibility(View.VISIBLE);
    }

    private void hideLoopbackOffer() {
        loopbackOfferPort = 0;
        loopbackOfferTabId = "";
        loopbackOfferUrl = "";
        if (loopbackOfferBanner != null) loopbackOfferBanner.setVisibility(View.GONE);
    }

    /** 横幅里点「建立映射」：建一条 auto 映射，地址改到本机监听端口再打开。 */
    private void confirmLoopbackOffer() {
        int port = loopbackOfferPort;
        String url = loopbackOfferUrl;
        String tabId = loopbackOfferTabId;
        hideLoopbackOffer();
        if (port <= 0 || url == null || url.isEmpty()) return;
        BackgroundService.createAutoPortMapping(this, port, bound -> {
            if (bound <= 0) return;
            Tab tab = tabs.get(tabId);
            if (tab == null) return;
            String rewritten = rewriteLoopbackUrl(url, bound);
            if (rewritten == null) return;
            tab.url = rewritten;
            // 映射已经建好、本机监听正在绑：直接等隧道就绪再加载，不再回头判
            // hasForwardedPort（那时它还没写进表里，会立刻又弹一次横幅）。
            waitForTunnelAndLoad(tab, rewritten, bound);
        });
    }

    /** 横幅里点「不用 / 关闭」：这个端口本次打开期间不再问。 */
    private void dismissLoopbackOffer() {
        if (loopbackOfferPort > 0) loopbackDeclinedPorts.add(loopbackOfferPort);
        hideLoopbackOffer();
    }

    /** 把本机地址的端口换成映射后的本机监听端口。 */
    private static String rewriteLoopbackUrl(String url, int localPort) {
        try {
            Uri u = Uri.parse(url);
            String host = u.getHost();
            if (!"localhost".equals(host) && !"127.0.0.1".equals(host)) return null;
            return u.buildUpon().encodedAuthority("localhost:" + localPort).build().toString();
        } catch (Exception e) {
            return null;
        }
    }

    /**
     * 等某一条端口就绪再加载（映射已经建了、但隧道可能还没起来）。
     * 等待期间盖一块提示；超时后点一下重试。
     */
    private void waitForTunnelAndLoad(Tab tab, String url, int port) {
        if (port <= 0) {
            loadNow(tab, url);
            return;
        }
        Thread prev = tunnelWaitThread;
        if (prev != null && prev.isAlive()) prev.interrupt();

        if (tunnelWaitingOverlay != null) {
            tunnelWaitingOverlay.setVisibility(View.VISIBLE);
            tunnelWaitingText.setText(R.string.browser_tunnel_waiting);
            tunnelWaitingOverlay.setOnClickListener(null);
            tunnelWaitingOverlay.setClickable(false);
        }

        tunnelWaitRunning.set(true);
        Thread t = new Thread(() -> {
            int elapsed = 0;
            try {
                while (elapsed < MAX_TUNNEL_WAIT_MS) {
                    if (Thread.interrupted()) return;
                    if (testLocalPort(port)) {
                        AppLog.i(TAG, "tunnel ready after " + elapsed + "ms, loading " + url);
                        runOnUiThread(() -> loadNow(tab, url));
                        return;
                    }
                    Thread.sleep(TUNNEL_POLL_INTERVAL_MS);
                    elapsed += TUNNEL_POLL_INTERVAL_MS;
                }
                AppLog.w(TAG, "tunnel wait timed out for port " + port);
                runOnUiThread(() -> {
                    tunnelWaitingText.setText(R.string.browser_tunnel_failed);
                    tunnelWaitingOverlay.setOnClickListener(
                            v -> waitForTunnelAndLoad(tab, url, port));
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
        if (tunnelWaitingOverlay != null) tunnelWaitingOverlay.setVisibility(View.GONE);
        WebView v = ensureView(tab);
        if (v == null) return;
        tab.url = url;
        tab.error = "";
        if (tab.id.equals(activeTabId)) applyStateToChrome();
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
            public void onReceive(Context context, Intent intent) {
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
            registerReceiver(themeReceiver, filter, Context.RECEIVER_NOT_EXPORTED);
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
     * 代码里按主题重新刷一遍。
     */
    private void applyThemeColors() {
        ThemePalette p = currentPalette();

        View content = findViewById(android.R.id.content);
        View root = (content instanceof ViewGroup && ((ViewGroup) content).getChildCount() > 0)
                ? ((ViewGroup) content).getChildAt(0)
                : content;
        if (root != null) root.setBackgroundColor(p.bgPrimary);
        getWindow().getDecorView().setBackgroundColor(p.bgPrimary);

        // 面板底（bg-secondary）：顶部页签条、查找条、右上角菜单、列表抽屉、底部 Footer。
        // （工具条不再是面板底——参考图里它是页面色，和网页区同色，归到下面的 pageSurfaces。）
        int[] surfaces = {R.id.topTabStrip, R.id.findBar, R.id.menuPopup, R.id.listSheet,
                R.id.browserFooter, R.id.loopbackOfferBanner};
        for (int id : surfaces) {
            View v = findViewById(id);
            if (v != null) v.setBackgroundColor(p.bgSecondary);
        }
        // 页面底（bg-primary）：顶部工具条、新标签页、地址栏搜索页、标签切换器、
        // 加载失败页、联想列表——它们盖的是整块网页区，不是一条面板。
        int[] pageSurfaces = {R.id.browserToolbar, R.id.newTabPage, R.id.addressOverlay,
                R.id.tabSwitcher, R.id.loadErrorView, R.id.suggestList};
        for (int id : pageSurfaces) {
            View v = findViewById(id);
            if (v != null) v.setBackgroundColor(p.bgPrimary);
        }
        // 菜单是圆角卡片、列表抽屉是上圆角面板——重刷时保留形状。
        View menuView = findViewById(R.id.menuPopup);
        if (menuView != null) menuView.setBackground(menuPopupBackground(p));
        View sheetView = findViewById(R.id.listSheet);
        if (sheetView != null) sheetView.setBackground(sheetBackground(p));

        // 底部 Footer 的分隔线与「返回主应用」按钮（与输入框同一套胶囊底）。
        View footerDivider = findViewById(R.id.footerDivider);
        if (footerDivider != null) footerDivider.setBackgroundColor(p.bgTertiary);
        View backToApp = findViewById(R.id.btnBackToApp);
        if (backToApp instanceof TextView) {
            ((TextView) backToApp).setTextColor(p.textPrimary);
            backToApp.setBackground(fieldBackground(p));
            for (android.graphics.drawable.Drawable d
                    : ((TextView) backToApp).getCompoundDrawables()) {
                if (d != null) d.setTint(p.textSecondary);
            }
        }

        if (urlBar != null) urlBar.setTextColor(p.textPrimary);
        // 地址栏胶囊的底挪到了外框 urlBarBox 上（框里还要放放大镜和收藏星标，
        // 底得把它们一起包住），所以底色刷外框、文字色刷网址自己。
        if (urlBarBox != null) urlBarBox.setBackground(fieldBackground(p));
        // 输入框的底挪到了外框上（框里还要放那个清空叉，叉得一起被底包住），
        // 所以底色刷外框、文字色刷输入框自己。
        int[] fieldBoxes = {R.id.findInputBox, R.id.newTabSearchBox, R.id.tabSearchBox,
                R.id.overlayInputBox};
        for (int id : fieldBoxes) {
            View v = findViewById(id);
            if (v != null) v.setBackground(fieldBackground(p));
        }
        int[] fields = {R.id.findInput, R.id.newTabSearch, R.id.tabSearch, R.id.overlayInput};
        for (int id : fields) {
            View v = findViewById(id);
            if (v instanceof EditText) {
                ((EditText) v).setTextColor(p.textPrimary);
                ((EditText) v).setHintTextColor(p.textHint);
            }
        }
        if (loadErrorUrl != null) loadErrorUrl.setTextColor(p.textHint);
        if (loadErrorText != null) loadErrorText.setTextColor(p.textPrimary);
        if (sheetEmpty != null) sheetEmpty.setTextColor(p.textHint);
        if (sheetTitle != null) sheetTitle.setTextColor(p.textPrimary);
        if (btnSheetClear != null) btnSheetClear.setTextColor(p.textSecondary);

        // 图标按钮：同一个 tint
        int[] iconBtns = {R.id.btnHome, R.id.btnBack, R.id.btnForward, R.id.btnReload,
                R.id.btnStripNewTab, R.id.btnUrlStar, R.id.addrSearchIcon,
                R.id.btnMore, R.id.btnStop,
                R.id.btnOverlayBack, R.id.btnOverlayShare, R.id.btnOverlayCopy,
                R.id.btnOverlayEdit, R.id.btnFindPrev, R.id.btnFindNext, R.id.btnFindClose,
                R.id.btnSheetClose, R.id.btnOverlayClear, R.id.btnNewTabSearchClear,
                R.id.btnTabSearchClear, R.id.btnFindClear, R.id.btnLoopbackOfferClose};
        for (int id : iconBtns) {
            View v = findViewById(id);
            if (v instanceof ImageView) {
                ((ImageView) v).setImageTintList(ColorStateList.valueOf(p.textSecondary));
            }
        }
        if (aiBadge != null) aiBadge.setImageTintList(ColorStateList.valueOf(p.accent));
        if (btnTabs != null) {
            btnTabs.setTextColor(p.textSecondary);
            btnTabs.setBackground(tabCountBackground(p));
        }

        // 菜单里的文字项：图标跟文字同一个颜色（以前图标单独用次级文字色，
        // 比旁边的文字灰一档，一列看下来发闷不齐；「关闭」那行更是红字配灰图标）。
        int[] menuItems = {R.id.miNewTab, R.id.miHistory, R.id.miBookmarks, R.id.miRecentClosed,
                R.id.miSwitcher, R.id.miFind, R.id.miDesktop, R.id.miLog, R.id.miClear};
        for (int id : menuItems) {
            View v = findViewById(id);
            if (v instanceof TextView) {
                ((TextView) v).setTextColor(p.textPrimary);
                tintCompoundDrawables((TextView) v, p.textPrimary);
            }
        }
        View close = findViewById(R.id.miClose);
        if (close instanceof TextView) {
            ((TextView) close).setTextColor(p.error);
            tintCompoundDrawables((TextView) close, p.error);
        }

        if (loopbackOfferText != null) loopbackOfferText.setTextColor(p.textSecondary);
        View offerDismiss = findViewById(R.id.btnLoopbackOfferDismiss);
        if (offerDismiss instanceof TextView) ((TextView) offerDismiss).setTextColor(p.textSecondary);
        View offerCreate = findViewById(R.id.btnLoopbackOfferCreate);
        if (offerCreate instanceof TextView) ((TextView) offerCreate).setTextColor(p.accent);
        TextView count = findViewById(R.id.findResultCount);
        if (count != null) count.setTextColor(p.textHint);
        View retry = findViewById(R.id.btnRetry);
        if (retry != null) {
            retry.setBackground(fieldBackground(p));
            ((TextView) retry).setTextColor(p.textPrimary);
        }
        if (newTabPage != null) {
            View logo = findViewById(R.id.newTabLogo);
            if (logo instanceof ImageView) {
                ((ImageView) logo).setImageTintList(ColorStateList.valueOf(p.accent));
                logo.setBackground(roundBox(p.bgTertiary, 10));
            }
            View continueCard = findViewById(R.id.newTabContinueCard);
            if (continueCard != null) continueCard.setBackground(roundBox(p.bgSecondary, 10));
            renderNewTabPage();
        }

        if (tunnelWaitingText != null) tunnelWaitingText.setTextColor(p.textHint);
        if (tunnelWaitingOverlay != null) tunnelWaitingOverlay.setBackgroundColor(p.bgPrimary);
        if (progressBar != null
                && android.os.Build.VERSION.SDK_INT >= android.os.Build.VERSION_CODES.LOLLIPOP) {
            progressBar.setProgressTintList(ColorStateList.valueOf(p.accent));
        }
        if (swipeRefreshLayout != null) {
            swipeRefreshLayout.setProgressBackgroundColorSchemeColor(p.bgSecondary);
            swipeRefreshLayout.setColorSchemeColors(p.accent);
        }

        // 浮层里的内容每次都是动态建的（读主题），这里重画一次让已开着的跟着变
        if (tabSwitcher != null && tabSwitcher.getVisibility() == View.VISIBLE) renderTabSwitcher();
        if (listSheet != null && listSheet.getVisibility() == View.VISIBLE) renderListSheet();
        if (isAddressOverlayVisible()) {
            renderOverlayPageCard();
            renderOverlaySites();
        }
        applyStateToChrome();

        getWindow().setStatusBarColor(p.bgSecondary);
        getWindow().setNavigationBarColor(p.bgPrimary);
        applySystemBarIconTone(p);
    }

    /** 右上角菜单的底：圆角卡片 + 细描边（与 bg_menu_popup 同一个形状）。 */
    private android.graphics.drawable.Drawable menuPopupBackground(ThemePalette p) {
        GradientDrawable d = new GradientDrawable();
        d.setShape(GradientDrawable.RECTANGLE);
        d.setCornerRadius(dp(14));
        d.setColor(p.bgSecondary);
        d.setStroke(dp(1), p.bgTertiary);
        return d;
    }

    /** 底部面板的底：上圆角 + 面板色。 */
    private android.graphics.drawable.Drawable sheetBackground(ThemePalette p) {
        GradientDrawable d = new GradientDrawable();
        d.setShape(GradientDrawable.RECTANGLE);
        float r = dp(14);
        d.setCornerRadii(new float[]{r, r, r, r, 0, 0, 0, 0});
        d.setColor(p.bgSecondary);
        return d;
    }

    /** 标签数按钮的底：方框描边（Chrome 移动版那个数字角标）。 */
    private android.graphics.drawable.Drawable tabCountBackground(ThemePalette p) {
        GradientDrawable d = new GradientDrawable();
        d.setShape(GradientDrawable.RECTANGLE);
        d.setCornerRadius(dp(7));
        d.setColor(Color.TRANSPARENT);
        d.setStroke(dp(2), p.textSecondary);
        return d;
    }

    /** 输入框底：主题 bg-primary 填充 + bg-tertiary 描边。 */
    private android.graphics.drawable.Drawable fieldBackground(ThemePalette p) {
        GradientDrawable d = new GradientDrawable();
        d.setShape(GradientDrawable.RECTANGLE);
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
