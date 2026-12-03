'use strict';
// 剪贴板历史窗：sender/mainFrame/token 闸、参数透传、复制/粘贴交付、文件失效提示。
const { test } = require('node:test');
const assert = require('node:assert/strict');
const { installClipboardWindow } = require('../main/clipboard-window.cjs');

function makeHarness({ store, service, settings, nativeImage } = {}) {
  const handlers = new Map();
  const ipcMain = { handle: (name, fn) => handlers.set(name, fn) };
  const instances = [];
  class FakeWindow {
    constructor(options) {
      this.options = options;
      this.destroyed = false;
      this.visible = false;
      this.events = new Map();
      this.mainFrame = { url: 'file://' };
      this.webContents = {
        mainFrame: this.mainFrame,
        send: () => {},
        on: () => {},
        once: () => {}
      };
      instances.push(this);
    }
    isDestroyed() { return this.destroyed; }
    isVisible() { return this.visible; }
    isMinimized() { return false; }
    show() { this.visible = true; }
    hide() { this.visible = false; }
    focus() {}
    restore() {}
    destroy() { this.destroyed = true; }
    removeMenu() {}
    loadFile() { return Promise.resolve(); }
    on(name, fn) { this.events.set(name, fn); }
    once(name, fn) { this.events.set(name, fn); }
  }
  const api = installClipboardWindow({
    BrowserWindow: FakeWindow,
    ipcMain,
    rendererFile: 'renderer/clipboard-history.html',
    preloadFile: 'main/clipboard-preload.cjs',
    iconFile: 'assets/app-icon.ico',
    theme: { bind: () => {} },
    nativeImage,
    store,
    service,
    settings,
    getPasteTarget: () => ({ hwnd: 777, pid: 4242 })
  });
  return { handlers, api, instances };
}

function senderEvent(window, { mainFrame = true } = {}) {
  return {
    sender: window.webContents,
    senderFrame: mainFrame ? window.webContents.mainFrame : { url: 'child' }
  };
}

const fakeStore = () => ({
  list: async payload => ({ rows: [{ id: 1, kind: 'text', preview: 'hi', tags: [], favorite: false, pinned: false, files: [], source: 'notepad', createdAt: 1, lastUsedAt: 2 }], total: 1, page: payload.page || 1, pages: 1, pageSize: 50 }),
  get: async id => ({ id, kind: 'files', files: [id === 3 ? 'C:\\gone.txt' : 'C:\\here.txt'], tags: [], note: '', favorite: false }),
  contentOf: async () => ({ parts: [{ format: 'text', bytes: Buffer.concat([Buffer.from('hi', 'utf16le'), Buffer.from([0, 0])]) }] }),
  readBlob: async () => Buffer.from('png'),
  setFavorite: async (id, value) => ({ id, favorite: value }),
  setNote: async (id, text) => ({ id, note: text }),
  setTags: async (id, tags) => ({ id, tags }),
  removeHistory: async id => ({ id }),
  stats: async () => ({ history: 1, blobs: 0, dbBytes: 0 }),
  cleanup: async ({ dryRun } = {}) => ({ count: dryRun ? 2 : 0, removed: dryRun ? 0 : 2 })
});
const fakeService = () => ({
  status: () => ({ phase: 'ready' }),
  publish: async () => ({ ok: true }),
  paste: async () => true,
  setExcludedApps: () => 0
});
const fakeSettings = clipboard => ({
  getClipboard: () => clipboard,
  updateClipboard: (patch, { strict } = {}) => ({ ...clipboard, ...patch })
});

test('错误 sender / 子 frame / 错 token 拒绝请求', async () => {
  const { handlers, api } = makeHarness({ store: fakeStore(), service: fakeService(), settings: fakeSettings({ enabled: true }) });
  const window = await api.show().then(() => api.getWindow());
  const token = api.token();
  // sender 不是这个窗口：直接拒绝。
  await assert.rejects(() => handlers.get('clip:list')({ sender: {}, senderFrame: {} }, { token }), /已失效/);
  // 子 frame：即使 sender 对，mainFrame 不对也拒绝。
  const child = senderEvent(window, { mainFrame: false });
  await assert.rejects(() => handlers.get('clip:list')(child, { token }), /已失效/);
  // token 不对。
  await assert.rejects(() => handlers.get('clip:list')(senderEvent(window), { token: 'wrong' }), /已失效/);
});

