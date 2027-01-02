'use strict';
// 一摞文字编辑窗：不启浏览器，用最小 DOM 桩跑页面脚本的打开、存回、取消、Esc 与 Ctrl+Enter。
const { test } = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');

const tick = () => new Promise(resolve => setImmediate(resolve));

class FakeNode {
  constructor(id) {
    this.id = id;
    this.style = {};
    this.hidden = false;
    this.disabled = false;
    this.textContent = '';
    this.value = '';
    this.listeners = new Map();
    this.focused = false;
  }
  addEventListener(type, fn) {
    if (!this.listeners.has(type)) this.listeners.set(type, []);
    this.listeners.get(type).push(fn);
  }
  fire(type, event = {}) {
    for (const fn of this.listeners.get(type) || []) fn({ preventDefault() {}, stopPropagation() {}, target: this, ...event });
  }
  focus() { this.focused = true; }
  setSelectionRange() {}
}

function makeHarness() {
  const ids = ['text', 'status', 'save', 'cancel', 'close'];
  const nodes = Object.fromEntries(ids.map(id => [id, new FakeNode(id)]));
  nodes.status.hidden = true;
  const nodesById = nodes;
  const calls = { save: [], cancel: 0 };
  let emitOpen = null;
  let saveResult = { ok: true };
  const windowListeners = new Map();
  const window = {
    stashTextEdit: {
      onOpen(callback) { emitOpen = callback; },
      save(id, text) { calls.save.push({ id, text }); return Promise.resolve(saveResult); },
      cancel() { calls.cancel += 1; return Promise.resolve({ ok: true }); },
    },
    addEventListener(type, fn) { windowListeners.set(type, fn); },
  };
  const document = { querySelector: selector => nodesById[selector.replace(/^#/, '')] || null };
  const context = { window, document, Promise, Number, String };
  vm.runInNewContext(fs.readFileSync(path.join(__dirname, '../renderer/stash-text-edit.js'), 'utf8'), context, { filename: 'stash-text-edit.js' });
  return {
    nodes, calls, windowListeners,
    emitOpen: payload => emitOpen(payload),
    setSaveResult: result => { saveResult = result; },
    fireKey: (key, extra = {}) => windowListeners.get('keydown')({ key, preventDefault() {}, ...extra }),
  };
}

test('文字编辑窗：打开后放进整段文字并聚焦，取消后不发保存', async () => {
  const h = makeHarness();
  h.emitOpen({ id: 7, text: '第一段\n第二段' });
  assert.equal(h.nodes.text.value, '第一段\n第二段');
  assert.equal(h.nodes.text.focused, true);
  assert.equal(h.nodes.text.disabled, false);
  assert.equal(h.nodes.save.disabled, false);
  assert.equal(h.nodes.save.textContent, '存回一摞');
  assert.equal(h.nodes.status.hidden, true);
  await h.nodes.cancel.fire('click');
  await tick();
  assert.equal(h.calls.cancel, 1);
  assert.deepEqual(h.calls.save, []);
});

test('文字编辑窗：空文字不保存并提示；有内容点存回把原 ID 和全文交给主进程', async () => {
  const h = makeHarness();
  h.emitOpen({ id: 9, text: '旧文字' });
  h.nodes.text.value = '   \n  ';
  await h.nodes.save.fire('click');
  await tick();
  assert.equal(h.calls.save.length, 0, '纯空白不该存回');
  assert.equal(h.nodes.status.hidden, false);
  assert.match(h.nodes.status.textContent, /文字不能为空/);
  h.nodes.text.value = '改好了\n第二行';
  h.nodes.text.fire('input');
  assert.equal(h.nodes.status.hidden, true, '重新输入后提示应收起');
  await h.nodes.save.fire('click');
  await tick();
  assert.deepEqual(h.calls.save, [{ id: 9, text: '改好了\n第二行' }]);
  assert.equal(h.nodes.save.disabled, true);
  assert.equal(h.nodes.save.textContent, '正在存回…');
  assert.equal(h.nodes.cancel.disabled, true);
});

test('文字编辑窗：主进程拒收时恢复按钮并显示原因，能再试', async () => {
  const h = makeHarness();
  h.emitOpen({ id: 4, text: '要被拒的文字' });
  h.setSaveResult({ ok: false, message: '这段文字已经不在这一摞里了' });
  await h.nodes.save.fire('click');
  await tick();
  await tick();
  assert.equal(h.nodes.save.disabled, false);
  assert.equal(h.nodes.cancel.disabled, false);
  assert.equal(h.nodes.save.textContent, '存回一摞');
  assert.equal(h.nodes.status.hidden, false);
  assert.equal(h.nodes.status.textContent, '这段文字已经不在这一摞里了');
  assert.equal(h.nodes.text.focused, true);
});

test('文字编辑窗：右上角叉叉、Esc 都等同取消；Ctrl+Enter 存回', async () => {
  const h = makeHarness();
  h.emitOpen({ id: 5, text: '一' });
  await h.nodes.close.fire('click');
  await tick();
  assert.equal(h.calls.cancel, 1, '右上角叉叉应取消');

  h.emitOpen({ id: 5, text: '二' });
  h.fireKey('Escape');
  await tick();
  assert.equal(h.calls.cancel, 2, 'Esc 应取消');

  h.emitOpen({ id: 5, text: '三' });
  h.fireKey('Enter', { ctrlKey: true });
  await tick();
  assert.deepEqual(h.calls.save, [{ id: 5, text: '三' }]);
});

test('文字编辑窗：纸色小窗、可拖动标题行、存回在左取消在右，主按钮更宽', () => {
  const html = fs.readFileSync(path.join(__dirname, '../renderer/stash-text-edit.html'), 'utf8');
  assert.match(html, /id="text-editor"/);
  assert.match(html, /<textarea id="text"/);
  assert.match(html, /id="save"[\s\S]*id="cancel"/, '主操作存回应在取消左边');
  assert.match(html, /id="close"/);
  assert.match(html, /src="stash-text-edit\.js" defer/);
  assert.match(html, /href="theme\.css"/);
  const css = fs.readFileSync(path.join(__dirname, '../renderer/stash-text-edit.css'), 'utf8');
  assert.match(html, /<link rel="stylesheet" href="ui\.css">/, '先引共享视觉基础');
  assert.match(html, /<body data-ui="stash-text-edit">/, '显式声明接入');
  assert.match(html, /id="save"[^>]*class="primary"|class="primary"[^>]*id="save"/, '存回一摞用共享主按钮配方');
  assert.match(css, /#text-editor\{[^}]*background:var\(--ui-paper\)[^}]*border-radius:var\(--ui-r-1\)/, '窗面走纸色令牌与 14px 面板圆角');
  assert.match(css, /\.editor-head\{[^}]*--app-region:drag/);
  assert.match(css, /#text\{[^}]*user-select:text/);
  assert.match(css, /#save\{flex:1\.5/);
  assert.match(css, /#cancel\{flex:1/);
  const theme = fs.readFileSync(path.join(__dirname, '../renderer/theme.css'), 'utf8');
  assert.match(theme, /body:has\(> #text-editor\) #text-editor\{box-shadow:/, '深色只留窗影，颜色走共享镜像');
});
