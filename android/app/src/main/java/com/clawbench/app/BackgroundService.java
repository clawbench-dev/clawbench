package com.clawbench.app;

import android.app.Notification;
import android.app.NotificationManager;
import android.app.PendingIntent;
import android.app.Service;
import android.app.AlarmManager;
import android.content.Context;
import android.content.Intent;
import android.content.BroadcastReceiver;
import android.content.IntentFilter;
import android.content.SharedPreferences;
import android.net.Uri;
import android.net.wifi.WifiManager;
import android.os.Build;
import android.os.Handler;
import android.os.IBinder;
import android.os.Looper;
import android.os.PowerManager;
import android.os.SystemClock;
import android.content.pm.ServiceInfo;

import androidx.annotation.Nullable;
import androidx.core.app.NotificationCompat;

import com.jcraft.jsch.JSch;
import com.jcraft.jsch.Session;

import com.clawbench.app.tunnel.H2PortForwardTransport;
import com.clawbench.app.tunnel.PortForwardTransport;
import com.clawbench.app.tunnel.SshPortForwardTransport;
import com.clawbench.app.tunnel.TransportKind;
import com.clawbench.app.tunnel.TunnelStream;
import com.clawbench.app.tunnel.TunnelStreams;

import org.json.JSONArray;
import org.json.JSONObject;

import java.io.BufferedReader;
import java.io.InputStreamReader;
import java.net.HttpURLConnection;
import java.net.URL;
import java.security.SecureRandom;
import java.security.cert.X509Certificate;
import java.lang.ref.WeakReference;
import java.util.ArrayList;
import java.util.HashMap;
import java.util.HashSet;
import java.util.Iterator;
import java.util.LinkedHashSet;
import java.util.List;
import java.util.Map;
import java.util.Set;
import java.util.concurrent.ConcurrentHashMap;
import java.util.concurrent.CountDownLatch;
import java.util.concurrent.ExecutorService;
import java.util.concurrent.Executors;
import java.util.concurrent.RejectedExecutionException;
import java.util.concurrent.TimeUnit;
import java.util.concurrent.atomic.AtomicBoolean;

import javax.net.ssl.HttpsURLConnection;
import javax.net.ssl.SSLContext;
import javax.net.ssl.TrustManager;
import javax.net.ssl.X509TrustManager;

import okhttp3.OkHttpClient;
import okhttp3.Request;
import okhttp3.Response;
import okhttp3.WebSocket;
import okhttp3.WebSocketListener;

/**
 * Foreground service for background connectivity.
 *
 * Manages:
 * 1. SSH tunnels for port forwarding (127.0.0.1:{port} on device → 127.0.0.1:{port} on server)
 * 2. Native WebSocket event channel for AI session/task notifications
 *
 * The service stays alive as long as at least one of these is active:
 * - Any forwarded SSH ports
 * - Native WS needed
 *
 * Reliability features:
 * - Auto-reconnect: monitors SSH connection and reconnects with exponential backoff
 * - Screen-off suspend: disconnects SSH when screen turns off (port forwarding
 *   requires screen-on interaction), reconnects on screen on to save battery
 * - Port persistence: saves forwarded ports to SharedPreferences, restores on Service restart
 * - WifiLock: prevents WiFi from disconnecting while SSH tunnel is active
 * - WakeLock: prevents CPU from sleeping so SSH keep-alive packets are sent
 *
 * All SSH/HTTP network operations run on a background thread to avoid NetworkOnMainThreadException.
 */
public class BackgroundService extends Service {

    private static final String TAG = "ClawBench";

    /**
     * Raised by {@link #ensureConnection()} when the service is being destroyed.
     *
     * <p>Deliberately a distinct type rather than a bare {@code Exception}: the
     * callers must abort WITHOUT side effects, and treating it as an ordinary
     * connection failure makes them delete user state (see {@code
     * addPortForward}'s catch) or overwrite the user-visible {@code lastError}
     * with "service is shutting down". Callers check for this type and return
     * early instead.
     */
    static final class ServiceShuttingDownException extends Exception {
        ServiceShuttingDownException() {
            super("Service is shutting down");
        }
    }

    /** True when {@code e} is the "aborted because shutting down" signal. */
    private static boolean isShutdownAbort(Exception e) {
        return e instanceof ServiceShuttingDownException;
    }

    private static final int NOTIFICATION_ID = 2;
    private static final String CHANNEL_ID = "clawbench_background";
    private static final String EVENTS_CHANNEL_ID = "clawbench_events";
    private static final String PREFS_NAME = "clawbench_prefs";
    private static final String KEY_SERVER_URL = "server_url";
    private static final String KEY_SSH_PASSWORD = "ssh_password";
    private static final String KEY_FORWARDED_PORTS = "forwarded_ports";
    /** Reverse (ssh -R) forwards, kept separately so the old key's format is untouched. */
    private static final String KEY_REVERSE_FORWARDED_PORTS = "reverse_forwarded_ports";
    private static final String KEY_BATTERY_OPT_REQUESTED = "battery_opt_requested";
    private static final String KEY_LAST_SEEN_EVENT_ID = "last_seen_event_id";
    private static final String KEY_NATIVE_PUSH_ENABLED = "native_push_enabled";
    private static final String KEY_FLOATING_WINDOW_ENABLED = "floating_window_enabled";
    private static final String KEY_LIVE_UPDATE_ENABLED = "live_update_enabled";
    /**
     * Local preference for the h2 port-forward transport. The key is only
     * written once the user touches the settings row; an absent key means
     * {@link #DEFAULT_TUNNEL_TRANSPORT_H2} applies.
     */
    private static final String KEY_TUNNEL_TRANSPORT_H2 = "tunnel_transport_h2_enabled";

    /**
     * Transport used when the preference key is absent. HTTP/2 rides the main
     * HTTP port, so a fresh install needs no extra port open — SSH stays
     * available for networks that block the h2 stream.
     */
    private static final boolean DEFAULT_TUNNEL_TRANSPORT_H2 = true;

    /**
     * The transport the SERVER reported on the last /api/ssh/info read:
     * {@code "ssh"}, {@code "h2"}, or {@code ""} when unknown (older server, or
     * the read failed). The server decides and this app follows — the local
     * preference above is only the fallback when the server cannot be asked.
     *
     * <p>Static because the WebView bridge (MainActivity) reports it for the
     * settings/status rows without holding a service reference, and because
     * there is exactly one service instance per process.
     */
    private static volatile String serverTransport = "";

    /**
     * Marker for the one-time move to the h2 transport. Without it the rewrite
     * would also undo an SSH choice made *after* the migration, on every cold
     * start.
     */
    private static final String KEY_TUNNEL_TRANSPORT_MIGRATED = "tunnel_transport_migrated_to_h2";

    // Reconnect parameters: exponential backoff delays in milliseconds
    private static final int[] RECONNECT_DELAYS_MS = {5000, 10000, 30000, 60000, 120000};
    private static final int MONITOR_CHECK_INTERVAL_MS = 15000;
    // WakeLock timeout: re-acquired via ensureWakeLock() before network operations
    private static final long WAKELOCK_TIMEOUT_MS = 60_000L;
    // Delay after WS ping send before releasing WakeLock — gives pong time to arrive
    private static final long WS_PING_WAKELOCK_RELEASE_DELAY_MS = 5_000L;

    // Adaptive WebSocket ping intervals (milliseconds)
    private static final int WS_PING_FAST_MS = 30000;       // Screen on / recently active
    private static final int WS_PING_MEDIUM_MS = 60000;     // Screen off 2-5 min
    private static final int WS_PING_SLOW_MS = 120000;      // Screen off 5-10 min
    private static final int WS_PING_VERY_SLOW_MS = 300000; // Screen off 10+ min

    private static volatile boolean isRunning = false;
    private static volatile BackgroundService instance;

    /** Returns the live BackgroundService instance, or null if it is not running. */
    public static BackgroundService getInstance() {
        return instance;
    }

    // Set to true in onDestroy() before networkExecutor.shutdownNow().
    // Checked by addPortForward / notifyPortForwardResult to skip callbacks
    // that would race with Activity/WebView teardown.
    private volatile boolean isShuttingDown = false;

    private JSch jsch;
    private volatile Session sshSession;

    // WeakReference to Activity's WebView — avoids NPE when Activity is destroyed
    // between the null check and the runOnUiThread lambda execution.
    private volatile WeakReference<android.webkit.WebView> webViewRef;

    // PortInfo tracks both the target port and host for a forwarded port.
    // This is needed because localPort may differ from targetPort when
    // the same target port is forwarded to different hosts (auto-allocation).
    static class PortInfo {
        final int targetPort;
        final String host;
        /** True for a reverse (ssh -R) mapping: the SERVER binds, we dial. */
        final boolean reverse;
        PortInfo(int targetPort, String host) {
            this(targetPort, host, false);
        }
        PortInfo(int targetPort, String host, boolean reverse) {
            this.targetPort = targetPort;
            this.host = host != null ? host : "";
            this.reverse = reverse;
        }
        /** Returns true if this target is a non-localhost host.
         *  Non-localhost targets must route through the server-side reverse proxy
         *  (which rewrites the Host header) rather than connecting directly.
         *
         *  Never true for reverse mappings: their target lives on THIS device, so
         *  there is no server-side proxy involved — routing them through
         *  127.0.0.1:{localPort} would dial the server's own listener. */
        boolean isNonLocalhost() {
            if (reverse) return false;
            return !host.isEmpty() && !host.equals("localhost") && !host.equals("127.0.0.1") && !host.equals("::1");
        }
        boolean isReverse() {
            return reverse;
        }
    }

    /** Local (ssh -L) forwards: key = device-side listening port. */
    private final Map<Integer, PortInfo> forwardedPorts = new java.util.concurrent.ConcurrentHashMap<>();
    /**
     * Reverse (ssh -R) forwards: key = port bound on the SERVER, value.targetPort
     * is the device-side port to relay to. Kept in a separate map because the key
     * spaces mean different things — sharing one map would make
     * testLocalPort(serverPort) probe a port nothing listens on locally.
     */
    private final Map<Integer, PortInfo> reversePorts = new java.util.concurrent.ConcurrentHashMap<>();

    /** Total managed mappings across both directions (drives the notification count). */
    private int totalPortCount() {
        return forwardedPorts.size() + reversePorts.size();
    }

    /** True when nothing is left to forward in either direction. */
    private boolean hasNoPorts() {
        return forwardedPorts.isEmpty() && reversePorts.isEmpty();
    }
    private String serverHost;
    private int sshPort;
    private String password;

    // Background thread for all network I/O (SSH connect, HTTP fetch, port forward)
    private final ExecutorService networkExecutor = Executors.newSingleThreadExecutor();

    // --- Port-forward transport selection (h2 tunnel, design doc §8) ---

    /**
     * The transport that owns the live forwards. {@code null} until a connect
     * succeeds; under SSH the JSch session remains the source of truth, and this
     * reference is only the adapter the port operations route through.
     */
    private volatile PortForwardTransport activeTransport;

    /** Lazily built; wraps {@code sshSession} without owning it. */
    private volatile PortForwardTransport sshTransport;

    /** Lazily built; {@code null} unless the h2 transport has been selected. */
    private volatile H2PortForwardTransport h2PortForwardTransport;

    /** Test seam for {@link #tunnelStream()}; {@code null} in production. */
    private volatile TunnelStream tunnelStreamOverride;

    /** Test seam for {@link #h2PortForwardTransport()}; {@code null} in production. */
    private volatile PortForwardTransport h2TransportOverride;

    /**
     * The h2 wire kind (TLS vs h2c) that worked last, remembered so a plaintext
     * deployment does not pay a TLS rejection on every reconnect. Process state,
     * not persisted.
     */
    private volatile TransportKind lastH2Kind;

    // Lazily initialized SSL context that trusts all certs (for self-signed ClawBench servers)
    private static SSLContext trustAllSSLContext;

    // Connection monitor: watches sshSession.isConnected() and triggers reconnect
    private Thread connectionMonitor;
    private volatile boolean monitorActive = false;
    private volatile boolean intentionalDisconnect = false;

    // WifiLock: prevents WiFi from being disabled while SSH tunnel is active
    private WifiManager.WifiLock wifiLock;

    // WakeLock: prevents CPU from sleeping so SSH keep-alive and WebSocket pings are sent
    private PowerManager.WakeLock wakeLock;

    // Reconnect state
    private volatile boolean isReconnecting = false;
    private volatile int reconnectAttempt = 0;

    /**
     * Guards {@link #reconnectInFlight} and {@link #pendingReconnectCallbacks}.
     *
     * <p>One lock for both, because the two decisions are inseparable: "join the
     * running attempt and get its result" must be atomic with "register my
     * callback". Splitting them lets a callback be registered after the attempt
     * has drained the set but before it clears the flag — that callback would
     * then never fire, and the frontend's `await` would stall until its 16s
     * safety timeout.
     */
    private final Object reconnectLock = new Object();

    /**
     * True while a {@link #forceReconnectAsync} attempt owns the network
     * executor. The frontend polls while the tunnel is down, so without this the
     * queue grows without bound: each attempt takes up to 15s and every one of
     * them re-takes the service object lock inside {@code ensureConnection()},
     * which is what made the main thread's {@code onDestroy()} block for tens of
     * seconds (ANR).
     */
    private boolean reconnectInFlight = false;

    /**
     * Callback expressions waiting on the single in-flight reconnect attempt.
     * A caller that arrives mid-attempt is coalesced onto it instead of queueing
     * another one, and still receives the real outcome.
     */
    private final Set<String> pendingReconnectCallbacks = new LinkedHashSet<>();

    // SSH suspended due to screen off — SSH is only needed for port forwarding
    // which requires screen-on interaction. Disconnecting while suspended saves battery.
    // All reads/writes happen on networkExecutor (see screen state receiver) for thread safety.
    private volatile boolean sshScreenSuspended = false;

    // Last SSH error message (for JS bridge error reporting)
    private static volatile String lastError = null;

    // --- Native WebSocket for background event notifications ---
    private volatile WebSocket nativeEventWs;
    private volatile boolean nativeWsActive = false;
    private volatile boolean nativeWsIntentionalStop = false;
    private volatile int nativeWsReconnectAttempt = 0;
    private String nativeClientId;
    // Application-layer WS ping: sends {"type":"ping"} at adaptive intervals
    // to detect half-open connections and keep the WebSocket alive through NAT timeouts.
    private Handler wsPingHandler;
    private Runnable wsPingRunnable;
    // Adaptive ping: screen state and ramp-up timer
    // Initialized from PowerManager in onCreate; default true before init
    private volatile boolean screenOn = true;
    private volatile long screenOffTime = 0;
    private Handler screenRampHandler;
    private Runnable screenRampRunnable;
    // Skip next ping when a WS message was just received (connection proven alive)
    private volatile boolean skipNextPing = false;
    // Screen state BroadcastReceiver (unregistered in onDestroy)
    private BroadcastReceiver screenStateReceiver;
    // Reconnect scheduling: avoids accumulating multiple pending reconnect callbacks
    private Handler wsReconnectHandler;
    private Runnable wsReconnectRunnable;
    // Tracks whether the native WS needs this Service to stay alive.
    // Without this flag, onCreate() would stopSelf() when there are no SSH ports,
    // killing the Service before the native WS can be established.
    // Must be static so startNativeEventWs() can set it before the Service is created.
    private static volatile boolean nativeWsNeeded = false;

    // Desktop floating status window controller. Non-static: tied to this
    // Service instance's lifecycle. Created in onCreate() when the floating
    // window feature is enabled, destroyed in onDestroy(). Null otherwise.
    private FloatingStatusController floatingController;
    // Android 16 Live Updates (promoted ongoing notification). Always present
    // while the service runs; it mirrors the floating window's overview + event
    // data source so the status-bar chip and the floating capsule agree.
    private LiveUpdateManager liveUpdateManager;
    // Most recently seen session_id from session_update/task_update events,
    // tracked so the panel's session rows can deep-link into the right session.
    private volatile String floatingSessionId = "";

    // Event ID dedup (mirrors frontend processedEventIds pattern)
    // Uses Collections.synchronizedSet with LinkedHashSet for atomic eviction:
    // LinkedHashSet maintains insertion order, so we can remove the oldest
    // entry atomically under the synchronized block, avoiding the clear-and-readd
    // race that existed with ConcurrentHashMap-backed set.
    private final Set<String> processedEventIds = java.util.Collections.synchronizedSet(new LinkedHashSet<>());
    private static final int MAX_PROCESSED_IDS = 100;

    // NOTE: isDuplicateEvent + addProcessedEventId is NOT atomic as a pair.
    // This is safe because OkHttp delivers onMessage callbacks serially.
    // If that changes, merge into a single synchronized checkAndAdd() method.
    private boolean isDuplicateEvent(String eventId) {
        return processedEventIds.contains(eventId);
    }

    private void addProcessedEventId(String eventId) {
        synchronized (processedEventIds) {
            // Evict oldest entries one at a time (LinkedHashSet preserves insertion order)
            while (processedEventIds.size() >= MAX_PROCESSED_IDS) {
                // Remove the first (oldest) element
                Iterator<String> it = processedEventIds.iterator();
                if (it.hasNext()) {
                    it.next();
                    it.remove();
                }
            }
            processedEventIds.add(eventId);
        }
    }

    // Terminal session count — updated by the WebView via WebAppInterface.
    // Used to show the active terminal count in the foreground service notification.
    private static volatile int terminalSessionCount = 0;

    public static boolean isRunning() {
        return isRunning;
    }

    /**
     * Check whether the native WebSocket is currently active.
     * Used by PendingEventsWorker to skip polling when WS is connected.
     */
    public static boolean isNativeWsActive() {
        return isRunning && instance != null && instance.nativeWsActive;
    }

    /**
     * Update the last seen event ID cursor from the WebView WS.
     * Called via JS bridge when the frontend receives a terminal-state event
     * while the app is in the foreground. This keeps the SharedPreferences
     * cursor in sync with localStorage so that fetchPendingEvents() won't
     * re-deliver already-seen events when switching to background.
     */
    public static void updateLastSeenEventId(Context context, String eventId) {
        if (eventId == null || eventId.isEmpty()) return;
        context.getSharedPreferences(PREFS_NAME, Context.MODE_PRIVATE)
                .edit()
                .putString(KEY_LAST_SEEN_EVENT_ID, eventId)
                .apply();
    }

    /**
     * Cancel the event notification for a session or task.
     *
     * <p>The notification only auto-cancels when the user taps IT; opening the
     * app and reading the message leaves the stale notification in the shade,
     * and a later tap re-dispatches the deep link (the reported duplicate
     * open/load). This is the active cancel path.
     *
     * <p>Static + Context-based because the caller is the WebView bridge
     * (MainActivity) and the service may not be running. Best-effort: a missing
     * NotificationManager is a no-op. Passing a taskId cancels the task band;
     * otherwise the session band is cancelled.
     */
    public static void cancelEventNotification(Context context, String taskId, String sessionId) {
        try {
            NotificationManager nm = context.getSystemService(NotificationManager.class);
            if (nm == null) return;
            nm.cancel(EventNotificationIds.forEvent(taskId, sessionId));
        } catch (Exception e) {
            AppLog.w(TAG, "cancelEventNotification failed", e);
        }
    }

    /**
     * Get the trust-all SSL context for use by PendingEventsWorker.
     * Returns null if not yet initialized.
     */
    public static SSLContext getTrustAllSSLContext() {
        return trustAllSSLContext;
    }

    /**
     * Check whether native push notifications are enabled.
     * Defaults to true for existing users (no migration needed).
     */
    public static boolean isNativePushEnabled(Context context) {
        return context.getSharedPreferences(PREFS_NAME, Context.MODE_PRIVATE)
                .getBoolean(KEY_NATIVE_PUSH_ENABLED, true);
    }

    /**
     * Enable or disable native push notifications.
     * When disabled, stops the native WS and cancels WorkManager polling.
     * When enabled, the next onPause() will start the native WS.
     */
    public static void setNativePushEnabled(Context context, boolean enabled) {
        context.getSharedPreferences(PREFS_NAME, Context.MODE_PRIVATE)
                .edit()
                .putBoolean(KEY_NATIVE_PUSH_ENABLED, enabled)
                .apply();
        if (!enabled) {
            // Stop native WS and cancel WorkManager polling — but only when the
            // floating window and the Live Updates chip are also disabled: both
            // consume the same native WS event stream, so either one keeps the
            // connection alive.
            if (!isFloatingWindowEnabled(context) && !isLiveUpdateEnabled(context)) {
                stopNativeEventWs(context);
            }
            cancelPendingEventsWork(context);
        }
        AppLog.i(TAG, "NativePush: set enabled=" + enabled);
    }

    /**
     * Check whether the desktop floating status window feature is enabled.
     * Defaults to false — this is an opt-in feature.
     */
    public static boolean isFloatingWindowEnabled(Context context) {
        return context.getSharedPreferences(PREFS_NAME, Context.MODE_PRIVATE)
                .getBoolean(KEY_FLOATING_WINDOW_ENABLED, false);
    }

    /**
     * Enable or disable the desktop floating status window feature.
     * Takes effect immediately when the service is running: enabling creates
     * the controller, disabling destroys it. Otherwise the change applies on
     * the next service creation.
     */
    public static void setFloatingWindowEnabled(Context context, boolean enabled) {
        context.getSharedPreferences(PREFS_NAME, Context.MODE_PRIVATE)
                .edit()
                .putBoolean(KEY_FLOATING_WINDOW_ENABLED, enabled)
                .apply();
        AppLog.i(TAG, "FloatingWindow: set enabled=" + enabled);
        BackgroundService svc = instance;
        if (svc != null && isRunning) {
            svc.syncFloatingController();
        }
    }

    /**
     * Check whether the h2 port-forward transport is enabled.
     *
     * <p>This is the single source of truth for the transport: the value is
     * persisted, so a cold start / {@code START_STICKY} restart keeps it, and
     * {@link #ensureConnection()} reads it at use time. An untouched install
     * gets {@link #DEFAULT_TUNNEL_TRANSPORT_H2} (h2); an explicit SSH choice
     * stays stored and wins.
     */
    public static boolean isTunnelTransportH2Enabled(Context context) {
        if (context == null) return DEFAULT_TUNNEL_TRANSPORT_H2;
        SharedPreferences prefs = context.getSharedPreferences(PREFS_NAME, Context.MODE_PRIVATE);
        // A stubbed/misbehaving context can hand back null; fall back to the
        // default, never a crash on a hot connect path.
        if (prefs == null) return DEFAULT_TUNNEL_TRANSPORT_H2;
        return prefs.getBoolean(KEY_TUNNEL_TRANSPORT_H2, DEFAULT_TUNNEL_TRANSPORT_H2);
    }

    /**
     * The transport the server reported on the last /api/ssh/info read
     * ({@code "ssh"} / {@code "h2"}), or {@code ""} when unknown. Read by the
     * WebView bridge so the settings and status rows show the server's value
     * rather than a stale local preference.
     */
    public static String getServerTransport() {
        return serverTransport;
    }

    /**
     * Which wire this connection attempt should use.
     *
     * <p>The server's {@code port_forward.transport} wins — it is the switch the
     * server actually enforces (with h2 nothing listens on the SSH port at all,
     * so dialling SSH would just fail). The local preference is consulted only
     * when the server could not be asked.
     */
    private boolean shouldUseH2() {
        if ("ssh".equals(serverTransport)) return false;
        if ("h2".equals(serverTransport)) return true;
        return isTunnelTransportH2Enabled(this);
    }

