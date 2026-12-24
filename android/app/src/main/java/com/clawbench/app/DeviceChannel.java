package com.clawbench.app;

import android.content.Context;
import android.content.SharedPreferences;
import android.os.Build;
import android.provider.Settings;
import android.util.Base64;

import org.json.JSONArray;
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
 * The Android client as a ClawBench "bridge" (connection manager).
 *
 * <p>Same role as the desktop's device channel: every logged-in client is a
 * bridge automatically. The phone keeps a stable per-install {@code local_id}
 * (generated once, stored in SharedPreferences) and opens a WebSocket to
 * {@code /api/connections/device/ws?local_id=…}, authenticating with the
 * login session Cookie from the WebView's CookieManager. The server registers
 * it as a native device from the session, so no pairing code and no Bearer
 * credential are involved. The server addresses commands to this device's
 * stable ID only: a TCP probe, or a LAN scan limited to this phone's own
 * interfaces.
 *
 * <p>No arbitrary command execution: a probe dials the host:port the server
 * already decided to command; a scan uses {@link LanScan}.
 *
 * <p>The legacy {@link #pair} flow is kept for the web bridge wrapper's shape
 * only; the channel itself never uses its credential.
 */
public final class DeviceChannel {

    private static final String TAG = "DeviceChannel";
    private static final String PREFS = "clawbench_device";
    private static final String KEY_DEVICE_ID = "device_id";
    private static final String KEY_CREDENTIAL = "credential";
    private static final String KEY_SERVER = "server";
    private static final String KEY_LOCAL_ID = "local_id";
    /** Capabilities this phone actually implements: probe, LAN scan, USB serial streams (no TCP stream). */
    static final String CAPABILITIES = "tcp_probe,lan_scan,serial";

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

    /** Server base URL this phone last reported on ('' when none). */
    static String pairedServer(Context ctx) {
        return prefs(ctx).getString(KEY_SERVER, "");
    }

    /** Whether there is a server recorded for the automatic bridge channel. */
    static boolean hasServer(Context ctx) {
        return !pairedServer(ctx).isEmpty();
    }

    /**
     * Stable per-install local id the server keys this phone's native bridge
     * row by. Generated once (UUID) and kept in the device prefs.
     */
    static String localId(Context ctx) {
        synchronized (LOCK) {
            String id = prefs(ctx).getString(KEY_LOCAL_ID, "");
            if (id != null && !id.isEmpty()) return id;
            id = java.util.UUID.randomUUID().toString();
            prefs(ctx).edit().putString(KEY_LOCAL_ID, id).apply();
            return id;
        }
    }

    /** Local bridge id reported to the page (the server no longer returns one). */
    static String deviceId(Context ctx) {
        return localId(ctx);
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
        // Android can host a USB-serial line (SerialStream), so it declares the
        // serial capability at pairing time; the server grants it only to a
        // native client that asks for it (design §7).
        String body = new JSONObject()
                .put("code", code)
                .put("name", name == null ? "" : name)
                .put("platform", "android-" + android.os.Build.CPU_ABI)
                .put("kind", "native")
                .put("capabilities", new org.json.JSONArray().put("serial"))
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

    /**
     * Start the automatic bridge channel when there is a server to talk to.
     * With an active server passed in, that server becomes the channel's
     * server (the login session cookie belongs to the active server); the
     * channel waits and retries while the user is not signed in yet.
     */
    static void startIfPaired(Context ctx, String activeServer) {
        String server = activeServer == null ? "" : activeServer.trim();
        if (server.isEmpty()) server = pairedServer(ctx);
        if (server.isEmpty()) return;
        String base = server.endsWith("/") ? server.substring(0, server.length() - 1) : server;
        if (!base.equals(pairedServer(ctx))) {
            prefs(ctx).edit().putString(KEY_SERVER, base).apply();
        }
        start(ctx);
    }

    /**
     * Called when the user switches server: drop the old channel (its cookie
     * belongs to the previous server) and start a fresh one against the new
     * active server. An empty URL means the active server was removed.
     */
    static void onServerChanged(Context ctx, String newUrl) {
        stop();
        if (newUrl == null || newUrl.isEmpty()) {
            prefs(ctx).edit().remove(KEY_SERVER).apply();
            return;
        }
        startIfPaired(ctx, newUrl);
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
        // Any open serial stream belongs to the channel: close the ports so the
        // device's UART is released (design §3.4: a dead session closes every
        // stream on it).
        closeAllSerialStreams();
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
        startIfPaired(ctx, pairedServer(ctx));
    }

    /** The device WS URL carrying the local id and the declared capabilities. */
    static String buildDeviceWsUrl(String base, String localId, String name, String platform, String capabilities) {
        // A server URL recorded with a trailing slash must not double the
        // slash before `/api/...` (the path would 404 on the server).
        String trimmed = base.endsWith("/") ? base.substring(0, base.length() - 1) : base;
        String wsBase = trimmed.replaceFirst("^http://", "ws://").replaceFirst("^https://", "wss://");
        StringBuilder url = new StringBuilder(wsBase).append("/api/connections/device/ws");
        url.append("?local_id=").append(urlEncode(localId));
        if (name != null && !name.isEmpty()) url.append("&name=").append(urlEncode(name));
        if (platform != null && !platform.isEmpty()) url.append("&platform=").append(urlEncode(platform));
        if (capabilities != null && !capabilities.isEmpty()) {
            url.append("&capabilities=").append(urlEncode(capabilities));
        }
        return url.toString();
    }

    private static String urlEncode(String value) {
        try {
            return java.net.URLEncoder.encode(value == null ? "" : value, "UTF-8");
        } catch (Exception e) {
            return "";
        }
    }

    private static String platformLabel() {
        return "android-" + android.os.Build.CPU_ABI;
    }

    /**
     * The default name reported to the server: the system device name the
     * user gave this phone (Settings.Global.DEVICE_NAME, API 25+), else
     * manufacturer + model. A name the user sets in the ClawBench UI is
     * remembered by the server and wins over this default.
     */
    static String deviceName(Context ctx) {
        try {
            if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.O && ctx != null) {
                String sysName = Settings.Global.getString(ctx.getContentResolver(), Settings.Global.DEVICE_NAME);
                if (sysName != null && !sysName.trim().isEmpty()) return sysName.trim();
            }
        } catch (Exception ignored) {
        }
        String maker = Build.MANUFACTURER == null ? "" : Build.MANUFACTURER.trim();
        String model = Build.MODEL == null ? "" : Build.MODEL.trim();
        if (maker.isEmpty()) return model;
        if (model.isEmpty()) return maker;
        if (model.toLowerCase().startsWith(maker.toLowerCase())) return model;
        return maker + " " + model;
    }

    private static void connect() {
        Context ctx = appContext;
        if (ctx == null) return;
        String base = pairedServer(ctx);
        if (base.isEmpty()) return;
        String cookies = null;
        try {
            cookies = android.webkit.CookieManager.getInstance().getCookie(base);
        } catch (Exception ignored) {
        }
        if (cookies == null || cookies.isEmpty()) {
            // Not signed in yet (or the session expired): keep waiting so the
            // channel picks the fresh session cookie up after the next login.
            AppLog.i(TAG, "no login session; waiting to register as bridge");
            scheduleReconnect();
            return;
        }

        String wsUrl = buildDeviceWsUrl(base, localId(ctx), deviceName(ctx), platformLabel(), CAPABILITIES);
        Request request = new Request.Builder()
                .url(wsUrl)
                .header("Cookie", cookies)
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
                closeAllSerialStreams();
                synchronized (LOCK) { connected = false; }
                scheduleReconnect();
            }

            @Override
            public void onFailure(WebSocket webSocket, Throwable t, Response response) {
                closeAllSerialStreams();
                synchronized (LOCK) { connected = false; }
                // 401 = no/expired login session (or not logged in yet): keep
                // retrying quietly so the channel resumes after the next login.
                if (response != null && response.code() == 401) {
                    AppLog.w(TAG, "device channel unauthorized; waiting for login");
                    scheduleReconnect();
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
        // Stream frames carry a "type" of their own (stream_*), a command has
        // "type" too (probe/scan) — stream_* is a disjoint namespace, try it
        // first (same order as the Go connector).
        if (handleStreamFrame(webSocket, text)) return;
        String reply = replyForCommand(text);
        if (reply != null) {
            webSocket.send(reply);
        }
    }

    /** One open serial stream on this phone. */
    private static final class SerialStreamSlot {
        SerialStream.Handle handle;
        volatile boolean closed;
        int credit = STREAM_CREDIT_INITIAL;
    }

    private static final int STREAM_CREDIT_INITIAL = 256 * 1024;
    private static final java.util.concurrent.ConcurrentHashMap<String, SerialStreamSlot> SERIAL_STREAMS =
            new java.util.concurrent.ConcurrentHashMap<>();
    private static final Object STREAM_WRITE_LOCK = new Object();

    /**
     * Handle one stream frame (design §3.2). Returns true when the frame WAS a
     * stream frame (so the caller does not treat it as a command).
     *
     * <p>Only serial streams are implemented on Android (this is the device
     * that can have a UART plugged into it); a tcp_stream open is refused with
     * "unsupported" rather than silently doing nothing.
     */
    private static boolean handleStreamFrame(WebSocket webSocket, String text) {
        JSONObject f;
        try {
            f = new JSONObject(text);
        } catch (Exception e) {
            return false;
        }
        String type = f.optString("type", "");
        if (!type.startsWith("stream_")) return false;
        String streamId = f.optString("stream_id", "");
        switch (type) {
            case "stream_open":
                openSerialStream(webSocket, streamId, f);
                return true;
            case "stream_data":
                writeSerialData(webSocket, streamId, f);
                return true;
            case "stream_close":
                closeSerialStream(streamId);
                return true;
            case "stream_credit":
                addSerialCredit(streamId, f.optInt("bytes", 0));
                return true;
            default:
                return true; // a stream_* frame we do not know: ignore, do not treat as command
        }
    }

    private static void sendStreamFrame(WebSocket webSocket, JSONObject frame) {
        synchronized (STREAM_WRITE_LOCK) {
            webSocket.send(frame.toString());
        }
    }

    private static void sendStreamReady(WebSocket webSocket, String streamId, boolean ok, String error) {
        try {
            JSONObject r = new JSONObject();
            r.put("type", "stream_ready");
            r.put("stream_id", streamId);
            r.put("ok", ok);
            if (error != null) r.put("error", error);
            sendStreamFrame(webSocket, r);
        } catch (Exception ignored) {
        }
    }

    private static void openSerialStream(WebSocket webSocket, String streamId, JSONObject f) {
        String protocol = f.optString("protocol", "");
        if (!"serial".equals(protocol)) {
            // Android only carries serial streams today.
            sendStreamReady(webSocket, streamId, false, "unsupported");
            return;
        }
        JSONObject params = f.optJSONObject("params");
        if (params == null) {
            sendStreamReady(webSocket, streamId, false, SerialStream.ERR_PARAMS);
            return;
        }
        Context ctx = appContext;
        if (ctx == null) {
            sendStreamReady(webSocket, streamId, false, SerialStream.ERR_NOT_FOUND);
            return;
        }
        try {
            SerialStream.Handle h = SerialStream.open(ctx, params);
            SerialStreamSlot slot = new SerialStreamSlot();
            slot.handle = h;
            SERIAL_STREAMS.put(streamId, slot);
            sendStreamReady(webSocket, streamId, true, null);
            // Pump the port → server.
            new Thread(() -> pumpSerialStream(webSocket, streamId, slot), "serial-stream-" + streamId).start();
        } catch (SerialStream.SerialException e) {
            sendStreamReady(webSocket, streamId, false, e.code);
        } catch (Exception e) {
            sendStreamReady(webSocket, streamId, false, SerialStream.ERR_IO);
        }
    }

    private static void pumpSerialStream(WebSocket webSocket, String streamId, SerialStreamSlot slot) {
        byte[] buf = new byte[8 * 1024];
        try {
            while (!slot.closed) {
                // Credit gate: wait until the server grants room.
                while (!slot.closed && slot.credit <= 0) {
                    Thread.sleep(20);
                }
                if (slot.closed) return;
                int n = slot.handle.port.read(buf, 200);
                if (n <= 0) continue;
                byte[] chunk = java.util.Arrays.copyOf(buf, n);
                JSONObject frame = new JSONObject();
                frame.put("type", "stream_data");
                frame.put("stream_id", streamId);
                frame.put("data", Base64.encodeToString(chunk, Base64.NO_WRAP));
                sendStreamFrame(webSocket, frame);
                slot.credit -= n;
            }
        } catch (Exception e) {
            if (!slot.closed) {
                try {
                    JSONObject close = new JSONObject();
                    close.put("type", "stream_close");
                    close.put("stream_id", streamId);
                    sendStreamFrame(webSocket, close);
                } catch (Exception ignored) {
                }
            }
        } finally {
            closeSerialStream(streamId);
        }
    }

    private static void writeSerialData(WebSocket webSocket, String streamId, JSONObject f) {
        SerialStreamSlot slot = SERIAL_STREAMS.get(streamId);
        if (slot == null || slot.closed) return;
        String data = f.optString("data", "");
        if (data.isEmpty()) return;
        try {
            byte[] bytes = Base64.decode(data, Base64.DEFAULT);
            slot.handle.port.write(bytes, 5000);
            // The bytes are consumed: hand the credit back to the server.
            JSONObject credit = new JSONObject();
            credit.put("type", "stream_credit");
            credit.put("stream_id", streamId);
            credit.put("bytes", bytes.length);
            sendStreamFrame(webSocket, credit);
        } catch (Exception e) {
            closeSerialStream(streamId);
        }
    }

    private static void addSerialCredit(String streamId, int bytes) {
        SerialStreamSlot slot = SERIAL_STREAMS.get(streamId);
        if (slot != null && bytes > 0) slot.credit += bytes;
    }

    private static void closeSerialStream(String streamId) {
        SerialStreamSlot slot = SERIAL_STREAMS.remove(streamId);
        if (slot != null) {
            slot.closed = true;
            try {
                slot.handle.close();
            } catch (Exception ignored) {
            }
        }
    }

    /** Close every open serial stream (channel died / unpair). */
    static void closeAllSerialStreams() {
        for (String id : new java.util.ArrayList<>(SERIAL_STREAMS.keySet())) {
            closeSerialStream(id);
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
            } else if ("list_interfaces".equals(type)) {
                reply.put("ok", true);
                try {
                    reply.put("result", new JSONArray(LanScan.listInterfacesJson()));
                } catch (Exception e) {
                    reply.put("ok", false);
                    reply.put("error", "interfaces failed");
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
