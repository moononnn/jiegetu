// 剪贴板历史窗的预载：把原 Electron 的 window.clipboardHost 换成 MyGo 桥。
// 二进制（缩略图、预览图、原图、GIF 帧、便签墙图片）在桥上走 base64，
// 这里负责编码与还原；页面代码不需要知道桥的实现。
(() => {
  'use strict';
  const bridge = window.mygo;
  if (!bridge) return;

  // 窗口 token：主进程建窗时发一次，之后每个动作回执都带上，服务端核对。
  // 页面脚本可能比 token 事件先跑；没拿到 token 前先等一会儿，别让第一次
  // 拉列表因为缺 token 被拒后就一直停在「窗口已失效」。
  let token = '';
  let tokenArrived;
  const tokenReady = new Promise(resolve => { tokenArrived = resolve; });
  bridge.on('clip:token', value => {
    if (typeof value !== 'string' || !value) return;
    token = value;
    tokenArrived();
  });

  const call = async (method, payload, options = {}) => {
    const body = payload && typeof payload === 'object' ? { ...payload } : {};
    if (!token) {
      await Promise.race([
        tokenReady,
        new Promise(resolve => setTimeout(resolve, 2000)),
      ]);
    }
    // 回收回执必须带 token：等不到 token 就失败，不能像初次 state 那样裸发。
    if (!token && options.requireToken) throw new Error('剪贴板窗口已失效');
    if (token) body.token = token;
    return bridge.call(method, body);
  };

  // 二进制编码：分块拼字符串，避免大图的 String.fromCharCode 参数过多。
  const toBase64 = (bytes) => {
    if (!(bytes instanceof Uint8Array) || !bytes.length) return '';
    let binary = '';
    const chunk = 0x8000;
    for (let i = 0; i < bytes.length; i += chunk) {
      binary += String.fromCharCode.apply(null, bytes.subarray(i, i + chunk));
    }
    return btoa(binary);
  };

  // 服务端返回的 base64 字符串还原成 Uint8Array；空响应保持 null。
  const fromBase64 = (value) => {
    if (typeof value !== 'string' || !value) return null;
    const binary = atob(value);
    const bytes = new Uint8Array(binary.length);
    for (let i = 0; i < binary.length; i += 1) bytes[i] = binary.charCodeAt(i);
    return bytes;
  };

  const bytesResult = (value) => fromBase64(value);

  const animationResult = (value) => {
    if (!value || typeof value !== 'object') return null;
    return {
      bytes: fromBase64(value.bytes),
      mime: typeof value.mime === 'string' ? value.mime : 'image/gif',
      width: Number.isFinite(value.width) ? value.width : 0,
      height: Number.isFinite(value.height) ? value.height : 0,
    };
  };

  window.clipboardHost = {
    // —— 事件 ——
    onState: callback => bridge.on('clip:state', callback),
    onShown: callback => bridge.on('clip:shown', callback),
    onCloseRequest: callback => bridge.on('clip:close-request', callback),
    onHidden: callback => bridge.on('clip:hidden', value => {
      if (typeof callback === 'function') callback(value);
    }),
    ackCloseRequest: (id, action) => call('clipboard.AckCloseRequest', { id, action }),

    // —— 状态与列表 ——
    state: () => call('clipboard.State'),
    list: payload => call('clipboard.List', payload || {}),
    get: id => call('clipboard.Get', { id }),
    stats: () => call('clipboard.Stats'),
    sources: () => call('clipboard.Sources'),
    groups: () => call('clipboard.Groups'),

    // —— 二进制 ——
    thumb: async id => bytesResult(await call('clipboard.Thumb', { id })),
    image: async id => bytesResult(await call('clipboard.Image', { id })),
    imageFull: async id => bytesResult(await call('clipboard.ImageFull', { id })),
    animation: async id => animationResult(await call('clipboard.Animation', { id })),

    // —— 复制与动作 ——
    copy: id => call('clipboard.Copy', { id }),
    copyMany: (ids, options) => call('clipboard.CopyMany', {
      ids: Array.isArray(ids) ? ids : [],
      paste: Boolean(options && options.paste),
    }),
    paste: id => call('clipboard.Paste', { id }),
    activateStash: id => call('clipboard.ActivateStash', { id }),
    removeStash: id => call('clipboard.RemoveStash', { id }),
    favorite: (id, value) => call('clipboard.Favorite', { id, value: value === true }),
    // 收藏分组：清单（带条数）、新建/改名/删组、整组替换一条挂的分组（进组即收藏）。
    favoriteGroups: () => call('clipboard.FavoriteGroups'),
    createFavoriteGroup: name => call('clipboard.CreateFavoriteGroup', { name: String(name ?? '') }),
    renameFavoriteGroup: (id, name) => call('clipboard.RenameFavoriteGroup', { id, name: String(name ?? '') }),
    deleteFavoriteGroup: id => call('clipboard.DeleteFavoriteGroup', { id }),
    setFavoriteGroups: (id, groupIds) => call('clipboard.SetFavoriteGroups', { id, groupIds: Array.isArray(groupIds) ? groupIds : [] }),
    pinned: (id, value) => call('clipboard.Pinned', { id, value: value === true }),
    locked: (id, value) => call('clipboard.Locked', { id, value: value === true }),
    note: (id, text) => call('clipboard.Note', { id, text: String(text ?? '') }),
    setText: (id, value) => call('clipboard.SetText', { id, value: String(value ?? '') }),
    tags: (id, tags) => call('clipboard.Tags', { id, tags: Array.isArray(tags) ? tags : [] }),
    remove: id => call('clipboard.Remove', { id }),

    // —— 设置与清理 ——
    cleanupPreview: () => call('clipboard.CleanupPreview'),
    cleanup: () => call('clipboard.Cleanup'),
    updateClipboard: patch => call('clipboard.UpdateClipboard', { patch: patch || {} }),
    setEnabled: enabled => call('clipboard.SetEnabled', { enabled: enabled === true }),
    setPaused: paused => call('clipboard.SetPaused', { paused: paused === true }),

    // —— 外部窗口 ——
    openWorkspace: ids => call('clipboard.OpenWorkspace', { ids: Array.isArray(ids) ? ids : [] }),
    openEditor: id => call('clipboard.OpenEditor', { id }),
    openGroup: groupId => call('clipboard.OpenGroup', { groupId: String(groupId ?? '') }),

    // —— 便签墙 ——
    panelList: () => call('clipboard.PanelList'),
    panelSet: (id, value) => call('clipboard.PanelSet', { id, value: value === true }),
    panelLayout: items => call('clipboard.PanelLayout', { items: Array.isArray(items) ? items : [] }),
    panelCreate: text => call('clipboard.PanelCreate', { text: String(text ?? '') }),
    panelImage: (order, bytes) => call('clipboard.PanelImage', { order, bytes: toBase64(bytes) }),

    // —— 窗口 ——
    supportsHiddenResume: true,
    releaseHidden: (visibility, resume, keep) => {
      if (!Number.isSafeInteger(visibility) || visibility <= 0) {
        return Promise.reject(new Error('隐藏代次无效'));
      }
      const payload = keep ? { visibility, keep } : { visibility, resume };
      return call('clipboard.ReleaseHidden', payload, { requireToken: true });
    },
    hide: () => call('clipboard.Hide'),
  };
})();
