'use strict';
// 首次运行引导的“该不该问”：安装器标记、旧格式 flag、换安装位置，三条路都要说清楚。
const test = require('node:test');
const assert = require('node:assert');
const fs = require('node:fs');
const os = require('node:os');
const path = require('node:path');
const { createWelcome } = require('../main/welcome.cjs');

function tempDir() {
  return fs.mkdtempSync(path.join(os.tmpdir(), 'jgc-welcome-'));
}

function makeHarness({ packaged = true, flag, pending = false, execPath = process.execPath } = {}) {
  const directory = tempDir();
  if (flag !== undefined) fs.writeFileSync(path.join(directory, 'welcome-done'), flag);
  if (pending) fs.writeFileSync(path.join(directory, 'welcome-pending'), 'installed');

  const opened = [];
  class FakeWindow {
    constructor(options) { this.options = options; this.webContents = {}; this.destroyed = false; opened.push(this); }
    loadFile() {}
    show() {}
    focus() {}
    removeMenu() {}
    on() {}
    close() { this.destroyed = true; }
    isDestroyed() { return this.destroyed; }
    isMinimized() { return false; }
    restore() {}
  }
  const app = {
    isPackaged: packaged,
    execPath,
    getPath: name => (name === 'desktop' ? directory : directory),
    getAppPath: () => '/app'
  };
  const handlers = new Map();
  const ipcMain = { handle: (channel, fn) => handlers.set(channel, fn) };
  const welcome = createWelcome({
    app, BrowserWindow: FakeWindow, ipcMain, shell: {}, settings: { get: () => ({ autoLaunch: false }), update() {} },
    userDataDirectory: directory, uiFile: name => name, theme: null, lockWindow: null, webPreferences: {}
  });
  welcome.register();
  return { welcome, directory, opened, handlers };
}

test('没有 flag：弹一次并返回 true', () => {
  const { welcome, opened } = makeHarness();
  assert.equal(welcome.maybeOpen(), true);
  assert.equal(opened.length, 1);
});

test('同一位置、同一次安装已经问过：不再打扰', () => {
  const stamp = Math.round(fs.statSync(process.execPath).mtimeMs);
  const { welcome, opened } = makeHarness({ flag: JSON.stringify({ at: '2026-12-05', exe: process.execPath, stamp }) });
  assert.equal(welcome.maybeOpen(), false);
  assert.equal(opened.length, 0);
});

test('同一位置但 exe 被换过（覆盖安装新版）：再问一次', () => {
  const stamp = Math.round(fs.statSync(process.execPath).mtimeMs);
  const { welcome, opened } = makeHarness({ flag: JSON.stringify({ at: '2026-12-05', exe: process.execPath, stamp: stamp - 60000 }) });
  assert.equal(welcome.maybeOpen(), true);
  assert.equal(opened.length, 1);
});

test('旧 JSON 格式（有 exe 没 stamp）：当作重装，问一次', () => {
  const { welcome, opened } = makeHarness({ flag: JSON.stringify({ at: '2026-12-05', exe: process.execPath }) });
  assert.equal(welcome.maybeOpen(), true);
  assert.equal(opened.length, 1);
});

test('旧格式 flag（纯时间戳）：按问过处理，不因升级了格式再骚扰', () => {
  const { welcome, opened } = makeHarness({ flag: '2026-12-04T02:25:18.000Z' });
  assert.equal(welcome.maybeOpen(), false);
  assert.equal(opened.length, 0);
});

test('换了安装位置：再问一次', () => {
  const stamp = Math.round(fs.statSync(process.execPath).mtimeMs);
  const { welcome, opened } = makeHarness({ flag: JSON.stringify({ at: '2026-12-05', exe: 'D:\\别处\\截个图.exe', stamp }) });
  assert.equal(welcome.maybeOpen(), true);
  assert.equal(opened.length, 1);
});

test('安装器留下的待问标记：即使问过也再问一次，并消费掉标记', () => {
  const { welcome, opened, handlers, directory } = makeHarness({
    flag: JSON.stringify({ at: '2026-12-05', exe: process.execPath }), pending: true
  });
  assert.equal(welcome.maybeOpen(), true);
  assert.equal(opened.length, 1);
  handlers.get('welcome:skip')();
  assert.equal(fs.existsSync(path.join(directory, 'welcome-pending')), false, '标记要被清掉');
});

test('开发模式（未打包）不问，JGC_WELCOME=1 可手动预览', () => {
  const { welcome } = makeHarness({ packaged: false });
  assert.equal(welcome.maybeOpen(), false);
  process.env.JGC_WELCOME = '1';
  try {
    const preview = makeHarness({ packaged: false });
    assert.equal(preview.welcome.maybeOpen(), true);
  } finally { delete process.env.JGC_WELCOME; }
});

test('应用选择后写下的 flag 带可执行文件路径与安装指纹', () => {
  const { handlers, directory } = makeHarness();
  handlers.get('welcome:apply')(null, { desktopShortcut: false, autoLaunch: false });
  const raw = fs.readFileSync(path.join(directory, 'welcome-done'), 'utf8');
  const parsed = JSON.parse(raw);
  assert.equal(parsed.exe, process.execPath);
  assert.equal(parsed.stamp, Math.round(fs.statSync(process.execPath).mtimeMs));
  assert.ok(parsed.at);
});