package com.clawbench.app;

import org.json.JSONArray;
import org.json.JSONException;
import org.json.JSONObject;

import java.net.Inet4Address;
import java.net.InetAddress;
import java.net.InterfaceAddress;
import java.net.NetworkInterface;
import java.net.Socket;
import java.util.ArrayList;
import java.util.Collections;
import java.util.Enumeration;
import java.util.HashMap;
import java.util.List;
import java.util.Map;
import java.util.concurrent.ConcurrentHashMap;
import java.util.concurrent.ExecutorService;
import java.util.concurrent.Executors;
import java.util.concurrent.TimeUnit;
import java.util.concurrent.atomic.AtomicBoolean;
import java.util.concurrent.atomic.AtomicInteger;

import javax.net.ssl.SSLSocket;
import javax.net.ssl.SSLSocketFactory;

/**
 * 局域网设备扫描（安卓端）。
 *
 * 只做 TCP 连接探测：从本机网卡算出网段，对每个地址并发试一批常见端口，
 * 连上即认为那台设备开着这个服务。不 ping、不 mDNS（要权限或覆盖面太差）。
 *
 * 端口清单与 Go 服务端、桌面 Electron、鸿蒙各写一份，由仓库里的
 * internal/lanscan/testdata/ports_corpus.json 钉住一致性——单测读那份文件。
 *
 * 探测本身放在后台线程（{@link #scanJson}），JS 桥那侧是异步回调：
 * 扫一次最多 15 秒，阻塞 JavaBridge 线程会连累所有 JS 桥调用（与
 * testPortReachable 那条注释同一个坑）。
 */
public final class LanScan {

    private LanScan() {}

    private static final AtomicBoolean SCAN_ACTIVE = new AtomicBoolean(false);

    /** 在创建异步线程前调用；静态状态跨 Activity 重建保留。 */
    static boolean tryBeginScan() {
        return SCAN_ACTIVE.compareAndSet(false, true);
    }

    static void finishScan() {
        SCAN_ACTIVE.set(false);
    }

    /**
     * 扫描进行中时返回的那条 payload。老调用点只调这个无参版本；带本地化文案的
     * 版本由 MainActivity 的桥接层传入（见 {@link #busyScanJson(String)}）。
     */
    static String busyScanJson() {
        return busyScanJson(null);
    }

    /** 扫描进行中时返回的那条 payload；error 文案为空时回落为英文提示。 */
    static String busyScanJson(String message) {
        JSONObject root = new JSONObject();
        try {
            root.put("ok", false);
            root.put("error", message == null || message.isEmpty() ? "a LAN scan is already running, try again later" : message);
        } catch (JSONException ignored) {
            return "{\"ok\":false,\"error\":\"a LAN scan is already running, try again later\"}";
        }
        return root.toString();
    }

    /** 要试的端口。改这里要四端一起改并更新语料文件。 */
    static final int[] PROBE_PORTS = {
            22, 80, 443,
            3000, 3001,
            3306, 3389,
            5000, 5001, 5173, 5432, 6379,
            7000, 8000, 8001,
            8080, 8081, 8443, 8888,
            9000, 9090,
            27017,
    };

    /**
     * 已知不跑 HTTP 的端口：直接标 other，不做 TLS 握手。
     * 这类服务往往「接了连接就不说话」（SSH / MySQL），握手会顶满超时。
     */
    static final int[] NON_HTTP_PORTS = {21, 22, 25, 465, 587, 2222, 3306, 5432, 6379, 27017};

    static final int DIAL_TIMEOUT_MS = 300;
    static final int HANDSHAKE_TIMEOUT_MS = 500;
    static final int CONCURRENCY = 256;
    static final long TOTAL_BUDGET_MS = 15000L;
    static final int MAX_ADDRESSES = 254;

