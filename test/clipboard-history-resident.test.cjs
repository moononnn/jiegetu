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
  const hiddenByDefault = new Set(['panel', 'settingsModal', 'textModal', 'confirmModal', 'lightbox', 'sourceMenu', 'staleRefresh', 'panelBoard', 'toast', 'clipTip', 'stashModal']);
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

  const tabs = ['history', 'favorite', 'panel', 'groups', 'stash'].map((tab, i) => {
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

test('一摞分类：点行进预览，复制这一摞才激活；删除走确认', async () => {
  const stashCalls = [];
  const group = {
    id: 7, createdAt: 1_700_000_000_000, updatedAt: 1_700_000_100_000,
    summary: '3 项 · 1 张图片 · 2 段文字 · 第一段 第二段', count: 3, missing: 1,
    members: [
      { kind: 'text', preview: '第一段', text: '第一段', historyId: 11 },
      { kind: 'image', preview: '图片', historyId: 12, thumbHash: 't' },
      { kind: 'text', preview: '第二段', deleted: true }
    ]
  };
  const plainRow = { id: 1, kind: 'text', preview: 'hello', text: 'hello', tags: [], favorite: false, pinned: false, files: [], source: 'notepad', createdAt: 1, lastUsedAt: 2, stashId: 7, stashPos: 1, stashCount: 3 };
  const h = await readyHarness({
    hostOverrides: {
      list: async payload => payload.kind === 'stash'
        ? { rows: [], stashes: [{ ...group, members: group.members.map(member => ({ ...member })) }], total: 1, pages: 1, page: 1 }
        : { rows: [{ ...plainRow }], total: 1, pages: 1, page: 1 },
      activateStash: async id => { stashCalls.push(['activate', id]); return { ok: true }; },
      removeStash: async id => { stashCalls.push(['remove', id]); return { ok: true }; },
      openEditor: async id => { stashCalls.push(['openEditor', id]); return { ok: true }; }
    }
  });
  const row = h.list().querySelector('.clip-row');
  assert.ok(row.classList.contains('in-stash'), '属于一摞的行要有绿边');
  assert.equal(row.querySelector('.clip-stash-tag').textContent, '一摞 1/3');

  const kinds = h.el('kinds');
  const stashTab = h.dom.tabs.find(tab => tab.dataset.tab === 'stash');
  assert.ok(stashTab, '页签栏要有「一摞」（和批注组同一排）');
  assert.equal(kinds.querySelectorAll('button').some(button => button.dataset.kind === 'stash'), false, '类型筛选里不再有「一摞」');
  stashTab.emit('click');
  await h.settle();
  assert.equal(kinds.hidden, true, '一摞页不显示类型筛选');
  assert.equal(h.el('sourceFilter').hidden, true, '一摞页不显示来源筛选');
  assert.match(h.el('pageInfo').textContent, /1 摞/);
  const rows = h.list().querySelectorAll('.clip-row');
  assert.equal(rows.length, 1);
  const stashRow = rows[0];
  assert.ok(stashRow.classList.contains('clip-stash-row'));
  const cells = stashRow.querySelectorAll('.clip-stash-cell');
  assert.equal(cells.length, 3, '成员小格按成员数渲染');
  assert.equal(cells[2].textContent, '已删', '找不到历史行的成员标成已删');
  assert.ok(cells[2].classList.contains('is-deleted'));
  assert.match(stashRow.querySelector('.clip-preview').textContent, /3 项/);
  const metaText = stashRow.querySelectorAll('.clip-meta span').map(node => node.textContent).join(' ');
  assert.match(metaText, /1 项已删/);
  assert.equal(stashRow.querySelector('[data-act="stash-copy"]'), null, '行内不再直接复制/粘贴');

  stashRow.emit('click', { target: stashRow });
  await h.settle();
  assert.deepEqual(stashCalls, [], '点行不该直接激活或粘贴');
  assert.equal(h.el('stashModal').hidden, false, '点行进入一摞预览');
  assert.match(h.el('stashTitle').textContent, /3 项/);
  const items = h.el('stashList').querySelectorAll('.clip-stash-item');
  assert.equal(items.length, 3, '预览按成员逐项列出');
  assert.ok(items[2].classList.contains('is-deleted'), '已删成员标灰');
  assert.equal(items[0].querySelector('.clip-stash-item-text').textContent, '第一段');
  assert.ok(items[0].classList.contains('is-editable'), '文字项可点进编辑');

  // 图片：点图看大图，关掉回到预览；旁边有编辑按钮。
  const imageHolder = items[1].querySelector('.clip-stash-item-image');
  imageHolder.emit('click');
  await h.settle();
  assert.equal(h.el('lightbox').hidden, false, '点预览里的图应打开大图');
  h.el('lightboxBack').emit('click');
  await h.settle();
  assert.equal(h.el('lightbox').hidden, true, '关掉大图');
  assert.equal(h.el('stashModal').hidden, false, '关大图后回到预览');
  const editImage = items[1].querySelector('.clip-stash-edit');
  assert.ok(editImage, '图片项旁边要有编辑按钮');
  editImage.emit('click');
  await h.settle();
  assert.deepEqual(stashCalls.at(-1), ['openEditor', 12], '点编辑图片开编辑页');
  assert.equal(h.el('stashModal').hidden, true, '编辑图片后关预览');

  // 文字：点一下进修改内容弹窗。
  stashRow.emit('click', { target: stashRow });
  await h.settle();
  const textItem = h.el('stashList').querySelectorAll('.clip-stash-item')[0];
  textItem.emit('click', { target: textItem });
  await h.settle();
  assert.equal(h.el('textModal').hidden, false, '点文字进修改内容弹窗');
  assert.equal(h.el('stashModal').hidden, true, '改文字先关预览');
  h.el('textCancel').emit('click');
  await h.settle();
  assert.equal(h.el('textModal').hidden, true);

  // 再开预览 → 复制这一摞激活。
  stashRow.emit('click', { target: stashRow });
  await h.settle();
  h.el('stashActivate').emit('click');
  await h.settle();
  assert.deepEqual(stashCalls.at(-1), ['activate', 7], '点复制这一摞才激活');
  assert.equal(h.el('stashModal').hidden, true, '激活后关掉预览');

  stashRow.emit('click', { target: stashRow });
  await h.settle();
  h.el('stashRemove').emit('click');
  await h.settle();
  assert.equal(h.el('confirmModal').hidden, false, '删摞记录要先确认');
  h.el('confirmOk').emit('click');
  await h.settle();
  assert.deepEqual(stashCalls.at(-1), ['remove', 7], '确认后调 removeStash');
});

test('设置里关掉一摞：页签藏起来，停在一摞页也退回历史', async () => {
  const h = await readyHarness();
  const stashTab = h.dom.tabs.find(tab => tab.dataset.tab === 'stash');
  assert.equal(stashTab.hidden, false, '默认一摞开关开着，页签在');
  stashTab.emit('click');
  await h.settle();
  assert.equal(stashTab.getAttribute('aria-selected'), 'true');

  // 主进程推送新状态：一摞关掉了。
  const next = JSON.parse(JSON.stringify(BASE_STATE));
  next.clipboard.stashEnabled = false;
  h.setState(next);
  h.fireState(next);
  await h.settle();
  assert.equal(stashTab.hidden, true, '关掉一摞后页签隐藏');
  assert.equal(h.dom.tabs.find(tab => tab.dataset.tab === 'history').getAttribute('aria-selected'), 'true', '停在一摞页退回历史');
  assert.equal(h.listCalls.at(-1).kind, '', '退回历史后按历史列表重查');
});

test('一摞开关关着时恢复页签不落在一摞页', async () => {
  const h = await readyHarness({
    hostOverrides: {
      state: async () => ({
        clipboard: { ...BASE_STATE.clipboard, stashEnabled: false },
        phase: 'ready', historyRevision: 1,
        resume: { tab: 'stash', page: 1, scrollTop: 0, selectedId: null }
      })
    }
  });
  const stashTab = h.dom.tabs.find(tab => tab.dataset.tab === 'stash');
  assert.equal(stashTab.hidden, true, '关掉一摞时页签不显示');
  assert.equal(h.dom.tabs.find(tab => tab.dataset.tab === 'history').getAttribute('aria-selected'), 'true', '恢复位置是一摞页也退回历史');
  assert.equal(h.listCalls.at(-1).kind, '', '首查走历史列表');
});

const textOf = node => {
  let out = node.textContent || '';
  for (const child of node.children || []) out += ' ' + textOf(child);
  return out;
};

test('加锁的条目只露马赛克：点解锁查看就取消锁、恢复正常，不粘贴', async () => {
  const row = { id: 3, kind: 'text', preview: '私密原文', text: '私密原文', note: '我的批注', tags: ['私事'], locked: true, favorite: false, pinned: false, files: [], source: '微信', createdAt: 1, lastUsedAt: 2 };
  const pasteCalls = [];
  const lockCalls = [];
  const h = await readyHarness({
    rows: [row],
    hostOverrides: {
      get: async id => ({ ...row, id }),
      paste: async id => { pasteCalls.push(id); return { pasted: true }; },
      locked: async (id, value) => { lockCalls.push([id, value]); row.locked = value; return { ...row }; }
    }
  });
  let item = h.list().querySelector('.clip-row');
  assert.ok(item.classList.contains('is-locked'), '锁住的条目带 is-locked');
  assert.equal(item.dataset.locked, 'true');
  const seen = textOf(item);
  assert.equal(seen.includes('私密原文'), false, '列表不该露出原文');
  assert.equal(seen.includes('我的批注'), false, '列表不该露出批注');
  assert.equal(seen.includes('微信'), false, '列表不该露出处源');
  assert.ok(item.querySelector('.clip-mosaic'), '锁住的行用马赛克块占位');
  assert.equal(item.querySelector('.clip-note'), null, '锁着的条不摆批注');
  assert.equal(item.querySelector('.clip-actions'), null, '锁着的条不给行内动作');
  assert.ok(item.querySelector('.clip-thumb').classList.contains('is-locked'), '缩略图也是糊的');
  const unlockBtn = item.querySelector('.clip-unlock');
  assert.ok(unlockBtn, '锁住的行要有明确的解锁按钮');
  assert.equal(unlockBtn.textContent, '解锁查看');

  // 点解锁查看：取消锁（落库 locked=false）、恢复正常，不粘贴。
  unlockBtn.emit('click', { target: unlockBtn });
  await h.settle();
  assert.deepEqual(lockCalls, [[3, false]], '点解锁直接调 clipboard.Locked 传 false');
  assert.deepEqual(pasteCalls, [], '第一次点只解锁，不粘贴');
  item = h.list().querySelector('.clip-row');
  assert.equal(item.classList.contains('is-locked'), false, '解锁后恢复原样');
  assert.ok(textOf(item).includes('私密原文'), '解锁后看得到原文');
  assert.equal(item.querySelector('.clip-note').textContent, '我的批注', '批注单独一行显示');
  const lockAct = item.querySelector('.clip-act[data-act="lock"]');
  assert.ok(lockAct, '恢复后行内锁图标回来');
  assert.equal(lockAct.getAttribute('aria-pressed'), null, '解锁后的锁图标不亮着');
  assert.equal(lockAct.dataset.tip, '加锁');
  assert.equal(h.el('lock').textContent, '加锁', '底栏锁按钮也回到加锁');
  assert.equal(h.el('selectionBar').hidden, false, '解锁后选中条出现');

  // 再点一下才是粘贴。
  item.emit('click', { target: item });
  await h.settle();
  assert.deepEqual(pasteCalls, [3], '解锁后再点才粘贴');

  // 收起再呼出：已经取消锁了，不会又糊上。
  h.fireHidden(3);
  await h.settle();
  h.fireShown();
  await h.settle();
  item = h.list().querySelector('.clip-row');
  assert.equal(item.classList.contains('is-locked'), false, '解锁后收起再呼出不再糊上');
  assert.ok(textOf(item).includes('私密原文'));
});

test('行内加锁与批注：行上直接点，不用先选中', async () => {
  const row = { id: 5, kind: 'text', preview: '正文', text: '正文', note: '', tags: [], locked: false, favorite: false, pinned: false, files: [], source: 'notepad', createdAt: 1, lastUsedAt: 2 };
  const lockCalls = [];
  const h = await readyHarness({
    rows: [row],
    hostOverrides: {
      get: async id => ({ ...row, id }),
      locked: async (id, value) => { lockCalls.push([id, value]); row.locked = value; return { ...row }; }
    }
  });
  const rowNode = () => h.list().querySelector('.clip-row');

  const lockAct = rowNode().querySelector('.clip-act[data-act="lock"]');
  assert.ok(lockAct, '行内要有加锁按钮');
  h.list().emit('click', { target: lockAct });
  await h.settle();
  assert.deepEqual(lockCalls, [[5, true]], '点行内加锁直接调 clipboard.Locked');
  assert.ok(rowNode().classList.contains('is-locked'), '锁上后行变成马赛克');

  // 点整行也等于解锁查看：直接取消锁、恢复正常。
  rowNode().emit('click', { target: rowNode() });
  await h.settle();
  assert.deepEqual(lockCalls, [[5, true], [5, false]], '点锁着的行直接取消锁');
  const after = rowNode();
  assert.equal(after.classList.contains('is-locked'), false);
  assert.equal(after.querySelector('.clip-act[data-act="lock"]').getAttribute('aria-pressed'), null, '解锁后的锁图标不亮着');

  // 批注按钮打开批注弹窗
  const noteAct = after.querySelector('.clip-act[data-act="note"]');
  assert.ok(noteAct, '行内要有批注按钮');
  h.list().emit('click', { target: noteAct });
  await h.settle();
  assert.equal(h.el('panel').hidden, false, '点批注按钮打开批注弹窗');
});

test('多选时点整条也能勾上/取消，不粘贴', async () => {
  const rows = [
    { id: 11, kind: 'image', preview: '图一', text: '', tags: [], favorite: false, pinned: false, files: [], source: 'notepad', createdAt: 1, lastUsedAt: 2, width: 10, height: 10, thumbHash: 't' },
    { id: 12, kind: 'image', preview: '图二', text: '', tags: [], favorite: false, pinned: false, files: [], source: 'notepad', createdAt: 1, lastUsedAt: 2, width: 10, height: 10, thumbHash: 't' }
  ];
  const pasteCalls = [];
  const h = await readyHarness({ rows, hostOverrides: { paste: async id => { pasteCalls.push(id); return { pasted: true }; } } });
  const rowNodes = () => h.list().querySelectorAll('.clip-row');
  const boxes = () => h.list().querySelectorAll('.clip-pick');

  // 点第一条前面的小方框，进入多选。
  boxes()[0].checked = true;
  boxes()[0].emit('click');
  await h.settle();
  assert.equal(h.el('pickInfo').textContent, '已勾 1 条');

  // 点第二条整条：勾上（小方框也跟着勾），不粘贴。
  rowNodes()[1].emit('click', { target: rowNodes()[1] });
  await h.settle();
  assert.equal(h.el('pickInfo').textContent, '已勾 2 条');
  assert.equal(boxes()[1].checked, true, '点整条后小方框也应勾上');
  assert.deepEqual(pasteCalls, [], '多选时点整条不粘贴');

  // 再点这一条整条：取消勾选。
  rowNodes()[1].emit('click', { target: rowNodes()[1] });
  await h.settle();
  assert.equal(h.el('pickInfo').textContent, '已勾 1 条');
  assert.equal(boxes()[1].checked, false, '再点整条应取消勾选');
  assert.deepEqual(pasteCalls, []);
});

test('点行尾「一摞 n/N」按钮跳到一摞页', async () => {
  const stashRow = { id: 8, kind: 'text', preview: '积的', text: '积的', tags: [], favorite: false, pinned: false, files: [], source: 'notepad', createdAt: 1, lastUsedAt: 2, stashId: 7, stashPos: 1, stashCount: 2 };
  const kinds = [];
  const h = await readyHarness({
    rows: [stashRow],
    hostOverrides: {
      list: async payload => {
        kinds.push(payload.kind || '');
        if (payload.kind === 'stash') return { rows: [], stashes: [], total: 0, pages: 1, page: 1 };
        return { rows: [{ ...stashRow }], total: 1, pages: 1, page: 1 };
      }
    }
  });
  const tag = h.list().querySelector('.clip-stash-tag');
  assert.ok(tag, '行尾要有一摞标签');
  assert.equal(tag.tagName, 'BUTTON', '标签应是可按的按钮');
  assert.equal(tag.textContent, '一摞 1/2');
  tag.emit('click', { target: tag });
  await h.settle();
  const stashTab = h.dom.tabs.find(tab => tab.dataset.tab === 'stash');
  assert.equal(stashTab.getAttribute('aria-selected'), 'true', '点标签应切到一摞页');
  assert.equal(kinds.at(-1), 'stash', '切过去后按一摞查询');
});

test('底栏加锁：调 clipboard.Locked，锁上后列表糊住，按钮变解锁', async () => {
  const row = { id: 4, kind: 'text', preview: '普通文字', text: '普通文字', note: '', tags: [], locked: false, favorite: false, pinned: false, files: [], source: 'notepad', createdAt: 1, lastUsedAt: 2 };
  const lockCalls = [];
  const h = await readyHarness({
    rows: [row],
    hostOverrides: {
      get: async id => ({ ...row, id }),
      locked: async (id, value) => { lockCalls.push([id, value]); row.locked = value; return { ...row }; }
    }
  });
  let item = h.list().querySelector('.clip-row');
  assert.equal(item.classList.contains('is-locked'), false, '没锁的条目正常显示');
  item.emit('click', { target: item });
  await h.settle();
  assert.equal(h.el('lock').textContent, '加锁', '选中后底栏是加锁');
  h.el('lock').emit('click');
  await h.settle();
  assert.deepEqual(lockCalls, [[4, true]], '点加锁调 clipboard.Locked 传 true');
  item = h.list().querySelector('.clip-row');
  assert.ok(item.classList.contains('is-locked'), '锁上后列表糊住');
  assert.equal(h.el('lock').textContent, '解锁', '按钮变成解锁');

  h.el('lock').emit('click');
  await h.settle();
  assert.deepEqual(lockCalls, [[4, true], [4, false]], '再点解锁传 false');
  item = h.list().querySelector('.clip-row');
  assert.equal(item.classList.contains('is-locked'), false, '解锁后恢复显示');
});

test('收藏分组：收藏页签才出分组标签，点组按组筛，行内列出自定义组名', async () => {
  const rows = [
    { id: 1, kind: 'text', preview: '甲', text: '甲', tags: [], favorite: true, pinned: false, files: [], source: 'notepad', createdAt: 1, lastUsedAt: 3, favGroups: [{ id: 11, name: '工作' }] },
    { id: 2, kind: 'text', preview: '乙', text: '乙', tags: [], favorite: true, pinned: false, files: [], source: 'notepad', createdAt: 1, lastUsedAt: 2, favGroups: [] },
  ];
  const listCalls = [];
  const h = await readyHarness({
    rows,
    hostOverrides: {
      favoriteGroups: async () => ({ groups: [{ id: 11, name: '工作', count: 1 }, { id: 12, name: '素材', count: 0 }], total: 2, default: 1 }),
      list: async payload => {
        listCalls.push({ ...payload });
        return { rows: rows.map(row => ({ ...row })), total: rows.length, pages: 1, page: 1 };
      },
    },
  });
  assert.equal(h.el('favGroups').hidden, true, '历史页签不露收藏分组');
  const favoriteTab = h.dom.tabs.find(tab => tab.dataset.tab === 'favorite');
  favoriteTab.emit('click');
  await h.settle();
  assert.equal(h.el('favGroups').hidden, false, '收藏页签要露分组标签');
  assert.equal(listCalls.at(-1).favorite, true);
  assert.equal(listCalls.at(-1).group, -1, '一进收藏先看默认分组');

  const chips = h.el('favGroups').querySelectorAll('.clip-fav-chip');
  const labels = chips.map(chip => (chip.textContent || '') + chip.children.map(node => node.textContent).join(''));
  assert.equal(labels.some(text => text.includes('全部')), false, '不要「全部」标签，默认就是兜底');
  assert.ok(labels.some(text => text.includes('默认') && text.includes('1')), '默认标签带默认分组数');
  assert.ok(labels.some(text => text.includes('工作') && text.includes('1')), '自定义分组带组内条数');
  assert.ok(labels.some(text => text.includes('新分组')), '带新建分组入口');
  const workChip = chips.find(chip => chip.dataset.favGroup === '11');
  assert.ok(workChip);
  h.el('favGroups').emit('click', { target: workChip });
  await h.settle();
  assert.equal(listCalls.at(-1).group, 11, '点分组后按组筛');
  assert.equal(listCalls.at(-1).favorite, true);

  // 选中自定义分组后冒出「改名」「删除」，且只在当前自定义分组下出现。
  const manageButtons = h.el('favGroups').querySelectorAll('.clip-fav-manage button').map(node => node.textContent);
  assert.deepEqual(manageButtons, ['改名', '删除']);
  // 收藏页里行内用小字列出它挂的组名（默认分组不列）。
  const rowTexts = h.list().querySelectorAll('.clip-fav-tag').map(node => node.textContent);
  assert.deepEqual(rowTexts, ['工作']);

  // 切回历史页签：分组标签收起，行内也不再列出组名。
  h.dom.tabs.find(tab => tab.dataset.tab === 'history').emit('click');
  await h.settle();
  assert.equal(h.el('favGroups').hidden, true);
  assert.deepEqual(h.list().querySelectorAll('.clip-fav-tag'), []);
  assert.equal(listCalls.at(-1).favorite, false);
  assert.equal('group' in listCalls.at(-1), false, '历史页签不传 group 筛选');
});

test('记录与容量不再放快捷键裸输入，保存只局部更新不写回 hotkey；隐私/清理/格式提醒仍在', async () => {
  const html = fs.readFileSync(path.join(ROOT, 'renderer', 'clipboard-history.html'), 'utf8');
  const script = fs.readFileSync(path.join(ROOT, 'renderer', 'clipboard-history.js'), 'utf8');
  const css = fs.readFileSync(path.join(ROOT, 'renderer', 'clipboard-history.css'), 'utf8');
  assert.equal(html.includes('id="clipHotkey"'), false, '记录与容量里不再重复快捷键输入');
  assert.doesNotMatch(html, /打开历史的快捷键/, '旧快捷键段标题移除');
  assert.equal(/clipHotkey/.test(script), false, '脚本不再引用被移除的快捷键输入');
  assert.match(html, /不联网、不上传，也不会自动发给任何人/, '开启隐私说明保留');
  assert.match(html, /超过范围的旧记录会被清理，收藏、置顶和被批注组引用的不动/, '容量清理保护说明保留');
  assert.match(html, /原来的格式不会保留；收藏和批注不受影响/, '格式风险说明保留');
  assert.match(script, /按现在的范围清掉的旧记录，找不回来了/, '清理前安全确认保留');
  assert.match(css, /\.clip-foot\s*\{[^}]*flex-wrap:\s*wrap/);
  assert.match(css, /\.clip-selection, \.clip-picked \{[^}]*flex-wrap:\s*wrap/);

  const patches = [];
  const h = await readyHarness({ hostOverrides: { updateClipboard: async patch => { patches.push(patch); return {}; } } });
  h.el('openSettings').emit('click');
  await h.settle();
  // 改一个保留档，确认保存带其它字段但不带 hotkey（让主进程保留现有值）。
  const retentionButtons = h.el('retention').querySelectorAll('button');
  const seven = retentionButtons.find(button => button.dataset.value === '7');
  h.el('retention').emit('click', { target: seven });
  h.el('settingsSave').emit('click');
  await h.settle();
  assert.equal(patches.length, 1, '保存发一次局部更新');
  assert.equal('hotkey' in patches[0], false, '不写回旧值也不写回默认值');
  assert.equal(patches[0].retentionDays, 7);
  assert.equal(patches[0].maxHistoryItems, 1000);
  assert.equal(patches[0].maxStorageBytes, 2147483648);
  assert.deepEqual(Array.from(patches[0].excludedApps), []);
  assert.equal(h.el('settingsModal').hidden, true, '保存成功关弹窗');

  const failing = await readyHarness({ hostOverrides: { updateClipboard: async () => { throw new Error('设置没有保存成功'); } } });
  failing.el('openSettings').emit('click');
  await failing.settle();
  failing.el('settingsSave').emit('click');
  await failing.settle();
  assert.match(failing.el('usageInfo').textContent, /设置没保存成功/);
});

test('多选复制并粘贴：实际传 paste:true并提示上个窗口，复制所选与忙提示一致且不改旧操作', async () => {
  const html = fs.readFileSync(path.join(ROOT, 'renderer', 'clipboard-history.html'), 'utf8');
  assert.match(html, /id="copyMany"[^>]*>复制所选</, '保留复制所选');
  const sendTag = html.match(/<button[^>]*id="sendMany"[^>]*>[^<]*<\/button>/)[0];
  assert.match(sendTag, />复制并粘贴</, '改称复制并粘贴');
  assert.doesNotMatch(html, /发送所选/, '旧发送所选文案移除');
  assert.match(sendTag, /data-tip="[^"]*上个窗口/, '提示粘贴到上个窗口');
  assert.match(sendTag, /aria-label="[^"]*上个窗口/);

  const rows = [
    { id: 21, kind: 'text', preview: '甲', text: '甲', tags: [], favorite: false, pinned: false, files: [], source: 'notepad', createdAt: 1, lastUsedAt: 2 },
    { id: 22, kind: 'text', preview: '乙', text: '乙', tags: [], favorite: false, pinned: false, files: [], source: 'notepad', createdAt: 1, lastUsedAt: 2 }
  ];
  const calls = [];
  let finishMany;
  const h = await readyHarness({ rows, hostOverrides: { copyMany: (ids, options) => { calls.push({ ids: [...ids], options }); return new Promise(resolve => { finishMany = resolve; }); } } });
  const boxes = h.list().querySelectorAll('.clip-pick');
  for (const box of boxes) { box.checked = true; box.emit('click'); }
  await h.settle();
  assert.equal(h.el('pickInfo').textContent, '已勾 2 条');

  // 复制并粘贴：传 paste:true，忙时两个按钮都禁用，提示一致。
  h.el('sendMany').emit('click');
  await h.settle();
  assert.equal(calls.length, 1);
  assert.deepEqual(JSON.parse(JSON.stringify(calls[0])), { ids: [21, 22], options: { paste: true } });
  assert.equal(h.el('copyMany').disabled, true);
  assert.equal(h.el('sendMany').disabled, true);
  assert.match(h.el('status').textContent, /正在复制并粘贴 2 条/);
  finishMany({ copied: true, pasted: false });
  await h.settle();
  assert.match(h.el('status').textContent, /没粘贴到上个窗口/);
  assert.equal(h.el('copyMany').disabled, false, '失败后按钮恢复');
  assert.equal(h.el('sendMany').disabled, false);

  // 复制所选：不粘贴，传 paste:false，忙提示同口径。
  finishMany = null;
  h.el('copyMany').emit('click');
  await h.settle();
  assert.equal(calls.length, 2);
  assert.deepEqual(JSON.parse(JSON.stringify(calls[1])), { ids: [21, 22], options: { paste: false } });
  assert.match(h.el('status').textContent, /正在复制 2 条/);
  finishMany({ copied: true, pasted: false });
  await h.settle();
  assert.match(h.el('status').textContent, /已复制 2 条.*按 Ctrl\+V 粘贴/);

  // 粘贴成功时不报错，也不保留旧错误。
  h.el('sendMany').emit('click');
  await h.settle();
  finishMany({ copied: true, pasted: true });
  await h.settle();
  assert.equal(calls.length, 3);
  assert.equal(h.el('copyMany').disabled, false);
  assert.equal(h.el('sendMany').disabled, false);
});
