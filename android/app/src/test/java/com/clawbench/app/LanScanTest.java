package com.clawbench.app;

import org.json.JSONArray;
import org.json.JSONObject;
import org.junit.Test;

import java.io.File;
import java.io.FileInputStream;
import java.nio.charset.StandardCharsets;
import java.util.ArrayList;
import java.util.Arrays;
import java.util.List;
import java.util.concurrent.CountDownLatch;
import java.util.concurrent.TimeUnit;
import java.util.concurrent.atomic.AtomicInteger;

import static org.junit.Assert.assertEquals;
import static org.junit.Assert.assertFalse;
import static org.junit.Assert.assertTrue;
import static org.junit.Assert.fail;

/**
 * 安卓端局域网扫描的纯逻辑测试。
 *
 * 探测本身（真 TCP 拨号）不在这里跑：scanHosts 的拨号与 TLS 判定都是注入的。
 *
 * 端口清单与仓库里的共享语料对过——Go / 桌面 / 安卓 / 鸿蒙各写一份（离线也要能扫），
 * 谁单独加了端口，谁的测试就红。
 */
public class LanScanTest {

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
        throw new IllegalStateException("找不到 " + rel + "（cwd=" + new File("").getAbsolutePath() + "）");
    }

    // ── 共享语料 ────────────────────────────────────────────────────

    @Test
    public void probePortsMatchSharedCorpus() throws Exception {
        JSONArray arr = new JSONArray(read("internal/lanscan/testdata/ports_corpus.json"));
        List<Integer> want = new ArrayList<>();
        for (int i = 0; i < arr.length(); i++) want.add(arr.getInt(i));

        List<Integer> got = new ArrayList<>();
        for (int p : LanScan.PROBE_PORTS) got.add(p);

        assertEquals("PROBE_PORTS 与 testdata/ports_corpus.json 不一致：四端要一起改", want, got);
    }

    @Test
    public void knownNonHttpPortsCovered() {
        for (int p : new int[]{22, 3306, 5432, 6379, 27017}) {
            assertTrue("非 HTTP 表里少了 " + p, contains(LanScan.NON_HTTP_PORTS, p));
            assertTrue("探测清单里少了 " + p, contains(LanScan.PROBE_PORTS, p));
        }
    }

    private static boolean contains(int[] arr, int v) {
        for (int x : arr) if (x == v) return true;
        return false;
    }

    // ── 地址计算 ────────────────────────────────────────────────────

    @Test
    public void ipLongRoundTrip() {
        assertEquals("192.168.1.10", LanScan.longToIp(LanScan.ipToLong("192.168.1.10")));
        assertEquals(-1L, LanScan.ipToLong("not-an-ip"));
        assertEquals(-1L, LanScan.ipToLong("192.168.1.999"));
    }

    @Test
    public void netmaskToPrefix() {
        assertEquals(24, LanScan.netmaskToPrefix("255.255.255.0"));
        assertEquals(16, LanScan.netmaskToPrefix("255.255.0.0"));
        assertEquals(30, LanScan.netmaskToPrefix("255.255.255.252"));
        assertEquals(32, LanScan.netmaskToPrefix("255.255.255.255"));
        assertEquals(0, LanScan.netmaskToPrefix("0.0.0.0"));
        assertEquals(0, LanScan.netmaskToPrefix("bogus"));
    }

    @Test
    public void cidrOfBuildsSubnet() {
        assertEquals("192.168.1.0/24", LanScan.cidrOf("192.168.1.5", "255.255.255.0"));
        assertEquals("10.1.0.0/16", LanScan.cidrOf("10.1.2.3", "255.255.0.0"));
        assertEquals("", LanScan.cidrOf("192.168.1.5", "bogus"));
    }

    @Test
    public void normalizeCidr() {
        assertEquals("192.168.1.0/24", LanScan.normalizeCidr("192.168.1.5/24"));
        assertEquals("192.168.1.0/24", LanScan.normalizeCidr(" 192.168.1.0/24 "));
        assertEquals("", LanScan.normalizeCidr("nope"));
        assertEquals("", LanScan.normalizeCidr("192.168.1.0/33"));
    }

    @Test
    public void subnetAddressesOfSlash24() {
        List<String> hosts = LanScan.subnetAddresses("192.168.1.0/24");
        assertEquals(254, hosts.size());
        assertEquals("192.168.1.1", hosts.get(0));
        assertEquals("192.168.1.254", hosts.get(hosts.size() - 1));
    }

    /**
     * /31 与 /32 没有「网络号与广播地址」，全部可用（RFC 3021）。
     * 少这一条会算出 0 个地址，界面看起来是「什么都没扫到」。
     */
    @Test
    public void subnetAddressesShortMasks() {
        assertEquals(Arrays.asList("192.168.1.0", "192.168.1.1"), LanScan.subnetAddresses("192.168.1.0/31"));
        assertEquals(Arrays.asList("192.168.1.7"), LanScan.subnetAddresses("192.168.1.7/32"));
    }

    @Test
    public void subnetAddressesWideMaskIsCapped() {
        assertEquals(LanScan.MAX_ADDRESSES + 1, LanScan.subnetAddresses("10.0.0.0/16").size());
    }

    // ── 网卡选择与校验 ──────────────────────────────────────────────

    private static List<LanScan.Iface> ifaces(LanScan.Iface... list) {
        return new ArrayList<>(Arrays.asList(list));
    }

    @Test
    public void markDefaultPrefersPhysicalPrivate() {
        List<LanScan.Iface> list = ifaces(
                new LanScan.Iface("docker0", "172.17.0.1", "172.17.0.0/16"),
                new LanScan.Iface("eth0", "192.168.1.5", "192.168.1.0/24"));
        LanScan.markDefault(list);
        assertFalse(list.get(0).def);
        assertTrue("虚拟网卡排在物理网卡之后", list.get(1).def);
    }

    @Test
    public void markDefaultFallsBackToPrivateVirtual() {
        List<LanScan.Iface> list = ifaces(
                new LanScan.Iface("eth0", "203.0.113.5", "203.0.113.0/24"),
                new LanScan.Iface("wg0", "10.8.0.2", "10.8.0.0/24"));
        LanScan.markDefault(list);
        assertTrue("有私有地址的（哪怕虚拟）优先于公网地址", list.get(1).def);
    }

    @Test
    public void resolveScanCidrAcceptsOwnSubnet() {
        List<LanScan.Iface> list = ifaces(new LanScan.Iface("eth0", "192.168.1.5", "192.168.1.0/24"));
        list.get(0).def = true;
        assertEquals("192.168.1.0/24", LanScan.resolveScanCidr("", list));
        assertEquals("192.168.1.0/24", LanScan.resolveScanCidr("192.168.1.77/24", list));
    }


    @Test
    public void resolveAllScanCidrsDefaultFirstDeduplicated() {
        List<LanScan.Iface> list = ifaces(
                new LanScan.Iface("docker0", "172.17.0.1", "172.17.0.0/16"),
                new LanScan.Iface("eth0", "192.168.1.5", "192.168.1.0/24"),
                new LanScan.Iface("eth0:0", "192.168.1.6", "192.168.1.0/24"),
                new LanScan.Iface("wg0", "10.8.0.2", "10.8.0.0/24"));
        list.get(1).def = true;
        assertEquals(
                Arrays.asList("192.168.1.0/24", "172.17.0.0/16", "10.8.0.0/24"),
                LanScan.resolveAllScanCidrs(list));
        try {
            LanScan.resolveAllScanCidrs(new ArrayList<LanScan.Iface>());
            fail("没有网卡时要报清楚");
        } catch (IllegalArgumentException expected) {
            assertTrue(expected.getMessage().contains("no scannable network interface"));
        }
    }

    @Test
    public void resolveScanCidrRejectsForeignSubnet() {
        List<LanScan.Iface> list = ifaces(new LanScan.Iface("eth0", "192.168.1.5", "192.168.1.0/24"));
        list.get(0).def = true;
        try {
            LanScan.resolveScanCidr("8.8.8.0/24", list);
            fail("不是本机网卡的网段必须被拒");
        } catch (IllegalArgumentException expected) {
            assertTrue(expected.getMessage().contains("8.8.8.0/24"));
        }
    }

    @Test
    public void resolveScanCidrWithoutInterfaces() {
        try {
            LanScan.resolveScanCidr("", new ArrayList<>());
            fail("没有网卡时要报清楚");
        } catch (IllegalArgumentException expected) {
            assertTrue(expected.getMessage().contains("no scannable network interface"));
        }
    }

    // ── 端口分类与探测 ──────────────────────────────────────────────

    @Test
    public void classifyPort() {
        assertEquals("other", LanScan.classifyPort(6379, true));
        assertEquals("other", LanScan.classifyPort(22, false));
        assertEquals("https", LanScan.classifyPort(8080, true));
        assertEquals("http", LanScan.classifyPort(8080, false));
    }

    @Test
    public void scanHostsCollectsOpenPortsSorted() throws Exception {
        LanScan.Dialer dialer = (host, port, timeout) -> port == 8080;
        LanScan.TlsProber prober = (host, port, timeout) -> false;

        JSONObject res = LanScan.scanHosts(
                "192.168.1.0/24",
                Arrays.asList("192.168.1.10", "192.168.1.9"),
                new int[]{80, 8080},
                dialer, prober, 5000L, 4);

        assertEquals("192.168.1.0/24", res.getString("subnet"));
        assertFalse(res.getBoolean("truncated"));
        assertEquals(2, res.getInt("scanned"));
        JSONArray devices = res.getJSONArray("devices");
        assertEquals(2, devices.length());
        assertEquals("192.168.1.9", devices.getJSONObject(0).getString("ip"));
        assertEquals("192.168.1.10", devices.getJSONObject(1).getString("ip"));
        JSONObject p = devices.getJSONObject(0).getJSONArray("ports").getJSONObject(0);
        assertEquals(8080, p.getInt("port"));
        assertEquals("http", p.getString("protocol"));
    }

    @Test
    public void scanHostsSkipsTlsProbeForKnownNonHttpPort() throws Exception {
        final int[] probed = {0};
        LanScan.Dialer dialer = (host, port, timeout) -> true;
        LanScan.TlsProber prober = (host, port, timeout) -> {
            probed[0]++;
            return true;
        };

        JSONObject res = LanScan.scanHosts(
                "10.0.0.0/24", Arrays.asList("10.0.0.5"), new int[]{6379}, dialer, prober, 5000L, 2);

        assertEquals("已知非 HTTP 端口不该做 TLS 探测", 0, probed[0]);
        JSONObject p = res.getJSONArray("devices").getJSONObject(0).getJSONArray("ports").getJSONObject(0);
        assertEquals("other", p.getString("protocol"));
    }

    @Test
    public void scanHostsNoDevicesIsEmptyArray() throws Exception {
        LanScan.Dialer dialer = (host, port, timeout) -> false;
        LanScan.TlsProber prober = (host, port, timeout) -> false;
        JSONObject res = LanScan.scanHosts(
                "10.0.0.0/24", Arrays.asList("10.0.0.5"), new int[]{80}, dialer, prober, 5000L, 2);
        assertEquals(0, res.getJSONArray("devices").length());
    }

    @Test
    public void scanHostsHonorsBudget() throws Exception {
        final int[] calls = {0};
        LanScan.Dialer dialer = (host, port, timeout) -> {
            calls[0]++;
            try {
                Thread.sleep(40);
            } catch (InterruptedException ignored) {
                Thread.currentThread().interrupt();
            }
            return false;
        };
        LanScan.TlsProber prober = (host, port, timeout) -> false;

        JSONObject res = LanScan.scanHosts(
                "10.0.0.0/24",
                Arrays.asList("10.0.0.1", "10.0.0.2", "10.0.0.3", "10.0.0.4"),
                new int[]{80}, dialer, prober, 30L, 1);

        assertTrue("预算到点要标 truncated", res.getBoolean("truncated"));
        assertTrue("到点后不能继续跑完所有目标", calls[0] < 4);
        assertTrue(res.getInt("scanned") < 4);
    }

    @Test
    public void overlappingScanIsRejectedUntilCurrentTaskFinishes() throws Exception {
        assertTrue(LanScan.tryBeginScan());
        CountDownLatch started = new CountDownLatch(1);
        CountDownLatch finish = new CountDownLatch(1);
        AtomicInteger tasksStarted = new AtomicInteger();
        Thread worker = new Thread(() -> {
            tasksStarted.incrementAndGet();
            started.countDown();
            try {
                finish.await();
            } catch (InterruptedException e) {
                Thread.currentThread().interrupt();
            } finally {
                LanScan.finishScan();
            }
        });
        try {
            worker.start();
            assertTrue(started.await(5, TimeUnit.SECONDS));
            assertFalse("并发请求必须被立即拒绝", LanScan.tryBeginScan());
            assertEquals("重叠请求不能启动第二个任务", 1, tasksStarted.get());
        } finally {
            finish.countDown();
            worker.join(5000);
        }
        assertFalse("工作线程结束后应释放扫描门", worker.isAlive());
        assertTrue(LanScan.tryBeginScan());
        LanScan.finishScan();
    }

    @Test
    public void scanGateIsReleasedAfterSuccessAndFailure() {
        for (boolean fail : new boolean[]{false, true}) {
            assertTrue(LanScan.tryBeginScan());
            try {
                if (fail) throw new IllegalStateException("test failure");
            } catch (IllegalStateException expected) {
                assertTrue(fail);
            } finally {
                LanScan.finishScan();
            }
            assertTrue("成功和失败路径都必须释放扫描门", LanScan.tryBeginScan());
            LanScan.finishScan();
        }
    }

    @Test
    public void scanJsonRejectsForeignSubnet() {
        // 不调真网卡：直接把一个不可能的网段交给入口，断言它给出 ok:false 而不是抛出去。
        String out = LanScan.scanJson("8.8.8.0/24");
        assertTrue(out.startsWith("{\"ok\":false"));
    }
}
