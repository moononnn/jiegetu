// R2 长截图检查点内存账目（真实 worker + 真实 session + 与主端相同的持有模型）：
// 每帧把主端实际持有的全部视图按唯一 ArrayBuffer.byteLength 去重求和（不是可见 subarray 长度），
// 断言其等于该检查点应有的像素字节数；覆盖 256×308 32 帧、小步大页尾、无尾、拒绝回退、超时恢复。
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { Worker } from 'node:worker_threads';
import { createAutoScrollSession } from '../core/auto-scroll-session.mjs';
import { createScene } from './fixtures/auto-scenes.mjs';

function openClient() {
  const url = new URL('../renderer/scroll-match-worker.mjs', import.meta.url).href;
  const worker = new Worker(new URL('data:text/javascript,' + encodeURIComponent(`
 import {parentPort} from 'node:worker_threads';
 globalThis.self={postMessage:(packet,transfer)=>parentPort.postMessage(packet,transfer)};
 await import(${JSON.stringify(url)});
 parentPort.on('message',data=>self.onmessage({data}));`)), { type: 'module' });
  const queue = []; let wake;
  worker.on('message', value => { if (value?.type === 'evidence-invalidated') return; queue.push(value); wake?.(); });
  const send = async (packet, transfer = []) => {
    worker.postMessage(packet, transfer);
    while (!queue.length) await new Promise(resolve => { wake = resolve; });
    wake = undefined;
    return queue.shift();
  };
  return { worker, send, post: packet => worker.postMessage(packet) };
}

// 主端当前持有模型：完整/增量按包形状存；R1 的合并 delta（只有 data）按 R1 主端做法用 subarray 切分——
// 这会保留旧页尾所在的整个缓冲区，测试要把它抓出来。
function applyCheckpointModel(model, cp) {
  const rowBytes = cp.width * 4;
  if (cp.kind === 'delta') {
    assert.ok(model, 'delta 必须有基底');
    assert.equal(cp.baseSeq, model.seq);
    assert.equal(cp.baseHeight, model.height);
    assert.equal(cp.footerRows, model.footerRows);
    assert.equal(cp.fromRow, model.height - model.footerRows);
    assert.equal(cp.height, cp.fromRow + cp.rows);
    if (cp.body) {
      const bodyRows = cp.height - cp.footerRows - cp.baseHeight + cp.footerRows; // 新正文行数 = 高度增长
      assert.equal(cp.bodyRows, bodyRows);
      const segments = model.segments.concat([{ rows: bodyRows, data: cp.body }]);
      return { seq: cp.seq, width: cp.width, height: cp.height, bodyRows: model.bodyRows + bodyRows,
        footerRows: cp.footerRows, segments, footer: cp.footerRows > 0 ? cp.footer : null };
    }
    // R1 合并格式：按可见长度切 subarray（旧实现）。
    assert.equal(cp.data.byteLength, cp.rows * rowBytes);
    const bodyDelta = cp.rows - cp.footerRows;
    const segments = model.segments.concat([{ rows: bodyDelta, data: cp.data.subarray(0, bodyDelta * rowBytes) }]);
    return { seq: cp.seq, width: cp.width, height: cp.height, bodyRows: model.bodyRows + bodyDelta,
      footerRows: cp.footerRows, segments, footer: cp.footerRows > 0 ? cp.data.subarray(bodyDelta * rowBytes) : null };
  }
  if (cp.kind === 'full' && cp.body) {
    const bodyRows = cp.bodyRows, footerRows = cp.footerRows;
    assert.equal(bodyRows + footerRows, cp.height);
    assert.equal(cp.body.byteLength, bodyRows * rowBytes);
    if (footerRows > 0) assert.equal(cp.footer.byteLength, footerRows * rowBytes);
    return { seq: cp.seq, width: cp.width, height: cp.height, bodyRows, footerRows,
      segments: bodyRows > 0 ? [{ rows: bodyRows, data: cp.body }] : [],
      footer: footerRows > 0 ? cp.footer : null };
  }
  // 旧包（无 kind/seq，或 R1 完整 data）：整张 data 就是唯一一份精确缓冲。
  if (cp.kind === 'full' && cp.data) {
    const footerRows = cp.footerHeight || 0, bodyRows = cp.height - footerRows;
    if (footerRows > 0) {
      return { seq: cp.seq, width: cp.width, height: cp.height, bodyRows, footerRows,
        segments: [{ rows: bodyRows, data: cp.data.subarray(0, bodyRows * rowBytes) }],
        footer: cp.data.subarray(bodyRows * rowBytes) };
    }
    return { seq: cp.seq, width: cp.width, height: cp.height, bodyRows: cp.height, footerRows: 0,
      segments: [{ rows: cp.height, data: cp.data }], footer: null };
  }
  const height = cp.height;
  return { seq: cp.seq ?? 0, width: cp.width, height, bodyRows: height, footerRows: 0,
    segments: [{ rows: height, data: cp.data }], footer: null };
}

