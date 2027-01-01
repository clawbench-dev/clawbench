import { test } from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { stripTypeScriptTypes } from 'node:module';
import { runInNewContext } from 'node:vm';

const source = readFileSync(new URL(
  '../entry/src/main/ets/services/ClipboardService.ets', import.meta.url
), 'utf8').replace(/^import .*;\r?\n/gm, '').replaceAll('export class ', 'class ');
const production = stripTypeScriptTypes(source, { mode: 'strip' }) + '\n({ ClipboardService });';
const PNG = Buffer.from([0x89, 0x50, 0x4e, 0x47, 1, 2, 3]);

// Pixels are represented by the bytes they were decoded from.
function fixture({ granted = true, board, files = {} } = {}) {
  const live = new Set();
  const track = (name, extra) => {
    const item = { name, ...extra, async release() { live.delete(item); } };
    live.add(item);
    return item;
  };
  const pixelMap = bytes => track('pixels', { bytes: Buffer.from(bytes) });
  const state = { data: board?.(pixelMap), written: [] };
  const { ClipboardService } = runInNewContext(production, {
    Uint8Array, Error,
    abilityAccessCtrl: {
      GrantStatus: { PERMISSION_GRANTED: 0 },
      createAtManager: () => ({ requestPermissionsFromUser: async () => ({ authResults: [granted ? 0 : -1] }) })
    },
    pasteboard: {
      MIMETYPE_PIXELMAP: 'pixelMap',
      createData: (type, value) => ({ type, bytes: value.bytes, liveAtCreate: live.has(value) }),
      getSystemPasteboard: () => ({
        getData: async () => state.data,
        setData: async data => { state.written.push(data); }
      })
    },
    fileIo: {
      OpenMode: { READ_ONLY: 0 },
      open: async uri => {
        if (!(uri in files)) throw new Error('No such file');
        return track('file', { fd: uri });
      },
      close: async file => { live.delete(file); }
    },
    image: {
      createImageSource: input => track('source', {
        async createPixelMap() {
          const bytes = typeof input === 'string' ? files[input] : Buffer.from(input);
          if (bytes[0] !== 0x89) throw new Error('Not an image');
          return pixelMap(bytes);
        }
      }),
      createImagePacker: () => track('packer', {
        async packToData(pixels, options) {
          assert.equal(options.format, 'image/png');
          return new Uint8Array(pixels.bytes).buffer;
        }
      })
    },
    util: {
      Base64Helper: class {
        encodeToStringSync(bytes) { return Buffer.from(bytes).toString('base64'); }
        decodeSync(text) { return Buffer.from(text, 'base64'); }
      }
    }
  });
  return { service: new ClipboardService({}), live, state };
}

const pixelBoard = pixelMap => {
  const pixels = pixelMap(PNG);
  return { hasType: type => type === 'pixelMap', getPrimaryPixelMap: () => pixels, getPrimaryUri: () => '' };
};
const uriBoard = uri => () => ({
  hasType: () => false, getPrimaryPixelMap: () => assert.fail('no pixels on this clipboard'), getPrimaryUri: () => uri
});
const always = () => true;

test('an image written by the workbench reaches the pasteboard as decoded pixels', async () => {
  const { service, live, state } = fixture();
  await service.writeImage(PNG.toString('base64'));
  assert.equal(state.written.length, 1);
  assert.equal(state.written[0].type, 'pixelMap');
  assert.equal(state.written[0].liveAtCreate, true);
  assert.deepEqual(state.written[0].bytes, PNG);
  assert.equal(live.size, 0, 'native image objects must be released');
});

test('invalid, empty and oversized images reject instead of reporting a copy', async () => {
  const { service, live, state } = fixture();
  await assert.rejects(service.writeImage(''), /empty or too large/);
  await assert.rejects(service.writeImage('A'.repeat(12 * 1024 * 1024)), /empty or too large/);
  await assert.rejects(service.writeImage(Buffer.from('plain').toString('base64')), /Not an image/);
  assert.equal(state.written.length, 0);
  assert.equal(live.size, 0);
});

test('clipboard pixels and copied image files are both read as PNG', async () => {
  for (const options of [{ board: pixelBoard },
    { board: uriBoard('file://media/photo'), files: { 'file://media/photo': PNG } }]) {
    const { service, live } = fixture(options);
    assert.equal(await service.readImage(always), PNG.toString('base64'));
    assert.equal(live.size, 0);
  }
});

test('a clipboard without a readable image yields an empty string', async () => {
  for (const options of [{ board: uriBoard('') }, { board: uriBoard('file://gone') },
    { board: uriBoard('file://note'), files: { 'file://note': Buffer.from('text') } }]) {
    const { service, live } = fixture(options);
    assert.equal(await service.readImage(always), '');
    assert.equal(live.size, 0);
  }
});

test('images are not read without permission or after the page changed', async () => {
  await assert.rejects(fixture({ granted: false, board: pixelBoard }).service.readImage(always), /not granted/);
  await assert.rejects(fixture({ board: pixelBoard }).service.readImage(() => false), /not granted/);
  let checks = 0;
  const late = fixture({ board: pixelBoard });
  await assert.rejects(late.service.readImage(() => ++checks < 3), /Page closed/);
  assert.equal(late.live.size, 0);
});
