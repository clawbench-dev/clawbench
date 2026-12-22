package com.clawbench.app;

import org.junit.After;
import org.junit.Before;
import org.junit.Test;

import java.lang.reflect.Constructor;
import java.lang.reflect.Field;
import java.lang.reflect.Method;
import java.util.concurrent.CopyOnWriteArrayList;
import java.util.concurrent.atomic.AtomicBoolean;

import static org.mockito.Mockito.*;
import static org.junit.Assert.assertEquals;
import static org.junit.Assert.assertNotNull;
import static org.junit.Assert.assertTrue;
import static org.junit.Assert.assertNull;

import android.view.View;
import android.widget.TextView;
import androidx.fragment.app.FragmentController;

/**
 * Unit tests for BrowserActivity and MainActivity WebView lifecycle methods
 * (pauseWebView/resumeWebView) that pause/resume WebView to save resources,
 * and BrowserActivity keep-alive behavior (onNewIntent, moveTaskToBack).
 *
 * Uses Unsafe.allocateInstance() to create Activities without triggering
 * AppCompatActivity's constructor. Uses Mockito to mock WebView.
 * With returnDefaultValues = true, android.jar stubs are no-ops.
 */
public class WebViewLifecycleTest {

    private MainActivity mainActivity;
    private BrowserActivity browserActivity;

    /** openTab 收到的网址（onNewIntent 走到这一步就够，别真去建 WebView）。 */
    private String lastOpenedUrl = "";

    @Before
    public void setUp() throws Exception {
        mainActivity = allocate(MainActivity.class);
        // Set the static instance field
        Field instanceField = MainActivity.class.getDeclaredField("instance");
        instanceField.setAccessible(true);
        instanceField.set(null, mainActivity);

        browserActivity = allocate(BrowserActivity.class);
    }

    @After
    public void tearDown() throws Exception {
        try {
            Field instanceField = MainActivity.class.getDeclaredField("instance");
            instanceField.setAccessible(true);
            instanceField.set(null, null);
        } catch (Exception ignored) {}
    }

    // =====================================================
    // BrowserActivity.pauseWebView / resumeWebView tests
    // =====================================================

    @Test
    public void browserActivity_pauseWebView_callsWebViewPauseOnly() throws Exception {
        android.webkit.WebView mockWebView = mock(android.webkit.WebView.class);
        putOneTabWithView(mockWebView);

        invokeMethod(browserActivity, "pauseWebView");

        verify(mockWebView).onPause();
        // pauseTimers() is intentionally NOT called — it globally freezes JS
        // timers and breaks the frontend's reconnect state management.
        verify(mockWebView, never()).pauseTimers();
    }

    @Test
    public void browserActivity_resumeWebView_callsWebViewResumeOnly() throws Exception {
        android.webkit.WebView mockWebView = mock(android.webkit.WebView.class);
        putOneTabWithView(mockWebView);

        invokeMethod(browserActivity, "resumeWebView");

        verify(mockWebView).onResume();
        // No resumeTimers() since pauseTimers() is no longer called.
        verify(mockWebView, never()).resumeTimers();
    }

    // =====================================================
    // 浏览器页面跟随 Web 主题
    // =====================================================

    /**
     * 主界面把当前主题 id 随 Intent 带给浏览器页面；页面优先用它，而不是
     * 去读偏好——偏好是异步落盘的，刚写进去的新值不保证马上读得到。
     */
    @Test
    public void browserActivity_currentThemeId_prefersTheIntentValue() throws Exception {
        setField(browserActivity, "intentTheme", "github-light");

        assertEquals("github-light", browserActivity.getCurrentThemeId());
    }

    /** 主题广播的 action 必须是同一个常量，否则发送方和接收方对不上。 */
    @Test
    public void browserActivity_themeBroadcastAction_isStable() {
        assertEquals("com.clawbench.app.ACTION_THEME_CHANGED",
                BrowserActivity.ACTION_THEME_CHANGED);
        assertEquals("theme", BrowserActivity.EXTRA_THEME);
    }

    // =====================================================
    // MainActivity.pauseWebView / resumeWebView tests
    // =====================================================

