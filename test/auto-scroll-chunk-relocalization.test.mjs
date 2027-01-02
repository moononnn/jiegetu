// 长截图回到原帧缓存外的已截中段：常规与历史原帧都失败后，按 chunks 已拼正文定位；
// 重复内容/缺口负例必须拒绝，不追加片段、不改已截内容、不放宽几何/预算/内存边界。
import test from 'node:test';
import assert from 'node:assert/strict';
import {createAutoScrollSession} from '../core/auto-scroll-session.mjs';
import {createScene, firstDifference} from './fixtures/auto-scenes.mjs';

const BODY = 240;
const LONG_OFFSETS = [0, 16, 32];
for (let offset = 80; offset <= 6000; offset += 40) LONG_OFFSETS.push(offset);
const LONG_SCENE = createScene({offsets: LONG_OFFSETS, bodyHeight: BODY});
const MIDDLE_OFFSET = 2000;
const FINAL_OFFSET = 6200;

function bootLong(options = {}) {
  const session = createAutoScrollSession(LONG_SCENE.frames[0].image, options);
  let clock = 0;
  for (const frame of LONG_SCENE.frames) session.accept(frame.image, clock += 50);
  return {session, accept: image => session.accept(image, clock += 50)};
}

function longScroll() {
  const offsets = [];
  for (let offset = MIDDLE_OFFSET + 100; offset <= FINAL_OFFSET; offset += 100) offsets.push(offset);
  return createScene({offsets, bodyHeight: BODY});
}

test('已建窗长图滚几十屏，跳脱后回到原帧缓存外中段，再滚至尾部续长', () => {
  const {session, accept} = bootLong();
  try {
    const before = session.finish();
    assert.equal(before.complete, true, before.warning);
    assert.equal(before.height, BODY + LONG_OFFSETS.at(-1));
    assert.ok(before.height / BODY >= 25, '场景必须滚过几十屏');
    assert.equal(firstDifference(before, LONG_SCENE.expected), null);
    assert.equal(session.stats().result.content.top > 0, true);
    assert.ok(session.stats().pendingFrames <= 6, '原帧缓存保持有界');

    const jump = createScene({offsets: [9000], bodyHeight: BODY}).frames[0].image;
    const lost = session.accept(jump, 100000);
    assert.notEqual(lost.viewport?.matched, true);
    assert.equal(lost.capturedAdded, 0);

    const middle = LONG_SCENE.frames.find(frame => frame.offset === MIDDLE_OFFSET).image;
    const back = accept(middle);
    assert.equal(back.viewport?.matched, true, JSON.stringify(back.result));
    assert.equal(back.recoveredFrames, 1);
    assert.equal(back.capturedAdded, 0, '重定位回已截中段不能补造跳过的图');
    assert.equal(back.capturedHeight, before.height);
    assert.equal(firstDifference(session.finish(), before), null, '回到历史位置不能改写已截内容');
    assert.ok(back.pendingFrames <= 6);
    assert.ok(back.pendingBytes <= Math.max(64 * 1024 * 1024, LONG_SCENE.frames[0].image.data.byteLength * 4));

    const extension = longScroll();
    for (const frame of extension.frames) accept(frame.image);
    const output = session.finish();
    assert.equal(output.complete, true, output.warning);
    assert.equal(output.height, BODY + FINAL_OFFSET);
    assert.equal(firstDifference(output, extension.expected), null, '续接到尾部后的整张长图逐字节一致');
  } finally {
    session.clear();
  }
});

test('重复内容在已拼正文有多个落点时必须按歧义拒绝', () => {
  const offsets = [0, 16, 32];
  for (let offset = 100; offset <= 2400; offset += 100) offsets.push(offset);
  const scene = createScene({offsets, bodyHeight: BODY, periodic: true, periodicPeriod: 480});
  const seedBytes = scene.frames[0].image.data.byteLength;
  const session = createAutoScrollSession(scene.frames[0].image, {maxFrames: 3, maxBytes: seedBytes * 3});
  let clock = 0;
  const accept = image => session.accept(image, clock += 50);
  try {
    for (const frame of scene.frames) accept(frame.image);
    const before = session.finish();
    assert.equal(before.complete, true, before.warning);
    assert.equal(before.height, BODY + 2400);

    // 2100 的正文在已截范围内每 480 行重复一次：180/660/1140/1620/2100 都逐字节相同。
    // 保留的原帧（0/2300/2400）都离这些落点超过局部匹配范围，只能由 chunks 搜索发现歧义。
    const duplicate = scene.frames.find(frame => frame.offset === 2100).image;
    const back = accept(duplicate);
    assert.notEqual(back.viewport?.matched, true, '多个落点不能 first-hit');
    assert.equal(back.recoveredFrames, 0);
    assert.equal(back.capturedAdded, 0);
    assert.equal(back.capturedHeight, before.height);
    assert.equal(back.pendingFrames, session.stats().pendingFrames);
    const after = session.finish();
    assert.equal(after.complete, false);
    assert.equal(after.height, before.height);
    assert.equal(firstDifference(after, before), null);
  } finally {
    session.clear();
  }
});

