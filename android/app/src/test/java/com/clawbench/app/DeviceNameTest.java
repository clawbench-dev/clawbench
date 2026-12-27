package com.clawbench.app;

import android.content.Context;
import android.os.Build;
import android.provider.Settings;

import org.json.JSONObject;
import org.junit.Test;
import org.junit.runner.RunWith;
import org.robolectric.RobolectricTestRunner;
import org.robolectric.RuntimeEnvironment;
import org.robolectric.annotation.Config;

import java.lang.reflect.Field;

import static org.junit.Assert.assertEquals;
import static org.junit.Assert.assertNotNull;
import static org.junit.Assert.assertTrue;

/**
 * 安卓端上报给服务端的设备默认名（DeviceChannel.deviceName）。
 *
 * 口径：系统设置里用户给这台手机起的名字（Settings.Global.DEVICE_NAME，
 * API 25+）优先；没有就退回「厂商 + 型号」，厂商名已包含在型号前缀里时
 * 不重复拼。用户在 ClawBench 界面里改过的名字由服务端记住，压过这里。
 */
@RunWith(RobolectricTestRunner.class)
@Config(sdk = 28)
public class DeviceNameTest {

    private static void setBuildField(String name, String value) throws Exception {
        Field f = Build.class.getField(name);
        f.setAccessible(true);
        f.set(null, value);
    }

    private static void clearSystemName(Context ctx) {
        Settings.Global.putString(ctx.getContentResolver(), Settings.Global.DEVICE_NAME, "");
    }

    @Test
    public void systemDeviceNameWinsWhenSet() throws Exception {
        Context ctx = RuntimeEnvironment.getApplication();
        Settings.Global.putString(ctx.getContentResolver(), Settings.Global.DEVICE_NAME, "  泷泽的手机  ");
        assertEquals("泷泽的手机", DeviceChannel.deviceName(ctx));
        clearSystemName(ctx);
    }

    @Test
    public void fallsBackToManufacturerAndModel() throws Exception {
        Context ctx = RuntimeEnvironment.getApplication();
        clearSystemName(ctx);
        setBuildField("MANUFACTURER", "Xiaomi");
        setBuildField("MODEL", "23049RAD8C");
        assertEquals("Xiaomi 23049RAD8C", DeviceChannel.deviceName(ctx));
    }

    @Test
    public void doesNotRepeatManufacturerAlreadyInModel() throws Exception {
        Context ctx = RuntimeEnvironment.getApplication();
        clearSystemName(ctx);
        setBuildField("MANUFACTURER", "Google");
        setBuildField("MODEL", "Google Pixel 7");
        assertEquals("Google Pixel 7", DeviceChannel.deviceName(ctx));
    }

    @Test
    public void manufacturerOnlyAndModelOnlyAndNeither() throws Exception {
        Context ctx = RuntimeEnvironment.getApplication();
        clearSystemName(ctx);

        setBuildField("MANUFACTURER", "OnePlus");
        setBuildField("MODEL", "");
        assertEquals("OnePlus", DeviceChannel.deviceName(ctx));

        setBuildField("MANUFACTURER", "");
        setBuildField("MODEL", "Pixel 7");
        assertEquals("Pixel 7", DeviceChannel.deviceName(ctx));

        setBuildField("MANUFACTURER", "");
        setBuildField("MODEL", "");
        assertEquals("", DeviceChannel.deviceName(ctx));

        // 恢复，避免影响同进程里的其他用例。
        setBuildField("MANUFACTURER", "robolectric");
        setBuildField("MODEL", "robolectric");
    }

    @Test
    public void nullContextStillFallsBackToBuildFields() throws Exception {
        clearSystemName(RuntimeEnvironment.getApplication());
        setBuildField("MANUFACTURER", "Vivo");
        setBuildField("MODEL", "V2309A");
        assertEquals("Vivo V2309A", DeviceChannel.deviceName(null));
        setBuildField("MANUFACTURER", "robolectric");
        setBuildField("MODEL", "robolectric");
    }

    @Test
    public void listInterfacesCommandReturnsOkArray() throws Exception {
        String reply = DeviceChannel.replyForCommand("{\"id\":\"li2\",\"type\":\"list_interfaces\"}");
        assertNotNull(reply);
        JSONObject json = new JSONObject(reply);
        assertEquals("li2", json.getString("id"));
        assertTrue(json.getBoolean("ok"));
        assertNotNull(json.getJSONArray("result"));
    }
}
