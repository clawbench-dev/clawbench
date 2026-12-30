package com.clawbench.app;

import android.content.Context;
import android.content.SharedPreferences;
import android.view.View;
import android.webkit.WebView;
import android.widget.TextView;

import org.junit.After;
import org.junit.Before;
import org.junit.Test;
import org.junit.runner.RunWith;
import org.robolectric.Robolectric;
import org.robolectric.RobolectricTestRunner;
import org.robolectric.RuntimeEnvironment;
import org.robolectric.annotation.Config;

import java.io.File;
import java.io.FileInputStream;
import java.lang.reflect.Constructor;
import java.lang.reflect.Field;
import java.lang.reflect.Method;
import java.nio.charset.StandardCharsets;
import java.util.Collections;
import java.util.HashSet;
import java.util.LinkedHashMap;
import java.util.Map;
import java.util.Set;
import java.util.concurrent.atomic.AtomicBoolean;

import static org.junit.Assert.assertEquals;
import static org.junit.Assert.assertFalse;
import static org.junit.Assert.assertNotNull;
import static org.junit.Assert.assertTrue;
import static org.mockito.ArgumentMatchers.anyInt;
import static org.mockito.ArgumentMatchers.anyString;
import static org.mockito.Mockito.doReturn;
import static org.mockito.Mockito.mock;
import static org.mockito.Mockito.never;
import static org.mockito.Mockito.spy;
import static org.mockito.Mockito.verify;

/**
 * 「等隧道」的判据只该是「本机地址 + 这个端口有映射」。
 *
 * 自动建端口映射早删了（映射只由用户手动创建），但 BrowserActivity 里等隧道
 * 那段仍按「地址是不是 localhost」来判：没建映射的本机端口也会盖一层「正在
 * 等待隧道连接…」，轮询 30 秒再报「隧道连接失败，请检查网络」——普通的连不上
 * 被说成隧道问题，还白白拖住用户半分钟。
 *
 * 这里钉三件事：
 *  1. 端口只从这一次要打开的网址里取（不带端口的 localhost 不沿用上一个端口）；
 *  2. 有映射才等隧道，没映射直接按普通地址加载；
 *  3. 映射的真假按真实映射表算（服务在跑看实时表，没跑看落盘清单）。
 */
@RunWith(RobolectricTestRunner.class)
@Config(sdk = 28)
public class BrowserTunnelGateTest {

    private static final String PREFS = "clawbench_prefs";
    private static final String KEY_FORWARDED_PORTS = "forwarded_ports";

    /** 一个绝不会有人监听的端口：等隧道那条线程在测试里只该被立刻打断。 */
    private static final int UNUSED_PORT = 45917;

    private Context appContext;
    private BrowserActivity activity;
    private View overlay;
    private WebView view;

    @Before
    public void setUp() throws Exception {
        appContext = RuntimeEnvironment.getApplication();
        appContext.getSharedPreferences(PREFS, Context.MODE_PRIVATE)
                .edit().clear().commit();

        // 服务没在跑 → hasForwardedPort 走落盘清单。
        setStaticField(BackgroundService.class, "instance", null);

        activity = spy(allocate(BrowserActivity.class));
        doReturn(appContext.getSharedPreferences(PREFS, Context.MODE_PRIVATE))
                .when(activity).getSharedPreferences(anyString(), anyInt());

        overlay = mock(View.class);
        setField(activity, "tunnelWaitingOverlay", overlay);
        setField(activity, "tunnelWaitingText", mock(TextView.class));
        setField(activity, "tunnelWaitRunning", new AtomicBoolean(false));
        setField(activity, "tunnelWaitThread", null);
        setField(activity, "tabs", new LinkedHashMap<>());
        setField(activity, "activeTabId", "");
        setField(activity, "pendingUrl", null);

        view = mock(WebView.class);
    }

    @After
    public void tearDown() throws Exception {
        Thread waiting = (Thread) getFieldValue(activity, "tunnelWaitThread");
        if (waiting != null) {
            waiting.interrupt();
            waiting.join(2000);
        }
        setStaticField(BackgroundService.class, "instance", null);
        appContext.getSharedPreferences(PREFS, Context.MODE_PRIVATE)
                .edit().clear().commit();
    }

    // ── 端口只从这一次要打开的网址里取 ───────────────────────────────────