test('抽样命中但正文存在缺口/差异时严格复核拒绝，不追加也不改图', () => {
  const {session, accept} = bootLong();
  try {
    const before = session.finish();
    accept(createScene({offsets: [9000], bodyHeight: BODY}).frames[0].image);
    const middle = LONG_SCENE.frames.find(frame => frame.offset === MIDDLE_OFFSET).image;
    const damaged = {width: middle.width, height: middle.height, data: new Uint8ClampedArray(middle.data)};
    for (let y = 100; y < 124; y++) {
      for (let x = 0; x < damaged.width; x++) {
        const i = (y * damaged.width + x) * 4;
        damaged.data[i] = damaged.data[i + 1] = damaged.data[i + 2] = 128; damaged.data[i + 3] = 255;
      }
    }
    const update = accept(damaged);
    assert.notEqual(update.viewport?.matched, true, '正文中间有差异不能靠抽样行放行');
    assert.equal(update.recoveredFrames, 0);
    assert.equal(update.capturedAdded, 0);
    assert.equal(update.capturedHeight, before.height);
    const after = session.finish();
    assert.equal(after.complete, false);
    assert.equal(after.height, before.height);
    assert.equal(firstDifference(after, before), null);
  } finally {
    session.clear();
  }
});

test('原帧多落点冲突必须保留拒绝，不能改走 chunks 绕过', () => {
  // 文档在 100..339 与 820..1059 仅前 120 行重复：原帧 0 证明回 100，原帧 700 的部分重叠
  // 证明回 820，原帧重定位必须按冲突拒绝；chunks 整帧严格比对在 820 有差异、只唯一命中 100，
  // 如果冲突失败后还去走 chunks，就会错误接受 100。
  const base = createScene({offsets: [900], bodyHeight: BODY});
  const width = base.width, height = base.height, P = 100, Q = 820;
  const doc = base.document.data.slice();
  for (let y = 2; y <= 120; y++) doc.set(doc.subarray((P + y) * width * 4, (P + y + 1) * width * 4), (Q + y) * width * 4);
  const frameOf = offset => {
    const data = new Uint8ClampedArray(width * height * 4);
    data.set(doc.subarray(offset * width * 4, (offset + height) * width * 4));
    return {width, height, data};
  };
  const session = createAutoScrollSession(frameOf(0));
  let clock = 0;
  const accept = image => session.accept(image, clock += 50);
  try {
    for (const offset of [16, 32]) accept(frameOf(offset));
    for (let offset = 100; offset <= 900; offset += 100) accept(frameOf(offset));
    const before = session.finish();
    assert.equal(before.complete, true, before.warning);
    assert.equal(before.height, BODY + 900);
    accept(createScene({offsets: [1500], bodyHeight: BODY}).frames[0].image);
    const pendingFrames = session.stats().pendingFrames, pendingBytes = session.stats().pendingBytes;
    const back = accept(frameOf(P));
    assert.notEqual(back.viewport?.matched, true, '原帧冲突不能由 chunks 改判');
    assert.equal(back.recoveredFrames, 0);
    assert.equal(back.capturedAdded, 0);
    assert.equal(back.capturedHeight, before.height);
    assert.equal(back.pendingFrames, pendingFrames);
    assert.equal(back.pendingBytes, pendingBytes);
    const after = session.finish();
    assert.equal(after.complete, false);
    assert.equal(after.height, before.height);
    assert.equal(firstDifference(after, before), null);
  } finally {
    session.clear();
  }
});

test('搜索预算耗尽时安全放弃，不提交定位也不扩大缓存', () => {
  const seedBytes = LONG_SCENE.frames[0].image.data.byteLength;
  let timing = false, reads = 0;
  const now = () => timing && ++reads > 12 ? 2000 : 0;
  const session = createAutoScrollSession(LONG_SCENE.frames[0].image, {
    maxFrames: 6, maxBytes: seedBytes * 6, analysisBudgetMs: 1000, now
  });
  let clock = 0;
  try {
    for (const frame of LONG_SCENE.frames) session.accept(frame.image, clock += 50);
    const before = session.finish();
    assert.equal(before.complete, true, before.warning);
    session.accept(createScene({offsets: [9000], bodyHeight: BODY}).frames[0].image, clock += 50);
    const pendingFrames = session.stats().pendingFrames, pendingBytes = session.stats().pendingBytes;
    timing = true;
    const middle = LONG_SCENE.frames.find(frame => frame.offset === MIDDLE_OFFSET).image;
    const update = session.accept(middle, clock += 50);
    assert.ok(reads > 12, '预算检查确实触发');
    assert.notEqual(update.viewport?.matched, true);
    assert.equal(update.recoveredFrames, 0);
    assert.equal(update.capturedAdded, 0);
    assert.equal(update.pendingFrames, pendingFrames);
    assert.equal(update.pendingBytes, pendingBytes);
    const after = session.finish();
    assert.equal(after.complete, false);
    assert.equal(after.height, before.height);
    assert.equal(firstDifference(after, before), null);
  } finally {
    session.clear();
  }
});