    /** 虚拟网卡的名字前缀：自动选网卡时排在物理网卡之后（仍出现在下拉里）。 */
    private static final String[] VIRTUAL_IFACE_PREFIXES = {
            "docker", "veth", "br-", "virbr", "vmnet", "vboxnet", "tun", "tap",
            "utun", "wg", "tailscale", "zt", "lo",
    };

    /** 一张可扫描的网卡。 */
    static final class Iface {
        final String name;
        final String ip;
        final String cidr;
        boolean def;

        Iface(String name, String ip, String cidr) {
            this.name = name;
            this.ip = ip;
            this.cidr = cidr;
        }
    }

    /** 一次 TCP 拨号。测试注入假实现，不打真网络。 */
    interface Dialer {
        boolean dial(String host, int port, int timeoutMs);
    }

    /** 一次 TLS 握手判定。 */
    interface TlsProber {
        boolean probe(String host, int port, int timeoutMs);
    }

    // ── 地址计算（纯函数，单测直接调） ──────────────────────────────

    static long ipToLong(String ip) {
        if (ip == null) return -1;
        String[] parts = ip.trim().split("\\.");
        if (parts.length != 4) return -1;
        long v = 0;
        for (String p : parts) {
            int n;
            try {
                n = Integer.parseInt(p);
            } catch (NumberFormatException e) {
                return -1;
            }
            if (n < 0 || n > 255) return -1;
            v = (v << 8) | n;
        }
        return v;
    }

    static String longToIp(long v) {
        return ((v >>> 24) & 0xff) + "." + ((v >>> 16) & 0xff) + "." + ((v >>> 8) & 0xff) + "." + (v & 0xff);
    }

    /** 点分掩码（255.255.255.0）换前缀长度；非连续掩码返回 0。 */
    static int netmaskToPrefix(String mask) {
        long v = ipToLong(mask);
        if (v < 0) return 0;
        int prefix = 0;
        for (int bit = 31; bit >= 0; bit--) {
            if (((v >>> bit) & 1L) == 1L) prefix++;
            else break;
        }
        long rest = prefix == 0 ? v : (v & ((1L << (32 - prefix)) - 1));
        return rest == 0 ? prefix : 0;
    }

    static long maskForPrefix(int prefix) {
        if (prefix <= 0) return 0;
        if (prefix >= 32) return 0xffffffffL;
        return (~((1L << (32 - prefix)) - 1)) & 0xffffffffL;
    }

    /** 地址 + 掩码拼出网段写法（192.168.1.0/24）；非法返回空串。 */
    static String cidrOf(String ip, String netmask) {
        int prefix = netmaskToPrefix(netmask);
        if (prefix <= 0 || prefix > 32) return "";
        long ipInt = ipToLong(ip);
        if (ipInt < 0) return "";
        return longToIp(ipInt & maskForPrefix(prefix)) + "/" + prefix;
    }

    /** 主机地址归一成网段写法（192.168.1.5/24 → 192.168.1.0/24）；非法返回空串。 */
    static String normalizeCidr(String cidr) {
        if (cidr == null) return "";
        String trimmed = cidr.trim();
        int slash = trimmed.indexOf('/');
        if (slash <= 0) return "";
        long ipInt = ipToLong(trimmed.substring(0, slash));
        if (ipInt < 0) return "";
        int prefix;
        try {
            prefix = Integer.parseInt(trimmed.substring(slash + 1));
        } catch (NumberFormatException e) {
            return "";
        }
        if (prefix <= 0 || prefix > 32) return "";
        return longToIp(ipInt & maskForPrefix(prefix)) + "/" + prefix;
    }

