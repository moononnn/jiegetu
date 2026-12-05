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
  // 安装器每次装完（含覆盖升级）留下的待问标记：程序下次启动先问一遍。
  const pendingFile = path.join(userDataDirectory, 'welcome-pending');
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

  // 这一次安装的“指纹”：可执行文件的修改时间。覆盖安装会把 exe 换掉 → 时间变 → 认得出是新装的。
  // 便携版每次解压到临时目录，所以要看外层那个稳定的 EXE。
  function installStamp() {
    const target = (app.isPackaged && process.env.PORTABLE_EXECUTABLE_FILE) || process.execPath;
    try { return Math.round(fs.statSync(target).mtimeMs); } catch { return 0; }
  }

  function markDone() {
    // 记下安装位置与这次的 exe 时间：换位置或重新装都会让下一大启动时再问一遍。
    try {
      fs.writeFileSync(flagFile, JSON.stringify({ at: new Date().toISOString(), exe: process.execPath, stamp: installStamp() }));
    } catch { /* 下次再问一遍而已。 */ }
    try { if (fs.existsSync(pendingFile)) fs.unlinkSync(pendingFile); } catch { /* 删不掉最多多问一次。 */ }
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
    // 安装器刚装完（含覆盖升级）：先问一次，问完消费掉标记。
    let pending = false;
    try { pending = fs.existsSync(pendingFile); } catch { pending = false; }
    if (!pending) {
      let record = null;
      try {
        if (fs.existsSync(flagFile)) {
          const raw = fs.readFileSync(flagFile, 'utf8');
          try { record = JSON.parse(raw); } catch { record = 'legacy'; }
        }
      } catch { record = 'legacy'; }
      if (record !== null) {
        // 老格式（纯时间戳）按“问过”处理，不因升级格式反过来骚扰。
        if (record === 'legacy') return false;
        const recorded = typeof record.exe === 'string' ? record.exe : '';
        // 同一个安装位置问过了，而且这次安装的 exe 也没换：不再问。
        if (recorded === process.execPath && record.stamp && record.stamp === installStamp()) return false;
        // 其余情况都问：换了位置，或者覆盖装了新版本（exe 被换掉，时间变了）。
      }
    }
    open();
    return true;
  }

  return { register, open, maybeOpen };
}

module.exports = { createWelcome, SHORTCUT_NAME };
