// 长截图检查点增量协议（保守纯向下增长快路径）测试：
// 真实 worker + 真实 auto-scroll-session，对比「主端分段采用」逐帧与原完整检查点逐字节一致；
// 并注入拒绝、重置、向上/修补回退等异常，确认不损最新恢复。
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
  const post = (packet) => worker.postMessage(packet);
  return { worker, send, post };
}

function applyModel(model, checkpoint) {
  assert.ok(checkpoint && typeof checkpoint === 'object');
  const rowBytes = checkpoint.width * 4;
  if (checkpoint.kind === 'delta') {
    assert.ok(model, 'delta 前必须有基底');
    assert.equal(checkpoint.baseSeq, model.seq, 'baseSeq 必须对应当前已采用基底');
    assert.equal(checkpoint.baseHeight, model.height, 'baseHeight 必须对应当前基底高度');
    assert.equal(checkpoint.footerRows, model.footerRows, '页尾行数必须不变');
    assert.equal(checkpoint.fromRow, model.height - model.footerRows, '起始行必须是旧正文末行（含旧页尾起点）');
    assert.equal(checkpoint.rows, checkpoint.height - checkpoint.fromRow);
    const bodyDelta = checkpoint.bodyRows;
    assert.equal(bodyDelta, checkpoint.height - checkpoint.baseHeight, '增量正文行数等于高度增长');
    assert.ok(bodyDelta > 0, '纯向下增长必须新增正文行');
    assert.equal(checkpoint.body.byteLength, bodyDelta * rowBytes);
    assert.equal(checkpoint.body.buffer.byteLength, checkpoint.body.byteLength, '正文段必须是精确大小缓冲');
    if (checkpoint.footerRows > 0) {
      assert.equal(checkpoint.footer.byteLength, checkpoint.footerRows * rowBytes);
      assert.equal(checkpoint.footer.buffer.byteLength, checkpoint.footer.byteLength, '页尾必须是精确大小缓冲');
      assert.notEqual(checkpoint.footer.buffer, checkpoint.body.buffer, '页尾与正文不可共用底层缓冲');
    } else assert.equal(checkpoint.footer, null);
    const segments = model.segments.concat([{ rows: bodyDelta, data: checkpoint.body }]);
    return {
      seq: checkpoint.seq, width: checkpoint.width, height: checkpoint.height,
      bodyRows: model.bodyRows + bodyDelta, footerRows: checkpoint.footerRows,
      segments, footer: checkpoint.footerRows > 0 ? checkpoint.footer : null,
    };
  }
  assert.equal(checkpoint.kind, 'full');
  const footerRows = checkpoint.footerRows || 0, bodyRows = checkpoint.height - footerRows;
  assert.equal(checkpoint.bodyRows, bodyRows);
  assert.equal(checkpoint.body.byteLength, bodyRows * rowBytes);
  assert.equal(checkpoint.body.buffer.byteLength, checkpoint.body.byteLength, '完整快照正文段必须是精确大小缓冲');
  if (footerRows > 0) {
    assert.equal(checkpoint.footer.byteLength, footerRows * rowBytes);
    assert.equal(checkpoint.footer.buffer.byteLength, checkpoint.footer.byteLength, '完整快照页尾必须是精确大小缓冲');
    assert.notEqual(checkpoint.footer.buffer, checkpoint.body.buffer, '完整快照正文与页尾不可共用底层缓冲');
  } else assert.equal(checkpoint.footer, null);
  return {
    seq: checkpoint.seq, width: checkpoint.width, height: checkpoint.height, bodyRows, footerRows,
    segments: bodyRows > 0 ? [{ rows: bodyRows, data: checkpoint.body }] : [],
    footer: footerRows > 0 ? checkpoint.footer : null,
  };
}

function modelBytes(model) {
  const rowBytes = model.width * 4;
  const out = new Uint8ClampedArray(model.width * model.height * 4);
  let row = 0;
  for (const seg of model.segments) { out.set(seg.data, row * rowBytes); row += seg.rows; }
  if (model.footerRows > 0) out.set(model.footer, row * rowBytes);
  return out;
}

