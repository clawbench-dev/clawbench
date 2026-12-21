package com.clawbench.app;

import android.content.Context;
import android.content.SharedPreferences;
import android.util.Base64;

import org.json.JSONObject;

import java.io.ByteArrayOutputStream;
import java.io.InputStream;
import java.io.OutputStream;
import java.net.HttpURLConnection;
import java.net.URL;
import java.nio.charset.StandardCharsets;
import java.util.concurrent.TimeUnit;

import okhttp3.OkHttpClient;
import okhttp3.Request;
import okhttp3.RequestBody;
import okhttp3.Response;
import okhttp3.WebSocket;
import okhttp3.WebSocketListener;

/**
 * The Android client as a ClawBench "device" (connection manager).
 *
 * <p>Same role as the desktop's device channel: this phone registers once with
 * a one-time pairing code, stores the credential locally, and keeps a
 * WebSocket open to {@code /api/connections/device/ws}. The server addresses
 * commands to this device's stable ID only: a TCP probe for a registered
 * service, or a LAN scan limited to this phone's own interfaces.
 *
 * <p>No arbitrary command execution: a probe dials the host:port the server
 * already validated as a registered service; a scan uses {@link LanScan}.
 *
 * <p>The credential is kept in a dedicated SharedPreferences file. It is only
 * read/written here and never returned through the JS bridge (the bridge only
 * exposes pair / status / unpair results).
 */
public final class DeviceChannel {

    private static final String TAG = "DeviceChannel";
    private static final String PREFS = "clawbench_device";
    private static final String KEY_DEVICE_ID = "device_id";
    private static final String KEY_CREDENTIAL = "credential";
    private static final String KEY_SERVER = "server";

    private static final Object LOCK = new Object();
    private static WebSocket socket;
    private static boolean stopped = true;
    /** Set by onOpen, cleared by onClosed/onFailure/stop: the real "is the channel up" signal. */
    private static boolean connected = false;
    private static Context appContext;
    private static Thread reconnectThread;

    private DeviceChannel() {}

    private static SharedPreferences prefs(Context ctx) {
        return ctx.getSharedPreferences(PREFS, Context.MODE_PRIVATE);
    }

    /** Resolve one string resource in the user's in-app language (null ctx -> raw). */
    private static String msg(Context ctx, int resId) {
        if (ctx == null) return "";
        return UserLanguage.resolve(ctx, resId);
    }

    /** Server base URL this phone is paired with ('' when not paired). */
    static String pairedServer(Context ctx) {
        return prefs(ctx).getString(KEY_SERVER, "");
    }

    static boolean isPaired(Context ctx) {
        return !prefs(ctx).getString(KEY_DEVICE_ID, "").isEmpty()
                && !prefs(ctx).getString(KEY_CREDENTIAL, "").isEmpty();
    }

    /** Stable device ID this phone is paired as ('' when not paired). */
    static String deviceId(Context ctx) {
        return prefs(ctx).getString(KEY_DEVICE_ID, "");
    }

    /**
     * Whether the command channel is currently connected.
     *
     * A flag set by onOpen and cleared by onClosed/onFailure, not "socket !=
     * null && !stopped": `socket` is only nulled by stop(), so after a drop it
     * stayed non-null and the panel reported "online" for a dead channel.
     */
    static boolean isConnected() {
        synchronized (LOCK) {
            return connected && !stopped;
        }
    }

    /**
     * Pair this phone with a one-time code. Blocking (call off the UI thread).
     * Returns the stable device ID or throws with a user-readable message.
     */
    static String pair(Context ctx, String serverUrl, String code, String name) throws Exception {
        if (serverUrl == null || serverUrl.isEmpty()) throw new Exception(msg(ctx, R.string.device_pair_no_server));
        if (code == null || code.isEmpty()) throw new Exception(msg(ctx, R.string.device_pair_empty_code));
        String base = serverUrl.endsWith("/") ? serverUrl.substring(0, serverUrl.length() - 1) : serverUrl;
        String body = new JSONObject()
                .put("code", code)
                .put("name", name == null ? "" : name)
                .put("platform", "android-" + android.os.Build.CPU_ABI)
                .put("kind", "native")
                .toString();
        OkHttpClient client = httpClient(ctx, base);
        Request request = new Request.Builder()
                .url(base + "/api/connections/pair")
                .post(RequestBody.create(body.getBytes(StandardCharsets.UTF_8),
                        okhttp3.MediaType.parse("application/json")))
                .build();
        try (Response resp = client.newCall(request).execute()) {
            if (resp.code() != 201) {
                throw new Exception(UserLanguage.resolve(ctx, R.string.device_pair_rejected, resp.code()));
            }
            String text = resp.body() == null ? "" : resp.body().string();
            JSONObject json = new JSONObject(text);
            String deviceId = json.getJSONObject("device").getString("id");
            String credential = json.getString("credential");
            prefs(ctx).edit()
                    .putString(KEY_DEVICE_ID, deviceId)
                    .putString(KEY_CREDENTIAL, credential)
                    .putString(KEY_SERVER, base)
                    .apply();
            return deviceId;
        }
    }

