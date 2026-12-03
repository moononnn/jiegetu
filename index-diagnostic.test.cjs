'use strict';
const { test } = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');
const { EventEmitter } = require('node:events');
const tick = () => new Promise(resolve => setImmediate(resolve));

async function bootHarness({ failStatusSend = false, loading = false, packaged = false, portableExe } = {}) {
  const app = new EventEmitter(), handlers = new Map(), windows = [];
  let quitCalls = 0, active = false, scrolling = false, recording = false, hasReport = false, hooks, diagnosticChanged, tray;
  let started = 0, finished = 0;
  const sent = [], startOptions = [], shortcuts = new Map(), iconCalls = [], loginCalls = [];
  Object.assign(app, { getPath: () => path.resolve('test-not-written'), setPath() {}, setName() {}, getVersion: () => '0.0.0',
    requestSingleInstanceLock: () => true, whenReady: () => Promise.resolve(), quit() { quitCalls++; },
    isPackaged: packaged, getAppPath: () => '/fixture/app',
    setLoginItemSettings(value) { loginCalls.push({ method: 'set', value }); },
    getLoginItemSettings(value) { loginCalls.push({ method: 'get', value }); return { openAtLogin: true }; } });
  class Window extends EventEmitter {
    constructor(options) { super(); this.options = options; this.visible = false; this.maximized = false; this.minimized = false;
      this.webContents = new EventEmitter(); this.webContents.mainFrame = {};
      this.webContents.isLoading = () => loading;
      this.webContents.setWindowOpenHandler = () => {}; this.webContents.send = (...args) => { if (failStatusSend) throw new Error('frame unavailable'); sent.push(args); };
      windows.push(this); }
    isDestroyed() { return false; } async loadFile() { this.loaded = true; }
    removeMenu() { this.menuRemoved = true; }
    hide() { this.visible = false; } show() { this.visible = true; } focus() {}
    isMaximized() { return this.maximized; } isMinimized() { return this.minimized; }
    maximize() { this.maximized = true; this.emit('maximize'); }
    unmaximize() { this.maximized = false; this.emit('unmaximize'); }
    minimize() { this.minimized = true; } restore() { this.minimized = false; }
    close() { this.closePrevented = false; this.emit('close', { preventDefault: () => { this.closePrevented = true; } }); }
  }
  class Tray {
    constructor(icon) { tray = this; this.icon = icon; this.events = new Map(); } setToolTip() {} on(name, fn) { this.events.set(name, fn); } isDestroyed() { return false; }
    setContextMenu(menu) { this.menu = menu; } destroy() {}
  }
  const electron = { app, BrowserWindow: Window, Tray, Menu: { buildFromTemplate: items => items },
    session: { defaultSession: { setDisplayMediaRequestHandler() {} } },
    ipcMain: { handle: (name, fn) => handlers.set(name, fn) }, globalShortcut: { register: (key, fn) => { shortcuts.set(key, fn); return true; }, unregister(key) { shortcuts.delete(key); } },
    nativeImage: { createFromPath: file => { iconCalls.push(file); return { isEmpty: () => false, resize: options => { iconCalls.push(options); return { girlIcon: true }; } }; } } };
  const diagnostics = { state: () => ({ recording, writing: false, hasReport }), end() { recording = false; diagnosticChanged(); }, flush: async () => {} };
  const screenshot = { isActive: () => active, canFinishScroll: () => scrolling, getLastFile() {}, start(options) { started++; startOptions.push(options); },
    finishScroll() { finished++; scrolling = false; }, cancel() {}, dispose() {} };
  const context = { module: { exports: {} }, __dirname: path.resolve(__dirname, '../main'), Buffer, setTimeout,
    process: { on() {}, env: portableExe ? { PORTABLE_EXECUTABLE_FILE: portableExe } : {}, execPath: '/fixture/electron.exe', versions: { electron: 'test', chrome: 'test' }, platform: 'win32' }, console,
    require: name => name === 'electron' ? electron : name === 'node:fs' ? { mkdirSync() {}, appendFileSync() {} } :
      name === './screenshot.cjs' ? { installScreenshot(options) { hooks = options; return screenshot; } } :
      name === './settings.cjs' ? require('../main/settings.cjs') :
      name === './diagnostics.cjs' ? { createDiagnostics({ onChange }) { diagnosticChanged = onChange; return diagnostics; } } : require(name) };
  vm.runInNewContext(fs.readFileSync(path.join(__dirname, '../main/index.cjs'), 'utf8'), context);
  await tick();
  return { hooks, tray, windows, iconCalls, loginCalls, quitCalls: () => quitCalls, changed: () => diagnosticChanged(),
    setActive(value) { active = value; }, setScrolling(value) { scrolling = value; }, started: () => started, finished: () => finished, sent, startOptions, shortcuts,
    finishLoad() { loading = false; windows[0].webContents.emit('did-finish-load'); },
    setRecording(value) { recording = value; }, setHasReport(value) { hasReport = value; }, handlers };
}