test('便签墙图片导入只收授权主框架的图片字节，入库后才导出', async () => {
  const calls = [];
  const store = { ...fakeStore(),
    createPanelImage: async (bytes, order) => (calls.push([bytes, order]), { row: { id: 4, panelOrder: order } }),
    exportPanel: async () => (calls.push('export'), { file: 'test-panel.json', skipped: [] }) };
  const { handlers, api } = makeHarness({ store, service: fakeService(), settings: fakeSettings({ enabled: true }) });
  await api.show();
  const win = api.getWindow(), token = api.token();
  const run = handlers.get('clip:panel-image');
  await assert.rejects(run(senderEvent(win, { mainFrame: false }), { token, order: 4, bytes: Uint8Array.of(1) }), /失效/);
  await assert.rejects(run(senderEvent(win), { token, order: 0, bytes: Uint8Array.of(1) }), /格位无效/);
  await assert.rejects(run(senderEvent(win), { token, order: 4, bytes: 'C:\\private.png' }), /图片无效/);
  assert.deepEqual(calls, []);
  const bytes = Uint8Array.of(1);
  const result = await run(senderEvent(win), { token, order: 4, bytes });
  assert.deepEqual(calls, [[bytes, 4], 'export']);
  assert.equal(result.row.panelOrder, 4);
});

test('合法请求透传筛选与页码；copy 走真实发布路径', async () => {
  const published = [];
  const store = fakeStore();
  const service = { ...fakeService(), publish: async parts => published.push(parts) };
  const { handlers, api } = makeHarness({ store, service, settings: fakeSettings({ enabled: true }) });
  const window = await api.show().then(() => api.getWindow());
  const token = api.token();
  const list = await handlers.get('clip:list')(senderEvent(window), { token, query: '情况', kind: 'text', favorite: true, page: 3 });
  assert.equal(list.page, 3);
  assert.equal(list.total, 1);
  const copy = await handlers.get('clip:copy')(senderEvent(window), { token, id: 1 });
  assert.equal(copy.copied, true);
  assert.equal(published.length, 1);
  assert.equal(published[0][0].format, 'text');
});

test('定向粘贴：目标窗口在就交 helper；helper 说没接住就明说请手动粘贴', async () => {
  const store = fakeStore();
  const calls = [];
  const { handlers, api } = makeHarness({ store, service: {
    ...fakeService(), publish: async () => ({ ok: true }), paste: async target => { calls.push(target); return false; }
  }, settings: fakeSettings({ enabled: true }) });
  const window = await api.show().then(() => api.getWindow());
  const token = api.token();
  const result = await handlers.get('clip:paste')(senderEvent(window), { token, id: 1 });
  assert.equal(result.copied, true);
  assert.equal(result.pasted, false);
  assert.match(result.message, /Ctrl\+V/);
  assert.deepEqual(calls, [{ hwnd: 777, pid: 4242 }]);
});

test('文件条目：源文件不在了就返回 missingFiles，不假装附件可用', async () => {
  const fsNode = require('node:fs');
  const os = require('node:os');
  const pathNode = require('node:path');
  const here = pathNode.join(os.tmpdir(), `cg-exists-${process.pid}-${Date.now()}.txt`);
  fsNode.writeFileSync(here, 'x');
  const store = { ...fakeStore(),
    get: async id => ({ id, kind: 'files', files: [id === 3 ? 'C:\\gone.txt' : here], tags: [], note: '', favorite: false }) };
  try {
    const { handlers, api } = makeHarness({ store, service: fakeService(), settings: fakeSettings({ enabled: true }) });
    const window = await api.show().then(() => api.getWindow());
    const token = api.token();
    const gone = await handlers.get('clip:get')(senderEvent(window), { token, id: 3 });
    assert.deepEqual(gone.missingFiles, ['C:\\gone.txt']);
    const present = await handlers.get('clip:get')(senderEvent(window), { token, id: 4 });
    assert.deepEqual(present.missingFiles, [], '存在的文件不误报失效');
  } finally { try { fsNode.unlinkSync(here); } catch { /* 已删除。 */ } }
});