    @Test
    public void mainActivity_pauseWebView_callsWebViewPauseOnly() throws Exception {
        android.webkit.WebView mockWebView = mock(android.webkit.WebView.class);
        setField(mainActivity, "webView", mockWebView);

        invokeMethod(mainActivity, "pauseWebView");

        verify(mockWebView).onPause();
        // pauseTimers() is intentionally NOT called — it globally freezes JS
        // timers and breaks the frontend's reconnect state management.
        verify(mockWebView, never()).pauseTimers();
    }

    @Test
    public void mainActivity_resumeWebView_callsWebViewResumeOnly() throws Exception {
        android.webkit.WebView mockWebView = mock(android.webkit.WebView.class);
        setField(mainActivity, "webView", mockWebView);

        invokeMethod(mainActivity, "resumeWebView");

        verify(mockWebView).onResume();
        // No resumeTimers() since pauseTimers() is no longer called.
        verify(mockWebView, never()).resumeTimers();
    }

    // =====================================================
    // MainActivity.destroyWebView — the single-tab lock depends on it
    // =====================================================

    /**
     * A dropped WebView keeps its document (and the frontend's Web Lock) alive
     * for the life of the process, and this process outlives the Activity
     * because BackgroundService is stopWithTask="false". The next launch then
     * finds the lock held by a page nobody can see and shows the blocking
     * screen — issue #666. Clearing the field alone is NOT enough: only
     * destroy() releases the document, so that is what these tests pin.
     */
    @Test
    public void mainActivity_destroyWebView_detachesAndDestroysTheView() throws Exception {
        android.webkit.WebView mockWebView = mock(android.webkit.WebView.class);
        android.view.ViewGroup mockParent = mock(android.view.ViewGroup.class);
        when(mockWebView.getParent()).thenReturn(mockParent);
        setField(mainActivity, "webView", mockWebView);

        invokeMethod(mainActivity, "destroyWebView");

        verify(mockWebView).loadUrl("about:blank");
        verify(mockParent).removeView(mockWebView);
        verify(mockWebView).destroy();
        assertNull("the field must be cleared so no late JS lands on a dead view",
                getField(mainActivity.getClass(), "webView").get(mainActivity));
    }

    @Test
    public void mainActivity_destroyWebView_isSafeWhenAlreadyDestroyed() throws Exception {
        setField(mainActivity, "webView", null);

        // Must not throw — onDestroy can run after a renderer crash already
        // replaced or dropped the view.
        invokeMethod(mainActivity, "destroyWebView");

        assertNull(getField(mainActivity.getClass(), "webView").get(mainActivity));
    }

    /**
     * The lifecycle hook must actually call it — testing destroyWebView() alone
     * would still pass if onDestroy stopped calling it, which is the exact
     * regression that produced #666.
     */
    @Test
    public void mainActivity_onDestroy_releasesTheWebView() throws Exception {
        android.webkit.WebView mockWebView = mock(android.webkit.WebView.class);
        setField(mainActivity, "webView", mockWebView);

        MainActivity spyActivity = spy(mainActivity);
        // super.onDestroy() walks the fragment/ lifecycle machinery, which an
        // Unsafe-allocated Activity has no real instances of.
        setField(spyActivity, "mFragments", mock(FragmentController.class));
        setField(spyActivity, "mFragmentLifecycleRegistry", mock(androidx.lifecycle.LifecycleRegistry.class));

        invokeMethod(spyActivity, "onDestroy");

        verify(mockWebView).destroy();
    }

    @Test
    public void mainActivity_destroyWebView_keepsGoingWhenTeardownStepsThrow() throws Exception {
        android.webkit.WebView mockWebView = mock(android.webkit.WebView.class);
        android.view.ViewGroup mockParent = mock(android.view.ViewGroup.class);
        when(mockWebView.getParent()).thenReturn(mockParent);
        doThrow(new IllegalStateException("view already detached")).when(mockWebView).loadUrl("about:blank");
        doThrow(new IllegalStateException("wrong thread")).when(mockParent).removeView(mockWebView);
        setField(mainActivity, "webView", mockWebView);

        // Each step is best-effort: a throwing early step must not skip destroy().
        invokeMethod(mainActivity, "destroyWebView");

        verify(mockWebView).destroy();
        assertNull(getField(mainActivity.getClass(), "webView").get(mainActivity));
    }