for (const [packaged, portableExe] of [[false, undefined], [true, undefined], [true, 'D:\\Apps\\截个图.exe']]) {
  test(`自启目标与启动形态一致（packaged=${packaged}, portable=${Boolean(portableExe)}）`, async () => {
    const h = await bootHarness({ packaged, portableExe });
    const web = h.windows[0].webContents;
    h.handlers.get('shot:set-auto-launch')({ sender: web, senderFrame: web.mainFrame }, true);
    const expected = !packaged ? { path: '/fixture/electron.exe', args: ['/fixture/app'] }
      : portableExe ? { path: portableExe, args: [] } : {};
    assert.deepEqual(JSON.parse(JSON.stringify(h.loginCalls)), [
      { method: 'set', value: { ...expected, openAtLogin: true } }, { method: 'get', value: expected }
    ]);
  });
}

test('托盘使用纸卷箭头图片并高质量缩放至32px', async () => {
  const h = await bootHarness();
  assert.equal(h.iconCalls[0], path.resolve(__dirname, '../assets/tray-scroll.png'));
  assert.deepEqual(JSON.parse(JSON.stringify(h.iconCalls[1])), { width: 32, height: 32, quality: 'best' });
  assert.equal(h.tray.icon.girlIcon, true);
  assert.ok(fs.statSync(h.iconCalls[0]).size > 0);
});

for (const failStatusSend of [false, true]) test(`状态页发送与托盘刷新独立，托盘只留常用入口（sendFails=${failStatusSend}）`, async () => {
  const h = await bootHarness({ failStatusSend });
  assert.equal(h.quitCalls(), 0); assert.equal(h.windows[0].loaded, true);
  const item = label => h.tray.menu.find(entry => entry.label === label);
  assert.ok(item('截个图（F1）'), '托盘截图项带上当前快捷键');
  assert.equal(item('完成长截图'), undefined);
  assert.equal(item('打开最近截图'), undefined);
  assert.ok(item('打开截图文件夹')); assert.ok(item('设置…')); assert.ok(item('使用帮助')); assert.ok(item('退出截个图'));
  h.tray.events.get('click')(); assert.equal(h.started(), 1, '托盘左键直接截图');
  item('截个图（F1）').click(); assert.equal(h.started(), 2);
  if (!failStatusSend) {
    item('设置…').click(); assert.equal(h.sent.at(-1)[0], 'shot:focus-section'); assert.equal(h.sent.at(-1)[1], 'settings');
    item('使用帮助').click(); assert.equal(h.sent.at(-1)[1], 'help');
  }
  assert.equal(item('截图（F1）'), undefined, '旧标签不再出现');
  assert.equal(item('打开最近后台记录'), undefined, '后台记录收进设置页，不占托盘');
  assert.equal(item('取消当前截图'), undefined, '取消走 Esc，托盘不再列一项');
  assert.equal(item('诊断一次长截图'), undefined);
  assert.equal(item('结束诊断并收回截图'), undefined);
  assert.equal(h.handlers.has('shot:diagnose'), false); assert.equal(h.handlers.has('shot:diagnostic-stop'), false);
  for (const name of ['shot:set-hotkey', 'shot:set-auto-launch', 'shot:choose-save-folder']) assert.ok(h.handlers.has(name), `${name} 要能用`);
  h.setActive(true); h.changed(); assert.equal(item('完成长截图'), undefined, '普通框选不显示长截图完成');
  h.setScrolling(true); h.changed(); assert.equal(h.tray.menu[0].label, '完成长截图');
  item('完成长截图').click(); assert.equal(h.finished(), 1); assert.equal(item('完成长截图'), undefined, '收尾开始后立即撤掉菜单');
  h.setHasReport(true); h.setRecording(true); h.changed(); assert.equal(item('打开最近截图'), undefined);
  h.setRecording(false); h.setActive(false); h.hooks.onCaptureEnd();
  assert.equal(item('完成长截图'), undefined);
});
test('快捷键保留当前窗口，页面和托盘默认隐藏，页面不能伪造入口策略', async () => {
  const h=await bootHarness();
  h.shortcuts.get('F1')();assert.equal(h.startOptions.at(-1).hideControl,false);
  h.tray.events.get('click')();assert.equal(h.startOptions.at(-1),undefined);
  h.tray.menu.find(item=>item.label==='截个图（F1）').click();assert.equal(h.startOptions.at(-1),undefined);
  const web=h.windows[0].webContents;
  h.handlers.get('shot:start')({sender:web,senderFrame:web.mainFrame},{hideControl:false});
  assert.equal(h.startOptions.at(-1),undefined,'IPC参数不能改变主进程固定的页面入口策略');
});

