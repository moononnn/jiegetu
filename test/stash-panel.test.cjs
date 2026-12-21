'use strict';
// 一摞快捷面板：不启浏览器，用最小 DOM 桩跑页面脚本的勾选、编辑、粘贴、清空两步与 Esc。
const { test } = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');

const tick = () => new Promise(resolve => setImmediate(resolve));

class FakeNode {
  constructor(tag) {
    this.tagName = tag.toUpperCase();
    this.children = [];
    this.attributes = {};
    this.dataset = {};
    this.style = {};
    this.listeners = new Map();
    this.hidden = false;
    this.disabled = false;
    this.textContent = '';
    this.className = '';
    this.classList = { add() {}, remove() {}, toggle() {} };
    this.isFragment = tag === '#fragment';
  }
  setAttribute(key, value) { this.attributes[key] = String(value); this[key] = key === 'hidden' ? true : String(value); }
  getAttribute(key) { return Object.prototype.hasOwnProperty.call(this.attributes, key) ? this.attributes[key] : null; }
  appendChild(child) {
    if (child && child.isFragment) { for (const part of child.children) this.children.push(part); return child; }
    this.children.push(child);
    return child;
  }
  replaceChildren(...nodes) { this.children = []; for (const node of nodes) this.appendChild(node); }
  addEventListener(type, fn) { this.listeners.set(type, fn); }
  async click(event = {}) {
    if (this.disabled) return;
    const handler = this.listeners.get('click');
    if (!handler) return;
    let stopped = false;
    await handler({ stopPropagation() { stopped = true; }, preventDefault() {}, ...event });
    return stopped;
  }
  async keydown(key) {
    const handler = this.listeners.get('keydown');
    if (handler) await handler({ key, preventDefault() {}, stopPropagation() {} });
  }
}

