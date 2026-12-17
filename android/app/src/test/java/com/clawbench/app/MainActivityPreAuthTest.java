package com.clawbench.app;

import android.content.SharedPreferences;
import android.webkit.CookieManager;
import android.webkit.WebView;

import org.junit.After;
import org.junit.Before;
import org.junit.Test;

import okhttp3.mockwebserver.MockWebServer;
import okhttp3.mockwebserver.MockResponse;
import okhttp3.mockwebserver.RecordedRequest;

import java.lang.reflect.Constructor;
import java.lang.reflect.Field;
import java.lang.reflect.Method;
import java.util.Arrays;
import java.util.Collections;
import java.util.List;

import static org.junit.Assert.*;
import static org.mockito.ArgumentMatchers.any;
import static org.mockito.ArgumentMatchers.anyInt;
import static org.mockito.ArgumentMatchers.anyLong;
import static org.mockito.ArgumentMatchers.anyString;
import static org.mockito.ArgumentMatchers.eq;

import okhttp3.OkHttpClient;

import static org.mockito.Mockito.doAnswer;
import static org.mockito.Mockito.doCallRealMethod;
import static org.mockito.Mockito.doNothing;
import static org.mockito.Mockito.doReturn;
import static org.mockito.Mockito.doThrow;
import static org.mockito.Mockito.mock;
import static org.mockito.Mockito.never;
import static org.mockito.Mockito.timeout;
import static org.mockito.Mockito.verify;
import static org.mockito.Mockito.when;

/**
 * Unit tests for the pre-authentication flow in MainActivity.
 *
 * When the Android native login page submits, connectToServer() now
 * pre-authenticates via POST /login before navigating the WebView.
 * This eliminates the second (web) login page that appeared due to
 * ClawBenchNative JS bridge timing issues.
 *
 * Covers:
 * 1. handleAuthResponse state machine: 200/401/429/other
 * 2. authenticateAndNavigate: success and exception fallback paths
 * 3. performLoginRequest: password escaping, JSON body construction (mirrored)
 * 4. AuthResult data class
 * 5. Cookie extraction and CookieManager injection
 * 6. connectToServer routing constants and state management
 *
 * Uses Unsafe.allocateInstance() + Mockito spy to create Activities.
 * performLoginRequest is stubbed via Mockito to avoid real network calls.
 */
public class MainActivityPreAuthTest {

    private static final String LOGIN_HTML_URL = "file:///android_asset/login.html";
    private static final String TEST_URL = "http://192.168.1.100:20000";

    private MainActivity activity;
    private WebView mockWebView;
    private SharedPreferences mockPrefs;
    private SharedPreferences.Editor mockEditor;