// 跑一遍 worker 与「无增量完整检查点」对照会话：逐帧比对主端分段重建与原完整检查点逐字节一致。
async function runScene(scene, { rejectDelta = () => false } = {}) {
  const client = openClient();
  const expectedSession = createAutoScrollSession(scene.seedFrame);
  let model = null, expected = null;
  const checkpoints = [];
  let time = 0, expectedAt = 0;
  try {
    const ready = await client.send({ type: 'init', image: structuredClone(scene.seedFrame) });
    assert.equal(ready.type, 'ready');
    for (let index = 1; index < scene.frames.length; index++) {
      const frame = scene.frames[index];
      time += 50;
      const sample = await client.send({ type: 'frame', id: index, image: structuredClone(frame.image), atMs: time }, []);
      assert.equal(sample.type, 'sample');
      // 对照会话同步吃同一帧：只有需要比对时才要 checkpoints（每次新增都可能有）。
      expectedAt += 50;
      expectedSession.accept(frame.image, expectedAt);
      if (!sample.checkpoint) continue;
      const cp = sample.checkpoint;
      if (cp.kind === 'delta' && rejectDelta(cp)) {
        model = null; // 模拟主端拒绝后丢失基底
        client.post({ type: 'checkpoint-reject', seq: cp.seq });
        continue;
      }
      model = applyModel(model, cp);
      client.post({ type: 'checkpoint-ack', seq: cp.seq });
      const full = expectedSession.checkpoint();
      if (full) {
        assert.equal(model.height, full.height, `帧 ${index} 高度应与完整检查点一致`);
        assert.deepEqual(modelBytes(model), full.data, `帧 ${index} 分段重建像素必须与完整检查点逐字节一致`);
      }
      checkpoints.push({ index, kind: cp.kind, seq: cp.seq, height: cp.height, footerRows: cp.footerRows,
        bytes: cp.body.byteLength + (cp.footer ? cp.footer.byteLength : 0), evidenceRevision: cp.evidenceRevision });
      expected = model;
    }
    const done = await client.send({ type: 'finish' });
    assert.equal(done.type, 'done');
    return { checkpoints, model: expected, output: done.output };
  } finally {
    await client.worker.terminate();
  }
}

test('增量检查点：带页尾的纯向下增长只发新增正文段+页尾，逐帧与原完整检查点一致', async () => {
  const scene = createScene({ top: 12, bottom: 16, offsets: [0, 16, 32, 48, 64, 80, 96] });
  const { checkpoints, output } = await runScene(scene);
  assert.ok(checkpoints.length >= 3, `应有多次检查点，实际 ${JSON.stringify(checkpoints)}`);
  assert.equal(checkpoints[0].kind, 'full', '首份检查点必须是完整快照');
  const deltas = checkpoints.filter(c => c.kind === 'delta');
  assert.ok(deltas.length >= 2, `后续增长应走增量，实际 ${JSON.stringify(checkpoints)}`);
  assert.ok(deltas.every(c => c.footerRows === 16), '增量必须带常量页尾行数');
  // 同一个证据版本（0）下连续多次增长仍能增量。
  assert.ok(new Set(checkpoints.map(c => c.evidenceRevision)).size === 1);
  for (const cp of deltas) {
    assert.ok(cp.bytes < cp.height * scene.width * 4, '增量字节数必须小于整张快照');
  }
  assert.equal(output.complete, true);
  assert.deepEqual(output.data, scene.expected.data);
});

test('增量检查点：主端拒绝后下一份回退完整快照；旧基底不适用于新状态', async () => {
  const scene = createScene({ top: 12, bottom: 16, offsets: [0, 16, 32, 48, 64, 80, 96] });
  let rejected = false;
  const { checkpoints } = await runScene(scene, { rejectDelta: () => { if (rejected) return false; rejected = true; return true; } });
  assert.ok(rejected, '应至少拒绝一份增量');
  // 被拒绝的 seq=2 不回进检查点；下一份有效回包必须是 full 且序号更大（3），之后仍能继续增量。
  assert.ok(!checkpoints.some(cp => cp.seq === 2), `被拒绝的增量不应算作已采用：${JSON.stringify(checkpoints)}`);
  const afterReject = checkpoints.filter(cp => cp.seq > 2);
  assert.ok(afterReject.length > 0);
  assert.equal(afterReject[0].kind, 'full', `拒绝后下一份必须是完整快照：${JSON.stringify(checkpoints)}`);
  assert.ok(afterReject.slice(1).some(cp => cp.kind === 'delta'), '恢复完整快照后应能继续增量');
});