    /** Remove the local pairing (the server-side device stays until revoked). */
    static void unpair(Context ctx) {
        stop();
        prefs(ctx).edit().clear().apply();
    }

    /**
     * An OkHttp client for the device channel. Uses the app's trust-all context
     * when the user already accepted this server's self-signed certificate (the
     * same rule the tunnel uses); otherwise normal verification.
     */
    private static OkHttpClient httpClient(Context ctx, String serverUrl) {
        OkHttpClient.Builder builder = new OkHttpClient.Builder()
                .connectTimeout(10, TimeUnit.SECONDS)
                .readTimeout(20, TimeUnit.SECONDS);
        // A self-signed server is only reachable when the user already accepted
        // that server's certificate in the login flow (remembered per origin in
        // clawbench_prefs). Otherwise the normal verification applies.
        if (serverUrl != null && serverUrl.startsWith("https://") && trustedFor(ctx, serverUrl)) {
            javax.net.ssl.SSLContext sc = BackgroundService.getTrustAllSSLContext();
            if (sc != null) {
                builder.sslSocketFactory(sc.getSocketFactory(), new javax.net.ssl.X509TrustManager() {
                    public java.security.cert.X509Certificate[] getAcceptedIssuers() { return new java.security.cert.X509Certificate[0]; }
                    public void checkClientTrusted(java.security.cert.X509Certificate[] c, String a) {}
                    public void checkServerTrusted(java.security.cert.X509Certificate[] c, String a) {}
                });
                builder.hostnameVerifier((hostname, session) -> true);
            }
        }
        return builder.build();
    }

    /** Whether the user accepted this server's certificate (see CertificateTrust). */
    private static boolean trustedFor(Context ctx, String url) {
        try {
            android.content.SharedPreferences app = ctx.getSharedPreferences("clawbench_prefs", Context.MODE_PRIVATE);
            return CertificateTrust.isTrusted(app.getStringSet("trusted_cert_origins", null), url);
        } catch (Exception e) {
            return false;
        }
    }

    /** Start the command channel if this phone is already paired. */
    static void startIfPaired(Context ctx) {
        startIfPaired(ctx, null);
    }

    /**
     * Start only when the paired server is the ACTIVE server (when one is
     * given). The device's own prefs do not carry the active server URL — it
     * lives in MainActivity's prefs — so the caller passes it.
     */
    static void startIfPaired(Context ctx, String activeServer) {
        if (!isPaired(ctx)) return;
        if (activeServer != null && !activeServer.isEmpty()
                && !sameServer(activeServer, pairedServer(ctx))) {
            return;
        }
        start(ctx);
    }

    /**
     * Called when the user switches server: drop the old channel and reconnect
     * only when the newly active server is the one this phone is paired with.
     * Without this a device paired to server A kept answering A after the user
     * moved to B (the desktop channel does the same via onServerChanged).
     */
    static void onServerChanged(Context ctx, String newUrl) {
        stop();
        if (!isPaired(ctx)) return;
        if (newUrl != null && !newUrl.isEmpty() && !sameServer(newUrl, pairedServer(ctx))) return;
        start(ctx);
    }

    private static boolean sameServer(String a, String b) {
        String x = a == null ? "" : a.replaceAll("/+$", "");
        String y = b == null ? "" : b.replaceAll("/+$", "");
        return x.equals(y);
    }

    private static void start(Context ctx) {
        appContext = ctx.getApplicationContext();
        synchronized (LOCK) {
            if (!stopped) return;
            stopped = false;
        }
        connect();
    }

