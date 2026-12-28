package com.clawbench.app;

import org.json.JSONArray;
import org.json.JSONObject;
import org.junit.Test;

import java.util.ArrayList;
import java.util.Arrays;
import java.util.List;

import static org.junit.Assert.assertEquals;
import static org.junit.Assert.assertFalse;
import static org.junit.Assert.assertTrue;

/**
 * scanJsonWith 的多网段合并 / 去重 / 预算耗尽 / 截断分支。
 *
 * 网卡列表、拨号与 TLS 判定都是注入的假实现：这里验证的是合并逻辑，
 * 不是真的打网络。生产入口 scanJson 就是拿真网卡与真拨号调同一个函数。
 */
public class LanScanScanJsonTest {

    private static LanScan.Iface iface(String name, String ip, String cidr, boolean def) {
        LanScan.Iface it = new LanScan.Iface(name, ip, cidr);
        it.def = def;
        return it;
    }

    private static List<String> subnetsOf(JSONObject result) throws Exception {
        JSONArray arr = result.getJSONArray("subnets");
        List<String> out = new ArrayList<>();
        for (int i = 0; i < arr.length(); i++) out.add(arr.getString(i));
        return out;
    }

    @Test
    public void mergesDevicesAcrossSubnetsAndDeduplicatesPorts() throws Exception {
        List<LanScan.Iface> ifaces = Arrays.asList(
                iface("eth0", "192.168.1.5", "192.168.1.0/24", true),
                iface("eth1", "10.0.0.5", "10.0.0.0/24", false));
        // 同一个 IP 在两个网段的探测里都出现（重叠网段时会这样）：端口要合并去重。
        LanScan.Dialer dialer = (host, port, timeout) ->
                (host.equals("192.168.1.9") && (port == 80 || port == 8080))
                        || (host.equals("10.0.0.9") && port == 22);
        LanScan.TlsProber prober = (host, port, timeout) -> false;

        String raw = LanScan.scanJsonWith("", ifaces, dialer, prober, 15000L);
        JSONObject root = new JSONObject(raw);
        assertTrue(root.getBoolean("ok"));
        JSONObject result = root.getJSONObject("result");

        assertEquals("192.168.1.0/24", result.getString("subnet"));
        assertEquals(Arrays.asList("192.168.1.0/24", "10.0.0.0/24"), subnetsOf(result));
        assertFalse(result.getBoolean("truncated"));
        assertTrue(result.getInt("scanned") > 0);

        JSONArray devices = result.getJSONArray("devices");
        assertEquals(2, devices.length());
        // 按 IP 数值排序：10.0.0.9 在 192.168.1.9 之前。
        assertEquals("10.0.0.9", devices.getJSONObject(0).getString("ip"));
        assertEquals("192.168.1.9", devices.getJSONObject(1).getString("ip"));
        JSONArray ports = devices.getJSONObject(1).getJSONArray("ports");
        assertEquals(2, ports.length());
        assertEquals(80, ports.getJSONObject(0).getInt("port"));
        assertEquals(8080, ports.getJSONObject(1).getInt("port"));
    }

    @Test
    public void explicitCidrScansOnlyThatSubnet() throws Exception {
        List<LanScan.Iface> ifaces = Arrays.asList(
                iface("eth0", "192.168.1.5", "192.168.1.0/24", true),
                iface("eth1", "10.0.0.5", "10.0.0.0/24", false));
        LanScan.Dialer dialer = (host, port, timeout) -> false;
        LanScan.TlsProber prober = (host, port, timeout) -> false;

        JSONObject root = new JSONObject(
                LanScan.scanJsonWith("10.0.0.0/24", ifaces, dialer, prober, 15000L));
        assertTrue(root.getBoolean("ok"));
        JSONObject result = root.getJSONObject("result");
        assertEquals("10.0.0.0/24", result.getString("subnet"));
        assertEquals(Arrays.asList("10.0.0.0/24"), subnetsOf(result));
    }

    @Test
    public void foreignCidrIsRejected() throws Exception {
        List<LanScan.Iface> ifaces = Arrays.asList(iface("eth0", "192.168.1.5", "192.168.1.0/24", true));
        LanScan.Dialer dialer = (host, port, timeout) -> false;
        LanScan.TlsProber prober = (host, port, timeout) -> false;

        JSONObject root = new JSONObject(
                LanScan.scanJsonWith("8.8.8.0/24", ifaces, dialer, prober, 15000L));
        assertFalse(root.getBoolean("ok"));
        assertTrue(root.has("error"));
    }

    @Test
    public void noInterfacesIsAnError() throws Exception {
        LanScan.Dialer dialer = (host, port, timeout) -> false;
        LanScan.TlsProber prober = (host, port, timeout) -> false;

        JSONObject root = new JSONObject(
                LanScan.scanJsonWith("", new ArrayList<LanScan.Iface>(), dialer, prober, 15000L));
        assertFalse(root.getBoolean("ok"));
    }

    @Test
    public void budgetExhaustedBetweenSubnetsMarksTruncated() throws Exception {
        List<LanScan.Iface> ifaces = Arrays.asList(
                iface("eth0", "192.168.1.5", "192.168.1.0/24", true),
                iface("eth1", "10.0.0.5", "10.0.0.0/24", false));
        // 预算给 0：第一个网段就算预算已耗尽，直接标 truncated 退出。
        LanScan.Dialer dialer = (host, port, timeout) -> false;
        LanScan.TlsProber prober = (host, port, timeout) -> false;

        JSONObject root = new JSONObject(
                LanScan.scanJsonWith("", ifaces, dialer, prober, 0L));
        assertTrue(root.getBoolean("ok"));
        JSONObject result = root.getJSONObject("result");
        assertTrue("预算耗尽要标 truncated", result.getBoolean("truncated"));
        assertEquals("没跑任何网段", 0, result.getJSONArray("subnets").length());
        assertEquals("192.168.1.0/24", result.getString("subnet"));
    }

    @Test
    public void wideSubnetIsCappedAndMarkedTruncated() throws Exception {
        // /16 宽于 /24：只取前 MAX_ADDRESSES 个地址，并标 truncated。
        List<LanScan.Iface> ifaces = Arrays.asList(iface("eth0", "10.0.5.5", "10.0.0.0/16", true));
        LanScan.Dialer dialer = (host, port, timeout) -> false;
        LanScan.TlsProber prober = (host, port, timeout) -> false;

        JSONObject root = new JSONObject(
                LanScan.scanJsonWith("10.0.0.0/16", ifaces, dialer, prober, 15000L));
        assertTrue(root.getBoolean("ok"));
        JSONObject result = root.getJSONObject("result");
        assertTrue("超宽网段被截断要标 truncated", result.getBoolean("truncated"));
    }
}
