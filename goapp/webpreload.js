// 页面预载脚本：把原 Electron preload 暴露的 window.* 接口，换成 MyGo 的
// mygo.call / mygo.on。方法名与主进程里的同名 Go 服务方法一一对应，
// 页面代码不需要知道桥的实现。
(() => {
  const bridge = window.mygo;
  if (!bridge) return;
  const call = (method, ...args) => bridge.call(method, ...args);
  const listen = (name, callback) => bridge.on(name, callback);
  const submitter = (name) => (callback) => listen(name, callback);

  window.shot = {
    state: () => call('shot.State'),
    windowState: () => call('shot.WindowState'),
    minimizeWindow: () => call('shot.MinimizeWindow'),
    toggleMaximize: () => call('shot.ToggleMaximize'),
    closeWindow: () => call('shot.CloseWindow'),
    onWindowState: submitter('shot:window-state'),
    start: () => call('shot.Start'),
    startDesktop: () => call('shot.StartDesktop'),
    retryHotkey: () => call('shot.RetryHotkey'),
    beginHotkeyEdit: () => call('shot.BeginHotkeyEdit'),
    endHotkeyEdit: (token) => call('shot.EndHotkeyEdit', token ?? ''),
    setHotkey: (accelerator, token) => call('shot.SetHotkey', accelerator, token ?? ''),
    setTheme: (source) => call('shot.SetTheme', source),
    chooseSaveFolder: () => call('shot.ChooseSaveFolder'),
    setAutoLaunch: (enabled) => call('shot.SetAutoLaunch', !!enabled),
    openDirectory: () => call('shot.OpenDirectory'),
    beginClipboardHotkeyEdit: () => call('shot.BeginClipboardHotkeyEdit'),
    setClipboardHotkey: (accelerator, token) => call('shot.SetClipboardHotkey', accelerator, token ?? ''),
    setClipboardEnabled: (enabled) => call('shot.SetClipboardEnabled', !!enabled),
    setWallHotkey: (value) => call('shot.SetWallHotkey', value),
    setPauseFullscreen: (enabled) => call('shot.SetPauseFullscreen', !!enabled),
    setStashEnabled: (enabled) => call('shot.SetStashEnabled', !!enabled),
    setRoundedOutput: (enabled) => call('shot.SetRoundedOutput', !!enabled),
    openClipboard: () => call('shot.OpenClipboard'),
    chooseClipboardFolder: () => call('shot.ChooseClipboardFolder'),
    resetClipboardFolder: () => call('shot.ResetClipboardFolder'),
    openClipboardFolder: () => call('shot.OpenClipboardFolder'),
    openLast: () => call('shot.OpenLast'),
    openDiagnostic: () => call('shot.OpenDiagnostic'),
    checkUpdate: () => call('shot.CheckUpdate'),
    setAutoCheckUpdate: (enabled) => call('shot.SetAutoCheckUpdate', !!enabled),
    dismissUpdate: () => call('shot.DismissUpdate'),
    openUpdatePage: () => call('shot.OpenUpdatePage'),
    openIssues: () => call('shot.OpenIssues'),
    openRepo: () => call('shot.OpenRepo'),
    quit: () => call('shot.Quit'),
    onStatus: submitter('shot:status'),
    onFocusSection: submitter('shot:focus-section'),
    onFocusSettings: submitter('shot:focus-settings'),
  };
})();
