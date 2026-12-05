'use strict';
// 用户设置：快捷键、开机自启、保存文件夹。文件坏了就回默认值，不影响开程序。
const path = require('node:path');
const fs = require('node:fs');

const CLIPBOARD_CHOICES = Object.freeze({
  retentionDays: [7, 30, 90, 365],
  maxHistoryItems: [200, 500, 1000, 2000],
  maxStorageBytes: [1, 2, 5].map(gb => gb * 1024 * 1024 * 1024)
});
const CLIPBOARD_DEFAULTS = Object.freeze({
  enabled: false, paused: false, hotkey: 'Ctrl+Alt+V',
  // 便签墙是截个图自带的一层，按住这个键再拖鼠标就把它拉出来。
  wallHotkey: 'Ctrl',
  // 前台铺满整块屏幕（多半是在玩游戏）时，让呼出键先歇着；默认开，设置里能关。
  pauseFullscreen: true,
  retentionDays: 30, maxHistoryItems: 1000, maxStorageBytes: 2 * 1024 * 1024 * 1024, excludedApps: []
});
const DEFAULTS = { hotkey: 'F1', autoLaunch: false, saveFolder: '', lastSaveFolder: '', theme: 'system',
  // 截图输出的四角默认是否带圆角：只影响框选时「输出带圆角」的初始勾选状态，不锁死按钮。
  roundedOutput: false,
  clipboard: { ...CLIPBOARD_DEFAULTS, excludedApps: [] } };
// 界面主题三态：跟随系统 / 浅色 / 深色。
const THEME_SOURCES = ['system', 'light', 'dark'];
const KEY = '(?:F(?:[1-9]|1[0-9]|2[0-4])|[A-Z0-9]|Up|Down|Left|Right|Home|End|PageUp|PageDown|Space|Tab)';
const ACCELERATOR = new RegExp(`^(?:(?:Ctrl|Alt|Shift|Super)\\+)*${KEY}$`);
const FUNCTION_KEY = /^F(?:[1-9]|1[0-9]|2[0-4])$/;
const MODIFIER_ORDER = ['Ctrl', 'Alt', 'Shift', 'Super'];

// 只收认得的写法：修饰键顺序固定、不许重复、单键必须是功能键（免得抢掉打字）。
function normalizeHotkey(value) {
  if (typeof value !== 'string') return undefined;
  const text = value.trim().replace(/\s+/g, '');
  if (!text || text.length > 40) return undefined;
  const parts = text.split('+').map(part => part === 'CommandOrControl' || part === 'Control' ? 'Ctrl' : part);
  const key = parts.pop();
  if (!key) return undefined;
  const modifiers = new Set();
  for (const part of parts) {
    if (!MODIFIER_ORDER.includes(part) || modifiers.has(part)) return undefined;
    modifiers.add(part);
  }
  const normalized = [...MODIFIER_ORDER.filter(name => modifiers.has(name)), key].join('+');
  if (!ACCELERATOR.test(normalized)) return undefined;
  if (!modifiers.size && !FUNCTION_KEY.test(key)) return undefined;
  return normalized;
}

function absoluteDirectory(value) {
  if (typeof value !== 'string') return undefined;
  const text = value.trim();
  if (text.length < 3 || text.length > 400 || text.includes('\0')) return undefined;
  return path.isAbsolute(text) ? text : undefined;
}

// 剪贴板热键必须带修饰键：F1 等单功能键留给截图，不能被剪贴板抢走。
function normalizeClipboardHotkey(value) {
  const hotkey = normalizeHotkey(value);
  if (!hotkey) return undefined;
  if (!/^(?:(?:Ctrl|Alt|Shift|Super)\+)+/.test(hotkey)) return undefined;
  return hotkey;
}