    /**
     * One-time move of every install onto the h2 transport.
     *
     * <p>The default changed for everyone, not just for fresh installs: an
     * install that explicitly picked SSH in an earlier build is moved over too.
     * The marker makes it a migration rather than a policy — an SSH choice made
     * afterwards is stored and honoured on the next start.
     *
     * <p>Called from {@code ClawBenchApp.onCreate()}, so it runs once per
     * process before any tunnel code reads the preference. Idempotent.
     */
    public static void migrateTunnelTransportToH2(Context context) {
        if (context == null) return;
        SharedPreferences prefs = context.getSharedPreferences(PREFS_NAME, Context.MODE_PRIVATE);
        if (prefs == null) return;
        if (prefs.getBoolean(KEY_TUNNEL_TRANSPORT_MIGRATED, false)) return;
        prefs.edit()
                .putBoolean(KEY_TUNNEL_TRANSPORT_H2, DEFAULT_TUNNEL_TRANSPORT_H2)
                .putBoolean(KEY_TUNNEL_TRANSPORT_MIGRATED, true)
                .apply();
        AppLog.i(TAG, "Tunnel: migrated transport preference to h2");
    }

    /**
     * Persist the h2 transport toggle.
     *
     * <p>Only writes the preference; the switch takes effect on the next
     * reconnect ({@code forceReconnectAsync}), mirroring the desktop client's
     * "takes effect on reconnect" behaviour. Deliberately does NOT tear down
     * the live transport.
     */
    public static void setTunnelTransportH2Enabled(Context context, boolean enabled) {
        context.getSharedPreferences(PREFS_NAME, Context.MODE_PRIVATE)
                .edit()
                .putBoolean(KEY_TUNNEL_TRANSPORT_H2, enabled)
                .apply();
        AppLog.i(TAG, "Tunnel: h2 transport enabled=" + enabled);
    }

    /**
     * Check whether the Android 16 Live Updates (promoted ongoing notification)
     * feature is enabled. Defaults to true — it is a core background status
     * surface, unlike the opt-in floating window.
     */
    public static boolean isLiveUpdateEnabled(Context context) {
        return context.getSharedPreferences(PREFS_NAME, Context.MODE_PRIVATE)
                .getBoolean(KEY_LIVE_UPDATE_ENABLED, true);
    }

    /**
     * Enable or disable the Android 16 Live Updates status chip.
     * Takes effect immediately when the service is running: enabling creates
     * the manager, disabling destroys it (which removes any visible chip).
     * Otherwise the change applies on the next service creation.
     */
    public static void setLiveUpdateEnabled(Context context, boolean enabled) {
        context.getSharedPreferences(PREFS_NAME, Context.MODE_PRIVATE)
                .edit()
                .putBoolean(KEY_LIVE_UPDATE_ENABLED, enabled)
                .apply();
        AppLog.i(TAG, "LiveUpdate: set enabled=" + enabled);
        BackgroundService svc = instance;
        if (svc != null && isRunning) {
            svc.syncLiveUpdateController();
        }
    }

    /**
     * Align the floating controller with the persisted enable flag.
     * Creates the controller when the feature is enabled (hidden while the
     * main activity is foreground), destroys it when disabled. Called from
     * onCreate() and whenever the toggle changes while the service is running.
     */
    private void syncFloatingController() {
        boolean enabled = isFloatingWindowEnabled(this);
        if (enabled && floatingController == null) {
            floatingController = new FloatingStatusController(this);
            // Panel session-row taps deep-link into the tapped session carrying
            // its project path (capsule taps always expand the panel).
            floatingController.setOnSessionClick((sid, projectPath) ->
                    MainActivity.launchFromFloatingWindow(sid, projectPath));
            // Every panel expand / event-while-expanded pulls a fresh overview.
            floatingController.setOverviewRequestListener(() -> {
                String serverUrl = getSharedPreferences(PREFS_NAME, MODE_PRIVATE)
                        .getString(KEY_SERVER_URL, "");
                if (!serverUrl.isEmpty()) {
                    networkExecutor.execute(() -> fetchOverviewSessions(serverUrl));
                }
            });
            // Only show the capsule while the app is in the background.
            if (MainActivity.isForeground) {
                floatingController.setAppForeground(true);
            }
            AppLog.i(TAG, "FloatingWindow: controller initialized");
        } else if (!enabled && floatingController != null) {
            floatingController.destroy();
            floatingController = null;
            AppLog.i(TAG, "FloatingWindow: controller destroyed (toggle off)");
        }
    }

    /**
     * Align the Live Updates manager with the persisted enable flag.
     * Creates the manager when the feature is enabled, destroys it (removing
     * any visible chip) when disabled. Called from onCreate() and whenever the
     * toggle changes while the service is running. Independent of the floating
     * window — either can be on while the other is off.
     */
    private void syncLiveUpdateController() {
        boolean enabled = isLiveUpdateEnabled(this);
        if (enabled && liveUpdateManager == null) {
            liveUpdateManager = new LiveUpdateManager(this);
            // Events alone cannot update unread; pull a fresh overview on each
            // session event so the chip stays current while backgrounded.
            liveUpdateManager.setOverviewRequestListener(() -> {
                String serverUrl = getSharedPreferences(PREFS_NAME, MODE_PRIVATE)
                        .getString(KEY_SERVER_URL, "");
                if (!serverUrl.isEmpty()) {
                    networkExecutor.execute(() -> fetchOverviewSessions(serverUrl));
                }
            });
            AppLog.i(TAG, "LiveUpdate: manager initialized");
        } else if (!enabled && liveUpdateManager != null) {
            liveUpdateManager.destroy();
            liveUpdateManager = null;
            AppLog.i(TAG, "LiveUpdate: manager destroyed (toggle off)");
        }
    }

    /**
     * Update the terminal session count (called from WebAppInterface JS bridge).
     * Updates the foreground notification to show the current terminal count.
     */
    public static void setTerminalSessionCount(int count) {
        terminalSessionCount = count;
        if (isRunning && instance != null) {
            instance.updateNotification(instance.totalPortCount(), null);
        }
    }

    /**
     * Update the WebView WeakReference from MainActivity.
     * Called when the Activity creates or recreates its WebView.
     * Using WeakReference ensures the Service doesn't prevent Activity GC
     * and avoids NPE when Activity is destroyed between null check and lambda execution.
     */
    public static void updateWebViewRef(android.webkit.WebView webView) {
        BackgroundService svc = instance;
        if (svc != null && !svc.isShuttingDown) {
            svc.webViewRef = webView != null ? new WeakReference<>(webView) : null;
        }
    }

    /**
     * Check whether the SSH tunnel is currently connected.
     * Can be called from any thread (used by WebAppInterface for JS bridge).
     * Returns false if the service is not running or the session is disconnected.
     */
    public static boolean isTunnelConnected() {
        // Access via static reference is inherently racy, but sufficient for
        // a health-check ping — worst case we return a stale value that gets
        // corrected on the next poll.
        if (!isRunning || instance == null) return false;
        boolean connected = instance.isSelectedTransportConnected();
        if (connected) {
            lastError = null;
        }
        return connected;
    }

    /**
     * Force-reconnect the SSH tunnel from an external caller (e.g. WebAppInterface).
     * Disconnects the current (possibly stale) session, then reconnects and
     * re-establishes all port forwards.
     * Blocks the calling thread until reconnection completes or times out.
     *
     * WARNING: Do NOT call this from the JavaBridge thread (JS @JavascriptInterface).
     * Use forceReconnectAsync() instead to avoid ANR.
     *
     * @param timeoutMs Maximum time to wait for reconnection (milliseconds)
     * @return true if reconnection succeeded, false if failed or timed out
     */
    public static boolean forceReconnect(long timeoutMs) {
        if (instance == null) return false;

        CountDownLatch latch = new CountDownLatch(1);
        AtomicBoolean result = new AtomicBoolean(false);

        instance.networkExecutor.execute(() -> {
            try {
                instance.intentionalDisconnect = false;
                instance.disconnectInternal();
                instance.ensureConnection();
                result.set(true);
                AppLog.i(TAG, "SSH: forceReconnect succeeded");
            } catch (Exception e) {
                lastError = e.getMessage();
                AppLog.e(TAG, "SSH: forceReconnect failed: " + e.getMessage(), e);
            } finally {
                latch.countDown();
            }
        });

        try {
            return latch.await(timeoutMs, TimeUnit.MILLISECONDS) && result.get();
        } catch (InterruptedException e) {
            Thread.currentThread().interrupt();
            return false;
        }
    }

    /**
     * Async version of forceReconnect — does NOT block the calling thread.
     * Calls the JS callback expression on the WebView UI thread when done.
     *
     * This is the safe version to call from @JavascriptInterface methods
     * (which run on the JavaBridge thread) to avoid blocking it and causing ANR.
     *
     * @param timeoutMs    Maximum time to wait for reconnection (milliseconds)
     * @param callbackJsExpr A JavaScript expression that, when called with (success),
     *                       invokes the callback. E.g. "window.__cb && window.__cb".
     *                       Must match pattern: [a-zA-Z_$][a-zA-Z0-9_$.& ]* (validated).
     */
    public static void forceReconnectAsync(long timeoutMs, String callbackJsExpr) {
        // Validate callback expression: only allow safe JS identifier patterns
        // (alphanumeric, dots, underscores, &&, spaces) — prevents JS injection
        if (callbackJsExpr != null && !callbackJsExpr.matches("^[a-zA-Z_$][a-zA-Z0-9_$.& ]*$")) {
            AppLog.w(TAG, "SSH: forceReconnectAsync: invalid callbackJsExpr, skipping callback");
            callbackJsExpr = null;
        }

        BackgroundService svc = instance; // volatile read, single snapshot
        if (svc == null) return;

        final boolean startAttempt;
        synchronized (svc.reconnectLock) {
            // Coalesce onto the attempt already running. The frontend polls while
            // the tunnel is down while one attempt can take up to 15s, so queueing
            // each call would grow the single-threaded executor without bound —
            // and every queued attempt re-takes the service lock, which is what
            // blocked the main thread long enough to ANR.
            if (callbackJsExpr != null) {
                svc.pendingReconnectCallbacks.add(callbackJsExpr);
            }
            startAttempt = !svc.reconnectInFlight;
            if (startAttempt) {
                svc.reconnectInFlight = true;
            }
        }
        if (!startAttempt) {
            AppLog.d(TAG, "SSH: forceReconnectAsync already in flight, coalescing");
            return;
        }

        try {
            svc.networkExecutor.execute(svc::runReconnectAttempt);
        } catch (RejectedExecutionException e) {
            // Executor already shut down (onDestroy). Release the flag and answer
            // the waiters with `false` instead of dropping them: an attempt that
            // was already accepted may have drained this set, so a silent clear
            // would leave them waiting for the frontend's 16s safety timeout.
            List<String> callbacks;
            synchronized (svc.reconnectLock) {
                svc.reconnectInFlight = false;
                callbacks = new ArrayList<>(svc.pendingReconnectCallbacks);
                svc.pendingReconnectCallbacks.clear();
            }
            for (String cb : callbacks) {
                svc.notifyReconnectCallback(cb, false);
            }
            AppLog.w(TAG, "SSH: forceReconnectAsync rejected, service shutting down", e);
        }
    }

    /**
     * Perform the coalesced reconnect attempt and fan the result out to every
     * callback that joined it. MUST run on {@code networkExecutor}.
     */
    private void runReconnectAttempt() {
        boolean success = false;
        List<String> callbacks;
        try {
            intentionalDisconnect = false;
            disconnectInternal();
            ensureConnection();
            success = true;
            AppLog.i(TAG, "SSH: forceReconnectAsync succeeded");
        } catch (Exception e) {
            if (isShutdownAbort(e)) {
                // Expected during teardown; not a connection failure and must not
                // overwrite the user-visible lastError.
                AppLog.i(TAG, "SSH: forceReconnectAsync aborted, service shutting down");
            } else {
                lastError = e.getMessage();
                AppLog.e(TAG, "SSH: forceReconnectAsync failed: " + e.getMessage(), e);
            }
        } finally {
            // `finally`, not "after the try": an Error from third-party code
            // (JSch/OkHttp) would otherwise leave the flag true for the life of
            // the service, coalescing every later call into an attempt that can
            // never run — a permanent tunnel outage.
            synchronized (reconnectLock) {
                // Clear the flag and take the callbacks in ONE critical section: a
                // caller that joins between the two would otherwise have its
                // callback dropped here and never fired, leaving the frontend
                // awaiting until its 16s safety timeout. Taking the flag down
                // first means such a caller starts a fresh attempt instead (and is
                // fanned out by it).
                reconnectInFlight = false;
                callbacks = new ArrayList<>(pendingReconnectCallbacks);
                pendingReconnectCallbacks.clear();
            }
        }
        for (String cb : callbacks) {
            notifyReconnectCallback(cb, success);
        }
    }

    /** Evaluate one reconnect callback expression on the WebView UI thread. */
    private void notifyReconnectCallback(String cbExpr, boolean success) {
        if (cbExpr == null || isShuttingDown) return;
        final WeakReference<android.webkit.WebView> webViewRefSnapshot = webViewRef;
        MainActivity activity = MainActivity.instance;
        if (activity == null || activity.isFinishing() || activity.isDestroyed()) return;
        activity.runOnUiThread(() -> {
            if (isShuttingDown) return;
            android.webkit.WebView webView = webViewRefSnapshot != null ? webViewRefSnapshot.get() : null;
            if (webView == null) return;
            try {
                webView.evaluateJavascript(cbExpr + "(" + success + ")", null);
            } catch (Exception e) {
                AppLog.d(TAG, "SSH: forceReconnectAsync callback failed", e);
            }
        });
    }

    /**
     * Get the last SSH connection error message.
     * Returns null if no error (tunnel connected or never attempted).
     * Can be called from any thread (used by WebAppInterface for JS bridge).
     */
    public static String getLastError() {
        return lastError;
    }

    /**
     * Classify an SSH error into a short, user-friendly error code.
     * Used by the JS bridge to provide localized error messages in the frontend.
     * Returns one of: "auth", "network", "server", "unknown", or null.
     */
    public static String getErrorType() {
        String err = lastError;
        if (err == null) return null;
        err = err.toLowerCase();
        if (err.contains("auth") || err.contains("password") || err.contains("permission")
                || err.contains("credential") || err.contains("denied")) {
            return "auth";
        }
        if (err.contains("timeout") || err.contains("refused") || err.contains("unreachable")
                || err.contains("no route") || err.contains("network")
                || err.contains("connection reset") || err.contains("broken pipe")
                || err.contains("eof") || err.contains("reset")) {
            return "network";
        }
        if (err.contains("host key") || err.contains("fingerprint")) {
            return "hostkey";
        }
        return "unknown";
    }

