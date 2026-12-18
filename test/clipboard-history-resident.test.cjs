'use strict';
// 剪贴板历史页：隐藏回收回执与隐藏态不刷新回归。
// 真实 renderer/clipboard-history.js + goapp/webclipboard.js，跑在最小假 DOM / 假桥上；不启动 GUI。
const { test } = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');

const ROOT = path.join(__dirname, '..');

function createFakeDom() {
  const documentListeners = new Map();
  class Element {
    constructor(tagName = 'div', ownerDocument) {
      this.ownerDocument = ownerDocument;
      this.tagName = String(tagName).toUpperCase();
      this.nodeType = 1;
      this.attributes = new Map();
      this.children = [];
      this.parentNode = null;
      this.style = {};
      this.listeners = new Map();
      this._classes = new Set();
      this._hidden = false;
      this._text = '';
      this.value = '';
      this.checked = false;
      this.disabled = false;
      this.scrollTop = 0;
      this.offsetWidth = 100;
      this.offsetHeight = 100;
      this.files = [];
      this.dataset = new Proxy({}, {
        get: (_, key) => this.attributes.get('data-' + String(key).replace(/[A-Z]/g, ch => '-' + ch.toLowerCase())),
        set: (_, key, value) => { this.attributes.set('data-' + String(key).replace(/[A-Z]/g, ch => '-' + ch.toLowerCase()), String(value)); return true; },
        has: (_, key) => this.attributes.has('data-' + String(key).replace(/[A-Z]/g, ch => '-' + ch.toLowerCase())),
        deleteProperty: (_, key) => { this.attributes.delete('data-' + String(key).replace(/[A-Z]/g, ch => '-' + ch.toLowerCase())); return true; }
      });
      this.classList = {
        add: (...names) => names.forEach(name => this._classes.add(name)),
        remove: (...names) => names.forEach(name => this._classes.delete(name)),
        contains: name => this._classes.has(name),
        toggle: (name, force) => {
          const on = force === undefined ? !this._classes.has(name) : Boolean(force);
          if (on) this._classes.add(name); else this._classes.delete(name);
          return on;
        }
      };
    }
    get className() { return [...this._classes].join(' '); }
    set className(value) { this._classes = new Set(String(value || '').split(/\s+/).filter(Boolean)); }
    get hidden() { return this._hidden; }
    set hidden(value) { this._hidden = Boolean(value); if (this._hidden) this.attributes.set('hidden', ''); else this.attributes.delete('hidden'); }
    get id() { return this.attributes.get('id') || ''; }
    set id(value) { this.attributes.set('id', String(value)); }
    get textContent() { return this._text; }
    set textContent(value) { this._text = String(value ?? ''); this.children = []; }
    setAttribute(name, value) { this.attributes.set(name, String(value)); if (name === 'hidden') this._hidden = true; }
    getAttribute(name) { return this.attributes.has(name) ? this.attributes.get(name) : null; }
    removeAttribute(name) { this.attributes.delete(name); if (name === 'src') this.src = ''; }
    append(...nodes) {
      for (const node of nodes) {
        if (node === null || node === undefined) continue;
        if (typeof node === 'string' || typeof node === 'number') { this._text += String(node); continue; }
        if (node.parentNode) node.parentNode.removeChild(node);
        node.parentNode = this;
        this.children.push(node);
      }
    }
    appendChild(node) { this.append(node); return node; }
    removeChild(node) { const i = this.children.indexOf(node); if (i >= 0) this.children.splice(i, 1); node.parentNode = null; return node; }
    remove() { this.parentNode?.removeChild(this); }
    replaceWith(node) { const parent = this.parentNode; if (!parent) return; const i = parent.children.indexOf(this); if (i >= 0) parent.children.splice(i, 1, node); node.parentNode = parent; this.parentNode = null; }
    after(node) { const parent = this.parentNode; if (!parent) return; const i = parent.children.indexOf(this); parent.children.splice(i + 1, 0, node); node.parentNode = parent; }
    matches(selector) { return matchSelector(this, selector.trim()); }
    closest(selector) { let node = this; while (node) { if (node.matches?.(selector)) return node; node = node.parentNode; } return null; }
    querySelector(selector) { return this.querySelectorAll(selector)[0] || null; }
    querySelectorAll(selector) {
      const groups = String(selector).split(',').map(part => part.trim().split(/\s+/).filter(Boolean));
      const out = [];
      const walk = node => {
        for (const child of node.children) {
          if (!child.nodeType) continue;
          if (groups.some(group => matchesPath(child, group, this))) out.push(child);
          walk(child);
        }
      };
      walk(this);
      return out;
    }
    addEventListener(type, handler) {
      if (!this.listeners.has(type)) this.listeners.set(type, []);
      this.listeners.get(type).push(handler);
    }
    removeEventListener(type, handler) {
      const list = this.listeners.get(type);
      if (list) this.listeners.set(type, list.filter(item => item !== handler));
    }
    dispatchEvent(event) { return this.emit(event.type, event); }
    emit(type, extra = {}) {
      const event = { type, target: this, preventDefault() {}, stopPropagation() {}, stopImmediatePropagation() {}, ...extra };
      for (const handler of [...(this.listeners.get(type) || [])]) handler(event);
      return event;
    }
    cloneNode() {
      const copy = new this.ownerDocument.defaultView.Element(this.tagName, this.ownerDocument);
      copy.className = this.className;
      copy._text = this._text;
      copy._hidden = this._hidden;
      for (const [name, value] of this.attributes) copy.attributes.set(name, value);
      return copy;
    }
    focus() { this.ownerDocument.activeElement = this; }
    blur() { if (this.ownerDocument.activeElement === this) this.ownerDocument.activeElement = null; }
    setPointerCapture() {}
    releasePointerCapture() {}
    getBoundingClientRect() { return { left: 0, top: 0, width: 100, height: 100, right: 100, bottom: 100 }; }
    getContext() { return { drawImage() {}, clearRect() {} }; }
    toBlob(callback) { callback({ size: 1 }); }
  }

  function parseCompound(compound) {
    const out = { tag: null, classes: [], id: null, attrs: [] };
    const pattern = /(\[[^\]]*\]|[.#]?[\w-]+)/g;
    let match;
    while ((match = pattern.exec(compound))) {
      const token = match[1];
      if (token.startsWith('.')) out.classes.push(token.slice(1));
      else if (token.startsWith('#')) out.id = token.slice(1);
      else if (token.startsWith('[')) {
        const inner = token.slice(1, -1);
        const eq = inner.indexOf('=');
        if (eq === -1) out.attrs.push([inner.trim(), undefined]);
        else out.attrs.push([inner.slice(0, eq).trim(), inner.slice(eq + 1).trim().replace(/^['"]|['"]$/g, '')]);
      } else out.tag = token.toUpperCase();
    }
    return out;
  }
  function matchSelector(element, selector) {
    return selector.split(',').some(part => matchesPath(element, part.trim().split(/\s+/).filter(Boolean), null));
  }
  function matchesCompound(element, compound) {
    if (!element) return false;
    if (compound.tag && element.tagName !== compound.tag) return false;
    if (compound.id && element.id !== compound.id) return false;
    for (const name of compound.classes) if (!element._classes.has(name)) return false;
    for (const [name, value] of compound.attrs) {
      if (!element.attributes.has(name)) return false;
      if (value !== undefined && element.attributes.get(name) !== value) return false;
    }
    return true;
  }
  function matchesPath(element, group, root) {
    if (!group.length || !matchesCompound(element, parseCompound(group[group.length - 1]))) return false;
    let index = group.length - 2;
    let node = element.parentNode;
    while (index >= 0 && node && node !== root) {
      if (matchesCompound(node, parseCompound(group[index]))) index -= 1;
      node = node.parentNode;
    }
    return index < 0;
  }

  const document = {
    activeElement: null,
    defaultView: { Element },
    body: new Element('body'),
    createElement(tag) { return new Element(tag, document); },
    addEventListener(type, handler) {
      if (!documentListeners.has(type)) documentListeners.set(type, []);
      documentListeners.get(type).push(handler);
    },
    removeEventListener(type, handler) {
      const list = documentListeners.get(type);
      if (list) documentListeners.set(type, list.filter(item => item !== handler));
    }
  };
  const byId = new Map();
  document.body.ownerDocument = document;
  document.body.ownerDocument = document;
  const hiddenByDefault = new Set(['panel', 'settingsModal', 'textModal', 'confirmModal', 'lightbox', 'sourceMenu', 'staleRefresh', 'panelBoard', 'toast', 'clipTip']);
  document.getElementById = id => {
    if (!byId.has(id)) {
      const node = new Element(id.endsWith('Input') || id === 'search' ? 'input' : 'div', document);
      node.id = id;
      if (hiddenByDefault.has(id)) node.hidden = true;
      byId.set(id, node);
      if (id === 'list' || id === 'panelGrid') node.hidden = false;
    }
    return byId.get(id);
  };

  const tabs = ['history', 'favorite', 'panel', 'groups'].map((tab, i) => {
    const node = document.createElement('button');
    node.dataset.tab = tab;
    node.setAttribute('aria-selected', i === 0 ? 'true' : 'false');
    return node;
  });
  const kinds = document.getElementById('kinds');
  ['', 'text', 'link', 'image', 'files'].forEach((kind, i) => {
    const node = document.createElement('button');
    node.dataset.kind = kind;
    node.setAttribute('aria-selected', i === 0 ? 'true' : 'false');
    kinds.append(node);
  });
  for (const [id, values, selected] of [
    ['retention', [7, 30, 90, 365], 30],
    ['maxItems', [200, 500, 1000, 2000], 1000],
    ['maxBytes', [536870912, 1073741824, 2147483648, 5368709120], 2147483648]
  ]) {
    const seg = document.getElementById(id);
    for (const value of values) {
      const node = document.createElement('button');
      node.dataset.value = String(value);
      node.setAttribute('aria-selected', value === selected ? 'true' : 'false');
      seg.append(node);
    }
  }
  document.getElementById('sourceTrigger').setAttribute('aria-expanded', 'false');
  document.getElementById('iconTemplates').content = { querySelector: () => document.createElement('svg') };
  document.querySelectorAll = selector => (selector === '.clip-tabs button' ? tabs : []);
  // 让 document 上的委托事件也能被测试触发。
  document.emit = (type, extra = {}) => {
    const event = { type, target: null, preventDefault() {}, stopPropagation() {}, ...extra };
    for (const handler of [...(documentListeners.get(type) || [])]) handler(event);
    return event;
  };

  const window = {
    innerWidth: 760,
    innerHeight: 640,
    listeners: new Map(),
    addEventListener(type, handler) {
      if (!this.listeners.has(type)) this.listeners.set(type, []);
      this.listeners.get(type).push(handler);
    },
    removeEventListener(type, handler) {
      const list = this.listeners.get(type);
      if (list) this.listeners.set(type, list.filter(item => item !== handler));
    },
    emit(type, extra = {}) {
      const event = { type, preventDefault() {}, stopPropagation() {}, ...extra };
      for (const handler of [...(this.listeners.get(type) || [])]) handler(event);
      return event;
    }
  };
  return { document, window, Element, tabs };
}

const BASE_STATE = {
  clipboard: { enabled: true, paused: false, retentionDays: 30, maxHistoryItems: 1000, maxStorageBytes: 2147483648, hotkey: 'Ctrl+Alt+V', excludedApps: [] },
  phase: 'ready',
  historyRevision: 1
};

function makeHarness({
  rows = [{ id: 1, kind: 'text', preview: 'hello', text: 'hello', tags: [], favorite: false, pinned: false, files: [], source: 'notepad', createdAt: 1, lastUsedAt: 2 }],
  pages = 1,
  panelRows = [],
  omitReleaseHidden = false,
  hostOverrides = {}
} = {}) {
  const dom = createFakeDom();
  const timers = new Map();
  let timerSeq = 0;
  let now = 0;
  const calls = [];
  const listCalls = [];
  let stateValue = JSON.parse(JSON.stringify(BASE_STATE));
  const hooks = {};
  const host = {
    onState: fn => { hooks.state = fn; },
    onShown: fn => { hooks.shown = fn; },
    onHidden: fn => { hooks.hidden = fn; },
    onCloseRequest: fn => { hooks.closeRequest = fn; },
    ackCloseRequest: async () => {},
    state: async () => stateValue,
    list: async payload => {
      listCalls.push({ ...payload });
      const page = payload.page || 1;
      return { rows: rows.map(row => ({ ...row })), total: rows.length * pages, pages, page };
    },
    sources: async () => [{ source: 'notepad', count: 1 }],
    groups: async () => [],
    panelList: async () => ({ max: 9, rows: panelRows.map(row => ({ ...row })) }),
    panelSet: async () => ({}),
    panelLayout: async () => ({ rows: panelRows.map(row => ({ ...row })) }),
    panelCreate: async () => ({}),
    panelImage: async () => ({ row: { id: 9 }, exported: {} }),
    get: async id => ({ id, kind: 'text', text: 'hello', tags: [], note: '', favorite: false }),
    copy: async () => ({ copied: true }),
    copyMany: async () => ({ copied: true }),
    paste: async () => ({ pasted: true }),
    favorite: async () => ({}),
    pinned: async () => ({}),
    note: async () => ({ id: 1, note: '', tags: [] }),
    tags: async () => ({ id: 1, tags: [] }),
    setText: async () => ({ id: 1 }),
    remove: async () => ({}),
    stats: async () => ({ history: 1, blobs: 0, dbBytes: 0 }),
    cleanupPreview: async () => ({ count: 0 }),
    cleanup: async () => ({ removed: 0 }),
    updateClipboard: async () => ({}),
    setEnabled: async () => ({}),
    openGroup: async () => ({}),
    openWorkspace: async () => ({}),
    openEditor: async () => ({}),
    animation: async () => null,
    image: async () => Uint8Array.of(0x89, 0x50, 0x4e, 0x47),
    imageFull: async () => Uint8Array.of(0x89, 0x50, 0x4e, 0x47),
    thumb: async () => Uint8Array.of(0x89, 0x50, 0x4e, 0x47),
    supportsHiddenResume: true,
    releaseHidden: (visibility, resume, keep) => {
      calls.push([keep ? 'keep' : 'releaseHidden', visibility, keep || resume]);
      return Promise.resolve({ ok: true });
    },
    hide: () => { calls.push(['hide']); return Promise.resolve({ ok: true }); },
    ...hostOverrides
  };
  if (omitReleaseHidden) delete host.releaseHidden;
  dom.window.clipboardHost = host;
  const sandbox = {
    window: dom.window,
    document: dom.document,
    Element: dom.Element,
    console,
    Promise,
    Number,
    String,
    Date,
    Math,
    Set,
    Map,
    Boolean,
    Array,
    Error,
    Uint8Array,
    ArrayBuffer,
    Blob: class Blob { constructor(parts, options) { this.parts = parts; this.type = options?.type || ''; } },
    URL: { createObjectURL: () => 'blob:fake', revokeObjectURL() {} },
    IntersectionObserver: class { observe() {} unobserve() {} disconnect() {} },
    requestAnimationFrame: fn => { fn(); return 1; },
    cancelAnimationFrame() {},
    setTimeout: (fn, ms = 0) => { const id = ++timerSeq; timers.set(id, { fn, at: now + ms }); return id; },
    clearTimeout: id => { timers.delete(id); }
  };
  sandbox.globalThis = sandbox;
  vm.createContext(sandbox);
  const source = fs.readFileSync(path.join(ROOT, 'renderer', 'clipboard-history.js'), 'utf8');
  vm.runInContext(source, sandbox, { filename: 'clipboard-history.js' });

  const settle = async (turns = 12) => { for (let i = 0; i < turns; i += 1) await Promise.resolve(); };
  const advance = async ms => {
    now += ms;
    const due = [...timers.entries()].filter(([, timer]) => timer.at <= now).sort((a, b) => a[1].at - b[1].at);
    for (const [id, timer] of due) {
      if (!timers.has(id)) continue;
      timers.delete(id);
      timer.fn();
      await Promise.resolve();
    }
    await settle();
  };
  return {
    dom, host, calls, listCalls, hooks, settle, advance,
    fireHidden: visibility => hooks.hidden?.(visibility),
    fireShown: () => hooks.shown?.(),
    fireState: next => hooks.state?.(next),
    setState: next => { stateValue = next; },
    getState: () => stateValue,
    el: id => dom.document.getElementById(id),
    list: () => dom.document.getElementById('list')
  };
}

async function readyHarness(options) {
  const h = makeHarness(options);
  await h.settle();
  return h;
}

const releases = h => h.calls.filter(call => call[0] === 'releaseHidden').map(call => call[1]);

test('默认历史页收起回执正整数 visibility；普通收起仍先清预览', async () => {
  const h = await readyHarness();
  h.fireHidden(11);
  await h.settle();
  assert.deepEqual(releases(h), [11], '默认历史页应回执当前 visibility');

  // 非正整数代次不回执（旧版主进程没有代次）。
  h.fireHidden(undefined);
  h.fireHidden(0);
  h.fireHidden(-2);
  h.fireHidden(1.5);
  h.fireHidden('12');
  await h.settle();
  assert.deepEqual(releases(h), [11], '非法代次不能再次回执');

  // 预览开着：收起先清预览，再按默认状态回执。
  const img = await readyHarness({
    rows: [{ id: 2, kind: 'image', preview: '图', tags: [], favorite: false, pinned: false, files: [], source: 'notepad', createdAt: 1, lastUsedAt: 2, width: 10, height: 10, thumbHash: 't' }]
  });
  const thumb = img.list().querySelector('.clip-thumb');
  assert.ok(thumb, '图片行应渲染缩略图点击区');
  thumb.emit('click');
  await img.settle();
  assert.equal(img.el('lightbox').hidden, false, '点缩略图应打开预览');
  img.fireHidden(12);
  await img.settle();
  assert.equal(img.el('lightbox').hidden, true, '隐藏时仍要清预览');
  assert.deepEqual(releases(img), [12]);
});

test('粘贴尚在执行时隐藏不销毁，成功后补发定位；重建不再次粘贴', async () => {
  let finish;
  const h = await readyHarness({ hostOverrides: { paste: () => new Promise(resolve => { finish = resolve; }) } });
  const row = h.list().querySelector('.clip-row');
  row.emit('click', { target: row });
  h.fireHidden(7);
  assert.equal(h.calls.at(-1)[2], 'busy');
  finish({ pasted: true });
  await h.settle();
  assert.deepEqual(releases(h), [7]);
  const resume = h.calls.at(-1)[2];
  let pastes = 0;
  const next = makeHarness({ hostOverrides: {
    state: async () => ({ ...BASE_STATE, resume }), paste: async () => { pastes++; }
  } });
  next.fireState(BASE_STATE);
  await next.settle();
  assert.equal(next.listCalls.length, 1);
  assert.equal(next.list().querySelector('.clip-row').getAttribute('aria-selected'), 'true');
  assert.equal(pastes, 0);
});

test('回执失败只重试一次，重开作废旧重试；新页面不把保留指令交给旧版', async () => {
  let sends = 0;
  const h = await readyHarness({ hostOverrides: { releaseHidden: async () => { sends++; throw Error('timeout'); } } });
  h.fireHidden(1);
  await h.settle();
  await h.advance(1100);
  await h.advance(1100);
  assert.equal(sends, 2);
  h.fireShown();
  await h.settle();
  h.fireHidden(3);
  await h.settle();
  h.fireShown();
  await h.advance(1100);
  assert.equal(sends, 3);
  const old = await readyHarness({ hostOverrides: { supportsHiddenResume: false } });
  old.el('search').value = 'draft';
  old.fireHidden(1);
  assert.equal(old.calls.length, 0);
});

test('默认页在隐藏中不刷新，重开拉到最新', async () => {
  const h = await readyHarness();
  assert.equal(h.listCalls.length, 1);
  h.fireHidden(13);
  await h.settle();
  assert.deepEqual(releases(h), [13]);

  h.setState({ ...h.getState(), historyRevision: 2 });
  h.fireState(h.getState());
  await h.advance(500);
  assert.equal(h.listCalls.length, 1, '隐藏期间不能刷新列表');

  h.fireShown();
  await h.settle();
  assert.equal(h.listCalls.length, 2, '重开后刷新到最新');
  assert.equal(h.listCalls.at(-1).page, 1);
});

test('搜索、筛选和勾选保留原页面；普通浏览位置交给主进程', async () => {
  // 未触发防抖的搜索输入
  {
    const h = await readyHarness();
    const search = h.el('search');
    search.value = 'abc';
    search.emit('input');
    await h.settle();
    h.fireHidden(21);
    await h.settle();
    assert.deepEqual(releases(h), [], '防抖未触发也要保住输入');
    await h.advance(250);
    assert.equal(h.listCalls.length, 1, '隐藏中防抖到点也不能刷新列表');
    assert.deepEqual(releases(h), [], '搜索生效后仍要保留');
    h.fireShown();
    await h.settle();
    assert.equal(h.listCalls.length, 2);
    assert.equal(h.listCalls.at(-1).query, 'abc', '重开保留搜索并拉最新');
    search.value = '';
    search.emit('input');
    await h.advance(250);
    await h.settle();
    h.fireHidden(25);
    await h.settle();
    assert.deepEqual(releases(h), [25], '搜索已清空且防抖已结束，可以重新回收');
  }
  // 已应用搜索
  {
    const h = await readyHarness();
    const search = h.el('search');
    search.value = 'abc';
    search.emit('input');
    await h.advance(250);
    h.fireHidden(22);
    await h.settle();
    assert.deepEqual(releases(h), []);
  }
  // 类型筛选
  {
    const h = await readyHarness();
    const kinds = h.el('kinds');
    kinds.emit('click', { target: kinds.querySelectorAll('button')[3] });
    await h.settle();
    h.fireHidden(23);
    await h.settle();
    assert.deepEqual(releases(h), [], '类型筛选不是默认页');
  }
  // 来源菜单打开
  {
    const h = await readyHarness();
    h.el('sourceTrigger').emit('click');
    assert.equal(h.el('sourceMenu').hidden, false);
    h.fireHidden(24);
    await h.settle();
    assert.deepEqual(releases(h), [], '来源菜单打开时不回收');
  }
  // 已应用来源筛选
  {
    const h = await readyHarness();
    h.el('sourceTrigger').emit('click');
    const menu = h.el('sourceMenu');
    const item = menu.querySelectorAll('.clip-source-item').find(node => node.dataset.source === 'notepad');
    assert.ok(item, '来源菜单应有来源项');
    menu.emit('click', { target: item });
    await h.settle();
    assert.equal(h.listCalls.at(-1).source, 'notepad');
    h.fireHidden(29);
    await h.settle();
    assert.deepEqual(releases(h), [], '来源筛选不是默认页');
  }
  // 滚动
  {
    const h = await readyHarness();
    h.list().scrollTop = 42;
    h.fireHidden(25);
    await h.settle();
    assert.deepEqual(releases(h), [25]);
    assert.equal(h.calls.at(-1)[2].scrollTop, 42);
  }
  // 选中
  {
    const h = await readyHarness();
    const row = h.list().querySelector('.clip-row');
    assert.ok(row);
    row.emit('click', { target: row });
    await h.settle();
    h.fireHidden(26);
    await h.settle();
    assert.deepEqual(releases(h), [26]);
    const resume = h.calls.at(-1)[2];
    assert.deepEqual({ ...resume }, { tab: 'history', selectedId: 1, page: 1, scrollTop: 0 });
    const restored = await readyHarness({ hostOverrides: { state: async () => ({ ...BASE_STATE, resume }) } });
    assert.equal(restored.list().querySelector('.clip-row').getAttribute('aria-selected'), 'true');
    const missing = await readyHarness({ rows: [], hostOverrides: { state: async () => ({ ...BASE_STATE, resume }) } });
    missing.fireHidden(27);
    assert.equal(missing.calls.at(-1)[2].selectedId, null);
  }
  // 勾选
  {
    const h = await readyHarness();
    const pick = h.list().querySelector('.clip-pick');
    assert.ok(pick);
    pick.checked = true;
    pick.emit('click');
    await h.settle();
    h.fireHidden(27);
    await h.settle();
    assert.deepEqual(releases(h), []);
  }
  // 分页
  {
    const h = await readyHarness({ pages: 3 });
    h.el('next').emit('click');
    await h.settle();
    assert.equal(h.listCalls.at(-1).page, 2);
    h.fireHidden(28);
    await h.settle();
    assert.deepEqual(releases(h), [28]);
    assert.equal(h.calls.at(-1)[2].page, 2);
  }
});

test('模态、草稿、确认、在途操作不回收；空闲便签页可恢复', async () => {
  // 设置
  {
    const h = await readyHarness();
    h.el('openSettings').emit('click');
    await h.settle();
    assert.equal(h.el('settingsModal').hidden, false);
    h.fireHidden(31);
    await h.settle();
    assert.deepEqual(releases(h), []);
  }
  // 正文编辑草稿
  {
    const h = await readyHarness();
    const action = h.list().querySelector('.clip-act[data-act="edit-text"]');
    assert.ok(action);
    h.list().emit('click', { target: action });
    await h.settle();
    assert.equal(h.el('textModal').hidden, false);
    h.el('textInput').value = 'draft';
    h.fireHidden(32);
    await h.settle();
    assert.deepEqual(releases(h), [], '编辑/草稿要保留');
  }
  // 确认卡
  {
    const h = await readyHarness();
    const action = h.list().querySelector('.clip-act[data-act="remove"]');
    assert.ok(action);
    h.list().emit('click', { target: action });
    await h.settle();
    assert.equal(h.el('confirmModal').hidden, false);
    h.fireHidden(33);
    await h.settle();
    assert.deepEqual(releases(h), [], '确认卡打开时不回收');
  }
  // 便签墙页签
  {
    const h = await readyHarness();
    h.dom.tabs[2].emit('click');
    await h.settle();
    h.fireHidden(34);
    await h.settle();
    assert.deepEqual(releases(h), [34]);
    const resume = h.calls.at(-1)[2];
    assert.equal(resume.tab, 'panel');
    const restored = await readyHarness({ hostOverrides: { state: async () => ({ ...BASE_STATE, resume }) } });
    assert.equal(restored.el('panelBoard').hidden, false);
    assert.equal(restored.dom.tabs[2].getAttribute('aria-selected'), 'true');
  }
  // 在途操作
  {
    let resolveFavorite;
    const h = await readyHarness({ hostOverrides: { favorite: () => new Promise(resolve => { resolveFavorite = resolve; }) } });
    const action = h.list().querySelector('.clip-act[data-act="favorite"]');
    assert.ok(action);
    h.list().emit('click', { target: action });
    await h.settle();
    h.fireHidden(35);
    await h.settle();
    assert.deepEqual(releases(h), [], '操作未完成不能销毁页面');
    const before = h.listCalls.length;
    resolveFavorite({});
    await h.settle();
    assert.equal(h.listCalls.length, before, '隐藏中操作收尾也不刷新列表');
  }
});

test('非默认状态隐藏中不刷新；重开保留分页并拉最新；旧版没有 releaseHidden 也兼容', async () => {
  {
    const h = await readyHarness({ pages: 3 });
    h.el('next').emit('click');
    await h.settle();
    assert.equal(h.listCalls.at(-1).page, 2);
    const before = h.listCalls.length;
    h.fireHidden(41);
    await h.settle();
    assert.deepEqual(releases(h), [41]);
    h.setState({ ...h.getState(), historyRevision: 2 });
    h.fireState(h.getState());
    await h.advance(500);
    assert.equal(h.listCalls.length, before, '隐藏时收到新版本也不刷新');
    h.fireShown();
    await h.settle();
    assert.equal(h.listCalls.length, before + 1, '重开后刷新到最新');
    assert.equal(h.listCalls.at(-1).page, 2, '刷新保留当前分页');
    assert.deepEqual(releases(h), [41], '快速重开不会对同一代次重复回执');
  }
  {
    const h = await readyHarness({ omitReleaseHidden: true });
    assert.equal(typeof h.host.releaseHidden, 'undefined');
    // 老 preload 的 onHidden 不带参数；没有 releaseHidden 也不能报错或刷新。
    h.fireHidden(undefined);
    await h.settle();
    h.setState({ ...h.getState(), historyRevision: 2 });
    h.fireState(h.getState());
    await h.advance(500);
    assert.equal(h.listCalls.length, 1);
    h.fireShown();
    await h.settle();
    assert.equal(h.listCalls.length, 2, '旧版重开也能刷到最新');
  }
});

test('webclipboard：onHidden 透传 visibility；releaseHidden 走 call 且严格带 token', async () => {
  const listeners = new Map();
  const calls = [];
  const timers = new Map();
  let timerSeq = 0;
  let now = 0;
  const bridge = {
    on: (name, callback) => { listeners.set(name, callback); },
    call: async (method, body) => { calls.push({ method, body }); return { ok: true }; }
  };
  const sandbox = {
    window: { mygo: bridge },
    btoa: value => Buffer.from(value, 'binary').toString('base64'),
    atob: value => Buffer.from(value, 'base64').toString('binary'),
    Uint8Array,
    Number,
    String,
    Array,
    Error,
    Promise,
    setTimeout: (fn, ms = 0) => { const id = ++timerSeq; timers.set(id, { fn, at: now + ms }); return id; },
    clearTimeout: id => { timers.delete(id); }
  };
  sandbox.window.window = sandbox.window;
  vm.createContext(sandbox);
  const source = fs.readFileSync(path.join(ROOT, 'goapp', 'webclipboard.js'), 'utf8');
  vm.runInContext(source, sandbox, { filename: 'webclipboard.js' });
  const host = sandbox.window.clipboardHost;
  assert.equal(typeof host.releaseHidden, 'function');

  let hiddenValue;
  host.onHidden(value => { hiddenValue = value; });
  listeners.get('clip:hidden')(9);
  assert.equal(hiddenValue, 9, 'onHidden 应拿到正整数代次');

  listeners.get('clip:token')('secret-token');
  await host.releaseHidden(9);
  const call = calls.at(-1);
  assert.equal(call.method, 'clipboard.ReleaseHidden');
  assert.equal(call.body.visibility, 9);
  assert.equal(call.body.token, 'secret-token');

  // 非法代次不发送调用。
  for (const bad of [undefined, null, 0, -1, 1.5, '9', true]) {
    await assert.rejects(() => host.releaseHidden(bad), /隐藏代次无效/);
  }
  assert.equal(calls.length, 1);
  assert.equal(host.supportsHiddenResume, true);
  await host.releaseHidden(10, undefined, 'busy');
  assert.deepEqual({ ...calls.at(-1).body }, { visibility: 10, keep: 'busy', token: 'secret-token' });
  const resume = { tab: 'history', page: 1, scrollTop: 2, selectedId: 1 };
  await host.releaseHidden(10, resume);
  assert.deepEqual({ ...calls.at(-1).body }, { visibility: 10, resume, token: 'secret-token' });

  // 没有 token 时不能裸发严格回执（等到 2 秒超时后拒绝）。
  const noTokenListeners = new Map();
  const noTokenCalls = [];
  const noTokenTimers = new Map();
  let noTokenTimerSeq = 0;
  const noTokenBridge = {
    on: (name, callback) => { noTokenListeners.set(name, callback); },
    call: async (method, body) => { noTokenCalls.push({ method, body }); return { ok: true }; }
  };
  const noTokenSandbox = {
    window: { mygo: noTokenBridge },
    btoa: value => Buffer.from(value, 'binary').toString('base64'),
    atob: value => Buffer.from(value, 'base64').toString('binary'),
    Uint8Array,
    Number,
    String,
    Array,
    Error,
    Promise,
    setTimeout: (fn, ms = 0) => { const id = ++noTokenTimerSeq; noTokenTimers.set(id, { fn, ms }); return id; },
    clearTimeout: id => { noTokenTimers.delete(id); }
  };
  vm.createContext(noTokenSandbox);
  vm.runInContext(source, noTokenSandbox, { filename: 'webclipboard.js' });
  const pending = noTokenSandbox.window.clipboardHost.releaseHidden(3);
  // 等 2 秒超时定时器跑掉。
  assert.equal(noTokenTimers.size, 1);
  for (const timer of [...noTokenTimers.values()]) timer.fn();
  await assert.rejects(pending, /剪贴板窗口已失效/);
  assert.equal(noTokenCalls.length, 0, '严格回执缺 token 时不得调用桥');
});