test('开关与暂停：只改持久设置，内存对象随请求更新', async () => {
  const clipboard = { enabled: false, paused: false, hotkey: 'Ctrl+Alt+V', retentionDays: 30, maxHistoryItems: 1000, maxStorageBytes: 2147483648, excludedApps: [] };
  let calls = 0;
  const { handlers, api } = makeHarness({ store: fakeStore(), service: fakeService(), settings: {
    getClipboard: () => clipboard,
    updateClipboard: patch => { calls++; return { ...clipboard, ...patch }; }
  } });
  const window = await api.show().then(() => api.getWindow());
  const token = api.token();
  const enabled = await handlers.get('clip:set-enabled')(senderEvent(window), { token, enabled: true });
  assert.equal(enabled.enabled, true);
  const paused = await handlers.get('clip:set-paused')(senderEvent(window), { token, paused: true });
  assert.equal(paused.paused, true);
  assert.equal(calls, 2);
});

test('清理预检与执行使用同一份设置；未确认前不删', async () => {
  const store = fakeStore();
  const { handlers, api } = makeHarness({ store, service: fakeService(), settings: fakeSettings({ enabled: true, retentionDays: 30, maxHistoryItems: 1000, maxStorageBytes: 2147483648 }) });
  const window = await api.show().then(() => api.getWindow());
  const token = api.token();
  const preview = await handlers.get('clip:cleanup-preview')(senderEvent(window), { token });
  assert.equal(preview.count, 2);
  const executed = await handlers.get('clip:cleanup')(senderEvent(window), { token });
  assert.equal(executed.removed, 2);
});

test('备注与标签只接收严格形状', async () => {
  const { handlers, api } = makeHarness({ store: fakeStore(), service: fakeService(), settings: fakeSettings({ enabled: true }) });
  const window = await api.show().then(() => api.getWindow());
  const token = api.token();
  await assert.rejects(() => handlers.get('clip:note')(senderEvent(window), { token, id: 1, text: 'x'.repeat(4001) }), /备注无效/);
  await assert.rejects(() => handlers.get('clip:tags')(senderEvent(window), { token, id: 1, tags: Array.from({ length: 21 }, () => 'a') }), /标签无效/);
});

test('关窗请求有回执：stay 不收起、hide 才收起；无回执超时安全收起；旧回执不误伤新请求', async () => {
  const h = makeHarness({ store: fakeStore(), service: fakeService(), settings: fakeSettings({ enabled: true }) });
  const shown = await h.api.show();
  const win = h.instances.at(-1);
  const sent = [];
  win.webContents.send = (channel, ...args) => { sent.push([channel, ...args]); };
  win.visible = true;
  const close = () => { let prevented = false; win.events.get('close')({ preventDefault() { prevented = true; } }); return prevented; };
  const ack = (id, action) => h.handlers.get('clip:close-ack')(senderEvent(win), { token: h.api.token(), id, action });

  assert.equal(close(), true, '关窗先拦下来问页面');
  const first = sent.find(item => item[0] === 'clip:close-request');
  assert.ok(first && Number.isInteger(first[1]), '要带请求号');
  const stay = await ack(first[1], 'stay');
  assert.equal(stay.applied, true);
  assert.equal(win.visible, true, 'stay：预览已关，窗口留着');

  // 列表状态：回执 hide 才收起
  close();
  const second = sent.filter(item => item[0] === 'clip:close-request').at(-1);
  assert.notEqual(second[1], first[1], '每次请求一个新号');
  await ack(second[1], 'hide');
  assert.equal(win.visible, false, 'hide 回执才收起窗口');

  // 旧回执不能把新请求当已处理
  win.visible = true;
  close();
  const third = sent.filter(item => item[0] === 'clip:close-request').at(-1);
  close();
  const fourth = sent.filter(item => item[0] === 'clip:close-request').at(-1);
  const stale = await ack(third[1], 'stay');
  assert.equal(stale.applied, false, '晚到的旧回执不算数');
  assert.equal(win.visible, true);
  await ack(fourth[1], 'stay');

  // 页面不回执：超时后安全收起，不把窗锁死
  win.visible = true;
  close();
  await new Promise(resolve => setTimeout(resolve, 420));
  assert.equal(win.visible, false, '没有回执要安全收起');
});

