import { test } from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync, readdirSync } from 'node:fs';
import { stripTypeScriptTypes } from 'node:module';
import { runInNewContext } from 'node:vm';
import ts from 'typescript';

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

test('设备通道只处理 probe、scan 与 list_interfaces（外加 tcp_stream 流帧），不执行任意命令', () => {
  assert.ok(service.includes("cmd.type === 'scan'"));
  assert.ok(service.includes("cmd.type === 'probe'"));
  // 只读列网卡：界面在发扫描前先让用户选网卡。
  assert.ok(service.includes("cmd.type === 'list_interfaces'"));
  assert.ok(service.includes('this.lanScan.listInterfaces()'));
  assert.ok(service.includes("'unsupported command'"));
  // The stream data plane: only `tcp_stream` (TCP dial to a registered service);
  // HarmonyOS does NOT declare `serial` (design §7), so a serial open is refused.
  assert.ok(service.includes("cmd.type.startsWith('stream_')"));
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
  assert.ok(service.includes("serverOverride ? serverOverride.replace"));
  assert.ok(service.includes("await this.prefs.put('server', server)"));
  assert.ok(index.includes('await this.deviceChannel.startIfPaired(address);'));
});

test('自动桥接：登录会话 Cookie + 稳定的 localId，不再用 Bearer 配对凭据', () => {
  // Cookie comes from the WebView jar through the same helper the tunnel uses,
  // and the WS URL carries local_id + capabilities; no Authorization header.
  assert.ok(service.includes("import { nativeCookieHeader } from '../models/NativeCookies';"));
  assert.ok(service.includes('nativeCookieHeader(identity.server,'));
  assert.ok(service.includes("webview.WebCookieManager.fetchCookieSync(identity.server + '/api/connections/device/ws')"));
  assert.ok(service.includes('header: { Cookie: cookie }'));
  assert.ok(service.includes('buildDeviceWsUrl(identity.server, identity.localId, deviceDisplayName(),'));
  assert.ok(service.includes("DEVICE_CAPABILITIES: string = 'tcp_probe,lan_scan,tcp_stream'"));
  assert.ok(service.includes("DEVICE_PLATFORM: string = 'harmonyos'"));
  assert.ok(service.includes('identity.localId'));
  assert.ok(!service.includes('Authorization'));
  assert.ok(!service.includes('Bearer '));
  assert.ok(!service.includes('credentialStillValid'));
  assert.ok(!service.includes('/api/connections/device/heartbeat'));
});

test('localId 首次生成（UUID）并持久化，之后复用同一个值', () => {
  assert.ok(service.includes("let localId = String(await this.prefs.get('localId', ''));"));
  assert.ok(service.includes('localId = util.generateRandomUUID(true);'));
  assert.ok(service.includes("await this.prefs.put('localId', localId);"));
  // readIdentity no longer requires the pairing credential or deviceId.
  const read = service.slice(service.indexOf('private async readIdentity'), service.indexOf('async deviceId()'));
  assert.ok(!read.includes('credential'));
  assert.ok(!read.includes("get('deviceId'"));
});

test('没有登录会话时等待并重试，登录后自动接上', () => {
  assert.ok(service.includes('no login session yet; waiting to register as bridge'));
  assert.ok(service.includes('this.scheduleReconnect(generation);'));
  assert.ok(service.includes('if (this.stopped || generation !== this.generation) return;'));
});

test('Index 在销毁时停掉设备通道', () => {
  assert.ok(index.includes('this.deviceChannel.stop();'));
  assert.ok(index.includes('private deviceChannel: DeviceChannelService = new DeviceChannelService();'));
});