    /**
     * Start the port forward service and restore any persisted port forwards.
     *
     * The intent MUST carry RESTORE_PORTS: an action-less intent hits none of the
     * branches in onStartCommand(), so the SSH session is never re-established
     * while onCreate() has already repopulated forwardedPorts from prefs. The
     * service then satisfies neither stopSelf() condition (ports non-empty) nor
     * any work branch, and the foreground notification sits at
     * "后台服务即将停止" forever.
     */
    public static void start(Context context) {
        if (isRunning) return;
        Intent intent = new Intent(context, BackgroundService.class);
        intent.setAction("RESTORE_PORTS");
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.O) {
            context.startForegroundService(intent);
        } else {
            context.startService(intent);
        }
    }

    /**
     * Stop the port forward service and disconnect SSH.
     */
    public static void stop(Context context) {
        if (!isRunning) return;
        Intent intent = new Intent(context, BackgroundService.class);
        context.stopService(intent);
    }

    /**
     * Discard every forwarded port, in memory and in SharedPreferences.
     *
     * Called when the server reports zero enabled ports — the frontend knows
     * those forwards are gone, so nothing should be restored on the next cold
     * start. Without this, onDestroy() only prunes prefs when its own map is
     * already empty; a stop issued while ports are still mapped leaves the list
     * behind, and restoreBackgroundServiceIfNeeded() then resurrects a service
     * that can never connect (see start()).
     */
    public static void forgetForwardedPorts(Context context) {
        context.getSharedPreferences(PREFS_NAME, Context.MODE_PRIVATE)
                .edit()
                .remove(KEY_FORWARDED_PORTS)
                .remove(KEY_REVERSE_FORWARDED_PORTS)
                .apply();
        BackgroundService svc = instance;
        if (svc != null) {
            svc.forwardedPorts.clear();
            svc.reversePorts.clear();
            AppLog.i(TAG, "SSH: forgot all forwarded ports (memory + prefs)");
        } else {
            AppLog.i(TAG, "SSH: cleared forwarded ports from prefs (service not running)");
        }
    }

    /**
     * Save the SSH password to SharedPreferences.
     * Called from WebAppInterface when user logs in via WebView.
     */
    public static void setPassword(Context context, String password) {
        context.getSharedPreferences(PREFS_NAME, Context.MODE_PRIVATE)
                .edit()
                .putString(KEY_SSH_PASSWORD, password)
                .apply();
    }

    /**
     * Check whether battery optimization has already been requested.
     */
    public static boolean isBatteryOptRequested(Context context) {
        return context.getSharedPreferences(PREFS_NAME, Context.MODE_PRIVATE)
                .getBoolean(KEY_BATTERY_OPT_REQUESTED, false);
    }

    /**
     * Mark battery optimization as requested (so we don't ask again).
     */
    public static void setBatteryOptRequested(Context context) {
        context.getSharedPreferences(PREFS_NAME, Context.MODE_PRIVATE)
                .edit()
                .putBoolean(KEY_BATTERY_OPT_REQUESTED, true)
                .apply();
    }


    @Override
    public void onCreate() {
        super.onCreate();
        isRunning = true;
        instance = this;
        // The Activity (and its WebView) usually outlive this service: it is
        // stopped whenever no ports need forwarding and started again on the
        // next add. updateWebViewRef() only runs from the Activity's
        // setupWebView(), so without re-seeding here a RECREATED instance has a
        // null webViewRef forever — notifyPortForwardResult() then silently
        // skips dispatch, and the UI never learns the bind succeeded (the port
        // shows red until the user refreshes, even though it works).
        MainActivity activity = MainActivity.instance;
        if (activity != null && activity.webView != null) {
            webViewRef = new WeakReference<>(activity.webView);
        }
        jsch = new JSch();
        createNotificationChannel();
        // Neutral placeholder: restoreForwardedPorts() runs further down, so at
        // this point we genuinely cannot tell whether this service has work.
        // buildNotification(0, null) would fall through to "后台服务即将停止"
        // and flash a misleading "stopping" text on every cold start.
        startForegroundCompat(NOTIFICATION_ID, buildNotification(0, getString(R.string.notif_service_starting)));
        AppLog.logMemory(this, TAG, "BackgroundService.onCreate");

        // Initialize screen state from PowerManager (may be off if service restarts while screen is off)
        PowerManager pmInit = (PowerManager) getApplicationContext().getSystemService(Context.POWER_SERVICE);
        if (pmInit != null) {
            screenOn = pmInit.isInteractive();
            if (!screenOn) {
                screenOffTime = System.currentTimeMillis();
                sshScreenSuspended = true; // Start suspended if screen is already off
                AppLog.i(TAG, "SSH: service started while screen off, SSH suspended");
            }
        }

        // Register screen state receiver for adaptive WS ping + SSH suspend/resume
        IntentFilter screenFilter = new IntentFilter();
        screenFilter.addAction(Intent.ACTION_SCREEN_ON);
        screenFilter.addAction(Intent.ACTION_SCREEN_OFF);
        screenStateReceiver = new BroadcastReceiver() {
            @Override
            public void onReceive(Context context, Intent intent) {
                if (Intent.ACTION_SCREEN_ON.equals(intent.getAction())) {
                    screenOn = true;
                    screenOffTime = 0;
                    cancelPingRampUp();
                    // Restart WS ping loop with fast interval
                    if (nativeWsActive) {
                        startWsPingLoop();
                    }
                    // Resume the tunnel: reconnect if suspended and ports need
                    // forwarding. The transport is picked by ensureConnection()
                    // from the current preference, so this path serves SSH and
                    // h2 alike. Guard check runs inside networkExecutor to avoid
                    // reading sshScreenSuspended from the main thread (review C1).
                    if (!hasNoPorts() && !intentionalDisconnect) {
                        AppLog.i(TAG, "Tunnel: screen on, scheduling resume (ports=" + forwardedPorts.keySet() + ")");
                        networkExecutor.execute(() -> {
                            if (sshScreenSuspended && !intentionalDisconnect) {
                                sshScreenSuspended = false;
                                try {
                                    AppLog.i(TAG, "Tunnel: screen on, resuming tunnel");
                                    ensureConnection();
                                    updateNotification(forwardedPorts.size(), null);
                                } catch (Exception e) {
                                    if (isShutdownAbort(e)) {
                                        // Teardown raced the screen-on resume.
                                        // Writing lastError here would surface
                                        // "service is shutting down" as the
                                        // user-visible SSH error on the next
                                        // start (lastError is static).
                                        AppLog.i(TAG, "Tunnel: resume aborted, service shutting down");
                                    } else {
                                        lastError = e.getMessage();
                                        AppLog.w(TAG, "Tunnel: failed to resume on screen on: " + e.getMessage());
                                    }
                                }
                            }
                        });
                    } else {
                        sshScreenSuspended = false;
                    }
                } else if (Intent.ACTION_SCREEN_OFF.equals(intent.getAction())) {
                    screenOn = false;
                    screenOffTime = System.currentTimeMillis();
                    // Schedule ramp-up steps to increase ping interval gradually
                    schedulePingRampUp();
                    // Suspend the tunnel: disconnect to save battery.
                    // Guard check and disconnect run on networkExecutor for thread safety.
                    // Don't suspend if user intentionally disconnected (review I3).
                    //
                    // Both transports are suspended, exactly as SSH always was.
                    // h2c is the same kind of long-lived TCP session over the same
                    // radio, so leaving it connected would keep the WiFi/CPU
                    // awake and defeat the policy. `sshScreenSuspended` gates the
                    // reconnect monitor for whichever transport is selected (see
                    // the monitor loop), so one flag still suffices.
                    if (!hasNoPorts() && !intentionalDisconnect) {
                        AppLog.i(TAG, "Tunnel: screen off, scheduling suspend (ports=" + forwardedPorts.keySet() + ")");
                        networkExecutor.execute(() -> {
                            if (isTunnelTransportActive() && !intentionalDisconnect) {
                                suspendTunnelForScreenOff();
                            }
                        });
                    }
                }
            }
        };
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.UPSIDE_DOWN_CAKE) {
            registerReceiver(screenStateReceiver, screenFilter, Context.RECEIVER_NOT_EXPORTED);
        } else {
            registerReceiver(screenStateReceiver, screenFilter);
        }

        // Restore previously saved ports (from before Service was killed)
        restoreForwardedPorts();
        restoreReversePorts();

        // Initialize the desktop floating status window controller (opt-in feature).
        // Created here so it lives exactly as long as this Service instance.
        syncFloatingController();

        // Android 16 Live Updates: a promoted ongoing notification summarizing
        // running / pending-approval / unread session counts. Independent of
        // the floating window (separate opt-in toggle, on by default). Created
        // here so it lives exactly as long as this Service instance.
        syncLiveUpdateController();

        // NOTE: Do NOT call stopSelf() here even if forwardedPorts is empty!
        // The Service may have been started by startForegroundService(ADD_PORT)
        // and the ADD_PORT intent hasn't been delivered yet (onStartCommand comes
        // after onCreate). Calling stopSelf() here causes onDestroy →
        // networkExecutor.shutdownNow() which kills the addPortForward task
        // mid-flight with InterruptedIOException.
        // Instead, onStartCommand will stopSelf(startId) to cancel any pending
        // stop, and addPortForward will stopSelf() if it fails with no ports left.
    }

    /**
     * Suspend the tunnel because the screen turned off.
     *
     * <p>Both transports are suspended, exactly as SSH always was: h2c is the
     * same kind of long-lived TCP session over the same radio, so leaving it
     * connected would keep the WiFi/CPU awake and defeat the battery policy.
     * {@code sshScreenSuspended} gates the reconnect monitor for whichever
     * transport is selected, so one flag still suffices.
     *
     * <p>MUST run on {@code networkExecutor} (it performs network teardown).
     */
    void suspendTunnelForScreenOff() {
        sshScreenSuspended = true;
        AppLog.i(TAG, "Tunnel: screen off, suspending tunnel to save battery");
        stopConnectionMonitor();
        // Closes every local listener, cancels the h2 control stream and drops
        // the in-flight streams, as well as the SSH session.
        disconnectInternal();
        // NOTE: must call maybeRelease* AFTER disconnectInternal() because it
        // tears the session down, which makes maybeRelease* correctly evaluate
        // the transport as inactive.
        maybeReleaseWifiLock();
        maybeReleaseWakeLock();
        updateNotification(forwardedPorts.size(), null);
    }

    @Override
    public int onStartCommand(Intent intent, int flags, int startId) {
        // Always call startForeground when started via startForegroundService,
        // even if already running. Android requires startForeground() to be called
        // within 5 seconds of every startForegroundService() call — skipping it
        // when isRunning==true causes ForegroundServiceDidNotStartInTimeException.
        startForegroundCompat(NOTIFICATION_ID, buildCurrentNotification());
        if (!isRunning) {
            isRunning = true;
        }

        if (intent != null) {
            String action = intent.getAction();
            if ("ADD_PORT".equals(action)) {
                int localPort = intent.getIntExtra("localPort", 0);
                int targetPort = intent.getIntExtra("targetPort", localPort); // backward compat: default to localPort
                String host = intent.getStringExtra("host");
                if (host == null) host = "";
                if (localPort > 0) {
                    String finalHost = host;
                    networkExecutor.execute(() -> addPortForward(localPort, targetPort, finalHost));
                }
            } else if ("REMOVE_PORT".equals(action)) {
                int port = intent.getIntExtra("port", 0);
                if (port > 0) {
                    networkExecutor.execute(() -> removePortForward(port));
                }
            } else if ("ADD_REVERSE_PORT".equals(action)) {
                int serverPort = intent.getIntExtra("serverPort", 0);
                int targetPort = intent.getIntExtra("targetPort", 0);
                String host = intent.getStringExtra("host");
                if (host == null) host = "";
                if (serverPort > 0) {
                    String finalHost = host;
                    networkExecutor.execute(() -> addReversePortForward(serverPort, targetPort, finalHost));
                }
            } else if ("REMOVE_REVERSE_PORT".equals(action)) {
                int serverPort = intent.getIntExtra("serverPort", 0);
                if (serverPort > 0) {
                    networkExecutor.execute(() -> removeReversePortForward(serverPort));
                }
            } else if ("DISCONNECT".equals(action)) {
                networkExecutor.execute(this::disconnect);
            } else if ("RESTORE_PORTS".equals(action)) {
                // Explicit restore request — e.g. from Activity after configuration change
                // or from onTaskRemoved (app swiped from recents)
                networkExecutor.execute(this::restoreAndReconnect);
                // Also restore native WebSocket if it was active before task removal
                if (nativeWsNeeded) {
                    networkExecutor.execute(() -> {
                        String serverUrl = getSharedPreferences(PREFS_NAME, MODE_PRIVATE)
                                .getString(KEY_SERVER_URL, "");
                        if (!serverUrl.isEmpty()) {
                            startNativeEventWs(serverUrl);
                        }
                    });
                }
            } else if ("START_NATIVE_WS".equals(action)) {
                nativeWsNeeded = true;
                networkExecutor.execute(() -> {
                    String serverUrl = getSharedPreferences(PREFS_NAME, MODE_PRIVATE)
                            .getString(KEY_SERVER_URL, "");
                    if (!serverUrl.isEmpty()) {
                        startNativeEventWs(serverUrl);
                    }
                });
            } else if ("STOP_NATIVE_WS".equals(action)) {
                networkExecutor.execute(this::stopNativeEventWs);
            }
        } else {
            // START_STICKY restart: Android killed the service and recreated it with null intent.
            // onCreate() already restored port numbers into forwardedPorts via restoreForwardedPorts(),
            // but the SSH session was lost. Re-establish the tunnel now.
            if (!hasNoPorts()) {
                AppLog.i(TAG, "SSH: service restarted by START_STICKY, restoring " + totalPortCount() + " port forwards");
                networkExecutor.execute(this::restoreAndReconnect);
            }
            // Also restore native WS if it was active before the service was killed.
            // Without this, background push notifications are lost after Android kills the service.
            if (nativeWsNeeded) {
                AppLog.i(TAG, "NativeWS: service restarted by START_STICKY, restoring native WS");
                networkExecutor.execute(() -> {
                    String serverUrl = getSharedPreferences(PREFS_NAME, MODE_PRIVATE)
                            .getString(KEY_SERVER_URL, "");
                    if (!serverUrl.isEmpty()) {
                        startNativeEventWs(serverUrl);
                    }
                });
            }
        }

        // Decide whether to stop the idle service.
        // CRITICAL: When ADD_PORT is received, do NOT stop — the addPortForward task
        // has been submitted to networkExecutor but hasn't executed yet. It will put
        // the port into forwardedPorts and set up the SSH tunnel. Stopping now would
        // cause onDestroy → networkExecutor.shutdownNow() → InterruptedIOException.
        // addPortForward itself will call stopSelf() if it fails with no ports left.
        boolean hasAddPort = intent != null
                && ("ADD_PORT".equals(intent.getAction()) || "ADD_REVERSE_PORT".equals(intent.getAction()));
        boolean hasStartWs = intent != null && "START_NATIVE_WS".equals(intent.getAction());
        if (!hasAddPort && !hasStartWs && hasNoPorts() && !nativeWsNeeded) {
            AppLog.i(TAG, "SSH: no ports to forward and native WS not needed, stopping service");
            stopSelf();
        }

        return START_STICKY;
    }

    @Override
    public void onDestroy() {
        AppLog.i(TAG, "SSH: onDestroy called, ports=" + forwardedPorts.keySet()
                + ", sshSession=" + (sshSession != null ? "non-null" : "null")
                + ", intentionalDisconnect=" + intentionalDisconnect
                + ", nativeWsActive=" + nativeWsActive);
        // Mark as shutting down FIRST — prevents addPortForward and
        // notifyPortForwardResult from posting to UI thread or modifying
        // forwardedPorts during teardown. It also stops ensureConnection() from
        // starting a new session after the teardown below has run.
        isShuttingDown = true;
        intentionalDisconnect = true;
        // Unregister screen state receiver
        if (screenStateReceiver != null) {
            try { unregisterReceiver(screenStateReceiver); } catch (Exception ignored) {}
            screenStateReceiver = null;
        }
        cancelPingRampUp();
        stopNativeEventWs();
        if (floatingController != null) {
            floatingController.destroy();
            floatingController = null;
        }
        if (liveUpdateManager != null) {
            liveUpdateManager.destroy();
            liveUpdateManager = null;
        }
        // Cheap, lock-free cleanup: stopping the monitor only flips a flag and
        // interrupts a sleeping thread, and the power locks are released through
        // their own managers. None of it waits on the service object lock, so it
        // stays on the main thread (and must, so the monitor cannot re-arm
        // between here and the teardown).
        stopConnectionMonitor();
        releaseWifiLock();
        releaseWakeLock();
        // CRITICAL: the tunnel teardown must NOT run on the main thread.
        // disconnectInternal() is a synchronized method sharing the service
        // object lock with ensureConnection(), which performs Session.connect()
        // (15s timeout) and the /api/ssh/info read (5s + 5s) INSIDE that lock. With the
        // frontend's reconnect poll keeping a connect attempt in flight almost
        // continuously, calling it here blocked the main thread past Android's
        // 5s input dispatch timeout — the "应用无响应" ANR (the
        // ActivityThread.handleStopService → onDestroy frame in the trace).
        // Serialising it on networkExecutor both keeps the main thread free and
        // lets it run after (not during) any in-flight connect.
        scheduleTunnelDisconnect();
        isRunning = false;
        instance = null;

        // If there are no forwarded ports, clean up SharedPreferences
        // so the service won't be unnecessarily restored on next cold start.
        if (hasNoPorts()) {
            getSharedPreferences(PREFS_NAME, MODE_PRIVATE)
                    .edit()
                    .remove(KEY_FORWARDED_PORTS)
                    .remove(KEY_REVERSE_FORWARDED_PORTS)
                    .apply();
            AppLog.i(TAG, "SSH: cleaned up empty forwarded_ports from SharedPreferences");
        }

        stopForeground(true);
        super.onDestroy();
    }

    /**
     * Tear the tunnel down after the service is destroyed, without blocking the
     * main thread.
     *
     * <p>Runs on its own daemon thread rather than on {@code networkExecutor}:
     * the executor may hold a whole queue of reconnect attempts (each up to 15s),
     * and a teardown parked behind them would keep the old session and its local
     * listeners alive long enough for a restarted service to collide with them
     * (JSch reports the port as taken and the mapping silently moves to a
     * neighbour). A dedicated thread waits only for the one attempt that is
     * actually in flight, since that is what holds the lock.
     */
    private void scheduleTunnelDisconnect() {
        Thread t = new Thread(() -> {
            try {
                // Taking the monitor is what waits for an in-flight
                // Session.connect(). That wait is fine here — this thread is not
                // the main thread, which is the whole point of the change.
                boolean successorOwnsTunnel = instance != null && instance != this;
                disconnectInternal(!successorOwnsTunnel);
                AppLog.i(TAG, "SSH: tunnel disconnected after service destroy"
                        + (successorOwnsTunnel ? " (shared h2 tunnel left to successor)" : ""));
            } catch (Exception e) {
                AppLog.w(TAG, "SSH: tunnel disconnect after service destroy failed", e);
            }
        }, "SSH-Teardown");
        t.setDaemon(true);
        t.start();
    }

    @Override
    public void onTaskRemoved(Intent rootIntent) {
        // When the user swipes the app from recents, restart the service
        // so the SSH tunnel keeps running.
        Intent restartIntent = new Intent(this, BackgroundService.class);
        restartIntent.setAction("RESTORE_PORTS");
        PendingIntent pendingIntent = PendingIntent.getService(
                this, 1, restartIntent,
                PendingIntent.FLAG_ONE_SHOT | PendingIntent.FLAG_IMMUTABLE);
        AlarmManager alarmManager = (AlarmManager) getSystemService(Context.ALARM_SERVICE);
        if (alarmManager != null) {
            alarmManager.set(AlarmManager.ELAPSED_REALTIME_WAKEUP,
                    SystemClock.elapsedRealtime() + 1000, pendingIntent);
        }
        super.onTaskRemoved(rootIntent);
    }

    @Override
    public void onConfigurationChanged(android.content.res.Configuration newConfig) {
        super.onConfigurationChanged(newConfig);
        // The system locale changed: re-resolve floating-window strings so the
        // capsule/panel follow the system language immediately.
        refreshFloatingLocale();
    }

    /**
     * Re-render floating-window text after a language change (in-app switch via
     * setLanguage or a system locale change). Safe to call when the controller
     * is not running.
     */
    public void refreshFloatingLocale() {
        if (floatingController != null) {
            floatingController.onLocaleChanged();
        }
    }

    @Nullable
    @Override
    public IBinder onBind(Intent intent) {
        return null;
    }

    // --- Port list persistence ---

    /**
     * Move a forward's bookkeeping from the requested port to the one the
     * listener actually bound.
     *
     * <p>The transport moves to a free neighbour when the requested port is
     * occupied on this device; every local structure keyed by the port
     * ({@code forwardedPorts}, and the transport's own listener map) must follow
     * it, or {@code removeLocal}/{@code removeForwardedPort} would name a port
     * with no listener and leak the real one.
     *
     * <p>No-op when the port did not move, and when {@code oldPort} is no longer
     * present (a concurrent remove won).
     */
    private void reKeyForwardedPort(int oldPort, int newPort) {
        if (oldPort == newPort) return;
        // Guard the move: a transport that reports a nonsensical port (0, out of
        // range) must not corrupt the bookkeeping — the mapping stays keyed by
        // the requested port, which is at least addressable.
        if (newPort <= 0 || newPort > 65535) {
            AppLog.w(TAG, "SSH: ignoring invalid rebound port " + newPort + " for " + oldPort);
            return;
        }
        PortInfo info = forwardedPorts.remove(oldPort);
        if (info == null) return;
        forwardedPorts.put(newPort, info);
        saveForwardedPorts();
        AppLog.i(TAG, "SSH: re-keyed forwarded port " + oldPort + " -> " + newPort);
    }

    /**
     * Save the current forwarded ports set to SharedPreferences.
     * Format: "localPort:targetPort:host" or "localPort:targetPort" (when host is empty)
     * Backward compat for old format: "localPort" or "localPort:host" (targetPort assumed == localPort)
     */
    private void saveForwardedPorts() {
        Set<String> portStrings = new HashSet<>();
        for (Map.Entry<Integer, PortInfo> entry : forwardedPorts.entrySet()) {
            int localPort = entry.getKey();
            PortInfo info = entry.getValue();
            if (info.host.isEmpty()) {
                portStrings.add(localPort + ":" + info.targetPort);
            } else {
                portStrings.add(localPort + ":" + info.targetPort + ":" + info.host);
            }
        }
        getSharedPreferences(PREFS_NAME, MODE_PRIVATE)
                .edit()
                .putStringSet(KEY_FORWARDED_PORTS, portStrings)
                .apply();
    }

    /**
     * Save the reverse (ssh -R) forwards. Format: "serverPort:targetPort:host"
     * (host omitted when empty). A separate key so existing installs' forward
     * list is read unchanged.
     */
    private void saveReversePorts() {
        Set<String> portStrings = new HashSet<>();
        for (Map.Entry<Integer, PortInfo> entry : reversePorts.entrySet()) {
            int serverPort = entry.getKey();
            PortInfo info = entry.getValue();
            if (info.host.isEmpty()) {
                portStrings.add(serverPort + ":" + info.targetPort);
            } else {
                portStrings.add(serverPort + ":" + info.targetPort + ":" + info.host);
            }
        }
        getSharedPreferences(PREFS_NAME, MODE_PRIVATE)
                .edit()
                .putStringSet(KEY_REVERSE_FORWARDED_PORTS, portStrings)
                .apply();
    }

    /**
     * Restore reverse forwards from SharedPreferences (without connecting).
     * Absent on installs that predate reverse forwarding — that is not an error.
     */
    private void restoreReversePorts() {
        Set<String> portStrings = getSharedPreferences(PREFS_NAME, MODE_PRIVATE)
                .getStringSet(KEY_REVERSE_FORWARDED_PORTS, null);
        if (portStrings == null || portStrings.isEmpty()) {
            return;
        }
        for (String ps : portStrings) {
            try {
                String[] parts = ps.split(":", 3);
                int serverPort = Integer.parseInt(parts[0]);
                int targetPort;
                String host;
                if (parts.length >= 3) {
                    targetPort = Integer.parseInt(parts[1]);
                    host = parts[2];
                } else if (parts.length == 2) {
                    targetPort = Integer.parseInt(parts[1]);
                    host = "";
                } else {
                    targetPort = serverPort;
                    host = "";
                }
                reversePorts.put(serverPort, new PortInfo(targetPort, host, true));
            } catch (NumberFormatException e) {
                AppLog.w(TAG, "SSH: failed to parse saved reverse port entry: " + ps + ", skipping");
            }
        }
        AppLog.i(TAG, "SSH: restored " + reversePorts.size() + " reverse ports from prefs");
    }

    /**
     * Restore forwarded ports from SharedPreferences (without actually connecting).
     * The actual SSH connection and port forward setup happens when restoreAndReconnect() is called.
     *
     * Supports formats:
     * - New: "localPort:targetPort:host" or "localPort:targetPort"
     * - Legacy: "localPort:host" or "localPort" (targetPort assumed == localPort)
     */
    private void restoreForwardedPorts() {
        Set<String> portStrings = getSharedPreferences(PREFS_NAME, MODE_PRIVATE)
                .getStringSet(KEY_FORWARDED_PORTS, null);
        if (portStrings != null && !portStrings.isEmpty()) {
            for (String ps : portStrings) {
                try {
                    String[] parts = ps.split(":", 3);
                    int localPort = Integer.parseInt(parts[0]);
                    int targetPort;
                    String host;

                    if (parts.length >= 3) {
                        // New format: "localPort:targetPort:host"
                        targetPort = Integer.parseInt(parts[1]);
                        host = parts[2];
                    } else if (parts.length == 2) {
                        // Could be new format "localPort:targetPort" or legacy "localPort:host"
                        // If the second part is a number, it's "localPort:targetPort"
                        try {
                            targetPort = Integer.parseInt(parts[1]);
                            host = "";
                        } catch (NumberFormatException e) {
                            // Legacy format: "localPort:host" — targetPort == localPort
                            targetPort = localPort;
                            host = parts[1];
                        }
                    } else {
                        // Plain port number — targetPort == localPort
                        targetPort = localPort;
                        host = "";
                    }
                    forwardedPorts.put(localPort, new PortInfo(targetPort, host));
                } catch (NumberFormatException e) {
                    AppLog.w(TAG, "SSH: failed to parse saved port entry: " + ps + ", skipping");
                }
            }
            AppLog.i(TAG, "SSH: restored " + forwardedPorts.size() + " forwarded ports from prefs");
            updateNotification(forwardedPorts.size(), null);
        }
    }

    /**
     * Restore ports and reconnect SSH — called after START_STICKY restart.
     */
    private void restoreAndReconnect() {
        if (forwardedPorts.isEmpty()) {
            restoreForwardedPorts();
        }
        if (reversePorts.isEmpty()) {
            restoreReversePorts();
        }
        if (!forwardedPorts.isEmpty() || !reversePorts.isEmpty()) {
            if (!screenOn) {
                // Screen is off — don't reconnect SSH, defer until screen on
                AppLog.i(TAG, "SSH: screen is off, deferring reconnect until screen on");
                sshScreenSuspended = true;
                return;
            }
            try {
                ensureConnection();
                AppLog.i(TAG, "SSH: restored all port forwards after service restart");
            } catch (Exception e) {
                if (isShutdownAbort(e)) {
                    // A RESTORE_PORTS intent that drained after onDestroy(). Do
                    // NOT arm the monitor: it would resurrect a thread on a dead
                    // service and keep re-posting the foreground notification.
                    AppLog.i(TAG, "SSH: restore aborted, service shutting down");
                    return;
                }
                lastError = e.getMessage();
                AppLog.e(TAG, "SSH: failed to restore connection after service restart", e);
                // Start the monitor so the retry loop actually runs. It is
                // otherwise only started at the END of a successful
                // ensureConnection(), so on a first-attempt failure nothing
                // would ever retry and the service would sit with a non-empty
                // port list it can never forward.
                startConnectionMonitor();
            }
        }
    }

    // --- Connection monitor (auto-reconnect) ---

    /**
     * Start the connection monitor thread.
     * Periodically checks if the SSH session is still alive and triggers reconnect if not.
     */
    private void startConnectionMonitor() {
        if (monitorActive) return;
        // A connect that began before onDestroy() can finish after it and land
        // here. Arming the monitor then would resurrect a thread on a destroyed
        // service (it sleeps 15s first, so it also outlives the teardown) and it
        // keeps re-posting the foreground notification via updateNotification's
        // own guard being the only thing stopping it.
        if (isShuttingDown) return;
        monitorActive = true;

        connectionMonitor = new Thread(() -> {
            AppLog.i(TAG, "SSH: connection monitor started");
            while (monitorActive && !Thread.currentThread().isInterrupted()) {
                try {
                    Thread.sleep(MONITOR_CHECK_INTERVAL_MS);
                } catch (InterruptedException e) {
                    break;
                }

                if (!monitorActive || intentionalDisconnect) break;

                // Skip reconnect while SSH is suspended (screen off)
                if (sshScreenSuspended) continue;

                // Check if the selected transport's session is dead. The
                // preference is read per iteration because it can change while
                // the monitor runs; under h2 `sshSession` is always null, so
                // testing it alone would reconnect forever.
                if (!isSelectedTransportConnected()) {
                    if (hasNoPorts()) {
                        // No ports to maintain — don't bother reconnecting
                        AppLog.d(TAG, "SSH: session disconnected but no ports to forward, skipping reconnect");
                        continue;
                    }

                    AppLog.w(TAG, "SSH: session disconnected, starting auto-reconnect");
                    isReconnecting = true;
                    reconnectAttempt = 0;
                    updateNotification(forwardedPorts.size(),
                            getString(R.string.ssh_notification_reconnecting));

                    while (monitorActive && !intentionalDisconnect && !Thread.currentThread().isInterrupted()) {
                        reconnectAttempt++;
                        int delayIdx = Math.min(reconnectAttempt - 1, RECONNECT_DELAYS_MS.length - 1);
                        int delay = RECONNECT_DELAYS_MS[delayIdx];

                        // Wait before attempt (except first attempt)
                        if (reconnectAttempt > 1) {
                            int displayAttempt = Math.min(reconnectAttempt, 999);
                            updateNotification(forwardedPorts.size(),
                                    getString(R.string.notif_ssh_reconnecting_attempt, displayAttempt));
                            try {
                                Thread.sleep(delay);
                            } catch (InterruptedException e) {
                                break;
                            }
                        }

                        if (!monitorActive || intentionalDisconnect) break;

                        try {
                            AppLog.i(TAG, "SSH: auto-reconnect attempt #" + reconnectAttempt);
                            ensureConnection();
                            lastError = null;
                            AppLog.i(TAG, "SSH: auto-reconnect succeeded on attempt #" + reconnectAttempt);
                            isReconnecting = false;
                            reconnectAttempt = 0;
                            updateNotification(forwardedPorts.size(),
                                    getString(recoveringNotificationResId()));
                            // Clear the "recovered" status after 3 seconds
                            try {
                                Thread.sleep(3000);
                            } catch (InterruptedException e) {
                                break;
                            }
                            if (monitorActive && !isReconnecting) {
                                updateNotification(forwardedPorts.size(), null);
                            }
                            break; // Reconnected successfully
                        } catch (Exception e) {
                            lastError = e.getMessage();
                            AppLog.w(TAG, "SSH: auto-reconnect attempt #" + reconnectAttempt + " failed: " + e.getMessage());
                        }
                    }

                    if (isReconnecting) {
                        // Exhausted all attempts or monitor stopped
                        isReconnecting = false;
                        // Clean up stale port entries — they can't forward without SSH
                        if (!nativeWsNeeded && !nativeWsActive) {
                            cleanupStalePorts();
                        }
                    }
                }
            }
            AppLog.i(TAG, "SSH: connection monitor stopped");
        }, "SSH-ConnectionMonitor");

        connectionMonitor.setDaemon(true);
        connectionMonitor.start();
    }

    /**
     * Stop the connection monitor thread.
     */
    private void stopConnectionMonitor() {
        monitorActive = false;
        if (connectionMonitor != null) {
            connectionMonitor.interrupt();
            connectionMonitor = null;
        }
    }

    // --- WifiLock ---

    /**
     * Acquire a WifiLock to prevent WiFi from disconnecting while the SSH tunnel is active.
     */
    private void acquireWifiLock() {
        if (wifiLock != null && wifiLock.isHeld()) return;
        try {
            WifiManager wifiManager = (WifiManager) getApplicationContext().getSystemService(Context.WIFI_SERVICE);
            if (wifiManager != null) {
                // WIFI_MODE_FULL: sufficient for low-bandwidth WS event traffic.
                // Avoids WIFI_MODE_FULL_HIGH_PERF which prevents WiFi power save entirely.
                wifiLock = wifiManager.createWifiLock(WifiManager.WIFI_MODE_FULL, "ClawBench-SSH");
                wifiLock.setReferenceCounted(false);
                wifiLock.acquire();
                AppLog.i(TAG, "SSH: WifiLock acquired (WIFI_MODE_FULL)");
            }
        } catch (Exception e) {
            AppLog.w(TAG, "SSH: failed to acquire WifiLock", e);
        }
    }

    /**
     * Release the WifiLock.
     */
    private void releaseWifiLock() {
        if (wifiLock != null && wifiLock.isHeld()) {
            try {
                wifiLock.release();
                AppLog.i(TAG, "SSH: WifiLock released");
            } catch (Exception e) {
                AppLog.w(TAG, "SSH: failed to release WifiLock", e);
            }
            wifiLock = null;
        }
    }

    /**
     * Ensure the selected port-forward transport is established, and replay the
     * desired forwards onto it. MUST be called from a background thread.
     *
     * <p>The wire is chosen by {@link #shouldUseH2()}: the server's reported
     * transport, falling back to the local {@code tunnel_transport_h2_enabled}
     * preference only when the server cannot be asked. The server value is
     * re-read here (not cached across reconnects) so switching it takes effect
     * on the next attempt instead of after an app restart.
     */
    synchronized void ensureConnection() throws Exception {
        // Never open a session once the service is being destroyed. onDestroy()
        // no longer tears the tunnel down on the main thread (that was the ANR),
        // so a connect queued just before shutdown would otherwise run after the
        // teardown and leave a live session behind a dead service.
        if (isShuttingDown) {
            throw new ServiceShuttingDownException();
        }
        // Ask the server which wire it wants before dispatching — but only when
        // a (re)connect is actually needed: a live session already runs on the
        // transport chosen last time, and re-reading on every port add would put
        // a network round trip on the hot path for nothing. One read also
        // supplies the SSH port, so the SSH path does not need a second one.
        SshEndpoint endpoint = null;
        if (!isSelectedTransportConnected()) {
            SharedPreferences prefs = getSharedPreferences(PREFS_NAME, MODE_PRIVATE);
            String serverUrl = prefs.getString(KEY_SERVER_URL, "");
            Uri uri = serverUrl.isEmpty() ? null : Uri.parse(serverUrl);
            // `Uri.parse` can be unavailable (null) outside a real Android
            // runtime; treat that like an unreachable server and fall back to
            // the local preference rather than guessing a port.
            if (uri != null) {
                int httpPort = uri.getPort();
                if (httpPort < 0) httpPort = serverUrl.startsWith("https://") ? 443 : 80;
                endpoint = fetchSshEndpoint(serverUrl, httpPort);
                serverTransport = endpoint.transport;
            }
        }
        // The preference change takes effect on the next (re)connect, and that
        // reconnect must not leave the *previous* transport's session/listeners
        // alive: both would then forward the same ports at once. This is the
        // monitor's auto-reconnect path (it calls ensureConnection() directly,
        // without disconnectInternal()), so the teardown has to live here too —
        // forceReconnectAsync() is safe only because it happens to call
        // disconnectInternal() first.
        if (shouldUseH2()) {
            teardownSshIfAny();
            ensureH2Connection();
            return;
        }
        teardownH2IfAny();
        ensureSshConnection(endpoint);
    }

    /**
     * Establish (or reuse) the SSH session and replay the forwards. Split out of
     * {@link #ensureConnection} so the transport dispatcher above can choose it;
     * the body is the pre-tunnel implementation, unchanged.
     *
     * @param endpoint the /api/ssh/info answer already fetched by the dispatcher,
     *                 or null when it could not be read (server URL unset / the
     *                 request failed). Null means "ask again here" so the SSH
     *                 path keeps its own error reporting.
     */
    private void ensureSshConnection(SshEndpoint endpoint) throws Exception {
        // Clear suspended flag — if something is explicitly requesting a connection
        // (addPortForward, screen-on resume), the tunnel is needed.
        sshScreenSuspended = false;

        if (sshSession != null && sshSession.isConnected()) {
            AppLog.d(TAG, "SSH: ensureConnection: session already alive, skipping");
            activeTransport = sshTransport();
            return;
        }

        AppLog.i(TAG, "SSH: ensureConnection: session is " + (sshSession == null ? "null" : "disconnected") + ", connecting...");

        // Load server configuration from SharedPreferences
        SharedPreferences prefs = getSharedPreferences(PREFS_NAME, MODE_PRIVATE);
        String serverUrl = prefs.getString(KEY_SERVER_URL, "");
        if (serverUrl.isEmpty()) {
            throw new Exception("Server URL not configured");
        }

        // Parse server host and determine SSH port
        Uri uri = Uri.parse(serverUrl);
        serverHost = uri.getHost();
        int httpPort = uri.getPort();
        if (httpPort < 0) {
            httpPort = serverUrl.startsWith("https://") ? 443 : 80;
        }

        // Reuse the dispatcher's read when it has one; otherwise fetch here so
        // the SSH path still reports a useful error on its own.
        if (endpoint == null) endpoint = fetchSshEndpoint(serverUrl, httpPort);
        serverTransport = endpoint.transport;
        sshPort = endpoint.port;
        if (sshPort <= 0) {
            throw new Exception("Failed to get SSH port from server. Please check that SSH tunnel is enabled in server config.");
        }

        // Get password from SharedPreferences (set by WebAppInterface on login)
        password = prefs.getString(KEY_SSH_PASSWORD, "");
        if (password.isEmpty()) {
            throw new Exception("SSH password not configured. Please log in first.");
        }

        AppLog.i(TAG, "SSH: connecting to " + serverHost + ":" + sshPort);

        // Create SSH session
        sshSession = jsch.getSession("clawbench", serverHost, sshPort);
        AppLog.i(TAG, "SSH: sshSession created (was null), forwardedPorts=" + forwardedPorts.keySet());
        sshSession.setPassword(password);
        sshSession.setConfig("StrictHostKeyChecking", "no");
        sshSession.setConfig("PreferredAuthentications", "password");
        sshSession.setServerAliveInterval(30000); // 30s keep-alive
        sshSession.setServerAliveCountMax(3);
        sshSession.setTimeout(15000); // 15s connection timeout

        sshSession.connect(15000); // 15s connection timeout

        // Connection succeeded — clear any previous error
        lastError = null;
        // Route the port operations through the SSH adapter from here on. The
        // session itself stays owned by this class (see SshPortForwardTransport).
        activeTransport = sshTransport();

        AppLog.i(TAG, "SSH: connected to " + serverHost + ":" + sshPort);

        // Acquire WifiLock to prevent WiFi from being disabled
        acquireWifiLock();

        // Acquire WakeLock to prevent CPU from sleeping (keeps SSH keep-alive working)
        acquireWakeLock();

        // Re-establish any previously forwarded ports.
        // JSch setPortForwardingL is NOT idempotent — calling it on a port that's
        // already registered throws "PortForwardingL: local port ... is already registered".
        // This can happen if addPortForward added the port before we reconnected, or
        // if the session was briefly alive during a reconnect race. Catch and skip.
        //
        // For non-localhost targets, the SSH tunnel routes through the server-side
        // reverse proxy (127.0.0.1:{localPort}) instead of directly to the remote host.
        // The reverse proxy rewrites the Host header so the backend receives the
        // correct hostname instead of "localhost:port".
        int reEstablished = 0;
        // Ports that had to move to a free neighbour during the replay. Applied
        // after the loop: re-keying while iterating entrySet() would throw, and
        // the map is the only record of what to re-establish.
        java.util.List<int[]> rebound = new java.util.ArrayList<>();
        for (Map.Entry<Integer, PortInfo> entry : forwardedPorts.entrySet()) {
            int localPort = entry.getKey();
            PortInfo info = entry.getValue();
            String sshTargetHost;
            int sshTargetPort;
            if (info.isNonLocalhost()) {
                // Route through server-side reverse proxy for Host header rewriting
                sshTargetHost = "127.0.0.1";
                sshTargetPort = localPort;
            } else {
                sshTargetHost = info.host.isEmpty() ? "127.0.0.1" : info.host;
                sshTargetPort = info.targetPort;
            }
            try {
                int bound = activeTransport.addLocal(localPort, sshTargetPort, sshTargetHost);
                if (bound != localPort) rebound.add(new int[]{localPort, bound});
                reEstablished++;
                AppLog.i(TAG, "SSH: re-established port forward " + localPort + " -> " + sshTargetHost + ":" + sshTargetPort);
            } catch (Exception e) {
                AppLog.e(TAG, "SSH: failed to re-establish port forward " + localPort, e);
            }
        }
        for (int[] move : rebound) {
            reKeyForwardedPort(move[0], move[1]);
        }
        AppLog.i(TAG, "SSH: re-established " + reEstablished + "/" + forwardedPorts.size() + " port forwards");

        // Re-establish reverse (ssh -R) forwards. The server released its side of
        // every one when the previous connection dropped, so each must be
        // re-requested — skipping this would leave the server-side ports unbound
        // while the UI still showed the mappings as configured.
        int reverseReEstablished = 0;
        for (Map.Entry<Integer, PortInfo> entry : reversePorts.entrySet()) {
            int serverPort = entry.getKey();
            PortInfo info = entry.getValue();
            String targetHost = info.host.isEmpty() ? "127.0.0.1" : info.host;
            try {
                activeTransport.addReverse(serverPort, info.targetPort, targetHost);
                reverseReEstablished++;
                AppLog.i(TAG, "SSH: re-established reverse forward " + serverPort + " -> " + targetHost + ":" + info.targetPort);
            } catch (Exception e) {
                AppLog.e(TAG, "SSH: failed to re-establish reverse forward " + serverPort, e);
            }
        }
        if (!reversePorts.isEmpty()) {
            AppLog.i(TAG, "SSH: re-established " + reverseReEstablished + "/" + reversePorts.size() + " reverse forwards");
        }

        updateNotification(forwardedPorts.size() + reversePorts.size(), null);

        // Start connection monitor to detect future disconnects
        startConnectionMonitor();
    }

    /**
     * Tear down a live JSch session, if any, so switching to h2 cannot leave
     * both transports forwarding at once.
     *
     * <p>Idempotent and scoped: it touches only the SSH half (unlike
     * {@link #disconnectInternal()}, which closes h2 too). A no-op when no
     * session exists, so it is safe to call unconditionally before
     * {@code ensureH2Connection()}.
     */
    private void teardownSshIfAny() {
        if (sshSession == null) return;
        // Drop the -L/-R registrations before disconnecting: JSch's session
        // teardown does not always remove the server-side forwardings, and a
        // lingering setPortForwardingL listener on the server is exactly the
        // "two tunnels alive" bug this method exists to prevent.
        try {
            for (int port : new HashSet<>(forwardedPorts.keySet())) {
                try {
                    sshSession.delPortForwardingL(port);
                } catch (Exception ignored) {}
            }
            for (int serverPort : new HashSet<>(reversePorts.keySet())) {
                try {
                    sshSession.delPortForwardingR(serverPort);
                } catch (Exception ignored) {}
            }
            sshSession.disconnect();
            AppLog.i(TAG, "SSH: torn down on transport switch (forwarded=" + forwardedPorts.keySet()
                    + ", reverse=" + reversePorts.keySet() + ")");
        } catch (Exception e) {
            AppLog.e(TAG, "SSH: error tearing down session on transport switch", e);
        }
        sshSession = null;
        // The SSH adapter wraps sshSession and holds no resources of its own, so
        // it is only dropped when it was the live transport.
        //
        // Comparing the field (rather than `instanceof SshPortForwardTransport`)
        // is exact here: `sshTransport` is write-once — assigned only inside
        // sshTransport() and never reset — and activeTransport is only ever set
        // to that same instance, so "identity" and "is the SSH family" agree in
        // every reachable state. The lone degenerate case, both fields null,
        // re-nulls a null and is a no-op. The family check would add no safety
        // while coupling this to the concrete adapter class.
        if (activeTransport == sshTransport) {
            activeTransport = null;
        }
    }

    /**
     * Close the h2 transport, if one was ever built, so switching to SSH cannot
     * leave its local {@code ServerSocket} listeners bound.
     *
     * <p>Idempotent and scoped to the h2 half. A lingering h2 listener would
     * make the SSH side's {@code setPortForwardingL} fail to bind the same
     * port, so the mapping would be dropped from {@code forwardedPorts} while
     * the h2 listener kept forwarding it — the UI would claim the port was
     * removed.
     */
    private void teardownH2IfAny() {
        H2PortForwardTransport h2 = h2PortForwardTransport;
        if (h2 == null) return;
        // Mirror teardownSshIfAny: the close is best-effort and the field
        // cleanup below must run even when it throws. Leaving the transport
        // referenced (and activeTransport pointing at it) would strand the
        // caller in a half-torn state: ensureConnection() would propagate the
        // throw instead of reaching ensureSshConnection(), so the switch to SSH
        // silently never happens. Today's H2PortForwardTransport.close() does
        // not throw, but the SSH half already guarantees this, and the two
        // helpers should be symmetric.
        try {
            h2.close();
        } catch (Exception e) {
            AppLog.e(TAG, "H2: error closing transport on transport switch", e);
        }
        h2PortForwardTransport = null;
        if (activeTransport == h2) {
            activeTransport = null;
        }
        AppLog.i(TAG, "H2: torn down on transport switch");
    }

    /**
     * Establish (or reuse) the h2 tunnel session and replay the forwards onto
     * it. MUST be called from a background thread.
     *
     * <p>h2 owns the local listeners, so unlike SSH a reconnect does not need
     * the -L forwards re-requested from the server: {@code addLocal} re-binds
     * any listener the previous session lost. A listener that survived (it is
     * independent of the h2 connection) is reused, which is why {@code addLocal}
     * is idempotent.
     *
     * <p>Reverse forwards are re-bound on the control stream: the previous
     * session's server-side listeners died with it, so every desired mapping
     * has to be re-requested.
     */
    private void ensureH2Connection() throws Exception {
        sshScreenSuspended = false;

        TunnelStream tunnel = tunnelStream();
        if (tunnel.isConnected()) {
            AppLog.d(TAG, "H2: ensureConnection: session already alive, skipping");
            activeTransport = h2Transport();
            replayForwardedPortsOnActiveTransport();
            replayReversePortsOnActiveTransport();
            return;
        }

        SharedPreferences prefs = getSharedPreferences(PREFS_NAME, MODE_PRIVATE);
        String serverUrl = prefs.getString(KEY_SERVER_URL, "");
        if (serverUrl.isEmpty()) {
            throw new Exception("Server URL not configured");
        }

        AppLog.i(TAG, "H2: ensureConnection: connecting to " + serverUrl);
        TransportKind kind = tunnel.connect(serverUrl, lastH2Kind);
        if (kind == null) {
            String reason = tunnel.getLastError();
            throw new Exception(reason == null || reason.isEmpty()
                    ? "Failed to establish h2 tunnel" : reason);
        }
        lastH2Kind = kind;
        lastError = null;
        AppLog.i(TAG, "H2: connected via " + kind.wireName() + " to " + serverUrl);

        acquireWifiLock();
        acquireWakeLock();

        activeTransport = h2Transport();
        replayForwardedPortsOnActiveTransport();
        replayReversePortsOnActiveTransport();

        updateNotification(forwardedPorts.size() + reversePorts.size(), null);
        startConnectionMonitor();
    }

    /**
     * Re-bind every desired reverse forward on {@link #activeTransport}.
     *
     * <p>Mirrors the SSH replay: a reconnect drops the previous session's
     * server-side listeners, so each mapping is requested again. Failures are
     * logged, not fatal — one refused port must not cost the others, and the
     * mapping stays in {@code reversePorts} so the next reconnect retries it.
     */
    private void replayReversePortsOnActiveTransport() {
        int reEstablished = 0;
        for (Map.Entry<Integer, PortInfo> entry : reversePorts.entrySet()) {
            int serverPort = entry.getKey();
            PortInfo info = entry.getValue();
            String targetHost = info.host.isEmpty() ? "127.0.0.1" : info.host;
            try {
                activeTransport.addReverse(serverPort, info.targetPort, targetHost);
                reEstablished++;
                AppLog.i(TAG, "Tunnel: re-established reverse forward " + serverPort
                        + " -> " + targetHost + ":" + info.targetPort);
            } catch (Exception e) {
                AppLog.e(TAG, "Tunnel: failed to re-establish reverse forward " + serverPort, e);
            }
        }
        if (!reversePorts.isEmpty()) {
            AppLog.i(TAG, "Tunnel: re-established " + reEstablished + "/" + reversePorts.size()
                    + " reverse forwards");
        }
    }

    /**
     * Re-bind every desired local forward on {@link #activeTransport}. Shared by
     * the SSH and h2 connect paths so the target-resolution rule (non-localhost
     * targets route through the server-side reverse proxy) lives in exactly one
     * place.
     */
    private void replayForwardedPortsOnActiveTransport() {
        int reEstablished = 0;
        // Re-key after the loop (see the SSH replay above for why).
        java.util.List<int[]> rebound = new java.util.ArrayList<>();
        for (Map.Entry<Integer, PortInfo> entry : forwardedPorts.entrySet()) {
            int localPort = entry.getKey();
            PortInfo info = entry.getValue();
            try {
                int bound = activeTransport.addLocal(localPort, resolveForwardTargetPort(localPort, info),
                        resolveForwardTargetHost(info));
                if (bound != localPort) rebound.add(new int[]{localPort, bound});
                reEstablished++;
            } catch (Exception e) {
                AppLog.e(TAG, "Tunnel: failed to re-establish port forward " + localPort, e);
            }
        }
        for (int[] move : rebound) {
            reKeyForwardedPort(move[0], move[1]);
        }
        if (!forwardedPorts.isEmpty()) {
            AppLog.i(TAG, "Tunnel: re-established " + reEstablished + "/" + forwardedPorts.size() + " port forwards");
        }
    }

    /**
     * Resolve a forward's server-side target host.
     *
     * <p>A non-localhost target is reached through the server-side reverse proxy
     * listening on {@code 127.0.0.1:{localPort}}, which rewrites the Host header
     * — the tunnel is TCP-level and cannot. Localhost targets go straight to
     * {@code host}.
     */
    private String resolveForwardTargetHost(PortInfo info) {
        if (info.isNonLocalhost()) return "127.0.0.1";
        return info.host.isEmpty() ? "127.0.0.1" : info.host;
    }

    /** The port paired with {@link #resolveForwardTargetHost}. */
    private int resolveForwardTargetPort(int localPort, PortInfo info) {
        if (info.isNonLocalhost()) return localPort;
        return info.targetPort;
    }

    /** The SSH adapter, wrapping the session this class owns. */
    private PortForwardTransport sshTransport() {
        PortForwardTransport current = sshTransport;
        if (current == null) {
            current = new SshPortForwardTransport(
                    () -> sshSession,
                    this::testLocalPort);
            sshTransport = current;
        }
        return current;
    }

    /** The h2 adapter, holding the local listeners and their stream pumps. */
    private H2PortForwardTransport h2PortForwardTransport() {
        H2PortForwardTransport current = h2PortForwardTransport;
        if (current == null) {
            current = new H2PortForwardTransport(this::tunnelStream);
            h2PortForwardTransport = current;
        }
        return current;
    }

    /**
     * The h2 port-forward transport as the port operations see it.
     *
     * <p>Production returns the real adapter ({@link #h2PortForwardTransport()});
     * a unit test can substitute a fake so the routing is observable without
     * opening a real local {@code ServerSocket}.
     */
    private PortForwardTransport h2Transport() {
        PortForwardTransport override = h2TransportOverride;
        return override != null ? override : h2PortForwardTransport();
    }

    /**
     * The {@link TunnelStream} the h2 adapter and the health checks use.
     *
     * <p>Delegates to the process-wide {@link TunnelStreams} singleton in
     * production; overridable so a unit test can drive the h2 transport without
     * a real h2 session (and without the shared client the singleton would
     * build).
     */
    TunnelStream tunnelStream() {
        TunnelStream override = tunnelStreamOverride;
        return override != null ? override : TunnelStreams.get();
    }

    /**
     * The transport the port operations should route through, creating the
     * session if needed. Kept separate from {@link #ensureConnection} because
     * {@code removePortForward} must NOT trigger a reconnect just to delete a
     * mapping.
     */
    private PortForwardTransport transportForPortOps() {
        PortForwardTransport current = activeTransport;
        if (current != null) return current;
        // No session is live yet. Which transport a port operation should be
        // issued against is decided by the same predicate the dispatcher uses
        // (server value, else the local preference) — NOT by "SSH is the only
        // one that can be live without activeTransport": under h2 the adapter
        // still has to release listeners and unbind after a disconnect, and
        // routing those through JSch would silently skip them.
        return shouldUseH2() ? h2Transport() : sshTransport();
    }

    /**
     * The transport <em>family</em> carrying the live tunnel ({@code "h2"}), or
     * {@code ""} when there is none.
     *
     * <p>This is deliberately not the wire kind. {@link TransportKind} only
     * distinguishes {@code "tls"} from {@code "h2c"}, but both are h2, and the
     * frontend's whitelist is {@code ['ssh', 'h2', 'both']} — reporting a raw
     * wire name makes it fall back to the preference, so h2 could never be
     * displayed. Normalising here keeps Android's value domain aligned with the
     * desktop client's {@code getActiveTransport()} ({@code 'ssh' | 'h2'}).
     *
     * <p>An empty string means "no live tunnel", which the frontend relies on to
     * fall back to {@link #getTunnelTransport()}; SSH never reaches this method
     * with a live session because there is no SSH {@link TransportKind}.
     *
     * <p>Reads {@link TunnelStreams#peek()} rather than {@code get()} so a
     * status query on an SSH install does not build an unused h2 transport.
     */
    public static String getActiveTunnelTransport() {
        // Prefer the live instance's view (which may carry a test override),
        // then fall back to the shared singleton without building it.
        BackgroundService current = instance;
        TunnelStream tunnel = current != null && current.tunnelStreamOverride != null
                ? current.tunnelStreamOverride
                : TunnelStreams.peek();
        if (tunnel == null || !tunnel.isConnected()) return "";
        TransportKind kind = tunnel.getKind();
        if (kind == null) return "";
        // TransportKind has no SSH value: TLS("tls") and H2C("h2c") are both h2
        // wires, so the transport family is always "h2" here.
        return "h2";
    }

    /**
     * The "tunnel reconnected" notification string for the transport that just
     * came back up.
     *
     * <p>Unlike the reconnect-progress strings, this one fires only after
     * {@link #ensureConnection()} succeeded, so {@link #getActiveTunnelTransport()}
     * can name the kind: a non-empty value is h2, an empty one is SSH (SSH has no
     * wire {@link TransportKind}, so it never reports one). Extracted from the
     * reconnect loop so the selection is unit-testable by resource id — the loop
     * itself can only be exercised by driving the whole monitor.
     */
    @androidx.annotation.VisibleForTesting
    static int recoveringNotificationResId() {
        return getActiveTunnelTransport().isEmpty()
                ? R.string.ssh_notification_recovering
                : R.string.h2_notification_recovering;
    }

    /**
     * True when the selected transport (server value, else the local
     * preference) has a live session.
     *
     * <p>The selection decides what "connected" means: under h2 there is no
     * JSch session at all, so testing {@code sshSession} alone would report the
     * tunnel down forever. Uses {@link TunnelStreams#peek()} so an SSH install
     * never builds an unused h2 transport just to answer a health check.
     */
    private boolean isSelectedTransportConnected() {
        if (shouldUseH2()) {
            return tunnelStream().isConnected();
        }
        return sshSession != null && sshSession.isConnected();
    }

    /**
     * Add a local port forward through the SSH tunnel.
     * Creates: 127.0.0.1:{localPort} on device → {host}:{targetPort} on server
     *
     * Simplified flow:
     * 1. Add to forwardedPorts map
     * 2. Ensure SSH session is connected (reconnect if needed)
     * 3. Call setPortForwardingL for THIS port only — if ensureConnection just
     *    reconnected, the port was already set up in the re-establish loop, so
     *    setPortForwardingL will throw "already registered" — catch and ignore.
     * 4. Notify frontend via clawbench-port-forward-result CustomEvent.
     *
     * No more wasSessionAlive dance — just always try setPortForwardingL and
     * treat "already registered" as success.
     *
     * MUST be called from a background thread (network I/O).
     */
    private synchronized void addPortForward(int localPort, int targetPort, String host) {
        // Skip if service is being destroyed — avoid race with onDestroy
        if (isShuttingDown) {
            AppLog.w(TAG, "SSH: addPortForward skipped, service shutting down");
            return;
        }
        // Validate before touching any state or the transport, mirroring
        // addReversePortForward. Port 0 is rejected explicitly: the h2 path's
        // ServerSocket.bind(0) *succeeds* on a random port, so the forward would
        // report success while nobody knows which port it landed on and the
        // listener would leak for the life of the process. Out-of-range values
        // would otherwise reach bind() as an unchecked IllegalArgumentException.
        if (localPort <= 0 || localPort > 65535 || targetPort <= 0 || targetPort > 65535) {
            AppLog.w(TAG, "SSH: addPortForward invalid ports: local=" + localPort + ", target=" + targetPort);
            notifyPortForwardResult(localPort, false);
            return;
        }

        boolean alreadyInSet = forwardedPorts.containsKey(localPort);

        AppLog.i(TAG, "SSH: addPortForward ENTER: localPort=" + localPort + ", targetPort=" + targetPort + ", host=" + host
                + ", alreadyInSet=" + alreadyInSet
                + ", sessionAlive=" + (sshSession != null && sshSession.isConnected())
                + ", sessionNull=" + (sshSession == null)
                + ", forwardedPorts=" + forwardedPorts.keySet());
        AppLog.logMemory(this, TAG, "addPortForward");

        if (alreadyInSet && transportForPortOps().isConnected()) {
            // Port is tracked and the transport is alive — verify the port is
            // actually reachable before reporting success.
            boolean reachable = transportForPortOps().isLocalReachable(localPort);
            AppLog.i(TAG, "SSH: addPortForward fast-path: port " + localPort + " alreadyInSet, sessionAlive, reachable=" + reachable);
            if (reachable) {
                notifyPortForwardResult(localPort, true);
                return;
            }
            // Port not reachable — fall through to re-register.
            AppLog.w(TAG, "SSH: port " + localPort + " in set and session alive but NOT reachable, re-registering");
            try {
                transportForPortOps().removeLocal(localPort);
            } catch (Exception e) {
                AppLog.d(TAG, "SSH: delPortForwardingL for " + localPort + " failed: " + e.getMessage());
            }
            forwardedPorts.remove(localPort);
            alreadyInSet = false;
        }

        // Add to forwardedPorts BEFORE ensureConnection so that if ensureConnection
        // triggers a reconnect, the port will be included in the re-establish loop.
        if (!alreadyInSet) {
            forwardedPorts.put(localPort, new PortInfo(targetPort, host));
            saveForwardedPorts();
        }

        boolean success = false;
        // The port the listener actually bound. Equals `localPort` unless that
        // port was taken on this device, in which case the transport moved to a
        // free neighbour and the bookkeeping (and the server registry) must
        // follow it — otherwise the UI URL and the server's key would point at a
        // port nothing listens on.
        int boundLocalPort = localPort;
        try {
            ensureConnection();

            // Determine tunnel routing: for non-localhost targets, route through
            // the server-side reverse proxy (which rewrites the Host header) instead
            // of connecting directly to the remote host.
            PortInfo info = forwardedPorts.get(localPort);
            String sshTargetHost;
            int sshTargetPort;
            if (info != null && info.isNonLocalhost()) {
                sshTargetHost = "127.0.0.1";
                sshTargetPort = localPort;
            } else {
                sshTargetHost = (host == null || host.isEmpty()) ? "127.0.0.1" : host;
                sshTargetPort = targetPort;
            }

            // Always try to add. If ensureConnection just reconnected, the port
            // was already set up in the re-establish loop and this is a no-op
            // (the SSH adapter treats "already registered" as success).
            PortForwardTransport transport = transportForPortOps();
            boundLocalPort = transport.addLocal(localPort, sshTargetPort, sshTargetHost);
            AppLog.i(TAG, "SSH: setPortForwardingL succeeded for localhost:" + boundLocalPort + " → " + sshTargetHost + ":" + sshTargetPort);

            if (boundLocalPort != localPort) {
                // Re-key to the bound port. For a non-localhost target the tunnel
                // target IS the local port (it names the server's reverse proxy),
                // so that proxy must be told about the move as well — handled by
                // the frontend's rebind call; here we only keep this service's own
                // maps consistent so removeLocal/rebuild use the right key.
                reKeyForwardedPort(localPort, boundLocalPort);
            }

            // Verify the port is actually reachable before reporting success.
            boolean reachable = transport.isLocalReachable(boundLocalPort);
            AppLog.i(TAG, "SSH: addPortForward testLocalPort(" + boundLocalPort + ") = " + reachable);
            if (reachable) {
                AppLog.i(TAG, "SSH: port forward ready and verified: localhost:" + boundLocalPort + " → " + sshTargetHost + ":" + sshTargetPort);
                success = true;
            } else {
                // Port registered but not reachable yet — wait briefly and retry.
                AppLog.w(TAG, "SSH: port " + boundLocalPort + " registered but not immediately reachable, waiting...");
                for (int i = 0; i < 10; i++) {
                    try { Thread.sleep(200); } catch (InterruptedException ie) { break; }
                    if (transport.isLocalReachable(boundLocalPort)) {
                        AppLog.i(TAG, "SSH: port forward ready after " + ((i+1)*200) + "ms: localhost:" + boundLocalPort);
                        success = true;
                        break;
                    }
                }
                if (!success) {
                    AppLog.e(TAG, "SSH: port " + boundLocalPort + " still not reachable after 2s, reporting failure");
                }
            }

            if (success) {
                updateNotification(forwardedPorts.size(), null);
            }
        } catch (Exception e) {
            if (isShutdownAbort(e)) {
                // The service is going away: keep the mapping in memory AND in
                // prefs (it is still what the user wants on the next start) and
                // report nothing. Deleting it here would silently drop a mapping
                // the frontend has already persisted on the server, and the
                // failure notification is suppressed by isShuttingDown anyway —
                // the user would just see a 25s "unreachable" watchdog timeout.
                AppLog.i(TAG, "SSH: addPortForward aborted, service shutting down");
                return;
            }
            lastError = e.getMessage();
            AppLog.e(TAG, "SSH: failed to add port forward for " + localPort, e);
            // Do NOT disconnectInternal — a single port forward failure should not
            // tear down the entire SSH session (other ports may be working fine).
            // Just remove this port from the map so it's not retried endlessly.
            forwardedPorts.remove(localPort);
            forwardedPorts.remove(boundLocalPort);
            saveForwardedPorts();
        }

        AppLog.i(TAG, "SSH: addPortForward EXIT: localPort=" + localPort + ", bound=" + boundLocalPort + ", success=" + success);
        notifyPortForwardResult(boundLocalPort, success, localPort, success ? null : "unreachable");

        // If addPortForward failed and no ports remain, stop the service.
        // (This replaces the eager stopSelf in onCreate which caused race conditions.)
        if (!success && hasNoPorts() && !nativeWsNeeded) {
            AppLog.i(TAG, "SSH: no ports remaining after failed addPortForward, stopping service");
            stopSelf();
        }
    }

    /**
     * Test whether a local port is reachable (ServerSocket bound and accepting).
     * Uses a short 300ms timeout — localhost connections should be near-instant.
     */
    private boolean testLocalPort(int port) {
        try (java.net.Socket socket = new java.net.Socket()) {
            socket.connect(new java.net.InetSocketAddress("127.0.0.1", port), 300);
            return true;
        } catch (Exception e) {
            return false;
        }
    }

    /**
     * Notify the frontend that a port forward attempt has completed.
     * Dispatches a 'clawbench-port-forward-result' CustomEvent on the WebView,
     * following the same pattern as clawbench-open-session, clawbench-push-registered, etc.
     *
     * <p>{@code localPort} is the port the listener ACTUALLY bound, which differs
     * from {@code requestedLocalPort} when that port was occupied on this device.
     * The frontend uses the pair to re-key the server registry (so DELETE/PUT/
     * enable and the UI URL follow the move) and to show the "port changed"
     * notice. {@code reason} is {@code "conflict"} when no free port could be
     * bound at all, so the UI can show port-specific copy instead of the
     * misleading "check the service is running".
     *
     * Safety measures:
     * - Uses WeakReference<WebView> to avoid NPE when Activity is destroyed
     * - Checks Activity.isDestroyed() / isFinishing() before evaluateJavascript
     * - JSON-encodes the detail argument to prevent JS injection
     * - Skips notification during service shutdown (isShuttingDown)
     */
    private void notifyPortForwardResult(int localPort, boolean success) {
        // Callers with no distinct requested port (reverse forwards, early
        // validation failures): the bound port equals the requested one, and a
        // plain failure keeps the generic copy.
        notifyPortForwardResult(localPort, success, localPort, success ? null : "unreachable");
    }

    private void notifyPortForwardResult(int localPort, boolean success, int requestedLocalPort, String reason) {
        // Skip all WebView interactions during service shutdown
        if (isShuttingDown) return;

        // Use WeakReference to avoid NPE when Activity is destroyed between
        // the null check and the runOnUiThread lambda execution.
        final MainActivity activity = MainActivity.instance;
        if (activity == null) return;

        // Check if Activity is already finishing/destroyed before posting to UI thread
        if (activity.isFinishing() || activity.isDestroyed()) return;

        try {
            org.json.JSONObject detail = new org.json.JSONObject();
            detail.put("localPort", localPort);
            detail.put("requestedLocalPort", requestedLocalPort);
            detail.put("success", success);
            if (reason != null) detail.put("reason", reason);
            // JSON-encode the entire detail string to prevent JS injection.
            // JSONObject.toString() can contain unescaped characters that break JS syntax
            // when interpolated directly into a template string.
            final String jsArg = org.json.JSONObject.quote(detail.toString());
            final WeakReference<android.webkit.WebView> ref = webViewRef;

            activity.runOnUiThread(() -> {
                // Re-check Activity lifecycle state — it may have been destroyed
                // between the outer check and the lambda execution.
                if (isShuttingDown) return;
                MainActivity act = MainActivity.instance;
                if (act == null || act.isFinishing() || act.isDestroyed()) return;

                // Keep Activity's forwardedPorts map in sync with the Service's.
                // On failure drop the port; on success move the entry when the
                // listener had to bind a different port.
                if (!success) {
                    act.forwardedPorts.remove(localPort);
                } else if (localPort != requestedLocalPort) {
                    String host = act.forwardedPorts.remove(requestedLocalPort);
                    act.forwardedPorts.put(localPort, host != null ? host : "");
                }

                // Use WeakReference to safely access WebView
                android.webkit.WebView webView = ref != null ? ref.get() : null;
                if (webView != null) {
                    try {
                        // jsArg is already JSON-quoted (includes surrounding quotes),
                        // so it's a valid JS string literal — no injection risk.
                        webView.evaluateJavascript(
                            "window.dispatchEvent(new CustomEvent('clawbench-port-forward-result', { detail: JSON.parse(" + jsArg + ") }))",
                            null
                        );
                    } catch (Exception e) {
                        // WebView may throw if called after Activity destruction
                        // (e.g., CalledFromWrongThreadException or NPE on destroyed WebView)
                        AppLog.d(TAG, "SSH: evaluateJavascript failed (WebView likely destroyed)", e);
                    }
                }
            });
        } catch (Exception e) {
            AppLog.e(TAG, "SSH: failed to notify port forward result", e);
        }
    }

    /**
     * Remove a local port forward.
     */
    synchronized void removePortForward(int port) {
        if (!forwardedPorts.containsKey(port)) {
            return;
        }

        AppLog.i(TAG, "SSH: removePortForward ENTER: port=" + port
                + ", sessionAlive=" + (sshSession != null && sshSession.isConnected())
                + ", remainingPortsBefore=" + (forwardedPorts.size() - 1));

        try {
            // Unconditional: under h2 the listener must be released even when the
            // tunnel is down (the listener outlives the session), and the SSH
            // adapter already skips a dead session with the same log line the
            // pre-tunnel code used.
            transportForPortOps().removeLocal(port);
            AppLog.i(TAG, "SSH: port forward removed: " + port);
        } catch (Exception e) {
            AppLog.e(TAG, "SSH: failed to remove port forward for " + port, e);
        }

        forwardedPorts.remove(port);
        saveForwardedPorts();
        updateNotification(forwardedPorts.size() + reversePorts.size(), null);

        // If no more forwarded ports and native WS is not needed, stop the service
        if (forwardedPorts.isEmpty() && reversePorts.isEmpty() && !nativeWsNeeded) {
            AppLog.i(TAG, "SSH: no ports remaining after removePortForward, stopping service");
            stopSelf();
        }
    }

    /**
     * Add a reverse port forward through the SSH tunnel (ssh -R).
     * Creates: 127.0.0.1:{serverPort} on the SERVER → {host}:{targetPort} on this device.
     *
     * The server port must be explicit: JSch's setPortForwardingR(int, String, int)
     * returns void, so requesting port 0 would leave us unable to learn which port
     * the server actually bound. The backend allocates a concrete port instead.
     *
     * There is no local listener to probe, so success is simply "no exception".
     * MUST be called from a background thread (network I/O).
     */
    private synchronized void addReversePortForward(int serverPort, int targetPort, String host) {
        if (isShuttingDown) {
            AppLog.w(TAG, "SSH: addReversePortForward skipped, service shutting down");
            return;
        }
        if (serverPort <= 0 || serverPort > 65535 || targetPort <= 0 || targetPort > 65535) {
            AppLog.w(TAG, "SSH: addReversePortForward invalid ports: server=" + serverPort + ", target=" + targetPort);
            notifyPortForwardResult(serverPort, false);
            return;
        }

        String targetHost = (host == null || host.isEmpty()) ? "127.0.0.1" : host;
        AppLog.i(TAG, "SSH: addReversePortForward ENTER: serverPort=" + serverPort
                + ", targetPort=" + targetPort + ", targetHost=" + targetHost
                + ", sessionAlive=" + (sshSession != null && sshSession.isConnected()));

        reversePorts.put(serverPort, new PortInfo(targetPort, host, true));
        saveReversePorts();

        try {
            ensureConnection();
        } catch (Exception e) {
            if (isShutdownAbort(e)) {
                // Same contract as addPortForward: keep the desired mapping (the
                // server-side bind never happened, so nothing is stale) and stay
                // silent. The next start replays it.
                AppLog.i(TAG, "SSH: addReversePortForward aborted, service shutting down");
                return;
            }
            lastError = e.getMessage();
            AppLog.e(TAG, "SSH: addReversePortForward ensureConnection failed", e);
            reversePorts.remove(serverPort);
            saveReversePorts();
            notifyPortForwardResult(serverPort, false);
            return;
        }

        if (!transportForPortOps().isConnected()) {
            AppLog.e(TAG, "SSH: addReversePortForward no live session for serverPort=" + serverPort);
            reversePorts.remove(serverPort);
            saveReversePorts();
            notifyPortForwardResult(serverPort, false);
            return;
        }

        try {
            transportForPortOps().addReverse(serverPort, targetPort, targetHost);
            AppLog.i(TAG, "SSH: reverse forward added " + serverPort + " -> " + targetHost + ":" + targetPort);
            notifyPortForwardResult(serverPort, true);
        } catch (Exception e) {
            lastError = e.getMessage();
            AppLog.e(TAG, "SSH: failed to add reverse forward " + serverPort, e);
            reversePorts.remove(serverPort);
            saveReversePorts();
            notifyPortForwardResult(serverPort, false);
        }

        updateNotification(forwardedPorts.size() + reversePorts.size(), null);
    }

    /**
     * Remove a reverse port forward. `serverPort` is the port bound on the server.
     */
    synchronized void removeReversePortForward(int serverPort) {
        if (!reversePorts.containsKey(serverPort)) {
            return;
        }

        AppLog.i(TAG, "SSH: removeReversePortForward ENTER: serverPort=" + serverPort
                + ", sessionAlive=" + (sshSession != null && sshSession.isConnected()));

        try {
            transportForPortOps().removeReverse(serverPort);
            AppLog.i(TAG, "SSH: reverse forward removed: " + serverPort);
        } catch (Exception e) {
            AppLog.e(TAG, "SSH: failed to remove reverse forward for " + serverPort, e);
        }

        reversePorts.remove(serverPort);
        saveReversePorts();
        updateNotification(forwardedPorts.size() + reversePorts.size(), null);

        if (forwardedPorts.isEmpty() && reversePorts.isEmpty() && !nativeWsNeeded) {
            AppLog.i(TAG, "SSH: no ports remaining after removeReversePortForward, stopping service");
            stopSelf();
        }
    }

    /**
     * The /api/ssh/info answer: the SSH port to dial ({@code -1} when the
     * server has no listener) and the server's transport switch ({@code "ssh"},
     * {@code "h2"}, or {@code ""} on a server that predates it / a failed read).
     */
    private static final class SshEndpoint {
        final int port;
        final String transport;

        SshEndpoint(int port, String transport) {
            this.port = port;
            this.transport = transport;
        }
    }

    /**
     * Fetch the tunnel endpoint from /api/ssh/info.
     * Handles self-signed HTTPS certificates (ClawBench often uses Let's Encrypt or self-signed certs).
     * MUST be called from a background thread (network I/O).
     */
    private SshEndpoint fetchSshEndpoint(String serverUrl, int httpPort) {
        try {
            Uri uri = Uri.parse(serverUrl);
            String scheme = uri.getScheme();
            if (scheme == null) scheme = "https";
            String host = uri.getHost();
            String path = scheme + "://" + host + ":" + httpPort + "/api/ssh/info";

            URL url = new URL(path);
            HttpURLConnection conn = (HttpURLConnection) url.openConnection();

            // Handle self-signed HTTPS certificates
            if (conn instanceof HttpsURLConnection && trustAllSSLContext != null) {
                ((HttpsURLConnection) conn).setSSLSocketFactory(trustAllSSLContext.getSocketFactory());
                ((HttpsURLConnection) conn).setHostnameVerifier((hostname, session) -> true);
            }

            conn.setRequestMethod("GET");
            conn.setConnectTimeout(5000);
            conn.setReadTimeout(5000);

            int code = conn.getResponseCode();
            if (code == 200) {
                BufferedReader reader = new BufferedReader(new InputStreamReader(conn.getInputStream()));
                StringBuilder sb = new StringBuilder();
                String line;
                while ((line = reader.readLine()) != null) {
                    sb.append(line);
                }
                reader.close();

                JSONObject json = new JSONObject(sb.toString());
                // The transport is reported even when enabled is false: that is
                // exactly the h2 case (nothing listens on the SSH port).
                String transport = json.optString("transport", "");
                if (!"ssh".equals(transport) && !"h2".equals(transport)) transport = "";
                boolean enabled = json.optBoolean("enabled", false);
                if (enabled) {
                    int port = json.optInt("port", -1);
                    AppLog.i(TAG, "SSH: fetched SSH port " + port + " transport=" + transport + " from /api/ssh/info");
                    return new SshEndpoint(port, transport);
                }
                AppLog.w(TAG, "SSH: SSH server is not enabled on the server (transport=" + transport + ")");
                return new SshEndpoint(-1, transport);
            }
            AppLog.w(TAG, "SSH: /api/ssh/info returned HTTP " + code);
            return new SshEndpoint(-1, "");
        } catch (Exception e) {
            AppLog.w(TAG, "SSH: failed to fetch SSH info, will fallback to httpPort+1", e);
            return new SshEndpoint(-1, "");
        }
    }

    /**
     * Disconnect the SSH session (user-initiated, stops reconnect).
     * Clears port list and stops the service.
     */
    private synchronized void disconnect() {
        intentionalDisconnect = true;
        stopConnectionMonitor();
        maybeReleaseWifiLock();
        maybeReleaseWakeLock();
        disconnectInternal();
    }

    /**
     * Internal disconnect: tears down the transport but does NOT affect
     * monitor/wifi lock.
     * Used by ensureConnection retry logic (disconnect old session before reconnecting).
     * Note: does NOT clear forwardedPorts — we want to preserve them for reconnect.
     */
    private synchronized void disconnectInternal() {
        disconnectInternal(true);
    }

    /**
     * @param closeH2 whether to close the h2 transport too.
     *
     * <p>The h2 transport is backed by the PROCESS-WIDE {@code TunnelStreams}
     * singleton, so closing it from a dying service instance would also kill the
     * streams of a service that has already been recreated (Android restarts it
     * ~1s after {@code onTaskRemoved}, and the async teardown can land later than
     * that). The post-destroy teardown therefore passes {@code false} when a
     * successor instance exists: the local listeners it owns die with this
     * process' transport on the successor's own reconnect, and the SSH half
     * (which is genuinely per-instance) is still torn down.
     */
    private synchronized void disconnectInternal(boolean closeH2) {
        // The h2 transport owns local listeners and in-flight streams that the
        // JSch branch below knows nothing about. Dropping them here is what
        // makes a reconnect rebuild cleanly (the desired set in forwardedPorts
        // is deliberately kept).
        H2PortForwardTransport h2 = h2PortForwardTransport;
        if (h2 != null && closeH2) {
            h2.close();
        }
        activeTransport = null;
        if (sshSession != null) {
            try {
                // Remove all port forwards before disconnecting
                for (int port : new HashSet<>(forwardedPorts.keySet())) {
                    try {
                        sshSession.delPortForwardingL(port);
                    } catch (Exception ignored) {}
                }
                for (int serverPort : new HashSet<>(reversePorts.keySet())) {
                    try {
                        sshSession.delPortForwardingR(serverPort);
                    } catch (Exception ignored) {}
                }
                sshSession.disconnect();
                AppLog.i(TAG, "SSH: disconnected (had " + forwardedPorts.size() + " port forwards: " + forwardedPorts.keySet()
                        + ", " + reversePorts.size() + " reverse: " + reversePorts.keySet() + ")");
            } catch (Exception e) {
                AppLog.e(TAG, "SSH: error during disconnect", e);
            }
            sshSession = null;
            AppLog.d(TAG, "SSH: sshSession set to null");
        }
    }

    private void updateNotification(int portCount, String statusText) {
        // A connect attempt that started before onDestroy() can still succeed
        // after it (the teardown is async by design). Posting here would then
        // resurrect the ongoing notification right after stopForeground(true),
        // leaving a permanent "N 个端口转发" entry with no service behind it.
        if (isShuttingDown) return;
        NotificationManager nm = getSystemService(NotificationManager.class);
        if (nm != null) {
            nm.notify(NOTIFICATION_ID, buildNotification(portCount, statusText));
        }
    }

    /**
     * Create the notification channel (called once in onCreate).
     */
    private void createNotificationChannel() {
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.O) {
            android.app.NotificationManager nm = getSystemService(android.app.NotificationManager.class);
            if (nm != null) {
                // Background connectivity channel (low priority, no sound)
                android.app.NotificationChannel channel = new android.app.NotificationChannel(
                        CHANNEL_ID,
                        getString(R.string.notif_channel_bg_service),
                        android.app.NotificationManager.IMPORTANCE_LOW
                );
                channel.setDescription(getString(R.string.notif_channel_bg_service_desc));
                nm.createNotificationChannel(channel);

                // AI events channel (high priority, sound + vibration)
                android.app.NotificationChannel eventsChannel = new android.app.NotificationChannel(
                        EVENTS_CHANNEL_ID,
                        getString(R.string.notif_channel_ai_events),
                        android.app.NotificationManager.IMPORTANCE_HIGH
                );
                eventsChannel.setDescription(getString(R.string.notif_channel_ai_events_desc));
                eventsChannel.enableLights(true);
                eventsChannel.setVibrationPattern(new long[]{0, 300, 200, 300});
                nm.createNotificationChannel(eventsChannel);
            }
        }
    }

    /**
     * Build the foreground service notification.
     * @param portCount  Number of currently forwarded ports
     * @param statusText Optional status override (e.g. "后台连接断开，正在重连…"). Null = normal status.
     */
    Notification buildNotification(int portCount, String statusText) {
        Intent notificationIntent = new Intent(this, MainActivity.class);
        PendingIntent pendingIntent = PendingIntent.getActivity(
                this, 0, notificationIntent,
                PendingIntent.FLAG_UPDATE_CURRENT | PendingIntent.FLAG_IMMUTABLE
        );

        String title = getString(R.string.app_name);
        String text;
        if (statusText != null) {
            text = statusText;
        } else {
            // Build combined status text showing port forwards and terminal sessions
            StringBuilder sb = new StringBuilder();
            if (portCount > 0) {
                sb.append(getString(R.string.notif_ports_mapped, portCount));
            }
            int terms = terminalSessionCount;
            if (terms > 0) {
                if (sb.length() > 0) sb.append(getString(R.string.notif_status_separator));
                sb.append(getString(R.string.notif_terminals_open, terms));
            }
            if (nativeWsNeeded || nativeWsActive) {
                if (sb.length() == 0) {
                    sb.append(getString(R.string.notif_listening));
                }
            }
            text = sb.length() > 0 ? sb.toString() : getString(R.string.notif_service_stopping);
        }

        NotificationCompat.Builder builder = new NotificationCompat.Builder(this, CHANNEL_ID)
                .setContentTitle(title)
                .setContentText(text)
                .setSmallIcon(R.drawable.ic_notification)
                .setContentIntent(pendingIntent)
                .setOngoing(true);

        return builder.build();
    }

    /**
     * Build notification reflecting actual connection state.
     * When SSH is disconnected, forwardedPorts may contain stale entries from
     * SharedPreferences — only count ports that are on a live SSH session.
     */
    private Notification buildCurrentNotification() {
        int activePortCount = 0;
        if (sshSession != null && sshSession.isConnected()) {
            // Both directions are live mappings once the session is up.
            activePortCount = totalPortCount();
        }
        // If SSH is down but native WS is active, show that instead of zombie port count
        if (activePortCount == 0 && (nativeWsNeeded || nativeWsActive)) {
            return buildNotification(0, getString(R.string.notif_listening));
        }
        // Ports restored from prefs but no session yet: the service has real work
        // queued, so the "stopping" fallback would be a lie. Do NOT report them
        // as live mappings either — nothing is forwarding yet (the reason
        // activePortCount deliberately requires a connected session). The
        // reconnect wording is the accurate description of this state, and it is
        // the same string the monitor uses when a session drops with ports
        // pending. ensureConnection()/the monitor will flip it to the real count.
        if (activePortCount == 0 && !hasNoPorts()) {
            return buildNotification(0, getString(R.string.ssh_notification_reconnecting));
        }
        return buildNotification(activePortCount, null);
    }

    /**
     * Remove stale port entries from forwardedPorts and SharedPreferences.
     * Called when SSH reconnect fails — these ports can't actually forward
     * traffic without a live SSH session, so keeping them misleads the user
     * (notification shows "N 个端口转发" when nothing is actually working).
     *
     * Does NOT clear ports if native WS is active — the service still has
     * a reason to run, and ports may be re-established on next reconnect.
     */
    private void cleanupStalePorts() {
        if (hasNoPorts()) return;
        int stale = totalPortCount();
        AppLog.i(TAG, "SSH: cleaning up " + stale + " stale port entries (SSH disconnected, no reconnect possible)");
        // Release the h2 listeners too: a stale entry with a live listener would
        // keep the local port bound while the UI claims nothing is forwarded.
        H2PortForwardTransport h2 = h2PortForwardTransport;
        if (h2 != null) {
            h2.close();
        }
        activeTransport = null;
        forwardedPorts.clear();
        reversePorts.clear();
        saveForwardedPorts();
        saveReversePorts();
        updateNotification(0, nativeWsNeeded || nativeWsActive ? getString(R.string.notif_listening) : null);
    }

    // --- Foreground service compat ---

    /**
     * Start the service as foreground, passing the required foregroundServiceType
     * on Android 14+ (API 34+). Without this, Android 14 throws
     * ForegroundServiceStartNotAllowedException.
     *
     * Uses both DATA_SYNC and REMOTE_MESSAGING types:
     * - DATA_SYNC: for SSH tunnel port forwarding (legacy, has 6-hour limit on Android 15+)
     * - REMOTE_MESSAGING: for push notification / WebSocket event relay (no time limit)
     * Declaring both ensures the service survives the dataSync 6-hour timeout on
     * Android 15+, since at least one declared type is still valid.
     */
    private void startForegroundCompat(int id, Notification notification) {
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.UPSIDE_DOWN_CAKE) {
            startForeground(id, notification,
                    ServiceInfo.FOREGROUND_SERVICE_TYPE_DATA_SYNC
                    | ServiceInfo.FOREGROUND_SERVICE_TYPE_REMOTE_MESSAGING);
        } else {
            startForeground(id, notification);
        }
    }

    // --- WebSocket application-layer ping ---

    /**
     * Get the current adaptive ping interval based on screen state and power mode.
     * Screen on → 30s, screen off ramps up: 30s→60s→120s→300s.
     * Power save mode → always 300s (minimize radio wakeups).
     */
    private int getCurrentPingInterval() {
        // Power save mode: force minimum ping interval to reduce battery drain
        PowerManager pm = (PowerManager) getApplicationContext().getSystemService(Context.POWER_SERVICE);
        if (pm != null && pm.isPowerSaveMode()) {
            return WS_PING_VERY_SLOW_MS;
        }
        if (screenOn) return WS_PING_FAST_MS;
        if (screenOffTime == 0) return WS_PING_FAST_MS;
        long offDuration = System.currentTimeMillis() - screenOffTime;
        if (offDuration < 120_000) return WS_PING_FAST_MS;
        if (offDuration < 300_000) return WS_PING_MEDIUM_MS;
        if (offDuration < 600_000) return WS_PING_SLOW_MS;
        return WS_PING_VERY_SLOW_MS;
    }

    /**
     * Start sending application-layer ping messages at adaptive intervals.
     * Detects half-open connections and keeps the WebSocket alive through
     * NAT/firewall timeouts. Adapts ping rate based on screen state.
     * Safe to call from any thread — posts to the main looper.
     */
    private void startWsPingLoop() {
        // Ensure setup runs on the main thread (may be called from OkHttp callback thread)
        if (Looper.myLooper() != Looper.getMainLooper()) {
            new Handler(Looper.getMainLooper()).post(this::startWsPingLoop);
            return;
        }
        stopWsPingLoop();
        wsPingHandler = new Handler(Looper.getMainLooper());
        wsPingRunnable = new Runnable() {
            @Override
            public void run() {
                // Local volatile read to avoid race with stopNativeEventWs()
                WebSocket ws = nativeEventWs;
                if (ws != null && nativeWsActive && !nativeWsIntentionalStop) {
                    // If we just received a WS message, skip this ping (connection proven alive)
                    if (skipNextPing) {
                        skipNextPing = false;
                        wsPingHandler.postDelayed(this, getCurrentPingInterval());
                        return;
                    }
                    ensureWakeLock(); // Re-acquire WakeLock if expired before network I/O
                    boolean sent = ws.send("{\"type\":\"ping\"}");
                    if (!sent) {
                        AppLog.w(TAG, "NativeWS: ping send failed, connection likely dead");
                        nativeWsActive = false;
                        ws.close(1000, "ping-failed");
                        nativeEventWs = null;
                        String serverUrl = getSharedPreferences(PREFS_NAME, MODE_PRIVATE)
                                .getString(KEY_SERVER_URL, "");
                        if (!serverUrl.isEmpty() && !nativeWsIntentionalStop) {
                            scheduleNativeWsReconnect(serverUrl);
                        }
                        return;
                    }
                    AppLog.d(TAG, "NativeWS: sent app-layer ping");
                    // Release WakeLock after brief delay to allow pong response,
                    // but don't hold it for the full 60s timeout — saves CPU
                    // between pings when screen is off.
                    wsPingHandler.postDelayed(() -> maybeReleaseWakeLock(),
                            WS_PING_WAKELOCK_RELEASE_DELAY_MS);
                    wsPingHandler.postDelayed(this, getCurrentPingInterval());
                }
            }
        };
        int interval = getCurrentPingInterval();
        wsPingHandler.postDelayed(wsPingRunnable, interval);
        AppLog.i(TAG, "NativeWS: adaptive ping loop started (interval=" + interval + "ms)");
    }

    /**
     * Stop the application-layer ping loop.
     */
    private void stopWsPingLoop() {
        if (wsPingHandler != null && wsPingRunnable != null) {
            wsPingHandler.removeCallbacks(wsPingRunnable);
            AppLog.d(TAG, "NativeWS: app-layer ping loop stopped");
        }
        wsPingHandler = null;
        wsPingRunnable = null;
    }

    /**
     * Schedule a chained ramp-up callback that fires at each checkpoint
     * (2min, 5min, 10min after screen off) to increase the ping interval.
     * Uses a single self-chaining Runnable to avoid Handler.postDelayed
     * replacing the previous callback (which would skip intermediate steps).
     */
    private void schedulePingRampUp() {
        cancelPingRampUp();
        screenRampHandler = new Handler(Looper.getMainLooper());
        // Ramps: 2min → 60s, 5min → 120s, 10min → 300s
        // Each step restarts the ping loop (which calls getCurrentPingInterval())
        // and chains to the next checkpoint if screen is still off.
        final long[] checkpoints = {120_000L, 300_000L, 600_000L}; // 2min, 5min, 10min from screenOffTime
        screenRampRunnable = new Runnable() {
            int step = 0;
            @Override
            public void run() {
                if (!screenOn && nativeWsActive) {
                    int interval = getCurrentPingInterval();
                    AppLog.i(TAG, "NativeWS: ping ramp-up step " + step + " (interval=" + interval + "ms)");
                    startWsPingLoop();
                    // Chain to next checkpoint
                    step++;
                    if (step < checkpoints.length) {
                        long offDuration = System.currentTimeMillis() - screenOffTime;
                        long nextDelay = Math.max(0, checkpoints[step] - offDuration);
                        screenRampHandler.postDelayed(this, nextDelay);
                    }
                }
            }
        };
        // First checkpoint at 2min from screen off
        screenRampHandler.postDelayed(screenRampRunnable, 120_000L);
    }

    /**
     * Cancel any pending ping ramp-up callbacks.
     */
    private void cancelPingRampUp() {
        if (screenRampHandler != null && screenRampRunnable != null) {
            screenRampHandler.removeCallbacks(screenRampRunnable);
        }
        screenRampHandler = null;
        screenRampRunnable = null;
    }

    // --- WakeLock ---

    /**
     * Acquire a partial WakeLock with a timeout to prevent CPU from sleeping.
     * Uses a 60s timeout instead of permanent acquire to allow CPU to sleep
     * between network operations. Call ensureWakeLock() before each network op.
     */
    private void acquireWakeLock() {
        if (wakeLock != null && wakeLock.isHeld()) return;
        try {
            PowerManager pm = (PowerManager) getApplicationContext().getSystemService(Context.POWER_SERVICE);
            if (pm != null) {
                wakeLock = pm.newWakeLock(PowerManager.PARTIAL_WAKE_LOCK, "ClawBench:BgService");
                wakeLock.setReferenceCounted(false);
                wakeLock.acquire(WAKELOCK_TIMEOUT_MS);
                AppLog.i(TAG, "SSH: WakeLock acquired (timeout=" + WAKELOCK_TIMEOUT_MS + "ms)");
            }
        } catch (Exception e) {
            AppLog.w(TAG, "SSH: failed to acquire WakeLock", e);
        }
    }

    /**
     * Re-acquire WakeLock if expired. Call before network operations
     * (ping send, reconnect attempt) to ensure CPU is awake for I/O.
     */
    private void ensureWakeLock() {
        if (!isRunning) return; // Don't re-acquire if service is shutting down
        if (wakeLock == null || !wakeLock.isHeld()) {
            AppLog.d(TAG, "SSH: WakeLock expired, re-acquiring");
            acquireWakeLock();
        }
    }

    /**
     * Release the WakeLock.
     */
    private void releaseWakeLock() {
        if (wakeLock != null && wakeLock.isHeld()) {
            try {
                wakeLock.release();
                AppLog.i(TAG, "SSH: WakeLock released");
            } catch (Exception e) {
                AppLog.w(TAG, "SSH: failed to release WakeLock", e);
            }
            wakeLock = null;
        }
    }

    /**
     * True while a live tunnel session (SSH or h2) is carrying port forwards.
     *
     * <p>The two transports are mutually exclusive at any moment, but which one
     * is live decides whether the power locks may be released: under h2
     * {@code sshSession} is always null, so testing it alone would release the
     * WifiLock out from under a running tunnel. Uses {@link TunnelStreams#peek()}
     * so an SSH-only install never builds an unused h2 transport just to answer
     * this.
     */
    private boolean isTunnelTransportActive() {
        if (sshSession != null && sshSession.isConnected()) return true;
        TunnelStream tunnel = tunnelStreamOverride;
        if (tunnel != null) return tunnel.isConnected();
        // peek(), not get(): an SSH install must not build an unused h2
        // transport (and its OkHttp client) just to answer a lock question.
        TunnelStream shared = TunnelStreams.peek();
        return shared != null && shared.isConnected();
    }

    /**
     * Release WakeLock only if no tunnel session and no native WebSocket is
     * active. Called from disconnect paths where one subsystem may disconnect
     * but the other still needs the CPU to stay awake.
     */
    private void maybeReleaseWakeLock() {
        if (!isTunnelTransportActive() && !nativeWsActive) {
            releaseWakeLock();
        }
    }

    /**
     * Release WifiLock only if no tunnel session and no native WebSocket is
     * active.
     *
     * <p>Both tunnel transports need the lock: h2c is plain TCP over the same
     * radio as SSH, so it is subject to the same WiFi power-save behaviour. The
     * native WS deliberately does not hold it (see {@code NativeEventListener.onOpen}).
     */
    private void maybeReleaseWifiLock() {
        if (!isTunnelTransportActive() && !nativeWsActive) {
            releaseWifiLock();
        }
    }

    // --- Static helper methods for Activity to use ---

    /**
     * Add a port forward via the service.
     * @param localPort the local port to listen on (may differ from targetPort)
     * @param targetPort the remote port to forward to on the target host
     * @param host the target host (empty = 127.0.0.1)
     */
    public static void addForwardedPort(Context context, int localPort, int targetPort, String host) {
        Intent intent = new Intent(context, BackgroundService.class);
        intent.setAction("ADD_PORT");
        intent.putExtra("localPort", localPort);
        intent.putExtra("targetPort", targetPort);
        intent.putExtra("host", host != null ? host : "");
        try {
            if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.O) {
                context.startForegroundService(intent);
            } else {
                context.startService(intent);
            }
        } catch (Exception e) {
            // Android 12+ throws ForegroundServiceStartNotAllowedException when
            // starting a foreground service from background without exemption.
            AppLog.e(TAG, "SSH: failed to start BackgroundService for ADD_PORT: " + e.getMessage(), e);
        }
    }

    /**
     * Remove a port forward via the service.
     */
    public static void removeForwardedPort(Context context, int port) {
        Intent intent = new Intent(context, BackgroundService.class);
        intent.setAction("REMOVE_PORT");
        intent.putExtra("port", port);
        context.startService(intent);
    }

    /**
     * Add a reverse (ssh -R) forward via the service: publish this device's
     * targetPort on the SERVER's loopback serverPort.
     */
    public static void addReverseForwardedPort(Context context, int serverPort, int targetPort, String host) {
        Intent intent = new Intent(context, BackgroundService.class);
        intent.setAction("ADD_REVERSE_PORT");
        intent.putExtra("serverPort", serverPort);
        intent.putExtra("targetPort", targetPort);
        intent.putExtra("host", host != null ? host : "");
        try {
            if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.O) {
                context.startForegroundService(intent);
            } else {
                context.startService(intent);
            }
        } catch (Exception e) {
            AppLog.e(TAG, "SSH: failed to start BackgroundService for ADD_REVERSE_PORT: " + e.getMessage(), e);
        }
    }

    /**
     * Remove a reverse (ssh -R) forward via the service.
     */
    public static void removeReverseForwardedPort(Context context, int serverPort) {
        Intent intent = new Intent(context, BackgroundService.class);
        intent.setAction("REMOVE_REVERSE_PORT");
        intent.putExtra("serverPort", serverPort);
        context.startService(intent);
    }

    /** Snapshot of the currently managed reverse (ssh -R) forwards (serverPort → PortInfo). */
    public Map<Integer, PortInfo> getReversePortsSnapshot() {
        return new java.util.HashMap<>(reversePorts);
    }

    /**
     * Snapshot of the currently managed forwarded ports (localPort → PortInfo).
     * Returns a copy so callers (e.g. the WebView bridge's getForwardedPorts)
     * can inspect the real set that drives the notification count without
     * racing concurrent modifications on the SSH worker thread.
     */
    public Map<Integer, PortInfo> getForwardedPortsSnapshot() {
        return new java.util.HashMap<>(forwardedPorts);
    }

    /**
     * 这个本机端口有没有正向映射（浏览器打开本机地址时，靠它决定要不要等隧道）。
     *
     * 服务在跑就以它手里的实时表为准；服务没在跑（进程刚起、还没被唤醒）就看
     * 落盘的清单——映射是用户手动建的，不该因为服务暂时没起来就被当成不存在，
     * 否则浏览器会把映射端口当成普通端口直接打开，页面只会连接失败。
     */
    public static boolean hasForwardedPort(Context context, int port) {
        if (port <= 0) return false;
        BackgroundService svc = instance;
        if (svc != null) return svc.forwardedPorts.containsKey(port);
        Set<String> saved = context.getSharedPreferences(PREFS_NAME, MODE_PRIVATE)
                .getStringSet(KEY_FORWARDED_PORTS, null);
        if (saved == null) return false;
        for (String entry : saved) {
            try {
                if (Integer.parseInt(entry.split(":", 3)[0]) == port) return true;
            } catch (RuntimeException ignored) {
                // 坏条目跳过，和 restoreForwardedPorts 一个态度。
            }
        }
        return false;
    }

    /**
     * 替用户建一条「自动」端口映射（浏览器里打开本机地址、用户点了横幅的
     * 「建立映射」时用）：POST /api/proxy/ports（source=auto），拿到本机监听
     * 端口后让本机隧道把它绑起来，再回调本机端口（0 = 失败）。
     *
     * 回调在主线程。**不依赖后台服务**：这里只是一次 HTTP 请求，服务没在跑时
     * 也要能用（浏览器页面里点横幅时服务常常就是停着的）。所以起一条一次性
     * 线程发请求，不占 networkExecutor（那条线程还要跑隧道重连）。
     */
    public static void createAutoPortMapping(Context context, int port, java.util.function.IntConsumer onDone) {
        final android.os.Handler main = new android.os.Handler(android.os.Looper.getMainLooper());
        final Context app = context.getApplicationContext();
        final String serverUrl = app.getSharedPreferences(PREFS_NAME, Context.MODE_PRIVATE)
                .getString(KEY_SERVER_URL, "");
        if (serverUrl == null || serverUrl.isEmpty()) {
            if (onDone != null) onDone.accept(0);
            return;
        }
        final String sessionCookie = sessionCookieFor(serverUrl);
        if (sessionCookie == null) {
            AppLog.w(TAG, "createAutoPortMapping: no session cookie, cannot register port " + port);
            if (onDone != null) onDone.accept(0);
            return;
        }
        Thread t = new Thread(() -> {
            int localPort = 0;
            try {
                JSONObject body = new JSONObject();
                body.put("port", port);
                body.put("host", "");
                body.put("name", app.getString(R.string.port_mapping_browser_tab));
                body.put("protocol", "tcp");
                body.put("direction", "forward");
                body.put("source", "auto");
                OkHttpClient.Builder clientBuilder = new OkHttpClient.Builder()
                        .connectTimeout(5, TimeUnit.SECONDS)
                        .readTimeout(10, TimeUnit.SECONDS);
                if (trustAllSSLContext != null && serverUrl.startsWith("https://")) {
                    clientBuilder.sslSocketFactory(trustAllSSLContext.getSocketFactory(), new X509TrustManager() {
                        public X509Certificate[] getAcceptedIssuers() { return new X509Certificate[0]; }
                        public void checkClientTrusted(X509Certificate[] certs, String authType) {}
                        public void checkServerTrusted(X509Certificate[] certs, String authType) {}
                    });
                    clientBuilder.hostnameVerifier((hostname, session) -> true);
                }
                okhttp3.RequestBody requestBody = okhttp3.RequestBody.create(
                        body.toString(), okhttp3.MediaType.parse("application/json; charset=utf-8"));
                Request request = new Request.Builder()
                        .url(serverUrl + "/api/proxy/ports")
                        .header("Cookie", sessionCookie)
                        .post(requestBody)
                        .build();
                try (Response response = clientBuilder.build().newCall(request).execute()) {
                    if (response.isSuccessful() && response.body() != null) {
                        JSONObject data = new JSONObject(response.body().string());
                        localPort = data.optInt("localPort", 0);
                    } else {
                        AppLog.w(TAG, "createAutoPortMapping: /api/proxy/ports returned HTTP " + response.code());
                    }
                }
            } catch (Exception e) {
                AppLog.w(TAG, "createAutoPortMapping failed for port " + port, e);
            }
            final int bound = localPort;
            if (bound > 0) {
                // 注册表里有了，本机那个监听还得让隧道绑起来。
                BackgroundService.addForwardedPort(app, bound, port, "");
            }
            if (onDone != null) {
                main.post(() -> onDone.accept(bound));
            }
        }, "auto-port-mapping");
        t.setDaemon(true);
        t.start();
    }

    /**
     * 挑出会话 Cookie（"clawbench_session=..." 或 "cb<port>_clawbench_session=..."）。
     * 与 native WS / 事件拉取用同一条口径，别把该域下其它 Cookie 一起发出去。
     */
    private static String sessionCookieFor(String serverUrl) {
        String cookies = android.webkit.CookieManager.getInstance().getCookie(serverUrl);
        if (cookies == null) return null;
        for (String cookie : cookies.split(";")) {
            String trimmed = cookie.trim();
            int eqIdx = trimmed.indexOf('=');
            if (eqIdx <= 0) continue;
            String name = trimmed.substring(0, eqIdx);
            if (name.equals("clawbench_session")
                    || (name.startsWith("cb") && name.endsWith("_clawbench_session"))) {
                return trimmed;
            }
        }
        return null;
    }

    /**
     * Initialize the trust-all SSL context for self-signed HTTPS servers.
     * Called once from MainActivity.onCreate().
     */
    public static void initTrustAllSSL() {
        if (trustAllSSLContext != null) return;
        try {
            TrustManager[] trustAllCerts = new TrustManager[]{
                    new X509TrustManager() {
                        public X509Certificate[] getAcceptedIssuers() { return new X509Certificate[0]; }
                        public void checkClientTrusted(X509Certificate[] certs, String authType) {}
                        public void checkServerTrusted(X509Certificate[] certs, String authType) {}
                    }
            };
            SSLContext sc = SSLContext.getInstance("TLS");
            sc.init(null, trustAllCerts, new SecureRandom());
            trustAllSSLContext = sc;
        } catch (Exception e) {
            AppLog.e(TAG, "SSH: failed to init trust-all SSL context", e);
        }
    }

    // --- Native WebSocket for background event notifications ---

    /**
     * Start the native WebSocket for background event notifications.
     * Called when the app goes to background.
     * Sets nativeWsNeeded BEFORE starting the Service so that onCreate()
     * won't stopSelf() due to having no SSH ports to forward.
     */
    public static void startNativeEventWs(Context context) {
        nativeWsNeeded = true;
        if (!isRunning) {
            // Service not running — start it first
            start(context);
        }
        Intent intent = new Intent(context, BackgroundService.class);
        intent.setAction("START_NATIVE_WS");
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.O) {
            context.startForegroundService(intent);
        } else {
            context.startService(intent);
        }
        // Schedule WorkManager fallback in case foreground service gets killed
        // (common on Chinese ROMs during Doze). Will be cancelled when WS connects.
        schedulePendingEventsWork(context);
    }

    /**
     * Stop the native WebSocket for background event notifications.
     * Called when the app returns to foreground.
     */
    public static void stopNativeEventWs(Context context) {
        Intent intent = new Intent(context, BackgroundService.class);
        intent.setAction("STOP_NATIVE_WS");
        context.startService(intent);
    }

    // --- WorkManager periodic pending events polling ---

    private static final String PENDING_EVENTS_WORK_NAME = "clawbench_pending_events";

    /**
     * Schedule periodic WorkManager polling for pending events.
     * Runs every 15 minutes (WorkManager minimum interval).
     * Only fires when battery is not low to avoid excessive polling.
     * Called when native WS goes inactive (foreground service killed by system).
     */
    public static void schedulePendingEventsWork(Context context) {
        try {
            androidx.work.PeriodicWorkRequest workRequest =
                    new androidx.work.PeriodicWorkRequest.Builder(
                            PendingEventsWorker.class,
                            15, java.util.concurrent.TimeUnit.MINUTES)
                            .setConstraints(
                                    new androidx.work.Constraints.Builder()
                                            .setRequiresBatteryNotLow(true)
                                            .build())
                            .build();
            androidx.work.WorkManager.getInstance(context)
                    .enqueueUniquePeriodicWork(
                            PENDING_EVENTS_WORK_NAME,
                            androidx.work.ExistingPeriodicWorkPolicy.KEEP,
                            workRequest);
            AppLog.i(TAG, "WorkManager: scheduled pending events periodic work (15min)");
        } catch (Exception e) {
            AppLog.w(TAG, "WorkManager: failed to schedule pending events work", e);
        }
    }

    /**
     * Cancel periodic WorkManager polling for pending events.
     * Called when native WS becomes active (foreground service reconnects).
     */
    public static void cancelPendingEventsWork(Context context) {
        try {
            androidx.work.WorkManager.getInstance(context)
                    .cancelUniqueWork(PENDING_EVENTS_WORK_NAME);
            AppLog.i(TAG, "WorkManager: cancelled pending events periodic work");
        } catch (Exception e) {
            AppLog.w(TAG, "WorkManager: failed to cancel pending events work", e);
        }
    }

    /** Instance helper: schedule WorkManager work using application context. */
    private void schedulePendingEventsWs() {
        schedulePendingEventsWork(getApplicationContext());
    }

    /** Instance helper: cancel WorkManager work using application context. */
    private void cancelPendingEventsWs() {
        cancelPendingEventsWork(getApplicationContext());
    }

    /**
     * Connect to the server's WebSocket event channel for background notifications.
     * Uses a different client_id than the WebView WS so both can coexist.
     * MUST be called from a background thread (network I/O).
     */
    private void startNativeEventWs(String serverUrl) {
        // App is going to background — the floating status window may appear.
        // Run this BEFORE the nativeWsActive early-return guard so a re-start
        // while the WS is already active still syncs foreground state.
        if (floatingController != null) {
            floatingController.setAppForeground(false);
        }

        if (nativeWsActive) {
            AppLog.d(TAG, "NativeWS: already active, skipping");
            return;
        }
        nativeWsIntentionalStop = false;
        nativeWsReconnectAttempt = 0;

        // Build native client_id from ANDROID_ID (stable across service restarts)
        if (nativeClientId == null) {
            String androidId = android.provider.Settings.Secure.getString(
                    getContentResolver(), android.provider.Settings.Secure.ANDROID_ID);
            if (androidId != null && androidId.length() >= 8) {
                nativeClientId = "native-bg-" + androidId.substring(0, 8);
            } else {
                nativeClientId = "native-bg-default";
            }
        }

        connectNativeWs(serverUrl);
    }

    private void connectNativeWs(String serverUrl) {
        try {
            // Read session cookie from WebView's CookieManager
            // Server uses port-scoped cookie names on non-default ports:
            //   port 20000 → "clawbench_session"
            //   port 20300 → "cb20300_clawbench_session"
            String cookies = android.webkit.CookieManager.getInstance().getCookie(serverUrl);
            String sessionCookie = null;
            if (cookies != null) {
                for (String cookie : cookies.split(";")) {
                    String trimmed = cookie.trim();
                    // Match both "clawbench_session=..." and "cb<port>_clawbench_session=..."
                    int eqIdx = trimmed.indexOf('=');
                    if (eqIdx > 0) {
                        String name = trimmed.substring(0, eqIdx);
                        if (name.equals("clawbench_session") ||
                                (name.startsWith("cb") && name.endsWith("_clawbench_session"))) {
                            sessionCookie = trimmed;
                            break;
                        }
                    }
                }
            }
            if (sessionCookie == null) {
                AppLog.w(TAG, "NativeWS: no session cookie found, scheduling retry");
                scheduleNativeWsReconnect(serverUrl);
                return;
            }

            // Build WS URL
            String wsUrl = serverUrl
                    .replace("https://", "wss://")
                    .replace("http://", "ws://")
                    + "/api/ai/events/ws?client_id=" + nativeClientId;

            AppLog.i(TAG, "NativeWS: connecting to " + wsUrl);

            // Build OkHttp client — adaptive app-layer ping subsumes protocol-level ping
            OkHttpClient.Builder clientBuilder = new OkHttpClient.Builder()
                    .pingInterval(0, TimeUnit.MILLISECONDS)
                    .readTimeout(0, TimeUnit.MILLISECONDS);

            // Handle self-signed certs
            if (trustAllSSLContext != null && wsUrl.startsWith("wss://")) {
                clientBuilder.sslSocketFactory(trustAllSSLContext.getSocketFactory(), new X509TrustManager() {
                    public X509Certificate[] getAcceptedIssuers() { return new X509Certificate[0]; }
                    public void checkClientTrusted(X509Certificate[] certs, String authType) {}
                    public void checkServerTrusted(X509Certificate[] certs, String authType) {}
                });
                clientBuilder.hostnameVerifier((hostname, session) -> true);
            }

            // Build request with cookie auth
            Request request = new Request.Builder()
                    .url(wsUrl)
                    .header("Cookie", sessionCookie)
                    .build();

            nativeEventWs = clientBuilder.build().newWebSocket(request, new NativeEventListener());
            nativeWsActive = true;
            AppLog.i(TAG, "NativeWS: connection initiated");

        } catch (Exception e) {
            AppLog.e(TAG, "NativeWS: failed to connect", e);
            nativeWsActive = false;
            scheduleNativeWsReconnect(serverUrl);
        }
    }

    /**
     * Stop the native WebSocket connection.
     * If the Service has no other work (no SSH ports), stop the Service entirely
     * to avoid keeping an idle foreground service running.
     */
    void stopNativeEventWs() {
        nativeWsIntentionalStop = true;
        nativeWsActive = false;
        nativeWsNeeded = false;
        stopWsPingLoop();

        // App is returning to the foreground — hide the floating status window.
        if (floatingController != null) {
            floatingController.setAppForeground(true);
        }
        // Cancel any pending reconnect
        if (wsReconnectHandler != null && wsReconnectRunnable != null) {
            wsReconnectHandler.removeCallbacks(wsReconnectRunnable);
            wsReconnectHandler = null;
            wsReconnectRunnable = null;
        }
        if (nativeEventWs != null) {
            try {
                nativeEventWs.close(1000, "foreground");
            } catch (Exception ignored) {}
            nativeEventWs = null;
        }
        AppLog.i(TAG, "NativeWS: stopped");

        // If no SSH ports are forwarded, the Service has no reason to stay alive.
        // Stop it to avoid wasting battery on an idle foreground service.
        maybeStopIdleService();
    }

    /**
     * Stop the service if it has no active work (no SSH ports, no native WS needed).
     */
    private void maybeStopIdleService() {
        if (hasNoPorts() && !nativeWsNeeded) {
            AppLog.i(TAG, "Service idle (no SSH ports, no native WS), stopping");
            stopSelf();
        }
    }

    /**
     * Schedule a reconnect attempt for the native WebSocket.
     * Reconnects indefinitely with exponential backoff, capped at the longest
     * delay in RECONNECT_DELAYS_MS. Only stops on nativeWsIntentionalStop.
     * Cancels any previously scheduled reconnect to avoid callback accumulation.
     */
    private void scheduleNativeWsReconnect(String serverUrl) {
        if (nativeWsIntentionalStop) return;
        // Cancel any previously scheduled reconnect
        if (wsReconnectHandler != null && wsReconnectRunnable != null) {
            wsReconnectHandler.removeCallbacks(wsReconnectRunnable);
        }
        nativeWsReconnectAttempt++;
        int delayIdx = Math.min(nativeWsReconnectAttempt - 1, RECONNECT_DELAYS_MS.length - 1);
        int delay = RECONNECT_DELAYS_MS[delayIdx];
        int displayAttempt = Math.min(nativeWsReconnectAttempt, 999);
        AppLog.i(TAG, "NativeWS: reconnecting in " + delay + "ms (attempt " + displayAttempt + ")");

        // Release WakeLock during reconnect backoff — re-acquired before connect attempt
        // WifiLock not released here — the WS never acquires it (the tunnel
        // transports do), and the tunnel's own state decides that lock.
        maybeReleaseWakeLock();

        // Use Handler to schedule on main thread, then post to network executor
        wsReconnectHandler = new Handler(Looper.getMainLooper());
        final String finalServerUrl = serverUrl;
        wsReconnectRunnable = () -> {
            if (!nativeWsIntentionalStop && isRunning) {
                ensureWakeLock(); // Briefly wake CPU for connection attempt
                networkExecutor.execute(() -> connectNativeWs(finalServerUrl));
            }
        };
        wsReconnectHandler.postDelayed(wsReconnectRunnable, delay);
    }

    /**
     * OkHttp WebSocketListener for native background event notifications.
     */
    private class NativeEventListener extends WebSocketListener {
        @Override
        public void onOpen(WebSocket webSocket, Response response) {
            nativeWsActive = true;
            nativeWsReconnectAttempt = 0;
            AppLog.i(TAG, "NativeWS: connected");
            // WifiLock not acquired for WS — the tunnel transports hold it to
            // prevent WiFi radio sleep, and the WS does not need it. WS is a
            // low-frequency notification channel (ping ≤300s); WiFi DTIM
            // power-save (~100-300ms wake interval) delivers frames fine.
            // This saves ~10mA/h when screen is off and the tunnel is suspended.
            startWsPingLoop();
            // Cancel WorkManager polling — WS is more efficient
            cancelPendingEventsWs();

            // Fetch missed events that occurred while offline
            String serverUrl = getSharedPreferences(PREFS_NAME, MODE_PRIVATE)
                    .getString(KEY_SERVER_URL, "");
            if (!serverUrl.isEmpty()) {
                networkExecutor.execute(() -> fetchPendingEvents(serverUrl));
                // The floating window's "hasActive" state is event-driven, but the
                // "running" session_update is broadcast once at session start — which
                // may have happened while the native WS was down (app foreground).
                // Poll /api/ai/sessions/overview on connect so the running session
                // shows the capsule even though the start event was missed.
                networkExecutor.execute(() -> fetchOverviewSessions(serverUrl));
            }
        }

        @Override
        public void onMessage(WebSocket webSocket, String text) {
            try {
                JSONObject msg = new JSONObject(text);
                String type = msg.optString("type", "");

                if ("ping".equals(type)) {
                    // Respond to server ping
                    webSocket.send("{\"type\":\"pong\"}");
                    return;
                }

                if (!"event".equals(type)) return;

                String eventId = msg.optString("id", "");
                String event = msg.optString("event", "");
                JSONObject data = msg.optJSONObject("data");
                if (data == null) return;

                // Dedup check (prevents double notifications from WS replay + pending fetch)
                if (!eventId.isEmpty()) {
                    if (isDuplicateEvent(eventId)) {
                        return;
                    }
                    addProcessedEventId(eventId);
                }

                // Track the most recent session_id so a floating-capsule tap can
                // deep-link back into the right session.
                String sid = data.optString("session_id", "");
                if (!sid.isEmpty()) {
                    floatingSessionId = sid;
                }

                // Dispatch session/task events to the floating status controller
                // (runs after ack + dedup so WS replay never re-renders it).
                // Isolated in its own try/catch so a controller exception cannot
                // swallow the notification/cursor logic below.
                try {
                    if (floatingController != null
                            && ("session_update".equals(event) || "task_update".equals(event))) {
                        floatingController.handleEvent(event, data);
                    }
                } catch (Exception e) {
                    AppLog.w(TAG, "FloatingWindow: handleEvent failed", e);
                }

                // Feed the Live Updates status chip from the same event stream.
                // Isolated so a manager exception cannot break the notification
                // / cursor logic below.
                try {
                    if (liveUpdateManager != null
                            && ("session_update".equals(event) || "task_update".equals(event))) {
                        liveUpdateManager.onEvent(event, data.optString("status", ""),
                                data.optString("session_id", ""));
                    }
                } catch (Exception e) {
                    AppLog.w(TAG, "LiveUpdate: onEvent failed", e);
                }

                // Only terminal session/task states are persisted server-side as
                // notifiable, so only they advance the cursor. NOTIFYING is a
                // separate decision (NativeNotificationPolicy): a replayed event
                // or one whose subject is already read must still advance the
                // cursor, or the next fetch would return it forever. Note
                // `task_update running` notifies but is never persisted, so it
                // must NOT advance the cursor (see advancesCursor).
                String status = data.optString("status", "");

                // "read" is a dismissal cue, not a notification: the subject was
                // marked read (here or on another client), so its event
                // notification must leave the shade. Without this the stale
                // notification stays tappable and re-dispatches the deep link.
                // Mirrors the session path's "read" status; the task path now
                // emits the same status (emitTaskReadEvent). Never notifiable and
                // never cursor-advancing (it is not persisted server-side).
                //
                // "card_resolved" is the same kind of cue for an approval card:
                // the server sends it (WS-only, EmitCardResolved) when the card is
                // answered — possibly on another client — or times out, and drops
                // the stored card_pending event. Not notifiable itself (see
                // NativeNotificationPolicy.isNotifiableSessionStatus), so the
                // notification it dismisses is the "需要你确认" one posted for
                // card_pending. The cancel goes through the same subject id
                // (EventNotificationIds.forEvent), i.e. the session band when no
                // task_id is present, so a meeting/mail notification is untouched.
                if (("read".equals(status) || "card_resolved".equals(status))
                        && ("session_update".equals(event) || "task_update".equals(event))) {
                    cancelEventNotification(BackgroundService.this, data.optString("task_id", ""),
                            data.optString("session_id", ""));
                }

                if (NativeNotificationPolicy.isNotifiableEvent(event, status)) {
                    // `replayed` is set by the server on reconnect-buffer replays.
                    // `suppress_notification` is currently only produced by the
                    // HTTP pending-events path, never on a broadcast message, so
                    // it is always false here — read anyway so the policy has one
                    // shape and a future server-side live suppression just works.
                    boolean replayed = msg.optBoolean("replayed", false);
                    boolean suppress = msg.optBoolean("suppress_notification", false);
                    if (NativeNotificationPolicy.shouldNotifyLive(event, status, replayed, suppress)) {
                        postEventNotification(event, data);
                    } else if (replayed) {
                        // Caught-up history from the reconnect replay buffer. The
                        // server replays the rolling tail on every reconnect; the
                        // dedup set is in-memory and empty after a service
                        // restart, so without this every reconnect re-notified
                        // the whole tail (the reported "补弹一批历史通知").
                        AppLog.d(TAG, "NativeWS: suppressed notification for replayed event " + eventId);
                    }
                }

                // Update last seen event cursor for pending events fetch
                if (!eventId.isEmpty() && NativeNotificationPolicy.advancesCursor(event, status)) {
                    getSharedPreferences(PREFS_NAME, MODE_PRIVATE)
                            .edit()
                            .putString(KEY_LAST_SEEN_EVENT_ID, eventId)
                            .apply();
                }

            } catch (Exception e) {
                AppLog.w(TAG, "NativeWS: error processing message", e);
            }
            // Message received proves connection is alive — skip next ping to save CPU
            skipNextPing = true;
        }

        @Override
        public void onClosing(WebSocket webSocket, int code, String reason) {
            webSocket.close(1000, null);
        }

        @Override
        public void onClosed(WebSocket webSocket, int code, String reason) {
            nativeWsActive = false;
            stopWsPingLoop();
            AppLog.i(TAG, "NativeWS: closed (code=" + code + ", reason=" + reason + ")");
            if (!nativeWsIntentionalStop) {
                String serverUrl = getSharedPreferences(PREFS_NAME, MODE_PRIVATE)
                        .getString(KEY_SERVER_URL, "");
                if (!serverUrl.isEmpty()) {
                    scheduleNativeWsReconnect(serverUrl);
                }
            }
            maybeReleaseWakeLock();
            // WifiLock not released here — the WS never acquires it (the tunnel
            // transports do), and the tunnel state decides that lock
            // Schedule WorkManager fallback since WS is down
            schedulePendingEventsWs();
        }

        @Override
        public void onFailure(WebSocket webSocket, Throwable t, Response response) {
            nativeWsActive = false;
            stopWsPingLoop();
            AppLog.w(TAG, "NativeWS: connection failure: " + (t != null ? t.getMessage() : "unknown"));
            if (!nativeWsIntentionalStop) {
                String serverUrl = getSharedPreferences(PREFS_NAME, MODE_PRIVATE)
                        .getString(KEY_SERVER_URL, "");
                if (!serverUrl.isEmpty()) {
                    scheduleNativeWsReconnect(serverUrl);
                }
            }
            maybeReleaseWakeLock();
            // WifiLock not released here — the WS never acquires it (the tunnel
            // transports do), and the tunnel state decides that lock
            // Schedule WorkManager fallback since WS failed
            schedulePendingEventsWs();
        }
    }

    /**
     * Build the workflow-node deep-link extra for a card notification.
     *
     * A card raised by a workflow node carries `workflow_node`
     * (run_session_id / node_id / node_name / exec_id / session_id): the card
     * is registered on the run session, so session_id alone lands on the run
     * overview instead of the node that is waiting. Returned as a compact JSON
     * string with the same camelCase keys the Web shell reads; null when the
     * event has no usable node identity.
     */
    static JSONObject workflowNodeExtra(JSONObject data) {
        JSONObject wn = data == null ? null : data.optJSONObject("workflow_node");
        if (wn == null) return null;
        String runSessionId = wn.optString("run_session_id", "");
        String nodeId = wn.optString("node_id", "");
        if (runSessionId.isEmpty() || nodeId.isEmpty()) return null;
        try {
            JSONObject out = new JSONObject();
            out.put("runSessionId", runSessionId);
            out.put("nodeId", nodeId);
            String nodeName = wn.optString("node_name", "");
            if (!nodeName.isEmpty()) out.put("nodeName", nodeName);
            String execId = wn.optString("exec_id", "");
            if (!execId.isEmpty()) out.put("execId", execId);
            String nodeSessionId = wn.optString("session_id", "");
            if (!nodeSessionId.isEmpty()) out.put("sessionId", nodeSessionId);
            return out;
        } catch (Exception e) {
            return null;
        }
    }

    /**
     * Post a system notification for an AI event.
     * Title/alert formatting aligned with DingTalk templates:
     *   session_update:
     *     completed:          title=会话已完成, alert=plainPreview || 会话已完成
     *     cancelled:          title=会话已取消, alert=plainPreview || 会话已取消
     *     card_pending: title=需要你确认, alert=card_title || 需要你确认
     *   task_update:
     *     running:            title=任务已启动, alert=sessionTitle || 任务已启动
     *     completed:          title=任务已完成, alert=plainPreview || 任务已完成
     *     failed:             title=任务失败, alert=plainPreview || 任务失败
     *     cancelled:          title=任务已取消, alert=plainPreview || 任务已取消
     */
    private void postEventNotification(String eventType, JSONObject data) {
        // Suppress notifications when app is in the foreground
        if (MainActivity.isForeground) {
            AppLog.d(TAG, "NativeWS: suppressing notification, app is foreground");
            return;
        }
        try {
            String status = data.optString("status", "");
            String sessionId = data.optString("session_id", "");
            String taskId = data.optString("task_id", "");
            String executionId = data.optString("execution_id", "");
            String projectPath = data.optString("project_path", "");
            String sessionTitle = data.optString("session_title", "");
            String cardTitle = data.optString("card_title", "");

            AppLog.i(TAG, "NativeWS: postEventNotification called, eventType=" + eventType + ", data=" + data.toString());

            // --- Title/alert formatting (aligned with DingTalk templates) ---

            String title;
            String alert;
            String plain = plainPreview(data);

            if ("session_update".equals(eventType)) {
                // Status-specific title/alert
                if ("completed".equals(status)) {
                    title = getString(R.string.push_session_completed);
                    alert = plain.isEmpty() ? getString(R.string.push_session_completed) : plain;
                } else if ("cancelled".equals(status)) {
                    title = getString(R.string.push_session_cancelled);
                    alert = plain.isEmpty() ? getString(R.string.push_session_cancelled) : plain;
                } else if ("card_pending".equals(status)) {
                    title = getString(R.string.push_action_required);
                    alert = cardTitle.isEmpty() ? getString(R.string.push_action_required) : cardTitle;
                } else {
                    AppLog.i(TAG, "NativeWS: postEventNotification - unhandled session status=" + status + ", skipping");
                    return;
                }

            } else if ("task_update".equals(eventType)) {
                // Status-specific title/alert
                if ("running".equals(status)) {
                    title = getString(R.string.push_task_started);
                    alert = sessionTitle.isEmpty() ? getString(R.string.push_task_started) : sessionTitle;
                } else if ("completed".equals(status)) {
                    title = getString(R.string.push_task_completed);
                    alert = plain.isEmpty() ? getString(R.string.push_task_completed) : plain;
                } else if ("failed".equals(status)) {
                    title = getString(R.string.push_task_failed);
                    alert = plain.isEmpty() ? getString(R.string.push_task_failed) : plain;
                } else if ("cancelled".equals(status)) {
                    title = getString(R.string.push_task_cancelled);
                    alert = plain.isEmpty() ? getString(R.string.push_task_cancelled) : plain;
                } else {
                    AppLog.i(TAG, "NativeWS: postEventNotification - unhandled task status=" + status + ", skipping");
                    return;
                }

            } else if ("usage_meter_update".equals(eventType)) {
                // Wording comes from the server: it carries numbers ("used
                // $9.20 vs $6.67 expected") and is rendered with the user's
                // language at write time. Duplicating the template here would
                // mean keeping two number formatters in sync.
                title = data.optString("title", "");
                alert = data.optString("body", "");
                if (title.isEmpty()) {
                    AppLog.i(TAG, "NativeWS: usage_meter_update without title, skipping");
                    return;
                }

            } else if ("live_event".equals(eventType)) {
                // Meeting event. Wording comes from the server for the same
                // reason as usage_meter: it owns the meeting title and the
                // actor's name, and the minutes job runs with no request in
                // scope, so it renders once in the configured UI language.
                title = data.optString("title", "");
                alert = data.optString("body", "");
                if (title.isEmpty() || alert.isEmpty()) {
                    AppLog.i(TAG, "NativeWS: live_event without title/body, skipping");
                    return;
                }

            } else if ("mail_event".equals(eventType)) {
                // New inbox mail. Same server-rendered wording as the meeting
                // and usage events: the sync pass knows the subject/sender and
                // localizes once, so nothing is rebuilt here.
                title = data.optString("title", "");
                alert = data.optString("body", "");
                if (title.isEmpty()) {
                    AppLog.i(TAG, "NativeWS: mail_event without title, skipping");
                    return;
                }

            } else {
                AppLog.i(TAG, "NativeWS: postEventNotification - unhandled eventType=" + eventType + ", skipping");
                return;
            }

            // --- Build intent for notification tap ---
            Intent intent = new Intent(this, MainActivity.class);
            intent.setAction(android.content.Intent.ACTION_MAIN);
            intent.addCategory(android.content.Intent.CATEGORY_LAUNCHER);
            intent.addFlags(Intent.FLAG_ACTIVITY_SINGLE_TOP | Intent.FLAG_ACTIVITY_NEW_TASK | Intent.FLAG_ACTIVITY_CLEAR_TOP);

            if ("task_update".equals(eventType)) {
                intent.putExtra("event_type", "task_update");
                if (!taskId.isEmpty()) intent.putExtra("task_id", taskId);
                if (!executionId.isEmpty()) intent.putExtra("execution_id", executionId);
                if (!sessionId.isEmpty()) intent.putExtra("session_id", sessionId);
            } else if ("usage_meter_update".equals(eventType)) {
                // Global event: no session/task to deep-link to.
                intent.putExtra("event_type", "usage_meter");
            } else if ("live_event".equals(eventType)) {
                // A meeting is identified by its share token — there is no
                // session or task behind it, so without the token the tap would
                // open the app and go nowhere.
                intent.putExtra("event_type", "meeting");
                String meetingToken = data.optString("token", "");
                if (!meetingToken.isEmpty()) intent.putExtra("meeting_token", meetingToken);
            } else if ("mail_event".equals(eventType)) {
                // Mail is identified by the cached message id; the web app's
                // Mail panel opens the reader straight from it.
                intent.putExtra("event_type", "mail");
                long mailMessageId = data.optLong("mail_message_id", 0);
                if (mailMessageId > 0) intent.putExtra("mail_message_id", mailMessageId);
            } else {
                intent.putExtra("event_type", "card_pending".equals(status) ? "card_pending" : "session_update");
                if (!sessionId.isEmpty()) intent.putExtra("session_id", sessionId);
                JSONObject workflowNode = workflowNodeExtra(data);
                if (workflowNode != null) intent.putExtra("workflow_node", workflowNode.toString());
            }
            if (!projectPath.isEmpty()) intent.putExtra("project_path", projectPath);

            AppLog.i(TAG, "NativeWS: notification intent extras: event_type=" + eventType
                    + ", session_id=" + sessionId + ", task_id=" + taskId
                    + ", execution_id=" + executionId + ", project_path=" + projectPath);

            PendingIntent pendingIntent = PendingIntent.getActivity(
                    this, 0, intent,
                    PendingIntent.FLAG_UPDATE_CURRENT | PendingIntent.FLAG_IMMUTABLE
            );

            // Deterministic per-subject id (shared with the cancel path — see
            // EventNotificationIds). A task event carries both ids and must
            // resolve to the task band. A meeting has neither, and its own band
            // keeps two meetings from replacing each other in the shade.
            int notifId = "live_event".equals(eventType)
                    ? EventNotificationIds.forMeeting(data.optString("token", ""))
                    : "mail_event".equals(eventType)
                        ? EventNotificationIds.forMail(data.optLong("mail_message_id", 0))
                        : EventNotificationIds.forEvent(taskId, sessionId);

            Notification notification = new NotificationCompat.Builder(this, EVENTS_CHANNEL_ID)
                    .setContentTitle(title)
                    .setContentText(alert)
                    .setSmallIcon(R.drawable.ic_notification)
                    .setContentIntent(pendingIntent)
                    .setAutoCancel(true)
                    .build();

            NotificationManager nm = getSystemService(NotificationManager.class);
            if (nm != null) {
                nm.notify(notifId, notification);
            }

            AppLog.i(TAG, "NativeWS: posted notification: " + title + " - " + alert);

        } catch (Exception e) {
            AppLog.e(TAG, "NativeWS: failed to post notification", e);
        }
    }

    /**
     * Fetch pending (missed) events from the server via HTTP GET.
     * Called on WS reconnect to recover events that occurred while offline.
     * Posts Android notifications for each missed terminal event.
     * MUST be called from a background thread (network I/O).
     */
    private void fetchPendingEvents(String serverUrl) {
        try {
            String lastSeenId = getSharedPreferences(PREFS_NAME, MODE_PRIVATE)
                    .getString(KEY_LAST_SEEN_EVENT_ID, "");

            StringBuilder urlBuilder = new StringBuilder(serverUrl)
                    .append("/api/ai/events/pending");
            if (!lastSeenId.isEmpty()) {
                urlBuilder.append("?after=").append(java.net.URLEncoder.encode(lastSeenId, "UTF-8"));
            }

            // Read session cookie (same pattern as connectNativeWs)
            String cookies = android.webkit.CookieManager.getInstance().getCookie(serverUrl);
            String sessionCookie = null;
            if (cookies != null) {
                for (String cookie : cookies.split(";")) {
                    String trimmed = cookie.trim();
                    int eqIdx = trimmed.indexOf('=');
                    if (eqIdx > 0) {
                        String name = trimmed.substring(0, eqIdx);
                        if (name.equals("clawbench_session") ||
                                (name.startsWith("cb") && name.endsWith("_clawbench_session"))) {
                            sessionCookie = trimmed;
                            break;
                        }
                    }
                }
            }
            if (sessionCookie == null) {
                AppLog.w(TAG, "PendingEvents: no session cookie, skipping fetch");
                return;
            }

            // Build OkHttp request (reuse SSL context)
            OkHttpClient.Builder clientBuilder = new OkHttpClient.Builder()
                    .connectTimeout(5, TimeUnit.SECONDS)
                    .readTimeout(10, TimeUnit.SECONDS);
            if (trustAllSSLContext != null && serverUrl.startsWith("https://")) {
                clientBuilder.sslSocketFactory(trustAllSSLContext.getSocketFactory(), new X509TrustManager() {
                    public X509Certificate[] getAcceptedIssuers() { return new X509Certificate[0]; }
                    public void checkClientTrusted(X509Certificate[] certs, String authType) {}
                    public void checkServerTrusted(X509Certificate[] certs, String authType) {}
                });
                clientBuilder.hostnameVerifier((hostname, session) -> true);
            }

            Request request = new Request.Builder()
                    .url(urlBuilder.toString())
                    .header("Cookie", sessionCookie)
                    .get()
                    .build();

            Response response = clientBuilder.build().newCall(request).execute();
            if (response.code() != 200) {
                AppLog.w(TAG, "PendingEvents: HTTP " + response.code());
                return;
            }

            String body = response.body().string();
            JSONObject json = new JSONObject(body);
            JSONArray events = json.optJSONArray("events");
            if (events == null || events.length() == 0) {
                AppLog.d(TAG, "PendingEvents: no missed events");
                return;
            }

            AppLog.i(TAG, "PendingEvents: processing " + events.length() + " missed events");
            String latestId = lastSeenId;
            for (int i = 0; i < events.length(); i++) {
                JSONObject eventObj = events.getJSONObject(i);
                String payloadStr = eventObj.optString("payload", "");
                String eventId = eventObj.optString("event_id", "");
                // The server withholds the notification for an event whose
                // subject is already read, but still returns it so the cursor
                // advances past it (the event log is not pruned on read).
                boolean suppress = eventObj.optBoolean("suppress_notification", false);

                // Skip duplicates
                if (!eventId.isEmpty() && isDuplicateEvent(eventId)) {
                    continue;
                }
                if (!eventId.isEmpty()) {
                    addProcessedEventId(eventId);
                }

                // Parse the full ServerMessage from payload
                JSONObject msg = new JSONObject(payloadStr);
                String eventType = msg.optString("event", "");
                JSONObject data = msg.optJSONObject("data");
                if (data == null) continue;

                // Post notification (same policy as NativeEventListener.onMessage)
                String status = data.optString("status", "");
                if (NativeNotificationPolicy.shouldNotifyFromBacklog(
                        lastSeenId, eventType, status, suppress)) {
                    postEventNotification(eventType, data);
                }

                if (!eventId.isEmpty()) {
                    latestId = eventId;
                }
            }

            // Update cursor
            if (!latestId.equals(lastSeenId)) {
                getSharedPreferences(PREFS_NAME, MODE_PRIVATE)
                        .edit()
                        .putString(KEY_LAST_SEEN_EVENT_ID, latestId)
                        .apply();
            }

        } catch (Exception e) {
            AppLog.w(TAG, "PendingEvents: fetch failed", e);
        }
    }

    /**
     * Poll /api/ai/sessions/overview and hand the raw JSON to the floating
     * window controller. Two purposes:
     *
     * 1. On WS connect: a running session is reported via the "running"
     *    session_update event, which may have been broadcast while the native
     *    WS was down (e.g. session started while the app was in the
     *    foreground). The overview re-seeds the capsule so it appears anyway.
     * 2. On panel expand (and every event while expanded): refreshes the
     *    grouped session list rendered in the panel.
     *
     * Parsing is left to the controller/panel (buildGroups); this method only
     * forwards the JSONObject. MUST be called from a background thread
     * (network I/O).
     */
    private void fetchOverviewSessions(String serverUrl) {
        // The overview feeds both the floating window and the Live Updates
        // chip; pull it whenever either consumer is alive.
        if (floatingController == null && liveUpdateManager == null) {
            return;
        }
        // Capture the tracked-state version BEFORE the network round trip so the
        // controller can tell whether this response is still current (see
        // FloatingStatusController.onOverviewLoaded). Captured at this single
        // choke point so every fetch path — WS connect, panel expand, event
        // refresh, Live Updates — is gated identically.
        long requestVersion = floatingController != null
                ? floatingController.beginOverviewRequest() : -1L;
        try {
            // Send the full cookie set for this host. /api/ai/sessions/overview
            // requires only Auth (session cookie); the project cookie is sent
            // along harmlessly for consistency with other /api/ai/sessions calls.
            String cookies = android.webkit.CookieManager.getInstance().getCookie(serverUrl);
            if (cookies == null || cookies.trim().isEmpty()) {
                AppLog.d(TAG, "FloatingWindow: no cookies, skipping overview poll");
                return;
            }

            OkHttpClient.Builder clientBuilder = new OkHttpClient.Builder()
                    .connectTimeout(5, TimeUnit.SECONDS)
                    .readTimeout(10, TimeUnit.SECONDS);
            if (trustAllSSLContext != null && serverUrl.startsWith("https://")) {
                clientBuilder.sslSocketFactory(trustAllSSLContext.getSocketFactory(), new X509TrustManager() {
                    public X509Certificate[] getAcceptedIssuers() { return new X509Certificate[0]; }
                    public void checkClientTrusted(X509Certificate[] certs, String authType) {}
                    public void checkServerTrusted(X509Certificate[] certs, String authType) {}
                });
                clientBuilder.hostnameVerifier((hostname, session) -> true);
            }

            Request request = new Request.Builder()
                    .url(serverUrl + "/api/ai/sessions/overview")
                    .header("Cookie", cookies)
                    .get()
                    .build();

            try (Response response = clientBuilder.build().newCall(request).execute()) {
                if (!response.isSuccessful()) {
                    AppLog.d(TAG, "FloatingWindow: /api/ai/sessions/overview returned HTTP " + response.code());
                    return;
                }
                String body = response.body() != null ? response.body().string() : "";
                if (body.isEmpty()) {
                    return;
                }
                JSONObject data = new JSONObject(body);
                if (floatingController != null) {
                    floatingController.onOverviewLoaded(data, requestVersion);
                }
                if (liveUpdateManager != null) {
                    liveUpdateManager.onOverviewLoaded(data);
                }
            }
        } catch (Exception e) {
            AppLog.w(TAG, "FloatingWindow: overview poll failed", e);
        }
    }

    /**
     * Truncate text for push notification alert.
     * Aligned with backend model.ResponsePreviewMaxRunes = 200.
     */
    private static final int PUSH_ALERT_MAX_CODE_POINTS = 200;

    /**
     * Strip Markdown formatting from text for notification display.
     * Android and browser notifications don't render Markdown, so
     * raw syntax (asterisks, backticks, hashes, etc.) must be removed.
     * If the server provides response_preview_plain, this is unnecessary,
     * but serves as a safety net for older server versions.
     */
    private static String stripMarkdown(String s) {
        if (s == null || s.isEmpty()) return s;
        String clean = s
                .replaceAll("(?s)```.*?```", "")       // code blocks
                .replaceAll("`([^`]+)`", "$1")          // inline code
                .replaceAll("(?m)^#{1,6}\\s+", "")      // headings
                .replaceAll("\\*\\*([^*]+)\\*\\*", "$1") // bold
                .replaceAll("\\*([^*]+)\\*", "$1")      // italic
                .replaceAll("__([^_]+)__", "$1")        // bold underscore
                .replaceAll("_([^_]+)_", "$1")          // italic underscore
                .replaceAll("~~([^~]+)~~", "$1")        // strikethrough
                .replaceAll("!\\[[^\\]]*\\]\\([^)]+\\)", "")    // images (remove entirely, before links)
                .replaceAll("\\[([^\\]]+)\\]\\([^)]+\\)", "$1") // links (keep text)
                .replaceAll("(?m)^>\\s?", "")           // blockquotes
                .replaceAll("(?m)^\\s*[-*+]\\s+", "")   // unordered lists
                .replaceAll("(?m)^\\s*\\d+\\.\\s+", "") // ordered lists
                .replaceAll("[#*`_~\\[\\]()>|]", "")    // remaining syntax chars
                .replaceAll("\\n+", " ")                // newlines → space
                .trim();
        return clean;
    }

    /**
     * Get plain-text notification body from response preview data.
     * Prefers response_preview_plain (server-stripped), falls back to
     * stripMarkdown on response_preview for older server versions.
     */
    private static String plainPreview(JSONObject data) {
        String plain = data.optString("response_preview_plain", "");
        if (!plain.isEmpty()) return truncateForPush(plain);
        String preview = data.optString("response_preview", "");
        if (!preview.isEmpty()) return truncateForPush(stripMarkdown(preview));
        return "";
    }

    private static String truncateForPush(String s) {
        if (s.codePointCount(0, s.length()) <= PUSH_ALERT_MAX_CODE_POINTS) {
            return s;
        }
        int end = s.offsetByCodePoints(0, PUSH_ALERT_MAX_CODE_POINTS);
        return s.substring(0, end) + "…";
    }

    /**
     * Post an event notification from outside the service (e.g. PendingEventsWorker).
     * Creates its own NotificationManager and channel since the service may not be running.
     */
    static void postEventNotificationFromWorker(Context context, String eventType, JSONObject data) {
        // Suppress notifications when app is in the foreground
        if (MainActivity.isForeground) {
            AppLog.d(TAG, "PendingEvents: suppressing notification, app is foreground");
            return;
        }
        try {
            String status = data.optString("status", "");
            String sessionId = data.optString("session_id", "");
            String taskId = data.optString("task_id", "");
            String executionId = data.optString("execution_id", "");
            String projectPath = data.optString("project_path", "");
            String sessionTitle = data.optString("session_title", "");
            String cardTitle = data.optString("card_title", "");

            // Sync the Live Updates status chip from the same event when the
            // service instance is alive (WS may be down — this is exactly the
            // Worker fallback the chip relies on). Isolated so a failure here
            // cannot break the regular event notification below.
            try {
                BackgroundService svc = getInstance();
                if (svc != null && svc.liveUpdateManager != null
                        && ("session_update".equals(eventType) || "task_update".equals(eventType))) {
                    svc.liveUpdateManager.onEvent(eventType, status, sessionId);
                }
            } catch (Exception e) {
                AppLog.w(TAG, "LiveUpdate: Worker onEvent failed", e);
            }

            // Ensure notification channel exists
            if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.O) {
                android.app.NotificationManager nm = context.getSystemService(android.app.NotificationManager.class);
                if (nm != null) {
                    android.app.NotificationChannel channel = nm.getNotificationChannel(EVENTS_CHANNEL_ID);
                    if (channel == null) {
                        channel = new android.app.NotificationChannel(
                                EVENTS_CHANNEL_ID, context.getString(R.string.notif_channel_ai_events),
                                android.app.NotificationManager.IMPORTANCE_HIGH);
                        channel.setDescription(context.getString(R.string.notif_channel_ai_events_desc));
                        channel.enableLights(true);
                        channel.setVibrationPattern(new long[]{0, 300, 200, 300});
                        nm.createNotificationChannel(channel);
                    }
                }
            }

            // Title/alert formatting (aligned with DingTalk templates, same logic as postEventNotification)
            String title;
            String alert;
            String plain = plainPreview(data);
            if ("session_update".equals(eventType)) {
                if ("completed".equals(status)) {
                    title = context.getString(R.string.push_session_completed);
                    alert = plain.isEmpty() ? context.getString(R.string.push_session_completed) : plain;
                } else if ("cancelled".equals(status)) {
                    title = context.getString(R.string.push_session_cancelled);
                    alert = plain.isEmpty() ? context.getString(R.string.push_session_cancelled) : plain;
                } else if ("card_pending".equals(status)) {
                    title = context.getString(R.string.push_action_required);
                    alert = cardTitle.isEmpty() ? context.getString(R.string.push_action_required) : cardTitle;
                } else {
                    return;
                }
            } else if ("task_update".equals(eventType)) {
                if ("running".equals(status)) {
                    title = context.getString(R.string.push_task_started);
                    alert = sessionTitle.isEmpty() ? context.getString(R.string.push_task_started) : sessionTitle;
                } else if ("completed".equals(status)) {
                    title = context.getString(R.string.push_task_completed);
                    alert = plain.isEmpty() ? context.getString(R.string.push_task_completed) : plain;
                } else if ("failed".equals(status)) {
                    title = context.getString(R.string.push_task_failed);
                    alert = plain.isEmpty() ? context.getString(R.string.push_task_failed) : plain;
                } else if ("cancelled".equals(status)) {
                    title = context.getString(R.string.push_task_cancelled);
                    alert = plain.isEmpty() ? context.getString(R.string.push_task_cancelled) : plain;
                } else {
                    return;
                }
            } else if ("usage_meter_update".equals(eventType)) {
                // Unlike session/task events, the wording is NOT looked up from
                // R.string: the server renders it (it carries numbers such as
                // "used $9.20 vs $6.67 expected") and ships it in the payload.
                // Translating here would require duplicating the whole sentence
                // template and its number formatting in Java.
                title = data.optString("title", "");
                alert = data.optString("body", "");
                if (title.isEmpty()) {
                    return;
                }
            } else if ("mail_event".equals(eventType)) {
                // Same server-rendered wording as usage_meter.
                title = data.optString("title", "");
                alert = data.optString("body", "");
                if (title.isEmpty()) {
                    return;
                }
            } else {
                return;
            }

            Intent intent = new Intent(context, MainActivity.class);
            intent.setAction(android.content.Intent.ACTION_MAIN);
            intent.addCategory(android.content.Intent.CATEGORY_LAUNCHER);
            intent.addFlags(Intent.FLAG_ACTIVITY_SINGLE_TOP | Intent.FLAG_ACTIVITY_NEW_TASK | Intent.FLAG_ACTIVITY_CLEAR_TOP);
            if ("task_update".equals(eventType)) {
                intent.putExtra("event_type", "task_update");
                if (!taskId.isEmpty()) intent.putExtra("task_id", taskId);
                if (!executionId.isEmpty()) intent.putExtra("execution_id", executionId);
                if (!sessionId.isEmpty()) intent.putExtra("session_id", sessionId);
            } else if ("usage_meter_update".equals(eventType)) {
                // No session/task to deep-link to: the meter is global. The
                // frontend opens the usage popover (wide) or the settings entry
                // (narrow) for this event_type.
                intent.putExtra("event_type", "usage_meter");
            } else if ("mail_event".equals(eventType)) {
                intent.putExtra("event_type", "mail");
                long mailMessageId = data.optLong("mail_message_id", 0);
                if (mailMessageId > 0) intent.putExtra("mail_message_id", mailMessageId);
            } else {
                intent.putExtra("event_type", "card_pending".equals(status) ? "card_pending" : "session_update");
                if (!sessionId.isEmpty()) intent.putExtra("session_id", sessionId);
                JSONObject workflowNode = workflowNodeExtra(data);
                if (workflowNode != null) intent.putExtra("workflow_node", workflowNode.toString());
            }
            if (!projectPath.isEmpty()) intent.putExtra("project_path", projectPath);

            PendingIntent pendingIntent = PendingIntent.getActivity(
                    context, 0, intent,
                    PendingIntent.FLAG_UPDATE_CURRENT | PendingIntent.FLAG_IMMUTABLE
            );

            int notifId = "mail_event".equals(eventType)
                    ? EventNotificationIds.forMail(data.optLong("mail_message_id", 0))
                    : EventNotificationIds.forEvent(taskId, sessionId);

            Notification notification = new NotificationCompat.Builder(context, EVENTS_CHANNEL_ID)
                    .setContentTitle(title)
                    .setContentText(alert)
                    .setSmallIcon(R.drawable.ic_notification)
                    .setContentIntent(pendingIntent)
                    .setAutoCancel(true)
                    .build();

            NotificationManager nm = context.getSystemService(NotificationManager.class);
            if (nm != null) {
                nm.notify(notifId, notification);
            }

            AppLog.i(TAG, "PendingEventsWorker: posted notification: " + title + " - " + alert);
        } catch (Exception e) {
            AppLog.e(TAG, "PendingEventsWorker: failed to post notification", e);
        }
    }
}