test('关窗请求被新呼出作废：旧超时与旧回执都不能把新窗口藏起来；dispose 清掉定时器', async () => {
  const h = makeHarness({ store: fakeStore(), service: fakeService(), settings: fakeSettings({ enabled: true }) });
  await h.api.show();
  const win = h.instances.at(-1);
  const sent = [];
  win.webContents.send = (channel, ...args) => { sent.push([channel, ...args]); };
  win.visible = true;
  const close = () => { let prevented = false; win.events.get('close')({ preventDefault() { prevented = true; } }); return prevented; };
  const ack = (id, action) => h.handlers.get('clip:close-ack')(senderEvent(win), { token: h.api.token(), id, action });

  close();
  const pendingId = sent.filter(item => item[0] === 'clip:close-request').at(-1)[1];
  // 320ms 内又被呼出：旧请求作废
  await h.api.show();
  win.visible = true;
  await new Promise(resolve => setTimeout(resolve, 420));
  assert.equal(win.visible, true, '旧超时不能把新呼出的窗口藏起来');
  const stale = await ack(pendingId, 'hide');
  assert.equal(stale.applied, false);
  assert.equal(win.visible, true, '旧回执也不能藏新窗口');

  // dispose 时把未完成的定时器清掉
  close();
  h.api.dispose();
  await new Promise(resolve => setTimeout(resolve, 400));
  assert.equal(win.destroyed, true, 'dispose 已销毁窗口');
});

for(const format of ['text','png','files']) test('复制成功后自动收起剪贴板：'+format,async()=>{
 const parts=[format==='files'?{format,paths:['C:\\example.txt']}:{format,bytes:Buffer.from(format==='text'?'hi':'data')}];let sent=0;
 const h=makeHarness({store:{...fakeStore(),contentOf:async()=>({parts})},service:{...fakeService(),publish:async value=>{assert.deepEqual(value,parts);sent++;}},settings:fakeSettings({enabled:true})});
 await h.api.show();const win=h.api.getWindow();assert.equal(win.visible,true);
 const result=await h.handlers.get('clip:copy')(senderEvent(win),{token:h.api.token(),id:1});
 assert.equal(result.copied,true);assert.equal(sent,1);assert.equal(win.visible,false);h.api.dispose();
});

test('复制失败保留剪贴板面板；非复制操作不收起',async()=>{
 const h=makeHarness({store:fakeStore(),service:{...fakeService(),publish:async()=>{throw new Error('发布失败');}},settings:fakeSettings({enabled:true})});
 await h.api.show();const win=h.api.getWindow();const payload={token:h.api.token(),id:1};
 await assert.rejects(()=>h.handlers.get('clip:copy')(senderEvent(win),payload),/发布失败/);assert.equal(win.visible,true);
 await h.handlers.get('clip:list')(senderEvent(win),{token:h.api.token()});assert.equal(win.visible,true);h.api.dispose();
});

test('在途复制成功不能藏掉重新呼出的剪贴板面板',async()=>{
 let finish;const h=makeHarness({store:fakeStore(),service:{...fakeService(),publish:()=>new Promise(resolve=>finish=resolve)},settings:fakeSettings({enabled:true})});
 await h.api.show();const win=h.api.getWindow();const pending=h.handlers.get('clip:copy')(senderEvent(win),{token:h.api.token(),id:1});
 await new Promise(resolve=>setImmediate(resolve));assert.equal(typeof finish,'function');h.api.hide();await h.api.show();finish();await pending;
 assert.equal(win.visible,true);h.api.dispose();
});