    /**
     * 网段里要打的地址：去掉网络号与广播地址。
     *
     * /31 与 /32 没有这两个特殊地址，全部可用（RFC 3021）——少这一条会算出
     * 0 个地址，界面看起来就是「什么都没扫到」。
     *
     * 宽于 /24 的网段只取前 MAX_ADDRESSES+1 个，让调用方知道被裁了。
     */
    static List<String> subnetAddresses(String cidr) {
        String normalized = normalizeCidr(cidr);
        if (normalized.isEmpty()) return Collections.emptyList();
        int slash = normalized.indexOf('/');
        long base = ipToLong(normalized.substring(0, slash));
        int prefix = Integer.parseInt(normalized.substring(slash + 1));
        long total = 1L << (32 - prefix);
        long start = prefix >= 31 ? 0 : 1;
        long end = prefix >= 31 ? total : total - 1;
        List<String> out = new ArrayList<>();
        for (long i = start; i < end && out.size() <= MAX_ADDRESSES; i++) {
            out.add(longToIp((base + i) & 0xffffffffL));
        }
        return out;
    }

    private static boolean looksVirtual(String name) {
        String lower = name == null ? "" : name.toLowerCase();
        for (String p : VIRTUAL_IFACE_PREFIXES) {
            if (lower.startsWith(p)) return true;
        }
        return false;
    }

    private static boolean isPrivate(String ip) {
        long n = ipToLong(ip);
        if (n < 0) return false;
        long a = (n >>> 24) & 0xff;
        long b = (n >>> 16) & 0xff;
        if (a == 10) return true;
        if (a == 172 && b >= 16 && b <= 31) return true;
        return a == 192 && b == 168;
    }

    /** 在一组网卡里挑出自动选中的那张并打标（就地改）。 */
    static void markDefault(List<Iface> list) {
        if (list == null || list.isEmpty()) return;
        int best = -1;
        int bestRank = 100;
        for (int i = 0; i < list.size(); i++) {
            Iface it = list.get(i);
            int rank = isPrivate(it.ip) ? (looksVirtual(it.name) ? 1 : 0) : 2;
            if (rank < bestRank) {
                best = i;
                bestRank = rank;
            }
        }
        if (best >= 0) list.get(best).def = true;
    }

    /**
     * 校验要扫的网段是不是本机某张网卡的网段（空串 = 自动选中的那张）。
     *
     * 只允许本机网卡所在网段：这个东西很容易被当成「扫别人内网」的工具。
     */
    static String resolveScanCidr(String cidr, List<Iface> ifaces) throws IllegalArgumentException {
        if (cidr == null || cidr.trim().isEmpty()) {
            for (Iface it : ifaces) {
                if (it.def) return it.cidr;
            }
            throw new IllegalArgumentException("no scannable network interface on this device");
        }
        String want = normalizeCidr(cidr);
        if (want.isEmpty()) {
            throw new IllegalArgumentException("invalid subnet (expected something like 192.168.1.0/24): " + cidr);
        }
        for (Iface it : ifaces) {
            if (it.cidr.equals(want)) return want;
        }
        throw new IllegalArgumentException("subnet " + cidr + " is not one of this device's interface subnets");
    }

    /**
     * 本机所有可扫描网卡的网段（自动选中的那张排第一），去重；没有网卡时抛错。
     */
    static List<String> resolveAllScanCidrs(List<Iface> ifaces) {
        String def = null;
        for (Iface it : ifaces) {
            if (it.def) {
                def = it.cidr;
                break;
            }
        }
        if (def == null) throw new IllegalArgumentException("no scannable network interface on this device");
        List<String> out = new ArrayList<>();
        out.add(def);
        for (Iface it : ifaces) {
            if (!out.contains(it.cidr)) out.add(it.cidr);
        }
        return out;
    }

    /** 评估一个端口的协议分类：已知非 HTTP → other，否则看 TLS 握手。 */
    static String classifyPort(int port, boolean tlsOk) {
        for (int p : NON_HTTP_PORTS) {
            if (p == port) return "other";
        }
        return tlsOk ? "https" : "http";
    }

    // ── 网卡枚举 ───────────────────────────────────────────────────

