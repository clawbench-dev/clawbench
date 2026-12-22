import { test } from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';

/**
 * 鸿蒙端「把本机登记为设备」这一块的静态守卫。
 *
 * 真正的 WebSocket / TCP / 偏好读写要真机才跑得起来；这里钉住那些写错了
 * 不会报错、只会静默失效的规则：
 *   - 桥方法清单里有 devicePair / deviceStatus / deviceUnpair / deviceReconnect；
 *   - 凭据只存本机偏好，不通过桥回给页面；
 *   - 只认 probe 与 scan 两种命令，且没有任意命令执行；
 *   - 只连当前激活的服务端（切服务器不把旧服务端的设备通道挂过来）。
 */
const bootstrap = readFileSync(new URL(
  '../entry/src/main/resources/rawfile/harmony-bootstrap.js', import.meta.url
), 'utf8');
const service = readFileSync(new URL(
  '../entry/src/main/ets/services/DeviceChannelService.ets', import.meta.url
), 'utf8');
const index = readFileSync(new URL(
  '../entry/src/main/ets/pages/Index.ets', import.meta.url
), 'utf8');

test('bootstrap 暴露设备配对相关方法', () => {
  for (const method of ['devicePair', 'deviceStatus', 'deviceUnpair', 'deviceReconnect']) {
    assert.ok(bootstrap.includes(`'${method}'`), `bootstrap 缺少 ${method}`);
  }
});

test('设备通道只处理 probe 与 scan（外加 tcp_stream 流帧），不执行任意命令', () => {
  assert.ok(service.includes("cmd.type === 'scan'"));
  assert.ok(service.includes("cmd.type === 'probe'"));
  assert.ok(service.includes("'unsupported command'"));
  // The stream data plane: only `tcp_stream` (TCP dial to a registered service);
  // HarmonyOS does NOT declare `serial` (design §7), so a serial open is refused.
  assert.ok(service.includes("parsed.type.startsWith('stream_')"));
  assert.ok(service.includes("f.protocol === 'serial'"));
  assert.ok(service.includes("'unsupported'"));
  assert.ok(!/exec\(|spawn\(|child_process/.test(service));
});

test('凭据只写入本机偏好，不经过桥返回给页面', () => {
  assert.ok(service.includes("PREFS_NAME: string = 'clawbench_device'"));
  assert.ok(service.includes("await this.prefs.put('credential', credential)"));
  // devicePair 的返回值只有设备 ID（Index 那一侧）。
  assert.ok(index.includes('return JSON.stringify({ ok: true, deviceId });'));
  assert.ok(!index.includes('return JSON.stringify({ ok: true, deviceId, credential'));
});

test('只连接当前激活的服务端', () => {
  assert.ok(service.includes('startIfPaired(activeServer?: string)'));
  assert.ok(service.includes('identity.server.replace'));
  assert.ok(index.includes('await this.deviceChannel.startIfPaired(address);'));
});

test('Index 在销毁时停掉设备通道', () => {
  assert.ok(index.includes('this.deviceChannel.stop();'));
  assert.ok(index.includes('private deviceChannel: DeviceChannelService = new DeviceChannelService();'));
});

test('凭据被撤销（401）后停止重连，不再每 3 秒空转', () => {
  // The WS close/error carries no HTTP status; the channel probes the
  // heartbeat endpoint with the same Bearer and stops on 401 (same as the
  // desktop channel and Android's onFailure).
  assert.ok(service.includes('credentialStillValid'));
  assert.ok(service.includes('/api/connections/device/heartbeat'));
  assert.ok(service.includes('return response.responseCode !== 401;'));
  assert.ok(service.includes('this.probeAndReconnect(identity, generation);'));
  assert.ok(service.includes('if (!valid) {'));
  assert.ok(service.includes('this.stop();'));
});

test('删除当前激活服务器时停掉设备通道', () => {
  assert.ok(index.includes('this.deviceChannel.stop();'));
  assert.ok(index.includes('this.activeUrl === url'));
});

test('isConnected 用真实连接标志，不靠 socket 非空', () => {
  assert.ok(service.includes('private connected: boolean = false;'));
  assert.ok(service.includes('return this.connected && !this.stopped;'));
  assert.ok(service.includes('this.connected = true;'));
});