    // =====================================================
    // 整个 App 还在前台吗：被浏览器页面盖住不算进后台
    // =====================================================

    /**
     * 安卓上浏览器是独立的一页（BrowserActivity）。打开它会让主界面走
     * onPause，前端「进后台就断 WebSocket」那条规则随即把连接断掉——服务端
     * 于是清掉浏览器认领，AI 的 browser_* 命令再没人接（服务端等 8 秒后报
     * 「没有在线的客户端」）。所以主界面被浏览器页盖住时必须仍然报「在前台」。
     */
    @Test
    public void mainActivity_isAppInForeground_trueWhileBrowserPageIsInFront() throws Exception {
        setField(mainActivity, "isForeground", false);
        setStaticField(BrowserActivity.class, "foreground", true);
        try {
            assertTrue(bridgeIsAppInForeground());
        } finally {
            setStaticField(BrowserActivity.class, "foreground", false);
        }
    }

    @Test
    public void mainActivity_isAppInForeground_trueWhenMainActivityItselfIsInFront() throws Exception {
        setField(mainActivity, "isForeground", true);
        setStaticField(BrowserActivity.class, "foreground", false);
        try {
            assertTrue(bridgeIsAppInForeground());
        } finally {
            setField(mainActivity, "isForeground", false);
        }
    }

    /**
     * 刚调 startActivity、浏览器页的 onResume 还没跑那一小段：主界面已经走了
     * onPause，但这一下是被盖住不是进后台——`markLaunching` 打的那个招呼得顶住。
     */
    @Test
    public void mainActivity_isAppInForeground_trueRightAfterLaunchingBrowserPage() throws Exception {
        setField(mainActivity, "isForeground", false);
        setStaticField(BrowserActivity.class, "foreground", false);
        setStaticField(BrowserActivity.class, "launching", true);
        try {
            assertTrue(bridgeIsAppInForeground());
        } finally {
            setStaticField(BrowserActivity.class, "launching", false);
        }
    }

    /** 真退到后台（浏览器页也没在前台）：必须还是 false，原来的断连规则不能丢。 */
    @Test
    public void mainActivity_isAppInForeground_falseInRealBackground() throws Exception {
        setField(mainActivity, "isForeground", false);
        setStaticField(BrowserActivity.class, "foreground", false);
        setStaticField(BrowserActivity.class, "launching", false);

        assertTrue("真进后台时不能让前端以为还在前台", !bridgeIsAppInForeground());
    }

    /** 桥入口（WebAppInterface）那一侧报的就是 isAppInForeground 的答案。 */
    private boolean bridgeIsAppInForeground() throws Exception {
        MainActivity.WebAppInterface bridge = allocate(MainActivity.WebAppInterface.class);
        setField(bridge, "activity", mainActivity);
        return bridge.isAppInForeground();
    }

    // =====================================================
    // MainActivity foreground / resume JS bridge tests
    // =====================================================

    /**
     * The resume hook must be dispatched unconditionally, with no argument.
     *
     * It is deliberately separate from __setAppForeground(true): that reports a
     * foreground STATE and is a no-op in the frontend when it already believes
     * it is in the foreground — which is the normal Android case, because
     * onPause's JS call is dropped while the WebView is frozen. The resume hook
     * is what the frontend's current-session re-sync hangs off.
     */
    @Test
    public void mainActivity_notifyFrontendAppResume_callsResumeHookUnconditionally() throws Exception {
        android.webkit.WebView mockWebView = mock(android.webkit.WebView.class);
        setField(mainActivity, "webView", mockWebView);
        setField(mainActivity, "webViewConnected", true);

        invokeMethod(mainActivity, "notifyFrontendAppResume");

        verify(mockWebView).evaluateJavascript(
                contains("__clawbenchAppResume()"), any());
    }

    @Test
    public void mainActivity_notifyFrontendAppForeground_callsStateHookWithArgument() throws Exception {
        android.webkit.WebView mockWebView = mock(android.webkit.WebView.class);
        setField(mainActivity, "webView", mockWebView);
        setField(mainActivity, "webViewConnected", true);

        invokeMethod(mainActivity, "notifyFrontendAppForeground", boolean.class, true);

        verify(mockWebView).evaluateJavascript(
                contains("__setAppForeground(true)"), any());
    }