    @Test
    public void loopbackPort_comesFromThisUrlOnly() {
        assertEquals(3000, BrowserActivity.loopbackPortOf("http://localhost:3000/x"));
        assertEquals(8080, BrowserActivity.loopbackPortOf("http://127.0.0.1:8080"));
        assertEquals("没写端口的 localhost 就是没有端口，不沿用任何上一个端口",
                0, BrowserActivity.loopbackPortOf("http://localhost/"));
        assertEquals("不是本机地址就没有要等的隧道",
                0, BrowserActivity.loopbackPortOf("https://example.com:3000/"));
        assertEquals(0, BrowserActivity.loopbackPortOf(""));
        assertEquals(0, BrowserActivity.loopbackPortOf(null));
    }

    // ── 有映射才等，没映射直接加载 ─────────────────────────────────────────

    @Test
    public void aLocalhostPortWithoutAMappingLoadsDirectly() throws Exception {
        Object tab = tabWithView("t1", view);

        open(tab, "http://localhost:3000/");

        verify(view).loadUrl("http://localhost:3000/");
        verify(overlay, never()).setVisibility(View.VISIBLE);
        assertFalse("没映射就不该起等隧道那条线程",
                ((AtomicBoolean) getFieldValue(activity, "tunnelWaitRunning")).get());
    }

    @Test
    public void aMappedLocalhostPortWaitsForTheTunnel() throws Exception {
        seedMappings(UNUSED_PORT + ":" + UNUSED_PORT);
        Object tab = tabWithView("t1", view);

        open(tab, "http://localhost:" + UNUSED_PORT + "/");

        verify(overlay).setVisibility(View.VISIBLE);
        verify(view, never()).loadUrl(anyString());
        assertTrue("映射已建、隧道还没起来时才该等",
                ((AtomicBoolean) getFieldValue(activity, "tunnelWaitRunning")).get());
        assertNotNull("要起一条等隧道的线程", getFieldValue(activity, "tunnelWaitThread"));
    }

    @Test
    public void aLocalhostUrlWithoutPortNeverBorrowsAnotherMappingsPort() throws Exception {
        // 「正在等待隧道」曾经按一个共享字段里的端口去探测：输入不带端口的
        // http://localhost/ 时会沿用上一个本机地址的端口，等一个跟当前地址毫无
        // 关系的端口。端口只从当前网址取，这里端口是 0 → 直接加载。
        seedMappings(UNUSED_PORT + ":" + UNUSED_PORT);
        Object tab = tabWithView("t1", view);

        open(tab, "http://localhost/");

        verify(view).loadUrl("http://localhost/");
        verify(overlay, never()).setVisibility(View.VISIBLE);
    }

    @Test
    public void aRemoteHostOnAMappedPortDoesNotWait() throws Exception {
        seedMappings(UNUSED_PORT + ":" + UNUSED_PORT);
        Object tab = tabWithView("t1", view);

        open(tab, "https://example.com:" + UNUSED_PORT + "/");

        verify(view).loadUrl("https://example.com:" + UNUSED_PORT + "/");
        verify(overlay, never()).setVisibility(View.VISIBLE);
    }

    // ── 映射的真假按真实映射表算 ───────────────────────────────────────────

    @Test
    public void hasForwardedPort_readsPersistedMappingsWhenTheServiceIsNotRunning() {
        seedMappings("3000:3000", "8080:18080:host");

        assertTrue(BackgroundService.hasForwardedPort(appContext, 3000));
        assertTrue(BackgroundService.hasForwardedPort(appContext, 8080));
        assertFalse(BackgroundService.hasForwardedPort(appContext, 5000));
        assertFalse(BackgroundService.hasForwardedPort(appContext, 0));
    }

    @Test
    public void hasForwardedPort_usesTheLiveServiceMapWhenItIsRunning() throws Exception {
        seedMappings("3000:3000");
        BackgroundService svc = Robolectric.buildService(BackgroundService.class).get();
        forwardedPortsOf(svc).put(UNUSED_PORT, newPortInfo(UNUSED_PORT, ""));
        setStaticField(BackgroundService.class, "instance", svc);

        assertTrue(BackgroundService.hasForwardedPort(appContext, UNUSED_PORT));
        assertFalse("服务在跑就以它手里的实时表为准，不再看落盘清单",
                BackgroundService.hasForwardedPort(appContext, 3000));
    }

    // ── 三条入口走同一个判据（接线守卫） ───────────────────────────────────

    @Test
    public void everyNavigationPathSharesTheSameGate() throws Exception {
        String src = readSource();
        assertTrue("端口只从当前网址取", src.contains("static int loopbackPortOf("));
        assertTrue("判据要有「这个端口有映射」这一半",
                src.contains("BackgroundService.hasForwardedPort("));
        assertFalse("共享的端口字段会把上一个本机地址的端口带给下一个地址",
                src.contains("private int localPort"));
        assertFalse("不能再有无条件等隧道的那条重载",
                src.contains("waitForTunnelAndLoad(tab, url)"));
        assertEquals("地址栏回车、恢复标签、新标签打开三条入口都过同一道门（横幅确认后直接 waitForTunnelAndLoad，不再回头弹横幅）",
                3, countOccurrences(src, "loadOrWaitForTunnel(tab, "));
    }

