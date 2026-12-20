// 一摞文字编辑窗的预载：只接收要编辑的文字、存回与取消；不接触路径或任何别的宿主对象。
(() => {
  'use strict';
  const bridge = window.mygo;
  if (!bridge) return;
  const idOf = value => {
    const id = Number(value);
    return Number.isFinite(id) && id > 0 ? Math.floor(id) : 0;
  };
  window.stashTextEdit = {
    onOpen: callback => bridge.on('stash:text-open', value => {
      if (typeof callback === 'function') callback(value);
    }),
    save: (id, text) => bridge.call('stash.SaveText', idOf(id), String(text ?? '')),
    cancel: () => bridge.call('stash.CancelTextEdit'),
  };
})();