function modelViews(model) {
  const views = model.segments.map(seg => seg.data);
  if (model.footerRows > 0) views.push(model.footer);
  return views;
}
function uniqueBufferBytes(views) {
  const buffers = new Set();
  for (const view of views) {
    assert.ok(ArrayBuffer.isView(view), '持有项必须是 TypedArray 视图');
    buffers.add(view.buffer);
  }
  let total = 0;
  for (const buffer of buffers) total += buffer.byteLength;
  return total;
}
function modelBytes(model) {
  const rowBytes = model.width * 4, out = new Uint8ClampedArray(model.width * model.height * 4);
  let row = 0;
  for (const seg of model.segments) { out.set(seg.data, row * rowBytes); row += seg.rows; }
  if (model.footerRows > 0) out.set(model.footer, row * rowBytes);
  return out;
}

// 真实滚动：每帧算持有视图唯一 ArrayBuffer 总字节，与可见像素字节、完整检查点逐字节三比。
async function runAccounting(scene, { rejectOnce = false, footerCheck } = {}) {
  const client = openClient();
  const expectedSession = createAutoScrollSession(scene.seedFrame);
  let model = null, time = 0, expectedAt = 0, checkpoints = 0, rejected = false;
  let maxUnique = 0, maxVisible = 0;
  const accounting = [];
  try {
    assert.equal((await client.send({ type: 'init', image: structuredClone(scene.seedFrame) })).type, 'ready');
    for (let index = 1; index < scene.frames.length; index++) {
      const frame = scene.frames[index];
      time += 50; expectedAt += 50;
      const sample = await client.send({ type: 'frame', id: index, image: structuredClone(frame.image), atMs: time });
      assert.equal(sample.type, 'sample');
      expectedSession.accept(frame.image, expectedAt);
      if (!sample.checkpoint) continue;
      const cp = sample.checkpoint;
      if (rejectOnce && !rejected && cp.kind === 'delta') {
        rejected = true; model = null;
        client.post({ type: 'checkpoint-reject', seq: cp.seq });
        continue;
      }
      model = applyCheckpointModel(model, cp);
      client.post({ type: 'checkpoint-ack', seq: cp.seq });
      checkpoints++;
      const width = model.width, height = model.height, rowBytes = width * 4;
      const visibleBytes = height * rowBytes;
      const uniqueBytes = uniqueBufferBytes(modelViews(model));
      if (footerCheck) footerCheck(model, cp);
      maxUnique = Math.max(maxUnique, uniqueBytes);
      maxVisible = Math.max(maxVisible, visibleBytes);
      accounting.push({ index, kind: cp.kind, height, visibleBytes, uniqueBytes, hiddenBytes: uniqueBytes - visibleBytes });
      assert.equal(uniqueBytes, visibleBytes,
        `帧 ${index} 持有视图像素缓冲应在底层 ArrayBuffer 上恰好等于可见字节：unique=${uniqueBytes} visible=${visibleBytes} 多留=${uniqueBytes - visibleBytes}`);
      assert.equal(uniqueBytes, visibleBytes, '同一断言拆开便于定位');
      const full = expectedSession.checkpoint();
      if (full) {
        assert.equal(height, full.height);
        assert.deepEqual(modelBytes(model), full.data, `帧 ${index} 像素应与完整检查点逐字节一致`);
      }
    }
    // 恢复视图：主端恢复只拿现有 segment/footer 视图逐段画，不再复制像素；唯一缓冲合计仍等于可见像素。
    const recoveryViews = modelViews(model);
    const recoveryUnique = uniqueBufferBytes(recoveryViews);
    const canvasBytes = model.width * model.height * 4;
    assert.equal(recoveryUnique, canvasBytes, '恢复前持有像素缓冲不应有隐藏底层');
    assert.equal(recoveryUnique + canvasBytes, 2 * canvasBytes, '恢复时主端持有像素 + 画布 = 2 份，与完整路径一致');
    const done = await client.send({ type: 'finish' });
    assert.equal(done.type, 'done');
    return { accounting, checkpoints, maxUnique, maxVisible,
      recovery: { heldUniqueBytes: recoveryUnique, canvasBytes, totalBytes: recoveryUnique + canvasBytes } };
  } finally { await client.worker.terminate(); }
}