    // --- 辅助 ---

    private void seedMappings(String... entries) {
        Set<String> ports = new HashSet<>();
        Collections.addAll(ports, entries);
        appContext.getSharedPreferences(PREFS, Context.MODE_PRIVATE)
                .edit().putStringSet(KEY_FORWARDED_PORTS, ports).commit();
    }

    /** 建一个「有网页视图」的标签对象并放进标签表。 */
    private Object tabWithView(String id, WebView webView) throws Exception {
        Class<?> tabClass = Class.forName("com.clawbench.app.BrowserActivity$Tab");
        Constructor<?> ctor = tabClass.getDeclaredConstructor(String.class);
        ctor.setAccessible(true);
        Object tab = ctor.newInstance(id);
        Field viewField = tabClass.getDeclaredField("view");
        viewField.setAccessible(true);
        viewField.set(tab, webView);
        tabsOfActivity().put(id, tab);
        return tab;
    }

    @SuppressWarnings("unchecked")
    private Map<String, Object> tabsOfActivity() throws Exception {
        Field f = getField(BrowserActivity.class, "tabs");
        return (Map<String, Object>) f.get(activity);
    }

    private void open(Object tab, String url) throws Exception {
        Method m = BrowserActivity.class.getDeclaredMethod(
                "loadOrWaitForTunnel", tab.getClass(), String.class);
        m.setAccessible(true);
        m.invoke(activity, tab, url);
    }

    private static String readSource() throws Exception {
        File f = new File("app/src/main/java/com/clawbench/app/BrowserActivity.java");
        if (!f.exists()) f = new File("../" + f.getPath());
        try (FileInputStream in = new FileInputStream(f)) {
            byte[] buf = new byte[(int) f.length()];
            int n = in.read(buf);
            return new String(buf, 0, n, StandardCharsets.UTF_8);
        }
    }

    private static int countOccurrences(String haystack, String needle) {
        int count = 0;
        int from = 0;
        while ((from = haystack.indexOf(needle, from)) >= 0) {
            count++;
            from += needle.length();
        }
        return count;
    }

    @SuppressWarnings("unchecked")
    private static Map<Integer, Object> forwardedPortsOf(BackgroundService svc) throws Exception {
        Field f = BackgroundService.class.getDeclaredField("forwardedPorts");
        f.setAccessible(true);
        return (Map<Integer, Object>) f.get(svc);
    }

    private static Object newPortInfo(int targetPort, String host) throws Exception {
        Class<?> portInfoClass = Class.forName("com.clawbench.app.BackgroundService$PortInfo");
        Constructor<?> ctor = portInfoClass.getDeclaredConstructor(int.class, String.class);
        ctor.setAccessible(true);
        return ctor.newInstance(targetPort, host);
    }

    @SuppressWarnings("unchecked")
    private static <T> T allocate(Class<T> clazz) throws Exception {
        try {
            Constructor<T> ctor = clazz.getDeclaredConstructor();
            ctor.setAccessible(true);
            return ctor.newInstance();
        } catch (Exception e) {
            Field unsafeField = Class.forName("sun.misc.Unsafe").getDeclaredField("theUnsafe");
            unsafeField.setAccessible(true);
            Object unsafe = unsafeField.get(null);
            Method allocate = unsafe.getClass().getDeclaredMethod("allocateInstance", Class.class);
            allocate.setAccessible(true);
            return (T) allocate.invoke(unsafe, clazz);
        }
    }

    private static Field getField(Class<?> clazz, String fieldName) throws Exception {
        Class<?> c = clazz;
        while (c != null) {
            try {
                Field f = c.getDeclaredField(fieldName);
                f.setAccessible(true);
                return f;
            } catch (NoSuchFieldException e) {
                c = c.getSuperclass();
            }
        }
        throw new NoSuchFieldException(fieldName);
    }

    private static void setField(Object target, String fieldName, Object value) throws Exception {
        getField(target.getClass(), fieldName).set(target, value);
    }

    private static Object getFieldValue(Object target, String fieldName) throws Exception {
        return getField(target.getClass(), fieldName).get(target);
    }

    private static void setStaticField(Class<?> clazz, String fieldName, Object value) throws Exception {
        getField(clazz, fieldName).set(null, value);
    }
}
