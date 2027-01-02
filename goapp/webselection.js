// 选区页面的预载脚本：把原 Electron 的 window.selection 接口换成 MyGo 桥。
// 选区页只认这一层的名字，渲染层代码不用改。
(() => {
  const bridge = window.mygo;
  if (!bridge) return;
  const call = (method, ...args) => bridge.call(method, ...args);
  // 预载开始时间点：只带 performance.now() 标量，不等待回包、不影响初始化；
  // Go 侧补 hostMs（距截图开始）用来区分页面加载迟到和宿主等帧。
  try {
    const performanceNowMs = typeof performance !== 'undefined' && performance && typeof performance.now === 'function'
      ? Math.round(performance.now() * 10) / 10 : 0;
    const started = call('selection.Diagnostic', 'selection-preload-start', { performanceNowMs });
    if (started && typeof started.catch === 'function') started.catch(() => {});
  } catch { /* 诊断不打断预载 */ }
  const subscribe = (name) => (callback) => bridge.on(name, callback);
  const notYet = (what) => () => Promise.reject(new Error(`${what}还没接到 MyGo 主进程`));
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
  const fromBase64 = (text) => {
    if (typeof text !== 'string' || !text) return new Uint8Array(0);
    const binary = atob(text);
    const out = new Uint8Array(binary.length);
    for (let i = 0; i < binary.length; i += 1) out[i] = binary.charCodeAt(i);
    return out;
  };
  // Keep MyGo's integer wire format out of the shared selection page.
  const wireRect = (rect = {}) => ({
    x: Math.round(rect.x ?? 0), y: Math.round(rect.y ?? 0),
    width: Math.round(rect.width ?? 0), height: Math.round(rect.height ?? 0),
  });
  // 隐藏态不再额外等 rAF/120ms：选区窗本来就带着 DWM cloak 亮出，
  // 冻结帧先画进 canvas，再靠显示后的两帧等待首帧提交，防亮窗闪底色。
  // 窗口 Show（仍被 DWM cloak）后再等两帧，首帧绘制才交给合成器；然后告诉宿主可以解除 cloak。
  const waitForShownPaint = () => new Promise(resolve => {
    const deadline = setTimeout(resolve, 400);
    requestAnimationFrame(() => requestAnimationFrame(() => {
      clearTimeout(deadline);
      resolve();
    }));
  });
  let initStarted = false;

  window.selection = {
    captureMode: 'windows-native',
    init: () => {
      if (initStarted) return Promise.reject(new Error('选区页面已开始初始化，不能重复调用'));
      initStarted = true;
      return call('selection.Init');
    },
    diagnostic: (name, fields) => call('selection.Diagnostic', name ?? '', fields ?? {}),
    ready: async () => {
      const ready = await call('selection.Ready');
      if (ready !== false) {
        await waitForShownPaint();
        try { await call('selection.FirstFrame'); } catch { /* 宿主已关窗或已兜底解除 */ }
      }
      return ready;
    },
    windowRegionsDetailed: () => call('selection.WindowRegionsDetailed'),
    // 页面只知道 CSS 像素；视口尺寸一起带上，主进程才能换算回原始像素。
    commit: (rect, action, longToken, edited, rounded) => call('selection.Commit', wireRect(rect), action,
      longToken ?? '', rounded === true, window.innerWidth, window.innerHeight),
    editSource: (rect, longToken, warning) => call('selection.EditSource', wireRect(rect), longToken ?? '', warning ?? '',
      window.innerWidth, window.innerHeight),
    editState: (token, action) => call('selection.EditState', token ?? '', action ?? ''),
    // 收藏：取分区/新建组、按本轮成图收藏、按历史 id 取消或整组改分区（多选）。
    favoriteGroups: () => call('selection.FavoriteGroups'),
    favoriteCreateGroup: name => call('selection.FavoriteCreateGroup', String(name ?? '')),
    favoriteCapture: (rect, longToken, rounded) => call('selection.FavoriteCapture', wireRect(rect), longToken ?? '', rounded === true,
      window.innerWidth, window.innerHeight),
    favoriteSet: (id, value) => call('selection.FavoriteSet', id, value === true),
    favoriteSetGroups: (id, groups) => call('selection.FavoriteSetGroups', id,
      Array.isArray(groups) ? groups.map(Number).filter(Number.isFinite) : []),
    onEditorPreview: subscribe('shot:editor-preview'),
    requestExit: (token, source) => call('selection.RequestExit', token ?? '', source ?? ''),
    onExitConfirmation: subscribe('shot:exit-confirmation'),
    replyExitConfirmation: (id, choice) => call('selection.ReplyExitConfirmation', id ?? '', choice ?? ''),
    minimizeEditor: () => Promise.reject(new Error('编辑页最小化还没接到 MyGo 主进程')),
    recognizeText: notYet('文字识别'),
    nativeFrame: async (token) => {
      const frame = await call('selection.NativeFrame', token ?? '');
      if (!frame || frame.fresh !== true) return frame;
      return { fresh: true, width: frame.width, height: frame.height, data: fromBase64(frame.data) };
    },
    beginScroll: async (rect) => {
      const started = await call('selection.BeginScroll', wireRect(rect), window.innerWidth, window.innerHeight);
      return started ? { started: true } : { canceled: true };
    },
    beginRecord: (rect, rounded) => call('selection.BeginRecord', wireRect(rect), rounded === true,
      window.innerWidth, window.innerHeight),
    beginVideo: ({ rect }) => call('selection.BeginVideo', wireRect(rect), window.innerWidth, window.innerHeight),
    cancelVideo: () => call('selection.CancelVideo'),
    scrollConfig: () => call('selection.ScrollConfig'),
    scrollReady: (token) => call('selection.ScrollReady', token ?? ''),
    scrollFinishing: (token) => call('selection.ScrollFinishing', token ?? ''),
    scrollProgress: (token, state) => call('selection.ScrollProgress', token ?? '', state ?? {}),
    scrollResult: (token, png, warning, recovered, checkRegions) => call('selection.ScrollResult', token ?? '',
      toBase64(png), warning ?? '', checkRegions ?? null),
    scrollError: (token, message, reason) => call('selection.ScrollError', token ?? '', message ?? '', reason ?? ''),
    previewReady: (token) => call('selection.PreviewReady', token ?? ''),
    previewImage: (token) => call('selection.PreviewImage', token ?? ''),
    onScrollStop: subscribe('shot:scroll-stop'),
    onScrollAbort: subscribe('shot:scroll-abort'),
    onScrollComplete: subscribe('shot:scroll-complete'),
    cancel: (reason) => call('selection.Cancel', reason === 'failed' ? 'failed' : 'cancelled'),
  };
})();