// 便签墙的呼出键是「按住不放再拖鼠标」，所以光一个修饰键也算合法，
// 这点跟全局快捷键不同。带主键的组合照样接受（和截图热键同一套写法）。
function normalizeWallHotkey(value) {
  if (typeof value !== 'string') return undefined;
  const text = value.trim().replace(/\s+/g, '');
  if (!text || text.length > 40) return undefined;
  const parts = text.split('+').map(part => part === 'CommandOrControl' || part === 'Control' ? 'Ctrl' : part);
  if (parts.every(part => MODIFIER_ORDER.includes(part))) {
    const set = new Set(parts);
    if (set.size !== parts.length) return undefined;
    return MODIFIER_ORDER.filter(name => set.has(name)).join('+');
  }
  return normalizeHotkey(text);
}
const normalizeApps = value => {
  if (!Array.isArray(value)) return undefined;
  const out = [];
  const seen = new Set();
  for (const item of value) {
    if (typeof item !== 'string') continue;
    const name = item.trim();
    if (!name || name.length > 120) continue;
    const key = name.toLowerCase();
    if (seen.has(key)) continue;
    seen.add(key);
    out.push(name);
    if (out.length >= 50) break;
  }
  return out;
};
// 读取旧配置：逐字段判断，认不得的值回默认；绝不因为旧文件缺字段就开启记录。
function normalizeClipboard(raw) {
  const next = { ...CLIPBOARD_DEFAULTS, excludedApps: [] };
  if (!raw || typeof raw !== 'object') return next;
  if (raw.enabled === true) next.enabled = true;
  if (raw.paused === true) next.paused = true;
  // 旧配置里没这个字段就默认开：她装了就期望它跟着起来。
  if (typeof raw.hotkey === 'string') next.hotkey = normalizeClipboardHotkey(raw.hotkey) || CLIPBOARD_DEFAULTS.hotkey;
  const wall = normalizeWallHotkey(raw.wallHotkey);
  if (wall) next.wallHotkey = wall;
  // 旧配置没这个字段就默认开：游戏里误触才是要防的那个。
  if (raw.pauseFullscreen === false) next.pauseFullscreen = false;
  if (CLIPBOARD_CHOICES.retentionDays.includes(raw.retentionDays)) next.retentionDays = raw.retentionDays;
  if (CLIPBOARD_CHOICES.maxHistoryItems.includes(raw.maxHistoryItems)) next.maxHistoryItems = raw.maxHistoryItems;
  if (CLIPBOARD_CHOICES.maxStorageBytes.includes(raw.maxStorageBytes)) next.maxStorageBytes = raw.maxStorageBytes;
  const apps = normalizeApps(raw.excludedApps);
  if (apps) next.excludedApps = apps;
  return next;
}
// 写入：非法值抛错，内存与磁盘都不变；只接收白名单字段。
function mergeClipboard(current, patch) {
  if (patch === undefined) return { ...current, excludedApps: current.excludedApps.slice() };
  if (!patch || typeof patch !== 'object' || Array.isArray(patch)) throw new Error('剪贴板设置无效');
  const next = { ...current, excludedApps: current.excludedApps.slice() };
  if ('enabled' in patch) {
    if (typeof patch.enabled !== 'boolean') throw new Error('剪贴板开关只接受真假值');
    next.enabled = patch.enabled;
  }
  if ('paused' in patch) {
    if (typeof patch.paused !== 'boolean') throw new Error('暂停状态只接受真假值');
    next.paused = patch.paused;
  }
  if ('wallHotkey' in patch) {
    const wall = normalizeWallHotkey(patch.wallHotkey);
    if (!wall) throw new Error('便签墙呼出键认不得：写 Ctrl／Alt／Shift／Super 的组合，或功能键加修饰键');
    next.wallHotkey = wall;
  }
  if ('pauseFullscreen' in patch) {
    if (typeof patch.pauseFullscreen !== 'boolean') throw new Error('全屏时不呼出只接受真假值');
    next.pauseFullscreen = patch.pauseFullscreen;
  }
  if ('hotkey' in patch) {
    const hotkey = normalizeClipboardHotkey(patch.hotkey);
    if (!hotkey) throw new Error('剪贴板快捷键必须带 Ctrl／Alt／Shift 修饰键');
    next.hotkey = hotkey;
  }
  if ('retentionDays' in patch) {
    if (!CLIPBOARD_CHOICES.retentionDays.includes(patch.retentionDays)) throw new Error('保留天数不在可选范围');
    next.retentionDays = patch.retentionDays;
  }
  if ('maxHistoryItems' in patch) {
    if (!CLIPBOARD_CHOICES.maxHistoryItems.includes(patch.maxHistoryItems)) throw new Error('条数上限不在可选范围');
    next.maxHistoryItems = patch.maxHistoryItems;
  }
  if ('maxStorageBytes' in patch) {
    if (!CLIPBOARD_CHOICES.maxStorageBytes.includes(patch.maxStorageBytes)) throw new Error('磁盘上限不在可选范围');
    next.maxStorageBytes = patch.maxStorageBytes;
  }
  if ('excludedApps' in patch) {
    const apps = normalizeApps(patch.excludedApps);
    if (!apps) throw new Error('排除应用列表无效');
    next.excludedApps = apps;
  }
  return next;
}

