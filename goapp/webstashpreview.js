// 一摞看大图窗的预载：只接收要看的图和关闭请求，不接触路径或任何别的宿主对象。
(() => {
  'use strict';
  const bridge = window.mygo;
  if (!bridge) return;
  window.stashPreview = {
    onOpen: callback => bridge.on('stash:preview-open', value => {
      if (typeof callback === 'function') callback(value);
    }),
    close: () => bridge.call('stash.ClosePreview'),
  };
})();