    @Test
    public void mainActivity_notifyFrontendAppResume_noopWhenWebViewNotConnected() throws Exception {
        android.webkit.WebView mockWebView = mock(android.webkit.WebView.class);
        setField(mainActivity, "webView", mockWebView);
        setField(mainActivity, "webViewConnected", false);

        invokeMethod(mainActivity, "notifyFrontendAppResume");

        verify(mockWebView, never()).evaluateJavascript(anyString(), any());
    }

    /**
     * onResume() must actually dispatch the resume hook — testing the method
     * body alone would not catch the hook being dropped from the lifecycle.
     *
     * The real onResume() runs its full sequence on a spy: the siblings that
     * would touch the Android framework (resumeWebView, the native-WS stop,
     * intent handling) are stubbed out, while notifyFrontendAppResume is left
     * real so its WebView call is observable.
     */
    @Test
    public void mainActivity_onResume_dispatchesFrontendResumeHook() throws Exception {
        android.webkit.WebView mockWebView = mock(android.webkit.WebView.class);
        setField(mainActivity, "webView", mockWebView);
        setField(mainActivity, "webViewConnected", true);

        MainActivity spyActivity = spy(mainActivity);
        // super.onResume() (FragmentActivity) dereferences mFragments.
        setField(spyActivity, "mFragments", mock(FragmentController.class));
        doNothing().when(spyActivity).resumeWebView();
        // stopNativeEventWs(this) calls context.startService(), which returns a
        // ComponentName — doReturn, not doNothing (that is void-only).
        doReturn(null).when(spyActivity).startService(any());
        doNothing().when(spyActivity).handleResumeIntent();

        invokeMethod(spyActivity, "onResume");

        verify(mockWebView).evaluateJavascript(contains("__clawbenchAppResume()"), any());
    }

    // =====================================================
    // 从浏览器页面回来 = 轻量恢复
    // =====================================================

    /**
     * 从浏览器页面回来那一次，通知前端时要带上 light 标记。
     *
     * 不标的话前端会跑整套重新同步（重建会话、重连文件监视、探测连接），
     * 用户感觉就是「切回主界面卡了一下」——网页只是被另一页盖住、没被系统
     * 冻结，根本没这个必要。
     */
    @Test
    public void mainActivity_resumeFromBrowserPage_passesLightFlag() throws Exception {
        android.webkit.WebView mockWebView = mock(android.webkit.WebView.class);
        setField(mainActivity, "webView", mockWebView);
        setField(mainActivity, "webViewConnected", true);

        invokeMethod(mainActivity, "markResumedFromBrowserPage");
        invokeMethod(mainActivity, "notifyFrontendAppResume");

        verify(mockWebView).evaluateJavascript(contains("light: true"), any());
    }

    /** 普通恢复（从别的 App / 后台回来）不带 light —— 那一次必须整套同步。 */
    @Test
    public void mainActivity_plainResume_doesNotPassLightFlag() throws Exception {
        android.webkit.WebView mockWebView = mock(android.webkit.WebView.class);
        setField(mainActivity, "webView", mockWebView);
        setField(mainActivity, "webViewConnected", true);

        invokeMethod(mainActivity, "notifyFrontendAppResume");

        verify(mockWebView).evaluateJavascript(
                org.mockito.ArgumentMatchers.argThat(js -> js != null && !js.contains("light")),
                any());
    }

    /**
     * 标记只用一次：从浏览器回来一次之后，下一次普通恢复不能被误判成轻量。
     */
    @Test
    public void mainActivity_lightFlagIsConsumedOnce() throws Exception {
        android.webkit.WebView mockWebView = mock(android.webkit.WebView.class);
        setField(mainActivity, "webView", mockWebView);
        setField(mainActivity, "webViewConnected", true);

        invokeMethod(mainActivity, "markResumedFromBrowserPage");
        invokeMethod(mainActivity, "notifyFrontendAppResume");
        invokeMethod(mainActivity, "notifyFrontendAppResume");

        verify(mockWebView, times(1)).evaluateJavascript(contains("light: true"), any());
    }

