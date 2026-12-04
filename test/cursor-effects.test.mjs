// 滚轮箭头：追踪程序给的是单调累计值，这里验「增量算对了、方向对了、连着滚并成一支、会过期、
// 旧版 helper 没有这两个字段也不炸」。光带与点击烟花不在这份测试范围里。
// 按键标签：验组合排序与去重、按住期间在画、松手 600ms 后消失。
import test from 'node:test';
import assert from 'node:assert/strict';
import { createCursorEffects, keyCaps, keyCombo, keyName } from '../renderer/cursor-effects.mjs';

const wait = ms => new Promise(resolve => setTimeout(resolve, ms));

function fakeContext() {
  const log = [];
  const stack = [];
  const ctx = {
    strokeStyle: '', fillStyle: '', lineWidth: 0, lineCap: '', lineJoin: '', globalAlpha: 1, log,
    shadowColor: '', shadowBlur: 0, shadowOffsetX: 0, shadowOffsetY: 0,
    canvas: { width: 800, height: 600 },
    tx: 0, ty: 0,
    save() { stack.push([ctx.tx, ctx.ty]); log.push(['save']); },
    restore() { const prev = stack.pop(); if (prev) { ctx.tx = prev[0]; ctx.ty = prev[1]; } log.push(['restore']); },
    translate(x, y) { ctx.tx += x; ctx.ty += y; log.push(['translate', x, y]); },
    rotate(angle) { log.push(['rotate', angle]); },
    beginPath() {}, moveTo() {}, lineTo() {}, arc() {}, closePath() {},
    measureText(text) { return { width: String(text).length * 8 }; },
    // 坐标记成绝对位置：胶带那段会先 translate 再写字，直接记 0,1 就没法验落点了。
    fillText(text, x, y) { log.push(['fillText', text, x + ctx.tx, y + ctx.ty]); },
    strokeText(text, x, y) { log.push(['strokeText', text, x + ctx.tx, y + ctx.ty]); },
    fill() { log.push(['fill']); },
    stroke() { log.push(['stroke', ctx.strokeStyle, ctx.lineWidth]); },
  };
  return ctx;
}

const strokesOf = (fx, now) => {
  const ctx = fakeContext();
  fx.paint(ctx, now);
  return ctx.log.filter(entry => entry[0] === 'stroke');
};

const rotationsOf = (fx, now) => {
  const ctx = fakeContext();
  fx.paint(ctx, now);
  return ctx.log.filter(entry => entry[0] === 'rotate').map(entry => entry[1]);
};

