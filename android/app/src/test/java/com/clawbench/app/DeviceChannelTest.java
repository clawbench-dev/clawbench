package com.clawbench.app;

import android.content.Context;

import org.json.JSONObject;
import org.junit.Test;
import org.junit.runner.RunWith;
import org.robolectric.RobolectricTestRunner;
import org.robolectric.RuntimeEnvironment;
import org.robolectric.annotation.Config;

import static org.junit.Assert.*;

/**
 * 安卓设备通道的纯逻辑部分：命令应答与配对状态。
 *
 * 真正的 TCP 探测与局域网扫描不在这里跑（那会打真网络）；这里钉的是
 * 「只认 probe 与 scan」「没有 id 不回包」「非法目标不误报可达」这些写错了
 * 不会报错、只会静默出问题的规则。
 */
@RunWith(RobolectricTestRunner.class)
@Config(sdk = 28)
public class DeviceChannelTest {

    @Test
    public void unsupportedCommandTypeIsRejected() throws Exception {
        String reply = DeviceChannel.replyForCommand("{\"id\":\"1\",\"type\":\"shell\"}");
        assertNotNull(reply);
        JSONObject json = new JSONObject(reply);
        assertEquals("1", json.getString("id"));
        assertFalse(json.getBoolean("ok"));
        assertEquals("unsupported command", json.getString("error"));
    }

    @Test
    public void listInterfacesReturnsJsonArrayWithoutProbing() throws Exception {
        // Read-only: the UI lists NICs first so the user can pick which to scan.
        String reply = DeviceChannel.replyForCommand("{\"id\":\"li\",\"type\":\"list_interfaces\"}");
        assertNotNull(reply);
        JSONObject json = new JSONObject(reply);
        assertEquals("li", json.getString("id"));
        assertTrue(json.getBoolean("ok"));
        assertTrue(json.getJSONArray("result") != null);
    }

    @Test
    public void frameWithoutIdGetsNoReply() {
        assertNull(DeviceChannel.replyForCommand("{\"type\":\"probe\",\"host\":\"10.0.0.2\",\"port\":22}"));
        assertNull(DeviceChannel.replyForCommand("not json"));
    }

    @Test
    public void probeRejectsInvalidTargetWithoutClaimingReachability() throws Exception {
        String reply = DeviceChannel.replyForCommand(
                "{\"id\":\"2\",\"type\":\"probe\",\"host\":\"\",\"port\":22}");
        JSONObject json = new JSONObject(reply);
        assertTrue(json.getBoolean("ok"));
        assertFalse(json.getBoolean("reachable"));

        reply = DeviceChannel.replyForCommand(
                "{\"id\":\"3\",\"type\":\"probe\",\"host\":\"127.0.0.1\",\"port\":0}");
        json = new JSONObject(reply);
        assertTrue(json.getBoolean("ok"));
        assertFalse(json.getBoolean("reachable"));
    }

    @Test
    public void automaticBridgeUrlCarriesLocalIdAndCapabilities() {
        String url = DeviceChannel.buildDeviceWsUrl(
                "https://box.example:20000/", "lid-1", "Pixel 7", "android-arm64", DeviceChannel.CAPABILITIES);
        assertTrue(url.startsWith("wss://box.example:20000/api/connections/device/ws?"));
        assertTrue(url.contains("local_id=lid-1"));
        assertTrue(url.contains("platform=android-arm64"));
        assertTrue(url.contains("name=Pixel+7"));
        assertTrue(url.contains("capabilities=tcp_probe%2Clan_scan%2Cserial"));
        // Android implements serial streams only (no tcp_stream).
        assertFalse(url.contains("tcp_stream"));
    }

    @Test
    public void localIdIsGeneratedOnceAndStable() {
        Context ctx = RuntimeEnvironment.getApplication();
        String id = DeviceChannel.localId(ctx);
        assertNotNull(id);
        assertFalse(id.isEmpty());
        assertEquals(id, DeviceChannel.localId(ctx));
        assertEquals(id, DeviceChannel.deviceId(ctx));
    }

    @Test
    public void pairRequiresCodeAndServer() {
        Context ctx = RuntimeEnvironment.getApplication();
        try {
            DeviceChannel.pair(ctx, "http://127.0.0.1:1", "", "x");
            fail("empty code must be rejected");
        } catch (Exception expected) {
            assertNotNull(expected.getMessage());
            assertFalse(expected.getMessage().isEmpty());
        }
        try {
            DeviceChannel.pair(ctx, "", "ABCD-EFGH", "x");
            fail("empty server must be rejected");
        } catch (Exception expected) {
            assertNotNull(expected.getMessage());
            assertFalse(expected.getMessage().isEmpty());
        }
    }
}
