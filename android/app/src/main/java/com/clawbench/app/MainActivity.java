package com.clawbench.app;

import android.annotation.SuppressLint;
import android.app.Activity;
import android.app.AlertDialog;
import android.app.DownloadManager;
import android.content.ContentResolver;
import android.content.ContentValues;
import android.content.Context;
import android.content.Intent;
import android.content.SharedPreferences;
import android.net.ConnectivityManager;
import android.net.NetworkInfo;
import android.net.Uri;
import android.media.AudioFormat;
import android.media.AudioRecord;
import android.media.MediaRecorder;
import android.media.projection.MediaProjectionManager;
import android.util.Base64;
import android.net.http.SslError;
import android.os.Build;
import android.os.Bundle;
import android.os.Environment;
import android.os.PowerManager;
import android.provider.MediaStore;
import android.provider.Settings;
import android.view.KeyEvent;
import android.view.View;
import android.view.WindowManager;
import android.view.animation.LinearInterpolator;
import android.webkit.CookieManager;
import android.widget.FrameLayout;
import android.webkit.DownloadListener;
import android.webkit.JavascriptInterface;
import android.webkit.PermissionRequest;
import android.webkit.SslErrorHandler;
import android.webkit.ValueCallback;
import android.webkit.ConsoleMessage;
import android.webkit.WebChromeClient;
import android.webkit.WebResourceError;
import android.webkit.WebResourceRequest;
import android.webkit.WebResourceResponse;
import android.webkit.WebSettings;
import android.webkit.WebView;
import android.webkit.WebViewClient;
import android.widget.EditText;
import android.widget.ImageView;
import android.widget.ProgressBar;
import android.widget.RadioButton;
import android.widget.RadioGroup;
import android.widget.TextView;
import android.widget.Toast;

import android.content.pm.PackageManager;
import android.Manifest;
import android.content.ClipData;
import android.content.ClipboardManager;



import androidx.activity.result.ActivityResultLauncher;
import androidx.activity.result.contract.ActivityResultContracts;
import androidx.appcompat.app.AppCompatActivity;
import androidx.core.content.ContextCompat;
import androidx.core.splashscreen.SplashScreen;

import android.animation.ObjectAnimator;
import android.animation.ValueAnimator;

import org.json.JSONArray;

import java.io.File;
import java.io.FileOutputStream;
import java.io.IOException;
import java.io.InputStream;
import java.io.OutputStream;
import java.security.cert.X509Certificate;
import java.text.SimpleDateFormat;
import java.util.ArrayList;
import java.util.Date;
import java.util.List;
import java.util.Locale;
import java.util.Map;
import java.util.Set;
import java.util.UUID;

import javax.net.ssl.HttpsURLConnection;
import javax.net.ssl.SSLContext;
import javax.net.ssl.TrustManager;
import javax.net.ssl.X509TrustManager;

import okhttp3.MediaType;
import okhttp3.MultipartBody;
import okhttp3.OkHttpClient;
import okhttp3.Request;
import okhttp3.RequestBody;
import okhttp3.Response;

/**
 * Main Activity: hosts a fullscreen WebView that connects to the ClawBench server.
 *
 * Key features:
 * - Static HTML login page on first launch (matches web UI style)
 * - WebView hidden during connection attempts — no ugly error pages shown
 * - WebView with JS, DOM storage, and media autoplay enabled
 * - JavaScript interface for native bridge (port forwarding, SSH password)
 * - Port forwarding via SSH tunnels (BackgroundService) — transparent localhost access
 * - Proper back navigation within WebView
 * - SSL error handling with user confirmation
 */
public class MainActivity extends AppCompatActivity implements BrowserHost {

    private static final String PREFS_NAME = "clawbench_prefs";
    private static final String KEY_SERVER_URL = "server_url";
    private static final String KEY_SSH_PASSWORD = "ssh_password";
    private static final String KEY_SERVER_LIST = "server_list";
    /**
     * Server origins whose self-signed certificate the user accepted, so the
     * confirmation dialog appears once per address instead of once per connect.
     * See {@link CertificateTrust}.
     */
    private static final String KEY_TRUSTED_CERT_ORIGINS = "trusted_cert_origins";
    private static final String KEY_THEME = "theme_base";
    private static final String KEY_THEME_BG = "theme_bg";
    private static final String KEY_THEME_TEXT = "theme_text";
    private static final String KEY_THEME_TEXT_SECONDARY = "theme_text_secondary";
    private static final String KEY_THEME_ACCENT = "theme_accent";
    /** User-selected app language ("zh"/"en"), synced from the Web frontend via the bridge. */
    private static final String KEY_LANGUAGE = "user_language";
    private static final String TAG = "ClawBench";
    private static final String LOGIN_HTML_URL = "file:///android_asset/login.html";

    static MainActivity instance;

    /** Whether the app is currently in the foreground (between onResume and onPause). */
    static volatile boolean isForeground = false;

    WebView webView;
    private ProgressBar progressBar;
    private View splashScreen;
    private ImageView splashSweep;
    private TextView splashProgress;
    private View splashCancelButton;
    private ObjectAnimator sweepAnimator;
    private SharedPreferences prefs;

    /**
     * 左栏「浏览器」页签里的网页视图（原生，盖在页签的网页区上）。
     *
     * 安卓的 WebView 里放不了另一个 WebView，所以页签的界面还是前端那一套，
     * 网页由这个视图盖在上面，位置由前端量好空白区再报过来。懒创建：不用
     * 这个页签的人不该多一个 WebView 占内存。见 {@link EmbeddedBrowser}。
     */
    EmbeddedBrowser embeddedBrowser;

    /** 根布局（网页视图要加到这里，位置按前端报来的空白区设）。 */
    @Override
    public FrameLayout browserRootContainer() {
        View root = findViewById(android.R.id.content);
        if (root instanceof FrameLayout) return (FrameLayout) root;
        return null;
    }

    /**
     * Phone-side read-aloud engine. Created once per Activity and driven from
     * the WebView bridge; null until onCreate so a destroyed Activity can never
     * be called back into.
     */
    private volatile SystemTtsEngine systemTts;

    // Tracks whether the WebView is showing a successfully loaded remote page.
    // When false (login page or load error), the WebView is hidden behind the dark background.
    private boolean webViewConnected = false;

    // Set to true in onReceivedError() — prevents onPageFinished() from
    // showing the WebView until the login page is displayed.
    // Android WebView calls onPageFinished() even for failed loads, so
    // without this guard the browser error page would flash briefly.
    private boolean loadErrorPending = false;

    // Connection timeout runnable: if the remote page hasn't loaded within
    // TIMEOUT_MS, navigate back to the login page. Prevents the user from
    // being stuck on a black screen when the server is unreachable or slow.
    private Runnable connectionTimeoutRunnable;
    private static final int CONNECTION_TIMEOUT_MS = 90_000;

    // Splash fail-safe runnable: armed in onPageFinished() once the remote page has
    // loaded. The JS app normally calls ClawBenchNative.dismissSplash() as soon as
    // Vue mounts; if that never arrives (JS init threw, or the bridge is missing on
    // an exotic WebView build) the splash would cover the app forever — the user
    // sees "正在初始化应用…" with no way out. This timer force-hides the splash so
    // the app is at least reachable, and logs the failure for diagnosis.
    private Runnable splashFailSafeRunnable;
    private static final int SPLASH_FAILSAFE_MS = 15_000;

    // Pending error message to deliver to the login page once it finishes loading.
    // Replaces the old fixed 300ms delay — see showLoginPage() and onPageFinished().
    private String pendingLoginErrorMessage = null;
    /** Error code for the pending login error, delivered to onConnectError(msg, code). */
    private String pendingLoginErrorCode = null;

    // Error codes passed to the login page's onConnectError(msg, code) so the
    // page can classify auth errors without matching localized message text.
    private static final String ERROR_CODE_PASSWORD = "password";
    private static final String ERROR_CODE_RATE_LIMIT = "rate_limit";

    // Set to true when the user has confirmed a self-signed SSL certificate at the OkHttp level.
    // When true, onReceivedSslError will auto-accept SSL errors for the current server,
    // because the user has already explicitly trusted the certificate.
    private boolean sslCertTrustedByUser = false;

    // File chooser state for WebView <input type="file"> support
    private ValueCallback<Uri[]> filePathCallback;
    private Uri cameraImageUri; // URI for camera capture image
    // The File behind cameraImageUri. Kept because the URI cannot be turned back
    // into a path: FileProvider hands out content://, whose getPath() is a
    // synthetic "/external_files/..." string that no File can delete.
    private File cameraImageFile;
    private Intent pendingFileChooserIntent; // WebView-built base intent, kept as the fallback
    // What the <input> actually asked for. The page has three distinct entries
    // (拍照 / 照片 / 上传文件) and each must reach its own app: wrapping them all
    // in a chooser showed the SAME "camera / photos / more" sheet three times,
    // which made the dedicated entries indistinguishable.
    private boolean pendingCaptureEnabled;
    private boolean pendingImagesOnly;
    private int pendingMode = WebChromeClient.FileChooserParams.MODE_OPEN;

    // Camera permission launcher — requests CAMERA runtime permission before
    // launching the camera intent. On many OEM ROMs (Xiaomi, Huawei, etc.),
    // ACTION_IMAGE_CAPTURE fails silently without the CAMERA permission granted,
    // even though AOSP doesn't strictly require it.
    private final ActivityResultLauncher<String> cameraPermissionLauncher =
            registerForActivityResult(new ActivityResultContracts.RequestPermission(), isGranted -> {
                if (isGranted) {
                    launchFileChooserWithCamera();
                } else {
                    AppLog.w(TAG, "CAMERA permission denied — opening the gallery/file picker instead");
                    launchFileChooserWithoutCamera();
                }
            });

    // Notification permission launcher (Android 13+) — required for foreground service notification
    private final ActivityResultLauncher<String> notificationPermissionLauncher =
            registerForActivityResult(new ActivityResultContracts.RequestPermission(), isGranted -> {
                if (!isGranted) {
                    AppLog.w(TAG, "POST_NOTIFICATIONS permission denied — tunnel notification will not show");
                }
            });

    // Media permission launcher — the WebView only asks us (via
    // onPermissionRequest) once a page calls getUserMedia, and the OS grant has
    // to happen first. The pending request is held so the answer can be relayed
    // back to the page instead of leaving it hanging.
    //
    // One slot for both audio and video: the page awaits its getUserMedia call,
    // so a second request while the dialog is up means the first one is already
    // dead. Requesting them together also matters — a mixed {audio,video}
    // request that only gets the microphone granted fails as a whole.
    private PermissionRequest pendingMicRequest;

    private final ActivityResultLauncher<String[]> micPermissionLauncher =
            registerForActivityResult(new ActivityResultContracts.RequestMultiplePermissions(), granted -> {
                PermissionRequest request = pendingMicRequest;
                pendingMicRequest = null;
                if (request == null) return;
                String[] grantable = MicPermissionPolicy.grantableResources(
                        request.getResources(),
                        holdsPermission(Manifest.permission.RECORD_AUDIO),
                        holdsPermission(Manifest.permission.CAMERA));
                if (grantable.length > 0) {
                    request.grant(grantable);
                } else {
                    AppLog.w(TAG, "media capture denied — voice input and camera unavailable");
                    request.deny();
                }
            });

    // ── Screen sharing (桌面共享) ────────────────────────────────────────────
    // Android has no getDisplayMedia, so the share runs on MediaProjection. Two
    // system dialogs stand between the click and the first frame:
    //   1. RECORD_AUDIO (only when system audio is requested) — AudioPlaybackCapture
    //      refuses to start without it, and the app may never have asked for the
    //      microphone (voice input is the only other consumer, and it is opt-in).
    //   2. The MediaProjection consent dialog, which cannot be skipped, cached or
    //      replayed: Android 14 requires a fresh grant for every session.
    // The two are chained rather than fired together so the user never sees two
    // dialogs stacked on top of each other.
    private ScreenShareOptions pendingScreenShareOptions;

    private final ActivityResultLauncher<String> screenShareAudioPermissionLauncher =
            registerForActivityResult(new ActivityResultContracts.RequestPermission(), isGranted -> {
                if (!isGranted && pendingScreenShareOptions != null) {
                    AppLog.w(TAG, "RECORD_AUDIO denied — sharing without system audio");
                    // Degrade instead of aborting: the picture is still useful.
                    pendingScreenShareOptions = pendingScreenShareOptions.withoutSystemAudio();
                }
                launchProjectionConsent();
            });

    private final ActivityResultLauncher<Intent> projectionConsentLauncher =
            registerForActivityResult(new ActivityResultContracts.StartActivityForResult(), result -> {
                ScreenShareOptions options = pendingScreenShareOptions;
                pendingScreenShareOptions = null;
                if (options == null) return;
                if (result.getResultCode() != Activity.RESULT_OK || result.getData() == null) {
                    AppLog.i(TAG, "screen share consent denied");
                    ScreenShareStatus.setDenied();
                    return;
                }
                installScreenShareTickListener();
                ScreenShareService.start(this, result.getResultCode(), result.getData(), options);
            });

    /**
     * Route capture progress into the page.
     *
     * <p>The service cannot touch the WebView (it has no reference and may
     * outlive it), so it publishes into ScreenShareStatus and calls this listener
     * instead. The page pulls the actual payload — that keeps the multi-hundred
     * kilobyte frames out of an evaluated script string and gives the WebView
     * natural backpressure: a frame it never takes is simply overwritten.
     */
    /**
     * Whether an OS runtime permission is currently held.
     *
     * A single place for the check so the WebView grant path cannot ask for one
     * permission and test another — the pair has to agree or getUserMedia is
     * granted a resource the OS will refuse.
     */
    private boolean holdsPermission(String permission) {
        return ContextCompat.checkSelfPermission(this, permission) == PackageManager.PERMISSION_GRANTED;
    }

    private void installScreenShareTickListener() {
        ScreenShareStatus.setTickListener(() -> {
            WebView view = webView;
            if (view == null) return;
            view.post(() -> {
                try {
                    view.evaluateJavascript(
                            "window.__clawbenchScreenTick&&window.__clawbenchScreenTick()", null);
                } catch (Exception e) {
                    AppLog.w(TAG, "screen tick dispatch failed", e);
                }
            });
        });
    }

    /** Start the consent chain. Called from the bridge. */
    void requestScreenCapture(ScreenShareOptions options) {
        // A second start while one is live would create a second
        // MediaProjection and overwrite the service's projection/imageReader/
        // virtualDisplay without releasing the old ones — the abandoned display
        // can never be released afterwards, so the system's "screen is being
        // shared" indicator stays on until the process dies. A WebView reload
        // clears the page's own state and makes this reachable in normal use.
        if (ScreenShareStartPolicy.shouldIgnoreStart(ScreenShareStatus.getState())) {
            AppLog.i(TAG, "screen share already "
                    + ScreenShareStatus.getState() + " — ignoring the start request");
            return;
        }
        pendingScreenShareOptions = options;
        ScreenShareStatus.beginRequesting();
        if (options.systemAudio
                && ContextCompat.checkSelfPermission(this, Manifest.permission.RECORD_AUDIO)
                != PackageManager.PERMISSION_GRANTED) {
            screenShareAudioPermissionLauncher.launch(Manifest.permission.RECORD_AUDIO);
            return;
        }
        launchProjectionConsent();
    }

    private void launchProjectionConsent() {
        ScreenShareOptions options = pendingScreenShareOptions;
        if (options == null) return;
        MediaProjectionManager manager =
                (MediaProjectionManager) getSystemService(Context.MEDIA_PROJECTION_SERVICE);
        if (manager == null) {
            pendingScreenShareOptions = null;
            ScreenShareStatus.setError("MediaProjectionManager unavailable");
            return;
        }
        try {
            projectionConsentLauncher.launch(manager.createScreenCaptureIntent());
        } catch (Exception e) {
            pendingScreenShareOptions = null;
            AppLog.e(TAG, "createScreenCaptureIntent failed", e);
            ScreenShareStatus.setError("cannot request screen capture");
        }
    }

    /** Stop capture and release the projection. Idempotent. */
    void stopScreenCaptureInternal() {
        pendingScreenShareOptions = null;
        ScreenShareStatus.setTickListener(null);
        ScreenShareService.stop(this);
        // The service resets the status again in onDestroy, but stopService is
        // asynchronous; clearing here makes "stopped" observable immediately for
        // a page that asks right after the click.
        ScreenShareStatus.reset();
    }

    // Activity result launcher for file chooser (replaces deprecated onActivityResult)
    private final ActivityResultLauncher<Intent> fileChooserLauncher =
            registerForActivityResult(new ActivityResultContracts.StartActivityForResult(), result -> {
                if (filePathCallback == null) return;
                Uri[] results = resolveFileChooserResult(result);
                // Use empty array instead of null for cancellation — some WebView implementations
                // fire the JS change event with stale file data when onReceiveValue(null) is called.
                // An empty array explicitly means "0 files selected".
                filePathCallback.onReceiveValue(results != null ? results : new Uri[0]);
                filePathCallback = null;
                // Clean up unused camera temp file if user didn't take a photo
                if (cameraImageUri != null
                        && (results == null || results.length == 0 || !cameraImageUri.equals(results[0]))) {
                    deleteCameraTempFile();
                }
                cameraImageUri = null;
                cameraImageFile = null;
            });

    /**
     * Delete the pre-created camera temp file, if the user did not end up
     * taking a photo.
     *
     * Uses the File kept alongside the URI. `new File(cameraImageUri.getPath())`
     * looked reasonable but could never work: the URI is a FileProvider
     * content:// URI, and `getPath()` returns a synthetic "/external_files/..."
     * string rather than the real location. The delete silently returned false
     * and every cancelled capture left a full-size JPEG in
     * getExternalFilesDir(Pictures) forever.
     *
     * Package-private for unit testing.
     */
    void deleteCameraTempFile() {
        if (cameraImageFile == null) return;
        if (!cameraImageFile.delete() && cameraImageFile.exists()) {
            // Best-effort: a failure here must not break the chooser result,
            // but a permanently growing Pictures dir is worth a log line.
            AppLog.w(TAG, "Failed to delete camera temp file: " + cameraImageFile.getAbsolutePath());
        }
        cameraImageFile = null;
    }

    /**
     * Resolve the file chooser activity result into the list of selected URIs.
     *
     * Returns null when nothing was selected (cancelled). Falls back to the
     * pre-created cameraImageUri when the result is RESULT_OK but carries no
     * data — ACTION_IMAGE_CAPTURE writes the photo to EXTRA_OUTPUT and returns
     * RESULT_OK with data==null, so the photo is only available via that URI.
     *
     * Package-private for unit testing.
     */
    Uri[] resolveFileChooserResult(androidx.activity.result.ActivityResult result) {
        if (result == null || result.getResultCode() != Activity.RESULT_OK) return null;
        Intent data = result.getData();
        Uri[] results = null;
        if (data != null) {
            String dataString = data.getDataString();
            if (dataString != null) {
                results = new Uri[]{ Uri.parse(dataString) };
            } else if (data.getClipData() != null) {
                // Multiple files selected
                int count = data.getClipData().getItemCount();
                results = new Uri[count];
                for (int i = 0; i < count; i++) {
                    results[i] = data.getClipData().getItemAt(i).getUri();
                }
            }
        }
        // Fall back to the camera FileProvider URI when the result carries
        // no data — ACTION_IMAGE_CAPTURE writes to EXTRA_OUTPUT and returns
        // RESULT_OK with data==null, so the photo is only available via the
        // pre-created cameraImageUri.
        if (results == null && cameraImageUri != null) {
            results = new Uri[]{ cameraImageUri };
        }
        return results;
    }

    // Map of ports currently being forwarded: port -> host (thread-safe for access from WebView background threads)
    final Map<Integer, String> forwardedPorts = new java.util.concurrent.ConcurrentHashMap<>();

    // Volume key interception mode: when true, volume up/down are forwarded to WebView
    // as JS calls instead of adjusting system volume. Controlled by the terminal panel.
    private volatile boolean volumeKeyMode = false;

    // Pending navigation from a notification tap that occurred before the WebView
    // was loaded (cold start). Consumed by WebAppInterface.getPendingNavigation().
    public org.json.JSONObject pendingNavigation = null;

    // Share that was imported before the page could accept it (cold start):
    // the WebView is still on the login page or the splash, where nobody is
    // listening. Consumed by WebAppInterface.getPendingShareImport() once the
    // app has a project, then cleared — one share must be attached once.
    public String pendingShareImport = null;

    // Fullscreen video state: managed by WebChromeClient.onShowCustomView/onHideCustomView
    private View customView;
    private WebChromeClient.CustomViewCallback customViewCallback;
    private int originalOrientation;

    @Override
    protected void onCreate(Bundle savedInstanceState) {
        // Install splash screen before super.onCreate to override Android 12+ system splash
        SplashScreen.installSplashScreen(this);
        super.onCreate(savedInstanceState);

        instance = this;

        // Check if launched from notification
        logLaunchIntent(getIntent());

        // Handle Share In (files shared from other apps)
        handleShareIntent(getIntent());

        // Initialize trust-all SSL for self-signed HTTPS servers (used by BackgroundService)
        BackgroundService.initTrustAllSSL();

        setContentView(R.layout.activity_main);

        webView = findViewById(R.id.webView);
        progressBar = findViewById(R.id.progressBar);
        splashScreen = findViewById(R.id.splashScreen);
        splashSweep = findViewById(R.id.splashSweep);
        splashProgress = findViewById(R.id.splashProgress);
        splashCancelButton = findViewById(R.id.splashCancelButton);
        if (splashCancelButton != null) {
            // Follow the in-app language choice rather than only the system
            // locale (the layout's @string/splash_cancel is system-locale based).
            if (splashCancelButton instanceof TextView) {
                ((TextView) splashCancelButton).setText(userLangString(R.string.splash_cancel));
            }
            splashCancelButton.setOnClickListener(v -> {
                AppLog.i(TAG, "User cancelled connection — returning to login page");
                webView.stopLoading();
                showLoginPage(null);
            });
        }

        // Start sweep rotation animation on splash screen
        if (splashSweep != null) {
            sweepAnimator = ObjectAnimator.ofFloat(splashSweep, View.ROTATION, 0f, 360f);
            sweepAnimator.setDuration(1600);
            sweepAnimator.setInterpolator(new LinearInterpolator());
            sweepAnimator.setRepeatCount(ValueAnimator.INFINITE);
            sweepAnimator.start();
        }

        prefs = getSharedPreferences(PREFS_NAME, MODE_PRIVATE);

        // Apply theme-based colors to native UI (status bar, nav bar, splash)
        applyThemeColors();

        // Clean up the legacy version-mismatch skip preference. The gate is now native
        // and intentionally never persists a skip (the dialog re-appears every launch),
        // so this key is unused — removing it avoids confusion with older installs.
        if (prefs.contains("skip_version_mismatch")) {
            prefs.edit().remove("skip_version_mismatch").apply();
        }

        // Request notification permission (Android 13+) — required for foreground service notification
        requestNotificationPermission();

        // Auto-restore BackgroundService if there are previously saved ports.
        // This ensures the SSH tunnel and its notification are active immediately on cold start,
        // without waiting for the WebView to load and syncToNative() to fire.
        restoreBackgroundServiceIfNeeded();

        // Connection manager: this phone is a bridge automatically once a
        // login session exists. Start the channel for the active server (it
        // waits for the session cookie when the user is not signed in yet).
        DeviceChannel.startIfPaired(this, prefs.getString(KEY_SERVER_URL, ""));

        setupWebView();

        // Auto-connect if there's a saved URL (user has configured before).
        // This preserves the original behavior: returning users go straight
        // to the app. Only first-time users see the login page.

        // Load saved URL or show configuration dialog
        // Migration: clear QR-auth sentinel ("__qr__") from previous QR scan login feature.
        // Treat it as "no password" — rely on session cookie instead.
        String savedUrl = prefs.getString(KEY_SERVER_URL, null);
        if ("__qr__".equals(prefs.getString(KEY_SSH_PASSWORD, null))) {
            prefs.edit().remove(KEY_SSH_PASSWORD).apply();
        }
        if (savedUrl != null && !savedUrl.isEmpty()) {
            // Resolve the password for THIS server (the list is per-server; the
            // legacy global slot only counts when it belongs to this URL). A
            // removed active server leaves savedUrl empty and lands on the
            // login page instead of reconnecting to a deleted server.
            String savedPassword = savedPasswordFor(savedUrl);
            // Auto-reconnect: use pre-authentication to verify server is reachable
            // before loading the WebView. This prevents Chrome's built-in error page.
            // WebView is already GONE (set in setupWebView), so no white flash.
            if (!savedPassword.isEmpty()) {
                authenticateAndNavigate(savedUrl, savedPassword);
            } else {
                // No password: rely on session cookie
                checkConnectivityAndNavigate(savedUrl);
            }
        } else {
            webView.loadUrl(LOGIN_HTML_URL);
        }
    }