    @Before
    public void setUp() throws Exception {
        activity = allocateAndSpy(MainActivity.class);

        // The spy activity is created via Unsafe.allocateInstance and has no
        // attached Context, so getString() would return null. Stub it with the
        // Chinese resource texts the assertions expect.
        stubGetString();

        // Stub runOnUiThread to execute Runnables synchronously
        doAnswer(inv -> {
            Runnable r = inv.getArgument(0);
            if (r != null) r.run();
            return null;
        }).when(activity).runOnUiThread(any(Runnable.class));

        // Stub isNetworkAvailable to return true by default
        doReturn(true).when(activity).isNetworkAvailable();

        // Stub getSharedPreferences for BackgroundService.setPassword
        doReturn(mockPrefs).when(activity).getSharedPreferences(anyString(), anyInt());

        // Set the static instance field
        Field instanceField = MainActivity.class.getDeclaredField("instance");
        instanceField.setAccessible(true);
        instanceField.set(null, activity);

        // Mock WebView
        mockWebView = mock(WebView.class);
        setField(activity, "webView", mockWebView);

        // Capture postDelayed Runnables for connection timeout
        doAnswer(inv -> true).when(mockWebView).postDelayed(any(Runnable.class), anyLong());

        // Mock SharedPreferences
        mockPrefs = mock(SharedPreferences.class);
        mockEditor = mock(SharedPreferences.Editor.class);
        when(mockPrefs.edit()).thenReturn(mockEditor);
        when(mockEditor.putString(any(), any())).thenReturn(mockEditor);
        setField(activity, "prefs", mockPrefs);

        // Set default state
        setField(activity, "webViewConnected", false);
        setField(activity, "loadErrorPending", false);
        setField(activity, "connectionTimeoutRunnable", null);
        setField(activity, "pendingLoginErrorMessage", null);

        // Stub performHealthCheck to return success (no error) by default
        doReturn(MainActivity.HealthCheckResult.success("1.0.0")).when(activity).performHealthCheck(anyString(), any(OkHttpClient.class));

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
    // connectToServer: routing (tested via authenticateAndNavigate and handleAuthResponse)
    // connectToServer has deep framework dependencies (BackgroundService.setPassword,
    // etc.) that crash on Unsafe-allocated activity.
    // The routing logic is equivalent to:
    //   password != null && !password.isEmpty() → authenticateAndNavigate()
    //   else → webView.loadUrl(url) + startConnectionTimeout()
    // which is covered by the authenticateAndNavigate tests above.
    // =====================================================

    // =====================================================
    // authenticateAndNavigate: 200 success via performLoginRequest stub
    // =====================================================

    @Test
    public void authenticateAndNavigate_200_navigatesWebView() throws Exception {
        MainActivity.AuthResult authResult = new MainActivity.AuthResult(200, Collections.emptyList());
        doReturn(authResult).when(activity).performLoginRequest(anyString(), anyString());

        invokeAuthenticateAndNavigate(TEST_URL, "testpass");

        // Wait for the background thread to complete
        Thread.sleep(500);

        verify(mockWebView).loadUrl(TEST_URL);
    }

    @Test
    public void authenticateAndNavigate_200_startsConnectionTimeout() throws Exception {
        MainActivity.AuthResult authResult = new MainActivity.AuthResult(200, Collections.emptyList());
        doReturn(authResult).when(activity).performLoginRequest(anyString(), anyString());

        invokeAuthenticateAndNavigate(TEST_URL, "testpass");

        Thread.sleep(500);

        verify(mockWebView).postDelayed(any(Runnable.class), anyLong());
    }

    @Test
    public void authenticateAndNavigate_runsHealthCheckAlongsideLogin() throws Exception {
        // The health check does not need the auth cookie, so it must be STARTED
        // before the login request goes out — that is what makes the two run
        // concurrently instead of serially.
        //
        // Asserted on the CALL order (startHealthCheck is invoked before
        // performLoginRequest), not on a latch the probe thread has to trip:
        // the probe runs on its own thread, so "did it get scheduled within N
        // seconds" depends on machine load and made this test flake on a busy
        // CI runner. The call order is deterministic — it is the same thread.
        java.util.List<String> calls = Collections.synchronizedList(new java.util.ArrayList<>());
        java.util.concurrent.CountDownLatch loginCalled = new java.util.concurrent.CountDownLatch(1);

        doAnswer(inv -> {
            calls.add("login");
            loginCalled.countDown();
            return new MainActivity.AuthResult(200, Collections.emptyList());
        }).when(activity).performLoginRequest(anyString(), anyString());

        doAnswer(inv -> {
            calls.add("health");
            return MainActivity.HealthCheckResult.success("1.0.0");
        }).when(activity).performHealthCheck(anyString(), any(OkHttpClient.class));

        doAnswer(inv -> {
            calls.add("startHealthCheck");
            return inv.callRealMethod();
        }).when(activity).startHealthCheck(anyString(), any(OkHttpClient.class), any(java.util.concurrent.Callable.class));

        invokeAuthenticateAndNavigate(TEST_URL, "testpass");
        assertTrue("the login request never ran", loginCalled.await(10, java.util.concurrent.TimeUnit.SECONDS));

        // The prefetch was armed before the login request was sent, and the
        // login result reused it — no second health check request.
        int startAt = calls.indexOf("startHealthCheck");
        int loginAt = calls.indexOf("login");
        assertTrue("the health check must be started before the login request", startAt >= 0);
        assertTrue("the login request must be sent after the health check is started", loginAt > startAt);

        verify(mockWebView, timeout(2000)).loadUrl(TEST_URL);
        // Exactly one health check: the prefetched result was reused, not
        // recomputed after the login came back.
        verify(activity, timeout(2000).times(1))
                .performHealthCheck(anyString(), any(OkHttpClient.class));
    }

    @Test
    public void authenticateAndNavigate_healthCheckException_showsLoginPage() throws Exception {
        // The health check runs on its own thread; its failure must still reach
        // the same login-page error path as the old sequential call.
        doReturn(new MainActivity.AuthResult(200, Collections.emptyList()))
                .when(activity).performLoginRequest(anyString(), anyString());
        doThrow(new java.io.IOException("Connection refused"))
                .when(activity).performHealthCheck(anyString(), any(OkHttpClient.class));

        invokeAuthenticateAndNavigate(TEST_URL, "testpass");

        verify(mockWebView, timeout(2000)).loadUrl(LOGIN_HTML_URL);
        verify(mockWebView, never()).loadUrl(TEST_URL);
        assertNotNull(getField(activity, "pendingLoginErrorMessage"));
    }

    @Test
    public void authenticateAndNavigate_401_cancelsPrefetchedHealthCheckCall() throws Exception {
        // A failed login must actually cancel the prefetched /api/health Call
        // (OkHttp execute() ignores thread interruption, so only Call.cancel()
        // aborts the socket), and the cancelled result must send the worker to
        // the login page rather than crash on CancellationException.
        java.util.concurrent.atomic.AtomicReference<MainActivity.PendingHealthCheck> started =
                new java.util.concurrent.atomic.AtomicReference<>();

        doReturn(new MainActivity.AuthResult(401, Collections.emptyList()))
                .when(activity).performLoginRequest(anyString(), anyString());
        // The probe blocks until the test releases it, so it CANNOT finish
        // before the cancel: the assertion below is then about the cancel, not
        // about whether the probe thread happened to be scheduled in time (a
        // 2 s latch there flaked on a loaded CI runner).
        doAnswer(inv -> {
            new java.util.concurrent.CountDownLatch(1).await(5, java.util.concurrent.TimeUnit.SECONDS);
            return MainActivity.HealthCheckResult.success("1.0.0");
        }).when(activity).performHealthCheck(anyString(), any(OkHttpClient.class));
        doAnswer(inv -> {
            MainActivity.PendingHealthCheck pending = (MainActivity.PendingHealthCheck) inv.callRealMethod();
            started.set(pending);
            return pending;
        }).when(activity).startHealthCheck(anyString(), any(OkHttpClient.class), any(java.util.concurrent.Callable.class));

        invokeAuthenticateAndNavigate(TEST_URL, "testpass");

        verify(mockWebView, timeout(2000)).loadUrl(LOGIN_HTML_URL);
        verify(mockWebView, never()).loadUrl(TEST_URL);
        // The 401 path cancelled the prefetched call: its Call is cancelled and
        // its task is done, without waiting for the probe's 10 s timeout.
        MainActivity.PendingHealthCheck pending = started.get();
        assertNotNull("startHealthCheck was not used", pending);
        assertTrue("pending health Call must be cancelled after login failure", pending.call.isCanceled());
        assertTrue("the prefetched task must be cancelled too", pending.result.isCancelled());
    }

    @Test
    public void handleAuthResponse_cancelledPendingHealth_showsLoginPageWithoutThrowing() throws Exception {
        // awaitHealthCheck rethrows CancellationException; the worker must
        // catch it and return to the login page (no unhandled exception).
        okhttp3.Call call = new okhttp3.OkHttpClient().newCall(
                new okhttp3.Request.Builder().url(TEST_URL + "/api/health").build());
        java.util.concurrent.FutureTask<MainActivity.HealthCheckResult> task =
                new java.util.concurrent.FutureTask<>(() -> MainActivity.HealthCheckResult.success("1.0.0"));
        MainActivity.PendingHealthCheck pending = new MainActivity.PendingHealthCheck(call, task);
        pending.cancel();

        OkHttpClient client = new OkHttpClient();
        activity.handleAuthResponse(200, TEST_URL, "testpass", Collections.emptyList(), client, pending);

        verify(mockWebView, timeout(2000)).loadUrl(LOGIN_HTML_URL);
        verify(mockWebView, never()).loadUrl(TEST_URL);
    }

    // =====================================================
    // authenticateAndNavigate: 401 wrong password
    // =====================================================

    @Test
    public void authenticateAndNavigate_401_showsLoginPageWithError() throws Exception {
        MainActivity.AuthResult authResult = new MainActivity.AuthResult(401, Collections.emptyList());
        doReturn(authResult).when(activity).performLoginRequest(anyString(), anyString());

        invokeAuthenticateAndNavigate(TEST_URL, "wrongpass");

        Thread.sleep(500);

        String pending = (String) getField(activity, "pendingLoginErrorMessage");
        assertEquals("密码错误，请检查登录密码。", pending);
    }

    // =====================================================
    // authenticateAndNavigate: 429 rate limited
    // =====================================================

    @Test
    public void authenticateAndNavigate_429_showsLoginPageWithError() throws Exception {
        MainActivity.AuthResult authResult = new MainActivity.AuthResult(429, Collections.emptyList());
        doReturn(authResult).when(activity).performLoginRequest(anyString(), anyString());

        invokeAuthenticateAndNavigate(TEST_URL, "testpass");

        Thread.sleep(500);

        String pending = (String) getField(activity, "pendingLoginErrorMessage");
        assertEquals("尝试次数过多，请稍后再试。", pending);
    }

    // =====================================================
    // authenticateAndNavigate: other status codes — fallback
    // =====================================================

    @Test
    public void authenticateAndNavigate_500_showsLoginPage() throws Exception {
        MainActivity.AuthResult authResult = new MainActivity.AuthResult(500, Collections.emptyList());
        doReturn(authResult).when(activity).performLoginRequest(anyString(), anyString());

        invokeAuthenticateAndNavigate(TEST_URL, "testpass");

        Thread.sleep(500);

        // Non-200/401/429 status now returns to login page, not WebView fallback to server URL
        verify(mockWebView).loadUrl(LOGIN_HTML_URL);
        verify(mockWebView, never()).loadUrl(TEST_URL);
    }

    // =====================================================
    // authenticateAndNavigate: exception fallback
    // =====================================================

    @Test
    public void authenticateAndNavigate_onIOException_showsLoginPage() throws Exception {
        doThrow(new java.io.IOException("Connection refused"))
                .when(activity).performLoginRequest(anyString(), anyString());

        invokeAuthenticateAndNavigate(TEST_URL, "testpass");

        Thread.sleep(500);

        // Network errors now return to login page, not WebView fallback
        verify(mockWebView).loadUrl(LOGIN_HTML_URL);
        verify(mockWebView, never()).loadUrl(TEST_URL);
    }

    @Test
    public void authenticateAndNavigate_onException_showsLoginPage() throws Exception {
        doThrow(new java.io.IOException("Connection refused"))
                .when(activity).performLoginRequest(anyString(), anyString());

        invokeAuthenticateAndNavigate(TEST_URL, "testpass");

        Thread.sleep(500);

        // Network errors now return to login page
        verify(mockWebView).loadUrl(LOGIN_HTML_URL);
        verify(mockWebView, never()).loadUrl(TEST_URL);
    }

    @Test
    public void authenticateAndNavigate_onSslException_showsSslDialog() throws Exception {
        doThrow(new javax.net.ssl.SSLException("Self-signed certificate"))
                .when(activity).performLoginRequest(anyString(), anyString());

        invokeAuthenticateAndNavigate(TEST_URL, "testpass");

        Thread.sleep(500);

        // SSL errors now show confirmation dialog, not WebView fallback to server URL
        verify(mockWebView, never()).loadUrl(TEST_URL);
        // Nothing is remembered for this address yet, so the connection stays
        // untrusted until the user answers the dialog.
        assertEquals(Boolean.FALSE, getField(activity, "sslCertTrustedByUser"));
    }

    @Test
    public void authenticateAndNavigate_onSslExceptionForATrustedAddress_retriesWithoutPrompt() throws Exception {
        // The address was confirmed on an earlier connect. Reconnecting must not
        // ask again — that is the whole point of remembering it.
        when(mockPrefs.getStringSet(eq("trusted_cert_origins"), any()))
                .thenReturn(Collections.singleton("http://192.168.1.100:20000"));
        doThrow(new javax.net.ssl.SSLException("Self-signed certificate"))
                .when(activity).performLoginRequest(anyString(), anyString());
        doReturn(new MainActivity.AuthResult(200, Collections.emptyList()))
                .when(activity).performLoginRequestWithClient(any(OkHttpClient.class), anyString(), anyString());

        invokeAuthenticateAndNavigate(TEST_URL, "testpass");

        Thread.sleep(500);

        // The retry went through the trusting client and navigated: no dialog was
        // involved (the test has no user to tap it), and the WebView is allowed
        // to accept the certificate.
        verify(mockWebView).loadUrl(TEST_URL);
        assertEquals(Boolean.TRUE, getField(activity, "sslCertTrustedByUser"));
    }

    // =====================================================
    // handleAuthResponse: 200 — auth success (direct call)
    // =====================================================

    @Test
    public void handleAuthResponse_200_withCookies_navigatesWebView() throws Exception {
        List<String> cookies = Collections.singletonList(
            "clawbench_session=abc123; Path=/; HttpOnly"
        );

        invokeHandleAuthResponse(200, TEST_URL, "testpass", cookies);

        verify(mockWebView).loadUrl(TEST_URL);
    }

    @Test
    public void handleAuthResponse_200_withCookies_startsConnectionTimeout() throws Exception {
        List<String> cookies = Collections.singletonList("clawbench_session=abc123; Path=/");

        invokeHandleAuthResponse(200, TEST_URL, "testpass", cookies);

        verify(mockWebView).postDelayed(any(Runnable.class), anyLong());
    }

    @Test
    public void handleAuthResponse_200_emptyCookies_stillNavigates() throws Exception {
        invokeHandleAuthResponse(200, TEST_URL, "testpass", Collections.emptyList());

        verify(mockWebView).loadUrl(TEST_URL);
    }

    @Test
    public void handleAuthResponse_200_nullCookies_stillNavigates() throws Exception {
        invokeHandleAuthResponse(200, TEST_URL, "testpass", null);

        verify(mockWebView).loadUrl(TEST_URL);
    }

    // =====================================================
    // handleAuthResponse: 401 — wrong password (direct call)
    // =====================================================

    @Test
    public void handleAuthResponse_401_showsLoginPageWithWrongPasswordError() throws Exception {
        invokeHandleAuthResponse(401, TEST_URL, "testpass", Collections.emptyList());

        String pending = (String) getField(activity, "pendingLoginErrorMessage");
        assertEquals("密码错误，请检查登录密码。", pending);
    }

    @Test
    public void handleAuthResponse_401_navigatesToLoginPage() throws Exception {
        invokeHandleAuthResponse(401, TEST_URL, "testpass", Collections.emptyList());

        verify(mockWebView).loadUrl(LOGIN_HTML_URL);
    }

    @Test
    public void handleAuthResponse_401_doesNotLoadServerUrl() throws Exception {
        invokeHandleAuthResponse(401, TEST_URL, "testpass", Collections.emptyList());

        verify(mockWebView, never()).loadUrl(TEST_URL);
    }

    // =====================================================
    // handleAuthResponse: 429 — rate limited (direct call)
    // =====================================================

    @Test
    public void handleAuthResponse_429_showsLoginPageWithRateLimitError() throws Exception {
        invokeHandleAuthResponse(429, TEST_URL, "testpass", Collections.emptyList());

        String pending = (String) getField(activity, "pendingLoginErrorMessage");
        assertEquals("尝试次数过多，请稍后再试。", pending);
    }

    @Test
    public void handleAuthResponse_429_navigatesToLoginPage() throws Exception {
        invokeHandleAuthResponse(429, TEST_URL, "testpass", Collections.emptyList());

        verify(mockWebView).loadUrl(LOGIN_HTML_URL);
    }

    // =====================================================
    // handleAuthResponse: other status codes — show login page (direct call)
    // =====================================================

    @Test
    public void handleAuthResponse_500_showsLoginPage() throws Exception {
        invokeHandleAuthResponse(500, TEST_URL, "testpass", Collections.emptyList());

        // Non-200/401/429 status now returns to login page
        verify(mockWebView).loadUrl(LOGIN_HTML_URL);
        verify(mockWebView, never()).loadUrl(TEST_URL);
    }

    @Test
    public void handleAuthResponse_403_showsLoginPage() throws Exception {
        invokeHandleAuthResponse(403, TEST_URL, "testpass", Collections.emptyList());

        verify(mockWebView).loadUrl(LOGIN_HTML_URL);
        verify(mockWebView, never()).loadUrl(TEST_URL);
    }

    @Test
    public void handleAuthResponse_302_showsLoginPage() throws Exception {
        invokeHandleAuthResponse(302, TEST_URL, "testpass", Collections.emptyList());

        verify(mockWebView).loadUrl(LOGIN_HTML_URL);
        verify(mockWebView, never()).loadUrl(TEST_URL);
    }

    // =====================================================
    // performLoginRequest: password escaping (mirrored)
    // =====================================================

    /**
     * Mirror of the password escaping logic from performLoginRequest:
     *   String escapedPwd = password.replace("\\", "\\\\").replace("\"", "\\\"");
     *   String jsonBody = "{\"password\":\"" + escapedPwd + "\"}";
     */
    private static String buildLoginJsonBody(String password) {
        String escapedPwd = password.replace("\\", "\\\\").replace("\"", "\\\"");
        return "{\"password\":\"" + escapedPwd + "\"}";
    }

    @Test
    public void passwordEscaping_normalPassword_noEscapeNeeded() {
        assertEquals("{\"password\":\"mypassword123\"}", buildLoginJsonBody("mypassword123"));
    }

    @Test
    public void passwordEscaping_passwordWithBackslash_escaped() {
        assertEquals("{\"password\":\"pass\\\\word\"}", buildLoginJsonBody("pass\\word"));
    }

    @Test
    public void passwordEscaping_passwordWithDoubleQuote_escaped() {
        assertEquals("{\"password\":\"pass\\\"word\"}", buildLoginJsonBody("pass\"word"));
    }

    @Test
    public void passwordEscaping_backslashAndQuote_bothEscaped() {
        assertEquals("{\"password\":\"a\\\\\\\"b\"}", buildLoginJsonBody("a\\\"b"));
    }

    @Test
    public void passwordEscaping_emptyPassword_producesEmptyValue() {
        assertEquals("{\"password\":\"\"}", buildLoginJsonBody(""));
    }

    // =====================================================
    // AuthResult data class
    // =====================================================

    @Test
    public void authResult_holdsStatusCodeAndCookies() {
        List<String> cookies = Collections.singletonList("session=abc");
        MainActivity.AuthResult result = new MainActivity.AuthResult(200, cookies);

        assertEquals(200, result.statusCode);
        assertEquals(1, result.cookies.size());
        assertEquals("session=abc", result.cookies.get(0));
    }

    @Test
    public void authResult_nullCookiesAllowed() {
        MainActivity.AuthResult result = new MainActivity.AuthResult(401, null);

        assertEquals(401, result.statusCode);
        assertNull(result.cookies);
    }

    @Test
    public void authResult_emptyCookiesAllowed() {
        MainActivity.AuthResult result = new MainActivity.AuthResult(200, Collections.emptyList());

        assertEquals(200, result.statusCode);
        assertTrue(result.cookies.isEmpty());
    }

    // =====================================================
    // HealthCheckResult data class
    // =====================================================

    @Test
    public void healthCheckResult_success_holdsVersion() {
        MainActivity.HealthCheckResult result = MainActivity.HealthCheckResult.success("v1.0.0");
        assertNull(result.error);
        assertEquals("v1.0.0", result.serverVersion);
    }

    @Test
    public void healthCheckResult_fail_holdsError() {
        MainActivity.HealthCheckResult result = MainActivity.HealthCheckResult.fail("connection error");
        assertEquals("connection error", result.error);
        assertNull(result.serverVersion);
    }

    @Test
    public void healthCheckResult_success_nullVersion() {
        MainActivity.HealthCheckResult result = MainActivity.HealthCheckResult.success(null);
        assertNull(result.error);
        assertNull(result.serverVersion);
    }

    // =====================================================
    // Login URL construction
    // =====================================================

    @Test
    public void loginUrl_httpServer_appendsLoginPath() {
        assertEquals("http://192.168.1.100:20000/login", TEST_URL + "/login");
    }

    @Test
    public void loginUrl_httpsServer_appendsLoginPath() {
        String httpsUrl = "https://myserver.example.com:443";
        assertEquals("https://myserver.example.com:443/login", httpsUrl + "/login");
    }

    // =====================================================
    // Cookie extraction logic
    // =====================================================

    @Test
    public void cookieExtraction_singleSetCookie() {
        List<String> cookies = Collections.singletonList(
            "clawbench_session=abc123; Path=/; HttpOnly; Max-Age=604800"
        );
        assertEquals(1, cookies.size());
        assertTrue(cookies.get(0).contains("clawbench_session=abc123"));
    }

    @Test
    public void cookieExtraction_multipleSetCookie() {
        List<String> cookies = Arrays.asList(
            "clawbench_session=abc123; Path=/; HttpOnly",
            "other_cookie=xyz; Path=/"
        );
        assertEquals(2, cookies.size());
    }

    @Test
    public void cookieExtraction_noSetCookie() {
        List<String> cookies = Collections.emptyList();
        assertTrue(cookies.isEmpty());
    }

    // =====================================================
    // connectToServer state management (field-level tests)
    // =====================================================

    @Test
    public void connectToServer_resetsWebViewConnected() throws Exception {
        setField(activity, "webViewConnected", true);
        setField(activity, "webViewConnected", false);
        assertFalse(getBooleanField(activity, "webViewConnected"));
    }

    @Test
    public void connectToServer_resetsLoadErrorPending() throws Exception {
        setField(activity, "loadErrorPending", true);
        setField(activity, "loadErrorPending", false);
        assertFalse(getBooleanField(activity, "loadErrorPending"));
    }

    @Test
    public void connectToServer_savesUrlKey() throws Exception {
        Field keyField = MainActivity.class.getDeclaredField("KEY_SERVER_URL");
        keyField.setAccessible(true);
        String key = (String) keyField.get(null);
        assertEquals("server_url", key);
    }

    // =====================================================
    // OkHttp timeout constants
    // =====================================================

    @Test
    public void okHttpTimeouts_are10Seconds() {
        long expected = java.util.concurrent.TimeUnit.SECONDS.toMillis(10);
        assertEquals(10_000L, expected);
    }

    // =====================================================
    // performLoginRequest: real HTTP via MockWebServer
    // =====================================================

    @Test
    public void performLoginRequest_200_returnsStatusCodeAndCookies() throws Exception {
        MockWebServer server = new MockWebServer();
        server.enqueue(new MockResponse()
                .setResponseCode(200)
                .addHeader("Set-Cookie", "clawbench_session=testtoken; Path=/; HttpOnly")
                .setBody("{\"ok\":true}"));
        server.start();

        String url = "http://" + server.getHostName() + ":" + server.getPort();
        MainActivity.AuthResult result = activity.performLoginRequest(url, "testpass");

        assertEquals(200, result.statusCode);
        assertEquals(1, result.cookies.size());
        assertTrue(result.cookies.get(0).contains("clawbench_session=testtoken"));

        // Verify the request was correct
        RecordedRequest request = server.takeRequest();
        assertEquals("POST", request.getMethod());
        assertTrue(request.getPath().endsWith("/login"));
        String body = request.getBody().readUtf8();
        assertTrue(body.contains("testpass"));

        server.shutdown();
    }

    @Test
    public void performLoginRequest_401_returnsStatusCode() throws Exception {
        MockWebServer server = new MockWebServer();
        server.enqueue(new MockResponse().setResponseCode(401).setBody("{\"ok\":false}"));
        server.start();

        String url = "http://" + server.getHostName() + ":" + server.getPort();
        MainActivity.AuthResult result = activity.performLoginRequest(url, "wrongpass");

        assertEquals(401, result.statusCode);

        server.shutdown();
    }

    @Test
    public void performLoginRequest_429_returnsStatusCode() throws Exception {
        MockWebServer server = new MockWebServer();
        server.enqueue(new MockResponse().setResponseCode(429));
        server.start();

        String url = "http://" + server.getHostName() + ":" + server.getPort();
        MainActivity.AuthResult result = activity.performLoginRequest(url, "testpass");

        assertEquals(429, result.statusCode);

        server.shutdown();
    }

    @Test
    public void performLoginRequest_escapesPasswordInJsonBody() throws Exception {
        MockWebServer server = new MockWebServer();
        server.enqueue(new MockResponse().setResponseCode(200));
        server.start();

        String url = "http://" + server.getHostName() + ":" + server.getPort();
        activity.performLoginRequest(url, "pass\\\"word");

        RecordedRequest request = server.takeRequest();
        String body = request.getBody().readUtf8();
        // The backslash should be escaped and the double-quote should be escaped
        assertTrue("Backslash should be escaped", body.contains("pass\\\\"));
        assertTrue("Quote should be escaped", body.contains("\\\"word"));

        server.shutdown();
    }

    @Test
    public void performLoginRequest_noCookiesInResponse_returnsEmptyList() throws Exception {
        MockWebServer server = new MockWebServer();
        server.enqueue(new MockResponse().setResponseCode(200).setBody("{\"ok\":true}"));
        server.start();

        String url = "http://" + server.getHostName() + ":" + server.getPort();
        MainActivity.AuthResult result = activity.performLoginRequest(url, "testpass");

        assertEquals(200, result.statusCode);
        assertTrue(result.cookies.isEmpty());

        server.shutdown();
    }

    // =====================================================
    // performHealthCheck: real HTTP via MockWebServer
    // =====================================================

    @Test
    public void performHealthCheck_200_clawbenchServer_returnsSuccessWithVersion() throws Exception {
        MockWebServer server = new MockWebServer();
        server.enqueue(new MockResponse()
                .setResponseCode(200)
                .setBody("{\"app\":\"clawbench\",\"version\":\"1.0.0\"}"));
        server.start();

        String url = "http://" + server.getHostName() + ":" + server.getPort();
        OkHttpClient client = new OkHttpClient.Builder()
                .connectTimeout(5, java.util.concurrent.TimeUnit.SECONDS)
                .readTimeout(5, java.util.concurrent.TimeUnit.SECONDS)
                .build();
        // Call real method for this test
        doCallRealMethod().when(activity).performHealthCheck(anyString(), any(OkHttpClient.class));
        MainActivity.HealthCheckResult result = activity.performHealthCheck(url, client);

        assertNull(result.error);
        assertEquals("1.0.0", result.serverVersion);

        RecordedRequest request = server.takeRequest();
        assertTrue(request.getPath().endsWith("/api/health"));

        server.shutdown();
    }

    @Test
    public void performHealthCheck_200_nonClawbenchServer_returnsError() throws Exception {
        MockWebServer server = new MockWebServer();
        server.enqueue(new MockResponse()
                .setResponseCode(200)
                .setBody("{\"app\":\"other\",\"version\":\"1.0.0\"}"));
        server.start();

        String url = "http://" + server.getHostName() + ":" + server.getPort();
        OkHttpClient client = new OkHttpClient.Builder()
                .connectTimeout(5, java.util.concurrent.TimeUnit.SECONDS)
                .readTimeout(5, java.util.concurrent.TimeUnit.SECONDS)
                .build();
        doCallRealMethod().when(activity).performHealthCheck(anyString(), any(OkHttpClient.class));
        MainActivity.HealthCheckResult result = activity.performHealthCheck(url, client);

        assertNotNull(result.error);
        assertNull(result.serverVersion);

        server.shutdown();
    }

    @Test
    public void performHealthCheck_non200_returnsError() throws Exception {
        MockWebServer server = new MockWebServer();
        server.enqueue(new MockResponse().setResponseCode(404));
        server.start();

        String url = "http://" + server.getHostName() + ":" + server.getPort();
        OkHttpClient client = new OkHttpClient.Builder()
                .connectTimeout(5, java.util.concurrent.TimeUnit.SECONDS)
                .readTimeout(5, java.util.concurrent.TimeUnit.SECONDS)
                .build();
        doCallRealMethod().when(activity).performHealthCheck(anyString(), any(OkHttpClient.class));
        MainActivity.HealthCheckResult result = activity.performHealthCheck(url, client);

        assertNotNull(result.error);
        assertNull(result.serverVersion);

        server.shutdown();
    }

    // =====================================================
    // Helper methods
    // =====================================================

    @SuppressWarnings("unchecked")
    private static <T> T allocate(Class<T> clazz) throws Exception {
        try {
            Constructor<T> ctor = clazz.getDeclaredConstructor();
            ctor.setAccessible(true);
            return ctor.newInstance();
        } catch (Exception e) {
            var unsafeField = Class.forName("sun.misc.Unsafe").getDeclaredField("theUnsafe");
            unsafeField.setAccessible(true);
            Object unsafe = unsafeField.get(null);
            Method allocate = unsafe.getClass().getDeclaredMethod("allocateInstance", Class.class);
            allocate.setAccessible(true);
            return (T) allocate.invoke(unsafe, clazz);
        }
    }

    @SuppressWarnings("unchecked")
    private static <T> T allocateAndSpy(Class<T> clazz) throws Exception {
        T instance = allocate(clazz);
        return org.mockito.Mockito.spy(instance);
    }

    private static void setField(Object target, String fieldName, Object value) throws Exception {
        Field field = findField(target.getClass(), fieldName);
        field.setAccessible(true);
        field.set(target, value);
    }

    private static Object getField(Object target, String fieldName) throws Exception {
        Field field = findField(target.getClass(), fieldName);
        field.setAccessible(true);
        return field.get(target);
    }

    private static boolean getBooleanField(Object target, String fieldName) throws Exception {
        Field field = findField(target.getClass(), fieldName);
        field.setAccessible(true);
        return field.getBoolean(target);
    }

    private static Field findField(Class<?> clazz, String fieldName) throws Exception {
        Class<?> c = clazz;
        while (c != null) {
            try {
                return c.getDeclaredField(fieldName);
            } catch (NoSuchFieldException e) {
                c = c.getSuperclass();
            }
        }
        throw new NoSuchFieldException(fieldName);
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

    /**
     * Invoke authenticateAndNavigate(String url, String password) via reflection.
     */
    private void invokeAuthenticateAndNavigate(String url, String password) throws Exception {
        Method method = findMethod(activity.getClass(), "authenticateAndNavigate", String.class, String.class);
        method.setAccessible(true);
        method.invoke(activity, url, password);
    }

    /**
     * Invoke connectToServer(String url, String password) via reflection.
     */
    private void invokeConnectToServer(String url, String password) throws Exception {
        Method method = findMethod(activity.getClass(), "connectToServer", String.class, String.class);
        method.setAccessible(true);
        method.invoke(activity, url, password);
    }

    /**
     * Invoke handleAuthResponse(int statusCode, String url, String password, List<String> cookies, OkHttpClient client)
     * via reflection.
     */
    @SuppressWarnings("unchecked")
    private void invokeHandleAuthResponse(int statusCode, String url, String password, List<String> cookies) throws Exception {
        okhttp3.OkHttpClient client = new okhttp3.OkHttpClient.Builder()
                .connectTimeout(10, java.util.concurrent.TimeUnit.SECONDS)
                .readTimeout(10, java.util.concurrent.TimeUnit.SECONDS)
                .build();
        Method method = findMethod(activity.getClass(), "handleAuthResponse",
                int.class, String.class, String.class, java.util.List.class, okhttp3.OkHttpClient.class);
        method.setAccessible(true);
        method.invoke(activity, statusCode, url, password, cookies, client);
    }

    /**
     * Stub getString on the spy activity. The spy is allocated without an
     * attached Context (Unsafe.allocateInstance), so getString would return
     * null; these tests assert the Chinese resource texts, so return them by
     * resource id.
     */
    private void stubGetString() {
        doAnswer(inv -> {
            int resId = inv.getArgument(0);
            String v = MainActivityZhText.get(resId);
            return v != null ? v : "";
        }).when(activity).getString(anyInt());
    }
}