    /** 本机可扫描的网卡（IPv4、非回环、非链路本地）。 */
    static List<Iface> listInterfaces() {
        List<Iface> out = new ArrayList<>();
        try {
            Enumeration<NetworkInterface> ifaces = NetworkInterface.getNetworkInterfaces();
            if (ifaces == null) return out;
            while (ifaces.hasMoreElements()) {
                NetworkInterface nif = ifaces.nextElement();
                if (!nif.isUp() || nif.isLoopback()) continue;
                for (InterfaceAddress ia : nif.getInterfaceAddresses()) {
                    InetAddress addr = ia.getAddress();
                    if (!(addr instanceof Inet4Address)) continue;
                    if (addr.isLoopbackAddress() || addr.isLinkLocalAddress()) continue;
                    String ip = addr.getHostAddress();
                    String cidr = longToIp(ipToLong(ip) & maskForPrefix(ia.getNetworkPrefixLength()))
                            + "/" + ia.getNetworkPrefixLength();
                    out.add(new Iface(nif.getName(), ip, cidr));
                }
            }
        } catch (Exception e) {
            AppLog.w("LanScan", "listInterfaces failed: " + e);
        }
        markDefault(out);
        return out;
    }

    /** 网卡列表的 JSON 数组（JS 桥直接返回给前端）。 */
    static String listInterfacesJson() {
        JSONArray arr = new JSONArray();
        for (Iface it : listInterfaces()) {
            JSONObject o = new JSONObject();
            try {
                o.put("name", it.name);
                o.put("ip", it.ip);
                o.put("cidr", it.cidr);
                o.put("default", it.def);
            } catch (JSONException e) {
                // 这几个字段都是基本类型，不可能抛——真抛了就跳过这一项。
                continue;
            }
            arr.put(o);
        }
        return arr.toString();
    }

    // ── 探测 ───────────────────────────────────────────────────────

    private static final Dialer TCP_DIAL = new Dialer() {
        @Override
        public boolean dial(String host, int port, int timeoutMs) {
            try (Socket s = new Socket()) {
                s.connect(new java.net.InetSocketAddress(host, port), timeoutMs);
                return true;
            } catch (Exception e) {
                return false;
            }
        }
    };

    private static final TlsProber TLS_PROBE = new TlsProber() {
        @Override
        public boolean probe(String host, int port, int timeoutMs) {
            try (Socket plain = new Socket()) {
                plain.connect(new java.net.InetSocketAddress(host, port), timeoutMs);
                plain.setSoTimeout(timeoutMs);
                SSLSocket tls = (SSLSocket) ((SSLSocketFactory) SSLSocketFactory.getDefault())
                        .createSocket(plain, host, port, true);
                tls.setSoTimeout(timeoutMs);
                tls.startHandshake();
                tls.close();
                return true;
            } catch (Exception e) {
                return false;
            }
        }
    };

    /** 一次探测任务：哪个地址的哪个端口。 */
    private static final class Job {
        final String host;
        final int port;

        Job(String host, int port) {
            this.host = host;
            this.port = port;
        }
    }

