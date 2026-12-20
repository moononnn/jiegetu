'use strict';
// 自绘悬停气泡：title 转 data-tip、延迟显示、定位不越界、移开收起；页面都接上了样式与脚本。
const { test } = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');

function harness() {
  const docListeners = {};
  const winListeners = {};
  const timers = new Map();
  let nextTimer = 1;
  const created = [];
  const body = {
    children: [],
    appendChild(node) { node.isConnected = true; this.children.push(node); return node; }
  };
  function makeEl() {
    return {
      nodeType: 1, isConnected: false, style: {}, dataset: {}, attrs: {}, textContent: '',
      offsetWidth: 120, offsetHeight: 30,
      setAttribute(name, value) { this.attrs[name] = String(value); },
      getAttribute(name) { return Object.prototype.hasOwnProperty.call(this.attrs, name) ? this.attrs[name] : null; },
      removeAttribute(name) { delete this.attrs[name]; },
      matches() { return true; },
      closest() { return this; },
      contains() { return false; },
      getBoundingClientRect() { return { left: 50, top: 100, right: 110, bottom: 130, width: 60, height: 30 }; }
    };
  }
  const document = {
    body,
    documentElement: { clientWidth: 1000, clientHeight: 700 },
    addEventListener(type, fn) { (docListeners[type] ||= []).push(fn); },
    createElement() { const node = makeEl(); created.push(node); return node; }
  };
  const window = {
    innerWidth: 1000, innerHeight: 700,
    addEventListener(type, fn) { (winListeners[type] ||= []).push(fn); }
  };
  vm.runInNewContext(fs.readFileSync(path.join(__dirname, '../renderer/tooltip.js'), 'utf8'), {
    window, document,
    requestAnimationFrame: fn => fn(),
    setTimeout(fn) { const id = nextTimer++; timers.set(id, fn); return id; },
    clearTimeout(id) { timers.delete(id); }
  });
  const fire = (type, event) => { for (const fn of docListeners[type] || []) fn(event); };
  const flush = () => { for (const [id, fn] of [...timers]) { timers.delete(id); fn(); } };
  const target = title => {
    const el = makeEl();
    el.isConnected = true;
    if (title !== undefined) el.setAttribute('title', title);
    return el;
  };
  return { created, fire, flush, target, body, winListeners, window };
}

test('悬停气泡：第一次悬停把 title 挪到 data-tip，等延迟后显示并定位在元素下方', () => {
  const h = harness();
  const el = h.target('把这张摞进这一摞，接着截下一张');
  h.fire('pointerover', { target: el });
  assert.equal(el.getAttribute('title'), null, 'title 摘掉后不会再弹原生提示');
  assert.equal(el.getAttribute('data-tip'), '把这张摞进这一摞，接着截下一张');
  assert.equal(h.created.length, 0, '延迟没到前连气泡都不挂');
  h.flush();
  const tip = h.created[0];
  assert.equal(tip.id, 'app-tooltip');
  assert.equal(tip.textContent, '把这张摞进这一摞，接着截下一张');
  assert.equal(tip.dataset.show, 'true');
  assert.equal(tip.dataset.side, 'below');
  assert.equal(tip.style.left, '20px');
  assert.equal(tip.style.top, '137px');

  h.fire('pointerout', { target: el, relatedTarget: null });
  assert.equal(tip.dataset.show, 'false');
});

test('悬停气泡：靠近屏幕底部时翻到元素上方，左右夹在视口里；按键盘 Esc 也收起', () => {
  const h = harness();
  const el = h.target('靠近底部的按钮');
  el.getBoundingClientRect = () => ({ left: 990, top: 660, right: 1050, bottom: 690, width: 60, height: 30 });
  h.fire('pointerover', { target: el });
  h.flush();
  const tip = h.created[0];
  assert.equal(tip.dataset.side, 'above');
  assert.equal(Number.parseInt(tip.style.left, 10) <= 1000 - 120 - 8, true, '右侧不越界');
  assert.equal(Number.parseInt(tip.style.top, 10), 660 - 7 - 30);
  h.fire('keydown', { key: 'Escape' });
  assert.equal(tip.dataset.show, 'false');
});

test('悬停气泡：只有 data-tip 也能用；空标题不弹', () => {
  const h = harness();
  const el = h.target();
  el.setAttribute('data-tip', '本来就有说明');
  h.fire('pointerover', { target: el });
  h.flush();
  assert.equal(h.created[0].textContent, '本来就有说明');
  h.fire('pointerout', { target: el, relatedTarget: null });
  const blank = h.target('   ');
  h.fire('pointerover', { target: blank });
  assert.equal(blank.getAttribute('title'), null);
  assert.equal(h.created[0].dataset.show, 'false');
});

test('悬停气泡：上下都放不下时不出气泡，不盖住控件', () => {
  const h = harness();
  h.window.innerHeight = 44;
  const el = h.target('开始录制 GIF');
  el.getBoundingClientRect = () => ({ left: 20, top: 9, right: 70, bottom: 35, width: 50, height: 26 });
  h.fire('pointerover', { target: el });
  h.flush();
  const tip = h.created[0];
  assert.equal(tip.dataset.show, 'false', '下方越界、上方也放不下就不亮，免得盖住按钮');
});

test('悬停气泡：主要界面页都引入 tooltip.css 与 tooltip.js，且 tooltip.css 在 theme.css 之前', () => {
  const pages = ['index.html', 'selection.html', 'clipboard-history.html', 'gif-recorder.html', 'video-editor.html',
    'workspace.html', 'image-editor-window.html', 'stash-bar.html', 'stash-preview.html', 'tray-menu.html'];
  for (const page of pages) {
    const html = fs.readFileSync(path.join(__dirname, '../renderer', page), 'utf8');
    assert.match(html, /<link rel="stylesheet" href="tooltip\.css">/, `${page} 缺 tooltip.css`);
    assert.match(html, /<script src="tooltip\.js" defer><\/script>/, `${page} 缺 tooltip.js`);
    const tipCss = html.indexOf('tooltip.css');
    const themeCss = html.indexOf('href="theme.css"');
    if (themeCss >= 0) assert.ok(tipCss < themeCss, `${page} 的 tooltip.css 要排在 theme.css 前面`);
  }
});