function createSettings({ file }) {
  let state = { ...DEFAULTS };
  try {
    const raw = JSON.parse(fs.readFileSync(file, 'utf8'));
    if (raw && typeof raw === 'object') {
      state.hotkey = normalizeHotkey(raw.hotkey) || DEFAULTS.hotkey;
      state.autoLaunch = raw.autoLaunch === true;
      state.saveFolder = absoluteDirectory(raw.saveFolder) || '';
      state.lastSaveFolder = absoluteDirectory(raw.lastSaveFolder) || '';
      // 旧设置没有 theme、或磁盘上写了认不得的值，一律回到跟随系统。
      state.theme = THEME_SOURCES.includes(raw.theme) ? raw.theme : DEFAULTS.theme;
      // 旧设置没有这个字段就保持默认关：不替使用者改掉原来的输出样子。
      state.roundedOutput = raw.roundedOutput === true;
      // 旧设置没有 clipboard 字段时默认全部关闭，也绝不替使用者开启。
      state.clipboard = normalizeClipboard(raw.clipboard);
    }
  } catch { /* 首次启动或文件损坏：用默认值，不阻断。 */ }
  // 写盘：成功 true、失败 false。value 默认是当前状态；严格更新用下一次的完整值先写再替换内存。
  function persist(value = state) {
    try {
      fs.mkdirSync(path.dirname(file), { recursive: true });
      const temp = `${file}.tmp`;
      fs.writeFileSync(temp, JSON.stringify(value, null, 2), 'utf8');
      fs.renameSync(temp, file);
      return true;
    } catch { return false; }
  }
  return {
    file,
    get: () => ({ ...state }),
    // strict=false 沿用旧语义：先改内存再尝试落盘，写失败只影响下次启动。
    // strict=true：先把下一份完整设置写进文件，写成功才替换内存；写失败抛错，内存与磁盘都保持原样。
    update(patch = {}, { strict = false } = {}) {
      const next = { ...state };
      if ('hotkey' in patch) {
        const hotkey = normalizeHotkey(patch.hotkey);
        if (!hotkey) throw new Error('快捷键格式无效');
        next.hotkey = hotkey;
      }
      if ('autoLaunch' in patch) next.autoLaunch = patch.autoLaunch === true;
      if ('saveFolder' in patch) {
        const directory = absoluteDirectory(patch.saveFolder);
        if (!directory) throw new Error('保存文件夹无效');
        next.saveFolder = directory;
      }
      if ('lastSaveFolder' in patch) {
        const directory = absoluteDirectory(patch.lastSaveFolder);
        if (!directory) throw new Error('文件夹无效');
        next.lastSaveFolder = directory;
      }
      if ('theme' in patch) {
        if (!THEME_SOURCES.includes(patch.theme)) throw new Error('主题设置无效');
        next.theme = patch.theme;
      }
      if ('roundedOutput' in patch) {
        if (typeof patch.roundedOutput !== 'boolean') throw new Error('圆角默认值只接受真假值');
        next.roundedOutput = patch.roundedOutput;
      }
      if ('clipboard' in patch) next.clipboard = mergeClipboard(next.clipboard, patch.clipboard);
      if (strict) {
        if (!persist(next)) throw new Error('设置没有保存成功，已保留原来的设置');
        state = next;
        return { ...state };
      }
      state = next;
      persist();
      return { ...state };
    },
    // 直接保存用的文件夹；另存为的起点优先用上次手动选过的目录。
    resolveSaveFolder(fallback) { return state.saveFolder || fallback; },
    resolveAsFolder(fallback) { return state.lastSaveFolder || state.saveFolder || fallback; },
    // 剪贴板是独立的严格子对象：读时逐字段回默认，写时非法值抛错且不改内存。
    getClipboard: () => ({ ...state.clipboard, excludedApps: state.clipboard.excludedApps.slice() }),
    updateClipboard(patch = {}, { strict = false } = {}) {
      const merged = { ...state, clipboard: mergeClipboard(state.clipboard, patch) };
      if (strict) {
        if (!persist(merged)) throw new Error('设置没有保存成功，已保留原来的设置');
        state = merged;
        return { ...state.clipboard, excludedApps: state.clipboard.excludedApps.slice() };
      }
      state = merged;
      persist();
      return { ...state.clipboard, excludedApps: state.clipboard.excludedApps.slice() };
    }
  };
}

module.exports = { createSettings, normalizeHotkey, normalizeClipboardHotkey, normalizeWallHotkey, DEFAULTS, THEME_SOURCES, CLIPBOARD_DEFAULTS, CLIPBOARD_CHOICES, normalizeClipboard, mergeClipboard };
