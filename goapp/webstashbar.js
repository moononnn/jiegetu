// 一摞快捷面板的预载：页面只拿状态推送、勾选、编辑、粘贴、取消、清空；不接触路径或任何别的宿主对象。
(() => {
  'use strict';
  const bridge = window.mygo;
  if (!bridge) return;
  const idOf = value => {
    const id = Number(value);
    return Number.isFinite(id) && id > 0 ? Math.floor(id) : 0;
  };
  window.stashBar = {
    onState: callback => bridge.on('stash:state', value => {
      if (typeof callback === 'function') callback(value);
    }),
    state: () => bridge.call('stash.State'),
    toggle: id => bridge.call('stash.Toggle', idOf(id)),
    edit: id => bridge.call('stash.Edit', idOf(id)),
    view: id => bridge.call('stash.View', idOf(id)),
    send: () => bridge.call('stash.Send'),
    sendLatest: () => bridge.call('stash.SendLatest'),
    cancel: () => bridge.call('stash.Cancel'),
    clear: () => bridge.call('stash.Clear'),
    holdOff: () => bridge.call('stash.HoldOff'),
  };
})();