function makeHarness() {
  const ids = ['cards', 'summary', 'paste', 'latest', 'cancel', 'clear', 'holdoff'];
  const nodes = Object.fromEntries(ids.map(id => [id, new FakeNode(id === 'cards' ? 'section' : 'button')]));
  nodes.latest.hidden = true;
  const calls = { toggle: [], edit: [], view: [], send: 0, sendLatest: 0, cancel: 0, clear: 0, holdOff: 0 };
  let emitState = null;
  const windowListeners = new Map();
  const window = {
    stashBar: {
      onState(callback) { emitState = callback; },
      state: () => Promise.resolve({ count: 0, selected: 0, items: [] }),
      toggle: id => { calls.toggle.push(id); return Promise.resolve({ ok: true }); },
      edit: id => { calls.edit.push(id); return Promise.resolve({ ok: true }); },
      view: id => { calls.view.push(id); return Promise.resolve({ ok: true }); },
      send: () => { calls.send += 1; return Promise.resolve({ ok: true, pasted: true }); },
      sendLatest: () => { calls.sendLatest += 1; return Promise.resolve({ ok: true, pasted: true }); },
      cancel: () => { calls.cancel += 1; return Promise.resolve({ ok: true }); },
      clear: () => { calls.clear += 1; return Promise.resolve({ ok: true }); },
      holdOff: () => { calls.holdOff += 1; return Promise.resolve({ ok: true }); },
    },
    addEventListener(type, fn) { windowListeners.set(type, fn); },
  };
  const document = {
    querySelector: selector => nodes[selector.replace(/^#/, '')] || null,
    createElement: tag => new FakeNode(tag),
    createDocumentFragment: () => new FakeNode('#fragment'),
  };
  const timers = [];
  const context = {
    window, document, Promise, Number, Array, Map, String, Math, JSON,
    setTimeout(fn, ms) { timers.push(fn); return timers.length; },
    clearTimeout() {},
  };
  vm.runInNewContext(fs.readFileSync(path.join(__dirname, '../renderer/stash-bar.js'), 'utf8'), context, { filename: 'stash-bar.js' });
  return { nodes, calls, emitState, windowListeners, timers };
}

const twoTextCards = {
  count: 2,
  selected: 2,
  busy: false,
  items: [
    { id: 11, kind: 'text', selected: true, preview: '第一段' },
    { id: 12, kind: 'image', selected: true, preview: '', thumb: 'data:image/png;base64,AAA', width: 24, height: 16 },
  ],
};

test('一摞面板：默认全勾，卡片可按 ID 勾选；图片卡有独立编辑与看大图，文字卡点一下进入编辑，勾选框单独切换', async () => {
  const h = makeHarness();
  await tick();
  h.emitState(twoTextCards);
  assert.equal(h.nodes.summary.textContent, '这一摞 · 2 项');
  assert.equal(h.nodes.paste.textContent, '粘贴 2 项');
  assert.equal(h.nodes.paste.disabled, false);
  assert.equal(h.nodes.latest.hidden, false);
  assert.equal(h.nodes.cards.children.length, 2);
  const [textCard, imageCard] = h.nodes.cards.children;
  assert.equal(textCard.getAttribute('aria-pressed'), 'true');
  assert.equal(textCard.children.find(node => node.className === 'text-preview').textContent, '第一段');
  assert.equal(textCard.title, '点一下编辑这段文字');
  assert.match(textCard.getAttribute('aria-label'), /点一下编辑这段文字/);
  assert.ok(imageCard.children.find(node => node.className.includes('thumb')), '图片卡应有缩略图');
  const edit = imageCard.children.find(node => node.className === 'edit');
  assert.ok(edit, '图片卡应带编辑按钮');
  assert.equal(await edit.click(), true, '点编辑不应冒泡成勾选切换');
  assert.deepEqual(h.calls.edit, [12]);
  assert.deepEqual(h.calls.toggle, []);
  const thumb = imageCard.children.find(node => node.className.includes('thumb'));
  const imageCheck = imageCard.children.find(node => node.className === 'check');
  assert.ok(thumb, '图片卡应有可点开的缩略图');
  assert.ok(imageCheck, '图片卡应有勾选框');
  assert.match(thumb.className, /zoomable/);
  assert.equal(await thumb.click(), true, '点缩略图应看大图且不触发放勾选切换');
  assert.deepEqual(h.calls.view, [12]);
  assert.deepEqual(h.calls.toggle, []);
  assert.equal(await imageCheck.click(), true, '图片卡右上角勾选框单独切换勾选');
  assert.deepEqual(h.calls.toggle, [12]);
  // 文字卡本体点一下进入编辑（交给 main 开文字编辑窗），不改勾选；勾选走单独的勾选框。
  await textCard.click();
  assert.deepEqual(h.calls.edit, [12, 11]);
  assert.deepEqual(h.calls.toggle, [12]);
  const textCheck = textCard.children.find(node => node.className === 'check');
  assert.ok(textCheck, '文字卡应有勾选框');
  assert.equal(await textCheck.click(), true, '文字卡勾选框单独切换勾选');
  assert.deepEqual(h.calls.toggle, [12, 11]);
  h.emitState({ ...twoTextCards, selected: 1, items: [{ ...twoTextCards.items[0], selected: false }, twoTextCards.items[1]] });
  assert.match(textCard.getAttribute('aria-label'), /^未勾选：第一段；点一下编辑这段文字$/);
});

test('一摞面板：勾选变化后按钮文案与禁用态跟着状态走；取消勾选全部时粘贴禁用', async () => {
  const h = makeHarness();
  await tick();
  h.emitState(twoTextCards);
  h.emitState({ ...twoTextCards, selected: 1, items: twoTextCards.items.map((item, index) => ({ ...item, selected: index === 0 })) });
  await tick();
  assert.equal(h.nodes.paste.textContent, '粘贴 1 项');
  assert.equal(h.nodes.cards.children[1].getAttribute('aria-pressed'), 'false');
  h.emitState({ ...twoTextCards, selected: 0, items: twoTextCards.items.map(item => ({ ...item, selected: false })) });
  await tick();
  assert.equal(h.nodes.paste.disabled, true);
  assert.equal(h.nodes.paste.textContent, '粘贴 0 项');
  assert.equal(h.nodes.latest.disabled, false, '只贴最新不依赖勾选');
});

test('一摞面板：粘贴 / 只贴最新 / 取消 / Esc 与两步清空', async () => {
  const h = makeHarness();
  await tick();
  h.emitState(twoTextCards);
  await h.nodes.paste.click();
  assert.equal(h.calls.send, 1);
  h.nodes.latest.hidden = false;
  await h.nodes.latest.click();
  assert.equal(h.calls.sendLatest, 1);
  await h.nodes.cancel.click();
  assert.equal(h.calls.cancel, 1);
  h.windowListeners.get('keydown')({ key: 'Escape', preventDefault() {} });
  await tick();
  assert.equal(h.calls.cancel, 2, 'Esc 等同取消');

  await h.nodes.clear.click();
  assert.equal(h.calls.clear, 0, '第一下只上膛');
  assert.equal(h.nodes.clear.textContent, '再点一次清空');
  await h.nodes.clear.click();
  assert.equal(h.calls.clear, 1, '第二下才清空');
});

test('一摞面板：先别攒了是一下就按的，不需要二次确认；忙时禁用', async () => {
  const h = makeHarness();
  await tick();
  h.emitState(twoTextCards);
  await h.nodes.holdoff.click();
  assert.equal(h.calls.holdOff, 1, '点一下就叫后端清掉这一摞并暂停攒摞');
  h.emitState({ ...twoTextCards, busy: true });
  assert.equal(h.nodes.holdoff.disabled, true, '忙时禁用先别攒了');
});

test('一摞面板：忙时禁用按钮；单条时不显示只贴最新', async () => {
  const h = makeHarness();
  await tick();
  h.emitState({ count: 1, selected: 1, busy: false, items: [{ id: 1, kind: 'text', selected: true, preview: '只有一段' }] });
  assert.equal(h.nodes.latest.hidden, true, '一条时不需要只贴最新');
  h.emitState({ count: 1, selected: 1, busy: true, items: [{ id: 1, kind: 'text', selected: true, preview: '只有一段' }] });
  assert.equal(h.nodes.paste.disabled, true);
  assert.equal(h.nodes.paste.textContent, '正在粘贴…');
  assert.equal(h.nodes.cancel.disabled, true);
  assert.equal(h.nodes.clear.disabled, true);
  assert.equal(h.nodes.holdoff.disabled, true);
});

test('一摞面板：三个按钮在 DOM 里按主操作、只贴最新、取消排列；CSS 主按钮更宽', () => {
  const html = fs.readFileSync(path.join(__dirname, '../renderer/stash-bar.html'), 'utf8');
  assert.ok(html.indexOf('id="paste"') < html.indexOf('id="latest"') && html.indexOf('id="latest"') < html.indexOf('id="cancel"'));
  assert.ok(html.indexOf('id="holdoff"') > 0 && html.indexOf('id="holdoff"') < html.indexOf('id="clear"'), '先别攒了放在标题行、清空旁边');
  const css = fs.readFileSync(path.join(__dirname, '../renderer/stash-bar.css'), 'utf8');
  assert.match(css, /#paste\{flex:1\.5/);
  assert.match(css, /#latest,#cancel\{flex:1/);
  assert.match(css, /grid-template-columns:repeat\(3,minmax\(0,1fr\)\)/);
  // 标题行可拖动面板，按钮区不抢拖动。
  assert.match(css, /#bar-top\{[^}]*--app-region:drag/);
  assert.match(css, /#bar-top button\{--app-region:no-drag\}/);
});