    // =====================================================
    // BrowserActivity.onNewIntent tests
    // =====================================================

    /**
     * Initialize framework fields that onNewIntent() and waitForTunnelAndLoad()
     * need but are null with Unsafe.allocateInstance():
     * - FragmentController.mFragments, mOnNewIntentListeners (super.onNewIntent)
     * - tunnelWaitingOverlay, tunnelWaitingText (waitForTunnelAndLoad)
     * - tunnelWaitRunning AtomicBoolean (waitForTunnelAndLoad guard)
     */
    private void initFragmentController() throws Exception {
        FragmentController mockController = mock(FragmentController.class);
        setField(browserActivity, "mFragments", mockController);
        // ComponentActivity.mOnNewIntentListeners — needed by super.onNewIntent()
        setField(browserActivity, "mOnNewIntentListeners", new CopyOnWriteArrayList<>());

        // waitForTunnelAndLoad() accesses these views
        View mockOverlay = mock(View.class);
        TextView mockOverlayText = mock(TextView.class);
        setField(browserActivity, "tunnelWaitingOverlay", mockOverlay);
        setField(browserActivity, "tunnelWaitingText", mockOverlayText);

        // AtomicBoolean guard for tunnel-wait thread
        setField(browserActivity, "tunnelWaitRunning", new AtomicBoolean(false));

        // Unsafe 分配出来的对象没有跑字段初始化：tabs 表要是 null，
        // activeTab() 会 NPE。这里补一个空表。
        setField(browserActivity, "tabs", new java.util.LinkedHashMap<>());

        // The Activity is Unsafe-allocated, so context methods don't work.
        // Spy so a call that reaches the context can be intercepted.
        browserActivity = spy(browserActivity);
        // openTab 会真的去建 WebView（Unsafe 分配的对象没有 Context，会炸）：
        // 换成记账的 stub，测试只验「网址对不对」。
        lastOpenedUrl = "";
        doAnswer(inv -> {
            Object arg = inv.getArgument(0);
            lastOpenedUrl = arg == null ? "" : (String) arg;
            return null;
        }).when(browserActivity).openTab(anyString());
    }

    /**
     * 浏览器页面是独立的一页，标签自己管（一个标签一个 WebView）。
     * 下面三条钉的是：主界面再打开一个地址时，这一页会新开一个标签并记下那个
     * 网址——写错了不会报错，只会「点了没反应」。
     */
    @Test
    public void browserActivity_onNewIntent_opensATabWithTheUrl() throws Exception {
        initFragmentController();
        setField(browserActivity, "urlBar", mock(android.widget.EditText.class));

        android.content.Intent intent = mock(android.content.Intent.class);
        when(intent.getIntExtra("port", 0)).thenReturn(8080);
        when(intent.getStringExtra("protocol")).thenReturn("http");
        when(intent.getStringExtra("host")).thenReturn("");
        when(intent.getStringExtra("path")).thenReturn(null);

        invokeMethod(browserActivity, "onNewIntent", android.content.Intent.class, intent);

        // 端口只在这一次的网址里（等隧道时也从网址里取，见 BrowserTunnelGateTest）。
        assertEquals("http://localhost:8080/", lastOpenedUrl());
    }

    @Test
    public void browserActivity_onNewIntent_withHost_setsUrlFields() throws Exception {
        initFragmentController();
        setField(browserActivity, "urlBar", mock(android.widget.EditText.class));

        android.content.Intent intent = mock(android.content.Intent.class);
        when(intent.getIntExtra("port", 0)).thenReturn(9090);
        when(intent.getStringExtra("protocol")).thenReturn("https");
        when(intent.getStringExtra("host")).thenReturn("192.168.1.1");
        when(intent.getStringExtra("path")).thenReturn(null);

        invokeMethod(browserActivity, "onNewIntent", android.content.Intent.class, intent);

        assertEquals("https://localhost:9090/", lastOpenedUrl());
    }