    /**
     * 真正的探测循环。hosts / ports 显式传入，单测只打 127.0.0.1 上的假实现。
     *
     * 返回的 JSON：{subnet, scanned, truncated, elapsed_ms, devices:[{ip,ports:[{port,protocol}]}]}。
     */
    static JSONObject scanHosts(
            final String subnet,
            List<String> hosts,
            int[] ports,
            final Dialer dialer,
            final TlsProber prober,
            final long budgetMs,
            final int concurrency) throws JSONException {
        final long started = System.currentTimeMillis();
        final long deadline = started + budgetMs;

        final List<Job> jobs = new ArrayList<>();
        for (String host : hosts) {
            for (int port : ports) jobs.add(new Job(host, port));
        }

        final Map<String, List<JSONObject>> found = new ConcurrentHashMap<>();
        final Map<String, AtomicInteger> pending = new HashMap<>();
        for (String host : hosts) pending.put(host, new AtomicInteger(ports.length));

        final AtomicInteger scanned = new AtomicInteger();
        final AtomicBoolean truncated = new AtomicBoolean(false);
        final AtomicInteger next = new AtomicInteger();

        int workers = Math.max(1, Math.min(concurrency, Math.max(1, jobs.size())));
        ExecutorService pool = Executors.newFixedThreadPool(workers);
        try {
            Runnable task = new Runnable() {
                @Override
                public void run() {
                    for (;;) {
                        if (System.currentTimeMillis() > deadline) {
                            truncated.set(true);
                            return;
                        }
                        int i = next.getAndIncrement();
                        if (i >= jobs.size()) return;
                        Job job = jobs.get(i);
                        boolean ok = dialer.dial(job.host, job.port, DIAL_TIMEOUT_MS);
                        if (ok) {
                            boolean needsProbe = true;
                            for (int p : NON_HTTP_PORTS) {
                                if (p == job.port) {
                                    needsProbe = false;
                                    break;
                                }
                            }
                            boolean tlsOk = needsProbe && prober.probe(job.host, job.port, HANDSHAKE_TIMEOUT_MS);
                            JSONObject item = new JSONObject();
                            try {
                                item.put("port", job.port);
                                item.put("protocol", classifyPort(job.port, tlsOk));
                            } catch (JSONException e) {
                                continue;
                            }
                            // computeIfAbsent, not get-then-put: several workers dial
                            // the same host concurrently, and two of them both seeing
                            // null then putting their own list silently dropped one
                            // worker's port (a flaky "missing port" in scan results).
                            List<JSONObject> list = found.computeIfAbsent(job.host,
                                    k -> Collections.synchronizedList(new ArrayList<JSONObject>()));
                            list.add(item);
                        }
                        AtomicInteger left = pending.get(job.host);
                        if (left != null && left.decrementAndGet() == 0) scanned.incrementAndGet();
                    }
                }
            };
            for (int i = 0; i < workers; i++) pool.submit(task);
            pool.shutdown();
            // 预算 + 余量：worker 自己也会在预算到点后退出，这里只是兜底防挂死。
            if (!pool.awaitTermination(budgetMs + 5000L, TimeUnit.MILLISECONDS)) {
                truncated.set(true);
                pool.shutdownNow();
                awaitWorkers(pool);
            }
        } catch (InterruptedException e) {
            pool.shutdownNow();
            awaitWorkers(pool);
            Thread.currentThread().interrupt();
            truncated.set(true);
        }

        JSONArray devices = new JSONArray();
        List<String> ips = new ArrayList<>(found.keySet());
        Collections.sort(ips, (a, b) -> Long.compare(ipToLong(a), ipToLong(b)));
        for (String ip : ips) {
            List<JSONObject> list = found.get(ip);
            if (list == null || list.isEmpty()) continue;
            Collections.sort(list, (a, b) -> Integer.compare(a.optInt("port"), b.optInt("port")));
            JSONObject dev = new JSONObject();
            dev.put("ip", ip);
            dev.put("ports", new JSONArray(list));
            devices.put(dev);
        }

        JSONObject out = new JSONObject();
        out.put("subnet", subnet);
        out.put("scanned", scanned.get());
        out.put("truncated", truncated.get());
        out.put("elapsed_ms", System.currentTimeMillis() - started);
        out.put("devices", devices);
        return out;
    }

    private static void awaitWorkers(ExecutorService pool) {
        boolean interrupted = false;
        while (!pool.isTerminated()) {
            try {
                pool.awaitTermination(1, TimeUnit.SECONDS);
            } catch (InterruptedException e) {
                interrupted = true;
            }
        }
        if (interrupted) Thread.currentThread().interrupt();
    }

    /**
     * 扫本机局域网：空串 = 依次扫本机所有网卡所在的网段（结果合并），
     * 否则只扫该网段（必须是本机某张网卡的网段）。
     * 返回 {"ok":true,"result":{...}} 或 {"ok":false,"error":"..."}。
     */
    static String scanJson(String cidr) {
        return scanJsonWith(cidr, listInterfaces(), TCP_DIAL, TLS_PROBE, TOTAL_BUDGET_MS);
    }

