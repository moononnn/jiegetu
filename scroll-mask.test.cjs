'use strict';
const { test } = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');
const { outsideMask } = require('../core/coordinates.cjs');
const source = fs.readFileSync(path.join(__dirname, '../renderer/scroll-mask.js'), 'utf8');
function render(layout, styles = true) {
  const nodes = [], window = {};
  vm.runInNewContext(source, { window, URLSearchParams, location: { search: `?layout=${encodeURIComponent(JSON.stringify(layout))}` },
    innerWidth: 1000, innerHeight: 800,
    getComputedStyle: () => ({ position: styles ? 'fixed' : 'static' }),
    document: { createElement: () => ({ style: {} }), body: { replaceChildren: (...panels) => nodes.push(...panels) } } });
  return { ready: window.regionMaskReady, nodes };
}
test('范围提示只创建四个框外色块，不加载截图或绘制中间区域', () => {
  const regions = outsideMask({ x: 100, y: 100, width: 300, height: 400 }, { width: 1000, height: 800 }, { width: 1000, height: 800 });
  const h = render({ width: 1000, height: 800, regions });
  assert.equal(h.ready, true); assert.equal(h.nodes.length, 4);
  assert.deepEqual(h.nodes.map(n => JSON.parse(JSON.stringify(n.style))), regions.map(r => ({ left: `${r.x}px`, top: `${r.y}px`, width: `${r.width}px`, height: `${r.height}px` })));
  assert.ok(h.nodes.every(n => n.className === 'shade'));
  const css = fs.readFileSync(path.join(__dirname, '../renderer/scroll-mask.css'), 'utf8');
  assert.match(css, /background:transparent/); assert.match(css, /box-shadow:none/);
  assert.doesNotMatch(source, /drawImage|<img|data:image/);
});
for (const [name, layout, styles] of [
  ['窗口尺寸不符', { width: 999, height: 800, regions: [] }, true],
  ['矩形越界', { width: 1000, height: 800, regions: [{ x: 999, y: 0, width: 2, height: 2 }] }, true],
  ['坐标注入', { width: 1000, height: 800, regions: [{ x: '0;position:fixed', y: 0, width: 2, height: 2 }] }, true],
  ['样式未加载', { width: 1000, height: 800, regions: [{ x: 0, y: 0, width: 2, height: 2 }] }, false]
]) test(`${name}不确认就绪，交给主进程失败收回`, () => assert.equal(render(layout, styles).ready, false));
