'use strict';
// 首次运行引导：安装后用第一次启动时问两件事——要不要桌面图标、要不要开机自启。
//
// 为什么不在安装器里问：electron-builder 的 NSIS 模板先定页面、后加载自定义脚本，
// customPageAfterChangeDir 那个钩子在实际编译时会落空（实测编译器会把页面当成没被引用）。
// 与其去改整套安装脚本，不如把这两问放到程序自己的窗口里——界面能跟设置页同一套长相，
// 以后改文案也不用重新打包安装器。
const fs = require('node:fs');
const path = require('node:path');

const SHORTCUT_NAME = '截个图';
const FLAG = 'welcome-done';

function createWelcome({ app, BrowserWindow, ipcMain, shell, settings, userDataDirectory, uiFile, theme, lockWindow, webPreferences }) {
  const flagFile = path.join(userDataDirectory, FLAG);
  const portable = Boolean(process.env.PORTABLE_EXECUTABLE_FILE);
  const shortcutPath = () => path.join(app.getPath('desktop'), `${SHORTCUT_NAME}.lnk`);
  let win;

  // 自启的目标：免安装版必须指外层那个稳定的 EXE，安装版就是自己。
  function loginTarget() {
    if (!app.isPackaged) return { path: process.execPath, args: [app.getAppPath()] };
    if (portable) return { path: process.env.PORTABLE_EXECUTABLE_FILE, args: [] };
    return {};
  }

  function setAutoLaunch(on) {
    try {
      app.setLoginItemSettings({ ...loginTarget(), openAtLogin: on === true });
    } catch { /* 系统拒绝就只记设置，不挡引导。 */ }
    try {
      settings.update({ autoLaunch: app.getLoginItemSettings(loginTarget()).openAtLogin === true }, { strict: true });
    } catch { /* 写盘失败同上。 */ }
  }

  function setDesktopShortcut(on) {
    if (portable) return;
    try {
      if (on) {
        shell.writeShortcutLink(shortcutPath(), 'create', {
          target: process.execPath,
          cwd: path.dirname(process.execPath),
          description: SHORTCUT_NAME,
          icon: process.execPath,
          iconIndex: 0,
        });
      } else if (fs.existsSync(shortcutPath())) {
        fs.unlinkSync(shortcutPath());
      }
    } catch { /* 快捷方式建不出来不该拦着人往下走。 */ }
  }

  function markDone() {
    try { fs.writeFileSync(flagFile, new Date().toISOString()); } catch { /* 下次再问一遍而已。 */ }
  }

  function close() {
    try { if (win && !win.isDestroyed()) win.close(); } catch { /* 已经关了。 */ }
  }

  function open() {
    if (win && !win.isDestroyed()) {
      if (win.isMinimized()) win.restore();
      win.show(); win.focus();
      return;
    }
    win = new BrowserWindow({
      width: 480, height: 524, frame: false, resizable: false, maximizable: false, fullscreenable: false,
      show: false, autoHideMenuBar: true, backgroundColor: '#f7faf6',
      icon: path.join(__dirname, '..', 'assets', 'app-icon.ico'),
      webPreferences: { ...webPreferences, preload: path.join(__dirname, 'preload-welcome.cjs') },
    });
    try { theme?.bind(win); } catch { /* 主题绑定失败不影响引导。 */ }
    try { lockWindow?.(win); } catch { /* 同上。 */ }
    win.removeMenu();
    win.on('closed', () => { win = undefined; });
    win.loadFile(uiFile('welcome.html'));
    // 不等 ready-to-show：背景色已经是页面底色，先显出来更直接，也方便开发时截图核对。
    win.show(); win.focus();
  }

  function register() {
    ipcMain.handle('welcome:state', () => {
      let autoLaunch = false;
      try { autoLaunch = app.getLoginItemSettings(loginTarget()).openAtLogin === true; }
      catch { autoLaunch = settings.get().autoLaunch === true; }
      return {
        portable,
        autoLaunch,
        desktopShortcut: !portable && fs.existsSync(shortcutPath()),
      };
    });
    ipcMain.handle('welcome:apply', (_event, payload = {}) => {
      setDesktopShortcut(payload.desktopShortcut === true);
      setAutoLaunch(payload.autoLaunch === true);
      markDone();
      close();
      return { ok: true };
    });
    ipcMain.handle('welcome:skip', () => {
      // 直接关掉也算看过了，不然后面每次启动都弹。
      markDone();
      close();
      return { ok: true };
    });
  }

  // 只在真正装了包之后问；开发时跑源码不打扰（用 JGC_WELCOME=1 可以手动预览界面）。
  function maybeOpen() {
    // 预览模式（JGC_WELCOME=1）无条件打开，方便开发时看界面。
    if (process.env.JGC_WELCOME === '1') { open(); return true; }
    if (!app.isPackaged) return false;
    if (fs.existsSync(flagFile)) return false;
    open();
    return true;
  }

  return { register, open, maybeOpen };
}

module.exports = { createWelcome, SHORTCUT_NAME };
