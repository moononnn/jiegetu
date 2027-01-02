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
  const actions = [];
  let pushStatus = null;
  const shot = {
    state: async () => baseState(),
    onStatus(callback) { pushStatus = callback; }, onFocusSettings() {}, onFocusSection() {}, onWindowState() {}, windowState: async () => ({ maximized: false }),
    start: async () => {}, retryHotkey: async () => baseState(), openLast: async () => {},
    chooseSaveFolder: () => new Promise((resolve, reject) => { pending.folder = { resolve, reject }; }),
    setAutoLaunch: () => new Promise(resolve => { pending.autoLaunch = resolve; }),
    setPauseFullscreen: async () => baseState(), setRoundedOutput: async () => baseState(),
    openDirectory: async () => {}, openClipboard: async () => {}, openIssues: async () => {}, openRepo: async () => {},
    minimizeWindow: async () => {}, toggleMaximize: async () => {}, closeWindow: async () => {},
    setTheme: async () => baseState().theme, setWallHotkey: async () => baseState(),
    beginHotkeyEdit: () => new Promise(resolve => { pending.beginHotkey = resolve; }),
    setHotkey: (accelerator, token) => new Promise(resolve => { pending.saveHotkey = { resolve, accelerator, token }; }),
    endHotkeyEdit: async () => baseState(),
    beginClipboardHotkeyEdit: () => new Promise(resolve => { pending.beginClip = resolve; }),
    setClipboardHotkey: (accelerator, token) => new Promise(resolve => { pending.saveClip = { resolve, accelerator, token }; }),
    setClipboardEnabled: async () => baseState(), checkUpdate: async () => baseState(),
    openUpdatePage: async () => { actions.push('open-update'); }, dismissUpdate: async () => { actions.push('dismiss-update'); return baseState(); },
    setAutoCheckUpdate: async () => baseState()
  };
  const windowListeners = new Map();
  const context = {
    document,
    window: { shot, addEventListener: (type, fn) => windowListeners.set(type, fn), removeEventListener() {} }
  };
  vm.runInNewContext(fs.readFileSync(path.join(__dirname, '../renderer/shot-control.js'), 'utf8'), context);
  return { elements, pending, context, baseState, actions, status: next => pushStatus?.(next) };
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

test('更新横幅已显示时不再同时露查看新版；dismiss 后仍可手动打开', async () => {
  const { elements, baseState, status, actions } = bootSettingsPage();
  await tick(); await tick();
  status({ ...baseState(), update: { currentVersion: '0.97.0', available: true, latestVersion: '0.98.0', dismissed: false, checking: false, autoCheck: true } });
  assert.equal(elements.get('#update-banner').hidden, false, '新版本横幅已显示');
  assert.equal(elements.get('#open-update').hidden, true, '横幅显示时不并存查看新版按钮');
  status({ ...baseState(), update: { currentVersion: '0.97.0', available: true, latestVersion: '0.98.0', dismissed: true, checking: false, autoCheck: true } });
  assert.equal(elements.get('#update-banner').hidden, true, 'dismiss 后横幅收起');
  assert.equal(elements.get('#open-update').hidden, false, 'dismiss 后仍可手动查看新版');
  elements.get('#open-update').click();
  await tick(); await tick();
  assert.deepEqual(actions, ['open-update', 'dismiss-update'], '手动点查看新版仍打开页面');
  status({ ...baseState(), update: { currentVersion: '0.97.0', available: false, latestVersion: '', dismissed: false, checking: false, autoCheck: true } });
  assert.equal(elements.get('#open-update').hidden, true, '没有新版本时不露查看新版');
});

test('改键提示：纯录入规则默认收起，改键中、动态结果与错误照常露出，便签墙拖动说明常驻', async () => {
  const { elements, pending, baseState } = bootSettingsPage();
  await tick(); await tick();
  const help = elements.get('#hotkey-help');
  const clipHelp = elements.get('#clip-hotkey-help');
  const wallHelp = elements.get('#wall-hotkey-help');

  // 改键中：提示露出、不是纯规则态；取消后回到纯录入规则（默认收起）。
  elements.get('#hotkey-button').click();
  pending.beginHotkey({ token: 'tok-1', state: baseState({ hotkeyEditing: true }) });
  await tick(); await tick();
  assert.equal(help.classList.contains('rule-only'), false, '改键中提示要露出来');
  assert.match(help.textContent, /按下新组合键/);
  elements.get('#hotkey-cancel').click();
  await tick(); await tick();
  assert.equal(help.classList.contains('rule-only'), true, '取消后纯录入规则收起');
  assert.equal(help.classList.contains('warning'), false);
  assert.equal(help.textContent, '点击后按新组合键，Esc 取消。', '默认文案不变，只是默认不占位');

  // 开始失败：错误与原因必须可见（不能被当成规则收起）。
  elements.get('#hotkey-button').click();
  pending.beginHotkey({ state: baseState({ hotkeyEditing: true }) });
  await tick(); await tick();
  assert.equal(help.classList.contains('rule-only'), false, '错误不能被收起');
  assert.equal(help.classList.contains('warning'), true, '错误仍走警示色');
  assert.match(help.textContent, /没能开始改键：/);

  // 剪贴板快捷键同一套：改键中露出，取消收起。
  elements.get('#clip-hotkey-button').click();
  pending.beginClip({ token: 'clip-1', state: baseState({ hotkeyEditing: true }) });
  await tick(); await tick();
  assert.equal(clipHelp.classList.contains('rule-only'), false, '剪贴板改键中提示要露出来');
  assert.match(clipHelp.textContent, /按下新组合键/);
  elements.get('#clip-hotkey-cancel').click();
  await tick(); await tick();
  assert.equal(clipHelp.classList.contains('rule-only'), true);
  assert.equal(clipHelp.textContent, '剪贴板快捷键必须带 Ctrl／Alt／Shift，如 Ctrl+Alt+V；Esc 取消。');

  // 便签墙：拖动说明（语义）任何时刻都不收起。
  assert.equal(wallHelp.classList.contains('rule-only'), false, '便签墙说明不能收起');
  elements.get('#wall-hotkey-button').click();
  await tick(); await tick();
  assert.equal(wallHelp.classList.contains('rule-only'), false);
  elements.get('#wall-hotkey-cancel').click();
  await tick(); await tick();
  assert.equal(wallHelp.classList.contains('rule-only'), false, '取消后拖动说明仍在');
  assert.match(wallHelp.textContent, /按住这个键再拖鼠标/);
});
