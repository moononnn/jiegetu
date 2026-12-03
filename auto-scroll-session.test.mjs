import test from 'node:test';
import assert from 'node:assert/strict';
import { createScene, feedSession, countDifferentPixels, firstDifference, ballCoveredRows,
  WIDTH, BODY_HEIGHT, OFFSETS } from './fixtures/auto-scenes.mjs';
import { createScrollSession } from '../core/scroll-session.mjs';

// The automatic session is being written by the main line; the suite stays runnable before it lands.
let autoModule = null;
let autoLoadError = null;
try { autoModule = await import('../core/auto-scroll-session.mjs'); }
catch (error) { autoLoadError = error; }

const skipAuto = autoModule ? false : 'core/auto-scroll-session.mjs 尚未提供（主线实现中）';

function expectedHeightOf(scene) { return scene.top + scene.documentRows + scene.bottom; }

function composedOf(result) {
  if (!result) return undefined;
  if (result.output && result.output.data) return result.output;
  if (result.data) return result;
  return undefined;
}

function runOld(scene) {
  const session = createScrollSession(scene.seedFrame);
  feedSession(session, scene);
  return session.finish();
}

function runAuto(scene, options = {}) {
  const session = autoModule.createAutoScrollSession(scene.seedFrame, options);
  feedSession(session, scene);
  return session.finish();
}

const scenes = {
  none: createScene({ top: 0, bottom: 0 }),
  top: createScene({ top: 32, bottom: 0 }),
  bottom: createScene({ top: 0, bottom: 48 }),
  both: createScene({ top: 32, bottom: 48 }),
  // Screen-fixed ball, scroll step 16 > ball diameter 12: every document row passes under it once.
  ballScreen: createScene({ top: 0, bottom: 0, ball: 'screen', ballRadius: 6 }),
  // Screen-fixed ball, total scroll 8 < ball diameter 16: the same rows stay covered in every frame.
  ballStuck: createScene({ top: 0, bottom: 0, ball: 'screen', ballRadius: 8, offsets: [0, 2, 4, 6, 8] }),
  periodic: createScene({ top: 0, bottom: 0, periodic: true, periodicPeriod: 24 }),
  multi: createScene({ top: 0, bottom: 0, regions: 2, regionSkew: 8 })
};

// ---------------------------------------------------------------- fixture self-checks

test('fixture: 尺寸与 expected 由文档唯一决定', () => {
  for (const name of ['none', 'top', 'bottom', 'both', 'ballScreen']) {
    const scene = scenes[name];
    assert.equal(scene.seedFrame.width, WIDTH);
    assert.equal(scene.seedFrame.height, scene.top + BODY_HEIGHT + scene.bottom);
    assert.equal(scene.expected.height, expectedHeightOf(scene));
    assert.equal(scene.expected.width, WIDTH);
    assert.equal(scene.expectedHeight, scene.top + scene.documentRows + scene.bottom);
    assert.equal(scene.offsets.length, OFFSETS.length);
  }
});

test('fixture: expected 的顶栏取自种子帧、正文取自文档、底栏取自末帧', () => {
  for (const name of ['none', 'top', 'bottom', 'both']) {
    const scene = scenes[name];
    const expected = scene.expected;
    for (let y = 0; y < scene.top; y++) {
      for (let x = 0; x < WIDTH; x++) {
        const from = (y * WIDTH + x) * 4, to = (y * WIDTH + x) * 4;
        assert.deepEqual(Array.from(expected.data.slice(to, to + 4)), Array.from(scene.seedFrame.data.slice(from, from + 4)), `${name} 顶栏像素`);
      }
    }
    for (let row = 0; row < scene.documentRows; row++) {
      for (let x = 0; x < WIDTH; x++) {
        const from = (row * WIDTH + x) * 4, to = ((scene.top + row) * WIDTH + x) * 4;
        assert.deepEqual(Array.from(expected.data.slice(to, to + 4)), Array.from(scene.document.data.slice(from, from + 4)), `${name} 正文像素`);
      }
    }
    for (let row = 0; row < scene.bottom; row++) {
      for (let x = 0; x < WIDTH; x++) {
        const from = ((scene.height - scene.bottom + row) * WIDTH + x) * 4;
        const to = ((scene.top + scene.documentRows + row) * WIDTH + x) * 4;
        assert.deepEqual(Array.from(expected.data.slice(to, to + 4)), Array.from(scene.lastFrame.data.slice(from, from + 4)), `${name} 底栏像素`);
      }
    }
  }
});

test('fixture: 正文有横向纹理，帧随滚动真的变化', () => {
  const scene = scenes.none;
  for (let index = 1; index < scene.frames.length; index++) {
    assert.ok(countDifferentPixels(scene.frames[0].image, scene.frames[index].image) > 0, `第 ${index} 帧必须与首帧不同`);
  }
  let textured = 0;
  for (let row = 0; row < scene.documentRows; row++) {
    const values = new Set();
    for (let x = 0; x < WIDTH; x++) values.add(scene.document.data[(row * WIDTH + x) * 4]);
    if (values.size > 1) textured++;
  }
  assert.ok(textured > scene.documentRows * 0.8, '多数正文行必须带有横向细节');
});