test('增量检查点：真实会话的 checkpointDelta 只复制新增行且可拒绝非纯向下/已变化基底', () => {
  const scene = createScene({ top: 12, bottom: 16, offsets: [0, 16, 32, 48, 64] });
  const session = createAutoScrollSession(scene.seedFrame);
  let base = null, time = 0;
  for (let i = 1; i < scene.frames.length; i++) {
    const update = session.accept(scene.frames[i].image, time += 50);
    if (!update.complete || update.height !== update.capturedHeight || !(update.added > 0)) continue;
    const cp = session.checkpoint();
    if (!cp) continue;
    const meta = { seq: 1, height: cp.height, trusted: cp.trusted, trustedCeiling: cp.trustedCeiling,
      mutation: cp.mutation, evidenceRevision: cp.evidenceRevision, footerHeight: cp.footerHeight };
    if (base) {
      const delta = session.checkpointDelta(base);
      if (delta) {
        assert.equal(delta.footerRows, cp.footerHeight);
        assert.ok(delta.body.length + (delta.footer ? delta.footer.length : 0) < cp.data.length);
        assert.notEqual(delta.body.buffer, delta.footer ? delta.footer.buffer : null, '增量正文与页尾必须各自独立分配');
        assert.equal(delta.body.buffer.byteLength, delta.body.byteLength);
        if (delta.footer) assert.equal(delta.footer.buffer.byteLength, delta.footer.byteLength);
        // 独立副本：改写 delta 的正文/页尾不影响后续完整检查点，也不污染会话。
        delta.body.fill(7);
        if (delta.footer) delta.footer.fill(7);
        const again = session.checkpoint();
        assert.deepEqual(again.data, cp.data);
      }
    }
    base = meta;
  }
  // 错误基底（改证据/改纯度/向上）一律返回 null。
  const last = session.checkpoint();
  assert.ok(last);
  const good = { seq: 1, height: last.height, trusted: last.trusted, trustedCeiling: last.trustedCeiling,
    mutation: last.mutation, evidenceRevision: last.evidenceRevision, footerHeight: last.footerHeight };
  assert.equal(session.checkpointDelta(good), null, '无新增长不能增量');
  assert.equal(session.checkpointDelta({ ...good, evidenceRevision: good.evidenceRevision + 1 }), null);
  assert.equal(session.checkpointDelta({ ...good, mutation: good.mutation + 1 }), null);
  assert.equal(session.checkpointDelta({ ...good, height: good.height - 1 }), null);

  // 向上接长（换前缀/旧行变化）后，以旧基底请求增量必须拒绝。
  const upward = createAutoScrollSession(scene.seedFrame);
  let baseMeta = null;
  for (let i = 1; i < scene.frames.length - 1; i++) {
    const u = upward.accept(scene.frames[i].image, i * 50);
    if (u.complete && u.added > 0 && u.height === u.capturedHeight) {
      const cp = upward.checkpoint();
      if (cp && cp.height === scene.seedFrame.height + scene.frames[i].offset - 0) {
        baseMeta = { seq: 1, height: cp.height, trusted: cp.trusted, trustedCeiling: cp.trustedCeiling,
          mutation: cp.mutation, evidenceRevision: cp.evidenceRevision, footerHeight: cp.footerHeight };
        break;
      }
    }
  }
  assert.ok(baseMeta);
  // 同一文档向上滚动一帧：改变前缀，旧基底不能增量。
  const backFrame = scene.frames[2].image;
  for (let i = 0; i < 3; i++) upward.accept(backFrame, 1000 + i * 50);
  if (upward.checkpoint()) {
    assert.equal(upward.checkpointDelta(baseMeta), null, '向上/反向改变旧行后不得增量');
  }
});

test('增量检查点：固定遮挡场景逐帧仍与完整检查点字节一致，不丢恢复与收尾', async () => {
  const scene = createScene({ ball: 'screen', ballRadius: 8, ballCenterY: 120, offsets: [0, 16, 32, 48, 64, 80, 96] });
  const { checkpoints, output } = await runScene(scene);
  assert.ok(checkpoints.length > 0);
  assert.equal(checkpoints[0].kind, 'full');
  // mask 建立后纯度标记不再变化时允许增量；runScene 已逐帧比对分段重建与原完整检查点逐字节一致。
  assert.ok(checkpoints.slice(1).every(cp => cp.kind === 'delta'), `后续增长应走增量：${JSON.stringify(checkpoints)}`);
  assert.ok(output.height > scene.seedFrame.height);
  assert.deepEqual(output.data, scene.expected.data);
});

test('增量检查点：新一轮 worker（重置）从完整快照开始并重新计序号', async () => {
  const scene = createScene({ top: 12, bottom: 16, offsets: [0, 16, 32, 48, 64] });
  const first = await runScene(scene);
  const second = await runScene(scene);
  assert.equal(second.checkpoints[0].kind, 'full');
  assert.equal(second.checkpoints[0].seq, 1);
  assert.deepEqual(second.checkpoints.map(c => c.kind), first.checkpoints.map(c => c.kind));
});
