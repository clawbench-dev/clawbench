package com.clawbench.app;

import android.content.Context;

import okhttp3.mockwebserver.MockResponse;
import okhttp3.mockwebserver.MockWebServer;
import okhttp3.mockwebserver.RecordedRequest;

import org.junit.Test;
import org.junit.runner.RunWith;
import org.robolectric.RobolectricTestRunner;
import org.robolectric.RuntimeEnvironment;
import org.robolectric.annotation.Config;

import static org.junit.Assert.assertEquals;
import static org.junit.Assert.assertFalse;
import static org.junit.Assert.assertTrue;
import static org.junit.Assert.fail;

/**
 * DeviceChannel 的本地状态与配对请求。
 *
 * 不真的连 WebSocket：这里钉住配对成功/被拒后的本地记录、服务器切换时清掉旧
 * server、以及 WS URL 拼接（尾斜杠、http 升级、可选参数为空时不带）。
 */
@RunWith(RobolectricTestRunner.class)
@Config(sdk = 28)
public class DeviceChannelMoreTest {

    @Test
    public void pairStoresDeviceServerAndCredential() throws Exception {
        Context ctx = RuntimeEnvironment.getApplication();
        DeviceChannel.unpair(ctx);
        assertFalse(DeviceChannel.hasServer(ctx));
        assertEquals("", DeviceChannel.pairedServer(ctx));

        MockWebServer server = new MockWebServer();
        server.enqueue(new MockResponse().setResponseCode(201)
                .setBody("{\"device\":{\"id\":\"dev-42\"},\"credential\":\"cred-9\"}"));
        server.start();
        try {
            String base = server.url("/").toString().replaceAll("/$", "");
            String id = DeviceChannel.pair(ctx, base + "/", "ABCD-EFGH", "Pixel");
            assertEquals("dev-42", id);
            assertTrue(DeviceChannel.hasServer(ctx));
            assertEquals(base, DeviceChannel.pairedServer(ctx));

            RecordedRequest req = server.takeRequest();
            assertEquals("/api/connections/pair", req.getPath());
            String body = req.getBody().readUtf8();
            assertTrue(body.contains("\"code\":\"ABCD-EFGH\""));
            assertTrue(body.contains("\"name\":\"Pixel\""));
            assertTrue(body.contains("\"kind\":\"native\""));
            assertTrue(body.contains("\"serial\""));
        } finally {
            server.shutdown();
        }
    }

    @Test
    public void pairRejectedSurfacesStatusAndKeepsNoServer() throws Exception {
        Context ctx = RuntimeEnvironment.getApplication();
        DeviceChannel.unpair(ctx);
        MockWebServer server = new MockWebServer();
        server.enqueue(new MockResponse().setResponseCode(403).setBody("{}"));
        server.start();
        try {
            String base = server.url("/").toString();
            try {
                DeviceChannel.pair(ctx, base, "CODE", null);
                fail("non-201 must throw");
            } catch (Exception expected) {
                assertFalse(expected.getMessage().isEmpty());
            }
            assertFalse(DeviceChannel.hasServer(ctx));
        } finally {
            server.shutdown();
        }
    }

    @Test
    public void serverChangeAndUnpairManageRecordedServer() {
        Context ctx = RuntimeEnvironment.getApplication();
        DeviceChannel.unpair(ctx);
        DeviceChannel.onServerChanged(ctx, "https://box.example:20000/");
        assertTrue(DeviceChannel.hasServer(ctx));
        assertEquals("https://box.example:20000", DeviceChannel.pairedServer(ctx));

        DeviceChannel.onServerChanged(ctx, "");
        assertFalse(DeviceChannel.hasServer(ctx));
        DeviceChannel.unpair(ctx);
        assertFalse(DeviceChannel.isConnected());
    }

    @Test
    public void buildDeviceWsUrlHandlesHttpAndOptionalParams() {
        String url = DeviceChannel.buildDeviceWsUrl(
                "http://box.example:20000", "id 1&x", "", null, "");
        assertEquals("ws://box.example:20000/api/connections/device/ws?local_id=id+1%26x", url);

        String full = DeviceChannel.buildDeviceWsUrl(
                "https://box.example:20000", "lid", "Pixel 7", "android-arm64", "tcp_probe");
        assertEquals("wss://box.example:20000/api/connections/device/ws"
                + "?local_id=lid&name=Pixel+7&platform=android-arm64&capabilities=tcp_probe", full);
    }
}
