'use strict';
// 一摞看大图窗：用最小 DOM 桩跑页面脚本的打开、缩放、拖动、Esc/右上角叉叉关窗与拖动后不误关。
const { test } = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');

class ClassList {
  constructor() { this.set = new Set(); }
  add(...names) { names.forEach(name => this.set.add(name)); }
  remove(...names) { names.forEach(name => this.set.delete(name)); }
  toggle(name, force) {
    const on = force === undefined ? !this.set.has(name) : Boolean(force);
    if (on) this.set.add(name); else this.set.delete(name);
    return on;
  }
  contains(name) { return this.set.has(name); }
}

class FakeNode {
  constructor(id) {
    this.id = id;
    this.style = {};
    this.listeners = new Map();
    this.classList = new ClassList();
    this.hidden = false;
    this.textContent = '';
    this.offsetWidth = 0;
    this.offsetHeight = 0;
    this.onload = null;
    this.onerror = null;
  }
  addEventListener(type, fn) {
    if (!this.listeners.has(type)) this.listeners.set(type, []);
    this.listeners.get(type).push(fn);
  }
  fire(type, event = {}) {
    for (const fn of this.listeners.get(type) || []) {
      fn({ preventDefault() {}, stopPropagation() {}, target: this, ...event });
    }
  }
  removeAttribute(name) { delete this[name]; }
  getBoundingClientRect() { return { left: 0, top: 0, width: 1000, height: 600 }; }
  setPointerCapture() {}
}

