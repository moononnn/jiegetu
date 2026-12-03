'use strict';
const { test } = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const os = require('node:os');
const path = require('node:path');
const { createSettings, normalizeHotkey, DEFAULTS } = require('../main/settings.cjs');

function tempFile(t) {
  const directory = fs.mkdtempSync(path.join(os.tmpdir(), 'jiege-settings-'));
  t.after(() => fs.rmSync(directory, { recursive: true, force: true }));
  return path.join(directory, 'settings.json');
}

test('快捷键只收认得的写法：功能键可单用，字母数字必须带修饰键', () => {
  assert.equal(normalizeHotkey('F1'), 'F1');
  assert.equal(normalizeHotkey('f9'), undefined, '小写不猜，交给界面自己拼');
  assert.equal(normalizeHotkey('F24'), 'F24');
  assert.equal(normalizeHotkey('Ctrl+Shift+a'), undefined);
  assert.equal(normalizeHotkey('Shift+Ctrl+A'), 'Ctrl+Shift+A', '修饰键顺序固定，避免同一组合两种写法');
  assert.equal(normalizeHotkey('CommandOrControl+Alt+S'), 'Ctrl+Alt+S');
  assert.equal(normalizeHotkey('Ctrl+Ctrl+A'), undefined);
  assert.equal(normalizeHotkey('A'), undefined, '单字母会抢掉打字');
  assert.equal(normalizeHotkey('Ctrl+'), undefined);
  assert.equal(normalizeHotkey(''), undefined);
  assert.equal(normalizeHotkey('Ctrl+F1'), 'Ctrl+F1');
  assert.equal(normalizeHotkey('Alt+PageDown'), 'Alt+PageDown');
  assert.equal(normalizeHotkey('F25'), undefined);
  assert.equal(normalizeHotkey({}), undefined);
});

test('首次运行给默认值，坏文件不挡启动', async t => {
  const file = tempFile(t);
  const fresh = createSettings({ file });
  assert.deepEqual(fresh.get(), DEFAULTS);

  fs.writeFileSync(file, '{这不是 JSON', 'utf8');
  assert.deepEqual(createSettings({ file }).get(), DEFAULTS);

  fs.writeFileSync(file, JSON.stringify({ hotkey: 'Ctrl+Shift+K', autoLaunch: 'yes', saveFolder: 'relative/path', lastSaveFolder: 42 }), 'utf8');
  const parsed = createSettings({ file }).get();
  assert.equal(parsed.hotkey, 'Ctrl+Shift+K');
  assert.equal(parsed.autoLaunch, false, '只认真正的布尔值');
  assert.equal(parsed.saveFolder, '', '相对路径不算有效保存目录');
  assert.equal(parsed.lastSaveFolder, '');
});

test('设置写进文件，重启后还在；非法值一律拒绝且不落盘', async t => {
  const file = tempFile(t);
  const settings = createSettings({ file });
  const folder = path.join(path.sep === '/' ? '/tmp' : 'C:\\', 'JieGeShots');
  settings.update({ hotkey: 'Ctrl+Alt+9', saveFolder: folder, lastSaveFolder: folder, autoLaunch: true });
  const reopened = createSettings({ file });
  assert.deepEqual(reopened.get(), { hotkey: 'Ctrl+Alt+9', autoLaunch: true, saveFolder: folder, lastSaveFolder: folder });

  assert.throws(() => settings.update({ hotkey: 'A' }), /快捷键格式无效/);
  assert.throws(() => settings.update({ saveFolder: 'not-absolute' }), /保存文件夹无效/);
  assert.equal(settings.get().hotkey, 'Ctrl+Alt+9', '拒绝之后状态不能变');
  assert.equal(createSettings({ file }).get().hotkey, 'Ctrl+Alt+9');
});

test('保存目录取用顺序：直接保存用设置值，另存为优先上次手选目录', async t => {
  const file = tempFile(t);
  const settings = createSettings({ file });
  const fallback = path.join(path.sep === '/' ? '/tmp' : 'C:\\', 'pictures');
  assert.equal(settings.resolveSaveFolder(fallback), fallback, '没设置时回落到默认');
  assert.equal(settings.resolveAsFolder(fallback), fallback);
  const configured = path.join(path.sep === '/' ? '/tmp' : 'C:\\', 'shots');
  const picked = path.join(path.sep === '/' ? '/tmp' : 'C:\\', 'picked');
  settings.update({ saveFolder: configured });
  assert.equal(settings.resolveSaveFolder(fallback), configured);
  assert.equal(settings.resolveAsFolder(fallback), configured, '还没手选过时跟着设置走');
  settings.update({ lastSaveFolder: picked });
  assert.equal(settings.resolveAsFolder(fallback), picked, '另存为从上一次的位置开始');
  assert.equal(settings.resolveSaveFolder(fallback), configured, '直接保存仍然用自己的目录');
});
