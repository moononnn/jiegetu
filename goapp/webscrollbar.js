// 选区页的预载：把原 Electron 的 window.scrollBar 接口换成 MyGo 桥。
(() => {
  const bridge = window.mygo;
  if (!bridge) return;
  const call = (method, ...args) => bridge.call(method, ...args);
  window.scrollBar = {
    state: () => call('scrollbar.State'),
    toggleCapture: () => call('scrollbar.ToggleCapture'),
    finish: () => call('scrollbar.Finish'),
    cancel: () => call('scrollbar.Cancel'),
    onStatus: (callback) => bridge.on('scroll-bar:status', callback),
  };
})();
