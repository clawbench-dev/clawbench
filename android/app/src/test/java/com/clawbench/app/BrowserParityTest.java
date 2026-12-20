package com.clawbench.app;

import org.json.JSONArray;
import org.json.JSONObject;
import org.junit.Test;

import java.io.File;
import java.io.FileInputStream;
import java.nio.charset.StandardCharsets;
import java.util.ArrayList;
import java.util.HashSet;
import java.util.List;
import java.util.Set;
import java.util.regex.Matcher;
import java.util.regex.Pattern;

import static org.junit.Assert.assertEquals;
import static org.junit.Assert.assertFalse;
import static org.junit.Assert.assertTrue;

/**
 * 客户端内置浏览器的双端特性清单守卫（桌面端 ⇄ 安卓端）。
 *
 * 清单是仓库根的 {@code testdata/browser-parity.json}，桌面端由
 * {@code web/src/components/browser/__tests__/browserParity.test.ts} 校验同一份，
 * 两个 runner 谁先跑都会把分叉拦下来。
 *
 * 为什么要有它：删「自动建端口映射」时，安卓 {@code BrowserActivity} 里
 * 「地址是 localhost 就等隧道」那段没有跟着删——没建映射的本机端口也会盖
 * 「正在等待隧道连接…」等 30 秒，而桌面端一直直接打开。两端各写各的、
 * 不知道对方缺了什么，这类分叉就会一直发生。
 *
 * 这里钉三件事：
 *  1. 清单里标了 {@code both} 的特性，两端都要有对应入口；
 *  2. 安卓端的菜单项与菜单顶部快捷操作必须全部登记在清单里——新加一个只在一端
 *     有的按钮而不补另一端、也不写理由，这里就红；
 *  3. 只在单端有的特性必须写明理由（刻意的平台差异，不是漏做）。
 */
public class BrowserParityTest {

    private static final String MATRIX = "testdata/browser-parity.json";

    private static final String[] DESKTOP_FILES = {
            "web/src/components/browser/BrowserPanel.vue",
    };
    private static final String[] ANDROID_FILES = {
            "app/src/main/res/layout/activity_browser.xml",
            "app/src/main/java/com/clawbench/app/BrowserActivity.java",
    };

    private static String read(String rel) throws Exception {
        // 测试的 cwd 可能是仓库根、android/ 或 android/app：逐级往上找。
        File dir = new File("").getAbsoluteFile();
        for (int i = 0; i < 6 && dir != null; i++) {
            File f = new File(dir, rel);
            if (f.isFile()) {
                try (FileInputStream in = new FileInputStream(f)) {
                    byte[] buf = new byte[(int) f.length()];
                    int n = in.read(buf);
                    return new String(buf, 0, n, StandardCharsets.UTF_8);
                }
            }
            dir = dir.getParentFile();
        }
        throw new AssertionError(rel + " not found from cwd: " + new File("").getAbsolutePath());
    }

    private static String joinFiles(String[] files) throws Exception {
        StringBuilder sb = new StringBuilder();
        for (String f : files) sb.append(read(f)).append('\n');
        return sb.toString();
    }

    private static JSONObject matrix() throws Exception {
        return new JSONObject(read(MATRIX));
    }

    private static List<JSONObject> entries(JSONObject matrix, String key) {
        List<JSONObject> out = new ArrayList<>();
        JSONArray arr = matrix.optJSONArray(key);
        if (arr == null) return out;
        for (int i = 0; i < arr.length(); i++) out.add(arr.optJSONObject(i));
        return out;
    }

    @Test
    public void everySharedFeatureHasARealEntryPointOnBothPlatforms() throws Exception {
        JSONObject matrix = matrix();
        String desktop = joinFiles(DESKTOP_FILES);
        String android = joinFiles(ANDROID_FILES);
        List<String> missing = new ArrayList<>();
        for (JSONObject f : entries(matrix, "both")) {
            String id = f.optString("id");
            String name = f.optString("name");
            String d = f.optString("desktop");
            String a = f.optString("android");
            if (d.isEmpty() || !desktop.contains(d)) {
                missing.add(id + "（" + name + "）：桌面端找不到锚点 " + (d.isEmpty() ? "(未填)" : d));
            }
            if (a.isEmpty() || !android.contains(a)) {
                missing.add(id + "（" + name + "）：安卓端找不到锚点 " + (a.isEmpty() ? "(未填)" : a));
            }
        }
        assertTrue(
                "两端特性分叉了：补上缺的那一端，或在 testdata/browser-parity.json 里说明它为什么只在单端有\n"
                        + String.join("\n", missing),
                missing.isEmpty());
    }

    @Test
    public void everyMenuEntryAndQuickActionOnAndroidIsRegistered() throws Exception {
        JSONObject matrix = matrix();
        String android = joinFiles(ANDROID_FILES);
        Set<String> listed = new HashSet<>();
        for (String key : new String[]{"both", "androidOnly"}) {
            for (JSONObject f : entries(matrix, key)) {
                String a = f.optString("android");
                if (!a.isEmpty()) listed.add(a);
                String anchor = f.optString("anchor");
                if (!anchor.isEmpty() && key.equals("androidOnly")) listed.add(anchor);
            }
        }
        Matcher m = Pattern.compile("android:id=\"@\\+id/(mi[A-Za-z0-9]+|btnQuick[A-Za-z0-9]+)\"")
                .matcher(android);
        List<String> unlisted = new ArrayList<>();
        while (m.find()) {
            String full = "android:id=\"@+id/" + m.group(1) + "\"";
            if (!listed.contains(full)) unlisted.add(full);
        }
        assertTrue(
                "安卓端多出了没登记的菜单项/快捷操作：两端各补一份，并在 testdata/browser-parity.json 里登记\n"
                        + String.join("\n", unlisted),
                unlisted.isEmpty());
    }

    @Test
    public void singlePlatformEntriesSayWhyAndTheirAnchorExists() throws Exception {
        JSONObject matrix = matrix();
        String desktop = joinFiles(DESKTOP_FILES);
        String android = joinFiles(ANDROID_FILES);
        for (JSONObject f : entries(matrix, "desktopOnly")) {
            String id = f.optString("id");
            assertFalse("桌面端专属的 " + id + " 必须写明理由", f.optString("reason").isEmpty());
            String anchor = f.optString("anchor");
            assertTrue("桌面端找不到 " + id + " 的锚点 " + anchor, desktop.contains(anchor));
        }
        for (JSONObject f : entries(matrix, "androidOnly")) {
            String id = f.optString("id");
            assertFalse("安卓端专属的 " + id + " 必须写明理由", f.optString("reason").isEmpty());
            String anchor = f.optString("anchor");
            assertTrue("安卓端找不到 " + id + " 的锚点 " + anchor, android.contains(anchor));
        }
    }

    @Test
    public void idsAreUniqueAndNamed() throws Exception {
        JSONObject matrix = matrix();
        Set<String> ids = new HashSet<>();
        for (String key : new String[]{"both", "desktopOnly", "androidOnly"}) {
            for (JSONObject f : entries(matrix, key)) {
                String id = f.optString("id");
                assertFalse("某个条目没有 id", id.isEmpty());
                assertFalse("重复的 id: " + id, ids.contains(id));
                ids.add(id);
                assertFalse(id + " 没有 name", f.optString("name").isEmpty());
            }
        }
        assertEquals("清单里至少要有一批两端共有的特性", true, ids.size() > 10);
    }
}
