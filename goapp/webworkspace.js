// 批注组工作台窗的预载：把原 Electron 的 window.workspaceHost 换成 MyGo 桥。
// 窗口令牌走地址栏查询串（preload 早于页面脚本，拿不到 Go 那边的变量）。
(() => {
  const bridge = window.mygo;
  if (!bridge) return;
  const fromBytes = (value) => {
    // 桥上二进制走 base64；空响应保持空数组。
    if (typeof value !== 'string' || !value) return new Uint8Array(0);
    const binary = atob(value);
    const bytes = new Uint8Array(binary.length);
    for (let i = 0; i < binary.length; i += 1) bytes[i] = binary.charCodeAt(i);
    return bytes;
  };
  const toBase64 = (input) => {
    if (!input) return '';
    const view = input instanceof Uint8Array ? input : new Uint8Array(input);
    let text = '';
    const step = 0x8000;
    for (let i = 0; i < view.length; i += step) {
      text += String.fromCharCode.apply(null, view.subarray(i, i + step));
    }
    return btoa(text);
  };
  const tokenOf = (() => {
    try {
      const params = new URLSearchParams(window.location.search);
      return params.get('token') || '';
    } catch { return ''; }
  })();
  const call = (method, payload) => {
    const body = payload && typeof payload === 'object' ? { ...payload } : {};
    body.token = tokenOf;
    return bridge.call(method, body);
  };
  window.workspaceHost = {
    onState: (callback) => bridge.on('ws:state', (state) => { if (typeof callback === 'function') callback(state); }),
    onCloseRequest: (callback) => bridge.on('ws:close-request', () => { if (typeof callback === 'function') callback(); }),
    state: () => call('ws.State'),
    asset: async (assetHash) => fromBytes(await call('ws.Asset', { assetHash: String(assetHash || '') })),
    save: (document, baseRevision) => call('ws.Save', { document: document ?? null, baseRevision: Number(baseRevision ?? -1) }),
    setDirty: (dirty) => call('ws.Dirty', { dirty: dirty === true }),
    forceClose: () => call('ws.ForceClose'),
    hide: () => call('ws.Hide'),
    exportBegin: (kind) => call('ws.ExportBegin', { kind: String(kind || '') }),
    exportPart: (batch, index, bytes) => call('ws.ExportPart', { batch: String(batch || ''), index: Number(index ?? -1), bytes: toBase64(bytes) }),
    exportDone: (batch) => call('ws.ExportDone', { batch: String(batch || '') }),
    exportAbort: (batch) => call('ws.ExportAbort', { batch: String(batch || '') }),
    copyNotes: () => call('ws.CopyNotes')
  };
})();
