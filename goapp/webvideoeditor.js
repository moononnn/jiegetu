// 视频剪辑页的预载：把原 Electron 的 window.videoEditor 换成 MyGo 桥。
(() => {
  const bridge = window.mygo;
  if (!bridge) return;
  const fromBase64 = (value) => {
    if (typeof value !== 'string' || !value) return new Uint8Array(0);
    const binary = atob(value);
    const bytes = new Uint8Array(binary.length);
    for (let i = 0; i < binary.length; i += 1) bytes[i] = binary.charCodeAt(i);
    return bytes;
  };
  window.videoEditor = {
    load: async () => {
      const payload = await bridge.call('videoEditor.Load');
      if (!payload) return payload;
      return { ...payload, bytes: fromBase64(payload.bytes) };
    },
    saveOriginal: () => bridge.call('videoEditor.SaveOriginal'),
    exportEdit: (range) => bridge.call('videoEditor.ExportEdit', range ?? {}),
    close: () => bridge.call('videoEditor.Close', false),
    confirmDiscard: () => bridge.call('videoEditor.Close', true),
    onCloseRequested: (callback) => bridge.on('video-editor:close-requested', () => { if (typeof callback === 'function') callback(); })
  };
})();
