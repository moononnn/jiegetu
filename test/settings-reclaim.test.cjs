'use strict';
// 设置页回收复核：只读函数在空闲时肯定回答；草稿、保存/修改中、对话框和忙请求都必须保留。
const { test } = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');

const tick = () => new Promise(resolve => setImmediate(resolve));

function bootSettingsPage() {
  const elements = new Map();
  const hiddenByDefault = new Set([
    '#hotkey-editor', '#clip-hotkey-editor', '#wall-hotkey-editor',
    '#update-banner', '#retry', '#open-update', '#open-last'
  ]);
  const node = key => {
    if (!elements.has(key)) {
      const listeners = new Map();
      const classes = new Set();
      elements.set(key, {
        hidden: hiddenByDefault.has(key), disabled: false, textContent: '', title: '', style: {}, dataset: {}, attrs: {}, focused: false,
        classList: {
          add(name) { classes.add(name); }, remove(name) { classes.delete(name); }, contains: name => classes.has(name),
          toggle(name, on) {
            if (on === undefined) { if (classes.has(name)) classes.delete(name); else classes.add(name); }
            else if (on === true) classes.add(name); else classes.delete(name);
          }
        },
        setAttribute(name, value) { this.attrs[name] = value; }, removeAttribute(name) { delete this.attrs[name]; },
        toggleAttribute() {}, focus() { this.focused = true; }, scrollTo() {}, contains: () => false,
        addEventListener(type, fn) { listeners.set(type, fn); }, emit(type, event) { listeners.get(type)?.(event); },
        onclick: null,
        click() { if (this.disabled) return; this.emit('click', {}); this.onclick?.(); }
      });
    }
    return elements.get(key);
  };
  const document = {
    hasFocus: () => true,
    querySelector: selector => selector === 'dialog[open]' ? null : node(selector),
    querySelectorAll: () => [],
    addEventListener() {}
  };
  const baseState = (over = {}) => ({
    hotkeyLabel: 'F1', hotkeyRegistered: true, hotkeyEditing: false, message: '就绪',
    autoLaunch: false, saveFolder: '', roundedOutput: false, theme: { source: 'system', dark: false },
    clipboard: { enabled: false, hotkeyLabel: 'Ctrl + Alt + V', wallHotkey: 'Ctrl', pauseFullscreen: true, phase: 'stopped' },
    update: { currentVersion: '0.97.0', autoCheck: true }, ...over
  });
  const pending = {};
  const shot = {
    state: async () => baseState(),
    onStatus() {}, onFocusSettings() {}, onFocusSection() {}, onWindowState() {}, windowState: async () => ({ maximized: false }),
    start: async () => {}, retryHotkey: async () => baseState(), openLast: async () => {},
    chooseSaveFolder: () => new Promise((resolve, reject) => { pending.folder = { resolve, reject }; }),
    setAutoLaunch: () => new Promise(resolve => { pending.autoLaunch = resolve; }),
    setPauseFullscreen: async () => baseState(), setRoundedOutput: async () => baseState(),
    openDirectory: async () => {}, openClipboard: async () => {}, openIssues: async () => {},
    minimizeWindow: async () => {}, toggleMaximize: async () => {}, closeWindow: async () => {},
    setTheme: async () => baseState().theme, setWallHotkey: async () => baseState(),
    beginHotkeyEdit: () => new Promise(resolve => { pending.beginHotkey = resolve; }),
    setHotkey: (accelerator, token) => new Promise(resolve => { pending.saveHotkey = { resolve, accelerator, token }; }),
    endHotkeyEdit: async () => baseState(),
    beginClipboardHotkeyEdit: () => new Promise(resolve => { pending.beginClip = resolve; }),
    setClipboardHotkey: (accelerator, token) => new Promise(resolve => { pending.saveClip = { resolve, accelerator, token }; }),
    setClipboardEnabled: async () => baseState(), checkUpdate: async () => baseState(),
    openUpdatePage: async () => {}, dismissUpdate: async () => baseState(),
    setAutoCheckUpdate: async () => baseState()
  };
  const windowListeners = new Map();
  const context = {
    document,
    window: { shot, addEventListener: (type, fn) => windowListeners.set(type, fn), removeEventListener() {} }
  };
  vm.runInNewContext(fs.readFileSync(path.join(__dirname, '../renderer/shot-control.js'), 'utf8'), context);
  return { elements, pending, context, baseState };
}