test('fixture: 步长大于球径时每行正文都有干净来源', () => {
  const scene = scenes.ballScreen;
  const clean = new Uint8Array(scene.documentRows);
  for (const frame of scene.frames) {
    for (let row = 0; row < scene.documentRows; row++) {
      const screenRow = scene.top + row - frame.offset;
      if (screenRow < scene.top || screenRow >= scene.top + BODY_HEIGHT) continue;
      let same = true;
      for (let x = 0; x < WIDTH; x++) {
        const from = (row * WIDTH + x) * 4, to = (screenRow * WIDTH + x) * 4;
        if (frame.image.data[to] !== scene.document.data[from] ||
            frame.image.data[to + 1] !== scene.document.data[from + 1] ||
            frame.image.data[to + 2] !== scene.document.data[from + 2]) { same = false; break; }
      }
      if (same) clean[row] = 1;
    }
  }
  let missing = 0;
  for (let row = 0; row < scene.documentRows; row++) if (!clean[row]) missing++;
  assert.equal(missing, 0, '每一行正文都必须在至少一帧里未被浮球遮挡');
  assert.equal(scene.options.ballRadius * 2 + 1, 13);
  assert.ok(scene.offsets[1] - scene.offsets[0] > scene.options.ballRadius * 2 + 1, '滚动步长必须大于球占的行数');
});

test('fixture: 步长小于球径时同一批正文行始终被遮，手算覆盖成立', () => {
  const scene = scenes.ballStuck;
  const radius = scene.options.ballRadius;
  const span = radius * 2 + 1; // 圆形覆盖的屏幕行数（含首尾两行）
  const totalShift = scene.offsets[scene.offsets.length - 1] - scene.offsets[0];
  assert.ok(totalShift < span, '总位移必须小于球占的行数');
  // 手算：每帧覆盖 [k+offset, k+offset+span)，交集长度 = span - 总位移。
  const intersection = [];
  for (let row = 0; row < scene.documentRows; row++) {
    const coveredEverywhere = scene.frames.every((_, index) => ballCoveredRows(scene, index).includes(row));
    if (coveredEverywhere) intersection.push(row);
  }
  assert.equal(intersection.length, span - totalShift, '始终被遮的行数必须等于球占行数减总位移');
  assert.ok(intersection.length > 0, '必须存在始终被遮的行');
  // 这些行在任何一帧里都没有干净来源：球心列上的像素必须是球的不透明颜色。
  for (const row of intersection) {
    for (const frame of scene.frames) {
      const screenRow = scene.top + row - frame.offset;
      assert.ok(screenRow >= scene.top && screenRow < scene.top + BODY_HEIGHT, '被遮行必须落在正文区');
      const index = (screenRow * WIDTH + scene.options.ballCenterX) * 4;
      assert.deepEqual(Array.from(frame.image.data.slice(index, index + 3)), scene.options.ballColor,
        `第 ${row} 行在第 ${frame.offset} 帧必须被球覆盖`);
    }
  }
});

test('fixture: 周期文档的帧完全相同（歧义前提成立）', () => {
  const scene = createScene({ top: 0, bottom: 0, periodic: true, periodicPeriod: 16 });
  for (let index = 1; index < scene.frames.length; index++) {
    assert.equal(countDifferentPixels(scene.frames[0].image, scene.frames[index].image), 0, '周期相同的两帧必须逐像素一致');
  }
});

test('fixture: 多滚动区没有单一 expected，且同帧相邻两段位移不同', () => {
  const scene = scenes.multi;
  assert.equal(scene.expected, null);
  assert.ok(expectedHeightOf(scene) > 0);
  const regionWidth = Math.floor(WIDTH / scene.options.regions);
  for (const frame of scene.frames) {
    const leftOffset = frame.offset * 1 + scene.options.regionSkew * 0;
    const rightOffset = frame.offset * 2 + scene.options.regionSkew * 1;
    assert.notEqual(leftOffset, rightOffset, '相邻两段的位移必须不同');
    for (let row = 0; row < BODY_HEIGHT; row++) {
      for (let x = 0; x < regionWidth; x++) {
        const leftTo = ((scene.top + row) * WIDTH + x) * 4;
        const leftFrom = ((leftOffset + row) * WIDTH + x) * 4;
        assert.equal(frame.image.data[leftTo], scene.document.data[leftFrom], '左段必须等于文档第一段');
        const rightTo = ((scene.top + row) * WIDTH + regionWidth + x) * 4;
        const rightFrom = ((rightOffset + row) * WIDTH + x) * 4;
        assert.equal(frame.image.data[rightTo], scene.document.data[rightFrom], '右段必须等于文档第二段');
      }
    }
  }
});

// ------------------------------------------- baseline facts of the current createScrollSession