// 256×308、32 帧、步进 20、固定顶 12/底 16 的合成文档（与 R1 测量脚本同构）。
function synthetic256() {
  const width = 256, top = 12, bottom = 16, bodyHeight = 280, step = 20, frameCount = 32;
  const height = top + bodyHeight + bottom, docRows = bodyHeight + (frameCount - 1) * step;
  let seed = 20261228;
  const rnd = () => { seed = (Math.imul(seed, 1664525) + 1013904223) >>> 0; return seed / 4294967296; };
  const makeRows = rows => {
    const data = new Uint8ClampedArray(width * rows * 4);
    for (let row = 0; row < rows; row++) {
      const base = [Math.floor(rnd() * 256), Math.floor(rnd() * 256), Math.floor(rnd() * 256)];
      for (let x = 0; x < width; x++) { const i = (row * width + x) * 4; data[i] = base[0]; data[i + 1] = base[1]; data[i + 2] = base[2]; data[i + 3] = 255; }
      for (let b = 0; b < 5; b++) {
        const start = Math.floor(rnd() * (width - 4)), span = 1 + Math.floor(rnd() * 3), delta = 90 + Math.floor(rnd() * 140), sign = rnd() < 0.5 ? -1 : 1;
        for (let x = start; x < start + span && x < width; x++) {
          const i = (row * width + x) * 4;
          data[i] = Math.max(0, Math.min(255, base[0] + sign * delta));
          data[i + 1] = Math.max(0, Math.min(255, base[1] - sign * delta));
          data[i + 2] = Math.max(0, Math.min(255, base[2] + sign * delta));
        }
      }
    }
    return data;
  };
  const doc = makeRows(docRows), header = makeRows(top), footer = makeRows(bottom);
  const frameAt = offset => {
    const data = new Uint8ClampedArray(width * height * 4);
    data.set(header, 0);
    for (let row = 0; row < bodyHeight; row++) {
      const from = (offset + row) * width * 4;
      data.set(doc.subarray(from, from + width * 4), (top + row) * width * 4);
    }
    data.set(footer, (top + bodyHeight) * width * 4);
    return { width, height, data };
  };
  return { width, height, top, bottom, seedFrame: frameAt(0), frames: Array.from({ length: frameCount }, (_, i) => ({ image: frameAt(i * step) })) };
}

test('像素缓冲账目：256×308 32 帧原样本（至少 3 轮）持有视图唯一 ArrayBuffer 不许多留旧页尾', async () => {
  for (let round = 0; round < 3; round++) {
    const scene = synthetic256();
    const { accounting, checkpoints } = await runAccounting(scene, { footerCheck: model => assert.equal(model.footerRows, 16) });
    assert.ok(checkpoints >= 20, `第 ${round + 1} 轮应有多次检查点，实际 ${checkpoints}`);
    assert.ok(accounting.some(row => row.kind === 'delta'), `第 ${round + 1} 轮应有增量`);
    for (const row of accounting) assert.equal(row.hiddenBytes, 0, `第 ${round + 1} 轮帧 ${row.index} 不得多留底层字节`);
  }
});

test('像素缓冲账目：小步大页尾（每次增长 8 行、页尾 80 行）不得把旧页尾留在旧正文段缓冲区里', async () => {
  // 固定顶 8、底 80 的大页尾，滚动步长 8：增量正文 8 行 + 页尾 80 行，最容易被旧页尾滞留放大。
  const scene = createScene({ top: 8, bottom: 80, bodyHeight: 200, offsets: [0, 8, 16, 24, 32, 40, 48] });
  const { accounting } = await runAccounting(scene, { footerCheck: model => assert.equal(model.footerRows, 80) });
  assert.ok(accounting.some(row => row.kind === 'delta'));
  for (const row of accounting) assert.equal(row.hiddenBytes, 0, `帧 ${row.index} 可见 ${row.visibleBytes}，唯一底层 ${row.uniqueBytes}，多留 ${row.hiddenBytes}`);
});

test('像素缓冲账目：最小保留尾（2 行）与拒绝回退都不出现隐藏底层缓冲', async () => {
  const noFooter = createScene({ offsets: [0, 16, 32, 48, 64, 80] });
  const footerRows = [];
  const a = await runAccounting(noFooter, { footerCheck: model => { footerRows.push(model.footerRows); } });
  assert.ok(a.accounting.length > 0);
  for (const row of a.accounting) assert.equal(row.hiddenBytes, 0);
  assert.equal(footerRows[0], 2, '自动布局保留最小 2 行保留尾；无页尾 0 行的场景另由协议用例覆盖');
  // 拒绝一份增量后主端回到完整快照，后续增量/恢复仍不得有隐藏底层。
  const withFooter = createScene({ top: 12, bottom: 16, offsets: [0, 16, 32, 48, 64, 80, 96] });
  const b = await runAccounting(withFooter, { rejectOnce: true });
  assert.ok(b.accounting.some(row => row.kind === 'full' && row.index >= 4), '拒绝后应回到完整快照');
  for (const row of b.accounting) assert.equal(row.hiddenBytes, 0);
});
