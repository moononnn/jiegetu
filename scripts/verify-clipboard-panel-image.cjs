/* 真实链路隐藏验收：真实 renderer/clipboard-history.html/.js + 真实 preload + 真实
   clipboard-window.cjs + 真实 clipboard-store.cjs（临时 userData），窗口全程不显示。
   验的是便签墙“拖图片进空格”这条：空格上有写一句/选图片两个入口，拖一张 PNG 进去能落格、
   能导出给话盘、有内容的格子不会被覆盖。
   运行：node_modules\electron\dist\electron.exe scripts\verify-clipboard-panel-image.cjs */
'use strict';
const { app, BrowserWindow, ipcMain, nativeImage } = require('electron');
const fs = require('node:fs');
const os = require('node:os');
const path = require('node:path');
const { createClipboardStore } = require('../main/clipboard-store.cjs');
const { installClipboardWindow } = require('../main/clipboard-window.cjs');
const { PANEL_MAX } = require('../core/clipboard-model.cjs');

const ROOT = path.join(__dirname, '..');
const results = [];
const failures = [];
const check = (name, ok, detail) => {
  results.push({ name, ok: Boolean(ok), detail });
  if (!ok) failures.push(name);
};
const sleep = ms => new Promise(resolve => setTimeout(resolve, ms));

const userData = fs.mkdtempSync(path.join(os.tmpdir(), 'clipboard-panel-'));
app.setPath('userData', userData);
app.setPath('sessionData', userData);
app.disableHardwareAcceleration();

class HiddenWindow extends BrowserWindow {
  constructor(options = {}) { super({ ...options, show: false }); }
  show() {}
  showInactive() {}
}