    static void stop() {
        synchronized (LOCK) {
            stopped = true;
            connected = false;
            WebSocket ws = socket;
            socket = null;
            if (ws != null) {
                try { ws.close(1000, "stopped"); } catch (Exception ignored) {}
            }
            if (reconnectThread != null) {
                reconnectThread.interrupt();
                reconnectThread = null;
            }
        }
    }

    /** Reconnect (e.g. after the server URL changed). */
    static void restart(Context ctx) {
        stop();
        if (isPaired(ctx)) start(ctx);
    }

    private static void connect() {
        Context ctx = appContext;
        if (ctx == null) return;
        String base = pairedServer(ctx);
        String credential = prefs(ctx).getString(KEY_CREDENTIAL, "");
        if (base.isEmpty() || credential.isEmpty()) return;

        String wsUrl = base.replaceFirst("^http://", "ws://").replaceFirst("^https://", "wss://")
                + "/api/connections/device/ws";
        Request request = new Request.Builder()
                .url(wsUrl)
                .header("Authorization", "Bearer " + credential)
                .build();
        OkHttpClient client = httpClient(ctx, base);
        socket = client.newWebSocket(request, new WebSocketListener() {
            @Override
            public void onOpen(WebSocket webSocket, Response response) {
                synchronized (LOCK) { connected = true; }
                AppLog.i(TAG, "device channel connected");
            }

            @Override
            public void onMessage(WebSocket webSocket, String text) {
                handleMessage(webSocket, text);
            }

            @Override
            public void onClosed(WebSocket webSocket, int code, String reason) {
                synchronized (LOCK) { connected = false; }
                scheduleReconnect();
            }

            @Override
            public void onFailure(WebSocket webSocket, Throwable t, Response response) {
                synchronized (LOCK) { connected = false; }
                // 401 = credential revoked/unknown: retrying cannot succeed.
                if (response != null && response.code() == 401) {
                    AppLog.w(TAG, "device credential rejected; stop reconnecting");
                    synchronized (LOCK) { stopped = true; }
                    return;
                }
                AppLog.w(TAG, "device channel failed: " + t.getMessage());
                scheduleReconnect();
            }
        });
    }

    private static void scheduleReconnect() {
        synchronized (LOCK) {
            if (stopped) return;
            if (reconnectThread != null && reconnectThread.isAlive()) return;
            reconnectThread = new Thread(() -> {
                try {
                    Thread.sleep(3000);
                } catch (InterruptedException e) {
                    return;
                }
                synchronized (LOCK) {
                    if (stopped) return;
                }
                connect();
            }, "device-channel-reconnect");
            reconnectThread.start();
        }
    }

    private static void handleMessage(WebSocket webSocket, String text) {
        String reply = replyForCommand(text);
        if (reply != null) {
            webSocket.send(reply);
        }
    }

    /**
     * Turn one server command frame into one reply frame. Returns null for a
     * malformed frame or a frame without an id (nothing to answer).
     * Package-private so the pure part is unit-testable on the JVM.
     */
    static String replyForCommand(String text) {
        try {
            JSONObject cmd = new JSONObject(text);
            String type = cmd.optString("type", "");
            String id = cmd.optString("id", "");
            if (id.isEmpty()) return null;
            JSONObject reply = new JSONObject();
            reply.put("id", id);
            if ("probe".equals(type)) {
                String host = cmd.optString("host", "");
                int port = cmd.optInt("port", 0);
                boolean ok = probe(host, port);
                reply.put("ok", true);
                reply.put("reachable", ok);
            } else if ("scan".equals(type)) {
                String payload = LanScan.scanJson(cmd.optString("cidr", ""));
                JSONObject res = new JSONObject(payload);
                boolean scanOk = res.optBoolean("ok", false);
                reply.put("ok", scanOk);
                if (scanOk) {
                    reply.put("result", res.optJSONObject("result"));
                } else {
                    reply.put("error", res.optString("error", "scan failed"));
                }
            } else {
                reply.put("ok", false);
                reply.put("error", "unsupported command");
            }
            return reply.toString();
        } catch (Exception e) {
            AppLog.w(TAG, "replyForCommand failed", e);
            return null;
        }
    }

    /** TCP connect only: the same probe semantics as the desktop connector. */
    private static boolean probe(String host, int port) {
        if (host == null || host.isEmpty() || port <= 0 || port > 65535) return false;
        try (java.net.Socket s = new java.net.Socket()) {
            s.connect(new java.net.InetSocketAddress(host, port), 3000);
            return true;
        } catch (Exception e) {
            return false;
        }
    }
}