    /**
     * scanJson 的可注入版本：网卡列表、拨号、TLS 判定与总预算都由调用方给。
     * 单测传假实现就能把合并、去重、预算耗尽这些分支跑完，不碰真网络。
     */
    static String scanJsonWith(
            String cidr,
            List<Iface> ifaces,
            Dialer dialer,
            TlsProber prober,
            long totalBudgetMs) {
        try {
            List<String> subnets = new ArrayList<>();
            if (cidr == null || cidr.trim().isEmpty()) {
                subnets.addAll(resolveAllScanCidrs(ifaces));
            } else {
                subnets.add(resolveScanCidr(cidr, ifaces));
            }
            long started = System.currentTimeMillis();
            long deadline = started + totalBudgetMs;
            JSONArray devices = new JSONArray();
            List<String> ips = new ArrayList<>();
            Map<String, List<JSONObject>> found = new HashMap<>();
            int scanned = 0;
            boolean truncated = false;
            JSONArray subnetsJson = new JSONArray();
            for (String subnet : subnets) {
                List<String> all = subnetAddresses(subnet);
                boolean truncatedBySize = all.size() > MAX_ADDRESSES;
                List<String> hosts = truncatedBySize ? new ArrayList<>(all.subList(0, MAX_ADDRESSES)) : all;
                long budget = deadline - System.currentTimeMillis();
                if (budget <= 0) {
                    truncated = true;
                    break;
                }
                JSONObject res = scanHosts(subnet, hosts, PROBE_PORTS, dialer, prober, budget, CONCURRENCY);
                scanned += res.optInt("scanned");
                truncated = truncated || res.optBoolean("truncated") || truncatedBySize;
                subnetsJson.put(subnet);
                JSONArray devs = res.optJSONArray("devices");
                if (devs == null) continue;
                for (int i = 0; i < devs.length(); i++) {
                    JSONObject d = devs.getJSONObject(i);
                    String ip = d.getString("ip");
                    JSONArray ports = d.getJSONArray("ports");
                    List<JSONObject> list = found.get(ip);
                    if (list == null) {
                        list = new ArrayList<>();
                        found.put(ip, list);
                        ips.add(ip);
                    }
                    for (int j = 0; j < ports.length(); j++) {
                        JSONObject p = ports.getJSONObject(j);
                        int port = p.getInt("port");
                        boolean dup = false;
                        for (JSONObject existing : list) {
                            if (existing.getInt("port") == port) {
                                dup = true;
                                break;
                            }
                        }
                        if (!dup) list.add(p);
                    }
                }
            }
            Collections.sort(ips, (a, b) -> Long.compare(ipToLong(a), ipToLong(b)));
            for (String ip : ips) {
                List<JSONObject> list = found.get(ip);
                if (list == null || list.isEmpty()) continue;
                Collections.sort(list, (a, b) -> Integer.compare(a.optInt("port"), b.optInt("port")));
                JSONObject dev = new JSONObject();
                dev.put("ip", ip);
                dev.put("ports", new JSONArray(list));
                devices.put(dev);
            }
            JSONObject result = new JSONObject();
            result.put("subnet", subnets.isEmpty() ? "" : subnets.get(0));
            result.put("subnets", subnetsJson);
            result.put("scanned", scanned);
            result.put("truncated", truncated);
            result.put("elapsed_ms", System.currentTimeMillis() - started);
            result.put("devices", devices);
            JSONObject root = new JSONObject();
            root.put("ok", true);
            root.put("result", result);
            return root.toString();
        } catch (Exception e) {
            JSONObject root = new JSONObject();
            try {
                root.put("ok", false);
                root.put("error", String.valueOf(e.getMessage()));
            } catch (JSONException ignored) {
                return "{\"ok\":false,\"error\":\"scan failed\"}";
            }
            return root.toString();
        }
    }
}