test('基线事实：旧会话在无固定栏与仅顶栏时逐像素正确', () => {
  for (const name of ['none', 'top']) {
    const scene = scenes[name];
    const out = runOld(scene);
    assert.equal(out.height, scene.expected.height, `${name} 输出高度`);
    assert.equal(countDifferentPixels(out, scene.expected), 0, `${name} 必须逐像素一致`);
  }
});

test('基线事实：旧会话遇到固定底栏完全不接长（事实记录，不是断言未来行为）', () => {
  for (const name of ['bottom', 'both']) {
    const scene = scenes[name];
    const out = runOld(scene);
    assert.equal(out.height, scene.height, `${name} 旧会话没有任何新增行`);
    assert.notEqual(out.height, scene.expected.height, `${name} 旧会话与完整长图高度不一致`);
  }
});

test('基线事实：旧会话把屏幕浮球烙进成图（事实记录）', () => {
  for (const name of ['ballScreen', 'ballStuck']) {
    const scene = scenes[name];
    const out = runOld(scene);
    assert.equal(out.height, scene.expected.height, `${name} 高度虽然对上了`);
    assert.ok(countDifferentPixels(out, scene.expected) > 0, `${name} 旧会话成图含有浮球像素`);
  }
});

test('基线事实：旧会话在周期图上不添乱，异速多滚动区上也不接长（事实记录）', () => {
  const periodic = runOld(scenes.periodic);
  assert.equal(periodic.height, scenes.periodic.height, '周期图不得新增行');
  const multi = runOld(scenes.multi);
  assert.equal(multi.height, scenes.multi.height, '异速多滚动区旧会话没有接上任何一行');
});

// ------------------------------------------------------------------ automatic session

test('自动会话：无固定栏时逐像素等于 expected', { skip: skipAuto }, () => {
  const scene = scenes.none;
  const result = runAuto(scene);
  const out = composedOf(result);
  assert.ok(out, 'finish 必须给出合成图像');
  assert.equal(out.height, scene.expected.height);
  assert.equal(firstDifference(out, scene.expected), null);
});

test('自动会话：仅顶栏时逐像素等于 expected', { skip: skipAuto }, () => {
  const scene = scenes.top;
  const out = composedOf(runAuto(scene));
  assert.equal(out.height, scene.expected.height);
  assert.equal(firstDifference(out, scene.expected), null);
});

test('自动会话：仅底栏时逐像素等于 expected', { skip: skipAuto }, () => {
  const scene = scenes.bottom;
  const out = composedOf(runAuto(scene));
  assert.equal(out.height, scene.expected.height);
  assert.equal(firstDifference(out, scene.expected), null);
});

test('自动会话：顶底都有固定栏时逐像素等于 expected', { skip: skipAuto }, () => {
  const scene = scenes.both;
  const out = composedOf(runAuto(scene));
  assert.equal(out.height, scene.expected.height);
  assert.equal(firstDifference(out, scene.expected), null);
});

test('自动会话：中间浮球末帧可补齐首屏与中段', { skip: skipAuto }, () => {
  const scene = scenes.ballScreen;
  const out = composedOf(runAuto(scene));
  assert.equal(out.height, scene.expected.height);
  assert.equal(countDifferentPixels(out, scene.expected), 0, '被遮挡的正文必须用其它帧补齐');
});

test('自动会话：始终遮挡且无干净来源时不得交完整长图', { skip: skipAuto }, () => {
  const scene = scenes.ballStuck;
  const result = runAuto(scene);
  assert.equal(result.complete, false, '没有干净来源时不能声称完整');
  assert.ok(Array.isArray(result.missingRanges) && result.missingRanges.length > 0, '必须报告缺失区间');
  const out = composedOf(result);
  assert.ok(!out || out.height <= scene.expected.height, '不得输出超过完整长图的内容');
});

test('自动会话：歧义周期图不得添出进度', { skip: skipAuto }, () => {
  const scene = createScene({ top: 0, bottom: 0, periodic: true, periodicPeriod: 16 });
  const result = runAuto(scene);
  const out = composedOf(result);
  assert.ok(!out || out.height === scene.height, '周期图不得新增行');
  assert.notEqual(result.complete, true, '周期图不得声称完整');
});

test('自动会话：异速多滚动区应暂停，不得冒充完整长图', { skip: skipAuto }, () => {
  const scene = scenes.multi;
  const result = runAuto(scene);
  const out = composedOf(result);
  assert.notEqual(result.complete, true, '多滚动区不得声称完整');
  assert.ok(!out || out.height < expectedHeightOf(scene), '多滚动区不得输出到完整长图的高度');
});

test('自动会话：模块缺失时整套自动用例明确跳过而不是误判通过', () => {
  if (autoModule) { assert.equal(autoLoadError, null); return; }
  assert.ok(autoLoadError, '未提供模块时必须留下可读的缺失原因');
  assert.match(String(autoLoadError.message || autoLoadError), /auto-scroll-session|Cannot find|ERR_MODULE_NOT_FOUND/i);
});
