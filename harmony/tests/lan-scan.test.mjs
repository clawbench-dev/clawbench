import { test } from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import {
  PROBE_PORTS, NON_HTTP_PORTS, MAX_ADDRESSES,
  ipToInt, intToIp, netmaskToPrefix, cidrOf, normalizeCidr, subnetAddresses,
  markDefault, resolveScanCidr, resolveAllScanCidrs, classifyPort, scanHosts, scanLan
} from '../entry/src/main/ets/models/LanScanPolicy.ts';

function corpusPorts() {
  const raw = readFileSync(new URL('../../internal/lanscan/testdata/ports_corpus.json', import.meta.url), 'utf8');
  return JSON.parse(raw);
}

test('PROBE_PORTS 与四端共享语料一模一样', () => {
  // Go / 桌面 / 安卓 / 鸿蒙各写一份清单（离线也要能扫），这份语料钉住一致。
  assert.deepEqual(PROBE_PORTS, corpusPorts());
});

test('已知非 HTTP 端口都登记了', () => {
  for (const port of [22, 3306, 5432, 6379, 27017]) {
    assert.ok(NON_HTTP_PORTS.includes(port), `NON_HTTP_PORTS 少了 ${port}`);
    assert.ok(PROBE_PORTS.includes(port), `PROBE_PORTS 少了 ${port}`);
  }
});

test('ip 与整数互转', () => {
  assert.equal(intToIp(ipToInt('192.168.1.10')), '192.168.1.10');
  assert.equal(ipToInt('not-an-ip'), -1);
  assert.equal(ipToInt('192.168.1.999'), -1);
});

test('点分掩码换前缀长度', () => {
  assert.equal(netmaskToPrefix('255.255.255.0'), 24);
  assert.equal(netmaskToPrefix('255.255.0.0'), 16);
  assert.equal(netmaskToPrefix('255.255.255.252'), 30);
  assert.equal(netmaskToPrefix('255.255.255.255'), 32);
  assert.equal(netmaskToPrefix('0.0.0.0'), 0);
  assert.equal(netmaskToPrefix('bogus'), 0);
});

test('地址 + 掩码拼出网段', () => {
  assert.equal(cidrOf('192.168.1.5', '255.255.255.0'), '192.168.1.0/24');
  assert.equal(cidrOf('10.1.2.3', '255.255.0.0'), '10.1.0.0/16');
  assert.equal(cidrOf('192.168.1.5', 'bogus'), '');
});

test('主机地址归一成网段', () => {
  assert.equal(normalizeCidr('192.168.1.5/24'), '192.168.1.0/24');
  assert.equal(normalizeCidr(' 192.168.1.0/24 '), '192.168.1.0/24');
  assert.equal(normalizeCidr('nope'), '');
  assert.equal(normalizeCidr('192.168.1.0/33'), '');
});

test('/24 去掉网络号与广播地址', () => {
  const hosts = subnetAddresses('192.168.1.0/24');
  assert.equal(hosts.length, 254);
  assert.equal(hosts[0], '192.168.1.1');
  assert.equal(hosts[hosts.length - 1], '192.168.1.254');
});

test('/31 与 /32 全部可用（RFC 3021）', () => {
  // 少这一条会算出 0 个地址：界面看起来是「什么都没扫到」。
  assert.deepEqual(subnetAddresses('192.168.1.0/31'), ['192.168.1.0', '192.168.1.1']);
  assert.deepEqual(subnetAddresses('192.168.1.7/32'), ['192.168.1.7']);
});

test('宽于 /24 的网段只取到上限+1 个', () => {
  assert.equal(subnetAddresses('10.0.0.0/16').length, MAX_ADDRESSES + 1);
});

const iface = (name, ip, cidr, def = false) => ({ name, ip, cidr, default: def });

test('自动选网卡：物理网卡的私有地址优先', () => {
  const list = [iface('docker0', '172.17.0.1', '172.17.0.0/16'), iface('eth0', '192.168.1.5', '192.168.1.0/24')];
  markDefault(list);
  assert.equal(list[0].default, false);
  assert.equal(list[1].default, true);
});

test('自动选网卡：只剩虚拟网卡但有私有地址时也选它', () => {
  const list = [iface('eth0', '203.0.113.5', '203.0.113.0/24'), iface('wg0', '10.8.0.2', '10.8.0.0/24')];
  markDefault(list);
  assert.equal(list[1].default, true);
});

test('网段校验：空串取默认那张，主机写法也认', () => {
  const list = [iface('eth0', '192.168.1.5', '192.168.1.0/24', true)];
  assert.equal(resolveScanCidr('', list), '192.168.1.0/24');
  assert.equal(resolveScanCidr('192.168.1.77/24', list), '192.168.1.0/24');
});

test('网段校验：不是本机网卡的网段被拒', () => {
  // 这条规则是「不能拿它当扫别人内网的工具」的落点。
  const list = [iface('eth0', '192.168.1.5', '192.168.1.0/24', true)];
  // The device reports these in neutral English (the server maps the known
  // texts to the locale table); the same wording as the desktop/Android clients.
  assert.throws(() => resolveScanCidr('8.8.8.0/24', list), /interface subnets/);
  assert.throws(() => resolveScanCidr('nope', list), /invalid subnet/);
  assert.throws(() => resolveScanCidr('', []), /no scannable network interface/);
});