test('断开后按 3 秒退避重连，由登录会话决定能否再连上', () => {
  // A drop carries no HTTP status; the next connect reads the session cookie
  // afresh and keeps waiting quietly while there is no login session.
  assert.ok(service.includes('private scheduleReconnect(generation: number): void {'));
  assert.ok(service.includes('}, 3000);'));
  assert.ok(service.includes('this.scheduleReconnect(generation);'));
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

test('原生 WebSocket 握手的 Origin 带端口，否则非默认端口的服务器一律 403', () => {
  // The system sends its own Origin first; one set in `header` is only appended.
  const events = readFileSync(new URL('../entry/src/main/ets/services/NativeEventService.ets', import.meta.url), 'utf8');
  for (const source of [service, events]) {
    const calls = source.split('socket.connect(').slice(1);
    assert.ok(calls.length > 0);
    for (const call of calls) assert.ok(call.slice(0, call.indexOf('.catch(')).includes('supportOriginPort: true'));
  }
});

// Run the production stream code with fake sockets.
function streamFixture() {
  const code = stripTypeScriptTypes(service.replace(/^import .*;\r?\n/gm, '')
    .replaceAll('export class ', 'class ').replaceAll('export function ', 'function ')
    .replaceAll('export const ', 'const '), { mode: 'strip' }) + '\n({ DeviceChannelService });';
  const handlers = {};
  const tcp = {
    closes: 0,
    on(name, handler) { handlers[name] = handler; },
    connect: async () => {},
    send: async () => {},
    close() { this.closes++; }
  };
  const { DeviceChannelService } = runInNewContext(code, {
    LanScanService: class {}, tcpSocket: { constructTCPSocketInstance: () => tcp },
    setTimeout: () => assert.fail('credit must resume the stream, not a timer'), clearTimeout() {}
  });
  const frames = [];
  const socket = { send: async text => { frames.push(JSON.parse(text)); } };
  const channel = new DeviceChannelService();
  const command = frame => channel.handleCommand(socket, JSON.stringify(frame));
  const receive = text => handlers.message({ message: new TextEncoder().encode(text).buffer });
  const data = () => Buffer.concat(frames.filter(f => f.type === 'stream_data')
    .map(f => Buffer.from(f.data, 'base64'))).toString();
  return { command, receive, frames, data, handlers, tcp };
}
const WINDOW = 256 * 1024;

test('额度耗尽后恢复时，先到的字节先发，后到的不插队', async () => {
  const h = streamFixture();
  await h.command({ type: 'stream_open', stream_id: 's', protocol: 'tcp', host: '10.0.0.2', port: 80 });
  h.receive('x'.repeat(WINDOW));
  h.receive('first,');
  h.receive('second,');
  assert.equal(h.data().length, WINDOW, 'nothing beyond the window may be sent');
  await h.command({ type: 'stream_credit', stream_id: 's', bytes: WINDOW });
  h.receive('third');
  assert.equal(h.data().slice(WINDOW), 'first,second,third');
});

test('单块大于剩余额度时按额度拆开，不超额发出', async () => {
  const h = streamFixture();
  await h.command({ type: 'stream_open', stream_id: 's', protocol: 'tcp', host: '10.0.0.2', port: 80 });
  h.receive('a'.repeat(WINDOW - 10));
  h.receive('b'.repeat(100));
  assert.equal(h.data(), 'a'.repeat(WINDOW - 10) + 'b'.repeat(10));
  for (const frame of h.frames.filter(f => f.type === 'stream_data')) {
    assert.ok(Buffer.from(frame.data, 'base64').length <= WINDOW);
  }
  await h.command({ type: 'stream_credit', stream_id: 's', bytes: 90 });
  assert.equal(h.data(), 'a'.repeat(WINDOW - 10) + 'b'.repeat(100));
});

test('目标端关闭时，等额度的尾部字节发完才关流', async () => {
  const h = streamFixture();
  await h.command({ type: 'stream_open', stream_id: 's', protocol: 'tcp', host: '10.0.0.2', port: 80 });
  h.receive('x'.repeat(WINDOW));
  h.receive('tail');
  h.handlers.close();
  assert.ok(!h.frames.some(f => f.type === 'stream_close'));
  await h.command({ type: 'stream_credit', stream_id: 's', bytes: WINDOW });
  assert.equal(h.data().slice(WINDOW), 'tail');
  assert.equal(h.frames.at(-1).type, 'stream_close');
  assert.equal(h.frames.filter(f => f.type === 'stream_close').length, 1);
});

test('服务端关流后丢弃剩余字节，不再回帧', async () => {
  const h = streamFixture();
  await h.command({ type: 'stream_open', stream_id: 's', protocol: 'tcp', host: '10.0.0.2', port: 80 });
  h.receive('x'.repeat(WINDOW));
  h.receive('tail');
  await h.command({ type: 'stream_close', stream_id: 's' });
  assert.equal(h.tcp.closes, 1);
  const count = h.frames.length;
  h.handlers.close();
  await h.command({ type: 'stream_credit', stream_id: 's', bytes: WINDOW });
  assert.equal(h.frames.length, count);
});

test('服务层不使用 ArkTS 编译器拒绝的类型写法', () => {
  // CI 不编译 ArkTS；Node 会直接擦掉类型，所以这里单独检查最常见的两类。
  const directory = new URL('../entry/src/main/ets/services/', import.meta.url);
  const problems = [];
  for (const name of readdirSync(directory).filter(file => file.endsWith('.ets'))) {
    const file = ts.createSourceFile(name + '.ts', readFileSync(new URL(name, directory), 'utf8'),
      ts.ScriptTarget.Latest, true, ts.ScriptKind.TS);
    const visit = node => {
      if (ts.isTypeLiteralNode(node) || node.kind === ts.SyntaxKind.AnyKeyword ||
          node.kind === ts.SyntaxKind.UnknownKeyword) {
        const { line } = file.getLineAndCharacterOfPosition(node.getStart());
        problems.push(`${name}:${line + 1} ${node.getText()}`);
      }
      ts.forEachChild(node, visit);
    };
    visit(file);
  }
  assert.deepEqual(problems, []);
});
