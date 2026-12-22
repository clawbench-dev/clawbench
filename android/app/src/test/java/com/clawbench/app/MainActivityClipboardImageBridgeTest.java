package com.clawbench.app;

import android.content.ClipData;
import android.content.ClipboardManager;
import android.content.Context;
import android.net.Uri;
import android.util.Base64;

import org.junit.After;
import org.junit.Before;
import org.junit.Test;
import org.junit.runner.RunWith;
import org.robolectric.Robolectric;
import org.robolectric.RobolectricTestRunner;
import org.robolectric.annotation.Config;

import java.lang.reflect.Constructor;
import java.lang.reflect.Method;

import static org.junit.Assert.assertEquals;
import static org.junit.Assert.assertFalse;
import static org.junit.Assert.assertNotNull;
import static org.junit.Assert.assertTrue;

/**
 * 「复制为截图」在安卓端的出口：ClawBenchNative.writeClipboardImage。
 *
 * 之前安卓没有这个方法，前端（imageClipboard.ts）只能降级落盘，用户点
 * 「复制为截图」后剪贴板里是空的、什么都粘不出来。这里钉住三件事：
 *   1. 桥方法存在且带 @JavascriptInterface；
 *   2. 写进去的剪贴板条目是 content:// URI（安卓剪贴板放图片的唯一可移植形式）；
 *   3. 坏输入返回 false，而不是假装成功让前端报「已复制图片」。
 */
@RunWith(RobolectricTestRunner.class)
@Config(sdk = 34)
public class MainActivityClipboardImageBridgeTest {

    private MainActivity activity;
    private Object webAppInterface;

    @Before
    public void setUp() throws Exception {
        activity = Robolectric.buildActivity(MainActivity.class).get();
        Class<?> waiClass = Class.forName("com.clawbench.app.MainActivity$WebAppInterface");
        Constructor<?> constructor = waiClass.getDeclaredConstructor(MainActivity.class);
        constructor.setAccessible(true);
        webAppInterface = constructor.newInstance(activity);
    }

    @After
    public void tearDown() throws Exception {
        activity.finish();
    }

    @Test
    public void writeClipboardImage_isAJavascriptInterfaceMethod() throws Exception {
        Method method = webAppInterface.getClass()
                .getDeclaredMethod("writeClipboardImage", String.class);
        assertNotNull("writeClipboardImage must exist on the Android bridge", method);
        assertNotNull("writeClipboardImage must be exposed to the WebView",
                method.getAnnotation(android.webkit.JavascriptInterface.class));
    }

    @Test
    public void writeClipboardImage_putsAContentUriOnTheClipboard() throws Exception {
        byte[] png = new byte[]{(byte) 0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A};
        String base64 = Base64.encodeToString(png, Base64.NO_WRAP);

        Object result = invokeWrite(base64);

        assertTrue("a successful write must report true", Boolean.TRUE.equals(result));
        ClipboardManager cm = (ClipboardManager) activity.getSystemService(Context.CLIPBOARD_SERVICE);
        ClipData clip = cm.getPrimaryClip();
        assertNotNull("the clipboard must hold the image after the write", clip);
        Uri uri = clip.getItemAt(0).getUri();
        assertNotNull("the clipboard item must be a content:// URI", uri);
        assertTrue(uri.toString().startsWith("content://"));
    }

    @Test
    public void writeClipboardImage_rejectsEmptyInput() throws Exception {
        assertFalse(Boolean.TRUE.equals(invokeWrite("")));
        assertFalse(Boolean.TRUE.equals(invokeWrite(null)));
    }

    @Test
    public void readClipboardImage_isAJavascriptInterfaceMethod() throws Exception {
        Method method = webAppInterface.getClass().getDeclaredMethod("readClipboardImage");
        assertNotNull("readClipboardImage must exist on the Android bridge", method);
        assertNotNull("readClipboardImage must be exposed to the WebView",
                method.getAnnotation(android.webkit.JavascriptInterface.class));
    }

    @Test
    public void readClipboardImage_returnsEmptyStringWhenNoImageIsOnTheClipboard() throws Exception {
        // Robolectric's clipboard is empty (or holds the text we just wrote):
        // the reader must answer "" instead of throwing or faking bytes.
        ClipboardManager cm = (ClipboardManager) activity.getSystemService(Context.CLIPBOARD_SERVICE);
        cm.setPrimaryClip(ClipData.newPlainText("x", "text only"));
        Method method = webAppInterface.getClass().getDeclaredMethod("readClipboardImage");
        method.setAccessible(true);
        assertEquals("", method.invoke(webAppInterface));
    }

    private Object invokeWrite(String base64) throws Exception {
        Method method = webAppInterface.getClass()
                .getDeclaredMethod("writeClipboardImage", String.class);
        method.setAccessible(true);
        return method.invoke(webAppInterface, base64);
    }
}
