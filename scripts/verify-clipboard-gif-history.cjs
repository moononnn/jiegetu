/* 真实链路验收：GIF 复制出来的历史条目，要能在列表里动、带 GIF 角标、
   点开看动图、点复制发原文件 + 原始 GIF 字节（不是首帧 PNG）。
   用真实 renderer/clipboard-history.html/.js + main/clipboard-preload.cjs + main/clipboard-window.cjs
   + 真实 store（临时 userData）；窗口真实可见但挪到屏幕外，只为让 IntersectionObserver 照常触发。
   运行：node_modules\electron\dist\electron.exe scripts\verify-clipboard-gif-history.cjs */
'use strict';
const { app, BrowserWindow, ipcMain, nativeImage } = require('electron');
const fs = require('node:fs');
const os = require('node:os');
const path = require('node:path');
const { createClipboardStore } = require('../main/clipboard-store.cjs');
const { installClipboardWindow } = require('../main/clipboard-window.cjs');

const ROOT = path.join(__dirname, '..');
const results = [];
const failures = [];
const check = (name, ok, detail) => {
  results.push({ name, ok: Boolean(ok), detail });
  if (!ok) failures.push(name);
};
const sleep = ms => new Promise(resolve => setTimeout(resolve, ms));

const userData = fs.mkdtempSync(path.join(os.tmpdir(), 'clipboard-gif-'));
app.setPath('userData', userData);
app.setPath('sessionData', userData);
app.disableHardwareAcceleration();

// 真实可见但挪到屏幕外：这样列表的可见性观察器会照常放行，又不会弹到桌面上。
class OffscreenWindow extends BrowserWindow {
  constructor(options = {}) {
    super({ ...options, x: -20000, y: -20000,
      webPreferences: { ...(options.webPreferences || {}), backgroundThrottling: false } });
  }
  show() { super.show(); try { this.setPosition(-20000, -20000); } catch { /* 忽略。 */ } }
}

function findSampleGif() {
  // 就用这个软件自己的 GIF 缓存目录，挑一份现成的动图；没有就不假装验过。
  const dir = path.join(app.getPath('pictures'), 'JiegeTu', 'gif');
  let names;
  try { names = fs.readdirSync(dir); } catch { return undefined; }
  for (const name of names) {
    if (!/\.gif$/i.test(name)) continue;
    const full = path.join(dir, name);
    try {
      const stat = fs.statSync(full);
      if (stat.isFile() && stat.size > 1024) return { file: full, size: stat.size };
    } catch { /* 下一个。 */ }
  }
  return undefined;
}

app.whenReady().then(async () => {
  const sample = findSampleGif();
  if (!sample) {
    console.log(JSON.stringify({ skipped: true, reason: '找不到可用的 GIF 样本（Pictures/JiegeTu/gif 为空）' }));
    app.exit(3);
    return;
  }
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

  await store.addEntry({ entries: [{ key: 'files', paths: [sample.file] }], source: '截个图' });

  const windowHost = installClipboardWindow({
    BrowserWindow: OffscreenWindow, ipcMain, theme: undefined, nativeImage,
    rendererFile: path.join(ROOT, 'renderer', 'clipboard-history.html'),
    preloadFile: path.join(ROOT, 'main', 'clipboard-preload.cjs'),
    iconFile: path.join(ROOT, 'assets', 'app-icon.ico'),
    store, service, settings,
    onStatus: () => {}, getPasteTarget: () => undefined,
    getRevision: () => 0,
    multiCopyDir: path.join(userData, 'clipboard', 'multi-copy'),
    onOpenWorkspace: () => ({ ok: true }), onOpenGroup: () => ({ ok: true })
  });

  await windowHost.show();
  const win = windowHost.getWindow();
  const consoleErrors = [];
  win.webContents.on('console-message', (_event, level, message) => { if (level >= 2) consoleErrors.push(message); });
  await sleep(1500);

  const run = code => win.webContents.executeJavaScript(code, true);
  check('页面无运行时错误', consoleErrors.length === 0, consoleErrors.slice(0, 3));

  const listState = await run(`(async () => {
    const row = document.querySelector('#list .clip-row[data-id]');
    const mark = row?.querySelector('.clip-mark');
    const image = row?.querySelector('.clip-thumb img');
    let natural = 0, blob = '';
    if (image) {
      blob = image.src || '';
      try { await image.decode(); } catch {}
      natural = image.naturalWidth || 0;
    }
    return {
      rows: document.querySelectorAll('#list .clip-row[data-id]').length,
      markText: mark ? mark.textContent : '',
      markClass: mark ? mark.className : '',
      preview: row ? row.querySelector('.clip-preview')?.textContent : '',
      size: row ? row.querySelector('.clip-anim-size')?.textContent : '',
      thumbHasImage: Boolean(image),
      thumbBlob: blob.startsWith('blob:'),
      thumbNaturalWidth: natural
    };
  })()`);
  check('列表只有这一条 GIF', listState.rows === 1, String(listState.rows));
  check('缩略图角标写着 GIF', listState.markText === 'GIF', listState.markText);
  check('角标带 GIF 样式', /clip-mark-gif/.test(listState.markClass), listState.markClass);
  check('列表说明写着 GIF 动图', /GIF 动图/.test(listState.preview), listState.preview);
  check('缩略图放的是原 GIF（能解码出画面）',
    listState.thumbHasImage === true && listState.thumbBlob === true && listState.thumbNaturalWidth > 0,
    JSON.stringify({ has: listState.thumbHasImage, blob: listState.thumbBlob, w: listState.thumbNaturalWidth }));
  check('行里补上了 GIF 尺寸', /^\d+ × \d+$/.test(String(listState.size).trim()), listState.size);

  await run(`document.querySelector('#list .clip-row[data-id] [data-act="copy"]')?.click()`);
  await sleep(1200);
  const formats = published.at(-1) || [];
  check('复制同时给文件路径与原始 GIF 字节',
    formats.includes('files') && formats.includes('gif'), JSON.stringify(formats));

  await run(`document.querySelector('#list .clip-thumb.zoomable')?.click()`);
  await sleep(1500);
  const lightboxState = await run(`(async () => {
    const image = document.getElementById('lightboxImage');
    let natural = 0;
    if (image) { try { await image.decode(); } catch {} natural = image.naturalWidth || 0; }
    return {
      hidden: document.getElementById('lightbox').hidden,
      blob: (image?.src || '').startsWith('blob:'),
      naturalWidth: natural,
      meta: document.getElementById('lightboxMeta').textContent,
      editHidden: document.getElementById('lightboxEdit').hidden
    };
  })()`);
  check('点开大图能看到动图', lightboxState.hidden === false && lightboxState.blob === true &&
    lightboxState.naturalWidth > 0, JSON.stringify(lightboxState));
  check('大图标题写明 GIF 动图与尺寸', /GIF 动图 · \d+ × \d+/.test(lightboxState.meta), lightboxState.meta);
  check('动图不给“编辑”入口', lightboxState.editHidden === true, String(lightboxState.editHidden));

  console.log(JSON.stringify({ results, failures, consoleErrors, published,
    sample: { file: sample.file, size: sample.size }, userData }, null, 2));
  try { windowHost.dispose(); } catch { /* 已销毁。 */ }
  await store.close?.();
  app.exit(failures.length ? 1 : 0);
}).catch(error => {
  console.error(error);
  app.exit(1);
});

setTimeout(() => { console.error('超时退出'); app.exit(2); }, 60000);