    @Test
    public void browserActivity_onNewIntent_withCustomPath() throws Exception {
        initFragmentController();
        setField(browserActivity, "urlBar", mock(android.widget.EditText.class));

        android.content.Intent intent = mock(android.content.Intent.class);
        when(intent.getIntExtra("port", 0)).thenReturn(8080);
        when(intent.getStringExtra("protocol")).thenReturn("http");
        when(intent.getStringExtra("host")).thenReturn("example.com:80");
        when(intent.getStringExtra("path")).thenReturn("/dashboard");

        invokeMethod(browserActivity, "onNewIntent", android.content.Intent.class, intent);

        assertEquals("http://localhost:8080/dashboard", lastOpenedUrl());
    }

    // =====================================================
    // 标签归属：这一页自己管标签，桥接入口按 id 来要对得上
    // =====================================================

    /**
     * 认不得的 id（前端那套 `tab-1`）不能凭空建出一个新标签：那会让 AI 的
     * browserLoad 落在一个看不见的视图上——模型说「已经打开了」，用户屏幕上
     * 还是旧页面，标签条上还多一个「新标签页」。
     */
    @Test
    public void browserActivity_resolveTab_unknownIdFallsBackToTheActiveTab() throws Exception {
        initFragmentController();
        putOneTabWithView(mock(android.webkit.WebView.class));
        setField(browserActivity, "activeTabId", "t1");

        Object resolved = invokeMethodWithArg(browserActivity, "resolveTab", String.class, "tab-1");

        assertNotNull("认不得的 id 要落到当前标签上", resolved);
        assertEquals("t1", getField(resolved.getClass(), "id").get(resolved));
    }

    /** 认得的 id 就用它（标签条上点标签就是这么找的）。 */
    @Test
    public void browserActivity_resolveTab_knownIdReturnsThatTab() throws Exception {
        initFragmentController();
        putOneTabWithView(mock(android.webkit.WebView.class));
        setField(browserActivity, "activeTabId", "t1");

        Object resolved = invokeMethodWithArg(browserActivity, "resolveTab", String.class, "t1");

        assertEquals("t1", getField(resolved.getClass(), "id").get(resolved));
    }

    /**
     * 前端的 hideAndroidBrowser 不能把这一页的网页藏掉。
     *
     * 那条指令是给「网页盖在主界面页签上」那套用的；现在网页在这一页自己的
     * 布局里，照做的话用户从主界面点回来就是一片空白（面板那边空白标签一直在
     * 报「藏起来」）。
     */
    @Test
    public void browserActivity_hideTabs_doesNotHideThePagesOwnWebViews() throws Exception {
        initFragmentController();
        android.webkit.WebView mockWebView = mock(android.webkit.WebView.class);
        putOneTabWithView(mockWebView);

        invokeMethod(browserActivity, "hideTabs");

        verify(mockWebView, never()).setVisibility(View.GONE);
    }

    // =====================================================
    // AI 的标签命令：面板不挂载时由原生页面自己回答
    // =====================================================

    @Test
    public void browserActivity_tabsJson_listsEveryTab() throws Exception {
        initFragmentController();
        putOneTabWithView(mock(android.webkit.WebView.class));
        setField(browserActivity, "activeTabId", "t1");

        String json = (String) callMethod(browserActivity, "tabsJson");

        assertNotNull(json);
        assertTrue("标签列表里要有 t1：" + json, json.contains("\"id\":\"t1\""));
        assertTrue("当前标签要标成 active：" + json, json.contains("\"active\":true"));
    }

    @Test
    public void browserActivity_switchToTab_switchesTheActiveTab() throws Exception {
        initFragmentController();
        putOneTabWithView(mock(android.webkit.WebView.class));
        setField(browserActivity, "activeTabId", "t1");

        // 未知 id 不动（不凭空造标签）
        invokeMethodWithArg(browserActivity, "switchToTab", String.class, "nope");
        assertEquals("t1", getField(browserActivity.getClass(), "activeTabId").get(browserActivity));
    }

