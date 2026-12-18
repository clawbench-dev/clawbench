package com.clawbench.app;

import android.app.Application;
import android.os.Build;
import android.webkit.WebView;

/**
 * 应用入口。
 *
 * 现在只有一个进程（主界面与浏览器页面都在里面）：两个 WebView 同进程是允许的，
 * 被禁的是「两个进程共用同一份 WebView 数据目录」。
 *
 * 下面的 `:browser` 分支是那道禁令的保险：万一以后又有一个 Activity 声明
 * `android:process=":browser"`（比如为了 Cookie 隔离重新拆进程），Android 9+
 * （API 28）会因为两个进程共用 WebView 数据目录直接崩，这里检测到 `:browser`
 * 进程就给它单独的数据目录后缀。目前没有 Activity 用它，所以这段不执行。
 */
public class ClawBenchApp extends Application {

    private static final String TAG = "ClawBench";

    @Override
    public void onCreate() {
        super.onCreate();

        // The port-forward transport default moved to HTTP/2; existing installs
        // (including ones that explicitly chose SSH) are moved over once, before
        // any tunnel code reads the preference.
        BackgroundService.migrateTunnelTransportToH2(this);

        if (isBrowserProcess()) {
            // Must be called before any WebView is created in this process
            if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.P) {
                try {
                    WebView.setDataDirectorySuffix("browser");
                    AppLog.i(TAG, "Browser process: set WebView data directory suffix");
                } catch (Exception e) {
                    AppLog.e(TAG, "Failed to set WebView data directory suffix", e);
                }
            }
        }
    }

    /**
     * 当前进程是不是 `:browser`（浏览器页面的独立进程）。
     * 现在没有 Activity 声明这个进程，所以实际恒为 false —— 留着是给「重新拆
     * 进程」时的兜底（见类注释）。
     */
    private boolean isBrowserProcess() {
        return getProcessNameSuffix().equals(":browser");
    }

    /**
     * Get the suffix of the current process name (e.g. ":browser", or "" for main).
     */
    private String getProcessNameSuffix() {
        try {
            String processName = "";
            if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.P) {
                processName = getProcessName();
            } else {
                // Fallback for pre-API 28: read from /proc/self/cmdline
                java.io.BufferedReader reader = new java.io.BufferedReader(
                    new java.io.FileReader("/proc/self/cmdline"));
                processName = reader.readLine().trim();
                reader.close();
            }
            int colon = processName.lastIndexOf(':');
            return colon >= 0 ? processName.substring(colon) : "";
        } catch (Exception e) {
            AppLog.w(TAG, "Failed to detect process name", e);
            return "";
        }
    }
}
