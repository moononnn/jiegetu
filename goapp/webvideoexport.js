// 本地导出页的预载：把原 Electron 的 window.videoBuiltInExport 换成 MyGo 桥。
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
  window.videoBuiltInExport = {
    load: async () => {
      const payload = await bridge.call('videoExport.Load');
      if (!payload || !payload.original) return payload;
      return { ...payload, original: { ...payload.original, bytes: fromBase64(payload.original.bytes) } };
    },
    complete: (result) => bridge.call('videoExport.Complete', result && result.bytes
      ? { ...result, bytes: toBase64(result.bytes) }
      : result ?? {}),
    fail: (code) => bridge.call('videoExport.Fail', String(code ?? ''))
  };
})();