    /**
     * 放一个「有网页视图的标签」进浏览器页面的标签表（不真的建视图——
     * Unsafe 分配出来的 Activity 没有可用的 Context）。
     */
    private void putOneTabWithView(android.webkit.WebView view) throws Exception {
        Field tabsField = getField(browserActivity.getClass(), "tabs");
        tabsField.setAccessible(true);
        java.util.Map<String, Object> tabs =
                (java.util.Map<String, Object>) tabsField.get(browserActivity);
        if (tabs == null) {
            tabs = new java.util.LinkedHashMap<>();
            tabsField.set(browserActivity, tabs);
        }
        Class<?> tabClass = Class.forName("com.clawbench.app.BrowserActivity$Tab");
        Constructor<?> ctor = tabClass.getDeclaredConstructor(String.class);
        ctor.setAccessible(true);
        Object tab = ctor.newInstance("t1");
        Field viewField = tabClass.getDeclaredField("view");
        viewField.setAccessible(true);
        viewField.set(tab, view);
        tabs.put("t1", tab);
    }

    /** 这一页交给 openTab 的网址。 */
    private String lastOpenedUrl() {
        return lastOpenedUrl;
    }

    // =====================================================
    // 网页暂停的时机：只有整个 App 不在前台才暂停
    // =====================================================

    /**
     * 浏览器页被主界面盖住（用户回聊天页看 AI 干活）不算「App 退到后台」：
     * 网页必须继续跑。只有整个 App 都不在前台（按 Home / 切到别的 App / 锁屏）
     * 才暂停——判据是 MainActivity.isForeground。
     */
    @Test
    public void browserActivity_shouldPauseWebOnStop_followsAppForeground() throws Exception {
        setField(mainActivity, "isForeground", false);
        assertTrue("App 不在前台：要暂停",
                (Boolean) callMethod(browserActivity, "shouldPauseWebOnStop"));

        setField(mainActivity, "isForeground", true);
        assertTrue("App 还在前台（被主界面盖住）：不许暂停",
                !(Boolean) callMethod(browserActivity, "shouldPauseWebOnStop"));
    }

    /**
     * 源码守卫：onPause 里不许再暂停网页，暂停挪到 onStop 且带上前台判断。
     *
     * 早先是 onPause 里直接 pauseWebView()——被主界面盖住时网页在系统眼里就是
     * 不可见的：定时器降频、动画帧停摆，截图是 view.draw(canvas) 画的，这种
     * 情况下可能画成空白/画到旧帧。
     */
    @Test
    public void browserActivity_pausesWebOnlyInOnStopAndOnlyInRealBackground() throws Exception {
        java.io.File f = new java.io.File(
                "app/src/main/java/com/clawbench/app/BrowserActivity.java");
        if (!f.exists()) {
            f = new java.io.File("../app/src/main/java/com/clawbench/app/BrowserActivity.java");
        }
        String src;
        try (java.io.FileInputStream in = new java.io.FileInputStream(f)) {
            byte[] buf = new byte[(int) f.length()];
            int n = in.read(buf);
            src = new String(buf, 0, n, java.nio.charset.StandardCharsets.UTF_8);
        }
        int onPause = src.indexOf("protected void onPause()");
        assertTrue("找不到 onPause", onPause >= 0);
        int onResume = src.indexOf("protected void onResume()", onPause);
        assertTrue("找不到 onResume", onResume > onPause);
        String onPauseBody = src.substring(onPause, onResume);
        assertTrue("onPause 里不许再暂停网页（被主界面盖住时网页要继续跑）",
                !onPauseBody.contains("pauseWebView()"));

        int onStop = src.indexOf("protected void onStop()");
        assertTrue("找不到 onStop", onStop >= 0);
        String onStopBody = src.substring(onStop, Math.min(src.length(), onStop + 300));
        assertTrue("onStop 里要按前台判断再暂停",
                onStopBody.contains("if (shouldPauseWebOnStop()) pauseWebView();"));
    }

    // =====================================================
    // MainActivity.instance 只清自己那一个
    // =====================================================

    /**
     * 另一个实例的销毁不能把这个实例的静态引用清掉：清了之后浏览器结果回传
     * （以及服务回调）就悄悄落空——2026-12-21 21:31 那行
     * `dispatchBrowserResult: no main activity to deliver a1` 就是它。
     */
    @Test
    public void mainActivity_clearInstanceIfSelf_onlyClearsItsOwnInstance() throws Exception {
        MainActivity other = allocate(MainActivity.class);
        // setUp 里 instance 就是 mainActivity；别的实例来清，不能清掉。
        MainActivity.clearInstanceIfSelf(other);
        Field f = MainActivity.class.getDeclaredField("instance");
        f.setAccessible(true);
        assertEquals("别的实例不能清掉这个实例的引用", mainActivity, f.get(null));

        MainActivity.clearInstanceIfSelf(mainActivity);
        assertNull("自己来清就清掉", f.get(null));
    }