test('文件图片条目：复制成图片只发布 png，不把文件列表一起发出去', async () => {
  const fsNode = require('node:fs');
  const os = require('node:os');
  const pathNode = require('node:path');
  const dir = fsNode.mkdtempSync(pathNode.join(os.tmpdir(), `cg-copy-image-${process.pid}-`));
  const file = pathNode.join(dir, '素材.png');
  // fullImageOf 只认 PNG 头：头部对上就原样返回，不解码整图。
  fsNode.writeFileSync(file, Buffer.concat([Buffer.from([137, 80, 78, 71, 13, 10, 26, 10]), Buffer.alloc(32, 7)]));
  const published = [];
  const store = { ...fakeStore(),
    get: async id => ({ id, kind: 'files', files: [file], thumbHash: 'a'.repeat(64), tags: [], note: '', favorite: false }),
    readBlob: async () => Buffer.concat([Buffer.from([137, 80, 78, 71, 13, 10, 26, 10]), Buffer.alloc(32, 7)]) };
  try {
    const { handlers, api } = makeHarness({ store,
      service: { ...fakeService(), publish: async parts => published.push(parts) },
      settings: fakeSettings({ enabled: true }), nativeImage: {} });
    const window = await api.show().then(() => api.getWindow());
    const token = api.token();
    const result = await handlers.get('clip:copy')(senderEvent(window), { token, id: 5 });
    assert.equal(result.copied, true);
    assert.equal(published.length, 1);
    assert.deepEqual(published[0].map(part => part.format), ['png']);
    assert.ok(published[0][0].bytes.length > 8);
  } finally {
    fsNode.rmSync(dir, { recursive: true, force: true });
  }
});

test('多个文件或混了别的：复制仍还原成文件列表，不硬变成图', async () => {
  const published = [];
  const store = { ...fakeStore(),
    get: async id => ({ id, kind: 'files', files: ['C:\\素材\\a.png', 'C:\\素材\\b.png'], thumbHash: null, tags: [], note: '', favorite: false }),
    contentOf: async () => ({ parts: [{ format: 'files', paths: ['C:\\素材\\a.png', 'C:\\素材\\b.png'] }] }) };
  const { handlers, api } = makeHarness({ store,
    service: { ...fakeService(), publish: async parts => published.push(parts) },
    settings: fakeSettings({ enabled: true }), nativeImage: {} });
  const window = await api.show().then(() => api.getWindow());
  const token = api.token();
  await handlers.get('clip:copy')(senderEvent(window), { token, id: 7 });
  assert.deepEqual(published[0].map(part => part.format), ['files']);
  assert.deepEqual(published[0][0].paths, ['C:\\素材\\a.png', 'C:\\素材\\b.png']);
});

test('文件图片条目：原文件不在了，复制成图片要明说读不出来', async () => {
  const store = { ...fakeStore(),
    get: async id => ({ id, kind: 'files', files: ['C:\\gone\\素材.png'], thumbHash: 'b'.repeat(64), tags: [], note: '', favorite: false }) };
  const { handlers, api } = makeHarness({ store, service: fakeService(), settings: fakeSettings({ enabled: true }), nativeImage: {} });
  const window = await api.show().then(() => api.getWindow());
  const token = api.token();
  await assert.rejects(() => handlers.get('clip:copy')(senderEvent(window), { token, id: 6 }), /读不出来/);
});


// GIF 条目：复制/粘贴发的是原文件路径 + 原始 GIF 字节，不把首帧转成 PNG。
function gifBytes(width = 16, height = 9) {
  const head = Buffer.from([71, 73, 70, 56, 57, 97, 0, 0, 0, 0, 128, 0, 0, 0, 0, 0, 255, 255, 255]);
  head.writeUInt16LE(width, 6);
  head.writeUInt16LE(height, 8);
  return Buffer.concat([head, Buffer.from([33, 249, 4, 4, 10, 0, 0, 0, 44, 0, 0, 0, 0, 1, 0, 1, 0, 0, 2, 2, 68, 1, 0, 59])]);
}