test('自定义窗框保留原生缩放，窗口按钮最小化/最大化/还原，关闭只回托盘', async () => {
  const h = await bootHarness(), win = h.windows[0], web = win.webContents;
  const event = { sender: web, senderFrame: web.mainFrame };
  const invoke = name => h.handlers.get(name)(event);
  assert.equal(win.options.icon, path.resolve(__dirname, '../assets/app-icon.ico'));
  assert.ok(fs.statSync(win.options.icon).size > 0);
  assert.equal(win.options.frame, false); assert.equal(win.options.roundedCorners, true);
  assert.equal(win.options.resizable, true); assert.equal(win.options.minWidth, 580); assert.equal(win.menuRemoved, true);
  assert.equal(invoke('window:state').maximized, false);
  assert.equal(invoke('window:toggle-maximize'), undefined);
  assert.equal(h.sent.at(-1)[0], 'window:state'); assert.equal(h.sent.at(-1)[1].maximized, true);
  assert.equal(invoke('window:toggle-maximize'), undefined);
  assert.equal(h.sent.at(-1)[1].maximized, false);
  win.show(); invoke('window:minimize'); assert.equal(win.isMinimized(), true);
  h.tray.menu.find(item => item.label === '设置…').click();
  assert.equal(win.isMinimized(), false); assert.equal(win.visible, true);
  invoke('window:close'); assert.equal(win.closePrevented, true); assert.equal(win.visible, false);
  assert.equal(h.quitCalls(), 0);
  h.tray.menu.find(item => item.label === '退出截个图').click(); assert.equal(h.quitCalls(), 1);
});

test('原生最大化延迟生效时只由完成事件推送新状态', async () => {
  const h = await bootHarness(), win = h.windows[0], web = win.webContents;
  win.maximize = () => setImmediate(() => { win.maximized = true; win.emit('maximize'); });
  const event = { sender: web, senderFrame: web.mainFrame };
  assert.equal(h.handlers.get('window:toggle-maximize')(event), undefined);
  assert.equal(h.handlers.get('window:state')(event).maximized, false);
  await tick(); assert.equal(h.sent.at(-1)[0], 'window:state'); assert.equal(h.sent.at(-1)[1].maximized, true);
});

test('窗口IPC拒绝外来窗口和子框架，不接受可执行的泛型窗口指令', async () => {
  const h = await bootHarness(), web = h.windows[0].webContents;
  for (const name of ['window:state', 'window:minimize', 'window:toggle-maximize', 'window:close']) {
    assert.throws(() => h.handlers.get(name)({ sender: {}, senderFrame: web.mainFrame }), /未授权/);
    assert.throws(() => h.handlers.get(name)({ sender: web, senderFrame: {} }), /未授权/);
  }
  assert.equal(h.handlers.has('window:execute'), false); assert.equal(h.quitCalls(), 0);
});

test('窗口最大化事件发送失败不阻断原生操作', async () => {
  const h = await bootHarness({ failStatusSend: true }), win = h.windows[0];
  assert.doesNotThrow(() => { win.maximize(); win.unmaximize(); });
  assert.equal(win.maximized, false); assert.equal(h.quitCalls(), 0);
});