test('设置页回收复核：空闲回答 true，只读不改页面状态', async () => {
  const { context } = bootSettingsPage();
  await tick(); await tick();
  assert.equal(typeof context.window.shotSettingsReclaimable, 'function', '应导出回收复核函数');
  assert.equal(context.window.shotSettingsReclaimable(), true, '空闲时允许回收');
  assert.equal(context.window.shotSettingsReclaimable(), true, '重复询问结果不变');
});

test('设置页回收复核：便签墙改键草稿与取消后恢复', async () => {
  const { elements, context } = bootSettingsPage();
  await tick(); await tick();
  elements.get('#wall-hotkey-button').click();
  assert.equal(elements.get('#wall-hotkey-editor').hidden, false);
  assert.equal(context.window.shotSettingsReclaimable(), false, '便签墙改键草稿必须保留');
  elements.get('#wall-hotkey-cancel').click();
  assert.equal(elements.get('#wall-hotkey-editor').hidden, true);
  assert.equal(context.window.shotSettingsReclaimable(), true);
});

test('设置页回收复核：截图改键在飞、录入、保存中都不回收', async () => {
  const { elements, pending, context, baseState } = bootSettingsPage();
  await tick(); await tick();
  elements.get('#hotkey-button').click();
  assert.equal(context.window.shotSettingsReclaimable(), false, 'begin 在飞时必须保留');
  pending.beginHotkey({ token: 'tok-1', state: baseState({ hotkeyEditing: true }) });
  await tick(); await tick();
  assert.equal(elements.get('#hotkey-editor').hidden, false);
  assert.equal(context.window.shotSettingsReclaimable(), false, '录入中必须保留');

  elements.get('#hotkey-capture').emit('keydown', {
    key: 'a', code: 'KeyA', ctrlKey: true, altKey: false, shiftKey: false, metaKey: false,
    preventDefault() {}, stopPropagation() {}
  });
  elements.get('#hotkey-save').click();
  assert.equal(context.window.shotSettingsReclaimable(), false, '保存中必须保留');
  pending.saveHotkey.resolve(baseState({ hotkeyLabel: 'Ctrl + A' }));
  await tick(); await tick(); await tick();
  assert.equal(context.window.shotSettingsReclaimable(), true, '保存完成后允许回收');
});

test('设置页回收复核：目录选择对话框与偏好请求在飞时都不回收', async () => {
  const { elements, pending, context, baseState } = bootSettingsPage();
  await tick(); await tick();
  elements.get('#choose-folder').click();
  assert.equal(context.window.shotSettingsReclaimable(), false, '目录选择对话框在飞时必须保留');
  pending.folder.resolve(baseState());
  await tick(); await tick();
  assert.equal(context.window.shotSettingsReclaimable(), true, '对话框关闭后允许回收');

  elements.get('#auto-launch').click();
  assert.equal(context.window.shotSettingsReclaimable(), false, '偏好保存请求在飞时必须保留');
  pending.autoLaunch(baseState({ autoLaunch: true }));
  await tick(); await tick();
  assert.equal(context.window.shotSettingsReclaimable(), true);
});

test('设置页回收复核：请求失败也解除忙标记', async () => {
  const { elements, pending, context } = bootSettingsPage();
  await tick(); await tick();
  elements.get('#choose-folder').click();
  assert.equal(context.window.shotSettingsReclaimable(), false);
  pending.folder.reject(new Error('取消选择'));
  await tick(); await tick();
  assert.equal(context.window.shotSettingsReclaimable(), true, '对话框取消后不应卡在忙状态');
});