test('GIF 条目：复制走原文件 + 原 GIF 字节，两种格式一起发布', async () => {
  const fsNode = require('node:fs');
  const os = require('node:os');
  const pathNode = require('node:path');
  const dir = fsNode.mkdtempSync(pathNode.join(os.tmpdir(), 'jiegetu-gif-copy-'));
  const file = pathNode.join(dir, 'GIF-1111.gif');
  const bytes = gifBytes(120, 40);
  fsNode.writeFileSync(file, bytes);
  try {
    const published = [];
    const store = { ...fakeStore(), get: async id => ({ id, kind: 'files', files: [file], tags: [], note: '', favorite: false }) };
    const { handlers, api } = makeHarness({ store,
      service: { ...fakeService(), publish: async parts => published.push(parts) },
      settings: fakeSettings({ enabled: true }), nativeImage: {} });
    const window = await api.show().then(() => api.getWindow());
    const token = api.token();
    const result = await handlers.get('clip:copy')(senderEvent(window), { token, id: 11 });
    assert.equal(result.asGif, true);
    assert.equal(published.length, 1);
    assert.deepEqual(published[0].map(part => part.format), ['files', 'gif']);
    assert.deepEqual(published[0][0].paths, [file]);
    assert.equal(Buffer.from(published[0][1].bytes).equals(bytes), true);
  } finally {
    fsNode.rmSync(dir, { recursive: true, force: true });
  }
});

test('GIF 条目：原文件不在了，提示的是原文件没了，不说格式读不出', async () => {
  const store = { ...fakeStore(),
    get: async id => ({ id, kind: 'files', files: ['C:\\gone\\GIF-2222.gif'], tags: [], note: '', favorite: false }) };
  const { handlers, api } = makeHarness({ store, service: fakeService(), settings: fakeSettings({ enabled: true }), nativeImage: {} });
  const window = await api.show().then(() => api.getWindow());
  const token = api.token();
  await assert.rejects(() => handlers.get('clip:copy')(senderEvent(window), { token, id: 12 }), /原 GIF 文件已经不在了/);
});

test('clip:animation 交回原 GIF 字节与头部尺寸；非 GIF 条目返回 null', async () => {
  const fsNode = require('node:fs');
  const os = require('node:os');
  const pathNode = require('node:path');
  const dir = fsNode.mkdtempSync(pathNode.join(os.tmpdir(), 'jiegetu-gif-anim-'));
  const file = pathNode.join(dir, 'GIF-3333.gif');
  const bytes = gifBytes(1537, 226);
  fsNode.writeFileSync(file, bytes);
  try {
    const store = { ...fakeStore(),
      get: async id => (id === 21
        ? { id, kind: 'files', files: [file], tags: [], note: '', favorite: false }
        : { id, kind: 'files', files: ['C:\\素材\\a.png'], tags: [], note: '', favorite: false }) };
    const { handlers, api } = makeHarness({ store, service: fakeService(), settings: fakeSettings({ enabled: true }), nativeImage: {} });
    const window = await api.show().then(() => api.getWindow());
    const token = api.token();
    const found = await handlers.get('clip:animation')(senderEvent(window), { token, id: 21 });
    assert.equal(found.mime, 'image/gif');
    assert.equal(found.width, 1537);
    assert.equal(found.height, 226);
    assert.equal(Buffer.from(found.bytes).equals(bytes), true);
    const none = await handlers.get('clip:animation')(senderEvent(window), { token, id: 22 });
    assert.equal(none, null);
  } finally {
    fsNode.rmSync(dir, { recursive: true, force: true });
  }
});

test('列表把 GIF 文件条目标成 animation，普通图片文件不标', async () => {
  const store = { ...fakeStore(),
    list: async () => ({ rows: [
      { id: 1, kind: 'files', files: ['C:\\素材\\GIF-4444.gif'], tags: [], note: '', favorite: false },
      { id: 2, kind: 'files', files: ['C:\\素材\\b.png'], tags: [], note: '', favorite: false }
    ], total: 2, page: 1, pages: 1, pageSize: 50 }) };
  const { handlers, api } = makeHarness({ store, service: fakeService(), settings: fakeSettings({ enabled: true }), nativeImage: {} });
  const window = await api.show().then(() => api.getWindow());
  const token = api.token();
  const list = await handlers.get('clip:list')(senderEvent(window), { token });
  assert.equal(list.rows[0].animation, true);
  assert.equal(list.rows[1].animation, undefined);
});