    // =====================================================
    // 桥入口：isBrowserPageOpen 报的就是「浏览器页还活着吗」
    // =====================================================

    @Test
    public void bridge_isBrowserPageOpen_isFalseWithoutABrowserPage() throws Exception {
        MainActivity.WebAppInterface bridge = allocate(MainActivity.WebAppInterface.class);
        setField(bridge, "activity", mainActivity);
        // setUp 没有建 BrowserActivity 的实例（currentPage 是 null）→ 没开。
        assertTrue("没有浏览器页时要说没开", !bridge.isBrowserPageOpen());
    }

    // --- Helper methods ---

    @SuppressWarnings("unchecked")
    private static <T> T allocate(Class<T> clazz) throws Exception {
        // Try default constructor first (works for most classes with returnDefaultValues=true)
        try {
            Constructor<T> ctor = clazz.getDeclaredConstructor();
            ctor.setAccessible(true);
            return ctor.newInstance();
        } catch (Exception e) {
            // Fallback: Unsafe allocation for classes without no-arg constructors
            var unsafeField = Class.forName("sun.misc.Unsafe").getDeclaredField("theUnsafe");
            unsafeField.setAccessible(true);
            Object unsafe = unsafeField.get(null);
            Method allocate = unsafe.getClass().getDeclaredMethod("allocateInstance", Class.class);
            allocate.setAccessible(true);
            return (T) allocate.invoke(unsafe, clazz);
        }
    }

    private static void setField(Object target, String fieldName, Object value) throws Exception {
        Field field = null;
        Class<?> clazz = target.getClass();
        while (clazz != null) {
            try {
                field = clazz.getDeclaredField(fieldName);
                break;
            } catch (NoSuchFieldException e) {
                clazz = clazz.getSuperclass();
            }
        }
        if (field == null) throw new NoSuchFieldException(fieldName);
        field.setAccessible(true);
        field.set(target, value);
    }

    /** 写静态字段（浏览器页面的 foreground / launching 那两个）。 */
    private static void setStaticField(Class<?> clazz, String fieldName, Object value) throws Exception {
        Field field = getField(clazz, fieldName);
        field.set(null, value);
    }

    private static Object invokeMethodWithArg(Object target, String methodName,
                                               Class<?> paramType, Object arg) throws Exception {
        Method method = findMethod(target.getClass(), methodName, paramType);
        method.setAccessible(true);
        return method.invoke(target, arg);
    }

    private static void invokeMethod(Object target, String methodName) throws Exception {
        Method method = findMethod(target.getClass(), methodName);
        method.setAccessible(true);
        method.invoke(target);
    }

    /** 无参方法且要拿返回值（tabsJson 这类查询）。 */
    private static Object callMethod(Object target, String methodName) throws Exception {
        Method method = findMethod(target.getClass(), methodName);
        method.setAccessible(true);
        return method.invoke(target);
    }

    private static void invokeMethod(Object target, String methodName, Class<?> paramType, Object arg) throws Exception {
        Method method = findMethod(target.getClass(), methodName, paramType);
        method.setAccessible(true);
        method.invoke(target, arg);
    }

    private static Field getField(Class<?> clazz, String fieldName) throws Exception {
        Field field = null;
        Class<?> c = clazz;
        while (c != null) {
            try {
                field = c.getDeclaredField(fieldName);
                break;
            } catch (NoSuchFieldException e) {
                c = c.getSuperclass();
            }
        }
        if (field == null) throw new NoSuchFieldException(fieldName);
        field.setAccessible(true);
        return field;
    }

    private static Method findMethod(Class<?> clazz, String methodName, Class<?>... paramTypes) throws Exception {
        Class<?> c = clazz;
        while (c != null) {
            try {
                return c.getDeclaredMethod(methodName, paramTypes);
            } catch (NoSuchMethodException e) {
                c = c.getSuperclass();
            }
        }
        throw new NoSuchMethodException(methodName);
    }
}