test('端口分类：已知非 HTTP 一律 other', () => {
  assert.equal(classifyPort(6379, true), 'other');
  assert.equal(classifyPort(22, false), 'other');
  assert.equal(classifyPort(8080, true), 'https');
  assert.equal(classifyPort(8080, false), 'http');
});

test('scanHosts：只收连得上的端口，按地址与端口排序', async () => {
  const res = await scanHosts('192.168.1.0/24', ['192.168.1.10', '192.168.1.9'], [80, 8080], {
    dial: async (_host, port) => port === 8080,
    probe: async () => false
  });
  assert.equal(res.subnet, '192.168.1.0/24');
  assert.equal(res.truncated, false);
  assert.equal(res.scanned, 2);
  assert.deepEqual(res.devices.map((d) => d.ip), ['192.168.1.9', '192.168.1.10']);
  assert.deepEqual(res.devices[0].ports, [{ port: 8080, protocol: 'http' }]);
});

test('scanHosts：已知非 HTTP 端口不做 TLS 探测', async () => {
  let probed = 0;
  const res = await scanHosts('10.0.0.0/24', ['10.0.0.5'], [6379], {
    dial: async () => true,
    probe: async () => { probed++; return true; }
  });
  assert.equal(probed, 0);
  assert.deepEqual(res.devices[0].ports, [{ port: 6379, protocol: 'other' }]);
});

test('scanHosts：没扫到设备时 devices 是空数组', async () => {
  const res = await scanHosts('10.0.0.0/24', ['10.0.0.5'], [80], {
    dial: async () => false,
    probe: async () => false
  });
  assert.deepEqual(res.devices, []);
});

test('scanHosts：预算到点返回部分结果并标 truncated', async () => {
  let calls = 0;
  const res = await scanHosts('10.0.0.0/24', ['10.0.0.1', '10.0.0.2', '10.0.0.3', '10.0.0.4'], [80], {
    dial: async () => {
      calls++;
      await new Promise((resolve) => setTimeout(resolve, 40));
      return false;
    },
    probe: async () => false,
    budgetMs: 30,
    concurrency: 1
  });
  assert.equal(res.truncated, true);
  assert.ok(calls < 4, `到点后不该跑完所有目标（实际打了 ${calls} 次）`);
  assert.ok(res.scanned < 4);
});

test('scanLan：重叠扫描立即拒绝，完成后可再次启动', async () => {
  const list = [iface('eth0', '192.168.1.5', '192.168.1.0/24', true)];
  let unblock;
  const blocked = new Promise(resolve => { unblock = resolve; });
  const first = scanLan('192.168.1.0/24', list, {
    dial: async () => { await blocked; return false; },
    probe: async () => false
  });
  await assert.rejects(
    scanLan('192.168.1.0/24', list, { dial: async () => false, probe: async () => false }),
    /a LAN scan is already running/
  );
  unblock();
  assert.equal((await first).scanned, 254);
  assert.equal((await scanLan('192.168.1.0/24', list, {
    dial: async () => false,
    probe: async () => false
  })).scanned, 254);
});

test('scanLan：走一遍完整入口（空网段 → 默认网卡）', async () => {
  const list = [iface('eth0', '192.168.1.5', '192.168.1.0/24', true)];
  const res = await scanLan('', list, {
    dial: async () => false,
    probe: async () => false,
    concurrency: 16
  });
  assert.equal(res.subnet, '192.168.1.0/24');
  assert.deepEqual(res.subnets, ['192.168.1.0/24']);
  assert.equal(res.scanned, 254);
  assert.deepEqual(res.devices, []);
});

test('scanLan：空网段扫所有网卡并合并结果', async () => {
  const list = [
    iface('eth0', '192.168.1.5', '192.168.1.0/30', true),
    iface('wg0', '10.8.0.2', '10.8.0.0/30')
  ];
  const res = await scanLan('', list, {
    dial: async (host, port) => port === 80 && (host === '192.168.1.2' || host === '10.8.0.2'),
    probe: async () => false
  });
  assert.equal(res.subnet, '192.168.1.0/30');
  assert.deepEqual(res.subnets, ['192.168.1.0/30', '10.8.0.0/30']);
  assert.equal(res.scanned, 4);
  assert.deepEqual(res.devices.map((d) => d.ip), ['10.8.0.2', '192.168.1.2']);
});

test('resolveAllScanCidrs：默认网卡排第一并去重', () => {
  const list = [
    iface('docker0', '172.17.0.1', '172.17.0.0/16'),
    iface('eth0', '192.168.1.5', '192.168.1.0/24', true),
    iface('wg0', '10.8.0.2', '10.8.0.0/24')
  ];
  assert.deepEqual(resolveAllScanCidrs(list), ['192.168.1.0/24', '172.17.0.0/16', '10.8.0.0/24']);
  assert.throws(() => resolveAllScanCidrs([]), /no scannable network interface/);
});
