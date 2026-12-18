import { computeCaptureCrop, checkAudioAcquired, chooseContainer, mp4CanvasSize, validateOutput } from '../core/video-session.mjs';
import { createFreezeObserver } from './video-freeze-observer.mjs';
import { createCursorEffects } from './cursor-effects.mjs';

const VIDEO_FPS = 30;

export async function runVideoRecording(deps = {}) {
  const bridge = deps.bridge || globalThis.video;
  const media = deps.mediaDevices || navigator.mediaDevices;
  const Recorder = deps.MediaRecorder || globalThis.MediaRecorder;
  const Audio = deps.AudioContext || globalThis.AudioContext;
  const Stream = deps.MediaStream || globalThis.MediaStream;
  const config = deps.config || await bridge.config();
  const { plan, limits } = config;
  const sizeLimit = limits.maxBytes;
  const tracks = new Set();
  let nativeRegion;
  let nativeCanvas = null;
  let audio, oscNodes = [], video, drawTimer, stopTimer, wallTimer, recorder, timeout, disposed = false, observer = null, fx = null;
  const report = (state, message) => Promise.resolve().then(() => bridge.state?.({ state, ...(message ? { message } : {}) })).catch(() => {});
  const own = stream => {
    for (const t of stream.getTracks()) {
      if (disposed) t.stop(); else tracks.add(t);
    }
    if (disposed) throw new Error('录制已取消');
    return stream;
  };
  function release() {
    if (disposed) return;
    disposed = true;
    clearTimeout(stopTimer); clearTimeout(wallTimer); clearTimeout(timeout); clearInterval(drawTimer);
    if (fx) fx.stop();
    if (observer) { observer.stop(); observer = null; }
    for (const t of tracks) { try { t.stop(); } catch {} }
    tracks.clear();
    nativeRegion?.close();
    if (video) { video.pause?.(); video.srcObject = null; }
    for (const node of oscNodes) { try { node.disconnect?.(); } catch {} }
    oscNodes = [];
    if (audio) { try { Promise.resolve(audio.close()).catch(() => {}); } catch {} }
    globalThis.window?.removeEventListener?.('pagehide', release);
  }
  globalThis.window?.addEventListener?.('pagehide', release, { once: true });
  try {
    // 先报一声 starting（不 await，不能把用户手势让出去）：主进程收到就把遮罩亮起来。
    void report('starting');
    // getDisplayMedia runs before yielding on this renderer's trusted start gesture.
    const displayPending = config.nativeRegion ? (deps.openNativeVideoRegion || globalThis.openNativeVideoRegion)(config).then(handle => {
      if (disposed) { handle.close(); throw new Error('录制已取消'); }
      nativeRegion = handle;
      nativeCanvas = handle.canvas || null;
      return handle.stream;
    }) : media.getDisplayMedia({
      video: { displaySurface: 'monitor', frameRate: { ideal: VIDEO_FPS, max: VIDEO_FPS } },
      audio: plan.wantSystem,
      ...(plan.wantSystem ? { systemAudio: 'include' } : {}),
    });
    if (plan.mix) { audio = new Audio(); }
    const resumed = audio ? Promise.resolve(audio.resume()).then(() => audio.state === 'running', () => false) : null;
    let display;
    try { display = own(await displayPending); }
    catch (error) {
      // 诊断：拿到屏幕流的请求是怎么被拒的，当时有没有手势、焦点和可见状态。只记事实。
      try {
        const ua = globalThis.navigator?.userActivation;
        Promise.resolve(bridge.diag?.({
          event: 'display-error',
          name: String(error?.name ?? ''),
          message: String(error?.message ?? '').slice(0, 160),
          path: typeof location !== 'undefined' ? String(location.pathname || '') : '',
          activation: ua ? Boolean(ua.isActive) : null,
          everActive: ua ? Boolean(ua.hasBeenActive) : null,
          focus: typeof document !== 'undefined' ? Boolean(document.hasFocus?.()) : null,
          visibility: typeof document !== 'undefined' ? String(document.visibilityState ?? '') : '',
        })).catch?.(() => {});
      } catch { /* 诊断不挡录制。 */ }
      if (error?.name === 'NotAllowedError' || error?.message === 'Permission denied') throw new Error('屏幕采集未获授权，录制未开始');
      throw error;
    }
    const source = display.getVideoTracks()[0];
    if (!source) throw new Error('没有拿到屏幕轨道');
    // 有原生选区画布就直接拿它当帧源：尺寸以画布为准，不再靠轨道 settings。
    const sourceSettings = nativeCanvas
      ? { width: nativeCanvas.width, height: nativeCanvas.height }
      : source.getSettings();
    if (config.nativeRegion && (sourceSettings.width !== config.selection.width || sourceSettings.height !== config.selection.height)) {
      throw new Error('原生采集尺寸与选区不符，录制未开始');
    }
    // 诊断：拿到了屏幕流（含尺寸/表面类型），用来区分「选择器没弹出」和「后面卡住」。
    try {
      const st = source.getSettings?.() || {};
      Promise.resolve(bridge.diag?.({
        event: 'display-ok',
        surface: String(st.displaySurface ?? ''),
        width: Number(st.width) || 0,
        height: Number(st.height) || 0,
      })).catch?.(() => {});
    } catch { /* 诊断不挡录制。 */ }
    // Browsers may still return a window or tab after a monitor preference.
    if (sourceSettings.displaySurface && sourceSettings.displaySurface !== 'monitor') {
      throw new Error('请选整个屏幕，不能用窗口或标签页代替选区所在的屏幕');
    }
    const computer = plan.wantSystem ? display.getAudioTracks()[0] : null;
    let microphone;
    if (plan.wantMicrophone) {
      try { microphone = own(await media.getUserMedia({ audio: true, video: false })).getAudioTracks()[0]; }
      catch { throw new Error('麦克风未取到声音，请检查 Windows 麦克风权限和设备'); }
    }
    checkAudioAcquired(plan, { system: Boolean(computer), microphone: Boolean(microphone) });
    let sound = computer || microphone;
    if (audio) {
      if (!await resumed) throw new Error('无法启动两路声音的混音');
      const destination = audio.createMediaStreamDestination();
      for (const t of [computer, microphone]) {
        const node = audio.createMediaStreamSource(new Stream([t]));
        node.connect(destination); oscNodes.push(node);
      }
      sound = own(destination.stream).getAudioTracks()[0];
      if (!sound) throw new Error('无法得到混音轨道');
    }

    if (!nativeCanvas) {
      video = deps.videoElement || document.createElement('video');
      video.srcObject = display; video.muted = true;
      await video.play();
    }
    // 原生选区画布已经在出帧，直接画它；没有画布（旧路径/非原生）才让 <video> 转发流。
    const frameSource = nativeCanvas || video;
    // WGC 直接给选区像素；不能再减一次显示器原点或裁第二次。
    const physical = config.nativeRegion ? config.selection : config.displayPhysical;
    const crop = computeCaptureCrop({ selection: config.selection, display: { physical }, source: sourceSettings });
    if (!nativeCanvas && !deps.videoElement && (!(video.videoWidth > 0) || !(video.videoHeight > 0))) throw new Error('屏幕画面还未就绪');
    const supported = type => Recorder.isTypeSupported(type);
    const padded = mp4CanvasSize(crop);
    let container = chooseContainer({ isTypeSupported: supported, hasAudio: Boolean(sound), allowMp4: Boolean(padded) });
    const canvas = deps.createCanvas?.() || document.createElement('canvas');
    canvas.width = container.container === 'mp4' ? padded.width : crop.width;
    canvas.height = container.container === 'mp4' ? padded.height : crop.height;
    const ctx = canvas.getContext('2d');
    if (!ctx) throw new Error('无法建立录制画布');
    // 光标叠加：光带 + 点击烟花，参数跟 GIF 录制那套一致；不支持追踪时它自己是空壳。
    const toCanvas = (x, y) => [
      (x - (physical?.x || 0)) * (crop.scale || 1) - crop.x,
      (y - (physical?.y || 0)) * (crop.scale || 1) - crop.y,
    ];
    fx = createCursorEffects({ pull: () => bridge.cursor?.(), map: toCanvas, deps: { manual: typeof bridge.onCursor === 'function' } });
    // 推送优先：主进程每测到一个位置就直接送过来，带它自己的测得时刻。
    if (typeof bridge.onCursor === 'function') {
      bridge.onCursor(state => { if (state) fx.push(state, state.at); });
    }
    // 画面时钟：requestVideoFrameCallback 的 presentationTime 就是这一帧被采到的时刻，
    // 和 performance.now 同一套时钟（实测偏差在几十毫秒内抖动、无固定偏移）。
    // 轨迹按它回放，才能和画面里的指针严格同步；卡顿时画面不出新帧，轨迹也跟着停。
    // 拿不到就是 0，cursor-effects 会退回按现在的时间画。
    let frameAt = 0, frameWallAt = 0;
    // 诊断：画面时钟到底有没有跑起来、跑的话落后多少。只记数字，一场录制报一次。
    // 诊断：画一帧（draw）之间的最大空档，以及录制回调（ondataavailable）之间的最大空档，
    // 用来分清“没画出来”还是“画了但编码没收进去”。时间从 recorder.start 那一刻算。
    let startedAt = 0, lastDrawAt = 0, drawGapMax = 0, drawGapEnd = 0;
    let lastChunkAt = 0, chunkGapMax = 0, chunkGapEnd = 0, chunkCount = 0;
    let frameHits = 0, frameLagSum = 0, frameLagMax = 0, draws = 0;
    const draw = () => {
      if (canvas.width !== crop.width || canvas.height !== crop.height) {
        ctx.fillStyle = '#000'; ctx.fillRect(0, 0, canvas.width, canvas.height);
      }
      ctx.drawImage(frameSource, crop.x, crop.y, crop.width, crop.height, 0, 0, crop.width, crop.height);
      if (frameAt > 0) {
        const lag = performance.now() - frameAt;
        frameHits += 1; frameLagSum += lag;
        if (lag > frameLagMax) frameLagMax = lag;
      }
      draws += 1;
      {
        const drawAt = performance.now();
        if (lastDrawAt && drawAt - lastDrawAt > drawGapMax) {
          drawGapMax = drawAt - lastDrawAt;
          drawGapEnd = startedAt ? Math.round(drawAt - startedAt) : 0;
        }
        lastDrawAt = drawAt;
      }
      fx.paint(ctx, undefined, frameAt);
      observer?.paint();
    };
    // 画面每出一帧就立刻画一次：这样 drawImage 拿到的那一帧，和 frameAt 记的时刻就是同一帧。
    // 以前是每 67ms 自己画一次，画的时候画面已经往前走了（实测平均 35ms、最多 84ms），
    // 轨迹自然落在后面。画面停住不出新帧时这里也不再画，轨迹跟着停，两边不会各走各的。
    if (nativeCanvas) {
      // 画布帧源没有 rVFC：按 30fps 固定节拍重画，时刻就用这一下的墙钟。
      const tick = () => {
        frameWallAt = performance.now();
        frameAt = frameWallAt;
        try { draw(); } catch (error) { try { fail(error); } catch { /* 下面收尾会处理。 */ } }
      };
      drawTimer = setInterval(tick, Math.round(1000 / VIDEO_FPS));
      drawTimer.unref?.();
    } else if (typeof video.requestVideoFrameCallback === 'function') {
      const onFrame = (now, meta) => {
        if (meta && Number.isFinite(meta.presentationTime) && meta.presentationTime > 0) {
          frameAt = meta.presentationTime;
        }
        frameWallAt = performance.now();
        try { draw(); } catch (error) { try { fail(error); } catch { /* 还没就绪就交给兜底定时器。 */ } }
        video.requestVideoFrameCallback(onFrame);
      };
      video.requestVideoFrameCallback(onFrame);
    }
    const outputVideo = own(canvas.captureStream(VIDEO_FPS)).getVideoTracks()[0];
    if (!outputVideo) throw new Error('未取得选区视频轨道');
    // DEV 观测（默认关）：只计数与时间差，不读像素。主进程没开 dev 开关时这段完全不执行。
    if (config.observe === true) {
      observer = createFreezeObserver({
        bridge, sourceTrack: source, outputTrack: outputVideo,
        createVideoElement: deps.createVideoElement, Stream,
      });
    }
    draw();
    const outputStream = new Stream([outputVideo, ...(sound ? [sound] : [])]);
    let chunks = [], bytes = 0, failure, encoderFailure, finished;
    const state = { stopped: false, failed: false, reason: '' };
    let settleStop, rejectStop;
    const stopped = new Promise((resolve, reject) => { settleStop = resolve; rejectStop = reject; });
    stopped.catch(() => {});
    const fail = error => {
      failure ||= error;
      state.failed = true; state.reason = failure.message;
      rejectStop(failure);
      finish().catch(() => {});
    };
    function attachRecorder() {
      recorder.onstop = settleStop;
      recorder.onerror = () => {
        encoderFailure ||= new Error('视频编码中断，录制可能不完整');
        finish().catch(() => {});
      };
      recorder.ondataavailable = ({ data }) => {
        if (!data?.size || failure) return;
        chunkCount += 1;
        {
          const chunkAt = performance.now();
          if (lastChunkAt && chunkAt - lastChunkAt > chunkGapMax) {
            chunkGapMax = chunkAt - lastChunkAt;
            chunkGapEnd = startedAt ? Math.round(chunkAt - startedAt) : 0;
          }
          lastChunkAt = chunkAt;
        }
        if (bytes + data.size > sizeLimit) { chunks = []; fail(new Error('录像超过体积上限，未保存')); return; }
        chunks.push(data); bytes += data.size;
      };
    }
    function finish() {
      if (finished) return finished;
      state.stopped = true;
      clearTimeout(stopTimer); clearInterval(drawTimer);
      finished = Promise.resolve().then(async () => {
        try {
          // 声音体检数（只看数字）：收到/排进/丢了多少包，AudioContext 走到哪、最后一包多久前。
          const sound = nativeRegion?.audioStats?.();
          bridge.diag?.({ draws, frameHits,
            lagAvg: frameHits ? Math.round(frameLagSum / frameHits) : -1,
            lagMax: frameHits ? Math.round(frameLagMax) : -1, trailMax: fx?.stats?.().trailMax ?? -1,
            ...(sound ? { audioState: sound.state, audioCtxMs: sound.ctxMs, audioNextMs: sound.nextMs,
              audioPackets: sound.packets, audioScheduled: sound.scheduled, audioSkipped: sound.skipped,
              audioFirstAtMs: sound.firstAtMs, audioLastAgeMs: sound.lastAgeMs,
              framePulls: sound.framePulls, frameDrawn: sound.frameDrawn,
              framePullAvgMs: sound.framePullAvgMs, framePullMaxMs: sound.framePullMaxMs,
              framePaintAvgMs: sound.framePaintAvgMs } : {}),
            drawGapMaxMs: Math.round(drawGapMax), drawGapEndMs: drawGapEnd,
            chunks: chunkCount, chunkGapMaxMs: Math.round(chunkGapMax), chunkGapEndMs: chunkGapEnd });
          if (recorder.state !== 'inactive') recorder.stop();
          timeout = setTimeout(() => rejectStop(new Error('录像收尾超时，未保存')), 3500);
          await stopped;
          if (failure) throw failure;
        } finally { release(); }
        const data = new Uint8Array(await new Blob(chunks).arrayBuffer()); chunks = [];
        const mimeType = recorder.mimeType || (container.extension === 'webm' ? container.mimeType : '');
        try { validateOutput({ bytes: data, mimeType, extension: container.extension, hasAudio: Boolean(sound) }); }
        catch (error) { throw encoderFailure || error; }
        const saved = await bridge.result({ bytes: data, mimeType, extension: container.extension, ...(encoderFailure ? { encoderInterrupted: true } : {}) });
        return { saved, mimeType, extension: container.extension, ...(encoderFailure ? { warning: encoderFailure.message } : {}) };
      }).catch(async error => { await report('failed', error.message); throw error; });
      return finished;
    }
    for (const [t, description] of [[source, '屏幕采集'], [computer, '电脑声音'], [microphone, '麦克风']]) {
      if (t?.readyState === 'ended') throw new Error(`${description}被系统收回`);
      t?.addEventListener?.('ended', () => fail(new Error(`${description}被系统收回`)), { once: true });
    }
    try {
      recorder = new Recorder(outputStream, { mimeType: container.mimeType, videoBitsPerSecond: 6_000_000 });
      attachRecorder();
      startedAt = performance.now();
      recorder.start(deps.timeslice || 250);
    } catch (error) {
      if (container.container !== 'mp4' || (recorder && recorder.state !== 'inactive') || chunks.length || finished) throw error;
      container = chooseContainer({ isTypeSupported: supported, hasAudio: Boolean(sound), allowMp4: false });
      recorder = new Recorder(outputStream, { mimeType: container.mimeType, videoBitsPerSecond: 6_000_000 });
      attachRecorder();
      startedAt = performance.now();
      recorder.start(deps.timeslice || 250);
    }
    // 兜底：rVFC 正常时每帧自己画；万一 300ms 都没出新帧（采集停了或回调断了），补一次。
    // 画布帧源已经在上面按节拍重画了，不再另开一个定时器抢同一件事。
    if (!nativeCanvas) drawTimer = setInterval(() => {
      if (performance.now() - frameWallAt < 300) return;
      try { draw(); } catch { fail(new Error('屏幕画面中断')); }
    }, Math.round(1000 / VIDEO_FPS));
    drawTimer?.unref?.();
    let remaining = limits.maxDurationMs, segmentStart = Date.now();
    const armDuration = () => {
      segmentStart = Date.now();
      stopTimer = setTimeout(() => finish().catch(() => {}), remaining);
      stopTimer.unref?.();
    };
    armDuration();
    // Pauses do not count toward encoded duration, but may not hold devices indefinitely.
    wallTimer = setTimeout(() => finish().catch(() => {}), limits.maxDurationMs * 2);
    wallTimer.unref?.();
    bridge.onStop?.(() => finish().catch(() => {}));
    bridge.onPause?.(() => {
      if (recorder.state !== 'recording') return;
      try { recorder.pause(); clearTimeout(stopTimer); remaining = Math.max(0, remaining - (Date.now() - segmentStart)); report('paused'); } catch { fail(new Error('暂停失败，录制未保存')); }
    });
    bridge.onResume?.(() => {
      if (recorder.state !== 'paused') return;
      try { recorder.resume(); armDuration(); report('resumed'); } catch { fail(new Error('继续失败，录制未保存')); }
    });
    await report('recording');
    return { finish, state, recorder, container };
  } catch (error) { release(); throw error; }
}

if (typeof document !== 'undefined') {
  let booted = false;
  globalThis.startVideoRecording = config => {
    if (booted) return;
    booted = true;
    runVideoRecording({ config }).catch(error => {
      Promise.resolve().then(() => globalThis.video?.state?.({ state: 'failed', message: error.message })).catch(() => {});
    });
  };
}
