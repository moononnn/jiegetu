// GIF 录制窗的预载：把原 Electron 的 window.gifRecorder 换成 MyGo 桥。
(() => {
  const bridge = window.mygo;
  if (!bridge) return;
  const call = (method, ...args) => bridge.call(method, ...args);
  const fromBase64 = (text) => {
    if (typeof text !== 'string' || !text) return new Uint8Array(0);
    const binary = atob(text);
    const out = new Uint8Array(binary.length);
    for (let i = 0; i < binary.length; i += 1) out[i] = binary.charCodeAt(i);
    return out;
  };
  // 桥是 JSON 的：Uint8Array 直传会变成一堆数字键，先转 base64（Go 那边按 []byte 接）。
  const toBase64 = (bytes) => {
    if (!bytes || typeof bytes.byteLength !== 'number') return bytes;
    let binary = '';
    const chunk = 0x8000;
    for (let i = 0; i < bytes.length; i += chunk) {
      binary += String.fromCharCode.apply(null, bytes.subarray(i, i + chunk));
    }
    return btoa(binary);
  };
  window.gifRecorder = {
    ready: () => call('gifrec.Ready'),
    action: (action) => call('gifrec.Action', String(action ?? '')),
    previewReady: () => call('gifrec.Action', 'preview-ready'),
    edit: (action, payload) => {
      const request = payload && typeof payload === 'object' ? { ...payload } : {};
      if (action === 'frame' && request.rgba) request.rgba = toBase64(request.rgba);
      return call('gifrec.Edit', String(action ?? ''), request);
    },
    onStatus: (callback) => bridge.on('gif:status', callback),
    onPreview: (callback) => bridge.on('gif:preview', (payload) => {
      if (!payload) return callback(payload);
      callback({ ...payload, bytes: fromBase64(payload.bytes) });
    }),
  };
})();
