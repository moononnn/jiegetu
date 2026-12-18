// 托盘快捷菜单的预载：把原 Electron 的 window.trayMenu 接口换成 MyGo 桥。
// 与原 preload 一样，只暴露这扇小窗需要的固定通道；动作白名单在 Go 侧再校验一次。
(() => {
  const bridge = window.mygo;
  if (!bridge) return;
  const call = (method, ...args) => bridge.call(method, ...args);
  window.trayMenu = {
    state: () => call('trayMenu.State'),
    ready: () => call('trayMenu.Ready'),
    action: (action) => call('trayMenu.Action', action),
    dismiss: () => call('trayMenu.Dismiss'),
    onState: (callback) => bridge.on('tray-menu:state', callback),
    onReopen: (callback) => bridge.on('tray-menu:reopen', callback),
  };
})();