test('标题栏preload只暴露固定IPC及可取消的状态订阅', async () => {
  const api = {}, calls = [], ipc = new EventEmitter();
  ipc.invoke = async (channel, ...args) => { calls.push([channel, ...args]); return { maximized: true }; };
  vm.runInNewContext(fs.readFileSync(path.join(__dirname, '../main/preload.cjs'), 'utf8'), {
    require: name => { assert.equal(name, 'electron'); return { contextBridge: { exposeInMainWorld: (key, value) => { api[key] = value; } }, ipcRenderer: ipc }; }
  });
  for (const [method, channel] of [['windowState', 'window:state'], ['minimizeWindow', 'window:minimize'], ['toggleMaximize', 'window:toggle-maximize'], ['closeWindow', 'window:close']]) {
    await api.shot[method](); assert.equal(calls.at(-1)[0], channel); assert.equal(calls.at(-1).length, 1);
  }
  let last; const unsubscribe = api.shot.onWindowState(state => { last = state; });
  ipc.emit('window:state', {}, { maximized: false }); assert.equal(last.maximized, false);
  unsubscribe(); assert.equal(ipc.listenerCount('window:state'), 0);
});

test('页面尚未加载时托盘导航保留最后选择，加载后准确打开', async () => {
  const h=await bootHarness({loading:true});const item=label=>h.tray.menu.find(entry=>entry.label===label);
  const before=h.sent.filter(args=>args[0]==='shot:focus-section').length;
  item('设置…').click();item('使用帮助').click();
  assert.equal(h.sent.filter(args=>args[0]==='shot:focus-section').length,before);
  h.finishLoad();assert.equal(h.sent.at(-1)[0],'shot:focus-section');assert.equal(h.sent.at(-1)[1],'help');
  item('设置…').click();assert.equal(h.sent.at(-1)[1],'settings');
});

for (const recording of [true, false]) test(`退出等写盘期间重复退出仍受阻、旧菜单失效（recording=${recording}）`, async () => {
  const app = new EventEmitter(), handlers = new Map();
  let quitCalls = 0, disposed = 0, releaseFlush;
  const gate = new Promise(resolve => { releaseFlush = resolve; });
  Object.assign(app, { getPath: () => path.resolve('test-not-written'), setPath() {}, setName() {},
    requestSingleInstanceLock: () => true, whenReady: () => new Promise(() => {}), quit: () => { quitCalls++; } });
  const electron = { app, Menu: { buildFromTemplate: items => items }, ipcMain: { handle: (name, fn) => handlers.set(name, fn) }, globalShortcut: { unregister() {} } };
  const context = { module: { exports: {} }, __dirname: path.resolve(__dirname, '../main'),
    process: { on() {} }, setTimeout, require: name => name === 'electron' ? electron :
      name === 'node:fs' ? { mkdirSync() {}, appendFileSync() {} } :
      name === './screenshot.cjs' ? { installScreenshot() {} } : require(name === './diagnostics.cjs' ? '../main/diagnostics.cjs' : name === './settings.cjs' ? '../main/settings.cjs' : name) };
  const source = fs.readFileSync(path.join(__dirname, '../main/index.cjs'), 'utf8');
  vm.runInNewContext(source + '\nmodule.exports = { configure(d, s, c, t) { diagnostics=d; screenshot=s; control=c; tray=t; }, handle };', context);
  const control = { webContents: { mainFrame: {} } };
  const tray = { isDestroyed: () => false, setContextMenu(menu) { this.menu = menu; }, destroy() {} };
  context.module.exports.configure({ state: () => ({ recording, writing: true }), end() {}, flush: () => gate },
    { dispose: () => { disposed++; } }, control, tray);
  let operationCalls = 0;
  context.module.exports.handle('test:operation', () => operationCalls++);
  const attempt = () => { const event = { prevented: false, preventDefault() { this.prevented = true; } }; app.emit('before-quit', event); return event; };
  assert.equal(attempt().prevented, true);
  assert.equal(tray.menu.length, 1); assert.equal(tray.menu[0].enabled, false);
  assert.equal(attempt().prevented, true);
  assert.equal(quitCalls, 0); assert.equal(disposed, 1);
  assert.throws(() => handlers.get('test:operation')({ sender: control.webContents, senderFrame: control.webContents.mainFrame }), /正在退出/);
  assert.equal(operationCalls, 0);
  releaseFlush(); await tick(); assert.equal(quitCalls, 1);
  assert.equal(attempt().prevented, false);
});
