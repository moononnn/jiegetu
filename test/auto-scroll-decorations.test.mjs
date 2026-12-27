// 试验检测清单：独立的固定装饰检测（core/fixed-deco.mjs）。
// 只报位置、不改像素；不算修复用的遮挡掩码。
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { createAutoScrollSession } from '../core/auto-scroll-session.mjs';
import { createFixedDecoDetector } from '../core/fixed-deco.mjs';
import { createScene } from './fixtures/auto-scenes.mjs';

function runScene(scene) {
  const session = createAutoScrollSession(scene.seedFrame);
  let at = 0;
  for (const frame of scene.frames) session.accept(frame.image, at += 50);
  return session.finish();
}

function assertValidDecorations(output) {
  assert.ok(Array.isArray(output.decorations), 'finish 必须带 decorations 清单');
  for (const rect of output.decorations) {
    for (const key of ['left', 'right', 'top', 'bottom']) assert.ok(Number.isInteger(rect[key]), `装饰 ${key} 必须是整数：${JSON.stringify(rect)}`);
    assert.ok(rect.right > rect.left && rect.bottom > rect.top, `装饰必须是正尺寸：${JSON.stringify(rect)}`);
    assert.ok(rect.left >= 0 && rect.right <= output.width, `装饰必须落在成图列内：${JSON.stringify(rect)}`);
    assert.ok(rect.top >= 0 && rect.bottom <= output.height, `装饰必须落在成图行内：${JSON.stringify(rect)}`);
  }
}

test('固定装饰检测清单：屏幕固定的显眼色块被认出，且不改输出像素', () => {
  const scene = createScene({ ball: 'screen', ballRadius: 8, ballCenterY: 120, offsets: [0, 16, 32, 48, 64] });
  const output = runScene(scene);
  assertValidDecorations(output);
  assert.equal(output.complete, true);
  assert.ok(output.decorations.length > 0, '屏幕固定的饱和色球应被认出');
  // 检测发生在攒够两次移动之后，成图行 = 帧的文档偏移 + 球的屏幕行。
  const box = output.decorations[0];
  assert.ok(box.top >= 64 + 104 && box.bottom <= 64 + 136, `装饰行应落在固定球那一带：${JSON.stringify(box)}`);
  assert.ok(box.left >= 4 && box.right <= 36, `装饰列应落在固定球那一带：${JSON.stringify(box)}`);
  assert.ok(box.bottom - box.top <= 24 && box.right - box.left <= 24, `装饰块应紧凑：${JSON.stringify(box)}`);
  // 检测只报位置：成图数据仍与干净文档逐字节一致。
  assert.deepEqual(output.data, scene.expected.data);
});

test('没有固定遮挡的干净场景：检测清单为空', () => {
  const output = runScene(createScene({ offsets: [0, 16, 32, 48, 64] }));
  assertValidDecorations(output);
  assert.deepEqual(output.decorations, []);
});

test('低饱和的浅色固定底纹不算装饰', () => {
  const scene = createScene({ offsets: [0, 16, 32, 48, 64, 80] });
  // 每帧同一屏幕位置刷一块浅色底纹（饱和度低、对比弱），与滚动内容不同。
  for (const frame of scene.frames) {
    for (let y = 130; y < 160; y++) for (let x = 24; x < 48; x++) {
      const i = (y * frame.image.width + x) * 4;
      frame.image.data[i] = 247; frame.image.data[i + 1] = 242; frame.image.data[i + 2] = 228;
    }
  }
  const output = runScene(scene);
  assertValidDecorations(output);
  assert.deepEqual(output.decorations, [], '淡底纹不该被当成固定装饰');
});

test('连续观察会给同一块装饰补上多个成图位置', () => {
  const scene = createScene({ ball: 'screen', ballRadius: 8, ballCenterY: 120, offsets: [0, 16, 32, 48, 64, 80, 96] });
  const output = runScene(scene);
  assertValidDecorations(output);
  const rows = new Set(output.decorations.map(box => box.top));
  assert.ok(rows.size >= 2, `滚动继续后应在多个成图行认出同一块：${JSON.stringify(output.decorations)}`);
  // 同一实例重复命中同一行不重复塞。
  assert.equal(new Set(output.decorations.map(box => `${box.left},${box.top},${box.right},${box.bottom}`)).size, output.decorations.length);
});

test('检测器接口：同屏幕坐标不动的显眼色块在两次移动后被认出', () => {
  const width = 64, height = 96;
  const make = shift => {
    const data = new Uint8ClampedArray(width * height * 4);
    for (let y = 0; y < height; y++) for (let x = 0; x < width; x++) {
      const i = (y * width + x) * 4;
      data[i] = (x * 7 + y * 13 + shift * 5) % 256; data[i + 1] = (x * 11 + shift * 3) % 256; data[i + 2] = (y * 17) % 256; data[i + 3] = 255;
    }
    // 屏幕固定的显眼色块
    for (let y = 44; y < 60; y++) for (let x = 24; x < 40; x++) {
      const i = (y * width + x) * 4;
      data[i] = 250; data[i + 1] = 40; data[i + 2] = 120;
    }
    return { width, height, data };
  };
  const detector = createFixedDecoDetector({ width, height });
  const layout = { top: 0, bottom: height };
  detector.observe(make(0), 0, layout);
  detector.observe(make(16), 16, layout);
  assert.deepEqual(detector.report(), [], '一次移动还不能下结论');
  detector.observe(make(32), 32, layout);
  const found = detector.report();
  assert.equal(found.length, 1, `两次移动后应认出 1 块：${JSON.stringify(found)}`);
  assert.ok(found[0].top > 32 && found[0].bottom < 32 + height);
  assert.ok(found[0].left >= 20 && found[0].right <= 44);
});