function makeHarness({ imageWidth = 2000, imageHeight = 1000 } = {}) {
  const ids = ['close', 'stage', 'image', 'hint', 'meta', 'zoomOut', 'zoomReset', 'zoomIn'];
  const nodes = Object.fromEntries(ids.map(id => [id, new FakeNode(id)]));
  nodes.image.offsetWidth = imageWidth;
  nodes.image.offsetHeight = imageHeight;
  const calls = { close: 0 };
  const windowListeners = new Map();
  let onOpen = null;
  const window = {
    stashPreview: {
      onOpen(callback) { onOpen = callback; },
      close() { calls.close += 1; return Promise.resolve({ ok: true }); },
    },
    addEventListener(type, fn) { windowListeners.set(type, fn); },
  };
  const document = { querySelector: selector => nodes[selector.replace(/^#/, '')] || null };
  const context = { window, document, Promise, Number, Array, String, Math, Date, JSON };
  vm.runInNewContext(fs.readFileSync(path.join(__dirname, '../renderer/stash-preview.js'), 'utf8'), context, { filename: 'stash-preview.js' });
  return { nodes, calls, emitOpen: payload => onOpen(payload), windowListeners };
}

test('看大图：收到图片地址后显示尺寸与图，点右上角叉叉关掉', async () => {
  const h = makeHarness();
  h.emitOpen({ dataUrl: 'data:image/png;base64,AAA', width: 800, height: 600 });
  assert.equal(h.nodes.meta.textContent, '800 × 600');
  assert.equal(h.nodes.image.src, 'data:image/png;base64,AAA');
  assert.equal(h.nodes.image.classList.contains('loading'), true);
  assert.equal(h.nodes.hint.hidden, false);
  h.nodes.image.onload();
  assert.equal(h.nodes.image.classList.contains('loading'), false);
  assert.equal(h.nodes.hint.hidden, true);
  h.nodes.close.fire('click');
  await Promise.resolve();
  assert.equal(h.calls.close, 1);
});

test('看大图：点图片与空白都不误关；Esc 和右上角叉叉都能关', async () => {
  const h = makeHarness();
  h.emitOpen({ dataUrl: 'data:image/png;base64,AAA', width: 800, height: 600 });
  h.nodes.stage.fire('click', { target: h.nodes.image });
  h.nodes.stage.fire('click', { target: h.nodes.stage });
  await Promise.resolve();
  assert.equal(h.calls.close, 0, '小窗里点图片或空白不该关窗');
  h.windowListeners.get('keydown')({ key: 'Escape', preventDefault() {} });
  await Promise.resolve();
  assert.equal(h.calls.close, 1, 'Esc 应关');

  h.emitOpen({ dataUrl: 'data:image/png;base64,BBB', width: 640, height: 480 });
  h.nodes.close.fire('click');
  await Promise.resolve();
  assert.equal(h.calls.close, 2, '右上角叉叉应关');
});

test('看大图：滚轮缩放以指针为中心，双击切回适应；放大后可拖动且拖完那下不误关窗', async () => {
  const h = makeHarness();
  h.emitOpen({ dataUrl: 'data:image/png;base64,AAA', width: 2000, height: 1000 });
  h.nodes.image.onload();
  // 初始整张图能放下（2000×1000 大于舞台）→ 可拖动。
  assert.equal(h.nodes.stage.classList.contains('pannable'), true);

  h.nodes.stage.fire('pointerdown', { button: 0, clientX: 500, clientY: 300, pointerId: 1 });
  h.nodes.stage.fire('pointermove', { clientX: 600, clientY: 330 });
  assert.match(h.nodes.image.style.transform, /translate\(100px, 30px\) scale\(1\)/);
  h.nodes.stage.fire('pointerup');
  h.nodes.stage.fire('click', { target: h.nodes.stage });
  await Promise.resolve();
  assert.equal(h.calls.close, 0, '拖完松手那下 click 不该当点空白关窗');

  // 滚轮放大后，倍率文案跟着变；双击先回适应。
  h.nodes.stage.fire('wheel', { deltaY: -1, clientX: 500, clientY: 300 });
  assert.match(h.nodes.image.style.transform, /scale\(1\.18\)/);
  assert.equal(h.nodes.zoomReset.textContent, '118%');
  h.nodes.stage.fire('dblclick', { clientX: 500, clientY: 300 });
  assert.equal(h.nodes.zoomReset.textContent, '适应');
  assert.equal(h.nodes.image.style.transform.includes('scale(1)'), true);

  // 按钮缩小/放大同样生效。
  h.nodes.zoomIn.fire('click');
  assert.equal(h.nodes.zoomReset.textContent, '118%');
  h.nodes.zoomOut.fire('click');
  assert.equal(h.nodes.zoomReset.textContent, '适应');
});

test('看大图页：DOM 与样式是纸色小窗，只有右上角叉叉、尺寸/缩放栏与标题行拖动', () => {
  const html = fs.readFileSync(path.join(__dirname, '../renderer/stash-preview.html'), 'utf8');
  assert.match(html, /id="close"/);
  assert.doesNotMatch(html, /id="back"/);
  assert.doesNotMatch(html, /返回一摞/);
  assert.match(html, /id="stage"/);
  assert.match(html, /id="image"/);
  assert.match(html, /id="zoomOut"[\s\S]*id="zoomReset"[\s\S]*id="zoomIn"/);
  assert.match(html, /src="stash-preview\.js" defer/);
  assert.match(html, /href="theme\.css"/);
  const css = fs.readFileSync(path.join(__dirname, '../renderer/stash-preview.css'), 'utf8');
  assert.match(html, /<link rel="stylesheet" href="ui\.css">/, '先引共享视觉基础');
  assert.match(html, /<body data-ui="stash-preview">/, '显式声明接入');
  assert.match(css, /#viewer\{[^}]*background:var\(--ui-paper\)[^}]*border-radius:var\(--ui-r-1\)/, '窗面走纸色令牌与 14px 面板圆角');
  assert.match(css, /\.viewer-head\{[^}]*height:44px[^}]*justify-content:flex-end[^}]*--app-region:drag/);
  assert.match(css, /#close\{[^}]*width:30px;height:30px/);
  assert.match(html, /id="close"[^>]*>\s*<svg[^>]*><path d="M5\.5 5\.5l9 9M14\.5 5\.5l-9 9"\/><\/svg>/, '关闭按钮用线性叉图标');
  assert.match(css, /\.viewer-bar\{[^}]*height:40px/);
  assert.match(css, /\.image\.loading\{visibility:hidden\}/);
  assert.match(css, /\.stage\.pannable\{cursor:grab\}/);
  assert.match(css, /\.tools button\{[^}]*border:0;border-radius:var\(--ui-r-3\)/, '缩放三颗合成一组幽灵按钮，不各画边框');
});
