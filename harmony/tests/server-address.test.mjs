import { test } from 'node:test';
import assert from 'node:assert/strict';
import { parseServerAddress, isTrustedAppUrl, compatibleProtocol } from '../entry/src/main/ets/models/ServerAddress.ts';

test('normalizes identity and default ports for per-server credentials', () => {
  assert.equal(parseServerAddress(' EXAMPLE.COM:443/ ').url, 'https://example.com');
  assert.equal(parseServerAddress('http://example.com:80').url, 'http://example.com');
  assert.equal(parseServerAddress('http://[::1]:20000/').url, 'http://[::1]:20000');
  assert.notEqual(parseServerAddress('https://example.com:20000').url, parseServerAddress('https://example.com:20001').url);
});

test('maps IPv4-embedded IPv6 literals to the same origin as ArkWeb', () => {
  for (const host of ['::ffff:192.0.2.1', '0:0:0:0:0:ffff:192.0.2.1', '2001:db8::192.0.2.1']) {
    const url = 'http://[' + host + ']:8080';
    assert.equal(parseServerAddress(url).origin, new URL(url).origin);
  }
  // ArkWeb may serialise the IPv4 tail as two hex groups — including the
  // unspecified ::ffff:0:0 form, which must round-trip unchanged.
  for (const host of ['::ffff:0:0', '::ffff:c000:201', '::ffff:ffff:ffff']) {
    const url = 'http://[' + host + ']:8080';
    assert.equal(parseServerAddress(url).origin, new URL(url).origin);
  }
  // The all-zero tail is the unspecified address: ArkWeb/URL serialize it as
  // `[::]`, not as the two-group `::ffff:0:0` spelling.
  assert.equal(parseServerAddress('http://[::ffff:0:0]:8080').origin, 'http://[::ffff:0:0]:8080');
  assert.equal(parseServerAddress('http://[::]:8080').origin, 'http://[::]:8080');
  assert.equal(parseServerAddress('http://[::1]:8080').origin, 'http://[::1]:8080');
  assert.equal(parseServerAddress('https://[::ffff:127.0.0.1]:20000').origin, 'https://[::ffff:7f00:1]:20000');
  for (const host of ['::ffff:999.0.2.1', ':::192.0.2.1', '::ffff:01.2.3.4', '1:2:192.0.2.1']) {
    assert.throws(() => parseServerAddress('http://[' + host + ']:8080'));
  }
});

test('rejects credentials, ambiguous paths and invalid ports', () => {
  for (const address of ['', 'https://', 'file:///test', 'https://user:pass@example.com',
    'https://example.com/project', 'https://example.com?password=secret',
    'https://example.com#test', 'https://example.com:0', 'https://example.com:65536',
    'https://example.com\\@evil.example', 'https://example.com:NaN']) {
    assert.throws(() => parseServerAddress(address), address);
  }
});

test('only the exact server application documents are trusted', () => {
  const origin = 'https://example.com:20000';
  assert.equal(isTrustedAppUrl(origin + '/', origin), true);
  assert.equal(isTrustedAppUrl(origin + '/login?from=app', origin), true);
  for (const candidate of ['https://example.com:200001/', origin + '.evil/', origin + '@evil/',
    origin + '/api/fs/raw/example.html', origin + '/share/abc', origin + '/docs/', 'about:blank']) {
    assert.equal(isTrustedAppUrl(candidate, origin), false, candidate);
  }
});

test('health identity and protocol are both required', () => {
  assert.equal(compatibleProtocol('clawbench', 1), true);
  assert.equal(compatibleProtocol('other', 1), false);
  assert.equal(compatibleProtocol('clawbench', 0), false);
  assert.equal(compatibleProtocol('clawbench', 2), false);
});