const isDarkEdge = style => /^rgba\(12,74,58,/.test(style);

const labelsOf = (fx, now) => {
  const ctx = fakeContext();
  fx.paint(ctx, now);
  // 现在每个键单独一颗键帽、各一次 fillText，键间那个「+」也是一次 fillText，先把它滤掉再拼回去。
  const caps = ctx.log.filter(entry => entry[0] === 'fillText').map(entry => entry[1]).filter(text => text !== '+');
  return caps.length ? [caps.join(' + ')] : [];
};

// 每支箭头只 rotate 一次（拖影与外光白芯都在同一坐标系里画），数 rotate 就是支数。
const arrowsOf = (fx, now) => rotationsOf(fx, now).length;

// 轨迹段：stroke 的样式就是取色的那个，线宽就是这一段的粗。
const widthsOf = strokes => strokes.map(entry => entry[2]);

// ---- 拖动变色 ----

test('按住左键拖动换成紫色并加粗，松开回到淡青绿', async () => {
  let now = 6000;
  let state = { x: 100, y: 100, visible: true };
  const fx = createCursorEffects({ pull: () => state, map: (x, y) => [x, y], deps: { clock: () => now } });
  try {
    // 空手先走一段：原来的淡青绿，粗细也保持原样。
    await wait(45);
    now += 40; state = { ...state, x: 140 };
    await wait(45);
    const bare = strokesOf(fx, now).filter(entry => /^rgba\(95,174,134,/.test(entry[1]));
    assert.ok(bare.length > 0, '空手还是原来那支淡青绿');
    const bareWidth = Math.max(...widthsOf(bare));

    // 按下左键继续拖：颜色换成点击粒子那一族的饱和青绿，线宽一起乘上来。
    now += 40; state = { ...state, x: 180, left: true };
    await wait(45);
    now += 40; state = { ...state, x: 220 };
    await wait(45);
    const dragging = strokesOf(fx, now).filter(entry => /^rgba\(139,92,246,/.test(entry[1]));
    assert.ok(dragging.length > 0, '左键拖动要换成紫');
    assert.ok(Math.max(...widthsOf(dragging)) > bareWidth * 1.15, '拖动要比游走粗一截才算读得出来');

    // 松开：新生成的段回到淡青绿，旧的那截橙/绿段让它自己淡掉。
    now += 40; state = { ...state, x: 260, left: false };
    await wait(45);
    now += 40; state = { ...state, x: 300 };
    await wait(45);
    assert.ok(strokesOf(fx, now).some(entry => /^rgba\(95,174,134,/.test(entry[1])), '松手后回到淡青绿');
  } finally {
    fx.stop();
  }
});

test('右键拖动是朱砂，跟左键分得开；没有按键字段时不出拖动色', async () => {
  let now = 7000;
  let state = { x: 100, y: 100, visible: true };
  const fx = createCursorEffects({ pull: () => state, map: (x, y) => [x, y], deps: { clock: () => now } });
  try {
    await wait(45);
    now += 40; state = { ...state, x: 140, right: true };
    await wait(45);
    now += 40; state = { ...state, x: 180 };
    await wait(45);
    const strokes = strokesOf(fx, now);
    assert.ok(strokes.some(entry => /^rgba\(217,62,43,/.test(entry[1])), '右键拖动是朱砂');
    assert.ok(!strokes.some(entry => /^rgba\(139,92,246,/.test(entry[1])), '不能同时冒出左键色');
  } finally {
    fx.stop();
  }
  // 旧版追踪程序只给 x/y/visible：没有按键字段就不该凭空上色。
  let plain = 8000;
  const old = { x: 50, y: 50, visible: true };
  const fx2 = createCursorEffects({ pull: () => old, map: (x, y) => [x, y], deps: { clock: () => plain } });
  try {
    await wait(45);
    plain += 40; old.x = 90;
    await wait(45);
    plain += 40; old.x = 130;
    await wait(45);
    const strokes = strokesOf(fx2, plain);
    assert.ok(strokes.length > 0, '轨迹还在');
    assert.ok(!strokes.some(entry => /^rgba\(217,62,43,|^rgba\(139,92,246,/.test(entry[1])), '没有按键就不上拖动色');
  } finally {
    fx2.stop();
  }
});

test('向下滚一格出一支朝下的箭头，连着再滚并成同一支', async () => {
  let now = 1000;
  let state = { x: 200, y: 200, visible: true, wheelV: 0, wheelH: 0 };
  const fx = createCursorEffects({ pull: () => state, map: (x, y) => [x, y], deps: { clock: () => now } });
  try {
    await wait(45);
    assert.equal(arrowsOf(fx, now), 0, '第一拍只记基准，不该出箭头');
    now += 100;
    state = { ...state, wheelV: -120 };          // 向下滚一格
    await wait(45);
    assert.equal(arrowsOf(fx, now), 1);
    now += 60;
    state = { ...state, wheelV: -240 };          // 280ms 内同方向再滚一格
    await wait(45);
    assert.equal(arrowsOf(fx, now), 1, '同方向连着滚要并成一支，不能刷出两支');
    const rotations = rotationsOf(fx, now);
    assert.equal(rotations.length, 1);
    assert.ok(Math.abs(rotations[0] - Math.PI) < 1e-9, '向下滚箭头要朝下');
    const strokes = strokesOf(fx, now);
    assert.ok(strokes.some(entry => /^rgba\(95,174,134,/.test(entry[1])), '青绿是该有的底色');
    assert.ok(strokes.some(entry => isDarkEdge(entry[1])), '浅色底上要靠深墨绿描边把轮廓拉开');
  } finally {
    fx.stop();
  }
});

test('反方向立刻另起一支，横向滚轮也算', async () => {
  let now = 2000;
  let state = { x: 120, y: 90, visible: true, wheelV: 0, wheelH: 0 };
  const fx = createCursorEffects({ pull: () => state, map: (x, y) => [x, y], deps: { clock: () => now } });
  try {
    await wait(45);
    now += 80; state = { ...state, wheelV: -120 };            // 向下一格
    await wait(45);
    now += 80; state = { ...state, wheelV: 0 };               // 反方向回去
    await wait(45);
    assert.equal(arrowsOf(fx, now), 2, '换方向要新开一支');
    const rotations = rotationsOf(fx, now);
    assert.ok(Math.abs(rotations[1]) < 1e-9, '向上滚箭头要朝上');
    now += 80; state = { ...state, wheelH: 120 };             // 横向向右一格
    await wait(45);
    assert.equal(arrowsOf(fx, now), 3);
    const after = rotationsOf(fx, now);
    assert.ok(Math.abs(after[2] - Math.PI / 2) < 1e-9, '横向箭头要转向右');
  } finally {
    fx.stop();
  }
});

test('箭头过了寿命就自己消失', async () => {
  let now = 3000;
  let state = { x: 50, y: 50, visible: true, wheelV: 0, wheelH: 0 };
  const fx = createCursorEffects({ pull: () => state, map: (x, y) => [x, y], deps: { clock: () => now } });
  try {
    await wait(45);
    now += 50; state = { ...state, wheelV: -120 };
    await wait(45);
    assert.equal(arrowsOf(fx, now), 1);
    assert.equal(arrowsOf(fx, now + 760), 0, '700ms 之后不该还画着');
  } finally {
    fx.stop();
  }
});

test('旧版追踪程序没有滚轮字段：不报错也不出箭头', async () => {
  let now = 4000;
  let state = { x: 30, y: 30, visible: true };     // 只有 x y visible，跟老 helper 一样
  const fx = createCursorEffects({ pull: () => state, map: (x, y) => [x, y], deps: { clock: () => now } });
  try {
    await wait(45);
    now += 100;
    await wait(45);
    assert.equal(arrowsOf(fx, now), 0);
    const ctx = fakeContext();
    assert.doesNotThrow(() => fx.paint(ctx, now));
    assert.deepEqual(labelsOf(fx, now), [], '没有按键列时也不该凭空画出标签');
  } finally {
    fx.stop();
  }
});

// ---- 按键标签 ----

test('按键组合：修饰键在前按固定次序，同键去重，怪键不显示', () => {
  assert.equal(keyCombo([0x53, 0x11]), 'Ctrl + S', '修饰键要提到前面');  assert.equal(keyCombo([0x53, 0x10, 0x11]), 'Ctrl + Shift + S');
  assert.equal(keyCombo([0xa0, 0x10, 0x53]), 'Shift + S', '左右 Shift 同时按只算一次');
  assert.equal(keyCombo([0x11, 0xa3, 0x53]), 'Ctrl + S', '左右 Ctrl 同理');
  assert.equal(keyCombo([0x11, 0x53, 0x45, 0x52, 0x44, 0x46]), 'Ctrl + S + E + R + …', '太长就折');
  assert.equal(keyCombo([0x0f]), '', '不认识的键宁可空着');
  assert.equal(keyCombo([]), '');
  assert.equal(keyCombo(undefined), '');
  assert.equal(keyName(0x41), 'A');
  assert.equal(keyName(0x0d), 'Enter');
  assert.equal(keyName(0x1b), 'Esc');
  assert.equal(keyName(0x7a), 'F11');
  assert.equal(keyName(0x61), 'Num 1');
  assert.equal(keyName(0x25), '←');
  assert.equal(keyName(0x0f), '');
});

test('键帽分得出修饰键与普通键，太长折成省略号', () => {
  assert.deepEqual(keyCaps([0x53, 0x11]), [{ name: 'Ctrl', mod: true }, { name: 'S', mod: false }]);
  assert.deepEqual(keyCaps([0x10, 0x11, 0x0d]), [{ name: 'Ctrl', mod: true }, { name: 'Shift', mod: true }, { name: 'Enter', mod: false }]);
  const long = keyCaps([0x11, 0x53, 0x45, 0x52, 0x44, 0x46]);
  assert.equal(long.length, 5, '四个键帽加一个省略号');
  assert.equal(long[4].name, '…');
  assert.deepEqual(keyCaps([]), []);
});

test('按住时标签出现在指针处，松手 600ms 后消失', async () => {
  let now = 5000;
  let state = { x: 120, y: 80, visible: true, keys: { seq: 1, held: [0x11, 0x53] } };
  const fx = createCursorEffects({ pull: () => state, map: (x, y) => [x, y], deps: { clock: () => now } });
  try {
    await wait(45);
    assert.deepEqual(labelsOf(fx, now), ['Ctrl + S']);
    const ctx = fakeContext();
    fx.paint(ctx, now);
    const placed = ctx.log.filter(entry => entry[0] === 'fillText')[0];
    assert.ok(placed[2] > 120 && placed[3] > 80, '标签落在指针右下方');
    // 同一个键按住不放：光标挪开也不该让标签跟着跑。
    now += 300; state = { ...state, x: 400, y: 300 };
    await wait(45);
    const ctx2 = fakeContext();
    fx.paint(ctx2, now);
    const moved = ctx2.log.filter(entry => entry[0] === 'fillText')[0];
    assert.equal(moved[2], placed[2], '位置钉在按下那一拍');
    // 松手：立刻消失太干，先留一会儿再淡掉。
    now += 200; state = { ...state, keys: { seq: 2, held: [] } };
    await wait(45);
    assert.deepEqual(labelsOf(fx, now), ['Ctrl + S'], '松手后还留着');
    now += 900;
    assert.deepEqual(labelsOf(fx, now), [], '到点就该没了');
  } finally {
    fx.stop();
  }
});
