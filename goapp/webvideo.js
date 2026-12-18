// 视频录制页与录制浮条共用的预载：把原 Electron 的 window.video 换成 MyGo 桥。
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
  window.video = {
    config: () => bridge.call('video.Config'),
    cursor: () => bridge.call('video.Cursor'),
    state: (payload) => bridge.call('video.State', payload ?? {}),
    result: async (payload) => {
      if (!payload) return bridge.call('video.Result', {});
      return bridge.call('video.Result', { ...payload, bytes: toBase64(payload.bytes) });
    },
    retrySave: () => bridge.call('video.RetrySave'),
    observe: (payload) => bridge.call('video.Observe', payload ?? {}),
    diag: (payload) => bridge.call('video.Diag', payload ?? {}),
    overlayReady: (payload) => bridge.call('video.Overlay', payload ?? {}),
    action: (action, choices) => bridge.call('video.Action', String(action ?? ''), choices ?? {}),
    onIndicator: (callback) => bridge.on('video:indicator', (payload) => { if (typeof callback === 'function') callback(payload); }),
    onCursor: (callback) => bridge.on('video:cursor-push', (payload) => { if (typeof callback === 'function') callback(payload); }),
    onStop: (callback) => bridge.on('video:stop', () => { if (typeof callback === 'function') callback(); }),
    onPause: (callback) => bridge.on('video:pause', () => { if (typeof callback === 'function') callback(); }),
    onResume: (callback) => bridge.on('video:resume', () => { if (typeof callback === 'function') callback(); })
  };
})();
