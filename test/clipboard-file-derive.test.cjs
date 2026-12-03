'use strict';
// 文件式图片的派生图：封面（512）与备用副本（2048），透明走 PNG、不透明走 JPEG。
const { test } = require('node:test');
const assert = require('node:assert/strict');
const os = require('node:os');
const fs = require('node:fs');
const path = require('node:path');
const { createFileDerive, THUMB_LONG_EDGE, BACKUP_LONG_EDGE } = require('../main/clipboard-file-derive.cjs');

const dirs = [];
function tempFile(name, bytes) {
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'cg-derive-'));
  dirs.push(dir);
  const file = path.join(dir, name);
  fs.writeFileSync(file, bytes === undefined ? 'x' : bytes);
  return file;
}
process.on('exit', () => { for (const dir of dirs) { try { fs.rmSync(dir, { recursive: true, force: true }); } catch { /* 忽略。 */ } } });

const PNG = Buffer.from('fake-png-bytes');
const JPEG = Buffer.from('fake-jpeg-bytes');

function makeImage(width, height, { alpha = false, onResize } = {}) {
  return {
    isEmpty: () => false,
    getSize: () => ({ width, height }),
    toPNG: () => PNG,
    toJPEG: () => JPEG,
    toBitmap: () => {
      const bitmap = Buffer.alloc(width * height * 4, 255);
      if (alpha) bitmap[3] = 0;
      return bitmap;
    },
    resize: options => {
      if (onResize) onResize(options);
      return makeImage(options.width, options.height, { alpha, onResize });
    }
  };
}

const nativeImageOf = image => ({
  createFromPath: () => image,
  createThumbnailFromPath: async () => undefined
});

test('不是图片文件或文件不存在：什么都不做', async () => {
  const derive = createFileDerive({ nativeImage: nativeImageOf(makeImage(10, 10)) });
  assert.deepEqual(await derive.deriveFor(['C:\\素材\\说明.txt']), {});
  assert.deepEqual(await derive.deriveFor(['C:\\根本没有\\a.png']), {});
  assert.deepEqual(await derive.deriveFor([]), {});
});

test('超过单张上限：直接跳过，不解码', async () => {
  const file = tempFile('big.png', Buffer.alloc(64, 7));
  let called = false;
  const derive = createFileDerive({
    nativeImage: { createFromPath: () => { called = true; return makeImage(10, 10); } },
    maxSourceBytes: 8
  });
  assert.deepEqual(await derive.deriveFor([file]), {});
  assert.equal(called, false);
});

test('有透明通道：封面和副本都留 PNG，透明不能丢', async () => {
  const file = tempFile('a.png');
  const derive = createFileDerive({ nativeImage: nativeImageOf(makeImage(3000, 1500, { alpha: true })) });
  const result = await derive.deriveFor([file]);
  assert.deepEqual(result.thumb, PNG);
  assert.deepEqual(result.backup, PNG);
});

test('没有透明通道：走 JPEG，省空间', async () => {
  const file = tempFile('a.png');
  const derive = createFileDerive({ nativeImage: nativeImageOf(makeImage(3000, 1500)) });
  const result = await derive.deriveFor([file]);
  assert.deepEqual(result.thumb, JPEG);
  assert.deepEqual(result.backup, JPEG);
});

test('封面缩到长边 512，副本缩到 2048，小图不放大', async () => {
  const big = tempFile('big.png');
  const sizes = [];
  const derive = createFileDerive({
    nativeImage: nativeImageOf(makeImage(4000, 2000, { onResize: options => sizes.push([options.width, options.height]) }))
  });
  await derive.deriveFor([big]);
  assert.deepEqual(sizes[0], [THUMB_LONG_EDGE, Math.round(2000 * (THUMB_LONG_EDGE / 4000))]);
  assert.deepEqual(sizes[1], [BACKUP_LONG_EDGE, Math.round(2000 * (BACKUP_LONG_EDGE / 4000))]);

  const small = tempFile('small.png');
  const smallSizes = [];
  const smallDerive = createFileDerive({
    nativeImage: nativeImageOf(makeImage(400, 200, { onResize: options => smallSizes.push([options.width, options.height]) }))
  });
  assert.ok((await smallDerive.deriveFor([small])).thumb);
  assert.equal(smallSizes.length, 0, '比长边还小的图原样给，不做无谓重编码');
});

test('副本太大就不要副本，封面照留', async () => {
  const file = tempFile('a.png');
  const derive = createFileDerive({
    nativeImage: nativeImageOf(makeImage(4000, 4000)),
    maxBackupBytes: 4
  });
  const result = await derive.deriveFor([file]);
  assert.ok(result.thumb, '封面还在');
  assert.equal(result.backup, undefined, '超限的副本不硬存');
});

test('直读失败退到系统缩略图；两边都不行就没有派生图', async () => {
  const file = tempFile('a.png');
  const derive = createFileDerive({
    nativeImage: {
      createFromPath: () => { const image = makeImage(100, 100); image.isEmpty = () => true; return image; },
      createThumbnailFromPath: async () => makeImage(200, 200)
    }
  });
  const result = await derive.deriveFor([file]);
  assert.ok(result.thumb && result.backup);

  const neither = createFileDerive({
    nativeImage: {
      createFromPath: () => { throw new Error('解不开'); },
      createThumbnailFromPath: async () => undefined
    }
  });
  assert.deepEqual(await neither.deriveFor([file]), {});
});

test('系统缩略图久等：超时当没有，不把复制堵在入库前', async () => {
  const file = tempFile('a.png');
  const started = Date.now();
  const derive = createFileDerive({
    nativeImage: {
      createFromPath: () => { throw new Error('解不开'); },
      createThumbnailFromPath: () => new Promise(() => {})
    },
    waitMs: 120
  });
  assert.deepEqual(await derive.deriveFor([file]), {});
  assert.ok(Date.now() - started >= 100);
  assert.ok(Date.now() - started < 3000);
});

test('入库：整条是文件列表才带派生图，图文混排不掺', async () => {
  const file = tempFile('a.png');
  const derive = createFileDerive({ nativeImage: nativeImageOf(makeImage(800, 800)) });
  const received = [];
  const store = { addEntry: async payload => { received.push(payload); return { id: received.length }; } };

  await derive.ingest({ entries: [{ key: 'files', paths: [file] }], source: 'explorer' }, { store });
  assert.equal(received[0].source, 'explorer');
  assert.ok(received[0].thumb && received[0].backup);

  await derive.ingest({ entries: [{ key: 'files', paths: [file] }, { key: 'text', bytes: Buffer.from('x') }] }, { store });
  assert.equal(received[1].thumb, undefined);
  assert.equal(received[1].backup, undefined);

  await derive.ingest({ entries: [{ key: 'files', paths: [file] }] }, { store });
  assert.equal(received[2].source, '外部复制');
});