app.whenReady().then(async () => {
  const store = createClipboardStore({ root: path.join(userData, 'clipboard') });
  await store.open();
  const published = [];
  const settingsState = { enabled: true, paused: false, hotkey: 'Ctrl+Alt+V', retentionDays: 30,
    maxHistoryItems: 1000, maxStorageBytes: 2 * 1024 * 1024 * 1024, excludedApps: [] };
  const service = {
    status: () => ({ phase: 'ready' }),
    publish: async parts => { published.push(parts.map(part => part.format).sort()); return { published: true }; },
    paste: async () => true,
    setExcludedApps: () => {}
  };
  const settings = {
    getClipboard: () => ({ ...settingsState, excludedApps: [] }),
    updateClipboard: patch => { Object.assign(settingsState, patch); return { ...settingsState, excludedApps: [] }; }
  };

  // 先占住第 1 格，空出来的第一个空格才是第 2 格。
  await store.createPanelText('先写一句');

  const windowHost = installClipboardWindow({
    BrowserWindow: HiddenWindow, ipcMain, theme: undefined, nativeImage,
    rendererFile: path.join(ROOT, 'renderer', 'clipboard-history.html'),
    preloadFile: path.join(ROOT, 'main', 'clipboard-preload.cjs'),
    iconFile: path.join(ROOT, 'assets', 'app-icon.ico'),
    store, service, settings,
    onStatus: () => {}, getPasteTarget: () => undefined,
    getRevision: () => 0,
    multiCopyDir: path.join(userData, 'clipboard', 'multi-copy'),
    onOpenWorkspace: () => ({ ok: true }), onOpenGroup: () => ({ ok: true })
  });

  const handle = await windowHost.show();
  const win = windowHost.getWindow();
  const consoleErrors = [];
  win.webContents.on('console-message', (_event, level, message) => { if (level >= 2) consoleErrors.push(message); });
  await sleep(1200);
  const run = code => win.webContents.executeJavaScript(code, true);

  check('窗口拿到 token', typeof handle?.token === 'string' && handle.token.length > 10);
  check('页面无运行时错误', consoleErrors.length === 0, consoleErrors.slice(0, 3));

  await run(`document.querySelector('[data-tab="panel"]').click()`);
  await sleep(700);

  const board = await run(`(() => {
    const slots = [...document.querySelectorAll('#panelGrid .clip-slot')];
    const blanks = slots.filter(slot => slot.classList.contains('is-blank'));
    const firstBlank = blanks[0];
    return {
      slots: slots.length,
      max: ${PANEL_MAX},
      blanks: blanks.length,
      firstBlankOrder: firstBlank?.dataset.emptyOrder || '',
      blankButtons: firstBlank ? [...firstBlank.querySelectorAll('button')].map(b => b.textContent) : [],
      hint: document.getElementById('panelHint').textContent,
      rows: document.querySelectorAll('#panelGrid .clip-slot:not(.is-blank)').length
    };
  })()`);
  check('便签墙渲染满 9 格', board.slots === board.max, JSON.stringify(board));
  check('第 1 格有文字、其余是空格', board.rows === 1 && board.blanks === board.max - 1, JSON.stringify(board));
  check('空格标好自身格位', board.firstBlankOrder === '2', board.firstBlankOrder);
  check('空格给写一句和选图片两个入口',
    board.blankButtons.includes('写一句') && board.blankButtons.includes('选图片'), JSON.stringify(board.blankButtons));
  check('提示语说明可以拖图片进来', /拖/.test(board.hint) && /图片/.test(board.hint), board.hint);

  // 走真实 drop 通道：在页面里合成一张 PNG，作为文件拖进第 2 格。
  const dropped = await run(`(async () => {
    const canvas = document.createElement('canvas');
    canvas.width = 40; canvas.height = 30;
    const ctx = canvas.getContext('2d');
    ctx.fillStyle = '#4f8f77'; ctx.fillRect(0, 0, 40, 30);
    const blob = await new Promise(resolve => canvas.toBlob(resolve, 'image/png'));
    const file = new File([blob], 'probe.png', { type: 'image/png' });
    const cell = document.querySelector('#panelGrid .clip-slot[data-empty-order="2"]');
    const dataTransfer = new DataTransfer();
    dataTransfer.items.add(file);
    for (const type of ['dragover', 'drop']) {
      cell.dispatchEvent(new DragEvent(type, { bubbles: true, cancelable: true, dataTransfer }));
    }
    return { blobSize: blob.size, hasCell: Boolean(cell) };
  })()`);
  check('合成了待拖的 PNG', dropped.hasCell && dropped.blobSize > 0, JSON.stringify(dropped));
  await sleep(2500);

  const afterDrop = await run(`(() => {
    const slots = [...document.querySelectorAll('#panelGrid .clip-slot')];
    const second = slots[1];
    return {
      secondBlank: second.classList.contains('is-blank'),
      image: Boolean(second.querySelector('img')),
      emptyLeft: slots.filter(s => s.classList.contains('is-blank')).length,
      status: document.getElementById('status').textContent
    };
  })()`);
  check('拖进来的图片落到第 2 格', afterDrop.secondBlank === false && afterDrop.image === true,
    JSON.stringify(afterDrop));
  check('空格少了一个', afterDrop.emptyLeft === PANEL_MAX - 2, JSON.stringify(afterDrop));
  check('状态栏说明贴到第 2 格', /第 2 格/.test(afterDrop.status), afterDrop.status);

  const rows = await store.panelRows();
  const secondRow = rows.find(row => row.panelOrder === 2);
  check('存储层记下第 2 格是图片', secondRow?.kind === 'image' && secondRow?.width === 40 && secondRow?.height === 30,
    JSON.stringify(secondRow && { kind: secondRow.kind, width: secondRow.width, height: secondRow.height }));

  const exported = await store.exportPanel();
  const panelFile = JSON.parse(fs.readFileSync(exported.file, 'utf8'));
  const exportedSlots = Array.isArray(panelFile.slots) ? panelFile.slots : [];
  check('导出给话盘的清单含这张图',
    exportedSlots.some(item => item.kind === 'image' || item.kind === 'panel-image' || item.image),
    JSON.stringify(exportedSlots.map(item => item.kind)));

  // 有内容的格子不放行：往第 1 格（文字）拖同一张图。
  await run(`(async () => {
    const canvas = document.createElement('canvas');
    canvas.width = 20; canvas.height = 20;
    canvas.getContext('2d').fillRect(0, 0, 20, 20);
    const blob = await new Promise(resolve => canvas.toBlob(resolve, 'image/png'));
    const file = new File([blob], 'probe2.png', { type: 'image/png' });
    const cell = document.querySelectorAll('#panelGrid .clip-slot')[0];
    const dataTransfer = new DataTransfer();
    dataTransfer.items.add(file);
    cell.dispatchEvent(new DragEvent('drop', { bubbles: true, cancelable: true, dataTransfer }));
  })()`);
  await sleep(1200);
  const afterBadDrop = await run(`document.getElementById('status').textContent`);
  check('拖进有内容的格子不覆盖，只说请换空格', /空格/.test(afterBadDrop), afterBadDrop);
  const rowsAfter = await store.panelRows();
  check('有内容的格子还是原来那条', rowsAfter.find(row => row.panelOrder === 1)?.kind !== 'image',
    JSON.stringify(rowsAfter.map(row => [row.panelOrder, row.kind])));

  console.log(JSON.stringify({ results, failures, consoleErrors, userData }, null, 2));
  try { windowHost.dispose(); } catch { /* 已销毁。 */ }
  await store.close?.();
  app.exit(failures.length ? 1 : 0);
}).catch(error => {
  console.error(error);
  app.exit(1);
});

setTimeout(() => { console.error('超时退出'); app.exit(2); }, 40000);
