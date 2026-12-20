// 编辑窗的预载：把原 Electron 的 window.editorHost 换成 MyGo 桥。
// 二进制（PNG）在桥上走 base64，其余字段原样带过去。
(() => {
  const bridge = window.mygo;
  if (!bridge) return;
  const call = (method, ...args) => bridge.call(method, ...args);
  const subscribe = (name) => (callback) => bridge.on(name, callback);

  const toBase64 = (buffer) => {
    if (!buffer) return '';
    let bytes;
    if (buffer instanceof ArrayBuffer) bytes = new Uint8Array(buffer);
    else if (ArrayBuffer.isView(buffer)) bytes = new Uint8Array(buffer.buffer, buffer.byteOffset, buffer.byteLength);
    else return '';
    let binary = '';
    const chunk = 0x8000;
    for (let i = 0; i < bytes.length; i += chunk) {
      binary += String.fromCharCode.apply(null, bytes.subarray(i, i + chunk));
    }
    return btoa(binary);
  };

  const packEdited = (edited) => {
    if (!edited || typeof edited !== 'object') return null;
    return {
      token: typeof edited.token === 'string' ? edited.token : '',
      text: typeof edited.text === 'string' ? edited.text : '',
      png: toBase64(edited.png),
      crop: edited.crop && typeof edited.crop === 'object'
        ? { x: edited.crop.x, y: edited.crop.y, width: edited.crop.width, height: edited.crop.height }
        : null,
      outputSize: edited.outputSize && typeof edited.outputSize === 'object'
        ? { width: edited.outputSize.width, height: edited.outputSize.height }
        : null,
    };
  };

  window.editorHost = {
    onOpen: subscribe('shot:editor-open'),
    onCloseRequested: subscribe('shot:editor-close-requested'),
    onExitConfirmation: subscribe('shot:exit-confirmation'),
    replyExitConfirmation: (id, choice) => call('editor.ReplyExitConfirmation', id, choice),
    onExportRequest: subscribe('shot:editor-export'),
    ready: (token) => call('editor.Ready', token ?? ''),
    openFailed: (token, message) => call('editor.OpenFailed', token ?? '', String(message ?? '')),
    close: (payload) => call('editor.Close', payload ?? null),
    requestExit: (token, source) => call('editor.RequestExit', token ?? '', source ?? ''),
    commit: (action, edited) => call('editor.Commit', action, packEdited(edited)),
    exportReply: (id, ok, payload) => call('editor.ExportReply', id, ok === true, payload ?? null),
    // 分段导出：目录与写盘都在 Go 主进程；这里只把每段 PNG 编码成 base64 送过去。
    segmentStart: (token) => call('editor.SegmentStart', token ?? ''),
    segmentBegin: (payload) => call('editor.SegmentBegin', {
      token: payload?.token ?? '',
      batchId: payload?.batchId ?? '',
      width: payload?.width ?? 0,
      height: payload?.height ?? 0,
    }),
    segmentPart: (payload) => call('editor.SegmentPart', {
      token: payload?.token ?? '',
      batchId: payload?.batchId ?? '',
      index: payload?.index ?? 0,
      png: toBase64(payload?.png),
    }),
    segmentDone: (payload) => call('editor.SegmentDone', {
      token: payload?.token ?? '',
      batchId: payload?.batchId ?? '',
    }),
    segmentAbort: (payload) => call('editor.SegmentAbort', {
      token: payload?.token ?? '',
      batchId: payload?.batchId ?? '',
      reason: payload?.reason ?? '',
    }),
    recognizeText: (payload) => call('editor.RecognizeText', {
      token: payload?.token ?? '',
      width: payload?.width ?? 0,
      height: payload?.height ?? 0,
      png: toBase64(payload?.png),
    }),
    copyText: (payload) => call('editor.CopyText', { token: payload?.token ?? '', text: payload?.text ?? '' }),
  };
})();