    /**
     * Apply theme-based colors to native UI elements: status bar, navigation bar,
     * and the splash overlay. Reads the persisted theme ID and resolves it through
     * {@link ThemePalette}, which is the single native source of truth for theme
     * colors — the version-mismatch dialog reads the same table, so the two can no
     * longer disagree on cold start. Called on create and whenever setTheme() is
     * invoked from the WebView.
     */
    private void applyThemeColors() {
        ThemePalette palette = ThemePalette.current(this);
        int bgPrimary = palette.bgPrimary;
        int bgSecondary = palette.bgSecondary;
        int textPrimary = palette.textPrimary;
        int textMuted = palette.textMuted;
        int textHint = palette.textHint;
        boolean isLight = palette.light;

        // Status bar and navigation bar colors
        getWindow().setStatusBarColor(bgSecondary);
        getWindow().setNavigationBarColor(bgPrimary);

        // Light/dark system bar icons (time, battery, nav buttons)
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.R) {
            // API 30+: WindowInsetsController replaces deprecated SYSTEM_UI_FLAG_LIGHT_*
            android.view.WindowInsetsController controller =
                getWindow().getDecorView().getWindowInsetsController();
            if (controller != null) {
                if (isLight) {
                    controller.setSystemBarsAppearance(
                        android.view.WindowInsetsController.APPEARANCE_LIGHT_STATUS_BARS
                        | android.view.WindowInsetsController.APPEARANCE_LIGHT_NAVIGATION_BARS,
                        android.view.WindowInsetsController.APPEARANCE_LIGHT_STATUS_BARS
                        | android.view.WindowInsetsController.APPEARANCE_LIGHT_NAVIGATION_BARS);
                } else {
                    controller.setSystemBarsAppearance(0,
                        android.view.WindowInsetsController.APPEARANCE_LIGHT_STATUS_BARS
                        | android.view.WindowInsetsController.APPEARANCE_LIGHT_NAVIGATION_BARS);
                }
            }
        } else if (isLight) {
            // API 23-29: legacy flags (only set for light theme; dark is the default)
            int flags = View.SYSTEM_UI_FLAG_LIGHT_STATUS_BAR;
            if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.O) {
                flags |= View.SYSTEM_UI_FLAG_LIGHT_NAVIGATION_BAR;
            }
            getWindow().getDecorView().setSystemUiVisibility(
                getWindow().getDecorView().getSystemUiVisibility() | flags);
        } else {
            // API 23-29 dark: only clear flags that exist on the current API level
            int flags = View.SYSTEM_UI_FLAG_LIGHT_STATUS_BAR;
            if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.O) {
                flags |= View.SYSTEM_UI_FLAG_LIGHT_NAVIGATION_BAR;
            }
            getWindow().getDecorView().setSystemUiVisibility(
                getWindow().getDecorView().getSystemUiVisibility() & ~flags);
        }

        // Splash overlay colors
        if (splashScreen != null) {
            splashScreen.setBackgroundColor(bgPrimary);
            View inner = ((android.view.ViewGroup) splashScreen).getChildAt(0);
            if (inner instanceof android.view.ViewGroup) {
                android.view.ViewGroup layout = (android.view.ViewGroup) inner;
                for (int i = 0; i < layout.getChildCount(); i++) {
                    View child = layout.getChildAt(i);
                    if (child instanceof TextView
                        && child.getId() != R.id.splashProgress
                        && child.getId() != R.id.splashCancelButton) {
                        ((TextView) child).setTextColor(textPrimary);
                    }
                }
            }
        }
        if (splashProgress != null) {
            splashProgress.setTextColor(textMuted);
        }
        if (splashCancelButton instanceof TextView) {
            ((TextView) splashCancelButton).setTextColor(textHint);
        }
    }

    /**
     * Show the native splash screen overlay and start the sweep animation.
     * Used when connecting to a new server from the login page.
     */
    private void showSplash() {
        if (splashScreen == null) return;
        splashScreen.setAlpha(1f);
        splashScreen.setVisibility(View.VISIBLE);
        if (splashProgress != null) {
            splashProgress.setVisibility(View.VISIBLE);
            splashProgress.setText(userLangString(R.string.splash_status_connecting));
        }
        if (splashCancelButton != null) {
            // Refresh the cancel label each time the splash shows so a
            // language change inside the app takes effect on the next
            // connect (onCreate's initial set only covers cold start).
            if (splashCancelButton instanceof TextView) {
                ((TextView) splashCancelButton).setText(userLangString(R.string.splash_cancel));
            }
            splashCancelButton.setVisibility(View.VISIBLE);
        }
        if (splashSweep != null && sweepAnimator == null) {
            sweepAnimator = ObjectAnimator.ofFloat(splashSweep, View.ROTATION, 0f, 360f);
            sweepAnimator.setDuration(1600);
            sweepAnimator.setInterpolator(new LinearInterpolator());
            sweepAnimator.setRepeatCount(ValueAnimator.INFINITE);
            sweepAnimator.start();
        }
    }

    /**
     * Dismiss the native splash screen with a fade-out animation.
     * Called when the remote WebView page finishes loading successfully,
     * or from JS via ClawBenchNative.dismissSplash() when Vue finishes mounting.
     */
    private void dismissSplash() {
        cancelSplashFailSafe();
        if (splashScreen == null || splashScreen.getVisibility() != View.VISIBLE) return;
        if (sweepAnimator != null) {
            sweepAnimator.cancel();
            sweepAnimator = null;
        }
        if (splashProgress != null) {
            splashProgress.setVisibility(View.GONE);
        }
        if (splashCancelButton != null) {
            splashCancelButton.setVisibility(View.GONE);
        }
        splashScreen.animate()
                .alpha(0f)
                .setDuration(200)
                .withEndAction(() -> splashScreen.setVisibility(View.GONE))
                .start();
    }

    /**
     * Arm the splash fail-safe. Called from onPageFinished() when a remote page has
     * loaded: the JS app should dismiss the splash on its own, but if it never does
     * (init threw before reaching dismissSplash, or the bridge is unavailable) the
     * user would be stuck on the splash with no way forward. The timer force-hides
     * the splash and logs the failure so it surfaces in client.log.
     */
    private void startSplashFailSafe() {
        cancelSplashFailSafe();
        splashFailSafeRunnable = () -> {
            if (isFinishing() || isDestroyed()) return;
            if (splashScreen == null || splashScreen.getVisibility() != View.VISIBLE) return;
            AppLog.w(TAG, "Splash fail-safe fired after " + SPLASH_FAILSAFE_MS
                    + "ms — JS never called dismissSplash(); forcing splash hidden");
            webView.setVisibility(View.VISIBLE);
            dismissSplash();
        };
        webView.postDelayed(splashFailSafeRunnable, SPLASH_FAILSAFE_MS);
    }

    /**
     * Cancel any pending splash fail-safe timer. Called whenever the splash is
     * dismissed (JS-driven or forced) so a later page load doesn't inherit a
     * stale timer.
     */
    private void cancelSplashFailSafe() {
        if (splashFailSafeRunnable != null) {
            // webView is null once destroyWebView() has run; a stale timer must
            // still be dropped, it just has nothing to be removed from.
            if (webView != null) webView.removeCallbacks(splashFailSafeRunnable);
            splashFailSafeRunnable = null;
        }
    }

    /**
     * Map WebView progress percentage to a localized status string.
     * After ~70% Chromium stops tracking JS-driven work meaningfully,
     * so we use stage-based text instead of raw percentages.
     */
    private String getSplashStatusText(int progress) {
        if (progress < 30) {
            return userLangString(R.string.splash_status_connecting);
        } else if (progress < 60) {
            return userLangString(R.string.splash_status_loading);
        } else if (progress < 90) {
            return userLangString(R.string.splash_status_rendering);
        } else {
            return userLangString(R.string.splash_status_finishing);
        }
    }

    /**
     * Resolve the user's selected language: "zh", "en", or the system locale
     * language as a fallback. Preference order:
     *   1. KEY_LANGUAGE prefs — persisted via the setLanguage bridge when the
     *      Web frontend switches language (most reliable, survives cookie
     *      domain/WebView-timing issues).
     *   2. clawbench-locale cookie (port-scoped cb{port}_clawbench-locale on
     *      non-default ports), which the Web frontend also writes.
     *   3. System locale.
     */
    String resolveUserLanguage() {
        try {
            String saved = prefs.getString(KEY_LANGUAGE, "");
            if ("zh".equals(saved) || "en".equals(saved)) {
                return saved;
            }
            String serverUrl = prefs.getString(KEY_SERVER_URL, "");
            if (!serverUrl.isEmpty()) {
                String cookies = CookieManager.getInstance().getCookie(serverUrl);
                if (cookies != null) {
                    int port = Uri.parse(serverUrl).getPort();
                    String plainKey = "clawbench-locale=";
                    String scopedKey = (port > 0 && port != 20000)
                            ? "cb" + port + "_clawbench-locale=" : null;
                    // Prefer the port-scoped cookie on non-default ports so a
                    // per-port language choice wins over the default cookie.
                    if (scopedKey != null) {
                        String lang = localeFromCookies(cookies, scopedKey);
                        if (lang != null) {
                            return lang;
                        }
                    }
                    String lang = localeFromCookies(cookies, plainKey);
                    if (lang != null) {
                        return lang;
                    }
                }
            }
        } catch (Exception e) {
            AppLog.w(TAG, "resolveUserLanguage cookie read failed", e);
        }
        return Locale.getDefault().getLanguage();
    }

    /** Extract a valid zh/en locale value for a cookie key prefix, or null. */
    private static String localeFromCookies(String cookies, String keyPrefix) {
        for (String part : cookies.split(";")) {
            String c = part.trim();
            if (c.startsWith(keyPrefix)) {
                String lang = c.substring(c.indexOf('=') + 1);
                if ("zh".equals(lang) || "en".equals(lang)) {
                    return lang;
                }
            }
        }
        return null;
    }

    /**
     * Resolve a string resource in the user's selected language (see
     * resolveUserLanguage). Android resources normally follow the system
     * locale; this forces the zh/en resource set that matches the in-app
     * language choice so native UI (splash page, SSL dialog) follows the
     * user's setting.
     */
    String userLangString(int resId) {
        try {
            String lang = resolveUserLanguage();
            Locale target = "zh".equals(lang)
                    ? Locale.SIMPLIFIED_CHINESE : Locale.ENGLISH;
            android.content.res.Configuration config = new android.content.res.Configuration(
                    getResources().getConfiguration());
            config.setLocale(target);
            android.content.Context localized = createConfigurationContext(config);
            return localized.getString(resId);
        } catch (Exception e) {
            return getString(resId);
        }
    }

    /** userLangString with format args, e.g. userLangString(resId, statusCode). */
    String userLangString(int resId, Object... formatArgs) {
        try {
            String lang = resolveUserLanguage();
            Locale target = "zh".equals(lang)
                    ? Locale.SIMPLIFIED_CHINESE : Locale.ENGLISH;
            android.content.res.Configuration config = new android.content.res.Configuration(
                    getResources().getConfiguration());
            config.setLocale(target);
            android.content.Context localized = createConfigurationContext(config);
            return localized.getString(resId, formatArgs);
        } catch (Exception e) {
            return getString(resId, formatArgs);
        }
    }

    @SuppressLint("SetJavaScriptEnabled")
    private void setupWebView() {
        // Set WebView background to transparent to prevent white flash during cold start.
        // The window background (windowBackground=#0d1117) is visible behind the transparent
        // WebView, creating a seamless dark-to-content transition.
        webView.setBackgroundColor(0x00000000);

        // Start with GONE so the WebView is completely excluded from layout/draw
        // until the first page begins loading. This prevents the default white
        // background from rendering even a single frame.
        webView.setVisibility(View.GONE);

        WebSettings settings = webView.getSettings();

        // Core web features
        settings.setJavaScriptEnabled(true);
        settings.setDomStorageEnabled(true);
        settings.setDatabaseEnabled(true);
        settings.setCacheMode(WebSettings.LOAD_DEFAULT);

        // Critical: allow audio.play() without user gesture (enables TTS in lock screen)
        settings.setMediaPlaybackRequiresUserGesture(false);

        // Allow mixed content (HTTP API calls from HTTPS page, or vice versa)
        settings.setMixedContentMode(WebSettings.MIXED_CONTENT_ALWAYS_ALLOW);

        // File access for uploads
        settings.setAllowFileAccess(true);
        settings.setAllowContentAccess(true);

        // Responsive layout
        settings.setUseWideViewPort(true);
        settings.setLoadWithOverviewMode(true);

        // Enable smooth scrolling
        webView.setOverScrollMode(WebView.OVER_SCROLL_NEVER);

        // Set custom user agent
        String ua = settings.getUserAgentString();
        settings.setUserAgentString(ua + " ClawBench-Android/1.0");

        // JavaScript interface for native bridge
        webView.addJavascriptInterface(new WebAppInterface(this), "ClawBenchNative");

        // Phone-side read-aloud. Constructing it is cheap; the TextToSpeech
        // service is bound lazily on the first status/speak call, so users who
        // never turn the feature on pay nothing.
        systemTts = new SystemTtsEngine(this, new SystemTtsEngine.Listener() {
            @Override
            public void onState(String utteranceId, String state, String message) {
                dispatchTtsState(utteranceId, state, message);
            }

            @Override
            public void onInit(String status) {
                dispatchTtsInit(status);
            }
        });

        // Add 引用 / 评论 to the WebView's own text-selection menu. A plain
        // WebView has no API for this, so the view is a ClawBenchWebView
        // (declared in activity_main.xml) that overrides startActionMode.
        if (webView instanceof ClawBenchWebView) {
            ((ClawBenchWebView) webView).setSelectionActionListener(this::dispatchSelectionAction);
        }

        // Register WebView reference with BackgroundService for safe UI callbacks
        BackgroundService.updateWebViewRef(webView);
        // 前端页面登记处：原生要把浏览器结果 / 状态送进这个页面时找它（不再经过
        // 会被任意实例清空的 MainActivity.instance）。
        FrontendBridge.register(webView);

        // WebView client for navigation and error handling
        webView.setWebViewClient(new ClawBenchWebViewClient());

        // Chrome client for progress and file chooser
        webView.setWebChromeClient(new WebChromeClient() {
            @Override
            public boolean onConsoleMessage(ConsoleMessage consoleMessage) {
                String tag = "WebView:" + consoleMessage.messageLevel();
                String msg = consoleMessage.message() + " (" + consoleMessage.sourceId() + ":" + consoleMessage.lineNumber() + ")";
                switch (consoleMessage.messageLevel()) {
                    case ERROR:
                        AppLog.e(tag, msg);
                        break;
                    case WARNING:
                        AppLog.w(tag, msg);
                        break;
                    default:
                        AppLog.d(tag, msg);
                        break;
                }
                return true;
            }

            @Override
            public void onProgressChanged(WebView view, int newProgress) {
                if (newProgress < 100) {
                    progressBar.setVisibility(View.VISIBLE);
                    if (splashProgress != null && splashScreen != null && splashScreen.getVisibility() == View.VISIBLE) {
                        splashProgress.setVisibility(View.VISIBLE);
                        splashProgress.setText(getSplashStatusText(newProgress));
                    }
                } else {
                    progressBar.setVisibility(View.GONE);
                    if (splashProgress != null) {
                        splashProgress.setVisibility(View.VISIBLE);
                        splashProgress.setText(userLangString(R.string.splash_status_initializing));
                    }
                }
            }

            @Override
            public boolean onShowFileChooser(WebView webView, ValueCallback<Uri[]> callback, FileChooserParams fileChooserParams) {
                // Cancel any previous pending request
                if (filePathCallback != null) {
                    filePathCallback.onReceiveValue(null);
                }
                filePathCallback = callback;

                // Build the intent from the <input>'s accept/multiple attributes.
                Intent pickerIntent;
                try {
                    pickerIntent = fileChooserParams.createIntent();
                } catch (Exception e) {
                    // Fallback: generic file picker
                    pickerIntent = new Intent(Intent.ACTION_GET_CONTENT);
                    pickerIntent.addCategory(Intent.CATEGORY_OPENABLE);
                    pickerIntent.setType("*/*");
                    if (fileChooserParams.getMode() == FileChooserParams.MODE_OPEN_MULTIPLE) {
                        pickerIntent.putExtra(Intent.EXTRA_ALLOW_MULTIPLE, true);
                    }
                }

                // Route each entry to its own app. The page has three distinct
                // buttons (拍照 / 照片 / 上传文件); wrapping them all in a chooser
                // showed the SAME sheet three times and made the dedicated
                // entries pointless.
                pendingFileChooserIntent = pickerIntent;
                pendingCaptureEnabled = isCaptureRequested(fileChooserParams);
                pendingImagesOnly = isImageOnlyRequest(fileChooserParams);
                pendingMode = fileChooserParams.getMode();

                // Only the camera needs a runtime permission. A gallery or file
                // request must not ask for camera access it will never use.
                if (pendingCaptureEnabled) {
                    if (ContextCompat.checkSelfPermission(MainActivity.this, Manifest.permission.CAMERA)
                            == PackageManager.PERMISSION_GRANTED) {
                        launchFileChooserWithCamera();
                    } else {
                        cameraPermissionLauncher.launch(Manifest.permission.CAMERA);
                    }
                } else {
                    launchFileChooserWithoutCamera();
                }
                return true;
            }

            @Override
            public void onPermissionRequest(PermissionRequest request) {
                // getUserMedia is denied by default in a WebView: the page gets
                // NotAllowedError unless this callback grants the resource AND
                // the app holds the matching OS permission. Voice input needs
                // the microphone, a video meeting's camera needs the camera.
                String[] requested = request.getResources();
                if (!MicPermissionPolicy.wantsAudio(requested)
                        && !MicPermissionPolicy.wantsVideo(requested)) {
                    AppLog.w(TAG, "WebView permission request denied (no audio or video capture)");
                    request.deny();
                    return;
                }
                String[] grantable = MicPermissionPolicy.grantableResources(
                        requested,
                        holdsPermission(Manifest.permission.RECORD_AUDIO),
                        holdsPermission(Manifest.permission.CAMERA));
                // Ask for exactly the missing OS permissions, together: a mixed
                // {audio,video} request granted only half of it fails as a whole,
                // and two stacked dialogs would be worse than one.
                List<String> missing = new ArrayList<>();
                if (MicPermissionPolicy.wantsAudio(requested)
                        && !holdsPermission(Manifest.permission.RECORD_AUDIO)) {
                    missing.add(Manifest.permission.RECORD_AUDIO);
                }
                if (MicPermissionPolicy.wantsVideo(requested)
                        && !holdsPermission(Manifest.permission.CAMERA)) {
                    missing.add(Manifest.permission.CAMERA);
                }
                if (missing.isEmpty()) {
                    request.grant(grantable);
                    return;
                }
                // Supersede any request still waiting on the dialog — a second
                // getUserMedia call must not leave the first page hanging.
                if (pendingMicRequest != null) {
                    pendingMicRequest.deny();
                }
                pendingMicRequest = request;
                micPermissionLauncher.launch(missing.toArray(new String[0]));
            }

            @Override
            public void onShowCustomView(View view, CustomViewCallback callback) {
                // If already in fullscreen, dismiss the previous one first
                if (customView != null) {
                    onHideCustomView();
                    return;
                }
                customView = view;
                customViewCallback = callback;

                // Save current orientation and switch to landscape for video
                originalOrientation = getRequestedOrientation();
                setRequestedOrientation(android.content.pm.ActivityInfo.SCREEN_ORIENTATION_SENSOR_LANDSCAPE);

                // Hide the WebView and show the custom fullscreen view
                webView.setVisibility(View.GONE);
                FrameLayout container = findViewById(R.id.webView).getParent() instanceof FrameLayout
                        ? (FrameLayout) findViewById(R.id.webView).getParent() : null;
                if (container != null) {
                    container.addView(view, new FrameLayout.LayoutParams(
                            FrameLayout.LayoutParams.MATCH_PARENT,
                            FrameLayout.LayoutParams.MATCH_PARENT));
                }

                // Hide system UI for immersive fullscreen
                getWindow().getDecorView().setSystemUiVisibility(
                        View.SYSTEM_UI_FLAG_IMMERSIVE_STICKY
                        | View.SYSTEM_UI_FLAG_FULLSCREEN
                        | View.SYSTEM_UI_FLAG_HIDE_NAVIGATION
                        | View.SYSTEM_UI_FLAG_LAYOUT_FULLSCREEN
                        | View.SYSTEM_UI_FLAG_LAYOUT_HIDE_NAVIGATION
                        | View.SYSTEM_UI_FLAG_LAYOUT_STABLE);
            }

            @Override
            public void onHideCustomView() {
                if (customView == null) return;

                // Remove the custom view
                FrameLayout container = customView.getParent() instanceof FrameLayout
                        ? (FrameLayout) customView.getParent() : null;
                if (container != null) {
                    container.removeView(customView);
                }
                customView = null;

                // Restore orientation
                setRequestedOrientation(originalOrientation);

                // Show the WebView again
                webView.setVisibility(View.VISIBLE);

                if (customViewCallback != null) {
                    customViewCallback.onCustomViewHidden();
                    customViewCallback = null;
                }

                // Restore system UI
                getWindow().getDecorView().setSystemUiVisibility(View.SYSTEM_UI_FLAG_VISIBLE);
            }
        });

        // Enable cookies (needed for auth session)
        CookieManager.getInstance().setAcceptThirdPartyCookies(webView, true);

        // Handle file downloads via DownloadManager
        webView.setDownloadListener((url, userAgent, contentDisposition, mimetype, contentLength) -> {
            try {
                DownloadManager.Request request = new DownloadManager.Request(Uri.parse(url));
                // Carry auth cookies so the download is authorized
                String cookies = CookieManager.getInstance().getCookie(url);
                if (cookies != null) {
                    request.addRequestHeader("Cookie", cookies);
                }
                request.setMimeType(mimetype);
                String fileName = getDownloadFileName(url, contentDisposition);
                request.setTitle(fileName);
                request.setDescription(getString(R.string.download_description));
                request.allowScanningByMediaScanner();
                request.setNotificationVisibility(
                        DownloadManager.Request.VISIBILITY_VISIBLE_NOTIFY_COMPLETED);
                request.setDestinationInExternalPublicDir(
                        Environment.DIRECTORY_DOWNLOADS, "ClawBench/" + fileName);

                DownloadManager dm = (DownloadManager) getSystemService(Context.DOWNLOAD_SERVICE);
                long downloadId = dm.enqueue(request);
                Toast.makeText(this, R.string.download_started, Toast.LENGTH_SHORT).show();

                // For APK files, automatically trigger installer when download completes
                if (fileName.toLowerCase().endsWith(".apk")) {
                    waitForApkInstall(dm, downloadId, fileName);
                }
            } catch (Exception e) {
                AppLog.e(TAG, "Download failed", e);
                Toast.makeText(this, R.string.download_failed, Toast.LENGTH_SHORT).show();
            }
        });
    }

    /**
     * Determine the download file name.
     * Priority: Content-Disposition header > URL path (without query params) > "download".
     *
     * 解析与清洗只有一份：{@link BrowserDownloads#fileNameFrom}（浏览器页面那条
     * 路也用它）。这里只是转发——两份实现迟早会漂移（一边清了 `..` 另一边没清）。
     */
    private String getDownloadFileName(String url, String contentDisposition) {
        return BrowserDownloads.fileNameFrom(url, contentDisposition);
    }

    /** How long an APK download may take before we give up waiting. */
    private static final long APK_POLL_MAX_MS = 10 * 60 * 1000;
    /** How often the APK download is polled. */
    private static final long APK_POLL_INTERVAL_MS = 500;

    /** Outcome of waiting for a DownloadManager APK download to finish. */
    enum ApkDownloadStatus {
        /** Finished successfully — the APK is ready to install. */
        SUCCESS,
        /** DownloadManager reported a failure. */
        FAILED,
        /** The download did not finish within the deadline. */
        TIMEOUT,
        /** DownloadManager has no record of the id (e.g. the download was removed). */
        NO_RESULT,
    }

    /** Result of {@link #awaitApkDownload}: a status plus the failure reason, if any. */
    static final class ApkDownloadOutcome {
        final ApkDownloadStatus status;
        /** DownloadManager COLUMN_REASON, or -1 when not applicable. */
        final int reason;

        ApkDownloadOutcome(ApkDownloadStatus status, int reason) {
            this.status = status;
            this.reason = reason;
        }
    }

    /**
     * Poll DownloadManager until the APK download reaches a terminal state.
     *
     * <p>Extracted from {@link #waitForApkInstall} so the terminal-state handling
     * (success / failure / timeout / vanished) is unit-testable without a device.
     * Blocking: callers run it on a worker thread.
     *
     * @param dm             DownloadManager to query
     * @param downloadId     id returned by {@code enqueue}
     * @param maxPollMs      give up after this long
     * @param pollIntervalMs sleep between polls while still in progress
     */
    static ApkDownloadOutcome awaitApkDownload(DownloadManager dm, long downloadId,
                                               long maxPollMs, long pollIntervalMs) {
        long startTime = System.currentTimeMillis();
        while (true) {
            if (System.currentTimeMillis() - startTime > maxPollMs) {
                return new ApkDownloadOutcome(ApkDownloadStatus.TIMEOUT, -1);
            }
            DownloadManager.Query query = new DownloadManager.Query().setFilterById(downloadId);
            try (android.database.Cursor cursor = dm.query(query)) {
                if (cursor == null || !cursor.moveToFirst()) {
                    return new ApkDownloadOutcome(ApkDownloadStatus.NO_RESULT, -1);
                }
                int status = cursor.getInt(
                        cursor.getColumnIndexOrThrow(DownloadManager.COLUMN_STATUS));
                if (status == DownloadManager.STATUS_SUCCESSFUL) {
                    return new ApkDownloadOutcome(ApkDownloadStatus.SUCCESS, -1);
                }
                if (status == DownloadManager.STATUS_FAILED) {
                    int reasonIdx = cursor.getColumnIndex(DownloadManager.COLUMN_REASON);
                    int reason = reasonIdx >= 0 ? cursor.getInt(reasonIdx) : -1;
                    return new ApkDownloadOutcome(ApkDownloadStatus.FAILED, reason);
                }
            }
            try {
                Thread.sleep(pollIntervalMs);
            } catch (InterruptedException e) {
                Thread.currentThread().interrupt();
                return new ApkDownloadOutcome(ApkDownloadStatus.NO_RESULT, -1);
            }
        }
    }

    /**
     * Resolve the downloaded APK as a URI the system installer can read, or null.
     *
     * <p>Uses {@link DownloadManager#getUriForDownloadedFile}, which is the only
     * reliable way to reach the file under scoped storage: since Android 10 the
     * app has no filesystem access to the public Downloads directory, so both
     * {@code COLUMN_LOCAL_URI} (a synthetic {@code content://downloads/...} path)
     * and a direct {@code File} lookup on the Downloads dir fail. The returned URI
     * is readable by the installer once the intent carries
     * {@code FLAG_GRANT_READ_URI_PERMISSION}.
     */
    static Uri resolveApkInstallUri(DownloadManager dm, long downloadId) {
        try {
            return dm.getUriForDownloadedFile(downloadId);
        } catch (Exception e) {
            AppLog.w(TAG, "getUriForDownloadedFile failed", e);
            return null;
        }
    }

    /**
     * Poll DownloadManager until the APK download completes, then launch the system installer.
     * Called from both DownloadListener (file manager downloads) and WebAppInterface.downloadUrl().
     *
     * <p>Every failure path surfaces a toast — previously they were silent, so a
     * failed download (e.g. {@code /api/apk} returning 404) left the user with no
     * feedback at all.
     */
    private void waitForApkInstall(DownloadManager dm, long downloadId, String fileName) {
        new Thread("APK-Install-Wait") {
            @Override
            public void run() {
                try {
                    ApkDownloadOutcome outcome =
                            awaitApkDownload(dm, downloadId, APK_POLL_MAX_MS, APK_POLL_INTERVAL_MS);
                    switch (outcome.status) {
                        case TIMEOUT:
                            AppLog.w(TAG, "APK download polling timed out");
                            toastOnUiThread(R.string.apk_download_failed);
                            return;
                        case NO_RESULT:
                            AppLog.w(TAG, "Download query returned no results for APK");
                            toastOnUiThread(R.string.apk_download_failed);
                            return;
                        case FAILED:
                            AppLog.w(TAG, "APK download failed, reason=" + outcome.reason);
                            toastOnUiThread(R.string.apk_download_failed);
                            return;
                        default:
                            break;
                    }

                    AppLog.i(TAG, "APK download complete");

                    Uri apkUri = resolveApkInstallUri(dm, downloadId);
                    if (apkUri == null) {
                        AppLog.w(TAG, "No installable URI for downloaded APK (id=" + downloadId + ")");
                        toastOnUiThread(R.string.apk_install_failed);
                        return;
                    }
                    launchApkInstaller(apkUri);
                } catch (Exception e) {
                    AppLog.e(TAG, "waitForApkInstall failed", e);
                    toastOnUiThread(R.string.apk_install_failed);
                }
            }
        }.start();
    }

    /**
     * Launch the system package installer for {@code apkUri}, asking for the
     * "install unknown apps" permission first on Android 8+ when it is missing.
     */
    void launchApkInstaller(Uri apkUri) {
        if (android.os.Build.VERSION.SDK_INT >= android.os.Build.VERSION_CODES.O
                && !getPackageManager().canRequestPackageInstalls()) {
            runOnUiThread(() -> {
                try {
                    Intent settingsIntent =
                            new Intent(Settings.ACTION_MANAGE_UNKNOWN_APP_SOURCES);
                    settingsIntent.setData(Uri.parse("package:" + getPackageName()));
                    settingsIntent.addFlags(Intent.FLAG_ACTIVITY_NEW_TASK);
                    startActivity(settingsIntent);
                } catch (Exception e) {
                    AppLog.e(TAG, "Failed to open install permission settings", e);
                }
            });
            return;
        }

        Intent installIntent = new Intent(Intent.ACTION_VIEW);
        installIntent.setDataAndType(apkUri, "application/vnd.android.package-archive");
        // The installer runs in another process: without the grant flag it cannot
        // read the content:// URI handed to it by DownloadManager.
        installIntent.addFlags(Intent.FLAG_ACTIVITY_NEW_TASK
                | Intent.FLAG_GRANT_READ_URI_PERMISSION);
        runOnUiThread(() -> {
            try {
                startActivity(installIntent);
            } catch (Exception e) {
                AppLog.e(TAG, "Failed to launch APK installer", e);
                Toast.makeText(this, R.string.apk_install_failed, Toast.LENGTH_LONG).show();
            }
        });
    }

    /** Show a toast on the UI thread; safe to call from any thread. */
    void toastOnUiThread(int resId) {
        runOnUiThread(() ->
                Toast.makeText(this, resId, Toast.LENGTH_LONG).show());
    }

    /**
     * Create a temporary image file for camera capture.
     * Used by onShowFileChooser to provide a URI for the camera intent.
     */
    private File createImageFile() {
        String timestamp = new SimpleDateFormat("yyyyMMdd_HHmmss", Locale.US).format(new Date());
        File storageDir = getExternalFilesDir(Environment.DIRECTORY_PICTURES);
        try {
            return File.createTempFile("IMG_" + timestamp, ".jpg", storageDir);
        } catch (IOException e) {
            AppLog.e(TAG, "Failed to create image file", e);
            return null;
        }
    }

    /**
     * Whether the <input> that opened the picker asked for the camera.
     *
     * WebView surfaces `capture` through FileChooserParams.isCaptureEnabled()
     * (there is no mode bit for it). The helper takes the params so the OEM
     * WebViews that throw from the accessor degrade to "no capture" instead of
     * killing the picker.
     */
    static boolean isCaptureRequested(WebChromeClient.FileChooserParams params) {
        try {
            return params != null && params.isCaptureEnabled();
        } catch (Exception e) {
            return false;
        }
    }

    /**
     * Whether the <input> asked for images only (`accept="image/*"`).
     *
     * WebView normalises the accept list into MIME types, so the check is
     * "there is at least one accept type and every one of them is an image/*".
     *
     * The "at least one" half is load-bearing, not defensive: WebView hands
     * back an array containing a single EMPTY string for an input with no
     * accept attribute. Skipping empty entries and then returning true made
     * that vacuous — the 上传文件 entry (no accept) was classified as
     * images-only and opened the photo picker instead of the file manager.
     */
    static boolean isImageOnlyRequest(WebChromeClient.FileChooserParams params) {
        try {
            if (params == null) return false;
            String[] accepts = params.getAcceptTypes();
            if (accepts == null || accepts.length == 0) return false;
            boolean sawAny = false;
            for (String accept : accepts) {
                if (accept == null) continue;
                // Some OEMs hand back ".jpg,.png" style extensions instead of
                // MIME types; those are still image-only requests.
                String trimmed = accept.trim().toLowerCase(Locale.ROOT);
                if (trimmed.isEmpty()) continue;
                sawAny = true;
                if (trimmed.startsWith(".")) {
                    if (!trimmed.matches("\\.(jpe?g|png|gif|webp|bmp|heic|heif|avif)")) return false;
                    continue;
                }
                if (!trimmed.startsWith("image/")) return false;
            }
            return sawAny;
        } catch (Exception e) {
            return false;
        }
    }

    /**
     * Chooses the app a request should open, given what the <input> asked for.
     *
     * Each of the page's three entries must reach its own app directly — the
     * old code wrapped everything in a chooser, so 拍照 / 照片 / 上传文件 all
     * showed the same sheet:
     *   - capture          → the camera (built by the caller; needs a live
     *                        Activity for the FileProvider URI)
     *   - images-only      → the system photo picker, or the gallery on old APIs
     *   - everything else  → ACTION_OPEN_DOCUMENT (the system file manager)
     *
     * `photoPickerAvailable` is injected rather than read from Build.VERSION so
     * the routing table stays testable: MediaStore.ACTION_PICK_IMAGES is API 33
     * and getPickImagesMaxLimit() is a method (not an inlined constant), so
     * touching it on an older device throws NoSuchMethodError at runtime.
     *
     * Returns null when the caller must build the camera intent itself.
     */
    static Intent buildPickerIntent(boolean captureOnly, boolean imagesOnly, int mode,
                                    boolean photoPickerAvailable, Intent fileIntent) {
        if (captureOnly) return null; // caller supplies the camera intent

        if (imagesOnly) {
            if (photoPickerAvailable) {
                Intent photoPicker = new Intent(MediaStore.ACTION_PICK_IMAGES);
                if (mode == WebChromeClient.FileChooserParams.MODE_OPEN_MULTIPLE) {
                    photoPicker.putExtra(MediaStore.EXTRA_PICK_IMAGES_MAX,
                            MediaStore.getPickImagesMaxLimit());
                }
                return photoPicker;
            }
            // API < 33: the gallery. ACTION_PICK opens the OEM photo browser
            // directly (no document tree, no "open from" sheet).
            Intent gallery = new Intent(Intent.ACTION_PICK);
            gallery.setDataAndType(MediaStore.Images.Media.EXTERNAL_CONTENT_URI, "image/*");
            return gallery;
        }

        // File manager. NOT the WebView intent: that one is ACTION_GET_CONTENT,
        // which the system routes through an app-chooser whenever more than one
        // app can return content (Files, Mi File Manager, Drive, …). On those
        // devices the 上传文件 button still opened the same "open with" sheet as
        // before. ACTION_OPEN_DOCUMENT is handled by the system document UI, so
        // it opens the file manager directly, and its URI grant also survives
        // the activity — which matters because the upload copies bytes later.
        Intent files = new Intent(Intent.ACTION_OPEN_DOCUMENT);
        files.addCategory(Intent.CATEGORY_OPENABLE);
        String type = fileIntent != null ? fileIntent.getType() : null;
        files.setType(type == null || type.isEmpty() ? "*/*" : type);
        // The WebView intent carries the input's accept list as EXTRA_MIME_TYPES
        // when accept names several concrete types.
        if (fileIntent != null) {
            String[] mimeTypes = fileIntent.getStringArrayExtra(Intent.EXTRA_MIME_TYPES);
            if (mimeTypes != null && mimeTypes.length > 0) {
                files.putExtra(Intent.EXTRA_MIME_TYPES, mimeTypes);
            }
        }
        if (mode == WebChromeClient.FileChooserParams.MODE_OPEN_MULTIPLE) {
            files.putExtra(Intent.EXTRA_ALLOW_MULTIPLE, true);
        }
        return files;
    }

    /**
     * Launch the camera. Reached only for `capture` requests, after the CAMERA
     * runtime permission round-trip.
     *
     * No chooser: the page has a dedicated 拍照 button, so wrapping the camera
     * in a sheet would make it identical to the 照片 entry again.
     */
    private void launchFileChooserWithCamera() {
        if (filePathCallback == null) return;
        Intent pickerIntent = pendingFileChooserIntent;
        pendingFileChooserIntent = null;
        // Both flags belong to this request; clearing them here keeps a stale
        // value from steering the NEXT picker.
        pendingCaptureEnabled = false;
        pendingImagesOnly = false;
        int mode = pendingMode;

        // Build camera intent with FileProvider URI
        Intent cameraIntent = null;
        try {
            cameraIntent = new Intent(MediaStore.ACTION_IMAGE_CAPTURE);
            if (cameraIntent.resolveActivity(getPackageManager()) != null) {
                File photoFile = createImageFile();
                if (photoFile != null) {
                    cameraImageUri = androidx.core.content.FileProvider.getUriForFile(
                            this,
                            getPackageName() + ".fileprovider",
                            photoFile
                    );
                    // Remember the File: the URI cannot be converted back into a
                    // deletable path (see deleteCameraTempFile).
                    cameraImageFile = photoFile;
                    cameraIntent.putExtra(MediaStore.EXTRA_OUTPUT, cameraImageUri);
                    // Grant URI permissions so the camera app can write to the FileProvider URI
                    cameraIntent.addFlags(Intent.FLAG_GRANT_WRITE_URI_PERMISSION | Intent.FLAG_GRANT_READ_URI_PERMISSION);
                } else {
                    cameraIntent = null;
                }
            } else {
                cameraIntent = null;
            }
        } catch (Exception e) {
            AppLog.w(TAG, "Camera intent not available", e);
            cameraIntent = null;
        }

        try {
            if (cameraIntent != null) {
                fileChooserLauncher.launch(cameraIntent);
            } else {
                // No camera app installed: fall back to the photo picker rather
                // than launching an intent nobody can handle (which would throw
                // ActivityNotFoundException and strand filePathCallback).
                AppLog.w(TAG, "No camera app — falling back to the photo picker");
                fileChooserLauncher.launch(buildPickerIntent(false, true, mode,
                        isPhotoPickerAvailable(), pickerIntent));
            }
        } catch (Exception e) {
            AppLog.e(TAG, "File chooser failed to launch", e);
            filePathCallback = null;
        }
    }

    /** Whether the API-33 system photo picker can be used. */
    private static boolean isPhotoPickerAvailable() {
        return Build.VERSION.SDK_INT >= Build.VERSION_CODES.TIRAMISU;
    }

    /**
     * Launch the picker without any camera option.
     *
     * Reached for the two entries that never need the camera (照片 / 上传文件),
     * and when the CAMERA permission was denied on a capture request. Each
     * still opens its own app directly — the point of the routing is that the
     * user never has to pick "which app" from a sheet that looks identical for
     * all three buttons.
     */
    private void launchFileChooserWithoutCamera() {
        if (filePathCallback == null) return;
        Intent pickerIntent = pendingFileChooserIntent;
        pendingFileChooserIntent = null;
        boolean captureOnly = pendingCaptureEnabled;
        pendingCaptureEnabled = false;
        boolean imagesOnly = pendingImagesOnly;
        pendingImagesOnly = false;
        int mode = pendingMode;

        try {
            if (captureOnly) {
                // Camera denied: degrade to the photo picker so the entry still
                // does something useful instead of dropping the callback.
                fileChooserLauncher.launch(buildPickerIntent(false, true, mode,
                        isPhotoPickerAvailable(), pickerIntent));
            } else {
                fileChooserLauncher.launch(buildPickerIntent(false, imagesOnly, mode,
                        isPhotoPickerAvailable(), pickerIntent));
            }
        } catch (Exception e) {
            AppLog.e(TAG, "File chooser failed to launch", e);
            filePathCallback = null;
        }
    }

    /**
     * Show the static login page. Hides the WebView content area so the
     * dark background shows through, and calls onConnectError() on the
     * login page to display the error message inline.
     * @param errorMessage error message to show, or null for a fresh login.
     */
    private void showLoginPage(String errorMessage) {
        showLoginPage(errorMessage, null);
    }

    /**
     * Show the static login page with a classification error code. The code is
     * forwarded to onConnectError(msg, code) so the login page can decide
     * whether to reveal the password field (auth errors only) without matching
     * localized message text.
     * @param errorMessage error message to show, or null for a fresh login.
     * @param errorCode one of ERROR_CODE_*, or null for a generic error.
     */
    private void showLoginPage(String errorMessage, String errorCode) {
        webViewConnected = false;
        loadErrorPending = false;
        sslCertTrustedByUser = false;
        cancelConnectionTimeout();
        cancelSplashFailSafe();
        // Store error message for delivery after login page finishes loading.
        // See onPageFinished() where pendingLoginErrorMessage is consumed.
        pendingLoginErrorMessage = errorMessage;
        pendingLoginErrorCode = errorCode;
        // Note: don't set View.INVISIBLE here — onPageStarted will set VISIBLE
        // for the login page URL, which is the correct time to show it.
        webView.loadUrl(LOGIN_HTML_URL);
    }

    /**
     * Start a connection timeout timer. If the remote page hasn't loaded
     * within CONNECTION_TIMEOUT_MS, navigate back to the login page.
     */
    private void startConnectionTimeout() {
        cancelConnectionTimeout();
        connectionTimeoutRunnable = () -> {
            if (!isFinishing() && !isDestroyed() && !webViewConnected) {
                AppLog.w(TAG, "Connection timeout — returning to login page");
                showLoginPage(userLangString(R.string.conn_timeout));
            }
        };
        webView.postDelayed(connectionTimeoutRunnable, CONNECTION_TIMEOUT_MS);
    }

    /**
     * Cancel any pending connection timeout timer.
     */
    private void cancelConnectionTimeout() {
        if (connectionTimeoutRunnable != null) {
            // webView is null once destroyWebView() has run; a stale timer must
            // still be dropped, it just has nothing to be removed from.
            if (webView != null) webView.removeCallbacks(connectionTimeoutRunnable);
            connectionTimeoutRunnable = null;
        }
    }

    /**
     * Attempt to connect to a server URL.
     * Called from the static login page via ClawBenchNative.connectToServer().
     * Hides WebView content during the connection attempt so error pages don't flash.
     *
     * All connection errors are handled at the OkHttp level — the WebView is only
     * asked to load a URL after pre-authentication succeeds. This prevents Chrome's
     * built-in error page from appearing when the server is unreachable.
     */
    private void connectToServer(String url, String password) {
        webViewConnected = false;
        loadErrorPending = false;
        sslCertTrustedByUser = false;
        webView.setVisibility(View.GONE);

        // Save URL before showing the splash: the splash resolves the user's
        // language from a cookie scoped to this server URL, so KEY_SERVER_URL
        // must already be set for splash text to follow the in-app language.
        prefs.edit().putString(KEY_SERVER_URL, url).apply();
        // Switching server: drop a channel that belongs to the previous server
        // (and reconnect only if this one is the paired server).
        DeviceChannel.onServerChanged(this, url);
        // Always mirror the active server's password into the tunnel's slot —
        // including an empty value, which clears a previous server's password
        // instead of letting the tunnel authenticate with the wrong one.
        setActivePassword(url, password);

        showSplash();

        if (isNetworkAvailable()) {
            if (password != null && !password.isEmpty()) {
                authenticateAndNavigate(url, password);
            } else {
                // No password — perform connectivity check first, then navigate WebView.
                // This avoids loading an unreachable URL into the WebView.
                checkConnectivityAndNavigate(url);
            }
        } else {
            // No network — go back to login page with error
            showLoginPage(userLangString(R.string.conn_no_network));
        }
    }

    /**
     * Pre-authenticate with the server before navigating the WebView.
     * POSTs /login with the password, extracts the Set-Cookie header,
     * injects it into WebView's CookieManager, then loads the URL.
     *
     * SSL errors are handled at the OkHttp level: a native confirmation dialog
     * is shown, and if the user trusts the certificate, the request is retried
     * with a trusting OkHttp client. The WebView is NEVER asked to load a URL
     * that hasn't been pre-verified, preventing Chrome's built-in error page.
     */
    private void authenticateAndNavigate(String url, String password) {
        new Thread(() -> {
            PendingHealthCheck healthTask = null;
            try {
                // The health check does not depend on the login result, so run
                // it alongside the login request: on a weak network two serial
                // round trips are the slowest part of cold start.
                // It is a real OkHttp Call (not a FutureTask wrapping a blocking
                // execute()): Call.cancel() aborts the socket/connection, while
                // interrupted execute() would keep running until its timeout.
                OkHttpClient standardClient = new OkHttpClient.Builder()
                        .connectTimeout(10, java.util.concurrent.TimeUnit.SECONDS)
                        .readTimeout(10, java.util.concurrent.TimeUnit.SECONDS)
                        .build();
                healthTask = startHealthCheck(url, standardClient,
                        () -> performHealthCheck(url, standardClient));
                AuthResult result = performLoginRequest(url, password);
                handleAuthResponse(result.statusCode, url, password, result.cookies, standardClient, healthTask);
            } catch (javax.net.ssl.SSLException e) {
                cancelHealthCheck(healthTask);
                // SSL error (self-signed cert, hostname mismatch, etc.)
                //
                // If this address was confirmed before, retry silently. Asking
                // again on every connect is exactly what the per-address memory
                // exists to stop; only an address we have never seen prompts.
                if (isCertificateTrustedFor(url)) {
                    AppLog.i(TAG, "SSL error for a previously trusted server — retrying without a prompt", e);
                    markCertificateTrusted();
                    retryLoginWithTrustingClient(url, password);
                    return;
                }
                // Show native confirmation dialog on UI thread, then retry with trusting client
                AppLog.w(TAG, "SSL error during pre-auth, showing confirmation dialog", e);
                runOnUiThread(() -> showSslConfirmationDialog(url, () -> retryLoginWithTrustingClient(url, password)));
            } catch (Exception e) {
                cancelHealthCheck(healthTask);
                // Network error (DNS failure, connection refused, timeout, etc.)
                // Go back to login page — never fallback to webView.loadUrl()
                AppLog.w(TAG, "Pre-auth failed, returning to login page", e);
                String msg = getNetworkErrorMessage(e);
                runOnUiThread(() -> showLoginPage(msg));
            }
        }).start();
    }

    /**
     * Show SSL confirmation dialog. If the user trusts the certificate, runs the provided action
     * on a background thread. This is used by both the pre-authentication path and the
     * connectivity-check path to handle self-signed certificates at the OkHttp level.
     *
     * <p>Confirmation is remembered per server address, so the same server never
     * asks twice (see {@link CertificateTrust}).
     */
    private void showSslConfirmationDialog(String url, Runnable onTrustAction) {
        new AlertDialog.Builder(this)
                .setTitle(userLangString(R.string.conn_ssl_title))
                .setMessage(userLangString(R.string.conn_ssl_message))
                .setPositiveButton(userLangString(R.string.conn_ssl_positive), (dialog, which) -> {
                    // Mark that the user has trusted this certificate.
                    // This allows onReceivedSslError to auto-accept when the WebView
                    // loads the same URL (since WebView doesn't share OkHttp's trust store).
                    sslCertTrustedByUser = true;
                    rememberCertificateTrust(url);
                    new Thread(onTrustAction).start();
                })
                .setNegativeButton(userLangString(R.string.conn_ssl_negative), (dialog, which) -> {
                    showLoginPage(null);
                })
                .setCancelable(false)
                .show();
    }

    /** Retry the pre-auth request with the trusting client, after a certificate was accepted. */
    private void retryLoginWithTrustingClient(String url, String password) {
        try {
            OkHttpClient trustClient = buildTrustingOkHttpClient();
            AuthResult result = performLoginRequestWithClient(trustClient, url, password);
            handleAuthResponse(result.statusCode, url, password, result.cookies, trustClient);
        } catch (Exception retryEx) {
            AppLog.w(TAG, "SSL retry failed", retryEx);
            runOnUiThread(() -> showLoginPage(getNetworkErrorMessage(retryEx)));
        }
    }

    /** Mark the WebView's SSL handler to accept the certificate for this connection. */
    private void markCertificateTrusted() {
        runOnUiThread(() -> sslCertTrustedByUser = true);
    }

    /** Whether the user already accepted a certificate for this server address. */
    private boolean isCertificateTrustedFor(String url) {
        return CertificateTrust.isTrusted(
                prefs.getStringSet(KEY_TRUSTED_CERT_ORIGINS, null), url);
    }

    /** Remember this server address, so a later connect does not ask again. */
    private void rememberCertificateTrust(String url) {
        Set<String> next = CertificateTrust.withTrusted(
                prefs.getStringSet(KEY_TRUSTED_CERT_ORIGINS, null), url);
        prefs.edit().putStringSet(KEY_TRUSTED_CERT_ORIGINS, next).apply();
        AppLog.i(TAG, "Remembered the accepted certificate for " + CertificateTrust.originOf(url));
    }

    /**
     * The installed APK's versionName, or null when it cannot be read.
     *
     * <p>Returns null (rather than a placeholder) so a PackageManager failure makes
     * the version gate fail open — an unreadable version must never block login.
     */
    String getAppVersionName() {
        try {
            return getPackageManager().getPackageInfo(getPackageName(), 0).versionName;
        } catch (Exception e) {
            AppLog.w(TAG, "Could not read app version", e);
            return null;
        }
    }

    /**
     * Navigate to {@code url}, unless the installed APK is incompatible with the
     * server — in which case show the blocking upgrade dialog first and only
     * navigate if the user force-skips.
     *
     * <p>Compatibility is decided by the client PROTOCOL number, not by the
     * version string: a release that did not change the shell&lt;-&gt;server contract
     * ships the previous APK unchanged, so the versions differ while the protocol
     * does not. Both sides reporting no protocol (an APK or server predating the
     * field) falls back to the old version comparison.
     *
     * <p>Must be called on the UI thread (it may construct an AlertDialog). Fails open:
     * an unparseable or missing version on either side navigates immediately.
     *
     * @param url            server base URL being connected to
     * @param serverVersion  version reported by {@code /api/health}, may be null
     * @param serverProtocol protocol reported by {@code /api/health}, 0 when absent
     * @param proceed        navigation to run when there is no mismatch (or after skip)
     */
    void gateVersionMismatchAndProceed(String url, String serverVersion, int serverProtocol, Runnable proceed) {
        String appVersion = getAppVersionName();
        if (VersionCompare.shouldShowMismatch(appVersion, serverVersion,
                BuildConfig.CLIENT_PROTOCOL, serverProtocol)) {
            showVersionMismatchDialog(url, appVersion, serverVersion, proceed);
        } else {
            proceed.run();
        }
    }

    /**
     * Blocking dialog shown before the WebView loads when the APK and server versions
     * differ (either direction). Uses the web-style card ({@link WebStyleDialog}) so the
     * prompt reads as the same UI as the in-app dialogs, with locale-aware strings; not
     * cancelable so BACK/tap-outside cannot bypass it.
     *
     * <p>The direction picks the wording: an APK NEWER than the server is told that
     * downloading installs the server's version (a downgrade), since calling that an
     * update would be misleading.
     *
     * @param onSkip navigation to run when the user chooses to continue on the old APK
     */
    void showVersionMismatchDialog(String url, String appVersion, String serverVersion, Runnable onSkip) {
        if (isFinishing() || isDestroyed()) return;
        String direction = VersionCompare.isClientNewer(appVersion, serverVersion)
                ? userLangString(R.string.version_mismatch_newer)
                : userLangString(R.string.version_mismatch_older);
        WebStyleDialog.show(this,
                userLangString(R.string.version_mismatch_title),
                userLangString(R.string.version_mismatch_message, appVersion, serverVersion, direction),
                userLangString(R.string.version_mismatch_download),
                userLangString(R.string.version_mismatch_skip),
                () -> onVersionMismatchDownload(url),
                onSkip);
    }

    /**
     * "Download APK" action: start the download, then return to the native login page.
     *
     * <p>Returning to the login page (rather than waiting on the splash) avoids leaving
     * the user stuck if they abandon the install. The download itself continues in the
     * background with a system notification, and {@link #waitForApkInstall} launches the
     * installer on completion.
     */
    void onVersionMismatchDownload(String url) {
        startApkDownload(url);
        showLoginPage(null);
    }

    /** Download the embedded APK from the given server base URL. */
    void startApkDownload(String serverUrl) {
        if (serverUrl == null || serverUrl.isEmpty()) return;
        downloadFileViaManager(serverUrl + "/api/apk", "clawbench-android.apk");
    }

    /**
     * Download a file at an already-resolved full URL via DownloadManager, carrying any
     * auth cookie for that URL. For APK files, {@link #waitForApkInstall} polls until the
     * download finishes and then launches the system installer.
     *
     * <p>Shared by the JS bridge ({@code ClawBenchNative.downloadUrl}) and the native
     * version-mismatch dialog, so the two paths cannot drift.
     *
     * @param fullUrl  absolute URL to download
     * @param fileName optional file name override; derived from the URL when empty
     */
    void downloadFileViaManager(String fullUrl, String fileName) {
        new Thread(() -> {
            try {
                DownloadManager.Request request = new DownloadManager.Request(Uri.parse(fullUrl));
                // Carry auth cookies so the download is authorized
                String cookies = CookieManager.getInstance().getCookie(fullUrl);
                if (cookies != null) {
                    request.addRequestHeader("Cookie", cookies);
                }
                String resolvedName = (fileName != null && !fileName.isEmpty())
                        ? fileName : Uri.parse(fullUrl).getLastPathSegment();
                if (resolvedName == null || resolvedName.isEmpty()) resolvedName = "download";
                final String finalFileName = resolvedName;
                request.setTitle(finalFileName);
                request.setDescription(getString(R.string.download_description));
                request.setDestinationInExternalPublicDir(Environment.DIRECTORY_DOWNLOADS,
                        "ClawBench/" + finalFileName);
                request.setNotificationVisibility(
                        DownloadManager.Request.VISIBILITY_VISIBLE_NOTIFY_COMPLETED);
                DownloadManager dm = (DownloadManager) getSystemService(Context.DOWNLOAD_SERVICE);
                long downloadId = dm.enqueue(request);

                // For APK files, poll until download completes then trigger installer
                if (finalFileName.toLowerCase().endsWith(".apk")) {
                    waitForApkInstall(dm, downloadId, finalFileName);
                }
            } catch (Exception e) {
                AppLog.e(TAG, "downloadFileViaManager failed", e);
                runOnUiThread(() ->
                        Toast.makeText(this, R.string.download_failed, Toast.LENGTH_SHORT).show());
            }
        }).start();
    }

    /**
     * In-flight streaming downloads, keyed by the renderer's download id.
     * Lets {@code ClawBenchNative.cancelDownload(id)} abort the matching call.
     */
    private final java.util.concurrent.ConcurrentHashMap<Integer, okhttp3.Call> activeDownloads =
            new java.util.concurrent.ConcurrentHashMap<>();

    /** Sub-directory of the public Downloads collection the app saves into. */
    private static final String DOWNLOAD_SUBDIR = "ClawBench";

    /**
     * Download a project file while streaming byte progress back to the WebView.
     *
     * <p>Unlike {@link #downloadFileViaManager}, which hands the URL to
     * DownloadManager and reports progress only in the system notification, this
     * streams the response with OkHttp and dispatches
     * {@code clawbench-download-progress} CustomEvents so the in-product progress
     * bar can follow it.
     *
     * <p>The bytes land in the public Downloads collection through MediaStore.
     * Scoped storage (targetSdk 29+) refuses to open a public Downloads path with
     * the File API — it fails with {@code EACCES} whatever permission the app
     * holds — so a MediaStore row is the only supported way for an app to
     * contribute a file there. The row is created pending, which keeps the
     * half-written file invisible until the last byte arrives, and it also makes
     * the finished file show up in the Downloads app without a media scan.
     *
     * <p>Below API 29 the app holds no WRITE_EXTERNAL_STORAGE (declared with
     * {@code maxSdkVersion=28} and never requested at runtime), so a direct save
     * cannot work there either; the download is handed to DownloadManager, which
     * writes the file as the system.
     *
     * <p>Runs off the UI thread; all JS dispatch is marshalled back to the UI
     * thread because {@code evaluateJavascript} must be called there.
     *
     * @param path      project-relative or absolute file path
     * @param fileName  display/save name
     * @param downloadId renderer-allocated id, echoed in every progress event
     */
    void streamDownloadWithProgress(String path, String fileName, int downloadId) {
        new Thread(() -> {
            String serverUrl = prefs.getString(KEY_SERVER_URL, "");
            if (serverUrl.isEmpty()) {
                dispatchDownloadEvent(downloadId, 0, 0, true, true);
                return;
            }
            String url;
            if (path.startsWith("/")) {
                url = serverUrl + "/api/fs/raw/?download=1&target=" + Uri.encode(path);
            } else {
                url = serverUrl + "/api/fs/raw/" + Uri.encode(path, "/") + "?download=1";
            }
            String safeName = (fileName == null || fileName.isEmpty())
                    ? path.substring(path.lastIndexOf('/') + 1) : fileName;
            safeName = safeName.replaceAll("[\\\\/:*?\"<>|]", "_");
            if (safeName.isEmpty()) safeName = "download";
            if (safeName.length() > 200) safeName = safeName.substring(0, 200);
            final String finalName = safeName;

            if (Build.VERSION.SDK_INT < Build.VERSION_CODES.Q) {
                // No writable public path without the storage permission, and
                // DownloadManager needs none.
                AppLog.i(TAG, "streamDownloadWithProgress: API " + Build.VERSION.SDK_INT
                        + ", delegating to DownloadManager");
                downloadFileViaManager(url, finalName);
                return;
            }

            String cookie = CookieManager.getInstance().getCookie(serverUrl);
            Request request = new Request.Builder().url(url)
                    .addHeader("Cookie", cookie == null ? "" : cookie)
                    .build();
            okhttp3.Call call = buildTrustingOkHttpClient().newCall(request);
            activeDownloads.put(downloadId, call);

            ContentResolver cr = getContentResolver();
            Uri sinkUri = null;
            long total = 0;
            long received = 0;
            try (Response response = call.execute()) {
                if (!response.isSuccessful() || response.body() == null) {
                    AppLog.w(TAG, "streamDownloadWithProgress: HTTP " + response.code());
                    dispatchDownloadEvent(downloadId, 0, 0, true, true);
                    return;
                }
                total = response.body().contentLength();
                sinkUri = createDownloadFile(cr, finalName, mimeTypeFor(finalName));
                long lastReported = 0;
                byte[] buffer = new byte[16384];
                try (InputStream is = response.body().byteStream();
                     OutputStream os = cr.openOutputStream(sinkUri, "w")) {
                    if (os == null) throw new IOException("no output stream for " + sinkUri);
                    int len;
                    while ((len = is.read(buffer)) != -1) {
                        os.write(buffer, 0, len);
                        received += len;
                        // Throttle to ~1% granularity to avoid flooding the JS bridge.
                        if (total <= 0 || received - lastReported >= Math.max(1, total / 100)) {
                            lastReported = received;
                            dispatchDownloadEvent(downloadId, received, total, false, false);
                        }
                    }
                }
                dispatchDownloadEvent(downloadId, received, total, false, false);
            } catch (Exception e) {
                if (!call.isCanceled()) AppLog.e(TAG, "streamDownloadWithProgress failed", e);
                // Drop the half-written row: it would otherwise stay in Downloads
                // as a pending, unreadable entry forever.
                if (sinkUri != null) deleteDownloadFile(cr, sinkUri);
                // A user cancel is not a failure: report it separately so the
                // renderer shows no error toast for a deliberate action.
                dispatchDownloadEvent(downloadId, 0, total, true, !call.isCanceled(), call.isCanceled());
                return;
            } finally {
                activeDownloads.remove(downloadId);
            }

            publishDownloadFile(cr, sinkUri);

            // APK files keep the auto-install behaviour. The MediaStore row is
            // owned by this app, so the installer can read it with the grant
            // flag added by launchApkInstaller.
            if (finalName.toLowerCase().endsWith(".apk")) {
                launchApkInstaller(sinkUri);
            }
            dispatchDownloadEvent(downloadId, received, received, true, false);
        }).start();
    }

    /** Relative path inside public storage that downloads are saved under. */
    static String downloadRelativePath() {
        return Environment.DIRECTORY_DOWNLOADS + "/" + DOWNLOAD_SUBDIR;
    }

    /** MIME type for a file name, defaulting to a generic byte stream. */
    static String mimeTypeFor(String fileName) {
        String ext = extensionOf(fileName);
        // Pinned rather than looked up: the APK type is what opens the system
        // installer, and it is missing from some devices' MimeTypeMap.
        if ("apk".equals(ext)) return "application/vnd.android.package-archive";
        String mime = android.webkit.MimeTypeMap.getSingleton().getMimeTypeFromExtension(ext);
        return mime == null ? "application/octet-stream" : mime;
    }

    /**
     * Column values of a pending row in the public Downloads collection.
     *
     * <p>Extracted so the wire contract (path, name, MIME type, pending flag)
     * can be asserted without a live provider.
     */
    @androidx.annotation.RequiresApi(Build.VERSION_CODES.Q)
    static ContentValues pendingDownloadValues(String displayName, String mimeType) {
        ContentValues values = new ContentValues();
        values.put(MediaStore.MediaColumns.DISPLAY_NAME, displayName);
        values.put(MediaStore.MediaColumns.MIME_TYPE, mimeType);
        values.put(MediaStore.MediaColumns.RELATIVE_PATH, downloadRelativePath());
        values.put(MediaStore.MediaColumns.IS_PENDING, 1);
        return values;
    }

    /**
     * Reserve the destination row for a streamed download.
     *
     * @throws IOException when the provider refuses the row, so the caller
     *         reports a failure instead of silently writing nowhere
     */
    @androidx.annotation.RequiresApi(Build.VERSION_CODES.Q)
    static Uri createDownloadFile(ContentResolver cr, String displayName, String mimeType)
            throws IOException {
        Uri uri = cr.insert(MediaStore.Downloads.EXTERNAL_CONTENT_URI,
                pendingDownloadValues(displayName, mimeType));
        if (uri == null) throw new IOException("MediaStore rejected " + displayName);
        return uri;
    }

    /** Clear the pending flag so the finished file becomes visible to others. */
    @androidx.annotation.RequiresApi(Build.VERSION_CODES.Q)
    static void publishDownloadFile(ContentResolver cr, Uri uri) {
        ContentValues done = new ContentValues();
        done.put(MediaStore.MediaColumns.IS_PENDING, 0);
        try {
            cr.update(uri, done, null, null);
        } catch (Exception e) {
            AppLog.w(TAG, "publishDownloadFile failed", e);
        }
    }

    /** Drop a partially written row after a failure or a user cancel. */
    static void deleteDownloadFile(ContentResolver cr, Uri uri) {
        try {
            cr.delete(uri, null, null);
        } catch (Exception e) {
            AppLog.w(TAG, "deleteDownloadFile failed", e);
        }
    }

    /** Lowercase extension of a file name, or "" when there is none. */
    private static String extensionOf(String fileName) {
        int dot = fileName.lastIndexOf('.');
        return (dot >= 0 && dot < fileName.length() - 1)
                ? fileName.substring(dot + 1).toLowerCase() : "";
    }

    /** Abort an in-flight {@link #streamDownloadWithProgress} call. */
    void cancelStreamDownload(int downloadId) {
        okhttp3.Call call = activeDownloads.remove(downloadId);
        if (call != null) call.cancel();
    }

    /**
     * Dispatch a download progress event into the WebView.
     *
     * @param downloadId renderer id
     * @param received   bytes received
     * @param total      total bytes, or 0 when unknown
     * @param done       terminal event (success, failure, or cancellation)
     * @param error      set with done to mark failure
     */
    private void dispatchDownloadEvent(int downloadId, long received, long total,
                                       boolean done, boolean error) {
        dispatchDownloadEvent(downloadId, received, total, done, error, false);
    }

    /**
     * Dispatch a download progress event into the WebView.
     *
     * @param cancelled set with done when the user cancelled; the renderer then
     *                  shows no failure toast (it is a deliberate action)
     */
    private void dispatchDownloadEvent(int downloadId, long received, long total,
                                       boolean done, boolean error, boolean cancelled) {
        runOnUiThread(() -> {
            WebView wv = webView;
            if (wv == null || isFinishing() || isDestroyed()) return;
            try {
                wv.evaluateJavascript(buildDownloadEventScript(
                        downloadId, received, total, done, error, cancelled), null);
            } catch (Exception e) {
                AppLog.d(TAG, "dispatchDownloadEvent failed", e);
            }
        });
    }

    /**
     * Build the JS that dispatches one download progress event.
     *
     * <p>Extracted (and package-private) so the wire format can be unit-tested:
     * the renderer keys its progress bar on these exact field names, and a
     * rename here would silently freeze the bar with no compile error on
     * either side.
     */
    static String buildDownloadEventScript(int downloadId, long received, long total,
                                           boolean done, boolean error, boolean cancelled) {
        String detail = "{\"id\":" + downloadId
                + ",\"received\":" + received
                + ",\"total\":" + total
                + ",\"done\":" + done
                + ",\"error\":" + error
                + ",\"cancelled\":" + cancelled + "}";
        return "window.dispatchEvent(new CustomEvent('clawbench-download-progress', { detail: "
                + detail + " }))";
    }

    /**
     * Forward one system-TTS state change into the page.
     *
     * <p>Mirrors {@link #dispatchDownloadEvent}: the renderer keys its playback
     * state on the event name and the three field names, so this is the single
     * writer of that wire format.
     */
    private void dispatchTtsState(String utteranceId, String state, String message) {
        runOnUiThread(() -> {
            WebView wv = webView;
            if (wv == null || isFinishing() || isDestroyed()) return;
            try {
                wv.evaluateJavascript(buildTtsStateScript(utteranceId, state, message), null);
            } catch (Exception e) {
                AppLog.d(TAG, "dispatchTtsState failed", e);
            }
        });
    }

    /**
     * Build the JS that dispatches one TTS state event.
     *
     * <p>Extracted (and package-private) so the wire format can be unit-tested.
     * The utterance id is echoed back verbatim: the renderer compares it to
     * the id it handed to {@code ttsSpeak}, and a mismatch would make a finished
     * read look like it never ended.
     */
    static String buildTtsStateScript(String utteranceId, String state, String message) {
        return "window.dispatchEvent(new CustomEvent('clawbench-tts-state', { detail: {"
                + "\"id\":" + jsStringLiteral(utteranceId)
                + ",\"state\":" + jsStringLiteral(state)
                + ",\"message\":" + jsStringLiteral(message)
                + "} }))";
    }

    /**
     * Tell the page that the speech engine finished initializing.
     *
     * <p>The settings switch waits for this before committing: initialization
     * is asynchronous, so without it the toggle would either lie (accept before
     * knowing) or have to poll.
     */
    private void dispatchTtsInit(String status) {
        runOnUiThread(() -> {
            WebView wv = webView;
            if (wv == null || isFinishing() || isDestroyed()) return;
            try {
                wv.evaluateJavascript(buildTtsInitScript(status), null);
            } catch (Exception e) {
                AppLog.d(TAG, "dispatchTtsInit failed", e);
            }
        });
    }

    /** Build the JS that dispatches the one-shot init event. */
    static String buildTtsInitScript(String status) {
        return "window.dispatchEvent(new CustomEvent('clawbench-tts-init', { detail: {"
                + "\"state\":" + jsStringLiteral(status)
                + "} }))";
    }

    /**
     * Quote a Java string as a JS string literal.
     *
     * <p>The text being read comes from chat content, so it can contain quotes,
     * backslashes and newlines. Interpolating it raw into
     * {@code evaluateJavascript} would turn a message about a `"` into a
     * syntax error and the page would never hear the event — the reader would
     * appear to hang. U+2028/U+2029 are escaped too: they are valid in JS
     * strings since ES2019 but still terminate lines in older WebViews.
     */
    static String jsStringLiteral(String value) {
        if (value == null) return "null";
        StringBuilder out = new StringBuilder(value.length() + 16);
        out.append('"');
        for (int i = 0; i < value.length(); i++) {
            char c = value.charAt(i);
            switch (c) {
                case '"': out.append("\\\""); break;
                case '\\': out.append("\\\\"); break;
                case '\n': out.append("\\n"); break;
                case '\r': out.append("\\r"); break;
                case '\t': out.append("\\t"); break;
                case '\u2028': out.append("\\u2028"); break;
                case '\u2029': out.append("\\u2029"); break;
                default:
                    if (c < 0x20) {
                        out.append(String.format("\\u%04x", (int) c));
                    } else {
                        out.append(c);
                    }
            }
        }
        out.append('"');
        return out.toString();
    }

    /**
     * Build an OkHttpClient that trusts all SSL certificates (self-signed, hostname mismatch, etc.).
     * Used after the user explicitly confirms they trust the server's certificate.
     */
    private OkHttpClient buildTrustingOkHttpClient() {
        TrustManager[] trustAll = { new X509TrustManager() {
            public void checkClientTrusted(X509Certificate[] c, String a) {}
            public void checkServerTrusted(X509Certificate[] c, String a) {}
            public X509Certificate[] getAcceptedIssuers() { return new X509Certificate[0]; }
        }};

        try {
            SSLContext sc = SSLContext.getInstance("TLS");
            sc.init(null, trustAll, new java.security.SecureRandom());
            return new OkHttpClient.Builder()
                    .connectTimeout(10, java.util.concurrent.TimeUnit.SECONDS)
                    .readTimeout(10, java.util.concurrent.TimeUnit.SECONDS)
                    .sslSocketFactory(sc.getSocketFactory(), (X509TrustManager) trustAll[0])
                    .hostnameVerifier((hostname, session) -> true)
                    .build();
        } catch (Exception e) {
            // Should never happen — TLS is always available
            throw new RuntimeException("Failed to create trusting OkHttpClient", e);
        }
    }

    /**
     * Extract a user-friendly error message from a network exception.
     */
    private String getNetworkErrorMessage(Exception e) {
        if (e instanceof java.net.UnknownHostException) {
            return userLangString(R.string.conn_err_dns);
        } else if (e instanceof java.net.ConnectException) {
            return userLangString(R.string.conn_err_unreachable);
        } else if (e instanceof java.net.SocketTimeoutException) {
            return userLangString(R.string.conn_err_timeout);
        } else if (e instanceof IOException) {
            return userLangString(R.string.conn_err_network);
        } else {
            return userLangString(R.string.conn_err_connect);
        }
    }

    /**
     * Perform a health check (GET /api/health) before loading the WebView.
     * Used when no password is provided (server may have no auth).
     * Verifies the server is both reachable AND is a ClawBench instance.
     */
    private void checkConnectivityAndNavigate(String url) {
        new Thread(() -> {
            try {
                HealthCheckResult result = performHealthCheck(url, new OkHttpClient.Builder()
                        .connectTimeout(10, java.util.concurrent.TimeUnit.SECONDS)
                        .readTimeout(10, java.util.concurrent.TimeUnit.SECONDS)
                        .build());
                if (result.error != null) {
                    runOnUiThread(() -> showLoginPage(result.error));
                    return;
                }
                final String serverVersion = result.serverVersion;
                final int serverProtocol = result.serverProtocol;
                runOnUiThread(() -> gateVersionMismatchAndProceed(url, serverVersion, serverProtocol, () -> {
                    webView.loadUrl(url);
                    startConnectionTimeout();
                }));
            } catch (javax.net.ssl.SSLException e) {
                // Same rule as the login path: an address confirmed before is
                // trusted silently, an unknown one asks.
                if (isCertificateTrustedFor(url)) {
                    AppLog.i(TAG, "SSL error during health check for a previously trusted server — retrying without a prompt", e);
                    markCertificateTrusted();
                    retryHealthCheckWithTrustingClient(url);
                    return;
                }
                AppLog.w(TAG, "SSL error during health check, showing confirmation dialog", e);
                runOnUiThread(() -> showSslConfirmationDialog(url, () -> retryHealthCheckWithTrustingClient(url)));
            } catch (Exception e) {
                AppLog.w(TAG, "Health check failed", e);
                runOnUiThread(() -> showLoginPage(getNetworkErrorMessage(e)));
            }
        }).start();
    }

    /** Retry the connectivity check with the trusting client, after a certificate was accepted. */
    private void retryHealthCheckWithTrustingClient(String url) {
        try {
            OkHttpClient trustClient = buildTrustingOkHttpClient();
            HealthCheckResult result = performHealthCheck(url, trustClient);
            if (result.error != null) {
                runOnUiThread(() -> showLoginPage(result.error));
                return;
            }
            final String retryServerVersion = result.serverVersion;
            final int retryServerProtocol = result.serverProtocol;
            runOnUiThread(() -> gateVersionMismatchAndProceed(url, retryServerVersion, retryServerProtocol, () -> {
                webView.loadUrl(url);
                startConnectionTimeout();
            }));
        } catch (Exception retryEx) {
            AppLog.w(TAG, "SSL health check retry failed", retryEx);
            runOnUiThread(() -> showLoginPage(getNetworkErrorMessage(retryEx)));
        }
    }

    /**
     * Perform GET /api/health and verify the response contains {"app":"clawbench"}.
     * Returns HealthCheckResult with server version on success, or error message on failure.
     */
    HealthCheckResult performHealthCheck(String url, OkHttpClient client) throws Exception {
        Request request = new Request.Builder()
                .url(url + "/api/health")
                .get()
                .build();
        return performHealthCheckCall(client.newCall(request));
    }

    /**
     * Execute a pre-built /api/health call and validate the response. Split
     * from performHealthCheck so the prefetched call can be cancelled through
     * its okhttp3.Call while this blocks in execute().
     */
    HealthCheckResult performHealthCheckCall(okhttp3.Call call) throws Exception {
        try (Response response = call.execute()) {
            if (!response.isSuccessful()) {
                AppLog.w(TAG, "Health check failed: HTTP " + response.code());
                return HealthCheckResult.fail(userLangString(R.string.conn_err_not_clawbench));
            }
            String body = response.body() != null ? response.body().string() : "";
            if (!body.contains("\"app\"") || !body.contains("\"clawbench\"")) {
                AppLog.w(TAG, "Health check failed: response does not identify as clawbench: " + body);
                return HealthCheckResult.fail(userLangString(R.string.conn_err_not_clawbench));
            }
            // Extract server version and the client protocol number. The gate
            // compares the protocol; the version is only used for the prompt
            // wording and for the pre-protocol fallback.
            String serverVersion = null;
            int serverProtocol = 0;
            try {
                org.json.JSONObject json = new org.json.JSONObject(body);
                serverVersion = json.optString("version", null);
                serverProtocol = json.optInt("protocol", 0);
            } catch (Exception e) {
                AppLog.w(TAG, "Failed to parse version from health response", e);
            }
            return HealthCheckResult.success(serverVersion, serverProtocol);
        }
    }

    /**
     * Perform the HTTP POST /login request.
     * Extracted for testability — can be overridden in tests to mock network calls.
     *
     * @param url      the server base URL
     * @param password the password to authenticate with
     * @return AuthResult with status code and Set-Cookie headers
     */
    AuthResult performLoginRequest(String url, String password) throws Exception {
        return performLoginRequestWithClient(
                new OkHttpClient.Builder()
                        .connectTimeout(10, java.util.concurrent.TimeUnit.SECONDS)
                        .readTimeout(10, java.util.concurrent.TimeUnit.SECONDS)
                        .build(),
                url, password);
    }

    /**
     * Perform the HTTP POST /login request with a pre-built OkHttpClient.
     * Shared by performLoginRequest (standard client) and the SSL retry path (trusting client).
     *
     * <p>Package-private so the SSL-retry branch can be exercised without a real
     * network call, like {@link #performLoginRequest}.
     */
    AuthResult performLoginRequestWithClient(OkHttpClient client, String url, String password) throws Exception {
        org.json.JSONObject json = new org.json.JSONObject();
        json.put("password", password);
        RequestBody body = RequestBody.create(json.toString(),
                MediaType.parse("application/json; charset=utf-8"));

        Request request = new Request.Builder()
                .url(url + "/login")
                .post(body)
                .build();

        try (Response response = client.newCall(request).execute()) {
            java.util.List<String> cookies = response.headers("Set-Cookie");
            return new AuthResult(response.code(), cookies);
        }
    }

    /**
     * Result of the pre-authentication POST /login request.
     */
    static class AuthResult {
        final int statusCode;
        final java.util.List<String> cookies;

        AuthResult(int statusCode, java.util.List<String> cookies) {
            this.statusCode = statusCode;
            this.cookies = cookies;
        }
    }

    /** Result of a health check (GET /api/health). */
    static class HealthCheckResult {
        final String error;         // null on success
        final String serverVersion; // version from /api/health response
        final int serverProtocol;   // client protocol from /api/health, 0 when absent

        HealthCheckResult(String error, String serverVersion, int serverProtocol) {
            this.error = error;
            this.serverVersion = serverVersion;
            this.serverProtocol = serverProtocol;
        }

        static HealthCheckResult success(String version) {
            // Unknown protocol: the gate then falls back to comparing versions,
            // which is the pre-protocol behaviour.
            return new HealthCheckResult(null, version, 0);
        }

        static HealthCheckResult success(String version, int protocol) {
            return new HealthCheckResult(null, version, protocol);
        }

        static HealthCheckResult fail(String error) {
            return new HealthCheckResult(error, null, 0);
        }
    }

    /**
     * Handle the server's response to the pre-authentication POST /login.
     * Extracted from authenticateAndNavigate for testability.
     *
     * @param statusCode HTTP status code from the login response
     * @param url        the server URL to navigate to on success/fallback
     * @param cookies    Set-Cookie headers from the response (may be empty)
     */
    void handleAuthResponse(int statusCode, String url, String password, java.util.List<String> cookies, OkHttpClient client) {
        handleAuthResponse(statusCode, url, password, cookies, client, null);
    }

    void handleAuthResponse(int statusCode, String url, String password, java.util.List<String> cookies, OkHttpClient client,
                            PendingHealthCheck pendingHealth) {
        if (statusCode != 200) {
            // Login did not succeed — the prefetched health check is not needed.
            cancelHealthCheck(pendingHealth);
        }
        if (statusCode == 200) {
            // Extract Set-Cookie and inject into WebView CookieManager.
            // Before injecting, clear all ClawBench cookies for the target domain
            // to prevent stale cookies from a previous server instance (e.g., switching
            // from port 20000 which uses unscoped "clawbench_session" to port 20300
            // which uses "cb20300_clawbench_session"). Without this cleanup, the old
            // unscoped cookie would be sent alongside the new scoped cookie, causing
            // confusion on the server side. (Browsers/WebView do not isolate cookies
            // by port — only by domain + path.)
            try {
                CookieManager cm = CookieManager.getInstance();
                clearClawBenchCookies(cm, url);
                if (cookies != null) {
                    for (String cookie : cookies) {
                        cm.setCookie(url, cookie);
                    }
                }
                cm.flush();
            } catch (Exception e) {
                // CookieManager may be unavailable in test environments
                AppLog.w(TAG, "Failed to inject auth cookie", e);
            }
            // Auth success — verify this is a ClawBench server before navigating WebView.
            // Use the health check started alongside the login when there is one.
            HealthCheckResult healthResult;
            try {
                healthResult = pendingHealth != null
                        ? awaitHealthCheck(pendingHealth)
                        : performHealthCheck(url, client);
                if (healthResult.error != null) {
                    runOnUiThread(() -> showLoginPage(healthResult.error));
                    return;
                }
            } catch (java.util.concurrent.CancellationException e) {
                // The prefetched health check was cancelled (e.g. the login
                // failed or a retry superseded it). Nothing to verify — send
                // the user back to the login page instead of leaving the
                // exception unhandled on the worker thread.
                AppLog.w(TAG, "Health check was cancelled", e);
                runOnUiThread(() -> showLoginPage(null));
                return;
            } catch (Exception e) {
                AppLog.w(TAG, "Health check after auth failed", e);
                runOnUiThread(() -> showLoginPage(getNetworkErrorMessage(e)));
                return;
            }
            // Health check passed — prompt if the APK is older than the server, otherwise
            // promote the server to head of the list and navigate.
            final String serverVersion = healthResult.serverVersion;
            final int serverProtocol = healthResult.serverProtocol;
            runOnUiThread(() -> gateVersionMismatchAndProceed(url, serverVersion, serverProtocol, () -> {
                saveServerInternal(url, password);
                webView.loadUrl(url);
                startConnectionTimeout();
            }));
        } else if (statusCode == 401) {
            // Wrong password — go back to login page with error
            runOnUiThread(() -> showLoginPage(
                    userLangString(R.string.conn_err_password), ERROR_CODE_PASSWORD));
        } else if (statusCode == 429) {
            runOnUiThread(() -> showLoginPage(
                    userLangString(R.string.conn_err_rate_limited), ERROR_CODE_RATE_LIMIT));
        } else {
            // Unexpected status — do not navigate WebView, return to login page
            String msg;
            if (statusCode >= 500) {
                msg = userLangString(R.string.conn_err_server, statusCode);
            } else {
                msg = userLangString(R.string.conn_err_bad_status, statusCode);
            }
            final String errorMsg = msg;
            runOnUiThread(() -> showLoginPage(errorMsg));
        }
    }

    /**
     * A health check started alongside the login request. Holds the OkHttp Call
     * so cancel() aborts the underlying request (OkHttp's synchronous execute()
     * ignores thread interruption — cancelling a FutureTask would leave the
     * request running up to its 10 s timeout), plus the Future the worker fills
     * with the result.
     */
    static final class PendingHealthCheck {
        final okhttp3.Call call;
        final java.util.concurrent.Future<HealthCheckResult> result;

        PendingHealthCheck(okhttp3.Call call, java.util.concurrent.Future<HealthCheckResult> result) {
            this.call = call;
            this.result = result;
        }

        void cancel() {
            call.cancel();
            result.cancel(true);
        }
    }

    /**
     * Start GET /api/health on a background thread and return the handle the
     * caller can await or cancel. Uses the same request/response parsing as
     * performHealthCheck(), but exposes the Call before execute() blocks.
     */
    PendingHealthCheck startHealthCheck(String url, OkHttpClient client,
                                        java.util.concurrent.Callable<HealthCheckResult> probe) {
        Request request = new Request.Builder()
                .url(url + "/api/health")
                .get()
                .build();
        okhttp3.Call call = client.newCall(request);
        java.util.concurrent.FutureTask<HealthCheckResult> task =
                new java.util.concurrent.FutureTask<>(probe);
        new Thread(task, "clawbench-health-check").start();
        return new PendingHealthCheck(call, task);
    }

    /**
     * Cancel a prefetched health check that is no longer needed (login failed or
     * threw), so a failed connect does not leave an extra request behind.
     */
    private static void cancelHealthCheck(PendingHealthCheck pendingHealth) {
        if (pendingHealth != null) {
            pendingHealth.cancel();
        }
    }

    /**
     * Wait for the health check started alongside the login request. Unwraps the
     * execution exception so the caller's error handling sees the original
     * network/SSL exception, same as a direct performHealthCheck() call.
     */
    private static HealthCheckResult awaitHealthCheck(
            PendingHealthCheck pendingHealth) throws Exception {
        try {
            return pendingHealth.result.get();
        } catch (java.util.concurrent.ExecutionException e) {
            Throwable cause = e.getCause();
            if (cause instanceof Exception) {
                throw (Exception) cause;
            }
            throw e;
        } catch (InterruptedException e) {
            Thread.currentThread().interrupt();
            throw e;
        }
    }

    /**
     * Clear all ClawBench-related cookies for the given URL's domain.
     * This is necessary when switching between server instances on different ports
     * because browsers/WebView do not isolate cookies by port — only by domain + path.
     * Without this cleanup, stale cookies from a previous server (e.g., unscoped
     * "clawbench_session" from port 20000) would be sent alongside the new server's
     * scoped cookies (e.g., "cb20300_clawbench_session"), causing auth failures or
     * incorrect behavior on the new server.
     *
     * The method parses the cookie string from CookieManager.getCookie(), identifies
     * all ClawBench cookies (both unscoped and port-scoped variants), and removes
     * them by setting expired versions.
     */
    private void clearClawBenchCookies(CookieManager cm, String url) {
        String existing = cm.getCookie(url);
        if (existing == null || existing.isEmpty()) return;

        // Parse the URL to build the cookie removal string with correct attributes
        String path = "/";
        boolean secure = url.startsWith("https://");
        try {
            android.net.Uri parsed = android.net.Uri.parse(url);
            String pathPart = parsed.getPath();
            if (pathPart != null && !pathPart.isEmpty() && !pathPart.equals("/")) {
                path = pathPart;
            }
        } catch (Exception ignored) {}

        // Build removal suffix: expires in the past, correct path, and secure flag if HTTPS
        String removeSuffix = "=; Path=" + path + "; Max-Age=0" + (secure ? "; Secure" : "");

        // Known ClawBench cookie name patterns (unscoped + cb{port}_ scoped variants)
        String[] baseNames = {"clawbench_session", "clawbench_project", "clawbench-locale"};
        for (String pair : existing.split(";")) {
            String trimmed = pair.trim();
            int eqIdx = trimmed.indexOf('=');
            if (eqIdx < 0) continue;
            String name = trimmed.substring(0, eqIdx).trim();
            // Remove any ClawBench cookie: unscoped or port-scoped (cb{port}_)
            for (String base : baseNames) {
                if (name.equals(base) || name.matches("cb\\d+_" + java.util.regex.Pattern.quote(base))) {
                    cm.setCookie(url, name + removeSuffix);
                    break;
                }
            }
        }
    }

    @SuppressWarnings("deprecation")
    boolean isNetworkAvailable() {
        ConnectivityManager cm = (ConnectivityManager) getSystemService(Context.CONNECTIVITY_SERVICE);
        if (cm == null) return false;
        NetworkInfo ni = cm.getActiveNetworkInfo();
        return ni != null && ni.isConnected();
    }

    /**
     * Request POST_NOTIFICATIONS runtime permission on Android 13+ (API 33+).
     * Required for the BackgroundService foreground notification to be visible.
     */
    private void requestNotificationPermission() {
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.TIRAMISU) {
            if (ContextCompat.checkSelfPermission(this, Manifest.permission.POST_NOTIFICATIONS)
                    != PackageManager.PERMISSION_GRANTED) {
                notificationPermissionLauncher.launch(Manifest.permission.POST_NOTIFICATIONS);
            }
        }
    }

    /**
     * Request the SYSTEM_ALERT_WINDOW overlay permission for the desktop floating
     * status window. Launches the system "display over other apps" settings screen
     * when the permission is not yet granted; the result is re-checked on the next
     * onResume() (where syncFloatingController in BackgroundService covers creation).
     */
    void requestOverlayPermission() {
        if (!Settings.canDrawOverlays(this)) {
            AppLog.i(TAG, "FloatingWindow: requesting overlay permission");
            try {
                startActivity(new Intent(Settings.ACTION_MANAGE_OVERLAY_PERMISSION,
                        Uri.parse("package:" + getPackageName())));
            } catch (Exception e) {
                AppLog.w(TAG, "FloatingWindow: failed to open overlay permission settings", e);
            }
        } else {
            AppLog.d(TAG, "FloatingWindow: overlay permission already granted");
        }
    }

    /**
     * Bring the main activity to the front from the desktop floating status
     * window, without a session deep link. Static so BackgroundService can
     * invoke it without an activity reference. Delegates to the two-arg variant
     * with a null path.
     */
    public static void launchFromFloatingWindow(String sessionId) {
        launchFromFloatingWindow(sessionId, null);
    }

    /**
     * Bring the main activity to the front from the desktop floating status window
     * panel. Static so BackgroundService can invoke it without an activity
     * reference. Carries the tapped session id and its project path as a deep link
     * for the frontend: the frontend uses projectPath to switch the project cookie
     * before opening cross-project sessions (a bare session id would be rejected
     * with 403 when the session belongs to a different project).
     */
    public static void launchFromFloatingWindow(String sessionId, String projectPath) {
        Context ctx = null;
        if (instance != null) {
            ctx = instance.getApplicationContext();
        } else {
            BackgroundService svc = BackgroundService.getInstance();
            if (svc != null) {
                ctx = svc.getApplicationContext();
            }
        }
        if (ctx == null) {
            AppLog.w(TAG, "FloatingWindow: no context available for launch");
            return;
        }
        Intent launchIntent = new Intent(ctx, MainActivity.class);
        launchIntent.addFlags(Intent.FLAG_ACTIVITY_REORDER_TO_FRONT
                | Intent.FLAG_ACTIVITY_SINGLE_TOP
                | Intent.FLAG_ACTIVITY_NEW_TASK);
        if (sessionId != null && !sessionId.isEmpty()) {
            launchIntent.putExtra("session_id", sessionId);
        }
        if (projectPath != null && !projectPath.isEmpty()) {
            launchIntent.putExtra("project_path", projectPath);
        }
        try {
            ctx.startActivity(launchIntent);
        } catch (SecurityException e) {
            // Android 10+ background-activity-start restriction can reject the
            // launch; SYSTEM_ALERT_WINDOW is an official exemption but log anyway.
            AppLog.w(TAG, "FloatingWindow: launch blocked by background start restriction", e);
        }
    }

    /**
     * Show the login page for server configuration.
     * Replaces the old AlertDialog-based server dialog with the
     * static HTML login page that matches the web UI style.
     */
    private void showServerDialog() {
        showLoginPage(null);
    }

    /**
     * If there are previously saved forwarded ports in SharedPreferences,
     * start the BackgroundService immediately so the SSH tunnel and its
     * notification are active on cold start.
     * This avoids the gap where no notification shows until the WebView
     * finishes loading and syncToNative() fires.
     */
    private void restoreBackgroundServiceIfNeeded() {
        Set<String> savedPorts = prefs.getStringSet("forwarded_ports", null);
        if (savedPorts != null && !savedPorts.isEmpty()) {
            AppLog.i(TAG, "Cold start: restoring BackgroundService with " + savedPorts.size() + " saved ports");
            BackgroundService.start(this);
        }
    }

    /** Timestamp of the last unhandled back press (for double-back-to-exit) */
    private long lastBackPressTime = 0;
    private static final long BACK_PRESS_TIMEOUT = 2000; // ms

    @Override
    public void onBackPressed() {
        // A double-tap selection menu is dismissible only programmatically (see
        // ClawBenchWebView.dismissSelectionMenu), so BACK has to close it —
        // otherwise the only way out is picking an item.
        if (webView instanceof ClawBenchWebView
                && ((ClawBenchWebView) webView).dismissSelectionMenu()) {
            return;
        }
        // 浏览器页签的网页视图能后退时，返回键先退网页——跟普通浏览器一样。
        // 它盖在主界面上面，用户按返回想的肯定是「回到上一页」。
        if (embeddedBrowser != null && embeddedBrowser.isVisible() && embeddedBrowser.canGoBack()) {
            embeddedBrowser.back();
            return;
        }
        // If in fullscreen video mode, exit fullscreen first
        if (customView != null) {
            WebChromeClient client = webView.getWebChromeClient();
            if (client != null) {
                client.onHideCustomView();
            }
            return;
        }
        // If currently on the login page, apply double-back-to-exit
        String currentUrl = webView.getUrl();
        if (currentUrl != null && currentUrl.equals(LOGIN_HTML_URL)) {
            if (System.currentTimeMillis() - lastBackPressTime < BACK_PRESS_TIMEOUT) {
                lastBackPressTime = 0;
                super.onBackPressed();
            } else {
                lastBackPressTime = System.currentTimeMillis();
                Toast.makeText(this, R.string.press_again_to_exit, Toast.LENGTH_SHORT).show();
            }
            return;
        }
        // If the WebView is not connected (stuck on black screen or error),
        // go back to the login page instead of exiting the app.
        if (!webViewConnected) {
            showLoginPage(null);
            return;
        }
        // Delegate to JS: dispatch a clawbench-back-press event.
        // The JS layer checks if any drill-down page can navigate back.
        // If it can, the JS handler calls goBack() and sets __clawbenchBackHandled = true.
        // If not, the JS layer implements double-back-to-exit:
        //   - First press: shows toast tip, sets __clawbenchBackHandled = true (prevents exit)
        //   - Second press within 2s: sets __clawbenchBackHandled = false (allows exit)
        webView.evaluateJavascript(
            "(function() {" +
            "  if (typeof window.__clawbenchBackHandled === 'undefined') window.__clawbenchBackHandled = false;" +
            "  window.__clawbenchBackHandled = false;" +
            "  window.dispatchEvent(new CustomEvent('clawbench-back-press'));" +
            "  return window.__clawbenchBackHandled;" +
            "})()",
            result -> {
                boolean handled = "true".equals(result);
                if (!handled) {
                    // JS confirmed exit — second press within timeout
                    super.onBackPressed();
                }
            }
        );
    }

    @Override
    protected void onDestroy() {
        // Do NOT stop BackgroundService here — it should survive Activity lifecycle
        // so the SSH tunnel continues running when the app is in background.
        cancelConnectionTimeout();
        // Must run before destroyWebView(): it removes its timer from the WebView.
        cancelSplashFailSafe();
        // Drop the TTS engine before the WebView goes away: its listener posts
        // into the page, and a callback landing on a destroyed WebView throws.
        SystemTtsEngine tts = systemTts;
        systemTts = null;
        if (tts != null) tts.shutdown();
        if (sweepAnimator != null) {
            sweepAnimator.cancel();
            sweepAnimator = null;
        }
        splashSweep = null;
        splashProgress = null;
        splashCancelButton = null;
        splashScreen = null;
        destroyWebView();
        cleanupSharedCacheDir();
        // 只清自己那一个：另一个实例的销毁不能把这个实例的静态引用清掉
        // （清了之后 BrowserActivity 的浏览器结果就送不出去）。
        clearInstanceIfSelf(this);
        AppLog.i(TAG, "MainActivity: onDestroy — instance cleared=" + (instance == null));
        super.onDestroy();
    }

    /**
     * `onDestroy` 里清静态实例引用：只有当前登记的就是这一个实例时才清。
     *
     * 以前无条件 `instance = null`——另一个实例的销毁会把这个实例的引用一起
     * 清掉，读 `MainActivity.instance` 的地方（浏览器结果回传、服务回调）就
     * 悄悄落空了。包级可见：单测要调。
     */
    static void clearInstanceIfSelf(MainActivity self) {
        if (self != null && instance == self) instance = null;
    }

    /**
     * Release the WebView when the Activity goes away.
     *
     * Why this is not optional: the frontend's single-tab guard
     * ({@code web/src/composables/useSingleTab.ts}) holds a Web Lock for as long
     * as its document is alive — that is the whole contract behind "the lock is
     * released automatically when the page dies". A WebView that is merely
     * dropped on the floor keeps its document (and therefore the lock) alive for
     * the life of the process, and this process deliberately outlives the
     * Activity: {@link BackgroundService} is {@code stopWithTask="false"} so the
     * SSH tunnel keeps running after the task is swiped away. The next launch
     * then loads a fresh document that finds the lock taken by a page the user
     * can no longer see, shows the blocking screen, and the app looks broken
     * until the process is killed by hand (issue #666).
     *
     * Clearing the Java reference is not enough — WebView owns native resources
     * that the GC never frees on its own; {@code destroy()} is what drops the
     * document. Order matters: detach from the view system first (the documented
     * precondition), and drop the service's WeakReference so a late
     * {@code evaluateJavascript()} cannot land on a destroyed instance.
     */
    void destroyWebView() {
        // 嵌入的浏览器视图跟主 WebView 同生共死：主界面销毁时它也得释放，
        // 否则下一个实例会拿到一块已经死掉的网页视图。
        if (embeddedBrowser != null) {
            embeddedBrowser.destroy();
            embeddedBrowser = null;
        }
        WebView view = webView;
        if (view == null) return;
        webView = null;
        webViewConnected = false;
        BackgroundService.updateWebViewRef(null);
        FrontendBridge.unregister(view);
        try {
            // Gives the page a chance to run its own unload handlers (the guard
            // releases the lock on pagehide). When the navigation does not get
            // to commit before destroy() below, the document teardown releases
            // the lock anyway — this is a belt, not the braces.
            view.loadUrl("about:blank");
        } catch (Exception e) {
            AppLog.w(TAG, "destroyWebView: about:blank failed", e);
        }
        try {
            if (view.getParent() instanceof android.view.ViewGroup) {
                ((android.view.ViewGroup) view.getParent()).removeView(view);
            }
        } catch (Exception e) {
            AppLog.w(TAG, "destroyWebView: removeView failed", e);
        }
        try {
            view.destroy();
        } catch (Exception e) {
            AppLog.w(TAG, "destroyWebView: destroy failed", e);
        }
    }

    @Override
    protected void onPause() {
        super.onPause();
        isForeground = false;
        // Logged unconditionally: the frontend's whole reconnect state machine
        // hinges on this transition being paired with an onResume that clears
        // it, and "the pause half never ran" is invisible without a native line.
        AppLog.i(TAG, "MainActivity: onPause — isForeground=false, webViewConnected="
                + webViewConnected);
        // Notify the frontend BEFORE pausing the WebView so the JS engine is
        // fully active when the foreground signal is processed. This is the
        // reliable foreground signal the completion paths use to decide whether
        // marking a session read is a user action or a background auto-refresh.
        // document.visibilityState is unreliable in Android WebView (onPause
        // doesn't reliably flip it to 'hidden'), so the frontend cannot depend
        // on it. The floating window's unread badge depends on this: a session
        // that completes in the background must NOT be auto-marked read.
        notifyFrontendAppForeground(false);
        pauseWebView();
        if (embeddedBrowser != null) embeddedBrowser.pause();
        // App going to background — start native WS so we still get
        // notifications when Android kills the WebView process. Also needed
        // when only the floating window or the Live Updates chip is enabled
        // (both consume events over the same native WS, independent of push).
        if (webViewConnected && (BackgroundService.isNativePushEnabled(this)
                || BackgroundService.isFloatingWindowEnabled(this)
                || BackgroundService.isLiveUpdateEnabled(this))) {
            BackgroundService.startNativeEventWs(this);
        }
    }

    @Override
    protected void onResume() {
        super.onResume();
        isForeground = true;
        AppLog.i(TAG, "MainActivity: onResume — isForeground=true, webViewConnected="
                + webViewConnected);
        // 主界面回到前台：上一次「正在打开浏览器页」的标记已经用不上了（正常路径
        // 上由那一页的 onResume 清，这里兜住「那次 startActivity 没成」的情况）。
        BrowserActivity.clearLaunching();
        resumeWebView();
        if (embeddedBrowser != null) embeddedBrowser.resume();
        notifyFrontendAppForeground(true);
        // Unconditional resume signal. notifyFrontendAppForeground(true) above
        // is a STATE report and is a no-op in the frontend when it still
        // believes it is in the foreground — which is the normal case on
        // Android, because onPause's JS call is dropped while the WebView is
        // frozen. The frontend's resume listeners (current-session re-sync) must
        // run on every resume, so they hang off this hook instead.
        notifyFrontendAppResume();
        // App returning to foreground — always stop native WS (WebView WS handles events)
        BackgroundService.stopNativeEventWs(this);
        // Handle notification tap intent + re-dispatch pending navigation
        handleResumeIntent();
    }

    /** Pause WebView rendering to release CPU/GPU resources. */
    void pauseWebView() {
        webView.onPause();
        // Note: intentionally NOT calling webView.pauseTimers() here.
        // pauseTimers() is a global API that freezes ALL JS timers across ALL
        // WebViews in the process, which breaks the frontend's reconnect state
        // management (setTimeout-based reconnect.reset() after disable() gets
        // frozen and may never fire or fire at unpredictable times after
        // resumeTimers()). webView.onPause() already pauses the WebView's
        // rendering pipeline, which is sufficient to release GPU resources.
        // JS timers continue running so the frontend can manage its own state
        // (e.g., heartbeat detection, reconnect scheduling) reliably.
    }

    /** Resume WebView rendering when returning to foreground. */
    void resumeWebView() {
        webView.onResume();
        // No webView.resumeTimers() needed — pauseTimers() is no longer called.
    }

    /**
     * Push the app's foreground state into the WebView's JS. The frontend uses
     * this as its authoritative foreground signal for "user is looking at the
     * app" decisions (e.g. auto-marking a just-completed session read).
     * document.visibilityState is unreliable in Android WebView (onPause()
     * does not reliably flip it to 'hidden'), so the bridge is the trusted
     * signal; on non-Android hosts the frontend falls back to
     * document.visibilityState. Best-effort: no-op when the WebView isn't
     * ready or JS is unavailable.
     */
    void notifyFrontendAppForeground(boolean foreground) {
        if (webView == null || !webViewConnected) {
            // The frontend's foreground STATE never updates in this case, which
            // makes a later resume look like a no-op. Worth a line.
            AppLog.w(TAG, "notifyFrontendAppForeground(" + foreground
                    + ") skipped — webView=" + (webView != null) + " connected=" + webViewConnected);
            return;
        }
        AppLog.i(TAG, "notifyFrontendAppForeground(" + foreground + ") dispatched");
        try {
            webView.evaluateJavascript(
                    "if (typeof window.__setAppForeground === 'function') window.__setAppForeground(" + foreground + ")",
                    null);
        } catch (Exception e) {
            AppLog.w(TAG, "MainActivity: notifyFrontendAppForeground failed", e);
        }
    }

    /**
     * Tell the frontend the app just resumed, unconditionally.
     *
     * Distinct from notifyFrontendAppForeground(true), which only reports a
     * foreground STATE and is therefore swallowed by the frontend when the
     * matching background notification never landed (the WebView was frozen
     * while paused, so onPause's JS call was dropped and the state is still
     * `true`). The frontend's resume listeners re-sync the current session, and
     * they must run on every real resume regardless of the state it observes.
     *
     * Best-effort: no-op when the WebView isn't ready or JS is unavailable.
     */
    /**
     * 刚刚是不是从浏览器页面（{@link BrowserActivity}）回来的。
     *
     * 从浏览器页面回来与「从别的 App / 后台回来」不是一回事：前者网页只是
     * 被另一页盖住、没被系统冻结，事件一条没丢，不需要整套重新同步（重建会话、
     * 重连文件监视、探测连接……）——那正是「切回主界面不跟手」的原因。
     */
    private boolean resumedFromBrowserPage = false;

    /** 浏览器页面把「我要回去了」告诉主界面（见 BrowserActivity.navigateBackToMain）。 */
    void markResumedFromBrowserPage() {
        resumedFromBrowserPage = true;
    }

    void notifyFrontendAppResume() {
        // 标记要先读、先清，再判 webView：早退那一次（页面还在加载 / 渲染进程
        // 崩过）如果不消费掉，后面用户真的从后台回来时会被当成「从浏览器页面
        // 回来」走轻量分支，消息列表和文件状态停在旧内容直到手动刷新。
        final boolean light = resumedFromBrowserPage;
        resumedFromBrowserPage = false;
        if (webView == null || !webViewConnected) {
            AppLog.w(TAG, "notifyFrontendAppResume skipped — webView=" + (webView != null)
                    + " connected=" + webViewConnected + " light=" + light);
            return;
        }
        // 从浏览器页面回来的那一次只做轻量同步（检查连接活着 + 刷未读）：
        // 网页没被冻结、事件没丢，整套重同步只会让界面卡一下。
        AppLog.i(TAG, "notifyFrontendAppResume dispatched (light=" + light + ")");
        try {
            webView.evaluateJavascript(
                    "if (typeof window.__clawbenchAppResume === 'function')"
                            + " window.__clawbenchAppResume(" + (light ? "{ light: true }" : "") + ")",
                    null);
        } catch (Exception e) {
            AppLog.w(TAG, "MainActivity: notifyFrontendAppResume failed", e);
        }
    }

    /**
     * Dispatch a text-selection menu action to the frontend.
     *
     * Called when the user picks 引用 / 评论 from the WebView's own selection
     * menu (see {@link ClawBenchWebView}). The frontend owns the actual
     * behaviour — it decides what text the selection referred to (it keeps a
     * snapshot, because the selection is torn down when the action mode
     * finishes) and opens the quote bar accordingly.
     *
     * The selected text is deliberately NOT passed: the frontend reads it from
     * its own DOM selection / snapshot, which already carries the richer
     * metadata (file path, line numbers, session/message ids) that a raw
     * string would lose. Only the action name crosses the bridge.
     *
     * Best-effort: no-op when the WebView isn't ready. The guard mirrors
     * notifyFrontendAppResume — the callback is installed by the Vue app, so it
     * may legitimately be absent (login page, early boot).
     */
    void dispatchSelectionAction(SelectionMenuPolicy.Action action) {
        if (webView == null || !webViewConnected) {
            return;
        }
        try {
            // jsAction() returns a fixed literal ("quote"/"comment"), never
            // user input, so there is nothing to escape here.
            String js = "if (typeof window.__clawbenchSelectionAction === 'function')"
                    + " window.__clawbenchSelectionAction('"
                    + SelectionMenuPolicy.jsAction(action) + "')";
            webView.evaluateJavascript(js, null);
        } catch (Exception e) {
            AppLog.w(TAG, "MainActivity: dispatchSelectionAction failed", e);
        }
    }

    /**
     * 把嵌入浏览器的状态推给前端。
     *
     * 前端监听的是一组 window 事件（与桌面端同一套名字）：`browser_state`
     * 带网址/标题/能否前进后退/加载中。网页视图在原生这边，只有这里能知道
     * 它现在在哪儿，所以状态由这里往外推，而不是前端去问。
     */
    @Override
    public void dispatchBrowserState(String stateJson) {
        FrontendBridge.dispatchBrowserState(stateJson);
    }

    /**
     * 把一次异步请求（执行脚本 / 截图）的结果交回前端。
     *
     * 前端按 reqId 找到那个还在等的 Promise：原生到 JS 只有 `evaluateJavascript`
     * 这一条路，没法直接 resolve 一个 Promise，所以约定一个全局函数
     * `window.__clawbenchBrowserResult(reqId, payload)`，由前端建好。
     */
    @Override
    public void dispatchBrowserResult(String reqId, String payloadJson) {
        FrontendBridge.dispatchBrowserResult(reqId, payloadJson);
    }

    /** 把一个字符串写成 JS 字面量（转义引号与反斜杠，别让网址把脚本拼坏）。 */
    static String jsString(String s) {
        if (s == null) return "''";
        StringBuilder b = new StringBuilder("'");
        for (int i = 0; i < s.length(); i++) {
            char c = s.charAt(i);
            switch (c) {
                case '\'': b.append("\\'"); break;
                case '\\': b.append("\\\\"); break;
                case '\n': b.append("\\n"); break;
                case '\r': b.append("\\r"); break;
                case '<': b.append("\\u003c"); break;
                case '>': b.append("\\u003e"); break;
                default: b.append(c);
            }
        }
        return b.append('\'').toString();
    }

    /** 拿嵌入浏览器的实例，没有就建一个（懒创建）。包级可见：单测要调。 */
    EmbeddedBrowser browser() {
        if (embeddedBrowser == null) embeddedBrowser = new EmbeddedBrowser(this);
        return embeddedBrowser;
    }

    /**
     * Handle notification intent and re-dispatch pending navigation on resume.
     * Extracted from onResume() for testability (lifecycle methods call super which
     * requires Android framework, making them untestable in pure JUnit).
     */
    void handleResumeIntent() {
        Intent intent = getIntent();
        AppLog.i(TAG, "MainActivity: onResume intent=" + intent
                + ", action=" + (intent != null ? intent.getAction() : "null")
                + ", extras=" + (intent != null ? intent.getExtras() : "null"));
        handleNotificationIntent(intent);
        redispatchPendingNavigation();
    }

    /**
     * Re-dispatch pending navigation if it wasn't consumed yet.
     * (e.g., CustomEvent was dispatched while WebView was paused/suspended)
     */
    void redispatchPendingNavigation() {
        if (pendingNavigation != null && webView != null) {
            AppLog.i(TAG, "MainActivity: onResume - re-dispatching pendingNavigation=" + pendingNavigation.toString());
            final String jsArg = pendingNavigation.toString();
            // Choose event name based on navigation type: mail vs meeting vs
            // usage vs task vs session. `mail` is an explicit marker because a
            // session notification also carries `messageId`.
            String eventName = pendingNavigation.has("mail") ? "clawbench-open-mail"
                    : pendingNavigation.has("token") ? "clawbench-open-meeting"
                    : pendingNavigation.has("usageMeter") ? "clawbench-open-usage-meter"
                    : pendingNavigation.has("taskId") ? "clawbench-open-task" : "clawbench-open-session";
            AppLog.i(TAG, "MainActivity: onResume - dispatching " + eventName);
            webView.evaluateJavascript(
                "window.dispatchEvent(new CustomEvent('" + eventName + "', { detail: " + jsArg + " }))",
                result -> {
                    AppLog.i(TAG, "MainActivity: onResume re-dispatch evaluateJavascript result=" + result);
                    pendingNavigation = null;
                }
            );
        }
    }

    @Override
    protected void onNewIntent(Intent intent) {
        super.onNewIntent(intent);
        setIntent(intent);
        handleShareIntent(intent);
        handleNotificationIntent(intent);
    }

    /**
     * Handle Share In: files or text shared from other apps via ACTION_SEND /
     * ACTION_SEND_MULTIPLE.
     *
     * Everything is uploaded to .clawbench/share-in/ on the backend server and
     * then handed to the page, which attaches the files to the composer. A
     * share that cannot be imported must always say so: the gesture happened in
     * another app, so a silent return is indistinguishable from a broken app.
     */
    void handleShareIntent(Intent intent) {
        if (intent == null) return;
        String action = intent.getAction();
        if (!Intent.ACTION_SEND.equals(action) && !Intent.ACTION_SEND_MULTIPLE.equals(action)) return;

        AppLog.i(TAG, "ShareIn: received intent action=" + action);

        // Collect URIs from the share intent
        java.util.List<Uri> uris = new java.util.ArrayList<>();
        if (Intent.ACTION_SEND.equals(action)) {
            Uri uri = intent.getParcelableExtra(Intent.EXTRA_STREAM);
            if (uri != null) uris.add(uri);
        } else {
            android.content.ClipData clipData = intent.getClipData();
            if (clipData != null) {
                for (int i = 0; i < clipData.getItemCount(); i++) {
                    Uri uri = clipData.getItemAt(i).getUri();
                    if (uri != null) uris.add(uri);
                }
            }
        }

        // A link or a snippet is an ordinary text share with no file attached.
        String text = Intent.ACTION_SEND.equals(action)
                ? ShareInPolicy.textPayload(intent.getCharSequenceExtra(Intent.EXTRA_TEXT)) : null;

        if (uris.isEmpty() && text == null) {
            // Nothing we can import: some apps put their payload somewhere we
            // do not read, and a share with neither a file URI nor text has
            // nothing to save. Returning silently here is what made "share to
            // ClawBench" look like it opened the app and did nothing.
            AppLog.w(TAG, "ShareIn: intent carries neither a file URI nor text");
            Toast.makeText(this, userLangString(R.string.share_in_unsupported), Toast.LENGTH_SHORT).show();
            return;
        }

        final CharSequence subject = intent.getCharSequenceExtra(Intent.EXTRA_SUBJECT);
        final String sharedText = text;
        AppLog.i(TAG, "ShareIn: " + uris.size() + " file(s), text=" + (text != null));

        // Upload in background thread
        new Thread(() -> {
            String serverUrl = prefs.getString(KEY_SERVER_URL, "");
            if (serverUrl.isEmpty()) {
                AppLog.w(TAG, "ShareIn: no server URL");
                runOnUiThread(() -> Toast.makeText(this, R.string.share_in_no_server, Toast.LENGTH_SHORT).show());
                return;
            }

            CookieManager.getInstance().flush();
            String cookie = CookieManager.getInstance().getCookie(serverUrl);
            if (cookie == null || cookie.isEmpty()) {
                AppLog.w(TAG, "ShareIn: no auth cookie");
                runOnUiThread(() -> Toast.makeText(this, R.string.share_in_no_server, Toast.LENGTH_SHORT).show());
                return;
            }

            OkHttpClient client = buildTrustingOkHttpClient();
            String uploadUrl = serverUrl + "/api/upload/file";
            java.util.List<String> uploaded = new java.util.ArrayList<>();
            int failed = 0;

            for (Uri uri : uris) {
                String path = uploadSharedUri(client, uploadUrl, cookie, uri);
                if (path != null) uploaded.add(path);
                else failed++;
            }
            if (sharedText != null) {
                String path = uploadSharedText(client, uploadUrl, cookie, sharedText, subject);
                if (path != null) uploaded.add(path);
                else failed++;
            }

            final java.util.List<String> paths = uploaded;
            final int failures = failed;
            final String projectPath = ShareInPolicy.projectPathFromCookie(cookie);
            final String detail = paths.isEmpty() || projectPath == null ? null
                    : ShareInPolicy.resultJson(paths, failures, projectPath);

            runOnUiThread(() -> {
                if (paths.isEmpty()) {
                    Toast.makeText(this, R.string.share_in_failed, Toast.LENGTH_SHORT).show();
                    return;
                }
                if (detail == null) {
                    // Uploaded, but the shell cannot name the project (cookie
                    // gone or ambiguous). Fall back to the old "go find it"
                    // message rather than handing the page a payload it would
                    // reject as coming from another project.
                    Toast.makeText(this, userLangString(R.string.share_in_success, paths.size()),
                            Toast.LENGTH_SHORT).show();
                    return;
                }
                pendingShareImport = detail;
                notifyShareImportReady();
            });
        }).start();
    }

    /** Copy one shared content URI to the cache, upload it, return the stored path. */
    private String uploadSharedUri(OkHttpClient client, String uploadUrl, String cookie, Uri uri) {
        File tempFile = null;
        try {
            // Resolve filename from content URI
            String fileName = null;
            try (android.database.Cursor cursor = getContentResolver().query(uri, null, null, null, null)) {
                if (cursor != null && cursor.moveToFirst()) {
                    int nameIndex = cursor.getColumnIndex(android.provider.OpenableColumns.DISPLAY_NAME);
                    if (nameIndex >= 0) fileName = cursor.getString(nameIndex);
                }
            }
            if (fileName == null || fileName.isEmpty()) {
                fileName = "shared_file_" + System.currentTimeMillis();
            }

            // Read content into temp file (needed for OkHttp multipart)
            tempFile = new File(getCacheDir(), "share_in_" + System.currentTimeMillis() + "_" + fileName);
            try (InputStream is = getContentResolver().openInputStream(uri);
                 FileOutputStream fos = new FileOutputStream(tempFile)) {
                if (is == null) throw new java.io.FileNotFoundException("cannot open " + uri);
                byte[] buffer = new byte[8192];
                int len;
                while ((len = is.read(buffer)) != -1) {
                    fos.write(buffer, 0, len);
                }
            }

            String mimeType = getContentResolver().getType(uri);
            if (mimeType == null || mimeType.isEmpty()) mimeType = "application/octet-stream";
            return postSharedFile(client, uploadUrl, cookie, tempFile, fileName, mimeType);
        } catch (Exception e) {
            AppLog.e(TAG, "ShareIn: error uploading URI=" + uri, e);
            return null;
        } finally {
            if (tempFile != null) tempFile.delete();
        }
    }

    /** Write a text/link share to a .txt file, upload it, return the stored path. */
    private String uploadSharedText(OkHttpClient client, String uploadUrl, String cookie,
                                    String text, CharSequence subject) {
        File tempFile = null;
        try {
            String fileName = ShareInPolicy.textFileName(subject, System.currentTimeMillis());
            tempFile = new File(getCacheDir(), "share_in_" + System.currentTimeMillis() + "_" + fileName);
            try (FileOutputStream fos = new FileOutputStream(tempFile)) {
                fos.write(text.getBytes(java.nio.charset.StandardCharsets.UTF_8));
            }
            return postSharedFile(client, uploadUrl, cookie, tempFile, fileName, "text/plain");
        } catch (Exception e) {
            AppLog.e(TAG, "ShareIn: error uploading shared text", e);
            return null;
        } finally {
            if (tempFile != null) tempFile.delete();
        }
    }

    /**
     * POST one file into the share-in directory.
     *
     * Returns the project-relative path the server stored it at, or null on
     * any failure. The path comes from the response rather than being derived
     * locally: the server renames collisions and sanitizes names, so a locally
     * guessed path would point at a different file (or at nothing).
     */
    private String postSharedFile(OkHttpClient client, String uploadUrl, String cookie,
                                  File file, String fileName, String mimeType) {
        okhttp3.MultipartBody multipartBody = new okhttp3.MultipartBody.Builder()
                .setType(okhttp3.MultipartBody.FORM)
                .addFormDataPart("file", fileName,
                        RequestBody.create(file, MediaType.parse(mimeType)))
                .addFormDataPart("dir", ShareInPolicy.SHARE_DIR)
                .build();

        Request request = new Request.Builder()
                .url(uploadUrl)
                .addHeader("Cookie", cookie)
                .post(multipartBody)
                .build();

        try (Response response = client.newCall(request).execute()) {
            if (!response.isSuccessful()) {
                AppLog.w(TAG, "ShareIn: upload failed for " + fileName + ", code=" + response.code());
                return null;
            }
            okhttp3.ResponseBody responseBody = response.body();
            String raw = responseBody == null ? "" : responseBody.string();
            try {
                String path = new org.json.JSONObject(raw).optString("path", "");
                if (path.startsWith(ShareInPolicy.SHARE_DIR + "/")) return path;
            } catch (Exception ignored) {
                // Reported below: a 2xx without a usable path is not a success.
            }
            AppLog.w(TAG, "ShareIn: unexpected upload response for " + fileName);
            return null;
        } catch (Exception e) {
            AppLog.e(TAG, "ShareIn: upload error for " + fileName, e);
            return null;
        }
    }

    /**
     * Tell the page that a share is waiting behind the bridge.
     *
     * The event deliberately carries no payload: the page pulls the result
     * through getPendingShareImport() once it has a project, which also covers
     * a share that arrived before the page was ready (cold start). Must run on
     * the UI thread.
     */
    private void notifyShareImportReady() {
        if (webView == null) return;
        webView.evaluateJavascript(
                "window.dispatchEvent(new CustomEvent('clawbench-share-imported'))", null);
    }

    /**
     * Handle intent extras from notification taps.
     * For session notifications: dispatches clawbench-open-session event (navigate to chat).
     * For task notifications: dispatches clawbench-open-task event (navigate to task execution detail).
     */
    void handleNotificationIntent(Intent intent) {
        AppLog.i(TAG, "MainActivity: handleNotificationIntent called, intent=" + intent);
        if (intent == null) {
            AppLog.i(TAG, "MainActivity: handleNotificationIntent - intent is null, skipping");
            return;
        }
        String sessionId = intent.getStringExtra("session_id");
        String taskId = intent.getStringExtra("task_id");
        String executionId = intent.getStringExtra("execution_id");
        String eventType = intent.getStringExtra("event_type");
        String projectPath = intent.getStringExtra("project_path");
        String workflowNodeExtra = intent.getStringExtra("workflow_node");
        AppLog.i(TAG, "MainActivity: handleNotificationIntent - sessionId=" + sessionId
                + ", taskId=" + taskId + ", executionId=" + executionId
                + ", eventType=" + eventType + ", projectPath=" + projectPath);

        // Also dump all intent extras for debugging
        Bundle extras = intent.getExtras();
        if (extras != null) {
            for (String key : extras.keySet()) {
                AppLog.i(TAG, "MainActivity: intent extra: " + key + "=" + extras.get(key));
            }
        }

        // Determine navigation type: meeting / task / session notification
        boolean isTaskNotification = taskId != null || "task_update".equals(eventType);
        boolean isUsageMeterNotification = "usage_meter".equals(eventType);
        boolean isMailNotification = "mail".equals(eventType);
        String meetingToken = intent.getStringExtra("meeting_token");
        boolean isMeetingNotification = "meeting".equals(eventType)
                && meetingToken != null && !meetingToken.isEmpty();

        if (isMeetingNotification) {
            // A meeting notification: open that meeting's record. The token is
            // the meeting's identity — there is no session to fall back to, so
            // without this branch the tap opens the app and stops there.
            AppLog.i(TAG, "MainActivity: handleNotificationIntent - meeting notification, dispatching clawbench-open-meeting");
            try {
                org.json.JSONObject detail = new org.json.JSONObject();
                detail.put("token", meetingToken);
                if (projectPath != null) detail.put("projectPath", projectPath);
                pendingNavigation = detail;
                if (webView != null) {
                    webView.evaluateJavascript(
                        "window.dispatchEvent(new CustomEvent('clawbench-open-meeting', { detail: " + detail.toString() + " }))",
                        result -> {
                            AppLog.i(TAG, "MainActivity: clawbench-open-meeting evaluateJavascript result=" + result);
                            pendingNavigation = null;
                        }
                    );
                } else {
                    AppLog.w(TAG, "MainActivity: webView is null, cannot dispatch meeting event (pendingNavigation stored for cold-start)");
                }
            } catch (Exception e) {
                AppLog.w(TAG, "MainActivity: failed to dispatch meeting event from notification", e);
            }
            intent.removeExtra("meeting_token");
            intent.removeExtra("event_type");
            intent.removeExtra("project_path");
            AppLog.i(TAG, "MainActivity: cleared intent extras to prevent re-dispatch");
        } else if (isMailNotification) {
            // New-mail notification: open the Mail tab and that message. Mail is
            // global (no session/task/project), and the reader fetches by id, so
            // the id is the whole navigation payload.
            long mailMessageId = intent.getLongExtra("mail_message_id", 0);
            AppLog.i(TAG, "MainActivity: handleNotificationIntent - mail notification, messageId=" + mailMessageId);
            try {
                org.json.JSONObject detail = new org.json.JSONObject();
                if (mailMessageId > 0) {
                    detail.put("mail", true);
                    detail.put("messageId", mailMessageId);
                    detail.put("mailMessageId", mailMessageId);
                }
                pendingNavigation = detail;
                if (webView != null) {
                    webView.evaluateJavascript(
                        "window.dispatchEvent(new CustomEvent('clawbench-open-mail', { detail: " + detail.toString() + " }))",
                        result -> {
                            AppLog.i(TAG, "MainActivity: clawbench-open-mail evaluateJavascript result=" + result);
                            pendingNavigation = null;
                        }
                    );
                } else {
                    AppLog.w(TAG, "MainActivity: webView is null, cannot dispatch mail event (pendingNavigation stored for cold-start)");
                }
            } catch (Exception e) {
                AppLog.w(TAG, "MainActivity: failed to dispatch mail event from notification", e);
            }
            intent.removeExtra("mail_message_id");
            intent.removeExtra("event_type");
            AppLog.i(TAG, "MainActivity: cleared intent extras to prevent re-dispatch");
        } else if (isUsageMeterNotification) {            // The usage meter is global: there is no session or task to open.
            // Dispatch a dedicated event; the frontend opens the usage popover
            // (wide screen) or the settings entry (narrow screen). Without this
            // branch the intent falls through to the final `else` and the tap
            // silently does nothing — the notification opens the app but goes
            // nowhere, which reads as a broken notification.
            AppLog.i(TAG, "MainActivity: handleNotificationIntent - usage meter notification, dispatching clawbench-open-usage-meter");
            try {
                org.json.JSONObject detail = new org.json.JSONObject();
                pendingNavigation = detail;
                if (webView != null) {
                    webView.evaluateJavascript(
                        "window.dispatchEvent(new CustomEvent('clawbench-open-usage-meter', { detail: " + detail.toString() + " }))",
                        result -> {
                            AppLog.i(TAG, "MainActivity: clawbench-open-usage-meter evaluateJavascript result=" + result);
                            pendingNavigation = null;
                        }
                    );
                } else {
                    AppLog.w(TAG, "MainActivity: webView is null, cannot dispatch usage-meter event (pendingNavigation stored for cold-start)");
                }
            } catch (Exception e) {
                AppLog.w(TAG, "MainActivity: failed to dispatch usage-meter event from notification", e);
            }
            intent.removeExtra("event_type");
            AppLog.i(TAG, "MainActivity: cleared intent extras to prevent re-dispatch");
        } else if (isTaskNotification && taskId != null) {
            // Task notification: navigate to task execution detail
            AppLog.i(TAG, "MainActivity: handleNotificationIntent - task notification, dispatching clawbench-open-task");
            try {
                org.json.JSONObject detail = new org.json.JSONObject();
                detail.put("taskId", taskId);
                if (executionId != null) detail.put("executionId", executionId);
                if (sessionId != null) detail.put("sessionId", sessionId);
                if (projectPath != null) detail.put("projectPath", projectPath);
                // Store as pending navigation for cold-start fallback (getPendingNavigation bridge)
                pendingNavigation = detail;
                AppLog.i(TAG, "MainActivity: stored pendingNavigation=" + detail.toString());
                if (webView != null) {
                    AppLog.i(TAG, "MainActivity: webView available, dispatching clawbench-open-task event");
                    webView.evaluateJavascript(
                        "window.dispatchEvent(new CustomEvent('clawbench-open-task', { detail: " + detail.toString() + " }))",
                        result -> {
                            AppLog.i(TAG, "MainActivity: clawbench-open-task evaluateJavascript result=" + result);
                            pendingNavigation = null;
                        }
                    );
                } else {
                    AppLog.w(TAG, "MainActivity: webView is null, cannot dispatch event (pendingNavigation stored for cold-start)");
                }
            } catch (Exception e) {
                AppLog.w(TAG, "MainActivity: failed to dispatch clawbench-open-task event from notification", e);
            }
            // Clear extras so we don't re-dispatch on subsequent onResume
            intent.removeExtra("task_id");
            intent.removeExtra("execution_id");
            intent.removeExtra("event_type");
            intent.removeExtra("session_id");
            intent.removeExtra("project_path");
            AppLog.i(TAG, "MainActivity: cleared intent extras to prevent re-dispatch");
        } else if (sessionId != null && !sessionId.isEmpty()) {
            // Session notification: navigate to chat session
            AppLog.i(TAG, "MainActivity: handleNotificationIntent - session_id found, dispatching navigation");
            try {
                org.json.JSONObject detail = new org.json.JSONObject();
                detail.put("sessionId", sessionId);
                if (projectPath != null) detail.put("projectPath", projectPath);
                // A card raised by a workflow node names that node: the Web
                // shell lands on the node's view instead of the run overview
                // (same payload the browser push click builds). Kept as the
                // camelCase object handleOpenSession reads.
                if (workflowNodeExtra != null && !workflowNodeExtra.isEmpty()) {
                    try {
                        detail.put("workflowNode", new org.json.JSONObject(workflowNodeExtra));
                    } catch (Exception e) {
                        AppLog.w(TAG, "MainActivity: ignoring malformed workflow_node extra", e);
                    }
                }
                // Store as pending navigation for cold-start fallback (getPendingNavigation bridge)
                pendingNavigation = detail;
                AppLog.i(TAG, "MainActivity: stored pendingNavigation=" + detail.toString());
                if (webView != null) {
                    AppLog.i(TAG, "MainActivity: webView available, dispatching clawbench-open-session event");
                    webView.evaluateJavascript(
                        "window.dispatchEvent(new CustomEvent('clawbench-open-session', { detail: " + detail.toString() + " }))",
                        result -> {
                            AppLog.i(TAG, "MainActivity: evaluateJavascript result=" + result);
                            // JS event dispatched successfully — clear pendingNavigation
                            // so onResume re-dispatch won't fire again
                            pendingNavigation = null;
                        }
                    );
                } else {
                    AppLog.w(TAG, "MainActivity: webView is null, cannot dispatch event (pendingNavigation stored for cold-start)");
                }
            } catch (Exception e) {
                AppLog.w(TAG, "MainActivity: failed to dispatch open-session event from notification", e);
            }
            // Clear extras so we don't re-dispatch on subsequent onResume
            intent.removeExtra("session_id");
            intent.removeExtra("project_path");
            intent.removeExtra("event_type");
            intent.removeExtra("workflow_node");
            AppLog.i(TAG, "MainActivity: cleared intent extras to prevent re-dispatch");
        } else {
            AppLog.i(TAG, "MainActivity: handleNotificationIntent - no session_id or task_id in intent extras");
        }
    }

    // --- Share Out ---

    /** Get or create the shared temp files directory under cacheDir. */
    private File getSharedCacheDir() {
        return SharedCacheUtils.getSharedCacheDir(getCacheDir());
    }

    /** Clean up all files in the shared cache directory. Called in onDestroy. */
    private void cleanupSharedCacheDir() {
        SharedCacheUtils.cleanupSharedCacheDir(getCacheDir());
    }

    /**
     * Log launch intent extras (session_id/project_path from notification).
     * Extracted from onCreate() for testability.
     */
    void logLaunchIntent(Intent launchIntent) {
        if (launchIntent != null) {
            String sid = launchIntent.getStringExtra("session_id");
            String pp = launchIntent.getStringExtra("project_path");
            AppLog.i(TAG, "MainActivity: onCreate intent extras: session_id=" + sid + ", project_path=" + pp);
        }
    }

    /**
     * Intercept volume key events when volumeKeyMode is enabled (terminal panel open).
     * Instead of adjusting system volume, dispatch them to the WebView as JS callbacks.
     * All other keys fall through to the default handling.
     */
    @Override
    public boolean dispatchKeyEvent(KeyEvent event) {
        if (volumeKeyMode) {
            int keyCode = event.getKeyCode();
            if (keyCode == KeyEvent.KEYCODE_VOLUME_UP || keyCode == KeyEvent.KEYCODE_VOLUME_DOWN) {
                // Only act on ACTION_DOWN to avoid double-firing on ACTION_UP
                if (event.getAction() == KeyEvent.ACTION_DOWN) {
                    String direction = keyCode == KeyEvent.KEYCODE_VOLUME_UP ? "up" : "down";
                    webView.evaluateJavascript(
                            "if(typeof __onVolumeKey==='function'){__onVolumeKey('" + direction + "')}", null);
                }
                return true; // consume the event — no system volume change
            }
        }
        return super.dispatchKeyEvent(event);
    }

    // --- WebView Client ---

    private class ClawBenchWebViewClient extends WebViewClient {

        @Override
        public void onPageStarted(WebView view, String url, android.graphics.Bitmap favicon) {
            super.onPageStarted(view, url, favicon);

            // Inject global error listeners to capture uncaught JS exceptions
            // and resource load failures (img/script/link 404s, etc.)
            view.evaluateJavascript(JSErrorInjector.buildScript("ClawBenchNative"), null);

            if (LOGIN_HTML_URL.equals(url)) {
                // Navigating to the login page — show it immediately.
                // The login page IS the UI, not a transitional state.
                webViewConnected = false;
                loadErrorPending = false;
                view.setVisibility(View.VISIBLE);
                dismissSplash();
            } else {
                // Navigating to a remote page — keep WebView hidden until it loads
                // to prevent flashing ugly browser error pages.
                // Use GONE so the WebView is completely excluded from draw,
                // avoiding any white-background frame from the WebView widget itself.
                webViewConnected = false;
                loadErrorPending = false;
                view.setVisibility(View.GONE);
            }
        }

        @Override
        public void onPageFinished(WebView view, String url) {
            super.onPageFinished(view, url);
            if (LOGIN_HTML_URL.equals(url)) {
                // Login page finished loading — deliver any pending error message.
                // This is more reliable than a fixed delay (the old 300ms approach)
                // because it waits for the page to actually be ready.
                cancelConnectionTimeout();
                if (pendingLoginErrorMessage != null) {
                    String msg = pendingLoginErrorMessage;
                    String code = pendingLoginErrorCode;
                    pendingLoginErrorMessage = null;
                    pendingLoginErrorCode = null;
                    String escaped = msg.replace("\\", "\\\\").replace("'", "\\'").replace("\n", "\\n");
                    String codeJs = code != null ? ",'" + code + "'" : "";
                    view.evaluateJavascript("if(typeof onConnectError==='function'){onConnectError('"
                            + escaped + "'" + codeJs + ")}", null);
                }
            } else if (loadErrorPending) {
                // Error was received during this page load — don't show the WebView.
                // The delayed showLoginPage() will handle the transition.
                // This prevents the browser's built-in error page from flashing.
            } else {
                // Remote page finished loading successfully — show the WebView.
                AppLog.i(TAG, "onPageFinished main page: " + url);
                // Note: do NOT dismiss native splash here; the JS app will call
                // ClawBenchNative.dismissSplash() once Vue finishes mounting,
                // so the splash covers the full gap from cold start to app ready.
                // Arm a fail-safe so a JS init failure can't leave the splash up
                // forever (see startSplashFailSafe).
                webViewConnected = true;
                cancelConnectionTimeout();
                startSplashFailSafe();
                view.setVisibility(View.VISIBLE);
                // A share may have finished uploading while this page was still
                // loading, in which case its nudge went to the previous
                // document. Re-send it now that the app can hear it; the page
                // pulls the payload and clears it, so this is not a duplicate.
                if (pendingShareImport != null) {
                    notifyShareImportReady();
                }
            }
        }

        @Override
        public boolean shouldOverrideUrlLoading(WebView view, WebResourceRequest request) {
            Uri url = request.getUrl();

            // Allow content:// URIs only from our own FileProvider (camera capture, etc.)
            if ("content".equals(url.getScheme())) {
                if (url.getAuthority().equals(getPackageName() + ".fileprovider")) {
                    return false;
                }
                return true; // Block other content:// URIs
            }

            String host = url.getHost();

            // Allow localhost and the configured server
            String serverUrl = prefs.getString(KEY_SERVER_URL, "");
            String serverHost = Uri.parse(serverUrl).getHost();

            if ("localhost".equals(host) || "127.0.0.1".equals(host) || host.equals(serverHost)) {
                return false; // Load in WebView
            }

            // Open external links in system browser
            Intent intent = new Intent(Intent.ACTION_VIEW, url);
            startActivity(intent);
            return true;
        }

        @Override
        public void onReceivedSslError(WebView view, SslErrorHandler handler, SslError error) {
            String url = view.getUrl();
            // Auto-accept SSL errors for localhost (SSH tunnel forwards — cert won't match localhost)
            if (url != null && (url.startsWith("https://localhost:") || url.startsWith("https://127.0.0.1:"))) {
                handler.proceed();
                return;
            }
            // Auto-accept SSL errors if the user already confirmed the certificate
            // at the OkHttp level during pre-authentication. The persisted check
            // covers the case where the WebView loads before (or without) that
            // pre-authentication, e.g. a reload in a later session.
            if (sslCertTrustedByUser || isCertificateTrustedFor(url)) {
                AppLog.i(TAG, "Auto-accepting SSL error: user already confirmed certificate");
                handler.proceed();
                return;
            }
            // Unexpected SSL error — WebView should not encounter this because
            // all connections are pre-verified at the OkHttp level.
            AppLog.w(TAG, "Unexpected SSL error in WebView, returning to login");
            handler.cancel();
            loadErrorPending = true;
            view.setVisibility(View.GONE);
            view.postDelayed(() -> {
                if (!isFinishing() && !isDestroyed() && !webViewConnected && loadErrorPending) {
                    showLoginPage(userLangString(R.string.conn_ssl_exception));
                }
            }, 600);
        }

        @Override
        public void onReceivedError(WebView view, WebResourceRequest request, WebResourceError error) {
            super.onReceivedError(view, request, error);
            // Only handle main frame errors — show login page when the remote page fails to load.
            if (request.isForMainFrame()) {
                // The page (the whole Vue app) failed to load in the main frame.
                // This is the OTHER way "still reconnecting" happens: the JS never
                // got a chance to run at all.
                //
                // `error` is null on some WebView builds (and in tests that only
                // care about the frame). Logging must never be the thing that
                // throws here: an exception inside onReceivedError would skip
                // loadErrorPending and leave the user on the browser's error page
                // with no way back to the login screen.
                AppLog.w(TAG, "onReceivedError main frame: "
                        + (error != null ? error.getErrorCode() + " " + error.getDescription() : "no error detail")
                        + " url=" + request.getUrl());
                // Set flag immediately to block onPageFinished() from showing the WebView.
                // Android WebView calls onPageFinished() even for failed loads, and without
                // this flag the browser's built-in error page would flash before we can
                // navigate back to the login page.
                loadErrorPending = true;
                view.setVisibility(View.GONE);

                // Defer the navigation to login page: if the connection recovers before
                // the deferred runnable fires (e.g. screen unlock), we avoid showing a
                // stale error. But since loadErrorPending is already set, onPageFinished
                // won't flash the error page even if it fires in the meantime.
                view.postDelayed(() -> {
                    if (!isFinishing() && !isDestroyed() && !webViewConnected && loadErrorPending) {
                        showLoginPage(userLangString(R.string.conn_err_load));
                    }
                }, 600);
            }
        }

        @Override
        public void onReceivedHttpError(WebView view, WebResourceRequest request, WebResourceResponse errorResponse) {
            super.onReceivedHttpError(view, request, errorResponse);
            // Only handle main frame HTTP errors (4xx/5xx) during initial connection.
            // Once the app is loaded (webViewConnected), HTTP errors are handled by the
            // Vue frontend (e.g., 401 redirects to login within the SPA).
            if (request.isForMainFrame() && !webViewConnected) {
                int statusCode = errorResponse.getStatusCode();
                AppLog.w(TAG, "Main frame HTTP error during connection: " + statusCode);
                loadErrorPending = true;
                view.setVisibility(View.GONE);
                final String msg;
                final String errorCode;
                if (statusCode == 401 || statusCode == 403) {
                    msg = userLangString(R.string.conn_err_auth);
                    errorCode = ERROR_CODE_PASSWORD;
                } else if (statusCode >= 500) {
                    msg = userLangString(R.string.conn_err_server, statusCode);
                    errorCode = null;
                } else if (statusCode >= 400) {
                    msg = userLangString(R.string.conn_err_request, statusCode);
                    errorCode = null;
                } else {
                    msg = userLangString(R.string.conn_err_http_failed);
                    errorCode = null;
                }
                view.postDelayed(() -> {
                    if (!isFinishing() && !isDestroyed() && !webViewConnected && loadErrorPending) {
                        showLoginPage(msg, errorCode);
                    }
                }, 600);
            }
        }

        @Override
        public boolean onRenderProcessGone(WebView view, android.webkit.RenderProcessGoneDetail detail) {
            // WebView renderer crashed (OOM, GPU failure, etc.)
            // Reset state and recover by showing the login page.
            AppLog.e(TAG, "WebView renderer crashed! didCrash=" + detail.didCrash());
            webViewConnected = false;
            loadErrorPending = false;
            cancelConnectionTimeout();
            cancelSplashFailSafe();
            // The WebView is in an unusable state — destroy and recreate it.
            // Simply showing the login page won't work because the renderer is dead.
            runOnUiThread(() -> recreateWebViewAfterCrash(view));
            return true; // We handled the crash — don't let the default behavior show a blank screen
        }
    }

    /**
     * Recreate the WebView after a renderer crash.
     * Separated for testability — the core state reset happens in onRenderProcessGone
     * before this is called. This method only handles the UI recovery.
     */
    void recreateWebViewAfterCrash(WebView crashedView) {
        try {
            android.view.ViewGroup parent = (android.view.ViewGroup) crashedView.getParent();
            int index = parent.indexOfChild(crashedView);
            parent.removeView(crashedView);
            crashedView.destroy();
            // Must be the subclass, not a plain WebView: setupWebView() wires
            // the selection-menu listener onto it (see dispatchSelectionAction).
            WebView newView = new ClawBenchWebView(this);
            parent.addView(newView, index);
            webView = newView;
            setupWebView();
            showLoginPage(userLangString(R.string.conn_render_crash));
        } catch (Exception e) {
            AppLog.e(TAG, "Failed to recreate WebView after crash", e);
            finish();
        }
    }

    // --- JavaScript Interface ---

    public static class WebAppInterface {
        private final MainActivity activity;

        public WebAppInterface(MainActivity activity) {
            this.activity = activity;
        }

        @JavascriptInterface
        public String getAppVersion() {
            try {
                return activity.getPackageManager()
                        .getPackageInfo(activity.getPackageName(), 0).versionName;
            } catch (Exception e) {
                return "1.0.0";
            }
        }

        /**
         * 这台手机的显示名（厂商 + 机型），给浏览器认领当名字用：多台设备同时
         * 开着浏览器页签时，AI 与用户靠它分清是哪一台。
         */
        @JavascriptInterface
        public String getDeviceName() {
            try {
                String maker = Build.MANUFACTURER == null ? "" : Build.MANUFACTURER.trim();
                String model = Build.MODEL == null ? "" : Build.MODEL.trim();
                if (maker.isEmpty()) return model;
                if (model.isEmpty()) return maker;
                if (model.toLowerCase().startsWith(maker.toLowerCase())) return model;
                return maker + " " + model;
            } catch (Exception e) {
                return "";
            }
        }

        /**
         * Readiness of the phone's own speech engine: {@code ready},
         * {@code initializing} or {@code unavailable}. The first call starts
         * initialization; it never blocks.
         */
        @JavascriptInterface
        public String ttsStatus() {
            SystemTtsEngine engine = activity.systemTts;
            return engine != null ? engine.status() : SystemTtsEngine.STATUS_UNAVAILABLE;
        }

        /**
         * Read {@code text} with the phone engine.
         *
         * @param utteranceId echoed back in every {@code clawbench-tts-state}
         *                    event so the page can match events to its request
         * @return {@code ready} / {@code initializing} (queued until ready) /
         *         {@code unavailable} / {@code bad_request}
         */
        @JavascriptInterface
        public String ttsSpeak(String text, String utteranceId) {
            SystemTtsEngine engine = activity.systemTts;
            if (engine == null) return SystemTtsEngine.STATUS_UNAVAILABLE;
            return engine.speak(text, utteranceId);
        }

        /** Stop reading; any queued text is dropped. */
        @JavascriptInterface
        public void ttsStop() {
            SystemTtsEngine engine = activity.systemTts;
            if (engine != null) engine.stop();
        }

        /**
         * Diagnostic probe: try to open and start an {@link AudioRecord} directly.
         *
         * <p>WebView reports {@code NotReadableError} ("Could not start audio
         * source") when its own capture fails, but that message cannot tell
         * "the OS refuses this app the microphone" apart from "Chromium's audio
         * stack failed". Recording natively answers exactly that: if this probe
         * succeeds, the app may record and the fault is inside WebView.
         *
         * <p>Returns a short human-readable status; never throws across the bridge.
         */
        @JavascriptInterface
        public String probeMicrophone() {
            int minBuffer = AudioRecord.getMinBufferSize(
                    PROBE_SAMPLE_RATE, AudioFormat.CHANNEL_IN_MONO, AudioFormat.ENCODING_PCM_16BIT);
            if (minBuffer <= 0) {
                return "minBufferSize=" + minBuffer;
            }
            AudioRecord recorder = null;
            try {
                recorder = new AudioRecord(
                        MediaRecorder.AudioSource.MIC,
                        PROBE_SAMPLE_RATE,
                        AudioFormat.CHANNEL_IN_MONO,
                        AudioFormat.ENCODING_PCM_16BIT,
                        Math.max(minBuffer, 4096));
                int state = recorder.getState();
                if (state != AudioRecord.STATE_INITIALIZED) {
                    return "init_failed state=" + state;
                }
                recorder.startRecording();
                boolean recording = recorder.getRecordingState() == AudioRecord.RECORDSTATE_RECORDING;
                return "ok recording=" + recording;
            } catch (Throwable t) {
                return t.getClass().getSimpleName() + ": " + t.getMessage();
            } finally {
                if (recorder != null) {
                    try {
                        if (recorder.getRecordingState() == AudioRecord.RECORDSTATE_RECORDING) {
                            recorder.stop();
                        }
                    } catch (Throwable ignored) {
                        // stop() throws IllegalStateException if start never took
                    }
                    recorder.release();
                }
            }
        }

        /** Sample rate for {@link #probeMicrophone()} — matches WebRTC's default. */
        private static final int PROBE_SAMPLE_RATE = 16000;

        @JavascriptInterface
        public boolean isNativeApp() {
            return true;
        }

        /**
         * 整个 App 是不是还在前台（主界面被浏览器页面盖住也算在前台）。
         *
         * 前端「进后台就断 WebSocket」那条规则按它判断：安卓上浏览器是**独立
         * 的一页**（{@link BrowserActivity}），打开它会让主界面走 onPause，但那
         * 不等于用户离开了 ClawBench——网页只是被另一页盖住，事件一条没丢。照
         * 旧规则断连会让服务端把浏览器认领清掉（认领的生命周期就是这条连接），
         * AI 的 browser_* 命令就没人接了（服务端等 8 秒后报「没有在线的客户端」）。
         */
        @JavascriptInterface
        public boolean isAppInForeground() {
            return isForeground || BrowserActivity.isInForeground();
        }

        // ── Screen sharing (桌面共享) ────────────────────────────────────────
        //
        // The WebView has no getDisplayMedia, so the page drives the native
        // MediaProjection session through these calls instead. They are
        // synchronous (a @JavascriptInterface method cannot return a promise),
        // which is why starting is "request + poll": the consent dialog is
        // asynchronous by nature, and the page polls getScreenCaptureState()
        // until it turns running / denied / error.

        /** Whether this host can share its screen at all. */
        @JavascriptInterface
        public boolean isScreenCaptureSupported() {
            return true;
        }

        /**
         * Whether system (playback) audio can be captured.
         *
         * <p>AudioPlaybackCapture exists from API 29; below that the share is
         * picture-only, and the UI must say so instead of offering a switch that
         * silently does nothing.
         */
        @JavascriptInterface
        public String getAudioCaptureSupport() {
            boolean supported = Build.VERSION.SDK_INT >= Build.VERSION_CODES.Q;
            return "{\"systemAudio\":" + supported + "}";
        }

        /**
         * Begin the consent chain. Returns the current status, but callers must
         * poll — the user has a dialog in front of them.
         */
        @JavascriptInterface
        public String startScreenCapture(String optionsJson) {
            final ScreenShareOptions options = ScreenShareOptions.parse(optionsJson);
            // ActivityResultLauncher.launch() is main-thread only, and this
            // method runs on the WebView's private bridge thread.
            activity.runOnUiThread(() -> activity.requestScreenCapture(options));
            return ScreenShareStatus.snapshotJson();
        }

        @JavascriptInterface
        public void stopScreenCapture() {
            activity.runOnUiThread(activity::stopScreenCaptureInternal);
        }

        /** JSON status snapshot; see {@link ScreenShareStatus#snapshotJson()}. */
        @JavascriptInterface
        public String getScreenCaptureState() {
            return ScreenShareStatus.snapshotJson();
        }

        /**
         * Take the newest captured frame as base64 JPEG, or "" when none is
         * pending. Called from the tick the service fires, so the payload never
         * travels inside an evaluated script string.
         */
        @JavascriptInterface
        public String takeScreenFrame() {
            byte[] frame = ScreenShareStatus.takeFrame();
            if (frame == null || frame.length == 0) return "";
            return Base64.encodeToString(frame, Base64.NO_WRAP);
        }

        /** Drain queued PCM (48 kHz stereo, 16-bit LE) as base64, or "" when empty. */
        @JavascriptInterface
        public String takeSystemAudio() {
            byte[] pcm = ScreenShareStatus.takeAudio();
            if (pcm == null || pcm.length == 0) return "";
            return Base64.encodeToString(pcm, Base64.NO_WRAP);
        }

        /**
         * Read the current primary clipboard text via the system ClipboardManager.
         * Works reliably in WebViews where the async clipboard API is unavailable.
         * Returns the text, or an empty string when the clipboard is empty/unreadable.
         */
        @JavascriptInterface
        public String readClipboardText() {
            try {
                ClipboardManager cm = (ClipboardManager) activity.getSystemService(Context.CLIPBOARD_SERVICE);
                if (cm == null || !cm.hasPrimaryClip()) return "";
                ClipData clip = cm.getPrimaryClip();
                if (clip == null || clip.getItemCount() == 0) return "";
                ClipData.Item item = clip.getItemAt(0);
                if (item == null) return "";
                CharSequence text = item.getText();
                return text != null ? text.toString() : "";
            } catch (Exception e) {
                AppLog.w(TAG, "readClipboardText failed", e);
                return "";
            }
        }

        /**
         * Read the image on the system clipboard and return it as base64 PNG, or
         * "" when the clipboard has no readable image.
         *
         * Android copies images as a content:// URI, and a WebView `paste` event
         * hands the page a zero-byte File it cannot resolve — the upload then
         * saves an empty file and the image never renders. Reading the URI's
         * bytes here and encoding them is the only reliable bridge back to JS.
         */
        @JavascriptInterface
        public String readClipboardImage() {
            try {
                ClipboardManager cm = (ClipboardManager) activity.getSystemService(Context.CLIPBOARD_SERVICE);
                if (cm == null || !cm.hasPrimaryClip()) return "";
                ClipData clip = cm.getPrimaryClip();
                if (clip == null || clip.getItemCount() == 0) return "";
                ClipData.Item item = clip.getItemAt(0);
                if (item == null) return "";
                Uri uri = item.getUri();
                if (uri == null && item.getIntent() != null) uri = item.getIntent().getData();
                if (uri == null) return "";
                try (InputStream is = activity.getContentResolver().openInputStream(uri)) {
                    if (is == null) return "";
                    java.io.ByteArrayOutputStream out = new java.io.ByteArrayOutputStream();
                    byte[] buf = new byte[8192];
                    int n;
                    while ((n = is.read(buf)) != -1) {
                        out.write(buf, 0, n);
                        if (out.size() > 32 * 1024 * 1024) return "";
                    }
                    return Base64.encodeToString(out.toByteArray(), Base64.NO_WRAP);
                }
            } catch (Exception e) {
                AppLog.w(TAG, "readClipboardImage failed", e);
                return "";
            }
        }

        @JavascriptInterface
        public String getLanguage() {
            // Native UI follows the in-app language choice (clawbench-locale
            // cookie) with a system-locale fallback — see resolveUserLanguage().
            return activity.resolveUserLanguage();
        }

        /**
         * Persist the language selected in the Web frontend so native UI (splash,
         * SSL dialog, login page) follows it even before the locale cookie is
         * readable (e.g. during cold-start splash).
         * @param lang "zh" or "en".
         */
        @JavascriptInterface
        public void setLanguage(String lang) {
            if (lang == null || (!"zh".equals(lang) && !"en".equals(lang))) {
                return;
            }
            activity.prefs.edit().putString(KEY_LANGUAGE, lang).apply();
            // The floating window (owned by BackgroundService) reads the same
            // pref; refresh it immediately so capsule/panel follow the in-app
            // language switch without waiting for a system locale change.
            BackgroundService bg = BackgroundService.getInstance();
            if (bg != null) {
                bg.refreshFloatingLocale();
            }
        }

        /**
         * Dismiss the native splash overlay. Called by the JS app after Vue finishes
         * mounting, so the native splash covers the entire gap from cold start to app ready.
         */
        @JavascriptInterface
        public void dismissSplash() {
            activity.runOnUiThread(() -> activity.dismissSplash());
        }

        /**
         * Open the native text-selection menu for a double-tap.
         *
         * Called by the web app's double-click handler: on Android a double-tap
         * must behave exactly like a long-press selection (one menu carrying
         * Copy / 引用 / 讨论), not silently copy. The frontend has already put
         * the double-tapped text into the DOM selection — that is what the quote
         * path reads back — and passes the same text here for Copy.
         *
         * The rect is expressed as FRACTIONS of the viewport (0..1), not pixels:
         * the web layer measures in CSS px, the native layer needs physical px,
         * and only the native side knows the ratio between them
         * (devicePixelRatio × the app's CSS zoom). Raw CSS px put the menu near
         * the top of the screen instead of at the tapped text.
         *
         * Best-effort: no-op when the WebView isn't ready, mirroring
         * dispatchSelectionAction.
         */
        @JavascriptInterface
        public void showSelectionMenu(
                final String text,
                final float left, final float top,
                final float right, final float bottom) {
            final WebView view = activity.webView;
            if (!(view instanceof ClawBenchWebView) || !activity.webViewConnected) {
                return;
            }
            // No runOnUiThread here: ClawBenchWebView.showSelectionMenu posts to
            // the UI thread itself (it is also reachable from tests/other
            // callers). Adding a second hop would only delay the menu.
            ((ClawBenchWebView) view).showSelectionMenu(text, left, top, right, bottom);
        }

        /**
         * Check whether the SSH tunnel is currently connected.
         * Queries the BackgroundService's SSH session state.
         * Returns true if connected, false if disconnected or service not running.
         */
        @JavascriptInterface
        public boolean isTunnelConnected() {
            return BackgroundService.isTunnelConnected();
        }

        /**
         * Get the last SSH connection error message.
         * Returns empty string if no error, or a descriptive error message.
         * Used by the frontend to show specific failure reasons
         * (auth failure, network unreachable, etc.) in the tunnel status banner.
         */
        @JavascriptInterface
        public String getTunnelError() {
            String err = BackgroundService.getLastError();
            return err != null ? err : "";
        }

        /**
         * Get the type of the last SSH connection error.
         * Returns one of: "auth", "network", "hostkey", "unknown", or empty string if no error.
         * Used by the frontend to show localized error messages.
         */
        @JavascriptInterface
        public String getTunnelErrorType() {
            String type = BackgroundService.getErrorType();
            return type != null ? type : "";
        }

        /**
         * Enable or disable the local h2 port-forward transport.
         *
         * <p>Backed by the {@code tunnel_transport_h2_enabled} SharedPreferences
         * value ({@link BackgroundService#setTunnelTransportH2Enabled}), which is
         * the single source of truth for the transport. Only the preference is
         * written; an already-connected tunnel keeps running until the next
         * reconnect, which is the same "takes effect on reconnect" behaviour the
         * desktop client has.
         */
        @JavascriptInterface
        public void setTunnelTransportH2Enabled(boolean enabled) {
            AppLog.i(TAG, "JSBridge: setTunnelTransportH2Enabled=" + enabled);
            BackgroundService.setTunnelTransportH2Enabled(activity, enabled);
        }

        /**
         * Read the persisted local h2 port-forward transport toggle.
         *
         * <p>Reads the same {@code tunnel_transport_h2_enabled} SharedPreferences
         * value the setter writes ({@link BackgroundService#isTunnelTransportH2Enabled}),
         * defaulting to h2 on an untouched install. The settings row
         * uses this to seed its switch; its presence is also what tells the
         * frontend the host is new enough to persist the toggle at all.
         */
        @JavascriptInterface
        public boolean getTunnelTransportH2Enabled() {
            boolean enabled = BackgroundService.isTunnelTransportH2Enabled(activity);
            AppLog.i(TAG, "JSBridge: getTunnelTransportH2Enabled=" + enabled);
            return enabled;
        }

        /**
         * The transport in effect: the SERVER's {@code port_forward.transport}
         * when it has been read, otherwise the local toggle's value.
         *
         * <p>The server decides and this app follows, so reporting the local
         * preference here would let the settings/status rows describe a wire the
         * server has already turned off.
         */
        @JavascriptInterface
        public String getTunnelTransport() {
            String fromServer = BackgroundService.getServerTransport();
            if ("ssh".equals(fromServer) || "h2".equals(fromServer)) return fromServer;
            return BackgroundService.isTunnelTransportH2Enabled(activity) ? "h2" : "ssh";
        }

        /**
         * The transport family of the live h2 session ({@code "h2"}), or
         * {@code ""} when there is no live h2 session — an empty value is what
         * lets the frontend fall back to {@link #getTunnelTransport()}. The
         * value is the family name, not the wire kind ({@code "tls"} /
         * {@code "h2c"}), matching the desktop client's {@code getActiveTransport()}.
         */
        @JavascriptInterface
        public String getActiveTunnelTransport() {
            return BackgroundService.getActiveTunnelTransport();
        }

        /**
         * Add a port to be forwarded via SSH tunnel.
         * The BackgroundService creates a local port forward: localhost:{port} → server:{port}
         * WebView can then access http://localhost:{port} directly.
         * Also requests battery optimization exemption on first port forward.
         */
        @JavascriptInterface
        public void addForwardedPort(int localPort, int targetPort, String host) {
            AppLog.i(TAG, "addForwardedPort: localPort=" + localPort + ", targetPort=" + targetPort + ", host=" + host);
            AppLog.logMemory(activity, TAG, "addForwardedPort");
            activity.runOnUiThread(() -> {
                activity.forwardedPorts.put(localPort, host != null ? host : "");
                BackgroundService.addForwardedPort(activity, localPort, targetPort, host != null ? host : "");

                // Request battery optimization exemption on first port forward.
                if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.M) {
                    PowerManager pm = (PowerManager) activity.getSystemService(Context.POWER_SERVICE);
                    if (pm != null && !pm.isIgnoringBatteryOptimizations(activity.getPackageName())) {
                        requestIgnoreBatteryOptimization();
                    }
                }
            });
        }

        /**
         * Request the system to exclude ClawBench from battery optimization.
         * This prevents the OS from aggressively killing the port forward service.
         * Only requested once — tracked via SharedPreferences.
         */
        private void requestIgnoreBatteryOptimization() {
            if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.M) {
                PowerManager pm = (PowerManager) activity.getSystemService(Context.POWER_SERVICE);
                String packageName = activity.getPackageName();
                if (pm != null && !pm.isIgnoringBatteryOptimizations(packageName)) {
                    try {
                        Intent intent = new Intent(Settings.ACTION_REQUEST_IGNORE_BATTERY_OPTIMIZATIONS);
                        intent.setData(Uri.parse("urn:android:pkg:" + packageName));
                        activity.startActivity(intent);
                        BackgroundService.setBatteryOptRequested(activity);
                        AppLog.i(TAG, "Requested battery optimization exemption");
                    } catch (Exception e) {
                        AppLog.w(TAG, "Failed to request battery optimization exemption", e);
                    }
                } else {
                    BackgroundService.setBatteryOptRequested(activity);
                }
            }
        }

        /**
         * Remove a port forward.
         */
        @JavascriptInterface
        public void removeForwardedPort(int port) {
            activity.runOnUiThread(() -> {
                activity.forwardedPorts.remove(port);
                BackgroundService.removeForwardedPort(activity, port);
            });
        }

        /**
         * Add a reverse (ssh -R) forward: publish this device's targetPort on the
         * SERVER's loopback serverPort, so programs running on the server can
         * reach a service on this device.
         *
         * serverPort must be explicit — JSch's setPortForwardingR returns void, so
         * requesting 0 would leave us unable to learn the bound port.
         */
        @JavascriptInterface
        public void addReverseForwardedPort(int serverPort, int targetPort, String host) {
            AppLog.i(TAG, "addReverseForwardedPort: serverPort=" + serverPort + ", targetPort=" + targetPort + ", host=" + host);
            activity.runOnUiThread(() -> {
                BackgroundService.addReverseForwardedPort(activity, serverPort, targetPort, host != null ? host : "");

                // Same battery-optimization ask as the forward path: a reverse
                // mapping needs the tunnel alive just as much.
                if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.M) {
                    PowerManager pm = (PowerManager) activity.getSystemService(Context.POWER_SERVICE);
                    if (pm != null && !pm.isIgnoringBatteryOptimizations(activity.getPackageName())) {
                        requestIgnoreBatteryOptimization();
                    }
                }
            });
        }

        /**
         * Remove a reverse (ssh -R) forward. serverPort is the port bound on the server.
         */
        @JavascriptInterface
        public void removeReverseForwardedPort(int serverPort) {
            activity.runOnUiThread(() -> BackgroundService.removeReverseForwardedPort(activity, serverPort));
        }

        /**
         * Stop the BackgroundService and disconnect SSH.
         * Called from WebView when server reports no forwarded ports,
         * to avoid running an idle foreground service with no work to do.
         */
        @JavascriptInterface
        public void stopBackgroundService() {
            activity.runOnUiThread(() -> {
                AppLog.i(TAG, "WebView requested BackgroundService stop (no ports on server)");
                activity.forwardedPorts.clear();
                // Must also drop the Service's own map + the persisted list.
                // Clearing only the Activity cache left forwarded_ports in
                // SharedPreferences, so restoreBackgroundServiceIfNeeded() would
                // restart the service on the next cold start with ports it can
                // never forward — it then shows "后台服务即将停止" indefinitely.
                BackgroundService.forgetForwardedPorts(activity);
                BackgroundService.stop(activity);
            });
        }

        @JavascriptInterface
        public String getForwardedPorts() {
            try {
                // The notification count and actual SSH forwarding are driven by
                // BackgroundService.forwardedPorts (restored from SharedPreferences on
                // service start), NOT the MainActivity cache. Read the real set so the
                // JS-side reconciliation can detect and remove stale forwards that are
                // no longer enabled on the server. Fall back to the local cache when
                // the background service is not running.
                java.util.Map<Integer, ?> realSet = null;
                java.util.Map<Integer, ?> reverseSet = null;
                BackgroundService bs = BackgroundService.getInstance();
                if (bs != null) {
                    realSet = bs.getForwardedPortsSnapshot();
                    reverseSet = bs.getReversePortsSnapshot();
                }
                JSONArray arr = new JSONArray();
                if (realSet != null) {
                    for (java.util.Map.Entry<Integer, ?> entry : realSet.entrySet()) {
                        org.json.JSONObject obj = new org.json.JSONObject();
                        obj.put("port", entry.getKey());
                        String host = "";
                        if (entry.getValue() instanceof BackgroundService.PortInfo) {
                            host = ((BackgroundService.PortInfo) entry.getValue()).host;
                        }
                        obj.put("host", host);
                        obj.put("direction", "forward");
                        arr.put(obj);
                    }
                } else {
                    for (java.util.Map.Entry<Integer, String> entry : activity.forwardedPorts.entrySet()) {
                        org.json.JSONObject obj = new org.json.JSONObject();
                        obj.put("port", entry.getKey());
                        obj.put("host", entry.getValue());
                        obj.put("direction", "forward");
                        arr.put(obj);
                    }
                }
                // Reverse mappings share the list: `port` is the SERVER-side port,
                // which is the key the frontend reconciliation matches on.
                if (reverseSet != null) {
                    for (java.util.Map.Entry<Integer, ?> entry : reverseSet.entrySet()) {
                        org.json.JSONObject obj = new org.json.JSONObject();
                        obj.put("port", entry.getKey());
                        String host = "";
                        if (entry.getValue() instanceof BackgroundService.PortInfo) {
                            host = ((BackgroundService.PortInfo) entry.getValue()).host;
                        }
                        obj.put("host", host);
                        obj.put("direction", "reverse");
                        arr.put(obj);
                    }
                }
                return arr.toString();
            } catch (Exception e) {
                return "[]";
            }
        }

        @JavascriptInterface
        public String getServerUrl() {
            return activity.prefs.getString(KEY_SERVER_URL, "");
        }

        // ── 浏览器页面的转发 ────────────────────────────────────────────────
        //
        // 网页现在在独立的一页（BrowserActivity）里，这一组 @JavascriptInterface
        // 入口把前端的请求转给当前活着的那一页。页面没开着时这些请求是空操作
        // （前端那边会看到「没准备好」，而不是报错）。

        /**
         * 当前活着的那一页（没开着就是 null）。
         *
         * 页面没开着时这些入口回落到主界面自己盖的那块网页（老路径）——前端
         * 点「浏览器」页签时面板仍然挂在这里，直接不显示就是「点开一片空白」。
         */
        private BrowserActivity currentBrowserPage() {
            BrowserActivity page = BrowserActivity.current();
            if (page == null || page.isFinishing() || page.isDestroyed()) return null;
            return page;
        }

        // ── 内嵌浏览器页签（左栏「浏览器」）───────────────────────────────
        //
        // 安卓的 WebView 里放不了另一个 WebView，所以页签的界面还是前端那一套
        // （标签条、工具条、地址栏、空状态），网页本身由原生视图盖在页签的
        // 网页区上，位置由前端量好空白区再报过来（`browserShow`）。
        //
        // 这些方法都是同步的（@JavascriptInterface 不能返回 Promise），异步的
        // 两件事（执行脚本、截图）走 `window.__clawbenchBrowserResult(reqId, …)`
        // 回调；状态变化走 `browser_state` 事件。

        /** 显示某个标签的网页视图；rectJson = {x,y,w,h,dpr}（CSS 像素）。 */
        @JavascriptInterface
        public void browserShow(String tabId, String rectJson) {
            activity.runOnUiThread(() -> {
                BrowserActivity page = currentBrowserPage();
                if (page != null) page.showTab(tabId, rectJson);
                else activity.browser().show(tabId, rectJson);
            });
        }

        /** 藏起来（切走页签、关掉页签）。 */
        @JavascriptInterface
        public void browserHide() {
            activity.runOnUiThread(() -> {
                BrowserActivity page = currentBrowserPage();
                if (page != null) page.hideTabs();
                else if (activity.embeddedBrowser != null) activity.embeddedBrowser.hide();
            });
        }

        /** 关掉一个标签（释放它的网页视图）。 */
        @JavascriptInterface
        public void browserCloseTab(String tabId) {
            activity.runOnUiThread(() -> {
                BrowserActivity page = currentBrowserPage();
                if (page != null) page.closeTabById(tabId);
                else if (activity.embeddedBrowser != null) activity.embeddedBrowser.closeTab(tabId);
            });
        }

        /** 载入一个网址（只认 http/https）。 */
        @JavascriptInterface
        public void browserLoad(String tabId, String url) {
            activity.runOnUiThread(() -> {
                BrowserActivity page = currentBrowserPage();
                if (page != null) page.loadInTab(tabId, url);
                else activity.browser().load(tabId, url);
            });
        }

        /** 停止加载（刷新按钮在加载中变成「停止」）。 */
        @JavascriptInterface
        public void browserStop(String tabId) {
            activity.runOnUiThread(() -> {
                BrowserActivity page = currentBrowserPage();
                if (page != null) page.stopTab(tabId);
                else if (activity.embeddedBrowser != null) activity.embeddedBrowser.stopLoading(tabId);
            });
        }

        /** 页内查找（结果写回状态，前端从 browser_state 里读 findCount）。 */
        @JavascriptInterface
        public void browserFind(String tabId, String query) {
            activity.runOnUiThread(() -> {
                BrowserActivity page = currentBrowserPage();
                if (page != null) page.findInTab(tabId, query);
                else if (activity.embeddedBrowser != null) activity.embeddedBrowser.findInPage(tabId, query);
            });
        }

        /** 刷新。 */
        @JavascriptInterface
        public void browserReload(String tabId) {
            activity.runOnUiThread(() -> {
                BrowserActivity page = currentBrowserPage();
                if (page != null) page.reloadTab(tabId);
                else if (activity.embeddedBrowser != null) activity.embeddedBrowser.reload(tabId);
            });
        }

        /** 后退。 */
        @JavascriptInterface
        public void browserGoBack(String tabId) {
            activity.runOnUiThread(() -> {
                BrowserActivity page = currentBrowserPage();
                if (page != null) page.goBackTab(tabId);
                else if (activity.embeddedBrowser != null) activity.embeddedBrowser.goBack(tabId);
            });
        }

        /** 前进。 */
        @JavascriptInterface
        public void browserGoForward(String tabId) {
            activity.runOnUiThread(() -> {
                BrowserActivity page = currentBrowserPage();
                if (page != null) page.goForwardTab(tabId);
                else if (activity.embeddedBrowser != null) activity.embeddedBrowser.forward(tabId);
            });
        }

        /** 读一次某个标签的当前状态（JSON），给前端对齐用。 */
        @JavascriptInterface
        public String browserState(String tabId) {
            BrowserActivity page = currentBrowserPage();
            if (page != null) return page.tabStateJson(tabId);
            EmbeddedBrowser b = activity.embeddedBrowser;
            return b == null ? "{}" : b.stateJson(tabId);
        }

        /** 在某个标签的网页里跑一段脚本；结果经 `__clawbenchBrowserResult` 交回。 */
        @JavascriptInterface
        public void browserEval(String tabId, String reqId, String code) {
            activity.runOnUiThread(() -> {
                BrowserActivity page = currentBrowserPage();
                if (page != null) page.evalInTab(tabId, reqId, code);
                else activity.browser().eval(tabId, reqId, code);
            });
        }

        /** 截一张某个标签网页的图（JPEG base64）；结果同上。 */
        @JavascriptInterface
        public void browserCapture(String tabId, String reqId) {
            activity.runOnUiThread(() -> {
                BrowserActivity page = currentBrowserPage();
                if (page != null) page.captureTab(tabId, reqId);
                else activity.browser().capture(tabId, reqId);
            });
        }

        /**
         * 全部标签的列表（JSON 数组）。
         *
         * 安卓上主界面里已经不再有浏览器页签（内置那个永远不出现），所以 AI 的
         * 标签命令要有一条**不经过前端面板**的路：这一页自己就是标签数据的主人。
         */
        @JavascriptInterface
        public String browserTabs() {
            BrowserActivity page = currentBrowserPage();
            return page == null ? "[]" : page.tabsJson();
        }

        /** 切到某个标签（AI 的 browser_tab）。 */
        @JavascriptInterface
        public void browserTabSwitch(String tabId) {
            activity.runOnUiThread(() -> {
                BrowserActivity page = currentBrowserPage();
                if (page != null) page.switchToTab(tabId);
            });
        }

        /** 新开一个标签（AI 的 browser_new_tab）；返回新标签的 id，没开成返回空串。 */
        @JavascriptInterface
        public String browserNewTab(String url) {
            final String[] out = {""};
            final java.util.concurrent.CountDownLatch latch =
                    new java.util.concurrent.CountDownLatch(1);
            activity.runOnUiThread(() -> {
                try {
                    BrowserActivity page = currentBrowserPage();
                    if (page != null) out[0] = page.newTabFromAi(url);
                } finally {
                    latch.countDown();
                }
            });
            try {
                latch.await(1, java.util.concurrent.TimeUnit.SECONDS);
            } catch (InterruptedException e) {
                Thread.currentThread().interrupt();
            }
            return out[0];
        }

        /**
         * Connect to a server URL with the given password.
         * Called from the static login page's "连接" button.
         * Hides the WebView during the connection attempt so error pages don't flash.
         */
        @JavascriptInterface
        public void connectToServer(String url, String password) {
            activity.runOnUiThread(() -> activity.connectToServer(url, password));
        }

        /**
         * Get the saved server configuration as JSON.
         * Used by the static login page to pre-fill the form fields.
         * Returns: {"protocol":"https|http", "host":"...", "port":"...", "password":"..."}
         */
        @JavascriptInterface
        public String getSavedServerConfig() {
            try {
                String savedUrl = activity.prefs.getString(KEY_SERVER_URL, "");
                // Per-server lookup, not the legacy global slot: with more than
                // one server saved, the global belongs to whichever was active
                // last and would prefill the wrong password.
                String savedPassword = activity.savedPasswordFor(savedUrl);
                org.json.JSONObject config = new org.json.JSONObject();
                if (!savedUrl.isEmpty()) {
                    Uri parsed = Uri.parse(savedUrl);
                    config.put("protocol", parsed.getScheme() != null ? parsed.getScheme() : "https");
                    config.put("host", parsed.getHost() != null ? parsed.getHost() : "");
                    config.put("port", parsed.getPort() > 0 ? String.valueOf(parsed.getPort()) : "");
                } else {
                    config.put("protocol", "https");
                    config.put("host", "");
                    config.put("port", "");
                }
                config.put("password", savedPassword);
                return config.toString();
            } catch (Exception e) {
                return "{}";
            }
        }

        /**
         * Show the server configuration dialog (change URL/password).
         * Called from WebView when connection fails or user wants to reconfigure.
         */
        @JavascriptInterface
        public void showServerDialog() {
            activity.runOnUiThread(() -> activity.showServerDialog());
        }

        /**
         * Open a forwarded port in the system browser.
         * Called from the port forwarding panel "open" button.
         */
        @JavascriptInterface
        public void openInBrowser(int port, String protocol, String host, String path) {
            AppLog.i(TAG, "openInBrowser: port=" + port + ", protocol=" + protocol + ", host=" + host + ", path=" + path);
            activity.runOnUiThread(() -> {
                String scheme = "https".equalsIgnoreCase(protocol) ? "https" : "http";
                // External browser accesses the SSH tunnel on localhost, not the original host
                String url = scheme + "://localhost:" + port + (path != null && !path.isEmpty() ? path : "/");
                Intent intent = new Intent(Intent.ACTION_VIEW, Uri.parse(url));
                intent.addFlags(Intent.FLAG_ACTIVITY_NEW_TASK);
                activity.startActivity(intent);
            });
        }

        /**
         * Open an http(s) URL outside the app in the system browser.
         * Called from the settings "About" page (project homepage / issue tracker).
         *
         * window.open(url, "_blank") cannot be used for this: the WebView never
         * calls setSupportMultipleWindows, so the popup is silently dropped —
         * neither navigated nor handed to shouldOverrideUrlLoading.
         */
        @JavascriptInterface
        public void openExternalUrl(String url) {
            if (url == null || url.isEmpty()) return;
            Uri uri = Uri.parse(url);
            // Only http(s) — anything else would be handed straight to an
            // arbitrary OS protocol handler by the page's content.
            String scheme = uri.getScheme();
            if (!"http".equalsIgnoreCase(scheme) && !"https".equalsIgnoreCase(scheme)) {
                AppLog.w(TAG, "openExternalUrl: rejected scheme " + scheme);
                return;
            }
            AppLog.i(TAG, "openExternalUrl: " + url);
            activity.runOnUiThread(() -> {
                try {
                    Intent intent = new Intent(Intent.ACTION_VIEW, uri);
                    intent.addFlags(Intent.FLAG_ACTIVITY_NEW_TASK);
                    activity.startActivity(intent);
                } catch (Exception e) {
                    // No browser installed / activity not exported — nothing else
                    // we can do, but the failure must be visible in the logs.
                    AppLog.e(TAG, "openExternalUrl failed: " + e.getMessage());
                }
            });
        }

        /**
         * 在浏览器页面（{@link BrowserActivity}）里打开一个端口映射。
         *
         * 与主界面同一个进程（不再有 Cookie 隔离——浏览器要看的本来就是用户自己那些
         * 服务）。singleTask：页面已经开着时系统会把它提到前台并走 onNewIntent，
         * 不新建 Activity（也就不会重新加载网页）。
         *
         * 端口映射面板的「打开」按钮走这里（优先于 openInBrowser）。
         */
        @JavascriptInterface
        public void openInSandbox(int port, String protocol, String host, String path, String sessionId) {
            AppLog.i(TAG, "openInSandbox: port=" + port + ", protocol=" + protocol + ", host=" + host + ", path=" + path);
            activity.runOnUiThread(() -> {
                String scheme = "https".equalsIgnoreCase(protocol) ? "https" : "http";
                Intent intent = new Intent(activity, BrowserActivity.class);
                intent.putExtra("port", port);
                intent.putExtra("protocol", scheme);
                intent.putExtra("host", host != null ? host : "");
                intent.putExtra("path", path != null ? path : "");
                // 主题随 Intent 带过去：保证打开那一刻就是 Web 现在的主题（偏好是
                // 异步落盘的，刚写进去的值不保证读得到）。
                intent.putExtra(BrowserActivity.EXTRA_THEME, ThemePalette.current(activity).id);
                // 接下来这一下 onPause 是被浏览器页盖住，不是进后台：先打个招呼，
                // 前端就不会把 WebSocket 断掉（断了服务端清掉浏览器认领）。
                BrowserActivity.markLaunching();
                activity.startActivity(intent);
            });
        }

        // Backward-compatible overload
        @JavascriptInterface
        public void openInSandbox(int port, String protocol, String host, String path) {
            openInSandbox(port, protocol, host, path, null);
        }

        /**
         * 打开浏览器页面（独立的一页），不带地址就是空标签。
         *
         * 前端点左栏「浏览器」页签时调它：安卓上浏览器是独立的一页（两个并列
         * Activity），不是在主界面里盖一块网页——那样网页永远盖在所有浮层之上。
         */
        @JavascriptInterface
        public void openBrowserPage() {
            activity.runOnUiThread(() -> {
                Intent intent = new Intent(activity, BrowserActivity.class);
                intent.putExtra(BrowserActivity.EXTRA_THEME, ThemePalette.current(activity).id);
                // 同上：这一下 onPause 不是进后台，别让前端断 WebSocket。
                BrowserActivity.markLaunching();
                activity.startActivity(intent);
            });
        }

        /**
         * 原生浏览器页面（{@link BrowserActivity}）此刻活着吗。
         *
         * 前端「这台设备开着浏览器页签」的认领判据：页没开就不认领，AI 选中
         * 这台设备时服务端会先请它开页（browser_open_tab），而不是把命令推给
         * 一台没有浏览器页的设备、每条都回 notReady。
         */
        @JavascriptInterface
        public boolean isBrowserPageOpen() {
            return currentBrowserPage() != null;
        }

        /**
         * Test whether a local forwarded port is reachable by attempting a TCP connect.
         * Uses a very short timeout (500ms) since we're connecting to localhost.
         * Returns true if the port accepts a TCP connection, false otherwise.
         * Used by the frontend to verify tunnel health before opening a port.
         *
         * IMPORTANT: This runs on the JavaBridge thread. A long timeout blocks ALL
         * JS bridge calls (including subsequent testPortReachable calls), causing
         * the frontend connecting-state polling to stall. 500ms is sufficient for
         * localhost — if the port is listening, the connection is near-instant.
         */
        @JavascriptInterface
        public boolean testPortReachable(int port) {
            if (port <= 0 || port > 65535) return false;
            try (java.net.Socket socket = new java.net.Socket()) {
                socket.connect(new java.net.InetSocketAddress("127.0.0.1", port), 500);
                return true;
            } catch (Exception e) {
                return false;
            }
        }

        /**
         * Force-reconnect the SSH tunnel (blocking).
         * WARNING: This blocks the JavaBridge thread for up to 15s.
         * Prefer reconnectTunnelAsync() to avoid ANR.
         * Kept for backward compat with older APKs.
         */
        @JavascriptInterface
        public boolean reconnectTunnel() {
            if (!BackgroundService.isRunning()) {
                AppLog.w(TAG, "reconnectTunnel: BackgroundService not running");
                return false;
            }
            try {
                return BackgroundService.forceReconnect(15000);
            } catch (Exception e) {
                AppLog.e(TAG, "reconnectTunnel: failed", e);
                return false;
            }
        }

        /**
         * Force-reconnect the SSH tunnel (non-blocking, async callback).
         * Calls the global JS function `window.__clawbenchReconnectResult(success)`
         * on the UI thread when done. Does NOT block the JavaBridge thread.
         */
        @JavascriptInterface
        public void reconnectTunnelAsync() {
            if (!BackgroundService.isRunning()) {
                AppLog.w(TAG, "reconnectTunnelAsync: BackgroundService not running");
                // Call callback with false immediately using WeakReference for safety
                activity.runOnUiThread(() -> {
                    try {
                        android.webkit.WebView wv = activity.webView;
                        if (wv != null && !activity.isFinishing() && !activity.isDestroyed()) {
                            wv.evaluateJavascript(
                                "window.__clawbenchReconnectResult && window.__clawbenchReconnectResult(false)", null);
                        }
                    } catch (Exception e) {
                        AppLog.d(TAG, "reconnectTunnelAsync: immediate callback failed", e);
                    }
                });
                return;
            }
            try {
                BackgroundService.forceReconnectAsync(15000, "window.__clawbenchReconnectResult && window.__clawbenchReconnectResult");
            } catch (Exception e) {
                AppLog.e(TAG, "reconnectTunnelAsync: failed", e);
            }
        }

        /**
         * 连接管理：把本机登记为一个设备（配对码来自服务端）。
         *
         * 同步阻塞调用（网络往返最多 20 秒）。凭据只写进本机私有偏好
         * （clawbench_device），不返回给页面；返回 {"ok":true,"deviceId":"…"}
         * 或 {"ok":false,"error":"…"}。
         */
        @JavascriptInterface
        public String devicePair(String code, String name) {
            try {
                String deviceId = DeviceChannel.pair(activity,
                        activity.prefs.getString(KEY_SERVER_URL, ""), code, name);
                return new org.json.JSONObject().put("ok", true).put("deviceId", deviceId).toString();
            } catch (Exception e) {
                try {
                    return new org.json.JSONObject().put("ok", false)
                            .put("error", e.getMessage() == null ? activity.userLangString(R.string.device_pair_failed) : e.getMessage()).toString();
                } catch (org.json.JSONException ignored) {
                    return "{\"ok\":false,\"error\":\"pair failed\"}";
                }
            }
        }

        /**
         * 连接管理：异步配对（与 scanLanDevicesAsync 同一条理由——配对是
         * 网络往返，最多 20 秒，不能在 JavaBridge 线程上等，那会连累所有 JS
         * 桥调用）。立刻返回，配对结束后调
         * `window.__clawbenchDevicePairResult(reqId, payload)`，payload 是
         * {"ok":true,"deviceId":"…"} 或 {"ok":false,"error":"…"}。
         */
        @JavascriptInterface
        public void devicePairAsync(String code, String name, String reqId) {
            final String id = reqId == null ? "" : reqId;
            final String pairCode = code == null ? "" : code;
            final String pairName = name == null ? "" : name;
            try {
                new Thread(() -> {
                    String payload;
                    try {
                        String deviceId = DeviceChannel.pair(activity,
                                activity.prefs.getString(KEY_SERVER_URL, ""), pairCode, pairName);
                        payload = new org.json.JSONObject().put("ok", true).put("deviceId", deviceId).toString();
                    } catch (Exception e) {
                        String msg = e.getMessage() == null
                                ? activity.userLangString(R.string.device_pair_failed) : e.getMessage();
                        try {
                            payload = new org.json.JSONObject().put("ok", false).put("error", msg).toString();
                        } catch (org.json.JSONException ignored) {
                            payload = "{\"ok\":false,\"error\":\"pair failed\"}";
                        }
                    }
                    postDevicePairResult(id, payload);
                }, "device-pair").start();
            } catch (RuntimeException | Error e) {
                postDevicePairResult(id, "{\"ok\":false,\"error\":\"pair failed\"}");
            }
        }

        private void postDevicePairResult(String id, String payload) {
            activity.runOnUiThread(() -> {
                try {
                    android.webkit.WebView wv = activity.webView;
                    if (wv != null && !activity.isFinishing() && !activity.isDestroyed()) {
                        wv.evaluateJavascript(
                                "window.__clawbenchDevicePairResult && window.__clawbenchDevicePairResult("
                                        + org.json.JSONObject.quote(id) + "," + payload + ")", null);
                    }
                } catch (Exception e) {
                    AppLog.d(TAG, "devicePairAsync: callback failed", e);
                }
            });
        }

        /** 连接管理：本机桥接通道是否可用及其稳定 local_id；没有服务器时返回 null。 */
        @JavascriptInterface
        public String deviceStatus() {
            if (!DeviceChannel.hasServer(activity)) return null;
            try {
                return new org.json.JSONObject()
                        .put("deviceId", DeviceChannel.deviceId(activity))
                        .put("connected", DeviceChannel.isConnected())
                        .toString();
            } catch (org.json.JSONException e) {
                return null;
            }
        }

        /** 连接管理：清掉本机设备通道记录（下次连接会以新的 local_id 自动登记）。 */
        @JavascriptInterface
        public void deviceUnpair() {
            DeviceChannel.unpair(activity);
        }

        /** 连接管理：重新连接设备命令通道（只连当前激活的服务端）。 */
        @JavascriptInterface
        public void deviceReconnect() {
            DeviceChannel.onServerChanged(activity, activity.prefs.getString(KEY_SERVER_URL, ""));
        }

        /**
         * 局域网扫描：列本机可扫描的网卡（网段下拉用）。
         * 只在本地读网卡列表，不联网，可以同步返回。
         * 返回 {"interfaces":[{name, ip, cidr, default}]}。
         */
        @JavascriptInterface
        public String listLanInterfaces() {
            return LanScan.listInterfacesJson();
        }

        /**
         * 局域网扫描（异步）。
         * 扫一次最多 15 秒，不能在 JavaBridge 线程上等——那会连累所有 JS 桥调用
         * （与 testPortReachable 同一条理由）。扫完调
         * `window.__clawbenchLanScanResult(reqId, payload)`，payload 是
         * {"ok":true,"result":{...}} 或 {"ok":false,"error":"..."}。
         */
        @JavascriptInterface
        public void scanLanDevicesAsync(String cidr, String reqId) {
            final String id = reqId == null ? "" : reqId;
            if (!LanScan.tryBeginScan()) {
                postLanScanResult(id, LanScan.busyScanJson(activity.userLangString(R.string.lan_scan_busy)));
                return;
            }
            final String target = cidr == null ? "" : cidr;
            try {
                new Thread(() -> {
                    try {
                        postLanScanResult(id, LanScan.scanJson(target));
                    } finally {
                        LanScan.finishScan();
                    }
                }, "lan-scan").start();
            } catch (RuntimeException | Error e) {
                LanScan.finishScan();
                postLanScanResult(id, "{\"ok\":false,\"error\":\"scan failed\"}");
            }
        }

        private void postLanScanResult(String id, String payload) {
            activity.runOnUiThread(() -> {
                try {
                    android.webkit.WebView wv = activity.webView;
                    if (wv != null && !activity.isFinishing() && !activity.isDestroyed()) {
                        wv.evaluateJavascript(
                                "window.__clawbenchLanScanResult && window.__clawbenchLanScanResult("
                                        + org.json.JSONObject.quote(id) + "," + payload + ")", null);
                    }
                } catch (Exception e) {
                    AppLog.d(TAG, "scanLanDevicesAsync: callback failed", e);
                }
            });
        }

        /**
         * Get the saved password for the active server, for auto-login.
         * Returns empty string if no password is saved.
         */
        @JavascriptInterface
        public String getPassword() {
            return activity.savedPasswordFor(activity.prefs.getString(KEY_SERVER_URL, ""));
        }

        /**
         * Save the SSH password. Called from WebView after successful login.
         * The same password is used for both web auth and SSH auth.
         */
        @JavascriptInterface
        public void setSSHPassword(String pwd) {
            BackgroundService.setPassword(activity, pwd);
        }

        /**
         * Download a file from the ClawBench server to the Downloads directory,
         * streaming byte progress to the in-product progress bar.
         *
         * <p>Deliberately a distinct method name rather than an overload of
         * {@link #downloadFile(String)}: the WebView JavaScript bridge resolves
         * @JavascriptInterface methods by name, and overloads collide there
         * (one wins unpredictably), which would break the legacy one-arg call.
         *
         * @param path File path — relative (project-internal) or absolute (external, starts with /)
         * @param fileName Display/save name; derived from the path when empty
         * @param downloadId Renderer-allocated id, echoed in every progress event
         */
        @JavascriptInterface
        public void downloadFileWithProgress(String path, String fileName, int downloadId) {
            activity.streamDownloadWithProgress(path, fileName, downloadId);
        }

        /**
         * Legacy single-argument form, kept for older WebView bundles that
         * predate the progress bar. Routes through DownloadManager as before.
         */
        @JavascriptInterface
        public void downloadFile(String path) {
            activity.runOnUiThread(() -> {
                String serverUrl = activity.prefs.getString(KEY_SERVER_URL, "");
                if (serverUrl.isEmpty()) return;
                String url;
                if (path.startsWith("/")) {
                    url = serverUrl + "/api/fs/raw/?download=1&target=" + Uri.encode(path);
                } else {
                    url = serverUrl + "/api/fs/raw/" + Uri.encode(path, "/") + "?download=1";
                }
                // Trigger the DownloadListener by asking WebView to load the URL
                // The ?download=1 param makes the server return Content-Disposition: attachment
                // which forces WebView to trigger the DownloadListener instead of rendering inline
                // webView is null once destroyWebView() has run (Activity teardown).
                if (activity.webView != null) activity.webView.loadUrl(url);
            });
        }

        /**
         * Cancel an in-flight {@link #downloadFile} streaming download.
         * @param downloadId id passed to downloadFile
         */
        @JavascriptInterface
        public void cancelDownload(int downloadId) {
            activity.cancelStreamDownload(downloadId);
        }

        /**
         * Download a file by its full URL (e.g. /api/apk) using DownloadManager.
         * Unlike downloadFile(), this does not hardcode the /api/fs/raw/ prefix
         * and uses DownloadManager directly for reliable progress notifications.
         * For APK files, automatically triggers the system installer when download completes.
         * @param url Full URL or server-relative path (e.g. "/api/apk")
         * @param fileName Optional file name override; if empty, derived from URL
         */
        @JavascriptInterface
        public void downloadUrl(String url, String fileName) {
            String serverUrl = activity.prefs.getString(KEY_SERVER_URL, "");
            if (serverUrl.isEmpty()) return;
            String fullUrl = url.startsWith("http") ? url : serverUrl + url;
            activity.downloadFileViaManager(fullUrl, fileName);
        }

        /**
         * Download a blob of base64-encoded data to the Downloads directory.
         * Used for archive (zip) downloads which require a POST request
         * and cannot use the WebView loadUrl -> DownloadListener approach.
         * @param base64Data Base64-encoded file content (no data: prefix)
         * @param fileName File name for the download (e.g. "project.zip")
         */
        @JavascriptInterface
        public void downloadBlob(String base64Data, String fileName) {
            new Thread(() -> {
                try {
                    byte[] data = android.util.Base64.decode(base64Data, android.util.Base64.DEFAULT);
                    String mimeType = mimeTypeFor(fileName);
                    if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.Q) {
                        // Scoped storage: opening a path under public Downloads with
                        // the File API fails with EACCES regardless of permissions,
                        // so contribute the file through a MediaStore row instead.
                        ContentResolver cr = activity.getContentResolver();
                        Uri sink = createDownloadFile(cr, fileName, mimeType);
                        try (OutputStream os = cr.openOutputStream(sink, "w")) {
                            if (os == null) throw new IOException("no output stream for " + sink);
                            os.write(data);
                        } catch (Exception e) {
                            deleteDownloadFile(cr, sink);
                            throw e;
                        }
                        publishDownloadFile(cr, sink);
                        return;
                    }

                    java.io.File outDir = new java.io.File(
                            Environment.getExternalStoragePublicDirectory(Environment.DIRECTORY_DOWNLOADS), "ClawBench");
                    if (!outDir.exists()) outDir.mkdirs();
                    java.io.File outFile = new java.io.File(outDir, fileName);
                    java.io.FileOutputStream fos = new java.io.FileOutputStream(outFile);
                    fos.write(data);
                    fos.close();

                    // Register with DownloadManager so the system shows a completed
                    // notification and the file appears in the Downloads app.
                    try {
                        DownloadManager dm = (DownloadManager) activity.getSystemService(Context.DOWNLOAD_SERVICE);
                        dm.addCompletedDownload(fileName, activity.getString(R.string.download_description),
                                true, mimeType, outFile.getAbsolutePath(), data.length,
                                true /* show notification */);
                    } catch (Exception e) {
                        // addCompletedDownload may fail on some devices/scopes;
                        // the file is already saved, just skip the notification.
                        AppLog.w(TAG, "addCompletedDownload failed, file already saved", e);
                    }

                    // Notify MediaScanner so the file appears in Downloads app
                    Intent scanIntent = new Intent(Intent.ACTION_MEDIA_SCANNER_SCAN_FILE);
                    scanIntent.setData(Uri.fromFile(outFile));
                    activity.sendBroadcast(scanIntent);
                } catch (Exception e) {
                    AppLog.e(TAG, "downloadBlob failed", e);
                    activity.runOnUiThread(() ->
                            Toast.makeText(activity, R.string.download_failed, Toast.LENGTH_SHORT).show());
                }
            }).start();
        }

        /**
         * Put a PNG on the system clipboard (base64, no data-URI prefix).
         *
         * Called by「复制为截图」(web/src/utils/imageClipboard.ts) so a message
         * screenshot can be pasted into any app. Android's clipboard has no
         * "write bitmap" API: the portable form is a content:// URI backed by
         * our FileProvider, and the system grants the pasting app temporary
         * read access through that URI. The file lives in the shared cache dir
         * and is overwritten on every copy (cleaned up in onDestroy).
         *
         * @return true when the clipboard was written; the JS side then falls
         *         back to saving the file instead of claiming success.
         */
        @JavascriptInterface
        public boolean writeClipboardImage(String base64Png) {
            if (base64Png == null || base64Png.isEmpty()) return false;
            try {
                byte[] data = Base64.decode(base64Png, Base64.DEFAULT);
                if (data.length == 0) return false;
                // Not the shared cache dir: onDestroy wipes that, which would
                // break a paste that happens after the activity was recreated.
                File dir = new File(activity.getFilesDir(), "clipboard");
                if (!dir.exists()) dir.mkdirs();
                File file = new File(dir, "clipboard-image.png");
                try (FileOutputStream fos = new FileOutputStream(file)) {
                    fos.write(data);
                }
                Uri uri = androidx.core.content.FileProvider.getUriForFile(
                        activity, activity.getPackageName() + ".fileprovider", file);
                ClipboardManager cm = (ClipboardManager) activity.getSystemService(Context.CLIPBOARD_SERVICE);
                if (cm == null) return false;
                ClipData clip = new ClipData(
                        new android.content.ClipDescription("ClawBench image", new String[]{"image/png"}),
                        new ClipData.Item(uri));
                cm.setPrimaryClip(clip);
                return true;
            } catch (Exception e) {
                AppLog.w(TAG, "writeClipboardImage failed", e);
                return false;
            }
        }

        /**
         * Enable or disable volume key interception mode.
         * When enabled, volume up/down keys are forwarded to the WebView JS layer
         * via __onVolumeKey() callback instead of adjusting system volume.
         * Called by the terminal panel on open/close.
         * @param enabled true to intercept volume keys, false to restore default behavior
         */
        @JavascriptInterface
        public void setVolumeKeyMode(boolean enabled) {
            activity.volumeKeyMode = enabled;
        }

        /**
         * Open a chat session by dispatching an event to the WebView.
         * Called when a notification is tapped.
         */
        @JavascriptInterface
        public void openSession(String sessionId) {
            activity.runOnUiThread(() -> {
                // Null after Activity teardown; a tap on a stale notification
                // must not NPE.
                if (activity.webView == null) return;
                activity.webView.evaluateJavascript(
                    "window.dispatchEvent(new CustomEvent('clawbench-open-session', { detail: { sessionId: '" + sessionId + "' } }))",
                    null
                );
            });
        }

        /**
         * Returns pending navigation data from a notification tap that occurred
         * before the WebView was loaded (cold start). Returns null if none pending.
         * Called by the frontend on mount to handle deferred deep links.
         */
        @JavascriptInterface
        public String getPendingNavigation() {
            org.json.JSONObject nav = activity.pendingNavigation;
            activity.pendingNavigation = null;
            String result = nav != null ? nav.toString() : null;
            AppLog.i(TAG, "MainActivity: getPendingNavigation called, returning=" + result);
            return result;
        }

        /**
         * Returns a share that was imported before the page could take it
         * (cold start), then clears it. Returns null when there is nothing
         * pending.
         *
         * The payload is only valid once the app knows its project — the
         * frontend validates it against that — which is why it is pulled here
         * instead of pushed with the event.
         */
        @JavascriptInterface
        public String getPendingShareImport() {
            String result = activity.pendingShareImport;
            activity.pendingShareImport = null;
            AppLog.i(TAG, "MainActivity: getPendingShareImport called, hasValue=" + (result != null));
            return result;
        }

        /**
         * Start capturing Android logs and sending them to the server.
         * The logs are written (as [android] lines) to the unified
         * .clawbench/logs/client.log on the server.
         */
        @JavascriptInterface
        public void startLogCapture() {
            String baseUrl = activity.prefs.getString(KEY_SERVER_URL, "");
            if (!baseUrl.isEmpty()) {
                AppLog.startCapture(baseUrl);
                AppLog.logMemory(activity, TAG, "startLogCapture");
            }
        }

        /**
         * Stop capturing Android logs and flush remaining entries.
         */
        @JavascriptInterface
        public void stopLogCapture() {
            AppLog.stopCapture();
        }

        /**
         * Update the active terminal session count shown in the background notification.
         * Called from the WebView when terminal tabs are created/closed.
         * The notification text shows "N 个终端" alongside port forward count.
         */
        @JavascriptInterface
        public void setTerminalSessionCount(int count) {
            BackgroundService.setTerminalSessionCount(count);
        }

        /**
         * Get the saved server list as a JSON array.
         * Each entry: {"url":"https://host:port", "password":"..."}
         * Returns "[]" when no servers are saved.
         */
        @JavascriptInterface
        public String getServerList() {
            try {
                String json = activity.prefs.getString(KEY_SERVER_LIST, "[]");
                return json;
            } catch (Exception e) {
                return "[]";
            }
        }

        /**
         * Save (add or update) a server entry in the server list.
         * If a server with the same URL already exists, its password is updated
         * and the entry is moved to the head of the list (most recently used).
         * @param url      The server URL (e.g. "https://192.168.1.100:20000")
         * @param password The password for this server
         */
        @JavascriptInterface
        public void saveServer(String url, String password) {
            activity.saveServerInternal(url, password);
        }

        /**
         * Save (add or update) a server entry together with its optional
         * display name. An empty {@code name} clears any stored name.
         *
         * <p>A distinct method name rather than an overload of saveServer():
         * the WebView JavaScript bridge resolves @JavascriptInterface methods
         * by name, and overloads collide there. The 2-arg saveServer() stays
         * for older pages that never send a name.
         *
         * @param url      The server URL (e.g. "https://192.168.1.100:20000")
         * @param password The password for this server
         * @param name     Optional display name; "" or null means none
         */
        @JavascriptInterface
        public void saveServerNamed(String url, String password, String name) {
            activity.saveServerInternal(url, password, name);
        }

        /**
         * Remove a server entry from the server list by URL.
         *
         * <p>Also retires the active pointer when the deleted server was the
         * active one: otherwise the next cold start would auto-connect to a
         * server the user just deleted. The password goes with the entry, so
         * re-adding the same URL cannot silently inherit it.
         */
        @JavascriptInterface
        public void removeServer(String url) {
            activity.removeServerInternal(url);
        }

        /**
         * Set or clear the FLAG_KEEP_SCREEN_ON flag on the activity window.
         * When true, prevents the screen from turning off due to inactivity.
         * Used when preventScreenLock is enabled and AI is streaming or TTS
         * is playing, so the user can watch the output without the screen locking.
         * The flag is automatically cleared if the activity goes to background.
         * @param keepOn true to keep screen on, false to allow normal screen timeout
         */
        @JavascriptInterface
        public void setKeepScreenOn(boolean keepOn) {
            activity.runOnUiThread(() -> {
                if (keepOn) {
                    activity.getWindow().addFlags(android.view.WindowManager.LayoutParams.FLAG_KEEP_SCREEN_ON);
                    AppLog.i(TAG, "setKeepScreenOn: FLAG_KEEP_SCREEN_ON added");
                } else {
                    activity.getWindow().clearFlags(android.view.WindowManager.LayoutParams.FLAG_KEEP_SCREEN_ON);
                    AppLog.i(TAG, "setKeepScreenOn: FLAG_KEEP_SCREEN_ON cleared");
                }
            });
        }

        /**
         * Clear the WebView HTTP cache and hard-reload the page.
         * Called by the frontend after a server upgrade completes so stale
         * old-version assets (index.html / hash chunks) are not served from cache.
         */
        @JavascriptInterface
        public void reloadApp() {
            AppLog.i(TAG, "reloadApp: clearing cache and reloading");
            activity.runOnUiThread(() -> {
                if (activity.webView != null) {
                    activity.webView.clearCache(true);
                    activity.webView.reload();
                }
            });
        }

        /**
         * Share a file from the ClawBench server with another app via ACTION_SEND.
         * Downloads the file to a temp directory, then creates a share intent
         * with a FileProvider content URI.
         * @param path File path — relative (project-internal) or absolute (external, starts with /)
         * @param mimeType MIME type for the share intent (e.g. "image/png", "application/pdf")
         */
        @JavascriptInterface
        public void shareFile(String path, String mimeType) {
            // Path safety: reject traversal attempts
            if (path == null || path.isEmpty() || path.contains("..")) {
                AppLog.w(TAG, "shareFile: invalid path: " + path);
                return;
            }
            try {
                String decoded = java.net.URLDecoder.decode(path, "UTF-8");
                if (decoded.contains("..")) {
                    AppLog.w(TAG, "shareFile: invalid decoded path: " + path);
                    return;
                }
            } catch (Exception e) {
                AppLog.w(TAG, "shareFile: invalid path encoding: " + path);
                return;
            }

            new Thread(() -> {
                try {
                    String serverUrl = activity.prefs.getString(KEY_SERVER_URL, "");
                    if (serverUrl.isEmpty()) {
                        AppLog.w(TAG, "shareFile: no server URL");
                        return;
                    }

                    // Flush cookies and get auth cookie
                    CookieManager.getInstance().flush();
                    String cookie = CookieManager.getInstance().getCookie(serverUrl);
                    if (cookie == null || cookie.isEmpty()) {
                        AppLog.w(TAG, "shareFile: no auth cookie");
                        activity.runOnUiThread(() ->
                                Toast.makeText(activity, R.string.share_file_failed, Toast.LENGTH_SHORT).show());
                        return;
                    }

                    // Download file from server
                    String downloadUrl;
                    if (path.startsWith("/")) {
                        // External file: use ?path= query param
                        downloadUrl = serverUrl + "/api/fs/raw/?download=1&target=" + Uri.encode(path);
                    } else {
                        // Project-relative: use URL path
                        String encodedPath = Uri.encode(path, "/");
                        downloadUrl = serverUrl + "/api/fs/raw/" + encodedPath + "?download=1";
                    }

                    OkHttpClient client = activity.buildTrustingOkHttpClient();
                    Request request = new Request.Builder()
                            .url(downloadUrl)
                            .addHeader("Cookie", cookie)
                            .build();

                    // Stream to temp file in shared cache dir
                    String fileName = path.contains("/") ? path.substring(path.lastIndexOf("/") + 1) : path;
                    fileName = fileName.replaceAll("[\\\\/:*?\"<>|]", "_");
                    if (fileName.length() > 200) fileName = fileName.substring(0, 200);
                    final String safeFileName = fileName;
                    File tempFile = new File(activity.getSharedCacheDir(), UUID.randomUUID().toString() + "_" + safeFileName);

                    try (Response response = client.newCall(request).execute()) {
                        if (!response.isSuccessful() || response.body() == null) {
                            AppLog.w(TAG, "shareFile: download failed, code=" + response.code());
                            activity.runOnUiThread(() ->
                                    Toast.makeText(activity, R.string.share_file_failed, Toast.LENGTH_SHORT).show());
                            return;
                        }
                        try (InputStream is = response.body().byteStream();
                             FileOutputStream fos = new FileOutputStream(tempFile)) {
                            byte[] buffer = new byte[8192];
                            int len;
                            while ((len = is.read(buffer)) != -1) {
                                fos.write(buffer, 0, len);
                            }
                        }
                    }

                    tempFile.deleteOnExit();

                    // Get FileProvider content URI
                    String authority = activity.getPackageName() + ".fileprovider";
                    Uri contentUri = androidx.core.content.FileProvider.getUriForFile(activity, authority, tempFile);

                    // Build share intent
                    Intent shareIntent = new Intent(Intent.ACTION_SEND);
                    shareIntent.setType(mimeType != null && !mimeType.isEmpty() ? mimeType : "*/*");
                    shareIntent.putExtra(Intent.EXTRA_STREAM, contentUri);
                    shareIntent.addFlags(Intent.FLAG_GRANT_READ_URI_PERMISSION);

                    activity.runOnUiThread(() -> {
                        try {
                            activity.startActivity(Intent.createChooser(shareIntent, safeFileName));
                        } catch (Exception e) {
                            AppLog.w(TAG, "shareFile: chooser failed", e);
                            Toast.makeText(activity, R.string.share_file_failed, Toast.LENGTH_SHORT).show();
                        }
                    });

                } catch (Exception e) {
                    AppLog.e(TAG, "shareFile failed", e);
                    activity.runOnUiThread(() ->
                            Toast.makeText(activity, R.string.share_file_failed, Toast.LENGTH_SHORT).show());
                }
            }).start();
        }

        /**
         * Share multiple files with another app via ACTION_SEND_MULTIPLE.
         * @param pathsJson JSON array of file paths
         * @param mimeTypesJson JSON array of MIME types (one per path)
         */
        @JavascriptInterface
        public void shareFiles(String pathsJson, String mimeTypesJson) {
            if (pathsJson == null || pathsJson.isEmpty() || mimeTypesJson == null || mimeTypesJson.isEmpty()) return;

            final String[] paths;
            final String[] mimeTypes;
            try {
                org.json.JSONArray pathsArr = new org.json.JSONArray(pathsJson);
                org.json.JSONArray mimeArr = new org.json.JSONArray(mimeTypesJson);
                if (pathsArr.length() == 0 || pathsArr.length() != mimeArr.length()) return;
                paths = new String[pathsArr.length()];
                mimeTypes = new String[pathsArr.length()];
                for (int i = 0; i < pathsArr.length(); i++) {
                    paths[i] = pathsArr.getString(i);
                    mimeTypes[i] = mimeArr.getString(i);
                    // Path safety: reject traversal attempts
                    if (paths[i].contains("..")) {
                        AppLog.w(TAG, "shareFiles: invalid path: " + paths[i]);
                        return;
                    }
                    try {
                        String decoded = java.net.URLDecoder.decode(paths[i], "UTF-8");
                        if (decoded.contains("..")) {
                            AppLog.w(TAG, "shareFiles: invalid decoded path: " + paths[i]);
                            return;
                        }
                    } catch (Exception e) {
                        AppLog.w(TAG, "shareFiles: invalid path encoding: " + paths[i]);
                        return;
                    }
                }
            } catch (Exception e) {
                AppLog.w(TAG, "shareFiles: invalid JSON", e);
                return;
            }

            new Thread(() -> {
                try {
                    String serverUrl = activity.prefs.getString(KEY_SERVER_URL, "");
                    if (serverUrl.isEmpty()) {
                        AppLog.w(TAG, "shareFiles: no server URL");
                        return;
                    }

                    CookieManager.getInstance().flush();
                    String cookie = CookieManager.getInstance().getCookie(serverUrl);
                    if (cookie == null || cookie.isEmpty()) {
                        AppLog.w(TAG, "shareFiles: no auth cookie");
                        activity.runOnUiThread(() ->
                                Toast.makeText(activity, R.string.share_file_failed, Toast.LENGTH_SHORT).show());
                        return;
                    }

                    OkHttpClient client = activity.buildTrustingOkHttpClient();
                    String authority = activity.getPackageName() + ".fileprovider";
                    ArrayList<android.net.Uri> uriList = new ArrayList<>();
                    ArrayList<File> tempFiles = new ArrayList<>();
                    String commonMimeType = mimeTypes[0];

                    for (int i = 0; i < paths.length; i++) {
                        String path = paths[i];

                        // Build download URL
                        String downloadUrl;
                        if (path.startsWith("/")) {
                            downloadUrl = serverUrl + "/api/fs/raw/?download=1&target=" + Uri.encode(path);
                        } else {
                            String encodedPath = Uri.encode(path, "/");
                            downloadUrl = serverUrl + "/api/fs/raw/" + encodedPath + "?download=1";
                        }

                        Request request = new Request.Builder()
                                .url(downloadUrl)
                                .addHeader("Cookie", cookie)
                                .build();

                        String fileName = path.contains("/") ? path.substring(path.lastIndexOf("/") + 1) : path;
                        fileName = fileName.replaceAll("[\\\\/:*?\"<>|]", "_");
                        if (fileName.length() > 200) fileName = fileName.substring(0, 200);
                        File tempFile = new File(activity.getSharedCacheDir(), UUID.randomUUID().toString() + "_" + fileName);

                        try (Response response = client.newCall(request).execute()) {
                            if (!response.isSuccessful() || response.body() == null) {
                                AppLog.w(TAG, "shareFiles: download failed for " + path + ", code=" + response.code());
                                for (File f : tempFiles) f.delete();
                                return;
                            }
                            try (InputStream is = response.body().byteStream();
                                 FileOutputStream fos = new FileOutputStream(tempFile)) {
                                byte[] buffer = new byte[8192];
                                int len;
                                while ((len = is.read(buffer)) != -1) {
                                    fos.write(buffer, 0, len);
                                }
                            }
                        }

                        tempFile.deleteOnExit();
                        tempFiles.add(tempFile);
                        android.net.Uri contentUri = androidx.core.content.FileProvider.getUriForFile(activity, authority, tempFile);
                        uriList.add(contentUri);

                        // Determine common MIME type: if types differ, fall back to */*
                        if (!mimeTypes[i].equals(commonMimeType)) {
                            commonMimeType = "*/*";
                        }
                    }

                    if (uriList.isEmpty()) return;

                    // Build share intent
                    Intent shareIntent = new Intent(Intent.ACTION_SEND_MULTIPLE);
                    shareIntent.setType(commonMimeType);
                    shareIntent.putParcelableArrayListExtra(Intent.EXTRA_STREAM, uriList);
                    shareIntent.addFlags(Intent.FLAG_GRANT_READ_URI_PERMISSION);

                    activity.runOnUiThread(() -> {
                        try {
                            activity.startActivity(Intent.createChooser(shareIntent, activity.userLangString(R.string.share_multiple_files)));
                        } catch (Exception e) {
                            AppLog.w(TAG, "shareFiles: chooser failed", e);
                            Toast.makeText(activity, R.string.share_file_failed, Toast.LENGTH_SHORT).show();
                        }
                    });

                } catch (Exception e) {
                    AppLog.e(TAG, "shareFiles failed", e);
                    activity.runOnUiThread(() ->
                            Toast.makeText(activity, R.string.share_file_failed, Toast.LENGTH_SHORT).show());
                }
            }).start();
        }

        /**
         * Share text with another app via ACTION_SEND.
         * @param text Text content to share
         */
        @JavascriptInterface
        public void shareText(String text) {
            if (text == null || text.isEmpty()) return;
            activity.runOnUiThread(() -> {
                try {
                    Intent shareIntent = new Intent(Intent.ACTION_SEND);
                    shareIntent.setType("text/plain");
                    shareIntent.putExtra(Intent.EXTRA_TEXT, text);
                    activity.startActivity(Intent.createChooser(shareIntent, "Share"));
                } catch (Exception e) {
                    AppLog.w(TAG, "shareText: chooser failed", e);
                }
            });
        }

        /**
         * Check if the device is a Chinese OEM with aggressive background process
         * management (Xiaomi, Huawei, OPPO, vivo). The frontend uses this to
         * prompt the user to enable auto-start / battery optimization whitelisting.
         */
        @JavascriptInterface
        public boolean isChineseOem() {
            return OemUtils.isChineseOem();
        }

        /**
         * Get the detected OEM name for display purposes.
         * Returns one of: "xiaomi", "huawei", "oppo", "vivo", "samsung", "other".
         */
        @JavascriptInterface
        public String getOemName() {
            return OemUtils.detectOem().name().toLowerCase();
        }

        /**
         * Check if the auto-start prompt has been shown to the user.
         */
        @JavascriptInterface
        public boolean isOemAutoStartPrompted() {
            return OemUtils.isAutoStartPrompted(activity);
        }

        /**
         * Mark the auto-start prompt as shown (don't prompt again).
         */
        @JavascriptInterface
        public void setOemAutoStartPrompted() {
            OemUtils.setAutoStartPrompted(activity);
        }

        /**
         * Open the OEM-specific auto-start / startup manager settings.
         * Returns true if an intent was launched, false if not supported.
         */
        @JavascriptInterface
        public boolean openOemAutoStartSettings() {
            Intent intent = OemUtils.getAutoStartIntent(activity);
            if (intent != null) {
                try {
                    activity.startActivity(intent);
                    return true;
                } catch (Exception e) {
                    AppLog.w(TAG, "Failed to open OEM auto-start settings", e);
                }
            }
            return false;
        }

        /**
         * Open the OEM-specific battery optimization settings.
         * Returns true if an intent was launched, false if not supported.
         */
        @JavascriptInterface
        public boolean openOemBatterySettings() {
            Intent intent = OemUtils.getBatterySettingsIntent(activity);
            if (intent != null) {
                try {
                    activity.startActivity(intent);
                    return true;
                } catch (Exception e) {
                    AppLog.w(TAG, "Failed to open OEM battery settings", e);
                }
            }
            return false;
        }

        /**
         * Sync the last seen event ID cursor from the WebView WS to
         * SharedPreferences. Called by the frontend when it receives a
         * terminal-state event (completed/cancelled/failed/card_pending)
         * while the app is in the foreground. This prevents the native WS
         * fetchPendingEvents() from re-delivering already-seen events when
         * the app switches to background.
         */
        @JavascriptInterface
        public void updateLastSeenEventId(String eventId) {
            BackgroundService.updateLastSeenEventId(activity, eventId);
        }

        /**
         * Dismiss the native event notification for a session or task.
         *
         * Called by the frontend when the user marks the subject read (opening
         * the session / task detail). The notification only auto-cancels on tap,
         * so without this a stale notification stays in the shade and re-opens
         * the session when tapped again. Best-effort; empty ids are ignored.
         */
        @JavascriptInterface
        public void dismissEventNotification(String taskId, String sessionId) {
            BackgroundService.cancelEventNotification(activity, taskId, sessionId);
        }

        /**
         * Enable or disable native push notifications from the WebView settings UI.
         * When disabled, stops the native WS connection and WorkManager polling.
         * When enabled, allows the next onPause() to start native WS.
         */
        @JavascriptInterface
        public void setNativePushEnabled(boolean enabled) {
            AppLog.i(TAG, "JSBridge: setNativePushEnabled=" + enabled);
            BackgroundService.setNativePushEnabled(activity, enabled);
        }

        /**
         * Enable or disable the desktop floating status window from the WebView
         * settings UI. Persisted through BackgroundService; takes effect on the
         * running service immediately when it is alive. When enabling, also asks
         * for the SYSTEM_ALERT_WINDOW overlay permission if it isn't granted yet.
         */
        @JavascriptInterface
        public void setFloatingWindowEnabled(boolean enabled) {
            AppLog.i(TAG, "JSBridge: setFloatingWindowEnabled=" + enabled);
            BackgroundService.setFloatingWindowEnabled(activity, enabled);
            if (enabled) {
                // The JS bridge runs on a WebView thread — hop to the UI thread
                // before startActivity for the permission settings screen.
                activity.runOnUiThread(activity::requestOverlayPermission);
            }
        }

        /**
         * Check whether the desktop floating status window is currently enabled.
         * Used by the WebView to read the initial state on settings page load.
         */
        @JavascriptInterface
        public boolean isFloatingWindowEnabled() {
            return BackgroundService.isFloatingWindowEnabled(activity);
        }

        /**
         * Enable or disable the Android 16 Live Updates status chip from the
         * WebView settings UI. Persisted through BackgroundService; takes
         * effect on the running service immediately when it is alive.
         * Independent of the floating window toggle.
         */
        @JavascriptInterface
        public void setLiveUpdateEnabled(boolean enabled) {
            AppLog.i(TAG, "JSBridge: setLiveUpdateEnabled=" + enabled);
            BackgroundService.setLiveUpdateEnabled(activity, enabled);
        }

        /**
         * Check whether the Android 16 Live Updates status chip is currently
         * enabled. Used by the WebView to read the initial state on settings
         * page load.
         */
        @JavascriptInterface
        public boolean isLiveUpdateEnabled() {
            return BackgroundService.isLiveUpdateEnabled(activity);
        }

        /**
         * Whether the system is currently able to promote Live Updates for
         * this app (Android 16+ and the user's Live Updates permission granted).
         * The WebView uses this to decide whether to guide the user to settings.
         */
        @JavascriptInterface
        public boolean canPostPromotedNotifications() {
            return LiveUpdateManager.canPostPromoted(activity);
        }

        /**
         * Open the system screen where the user can enable Live Updates for
         * this app (falls back to the app notification settings when no
         * promotion-specific screen exists on this device/ROM).
         */
        @JavascriptInterface
        public void openLiveUpdateSettings() {
            AppLog.i(TAG, "JSBridge: openLiveUpdateSettings");
            LiveUpdateManager.openPromotedSettings(activity);
        }

        /**
         * Check whether native push notifications are currently enabled.
         * Used by the WebView to read the initial state on settings page load.
         */
        @JavascriptInterface
        public boolean isNativePushEnabled() {
            return BackgroundService.isNativePushEnabled(activity);
        }

        /**
         * Get the persisted theme ID (e.g. 'gruvbox-dark', 'one-dark-pro').
         * Used by the static login page to match the main app's color scheme.
         * Returns 'gruvbox-dark' (the factory theme) when no theme has been saved yet.
         */
        @JavascriptInterface
        public String getTheme() {
            return activity.prefs.getString(KEY_THEME, "gruvbox-dark");
        }

        /**
         * Persist the full theme ID set from the WebView (e.g. 'github-light', 'nord').
         * The login page reads this via getTheme() on next launch to match
         * the main interface's color scheme.
         *
         * New 5-arg overload: also persists the resolved palette (bg / text /
         * textSecondary / accent) that the floating status window consumes via
         * FloatingThemeColors. The JS always sends 5 args.
         */
        @JavascriptInterface
        public void setTheme(String theme, String bg, String text, String textSecondary, String accent) {
            String id = (theme != null && !theme.isEmpty()) ? theme : "gruvbox-dark";
            activity.prefs.edit()
                    .putString(KEY_THEME, id)
                    .putString(KEY_THEME_BG, bg != null ? bg : "")
                    .putString(KEY_THEME_TEXT, text != null ? text : "")
                    .putString(KEY_THEME_TEXT_SECONDARY, textSecondary != null ? textSecondary : "")
                    .putString(KEY_THEME_ACCENT, accent != null ? accent : "")
                    .apply();
            // Apply theme to native views (splash overlay, status/nav bar)
            activity.runOnUiThread(() -> {
                activity.applyThemeColors();
                // 主题变化走广播通知浏览器页面（页面开着时也能立刻换色）——
                // 偏好是异步落盘的，刚写进去的值不保证马上读得到。
                Intent themeIntent = new Intent(BrowserActivity.ACTION_THEME_CHANGED);
                themeIntent.setPackage(activity.getPackageName());
                themeIntent.putExtra(BrowserActivity.EXTRA_THEME, id);
                activity.sendBroadcast(themeIntent);
            });
        }

        /**
         * Legacy 1-arg overload, kept for callers that only know the theme ID
         * (e.g. the static login page). Persists only the theme ID; the color
         * slots stay empty so FloatingThemeColors falls back to gruvbox-dark.
         */
        @JavascriptInterface
        public void setTheme(String theme) {
            setTheme(theme, null, null, null, null);
        }
    }

    /**
     * Resolve the saved password for one server URL from the server list.
     *
     * <p>The list is the per-server source of truth (each entry carries its own
     * password). {@code KEY_SSH_PASSWORD} is the legacy single global slot,
     * which belonged to whatever server was active when it was written — so it
     * may only be claimed by the current {@code KEY_SERVER_URL}. Without that
     * guard, switching to a cookie-only server would make the tunnel and the
     * cold-start auto-login reuse the previous server's password.
     *
     * @return the password, or "" when none is saved for this URL
     */
    private String savedPasswordFor(String url) {
        String fromList = listPasswordFor(url);
        if (fromList != null) return fromList;
        // Legacy fallback (read paths only): the global slot belongs to the
        // active server, so it may be claimed only by that URL.
        if (url != null && url.equals(prefs.getString(KEY_SERVER_URL, ""))) {
            return prefs.getString(KEY_SSH_PASSWORD, "");
        }
        return "";
    }

    /**
     * Password stored in the server LIST for this URL.
     *
     * @return the stored password (possibly ""), or null when the URL has no
     *         entry — which is what distinguishes "stored empty" from "absent"
     *         for {@link #savedPasswordFor}.
     */
    private String listPasswordFor(String url) {
        if (url == null || url.isEmpty()) return null;
        try {
            org.json.JSONArray list = new org.json.JSONArray(
                    prefs.getString(KEY_SERVER_LIST, "[]"));
            for (int i = 0; i < list.length(); i++) {
                org.json.JSONObject entry = list.getJSONObject(i);
                if (url.equals(entry.optString("url", ""))) {
                    return entry.optString("password", "");
                }
            }
        } catch (Exception e) {
            AppLog.w(TAG, "listPasswordFor: server list unreadable", e);
        }
        return null;
    }

    /**
     * Mirror a server's password into the global slot the SSH tunnel reads
     * ({@code BackgroundService} has no notion of a server list).
     *
     * <p>An empty {@code password} falls back to the server's own list entry,
     * and when that is also empty the slot is CLEARED rather than left holding
     * the previous server's credential — the login page passes "" when
     * connecting to a cookie-only server, and a stale password there makes the
     * tunnel authenticate with the wrong credential. The legacy global slot is
     * deliberately NOT consulted here: it may belong to a different server.
     */
    private void setActivePassword(String url, String password) {
        String resolved;
        if (password != null && !password.isEmpty()) {
            resolved = password;
        } else {
            String fromList = listPasswordFor(url);
            resolved = fromList != null ? fromList : "";
        }
        BackgroundService.setPassword(this, resolved);
    }

    /**
     * Save (add or update) a server entry in the server list.
     * If the URL already exists, its password is updated and the entry is
     * promoted to the head of the list (most recently used).
     * Thread-safe: only called on the UI thread.
     */
    private void saveServerInternal(String url, String password) {
        saveServerInternal(url, password, null);
    }

    /**
     * Save (add or update) a server entry, including its optional display name.
     *
     * <p>{@code name} has three distinct meanings and they must not be
     * conflated:
     * <ul>
     *   <li>{@code null} — the caller has no opinion (the legacy 2-arg
     *       saveServer, used by the Connect button). The stored name is left
     *       ALONE. Coercing null to "" here would erase a user's name every
     *       time they connected.</li>
     *   <li>a non-empty string — set the name (trimmed).</li>
     *   <li>an empty/whitespace string — CLEAR the name, removing the field
     *       entirely so the entry falls back to showing its address and cannot
     *       collide with other unnamed servers.</li>
     * </ul>
     * Thread-safe: only called on the UI thread.
     */
    private void saveServerInternal(String url, String password, String name) {
        try {
            org.json.JSONArray list = new org.json.JSONArray(
                    prefs.getString(KEY_SERVER_LIST, "[]"));
            org.json.JSONArray reordered = new org.json.JSONArray();
            org.json.JSONObject updated = null;

            // Find and update existing entry
            for (int i = 0; i < list.length(); i++) {
                org.json.JSONObject entry = list.getJSONObject(i);
                if (url.equals(entry.optString("url", ""))) {
                    entry.put("password", password);
                    if (name != null) applyServerName(entry, name.trim());
                    updated = entry;
                } else {
                    reordered.put(entry);
                }
            }

            // If not found, create new entry
            if (updated == null) {
                updated = new org.json.JSONObject();
                updated.put("url", url);
                updated.put("password", password);
                if (name != null) applyServerName(updated, name.trim());
            }

            // Insert at head (most recently used)
            org.json.JSONArray result = new org.json.JSONArray();
            result.put(updated);
            for (int i = 0; i < reordered.length(); i++) {
                result.put(reordered.get(i));
            }

            prefs.edit().putString(KEY_SERVER_LIST, result.toString()).apply();
        } catch (Exception e) {
            AppLog.e(TAG, "saveServerInternal failed", e);
        }
    }

    /**
     * Write the display name onto a server entry, removing the field entirely
     * when the name is empty.
     *
     * <p>{@code JSONObject.remove} is not enough on its own: an entry read from
     * prefs may carry an empty string written by an older build, and the login
     * page treats a present-but-empty name the same as absent only if we
     * normalise here. Keeping the key absent also means the on-disk shape is
     * identical to a pre-name build's, so a downgrade loses nothing.
     */
    private static void applyServerName(org.json.JSONObject entry, String trimmedName)
            throws org.json.JSONException {
        if (trimmedName.isEmpty()) {
            entry.remove("name");
        } else {
            entry.put("name", trimmedName);
        }
    }

    /**
     * Remove a server entry from the list, retiring the active pointer and the
     * tunnel's password slot when the deleted server was the active one.
     *
     * <p>Leaving {@code KEY_SERVER_URL} pointing at a deleted server made the
     * next cold start auto-connect to it (and, because the legacy global
     * password was never cleared, authenticate with its credential).
     * Thread-safe: only called on the UI thread.
     */
    private void removeServerInternal(String url) {
        try {
            org.json.JSONArray list = new org.json.JSONArray(
                    prefs.getString(KEY_SERVER_LIST, "[]"));
            org.json.JSONArray newList = new org.json.JSONArray();
            for (int i = 0; i < list.length(); i++) {
                org.json.JSONObject entry = list.getJSONObject(i);
                if (!url.equals(entry.optString("url", ""))) {
                    newList.put(entry);
                }
            }
            SharedPreferences.Editor editor = prefs.edit()
                    .putString(KEY_SERVER_LIST, newList.toString());
            // Forget the certificate we accepted for this address too: if the
            // user adds it back it may well be a different machine behind the
            // same address, and that has to be confirmed again.
            Set<String> trusted = CertificateTrust.withoutTrusted(
                    prefs.getStringSet(KEY_TRUSTED_CERT_ORIGINS, null), url);
            editor.putStringSet(KEY_TRUSTED_CERT_ORIGINS, trusted);
            if (url.equals(prefs.getString(KEY_SERVER_URL, ""))) {
                editor.putString(KEY_SERVER_URL, "");
                editor.putString(KEY_SSH_PASSWORD, "");
                // The tunnel may still be holding the deleted server's password
                // in memory; clear it so a running service cannot keep using it.
                BackgroundService.setPassword(this, "");
                // The device channel belongs to the server it was paired with: a
                // deleted active server must not keep answering commands.
                DeviceChannel.onServerChanged(this, "");
            }
            editor.apply();
        } catch (Exception e) {
            AppLog.e(TAG, "removeServer failed", e);
        }
    }

    /**
     * Log a message from the WebView JS layer through AppLog.
     * This gives frontend code explicit control over log relay to the server,
     * independent of the implicit onConsoleMessage capture.
     * @param level One of "D", "I", "W", "E"
     * @param tag   Log tag (e.g. "ChatStream", "PortForward")
     * @param msg   Log message
     */
    @JavascriptInterface
    public void log(String level, String tag, String msg) {
        switch (level) {
            case "E": AppLog.e(tag, msg); break;
            case "W": AppLog.w(tag, msg); break;
            case "I": AppLog.i(tag, msg); break;
            default:  AppLog.d(tag, msg); break;
        }
    }
}
